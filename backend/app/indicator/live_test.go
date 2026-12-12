//go:build live

package indicator

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"
)

const (
	liveBaseURL    = "https://api.twelvedata.com"
	liveSymbol     = "BTC/USD"
	liveInterval   = "5min"
	liveOutputSize = "1000"
	liveCompared   = 50
	liveRelTol     = 0.005
	liveTimeout    = 30 * time.Second
)

// liveRow is one datetime-keyed row of an API response with every field kept
// as the text the API sent.
type liveRow map[string]string

type liveResponse struct {
	Status  string    `json:"status"`
	Message string    `json:"message"`
	Values  []liveRow `json:"values"`
}

// fetchLive calls one endpoint with the key in the header only.
func fetchLive(t *testing.T, key, endpoint string) []liveRow {
	t.Helper()
	query := url.Values{
		"symbol":     {liveSymbol},
		"interval":   {liveInterval},
		"outputsize": {liveOutputSize},
		"order":      {"asc"},
		"timezone":   {"UTC"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, liveBaseURL+"/"+endpoint+"?"+query.Encode(), nil)
	if err != nil {
		t.Fatalf("%s: build request: %v", endpoint, err)
	}
	req.Header.Set("Authorization", "apikey "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: request: %v", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body liveResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("%s: decode (HTTP %d): %v", endpoint, resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || body.Status == "error" {
		t.Fatalf("%s: HTTP %d: %s", endpoint, resp.StatusCode, body.Message)
	}
	return body.Values
}

func TestLiveMatchesAPI(t *testing.T) {
	key := os.Getenv("TD_API_KEY")
	if key == "" {
		t.Skip("TD_API_KEY is not set")
	}

	// The newest row is the still-open candle, so it is not a closed close.
	rows := fetchLive(t, key, "time_series")
	if len(rows) < liveCompared+2 {
		t.Fatalf("time_series returned %d rows", len(rows))
	}
	rows = rows[:len(rows)-1]
	closes := make([]float64, len(rows))
	for i, row := range rows {
		c, err := strconv.ParseFloat(row["close"], 64)
		if err != nil {
			t.Fatalf("time_series row %s: close %q: %v", row["datetime"], row["close"], err)
		}
		closes[i] = c
	}

	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			theirs := map[string]liveRow{}
			for _, row := range fetchLive(t, key, name) {
				theirs[row["datetime"]] = row
			}
			ind := mustNew(t, name, nil)
			for i, c := range closes {
				ind.Update(c)
				if i < len(closes)-liveCompared {
					continue
				}
				api, found := theirs[rows[i]["datetime"]]
				if !found {
					t.Errorf("%s: %s is missing from the API response", name, rows[i]["datetime"])
					continue
				}
				for _, output := range Outputs(name) {
					want, err := strconv.ParseFloat(api[output], 64)
					if err != nil {
						t.Fatalf("%s %s: API %s %q: %v", name, rows[i]["datetime"], output, api[output], err)
					}
					got, ok := ind.Value(output)
					if !ok || !liveClose(output, got, want, c) {
						t.Errorf("%s %s %s: ours %v (%v), API %v", name, rows[i]["datetime"], output, got, ok, want)
					}
				}
			}
		})
	}
}

// liveClose allows 0.5% relative difference. The macd outputs hover around
// zero, so they get an absolute tolerance of 0.5% of the close instead; roc is
// a small percentage, so it also passes within a thousandth of a point.
func liveClose(output string, got, want, closePrice float64) bool {
	diff := math.Abs(got - want)
	switch output {
	case "macd", "macd_signal", "macd_hist":
		return diff <= liveRelTol*closePrice
	case "roc":
		if diff <= 1e-3 {
			return true
		}
	}
	return diff <= liveRelTol*math.Abs(want)
}
