// Package rule holds the rule model: the condition tree and its validation,
// the evaluator that the stream and the backtest share, and the rules API.
package rule

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Kind says which part of the engine evaluates a rule.
type Kind string

const (
	KindStream Kind = "stream" // on every tick of its symbols
	KindDaily  Kind = "daily"  // on closed daily candles
)

// DailyInterval is the indicator interval of daily rules. Every other
// supported interval belongs to the stream.
const DailyInterval = "1day"

// StreamIntervals are the candle lengths a stream rule may name. The stream
// builds its candles on multiples of the length, in UTC. A new interval is
// one entry here.
var StreamIntervals = map[string]time.Duration{
	"1min":  time.Minute,
	"5min":  5 * time.Minute,
	"15min": 15 * time.Minute,
	"30min": 30 * time.Minute,
	"1h":    time.Hour,
}

// The operand kinds: the one key an operand object has in a rule.
const (
	OperandValue     = "value"
	OperandPrice     = "price"
	OperandIndicator = "indicator"
	OperandField     = "field"
)

// ErrNotFound means that the user has no rule with that id.
var ErrNotFound = errors.New("rule not found")

// Rule is a rule as its owner posted it, plus what the engine derived from it.
type Rule struct {
	ID        string
	UserID    string
	Name      string
	Symbols   []string
	Condition json.RawMessage // as posted; the list returns it unchanged
	Root      *Node           // Condition, parsed
	Kind      Kind
	CreatedAt int64 // unix nanoseconds
}

// Node is one node of a condition tree: a group, when All or Any is not
// empty, and otherwise the comparison Left Op Right.
type Node struct {
	All   []*Node
	Any   []*Node
	Left  *Operand
	Op    string
	Right *Operand
}

// Operands returns every operand of the tree, left to right.
func (n *Node) Operands() []*Operand {
	if n.Left != nil {
		return []*Operand{n.Left, n.Right}
	}
	var all []*Operand
	for _, child := range append(n.All, n.Any...) {
		all = append(all, child.Operands()...)
	}
	return all
}

// Operand is one side of a comparison. Kind says which of the other fields
// is in use. Build one with NewValue, NewPrice, NewIndicator or NewField.
type Operand struct {
	Kind      string
	Value     float64    // OperandValue
	Indicator *Indicator // OperandIndicator
	Field     string     // OperandField: "<endpoint>.<path in its response>"
	key       string
}

// Indicator is an indicator operand: an API indicator on the candles of one
// interval.
type Indicator struct {
	Name     string
	Interval string
	Output   string            // which output of an indicator with several; "" is its default
	Params   map[string]string // the operand's other keys, as the API takes them in a query
}

// NewValue returns a constant operand.
func NewValue(v float64) *Operand {
	return &Operand{Kind: OperandValue, Value: v, key: strconv.FormatFloat(v, 'f', -1, 64)}
}

// NewPrice returns the price operand.
func NewPrice() *Operand {
	return &Operand{Kind: OperandPrice, key: OperandPrice}
}

// NewIndicator returns an indicator operand. Its key reads like a call, for
// example "rsi(5min,time_period=14)" or "macd.macd_signal(1day)".
func NewIndicator(ind Indicator) *Operand {
	names := make([]string, 0, len(ind.Params))
	for name := range ind.Params {
		names = append(names, name)
	}
	sort.Strings(names)

	var key strings.Builder
	key.WriteString(ind.Name)
	if ind.Output != "" {
		key.WriteString("." + ind.Output)
	}
	key.WriteString("(" + ind.Interval)
	for _, name := range names {
		key.WriteString("," + name + "=" + ind.Params[name])
	}
	key.WriteString(")")
	return &Operand{Kind: OperandIndicator, Indicator: &ind, key: key.String()}
}

// NewField returns a fundamentals operand for path, "<endpoint>.<path>".
func NewField(path string) *Operand {
	return &Operand{Kind: OperandField, Field: path, key: path}
}

// Key identifies the operand among the operands of all rules: two operands
// with the same key always have the same value for a symbol. It is how a data
// source looks a value up and how an alert's "values" names it.
func (o *Operand) Key() string { return o.key }
