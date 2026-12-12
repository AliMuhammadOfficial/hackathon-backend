package stats

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"alertengine/app/platform/httpx"
	"alertengine/app/stream"
	"alertengine/app/twelvedata"
)

// get serves GET /stats from s and returns the response.
func get(t *testing.T, s Sources) *httptest.ResponseRecorder {
	t.Helper()
	r := httpx.NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)))
	NewController(s).Register(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats", nil))
	return rec
}

func fakeSources() Sources {
	return Sources{
		Stream: func() stream.WorkerStats {
			return stream.WorkerStats{Connected: true, Symbols: 12, TicksPerSecond: 3.2}
		},
		Credits: func() (int, int, []twelvedata.MinuteUsage) {
			minute := time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC)
			return 610, 7, []twelvedata.MinuteUsage{{Minute: minute, Used: 7}}
		},
		Rules:  func(context.Context) (int, error) { return 41, nil },
		Alerts: func(context.Context) (int, error) { return 17, nil },
	}
}

func TestStatsShape(t *testing.T) {
	rec := get(t, fakeSources())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	memory, _ := got["memory"].(map[string]any)
	if _, ok := memory["heap_bytes"].(float64); !ok {
		t.Errorf("memory.heap_bytes missing: %v", got["memory"])
	}
	if g, _ := memory["goroutines"].(float64); g < 1 {
		t.Errorf("memory.goroutines = %v, want at least 1", memory["goroutines"])
	}
	delete(got, "memory")

	want := map[string]any{
		"stream": map[string]any{"connected": true, "symbols": 12.0, "waiting": 0.0},
		"credits": map[string]any{
			"limit":            610.0,
			"used_this_minute": 7.0,
			"per_minute":       []any{map[string]any{"minute": "2026-12-12T10:05:00.000Z", "used": 7.0}},
		},
		"ticks_per_second": 3.2,
		"rules":            41.0,
		"alerts":           17.0,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v\nwant   %v", got, want)
	}
}

func TestStatsWithoutHistory(t *testing.T) {
	s := fakeSources()
	s.Credits = func() (int, int, []twelvedata.MinuteUsage) { return 610, 0, nil }

	body := get(t, s).Body.String()
	var got struct {
		Credits struct {
			PerMinute json.RawMessage `json:"per_minute"`
		} `json:"credits"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if string(got.Credits.PerMinute) != "[]" {
		t.Errorf("per_minute = %s, want []", got.Credits.PerMinute)
	}
}

func TestStatsCountFailure(t *testing.T) {
	failing := func(context.Context) (int, error) { return 0, errors.New("database is down") }
	for name, mutate := range map[string]func(*Sources){
		"rules":  func(s *Sources) { s.Rules = failing },
		"alerts": func(s *Sources) { s.Alerts = failing },
	} {
		t.Run(name, func(t *testing.T) {
			s := fakeSources()
			mutate(&s)
			rec := get(t, s)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
				t.Errorf("body = %s, want {\"error\": reason}", rec.Body)
			}
		})
	}
}
