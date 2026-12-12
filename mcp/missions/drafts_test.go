package main

import (
	"context"
	"database/sql"
	"encoding/json"
	sdk "github.com/apteva/app-sdk"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewBeforeMissionLaunch(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"outcome": "Save a report", "lead_agent_id": lead, "judge_agent_id": judge, "checks": []any{map[string]any{"statement": "Report exists"}}, "hours": 2, "budget_tokens": 5000, "max_agents": 3, "hard_stop": true}
	review := func(method, revision, operator string) int {
		raw, _ := json.Marshal(map[string]string{"revision": revision, "action": "launch"})
		req := httptest.NewRequest(method, "/missions/1/launch", strings.NewReader(string(raw)))
		req.Header.Set("X-User-ID", "7")
		req.Header.Set("X-Apteva-Operator-ID", operator)
		req.Header.Set("X-Apteva-Project-ID", testProject)
		rec := httptest.NewRecorder()
		f.app.handleMissions(rec, req)
		return rec.Code
	}
	preview := func() string {
		return f.must(helper, "mission_preview", args)["mission"].(map[string]any)["draft_revision"].(string)
	}
	old := preview()
	args["mission_id"] = 1
	args["draft_revision"] = old
	if _, err := f.call(outsider, "mission_preview", args); err == nil {
		t.Fatal("another author edited draft")
	}
	args["hours"] = 1
	rev := preview()
	if _, err := f.call(helper, "mission_preview", args); err == nil {
		t.Fatal("accepted stale edit")
	}
	if review("GET", "", "7") != 405 || review("POST", old, "7") != 409 || review("POST", rev, "") != 403 || len(f.p.sent) != 0 {
		t.Fatal("unreviewed mission or invalid preview")
	}
	if review("POST", rev, "7") != 200 || review("POST", rev, "7") != 409 || f.p.sentTo(lead, "") != 1 || f.p.sentTo(judge, "") != 1 {
		t.Fatal("expected exactly one briefing per role")
	}
	delete(args, "mission_id")
	delete(args, "draft_revision")
	m, err := f.app.store.Get(testProject, 1)
	if err != nil || m.Status != statusRunning || m.Hours != 1 || m.DraftRevision != "" {
		t.Fatal("did not transition original draft")
	}
	for k, v := range map[string]any{"max_agents": 0, "hours": 0, "budget_tokens": -1, "judge_agent_id": -1, "lead_agent_id": int64(8000)} {
		before := args[k]
		args[k] = v
		if _, err := f.call(helper, "mission_preview", args); err == nil {
			t.Error("accepted invalid", k)
		}
		args[k] = before
	}
}

func TestDraftRollbackAndNoExpiry(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"outcome": "Save a report", "lead_agent_id": lead, "judge_agent_id": judge, "checks": []any{map[string]any{"statement": "Report exists"}}, "hours": 2, "budget_usd": 4, "max_agents": 3}
	draft := func() string {
		return f.must(helper, "mission_preview", args)["mission"].(map[string]any)["draft_revision"].(string)
	}
	path := "/missions/1/"
	post := func(revision, action, project string) int {
		data, _ := json.Marshal(map[string]string{"revision": revision, "action": action})
		req := httptest.NewRequest("POST", path+action, strings.NewReader(string(data)))
		req.Header.Set("X-User-ID", "7")
		req.Header.Set("X-Apteva-Operator-ID", "7")
		req.Header.Set("X-Apteva-Project-ID", project)
		rec := httptest.NewRecorder()
		f.app.handleMissions(rec, req)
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
	path = "/missions/2/"
	rev = draft()
	sql("UPDATE missions SET created_at='2020-01-01T00:00:00Z' WHERE id=2")
	sql("CREATE TRIGGER reject_mission BEFORE UPDATE OF status ON missions BEGIN SELECT RAISE(ABORT,'write failure'); END")
	if post(rev, "launch", testProject) == 200 || len(f.p.sent) != 0 {
		t.Fatal("launched despite failed transaction")
	}
	sql("DROP TRIGGER reject_mission")
	if post(rev, "launch", testProject) != 200 || f.p.sentTo(lead, "") != 1 || f.p.sentTo(judge, "") != 1 {
		t.Fatal("failed to restore draft after rollback")
	}
}

