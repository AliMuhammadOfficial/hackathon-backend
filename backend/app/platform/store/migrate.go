package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"strings"
	"time"
)

// The migrations are the files 0001_<what>.sql, 0002_<what>.sql and so on,
// with no gap: the number is the schema version the file brings the database
// to.
//
//go:embed migrations/*.sql
var migrations embed.FS

// migrationLock is the key of the PostgreSQL advisory lock that migrate holds.
const migrationLock = 7306_0001

// migrate applies, in order, every migration the database has not seen yet.
//
// It works in one transaction, so the pending files are applied together or
// not at all (PostgreSQL rolls back schema changes too), and under a lock, so
// two engines starting at once do not both apply the same file.
func migrate(ctx context.Context, db *sql.DB) error {
	files, err := migrations.ReadDir("migrations") // sorted by file name
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing once the transaction is committed

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLock); err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (
		version    INTEGER PRIMARY KEY,
		applied_at BIGINT  NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_version: %w", err)
	}
	var current int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if current > len(files) {
		return fmt.Errorf("the database is at schema version %d and this binary only knows %d: it is older than the database", current, len(files))
	}

	for i, file := range files {
		version := i + 1
		if !strings.HasPrefix(file.Name(), fmt.Sprintf("%04d_", version)) {
			return fmt.Errorf("migration %s: want a name that starts with %04d_", file.Name(), version)
		}
		if version <= current {
			continue
		}
		script, err := migrations.ReadFile("migrations/" + file.Name())
		if err != nil {
			return fmt.Errorf("read migration %s: %w", file.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("migration %s: %w", file.Name(), err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_version (version, applied_at) VALUES ($1, $2)`,
			version, time.Now().UnixNano()); err != nil {
			return fmt.Errorf("record migration %s: %w", file.Name(), err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrations: %w", err)
	}
	return nil
}
