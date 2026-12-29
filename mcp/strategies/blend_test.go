package main

import (
	"testing"
	"time"
)

func TestBlendPaperRotation(t *testing.T) {
	ctx := newTestCtx(t)
	globalEngine.provider = &recordingStrategyProvider{}
	id := mustCreatePortfolio(t, ctx, "Index rotation", []string{"equity"})
	pf, err := dbGetPortfolio(tradingDB(ctx), "test-proj", id)
	if err != nil || !blendPaper(pf) {
		t.Fatalf("fixture %v %+v", err, pf)
	}
	pf.Mode = "live"
	if blendPaper(pf) {
		t.Fatal("accepted live account")
	}
	def := map[string]any{"selector": blendID}
	st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: "Index rotation", Status: "active", Version: 1, Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).toolStrategyAssign(ctx, map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2027, 1, 4, 20, 46, 0, 0, time.UTC)
	if !blendMonthEnd(blendClose(when)) || blendMonthEnd(blendClose(when.AddDate(0, 0, 1))) {
		t.Fatal("holiday calendar")
	}
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 1 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}
