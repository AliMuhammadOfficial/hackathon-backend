package indicator

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fixture is the part of evals/public_candles.json these tests read.
type fixture struct {
	Candles map[string][]struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
		SMA20 float64 `json:"sma_20"`
	} `json:"candles"`
}

func loadFixture(t *testing.T) fixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "evals", "public_candles.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var f fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return f
}

// synthetic is a long, deterministic, trending and oscillating series that
// stays positive, so the smoothing recursions run far past their seeds.
func synthetic() []float64 {
	xs := make([]float64, 400)
	for i := range xs {
		xs[i] = 100 + 0.05*float64(i) + 8*math.Sin(float64(i)/7) + 3*math.Cos(float64(i)/2.3)
	}
	return xs
}

func mustNew(t *testing.T, name string, params map[string]string) Indicator {
	t.Helper()
	ind, err := New(name, params)
	if err != nil {
		t.Fatalf("New(%s, %v): %v", name, params, err)
	}
	return ind
}

func closeEnough(got, want, relTol float64) bool {
	return math.Abs(got-want) <= relTol*math.Max(math.Abs(want), 1e-12)
}

func TestSMAMatchesFixture(t *testing.T) {
	const period = 20
	const roundedTo = 1e-3
	for symbol, rows := range loadFixture(t).Candles {
		ind := mustNew(t, "sma", map[string]string{"time_period": "20"})
		for i, row := range rows {
			ind.Update(row.Close)
			got, ok := ind.Value("")
			if i+1 < period {
				if ok {
					t.Errorf("%s %s: ready after %d closes", symbol, row.Date, i+1)
				}
				continue
			}
			if !ok || math.Abs(got-row.SMA20) > roundedTo {
				t.Errorf("%s %s: sma = %v (%v), want %v", symbol, row.Date, got, ok, row.SMA20)
			}
		}
	}
}

// Batch references recompute from the whole slice on purpose: they are the
// obviously-correct version the incremental code is held to.

func mean(xs []float64) float64 {
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// emaSeries returns the EMA at every position, NaN until n values exist.
func emaSeries(xs []float64, n int) []float64 {
	out := make([]float64, len(xs))
	for i := range out {
		out[i] = math.NaN()
	}
	if len(xs) < n {
		return out
	}
	k := 2 / float64(n+1)
	out[n-1] = mean(xs[:n])
	for i := n; i < len(xs); i++ {
		out[i] = xs[i]*k + out[i-1]*(1-k)
	}
	return out
}

func batchSMA(n int) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		if len(xs) < n {
			return nil
		}
		return map[string]float64{"sma": mean(xs[len(xs)-n:])}
	}
}

func batchEMA(n int) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		if len(xs) < n {
			return nil
		}
		return map[string]float64{"ema": emaSeries(xs, n)[len(xs)-1]}
	}
}

func batchRSI(n int) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		if len(xs) < n+1 {
			return nil
		}
		change := func(i int) (gain, loss float64) {
			d := xs[i] - xs[i-1]
			return math.Max(d, 0), math.Max(-d, 0)
		}
		var gain, loss float64
		for i := 1; i <= n; i++ {
			g, l := change(i)
			gain += g / float64(n)
			loss += l / float64(n)
		}
		for i := n + 1; i < len(xs); i++ {
			g, l := change(i)
			gain = (gain*float64(n-1) + g) / float64(n)
			loss = (loss*float64(n-1) + l) / float64(n)
		}
		if loss == 0 {
			return map[string]float64{"rsi": 100}
		}
		return map[string]float64{"rsi": 100 - 100/(1+gain/loss)}
	}
}

// batchMACD follows the API: output starts at close slow+signal-2, the signal
// EMA starts from zero there, the first histogram is 0, and an EMA without a
// seed counts as 0.
func batchMACD(fast, slow, signal int) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		f, s := emaSeries(xs, fast), emaSeries(xs, slow)
		start := max(slow+signal-3, 0)
		if len(xs) <= start {
			return nil
		}
		seeded := func(v float64) float64 {
			if math.IsNaN(v) {
				return 0
			}
			return v
		}
		k := 2 / float64(signal+1)
		var line, sig float64
		for i := start; i < len(xs); i++ {
			line = seeded(f[i]) - seeded(s[i])
			sig += k * (line - sig)
		}
		hist := line - sig
		if len(xs) == start+1 {
			hist = 0
		}
		return map[string]float64{"macd": line, "macd_signal": sig, "macd_hist": hist}
	}
}

func batchBBands(n int, sd float64) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		if len(xs) < n {
			return nil
		}
		w := xs[len(xs)-n:]
		mid := mean(w)
		var sq float64
		for _, x := range w {
			sq += (x - mid) * (x - mid)
		}
		dev := sd * math.Sqrt(sq/float64(n))
		return map[string]float64{"upper_band": mid + dev, "middle_band": mid, "lower_band": mid - dev}
	}
}

func batchROC(n int) func([]float64) map[string]float64 {
	return func(xs []float64) map[string]float64 {
		if len(xs) < n+1 {
			return nil
		}
		return map[string]float64{"roc": (xs[len(xs)-1]/xs[len(xs)-1-n] - 1) * 100}
	}
}

