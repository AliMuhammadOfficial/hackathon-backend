package stream

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"alertengine/app/alert"
	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

// maxSkew is how far a tick's time may be ahead of the server clock and
// still be taken for a live tick seen by a slow clock. A tick further ahead
// carries synthetic time (POST /eval/ticks) and says nothing about now.
const maxSkew = 5 * time.Second

// maxSymbols bounds the symbols whose last tick the engine keeps. A symbol
// that a rule watches is always kept. Past the bound, a symbol that no rule
// watches is not: POST /eval/ticks is public and must not grow the engine
// for ever. Such a symbol loses only its order check across requests.
const maxSymbols = 100_000

// slowBatch is the processing time above which a batch is worth a warning.
const slowBatch = 100 * time.Millisecond

// saveTimeout bounds the transaction of one batch. It runs with the engine
// mutex held, so a database that stopped answering must end in a failed save,
// and so in a restart, rather than in an engine that waits forever.
const saveTimeout = 10 * time.Second

// OrderError reports a tick that is older than the previous tick of its
// symbol. Its text is the reason the client gets.
type OrderError struct {
	Index    int // position of the tick in the batch
	Symbol   string
	Time     int64 // of the tick, unix nanoseconds
	Previous int64 // of the symbol's previous tick
}

func (e *OrderError) Error() string {
	return fmt.Sprintf("ticks[%d]: %s timestamp %s is before the previous tick of that symbol, %s",
		e.Index, e.Symbol, formatTime(e.Time), formatTime(e.Previous))
}

// stateKey names the state of one rule for one of its symbols.
type stateKey struct {
	ruleID, symbol string
}

// symbolState is the last tick of a symbol: what the next tick is ordered
// against and crosses from.
type symbolState struct {
	Time  int64
	Price float64
}

// Service is the stream engine. Every tick enters through Process, whether
// it came from the WebSocket or from POST /eval/ticks.
type Service struct {
	logger *slog.Logger
	db     *sql.DB
	alerts *alert.Repository
	now    func() time.Time

	// history is where the candles of live symbols come from when an
	// indicator starts; nil turns that off. warmQueue feeds Run.
	history   *twelvedata.Client
	warmQueue chan warmKey

	// index holds the engine mutex, which guards everything below.
	index        *rule.Index
	active       map[stateKey]bool          // the (rule, symbol) pairs whose condition held at their last evaluation
	symbols      map[string]*symbolState    // every symbol that has ticked and is still watched
	symbolLimit  int                        // maxSymbols; a field so that a test can lower it
	series       map[string]*symbolSeries   // candles and indicators, for the symbols whose rules read any
	indicatorOps map[string][]*rule.Operand // the indicator operands of each rule that has any
	loaded       bool                       // Load has run: a new indicator fetches its history at once

	failed   chan struct{} // closed when a batch could not be saved
	failOnce sync.Once
	failure  error // why; set before failed is closed
}

// NewService returns the stream engine over the rules in index. history
// gives the indicators of live symbols their candle history; with nil they
// stay cold. Register Watch and Forget as the rule hooks, then call Load
// before the first Process.
func NewService(logger *slog.Logger, db *sql.DB, index *rule.Index, alerts *alert.Repository, history *twelvedata.Client) *Service {
	return &Service{
		logger:       logger,
		db:           db,
		alerts:       alerts,
		now:          time.Now,
		history:      history,
		warmQueue:    make(chan warmKey, warmupQueue),
		index:        index,
		active:       make(map[stateKey]bool),
		symbols:      make(map[string]*symbolState),
		symbolLimit:  maxSymbols,
		series:       make(map[string]*symbolSeries),
		indicatorOps: make(map[string][]*rule.Operand),
		failed:       make(chan struct{}),
	}
}

// Load reads the state the engine saved before it stopped, so that a rule
// that had fired does not fire again and the next tick crosses from the last
// one. Call it once, after the rules are in the index.
func (s *Service) Load(ctx context.Context) error {
	active, err := loadActive(ctx, s.db)
	if err != nil {
		return err
	}
	symbols, states, err := loadSymbols(ctx, s.db)
	if err != nil {
		return err
	}

	s.index.Lock()
	defer s.index.Unlock()
	for symbol := range symbols {
		if !s.watched(symbol) {
			delete(symbols, symbol) // its last rule was deleted: that price is stale
		}
	}
	for symbol, ss := range s.series {
		if len(states[symbol]) == 0 {
			continue // the symbol has not ticked yet
		}
		for _, err := range ss.restore(states[symbol]) {
			s.logger.Warn("indicator state not restored; it starts again", "symbol", symbol, "error", err.Error())
		}
	}
	s.active, s.symbols, s.loaded = active, symbols, true
	return nil
}

// Failed is closed when the engine could not save a batch. Its memory is
// then ahead of the database, so it refuses every further batch and the
// process must exit: the next start rebuilds the state from the database.
func (s *Service) Failed() <-chan struct{} { return s.failed }

