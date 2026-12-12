//go:build live

package indicator

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

const (
	seedInterval   = "1month"
	seedOutputSize = "5000"
	seedCompared   = 20
	seedRelTol     = 1e-6
	seedAbsTol     = 1e-5 // the API rounds its closes, which a small roc magnifies
)

var seedSymbols = []string{"ARM", "RDDT"}

// seedCases are the parameter sets compared with the API: defaults and one
// small set per indicator.
var seedCases = []struct {
	name   string
	params map[string]string
}{
	{"sma", nil}, {"sma", map[string]string{"time_period": "5"}},
	{"ema", nil}, {"ema", map[string]string{"time_period": "5"}},
	{"rsi", nil}, {"rsi", map[string]string{"time_period": "5"}},
	{"macd", nil}, {"macd", map[string]string{"fast_period": "3", "slow_period": "6", "signal_period": "4"}},
	{"macd", map[string]string{"fast_period": "5", "slow_period": "10", "signal_period": "3"}},
	{"macd", map[string]string{"fast_period": "2", "slow_period": "5", "signal_period": "1"}},
	{"macd", map[string]string{"fast_period": "4", "slow_period": "7", "signal_period": "2"}},
	{"bbands", nil}, {"bbands", map[string]string{"time_period": "5", "sd": "1.5"}},
	{"roc", nil}, {"roc", map[string]string{"time_period": "5"}},
}

// TestSeeding compares the first values of every indicator over the whole
// history of short-lived instruments, where the seeding rule decides them.
func TestSeeding(t *testing.T) {
	key := os.Getenv("TD_API_KEY")
	if key == "" {
		t.Skip("TD_API_KEY is not set")
	}
	for _, symbol := range seedSymbols {
		series := fetchSeed(t, key, symbol, "time_series", nil)
		closes := make([]float64, len(series))
		index := make(map[string]int, len(series))
		for i, row := range series {
			c, err := strconv.ParseFloat(row["close"], 64)
			if err != nil {
				t.Fatalf("%s time_series row %s: close %q: %v", symbol, row["datetime"], row["close"], err)
			}
			closes[i] = c
			index[row["datetime"]] = i
		}
		t.Logf("%s: %d candles from %s", symbol, len(closes), series[0]["datetime"])
		for _, tc := range seedCases {
			rows := fetchSeed(t, key, symbol, tc.name, tc.params)
			if len(rows) == 0 {
				t.Errorf("%s %s %v: no rows", symbol, tc.name, tc.params)
				continue
			}
			// The API pads the warm-up with rows of zeros, so its first value is
			// the first row with a non-zero field.
			byIndex := make(map[int]liveRow, len(rows))
			first := -1
			for _, row := range rows {
				i, ok := index[row["datetime"]]
				if !ok {
					t.Fatalf("%s %s: row %s is not a candle", symbol, tc.name, row["datetime"])
				}
				if !seedPadding(row) {
					byIndex[i] = row
					if first < 0 || i < first {
						first = i
					}
				}
			}
			ind := mustNew(t, tc.name, tc.params)
			ours := -1 // index of our first value
			worst := 0.0
			compared := 0
			for i, c := range closes {
				ind.Update(c)
				_, ready := ind.Value("")
				if ready && ours < 0 {
					ours = i
				}
				row, has := byIndex[i]
				if !has {
					if ready {
						t.Errorf("%s %s %v idx %d: ours has a value, API is still padding", symbol, tc.name, tc.params, i)
					}
					continue
				}
				if compared >= seedCompared {
					continue
				}
				compared++
				for _, output := range Outputs(tc.name) {
					want, err := strconv.ParseFloat(row[output], 64)
					if err != nil {
						t.Fatalf("%s %s %s: API %s %q: %v", symbol, tc.name, row["datetime"], output, row[output], err)
					}
					got, ok := ind.Value(output)
					if !ok {
						t.Errorf("%s %s %v idx %d %s: ours not ready, API %v", symbol, tc.name, tc.params, i, output, want)
						continue
					}
					rel := math.Abs(got-want) / math.Max(math.Abs(want), 1e-12)
					worst = math.Max(worst, rel)
					if rel > seedRelTol && math.Abs(got-want) > seedAbsTol {
						t.Errorf("%s %s %v idx %d %s: ours %v, API %v (rel %.2e)", symbol, tc.name, tc.params, i, output, got, want, rel)
					}
				}
			}
			t.Logf("%s %s %v: API first index %d, ours %d", symbol, tc.name, tc.params, first, ours)
			t.Logf("%s %s %v: worst relative error over first %d values %.2e", symbol, tc.name, tc.params, compared, worst)
		}
	}
}

// seedPadding reports whether a row is the API's all-zero stand-in for a value
// that is not defined yet.
func seedPadding(row liveRow) bool {
	for field, text := range row {
		if field == "datetime" {
			continue
		}
		if v, err := strconv.ParseFloat(text, 64); err != nil || v != 0 {
			return false
		}
	}
	return true
}

// fetchSeed calls one endpoint for the whole history of a symbol, with the key
// in the header only. When SEED_DUMP names a directory the raw body is cached
// there, so a rerun spends no credits.
func fetchSeed(t *testing.T, key, symbol, endpoint string, params map[string]string) []liveRow {
	t.Helper()
	query := url.Values{
		"symbol":     {symbol},
		"interval":   {seedInterval},
		"outputsize": {seedOutputSize},
		"order":      {"asc"},
		"timezone":   {"UTC"},
	}
	name := symbol + "_" + endpoint
	for _, k := range slices.Sorted(maps.Keys(params)) {
		query.Set(k, params[k])
		name += "_" + k + params[k]
	}
	cache := ""
	if dir := os.Getenv("SEED_DUMP"); dir != "" {
		cache = filepath.Join(dir, name+".json")
		if data, err := os.ReadFile(cache); err == nil {
			var body liveResponse
			if err := json.Unmarshal(data, &body); err != nil {
				t.Fatalf("%s: cached body: %v", name, err)
			}
			return body.Values
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, liveBaseURL+"/"+endpoint+"?"+query.Encode(), nil)
	if err != nil {
		t.Fatalf("%s: build request: %v", name, err)
	}
	req.Header.Set("Authorization", "apikey "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: request: %v", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("%s: decode (HTTP %d): %v", name, resp.StatusCode, err)
	}
	var body liveResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("%s: decode (HTTP %d): %v", name, resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || body.Status == "error" {
		t.Fatalf("%s: HTTP %d: %s", name, resp.StatusCode, body.Message)
	}
	if cache != "" {
		if err := os.WriteFile(cache, raw, 0o600); err != nil {
			t.Fatalf("%s: cache: %v", name, err)
		}
	}
	return body.Values
}
