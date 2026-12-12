package alert

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"alertengine/app/platform/httpx"
	"alertengine/app/platform/store"
	"alertengine/app/platform/store/storetest"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), storetest.URL(t))
	if err != nil {
		t.Fatalf("open the test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// insert commits alerts the way the engine does: inside a transaction.
func insert(t *testing.T, db *sql.DB, repo *Repository, alerts ...Alert) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Insert(ctx, tx, alerts); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func at(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t.UnixNano()
}

// get calls GET /users/{user}/alerts with the query and returns status and body.
func get(t *testing.T, repo *Repository, user, query string) (int, map[string]json.RawMessage) {
	t.Helper()
	router := httpx.NewRouter(slog.New(slog.DiscardHandler))
	NewController(repo).Register(router)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/"+user+"/alerts"+query, nil))
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the answer is not a JSON object: %s", rec.Body)
	}
	return rec.Code, body
}

func listed(t *testing.T, repo *Repository, user, query string) []alertBody {
	t.Helper()
	status, body := get(t, repo, user, query)
	if status != http.StatusOK {
		t.Fatalf("GET alerts%s = %d %s", query, status, body["error"])
	}
	var alerts []alertBody
	if err := json.Unmarshal(body["alerts"], &alerts); err != nil || alerts == nil {
		t.Fatalf(`"alerts" is not an array: %s`, body["alerts"])
	}
	return alerts
}

func ids(alerts []alertBody) []string {
	out := make([]string, len(alerts))
	for i, a := range alerts {
		out[i] = a.AlertID
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListFiltersAndOrders(t *testing.T) {
	db := openDB(t)
	repo := NewRepository(db)
	// Written in this order; the two at 10:00:01 share their instant, and
	// their ids sort the other way round.
	insert(t, db, repo,
		Alert{ID: "z-first", UserID: "ann", RuleID: "r1", Symbol: "EVAL:A", TriggeredAt: at("2026-12-12T09:59:59Z"), DetectedAt: at("2026-12-12T10:00:01Z"), Values: map[string]float64{"price": 1.0852}},
		Alert{ID: "a-second", UserID: "ann", RuleID: "r1", Symbol: "EVAL:A", TriggeredAt: at("2026-12-12T09:59:59Z"), DetectedAt: at("2026-12-12T10:00:01Z")},
		Alert{ID: "early", UserID: "ann", RuleID: "r2", Symbol: "EVAL:B", TriggeredAt: at("2026-12-12T09:00:00Z"), DetectedAt: at("2026-12-12T10:00:00.5Z")},
		Alert{ID: "bobs", UserID: "bob", RuleID: "r3", Symbol: "EVAL:A", TriggeredAt: at("2026-12-12T09:00:00Z"), DetectedAt: at("2026-12-12T10:00:01Z")},
	)

	tests := []struct {
		name, user, query string
		want              []string
	}{
		{"no since: all of the user's, by detection then insertion", "ann", "", []string{"early", "z-first", "a-second"}},
		{"since is inclusive", "ann", "?since=2026-12-12T10:00:01Z", []string{"z-first", "a-second"}},
		{"six fractional digits, as the eval script sends", "ann", "?since=" + url.QueryEscape("2026-12-12T10:00:00.500001+00:00"), []string{"z-first", "a-second"}},
		{"nine fractional digits", "ann", "?since=2026-12-12T10:00:00.500000000Z", []string{"early", "z-first", "a-second"}},
		{"after everything", "ann", "?since=2026-12-12T10:00:01.001Z", []string{}},
		{"another user sees only their own", "bob", "", []string{"bobs"}},
		{"an unknown user has none", "nobody", "", []string{}},
		{"a year before the unix epoch means everything", "ann", "?since=0001-01-01T00:00:00Z", []string{"early", "z-first", "a-second"}},
	}
	for _, tt := range tests {
		if got := ids(listed(t, repo, tt.user, tt.query)); !equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}

	first := listed(t, repo, "ann", "?since=2026-12-12T10:00:01Z")[0]
	if first.RuleID != "r1" || first.Symbol != "EVAL:A" || first.Values["price"] != 1.0852 {
		t.Errorf("first alert = %+v, want rule r1, EVAL:A and its price", first)
	}
	if empty := listed(t, repo, "ann", "")[2]; empty.Values == nil {
		t.Error(`an alert stored without values shows "values": null, want an object`)
	}
}

func TestBadSinceIsRefused(t *testing.T) {
	repo := NewRepository(openDB(t))
	for _, since := range []string{"yesterday", "2026-12-12", "1765533600", "2026-12-12T10:00:00"} {
		status, body := get(t, repo, "ann", "?since="+since)
		if status != http.StatusBadRequest || len(body["error"]) == 0 {
			t.Errorf("since=%s: %d %s, want 400 with an error", since, status, body["error"])
		}
	}
}

// The eval script's Python reads three or six fractional digits, nothing else.
func TestInstantsHaveExactlyThreeFractionalDigits(t *testing.T) {
	db := openDB(t)
	repo := NewRepository(db)
	insert(t, db, repo,
		Alert{ID: "a", UserID: "u", TriggeredAt: at("2026-12-12T15:00:00Z"), DetectedAt: at("2026-12-12T15:00:01Z")},
		Alert{ID: "b", UserID: "u", TriggeredAt: at("2026-12-12T15:00:00.48Z"), DetectedAt: at("2026-12-12T15:00:02Z")},
		Alert{ID: "c", UserID: "u", TriggeredAt: at("2026-12-12T15:00:00.5Z"), DetectedAt: at("2026-12-12T15:00:03.123456789Z")},
	)
	got := listed(t, repo, "u", "")
	want := []struct{ triggered, detected string }{
		{"2026-12-12T15:00:00.000Z", "2026-12-12T15:00:01.000Z"},
		{"2026-12-12T15:00:00.480Z", "2026-12-12T15:00:02.000Z"},
		{"2026-12-12T15:00:00.500Z", "2026-12-12T15:00:03.123Z"},
	}
	for i, w := range want {
		if got[i].TriggeredAt != w.triggered || got[i].DetectedAt != w.detected {
			t.Errorf("alert %d: triggered_at %s, detected_at %s; want %s and %s", i, got[i].TriggeredAt, got[i].DetectedAt, w.triggered, w.detected)
		}
	}
}

func TestInsertKeepsOneAlertPerDedupeKey(t *testing.T) {
	db := openDB(t)
	repo := NewRepository(db)
	daily := Alert{ID: "d1", UserID: "u", RuleID: "r", Symbol: "AAPL", TriggeredAt: 1, DetectedAt: 1, DedupeKey: "r|AAPL|2026-12-11"}
	insert(t, db, repo, daily)
	again := daily
	again.ID = "d2"
	insert(t, db, repo, again, Alert{ID: "t1", UserID: "u", DetectedAt: 2}, Alert{ID: "t2", UserID: "u", DetectedAt: 3})

	if got := ids(listed(t, repo, "u", "")); !equal(got, []string{"d1", "t1", "t2"}) {
		t.Errorf("got %v, want the daily alert once and both tick alerts", got)
	}
	if n, err := repo.Count(context.Background()); err != nil || n != 3 {
		t.Errorf("Count = %d, %v, want 3", n, err)
	}
}
