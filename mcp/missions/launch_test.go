package main

import (
	"context"
	sdk "github.com/apteva/app-sdk"
	"testing"
)

func chatLaunchCaller() *sdk.Caller {
	c := reader()
	c.AgentID = helper
	c.Grants = append(c.Grants, sdk.Grant{Effect: "allow", Permission: launchPermission, Resource: "*"})
	return c
}

func makeChatDraft(f *fixture, leadID int64) map[string]any {
	plan := map[string]any{"outcome": "Organize files", "checks": []any{map[string]any{"statement": "Verify folder"}}, "hours": 1, "max_agents": 1, "budget_tokens": 50000, "hard_stop": true}
	if leadID != 0 {
		plan["lead_agent_id"] = leadID
	}
	saved := f.must(helper, "mission_preview", plan)["mission"].(map[string]any)
	return map[string]any{"mission_id": saved["id"], "draft_revision": saved["draft_revision"]}
}

func TestChatLaunchAccessAndRevision(t *testing.T) {
	f := newFixture(t)
	args := makeChatDraft(f, lead)
	args["_project_id"] = testProject
	invoke := func(c *sdk.Caller) (any, error) {
		return f.app.toolLaunch(sdk.WithCaller(context.Background(), c), f.ctx, args)
	}
	for _, change := range []func(*sdk.Caller){
		func(c *sdk.Caller) { c.Grants = c.Grants[:1]; c.DefaultEffect = "allow" },
		func(c *sdk.Caller) { c.Grants[1].Effect = "deny" },
		func(c *sdk.Caller) { c.Grants[1].Resource = "other" },
		func(c *sdk.Caller) { c.AgentID = 0 },
		func(c *sdk.Caller) { c.ThreadRole = "main" },
		func(c *sdk.Caller) { c.ThreadID = "" },
		func(c *sdk.Caller) { c.ProjectID = "other" },
		func(c *sdk.Caller) { c.AppInstallID = 8 },
		func(c *sdk.Caller) { c.SubjectID = "customer" },
	} {
		c := chatLaunchCaller()
		change(c)
		if _, err := invoke(c); err == nil {
			t.Fatalf("unauthorized launch %+v", c)
		}
	}
	c := chatLaunchCaller()
	for key, value := range map[string]any{"draft_revision": "stale", "mission_id": 1.5, "manager_id": lead, "_project_id": "elsewhere", "outcome": "replacement", "budget_tokens": 100000, "lead_agent_id": outsider} {
		old, exists := args[key]
		args[key] = value
		if _, err := invoke(c); err == nil {
			t.Fatal("accepted invalid", key)
		}
		if exists {
			args[key] = old
		} else {
			delete(args, key)
		}
	}
	if len(f.p.sent) != 0 {
		t.Fatal("briefed before authorization")
	}
	result, err := invoke(c)
	if err != nil {
		t.Fatal(err)
	}
	m := result.(map[string]any)["mission"].(*Mission)
	if m.ID != 1 || m.Status != "running" || m.JudgeAgentID != lead || m.Budget.BudgetTokens != 50000 || !m.Budget.HardStop || len(f.p.sent) != 1 {
		t.Fatal("failed to launch reviewed plan")
	}
	if _, err = invoke(c); err == nil || len(f.p.sent) != 1 {
		t.Fatal("replayed launch")
	}
}

func TestChatLaunchProvisionsOnlyReviewedManager(t *testing.T) {
	t.Setenv("APTEVA_INSTALL_ID", "7")
	f := newFixture(t)
	f.p.agents = nil
	ctx := sdk.WithCaller(context.Background(), chatLaunchCaller())
	args := makeChatDraft(f, 0)
	rev := args["draft_revision"].(string)
	for i := 0; i < 2; i++ {
		result, err := f.app.toolLaunch(ctx, f.ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		plan := result.(map[string]any)
		create := plan["agents_create"].(map[string]any)
		if plan["launched"] != false || plan["manager_required"] != true || create["start"] != false || create["name"] != "Manager" || create["project_id"] != testProject || create["idempotency_key"] != "missions:7:"+rev+":manager" || len(f.p.sent) != 0 {
			t.Fatal("invalid manager instructions")
		}
	}
	args["manager_id"] = lead
	f.p.agents = []sdk.PlatformAgent{{ID: lead, Name: "Manager", ProjectID: testProject, Mode: "cautious", Status: "running", AttachedToCaller: true, Labels: map[string]string{"mission_proposal": "wrong"}}}
	if _, err := f.app.toolLaunch(ctx, f.ctx, args); err == nil {
		t.Fatal("accepted unrelated manager")
	}
	f.p.agents[0].Labels["mission_proposal"] = rev
	f.p.agents[0].Status = "stopped"
	if _, err := f.app.toolLaunch(ctx, f.ctx, args); err == nil {
		t.Fatal("accepted stopped manager")
	}
	f.p.agents[0].Status = "running"
	out, err := f.app.toolLaunch(ctx, f.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)["mission"].(*Mission)
	if m.ID != 1 || m.LeadAgentID != lead || m.JudgeAgentID != lead || m.Status != "running" || len(f.p.sent) != 1 || f.p.sentTo(lead, "Verify the team's evidence") != 1 {
		t.Fatal("wrong launch")
	}
}
