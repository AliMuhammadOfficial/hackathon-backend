package stream

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"alertengine/app/twelvedata"
)

const (
	// workerQueue bounds the channel between reader and processor; when it is
	// full the reader waits, so a slow engine slows the socket down instead of
	// losing ticks.
	workerQueue = 2000
	// workerBatch is the most ticks handed to process at once.
	workerBatch = 500

	workerFlushEvery     = time.Second
	workerHeartbeatEvery = 10 * time.Second
	workerSilence        = 30 * time.Second
	workerBackoffMin     = time.Second
	workerBackoffMax     = 30 * time.Second
	// workerStaleAfter is how long a symbol must be silent before its slot
	// may go to a new symbol.
	workerStaleAfter = 10 * time.Minute

	// The server allows 100 client messages a minute. Subscription changes
	// stop short of that so that heartbeats always fit.
	workerMsgWindow  = time.Minute
	workerMsgLimit   = 100
	workerMsgReserve = 10

	workerRateWindow = 10 * time.Second // span of Stats.TicksPerSecond
)

// WorkerStats is what /stats shows about the live subscription.
type WorkerStats struct {
	Connected      bool
	Symbols        int     // symbols holding a subscription slot
	Waiting        int     // symbols wanted by a rule but without a free slot
	TicksPerSecond float64 // over the last 10 seconds
}

// workerSlot is one subscribed symbol.
type workerSlot struct {
	since time.Time // when it got the slot
	last  time.Time // its last tick; zero if it never ticked
}

// workerBucket counts the ticks of one second.
type workerBucket struct {
	second int64
	count  int
}

// Worker keeps one Twelve Data socket subscribed to the symbols that stream
// rules watch, and feeds the ticks to process.
type Worker struct {
	logger     *slog.Logger
	url, key   string
	maxSymbols int
	process    func(ctx context.Context, ticks []Tick) error
	onConnect  func() // called each time the socket connects; may be nil

	flushEvery, heartbeatEvery, silence time.Duration
	backoffMin, backoffMax, staleAfter  time.Duration
	msgWindow                           time.Duration
	msgLimit, msgReserve                int

	mu        sync.Mutex
	refs      map[string]int // symbol -> rules watching it, slot or not
	slots     map[string]*workerSlot
	connected bool
	buckets   [workerRateWindow / time.Second]workerBucket

	sentAt []time.Time // client messages in the window; used by one session at a time
}

// NewWorker returns the worker; process receives every batch of live ticks.
func NewWorker(logger *slog.Logger, url, key string, maxSymbols int, process func(ctx context.Context, ticks []Tick) error) *Worker {
	return &Worker{
		logger:         logger,
		url:            url,
		key:            key,
		maxSymbols:     maxSymbols,
		process:        process,
		flushEvery:     workerFlushEvery,
		heartbeatEvery: workerHeartbeatEvery,
		silence:        workerSilence,
		backoffMin:     workerBackoffMin,
		backoffMax:     workerBackoffMax,
		staleAfter:     workerStaleAfter,
		msgWindow:      workerMsgWindow,
		msgLimit:       workerMsgLimit,
		msgReserve:     workerMsgReserve,
		refs:           map[string]int{},
		slots:          map[string]*workerSlot{},
	}
}

// OnConnect registers f to be called each time the socket connects, the
// first time included: candles closed while it was not connected, so the
// engine fetches the history of its live indicators again. Call it before Run.
func (w *Worker) OnConnect(f func()) { w.onConnect = f }

// Watch counts one more rule on each symbol. A symbol that is new to the
// worker gets a slot, taking one from a symbol that never ticked or has been
// silent too long when all slots are used. It only touches memory, because the
// engine calls it with its mutex held; the next flush tells the server.
func (w *Worker) Watch(symbols ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for _, s := range symbols {
		if twelvedata.IsEval(s) {
			continue
		}
		w.refs[s]++
		if w.refs[s] > 1 {
			continue
		}
		if len(w.slots) >= w.maxSymbols {
			victim := w.victimLocked(now)
			if victim == "" {
				w.logger.Error("no subscription slot free for a new symbol", "symbol", s, "max_symbols", w.maxSymbols)
				continue
			}
			delete(w.slots, victim)
			w.logger.Warn("symbol lost its subscription slot", "symbol", victim, "replaced_by", s)
		}
		w.slots[s] = &workerSlot{since: now}
	}
}

