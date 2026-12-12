package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"alertengine/app/alert"
	"alertengine/app/daily"
	"alertengine/app/platform/config"
	"alertengine/app/platform/httpx"
	"alertengine/app/platform/store"
	"alertengine/app/rule"
	"alertengine/app/stats"
	"alertengine/app/stream"
	"alertengine/app/twelvedata"
)

func newServeCmd(logger *slog.Logger) *cobra.Command {
	var cfg config.Config
	flags := cfg.Flags()

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API and the alert engine",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := config.FromEnv(flags); err != nil {
				return err
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			context.AfterFunc(ctx, stop) // a second signal, during shutdown, ends the process at once
			return serve(ctx, logger, cfg)
		},
	}
	cmd.Flags().AddFlagSet(flags)
	return cmd
}

// serve wires the engine's dependencies by hand and runs until ctx is done.
func serve(ctx context.Context, logger *slog.Logger, cfg config.Config) error {
	// The settings are logged one by one: the database URL and the key never
	// are.
	logger.Info("engine starting",
		"addr", cfg.Addr,
		"credits_per_minute", cfg.CreditsPerMinute,
		"stream_enabled", cfg.StreamEnabled,
		"ws_max_symbols", cfg.WSMaxSymbols,
	)

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error("close store", "error", err.Error())
		}
	}()
	logger.Info("database ready")

	// The index carries the engine mutex that the rules API and the stream
	// engine share.
	index := rule.NewIndex()
	rules := rule.NewService(db, index)
	alerts := alert.NewRepository(db)
	market := twelvedata.NewClient(cfg.TDAPIKey, cfg.CreditsPerMinute, logger)
	// Without the live stream no live tick arrives, so no indicator of a
	// live symbol needs its history.
	var history *twelvedata.Client
	if cfg.StreamEnabled {
		history = market
	}
	engine := stream.NewService(logger, db, index, alerts, history)
	worker := stream.NewWorker(logger, twelvedata.WSURL, cfg.TDAPIKey, cfg.WSMaxSymbols,
		func(ctx context.Context, ticks []stream.Tick) error {
			return engine.Process(ctx, ticks, stream.SkipOlder)
		})
	worker.OnConnect(engine.Rewarm) // candles closed while the socket was down

	// Hooks first, then Load: loading a rule builds its indicators and
	// subscribes its symbols again.
	rules.OnCreate(engine.Watch)
	rules.OnDelete(engine.Forget)
	rules.OnCreate(func(r *rule.Rule) {
		if r.Kind == rule.KindStream {
			worker.Watch(r.Symbols...)
		}
	})
	rules.OnDelete(func(r *rule.Rule) {
		if r.Kind == rule.KindStream {
			worker.Unwatch(r.Symbols...)
		}
	})
	if err := rules.Load(ctx); err != nil {
		return fmt.Errorf("load rules: %w", err)
	}
	if err := engine.Load(ctx); err != nil {
		return fmt.Errorf("load stream state: %w", err)
	}
	logger.Info("state loaded", "stream_rules", index.Len())

	router := api{
		rules:  rules,
		alerts: alerts,
		engine: engine,
		daily:  daily.NewService(market, db, logger),
		stats: stats.Sources{
			Stream:  worker.Stats,
			Credits: market.Credits,
			Rules:   rules.Count,
			Alerts:  alerts.Count,
		},
	}.router(logger)

	// The HTTP server and the socket worker run until ctx is done. If the
	// worker or the engine fails, everything stops and the process exits
	// non-zero: the next start rebuilds the state from the database.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var running sync.WaitGroup
	if cfg.StreamEnabled {
		running.Go(func() {
			if err := worker.Run(ctx); err != nil {
				stop(fmt.Errorf("price socket worker: %w", err))
			}
		})
		running.Go(func() { engine.Run(ctx) }) // fetches indicator histories
	}
	running.Go(func() {
		select {
		case <-engine.Failed():
			stop(errors.New("a tick batch could not be saved"))
		case <-ctx.Done():
		}
	})

	err = httpx.Serve(ctx, logger, cfg.Addr, router)
	stop(nil)
	running.Wait()
	if cause := context.Cause(ctx); err == nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

// api is what the HTTP routes are served from.
type api struct {
	rules  *rule.Service
	alerts *alert.Repository
	engine *stream.Service
	daily  *daily.Service
	stats  stats.Sources
}

// router returns the engine's whole HTTP surface. Every controller is
// registered here and nowhere else, so the test that compares the routes
// with the OpenAPI document sees them all.
func (a api) router(logger *slog.Logger) *gin.Engine {
	r := httpx.NewRouter(logger)
	rule.NewController(a.rules).Register(r)
	alert.NewController(a.alerts).Register(r)
	stream.NewController(a.engine).Register(r)
	daily.NewController(a.daily, a.rules.Get).Register(r)
	stats.NewController(a.stats).Register(r)
	return r
}