// Watch gives a stream rule the indicators it reads, one per symbol, and
// asks for the history of those that are new on a live symbol. It is the
// rule service's create hook, so the engine mutex is held and it must not
// wait for anything.
func (s *Service) Watch(r *rule.Rule) {
	if r.Kind != rule.KindStream {
		return
	}
	var ops []*rule.Operand
	for _, o := range r.Root.Operands() {
		if o.Kind == rule.OperandIndicator {
			ops = append(ops, o)
		}
	}
	if len(ops) == 0 {
		return
	}
	s.indicatorOps[r.ID] = ops
	for _, symbol := range r.Symbols {
		ss := s.series[symbol]
		if ss == nil {
			ss = newSymbolSeries()
			s.series[symbol] = ss
		}
		for _, o := range ops {
			cold, err := ss.bind(o, !twelvedata.IsEval(symbol))
			if err != nil {
				// The parser accepted this operand, so this is a bug; the
				// operand stays without a value and its comparisons are false.
				s.logger.Error("indicator not built", "rule_id", r.ID, "operand", o.Key(), "error", err.Error())
				continue
			}
			if cold && s.loaded {
				s.queueWarm(warmKey{symbol, o.Indicator.Interval}, ss.byInterval[o.Indicator.Interval])
			}
		}
	}
}

// Forget drops what the engine remembers about a deleted rule. It is the
// rule service's delete hook, so the engine mutex is held and the rule is
// already out of the index.
func (s *Service) Forget(r *rule.Rule) {
	if r.Kind != rule.KindStream {
		return // a daily rule never watched a tick
	}
	ops := s.indicatorOps[r.ID]
	delete(s.indicatorOps, r.ID)
	for _, symbol := range r.Symbols {
		delete(s.active, stateKey{r.ID, symbol})
		if ss := s.series[symbol]; ss != nil {
			for _, o := range ops {
				ss.unbind(o)
			}
			if len(ss.byInterval) == 0 {
				delete(s.series, symbol)
			}
		}
		// The last tick belongs to the rules that watched it: a later rule
		// must not cross from that price. The rule's delete removed the
		// symbol's row in the same transaction.
		if len(s.index.ForSymbol(symbol)) == 0 {
			delete(s.symbols, symbol)
		}
	}
}

// waits reports whether the rule reads an indicator of this symbol that is
// still cold. Such a rule is not evaluated: its state must not flip on a
// value the engine simply does not know yet.
func (s *Service) waits(r *rule.Rule, ss *symbolSeries) bool {
	for _, o := range s.indicatorOps[r.ID] {
		if li := ss.byOperand[o]; li != nil && li.cold {
			return true
		}
	}
	return false
}

// watched reports whether the engine takes ticks of symbol: always for an
// eval symbol, whose ticks must stay in order even before its first rule, and
// for a live symbol while a rule watches it. The engine mutex is held.
func (s *Service) watched(symbol string) bool {
	return twelvedata.IsEval(symbol) || len(s.index.ForSymbol(symbol)) > 0
}

// Process is the only way ticks enter the engine. It evaluates each tick, in
// order, against the stream rules of its symbol, and saves the alerts, the
// rule states and the last ticks in one transaction before it returns.
//
// A batch is applied whole or not at all: with RejectOlder, a tick older
// than the previous tick of its symbol refuses the batch with an *OrderError
// before anything changes. Any other error means the batch could not be
// saved; see Failed.
func (s *Service) Process(ctx context.Context, ticks []Tick, older OlderPolicy) error {
	if len(ticks) == 0 {
		return nil
	}
	start := time.Now()

	s.index.Lock()
	defer s.index.Unlock()
	select {
	case <-s.failed:
		return fmt.Errorf("the engine is stopping: %w", s.failure)
	default:
	}
	if older == RejectOlder {
		if err := s.checkOrder(ticks); err != nil {
			return err
		}
	}

	now := s.now().UnixNano()
	detected := now // detection time of the alerts so far: see detectedAt
	var fired []alert.Alert
	changed := make(map[stateKey]bool)       // rule states this batch changed
	touched := make(map[string]*symbolState) // symbols this batch ticked
	for _, t := range ticks {
		if !s.watched(t.Symbol) {
			continue // a live symbol on its way out: its unsubscribe has not landed yet
		}
		last := s.symbols[t.Symbol]
		if last != nil && t.Time < last.Time {
			continue // SkipOlder; a RejectOlder batch has none
		}
		rules := s.index.ForSymbol(t.Symbol)
		if last == nil && len(rules) == 0 && len(s.symbols) >= s.symbolLimit {
			continue // no rule watches it and the table is full: see maxSymbols
		}
		// Candles first: the tick that opens a new candle closes the one
		// before it, and is evaluated with the indicators that include it.
		ss := s.series[t.Symbol]
		if ss != nil {
			ss.advance(last, t.Time)
		}
		src := &tickSource{price: t.Price, series: ss}
		if last != nil {
			src.prev, src.hasPrev = last.Price, true
		} else {
			last = &symbolState{}
			s.symbols[t.Symbol] = last
		}

		for _, r := range rules {
			if ss != nil && s.waits(r, ss) {
				continue
			}
			key := stateKey{r.ID, t.Symbol}
			was := s.active[key]
			fire, active := rule.Transition(was, rule.Evaluate(r.Root, src))
			if active != was {
				if active {
					s.active[key] = true
				} else {
					delete(s.active, key)
				}
				changed[key] = active
			}
			if fire {
				// Detection never runs backwards within a batch, so that its
				// alerts list in the order they fired.
				detected = max(detected, detectedAt(now, t.Time))
				fired = append(fired, alert.Alert{
					ID:          rand.Text(),
					UserID:      r.UserID,
					RuleID:      r.ID,
					Symbol:      t.Symbol,
					TriggeredAt: t.Time,
					DetectedAt:  detected,
					Values:      rule.Values(r.Root, src),
				})
			}
		}
		last.Time, last.Price = t.Time, t.Price
		touched[t.Symbol] = last
	}

	if err := s.save(ctx, fired, changed, touched); err != nil {
		s.failOnce.Do(func() {
			s.failure = err
			close(s.failed)
		})
		return fmt.Errorf("save the batch: %w", err)
	}
	if took := time.Since(start); took > slowBatch {
		s.logger.Warn("slow tick batch", "ticks", len(ticks), "alerts", len(fired), "duration_ms", took.Milliseconds())
	}
	return nil
}

