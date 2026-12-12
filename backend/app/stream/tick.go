// Package stream is the live side of the engine: ticks from the WebSocket
// and from POST /eval/ticks enter through Service.Process, which evaluates
// the stream rules of each tick's symbol and saves the alerts.
package stream

// Tick is one price of one symbol.
type Tick struct {
	Symbol string
	Price  float64
	Time   int64 // unix nanoseconds
}

// OlderPolicy says what Process does with a tick that is older than the last
// tick of its symbol.
type OlderPolicy int

const (
	RejectOlder OlderPolicy = iota // refuse the whole batch: POST /eval/ticks
	SkipOlder                      // drop that tick: the WebSocket
)
