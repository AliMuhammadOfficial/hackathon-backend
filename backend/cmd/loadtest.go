package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
)

const (
	loadInFlight  = 16
	loadHTTPLimit = 2 * time.Minute // one batch of a large run can take a while
	loadTagLength = 8
	loadSamples   = 5 // mismatches printed

	// The prices of every symbol walk around loadLevel, pulled back to it, and
	// the rule thresholds are drawn from the same band, so rules fire often.
	loadLevel      = 100.0
	loadPullBack   = 0.1
	loadStep       = 0.5
	loadBandLow    = 97.0
	loadBandWidth  = 6.0
	loadDecimals   = 100.0   // thresholds have two decimals
	loadPriceUnit  = 10000.0 // prices have four
	loadMaxSymbols = 3       // symbols of one rule: 1 to this
	loadGroupOneIn = 3       // one rule in this many is a group
	mib            = 1 << 20
	loadErrorBytes = 200
)

var loadOps = []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"}

type loadConfig struct {
	url                                 string
	users, rules, symbols, ticks, batch int
	seed                                uint64
	maxBatch                            time.Duration
}

// loadRule is a rule the test creates, and the reference's copy of it.
type loadRule struct {
	user   int
	body   []byte
	parsed *rule.Rule
	id     string
}

type loadTick struct {
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	Timestamp string  `json:"timestamp"`
	ms        int64
}

// alertKey is what identifies an alert for the comparison.
type alertKey struct {
	rule, symbol string
	ms           int64
}

type engineStats struct {
	Rules  int `json:"rules"`
	Alerts int `json:"alerts"`
	Memory struct {
		Heap       uint64 `json:"heap_bytes"`
		Goroutines int    `json:"goroutines"`
	} `json:"memory"`
}

func newLoadtestCmd(logger *slog.Logger) *cobra.Command {
	var cfg loadConfig
	cmd := &cobra.Command{
		Use:   "loadtest",
		Short: "Load the running engine through its API and check its alerts against a reference",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfg.users < 1 || cfg.rules < 1 || cfg.symbols < 1 || cfg.ticks < 1 || cfg.batch < 1 {
				return errors.New("users, rules, symbols, ticks and batch must be at least 1")
			}
			return loadtest(cmd.Context(), logger, cmd.OutOrStdout(), cfg)
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfg.url, "url", "http://localhost:8080", "base URL of the engine")
	f.IntVar(&cfg.users, "users", 300, "users to create rules for")
	f.IntVar(&cfg.rules, "rules", 5000, "rules to create")
	f.IntVar(&cfg.symbols, "symbols", 1000, "EVAL: symbols the rules and ticks use")
	f.IntVar(&cfg.ticks, "ticks", 100000, "ticks to post")
	f.IntVar(&cfg.batch, "batch", 1000, "ticks per request")
	f.Uint64Var(&cfg.seed, "seed", 1, "seed of the generated rules and prices")
	f.DurationVar(&cfg.maxBatch, "max-batch", time.Second, "slowest accepted tick request")
	return cmd
}