func TestManagerDraft(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing bool
		reviewer int64
	}{
		{"empty project", false, 0},
		{"new manager with reviewer", false, judge},
		{"existing lead", true, 0},
		{"explicit lead review", true, lead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			args := map[string]any{"outcome": "Manage files", "checks": []any{map[string]any{"statement": "Changes verified"}}, "hours": 1, "budget_tokens": 5000, "max_agents": 1}
			manager := f.p.agents[0]
			if tc.existing {
				args["lead_agent_id"] = lead
			} else if tc.reviewer == judge {
				f.p.agents = f.p.agents[1:]
			} else {
				f.p.agents = nil
			}
			if tc.reviewer != 0 {
				args["judge_agent_id"] = tc.reviewer
			}
			draft := f.must(helper, "mission_preview", args)["mission"].(map[string]any)
			rev := draft["draft_revision"].(string)
			if len(f.p.sent) != 0 {
				t.Fatal("preview was not inert")
			}
			post := func(action string, id int64) int {
				data, _ := json.Marshal(map[string]any{"revision": rev, "action": action, "manager_id": id})
				req := httptest.NewRequest("POST", "/missions/1/"+action, strings.NewReader(string(data)))
				req.Header.Set("X-User-ID", "7")
				req.Header.Set("X-Apteva-Operator-ID", "7")
				req.Header.Set("X-Apteva-Project-ID", testProject)
				rec := httptest.NewRecorder()
				f.app.handleMissions(rec, req)
				return rec.Code
			}
			var provisioned int64
			if !tc.existing {
				if draft["lead_name"] != "Manager" || post("prepare", 0) != 200 || post("launch", 0) == 200 || post("launch", helper) == 200 {
					t.Fatal("unbound lead accepted")
				}
				manager.Name = "Manager"
				manager.Labels = map[string]string{"mission_proposal": "other"}
				f.p.agents = append(f.p.agents, manager)
				if post("launch", lead) == 200 {
					t.Fatal("wrong draft")
				}
				manager.Labels["mission_proposal"] = rev
				current := &f.p.agents[len(f.p.agents)-1]
				current.ProjectID = "other"
				if post("launch", lead) == 200 {
					t.Fatal("wrong project")
				}
				current.ProjectID = testProject
				current.Paused = true
				if post("launch", lead) == 200 {
					t.Fatal("paused manager")
				}
				current.Paused = false
				provisioned = lead
			} else if post("prepare", 0) == 200 || post("launch", outsider) == 200 {
				t.Fatal("allowed replacement of selected lead")
			}
			if len(f.p.sent) != 0 || post("launch", provisioned) != 200 || post("launch", provisioned) != 409 || f.p.sentTo(lead, "") != 1 {
				t.Fatal("expected exactly one launch")
			}
			m, err := f.app.store.Get(testProject, 1)
			if err != nil || m.LeadAgentID != lead || m.MaxAgents != 1 {
				t.Fatalf("bad launch: %+v %v", m, err)
			}
			if tc.reviewer == judge {
				if m.JudgeAgentID != judge || f.p.sentTo(judge, "") != 1 {
					t.Fatal("lost independent review")
				}
			} else if m.JudgeAgentID != lead || len(f.p.sent) != 1 || f.p.sentTo(lead, "Verify the team's evidence") != 1 {
				t.Fatal("lead should review")
			}
		})
	}
}

func TestDraftDiscoveryAndIsolation(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"outcome": "Organize files", "checks": []any{map[string]any{"statement": "Check files"}}, "budget_tokens": 5000, "hours": 2, "max_agents": 1}
	for i := 1; i <= 2; i++ {
		m := f.must(helper, "mission_preview", args)["mission"].(map[string]any)
		if m["id"] != float64(i) || m["status"] != "draft" || m["deadline_at"] != nil {
			t.Fatalf("bad draft %+v", m)
		}
	}
	ctx := sdk.WithCaller(context.Background(), reader())
	for status, want := range map[string]int{"draft": 2, "all": 2, "open": 0, "running": 0} {
		page, err := f.app.toolList(ctx, f.ctx, map[string]any{"status": status})
		if err != nil || len(page.(missionPage).Missions) != want {
			t.Fatalf("%s: %+v %v", status, page, err)
		}
	}
	m := f.must(helper, "mission_get", map[string]any{"mission_id": 1})["mission"].(map[string]any)
	args["mission_id"] = 1
	args["draft_revision"] = m["draft_revision"]
	args["budget_tokens"] = 7000
	args["checks"] = []any{map[string]any{"statement": "Verify folder"}}
	f.must(helper, "mission_preview", args)
	all, err := f.app.store.List(testProject, []string{statusDraft}, 100)
	if err != nil || len(all) != 2 {
		t.Fatal(err)
	}
	for _, d := range all {
		if len(d.Checks) != 1 || (d.ID == 1 && (d.Checks[0].Statement != "Verify folder" || d.Budget.BudgetTokens != 7000)) || (d.ID == 2 && d.Budget.BudgetTokens != 5000) {
			t.Fatalf("wrong plan %+v", d)
		}
	}
	if _, err := f.call(helper, "mission_report", map[string]any{"mission_id": 1, "kind": "milestone", "text": "Work"}); err == nil {
		t.Fatal("inert draft accepted work")
	}
	active, err := f.app.store.Active()
	if err != nil || len(active) > 0 || len(f.p.sent) != 0 {
		t.Fatal("draft active")
	}
}

