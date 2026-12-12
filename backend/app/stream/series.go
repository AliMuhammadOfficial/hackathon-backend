package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"alertengine/app/indicator"
	"alertengine/app/rule"
)

const (
	// warmupCandles is how much history an indicator of a live symbol starts
	// from: measured against the API, RSI needs 250 candles to match it and
	// EMA 500.
	// shortcut: an indicator with a longer period has too little history
	// and stays without a value until ticks have built the rest; ask for
	// more rows (the API gives up to 5000) if such periods are used.
	warmupCandles = 1000
	// warmupWorkers is how many histories are fetched at once.
	warmupWorkers = 4
	// warmupQueue bounds the histories waiting to be fetched; what does not
	// fit is fetched later.
	warmupQueue = 4096
	// warmupRetry is the wait after a fetch that failed, or that found the
	// queue full; it doubles with every failure up to warmupRetryMax.
	warmupRetry    = 30 * time.Second
	warmupRetryMax = 15 * time.Minute
	// The API publishes a candle some twenty seconds after it closes. A
	// history that ends just before the last closed candle is fetched again
	// every catchUpEvery, at most catchUpTries times, before it is taken as
	// it is: a symbol that did not trade has no candle to wait for.
	catchUpEvery = 5 * time.Second
	catchUpTries = 8
	// catchUpWithin is how many candles before now a history must reach to
	// be worth waiting for; one that ends earlier is a closed market.
	catchUpWithin = 3
	// retryScan is how often Run looks for series whose fetch is due.
	retryScan = time.Second
	// maxRecent is how many of the candles that ticks closed a live series
	// keeps, to put on top of a history that ends before them.
	maxRecent = 16
)

// candle is a closed candle as far as the indicators care: they all work on
// the close.
//
// shortcut: candles start on multiples of their length in UTC, which is the
// API's grid for crypto and forex and for stocks up to 30min; the API starts
// a US stock's 1h candles on the half hour, so take the offset from the
// history when 1h indicators on stocks have to match it.
type candle struct {
	start int64 // unix nanoseconds
	close float64
}

// bucket returns the start of the candle of the given length that holds t.
func bucket(t int64, length time.Duration) int64 {
	return t - t%int64(length)
}

// liveIndicator is one indicator on one symbol's candles of one interval,
// shared by every rule operand that asks for it.
type liveIndicator struct {
	name    string
	params  map[string]string
	ind     indicator.Indicator
	outputs []string // the indicator's outputs; the first is its default
	refs    int      // operands bound to it
	// cold marks an indicator of a live symbol that has no history yet. Its
	// value is not missing, it is unknown, so the rules that read it are not
	// evaluated until the history arrives.
	cold   bool
	prev   []float64 // each output at the previous tick
	prevOK []bool
}

// remember keeps the current outputs as the values of the previous tick.
func (li *liveIndicator) remember() {
	for i, output := range li.outputs {
		li.prev[i], li.prevOK[i] = li.ind.Value(output)
	}
}

// previous returns an output as it was at the previous tick.
func (li *liveIndicator) previous(output string) (float64, bool) {
	i := 0
	if output != "" {
		i = slices.Index(li.outputs, output)
	}
	if i < 0 {
		return 0, false
	}
	return li.prev[i], li.prevOK[i]
}

// series is the candles of one symbol at one interval, and the indicators
// computed on them. The open candle is not stored: it is the symbol's last
// tick, and it closes when a tick of a later candle arrives.
type series struct {
	length     time.Duration
	fed        int64                     // start of the last candle the indicators have seen
	indicators map[string]*liveIndicator // by name and parameters

	// The rest is for a live symbol, whose indicators start from the API's
	// history.
	live     bool
	queued   bool     // a fetch is waiting in the queue
	fetching bool     // a fetch is on its way
	recent   []candle // the last candles that ticks closed, oldest first
	retryAt  int64    // when to fetch again, unix nanoseconds; 0 is never
	failures int      // fetches that failed in a row
	short    int      // fetches in a row whose history ended before the last closed candle
	// seed is the history's still-open candle. It closes like a candle of
	// our own if the symbol stays silent until the next candle starts.
	seed *candle
}