// loadtest runs every step and prints the report. The rules it created are
// deleted whatever happens.
func loadtest(ctx context.Context, logger *slog.Logger, out io.Writer, cfg loadConfig) (err error) {
	l := loader{client: &http.Client{Timeout: loadHTTPLimit}, url: strings.TrimRight(cfg.url, "/")}
	tag := strings.ToLower(rand.Text()[:loadTagLength])
	users := make([]string, cfg.users)
	for i := range users {
		users[i] = fmt.Sprintf("self-%s-%d", tag, i)
	}
	symbols := make([]string, cfg.symbols)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("EVAL:SELF-%s-%d", strings.ToUpper(tag), i)
	}
	// The tag is how leftovers of a failed cleanup are found.
	logger.Info("load test starting", "tag", tag, "url", l.url)

	rng := mrand.New(mrand.NewPCG(cfg.seed, 0))
	rules, err := genRules(rng, cfg.users, cfg.rules, symbols)
	if err != nil {
		return err
	}
	start := time.Now().UTC()
	ticks := genTicks(rng, symbols, cfg.ticks, start.Truncate(time.Second))

	var before, after engineStats
	if err := l.call(ctx, http.MethodGet, "/stats", nil, http.StatusOK, &before); err != nil {
		return err
	}
	defer func() {
		if cerr := l.deleteRules(context.WithoutCancel(ctx), users, rules); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()

	createStart := time.Now()
	err = parallel(len(rules), func(i int) error {
		var created struct {
			RuleID string `json:"rule_id"`
		}
		path := "/users/" + users[rules[i].user] + "/rules"
		if err := l.call(ctx, http.MethodPost, path, rules[i].body, http.StatusCreated, &created); err != nil {
			return err
		}
		rules[i].id = created.RuleID
		return nil
	})
	if err != nil {
		return err
	}
	createTook := time.Since(createStart)

	latencies := make([]time.Duration, 0, len(ticks)/cfg.batch+1)
	tickStart := time.Now()
	for i := 0; i < len(ticks); i += cfg.batch {
		batch := ticks[i:min(i+cfg.batch, len(ticks))]
		body, err := json.Marshal(map[string]any{"ticks": batch})
		if err != nil {
			return err
		}
		var res struct {
			Accepted int `json:"accepted"`
		}
		t := time.Now()
		err = l.call(ctx, http.MethodPost, "/eval/ticks", body, http.StatusOK, &res)
		latencies = append(latencies, time.Since(t))
		if err != nil {
			return err
		}
		if res.Accepted != len(batch) {
			return fmt.Errorf("POST /eval/ticks accepted %d of %d ticks", res.Accepted, len(batch))
		}
	}
	tickTook := time.Since(tickStart)

	want := expectedAlerts(rules, ticks)
	got, err := l.readAlerts(ctx, users, start.Format(httpx.TimeLayout))
	if err != nil {
		return err
	}
	missing, unexpected := compareAlerts(want, got)
	if err := l.call(ctx, http.MethodGet, "/stats", nil, http.StatusOK, &after); err != nil {
		return err
	}

	slices.Sort(latencies)
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	p := func(pct int) time.Duration { return latencies[(len(latencies)-1)*pct/100] }
	slowest := latencies[len(latencies)-1]
	var b strings.Builder
	fmt.Fprintf(&b, "run %s: %d users, %d rules, %d symbols, %d ticks in %d requests\n",
		tag, cfg.users, cfg.rules, cfg.symbols, len(ticks), len(latencies))
	fmt.Fprintf(&b, "rules created in %s\n", createTook.Round(time.Millisecond))
	fmt.Fprintf(&b, "ticks: %.0f/s over %s; batch latency ms p50 %.1f p95 %.1f max %.1f\n",
		float64(len(ticks))/tickTook.Seconds(), tickTook.Round(time.Millisecond), ms(p(50)), ms(p(95)), ms(slowest))
	fmt.Fprintf(&b, "alerts: expected %d, received %d, missing %d, unexpected %d\n",
		total(want), total(got), missing.count, unexpected.count)
	for _, k := range missing.first {
		fmt.Fprintf(&b, "  missing    %+v\n", k)
	}
	for _, k := range unexpected.first {
		fmt.Fprintf(&b, "  unexpected %+v\n", k)
	}
	fmt.Fprintf(&b, "heap %.1f MiB -> %.1f MiB, goroutines %d -> %d\n",
		float64(before.Memory.Heap)/mib, float64(after.Memory.Heap)/mib, before.Memory.Goroutines, after.Memory.Goroutines)
	if _, werr := io.WriteString(out, b.String()); werr != nil {
		return werr
	}

	if missing.count+unexpected.count > 0 {
		err = fmt.Errorf("%d alerts missing, %d unexpected", missing.count, unexpected.count)
	}
	if slowest > cfg.maxBatch {
		err = errors.Join(err, fmt.Errorf("slowest batch took %s, over %s", slowest.Round(time.Millisecond), cfg.maxBatch))
	}
	return err
}

// genRules makes n parsed rules over the symbols, spread evenly over the
// users: price comparisons only, a third of them in a group of two.
func genRules(rng *mrand.Rand, users, n int, symbols []string) ([]loadRule, error) {
	compare := func() map[string]any {
		threshold := math.Round((loadBandLow+loadBandWidth*rng.Float64())*loadDecimals) / loadDecimals
		return map[string]any{
			"left":  map[string]any{"price": map[string]any{}},
			"op":    loadOps[rng.IntN(len(loadOps))],
			"right": map[string]any{"value": threshold},
		}
	}
	rules := make([]loadRule, n)
	for i := range rules {
		names := make([]string, 1+rng.IntN(loadMaxSymbols))
		for j := range names {
			names[j] = symbols[(i+j*(len(symbols)/loadMaxSymbols+1))%len(symbols)]
		}
		cond := compare()
		if rng.IntN(loadGroupOneIn) == 0 {
			cond = map[string]any{[]string{"all", "any"}[rng.IntN(2)]: []any{compare(), compare()}}
		}
		body, err := json.Marshal(map[string]any{"name": "load", "symbols": names, "condition": cond})
		if err != nil {
			return nil, err
		}
		parsed, err := rule.Parse(body)
		if err != nil {
			return nil, fmt.Errorf("generated rule %d: %w", i, err)
		}
		rules[i] = loadRule{user: i % users, body: body, parsed: parsed}
	}
	return rules, nil
}

// genTicks makes n ticks, one millisecond apart from start, over the symbols
// in turn; each symbol's price is a random walk.
func genTicks(rng *mrand.Rand, symbols []string, n int, start time.Time) []loadTick {
	prices := make([]float64, len(symbols))
	for i := range prices {
		prices[i] = loadLevel
	}
	ticks := make([]loadTick, n)
	for i := range ticks {
		s := i % len(symbols)
		prices[s] += (loadLevel-prices[s])*loadPullBack + rng.NormFloat64()*loadStep
		prices[s] = math.Round(prices[s]*loadPriceUnit) / loadPriceUnit // exact in JSON and in the reference
		at := start.Add(time.Duration(i) * time.Millisecond)
		ticks[i] = loadTick{Symbol: symbols[s], Price: prices[s], Timestamp: at.Format(httpx.TimeLayout), ms: at.UnixMilli()}
	}
	return ticks
}

