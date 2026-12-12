// Package indicator computes technical indicators incrementally over the closes
// of closed candles, so the stream side can keep one small value per rule
// instead of re-reading history on every candle.
package indicator

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Indicator is one incremental indicator over the closes of closed candles.
type Indicator interface {
	// Update feeds one more closed candle.
	Update(close float64)
	// Value returns the named output; "" is the indicator's default output.
	// It is false until the indicator is warmed up, and for an unknown output.
	Value(output string) (float64, bool)
}

// Parameter names, shared with the Twelve Data API.
const (
	paramTimePeriod   = "time_period"
	paramFastPeriod   = "fast_period"
	paramSlowPeriod   = "slow_period"
	paramSignalPeriod = "signal_period"
	paramSD           = "sd"
	paramMAType       = "ma_type"
	paramSeriesType   = "series_type"
)

// Bounds for a period: one candle at least, and a ceiling that keeps a typo
// like 1e9 from allocating gigabytes.
const (
	minPeriod = 1
	maxPeriod = 5000
)

// param describes one parameter an indicator accepts: its API default and how
// to turn the text the API takes into a number (enum parameters yield 0).
type param struct {
	name  string
	def   string
	parse func(text string) (float64, error)
}

// spec is everything the registry knows about one indicator.
type spec struct {
	outputs []string // in the API's response order; the first is the default
	params  []param
	build   func(v map[string]float64) Indicator
}

var (
	seriesType = param{paramSeriesType, "close", onlyValue("close")}
	maType     = param{paramMAType, "SMA", onlyValue("SMA")}
)

// registry maps an indicator name to its constructor: a new indicator is one
// entry here plus its type.
var registry = map[string]spec{
	"sma": {
		outputs: []string{"sma"},
		params:  []param{period(paramTimePeriod, 9), seriesType},
		build:   func(v map[string]float64) Indicator { return newSMA(int(v[paramTimePeriod])) },
	},
	"ema": {
		outputs: []string{"ema"},
		params:  []param{period(paramTimePeriod, 9), seriesType},
		build:   func(v map[string]float64) Indicator { return newEMA(int(v[paramTimePeriod])) },
	},
	"rsi": {
		outputs: []string{"rsi"},
		params:  []param{period(paramTimePeriod, 14), seriesType},
		build:   func(v map[string]float64) Indicator { return newRSI(int(v[paramTimePeriod])) },
	},
	"macd": {
		outputs: []string{"macd", "macd_signal", "macd_hist"},
		params: []param{
			period(paramFastPeriod, 12), period(paramSlowPeriod, 26), period(paramSignalPeriod, 9), seriesType,
		},
		build: func(v map[string]float64) Indicator {
			return newMACD(int(v[paramFastPeriod]), int(v[paramSlowPeriod]), int(v[paramSignalPeriod]))
		},
	},
	"bbands": {
		outputs: []string{"upper_band", "middle_band", "lower_band"},
		params: []param{
			period(paramTimePeriod, 20),
			{paramSD, "2", parsePositive},
			maType,
			seriesType,
		},
		build: func(v map[string]float64) Indicator { return newBBands(int(v[paramTimePeriod]), v[paramSD]) },
	},
	"roc": {
		outputs: []string{"roc"},
		params:  []param{period(paramTimePeriod, 9), seriesType},
		build:   func(v map[string]float64) Indicator { return newROC(int(v[paramTimePeriod])) },
	},
}

// period is an integer parameter from minPeriod to maxPeriod.
func period(name string, def int) param {
	return param{name, strconv.Itoa(def), func(text string) (float64, error) {
		n, err := strconv.Atoi(text)
		if err != nil || n < minPeriod || n > maxPeriod {
			return 0, fmt.Errorf("must be an integer from %d to %d", minPeriod, maxPeriod)
		}
		return float64(n), nil
	}}
}

// parsePositive accepts a finite number above zero.
func parsePositive(text string) (float64, error) {
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || f <= 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, errors.New("must be a number above 0")
	}
	return f, nil
}

// onlyValue accepts one spelling of an enum parameter, in any letter case:
// the engine implements only that one.
func onlyValue(want string) func(string) (float64, error) {
	return func(text string) (float64, error) {
		if !strings.EqualFold(text, want) {
			return 0, fmt.Errorf("only %q is supported", want)
		}
		return 0, nil
	}
}

// New builds the indicator name with the rule's parameters, given as text the
// way the API takes them (for example {"time_period": "14"}). Absent
// parameters take the API default. The error names what to fix.
func New(name string, params map[string]string) (Indicator, error) {
	s, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown indicator %q: supported are %s", name, strings.Join(Names(), ", "))
	}
	known := make([]string, len(s.params))
	for i, p := range s.params {
		known[i] = p.name
	}
	for _, key := range slices.Sorted(maps.Keys(params)) {
		if !slices.Contains(known, key) {
			return nil, fmt.Errorf("indicator %s: unknown parameter %q: accepted are %s",
				name, key, strings.Join(known, ", "))
		}
	}
	values := make(map[string]float64, len(s.params))
	for _, p := range s.params {
		text, given := params[p.name]
		if !given {
			text = p.def
		}
		v, err := p.parse(text)
		if err != nil {
			return nil, fmt.Errorf("indicator %s: parameter %s=%q: %w", name, p.name, text, err)
		}
		values[p.name] = v
	}
	return s.build(values), nil
}

// Names lists the supported indicator names, sorted, for error messages and
// for validating rules before any indicator is built.
func Names() []string {
	return slices.Sorted(maps.Keys(registry))
}

// Outputs lists an indicator's output names in the API's response order, so a
// rule's output selector can be checked; nil for an unknown name.
func Outputs(name string) []string {
	return slices.Clone(registry[name].outputs)
}

// Snapshot serializes an indicator's whole state to JSON so it can be stored
// in the database and survive a restart. Parameters are not part of it: the
// rule stores them.
func Snapshot(ind Indicator) (json.RawMessage, error) {
	data, err := json.Marshal(ind)
	if err != nil {
		return nil, fmt.Errorf("snapshot indicator: %w", err)
	}
	return data, nil
}

// restorable is implemented by indicators holding buffers whose shape comes
// from the parameters; valid rejects a snapshot that does not fit them.
type restorable interface {
	valid() bool
}

// Restore rebuilds an indicator from its parameters and a Snapshot, so that it
// continues exactly where the snapshotted one was. A snapshot that does not
// fit the parameters is an error, never a panic later on.
func Restore(name string, params map[string]string, snapshot json.RawMessage) (Indicator, error) {
	ind, err := New(name, params)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(snapshot, ind); err != nil {
		return nil, fmt.Errorf("restore indicator %s: %w", name, err)
	}
	if r, ok := ind.(restorable); ok && !r.valid() {
		return nil, fmt.Errorf("restore indicator %s: snapshot does not fit the parameters", name)
	}
	return ind, nil
}
