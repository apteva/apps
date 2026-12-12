package main

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func controlCaller() *sdk.Caller {
	c := reader()
	c.AgentID = helper
	c.Grants = append(c.Grants, sdk.Grant{Effect: "allow", Permission: controlPermission, Resource: "*"})
	return c
}

func (f *fixture) chat(c *sdk.Caller, tool string, id, rev int64, extra map[string]any) (map[string]any, error) {
	args := map[string]any{"mission_id": id, "control_revision": rev, "_project_id": testProject}
	maps.Copy(args, extra)
	for _, t := range f.app.tools() {
		if t.Name == tool {
			result, err := t.HandlerCtx(sdk.WithCaller(context.Background(), c), f.ctx, args)
			if err != nil {
				return nil, err
			}
			return result.(map[string]any), nil
		}
	}
	f.t.Fatal("no tool", tool)
	return nil, nil
}

func (f *fixture) review(id int64) *Bundle {
	data, err := f.app.toolGet(sdk.WithCaller(context.Background(), controlCaller()), f.ctx, map[string]any{"mission_id": id})
	if err != nil {
		f.t.Fatal(err)
	}
	return data.(*Bundle)
}

func TestChatControlsWaitingBudget(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 50000, "hard_stop": true, "max_agents": 1, "hours": 1})
	start := time.Now().UTC()
	f.p.use(lead, 62215, 0, 0, start.Add(time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(18*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.app.report(f.ctx, f.mission(id), lead, "question", "Change the limit?"); err != nil {
		t.Fatal(err)
	}
	b := f.review(id)
	before := len(f.p.sent)
	c := controlCaller()
	if _, err := f.chat(c, "mission_resume", id, b.ControlRevision, nil); err == nil {
		t.Fatal("resumed with a question")
	}
	changed, err := f.chat(c, "mission_set_limits", id, b.ControlRevision, map[string]any{"budget_tokens": 0})
	if err != nil {
		t.Fatal(err)
	}
	after := changed["budget"].(*Budget)
	if after.HardStop || after.TokensUsed != 62215 || after.BudgetTokens != 0 || changed["max_agents"] != 1 || changed["deadline_at"] != b.Mission.DeadlineAt {
		t.Fatal(changed)
	}
	answered, err := f.chat(c, "mission_answer", id, changed["control_revision"].(int64), map[string]any{"question_id": b.Events[0].ID, "text": "Remove the token limit only"})
	if err != nil || answered["status"] != statusWaiting || answered["open_questions"] != 0 || len(f.p.sent) != before {
		t.Fatal(answered, err)
	}
	rev := answered["control_revision"].(int64)
	result, err := f.chat(c, "mission_resume", id, rev, nil)
	if err != nil || result["status"] != statusRunning || len(f.p.sent) != before+1 {
		t.Fatal(result, err)
	}
	if _, err = f.chat(c, "mission_resume", id, rev, nil); err == nil || len(f.p.sent) != before+1 {
		t.Fatal("replayed resume")
	}
	for _, event := range f.review(id).Events[:3] {
		if event.AgentID != helper {
			t.Fatal("missing caller attribution")
		}
	}
}

func TestChatAnswerTargetsOneOpenQuestion(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	for _, q := range []string{"Move file?", "Share file?"} {
		if err := f.app.report(f.ctx, f.mission(id), lead, "question", q); err != nil {
			t.Fatal(err)
		}
	}
	b := f.review(id)
	answer := func(rev, q int64) (map[string]any, error) {
		return f.chat(controlCaller(), "mission_answer", id, rev, map[string]any{"question_id": q, "text": "No"})
	}
	if _, err := answer(b.ControlRevision, b.Events[2].ID); err == nil {
		t.Fatal("answered a nonquestion")
	}
	first, err := answer(b.ControlRevision, b.Events[1].ID)
	if err != nil || first["open_questions"] != 1 || first["status"] != statusWaiting {
		t.Fatal(first, err)
	}
	rev := first["control_revision"].(int64)
	if _, err = answer(rev, b.Events[1].ID); err == nil {
		t.Fatal("answered twice")
	}
	last, err := answer(rev, b.Events[0].ID)
	if err != nil || last["open_questions"] != 0 || last["status"] != statusRunning {
		t.Fatal(last, err)
	}
}

func TestChatControlScopeAndLimits(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"hours": 1})
	if err := f.app.control(f.ctx, f.mission(id), "pause", controlBody{}); err != nil {
		t.Fatal(err)
	}
	b := f.review(id)
	for _, change := range []func(*sdk.Caller){
		func(c *sdk.Caller) { c.Grants = chatLaunchCaller().Grants; c.DefaultEffect = "allow" },
		func(c *sdk.Caller) { c.Grants = c.Grants[1:] },
		func(c *sdk.Caller) { c.Grants[1].Resource = "other" },
		func(c *sdk.Caller) { c.Grants[1].Effect = "deny" },
		func(c *sdk.Caller) { c.ThreadRole = "main" },
		func(c *sdk.Caller) { c.ProjectID = "other" },
		func(c *sdk.Caller) { c.AppInstallID = 8 },
		func(c *sdk.Caller) { c.SubjectID = "customer" },
	} {
		c := controlCaller()
		change(c)
		for _, tool := range []string{"mission_answer", "mission_set_limits", "mission_resume"} {
			if _, err := f.chat(c, tool, id, b.ControlRevision, nil); err == nil || !strings.Contains(err.Error(), "missions.control") {
				t.Fatal("unexpected access", tool, err)
			}
		}
	}
	for _, args := range []map[string]any{nil, {"_project_id": "other", "budget_tokens": 10}, {"text": "ok"}, {"action": "cancel"}, {"budget_tokens": 0.5}, {"budget_usd": -1}, {"budget_tokens": nil}, {"max_agents": 0}, {"hard_stop": true}, {"add_hours": 9000}, {"pace_amount": -1}, {"pace_amount": 10, "pace_unit": "other"}, {"add_hours": 1, "approvals": []string{}}} {
		if _, err := f.chat(controlCaller(), "mission_set_limits", id, b.ControlRevision, args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if f.review(id).ControlRevision != b.ControlRevision {
		t.Fatal("changed state after failed control")
	}
	args := map[string]any{"add_hours": 2, "max_agents": 2, "pace_amount": 100, "pace_window": "day", "budget_usd": 5, "budget_tokens": 1000, "hard_stop": true}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := f.chat(controlCaller(), "mission_set_limits", id, b.ControlRevision, args)
			results <- err
		}()
	}
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected one successful extension")
	}
	m := f.mission(id)
	original, _ := time.Parse(time.RFC3339, b.Mission.DeadlineAt)
	if m.MaxAgents != 2 || m.BudgetUSD != 5 || m.Budget.BudgetTokens != 1000 || !m.Budget.HardStop || m.Budget.PaceWindow != "day" || m.Status != statusPaused || m.DeadlineAt != original.Add(2*time.Hour).Format(time.RFC3339) {
		t.Fatal(m)
	}
}