// indicatorCases pairs each indicator, with default and non-default
// parameters, with its batch reference and the number of closes it needs.
var indicatorCases = []struct {
	name   string
	params map[string]string
	batch  func([]float64) map[string]float64
	warmup int
}{
	{"sma", nil, batchSMA(9), 9},
	{"sma", map[string]string{"time_period": "5", "series_type": "close"}, batchSMA(5), 5},
	{"ema", nil, batchEMA(9), 9},
	{"ema", map[string]string{"time_period": "5"}, batchEMA(5), 5},
	{"rsi", nil, batchRSI(14), 15},
	{"rsi", map[string]string{"time_period": "5"}, batchRSI(5), 6},
	{"macd", nil, batchMACD(12, 26, 9), 33},
	{"macd", map[string]string{"fast_period": "3", "slow_period": "6", "signal_period": "4"}, batchMACD(3, 6, 4), 8},
	{"bbands", nil, batchBBands(20, 2), 20},
	{"bbands", map[string]string{"time_period": "5", "sd": "1.5", "ma_type": "sma"}, batchBBands(5, 1.5), 5},
	{"roc", nil, batchROC(9), 10},
	{"roc", map[string]string{"time_period": "5"}, batchROC(5), 6},
}

func seriesUnderTest(t *testing.T) map[string][]float64 {
	t.Helper()
	series := map[string][]float64{"synthetic": synthetic()}
	for symbol, rows := range loadFixture(t).Candles {
		closes := make([]float64, len(rows))
		for i, row := range rows {
			closes[i] = row.Close
		}
		series["fixture "+symbol] = closes
	}
	return series
}

func TestIndicatorsMatchBatch(t *testing.T) {
	const relTol = 1e-9
	series := seriesUnderTest(t)
	for _, tc := range indicatorCases {
		for label, closes := range series {
			t.Run(tc.name+"/"+label, func(t *testing.T) {
				ind := mustNew(t, tc.name, tc.params)
				for i, c := range closes {
					ind.Update(c)
					want := tc.batch(closes[:i+1])
					if _, ok := ind.Value(""); ok != (want != nil) {
						t.Fatalf("after %d closes: ready = %v, want %v", i+1, ok, want != nil)
					}
					for output, w := range want {
						got, ok := ind.Value(output)
						if !ok || !closeEnough(got, w, relTol) {
							t.Fatalf("after %d closes: %s = %v (%v), want %v", i+1, output, got, ok, w)
						}
					}
				}
			})
		}
	}
}

func TestReadinessBoundary(t *testing.T) {
	closes := synthetic()
	for _, tc := range indicatorCases {
		ind := mustNew(t, tc.name, tc.params)
		for i, c := range closes[:tc.warmup] {
			if _, ok := ind.Value(""); ok {
				t.Errorf("%s %v: ready after %d closes, want %d", tc.name, tc.params, i, tc.warmup)
			}
			ind.Update(c)
		}
		for _, output := range Outputs(tc.name) {
			if _, ok := ind.Value(output); !ok {
				t.Errorf("%s %v: output %s not ready after %d closes", tc.name, tc.params, output, tc.warmup)
			}
		}
	}
}

func TestRSIProperties(t *testing.T) {
	tests := []struct {
		name  string
		close func(i int) float64
		want  float64
	}{
		{"all gains", func(i int) float64 { return 10 + float64(i) }, 100},
		{"all losses", func(i int) float64 { return 100 - float64(i) }, 0},
		{"flat", func(int) float64 { return 42 }, 100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ind := mustNew(t, "rsi", nil)
			for i := range 60 {
				ind.Update(tc.close(i))
			}
			got, ok := ind.Value("")
			if !ok || math.IsNaN(got) || math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("rsi = %v (%v), want %v", got, ok, tc.want)
			}
		})
	}
}

func TestROCZeroBase(t *testing.T) {
	ind := mustNew(t, "roc", map[string]string{"time_period": "1"})
	ind.Update(0)
	ind.Update(5)
	if v, ok := ind.Value(""); ok {
		t.Errorf("roc over a zero close = %v, want not ready", v)
	}
}

func TestNewErrors(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]string
		want   []string // every fragment the message must contain
	}{
		{"stoch", nil, []string{`unknown indicator "stoch"`, "bbands, ema, macd, roc, rsi, sma"}},
		{"sma", map[string]string{"fast_period": "3"}, []string{`unknown parameter "fast_period"`, "time_period"}},
		{"sma", map[string]string{"series_type": "open"}, []string{"series_type", `only "close"`}},
		{"bbands", map[string]string{"ma_type": "EMA"}, []string{"ma_type", `only "SMA"`}},
		{"bbands", map[string]string{"sd": "0"}, []string{"sd", "above 0"}},
		{"bbands", map[string]string{"sd": "NaN"}, []string{"sd", "above 0"}},
		{"ema", map[string]string{"time_period": "0"}, []string{"time_period", "from 1 to 5000"}},
		{"ema", map[string]string{"time_period": "5001"}, []string{"time_period", "from 1 to 5000"}},
		{"rsi", map[string]string{"time_period": "fourteen"}, []string{"time_period", `"fourteen"`}},
		{"macd", map[string]string{"signal_period": "-1"}, []string{"signal_period", "from 1 to 5000"}},
	}
	for _, tc := range tests {
		_, err := New(tc.name, tc.params)
		if err == nil {
			t.Errorf("New(%s, %v): no error", tc.name, tc.params)
			continue
		}
		for _, fragment := range tc.want {
			if !strings.Contains(err.Error(), fragment) {
				t.Errorf("New(%s, %v): error %q lacks %q", tc.name, tc.params, err, fragment)
			}
		}
	}
}