// Unwatch counts one rule fewer on each symbol. At zero the symbol is dropped,
// the next flush unsubscribes it, and a waiting symbol takes its slot.
func (w *Worker) Unwatch(symbols ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for _, s := range symbols {
		if w.refs[s] == 0 {
			continue
		}
		if w.refs[s]--; w.refs[s] > 0 {
			continue
		}
		delete(w.refs, s)
		if _, ok := w.slots[s]; !ok {
			continue
		}
		delete(w.slots, s)
		for waiting := range w.refs {
			if _, ok := w.slots[waiting]; !ok {
				w.slots[waiting] = &workerSlot{since: now}
				break
			}
		}
	}
}

// victimLocked picks the symbol that gives up its slot: one that never
// ticked (the one that has waited longest), else the one silent longest if
// that is at least staleAfter. It returns "" when no slot can be freed.
func (w *Worker) victimLocked(now time.Time) string {
	var never, silent string
	var neverSince, silentLast time.Time
	for s, slot := range w.slots {
		switch {
		case slot.last.IsZero():
			if never == "" || slot.since.Before(neverSince) {
				never, neverSince = s, slot.since
			}
		case now.Sub(slot.last) >= w.staleAfter:
			if silent == "" || slot.last.Before(silentLast) {
				silent, silentLast = s, slot.last
			}
		}
	}
	if never != "" {
		return never
	}
	return silent
}

// Stats reports the state of the subscription.
func (w *Worker) Stats() WorkerStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	cutoff := time.Now().Unix() - int64(workerRateWindow/time.Second)
	var n int
	for _, b := range w.buckets {
		if b.second > cutoff {
			n += b.count
		}
	}
	return WorkerStats{
		Connected:      w.connected,
		Symbols:        len(w.slots),
		Waiting:        len(w.refs) - len(w.slots),
		TicksPerSecond: float64(n) / workerRateWindow.Seconds(),
	}
}

// Run connects, subscribes, reads and reconnects until ctx is done, then
// returns nil. If process fails the engine is going down and Run returns that
// error. Every goroutine it starts has ended when it returns.
func (w *Worker) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ticks := make(chan Tick, workerQueue)
	procErr := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := w.processLoop(runCtx, ticks); err != nil {
			procErr <- err
			cancel()
		}
	}()

	w.connectLoop(runCtx, ticks)
	cancel()
	wg.Wait()

	select {
	case err := <-procErr:
		return err
	default:
		return nil
	}
}

// processLoop hands whatever is queued, up to workerBatch ticks, to process.
// It waits for nothing but the first tick, so an idle engine adds no delay.
func (w *Worker) processLoop(ctx context.Context, ticks <-chan Tick) error {
	for {
		var batch []Tick
		select {
		case <-ctx.Done():
			return nil
		case t := <-ticks:
			batch = append(batch, t)
		}
		for len(batch) < workerBatch {
			select {
			case t := <-ticks:
				batch = append(batch, t)
				continue
			default:
			}
			break
		}
		if err := w.process(ctx, batch); err != nil {
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
	}
}

// connectLoop runs one session after another, waiting with backoff between
// them, until ctx is done.
func (w *Worker) connectLoop(ctx context.Context, ticks chan<- Tick) {
	backoff := w.backoffMin
	for ctx.Err() == nil {
		started := time.Now()
		err := w.session(ctx, ticks)
		if ctx.Err() != nil {
			return
		}
		// Only a session that held resets the wait: a server that accepts
		// and drops at once (a bad key, too many connections) is not hammered.
		if time.Since(started) > w.backoffMax {
			backoff = w.backoffMin
		}
		w.logger.Warn("price socket closed, reconnecting", "error", err, "wait", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, w.backoffMax)
	}
}

// session is one connection: a writer goroutine keeps the subscription and
// the heartbeat going while this goroutine reads.
func (w *Worker) session(ctx context.Context, ticks chan<- Tick) error {
	conn, err := twelvedata.DialWS(ctx, w.url, w.key)
	if err != nil {
		return err
	}
	sctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		_ = conn.Close()
		wg.Wait()
		w.setConnected(false)
	}()
	w.setConnected(true)
	w.logger.Info("price socket connected")
	if w.onConnect != nil {
		w.onConnect()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := w.maintain(sctx, conn); err != nil && sctx.Err() == nil {
			w.logger.Warn("price socket write failed", "error", err)
		}
		cancel()
	}()

	return w.readLoop(sctx, conn, ticks)
}

