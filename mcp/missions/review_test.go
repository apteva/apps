package main

import (
	"strings"
	"testing"
)

func TestBatchEvidenceThenLeadFinish(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"judge_agent_id": lead})
	f.addWorker(id)
	readActivity(t, f.app.store)
	start := len(f.p.sent)
	before := len(f.review(id).Events)
	f.must(worker, "mission_check", map[string]any{"mission_id": id, "checks": []any{
		map[string]any{"check": 1, "evidence": "Live URL"},
		map[string]any{"check": 2, "evidence": "Signed copy"},
	}})
	if len(f.p.sent) != start+1 || f.p.sentTo(lead, "check 2 has new evidence") != 1 {
		t.Fatal("expected a single review request")
	}
	f.must(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "Ready", "checks": []any{
		map[string]any{"check": 1, "reason": "Loaded URL"},
		map[string]any{"check": 2, "reason": "Verified signature"},
	}})
	b := f.review(id)
	if b.Mission.Status != statusDone || b.Mission.Percent != 100 || !strings.Contains(b.Mission.Report, "Signed copy") || len(b.Events) != before+2 || len(f.p.sent) != start+1 {
		t.Fatalf("unexpected result %+v", b)
	}
	events := readActivity(t, f.app.store)
	if len(events) != 2 || events[0].Type != "mission.progress" || events[0].Metadata.Snapshot.Completed != 100 || events[1].Type != "mission.completed" {
		t.Fatalf("expected one progress event and completion, got %+v", events)
	}
	for _, c := range b.Checks {
		if c.Percent != 100 || c.JudgedBy != lead || len(c.Evidence) != 1 || c.Evidence[0].AgentID != worker {
			t.Fatalf("bad check %+v", c)
		}
	}
}

func TestBatchCannotBypassReview(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	f.addWorker(id)
	good := map[string]any{"check": 1, "evidence": "Verified", "reason": "Confirmed"}
	args := func(items ...any) map[string]any { return map[string]any{"mission_id": id, "checks": items} }
	start := len(f.p.sent)
	before := len(f.review(id).Events)
	for _, tc := range []struct {
		actor int64
		tool  string
		args  map[string]any
	}{
		{lead, "mission_finish", args(good)},
		{judge, "mission_finish", args(good, map[string]any{"check": 2, "reason": "OK", "evidence": "Mine"})},
		{worker, "mission_check", args(map[string]any{"check": 1, "evidence": "one"}, map[string]any{"check": 2, "percent": 100, "reason": "invalid"})},
		{worker, "mission_check", args(map[string]any{"check": 1, "evidence": "one"}, map[string]any{"check": 1, "evidence": "two"})},
		{worker, "mission_check", args(map[string]any{"check": 1, "evidence": "one"}, map[string]any{"check": 9, "evidence": "two"})},
		{lead, "mission_check", args(map[string]any{"check": 1.5, "evidence": "one"})},
		{judge, "mission_check", args(map[string]any{"check": 1, "percent": 101, "reason": "invalid"})},
	} {
		if _, err := f.call(tc.actor, tc.tool, tc.args); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	b := f.review(id)
	if len(b.Events) != before || len(f.p.sent) != start || len(b.Checks[0].Evidence) != 0 || b.Mission.Percent != 0 {
		t.Fatal("partial batch effects")
	}
}

func TestOneCallFinishRollbackAndHolds(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"judge_agent_id": lead})
	updates := []any{map[string]any{"check": 1, "evidence": "test", "reason": "verified"}, map[string]any{"check": 2, "evidence": "copy", "reason": "signed"}}
	args := map[string]any{"mission_id": id, "checks": updates[:1]}
	if _, err := f.call(lead, "mission_finish", args); err == nil {
		t.Fatal("accepted incomplete finish")
	}
	args["checks"] = updates
	for _, status := range []string{statusPaused, statusWaiting, statusRunning} {
		if err := f.app.store.SetStatus(id, status, ""); err != nil {
			t.Fatal(err)
		}
		if status != statusRunning {
			if _, err := f.call(lead, "mission_finish", args); err == nil {
				t.Fatal("finished on hold")
			}
		}
	}
	db := f.app.store.db
	if _, err := db.Exec("CREATE TRIGGER reject_finish BEFORE INSERT ON mission_events WHEN NEW.kind='finished' BEGIN SELECT RAISE(ABORT,'forced failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call(lead, "mission_finish", args); err == nil {
		t.Fatal("expected failure")
	}
	b := f.review(id)
	if b.Mission.Status != statusRunning || b.Mission.Percent != 0 || len(b.Checks[0].Evidence) != 0 {
		t.Fatal("failed finish leaked changes")
	}
	if _, err := db.Exec("DROP TRIGGER reject_finish"); err != nil {
		t.Fatal(err)
	}
	f.must(lead, "mission_finish", args)
	if f.mission(id).Status != statusDone {
		t.Fatal("expected completion")
	}
}