// priceSource is the evaluator's view of one tick; the rules use only the
// price operand.
type priceSource struct {
	price, prev float64
	hasPrev     bool
}

func (s priceSource) Value(*rule.Operand) (float64, bool) { return s.price, true }
func (s priceSource) Prev(*rule.Operand) (float64, bool)  { return s.prev, s.hasPrev }

// expectedAlerts is the reference: each tick is checked against the rules of
// its symbol only, with the state kept per rule and symbol.
func expectedAlerts(rules []loadRule, ticks []loadTick) map[alertKey]int {
	bySymbol := make(map[string][]*loadRule)
	for i := range rules {
		for _, s := range rules[i].parsed.Symbols {
			bySymbol[s] = append(bySymbol[s], &rules[i])
		}
	}
	type state struct {
		rule   *loadRule
		symbol string
	}
	active := make(map[state]bool)
	last := make(map[string]float64)
	want := make(map[alertKey]int)
	for _, t := range ticks {
		prev, hasPrev := last[t.Symbol]
		src := priceSource{price: t.Price, prev: prev, hasPrev: hasPrev}
		for _, r := range bySymbol[t.Symbol] {
			key := state{r, t.Symbol}
			fire, now := rule.Transition(active[key], rule.Evaluate(r.parsed.Root, src))
			active[key] = now
			if fire {
				want[alertKey{r.id, t.Symbol, t.ms}]++
			}
		}
		last[t.Symbol] = t.Price
	}
	return want
}

// mismatch counts the alerts of one kind of difference and keeps a few.
type mismatch struct {
	count int
	first []alertKey
}

func (m *mismatch) add(k alertKey, n int) {
	m.count += n
	if len(m.first) < loadSamples {
		m.first = append(m.first, k)
	}
}

// compareAlerts compares two multisets of alerts.
func compareAlerts(want, got map[alertKey]int) (missing, unexpected mismatch) {
	for k, w := range want {
		if d := w - got[k]; d > 0 {
			missing.add(k, d)
		}
	}
	for k, g := range got {
		if d := g - want[k]; d > 0 {
			unexpected.add(k, d)
		}
	}
	return missing, unexpected
}

func total(m map[alertKey]int) (n int) {
	for _, c := range m {
		n += c
	}
	return n
}

type loader struct {
	client *http.Client
	url    string
}

// readAlerts returns the alerts of every user since the given time.
func (l *loader) readAlerts(ctx context.Context, users []string, since string) (map[alertKey]int, error) {
	perUser := make([][]alertKey, len(users))
	err := parallel(len(users), func(i int) error {
		var res struct {
			Alerts []struct {
				RuleID      string    `json:"rule_id"`
				Symbol      string    `json:"symbol"`
				TriggeredAt time.Time `json:"triggered_at"`
			} `json:"alerts"`
		}
		path := "/users/" + users[i] + "/alerts?since=" + url.QueryEscape(since)
		if err := l.call(ctx, http.MethodGet, path, nil, http.StatusOK, &res); err != nil {
			return err
		}
		for _, a := range res.Alerts {
			perUser[i] = append(perUser[i], alertKey{a.RuleID, a.Symbol, a.TriggeredAt.UnixMilli()})
		}
		return nil
	})
	got := make(map[alertKey]int)
	for _, keys := range perUser {
		for _, k := range keys {
			got[k]++
		}
	}
	return got, err
}

// deleteRules deletes every rule that was created.
func (l *loader) deleteRules(ctx context.Context, users []string, rules []loadRule) error {
	return parallel(len(rules), func(i int) error {
		if rules[i].id == "" {
			return nil
		}
		path := "/users/" + users[rules[i].user] + "/rules/" + rules[i].id
		return l.call(ctx, http.MethodDelete, path, nil, http.StatusNoContent, nil)
	})
}

// call sends one request and decodes the answer into out when it has the
// wanted status; any other answer is an error.
func (l *loader) call(ctx context.Context, method, path string, body []byte, want int, out any) error {
	ctx, cancel := context.WithTimeout(ctx, loadHTTPLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, l.url+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }() // the answer is already read; a close error changes nothing
	if resp.StatusCode != want {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, loadErrorBytes)) // best effort: the status is the error
		return fmt.Errorf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, text)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decode answer: %w", method, path, err)
	}
	return nil
}

// parallel runs fn for 0..n-1 with loadInFlight at a time and reports how many
// failed, with the first error.
func parallel(n int, fn func(i int) error) error {
	errs := make([]error, n)
	sem := make(chan struct{}, loadInFlight)
	var wg sync.WaitGroup
	for i := range n {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			errs[i] = fn(i)
		})
	}
	wg.Wait()
	failed := 0
	var first error
	for _, err := range errs {
		if err != nil {
			failed++
			if first == nil {
				first = err
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d requests failed, first: %w", failed, n, first)
	}
	return nil
}
