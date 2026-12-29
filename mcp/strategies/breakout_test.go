package main

import (
	"testing"
	"time"
)

func TestWeeklyPaperRotation(t *testing.T) {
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
	def := map[string]any{"selector": breakoutID}
	st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: "Index rotation", Status: "active", Version: 1, Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).toolStrategyAssign(ctx, map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2027, 1, 4, 20, 46, 0, 0, time.UTC)
	if !rotationDue(breakoutID, blendClose(when)) || rotationDue(breakoutID, blendClose(when.AddDate(0, 0, 1))) {
		t.Fatal("holiday calendar")
	}
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 2 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}
func TestWeeklySignals(t *testing.T) {
	end := blendClose(time.Date(2027, 1, 11, 15, 0, 0, 0, time.UTC))
	if !rotationDue(breakoutID, end) || rotationDue(blendID, end) {
		t.Fatal("weekly calendar")
	}
	r := weeklyRank{Members: 2569, Priced: 2563, Eligible: 5, Holdings: "2027-01-08", Leaders: []string{"A", "B", "C", "D", "E"}, Scores: []float64{.5, .4, .3, .2, .1}}
	v, e := weeklyResult(r, end)
	if e != nil || v.Targets == nil || len(v.Targets.TargetAllocations) != 5 {
		t.Fatal(e)
	}
	for _, x := range v.Targets.TargetAllocations {
		if x.Weight != .2 {
			t.Fatal(x)
		}
	}
	r.Leaders[4] = "A"
	if _, e := weeklyResult(r, end); e == nil {
		t.Fatal("duplicate")
	}
	r.Eligible = 0
	r.Leaders = nil
	r.Scores = nil
	if v, e := weeklyResult(r, end); e != nil || v.Targets == nil || len(v.Targets.TargetAllocations) != 0 {
		t.Fatal("cash")
	}
	r.Priced = 1876
	if _, e := weeklyResult(r, end); e == nil {
		t.Fatal("coverage")
	}
}
