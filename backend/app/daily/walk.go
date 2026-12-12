package daily

import "alertengine/app/rule"

// source is a rule.Source over the loaded candles of one symbol at candle i.
type source struct {
	data *symbolData
	i    int
}

// Value is the operand at candle i: the close for price, the API's value on
// that date for an indicator, the one fundamentals value for a field.
func (s source) Value(o *rule.Operand) (float64, bool) { return s.at(o, s.i) }

// Prev is the operand at the candle before; the oldest candle has none.
func (s source) Prev(o *rule.Operand) (float64, bool) {
	if s.i == 0 {
		return 0, false
	}
	return s.at(o, s.i-1)
}

func (s source) at(o *rule.Operand, i int) (float64, bool) {
	c := s.data.candles[i]
	switch o.Kind {
	case rule.OperandPrice:
		return c.close, true
	case rule.OperandIndicator:
		v, ok := s.data.indicators[o.Key()][c.date]
		return v, ok
	case rule.OperandField:
		v, ok := s.data.fields[o.Key()] // a fundamentals value does not change from day to day
		return v, ok
	}
	return 0, false
}

// walk evaluates the rule on every loaded candle of a symbol, oldest first,
// with the state false before the first, so that state and previous values
// are carried into the window. It returns the alerts dated in the last days
// candles. Nothing is rounded.
func walk(root *rule.Node, symbol string, data *symbolData, days int) []Alert {
	var alerts []Alert
	firstInWindow := max(0, len(data.candles)-days)
	active := false
	for i, c := range data.candles {
		src := source{data: data, i: i}
		var fire bool
		fire, active = rule.Transition(active, rule.Evaluate(root, src))
		if fire && i >= firstInWindow {
			alerts = append(alerts, Alert{Symbol: symbol, TriggeredAt: c.date, Values: rule.Values(root, src)})
		}
	}
	return alerts
}
