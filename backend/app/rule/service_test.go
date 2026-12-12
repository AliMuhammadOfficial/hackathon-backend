package rule

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"alertengine/app/platform/store"
	"alertengine/app/platform/store/storetest"
)

const (
	streamBody = `{"name":"s","symbols":["EUR/USD","BTC/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`
	dailyBody  = `{"name":"d","symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}}`
)

func newService(t *testing.T, db *sql.DB) (*Service, *Index) {
	t.Helper()
	index := NewIndex()
	return NewService(db, index), index
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), storetest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestServiceRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, index := newService(t, openDB(t))

	created, err := s.Create(ctx, "u1", []byte(streamBody))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "u1", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "s" || got.Kind != KindStream || got.Root == nil || len(got.Symbols) != 2 || got.CreatedAt == 0 {
		t.Fatalf("Get = %+v", got)
	}
	if n := len(index.ForSymbol("EUR/USD")); n != 1 {
		t.Fatalf("index has %d rules for EUR/USD, want 1", n)
	}

	if err := s.Delete(ctx, "u1", created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "u1", created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: %v", err)
	}
	if index.Len() != 0 {
		t.Fatalf("index holds %d rules after Delete", index.Len())
	}
}

func TestServiceUsersAreSeparate(t *testing.T) {
	ctx := context.Background()
	s, index := newService(t, openDB(t))
	created, err := s.Create(ctx, "u1", []byte(streamBody))
	if err != nil {
		t.Fatal(err)
	}

	if rules, err := s.List(ctx, "u2"); err != nil || len(rules) != 0 {
		t.Fatalf("List of another user = %v, %v", rules, err)
	}
	if _, err := s.Get(ctx, "u2", created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get by another user: %v", err)
	}
	if err := s.Delete(ctx, "u2", created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete by another user: %v", err)
	}
	if err := s.Delete(ctx, "u1", "no-such-rule"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete of an unknown rule: %v", err)
	}
	if index.Len() != 1 {
		t.Fatalf("index holds %d rules, want the one that was not deleted", index.Len())
	}
}

func TestServiceListOrder(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t, openDB(t))
	var ids []string
	for range 3 {
		r, err := s.Create(ctx, "u1", []byte(streamBody))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	rules, err := s.List(ctx, "u1")
	if err != nil || len(rules) != 3 {
		t.Fatalf("List = %d rules, %v", len(rules), err)
	}
	for i, r := range rules {
		if r.ID != ids[i] {
			t.Fatalf("rule %d is %s, want %s (creation order)", i, r.ID, ids[i])
		}
	}
}

func TestServiceCreateRejectsInvalidBody(t *testing.T) {
	s, index := newService(t, openDB(t))
	_, err := s.Create(context.Background(), "u1", []byte(`{"symbols":[]}`))
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error = %v, want a *ValidationError", err)
	}
	if index.Len() != 0 {
		t.Fatal("an invalid rule reached the index")
	}
}

func TestServiceDeleteRemovesRuleState(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	s, _ := newService(t, db)
	kept, err := s.Create(ctx, "u1", []byte(streamBody))
	if err != nil {
		t.Fatal(err)
	}
	gone, err := s.Create(ctx, "u1", []byte(streamBody))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{kept.ID, gone.ID} {
		if _, err := db.ExecContext(ctx, "INSERT INTO rule_state (rule_id, symbol, active) VALUES ($1, 'EUR/USD', TRUE), ($1, 'BTC/USD', FALSE)", id); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Delete(ctx, "u1", gone.ID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{gone.ID: 0, kept.ID: 2} {
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM rule_state WHERE rule_id = $1", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("rule_state rows of %s = %d, want %d", id, n, want)
		}
	}
}

func TestServiceHooksAndIndex(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	s, index := newService(t, db)
	var created, deleted []*Rule
	s.OnCreate(func(r *Rule) {
		if index.TryLock() { // the mutex must already be held
			index.Unlock()
			t.Error("create hook ran without the engine mutex")
		}
		created = append(created, r)
	})
	s.OnDelete(func(r *Rule) {
		if index.TryLock() {
			index.Unlock()
			t.Error("delete hook ran without the engine mutex")
		}
		deleted = append(deleted, r)
	})

	stream, err := s.Create(ctx, "u1", []byte(streamBody))
	if err != nil {
		t.Fatal(err)
	}
	daily, err := s.Create(ctx, "u1", []byte(dailyBody))
	if err != nil {
		t.Fatal(err)
	}
	if daily.Kind != KindDaily || index.Len() != 1 || len(index.ForSymbol("AAPL")) != 0 {
		t.Fatalf("a daily rule must not be in the index: kind %s, index %d", daily.Kind, index.Len())
	}
	if len(created) != 2 {
		t.Fatalf("create hook ran %d times, want 2", len(created))
	}

	if err := s.Delete(ctx, "u1", daily.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "u1", stream.ID); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 || deleted[0].ID != daily.ID || deleted[0].Kind != KindDaily || deleted[0].UserID != "u1" || deleted[0].Symbols[0] != "AAPL" {
		t.Fatalf("delete hook got %+v", deleted)
	}
	if err := s.Delete(ctx, "u1", stream.ID); !errors.Is(err, ErrNotFound) || len(deleted) != 2 {
		t.Fatalf("a failed delete ran the hook: %v", err)
	}
}

func TestServiceLoadRebuildsIndex(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	first, _ := newService(t, db)
	for _, b := range []string{streamBody, dailyBody} {
		if _, err := first.Create(ctx, "u1", []byte(b)); err != nil {
			t.Fatal(err)
		}
	}

	second, index := newService(t, db)
	var loaded []*Rule
	second.OnCreate(func(r *Rule) { loaded = append(loaded, r) })
	if err := second.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 {
		t.Fatalf("hook ran for %d rules, want 2", len(loaded))
	}
	if index.Len() != 1 || len(index.ForSymbol("EUR/USD")) != 1 || len(index.ForSymbol("BTC/USD")) != 1 {
		t.Fatalf("index after Load: %d stream rules", index.Len())
	}
}
