package twelvedata

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "secret-key-123"

// fakeClock is a clock whose sleep moves it forward instead of waiting.
type fakeClock struct {
	mu     sync.Mutex
	t      time.Time
	sleeps []time.Duration
}

func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sleeps = append(f.sleeps, d)
	f.t = f.t.Add(d)
	return nil
}

// newTestClient returns a client on a fake clock at 10:00:30 UTC, calling
// handler, and the log it writes.
func newTestClient(t *testing.T, limit int, handler http.HandlerFunc) (*Client, *fakeClock, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 10, 0, 30, 0, time.UTC)}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return NewClient(testKey, limit, logger, WithBaseURL(srv.URL), WithClock(clock.now, clock.sleep)), clock, &logs
}

func TestRetryAfter429WaitsForTheNextMinute(t *testing.T) {
	var calls int
	var secondAt time.Time
	var clock *fakeClock // set below, before the first request
	var client *Client
	client, clock, _ = newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, `{"code":429,"message":"too many","status":"error"}`, http.StatusTooManyRequests)
			return
		}
		secondAt = clock.now()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	body, err := client.Get(t.Context(), "time_series", url.Values{"symbol": {"AAPL"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"ok":true}` || calls != 2 {
		t.Fatalf("body %q after %d calls, want the retry's body after 2", body, calls)
	}
	if boundary := time.Date(2026, 12, 12, 10, 1, 0, 0, time.UTC); secondAt.Before(boundary) {
		t.Fatalf("retried at %v, before the minute boundary %v", secondAt, boundary)
	}
}

func TestA429ThatSurvivesItsRetryIsAnError(t *testing.T) {
	var calls int
	client, _, _ := newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, `{"code":429,"message":"too many","status":"error"}`, http.StatusTooManyRequests)
	})

	_, err := client.Get(t.Context(), "rsi", url.Values{"symbol": {"AAPL"}})
	var refused *Error
	if !errors.As(err, &refused) || refused.Status != http.StatusTooManyRequests {
		t.Fatalf("error %v, want an *Error with status 429", err)
	}
	if calls != 2 {
		t.Fatalf("%d calls, want one call and one retry", calls)
	}
}

func TestTheCallAfterTheBudgetWaitsForTheNextMinute(t *testing.T) {
	client, clock, _ := newTestClient(t, 2, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	for range 2 {
		if _, err := client.Get(t.Context(), "price", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(clock.sleeps) != 0 {
		t.Fatalf("slept %v within the budget", clock.sleeps)
	}
	if _, err := client.Get(t.Context(), "price", nil); err != nil {
		t.Fatal(err)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] != 30*time.Second {
		t.Fatalf("sleeps %v, want one wait of the 30 s left in the minute", clock.sleeps)
	}
	limit, used, history := client.Credits()
	if limit != 2 || used != 1 || len(history) != 2 || history[0].Used != 2 {
		t.Fatalf("credits limit %d used %d history %v, want 2, 1 and the two minutes", limit, used, history)
	}
}

func TestCreditsLeftHeaderCorrectsTheCount(t *testing.T) {
	client, _, _ := newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(headerCreditsLeft, "3") // another engine spent the rest
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := client.Get(t.Context(), "price", nil); err != nil {
		t.Fatal(err)
	}
	if _, used, _ := client.Credits(); used != 7 {
		t.Fatalf("used %d, want 7 from 3 credits left of 10", used)
	}
}

func TestRefusals(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		noData bool
		want   int // the Error's Status
	}{
		{"404 is no data", http.StatusNotFound, `{"code":404,"message":"symbol not found","status":"error"}`, true, 0},
		{"403 is a refusal", http.StatusForbidden, `{"code":403,"message":"upgrade your plan","status":"error"}`, false, 403},
		{"an error body under HTTP 200", http.StatusOK, `{"code":400,"message":"bad parameter","status":"error"}`, false, 400},
		{"an error body that is 404 under HTTP 200", http.StatusOK, `{"code":404,"message":"gone","status":"error"}`, true, 0},
		{"a server error without JSON", http.StatusInternalServerError, `<html>oops</html>`, false, 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _, _ := newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := client.Get(t.Context(), "earnings", url.Values{"symbol": {"SPY"}})
			if tt.noData {
				if !errors.Is(err, ErrNoData) {
					t.Fatalf("error %v, want ErrNoData", err)
				}
				return
			}
			var refused *Error
			if !errors.As(err, &refused) || refused.Status != tt.want {
				t.Fatalf("error %v, want an *Error with status %d", err, tt.want)
			}
		})
	}
}

func TestTheKeyIsOnlyInTheHeader(t *testing.T) {
	var sawHeader bool
	client, _, logs := newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) {
		sawHeader = r.Header.Get("Authorization") == "apikey "+testKey
		if strings.Contains(r.URL.String(), testKey) {
			t.Errorf("the key is in the URL %s", r.URL)
		}
		http.Error(w, `{"code":401,"message":"bad key `+testKey+`","status":"error"}`, http.StatusUnauthorized)
	})

	_, err := client.Get(t.Context(), "time_series", url.Values{"symbol": {"AAPL"}})
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("error %v, want a 401 without the key", err)
	}
	if !sawHeader {
		t.Error("the Authorization header does not carry the key")
	}
	if strings.Contains(logs.String(), testKey) {
		t.Errorf("the key is in the log: %s", logs)
	}
}

func TestEvalSymbolsMakeNoCall(t *testing.T) {
	var calls int
	client, _, _ := newTestClient(t, 10, func(w http.ResponseWriter, r *http.Request) { calls++ })

	for _, symbol := range []string{"EVAL:A", "AAPL,EVAL:B"} {
		if _, err := client.Get(t.Context(), "time_series", url.Values{"symbol": {symbol}}); err == nil {
			t.Errorf("%s: no error", symbol)
		}
	}
	if calls != 0 {
		t.Fatalf("%d calls for eval symbols", calls)
	}
}

func TestACancelledContextEndsTheWait(t *testing.T) {
	client, _, _ := newTestClient(t, 1, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	if _, err := client.Get(t.Context(), "price", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Get(ctx, "price", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled from the wait for the next minute", err)
	}
}
