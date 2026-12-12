package daily

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const dailyRows = `{"meta":{},"values":[
	{"datetime":"2026-12-08","open":"1.10","high":"1.2","low":"1","close":"1.15"},
	{"datetime":"2026-12-09","open":"1.15","high":"1.3","low":"1.1","close":"1.2"},
	{"datetime":"2026-12-10","open":"1.2","high":"1.25","low":"1.05","close":"1.1"},
	{"datetime":"2026-12-11","open":"1.1","high":"1.4","low":"1.1","close":"1.4"},
	{"datetime":"2026-12-12","open":"1.4","high":"1.4","low":"1.4","close":"1.4"}]}`

func TestCandlesAreTheNewestRowsOldestFirstWithTheOpenOne(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.bodies["time_series/AAPL"] = dailyRows
	s := newTestService(url, nil)

	got, err := s.Candles(t.Context(), "AAPL", "1day", 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Candle{
		{Time: "2026-12-10", Open: 1.2, High: 1.25, Low: 1.05, Close: 1.1},
		{Time: "2026-12-11", Open: 1.1, High: 1.4, Low: 1.1, Close: 1.4},
		{Time: "2026-12-12", Open: 1.4, High: 1.4, Low: 1.4, Close: 1.4}, // the forming candle
	}
	if !slices.Equal(got, want) {
		t.Fatalf("candles %v, want %v", got, want)
	}
	q := api.queries[0]
	if q.Get("outputsize") != "500" || q.Get("order") != "asc" || q.Get("timezone") != "UTC" || q.Get("interval") != "1day" {
		t.Errorf("query %v, want outputsize 500, order asc, timezone UTC, interval 1day", q)
	}
}

func TestIntradayCandlesCarryAnInstantInUTC(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.bodies["time_series/BTC/USD"] = `{"values":[{"datetime":"2026-12-12 15:00:00","open":"1","high":"2","low":"0.5","close":"1.5"}]}`
	s := newTestService(url, nil)

	got, err := s.Candles(t.Context(), "BTC/USD", "1h", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Time != "2026-12-12T15:00:00.000Z" {
		t.Fatalf("candles %v, want the time 2026-12-12T15:00:00.000Z", got)
	}
}

func TestChartAnswersAreReusedForAMinute(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.bodies["time_series/AAPL"] = dailyRows
	s := newTestService(url, nil)
	now := testNow
	s.now = func() time.Time { return now }

	for _, limit := range []int{1, 5, 500} { // other limits share the fetch
		if _, err := s.Candles(t.Context(), "AAPL", "1day", limit); err != nil {
			t.Fatal(err)
		}
	}
	if n := api.total(); n != 1 {
		t.Fatalf("%d calls for three requests inside the minute, want 1", n)
	}
	now = now.Add(chartTTL)
	if _, err := s.Candles(t.Context(), "AAPL", "1day", 5); err != nil {
		t.Fatal(err)
	}
	if n := api.total(); n != 2 {
		t.Fatalf("%d calls, want 2 once the minute has passed", n)
	}
}

func TestChartEntryExpiresAfterTheFetchNotBefore(t *testing.T) {
	c := &chartCache{entries: make(map[string]*chartEntry)}
	now := testNow
	clock := func() time.Time { return now }
	calls := 0
	fetch := func(context.Context) ([]Candle, error) {
		calls++
		now = now.Add(2 * chartTTL) // the fetch waited longer than the TTL for credits
		return nil, nil
	}
	for range 2 {
		if _, err := c.get(t.Context(), "k", clock, fetch); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("%d fetches, want the first answer to be reused", calls)
	}
}

func TestConcurrentChartRequestsShareOneFetch(t *testing.T) {
	var mu sync.Mutex
	var calls int
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			close(started)
		}
		<-release
		reply(w, http.StatusOK, dailyRows)
	}))
	t.Cleanup(srv.Close)
	s := newTestService(srv.URL, nil)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, err := s.Candles(t.Context(), "AAPL", "1day", 5); err != nil || len(got) != 5 {
				t.Errorf("got %d candles, error %v", len(got), err)
			}
		})
	}
	<-started
	close(release)
	wg.Wait()
	if calls != 1 {
		t.Fatalf("%d calls for 8 concurrent requests, want 1", calls)
	}
}

