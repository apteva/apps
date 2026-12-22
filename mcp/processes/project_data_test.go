package main

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// projectB answers for a second project whose agents have other IDs.
type projectB struct{ *triggerPlatform }

func (f projectB) GetInstance(id int64) (*sdk.PlatformInstance, error) {
	x, e := f.triggerPlatform.GetInstance(id - 100)
	if x != nil {
		x.ID, x.ProjectID = id, "project-b"
	}
	return x, e
}
func (f projectB) GetAgent(id int64) (*sdk.PlatformAgent, error) { return f.GetInstance(id) }
func (f projectB) ListAppEventSources(string) ([]sdk.AppEventSource, error) {
	if f.offline {
		return []sdk.AppEventSource{}, nil
	}
	return []sdk.AppEventSource{{InstallID: 90, App: "signup", Events: []sdk.EventDecl{{Name: "customer.signed_up"}}}}, nil
}

func countRows(t *testing.T, a *App, table string) (n int) {
	t.Helper()
	if e := a.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return
}
func summary(r sdk.ProjectDataResult) string {
	var out []string
	for _, c := range r.Changes {
		out = append(out, c.Action+" "+c.Kind+" "+c.Name)
	}
	return strings.Join(out, "\n")
}

func TestProjectDataMovesProceduresToAnotherProject(t *testing.T) {
	a, _, p, _ := triggerSetup(t)
	x := p.Assignments[0]
	x.Schedule = &Schedule{Kind: "interval", Every: "24h"}
	x.Parameters = map[string]any{"customer_id": "default"}
	if _, e := a.saveAssignment(p.ProjectID, p.ID, x.ID, x.Revision, x.AssignmentConfig); e != nil {
		t.Fatal(e)
	}
	out, e := a.ExportProjectData(a.ctx, sdk.ProjectDataExport{ProjectID: "project-a", Agents: map[int64]string{7: "lead", 8: "writer", 10: "reviewer"}})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(out)
	for _, private := range []string{p.ID, x.ID, "project-a", "agent_id\":7", "\"source_install_id\"", "\"owner_agent_id\":7"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("package contains %s: %s", private, raw)
		}
	}

	f := projectB{&triggerPlatform{subscriptions: map[string]sdk.AppEventSubscription{}}}
	b := &App{}
	if e := b.OnMount(tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-b"), tk.WithPlatform(f))); e != nil {
		t.Fatal(e)
	}
	in := sdk.ProjectDataImport{ProjectID: "project-b", Agents: map[string]int64{"lead": 0, "writer": 0, "reviewer": 0}, Preview: true, Data: raw}
	name := p.Name
	const created = "create procedure NAME\ncreate assignment NAME / Default assignment\ncreate trigger NAME / Default assignment / Pro onboarding"
	r, e := b.ImportProjectData(b.ctx, in)
	if e != nil || summary(r) != strings.ReplaceAll(created, "NAME", name) || countRows(t, b, "processes") != 0 {
		t.Fatal(e, summary(r))
	}
	in.Preview = false
	if _, e = b.ImportProjectData(b.ctx, in); e == nil {
		t.Fatal("imported for agents that do not exist")
	}
	in.Agents = map[string]int64{"lead": 107, "writer": 108, "reviewer": 110}
	if r, e = b.ImportProjectData(b.ctx, in); e != nil || len(r.Warnings) != 0 {
		t.Fatal(e, r)
	}
	list, e := b.list("project-b")
	if e != nil || len(list) != 1 {
		t.Fatal(e, list)
	}
	got := list[0]
	y := got.Assignments[0]
	triggers, _ := b.triggers("project-b", got.ID, y.ID)
	if got.Status != "draft" || y.Status != "paused" || len(triggers) != 1 || triggers[0].Status != "paused" || triggers[0].Config.SourceInstallID != 90 {
		t.Fatalf("nothing may run after an import: %+v %+v", got, triggers)
	}
	if y.OwnerAgentID != 107 || y.Roles["writer"].AgentID != 108 || y.Schedule == nil || y.Schedule.Every != "24h" || y.Parameters["customer_id"] != "default" || len(got.Steps) != len(p.Steps) {
		t.Fatalf("%+v", y)
	}
	if _, e = b.changeStatus("project-b", got.ID, "active"); e != nil {
		t.Fatal(e)
	}
	if live, e := b.assignmentStatus("project-b", got.ID, y.ID, "active"); e != nil || live.Status != "active" {
		t.Fatal("the imported procedure cannot run", e)
	}

	// Repeating it changes nothing. A later edit becomes a new version.
	if r, e = b.ImportProjectData(b.ctx, in); e != nil || strings.Contains(summary(r), "create") || strings.Contains(summary(r), "update") || countRows(t, b, "process_versions") != 1 {
		t.Fatal(e, summary(r))
	}
	var data portableProcedures
	_ = json.Unmarshal(raw, &data)
	data.Procedures[0].Definition.Description = "Changed"
	in.Data, _ = json.Marshal(data)
	if r, e = b.ImportProjectData(b.ctx, in); e != nil || !strings.HasPrefix(summary(r), "update procedure") || countRows(t, b, "processes") != 1 || countRows(t, b, "process_versions") != 2 {
		t.Fatal(e, summary(r))
	}
}

func TestProjectDataReportsWhatCannotMove(t *testing.T) {
	a, _, p, _ := triggerSetup(t)
	out, e := a.ExportProjectData(a.ctx, sdk.ProjectDataExport{ProjectID: "project-a", Agents: map[int64]string{7: "lead"}})
	if e != nil {
		t.Fatal(e)
	}
	v := out.(portableProcedures)
	if len(v.Procedures) != 1 || len(v.Procedures[0].Assignments) != 0 || len(v.Skipped) != 1 || !strings.Contains(v.Skipped[0], p.Name) {
		t.Fatalf("%+v", v)
	}
	// Two procedures may share a name here, but not in a package.
	d := def()
	create(t, a, d)
	create(t, a, d)
	out, e = a.ExportProjectData(a.ctx, sdk.ProjectDataExport{ProjectID: "project-a", Agents: map[int64]string{7: "lead", 8: "writer", 10: "reviewer"}})
	if e != nil {
		t.Fatal(e)
	}
	names := map[string]bool{}
	for _, x := range out.(portableProcedures).Procedures {
		names[x.Definition.Name] = true
	}
	if !names[d.Name] || !names[d.Name+" (2)"] {
		t.Fatal(names)
	}
	if out, e = a.ExportProjectData(a.ctx, sdk.ProjectDataExport{ProjectID: "empty"}); e != nil || out != nil {
		t.Fatal("an empty project has nothing to export", out, e)
	}
	// A missing event source leaves the trigger out and says so.
	full, _ := a.ExportProjectData(a.ctx, sdk.ProjectDataExport{ProjectID: "project-a", Agents: map[int64]string{7: "lead", 8: "writer", 10: "reviewer"}})
	raw, _ := json.Marshal(full)
	f := projectB{&triggerPlatform{offline: true, subscriptions: map[string]sdk.AppEventSubscription{}}}
	b := &App{}
	if e := b.OnMount(tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-b"), tk.WithPlatform(f))); e != nil {
		t.Fatal(e)
	}
	r, e := b.ImportProjectData(b.ctx, sdk.ProjectDataImport{ProjectID: "project-b", Agents: map[string]int64{"lead": 107, "writer": 108, "reviewer": 110}, Data: raw})
	if e != nil || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "signup is not available here") || countRows(t, b, "process_triggers") != 0 {
		t.Fatal(e, r.Warnings)
	}
}
