// Package config reads the engine's settings from command-line flags and the
// environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/pflag"
)

// Config is every setting the engine takes from outside.
type Config struct {
	Addr             string // HTTP listen address
	DatabaseURL      string // PostgreSQL connection URL
	TDAPIKey         string // Twelve Data API key
	CreditsPerMinute int    // Twelve Data REST credits the engine may spend per minute
	StreamEnabled    bool   // whether to keep the Twelve Data WebSocket open
	WSMaxSymbols     int    // most symbols subscribed on the WebSocket at once
}

// Flags returns one flag per setting, bound to c and holding its default.
func (c *Config) Flags() *pflag.FlagSet {
	fs := pflag.NewFlagSet("config", pflag.ContinueOnError)
	fs.StringVar(&c.Addr, "addr", ":8080", "HTTP listen address (env ADDR)")
	fs.StringVar(&c.DatabaseURL, "database-url", "", "PostgreSQL URL, postgres://user:password@host:port/database (env DATABASE_URL)")
	fs.StringVar(&c.TDAPIKey, "td-api-key", "", "Twelve Data API key (env TD_API_KEY)")
	fs.IntVar(&c.CreditsPerMinute, "credits-per-minute", 610, "Twelve Data REST credits per minute (env CREDITS_PER_MINUTE)")
	fs.BoolVar(&c.StreamEnabled, "stream-enabled", true, "keep the Twelve Data WebSocket open (env STREAM_ENABLED)")
	fs.IntVar(&c.WSMaxSymbols, "ws-max-symbols", 500, "most symbols subscribed on the WebSocket at once (env WS_MAX_SYMBOLS)")
	return fs
}

// FromEnv gives every flag in fs that the command line left unset the value of
// its environment variable, when that is set and not empty: --database-url
// reads DATABASE_URL. A flag therefore wins over the environment, which wins
// over the default.
func FromEnv(fs *pflag.FlagSet) error {
	var errs []error
	fs.VisitAll(func(f *pflag.Flag) {
		name := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		value := os.Getenv(name)
		if f.Changed || value == "" {
			return
		}
		if err := f.Value.Set(value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	})
	return errors.Join(errs...)
}

// Validate reports every setting the engine cannot start with. It never
// repeats a value: the database URL and the key are secrets.
func (c Config) Validate() error {
	var errs []error
	if c.Addr == "" {
		errs = append(errs, errors.New("ADDR must not be empty"))
	}
	if !validDatabaseURL(c.DatabaseURL) {
		errs = append(errs, errors.New("DATABASE_URL must be a URL of the form postgres://user:password@host:port/database, with special characters in the password percent-encoded"))
	}
	if c.TDAPIKey == "" {
		errs = append(errs, errors.New("TD_API_KEY is required"))
	}
	if c.CreditsPerMinute < 1 {
		errs = append(errs, errors.New("CREDITS_PER_MINUTE must be at least 1"))
	}
	if c.WSMaxSymbols < 1 {
		errs = append(errs, errors.New("WS_MAX_SYMBOLS must be at least 1"))
	}
	return errors.Join(errs...)
}

// validDatabaseURL reports whether s is a PostgreSQL URL in which the driver
// finds the same host as net/url does. Where the two differ, as with an
// unencoded "@" in the password, the driver would dial a host that holds part
// of the password and repeat it in its connection errors.
func validDatabaseURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		return false
	}
	driver, err := pgconn.ParseConfig(s)
	return err == nil && driver.Host == u.Hostname()
}
