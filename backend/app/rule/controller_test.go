package rule

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alertengine/app/platform/httpx"
)

// call sends one request to the router and returns the status and the body.
func call(t *testing.T, h http.Handler, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func newRouter(t *testing.T) http.Handler {
	t.Helper()
	s, _ := newService(t, openDB(t))
	r := httpx.NewRouter(slog.New(slog.DiscardHandler))
	NewController(s).Register(r)
	return r
}

func TestControllerRoundTrip(t *testing.T) {
	h := newRouter(t)

	status, out := call(t, h, http.MethodPost, "/users/u1/rules", streamBody)
	var created struct {
		RuleID string `json:"rule_id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil || status != http.StatusCreated || created.RuleID == "" {
		t.Fatalf("POST = %d %s", status, out)
	}

	status, out = call(t, h, http.MethodGet, "/users/u1/rules", "")
	var listed struct {
		Rules []struct {
			RuleID    string          `json:"rule_id"`
			Name      string          `json:"name"`
			Symbols   []string        `json:"symbols"`
			Condition json.RawMessage `json:"condition"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil || status != http.StatusOK || len(listed.Rules) != 1 {
		t.Fatalf("GET = %d %s", status, out)
	}
	got := listed.Rules[0]
	if got.RuleID != created.RuleID || got.Name != "s" || len(got.Symbols) != 2 || !strings.Contains(string(got.Condition), `"gt"`) {
		t.Fatalf("listed rule = %+v", got)
	}

	status, out = call(t, h, http.MethodDelete, "/users/u1/rules/"+created.RuleID, "")
	if status != http.StatusNoContent || out != "" {
		t.Fatalf("DELETE = %d %q", status, out)
	}
	status, out = call(t, h, http.MethodGet, "/users/u1/rules", "")
	if status != http.StatusOK || out != `{"rules":[]}` {
		t.Fatalf("GET after DELETE = %d %s", status, out)
	}
}

func TestControllerErrors(t *testing.T) {
	h := newRouter(t)
	_, out := call(t, h, http.MethodPost, "/users/u1/rules", streamBody)
	var created struct {
		RuleID string `json:"rule_id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, method, path, body string
		want                     int
		wantError                string // a prefix of the message; empty: not checked
	}{
		{"broken JSON", http.MethodPost, "/users/u1/rules", `{"name": `, 400, "request body is not valid JSON"},
		{"empty symbols", http.MethodPost, "/users/u1/rules", `{"symbols":[],"condition":{}}`, 400, "symbols:"},
		{"unknown operand names its path", http.MethodPost, "/users/u1/rules",
			`{"symbols":["A"],"condition":{"all":[{"left":{"price":{}},"op":"gt","right":{"value":1}},{"left":{"vibes":{}},"op":"gt","right":{"value":1}}]}}`,
			400, `condition.all[1].left: unknown operand "vibes" (supported: field, indicator, price, value)`},
		{"unknown user lists nothing", http.MethodGet, "/users/nobody/rules", "", 200, ""},
		{"another user cannot delete", http.MethodDelete, "/users/u2/rules/" + created.RuleID, "", 404, "rule not found"},
		{"unknown rule", http.MethodDelete, "/users/u1/rules/nope", "", 404, "rule not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, out := call(t, h, tt.method, tt.path, tt.body)
			if status != tt.want {
				t.Fatalf("status = %d, want %d: %s", status, tt.want, out)
			}
			if tt.wantError == "" {
				return
			}
			var e struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal([]byte(out), &e); err != nil || !strings.HasPrefix(e.Error, tt.wantError) {
				t.Fatalf("body = %s, want an error starting %q", out, tt.wantError)
			}
		})
	}

	// the other user's rule is still there, and the unknown user got [].
	if _, out := call(t, h, http.MethodGet, "/users/u1/rules", ""); !strings.Contains(out, created.RuleID) {
		t.Fatalf("u1's rule is gone: %s", out)
	}
	if _, out := call(t, h, http.MethodGet, "/users/nobody/rules", ""); out != `{"rules":[]}` {
		t.Fatalf("unknown user got %s", out)
	}
}