// close feeds a closed candle to the indicators, once: a candle the history
// or an earlier run already counted is left out.
func (sr *series) close(c candle) {
	if c.start <= sr.fed {
		return
	}
	sr.fed = c.start
	for _, li := range sr.indicators {
		li.ind.Update(c.close)
	}
	if !sr.live {
		return
	}
	if len(sr.recent) == maxRecent {
		sr.recent = sr.recent[:copy(sr.recent, sr.recent[1:])]
	}
	sr.recent = append(sr.recent, c)
}

// symbolSeries is the indicator side of one symbol.
type symbolSeries struct {
	byInterval map[string]*series
	byOperand  map[*rule.Operand]*liveIndicator
	dirty      bool // indicator state has changed since it was last saved
}

func newSymbolSeries() *symbolSeries {
	return &symbolSeries{byInterval: make(map[string]*series), byOperand: make(map[*rule.Operand]*liveIndicator)}
}

// indicatorID names an indicator within its series: its name and parameters.
// Two operands that differ only in the output they read share the indicator.
func indicatorID(ind *rule.Indicator) string {
	names := make([]string, 0, len(ind.Params))
	for name := range ind.Params {
		names = append(names, name)
	}
	sort.Strings(names)
	var id strings.Builder
	id.WriteString(ind.Name)
	for _, name := range names {
		id.WriteString("," + name + "=" + ind.Params[name])
	}
	return id.String()
}

// bind gives the operand its indicator, creating series and indicator when
// it is the first to ask. live says whether the symbol has a history to
// fetch. It reports whether the indicator is cold.
func (ss *symbolSeries) bind(o *rule.Operand, live bool) (cold bool, err error) {
	ind := o.Indicator
	length, ok := rule.StreamIntervals[ind.Interval]
	if !ok {
		return false, fmt.Errorf("no candles of interval %q on the stream", ind.Interval)
	}
	sr := ss.byInterval[ind.Interval]
	if sr == nil {
		sr = &series{length: length, fed: math.MinInt64, indicators: make(map[string]*liveIndicator), live: live}
		ss.byInterval[ind.Interval] = sr
	}
	id := indicatorID(ind)
	li := sr.indicators[id]
	if li == nil {
		built, err := indicator.New(ind.Name, ind.Params)
		if err != nil {
			return false, err
		}
		outputs := indicator.Outputs(ind.Name)
		li = &liveIndicator{
			name: ind.Name, params: ind.Params, ind: built, outputs: outputs, cold: live,
			prev: make([]float64, len(outputs)), prevOK: make([]bool, len(outputs)),
		}
		sr.indicators[id] = li
	}
	li.refs++
	ss.byOperand[o] = li
	return li.cold, nil
}

// unbind releases the operand's indicator; the last operand to leave takes
// the indicator, and then the series, with it.
//
// shortcut: the indicator's snapshot stays in symbol_state until the symbol
// is saved again, so an engine killed in between restores it into an
// indicator re-created meanwhile; rewrite the state in the rule's delete
// transaction if that window ever matters.
func (ss *symbolSeries) unbind(o *rule.Operand) {
	li := ss.byOperand[o]
	if li == nil {
		return
	}
	delete(ss.byOperand, o)
	if li.refs--; li.refs > 0 {
		return
	}
	sr := ss.byInterval[o.Indicator.Interval]
	delete(sr.indicators, indicatorID(o.Indicator))
	if len(sr.indicators) == 0 {
		delete(ss.byInterval, o.Indicator.Interval)
	}
	ss.dirty = true
}

// advance moves the symbol's candles to a tick at time now. Every indicator
// first remembers its value as that of the previous tick; then the candle
// that this tick closes, if any, is fed to the indicators of its interval.
// last is the symbol's previous tick, nil if it never ticked.
func (ss *symbolSeries) advance(last *symbolState, now int64) {
	for _, sr := range ss.byInterval {
		for _, li := range sr.indicators {
			li.remember()
		}
		open, has := candle{}, false
		if sr.seed != nil {
			open, has = *sr.seed, true
			sr.seed = nil // from here on the open candle is our own
		}
		if last != nil {
			if start := bucket(last.Time, sr.length); !has || start >= open.start {
				open, has = candle{start: start, close: last.Price}, true
			}
		}
		if has && open.start < bucket(now, sr.length) {
			before := sr.fed
			sr.close(open)
			ss.dirty = ss.dirty || sr.fed != before
		}
	}
}

