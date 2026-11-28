package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

// targetDefinition is a strategy definition that holds every symbol at weight
// (a number or an expression map) on each closed bar.
func targetDefinition(symbols []string, timeframe string, weight any) map[string]any {
	if w, ok := weight.(float64); ok {
		weight = map[string]any{"value": w}
	}
	return map[string]any{"program": map[string]any{
		"version": rules.Version, "symbols": symbols, "timeframe": timeframe, "timezone": "UTC",
		"rules": []any{map[string]any{"id": "hold", "on": "bar.close", "repeat": "always", "actions": []any{
			map[string]any{"kind": "target", "weight": weight, "construct": map[string]any{"normalize": "none"}},
		}}},
	}}
}

func mustTargetDefinition(symbols []string, timeframe string, weight any) *StrategyDefinition {
	def, _, err := validateStrategyDefinition(targetDefinition(symbols, timeframe, weight))
	if err != nil {
		panic(err)
	}
	return def
}

// mustJSONMap round-trips v through JSON, as an MCP client would send it.
func mustJSONMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCaptureBatchesAndMerge(t *testing.T) {
	start := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	syms := make([]string, 110)
	for i := range syms {
		syms[i] = fmt.Sprintf("S%03d", i)
	}
	batches := captureBatches(syms, "1d", start, start.AddDate(6, 0, 0))
	total := 0
	for _, b := range batches {
		total += len(b)
		if len(b)*(6*366) > captureBarBudget+6*366 {
			t.Fatalf("batch of %d symbols exceeds the bar budget", len(b))
		}
	}
	if len(batches) < 2 || total != len(syms) {
		t.Fatalf("batches = %d covering %d symbols", len(batches), total)
	}
	if got := captureBatches(syms[:2], "1d", start, start.AddDate(2, 0, 0)); len(got) != 1 {
		t.Fatalf("small capture split into %d calls", len(got))
	}
	bar := func(sym string, ts int64) *BacktestMarketBar { return &BacktestMarketBar{Symbol: sym, T: ts, C: 1} }
	// Batch two misses timestamp 300, so it drops from every symbol.
	merged, steps := mergeCapturedBatches([][]*BacktestMarketBar{
		{bar("A", 100), bar("A", 200), bar("A", 300)},
		{bar("B", 100), bar("B", 200)},
	})
	if steps != 2 || len(merged) != 4 || merged[0].Step != 1 || merged[3].Step != 2 || merged[3].Symbol != "B" {
		t.Fatalf("merge = %d steps, %+v", steps, merged)
	}
}
