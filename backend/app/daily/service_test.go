package daily

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"alertengine/app/rule"
)

// Every public daily and fundamentals case, through the loader, the cache and
// the walk, against a fake API that serves the fixture.
func TestBacktestReproducesThePublicCases(t *testing.T) {
	fx := loadFixture(t)
	api, url := newFakeAPI(t, fx)
	s := newTestService(url, newTestDB(t))
	daily, fundamentals := loadCases(t)
	for _, c := range slices.Concat(daily, fundamentals) {
		t.Run(c.ID, func(t *testing.T) {
			alerts, err := s.Backtest(t.Context(), parseRule(t, c.Rule), c.Days)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := alertKeys(alerts), c.expected(); !slices.Equal(got, want) {
				t.Fatalf("alerts %v, want %v", got, want)
			}
		})
	}
	if api.count("earnings") == 0 {
		t.Error("the fundamentals cases never called /earnings")
	}
}

func TestCandleDatedTodayIsDroppedAndYesterdayKept(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	s := newTestService(url, newTestDB(t))

	candles, kind, err := s.candles(t.Context(), "AAPL", 30)
	if err != nil {
		t.Fatal(err)
	}
	if last := candles[len(candles)-1].date; last != "2026-12-11" {
		t.Errorf("newest candle %s, want 2026-12-11 with the open one dropped", last)
	}
	if kind != testStocks {
		t.Errorf("type %q, want the meta type %q", kind, testStocks)
	}
	if !slices.IsSortedFunc(candles, func(a, b candle) int { return strings.Compare(a.date, b.date) }) {
		t.Error("candles are not oldest first")
	}
	if api.count("time_series") != 1 {
		t.Errorf("%d time_series calls", api.count("time_series"))
	}
}

func TestIndicatorRequestCarriesOutputsize(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	s := newTestService(url, newTestDB(t))
	r := parseRule(t, []byte(`{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}}`))

	if _, err := s.Backtest(t.Context(), r, 30); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"time_series AAPL 35", "rsi AAPL 35"} {
		if !slices.Contains(api.calls, want) {
			t.Errorf("calls %v lack %q", api.calls, want)
		}
	}
}

func TestPricesWithDroppedTrailingZerosParse(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.bodies["time_series/EUR/USD"] = `{"meta":{},"values":[
		{"datetime":"2026-12-11","close":"355"},{"datetime":"2026-12-10","close":"1.085"},{"datetime":"2026-12-09","close":"0.5"}]}`
	s := newTestService(url, newTestDB(t))

	candles, kind, err := s.candles(t.Context(), "EUR/USD", 3)
	if err != nil {
		t.Fatal(err)
	}
	var closes []float64
	for _, c := range candles {
		closes = append(closes, c.close)
	}
	if !slices.Equal(closes, []float64{0.5, 1.085, 355}) || kind != "" {
		t.Fatalf("closes %v type %q, want [0.5 1.085 355] and no type", closes, kind)
	}
}

func TestRepeatedBacktestMakesNoSecondCall(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	db := newTestDB(t)
	r := parseRule(t, []byte(`{"symbols":["AAPL","BTC/USD"],"condition":{"all":[
		{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":60}},
		{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}}]}}`))

	first, err := newTestService(url, db).Backtest(t.Context(), r, 30)
	if err != nil {
		t.Fatal(err)
	}
	calls := api.total()
	if calls == 0 {
		t.Fatal("the first backtest made no call")
	}

	again := newTestService(url, db) // a restart: nothing in memory, the table has it all
	for _, s := range []*Service{again, again} {
		second, err := s.Backtest(t.Context(), r, 30)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(alertKeys(first), alertKeys(second)) {
			t.Fatalf("alerts %v after a restart, were %v", alertKeys(second), alertKeys(first))
		}
	}
	if api.total() != calls {
		t.Fatalf("%d calls after %d: a repeated backtest spent credits", api.total(), calls)
	}
}

// A cached indicator answer that lacks the newest closed candle predates it
// and is fetched once more; an answer just fetched is not.
func TestIndicatorSeriesLackingTheNewestCandleIsFetchedOnce(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.stale = 1
	db := newTestDB(t)
	r := parseRule(t, []byte(`{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":100}}}`))

	if _, err := newTestService(url, db).Backtest(t.Context(), r, 30); err != nil {
		t.Fatal(err)
	}
	if n := api.count("rsi"); n != 1 {
		t.Fatalf("%d rsi calls for a fresh answer, want 1", n)
	}
	if _, err := newTestService(url, db).Backtest(t.Context(), r, 30); err != nil {
		t.Fatal(err)
	}
	if n := api.count("rsi"); n != 2 {
		t.Fatalf("%d rsi calls after the cached answer lacked the newest day, want 2", n)
	}
	if _, err := newTestService(url, db).Backtest(t.Context(), r, 30); err != nil {
		t.Fatal(err)
	}
	if n := api.count("rsi"); n != 2 {
		t.Fatalf("%d rsi calls once the series was complete, want 2", n)
	}
}

