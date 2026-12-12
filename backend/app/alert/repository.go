// Package alert stores the alerts the engine raised and serves them to their
// users.
package alert

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// Alert is one firing of a rule for a symbol.
type Alert struct {
	ID          string
	UserID      string
	RuleID      string
	Symbol      string
	TriggeredAt int64 // unix nanoseconds: the time of the tick or candle that fired the rule
	DetectedAt  int64 // unix nanoseconds: the server clock when the engine saw it
	Values      map[string]float64
	DedupeKey   string // set where the firing has a natural key (a daily candle); "" for a tick
}

// Repository reads and writes the alerts table.
type Repository struct {
	db *sql.DB
}

// NewRepository returns the repository of the alerts in db.
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// Insert writes alerts in tx, in order, in one statement. It takes the
// transaction from its caller because an alert is committed together with
// the rule state change that caused it: that is what makes it exactly-once.
// An alert whose DedupeKey is already stored is left out.
func (r *Repository) Insert(ctx context.Context, tx *sql.Tx, alerts []Alert) error {
	if len(alerts) == 0 {
		return nil
	}
	n := len(alerts)
	ids, users, rules, symbols := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	triggered, detected := make([]int64, n), make([]int64, n)
	vals, keys := make([]string, n), make([]string, n)
	for i, a := range alerts {
		encoded, err := json.Marshal(a.Values)
		if err != nil {
			return fmt.Errorf("encode the values of alert %s: %w", a.ID, err)
		}
		if a.Values == nil {
			encoded = []byte("{}")
		}
		ids[i], users[i], rules[i], symbols[i] = a.ID, a.UserID, a.RuleID, a.Symbol
		triggered[i], detected[i] = a.TriggeredAt, a.DetectedAt
		vals[i], keys[i] = string(encoded), a.DedupeKey
	}
	// ORDER BY n: seq, which breaks ties in the list, follows the order given.
	_, err := tx.ExecContext(ctx, `
		INSERT INTO alerts (alert_id, user_id, rule_id, symbol, triggered_at, detected_at, vals, dedupe_key)
		SELECT a, u, r, s, t, d, v::jsonb, NULLIF(k, '')
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::bigint[], $6::bigint[], $7::text[], $8::text[])
		     WITH ORDINALITY AS x(a, u, r, s, t, d, v, k, n)
		ORDER BY n
		ON CONFLICT (dedupe_key) DO NOTHING`,
		ids, users, rules, symbols, triggered, detected, vals, keys)
	if err != nil {
		return fmt.Errorf("insert %d alerts: %w", n, err)
	}
	return nil
}

// List returns the user's alerts detected at or after since, in unix
// nanoseconds, oldest first. Alerts detected in the same instant come back
// in the order they were written: alert ids are random and say nothing.
func (r *Repository) List(ctx context.Context, userID string, since int64) ([]Alert, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT alert_id, rule_id, symbol, triggered_at, detected_at, vals
		FROM alerts
		WHERE user_id = $1 AND detected_at >= $2
		ORDER BY detected_at, seq`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err below reports what matters

	alerts := []Alert{}
	for rows.Next() {
		a := Alert{UserID: userID}
		var vals []byte
		if err := rows.Scan(&a.ID, &a.RuleID, &a.Symbol, &a.TriggeredAt, &a.DetectedAt, &vals); err != nil {
			return nil, fmt.Errorf("read an alert: %w", err)
		}
		if err := json.Unmarshal(vals, &a.Values); err != nil {
			return nil, fmt.Errorf("decode the values of alert %s: %w", a.ID, err)
		}
		alerts = append(alerts, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	return alerts, nil
}

// Count returns the number of alerts of all users.
func (r *Repository) Count(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alerts`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count alerts: %w", err)
	}
	return n, nil
}