// seriesSnapshot is what a series keeps in the database.
type seriesSnapshot struct {
	Fed        int64                      `json:"fed"`
	Indicators map[string]json.RawMessage `json:"indicators"`
}

// snapshot encodes the symbol's indicator state for symbol_state.state.
func (ss *symbolSeries) snapshot() (string, error) {
	all := make(map[string]seriesSnapshot, len(ss.byInterval))
	for interval, sr := range ss.byInterval {
		snap := seriesSnapshot{Fed: sr.fed, Indicators: make(map[string]json.RawMessage, len(sr.indicators))}
		for id, li := range sr.indicators {
			if li.cold {
				continue // nothing worth keeping yet
			}
			state, err := indicator.Snapshot(li.ind)
			if err != nil {
				return "", err
			}
			snap.Indicators[id] = state
		}
		all[interval] = snap
	}
	encoded, err := json.Marshal(map[string]any{"series": all})
	if err != nil {
		return "", fmt.Errorf("encode indicator state: %w", err)
	}
	return string(encoded), nil
}

// restore puts the indicators back where a snapshot left them. For an eval
// symbol that is the whole truth. For a live symbol it is a stopgap: candles
// closed while the engine was away, and the history fetched at the next
// connection replaces it. It returns the indicators it could not restore.
func (ss *symbolSeries) restore(raw []byte) []error {
	var stored struct {
		Series map[string]seriesSnapshot `json:"series"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return []error{fmt.Errorf("decode indicator state: %w", err)}
	}
	var failed []error
	for interval, snap := range stored.Series {
		sr := ss.byInterval[interval]
		if sr == nil {
			continue // no rule reads these candles any more
		}
		sr.fed = snap.Fed
		for id, state := range snap.Indicators {
			li := sr.indicators[id]
			if li == nil {
				continue
			}
			ind, err := indicator.Restore(li.name, li.params, state)
			if err != nil {
				failed = append(failed, fmt.Errorf("%s %s: %w", interval, id, err))
				continue
			}
			li.ind, li.cold = ind, false
		}
	}
	return failed
}

// warmKey names one series whose history is wanted.
type warmKey struct {
	symbol, interval string
}

// queueWarm asks for the history of one series, without waiting: it is
// called with the engine mutex held.
func (s *Service) queueWarm(key warmKey, sr *series) {
	if s.history == nil || sr.queued {
		return // one fetch serves every operand and rule that asked
	}
	sr.retryAt = 0
	select {
	case s.warmQueue <- key:
		sr.queued = true
	default: // full: Run comes back to it
		sr.retryAt = s.now().Add(warmupRetry).UnixNano()
	}
}

// Rewarm fetches the history of every live series again. The worker calls
// it whenever the socket connects, because candles closed while it was not.
func (s *Service) Rewarm() {
	s.index.Lock()
	defer s.index.Unlock()
	s.queueDue(func(*series) bool { return true })
}

// queueDue queues the live series that due picks. The engine mutex is held.
func (s *Service) queueDue(due func(*series) bool) {
	for symbol, ss := range s.series {
		for interval, sr := range ss.byInterval {
			if sr.live && due(sr) {
				s.queueWarm(warmKey{symbol, interval}, sr)
			}
		}
	}
}

// Run fetches the histories that Watch and Rewarm ask for, and those that
// are due again, until ctx is done. Rule creation never waits for it.
func (s *Service) Run(ctx context.Context) {
	done := make(chan struct{})
	for range warmupWorkers {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case <-ctx.Done():
					return
				case key := <-s.warmQueue:
					s.warm(ctx, key)
				}
			}
		}()
	}
	scan := time.NewTicker(retryScan)
	defer scan.Stop()
	for running := warmupWorkers; running > 0; {
		select {
		case <-done:
			running--
		case <-scan.C:
			s.index.Lock()
			now := s.now().UnixNano()
			s.queueDue(func(sr *series) bool { return sr.retryAt != 0 && sr.retryAt <= now })
			s.index.Unlock()
		}
	}
}

// warm fetches the history of one series and restarts each of its
// indicators on top of it.
func (s *Service) warm(ctx context.Context, key warmKey) {
	s.index.Lock()
	sr := s.seriesOf(key)
	if sr == nil {
		s.index.Unlock()
		return // the rules are gone
	}
	sr.queued = false
	if sr.fetching {
		s.index.Unlock()
		return // a fetch is already on its way
	}
	sr.fetching = true
	s.index.Unlock()

	history, err := s.fetchHistory(ctx, key)

	s.index.Lock()
	defer s.index.Unlock()
	if s.seriesOf(key) != sr {
		return // deleted meanwhile, and maybe created again: that one has its own fetch
	}
	sr.fetching = false
	now := s.now()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		sr.failures++
		wait := min(warmupRetry<<min(sr.failures-1, 10), warmupRetryMax)
		sr.retryAt = now.Add(wait).UnixNano()
		s.logger.Warn("indicator history not loaded; rules on it wait",
			"symbol", key.symbol, "interval", key.interval, "retry_in", wait.String(), "error", err.Error())
		return
	}
	sr.failures = 0

	// The newest row is the candle that is still open.
	var seed *candle
	if n := len(history); n > 0 && history[n-1].start+int64(sr.length) > now.UnixNano() {
		open := history[n-1] // a copy: the appends below reuse its slot
		seed, history = &open, history[:n-1]
	}
	fed := int64(math.MinInt64)
	if n := len(history); n > 0 {
		fed = history[n-1].start
	}
	// Candles that ticks closed after the history's last one come on top,
	// each once.
	for _, c := range sr.recent {
		if c.start > fed {
			history, fed = append(history, c), c.start
		}
	}
	// A history that stops one or two candles before the last closed one is
	// the API still publishing: what the series has stays as it is (a cold
	// indicator waits, a live one keeps its candles) and the fetch is
	// repeated in a moment.
	current := bucket(now.UnixNano(), sr.length)
	behind := (current - fed) / int64(sr.length) // 1 when the last closed candle is there
	if behind > 1 && behind <= catchUpWithin && sr.short < catchUpTries-1 {
		sr.short++
		sr.retryAt = now.Add(catchUpEvery).UnixNano()
		return
	}
	sr.short = 0

	for _, li := range sr.indicators {
		fresh, err := indicator.New(li.name, li.params)
		if err != nil {
			continue // it was built from these parameters before
		}
		for _, c := range history {
			fresh.Update(c.close)
		}
		li.ind, li.cold = fresh, false
	}
	sr.fed = fed
	if last := s.symbols[key.symbol]; seed != nil && (last == nil || bucket(last.Time, sr.length) < seed.start) {
		sr.seed = seed
	}
	s.series[key.symbol].dirty = true
}

// seriesOf returns the series named by key, or nil. The engine mutex is held.
func (s *Service) seriesOf(key warmKey) *series {
	ss := s.series[key.symbol]
	if ss == nil {
		return nil
	}
	return ss.byInterval[key.interval]
}

// fetchHistory reads the candles of a live symbol from the API, oldest
// first, through the credit gate.
func (s *Service) fetchHistory(ctx context.Context, key warmKey) ([]candle, error) {
	body, err := s.history.Get(ctx, "time_series", url.Values{
		"symbol":     {key.symbol},
		"interval":   {key.interval},
		"outputsize": {strconv.Itoa(warmupCandles)},
		"order":      {"asc"},
		"timezone":   {"UTC"}, // without it forex times come in Sydney time
	})
	if err != nil {
		return nil, err
	}
	var series struct {
		Values []struct {
			Datetime string `json:"datetime"`
			Close    string `json:"close"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &series); err != nil {
		return nil, fmt.Errorf("decode time_series: %w", err)
	}
	history := make([]candle, 0, len(series.Values))
	for _, row := range series.Values {
		at, err := time.ParseInLocation("2006-01-02 15:04:05", row.Datetime, time.UTC)
		if err != nil {
			return nil, fmt.Errorf("time_series datetime %q: %w", row.Datetime, err)
		}
		price, err := strconv.ParseFloat(row.Close, 64)
		if err != nil {
			return nil, fmt.Errorf("time_series close %q: %w", row.Close, err)
		}
		c := candle{start: at.UnixNano(), close: price}
		if n := len(history); n > 0 && c.start <= history[n-1].start {
			continue // out of order or repeated: counted once
		}
		history = append(history, c)
	}
	return history, nil
}
