package rule

import (
	"math"
	"sort"
)

// Source gives the evaluator the operands' values for one symbol at one step,
// a tick or a daily candle, and at the step before it. The stream and the
// backtest each have one; a new data source is these two methods.
//
// It is never asked for a constant.
type Source interface {
	// Value is the operand's value at this step. It is false when the
	// operand has none: a field path that does not exist for the symbol, an
	// indicator that is not warmed up yet.
	Value(o *Operand) (float64, bool)
	// Prev is the operand's value at the previous tick or candle, and false
	// when there was none.
	Prev(o *Operand) (float64, bool)
}

// sides is both sides of a comparison at this step and at the one before.
type sides struct {
	left, right         float64
	prevLeft, prevRight float64
	hasPrev             bool // false: there is no previous step to cross from
}

// operators is every comparison operator. A new one is one entry here.
var operators = map[string]func(sides) bool{
	"gt":  func(s sides) bool { return s.left > s.right },
	"gte": func(s sides) bool { return s.left >= s.right },
	"lt":  func(s sides) bool { return s.left < s.right },
	"lte": func(s sides) bool { return s.left <= s.right },
	"crosses_above": func(s sides) bool {
		return s.hasPrev && s.prevLeft <= s.prevRight && s.left > s.right
	},
	"crosses_below": func(s sides) bool {
		return s.hasPrev && s.prevLeft >= s.prevRight && s.left < s.right
	},
}

// Operators returns the names of the supported operators, sorted.
func Operators() []string {
	names := make([]string, 0, len(operators))
	for name := range operators {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// IsOperator reports whether name is a supported operator.
func IsOperator(name string) bool {
	_, ok := operators[name]
	return ok
}

// Evaluate reports whether the condition holds at the source's step. A
// comparison with a missing value on either side is false, never an error.
func Evaluate(n *Node, src Source) bool {
	switch {
	case len(n.All) > 0:
		for _, child := range n.All {
			if !Evaluate(child, src) {
				return false
			}
		}
		return true
	case len(n.Any) > 0:
		for _, child := range n.Any {
			if Evaluate(child, src) {
				return true
			}
		}
		return false
	}

	var s sides
	var ok bool
	if s.left, ok = value(n.Left, src); !ok {
		return false
	}
	if s.right, ok = value(n.Right, src); !ok {
		return false
	}
	var hasLeft, hasRight bool
	s.prevLeft, hasLeft = prev(n.Left, src)
	s.prevRight, hasRight = prev(n.Right, src)
	s.hasPrev = hasLeft && hasRight
	return operators[n.Op](s) // the parser accepts only names in the map
}

// Values returns the value of every operand of the condition that is not a
// constant and has a value at the source's step, by Operand.Key. It is what
// an alert reports as "values".
func Values(n *Node, src Source) map[string]float64 {
	values := make(map[string]float64)
	for _, o := range n.Operands() {
		if o.Kind == OperandValue {
			continue
		}
		// JSON has no NaN or infinity; neither ever satisfies a comparison.
		if v, ok := src.Value(o); ok && !math.IsNaN(v) && !math.IsInf(v, 0) {
			values[o.Key()] = v
		}
	}
	return values
}

// Transition applies one evaluation to a rule's state for a symbol. The rule
// fires when its condition goes from false to true, and can fire again only
// after the condition has been false.
func Transition(wasActive, isTrue bool) (fire, active bool) {
	return isTrue && !wasActive, isTrue
}

func value(o *Operand, src Source) (float64, bool) {
	if o.Kind == OperandValue {
		return o.Value, true
	}
	return src.Value(o)
}

// A constant was the same at the previous step, if there was one; whether
// there was one is the other side's answer.
func prev(o *Operand, src Source) (float64, bool) {
	if o.Kind == OperandValue {
		return o.Value, true
	}
	return src.Prev(o)
}
