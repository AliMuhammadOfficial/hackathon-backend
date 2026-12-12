package daily

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"alertengine/app/rule"
)

const (
	priceRule = `{"symbols":["AAPL","MSFT"],"condition":{"left":{"price":{}},"op":"crosses_below","right":{"indicator":{"name":"sma","interval":"1day","time_period":20}}}}`
	rsiRule   = `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"5min"}},"op":"lt","right":{"value":30}}}`
)

// backtestResponse serves one rule through the controller and calls
// GET target on it.
func backtestResponse(t *testing.T, url, ruleJSON, target string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := parseRule(t, []byte(ruleJSON))
	getRule := func(_ context.Context, userID, ruleID string) (*rule.Rule, error) {
		if userID != "u1" || ruleID != "r1" {
			return nil, rule.ErrNotFound
		}
		return r, nil
	}
	engine := gin.New()
	NewController(newTestService(url, newTestDB(t)), getRule).Register(engine)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestBacktestEndpoint(t *testing.T) {
	const ok = "/users/u1/rules/r1/backtest"
	tests := []struct {
		name   string
		rule   string
		target string
		setup  func(*fakeAPI)
		status int
	}{
		{"an unknown rule", priceRule, "/users/u1/rules/nope/backtest", nil, http.StatusNotFound},
		{"another user's rule", priceRule, "/users/u2/rules/r1/backtest", nil, http.StatusNotFound},
		{"days that is not a number", priceRule, ok + "?days=many", nil, http.StatusBadRequest},
		{"days below 1", priceRule, ok + "?days=0", nil, http.StatusBadRequest},
		{"days above 1000", priceRule, ok + "?days=1001", nil, http.StatusBadRequest},
		{"days empty", priceRule, ok + "?days=", nil, http.StatusBadRequest},
		{"an intraday indicator", rsiRule, ok, nil, http.StatusBadRequest},
		{"days defaults to 30", priceRule, ok, nil, http.StatusOK},
		{"days 1000", priceRule, ok + "?days=1000", nil, http.StatusOK},
		{"the API fails", priceRule, ok, func(a *fakeAPI) { a.refuse["time_series/AAPL"] = http.StatusInternalServerError }, http.StatusBadGateway},
		{"the API rejects the key", priceRule, ok, func(a *fakeAPI) { a.refuse["time_series/AAPL"] = http.StatusUnauthorized }, http.StatusBadGateway},
		{"one symbol is unknown to the API", priceRule, ok, func(a *fakeAPI) { a.refuse["time_series/AAPL"] = http.StatusNotFound }, http.StatusOK},
		{"the API does not allow a symbol", priceRule, ok, func(a *fakeAPI) { a.refuse["time_series/AAPL"] = http.StatusForbidden }, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api, url := newFakeAPI(t, loadFixture(t))
			if tt.setup != nil {
				tt.setup(api)
			}
			rec := backtestResponse(t, url, tt.rule, tt.target)
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body %s: %v", rec.Body, err)
			}
			if _, has := body["error"]; has != (tt.status != http.StatusOK) {
				t.Fatalf("body %s: the error field does not match the status", rec.Body)
			}
		})
	}
}

func TestBacktestAnswersWithTheOtherSymbolsWhenOneIsUnknown(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.refuse["time_series/AAPL"] = http.StatusNotFound

	rec := backtestResponse(t, url, priceRule, "/users/u1/rules/r1/backtest")
	var body struct {
		Alerts []Alert `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if got := alertKeys(body.Alerts); len(got) == 0 || slices.ContainsFunc(got, func(k string) bool { return !strings.HasPrefix(k, "MSFT ") }) {
		t.Fatalf("alerts %v, want MSFT's alone, and some", got)
	}
}

func TestBacktestFailureReasonHasNoKeyOrURL(t *testing.T) {
	api, url := newFakeAPI(t, loadFixture(t))
	api.refuse["time_series/AAPL"] = http.StatusInternalServerError

	reason := backtestResponse(t, url, priceRule, "/users/u1/rules/r1/backtest").Body.String()
	for _, secret := range []string{"test-key", "http://", "apikey"} {
		if strings.Contains(reason, secret) {
			t.Errorf("the reason %s contains %q", reason, secret)
		}
	}
}
