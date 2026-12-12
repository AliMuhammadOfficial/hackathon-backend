package stream

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"alertengine/app/alert"
	"alertengine/app/platform/httpx"
	"alertengine/app/platform/store"
	"alertengine/app/platform/store/storetest"
	"alertengine/app/rule"
	"alertengine/app/twelvedata"
)

// engine is the stream engine wired as serve wires it, on a test database.
type engine struct {
	t       *testing.T
	rules   *rule.Service
	service *Service
	router  http.Handler
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), storetest.URL(t))
	if err != nil {
		t.Fatalf("open the test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// start builds an engine on db and loads what an earlier engine left there,
// as a process start does.
func start(t *testing.T, db *sql.DB) *engine {
	t.Helper()
	return startWith(t, db, nil)
}

// startWith is start with the API client that live indicators take their
// history from.
func startWith(t *testing.T, db *sql.DB, history *twelvedata.Client) *engine {
	t.Helper()
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	index := rule.NewIndex()
	rules := rule.NewService(db, index)
	alerts := alert.NewRepository(db)
	service := NewService(logger, db, index, alerts, history)
	rules.OnCreate(service.Watch)
	rules.OnDelete(service.Forget)
	if err := rules.Load(ctx); err != nil {
		t.Fatalf("load rules: %v", err)
	}
	if err := service.Load(ctx); err != nil {
		t.Fatalf("load stream state: %v", err)
	}

	router := httpx.NewRouter(logger)
	rule.NewController(rules).Register(router)
	alert.NewController(alerts).Register(router)
	NewController(service).Register(router)
	return &engine{t: t, rules: rules, service: service, router: router}
}

// rule creates a one-comparison price rule and returns its id.
func (e *engine) rule(user, symbol, op string, level float64) string {
	e.t.Helper()
	return e.create(user, symbol, fmt.Sprintf(`{"left":{"price":{}},"op":%q,"right":{"value":%v}}`, op, level))
}

// create stores a rule with the given condition and returns its id.
func (e *engine) create(user, symbol, condition string) string {
	e.t.Helper()
	body := fmt.Sprintf(`{"name":"t","symbols":[%q],"condition":%s}`, symbol, condition)
	r, err := e.rules.Create(context.Background(), user, []byte(body))
	if err != nil {
		e.t.Fatalf("create rule: %v", err)
	}
	return r.ID
}

// remove deletes a rule.
func (e *engine) remove(user, ruleID string) {
	e.t.Helper()
	if err := e.rules.Delete(context.Background(), user, ruleID); err != nil {
		e.t.Fatalf("delete rule: %v", err)
	}
}

// post sends body to POST /eval/ticks, with no token as the graders do, and
// returns the status and the decoded answer.
func (e *engine) post(body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		e.t.Fatalf("POST /eval/ticks answered %d with a body that is not a JSON object: %s", rec.Code, rec.Body)
	}
	return rec.Code, answer
}

// ticks posts ticks of one symbol, one second apart from the given second,
// and expects them to be accepted.
func (e *engine) ticks(symbol string, second int, prices ...float64) {
	e.t.Helper()
	status, answer := e.post(ticksBody(symbol, second, prices...))
	if status != http.StatusOK || answer["accepted"] != float64(len(prices)) {
		e.t.Fatalf("ticks %v of %s: %d %v, want 200 and accepted %d", prices, symbol, status, answer, len(prices))
	}
}

func ticksBody(symbol string, second int, prices ...float64) string {
	parts := make([]string, len(prices))
	for i, p := range prices {
		parts[i] = fmt.Sprintf(`{"symbol":%q,"price":%v,"timestamp":%q}`, symbol, p, stamp(second+i))
	}
	return `{"ticks":[` + strings.Join(parts, ",") + `]}`
}

// stamp is second s of a fixed synthetic minute, far from the wall clock.
func stamp(s int) string {
	return time.Date(2026, 12, 12, 15, 0, s, 480e6, time.UTC).Format(httpx.TimeLayout)
}

// alerts returns the triggered_at of the user's alerts for a rule, as listed.
func (e *engine) alerts(user, ruleID string) []string {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/"+user+"/alerts", nil))
	var answer struct {
		Alerts []struct {
			RuleID      string `json:"rule_id"`
			TriggeredAt string `json:"triggered_at"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("GET alerts: %d %s", rec.Code, rec.Body)
	}
	var fired []string
	for _, a := range answer.Alerts {
		if a.RuleID == ruleID {
			fired = append(fired, a.TriggeredAt)
		}
	}
	return fired
}

func (e *engine) wantAlerts(user, ruleID string, want ...string) {
	e.t.Helper()
	got := e.alerts(user, ruleID)
	if len(got) != len(want) {
		e.t.Fatalf("rule %s fired at %v, want %v", ruleID, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			e.t.Fatalf("rule %s fired at %v, want %v", ruleID, got, want)
		}
	}
}

func TestBadTicksAreRefusedWithTheirIndex(t *testing.T) {
	e := start(t, openDB(t))
	good := fmt.Sprintf(`{"symbol":"EVAL:A","price":1,"timestamp":%q}`, stamp(0))
	tests := []struct {
		name, body, want string
	}{
		{"no ticks key", `{}`, "ticks:"},
		{"a live symbol", `{"ticks":[` + good + `,{"symbol":"BTC/USD","price":1,"timestamp":"2026-12-12T15:00:01Z"}]}`, "ticks[1]: symbol"},
		{"the prefix alone", `{"ticks":[{"symbol":"EVAL:","price":1,"timestamp":"2026-12-12T15:00:01Z"}]}`, "ticks[0]: symbol"},
		{"no price", `{"ticks":[{"symbol":"EVAL:A","timestamp":"2026-12-12T15:00:01Z"}]}`, "ticks[0]: price"},
		{"a unix timestamp", `{"ticks":[` + good + `,` + good + `,{"symbol":"EVAL:A","price":1,"timestamp":"1765551600"}]}`, "ticks[2]: timestamp"},
		{"a year the engine cannot keep", `{"ticks":[{"symbol":"EVAL:A","price":1,"timestamp":"9999-01-01T00:00:00Z"}]}`, "ticks[0]: timestamp"},
		{"a price that is a string", `{"ticks":[{"symbol":"EVAL:A","price":"1.2","timestamp":"2026-12-12T15:00:01Z"}]}`, "not valid JSON"},
		{"a price beyond any market", `{"ticks":[{"symbol":"EVAL:A","price":1e300,"timestamp":"2026-12-12T15:00:01Z"}]}`, "ticks[0]: price"},
		{"a symbol too long to keep", `{"ticks":[{"symbol":"EVAL:` + strings.Repeat("A", rule.MaxSymbolLen) + `","price":1,"timestamp":"2026-12-12T15:00:01Z"}]}`, "ticks[0]: symbol"},
	}
	for _, tt := range tests {
		status, answer := e.post(tt.body)
		reason, _ := answer["error"].(string)
		if status != http.StatusBadRequest || !strings.Contains(reason, tt.want) {
			t.Errorf("%s: %d %q, want 400 with %q", tt.name, status, reason, tt.want)
		}
	}
	// None of the refused requests applied its good ticks: second 0 is still in order.
	e.ticks("EVAL:A", 0, 1)

	if status, answer := e.post(`{"ticks":[]}`); status != http.StatusOK || answer["accepted"] != float64(0) {
		t.Errorf("an empty list: %d %v, want 200 and accepted 0", status, answer)
	}
}

func TestCrossingFiresOncePerCrossing(t *testing.T) {
	e := start(t, openDB(t))
	id := e.rule("ann", "EVAL:A", "crosses_above", 1.085)

	e.ticks("EVAL:A", 0, 1.0849, 1.0852)
	e.wantAlerts("ann", id, stamp(1)) // the second tick's time, readable right after the 200

	e.ticks("EVAL:A", 2, 1.0860, 1.0870) // still above: no repeat
	e.wantAlerts("ann", id, stamp(1))

	e.ticks("EVAL:A", 4, 1.0840, 1.0851) // below, then above again
	e.wantAlerts("ann", id, stamp(1), stamp(5))
}

func TestAboveBelowAboveInOneBatchGivesTwoAlertsInTickOrder(t *testing.T) {
	e := start(t, openDB(t))
	id := e.rule("ann", "EVAL:A", "gt", 10)
	e.ticks("EVAL:A", 0, 11, 9, 12)
	e.wantAlerts("ann", id, stamp(0), stamp(2))
}

func TestOutOfOrderTickRefusesTheWholeBatch(t *testing.T) {
	e := start(t, openDB(t))
	id := e.rule("ann", "EVAL:A", "crosses_above", 1.085)
	e.ticks("EVAL:A", 10, 1.0849)

	// The first tick would cross; the third is older than the second.
	body := fmt.Sprintf(`{"ticks":[
		{"symbol":"EVAL:A","price":1.0852,"timestamp":%q},
		{"symbol":"EVAL:B","price":5,"timestamp":%q},
		{"symbol":"EVAL:A","price":1.0853,"timestamp":%q}]}`, stamp(12), stamp(1), stamp(11))
	status, answer := e.post(body)
	reason, _ := answer["error"].(string)
	if status != http.StatusBadRequest || !strings.HasPrefix(reason, "ticks[2]: EVAL:A timestamp "+stamp(11)+" is before the previous tick") {
		t.Fatalf("out-of-order batch: %d %q, want 400 naming ticks[2]", status, reason)
	}
	e.wantAlerts("ann", id) // nothing fired

	// State is untouched: second 11 is still in order and still crosses from 1.0849,
	// and EVAL:B never ticked.
	e.ticks("EVAL:A", 11, 1.0852)
	e.wantAlerts("ann", id, stamp(11))
	e.ticks("EVAL:B", 0, 5)

	// A tick with the time of the previous one is in order.
	e.ticks("EVAL:A", 11, 1.0853)
}

func TestFirstTickCrossesOnlyFromAnEarlierTick(t *testing.T) {
	e := start(t, openDB(t))

	e.ticks("EVAL:OLD", 0, 1) // before any rule watches the symbol
	old := e.rule("ann", "EVAL:OLD", "crosses_above", 5)
	fresh := e.rule("ann", "EVAL:NEW", "crosses_above", 5)
	zero := e.rule("ann", "EVAL:NEW", "crosses_above", 0)

	e.ticks("EVAL:OLD", 1, 6)
	e.ticks("EVAL:NEW", 1, 6)
	e.wantAlerts("ann", old, stamp(1)) // Q4: the symbol's previous tick counts, even from before the rule
	e.wantAlerts("ann", fresh)         // no previous tick: no crossing
	e.wantAlerts("ann", zero)          // and a missing previous price is not 0
}

func TestUsersSeeOnlyTheirOwnAlerts(t *testing.T) {
	e := start(t, openDB(t))
	ann := e.rule("ann", "EVAL:A", "gt", 0)
	bob := e.rule("bob", "EVAL:A", "gt", 100)
	e.ticks("EVAL:A", 0, 5)
	e.wantAlerts("ann", ann, stamp(0))
	e.wantAlerts("bob", bob)
	e.wantAlerts("bob", ann)
}

func TestACancelledRequestIsStillCommitted(t *testing.T) {
	e := start(t, openDB(t))
	id := e.rule("ann", "EVAL:A", "gt", 0)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the client went away after its batch passed validation
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).UnixNano()
	if err := e.service.Process(ctx, []Tick{{Symbol: "EVAL:A", Price: 1, Time: at}}, RejectOlder); err != nil {
		t.Fatalf("Process with a cancelled context: %v", err)
	}
	if got := e.alerts("ann", id); len(got) != 1 {
		t.Fatalf("alerts after a cancelled request = %v, want the one alert", got)
	}
	select {
	case <-e.service.Failed():
		t.Fatal("the engine reports a failure")
	default:
	}
	e.ticks("EVAL:A", 1, 2) // and it keeps serving
}

// A kill -9 is an engine that is simply gone: a new one on the same database
// must know what fired and where every symbol was.
func TestRestartNeitherRepeatsNorLosesAnAlert(t *testing.T) {
	db := openDB(t)
	before := start(t, db)
	always := before.rule("ann", "EVAL:R", "gt", 1)
	crossing := before.rule("ann", "EVAL:R", "crosses_above", 5)
	before.ticks("EVAL:R", 0, 2)
	before.wantAlerts("ann", always, stamp(0))

	after := start(t, db)       // no shutdown of the first engine
	after.ticks("EVAL:R", 1, 3) // still above 1: no repeat
	after.wantAlerts("ann", always, stamp(0))
	after.wantAlerts("ann", crossing)

	again := start(t, db)
	again.ticks("EVAL:R", 2, 6) // crosses 5 from the tick the previous engine saw
	again.wantAlerts("ann", crossing, stamp(2))
	again.wantAlerts("ann", always, stamp(0))

	// The order of ticks holds across a restart too.
	last := start(t, db)
	if status, _ := last.post(ticksBody("EVAL:R", 1, 7)); status != http.StatusBadRequest {
		t.Errorf("a tick older than one from before the restart: %d, want 400", status)
	}
}

func TestLiveTicks(t *testing.T) {
	db := openDB(t)
	e := start(t, db)
	ctx := context.Background()
	minute := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).UnixNano()
	live := func(symbol string, price float64, at int64) {
		t.Helper()
		if err := e.service.Process(ctx, []Tick{{Symbol: symbol, Price: price, Time: at}}, SkipOlder); err != nil {
			t.Fatalf("Process: %v", err)
		}
	}

	// Nobody watches BTC/USD yet: its tick leaves nothing to cross from.
	live("BTC/USD", 1, minute)
	first := e.rule("ann", "BTC/USD", "crosses_above", 5)
	live("BTC/USD", 6, minute)
	e.wantAlerts("ann", first)

	// Ticks of one minute share a timestamp: they are in order. An older
	// tick is dropped without failing the batch.
	live("BTC/USD", 4, minute)
	live("BTC/USD", 7, minute-int64(time.Minute)) // dropped: would have crossed
	e.wantAlerts("ann", first)
	live("BTC/USD", 7, minute)
	e.wantAlerts("ann", first, time.Unix(0, minute).UTC().Format(httpx.TimeLayout))

	// Deleting the symbol's last rule forgets its price, also across a restart.
	if err := e.rules.Delete(ctx, "ann", first); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*engine{e, start(t, db)} {
		second := e.rule("ann", "BTC/USD", "crosses_above", 8)
		live := func(price float64) {
			if err := e.service.Process(ctx, []Tick{{Symbol: "BTC/USD", Price: price, Time: minute}}, SkipOlder); err != nil {
				t.Fatalf("Process: %v", err)
			}
		}
		live(9) // 7 then 9 would cross 8, but 7 was forgotten
		e.wantAlerts("ann", second)
		if err := e.rules.Delete(ctx, "ann", second); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDetectedAt(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).UnixNano()
	tests := []struct {
		name  string
		ahead time.Duration // tick time minus server clock
		want  time.Duration // detected_at minus server clock
	}{
		{"a tick from the past", -time.Minute, 0},
		{"a live tick seen by a slow clock", 2 * time.Second, 2 * time.Second},
		{"synthetic time far ahead", time.Hour, 0},
	}
	for _, tt := range tests {
		if got := detectedAt(now, now+int64(tt.ahead)); got != now+int64(tt.want) {
			t.Errorf("%s: detected %v after the clock, want %v", tt.name, time.Duration(got-now), tt.want)
		}
	}
}

// The first tick is stamped just ahead of the clock and its alert is moved up
// to it; the last is far ahead and would keep the clock. The alerts still
// list in the order they fired.
func TestAlertsOfABatchListInTheOrderTheyFired(t *testing.T) {
	e := start(t, openDB(t))
	e.service.now = func() time.Time { return time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC) }
	id := e.rule("u", "EVAL:A", "gt", 5)
	body := fmt.Sprintf(`{"ticks":[{"symbol":"EVAL:A","price":9,"timestamp":%q},{"symbol":"EVAL:A","price":1,"timestamp":%q},{"symbol":"EVAL:A","price":9,"timestamp":%q}]}`,
		stamp(0), stamp(1), stamp(30))
	if status, answer := e.post(body); status != http.StatusOK {
		t.Fatalf("ticks: %d %v, want 200", status, answer)
	}
	e.wantAlerts("u", id, stamp(0), stamp(30))
}

// POST /eval/ticks is public, so the symbols that no rule watches must not
// grow the engine without end.
func TestSymbolsNoRuleWatchesAreBounded(t *testing.T) {
	e := start(t, openDB(t))
	e.service.symbolLimit = 2
	e.ticks("EVAL:X", 5, 1)
	e.ticks("EVAL:Y", 5, 1)
	e.ticks("EVAL:Z", 5, 1) // the table is full: nothing is kept for Z
	e.ticks("EVAL:Z", 0, 1) // so an earlier time is still in order for it
	if status, _ := e.post(ticksBody("EVAL:X", 0, 1)); status != http.StatusBadRequest {
		t.Errorf("an earlier tick of a symbol that is kept: %d, want 400", status)
	}

	// A symbol that a rule watches is kept whatever the table holds.
	id := e.rule("u", "EVAL:W", "gt", 5)
	e.ticks("EVAL:W", 0, 1, 9)
	e.wantAlerts("u", id, stamp(1))
	if status, _ := e.post(ticksBody("EVAL:W", 0, 1)); status != http.StatusBadRequest {
		t.Errorf("an earlier tick of a watched symbol: %d, want 400", status)
	}
}

// Rules come and go while batches are processed; the race detector watches.
func TestRulesChangeWhileTicksFlow(t *testing.T) {
	e := start(t, openDB(t))
	ctx := context.Background()
	const workers, rounds = 4, 15

	var wg sync.WaitGroup
	for w := range workers {
		symbol := fmt.Sprintf("EVAL:C%d", w)
		wg.Go(func() {
			for i := range rounds {
				id := e.rule("ann", symbol, "gt", 0)
				at := time.Date(2026, 12, 12, 15, 0, i, 0, time.UTC).UnixNano()
				if err := e.service.Process(ctx, []Tick{{Symbol: symbol, Price: 1, Time: at}}, RejectOlder); err != nil {
					t.Errorf("Process: %v", err)
				}
				if got := e.alerts("ann", id); len(got) != 1 {
					t.Errorf("rule %s fired %d times, want once", id, len(got))
				}
				if err := e.rules.Delete(ctx, "ann", id); err != nil {
					t.Errorf("delete: %v", err)
				}
			}
		})
	}
	wg.Wait()
}
