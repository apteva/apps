package main

import (
	"context"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestBudgetFreeDraftLaunchAndLateUsage(t *testing.T) {
	f := newFixture(t)
	for _, tool := range f.app.tools() {
		if tool.Name == "mission_preview" && tool.InputSchema["anyOf"] != nil {
			t.Fatal("preview still requires a budget")
		}
	}
	plan := map[string]any{"outcome": "Organize files", "lead_agent_id": lead, "checks": []any{map[string]any{"statement": "Verify folder"}}, "hours": 1, "max_agents": 1}
	for _, invalid := range []any{-1, 0.5, "50000", nil} {
		plan["budget_tokens"] = invalid
		if _, err := f.call(helper, "mission_preview", plan); err == nil {
			t.Fatalf("accepted invalid token limit %v", invalid)
		}
	}
	delete(plan, "budget_tokens")
	draft := f.must(helper, "mission_preview", plan)["mission"].(map[string]any)
	_, err := f.app.toolLaunch(sdk.WithCaller(context.Background(), chatLaunchCaller()), f.ctx, map[string]any{"_project_id": testProject, "mission_id": draft["id"], "draft_revision": draft["draft_revision"]})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	pass := func(elapsed time.Duration, want int64) {
		t.Helper()
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(1), start.Add(elapsed)); err != nil {
			t.Fatal(err)
		}
		m := f.mission(1)
		if m.Status != statusRunning || m.Budget.HardStop || m.Budget.Measured || m.Budget.Over || m.Budget.TokensUsed != want {
			t.Fatalf("status %s budget %+v", m.Status, m.Budget)
		}
	}
	f.p.use(lead, 176080, 0, 0, start.Add(time.Second))
	f.p.costs[0].ID = "first"
	pass(10*time.Second, 176080)
	// Telemetry for a completed call arrives after a tool has triggered the scan.
	f.p.use(lead, 29744, 0, 1012, start.Add(9*time.Second))
	f.p.costs[1].ID = "late"
	pass(20*time.Second, 206836)
	pass(80*time.Second, 206836)
	pass(2*time.Minute, 206836)
}

func TestRemoveLimitWhileWaitingForBudgetAndAnswer(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 50000, "hard_stop": true})
	start := time.Now().UTC()
	f.p.use(lead, 62215, 0, 0, start.Add(time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(18*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.app.report(f.ctx, f.mission(id), lead, "question", "Change the limit?"); err != nil {
		t.Fatal(err)
	}
	before := len(f.p.sent)
	control := func(action string, body controlBody) error { return f.app.control(f.ctx, f.mission(id), action, body) }
	zero := int64(0)
	if err := control("limits", controlBody{BudgetTokens: &zero}); err != nil {
		t.Fatal(err)
	}
	if err := control("resume", controlBody{}); err == nil {
		t.Fatal("resumed with unanswered question")
	}
	if err := control("answer", controlBody{Text: "Track usage only"}); err != nil {
		t.Fatal(err)
	}
	m := f.mission(id)
	if m.Status != statusWaiting || m.Budget.HardStop || m.Budget.Over || m.Budget.TokensUsed != 62215 || len(f.p.sent) != before {
		t.Fatalf("changed usage or woke a waiting team: %+v", m)
	}
	if err := control("resume", controlBody{}); err != nil {
		t.Fatal(err)
	}
	if f.mission(id).Status != statusRunning || len(f.p.sent) != before+1 {
		t.Fatal("expected one explicit resume")
	}
}

func TestRemovingTokensPreservesOtherLimits(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 50000, "budget_usd": 5, "hard_stop": true, "pace_amount": 1000})
	zero := int64(0)
	if err := f.app.control(f.ctx, f.mission(id), "limits", controlBody{BudgetTokens: &zero}); err != nil {
		t.Fatal(err)
	}
	b := f.mission(id).Budget
	if b.BudgetUSD != 5 || b.BudgetTokens != 0 || !b.HardStop || b.PaceAmount != 1000 {
		t.Fatalf("lost other limits: %+v", b)
	}
}
