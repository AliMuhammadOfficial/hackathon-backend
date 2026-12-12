package rule

import (
	_ "embed" // the indicator catalogue below
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"alertengine/app/indicator"
)

// ValidationError is a rule the owner has to fix. Its message starts with the
// JSON path of the offending value, so that the API can return it as the
// reason of a 400.
type ValidationError struct {
	Message string
}

// Error returns the message, "<path>: <what is wrong>".
func (e *ValidationError) Error() string { return e.Message }

// invalid builds the ValidationError for the value at path.
func invalid(path, format string, args ...any) error {
	return &ValidationError{Message: path + ": " + fmt.Sprintf(format, args...)}
}

// maxDepth bounds the nesting of a condition. Each level is parsed again
// from its raw bytes, so unbounded depth would cost quadratic time.
const maxDepth = 100

// streamIntervals are the intervals of the live stream; DailyInterval is the
// only other one.
var streamIntervals = slices.SortedFunc(maps.Keys(StreamIntervals), func(a, b string) int {
	return int(StreamIntervals[a] - StreamIntervals[b]) // shortest first, for messages
})

// closeSeries is the only price series the stream indicators are computed on.
const closeSeries = "close"

// reservedParams are the API query parameters the engine sets itself, so an
// indicator operand may not send them.
var reservedParams = map[string]bool{
	"symbol": true, "outputsize": true, "order": true, "format": true,
	"timezone": true, "start_date": true, "end_date": true, "apikey": true,
}

// indicatorsJSON is the output names of every indicator of the API's
// GET /technical_indicators, by indicator name.
//
//go:embed indicators.json
var indicatorsJSON []byte

// indicatorOutputs is indicatorsJSON, decoded once at start.
var indicatorOutputs = func() map[string][]string {
	var outputs map[string][]string
	if err := json.Unmarshal(indicatorsJSON, &outputs); err != nil {
		panic("rule: indicators.json is not a JSON object of string lists: " + err.Error())
	}
	return outputs
}()

// operandParsers is every operand kind: the key of its object, and the
// function that builds it from that key's value. A new operand is one entry
// here.
var operandParsers = map[string]func(path string, raw json.RawMessage) (*Operand, error){
	OperandValue:     parseValue,
	OperandPrice:     parsePrice,
	OperandIndicator: parseIndicator,
	OperandField:     parseField,
}

// Parse validates the body of POST /users/{user_id}/rules and returns the rule
// it describes: Name, Symbols, Condition (as posted), Root and Kind. ID,
// UserID and CreatedAt stay empty. The error is a *ValidationError.
func Parse(body []byte) (*Rule, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return nil, invalid("body", "must be a JSON object")
	}

	r := &Rule{}
	if raw, ok := top["name"]; ok {
		name, err := stringOf("name", raw)
		if err != nil {
			return nil, err
		}
		r.Name = name
	}

	raw, ok := top["symbols"]
	if !ok {
		return nil, invalid("symbols", "required: a non-empty array of symbols")
	}
	symbols, err := parseSymbols(raw)
	if err != nil {
		return nil, err
	}
	r.Symbols = symbols

	raw, ok = top["condition"]
	if !ok {
		return nil, invalid("condition", "required")
	}
	r.Root, r.Kind, err = ParseCondition(raw)
	if err != nil {
		return nil, err
	}
	r.Condition = raw
	return r, nil
}

// ParseCondition parses a condition read back from the database, and
// validates it the way Parse does.
func ParseCondition(raw json.RawMessage) (*Node, Kind, error) {
	root, err := parseNode("condition", raw, 1)
	if err != nil {
		return nil, "", err
	}

	var daily, intraday bool
	for _, o := range root.Operands() {
		switch {
		case o.Kind == OperandField:
			daily = true
		case o.Kind == OperandIndicator && o.Indicator.Interval == DailyInterval:
			daily = true
		case o.Kind == OperandIndicator:
			intraday = true
		}
	}
	if daily && intraday {
		return nil, "", invalid("condition", "mixes daily operands (a %q indicator or a field) with intraday indicators; use one or the other", DailyInterval)
	}
	if daily {
		return root, KindDaily, nil
	}
	return root, KindStream, nil
}

// MaxSymbolLen is the longest symbol a rule or a tick may name, in bytes. A
// symbol is a primary key in PostgreSQL, which refuses keys of a few thousand
// bytes; no market symbol comes near this.
const MaxSymbolLen = 128

