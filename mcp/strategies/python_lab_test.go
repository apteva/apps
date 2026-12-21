package main

import (
	"context"
	"encoding/json"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	"testing"
	"time"
)

func TestPythonLibraryIsolation(t *testing.T) {
	db := newTestCtx(t).AppDB()
	examples, err := pythonTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range examples {
		if _, err := savePython(context.Background(), db, "a", x); err != nil {
			t.Fatal(err)
		}
		v := x["version"].(string)
		if src, err := pythonSource(db, "a", v); err != nil || src != x["source"] {
			t.Fatal(err)
		}
		if _, err := pythonSource(db, "b", v); err == nil {
			t.Fatal("cross-project source")
		}
	}
	if _, err := pythonLibrary(db, "a"); err != nil {
		t.Fatal(err)
	}
}
func TestPythonWalkForwardNoLookahead(t *testing.T) {
	src := "def on_bar(ctx):\n    return {'BTCUSDT':ctx['params']['sign']}"
	py := map[string]any{"params": map[string]float64{"sign": -1}, "window": 1, "delay_bars": 1, "version": rules.PythonVersion(src)}
	spec, e := hedgeTemplate(map[string]any{"symbols": []string{"BTCUSDT"}, "spec": map[string]any{"python": py, "capital": 10000, "gross": 1, "policy": "rank", "ranking": map[string]any{}}})
	if e != nil {
		t.Fatal(e)
	}
	var b rules.PaperBook
	raw, _ := json.Marshal(spec)
	if err := json.Unmarshal(raw, &b.Spec); err != nil {
		t.Fatal(err)
	}
	b.Mode, b.Status, b.Hash = "history", "completed", "hash"
	b.Start = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	b.End = b.Start.Add(4 * 24 * time.Hour)
	var frames []rules.PaperFrame
	for i := 0; i <= 24; i++ {
		price := 100 + min(i, 24-i)
		frames = append(frames, rules.PaperFrame{At: b.Start.Add(time.Duration(i) * 4 * time.Hour), Marks: map[string]float64{"perp:BTCUSDT": float64(price)}})
	}
	report := gridReport{Config: gridConfig{Train: 2, Test: 2, Folds: 1, Grid: map[string][]float64{"sign": {1}}}}
	if e := report.evaluate(context.Background(), b, src, frames); e != nil {
		t.Fatal(e)
	}
	if report.Return >= 0 || report.Fixed <= 0 || report.Folds[0].Winner.Params["sign"] != 1 {
		t.Fatal("unexpected selection", report)
	}
	report.Config.Train = 3
	if _, _, err := report.Config.plan(b); err == nil {
		t.Fatal("insufficient data")
	}
}
func TestPythonValidationRejectsForbiddenSource(t *testing.T) {
	db := newTestCtx(t).AppDB()
	_, err := savePython(context.Background(), db, "a", map[string]any{"name": "bad", "source": "def on_bar(ctx):\n    import os", "window": 3, "delay_bars": 1})
	if err == nil {
		t.Fatal("forbidden source saved")
	}
}
