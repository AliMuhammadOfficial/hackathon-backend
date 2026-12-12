package rule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// ruleColumns is what a Rule is read from, in the order scanRule takes it.
const ruleColumns = "rule_id, user_id, name, symbols, condition, kind, created_at"

// insertRule stores a new rule.
func insertRule(ctx context.Context, db *sql.DB, r *Rule) error {
	symbols, err := json.Marshal(r.Symbols)
	if err != nil {
		return fmt.Errorf("encode symbols: %w", err)
	}
	// JSONB parameters go as strings: pgx sends a []byte as bytea.
	_, err = db.ExecContext(ctx,
		"INSERT INTO rules ("+ruleColumns+") VALUES ($1, $2, $3, $4, $5, $6, $7)",
		r.ID, r.UserID, r.Name, string(symbols), string(r.Condition), string(r.Kind), r.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert rule: %w", err)
	}
	return nil
}

// selectRules returns the rules that match the WHERE clause, oldest first.
func selectRules(ctx context.Context, db *sql.DB, where string, args ...any) ([]*Rule, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+ruleColumns+" FROM rules "+where+" ORDER BY created_at, rule_id", args...)
	if err != nil {
		return nil, fmt.Errorf("select rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var rules []*Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("select rules: %w", err)
	}
	return rules, nil
}

// scanRule reads one row of ruleColumns and parses its condition.
func scanRule(rows *sql.Rows) (*Rule, error) {
	var r Rule
	var symbols, condition []byte
	var kind string
	if err := rows.Scan(&r.ID, &r.UserID, &r.Name, &symbols, &condition, &kind, &r.CreatedAt); err != nil {
		return nil, fmt.Errorf("scan rule: %w", err)
	}
	if err := json.Unmarshal(symbols, &r.Symbols); err != nil {
		return nil, fmt.Errorf("decode symbols of rule %s: %w", r.ID, err)
	}
	r.Condition = condition
	r.Kind = Kind(kind)
	root, _, err := ParseCondition(condition)
	if err != nil {
		return nil, fmt.Errorf("stored condition of rule %s: %w", r.ID, err)
	}
	r.Root = root
	return &r, nil
}

// deleteRule removes a user's rule, its rule_state rows and the symbol_state
// of the symbols it leaves unwatched in one transaction, and returns what the
// rule was (without its condition). It returns ErrNotFound when the user has
// no such rule.
func deleteRule(ctx context.Context, db *sql.DB, userID, ruleID string, unwatched []string) (*Rule, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin delete: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // after Commit it does nothing

	r := &Rule{ID: ruleID, UserID: userID}
	var kind string
	var symbols []byte
	err = tx.QueryRowContext(ctx,
		"DELETE FROM rules WHERE rule_id = $1 AND user_id = $2 RETURNING kind, symbols",
		ruleID, userID).Scan(&kind, &symbols)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("delete rule: %w", err)
	}
	if err := json.Unmarshal(symbols, &r.Symbols); err != nil {
		return nil, fmt.Errorf("decode symbols of rule %s: %w", ruleID, err)
	}
	r.Kind = Kind(kind)

	if _, err := tx.ExecContext(ctx, "DELETE FROM rule_state WHERE rule_id = $1", ruleID); err != nil {
		return nil, fmt.Errorf("delete rule state: %w", err)
	}
	if len(unwatched) > 0 {
		// A symbol's last tick belongs to the stream rules that watch it. When
		// the last of them goes, so does the tick: a rule created later must
		// not cross from that price, not even after a restart. The caller
		// names the symbols from the index: finding them here would read
		// every rule while the engine waits.
		if _, err := tx.ExecContext(ctx, "DELETE FROM symbol_state WHERE symbol = ANY($1)", unwatched); err != nil {
			return nil, fmt.Errorf("delete symbol state: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delete: %w", err)
	}
	return r, nil
}

// countRules returns how many rules are stored, of all users.
func countRules(ctx context.Context, db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM rules").Scan(&n); err != nil {
		return 0, fmt.Errorf("count rules: %w", err)
	}
	return n, nil
}