// parseSymbols reads a non-empty array of non-empty strings, trimmed and
// de-duplicated, in the order posted.
func parseSymbols(raw json.RawMessage) ([]string, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil || len(items) == 0 {
		return nil, invalid("symbols", "must be a non-empty array of symbols")
	}
	symbols := make([]string, 0, len(items))
	for i, item := range items {
		path := fmt.Sprintf("symbols[%d]", i)
		symbol, err := stringOf(path, item)
		if err != nil {
			return nil, err
		}
		symbol = strings.TrimSpace(symbol)
		if symbol == "" {
			return nil, invalid(path, "must not be empty")
		}
		if len(symbol) > MaxSymbolLen {
			return nil, invalid(path, "must be at most %d bytes", MaxSymbolLen)
		}
		if !slices.Contains(symbols, symbol) {
			symbols = append(symbols, symbol)
		}
	}
	return symbols, nil
}

// stringOf reads a JSON string that PostgreSQL can store: no U+0000.
func stringOf(path string, raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || string(raw) == "null" {
		return "", invalid(path, "must be a string")
	}
	return checkText(path, s)
}

// checkText rejects text that PostgreSQL TEXT and JSONB cannot hold.
func checkText(path, s string) (string, error) {
	if strings.ContainsRune(s, 0) {
		return "", invalid(path, "must not contain the character U+0000")
	}
	return s, nil
}

// parseNode reads a group or a comparison. depth is 1 for the root.
func parseNode(path string, raw json.RawMessage, depth int) (*Node, error) {
	if depth > maxDepth {
		return nil, invalid(path, "is nested deeper than %d levels", maxDepth)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, invalid(path, "must be an object with all, any, or left, op and right")
	}
	for key := range fields {
		switch key {
		case "all", "any", "left", "op", "right":
		default:
			return nil, invalid(path, "unknown key %q (a node has all, any, or left, op and right)", key)
		}
	}

	_, hasAll := fields["all"]
	_, hasAny := fields["any"]
	_, hasCompare := fields["left"]
	_, hasOp := fields["op"]
	_, hasRight := fields["right"]
	compare := hasCompare || hasOp || hasRight
	groups := 0
	for _, present := range []bool{hasAll, hasAny, compare} {
		if present {
			groups++
		}
	}
	switch {
	case groups == 0:
		return nil, invalid(path, "must have all, any, or left, op and right")
	case groups > 1:
		return nil, invalid(path, "must be exactly one of all, any, or a comparison with left, op and right")
	}

	n := &Node{}
	var err error
	switch {
	case hasAll:
		n.All, err = parseChildren(path+".all", fields["all"], depth)
	case hasAny:
		n.Any, err = parseChildren(path+".any", fields["any"], depth)
	default:
		err = parseComparison(path, fields, n)
	}
	if err != nil {
		return nil, err
	}
	return n, nil
}

// parseChildren reads the non-empty array under all or any.
func parseChildren(path string, raw json.RawMessage, depth int) ([]*Node, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, invalid(path, "must be a non-empty array of conditions")
	}
	children := make([]*Node, 0, len(items))
	for i, item := range items {
		child, err := parseNode(fmt.Sprintf("%s[%d]", path, i), item, depth+1)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	return children, nil
}

// parseComparison fills n with the comparison in fields.
func parseComparison(path string, fields map[string]json.RawMessage, n *Node) error {
	for _, key := range []string{"left", "op", "right"} {
		if _, ok := fields[key]; !ok {
			return invalid(path+"."+key, "required")
		}
	}
	op, err := stringOf(path+".op", fields["op"])
	if err != nil {
		return err
	}
	if !IsOperator(op) {
		return invalid(path+".op", "unknown operator %q (supported: %s)", op, strings.Join(Operators(), ", "))
	}
	n.Op = op
	if n.Left, err = parseOperand(path+".left", fields["left"]); err != nil {
		return err
	}
	n.Right, err = parseOperand(path+".right", fields["right"])
	return err
}

// parseOperand reads an object with exactly one key, a known operand kind.
func parseOperand(path string, raw json.RawMessage) (*Operand, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		return nil, invalid(path, "must be an object with exactly one key (%s)", supportedOperands())
	}
	for kind, value := range fields {
		parse, ok := operandParsers[kind]
		if !ok {
			return nil, invalid(path, "unknown operand %q (supported: %s)", kind, supportedOperands())
		}
		return parse(path+"."+kind, value)
	}
	panic("unreachable: fields has one key")
}