// checkOrder finds the first tick that is older than the previous tick of
// its symbol, in the batch or before it. It changes nothing.
func (s *Service) checkOrder(ticks []Tick) error {
	latest := make(map[string]int64)
	for i, t := range ticks {
		previous, ticked := latest[t.Symbol]
		if !ticked {
			if last := s.symbols[t.Symbol]; last != nil {
				previous, ticked = last.Time, true
			}
		}
		// A tick with the same time as the previous one is in order: live
		// ticks are stamped by the minute.
		if ticked && t.Time < previous {
			return &OrderError{Index: i, Symbol: t.Symbol, Time: t.Time, Previous: previous}
		}
		latest[t.Symbol] = t.Time
	}
	return nil
}

// save commits everything a batch produced in one transaction: an alert and
// the state change that caused it are stored together or not at all, which
// is what keeps an alert exactly-once across a kill -9.
func (s *Service) save(ctx context.Context, fired []alert.Alert, changed map[stateKey]bool, touched map[string]*symbolState) error {
	if len(touched) == 0 {
		return nil // every tick was skipped
	}
	// The batch has passed validation and memory has changed: it commits
	// whatever happens to the client that sent it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing once the transaction is committed

	if err := s.alerts.Insert(ctx, tx, fired); err != nil {
		return err
	}
	if err := saveActive(ctx, tx, changed); err != nil {
		return err
	}
	if err := saveSymbols(ctx, tx, touched); err != nil {
		return err
	}
	// Indicator state changes only when a candle closes, so most batches
	// write none.
	states := make(map[string]string)
	for symbol := range touched {
		if ss := s.series[symbol]; ss != nil && ss.dirty {
			state, err := ss.snapshot()
			if err != nil {
				return err
			}
			states[symbol], ss.dirty = state, false
		}
	}
	if err := saveStates(ctx, tx, states); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// detectedAt is the server clock at detection. A live tick can be stamped
// slightly ahead of a slow clock; detection is then moved up to the tick, so
// that an alert is never detected before it was triggered.
func detectedAt(now, tick int64) int64 {
	if ahead := tick - now; ahead > 0 && ahead < int64(maxSkew) {
		return tick
	}
	return now
}

// tickSource is the rule.Source of one tick of one symbol.
type tickSource struct {
	price   float64
	prev    float64 // the symbol's previous tick
	hasPrev bool
	series  *symbolSeries // the symbol's indicators; nil when no rule reads any
}

// Value is the tick's price, or an indicator on the candles closed so far.
// A field has no value on the stream.
func (s *tickSource) Value(o *rule.Operand) (float64, bool) {
	switch o.Kind {
	case rule.OperandPrice:
		return s.price, true
	case rule.OperandIndicator:
		if li := s.indicator(o); li != nil {
			return li.ind.Value(o.Indicator.Output)
		}
	}
	return 0, false
}

// Prev is the operand's value at the symbol's previous tick, if it had one.
func (s *tickSource) Prev(o *rule.Operand) (float64, bool) {
	switch o.Kind {
	case rule.OperandPrice:
		return s.prev, s.hasPrev
	case rule.OperandIndicator:
		if li := s.indicator(o); li != nil {
			return li.previous(o.Indicator.Output)
		}
	}
	return 0, false
}

func (s *tickSource) indicator(o *rule.Operand) *liveIndicator {
	if s.series == nil {
		return nil
	}
	return s.series.byOperand[o]
}

func formatTime(ns int64) string {
	return time.Unix(0, ns).UTC().Format(httpx.TimeLayout)
}