func TestIntradayIndicatorIsRefusedWithoutACall(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	s := newTestService(url, newTestDB(t))
	r := parseRule(t, []byte(`{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"5min"}},"op":"lt","right":{"value":30}}}`))

	if _, err := s.Backtest(t.Context(), r, 30); err == nil {
		t.Fatal("no error")
	}
	if api.total() != 0 {
		t.Fatalf("%d calls for a rule that cannot be backtested", api.total())
	}
}

// An operand without an output means the first line of the API's row, in the
// order the API wrote it; an operand with an output means that line.
func TestIndicatorLine(t *testing.T) {
	tests := []struct {
		name, ind, out, row string
		want                float64
	}{
		{"the operand's output", "macd", "macd_signal", `"macd":"1","macd_signal":"2","macd_hist":"3"`, 2},
		{"macd without an output", "macd", "", `"macd":"1","macd_signal":"2","macd_hist":"3"`, 1},
		{"bbands without an output", "bbands", "", `"upper_band":"1","middle_band":"2","lower_band":"3"`, 1},
		{"the API's order, not the alphabet's", "stoch", "", `"slow_k":"1","slow_d":"2"`, 1},
		{"the only line", "ema", "", `"ema":"1"`, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"values":[{"datetime":"2026-12-11",` + tt.row + `}]}`
			series, err := indicatorSeries([]byte(body), &rule.Indicator{Name: tt.ind, Output: tt.out})
			if err != nil || series["2026-12-11"] != tt.want {
				t.Fatalf("got %v, %v; want %v on 2026-12-11", series, err, tt.want)
			}
		})
	}
}

// The earnings shortcut: an ETF's earnings are missing whatever the API
// says, and any other instrument uses what it returns.
func TestEarningsAreMissingForAnETFOnly(t *testing.T) {
	fx := loadFixture(t)
	api, url := newFakeAPI(t, fx)
	r := parseRule(t, []byte(`{"symbols":["SPY"],"condition":{"all":[
		{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}},
		{"left":{"price":{}},"op":"crosses_below","right":{"indicator":{"name":"sma","interval":"1day","time_period":20}}}]}}`))
	db := newTestDB(t)

	etf, err := newTestService(url, db).Backtest(t.Context(), r, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(etf) != 0 || api.count("earnings") != 0 {
		t.Fatalf("an ETF gave %v after %d earnings calls, want none", etf, api.count("earnings"))
	}

	api.types["SPY"] = testStocks
	stock, err := newTestService(url, newTestDB(t)).Backtest(t.Context(), r, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(stock) == 0 {
		t.Fatal("a stock gave no alert although its earnings are positive and the price crosses below the SMA")
	}
}

func TestRefusedFieldEndpointLeavesTheOtherSymbolsReporting(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			api, url := newFakeAPI(t, loadFixture(t))
			api.refuse["earnings/MSFT"] = status
			s := newTestService(url, newTestDB(t))
			r := parseRule(t, []byte(`{"symbols":["AAPL","MSFT"],"condition":{"all":[
				{"left":{"field":"earnings.earnings.0.eps_actual"},"op":"gt","right":{"value":0}},
				{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":45}}]}}`))

			alerts, err := s.Backtest(t.Context(), r, 30)
			if err != nil {
				t.Fatal(err)
			}
			got := alertKeys(alerts)
			if len(got) == 0 || slices.ContainsFunc(got, func(k string) bool { return k[:4] == "MSFT" }) {
				t.Fatalf("alerts %v, want AAPL's only", got)
			}
		})
	}
}

func TestFieldReadsTheWrapperAndAnUnknownSymbolIsMissing(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.bodies["statistics/AAPL"] = `{"meta":{},"statistics":{"valuations_metrics":{"trailing_pe":"31.5"}}}`
	s := newTestService(url, newTestDB(t))

	got, ok, err := s.field(t.Context(), "AAPL", "statistics.valuations_metrics.trailing_pe", testStocks)
	if err != nil || !ok || got != 31.5 {
		t.Fatalf("got %v, %v, %v, want 31.5 from the wrapper", got, ok, err)
	}
	if _, ok, err := s.field(t.Context(), "MSFT", "statistics.valuations_metrics.trailing_pe", testStocks); ok || err != nil {
		t.Fatalf("MSFT: %v, %v, want a missing value for an unknown symbol", ok, err)
	}
}
