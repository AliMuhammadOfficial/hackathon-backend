package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"alertengine/app/twelvedata"
)

// sma is an operand: the average of the last n one-minute closes.
func sma(n int) string {
	return fmt.Sprintf(`{"indicator":{"name":"sma","interval":"1min","time_period":%d}}`, n)
}

func smaKey(n int) string { return fmt.Sprintf("sma(1min,time_period=%d)", n) }

// values returns the values of the user's alerts for a rule, as listed.
func (e *engine) values(user, ruleID string) []map[string]float64 {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/"+user+"/alerts", nil))
	var answer struct {
		Alerts []struct {
			RuleID string             `json:"rule_id"`
			Values map[string]float64 `json:"values"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("GET alerts: %d %s", rec.Code, rec.Body)
	}
	var values []map[string]float64
	for _, a := range answer.Alerts {
		if a.RuleID == ruleID {
			values = append(values, a.Values)
		}
	}
	return values
}

type step struct {
	second int
	price  float64
}

// An indicator moves only when a candle closes, and a candle closes on the
// first tick of a later one. A kill -9 between any two ticks changes nothing.
func TestIndicatorsFollowClosedCandles(t *testing.T) {
	steps := []step{
		{0, 8}, {30, 9}, // candle 0 closes at 9
		{60, 12}, {90, 13}, // one closed candle is not an average of two
		{120, 14}, // candle 1 closed at 13: the average is 11
		{150, 1},  // the open candle does not move it
		{180, 1},  // candle 2 closed at 1: 7
		{240, 30}, // candle 3 closed at 1: 1
		{300, 30}, // candle 4 closed at 30: 15.5
	}
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			db := openDB(t)
			e := start(t, db)
			id := e.create("ann", "EVAL:I", `{"left":`+sma(2)+`,"op":"gt","right":{"value":10}}`)
			for _, s := range steps {
				if restart {
					e = start(t, db)
				}
				e.ticks("EVAL:I", s.second, s.price)
			}
			e.wantAlerts("ann", id, stamp(120), stamp(300))
			values := e.values("ann", id)
			if got := values[0][smaKey(2)]; got != 11 {
				t.Errorf("first alert carries %v, want the average 11", values[0])
			}
			if got := values[1][smaKey(2)]; got != 15.5 {
				t.Errorf("second alert carries %v, want the average 15.5", values[1])
			}

			// The indicator lives only as long as a rule reads it.
			e.remove("ann", id)
			if len(e.service.series) != 0 || len(e.service.indicatorOps) != 0 {
				t.Errorf("after the delete: %d series, %d rules with indicators, want none",
					len(e.service.series), len(e.service.indicatorOps))
			}
		})
	}
}

// A crossing compares this tick with the previous tick, for the indicator as
// for the price: the indicator's previous value is the one that tick saw.
func TestCrossingAnIndicatorUsesThePreviousTick(t *testing.T) {
	e := start(t, openDB(t))
	id := e.create("ann", "EVAL:X", `{"left":{"price":{}},"op":"crosses_above","right":`+sma(2)+`}`)
	for _, s := range []step{
		{0, 2},    // candle 0
		{60, 10},  // closed at 2: no average yet
		{120, 9},  // closed at 10: average 6, price 9 is above it, but nothing to cross from
		{180, 12}, // closed at 9: average 9.5; the previous tick was already above its average (9 over 6)
		{190, 9},  // below 9.5
		{200, 10}, // from 9 to 10 over 9.5: the crossing
		{210, 11}, // still above: no repeat
	} {
		e.ticks("EVAL:X", s.second, s.price)
	}
	e.wantAlerts("ann", id, stamp(200))
	if got := e.values("ann", id)[0]; got["price"] != 10 || got[smaKey(2)] != 9.5 {
		t.Errorf("the alert carries %v, want price 10 and average 9.5", got)
	}
}

// Deleting a symbol's last stream rule forgets the symbol: a rule created
// later starts clean, with or without a restart, and a symbol that another
// rule still watches keeps its last tick.
func TestDeletingTheLastRuleForgetsTheSymbol(t *testing.T) {
	db := openDB(t)
	e := start(t, db)
	gone := e.rule("ann", "EVAL:D", "gt", 1)
	alsoGone := e.rule("ann", "EVAL:K", "gt", 1)
	kept := e.rule("ann", "EVAL:K", "crosses_above", 8)
	e.ticks("EVAL:D", 10, 7)
	e.ticks("EVAL:K", 10, 7)
	e.remove("ann", gone)
	e.remove("ann", alsoGone)
	fresh := e.rule("ann", "EVAL:D", "crosses_above", 8)

	e = start(t, db)
	e.ticks("EVAL:D", 0, 9) // an earlier time is in order again, and 7 is nothing to cross from
	e.wantAlerts("ann", fresh)
	e.ticks("EVAL:K", 11, 9) // crosses 8 from the 7 before the restart
	e.wantAlerts("ann", kept, stamp(11))

	// A daily rule never watched a tick: deleting it forgets nothing.
	daily := e.create("ann", "EVAL:Z", `{"left":{"indicator":{"name":"sma","interval":"1day"}},"op":"gt","right":{"value":1}}`)
	e.ticks("EVAL:Z", 10, 7)
	e.remove("ann", daily)
	if status, _ := e.post(ticksBody("EVAL:Z", 0, 7)); status != http.StatusBadRequest {
		t.Errorf("an older tick after a daily rule was deleted: %d, want 400", status)
	}
}

// historyAPI is a Twelve Data whose /time_series holds one-minute candles
// with the closes that history returns when a request arrives, the first at
// 14:57 on the day of the tests.
func historyAPI(t *testing.T, history func() []float64) *twelvedata.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/time_series" || r.URL.Query().Get("timezone") != "UTC" || r.URL.Query().Get("order") != "asc" {
			t.Errorf("unexpected history request %s", r.URL)
		}
		closes := history()
		rows := make([]string, len(closes))
		for i, c := range closes {
			at := time.Date(2026, 12, 12, 14, 57+i, 0, 0, time.UTC).Format(time.DateTime)
			rows[i] = fmt.Sprintf(`{"datetime":%q,"close":"%v"}`, at, c)
		}
		// One row twice: the engine counts a candle once.
		_, _ = fmt.Fprintf(w, `{"status":"ok","values":[%s,%s]}`, rows[0], strings.Join(rows, ","))
	}))
	t.Cleanup(srv.Close)
	return twelvedata.NewClient("k", 610, slog.New(slog.DiscardHandler), twelvedata.WithBaseURL(srv.URL))
}

func TestLiveIndicatorStartsFromTheHistory(t *testing.T) {
	ctx := context.Background()
	at := func(minute int) int64 { return time.Date(2026, 12, 12, 15, minute, 0, 0, time.UTC).UnixNano() }
	var e *engine
	live := func(symbol string, price float64, minute int) {
		if err := e.service.Process(ctx, []Tick{{Symbol: symbol, Price: price, Time: at(minute)}}, SkipOlder); err != nil {
			t.Errorf("Process: %v", err)
		}
	}
	// 14:57 to 14:59 are closed at 9, 12 and 15; 15:00 is open at 20.
	var during func()
	e = startWith(t, openDB(t), historyAPI(t, func() []float64 {
		if during != nil {
			during()
		}
		return []float64{9, 12, 15, 20}
	}))
	e.service.now = func() time.Time { return time.Date(2026, 12, 12, 15, 0, 30, 0, time.UTC) }
	above := func(n int, level float64) string {
		return fmt.Sprintf(`{"left":%s,"op":"gt","right":{"value":%v}}`, sma(n), level)
	}
	wantValue := func(id string, want float64) {
		t.Helper()
		values := e.values("ann", id)
		if len(values) != 1 || math.Abs(values[0][smaKey(3)]-want) > 1e-9 {
			t.Errorf("alerts carry %v, want one with the average %v", values, want)
		}
	}

	// Without its history the indicator is unknown, not false: the rule waits.
	first := e.create("ann", "BTC/USD", above(3, 10))
	live("BTC/USD", 50, 0)
	e.wantAlerts("ann", first)
	e.service.warm(ctx, warmKey{"BTC/USD", "1min"})
	live("BTC/USD", 51, 0)
	e.wantAlerts("ann", first, "2026-12-12T15:00:00.000Z")
	wantValue(first, 12) // 9, 12, 15: the open candle is not counted

	// A symbol that stays silent during the open candle: the history's open
	// row is that candle, and the next candle's first tick closes it.
	quiet := e.create("ann", "ETH/USD", above(3, 15.5))
	e.service.warm(ctx, warmKey{"ETH/USD", "1min"})
	live("ETH/USD", 1, 1)
	e.wantAlerts("ann", quiet, "2026-12-12T15:01:00.000Z")
	wantValue(quiet, (12+15+20)/3.0)

	// A candle that a tick closes while the history is on its way is counted
	// once, on top of the history.
	busy := e.create("ann", "SOL/USD", above(3, 18))
	live("SOL/USD", 30, 0)
	during = func() { live("SOL/USD", 40, 1) } // closes 15:00 at 30
	e.service.warm(ctx, warmKey{"SOL/USD", "1min"})
	during = nil
	live("SOL/USD", 41, 1)
	e.wantAlerts("ann", busy, "2026-12-12T15:01:00.000Z")
	wantValue(busy, (12+15+30)/3.0)

	// A reconnect asks for every live history again; Run fetches them.
	for len(e.service.warmQueue) > 0 {
		<-e.service.warmQueue
	}
	e.service.Rewarm()
	e.service.Rewarm() // a history that is already queued is not queued twice
	if got := len(e.service.warmQueue); got != 3 {
		t.Errorf("after a reconnect %d histories are queued, want 3", got)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.service.Run(runCtx)
	}()
	for deadline := time.Now().Add(5 * time.Second); len(e.service.warmQueue) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Run did not fetch the queued histories")
		}
	}
	cancel()
	<-done
}

// The API publishes a candle some seconds after it closes. A history that
// ends just before the last closed candle is fetched again instead of
// starting the indicator one candle short; one that ends long before is a
// closed market and is taken as it is.
func TestLiveIndicatorWaitsForTheLastClosedCandle(t *testing.T) {
	ctx := context.Background()
	closes := []float64{9, 12, 15} // 14:57 to 14:59; 15:00 is closed but not published yet
	e := startWith(t, openDB(t), historyAPI(t, func() []float64 { return closes }))
	now := time.Date(2026, 12, 12, 15, 1, 10, 0, time.UTC)
	e.service.now = func() time.Time { return now }
	live := func(symbol string, price float64) {
		t.Helper()
		if err := e.service.Process(ctx, []Tick{{Symbol: symbol, Price: price, Time: now.Truncate(time.Minute).UnixNano()}}, SkipOlder); err != nil {
			t.Fatalf("Process: %v", err)
		}
	}
	id := e.create("ann", "BTC/USD", `{"left":`+sma(3)+`,"op":"gt","right":{"value":10}}`)
	key := warmKey{"BTC/USD", "1min"}

	e.service.warm(ctx, key)
	live("BTC/USD", 50)
	e.wantAlerts("ann", id) // still waiting: 15:00 is missing
	sr := e.service.seriesOf(key)
	if got := time.Unix(0, sr.retryAt).Sub(now); got != catchUpEvery {
		t.Fatalf("the next fetch is due in %v, want %v", got, catchUpEvery)
	}

	closes = append(closes, 20) // the API has caught up
	e.service.warm(ctx, key)
	live("BTC/USD", 51)
	e.wantAlerts("ann", id, "2026-12-12T15:01:00.000Z")
	if got := e.values("ann", id)[0][smaKey(3)]; math.Abs(got-(12+15+20)/3.0) > 1e-9 {
		t.Errorf("the alert carries %v, want the average of 12, 15 and 20", got)
	}

	// Half an hour later the same history is a market that has closed.
	now = now.Add(30 * time.Minute)
	stale := e.create("ann", "AAPL", `{"left":`+sma(3)+`,"op":"gt","right":{"value":10}}`)
	e.service.warm(ctx, warmKey{"AAPL", "1min"})
	live("AAPL", 1)
	e.wantAlerts("ann", stale, "2026-12-12T15:31:00.000Z")

	// A fetch that fails is tried again later, the rule still waiting.
	failing := startWith(t, openDB(t), twelvedata.NewClient("k", 610, slog.New(slog.DiscardHandler), twelvedata.WithBaseURL("http://127.0.0.1:1")))
	failing.service.now = func() time.Time { return now }
	failing.create("ann", "BTC/USD", `{"left":`+sma(3)+`,"op":"gt","right":{"value":10}}`)
	failing.service.warm(ctx, key)
	if sr := failing.service.seriesOf(key); time.Unix(0, sr.retryAt).Sub(now) != warmupRetry || sr.failures != 1 {
		t.Errorf("after a failed fetch: retry in %v after %d failures, want %v after 1", time.Unix(0, sr.retryAt).Sub(now), sr.failures, warmupRetry)
	}
}
