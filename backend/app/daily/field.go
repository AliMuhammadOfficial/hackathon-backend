package daily

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	earningsEndpoint = "earnings"
	etfType          = "ETF"
	pathSeparator    = "."
)

// field returns the value of a field operand, "<endpoint>.<path in its
// response>", for symbol. ok is false when the value is missing: the API
// refuses the symbol, the path is not in the answer, or it is not a number.
// Only a failure of the API itself is an error.
func (s *Service) field(ctx context.Context, symbol, path, instrument string) (value float64, ok bool, err error) {
	endpoint, rest, _ := strings.Cut(path, pathSeparator)
	// shortcut: /earnings has data for ETFs but the brief treats it as missing
	// (Q11); drop this when the organisers answer that an ETF's earnings count.
	if endpoint == earningsEndpoint && instrument == etfType {
		return 0, false, nil
	}

	body, _, err := s.fetch(ctx, endpoint, url.Values{"symbol": {symbol}}, false)
	if missing(err) {
		s.logger.Info("backtest field is missing", "symbol", symbol, "field", path, "reason", err)
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return 0, false, fmt.Errorf("decode %s answer: %w", endpoint, err)
	}
	value, ok = valueIn(root, endpoint, rest)
	return value, ok, nil
}

// valueIn finds the path rest in an endpoint's answer: in the answer itself,
// and when it is not there, in the object under the key named like the
// endpoint, because the brief's paths name that key for some endpoints and not
// for others (statistics.valuations_metrics.trailing_pe sits under a
// "statistics" wrapper).
func valueIn(root any, endpoint, rest string) (float64, bool) {
	segments := strings.Split(rest, pathSeparator)
	node, found := resolve(root, segments)
	if object, isObject := root.(map[string]any); !found && isObject {
		node, found = resolve(object[endpoint], segments)
	}
	if !found {
		return 0, false
	}
	return number(node)
}

// resolve follows path from node. A segment indexes an array only when the
// current node is an array; on an object it is a key, even a digit-leading one.
func resolve(node any, path []string) (any, bool) {
	for _, segment := range path {
		switch n := node.(type) {
		case map[string]any:
			child, ok := n[segment]
			if !ok {
				return nil, false
			}
			node = child
		case []any:
			i, err := strconv.Atoi(segment)
			if err != nil || i < 0 || i >= len(n) {
				return nil, false
			}
			node = n[i]
		default:
			return nil, false
		}
	}
	return node, true
}

// number reads a JSON number or a numeric string. Null, anything else, and
// NaN or infinity are not numbers.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}
