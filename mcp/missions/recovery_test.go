package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (f *fixture) checkOverdue(m *Mission, at time.Time) error {
	team, err := f.app.team(f.ctx, m)
	if err != nil {
		return err
	}
	return f.app.checkOverdue(f.ctx, m, team, at)
}

func (f *fixture) recoveryTick(id int64, at time.Time) *Mission {
	f.t.Helper()
	if err := f.checkOverdue(f.mission(id), at); err != nil {
		f.t.Fatal(err)
	}
	return f.mission(id)
}

func (f *fixture) countRecovery(id int64, kind string) int {
	f.t.Helper()
	var n int
	if err := f.app.store.db.QueryRow("SELECT count(*) FROM mission_events WHERE mission_id=? AND kind=?", id, kind).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) toggleRecovery(id int64, enabled bool) {
	f.t.Helper()
	req := httptest.NewRequest("POST", fmt.Sprintf("/missions/%d/recovery", id), strings.NewReader(fmt.Sprintf(`{"auto_recovery":%t}`, enabled)))
	req.Header.Set("X-User-ID", "7")
	req.Header.Set("X-Apteva-Operator-ID", "7")
	req.Header.Set("X-Apteva-Project-ID", testProject)
	rec := httptest.NewRecorder()
	f.app.handleMissions(rec, req)
	if rec.Code != 200 || f.mission(id).Policy.recoveryEnabled() != enabled {
		f.t.Fatalf("switch failed: %d %s", rec.Code, rec.Body)
	}
}

func TestRecoveryScheduleSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	prior := f.mission(id)
	due, err := time.Parse(time.RFC3339, prior.Due)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ minute, attempts, notice int }{{1, 0, 0}, {2, 1, 1}, {4, 1, 1}, {5, 2, 1}, {9, 2, 1}, {10, 3, 1}, {14, 3, 1}, {15, 3, 2}, {40, 3, 2}} {
		at := due.Add(time.Duration(x.minute) * time.Minute)
		m := f.recoveryTick(id, at)
		f.recoveryTick(id, at)
		if err := f.checkOverdue(prior, at); err != nil {
			t.Fatal(err)
		}
		if m.Notice != x.notice || f.countRecovery(id, "review_recovery_attempted") != x.attempts || f.p.sentTo(lead, "Review overdue.") != x.attempts {
			t.Fatalf("minute %d, notice %d recovery %+v", x.minute, m.Notice, m.Recovery)
		}
		if x.minute == 2 {
			if err := f.app.OnUnmount(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.app = &App{}
			if err := f.app.OnMount(f.ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if f.p.sentTo(lead, "Diagnose") != 1 || f.p.sentTo(lead, "Review still overdue.") != 1 || f.countRecovery(id, "review_recovery_started") != 1 || f.mission(id).Recovery.Next != "" {
		t.Fatal("unbounded, duplicate or absent retry")
	}
}

func TestRecoveryOperatorSwitchPreservesCommitment(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	f.must(lead, "mission_review", reading(id, "before", 220))
	m := f.mission(id)
	due, _ := time.Parse(time.RFC3339, m.Due)
	if code, _ := f.http("POST", fmt.Sprintf("/missions/%d/recovery", id), map[string]bool{"auto_recovery": false}); code != 403 {
		t.Fatalf("unauthorized toggle %d", code)
	}
	if f.app.control(f.ctx, m, "recovery", controlBody{}) == nil {
		t.Fatal("missing switch value accepted")
	}
	at := due.Add(2 * time.Minute)
	missed := f.recoveryTick(id, at)
	f.toggleRecovery(id, false)
	f.toggleRecovery(id, false)
	if err := f.checkOverdue(missed, at.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	off := f.recoveryTick(id, at.Add(4*time.Minute))
	if off.Revision != m.Revision || off.Due != m.Due || off.Last.Request != m.Last.Request || off.Health != m.Health || off.Notice != 1 || off.Recovery.Attempts != 1 || f.countRecovery(id, "review_recovery_changed") != 1 || f.p.sentTo(lead, "Review overdue.") != 1 {
		t.Fatal("disable changed the agreement or sent another wake")
	}
	f.toggleRecovery(id, true)
	active := f.recoveryTick(id, at.Add(4*time.Minute))
	if active.Recovery.Attempts != 2 || f.p.sentTo(lead, "Review overdue.") != 2 {
		t.Fatal("reenabling reset or lost the retry")
	}
	f.toggleRecovery(id, false)
	final := f.recoveryTick(id, at.Add(20*time.Minute))
	if final.Notice != 2 || f.p.sentTo(lead, "Review still overdue.") != 0 || f.countRecovery(id, "review_overdue") != 2 {
		t.Fatal("disabled escalation woke the lead or lost the alert")
	}
	f.change(Change{ID: id, Action: "amend", Policy: &ReviewPolicy{Grace: 4}, Reason: "adjust review grace"})
	if f.mission(id).Policy.recoveryEnabled() {
		t.Fatal("an amendment silently enabled recovery")
	}
}

func TestRecoveryDisabledFromLaunch(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"review_policy": map[string]any{"auto_recovery": false}})
	now := time.Now()
	for _, delay := range []int{3, 5, 10, 16} {
		f.recoveryTick(id, now.Add(time.Duration(delay)*time.Minute))
	}
	if f.mission(id).Recovery != nil || f.countRecovery(id, "review_recovery_attempted") != 0 || f.p.sentTo(lead, "overdue.") != 0 || f.mission(id).Notice != 2 {
		t.Fatal("disabled launch")
	}
	finite := f.startMission(nil)
	on := true
	if f.app.control(f.ctx, f.mission(finite), "recovery", controlBody{AutoRecovery: &on}) == nil {
		t.Fatal("finite mission accepted recovery")
	}
}

func TestRecoveryJudgeAndVerifiedEvidence(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"judge_agent_id": judge})
	now := time.Now()
	f.recoveryTick(id, now.Add(3*time.Minute))
	f.must(lead, "mission_review", reading(id, "late", 140))
	if f.countRecovery(id, "review_recovered") != 0 {
		t.Fatal("unverified submission recovered")
	}
	pending := f.recoveryTick(id, now.Add(4*time.Minute))
	if pending.Recovery == nil || pending.Recovery.Owner != judge || f.p.sentTo(judge, "Review overdue.") != 1 || f.p.sentTo(lead, "Review overdue.") != 1 {
		t.Fatal("verification wake went to wrong agent")
	}
	decision := map[string]any{"mission_id": id, "agreement_revision": 1, "request_id": "verify-late", "decision": "verify", "summary": "verified", "review_request_id": "late"}
	f.must(judge, "mission_review", decision)
	f.must(judge, "mission_review", decision)
	if err := f.checkOverdue(pending, now.Add(9*time.Minute)); err != nil {
		t.Fatal(err)
	}
	m := f.mission(id)
	if m.Recovery != nil || m.Notice != 0 || m.Health != "off_track" || f.countRecovery(id, "review_recovered") != 1 || f.p.sentTo(judge, "Review overdue.") != 1 {
		t.Fatal("coverage or business health wrong after verification")
	}
}

