package rule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// cmp builds a comparison of price against a constant, around operand.
func priceGt(operand string) string {
	return `{"left":` + operand + `,"op":"gt","right":{"value":1}}`
}

func indicatorOperand(fields string) string { return `{"indicator":{` + fields + `}}` }

func body(condition string) string {
	return `{"name":"n","symbols":["AAPL"],"condition":` + condition + `}`
}

// nested wraps node in levels of all.
func nested(levels int, node string) string {
	for range levels {
		node = `{"all":[` + node + `]}`
	}
	return node
}

func TestParsePublicValidationCases(t *testing.T) {
	data, err := os.ReadFile("../../../evals/public_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Validation []struct {
			ID           string          `json:"id"`
			ExpectStatus int             `json:"expect_status"`
			Body         json.RawMessage `json:"body"`
			RawBody      *string         `json:"raw_body"`
		} `json:"validation"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Validation) != 8 {
		t.Fatalf("got %d validation cases, want 8", len(file.Validation))
	}
	for _, c := range file.Validation {
		t.Run(c.ID, func(t *testing.T) {
			posted := []byte(c.Body)
			if c.RawBody != nil {
				posted = []byte(*c.RawBody)
			}
			_, err := Parse(posted)
			if rejected := c.ExpectStatus == 400; rejected != (err != nil) {
				t.Fatalf("expect %d, Parse error = %v", c.ExpectStatus, err)
			}
		})
	}
}

func TestParse(t *testing.T) {
	rsi5 := indicatorOperand(`"name":"rsi","interval":"5min","time_period":14`)
	tests := []struct {
		name string
		body string
		// wantPath is the start of the error message; empty means Parse accepts.
		wantPath string
		wantKind Kind
	}{
		{"price against a value is a stream rule", body(priceGt(`{"price":{}}`)), "", KindStream},
		{"all and left together", body(`{"all":[` + priceGt(`{"price":{}}`) + `],"left":{"price":{}},"op":"gt","right":{"value":1}}`), "condition:", ""},
		{"all and any together", body(`{"all":[` + priceGt(`{"price":{}}`) + `],"any":[` + priceGt(`{"price":{}}`) + `]}`), "condition:", ""},
		{"empty all", body(`{"all":[]}`), "condition.all:", ""},
		{"empty any", body(`{"any":[]}`), "condition.any:", ""},
		{"string value", body(`{"left":{"price":{}},"op":"gt","right":{"value":"1"}}`), "condition.right.value:", ""},
		{"null value", body(`{"left":{"price":{}},"op":"gt","right":{"value":null}}`), "condition.right.value:", ""},
		{"six levels of nesting", body(nested(6, priceGt(`{"price":{}}`))), "", KindStream},
		{"nesting past the limit", body(nested(maxDepth+1, priceGt(`{"price":{}}`))), "condition", ""},
		{"daily and intraday indicators", body(`{"all":[` + priceGt(indicatorOperand(`"name":"rsi","interval":"1day"`)) + `,` + priceGt(rsi5) + `]}`), "condition:", ""},
		{"field and intraday indicator", body(`{"all":[` + priceGt(`{"field":"statistics.beta"}`) + `,` + priceGt(rsi5) + `]}`), "condition:", ""},
		{"indicator sends outputsize", body(priceGt(indicatorOperand(`"name":"rsi","interval":"1day","outputsize":5`))), "condition.left.indicator.outputsize:", ""},
		{"unknown daily indicator", body(priceGt(indicatorOperand(`"name":"vibes","interval":"1day"`))), "condition.left.indicator.name:", ""},
		{"stoch on 1day", body(priceGt(indicatorOperand(`"name":"stoch","interval":"1day","output":"slow_k"`))), "", KindDaily},
		{"bbands without output", body(priceGt(indicatorOperand(`"name":"bbands","interval":"5min"`))), "", KindStream},
		{"unknown output", body(priceGt(indicatorOperand(`"name":"bbands","interval":"5min","output":"top"`))), "condition.left.indicator.output:", ""},
		{"stream indicator outside the six", body(priceGt(indicatorOperand(`"name":"stoch","interval":"5min"`))), "condition.left.indicator.name:", ""},
		{"stream indicator on open", body(priceGt(indicatorOperand(`"name":"sma","interval":"5min","series_type":"open"`))), "condition.left.indicator.series_type:", ""},
		{"stream indicator on close", body(priceGt(indicatorOperand(`"name":"sma","interval":"5min","series_type":"close"`))), "", KindStream},
		{"stream indicator with a parameter it does not take", body(priceGt(indicatorOperand(`"name":"rsi","interval":"5min","fast_period":3`))), "condition.left.indicator: indicator rsi: unknown parameter", ""},
		{"stream indicator with half a period", body(priceGt(indicatorOperand(`"name":"rsi","interval":"1min","time_period":2.5`))), "condition.left.indicator: indicator rsi: parameter time_period", ""},
		{"stream indicator with every parameter", body(priceGt(indicatorOperand(`"name":"bbands","interval":"1h","time_period":20,"sd":2.5,"ma_type":"SMA","output":"lower_band"`))), "", KindStream},
		{"unsupported interval", body(priceGt(indicatorOperand(`"name":"rsi","interval":"13min"`))), "condition.left.indicator.interval:", ""},
		{"indicator without interval", body(priceGt(indicatorOperand(`"name":"rsi"`))), "condition.left.indicator.interval:", ""},
		{"object parameter", body(priceGt(indicatorOperand(`"name":"rsi","interval":"1day","time_period":{}`))), "condition.left.indicator.time_period:", ""},
		{"field with one segment", body(priceGt(`{"field":"statistics"}`)), "condition.left.field:", ""},
		{"field with an empty segment", body(priceGt(`{"field":"statistics..beta"}`)), "condition.left.field:", ""},
		{"field is a daily rule", body(priceGt(`{"field":"earnings.earnings.0.surprise_prc"}`)), "", KindDaily},
		{"NUL in a symbol", `{"symbols":["A\u0000B"],"condition":` + priceGt(`{"price":{}}`) + `}`, "symbols[0]:", ""},
		{"NUL in a name", `{"name":"a\u0000","symbols":["A"],"condition":` + priceGt(`{"price":{}}`) + `}`, "name:", ""},
		{"NUL in a parameter", body(priceGt(indicatorOperand(`"name":"rsi","interval":"1day","x":"a\u0000"`))), "condition.left.indicator.x:", ""},
		{"unknown operand", body(`{"all":[` + priceGt(`{"price":{}}`) + `,{"left":{"vibes":{}},"op":"gt","right":{"value":1}}]}`), "condition.all[1].left:", ""},
		{"operand with two keys", body(priceGt(`{"price":{},"value":1}`)), "condition.left:", ""},
		{"unknown operator", body(`{"left":{"price":{}},"op":"between","right":{"value":1}}`), "condition.op:", ""},
		{"missing right", body(`{"left":{"price":{}},"op":"gt"}`), "condition.right:", ""},
		{"price with content", body(priceGt(`{"price":{"a":1}}`)), "condition.left.price:", ""},
		{"symbols are trimmed and de-duplicated", `{"symbols":[" AAPL","AAPL","aapl"],"condition":` + priceGt(`{"price":{}}`) + `}`, "", KindStream},
		{"symbol of spaces", `{"symbols":["  "],"condition":` + priceGt(`{"price":{}}`) + `}`, "symbols[0]:", ""},
		{"a symbol too long to keep", `{"symbols":["` + strings.Repeat("A", MaxSymbolLen+1) + `"],"condition":` + priceGt(`{"price":{}}`) + `}`, "symbols[0]:", ""},
		{"missing condition", `{"symbols":["A"]}`, "condition:", ""},
		{"missing symbols", `{"condition":` + priceGt(`{"price":{}}`) + `}`, "symbols:", ""},
		{"name is not a string", `{"name":1,"symbols":["A"],"condition":` + priceGt(`{"price":{}}`) + `}`, "name:", ""},
		{"body is an array", `[]`, "body:", ""},
		{"unknown top-level keys are ignored", `{"symbols":["A"],"extra":1,"condition":` + priceGt(`{"price":{}}`) + `}`, "", KindStream},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := Parse([]byte(tt.body))
			if tt.wantPath == "" {
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				if r.Kind != tt.wantKind || r.Root == nil || len(r.Condition) == 0 {
					t.Fatalf("kind = %q, root = %v, condition = %s", r.Kind, r.Root, r.Condition)
				}
				return
			}
			var invalid *ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("error = %v, want a *ValidationError", err)
			}
			if !strings.HasPrefix(invalid.Message, tt.wantPath) {
				t.Fatalf("message %q does not start with %q", invalid.Message, tt.wantPath)
			}
		})
	}
}

func TestParseResult(t *testing.T) {
	r, err := Parse([]byte(`{"symbols":[" EUR/USD ","EUR/USD","BTC/USD"],"condition":` +
		`{"left":` + indicatorOperand(`"name":"macd","interval":"1day","output":"macd_signal","fast_period":12.5,"flag":true`) + `,"op":"crosses_above","right":{"value":1.085}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(r.Symbols); got != "[EUR/USD BTC/USD]" {
		t.Errorf("symbols = %s", got)
	}
	if got, want := r.Root.Left.Key(), "macd.macd_signal(1day,fast_period=12.5,flag=true)"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
	if got := r.Root.Right.Key(); got != "1.085" {
		t.Errorf("value key = %q", got)
	}
	if r.ID != "" || r.UserID != "" || r.CreatedAt != 0 {
		t.Errorf("Parse set ID, UserID or CreatedAt: %+v", r)
	}
}
