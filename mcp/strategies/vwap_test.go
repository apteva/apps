package main

import (
	"testing"
	"time"
)

func TestVWAPSchedule(t *testing.T) {
	def, _, err := validateStrategyDefinition(map[string]any{"selector": vwID})
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339, "2026-12-30T16:25:00Z")
	a := &StrategyAssignment{}
	decorateStrategyAssignmentSchedule(a, def, at.Add(-time.Second))
	if a.Eligibility != "waiting" || a.NextEligibleAt != "2026-12-30T16:25:00Z" {
		t.Fatal(a)
	}
	decorateStrategyAssignmentSchedule(a, def, at)
	if a.Eligibility != "eligible" {
		t.Fatal(a)
	}
	a.LastCheckedAt = a.NextEligibleAt
	decorateStrategyAssignmentSchedule(a, def, at.Add(time.Second))
	if a.Eligibility != "waiting" || a.NextEligibleAt != "2026-12-31T16:25:00Z" {
		t.Fatal(a)
	}
}
func TestVWAPPaperRun(t *testing.T) {
	ctx := newTestCtx(t)
	globalEngine.provider = &recordingStrategyProvider{}
	id := mustCreatePortfolio(t, ctx, "US VWAP Reclaim 30m — Paper", []string{"equity"})
	pf, err := dbGetPortfolio(tradingDB(ctx), "test-proj", id)
	if err != nil || !blendPaper(pf) {
		t.Fatalf("fixture %v %+v", err, pf)
	}
	pf.Mode = "live"
	if blendPaper(pf) {
		t.Fatal("accepted live account")
	}
	def := map[string]any{"selector": vwID}
	st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: "US VWAP Reclaim 30m — Paper", Status: "active", Version: 1, Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).toolStrategyAssign(ctx, map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 30, 16, 25, 0, 0, time.UTC)
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 2 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}
func TestVWAPStagedRun(t *testing.T) {
	ctx := newTestCtx(t)
	globalEngine.provider = &recordingStrategyProvider{}
	id := mustCreatePortfolio(t, ctx, "US VWAP Staged 30–40m — Paper", []string{"equity"})
	pf, err := dbGetPortfolio(tradingDB(ctx), "test-proj", id)
	if err != nil || !blendPaper(pf) {
		t.Fatalf("fixture %v %+v", err, pf)
	}
	pf.Mode = "live"
	if blendPaper(pf) {
		t.Fatal("accepted live account")
	}
	def := map[string]any{"selector": vwStageID}
	st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: "US VWAP Staged 30–40m — Paper", Status: "active", Version: 1, Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).toolStrategyAssign(ctx, map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec("UPDATE portfolio_strategy_assignments SET created_at='2026-12-29 12:00:00'"); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 30, 16, 35, 0, 0, time.UTC)
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 2 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}

func TestVWAPNoRetroactiveRun(t *testing.T) {
	a := &StrategyAssignment{CreatedAt: "2026-12-30T15:00:00Z"}
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	vwSchedule(a, now, vwStageID)
	if a.Eligibility != "waiting" || a.NextEligibleAt != "2026-12-31T16:35:00Z" {
		t.Fatal(a)
	}
	p := &Portfolio{Mode: "paper", ExecutionEnvironment: "simulation", AllowedClasses: []string{"equity"}, Name: "US VWAP Reclaim 30m — Paper"}
	if vwAccount(p, vwStageID) || !vwAccount(p, vwID) {
		t.Fatal("cross-account acceptance")
	}
}
func TestVWAPCalmRun(t *testing.T) {
	ctx := newTestCtx(t)
	globalEngine.provider = &recordingStrategyProvider{}
	id := mustCreatePortfolio(t, ctx, "US VWAP Staged SPY Vol <20% — Paper", []string{"equity"})
	pf, err := dbGetPortfolio(tradingDB(ctx), "test-proj", id)
	if err != nil || !blendPaper(pf) {
		t.Fatalf("fixture %v %+v", err, pf)
	}
	pf.Mode = "live"
	if blendPaper(pf) {
		t.Fatal("accepted live account")
	}
	def := map[string]any{"selector": vwCalmID}
	st, err := dbCreateStrategy(ctx.AppDB(), &Strategy{ProjectID: "test-proj", Name: "US VWAP Staged SPY Vol <20% — Paper", Status: "active", Version: 1, Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&App{}).toolStrategyAssign(ctx, map[string]any{"_project_id": "test-proj", "strategy_id": st, "portfolio_id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec("UPDATE portfolio_strategy_assignments SET created_at='2026-12-29 12:00:00'"); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 30, 16, 35, 0, 0, time.UTC)
	for i, x := range []time.Time{when.Add(-time.Hour), when, when.Add(time.Minute)} {
		got, err := evaluateLiveStrategyAssignments(globalEngine, ctx, x)
		if err != nil || i == 1 && got != 2 || i != 1 && got != 0 {
			t.Fatalf("tick %d, got %d orders, %v", i, got, err)
		}
	}
}
