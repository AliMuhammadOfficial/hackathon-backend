package daily

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// entry is one cached Twelve Data answer: the body of a 200, or the refusal
// (404, 400, 403) with its message as the body, so that asking again for
// something the API does not have costs no credit either.
type entry struct {
	fetchedAt time.Time
	status    int
	body      []byte
}

// expired reports whether the answer is out of date at now: it is valid until
// the next 00:00 UTC after it was fetched, when daily candles and the
// fundamentals behind them may have changed.
func (e entry) expired(now time.Time) bool {
	year, month, day := e.fetchedAt.UTC().Date()
	return !now.Before(time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC))
}

// cache keeps API answers in memory and in the td_cache table, so that a
// second backtest, also after a restart, spends no credit.
type cache struct {
	db  *sql.DB
	mu  sync.Mutex
	mem map[string]entry
}

func newCache(db *sql.DB) *cache {
	return &cache{db: db, mem: make(map[string]entry)}
}

// get returns the answer for key if one is cached and still valid at now.
func (c *cache) get(ctx context.Context, key string, now time.Time) (entry, bool, error) {
	c.mu.Lock()
	e, ok := c.mem[key]
	c.mu.Unlock()
	if ok && !e.expired(now) {
		return e, true, nil
	}

	var fetchedAt int64
	err := c.db.QueryRowContext(ctx, `SELECT fetched_at, status, body FROM td_cache WHERE key = $1`, key).
		Scan(&fetchedAt, &e.status, &e.body)
	if errors.Is(err, sql.ErrNoRows) {
		return entry{}, false, nil
	}
	if err != nil {
		return entry{}, false, fmt.Errorf("read cache: %w", err)
	}
	e.fetchedAt = time.Unix(0, fetchedAt).UTC()
	if e.expired(now) {
		return entry{}, false, nil
	}
	c.mu.Lock()
	c.mem[key] = e
	c.mu.Unlock()
	return e, true, nil
}

// put stores the answer for key, replacing an older one.
func (c *cache) put(ctx context.Context, key string, e entry) error {
	c.mu.Lock()
	c.mem[key] = e
	c.mu.Unlock()
	_, err := c.db.ExecContext(ctx, `
		INSERT INTO td_cache (key, fetched_at, status, body) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET fetched_at = EXCLUDED.fetched_at, status = EXCLUDED.status, body = EXCLUDED.body`,
		key, e.fetchedAt.UnixNano(), e.status, e.body)
	if err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	return nil
}
