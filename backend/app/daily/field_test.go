package daily

import (
	"encoding/json"
	"testing"
)

func TestValueIn(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		endpoint string
		rest     string
		want     float64
		ok       bool
	}{
		{"an array index", `{"earnings":[{"surprise_prc":6.06},{"surprise_prc":6.88}]}`, "earnings", "earnings.1.surprise_prc", 6.88, true},
		{"the path under the endpoint's wrapper key", `{"meta":{},"statistics":{"valuations_metrics":{"trailing_pe":31.5}}}`, "statistics", "valuations_metrics.trailing_pe", 31.5, true},
		{"a key that starts with a digit", `{"trends":{"7_days_ago":{"strong_buy":4}}}`, "recommendations", "trends.7_days_ago.strong_buy", 4, true},
		{"a digit key on an object is a key, not an index", `{"a":{"0":2}}`, "x", "a.0", 2, true},
		{"null", `{"earnings":[{"surprise_prc":null}]}`, "earnings", "earnings.0.surprise_prc", 0, false},
		{"a numeric string", `{"price":"12.50"}`, "quote", "price", 12.5, true},
		{"a string that is not a number", `{"price":"n/a"}`, "quote", "price", 0, false},
		{"NaN is not a number", `{"price":"NaN"}`, "quote", "price", 0, false},
		{"an index past the end", `{"earnings":[]}`, "earnings", "earnings.0.surprise_prc", 0, false},
		{"a missing path", `{"earnings":[{}]}`, "earnings", "earnings.0.surprise_prc", 0, false},
		{"an object is not a number", `{"a":{"b":1}}`, "x", "a", 0, false},
		{"a key used as an array index", `{"earnings":[{"surprise_prc":1}]}`, "earnings", "earnings.first.surprise_prc", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var root any
			if err := json.Unmarshal([]byte(tt.body), &root); err != nil {
				t.Fatal(err)
			}
			got, ok := valueIn(root, tt.endpoint, tt.rest)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("got %v, %v, want %v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
