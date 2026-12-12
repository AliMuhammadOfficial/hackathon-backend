package daily

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"alertengine/app/rule"
)

// fixtureData builds the walk's input for one symbol from the fixture, the
// way the loader would from API answers: every row of the fixture is a closed
// candle, and the indicator columns are the API's rsi and sma at time_period
// 14 and 20.
func fixtureData(fx *fixture, symbol string, operands []*rule.Operand) *symbolData {
	data := &symbolData{indicators: map[string]map[string]float64{}, fields: map[string]float64{}}
	for _, row := range fx.Candles[symbol] {
		data.candles = append(data.candles, candle{date: row.Date, close: row.Close})
	}
	for _, o := range operands {
		if o.Kind != rule.OperandIndicator {
			continue
		}
		series := map[string]float64{}
		for _, row := range fx.Candles[symbol] {
			switch o.Indicator.Name {
			case "rsi":
				series[row.Date] = row.RSI
			case "sma":
				series[row.Date] = row.SMA
			}
		}
		data.indicators[o.Key()] = series
	}
	return data
}

// The walk alone, fed from the fixture, reproduces the public daily cases.
func TestWalkReproducesTheDailyCases(t *testing.T) {
	fx := loadFixture(t)
	daily, _ := loadCases(t)
	for _, c := range daily {
		t.Run(c.ID, func(t *testing.T) {
			r := parseRule(t, c.Rule)
			var alerts []Alert
			for _, symbol := range r.Symbols {
				alerts = append(alerts, walk(r.Root, symbol, fixtureData(fx, symbol, r.Root.Operands()), c.Days)...)
			}
			if got, want := alertKeys(alerts), c.expected(); !slices.Equal(got, want) {
				t.Fatalf("alerts %v, want %v", got, want)
			}
		})
	}
}

func TestWalkCarriesStateIntoTheWindow(t *testing.T) {
	root := &rule.Node{Left: rule.NewPrice(), Op: "gt", Right: rule.NewValue(5)}
	tests := []struct {
		name   string
		closes []float64
		want   int // alerts in a window of the last 3 candles
	}{
		{"true the day before the window and on its first day", []float64{1, 6, 6, 6, 6}, 0},
		{"true before the window and false inside it, then true again", []float64{1, 6, 6, 1, 6}, 1},
		{"turns true on the first day of the window", []float64{1, 1, 6, 6, 6}, 1},
		{"already true on the oldest candle", []float64{6, 6, 6, 6, 6}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := &symbolData{}
			for i, c := range tt.closes {
				data.candles = append(data.candles, candle{date: "2026-12-0" + strconv.Itoa(i+1), close: c})
			}
			if got := len(walk(root, "X", data, 3)); got != tt.want {
				t.Fatalf("%d alerts, want %d", got, tt.want)
			}
		})
	}
}

func TestWalkReportsTheOperandValues(t *testing.T) {
	fx := loadFixture(t)
	root := parseNode(t, json.RawMessage(`{"left":{"price":{}},"op":"crosses_below","right":{"indicator":{"name":"sma","interval":"1day","time_period":20}}}`))
	alerts := walk(root, "AAPL", fixtureData(fx, "AAPL", root.Operands()), 30)
	if len(alerts) == 0 {
		t.Fatal("no alerts")
	}
	for _, key := range []string{"price", "sma(1day,time_period=20)"} {
		if _, ok := alerts[0].Values[key]; !ok {
			t.Errorf("values %v lack %q", alerts[0].Values, key)
		}
	}
}
