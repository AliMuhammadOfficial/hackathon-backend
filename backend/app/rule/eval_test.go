package rule

import "testing"

// step is a Source over fixed values: now and prev by operand key.
type step struct {
	now, prev map[string]float64
}

func (s step) Value(o *Operand) (float64, bool) { v, ok := s.now[o.Key()]; return v, ok }
func (s step) Prev(o *Operand) (float64, bool)  { v, ok := s.prev[o.Key()]; return v, ok }

func cmp(left *Operand, op string, right *Operand) *Node {
	return &Node{Left: left, Op: op, Right: right}
}

func prices(prev, now float64) step {
	return step{now: map[string]float64{"price": now}, prev: map[string]float64{"price": prev}}
}

func TestOperators(t *testing.T) {
	tests := []struct {
		op        string
		prev, now float64 // the price, against a level of 10
		want      bool
	}{
		{"gt", 0, 11, true}, {"gt", 0, 10, false},
		{"gte", 0, 10, true}, {"gte", 0, 9, false},
		{"lt", 0, 9, true}, {"lt", 0, 10, false},
		{"lte", 0, 10, true}, {"lte", 0, 11, false},
		{"crosses_above", 9, 11, true},
		{"crosses_above", 10, 11, true}, // equal on the previous step still crosses
		{"crosses_above", 11, 12, false},
		{"crosses_above", 9, 10, false}, // reaching the level is not above it
		{"crosses_below", 11, 9, true},
		{"crosses_below", 10, 9, true},
		{"crosses_below", 9, 8, false},
		{"crosses_below", 11, 10, false},
	}
	for _, tt := range tests {
		got := Evaluate(cmp(NewPrice(), tt.op, NewValue(10)), prices(tt.prev, tt.now))
		if got != tt.want {
			t.Errorf("price %v then %v %s 10 = %v, want %v", tt.prev, tt.now, tt.op, got, tt.want)
		}
	}
	if got := len(Operators()); got != len(operators) {
		t.Errorf("Operators() lists %d names, want %d", got, len(operators))
	}
}

func TestCrossingNeedsAPreviousStep(t *testing.T) {
	first := step{now: map[string]float64{"price": 5}} // the symbol's first tick
	for _, level := range []float64{0, 3} {
		if Evaluate(cmp(NewPrice(), "crosses_above", NewValue(level)), first) {
			t.Errorf("crosses_above %v fired on a first step: a missing previous price is not 0", level)
		}
	}
	if !Evaluate(cmp(NewPrice(), "gt", NewValue(0)), first) {
		t.Error("gt needs no previous step and must hold on the first one")
	}
}

func TestMissingValueIsFalse(t *testing.T) {
	rsi := NewIndicator(Indicator{Name: "rsi", Interval: "5min", Params: map[string]string{"time_period": "14"}})
	src := prices(1, 2) // has a price, has no RSI yet
	if Evaluate(cmp(rsi, "lt", NewValue(30)), src) {
		t.Error("a comparison with a missing left value is true")
	}
	if Evaluate(cmp(NewValue(30), "gt", rsi), src) {
		t.Error("a comparison with a missing right value is true")
	}
	if Evaluate(cmp(NewPrice(), "lte", rsi), src) || Evaluate(cmp(NewPrice(), "gte", rsi), src) {
		t.Error("a missing value compares as a number")
	}
}

func TestGroups(t *testing.T) {
	yes := cmp(NewPrice(), "gt", NewValue(1))
	no := cmp(NewPrice(), "lt", NewValue(1))
	src := prices(2, 2)
	tests := []struct {
		name string
		node *Node
		want bool
	}{
		{"all of true", &Node{All: []*Node{yes, yes}}, true},
		{"all with one false", &Node{All: []*Node{yes, no}}, false},
		{"any with one true", &Node{Any: []*Node{no, yes}}, true},
		{"any of false", &Node{Any: []*Node{no, no}}, false},
		{"any inside all", &Node{All: []*Node{yes, {Any: []*Node{no, {All: []*Node{yes, yes}}}}}}, true},
		{"all inside any", &Node{Any: []*Node{no, {All: []*Node{yes, no}}}}, false},
	}
	for _, tt := range tests {
		if got := Evaluate(tt.node, src); got != tt.want {
			t.Errorf("%s = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestValuesNamesWhatWasRead(t *testing.T) {
	sma := NewIndicator(Indicator{Name: "sma", Interval: "1day", Params: map[string]string{"time_period": "20"}})
	missing := NewField("earnings.earnings.0.surprise_prc")
	node := &Node{All: []*Node{cmp(NewPrice(), "lt", sma), cmp(missing, "gt", NewValue(5))}}
	src := step{now: map[string]float64{"price": 9, sma.Key(): 10}}

	got := Values(node, src)
	if len(got) != 2 || got["price"] != 9 || got["sma(1day,time_period=20)"] != 10 {
		t.Errorf("Values = %v, want the price and the SMA by key, no constant and no missing field", got)
	}
}

func TestTransition(t *testing.T) {
	tests := []struct{ was, is, fire, active bool }{
		{false, true, true, true},   // becomes true: fires
		{true, true, false, true},   // stays true: no repeat
		{true, false, false, false}, // becomes false: re-armed
		{false, false, false, false},
	}
	for _, tt := range tests {
		fire, active := Transition(tt.was, tt.is)
		if fire != tt.fire || active != tt.active {
			t.Errorf("Transition(%v, %v) = %v, %v, want %v, %v", tt.was, tt.is, fire, active, tt.fire, tt.active)
		}
	}
}

func TestIndex(t *testing.T) {
	x := NewIndex()
	a := &Rule{ID: "a", Kind: KindStream, Symbols: []string{"EUR/USD", "BTC/USD"}}
	b := &Rule{ID: "b", Kind: KindStream, Symbols: []string{"EUR/USD"}}
	x.Add(a)
	x.Add(b)
	x.Add(&Rule{ID: "d", Kind: KindDaily, Symbols: []string{"EUR/USD"}})

	if got := x.ForSymbol("EUR/USD"); len(got) != 2 {
		t.Fatalf("EUR/USD has %d rules, want the 2 stream rules", len(got))
	}
	if x.Remove("a") != a || x.Remove("a") != nil || x.Remove("d") != nil {
		t.Error("Remove must return the stream rule once, and nil for a rule it does not hold")
	}
	if got := x.ForSymbol("EUR/USD"); len(got) != 1 || got[0] != b {
		t.Errorf("EUR/USD after removing a = %v, want only b", got)
	}
	if len(x.ForSymbol("BTC/USD")) != 0 || x.Len() != 1 {
		t.Errorf("BTC/USD still has rules or Len = %d, want 1", x.Len())
	}
}
