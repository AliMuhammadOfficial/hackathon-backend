// Package store connects to the engine's PostgreSQL database and keeps its
// schema up to date.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
)

const (
	// maxConns keeps the pool well below PostgreSQL's default limit of 100
	// connections.
	maxConns = 20

	// connectTimeout is how long Open waits for the database to accept
	// connections: after a reboot the engine and the database start together.
	connectTimeout = 30 * time.Second
)

// Open connects to the PostgreSQL database at url, waiting for it to accept
// connections, and applies every migration the database has not seen yet.
func Open(ctx context.Context, url string) (*sql.DB, error) {
	db, err := sql.Open("pgx", url) // connects, and reads the URL, at the first use
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)

	if err := waitReady(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("connect to database: %w", err), db.Close())
	}
	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// waitReady pings the database until it answers. It gives up with the last
// error after connectTimeout, and at once when waiting cannot help: the
// server answered and refused the user, the password or the database name.
func waitReady(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	for {
		err := db.PingContext(ctx)
		if err == nil {
			return nil
		}
		// SQLSTATE classes 28 (invalid authorization) and 3D (invalid catalog name).
		var refused *pgconn.PgError
		if errors.As(err, &refused) && (strings.HasPrefix(refused.Code, "28") || strings.HasPrefix(refused.Code, "3D")) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(500 * time.Millisecond):
		}
	}
}
