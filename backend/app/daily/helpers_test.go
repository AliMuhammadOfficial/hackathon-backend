package daily

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"alertengine/app/platform/store"
	"alertengine/app/platform/store/storetest"
	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

const (
	fixturePath = "../../../evals/public_candles.json"
	casesPath   = "../../../evals/public_cases.json"
	testToday   = "2026-12-12" // the open candle of the fake API
	testStocks  = "Common Stock"
)

var testNow = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

type fixtureRow struct {
	Date  string  `json:"date"`
	Close float64 `json:"close"`
	RSI   float64 `json:"rsi_14"`
	SMA   float64 `json:"sma_20"`
}

type fixture struct {
	Candles  map[string][]fixtureRow    `json:"candles"`
	Earnings map[string]json.RawMessage `json:"earnings"`
}

type testCase struct {
	ID       string          `json:"id"`
	Rule     json.RawMessage `json:"rule"`
	Days     int             `json:"days"`
	Expected []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

func readJSON(t *testing.T, path string, dst any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func loadFixture(t *testing.T) *fixture {
	t.Helper()
	var fx fixture
	readJSON(t, fixturePath, &fx)
	return &fx
}

// loadCases returns the public daily cases D01 to D13 and the fundamentals
// cases F01 to F03.
func loadCases(t *testing.T) (daily, fundamentals []testCase) {
	t.Helper()
	var cases struct {
		Daily        []testCase `json:"daily"`
		Fundamentals []testCase `json:"fundamentals"`
	}
	readJSON(t, casesPath, &cases)
	return cases.Daily, cases.Fundamentals
}

// expected lists a case's alerts as "SYMBOL date", sorted.
func (c testCase) expected() []string {
	var out []string
	for _, e := range c.Expected {
		out = append(out, e.Symbol+" "+e.Date)
	}
	slices.Sort(out)
	return out
}

func alertKeys(alerts []Alert) []string {
	out := []string{}
	for _, a := range alerts {
		out = append(out, a.Symbol+" "+a.TriggeredAt)
	}
	slices.Sort(out)
	return out
}

// parseRule builds a rule from the JSON a client posts. The rule parser has
// its own tests; this reads only the shapes the daily tests use.
func parseRule(t *testing.T, raw []byte) *rule.Rule {
	t.Helper()
	var posted struct {
		Symbols   []string        `json:"symbols"`
		Condition json.RawMessage `json:"condition"`
	}
	if err := json.Unmarshal(raw, &posted); err != nil {
		t.Fatal(err)
	}
	return &rule.Rule{ID: "r1", UserID: "u1", Symbols: posted.Symbols, Condition: posted.Condition, Root: parseNode(t, posted.Condition)}
}

func parseNode(t *testing.T, raw json.RawMessage) *rule.Node {
	t.Helper()
	var n struct {
		All   []json.RawMessage `json:"all"`
		Any   []json.RawMessage `json:"any"`
		Left  json.RawMessage   `json:"left"`
		Op    string            `json:"op"`
		Right json.RawMessage   `json:"right"`
	}
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	node := &rule.Node{Op: n.Op}
	for _, child := range n.All {
		node.All = append(node.All, parseNode(t, child))
	}
	for _, child := range n.Any {
		node.Any = append(node.Any, parseNode(t, child))
	}
	if n.Left != nil {
		node.Left, node.Right = parseOperand(t, n.Left), parseOperand(t, n.Right)
	}
	return node
}

func parseOperand(t *testing.T, raw json.RawMessage) *rule.Operand {
	t.Helper()
	var o struct {
		Value     *float64       `json:"value"`
		Price     *struct{}      `json:"price"`
		Field     string         `json:"field"`
		Indicator map[string]any `json:"indicator"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	switch {
	case o.Value != nil:
		return rule.NewValue(*o.Value)
	case o.Price != nil:
		return rule.NewPrice()
	case o.Field != "":
		return rule.NewField(o.Field)
	}
	ind := rule.Indicator{Params: map[string]string{}}
	for name, v := range o.Indicator {
		text := fmt.Sprint(v)
		if f, ok := v.(float64); ok {
			text = strconv.FormatFloat(f, 'f', -1, 64)
		}
		switch name {
		case "name":
			ind.Name = text
		case "interval":
			ind.Interval = text
		case "output":
			ind.Output = text
		default:
			ind.Params[name] = text
		}
	}
	return rule.NewIndicator(ind)
}

// fakeAPI is a Twelve Data that serves the fixture's candles, with the open
// candle of testToday first, as the real API does.
type fakeAPI struct {
	t  *testing.T
	fx *fixture

	mu      sync.Mutex
	calls   []string          // "endpoint symbol outputsize" in order
	queries []url.Values      // the query of each call, in order
	refuse  map[string]int    // "endpoint/symbol" -> HTTP status to answer with
	bodies  map[string]string // "endpoint/symbol" -> body to answer with
	types   map[string]string // symbol -> meta.type; others are testStocks
	stale   int               // the next stale calls to /rsi leave out the newest row
}

func newFakeAPI(t *testing.T, fx *fixture) (*fakeAPI, string) {
	t.Helper()
	api := &fakeAPI{t: t, fx: fx, refuse: map[string]int{}, bodies: map[string]string{}, types: map[string]string{"SPY": "ETF"}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return api, srv.URL
}

func (a *fakeAPI) count(endpoint string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, call := range a.calls {
		if strings.HasPrefix(call, endpoint+" ") {
			n++
		}
	}
	return n
}

func (a *fakeAPI) total() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func (a *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	endpoint, query := strings.TrimPrefix(r.URL.Path, "/"), r.URL.Query()
	symbol := query.Get("symbol")
	outputsize, _ := strconv.Atoi(query.Get("outputsize"))

	a.mu.Lock()
	a.calls = append(a.calls, fmt.Sprintf("%s %s %d", endpoint, symbol, outputsize))
	a.queries = append(a.queries, query)
	status, refused := a.refuse[endpoint+"/"+symbol]
	body, custom := a.bodies[endpoint+"/"+symbol]
	dropNewest := endpoint == "rsi" && a.stale > 0
	if dropNewest {
		a.stale--
	}
	meta := a.types[symbol]
	a.mu.Unlock()
	if meta == "" {
		meta = testStocks
	}

	rows, known := a.fx.Candles[symbol]
	switch {
	case refused:
		reply(w, status, fmt.Sprintf(`{"code":%d,"message":"refused","status":"error"}`, status))
	case custom:
		reply(w, http.StatusOK, body)
	case endpoint == "earnings" && symbol == "SPY":
		reply(w, http.StatusOK, `{"meta":{"symbol":"SPY"},"earnings":[{"date":"2026-11-02","surprise_prc":13.45}]}`)
	case endpoint == "earnings" && a.fx.Earnings[symbol] != nil:
		reply(w, http.StatusOK, string(a.fx.Earnings[symbol]))
	case !known || (endpoint != "time_series" && endpoint != "rsi" && endpoint != "sma"):
		reply(w, http.StatusNotFound, `{"code":404,"message":"not found","status":"error"}`)
	default:
		a.writeRows(w, endpoint, rows, meta, outputsize, dropNewest)
	}
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (a *fakeAPI) writeRows(w http.ResponseWriter, endpoint string, rows []fixtureRow, meta string, outputsize int, dropNewest bool) {
	rows = append(slices.Clone(rows), fixtureRow{Date: testToday, Close: 1, RSI: 1, SMA: 1}) // the open candle
	slices.Reverse(rows)
	if dropNewest {
		rows = append(rows[:1], rows[2:]...) // the open candle stays; the newest closed one is missing
	}
	if outputsize > 0 && outputsize < len(rows) {
		rows = rows[:outputsize]
	}
	values := make([]map[string]string, 0, len(rows))
	for _, row := range rows {
		v := map[string]string{"datetime": row.Date}
		switch endpoint {
		case "time_series":
			v["close"] = strconv.FormatFloat(row.Close, 'f', -1, 64) // trailing zeros dropped, as the API does
		case "rsi":
			v["rsi"] = strconv.FormatFloat(row.RSI, 'f', -1, 64)
		case "sma":
			v["sma"] = strconv.FormatFloat(row.SMA, 'f', -1, 64)
		}
		values = append(values, v)
	}
	if err := json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"type": meta}, "values": values, "status": "ok"}); err != nil {
		a.t.Error(err)
	}
}

// newTestDB opens a database of its own, with the engine's tables.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), storetest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// newTestService returns a service on db that calls the fake API at url, with
// the clock at testNow.
func newTestService(url string, db *sql.DB) *Service {
	logger := slog.New(slog.DiscardHandler)
	s := NewService(twelvedata.NewClient("test-key", 100000, logger, twelvedata.WithBaseURL(url)), db, logger)
	s.now = func() time.Time { return testNow }
	return s
}