// readLoop turns frames into ticks. A Read that stays silent for w.silence
// ends in an error, which makes the caller reconnect. The timeout covers only
// the read, so a full queue never looks like a dead socket.
func (w *Worker) readLoop(ctx context.Context, conn *twelvedata.WSConn, ticks chan<- Tick) error {
	for {
		rctx, cancel := context.WithTimeout(ctx, w.silence)
		ev, err := conn.Read(rctx)
		cancel()
		if errors.Is(err, twelvedata.ErrBadFrame) {
			w.logger.Warn("price frame skipped", "error", err)
			continue
		}
		if err != nil {
			return err
		}
		switch ev.Event {
		case "price":
			if ev.Symbol == "" || ev.Price <= 0 || ev.Timestamp <= 0 {
				continue // a field is missing: a price of zero would fire rules
			}
			t := Tick{Symbol: ev.Symbol, Price: ev.Price, Time: ev.Timestamp * int64(time.Second)}
			w.noteTick(t.Symbol)
			select {
			case ticks <- t:
			case <-ctx.Done():
				return ctx.Err()
			}
		case "subscribe-status", "unsubscribe-status":
			for _, f := range ev.Fails {
				w.logger.Warn("symbol refused by the price socket", "symbol", f.Symbol, "event", ev.Event)
			}
		}
	}
}

// maintain sends the difference between wanted and subscribed once per
// flush interval, and the heartbeat. sent is what this connection has
// subscribed, so a fresh connection starts empty and resubscribes everything.
func (w *Worker) maintain(ctx context.Context, conn *twelvedata.WSConn) error {
	flush := time.NewTicker(w.flushEvery)
	defer flush.Stop()
	beat := time.NewTicker(w.heartbeatEvery)
	defer beat.Stop()
	sent := map[string]struct{}{}

	if err := w.flush(ctx, conn, sent); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-flush.C:
			if err := w.flush(ctx, conn, sent); err != nil {
				return err
			}
		case <-beat.C:
			if !w.takeMessages(1, 0) {
				continue
			}
			if err := conn.Heartbeat(ctx); err != nil {
				return err
			}
		}
	}
}

// flush brings the server in line with the slots: one unsubscribe and one
// subscribe message at most, never a symbol the server already has.
func (w *Worker) flush(ctx context.Context, conn *twelvedata.WSConn, sent map[string]struct{}) error {
	var add, drop []string
	w.mu.Lock()
	for s := range w.slots {
		if _, ok := sent[s]; !ok {
			add = append(add, s)
		}
	}
	for s := range sent {
		if _, ok := w.slots[s]; !ok {
			drop = append(drop, s)
		}
	}
	w.mu.Unlock()
	slices.Sort(add)
	slices.Sort(drop)

	messages := 0
	for _, l := range [][]string{drop, add} {
		if len(l) > 0 {
			messages++
		}
	}
	if messages == 0 || !w.takeMessages(messages, w.msgReserve) {
		return nil // try again at the next flush
	}
	if len(drop) > 0 {
		if err := conn.Unsubscribe(ctx, drop); err != nil {
			return err
		}
		for _, s := range drop {
			delete(sent, s)
		}
	}
	if len(add) > 0 {
		if err := conn.Subscribe(ctx, add); err != nil {
			return err
		}
		for _, s := range add {
			sent[s] = struct{}{}
		}
	}
	return nil
}

// takeMessages books n client messages against the per-minute limit, keeping
// reserve of them free for the heartbeat. It reports whether they fit.
func (w *Worker) takeMessages(n, reserve int) bool {
	now := time.Now()
	w.sentAt = slices.DeleteFunc(w.sentAt, func(t time.Time) bool { return now.Sub(t) >= w.msgWindow })
	if len(w.sentAt)+n > w.msgLimit-reserve {
		return false
	}
	for range n {
		w.sentAt = append(w.sentAt, now)
	}
	return true
}

func (w *Worker) setConnected(v bool) {
	w.mu.Lock()
	w.connected = v
	w.mu.Unlock()
}

// noteTick records that symbol ticked now, for the eviction rule and the rate.
func (w *Worker) noteTick(symbol string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if slot, ok := w.slots[symbol]; ok {
		slot.last = now
	}
	sec := now.Unix()
	b := &w.buckets[sec%int64(len(w.buckets))]
	if b.second != sec {
		*b = workerBucket{second: sec}
	}
	b.count++
}