func TestChartCacheIsBounded(t *testing.T) {
	_, url := newFakeAPI(t, loadFixture(t)) // unknown symbols answer 404, which is cached as empty
	s := newTestService(url, nil)
	for i := range maxChartPairs + 20 {
		if _, err := s.Candles(t.Context(), fmt.Sprintf("S%d", i), "1day", 5); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(s.chart.entries); n > maxChartPairs {
		t.Fatalf("%d cached pairs, want at most %d", n, maxChartPairs)
	}
}

func TestChartWithoutDataIsEmptyAndFailuresAreErrors(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.refuse["time_series/NOPE"] = http.StatusNotFound
	api.refuse["time_series/FORBIDDEN"] = http.StatusForbidden
	api.refuse["time_series/BAD"] = http.StatusBadRequest
	api.refuse["time_series/DOWN"] = http.StatusInternalServerError
	s := newTestService(url, nil)

	for _, symbol := range []string{"NOPE", "FORBIDDEN", "BAD", "EVAL:X"} {
		got, err := s.Candles(t.Context(), symbol, "1day", 5)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("%s: %v, %v, want an empty list", symbol, got, err)
		}
	}
	if slices.ContainsFunc(api.calls, func(c string) bool { return strings.Contains(c, "EVAL") }) {
		t.Error("an eval symbol reached the API")
	}
	if _, err := s.Candles(t.Context(), "DOWN", "1day", 5); err == nil {
		t.Fatal("a server error was swallowed")
	}
	if _, err := s.Candles(t.Context(), "DOWN", "1day", 5); err == nil || api.count("time_series") != 5 {
		t.Fatalf("a failure was cached: %d calls", api.count("time_series"))
	}
}

func TestCandlesEndpoint(t *testing.T) {
	tests := []struct {
		name   string
		target string
		status int
		count  int // candles in a 200
	}{
		{"no symbol", "/candles", http.StatusBadRequest, 0},
		{"a blank symbol", "/candles?symbol=%20", http.StatusBadRequest, 0},
		{"an unknown interval", "/candles?symbol=AAPL&interval=2min", http.StatusBadRequest, 0},
		{"limit 0", "/candles?symbol=AAPL&limit=0", http.StatusBadRequest, 0},
		{"limit 501", "/candles?symbol=AAPL&limit=501", http.StatusBadRequest, 0},
		{"limit not a number", "/candles?symbol=AAPL&limit=x", http.StatusBadRequest, 0},
		{"defaults", "/candles?symbol=AAPL", http.StatusOK, 5},
		{"limit 2", "/candles?symbol=AAPL&interval=1day&limit=2", http.StatusOK, 2},
		{"an eval symbol", "/candles?symbol=EVAL:A", http.StatusOK, 0},
		{"a symbol with no data", "/candles?symbol=NOPE", http.StatusOK, 0},
		{"the API fails", "/candles?symbol=DOWN", http.StatusBadGateway, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			api, url := newFakeAPI(t, loadFixture(t))
			api.bodies["time_series/AAPL"] = dailyRows
			api.refuse["time_series/DOWN"] = http.StatusInternalServerError
			engine := gin.New()
			NewController(newTestService(url, nil), nil).Register(engine)

			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.target, nil))
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			var body struct {
				Candles *[]Candle `json:"candles"`
				Error   string    `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tt.status != http.StatusOK {
				if body.Error == "" || strings.Contains(body.Error, "test-key") || strings.Contains(body.Error, "http://") {
					t.Fatalf("error %q, want a reason without key or URL", body.Error)
				}
				return
			}
			if body.Candles == nil || len(*body.Candles) != tt.count {
				t.Fatalf("body %s, want a list of %d candles", rec.Body, tt.count)
			}
		})
	}
}
