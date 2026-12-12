package daily

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

const (
	// chartRows is how many rows every chart request fetches, whatever the
	// caller's limit, so that one call per symbol and interval serves them all.
	chartRows = 500

	// chartTTL is how long a chart answer is reused: a chart must not spend
	// the credits a backtest needs, and a minute is as fresh as a chart needs.
	chartTTL = time.Minute

	// maxChartPairs bounds the chart cache, which has one entry per symbol
	// and interval a user has looked at.
	maxChartPairs = 256

	intradayDatetime = "2006-01-02 15:04:05"
)

// chartIntervals are the intervals a chart can ask for, shortest first: the
// stream intervals of the rules, then the daily one.
var chartIntervals = append(slices.SortedFunc(maps.Keys(rule.StreamIntervals), func(a, b string) int {
	return int(rule.StreamIntervals[a] - rule.StreamIntervals[b])
}), rule.DailyInterval)

// Candle is one candle of a chart. Time is a date for the daily interval and
// an RFC 3339 instant in UTC for the others.
type Candle struct {
	Time  string  `json:"time"`
	Open  float64 `json:"open"`
	High  float64 `json:"high"`
	Low   float64 `json:"low"`
	Close float64 `json:"close"`
}

// chartEntry is one chart answer, or the fetch that is making it: callers that
// find it unfinished wait on done instead of calling the API again.
type chartEntry struct {
	done    chan struct{}
	candles []Candle
	err     error
	expires time.Time
}

// chartCache holds chart answers in memory, per symbol and interval. They are
// not written to td_cache: they are stale in a minute and a restart can lose
// them.
type chartCache struct {
	mu      sync.Mutex
	entries map[string]*chartEntry
}

// get returns the candles for key, calling fetch only when no fresh answer is
// cached and none is being fetched. A failed fetch is not cached.
func (c *chartCache) get(ctx context.Context, key string, clock func() time.Time, fetch func(context.Context) ([]Candle, error)) ([]Candle, error) {
	now := clock()
	c.mu.Lock()
	e, ok := c.entries[key]
	if ok && !e.live(now) {
		ok = false
	}
	if !ok {
		c.evict(now)
		e = &chartEntry{done: make(chan struct{})}
		c.entries[key] = e
		c.mu.Unlock()

		// The fetch outlives this caller's cancellation: the others share it.
		e.candles, e.err = fetch(context.WithoutCancel(ctx))
		e.expires = clock().Add(chartTTL) // after the fetch: it may have waited a minute for credits
		c.mu.Lock()
		if e.err != nil && c.entries[key] == e {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		close(e.done)
		return e.candles, e.err
	}
	c.mu.Unlock()

	select {
	case <-e.done:
		return e.candles, e.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// live reports whether the entry is being fetched or still fresh at now.
func (e *chartEntry) live(now time.Time) bool {
	select {
	case <-e.done:
		return now.Before(e.expires)
	default:
		return true
	}
}

// evict makes room for one entry: it drops the expired ones, and while the
// cache is still full, finished ones in no particular order. The caller holds
// the mutex.
func (c *chartCache) evict(now time.Time) {
	for key, e := range c.entries {
		if !e.live(now) {
			delete(c.entries, key)
		}
	}
	for key, e := range c.entries {
		if len(c.entries) < maxChartPairs {
			return
		}
		select {
		case <-e.done:
			delete(c.entries, key)
		default: // being fetched
		}
	}
}

// Candles returns the newest limit candles of symbol at interval, oldest
// first, the one still forming included. A symbol the API does not know, and
// an eval symbol, have none.
func (s *Service) Candles(ctx context.Context, symbol, interval string, limit int) ([]Candle, error) {
	if twelvedata.IsEval(symbol) {
		return []Candle{}, nil
	}
	rows, err := s.chart.get(ctx, symbol+"|"+interval, s.now, func(ctx context.Context) ([]Candle, error) {
		return s.fetchChart(ctx, symbol, interval)
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(rows[max(0, len(rows)-limit):]), nil
}

// fetchChart makes the one call behind a chart.
func (s *Service) fetchChart(ctx context.Context, symbol, interval string) ([]Candle, error) {
	body, err := s.client.Get(ctx, "time_series", url.Values{
		"symbol":     {symbol},
		"interval":   {interval},
		"outputsize": {strconv.Itoa(chartRows)},
		"order":      {"asc"},
		"timezone":   {"UTC"},
	})
	if missing(err) {
		s.logger.Info("chart symbol has no candles", "symbol", symbol, "interval", interval, "reason", err)
		return []Candle{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load %s candles: %w", symbol, err)
	}

	var resp struct {
		Values []struct {
			Datetime string `json:"datetime"`
			Open     string `json:"open"`
			High     string `json:"high"`
			Low      string `json:"low"`
			Close    string `json:"close"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode time_series answer: %w", err)
	}
	candles := make([]Candle, 0, len(resp.Values))
	for _, row := range resp.Values {
		c := Candle{Time: row.Datetime}
		if interval != rule.DailyInterval {
			at, err := time.ParseInLocation(intradayDatetime, row.Datetime, time.UTC)
			if err != nil {
				return nil, fmt.Errorf("time_series datetime %q: %w", row.Datetime, err)
			}
			c.Time = at.Format(httpx.TimeLayout)
		}
		prices := []struct {
			text string
			dst  *float64
		}{{row.Open, &c.Open}, {row.High, &c.High}, {row.Low, &c.Low}, {row.Close, &c.Close}}
		for _, p := range prices {
			if *p.dst, err = strconv.ParseFloat(p.text, 64); err != nil {
				return nil, fmt.Errorf("time_series price %q on %s: %w", p.text, row.Datetime, err)
			}
		}
		candles = append(candles, c)
	}
	return candles, nil
}
