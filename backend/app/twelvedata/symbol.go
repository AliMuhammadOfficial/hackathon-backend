// Package twelvedata talks to the Twelve Data API: REST calls behind the
// credit gate, and the price WebSocket.
package twelvedata

import "strings"

// EvalPrefix starts the symbols that exist only for POST /eval/ticks. They
// are never sent to Twelve Data, over REST or the WebSocket.
const EvalPrefix = "EVAL:"

// IsEval reports whether symbol is an eval symbol.
func IsEval(symbol string) bool { return strings.HasPrefix(symbol, EvalPrefix) }
