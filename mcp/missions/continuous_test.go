package main

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func ongoingPlan() map[string]any {
	return map[string]any{"outcome": "Maintain bakery sales", "mode": continuous, "lead_agent_id": lead, "max_interval_minutes": 120, "max_agents": 1, "approvals": []string{"ad spend"}, "objectives": []any{map[string]any{"statement": "paid orders", "source": "private ledger", "target": 200, "comparison": "gte", "warning": 210}}}
}
func (f *fixture) ongoing(extra map[string]any) int64 {
	f.t.Helper()
	plan := ongoingPlan()
	maps.Copy(plan, extra)
	return int64(f.must(lead, "mission_start", plan)["mission"].(map[string]any)["id"].(float64))
}
func reading(id int64, request string, value int) map[string]any {
	return map[string]any{"mission_id": id, "agreement_revision": 1, "request_id": request, "summary": "private findings", "next_review_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "observations": []any{map[string]any{"objective": 1, "value": value, "evidence": "confidential proof"}}}
}
func (f *fixture) change(c Change) Change {
	f.t.Helper()
	preview, err := f.app.operatorChange(f.ctx, testProject, "change-preview", c)
	if err != nil {
		f.t.Fatal(err)
	}
	c.Token = preview.(map[string]any)["confirmation"].(string)
	if _, err = f.app.operatorChange(f.ctx, testProject, "change-apply", c); err != nil {
		f.t.Fatal(err)
	}
	return c
}
func TestContinuousAssessmentAndExpiry(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	if m := f.mission(id); m.Due == "" || m.Health != unknown || m.DeadlineAt != "" || m.JudgeAgentID != lead || f.p.sentTo(lead, "ad spend") != 1 {
		t.Fatalf("invalid baseline %+v", m)
	}
	if _, err := f.call(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "healthy"}); err == nil {
		t.Fatal("agent ended oversight")
	}
	due := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for i, c := range []struct {
		n    int
		want string
	}{{220, "on_track"}, {200, "at_risk"}, {199, "off_track"}, {214, "on_track"}} {
		args := reading(id, itoa(int64(i)), c.n)
		args["next_review_at"] = due
		f.must(lead, "mission_review", args)
		if f.must(lead, "mission_review", args)["already_recorded"] != true {
			t.Fatal("retry not recognized")
		}
		args["summary"] = "different"
		if _, err := f.call(lead, "mission_review", args); err == nil {
			t.Fatal("reused id with conflicting facts")
		}
		m := f.mission(id)
		if m.Health != c.want || m.Status != statusRunning || m.Due != due {
			t.Fatalf("bad reading %+v", m)
		}
		m.refreshHealth(time.Now().Add(2 * time.Hour))
		if m.Health != unknown || m.Freshness != "overdue" {
			t.Fatal("expired reading looked fresh")
		}
	}
	if b := f.review(id); len(b.Reviews) != 4 || len(b.Checks) != 0 {
		t.Fatal("review history or finite checks")
	}
	var payloads string
	if err := f.app.store.db.QueryRow("SELECT group_concat(payload) FROM mission_outbox").Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payloads, "private") || strings.Contains(payloads, "confidential") || strings.Contains(payloads, "bakery") || !strings.Contains(payloads, "off_track") {
		t.Fatal("unsafe or missing public health event")
	}
	later := reading(id, "postpone", 223)
	later["next_review_at"] = time.Now().Add(90 * time.Minute).Format(time.RFC3339)
	if _, err := f.call(lead, "mission_review", later); err == nil {
		t.Fatal("postponed commitment")
	}
}
func TestContinuousReviewerAndPause(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"judge_agent_id": judge})
	r := reading(id, "a", 217)
	if _, err := f.call(judge, "mission_review", r); err == nil {
		t.Fatal("judge submitted")
	}
	f.must(lead, "mission_review", r)
	if m := f.mission(id); m.Pending == nil || m.Last != nil || m.Health != unknown {
		t.Fatal("unverified assessment counted")
	}
	decision := map[string]any{"mission_id": id, "agreement_revision": 1, "request_id": "verify-a", "summary": "confirmed", "decision": "verify", "review_request_id": "a"}
	if _, err := f.call(lead, "mission_review", decision); err == nil {
		t.Fatal("lead verified")
	}
	if len(f.must(judge, "mission_commitments", nil)["commitments"].([]any)) != 1 {
		t.Fatal("no judge commitment")
	}
	f.must(judge, "mission_review", decision)
	if m := f.mission(id); m.Health != "on_track" || m.Pending != nil {
		t.Fatal("judge verification lost")
	}
	r["request_id"] = "b"
	f.must(lead, "mission_review", r)
	for _, op := range []string{"pause", "resume"} {
		if err := f.app.control(f.ctx, f.mission(id), op, controlBody{}); err != nil {
			t.Fatal(err)
		}
		if f.mission(id).Pending != nil {
			t.Fatal("pending assessment survived suspension")
		}
	}
	decision["request_id"] = "verify-b"
	decision["review_request_id"] = "b"
	if _, err := f.call(judge, "mission_review", decision); err == nil {
		t.Fatal("stale verdict")
	}
}
func TestContinuousDraftLinksAndReopening(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"judge_agent_id": lead})
	finish := map[string]any{"mission_id": id, "summary": "first delivery", "checks": []any{map[string]any{"check": 1, "reason": "tested", "evidence": "first proof"}, map[string]any{"check": 2, "reason": "tested", "evidence": "second proof"}}}
	f.must(lead, "mission_finish", finish)
	plan := ongoingPlan()
	plan["predecessor_mission_id"] = id
	d := f.must(helper, "mission_preview", plan)["mission"].(map[string]any)
	draft := f.mission(int64(d["id"].(float64)))
	if draft.ID == id || draft.Status != statusDraft || draft.Due != "" || draft.Predecessor != id {
		t.Fatal("invalid draft")
	}
	next, err := f.app.store.transitionDraft(context.Background(), draft, true)
	if err != nil || next.Due == "" || next.DeadlineAt != "" {
		t.Fatalf("failed ongoing launch %+v %v", next, err)
	}
	child := f.startMission(map[string]any{"parent_mission_id": next.ID})
	if f.mission(child).Parent != next.ID {
		t.Fatal("lost parent")
	}
	c := f.change(Change{ID: id, Action: "reopen", Reset: []int{1}, Reason: "correct issue"})
	b := f.review(id)
	if b.Mission.Percent != 75 || b.Mission.Round != 2 || b.Mission.FinishedAt != "" || len(b.Checks[0].Evidence) != 0 || len(b.Checks[1].Evidence) != 1 || len(b.Changes) != 1 || !strings.Contains(b.Changes[0].Prior.Report, "first delivery") || len(b.Changes[0].Prior.Checks[0].Evidence) != 1 {
		t.Fatalf("incorrect reopen %+v", b)
	}
	if _, err = f.app.operatorChange(f.ctx, testProject, "change-apply", c); err != nil || f.mission(id).Round != 2 {
		t.Fatal("reopen replay")
	}
	if _, err = f.call(lead, "mission_finish", finish); err == nil {
		t.Fatal("stale round completion")
	}
	finish["round"] = 2
	f.must(lead, "mission_finish", finish)
}
func TestReviewRecoveryAndLimits(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	now := time.Now().UTC()
	for _, mins := range []int{1, 3, 4, 16, 20} {
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(time.Duration(mins)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if f.p.sentTo(lead, "Review overdue.") != 1 || f.p.sentTo(lead, "Review still overdue.") != 1 || f.mission(id).Status != statusRunning {
		t.Fatal("missing or duplicate escalation")
	}
	f.must(lead, "mission_review", reading(id, "late", 220))
	if f.mission(id).Notice != 0 {
		t.Fatal("notice not cleared")
	}
	if _, err := f.app.store.db.Exec("UPDATE missions SET deadline_at=? WHERE id=?", now.Add(-time.Hour).Format(time.RFC3339), id); err != nil {
		t.Fatal(err)
	}
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Status != statusWaiting || m.Due != "" {
		t.Fatal("deadline lost")
	}
	if _, err := f.call(lead, "mission_review", reading(id, "blocked", 215)); err == nil {
		t.Fatal("accepted review on hold")
	}
}
func TestContinuousChangesAndAuthorization(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	f.must(lead, "mission_review", reading(id, "before", 220))
	args := map[string]any{"mission_id": id, "action": "amend", "reason": "new target", "outcome": "Look after orders"}
	if _, err := f.call(lead, "mission_change_preview", args); err == nil {
		t.Fatal("agent authorized changes")
	}
	invoke := func(name string) (any, error) {
		for _, tool := range f.app.tools() {
			if tool.Name == name {
				return tool.HandlerCtx(sdk.WithCaller(context.Background(), controlCaller()), f.ctx, args)
			}
		}
		panic(name)
	}
	preview, err := invoke("mission_change_preview")
	if err != nil {
		t.Fatal(err)
	}
	args["confirmation"] = preview.(map[string]any)["confirmation"]
	args["outcome"] = "different"
	if _, err = invoke("mission_change_apply"); err == nil {
		t.Fatal("modified change accepted")
	}
	args["outcome"] = "Look after orders"
	if _, err = invoke("mission_change_apply"); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Revision != 2 || m.Last != nil || m.Health != unknown {
		t.Fatal("old result carried to new agreement")
	}
	if _, err = f.call(lead, "mission_review", reading(id, "stale", 222)); err == nil {
		t.Fatal("accepted old revision")
	}
	f.change(Change{ID: id, Action: "reassign", Lead: outsider, Reason: "handover"})
	if len(f.must(lead, "mission_commitments", nil)["commitments"].([]any)) != 0 || len(f.must(outsider, "mission_commitments", nil)["commitments"].([]any)) != 1 {
		t.Fatal("ownership not transferred")
	}
	f.change(Change{ID: id, Action: "end", Reason: "Closing store"})
	b := f.review(id)
	if b.Mission.Status != statusDone || b.Mission.Due != "" || len(b.Changes) != 3 || len(b.Reviews) != 1 || !strings.Contains(b.Mission.Report, "Closing store") {
		t.Fatal("handover or history missing")
	}
}
func TestAssessmentPrecedence(t *testing.T) {
	var in CreateInput
	raw, _ := json.Marshal(ongoingPlan())
	if err := json.Unmarshal(raw, &in.Plan); err != nil {
		t.Fatal(err)
	}
	m := Mission{Plan: in.Plan}
	m.Objectives = append(m.Objectives, Objective{Statement: "Qualitative rubric"})
	now := time.Now()
	v := 222.0
	r := Assessment{Next: now.Add(time.Hour).Format(time.RFC3339), Observations: []Observation{{Objective: 1, Value: &v, Evidence: "source"}, {Objective: 2, Health: unknown, Evidence: "no access"}}}
	if m.assess(&r, now) != nil || r.Health != unknown {
		t.Fatal("missing data hidden")
	}
	v = 10
	if m.assess(&r, now) != nil || r.Health != "off_track" {
		t.Fatal("breach hidden")
	}
	r.Observations[0].ObservedAt = now.Add(-24 * time.Hour).Format(time.RFC3339)
	if m.assess(&r, now) != nil || r.Health != unknown {
		t.Fatal("stale source used")
	}
}

func TestContinuousOverviewAndManualReview(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	f.must(lead, "mission_review", reading(id, "review", 221))
	if len(overviewMetrics(t, f.app, testProject, false)) != 0 {
		t.Fatal("continuous overview exposed fake percent")
	}
	for range 2 {
		if _, err := f.app.operatorChange(f.ctx, testProject, "review-now", Change{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if f.p.sentTo(lead, "Operator requests") != 1 {
		t.Fatal("manual requests not coalesced")
	}
	first := f.mission(id)
	early := reading(id, "early", 210)
	early["next_review_at"] = time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)
	f.must(lead, "mission_review", early)
	if m := f.mission(id); m.Standing != first.Last.Next || m.Due >= m.Standing {
		t.Fatalf("standing review lost %+v", m)
	}
}
func TestMultipleCommitmentsAndSourceExpiry(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"review_policy": map[string]any{"timezone": "Europe/Madrid", "cadence": "daily at 09:00", "grace_minutes": 5, "escalate_after_minutes": 20}, "objectives": []any{map[string]any{"statement": "Orders", "target": 200, "comparison": "gte", "source": "orders", "max_source_lag_minutes": 15}}})
	r := reading(id, "first", 232)
	if _, err := f.call(lead, "mission_review", r); err == nil {
		t.Fatal("freshness policy bypassed")
	}
	r["observations"].([]any)[0].(map[string]any)["observed_at"] = nowUTC()
	f.must(lead, "mission_review", r)
	m := f.mission(id)
	m.refreshHealth(time.Now().Add(20 * time.Minute))
	if m.Health != unknown {
		t.Fatal("stale green")
	}
	second := f.ongoing(nil)
	commits := f.must(lead, "mission_commitments", nil)["commitments"].([]any)
	if len(commits) != 2 || commits[0].(map[string]any)["mission_id"] != float64(second) {
		t.Fatal("incorrect ordering")
	}
	if len(f.must(outsider, "mission_commitments", nil)["commitments"].([]any)) != 0 {
		t.Fatal("disclosed obligations")
	}
	if err := f.checkOverdue(f.mission(id), time.Now().Add(66*time.Minute)); err != nil || f.mission(id).Notice != 1 {
		t.Fatal("custom grace missed", err)
	}
}
func TestReopenPreservesExhaustedLimit(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"judge_agent_id": lead, "budget_tokens": 100, "hard_stop": true})
	f.must(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "done", "checks": []any{map[string]any{"check": 1, "reason": "tested", "evidence": "one"}, map[string]any{"check": 2, "reason": "tested", "evidence": "two"}}})
	if _, err := f.app.store.db.Exec("UPDATE mission_budgets SET tokens_used=100 WHERE mission_id=?", id); err != nil {
		t.Fatal(err)
	}
	f.change(Change{ID: id, Action: "reopen", Reason: "redo"})
	m := f.mission(id)
	if m.Status != statusPaused || m.Budget.TokensUsed != 100 || m.Percent != 0 {
		t.Fatalf("limit or reset lost %+v", m)
	}
	if err := f.app.control(f.ctx, m, "resume", controlBody{Round: 2}); err == nil {
		t.Fatal("resumed exhausted mission")
	}
}

func TestContinuousActivityClearsFiniteSnapshot(t *testing.T) {
	f := newFixture(t)
	f.startMission(nil)
	f.ongoing(nil)
	items := readActivity(t, f.app.store)
	last := items[len(items)-1].Metadata.Snapshot
	if last == nil || !last.Clear {
		t.Fatalf("expected clear, got %+v", last)
	}
}
