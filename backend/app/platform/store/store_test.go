package store

import (
	"context"
	"net/url"
	"testing"
	"time"

	"alertengine/app/platform/store/storetest"
)

// A database that answers but will never let the engine in is not waited for.
func TestOpenGivesUpAtOnceOnAMissingDatabase(t *testing.T) {
	u, err := url.Parse(storetest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/no_such_database"

	start := time.Now()
	db, err := Open(context.Background(), u.String())
	if err == nil {
		_ = db.Close()
		t.Fatal("Open succeeded on a database that does not exist")
	}
	if waited := time.Since(start); waited > connectTimeout/2 {
		t.Errorf("Open took %v to fail, want it to give up at once", waited)
	}
}

func TestOpenMigratesOnceAndKeepsCommittedWrites(t *testing.T) {
	ctx := context.Background()
	dsn := storetest.URL(t)

	first, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := first.ExecContext(ctx,
		`INSERT INTO rule_state (rule_id, symbol, active) VALUES ('r1', 'EVAL:A', true)`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Opening the same database again must find the schema and leave it alone.
	second, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	var active bool
	if err := second.QueryRowContext(ctx,
		`SELECT active FROM rule_state WHERE rule_id = 'r1' AND symbol = 'EVAL:A'`).Scan(&active); err != nil {
		t.Fatalf("read back the committed row: %v", err)
	}
	if !active {
		t.Error("active = false, want the committed true")
	}

	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var applied int
	if err := second.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_version`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != len(files) {
		t.Errorf("schema_version has %d rows, want one per migration file (%d)", applied, len(files))
	}
}