func TestMigratePlansAndRunningWork(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob("migrations/*.sql")
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(file, "006_") {
			exec("INSERT INTO missions(id,project_id,title,outcome,lead_agent_id,judge_agent_id,created_at,updated_at,activity_revision) VALUES(9,'p','Original','Work',10,11,'t','t',7)")
			exec("INSERT INTO mission_checks(id,mission_id,position,statement,percent) VALUES(14,9,1,'Artifact',100)")
			exec("INSERT INTO mission_evidence(mission_id,check_id,body,created_at) VALUES(9,14,'proof','t')")
			exec("INSERT INTO mission_budgets(mission_id,budget_tokens,tokens_used) VALUES(9,500,40)")
			exec("INSERT INTO mission_events(mission_id,kind,created_at) VALUES(9,'started','t')")
			old := CreateInput{ProjectID: "p", Outcome: "New project", Hours: 4, MaxAgents: 1, Approvals: []string{"deletion"}, Budget: BudgetInput{BudgetTokens: 1234, HardStop: true}, Checks: []CheckInput{{Statement: "Folder exists"}}}
			plan, _ := json.Marshal(map[string]any{"plan": old, "lead": "Manager", "judge": "Manager", "revision": "rev"})
			exec("INSERT INTO mission_proposals VALUES('p',3,'rev',?,1)", string(plan))
		}
		exec(string(raw))
		if strings.Contains(file, "006_") {
			break
		}
	}
	s := &store{db: db}
	old, err := s.Get("p", 9)
	if err != nil || old.Percent != 100 || old.Budget.TokensUsed != 40 {
		t.Fatalf("lost running mission %+v %v", old, err)
	}
	checks, err := s.Checks(9)
	if err != nil || len(checks) != 1 || len(checks[0].Evidence) != 1 {
		t.Fatal("lost evidence")
	}
	d, err := s.Get("p", 10)
	if err != nil || d.Status != statusDraft || d.Hours != 4 || d.DeadlineAt != "" || d.DraftRevision != "rev" || d.LeadName != "Manager" || d.Budget.BudgetTokens != 1234 || !d.Budget.HardStop || len(d.Approvals) != 1 {
		t.Fatalf("migration %+v %v", d, err)
	}
	d.LeadAgentID, d.JudgeAgentID = 15, 15
	m, err := s.transitionDraft(context.Background(), d, true)
	if err != nil {
		t.Fatal(err)
	}
	deadline, err := time.Parse(time.RFC3339, m.DeadlineAt)
	if err != nil || time.Until(deadline) < 239*time.Minute || m.CreatedAt != d.CreatedAt || m.ID != d.ID {
		t.Fatal("wrong deadline or identity")
	}
	if _, err = s.transitionDraft(context.Background(), d, true); err != errStaleDraft {
		t.Fatal("duplicate launch")
	}
}

func TestOperatorDraftAndAgentBoundary(t *testing.T) {
	f := newFixture(t)
	request := func(method, path string, operator bool, data any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(data)
		req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		req.Header.Set("X-User-ID", "7")
		req.Header.Set("X-Apteva-Operator-ID", "7")
		req.Header.Set("X-Apteva-Project-ID", testProject)
		if !operator {
			req.Header.Set("X-Apteva-Caller-Agent", "22")
		}
		rec := httptest.NewRecorder()
		f.app.handleMissions(rec, req)
		return rec
	}
	body := map[string]any{"status": "draft", "outcome": "Organize files", "checks": []any{map[string]any{"statement": "Check files"}}, "budget_tokens": 5000, "hours": 2, "max_agents": 1}
	if request("POST", "/missions", false, body).Code != 403 || request("POST", "/missions", true, body).Code != 200 {
		t.Fatal("draft creation boundary")
	}
	m, err := f.app.store.Get(testProject, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r := request("GET", "/missions", false, nil); strings.Contains(r.Body.String(), "Organize files") {
		t.Fatal("exposed draft")
	}
	if request("GET", "/missions/1", false, nil).Code != 403 || request("POST", "/missions/1/prepare", false, map[string]any{"revision": m.DraftRevision}).Code != 403 {
		t.Fatal("agent could access operator draft")
	}
	body["mission_id"] = 1
	body["draft_revision"] = m.DraftRevision
	body["budget_tokens"] = 8000
	if _, err = f.call(helper, "mission_start", body); err == nil {
		t.Fatal("direct start accepted draft")
	}
	if _, err = f.call(helper, "mission_preview", body); err == nil {
		t.Fatal("agent edited operator draft")
	}
	if request("POST", "/missions", true, body).Code != 200 || request("POST", "/missions", true, body).Code == 200 {
		t.Fatal("operator edit or stale edit")
	}
	if len(f.p.sent) != 0 {
		t.Fatal("started work")
	}
}