func supportedOperands() string {
	return strings.Join(slices.Sorted(maps.Keys(operandParsers)), ", ")
}

// parseValue reads a constant: a JSON number, never a string. encoding/json
// rejects a number that overflows float64, so the result is always finite.
func parseValue(path string, raw json.RawMessage) (*Operand, error) {
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil || string(raw) == "null" {
		return nil, invalid(path, "must be a finite number")
	}
	return NewValue(v), nil
}

// parsePrice reads the price operand, which has no parameters.
func parsePrice(path string, raw json.RawMessage) (*Operand, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 0 {
		return nil, invalid(path, "must be an empty object")
	}
	return NewPrice(), nil
}

// parseField reads a fundamentals path, "<endpoint>.<path in its response>".
func parseField(path string, raw json.RawMessage) (*Operand, error) {
	field, err := stringOf(path, raw)
	if err != nil {
		return nil, err
	}
	segments := strings.Split(field, ".")
	if len(segments) < 2 || slices.Contains(segments, "") {
		return nil, invalid(path, "must be <endpoint>.<path> with at least two non-empty segments, for example statistics.valuations_metrics.trailing_pe")
	}
	return NewField(field), nil
}

// parseIndicator reads an indicator operand. Its name, interval and output
// are the engine's; every other key is a parameter for the API.
func parseIndicator(path string, raw json.RawMessage) (*Operand, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, invalid(path, "must be an object with name and interval")
	}

	ind := Indicator{Params: make(map[string]string)}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		keyPath := path + "." + key
		if _, err := checkText(keyPath, key); err != nil {
			return nil, err
		}
		value := fields[key]
		switch key {
		case "name", "interval", "output":
			s, ok := value.(string)
			if !ok || s == "" {
				return nil, invalid(keyPath, "must be a non-empty string")
			}
			if _, err := checkText(keyPath, s); err != nil {
				return nil, err
			}
			switch key {
			case "name":
				ind.Name = s
			case "interval":
				ind.Interval = s
			default:
				ind.Output = s
			}
		default:
			if reservedParams[key] {
				return nil, invalid(keyPath, "is set by the engine and cannot be sent")
			}
			param, err := paramText(keyPath, value)
			if err != nil {
				return nil, err
			}
			ind.Params[key] = param
		}
	}
	if ind.Name == "" {
		return nil, invalid(path+".name", "required")
	}
	if ind.Interval == "" {
		return nil, invalid(path+".interval", "required")
	}
	if err := checkIndicator(path, ind); err != nil {
		return nil, err
	}
	return NewIndicator(ind), nil
}

// paramText writes an indicator parameter the way the API takes it in a query.
func paramText(path string, value any) (string, error) {
	switch v := value.(type) {
	case string:
		return checkText(path, v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	return "", invalid(path, "must be a string, a number or a boolean")
}

// checkIndicator applies the rules that tie an indicator's name, interval and
// output together.
func checkIndicator(path string, ind Indicator) error {
	supported := append(slices.Clone(streamIntervals), DailyInterval)
	if !slices.Contains(supported, ind.Interval) {
		return invalid(path+".interval", "unsupported interval %q (supported: %s)", ind.Interval, strings.Join(supported, ", "))
	}

	outputs, known := indicatorOutputs[ind.Name]
	if ind.Interval == DailyInterval {
		if !known {
			return invalid(path+".name", "unknown indicator %q", ind.Name)
		}
	} else {
		// The stream computes its indicators itself: app/indicator knows
		// which exist and which parameters each takes.
		if !slices.Contains(indicator.Names(), ind.Name) {
			return invalid(path+".name", "indicator %q is not available on the stream (supported: %s)",
				ind.Name, strings.Join(indicator.Names(), ", "))
		}
		if series, ok := ind.Params["series_type"]; ok && series != closeSeries {
			return invalid(path+".series_type", "stream indicators are computed on %q only", closeSeries)
		}
		if _, err := indicator.New(ind.Name, ind.Params); err != nil {
			return invalid(path, "%s", err.Error())
		}
	}
	if known && ind.Output != "" && !slices.Contains(outputs, ind.Output) {
		return invalid(path+".output", "unknown output %q of %s (supported: %s)", ind.Output, ind.Name, strings.Join(outputs, ", "))
	}
	return nil
}