func TestNamesAndOutputs(t *testing.T) {
	if got, want := Names(), []string{"bbands", "ema", "macd", "roc", "rsi", "sma"}; !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
	outputs := []struct {
		name string
		want []string
	}{
		{"sma", []string{"sma"}},
		{"ema", []string{"ema"}},
		{"rsi", []string{"rsi"}},
		{"roc", []string{"roc"}},
		{"macd", []string{"macd", "macd_signal", "macd_hist"}},
		{"bbands", []string{"upper_band", "middle_band", "lower_band"}},
		{"nope", nil},
	}
	for _, tc := range outputs {
		if got := Outputs(tc.name); !slices.Equal(got, tc.want) {
			t.Errorf("Outputs(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDefaultOutputAndUnknownOutput(t *testing.T) {
	closes := synthetic()
	for _, name := range Names() {
		ind := mustNew(t, name, nil)
		for _, c := range closes {
			ind.Update(c)
		}
		def, ok := ind.Value("")
		first, okFirst := ind.Value(Outputs(name)[0])
		if !ok || !okFirst || def != first {
			t.Errorf("%s: default output %v (%v) differs from first output %v (%v)", name, def, ok, first, okFirst)
		}
		if v, ok := ind.Value("bogus"); ok {
			t.Errorf("%s: unknown output returned %v", name, v)
		}
	}
}

func TestSnapshotRestoreContinues(t *testing.T) {
	closes := synthetic()
	for _, tc := range indicatorCases {
		for _, cut := range []int{3, 50, 200} { // mid-warm-up and after warm-up
			whole := mustNew(t, tc.name, tc.params)
			first := mustNew(t, tc.name, tc.params)
			for _, c := range closes[:cut] {
				whole.Update(c)
				first.Update(c)
			}
			snap, err := Snapshot(first)
			if err != nil {
				t.Fatalf("%s: Snapshot: %v", tc.name, err)
			}
			resumed, err := Restore(tc.name, tc.params, snap)
			if err != nil {
				t.Fatalf("%s: Restore: %v", tc.name, err)
			}
			for i, c := range closes[cut:] {
				whole.Update(c)
				resumed.Update(c)
				for _, output := range Outputs(tc.name) {
					wantV, wantOK := whole.Value(output)
					gotV, gotOK := resumed.Value(output)
					if gotV != wantV || gotOK != wantOK {
						t.Fatalf("%s cut %d, close %d: %s = %v (%v), want %v (%v)",
							tc.name, cut, i, output, gotV, gotOK, wantV, wantOK)
					}
				}
			}
		}
	}
}

func TestSnapshotStaysSmall(t *testing.T) {
	const limit = 1024
	for _, name := range Names() {
		params := map[string]string{"time_period": "20"}
		if name == "macd" {
			params = nil
		}
		ind := mustNew(t, name, params)
		for _, c := range synthetic() {
			ind.Update(c)
		}
		snap, err := Snapshot(ind)
		if err != nil {
			t.Fatalf("%s: Snapshot: %v", name, err)
		}
		if len(snap) > limit {
			t.Errorf("%s: snapshot is %d bytes after 400 closes, want at most %d", name, len(snap), limit)
		}
	}
}

func TestRestoreRejectsMismatch(t *testing.T) {
	small := mustNew(t, "sma", map[string]string{"time_period": "3"})
	small.Update(1)
	snap, err := Snapshot(small)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if _, err := Restore("sma", map[string]string{"time_period": "20"}, snap); err == nil {
		t.Error("Restore accepted a snapshot of another period")
	}
	if _, err := Restore("sma", nil, json.RawMessage(`{"R":`)); err == nil {
		t.Error("Restore accepted truncated JSON")
	}
	if _, err := Restore("stoch", nil, snap); err == nil {
		t.Error("Restore accepted an unknown indicator")
	}
}

func TestUpdateDoesNotAllocate(t *testing.T) {
	for _, tc := range indicatorCases {
		ind := mustNew(t, tc.name, tc.params)
		for _, c := range synthetic() {
			ind.Update(c)
		}
		if allocs := testing.AllocsPerRun(100, func() { ind.Update(123.45) }); allocs != 0 {
			t.Errorf("%s %v: Update allocates %v times after warm-up", tc.name, tc.params, allocs)
		}
	}
}
