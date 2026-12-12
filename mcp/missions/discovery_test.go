package main

import (
	"context"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func reader() *sdk.Caller {
	return &sdk.Caller{AgentID: outsider, ProjectID: testProject, ThreadRole: "conversation", ThreadID: "chat-operator", DefaultEffect: "deny",
		Grants: []sdk.Grant{{Permission: projectRead, Effect: "allow", Resource: "*"}}}
}

func TestProjectMissionDiscovery(t *testing.T) {
	f := newFixture(t)
	ctx := sdk.WithCaller(context.Background(), reader())
	list := func(args map[string]any) missionPage {
		t.Helper()
		v, err := f.app.toolList(ctx, f.ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		return v.(missionPage)
	}
	if p := list(nil); p.Missions == nil || len(p.Missions) != 0 || p.NextBeforeID != 0 {
		t.Fatalf("empty project: %+v", p)
	}
	id := f.startMission(nil)
	if p := list(map[string]any{"status": "open"}); len(p.Missions) != 1 || p.Missions[0].ID != id || p.Missions[0].Lead != lead {
		t.Fatalf("open: %+v", p)
	}
	if p := list(map[string]any{"status": "done"}); len(p.Missions) != 0 {
		t.Fatalf("done: %+v", p)
	}
	args := map[string]any{"mission_id": id, "kind": "milestone", "text": "read only"}
	if _, err := f.app.toolGet(ctx, f.ctx, args); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.toolReport(ctx, f.ctx, args); err == nil {
		t.Fatal("reader could report")
	}
	for _, bad := range []map[string]any{{"status": "unknown"}, {"before_id": 0}, {"before_id": 1.5}} {
		if _, err := f.app.toolList(ctx, f.ctx, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := f.app.store.db.Exec("UPDATE missions SET project_id='another' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if p := list(map[string]any{"project_id": "another"}); len(p.Missions) != 0 {
		t.Fatal("cross-project list")
	}
	if _, err := f.app.toolGet(ctx, f.ctx, args); err == nil {
		t.Fatal("cross-project get")
	}
}

func TestMissionReaderRequiresExplicitGrantAndConversation(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	for name, change := range map[string]func(*sdk.Caller){
		"normal default allow": func(c *sdk.Caller) { c.Grants = nil; c.DefaultEffect = "allow" },
		"wildcard":             func(c *sdk.Caller) { c.Grants[0].Permission = "*" },
		"explicit deny": func(c *sdk.Caller) {
			c.Grants = append(c.Grants, sdk.Grant{Effect: "deny", Permission: projectRead, Resource: "*"})
		},
		"another project": func(c *sdk.Caller) { c.ProjectID = "other" },
		"no project":      func(c *sdk.Caller) { c.ProjectID = "" },
		"no agent":        func(c *sdk.Caller) { c.AgentID = 0 },
		"worker":          func(c *sdk.Caller) { c.ThreadRole = "worker" },
		"app":             func(c *sdk.Caller) { c.AppInstallID = 7 },
	} {
		t.Run(name, func(t *testing.T) {
			c := reader()
			change(c)
			ctx := sdk.WithCaller(context.Background(), c)
			if _, err := f.app.toolList(ctx, f.ctx, map[string]any{"_caller": helper}); err == nil {
				t.Fatal("read granted")
			}
			if _, err := f.app.toolGet(ctx, f.ctx, map[string]any{"mission_id": id}); err == nil {
				t.Fatal("detail granted")
			}
		})
	}
	if _, err := f.app.toolList(context.Background(), f.ctx, nil); err == nil {
		t.Fatal("missing caller")
	}
}
func TestMissionListContinuation(t *testing.T) {
	f := newFixture(t)
	ctx := sdk.WithCaller(context.Background(), reader())
	first := f.startMission(nil)
	for i := 0; i < 25; i++ {
		f.startMission(map[string]any{"outcome": "Mission " + itoa(int64(i))})
	}
	v, err := f.app.toolList(ctx, f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	page := v.(missionPage)
	if len(page.Missions) != 25 || page.NextBeforeID != page.Missions[24].ID {
		t.Fatalf("first page: %+v", page)
	}
	v, err = f.app.toolList(ctx, f.ctx, map[string]any{"before_id": page.NextBeforeID})
	if err != nil {
		t.Fatal(err)
	}
	if last := v.(missionPage); len(last.Missions) != 1 || last.Missions[0].ID != first || last.NextBeforeID != 0 {
		t.Fatalf("last page: %+v", last)
	}
}