func TestRecoveryRespectsOwnerAndMissionPauses(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	now := time.Now()
	f.p.agents[0].Paused = true
	if m := f.recoveryTick(id, now.Add(3*time.Minute)); m.Recovery != nil || m.Notice != 1 {
		t.Fatal("paused agent consumed an attempt")
	}
	f.p.agents[0].Paused = false
	f.p.agents[0].Status = "stopped"
	if m := f.recoveryTick(id, now.Add(4*time.Minute)); m.Recovery != nil {
		t.Fatal("stopped agent consumed an attempt")
	}
	f.p.agents[0].Status = "running"
	m := f.recoveryTick(id, now.Add(6*time.Minute))
	if m.Recovery == nil || m.Recovery.Attempts != 1 {
		t.Fatal("missed active owner")
	}
	if err := f.app.control(f.ctx, m, "pause", controlBody{}); err != nil {
		t.Fatal(err)
	}
	if err := f.checkOverdue(m, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if f.mission(id).Recovery != nil || f.p.sentTo(lead, "overdue.") != 1 {
		t.Fatal("wake after pause")
	}
}

func TestRecoveryRequiresCurrentObservation(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	f.recoveryTick(id, time.Now().Add(3*time.Minute))
	stale := reading(id, "old", 230)
	stale["observations"].([]any)[0].(map[string]any)["observed_at"] = time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	f.must(lead, "mission_review", stale)
	if m := f.mission(id); m.Health != unknown || m.Recovery == nil || f.countRecovery(id, "review_recovered") != 0 {
		t.Fatal("stale reading restored coverage")
	}
	fresh := reading(id, "new", 140)
	fresh["next_review_at"] = stale["next_review_at"]
	f.must(lead, "mission_review", fresh)
	if m := f.mission(id); m.Health != "off_track" || m.Recovery != nil || f.countRecovery(id, "review_recovered") != 1 {
		t.Fatal("current breach did not restore coverage")
	}
}

func TestRecoveryDeliveryFailureAndHardStop(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(map[string]any{"budget_tokens": 100, "hard_stop": true})
	now := time.Now().UTC()
	f.p.sendErr = fmt.Errorf("delivery unavailable")
	m := f.recoveryTick(id, now.Add(3*time.Minute))
	if m.Recovery == nil || m.Recovery.Next == "" || f.countRecovery(id, "notice") != 1 {
		t.Fatal("delivery failure was not recorded for retry")
	}
	f.p.sendErr = nil
	f.recoveryTick(id, now.Add(6*time.Minute))
	if f.p.sentTo(lead, "Review overdue.") != 1 || f.countRecovery(id, "review_recovered") != 0 {
		t.Fatal("retry failed or delivery counted as review")
	}
	f.p.use(lead, 150, 0, 0, now.Add(7*time.Minute))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "budget" || m.Recovery != nil || f.p.sentTo(lead, "Review overdue.") != 1 {
		t.Fatal("retry bypassed budget hold")
	}
}

func TestReviewSchedulingGuidance(t *testing.T) {
	f := newFixture(t)
	id := f.ongoing(nil)
	result := f.must(lead, "mission_review", reading(id, "check", 220))
	commitments := f.must(lead, "mission_commitments", nil)
	for _, hint := range []string{continuousBrief, reviewWake, result["next"].(string), commitments["next"].(string)} {
		if !strings.Contains(hint, "pending_wake_at") || !strings.Contains(hint, "pace(sleep=") || strings.Contains(hint, "Inspect pace()") {
			t.Fatal("scheduling should use the existing wake context and a direct timing call")
		}
	}
}
