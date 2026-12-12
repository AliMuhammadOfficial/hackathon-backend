package cmd

import (
	"bytes"
	"math/rand/v2"
	"testing"
	"time"

	"alertengine/app/rule"
)

func TestGenRulesIsDeterministicAndValid(t *testing.T) {
	symbols := []string{"EVAL:A", "EVAL:B", "EVAL:C", "EVAL:D"}
	a, err := genRules(rand.New(rand.NewPCG(7, 0)), 3, 50, symbols)
	if err != nil {
		t.Fatal(err)
	}
	b, err := genRules(rand.New(rand.NewPCG(7, 0)), 3, 50, symbols)
	if err != nil {
		t.Fatal(err)
	}
	for i := range a {
		if !bytes.Equal(a[i].body, b[i].body) {
			t.Fatalf("rule %d differs between runs with the same seed", i)
		}
		if a[i].user != i%3 || a[i].parsed.Kind != rule.KindStream {
			t.Errorf("rule %d: user %d, kind %q", i, a[i].user, a[i].parsed.Kind)
		}
	}
}

func TestGenTicksAreOrderedOneMillisecondApart(t *testing.T) {
	start := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	ticks := genTicks(rand.New(rand.NewPCG(1, 0)), []string{"EVAL:A", "EVAL:B"}, 5, start)
	if ticks[0].Timestamp != "2026-12-12T15:00:00.000Z" || ticks[4].Timestamp != "2026-12-12T15:00:00.004Z" {
		t.Errorf("timestamps %q .. %q", ticks[0].Timestamp, ticks[4].Timestamp)
	}
	if ticks[0].Symbol != "EVAL:A" || ticks[1].Symbol != "EVAL:B" || ticks[2].Symbol != "EVAL:A" {
		t.Errorf("symbols are not taken in turn: %v", ticks)
	}
}

func TestExpectedAlertsFireOnTheRisingEdgeOfOneSymbol(t *testing.T) {
	parsed, err := rule.Parse([]byte(`{"symbols":["EVAL:A"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":100}}}`))
	if err != nil {
		t.Fatal(err)
	}
	rules := []loadRule{{id: "r1", parsed: parsed}}
	prices := []struct {
		symbol string
		price  float64
	}{{"EVAL:A", 99}, {"EVAL:B", 150}, {"EVAL:A", 101}, {"EVAL:A", 102}, {"EVAL:A", 99}, {"EVAL:A", 103}}
	var ticks []loadTick
	for i, p := range prices {
		ticks = append(ticks, loadTick{Symbol: p.symbol, Price: p.price, ms: int64(i)})
	}

	want := expectedAlerts(rules, ticks)
	// Ticks 2 and 5 are the rising edges; the tick of the other symbol is ignored.
	if len(want) != 2 || want[alertKey{"r1", "EVAL:A", 2}] != 1 || want[alertKey{"r1", "EVAL:A", 5}] != 1 {
		t.Errorf("expected alerts %v", want)
	}
	missing, unexpected := compareAlerts(want, map[alertKey]int{{"r1", "EVAL:A", 2}: 1, {"r1", "EVAL:A", 9}: 1})
	if missing.count != 1 || unexpected.count != 1 {
		t.Errorf("missing %d, unexpected %d, want 1 and 1", missing.count, unexpected.count)
	}
}
