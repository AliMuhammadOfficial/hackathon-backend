package stream

import (
	"context"
	"database/sql"
	"fmt"
)

// loadActive reads the (rule, symbol) pairs whose condition held when the
// engine last evaluated them.
func loadActive(ctx context.Context, db *sql.DB) (map[stateKey]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT rule_id, symbol FROM rule_state WHERE active`)
	if err != nil {
		return nil, fmt.Errorf("load rule state: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err below reports what matters

	active := make(map[stateKey]bool)
	for rows.Next() {
		var key stateKey
		if err := rows.Scan(&key.ruleID, &key.symbol); err != nil {
			return nil, fmt.Errorf("read rule state: %w", err)
		}
		active[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load rule state: %w", err)
	}
	return active, nil
}

// loadSymbols reads the last tick of every symbol, and its indicator state
// as saveStates wrote it.
func loadSymbols(ctx context.Context, db *sql.DB) (map[string]*symbolState, map[string][]byte, error) {
	rows, err := db.QueryContext(ctx, `SELECT symbol, last_ts, last_price, state FROM symbol_state`)
	if err != nil {
		return nil, nil, fmt.Errorf("load symbol state: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err below reports what matters

	symbols, states := make(map[string]*symbolState), make(map[string][]byte)
	for rows.Next() {
		var symbol string
		var st symbolState
		var state []byte
		if err := rows.Scan(&symbol, &st.Time, &st.Price, &state); err != nil {
			return nil, nil, fmt.Errorf("read symbol state: %w", err)
		}
		symbols[symbol], states[symbol] = &st, state
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("load symbol state: %w", err)
	}
	return symbols, states, nil
}

// saveActive writes the rule states a batch changed, in one statement.
func saveActive(ctx context.Context, tx *sql.Tx, changed map[stateKey]bool) error {
	if len(changed) == 0 {
		return nil
	}
	rules, symbols, active := make([]string, 0, len(changed)), make([]string, 0, len(changed)), make([]bool, 0, len(changed))
	for key, isActive := range changed {
		rules, symbols, active = append(rules, key.ruleID), append(symbols, key.symbol), append(active, isActive)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO rule_state (rule_id, symbol, active)
		SELECT * FROM unnest($1::text[], $2::text[], $3::boolean[])
		ON CONFLICT (rule_id, symbol) DO UPDATE SET active = EXCLUDED.active`,
		rules, symbols, active)
	if err != nil {
		return fmt.Errorf("save %d rule states: %w", len(changed), err)
	}
	return nil
}

// saveSymbols writes the last tick of the symbols a batch ticked, in one
// statement.
func saveSymbols(ctx context.Context, tx *sql.Tx, touched map[string]*symbolState) error {
	symbols, times, prices := make([]string, 0, len(touched)), make([]int64, 0, len(touched)), make([]float64, 0, len(touched))
	for symbol, st := range touched {
		symbols, times, prices = append(symbols, symbol), append(times, st.Time), append(prices, st.Price)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO symbol_state (symbol, last_ts, last_price, state)
		SELECT s, t, p, '{}'::jsonb FROM unnest($1::text[], $2::bigint[], $3::float8[]) AS x(s, t, p)
		ON CONFLICT (symbol) DO UPDATE SET last_ts = EXCLUDED.last_ts, last_price = EXCLUDED.last_price`,
		symbols, times, prices)
	if err != nil {
		return fmt.Errorf("save %d symbol states: %w", len(touched), err)
	}
	return nil
}

// saveStates writes the indicator state of the symbols where it changed. Their
// rows exist: saveSymbols wrote them in the same transaction.
func saveStates(ctx context.Context, tx *sql.Tx, states map[string]string) error {
	if len(states) == 0 {
		return nil
	}
	symbols, encoded := make([]string, 0, len(states)), make([]string, 0, len(states))
	for symbol, state := range states {
		symbols, encoded = append(symbols, symbol), append(encoded, state)
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE symbol_state SET state = x.j::jsonb
		FROM unnest($1::text[], $2::text[]) AS x(s, j)
		WHERE symbol_state.symbol = x.s`,
		symbols, encoded)
	if err != nil {
		return fmt.Errorf("save %d indicator states: %w", len(states), err)
	}
	return nil
}
