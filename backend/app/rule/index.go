package rule

import (
	"slices"
	"sync"
)

// Index is the engine's in-memory list of stream rules by symbol, so that a
// tick meets only the rules that watch its symbol.
//
// Its mutex is the engine mutex. It guards the index and all stream state
// (rule state, symbol state). Tick processing, rule creation and rule
// deletion each hold it for their whole unit of work, and take it before
// they open a database transaction, never after. Every method below expects
// the caller to hold it.
type Index struct {
	sync.Mutex
	byID     map[string]*Rule
	bySymbol map[string][]*Rule
}

// NewIndex returns an empty index.
func NewIndex() *Index {
	return &Index{byID: make(map[string]*Rule), bySymbol: make(map[string][]*Rule)}
}

// Add puts a rule in the index. Daily rules are left out: no tick evaluates
// them.
func (x *Index) Add(r *Rule) {
	if r.Kind != KindStream {
		return
	}
	x.byID[r.ID] = r
	for _, symbol := range r.Symbols {
		x.bySymbol[symbol] = append(x.bySymbol[symbol], r)
	}
}

// Remove takes a rule out of the index and returns it, or nil when the index
// does not hold it.
func (x *Index) Remove(ruleID string) *Rule {
	r := x.byID[ruleID]
	if r == nil {
		return nil
	}
	delete(x.byID, ruleID)
	for _, symbol := range r.Symbols {
		// A new slice: one returned by ForSymbol is never changed.
		rest := slices.DeleteFunc(slices.Clone(x.bySymbol[symbol]), func(o *Rule) bool { return o.ID == ruleID })
		if len(rest) == 0 {
			delete(x.bySymbol, symbol)
		} else {
			x.bySymbol[symbol] = rest
		}
	}
	return r
}

// WatchedOnlyBy returns the symbols that no stream rule but ruleID watches.
func (x *Index) WatchedOnlyBy(ruleID string) []string {
	r := x.byID[ruleID]
	if r == nil {
		return nil
	}
	var symbols []string
	for _, symbol := range r.Symbols {
		if !slices.ContainsFunc(x.bySymbol[symbol], func(o *Rule) bool { return o.ID != ruleID }) {
			symbols = append(symbols, symbol)
		}
	}
	return symbols
}

// ForSymbol returns the stream rules that watch symbol. The caller must not
// change the slice.
func (x *Index) ForSymbol(symbol string) []*Rule { return x.bySymbol[symbol] }

// Len returns the number of stream rules.
func (x *Index) Len() int { return len(x.byID) }
