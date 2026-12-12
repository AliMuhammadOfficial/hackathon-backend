package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const workerTestWait = 5 * time.Second

// workerMsg is one client message the fake server received.
type workerMsg struct {
	conn    int // 1 for the first connection, 2 for the second...
	action  string
	symbols []string
}

// workerFake is a Twelve Data stand-in: it records what clients send and
// pushes the frames a test queues.
type workerFake struct {
	url   string
	conns atomic.Int32
	send  chan string   // frames for the current connection
	drop  chan struct{} // closes the current connection
	stop  chan struct{}

	mu   sync.Mutex
	msgs []workerMsg
	keys []string
}

func newWorkerFake(t *testing.T) *workerFake {
	t.Helper()
	f := &workerFake{send: make(chan string, 64), drop: make(chan struct{}), stop: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		close(f.stop)
		srv.Close()
	})
	f.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return f
}

func (f *workerFake) serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	n := int(f.conns.Add(1))
	f.mu.Lock()
	f.keys = append(f.keys, r.Header.Get("X-TD-APIKEY"))
	f.mu.Unlock()

	ctx := r.Context()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var in struct {
				Action string `json:"action"`
				Params struct {
					Symbols string `json:"symbols"`
				} `json:"params"`
			}
			if json.Unmarshal(data, &in) != nil {
				return
			}
			m := workerMsg{conn: n, action: in.Action}
			if in.Params.Symbols != "" {
				m.symbols = strings.Split(in.Params.Symbols, ",")
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, m)
			f.mu.Unlock()
		}
	}()
	for {
		select {
		case <-readDone:
			return
		case <-f.drop:
			return
		case <-f.stop:
			return
		case frame := <-f.send:
			if c.Write(ctx, websocket.MessageText, []byte(frame)) != nil {
				return
			}
		}
	}
}

// messages returns the recorded messages of one action, in order.
func (f *workerFake) messages(action string) []workerMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []workerMsg
	for _, m := range f.msgs {
		if m.action == action {
			out = append(out, m)
		}
	}
	return out
}

// symbolsOf lists the symbols of the matching messages, in order.
func (f *workerFake) symbolsOf(action string, conn int) []string {
	var out []string
	for _, m := range f.messages(action) {
		if conn == 0 || m.conn == conn {
			out = append(out, m.symbols...)
		}
	}
	return out
}

func workerWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(workerTestWait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func workerPriceFrame(symbol string, price float64, ts int64) string {
	return fmt.Sprintf(`{"event":"price","symbol":%q,"timestamp":%d,"price":%v}`, symbol, ts, price)
}

// startWorker runs a worker with short intervals against f and stops it when
// the test ends. It returns the worker and a function that stops it and
// returns Run's error.
func startWorker(t *testing.T, f *workerFake, maxSymbols int, process func(context.Context, []Tick) error) (*Worker, func() error) {
	t.Helper()
	w := NewWorker(slog.New(slog.NewTextHandler(io.Discard, nil)), f.url, "test-key", maxSymbols, process)
	w.flushEvery = 20 * time.Millisecond
	w.heartbeatEvery = time.Hour
	w.backoffMin = 10 * time.Millisecond
	w.backoffMax = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	var once sync.Once
	var runErr error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case runErr = <-done:
			case <-time.After(workerTestWait):
				t.Error("Run did not return after cancel")
			}
		})
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	return w, stop
}

func discardTicks(context.Context, []Tick) error { return nil }

