package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReviewBeforeMissionLaunch(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"outcome": "Save a report", "lead_agent_id": lead, "judge_agent_id": judge, "checks": []any{map[string]any{"statement": "Report exists"}}, "hours": 2, "budget_tokens": 5000, "max_agents": 3, "hard_stop": true}
	review := func(method, revision, operator string) int {
		raw, _ := json.Marshal(map[string]string{"revision": revision, "action": "launch"})
		req := httptest.NewRequest(method, "/proposals", strings.NewReader(string(raw)))
		req.Header.Set("X-User-ID", "7")
		req.Header.Set("X-Apteva-Operator-ID", operator)
		req.Header.Set("X-Apteva-Project-ID", testProject)
		rec := httptest.NewRecorder()
		f.app.proposals(rec, req)
		return rec.Code
	}
	preview := func() string {
		return f.must(helper, "mission_preview", args)["proposal"].(map[string]any)["revision"].(string)
	}
	old := preview()
	args["hours"] = 1
	rev := preview()
	if review("GET", "", "7") != 200 || review("POST", old, "7") != 409 || review("POST", rev, "") != 403 || len(f.p.sent) != 0 {
		t.Fatal("unreviewed mission or invalid preview")
	}
	if review("POST", rev, "7") != 200 || review("POST", rev, "7") != 409 || f.p.sentTo(lead, "") != 1 || f.p.sentTo(judge, "") != 1 {
		t.Fatal("expected exactly one briefing per role")
	}
	for k, v := range map[string]any{"max_agents": 1, "hours": 0, "budget_tokens": 0, "judge_agent_id": lead, "lead_agent_id": int64(8000)} {
		before := args[k]
		args[k] = v
		if _, err := f.call(helper, "mission_preview", args); err == nil {
			t.Error("accepted invalid", k)
		}
		args[k] = before
	}
}

func TestDraftConsumptionRollbackAndExpiry(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"outcome": "Save a report", "lead_agent_id": lead, "judge_agent_id": judge, "checks": []any{map[string]any{"statement": "Report exists"}}, "hours": 2, "budget_usd": 4, "max_agents": 3}
	draft := func() string {
		return f.must(helper, "mission_preview", args)["proposal"].(map[string]any)["revision"].(string)
	}
	post := func(revision, action, project string) int {
		data, _ := json.Marshal(map[string]string{"revision": revision, "action": action})
		req := httptest.NewRequest("POST", "/proposals", strings.NewReader(string(data)))
		req.Header.Set("X-User-ID", "7")
		req.Header.Set("X-Apteva-Operator-ID", "7")
		req.Header.Set("X-Apteva-Project-ID", project)
		rec := httptest.NewRecorder()
		f.app.proposals(rec, req)
		return rec.Code
	}
	sql := func(q string) {
		if _, err := f.app.store.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rev := draft()
	if post(rev, "launch", "other") != 403 || post(rev, "discard", testProject) != 200 || post(rev, "launch", testProject) != 409 {
		t.Fatal("discard or scope")
	}
	rev = draft()
	sql("UPDATE mission_proposals SET created_at=0")
	if post(rev, "launch", testProject) != 409 {
		t.Fatal("expired draft")
	}
	rev = draft()
	sql("CREATE TRIGGER reject_mission BEFORE INSERT ON missions BEGIN SELECT RAISE(ABORT,'write failure'); END")
	if post(rev, "launch", testProject) == 200 || len(f.p.sent) != 0 {
		t.Fatal("launched despite failed transaction")
	}
	sql("DROP TRIGGER reject_mission")
	if post(rev, "launch", testProject) != 200 || f.p.sentTo(lead, "") != 1 || f.p.sentTo(judge, "") != 1 {
		t.Fatal("failed to restore draft after rollback")
	}
}
