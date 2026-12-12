package twelvedata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const wsTestTimeout = 5 * time.Second

// wsTestServer runs handle on every accepted socket and returns the ws URL.
func wsTestServer(t *testing.T, handle func(ctx context.Context, c *websocket.Conn, r *http.Request)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		handle(r.Context(), c, r)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestWSDialSendsKeyInHeaderOnly(t *testing.T) {
	const key = "secret-key"
	got := make(chan string, 1)
	url := wsTestServer(t, func(_ context.Context, _ *websocket.Conn, r *http.Request) {
		got <- r.Header.Get(wsKeyHeader) + "|" + r.URL.RawQuery
	})

	ctx, cancel := context.WithTimeout(context.Background(), wsTestTimeout)
	defer cancel()
	c, err := DialWS(ctx, url, key)
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = c.Close() }()

	if v := <-got; v != key+"|" {
		t.Fatalf("header and query = %q, want the key in the header and an empty query", v)
	}
}

func TestWSClientFramesHaveTheDocumentedShape(t *testing.T) {
	frames := make(chan string, 3)
	url := wsTestServer(t, func(ctx context.Context, c *websocket.Conn, _ *http.Request) {
		for range 3 {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			frames <- string(data)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), wsTestTimeout)
	defer cancel()
	c, err := DialWS(ctx, url, "k")
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = c.Close() }()

	for _, send := range []func() error{
		func() error { return c.Subscribe(ctx, []string{"EUR/USD", "BTC/USD"}) },
		func() error { return c.Unsubscribe(ctx, []string{"EUR/USD"}) },
		func() error { return c.Heartbeat(ctx) },
	} {
		if err := send(); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	want := []string{
		`{"action":"subscribe","params":{"symbols":"EUR/USD,BTC/USD"}}`,
		`{"action":"unsubscribe","params":{"symbols":"EUR/USD"}}`,
		`{"action":"heartbeat"}`,
	}
	for _, w := range want {
		if got := <-frames; got != w {
			t.Fatalf("frame = %s, want %s", got, w)
		}
	}
}

func TestWSReadDecodesServerFrames(t *testing.T) {
	url := wsTestServer(t, func(ctx context.Context, c *websocket.Conn, _ *http.Request) {
		for _, f := range []string{
			`{"event":"price","symbol":"BTC/USD","currency_base":"Bitcoin","timestamp":1765531200,"price":98000.5}`,
			`{"event":"subscribe-status","status":"ok","success":[{"symbol":"EUR/USD","exchange":"x","type":"Physical Currency"}],"fails":null}`,
			`{"event":"subscribe-status","status":"error","success":null,"fails":[{"symbol":"EUR/USD"}]}`,
			`{"event":"heartbeat","status":"ok"}`,
		} {
			if err := c.Write(ctx, websocket.MessageText, []byte(f)); err != nil {
				return
			}
		}
		_, _, _ = c.Read(ctx) // returns when the client closes
	})

	ctx, cancel := context.WithTimeout(context.Background(), wsTestTimeout)
	defer cancel()
	c, err := DialWS(ctx, url, "k")
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = c.Close() }()

	read := func() WSEvent {
		t.Helper()
		ev, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		return ev
	}

	if ev := read(); ev.Event != "price" || ev.Symbol != "BTC/USD" || ev.Price != 98000.5 || ev.Timestamp != 1765531200 {
		t.Fatalf("price frame = %+v", ev)
	}
	if ev := read(); ev.Status != "ok" || len(ev.Success) != 1 || ev.Success[0].Symbol != "EUR/USD" || ev.Fails != nil {
		t.Fatalf("subscribe ok frame = %+v", ev)
	}
	if ev := read(); ev.Status != "error" || ev.Success != nil || len(ev.Fails) != 1 || ev.Fails[0].Symbol != "EUR/USD" {
		t.Fatalf("subscribe error frame = %+v", ev)
	}
	if ev := read(); ev.Event != "heartbeat" || ev.Status != "ok" {
		t.Fatalf("heartbeat frame = %+v", ev)
	}
}