func TestWorkerResubscribesEverythingAfterDrop(t *testing.T) {
	f := newWorkerFake(t)
	w, _ := startWorker(t, f, 10, discardTicks)
	w.Watch("EUR/USD", "BTC/USD")

	workerWaitFor(t, "first subscribe", func() bool { return len(f.symbolsOf("subscribe", 1)) == 2 })
	f.drop <- struct{}{}
	workerWaitFor(t, "full resubscribe", func() bool { return len(f.symbolsOf("subscribe", 2)) == 2 })

	if got := f.symbolsOf("subscribe", 2); !slices.Equal(got, []string{"BTC/USD", "EUR/USD"}) {
		t.Fatalf("resubscribed %v", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys[0] != "test-key" {
		t.Fatalf("key header = %q", f.keys[0])
	}
}

func TestWorkerBatchesABurstOfWatches(t *testing.T) {
	f := newWorkerFake(t)
	w, _ := startWorker(t, f, 500, discardTicks)
	workerWaitFor(t, "connection", func() bool { return w.Stats().Connected })

	const burst = 300
	for i := range burst {
		w.Watch(fmt.Sprintf("S%03d", i))
	}
	workerWaitFor(t, "all symbols subscribed", func() bool { return len(f.symbolsOf("subscribe", 0)) >= burst })

	if n := len(f.messages("subscribe")); n >= 10 {
		t.Fatalf("%d subscribe messages for one burst", n)
	}
	got := f.symbolsOf("subscribe", 0)
	slices.Sort(got)
	if len(slices.Compact(got)) != burst {
		t.Fatalf("a symbol was subscribed twice: %d sent, %d distinct", len(got), len(slices.Compact(got)))
	}
}

func TestWorkerEvictsANeverTickedSymbolWhenFull(t *testing.T) {
	f := newWorkerFake(t)
	const max = 500
	w, _ := startWorker(t, f, max, discardTicks)
	for i := range max {
		w.Watch(fmt.Sprintf("S%03d", i))
	}
	workerWaitFor(t, "500 subscribed", func() bool { return len(f.symbolsOf("subscribe", 0)) == max })

	w.Watch("NEW")
	workerWaitFor(t, "NEW subscribed", func() bool { return slices.Contains(f.symbolsOf("subscribe", 0), "NEW") })

	if got := len(f.symbolsOf("unsubscribe", 0)); got != 1 {
		t.Fatalf("%d symbols unsubscribed, want the one that gave up its slot", got)
	}
	if s := w.Stats(); s.Symbols != max || s.Waiting != 1 {
		t.Fatalf("stats = %+v, want %d subscribed and 1 waiting", s, max)
	}
}

func TestWorkerKeepsTickingSymbolsUntilStale(t *testing.T) {
	f := newWorkerFake(t)
	w, _ := startWorker(t, f, 2, discardTicks)
	w.staleAfter = 200 * time.Millisecond
	w.Watch("A", "B")
	workerWaitFor(t, "subscribed", func() bool { return len(f.symbolsOf("subscribe", 0)) == 2 })
	f.send <- workerPriceFrame("A", 1, 1)
	f.send <- workerPriceFrame("B", 1, 1)
	workerWaitFor(t, "ticks", func() bool { return w.Stats().TicksPerSecond > 0 })

	w.Watch("C") // both slots ticked a moment ago: nothing can be freed
	if s := w.Stats(); s.Symbols != 2 || s.Waiting != 1 {
		t.Fatalf("stats = %+v, want C waiting", s)
	}

	time.Sleep(2 * w.staleAfter)
	w.Watch("D") // A and B are stale now: the one silent longest gives way
	workerWaitFor(t, "D subscribed", func() bool { return slices.Contains(f.symbolsOf("subscribe", 0), "D") })
	if s := w.Stats(); s.Symbols != 2 || s.Waiting != 2 {
		t.Fatalf("stats = %+v, want C and the evicted symbol waiting", s)
	}
}

func TestWorkerUnwatchToZeroUnsubscribes(t *testing.T) {
	f := newWorkerFake(t)
	w, _ := startWorker(t, f, 10, discardTicks)
	w.Watch("EUR/USD", "EUR/USD")
	workerWaitFor(t, "subscribed", func() bool { return len(f.symbolsOf("subscribe", 0)) == 1 })

	w.Unwatch("EUR/USD")
	time.Sleep(100 * time.Millisecond)
	if n := len(f.messages("unsubscribe")); n != 0 {
		t.Fatalf("unsubscribed with one rule left")
	}
	w.Unwatch("EUR/USD")
	workerWaitFor(t, "unsubscribe", func() bool { return len(f.symbolsOf("unsubscribe", 0)) == 1 })
	if s := w.Stats(); s.Symbols != 0 || s.Waiting != 0 {
		t.Fatalf("stats = %+v", s)
	}
}

func TestWorkerNeverSubscribesEvalSymbols(t *testing.T) {
	f := newWorkerFake(t)
	w, _ := startWorker(t, f, 10, discardTicks)
	w.Watch("EVAL:X", "BTC/USD")
	workerWaitFor(t, "subscribe", func() bool { return len(f.symbolsOf("subscribe", 0)) >= 1 })
	time.Sleep(100 * time.Millisecond)

	if got := f.symbolsOf("subscribe", 0); !slices.Equal(got, []string{"BTC/USD"}) {
		t.Fatalf("subscribed %v", got)
	}
}

func TestWorkerDeliversTicksWithNanosecondTime(t *testing.T) {
	f := newWorkerFake(t)
	got := make(chan Tick, 1)
	w, _ := startWorker(t, f, 10, func(_ context.Context, ticks []Tick) error {
		for _, tk := range ticks {
			select {
			case got <- tk:
			default:
			}
		}
		return nil
	})
	w.Watch("BTC/USD")
	f.send <- `{"event":"subscribe-status","status":"ok","success":null,"fails":null}`
	f.send <- `{"event":"heartbeat","status":"ok"}`
	f.send <- workerPriceFrame("BTC/USD", 98000.5, 1765531200)

	select {
	case tk := <-got:
		if tk != (Tick{Symbol: "BTC/USD", Price: 98000.5, Time: 1765531200 * int64(time.Second)}) {
			t.Fatalf("tick = %+v", tk)
		}
	case <-time.After(workerTestWait):
		t.Fatal("no tick reached process")
	}
}

func TestWorkerProcessErrorEndsRun(t *testing.T) {
	f := newWorkerFake(t)
	boom := errors.New("engine down")
	w := NewWorker(slog.New(slog.NewTextHandler(io.Discard, nil)), f.url, "k", 10, func(context.Context, []Tick) error { return boom })
	w.flushEvery = 20 * time.Millisecond
	w.Watch("BTC/USD")
	f.send <- workerPriceFrame("BTC/USD", 1, 1)

	done := make(chan error, 1)
	go func() { done <- w.Run(context.Background()) }()
	select {
	case err := <-done:
		if !errors.Is(err, boom) {
			t.Fatalf("Run returned %v, want %v", err, boom)
		}
	case <-time.After(workerTestWait):
		t.Fatal("Run did not end on a process error")
	}
}

func TestWorkerRunReturnsNilAfterCancel(t *testing.T) {
	f := newWorkerFake(t)
	w, stop := startWorker(t, f, 10, discardTicks)
	workerWaitFor(t, "connection", func() bool { return w.Stats().Connected })

	if err := stop(); err != nil {
		t.Fatalf("Run returned %v after cancel", err)
	}
	if w.Stats().Connected {
		t.Fatal("still marked connected after Run returned")
	}
}

func TestWorkerReconnectsWhenNothingArrives(t *testing.T) {
	f := newWorkerFake(t)
	w := NewWorker(slog.New(slog.NewTextHandler(io.Discard, nil)), f.url, "k", 10, discardTicks)
	w.silence = 100 * time.Millisecond
	w.heartbeatEvery = time.Hour
	w.backoffMin, w.backoffMax = 10*time.Millisecond, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run after cancel: %v", err)
		}
	}()

	workerWaitFor(t, "second connection", func() bool { return f.conns.Load() >= 2 })
}

func TestWorkerMessageBudgetKeepsAReserveForHeartbeats(t *testing.T) {
	w := NewWorker(slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", 1, discardTicks)
	var changes int
	for w.takeMessages(1, w.msgReserve) {
		changes++
	}
	if changes != w.msgLimit-w.msgReserve {
		t.Fatalf("%d subscription messages fit, want %d", changes, w.msgLimit-w.msgReserve)
	}
	if !w.takeMessages(1, 0) {
		t.Fatal("heartbeat refused though the reserve is free")
	}
}
