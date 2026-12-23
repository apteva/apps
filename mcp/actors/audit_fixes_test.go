package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func auditDefinition(steps ...any) map[string]any {
	return map[string]any{"schema_version": 1, "allowed_hosts": []string{"example.com"}, "steps": append([]any{map[string]any{"action": "goto", "url": "https://example.com/"}}, steps...)}
}

func auditHTMLPlatform(html func() string) *fakePlatform {
	p := newFakePlatform()
	p.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		if tool == "computer.browser_extract" {
			return map[string]any{"html": html(), "rendered": true, "current_url": "https://example.com/"}
		}
		return nil
	}
	return p
}

var auditExtract = map[string]any{"action": "extract", "items": "h2", "fields": map[string]any{"title": map[string]any{"type": "text"}}}

func TestParseActorNumberGroupingAndDecimals(t *testing.T) {
	for raw, want := range map[string]float64{
		"1,234": 1234, "$1,234": 1234, "1,234,567": 1234567, "1.234.567": 1234567, "1,234.50": 1234.5, "1.234,50": 1234.5,
		"12,5": 12.5, "0,125": 0.125, "1.234": 1.234, "12345,678": 12345.678, "3 450": 3450, "3\u00a0450": 3450, "3\u202f450,75 €": 3450.75,
		"-1,234.5": -1234.5, "$19.99 - $29.99": 19.99, "10. Item": 10, "10 20": 10, "1, 2, 3": 1, "42%": 42, "1 234 567": 1234567,
	} {
		if got, err := parseActorNumber(raw); err != nil || got != want {
			t.Errorf("%q = %v, %v; want %v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"none", "1,23,456", "1.23.456", "1,234.567.890"} {
		if got, err := parseActorNumber(raw); err == nil {
			t.Errorf("%q = %v, want an error", raw, got)
		}
	}
}

func TestInputTextIsNeverExpandedAsTemplate(t *testing.T) {
	for _, text := range []string{"{{text}}", "a {{text}} b", "use {{name}} here", "{{ unknown }}", "}} {{"} {
		vars := map[string]any{"text": text, "name": "private"}
		if got, err := renderActorValue("Hello {{text}} / {{name}}!", vars); err != nil || got != "Hello "+text+" / private!" {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
	if _, err := renderActorValue("Hello {{missing}}", nil); err == nil {
		t.Error("an undefined placeholder of the definition must fail")
	}
	ctx, app := newTestCtx(t, newFakePlatform())
	rec := saveFixtureActor(t, ctx, app, auditDefinition(map[string]any{"action": "fill", "locator": map[string]any{"selector": "#c"}, "text": "Hi {{text}}"}))
	if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID, "input": map[string]any{"text": "{{text}}"}}); err != nil {
		t.Fatal(err)
	}
}

func TestPaginationEndsWhenNextControlIsGone(t *testing.T) {
	for message, status := range map[string]string{
		`click selector "a.next" matched no element`:                           "completed",
		`click selector "a.next" matched an element without a visible box`:     "completed",
		`invalid click selector "a.next": bad`:                                 "failed",
		`action_timeout: click: context deadline exceeded for selector a.next`: "failed",
	} {
		page := 1
		p := auditHTMLPlatform(func() string { return fmt.Sprintf("<h2>row %d</h2>", page) })
		p.actionErrors = map[string][]error{"click": {errors.New(message)}}
		ctx, app := newTestCtx(t, p)
		rec := saveFixtureActor(t, ctx, app, auditDefinition(auditExtract, map[string]any{"action": "paginate", "locator": map[string]any{"selector": "a.next"}, "max_pages": 5}))
		if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID}); err != nil {
			t.Fatal(err)
		}
		run := executeNext(t, ctx, app)
		if run["status"] != status {
			t.Errorf("%s: status %v (%v), want %s", message, run["status"], run["error"], status)
		}
		if status == "completed" && mapFromAny(run["output"])["dataset_artifact_id"] == nil {
			t.Errorf("%s: no dataset file", message)
		}
	}
}

func TestCancelledCrawlResumes(t *testing.T) {
	p := auditHTMLPlatform(func() string { return "<h2>Profile</h2>" })
	ctx, app := newTestCtx(t, p)
	out, err := app.toolCrawlSave(ctx, map[string]any{"name": "crawl", "definition": map[string]any{"schema_version": 2, "allowed_hosts": []string{"example.com"}, "crawl": map[string]any{
		"seeds":    []string{"https://example.com/profile"},
		"routes":   map[string]any{"p": map[string]any{"match": "/profile", "extract": []any{map[string]any{"dataset": "d", "items": "body", "fields": map[string]any{"title": map[string]any{"selector": "h2", "type": "text"}}}}}},
		"datasets": map[string]any{"d": map[string]any{"key": "title", "schema": map[string]any{"title": "string"}}}, "frontier": map[string]any{"max_pages": 3}}}})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := app.toolCrawlRun(ctx, map[string]any{"actor_id": out.(map[string]any)["actor"].(*actorRecord).ID})
	if err != nil {
		t.Fatal(err)
	}
	id := queued.(map[string]any)["run_id"].(int64)
	if _, err := app.toolActorRunCancel(ctx, map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolCrawlResume(ctx, map[string]any{"run_id": id}); err != nil {
		t.Fatal(err)
	}
	if run := executeNext(t, ctx, app); run["status"] != "completed" || run["cancel_requested_at"] != nil {
		t.Fatalf("resumed crawl: %v %v", run["status"], run["error"])
	}
}

func TestSaveKeepsOmittedFieldsAndProtectsNames(t *testing.T) {
	ctx, app := newTestCtx(t, newFakePlatform())
	save := func(args map[string]any) (*actorRecord, error) {
		args["definition"] = auditDefinition()
		out, err := app.toolActorSave(ctx, args)
		if err != nil {
			return nil, err
		}
		return out.(map[string]any)["actor"].(*actorRecord), nil
	}
	first, err := save(map[string]any{"name": "a", "description": "kept", "enabled": false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := save(map[string]any{"name": "a"}); err == nil || !strings.Contains(err.Error(), "already exists (id 1, revision 1)") {
		t.Fatalf("saving over a name: %v", err)
	}
	second, err := save(map[string]any{"name": "a", "expected_revision": 1})
	if err != nil || second.ID != first.ID || second.Revision != 2 || second.Enabled || second.Description != "kept" {
		t.Fatalf("update by name: %+v %v", second, err)
	}
	third, err := save(map[string]any{"id": first.ID, "name": "a", "enabled": true, "description": ""})
	if err != nil || !third.Enabled || third.Description != "" {
		t.Fatalf("explicit values: %+v %v", third, err)
	}
	other, err := save(map[string]any{"name": "b"})
	if err != nil || !other.Enabled {
		t.Fatalf("new actor: %+v %v", other, err)
	}
	if _, err := save(map[string]any{"id": other.ID, "name": "a"}); err == nil || !strings.Contains(err.Error(), "already named") {
		t.Fatalf("rename onto another actor: %v", err)
	}
}

func TestDeleteStopsQueuedRunsAndIgnoresFinishedJobs(t *testing.T) {
	p := newFakePlatform()
	jobStatus := "pending"
	var actorID int64
	p.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		if tool == "jobs.jobs_list" {
			return map[string]any{"jobs": []any{map[string]any{"id": 5, "status": jobStatus, "target": map[string]any{"app": "actors", "tool": "actors_run", "input": map[string]any{"actor_id": actorID}}}}}
		}
		return nil
	}
	ctx, app := newTestCtx(t, p)
	actorID = saveFixtureActor(t, ctx, app, auditDefinition()).ID
	queued, err := app.toolActorRun(ctx, map[string]any{"actor_id": actorID})
	if err != nil {
		t.Fatal(err)
	}
	runID := queued.(map[string]any)["run_id"].(int64)
	remove := func() error { _, err := app.toolActorDelete(ctx, map[string]any{"id": actorID}); return err }
	for _, active := range []string{"pending", "running", "paused"} {
		jobStatus = active
		if err := remove(); err == nil || !strings.Contains(err.Error(), "active Jobs schedules") {
			t.Fatalf("%s schedule: %v", active, err)
		}
	}
	jobStatus = "done"
	ctx.AppDB().Exec(`UPDATE actors_runs SET status='running' WHERE id=?`, runID)
	if err := remove(); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("running run: %v", err)
	}
	ctx.AppDB().Exec(`UPDATE actors_runs SET status='queued' WHERE id=?`, runID)
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if next, err := claimActorRun(ctx); err != nil || next != nil {
		t.Fatalf("a run of the deleted actor started: %v %v", next, err)
	}
	if run, _ := getActorRun(ctx, runID); run["status"] != "cancelled" {
		t.Fatalf("queued run: %v", run["status"])
	}
}

func TestItemLimitIsReported(t *testing.T) {
	for rows, truncated := range map[int]bool{10: true, 3: false, 2: false} {
		ctx, app := newTestCtx(t, auditHTMLPlatform(func() string { return strings.Repeat("<h2>x</h2>", rows) }))
		def := auditDefinition(auditExtract)
		def["limits"] = map[string]any{"max_items": 3}
		rec := saveFixtureActor(t, ctx, app, def)
		if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID}); err != nil {
			t.Fatal(err)
		}
		run := executeNext(t, ctx, app)
		output := mapFromAny(run["output"])
		if run["status"] != "completed" || (output["dataset_truncated"] == true) != truncated || (output["item_limit_reached"] == true) != (rows >= 3) || strings.Contains(stringFromAny(run["summary"]), "more rows") != truncated {
			t.Errorf("%d rows: %v %v %v", rows, run["summary"], output["dataset_truncated"], output["item_limit_reached"])
		}
	}
}

func TestPositionClickKeepsItsGuards(t *testing.T) {
	p := newFakePlatform()
	p.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		switch {
		case tool == "computer.computer_use" && in["action"] == "screenshot":
			return map[string]any{"som": []any{}}
		case tool == "computer.browser_extract":
			return map[string]any{"html": "<button>Send</button>", "rendered": true, "current_url": "https://example.com/", "regions": []any{map[string]any{"text": "Send", "role": "button", "visible": true, "rect": map[string]any{"x": 10, "y": 10, "width": 20, "height": 20}}}}
		}
		return nil
	}
	ctx, app := newTestCtx(t, p)
	exec := &actorExecution{app: app, ctx: ctx, run: &actorQueuedRun{TriggerJSON: "{}"}, workerCtx: t.Context(), session: &browserSession{SessionID: "s"}, definition: actorDefinition{AllowedHosts: []string{"example.com"}}, lastValues: map[string]any{}}
	if err := exec.click(actorStep{Action: "click", Locator: actorLocator{Text: "Send", Role: "button"}, ExpectedText: "Send", ExpectedEffect: "send_message", ConfirmConsequence: "send_message"}); err != nil {
		t.Fatal(err)
	}
	for _, call := range p.callsSnapshot() {
		if call.args["action"] == "click" {
			if call.args["coordinate"] != "20,20" || call.args["expected_text"] != "Send" || call.args["expected_effect"] != "send_message" || call.args["confirm_consequence"] != "send_message" {
				t.Fatalf("click arguments: %v", call.args)
			}
			return
		}
	}
	t.Fatal("no click was sent")
}

func auditOldRun(t *testing.T, ctx *sdk.AppCtx, app *App, actorID int64, status string) int64 {
	t.Helper()
	out, err := app.toolActorRun(ctx, map[string]any{"actor_id": actorID})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["run_id"].(int64)
	old := time.Now().UTC().Add(-40 * 24 * time.Hour)
	var completed any = old
	if status == "queued" {
		completed = nil
	}
	if _, err := ctx.AppDB().Exec(`UPDATE actors_runs SET status=?,created_at=?,completed_at=? WHERE id=?`, status, old, completed, id); err != nil {
		t.Fatal(err)
	}
	if _, err := insertArtifact(ctx, id, "screenshot", "", "shot", 700+id, "", "image/png", 1, nil); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHistoryCleanupIsOptionalAndRemovesFiles(t *testing.T) {
	for _, days := range []string{"", "0", "30"} {
		p := newFakePlatform()
		ctx, app := newTestCtx(t, p, tk.WithConfig(map[string]string{"history_retention_days": days}))
		rec := saveFixtureActor(t, ctx, app, auditDefinition())
		finished, waiting := auditOldRun(t, ctx, app, rec.ID, "completed"), auditOldRun(t, ctx, app, rec.ID, "queued")
		if _, err := ctx.AppDB().Exec(`INSERT INTO actors_effect_guards(project_id,actor_id,operation,once_key,run_id,expected_effect,state) VALUES(?,?,?,?,?,?,'completed')`, projectID(ctx), rec.ID, "run", "k", finished, "x"); err != nil {
			t.Fatal(err)
		}
		recent, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err := app.cleanupHistory(t.Context(), ctx); err != nil {
			t.Fatal(err)
		}
		exists := func(id int64) bool { run, _ := getActorRun(ctx, id); return run != nil }
		var guards int
		ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM actors_effect_guards`).Scan(&guards)
		if exists(finished) != (days != "30") || !exists(waiting) || !exists(recent.(map[string]any)["run_id"].(int64)) || guards != 1 {
			t.Fatalf("retention %q: finished=%v waiting=%v guards=%d", days, exists(finished), exists(waiting), guards)
		}
		deleted := p.lastCall("storage", "files_delete")
		if (days == "30") != (deleted != nil && int64ArgLocal(deleted, "id") == 700+finished) {
			t.Fatalf("retention %q: file deletion %v", days, deleted)
		}
	}
}

type failingDeletePlatform struct{ *fakePlatform }

func (p failingDeletePlatform) CallAppResult(app, tool string, in map[string]any, out any) error {
	if tool == "files_delete" {
		return errors.New("storage unavailable")
	}
	return p.fakePlatform.CallAppResult(app, tool, in, out)
}

func TestHistoryCleanupKeepsRunWhenStorageFails(t *testing.T) {
	p := failingDeletePlatform{newFakePlatform()}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(struct{ sdk.PlatformClient }{p}), tk.WithConfig(map[string]string{"history_retention_days": "30"}))
	app := &App{}
	id := auditOldRun(t, ctx, app, saveFixtureActor(t, ctx, app, auditDefinition()).ID, "completed")
	if err := app.cleanupHistory(t.Context(), ctx); err == nil {
		t.Fatal("expected the Storage error")
	}
	if run, _ := getActorRun(ctx, id); run == nil || len(run["artifacts"].([]map[string]any)) != 1 {
		t.Fatalf("run or file record lost: %v", run)
	}
}

func TestRunListSummaryAndFilters(t *testing.T) {
	ctx, app := newTestCtx(t, newFakePlatform())
	if err := app.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	rec := saveFixtureActor(t, ctx, app, auditDefinition())
	for i := range 6 {
		out, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID})
		if err != nil {
			t.Fatal(err)
		}
		status := "completed"
		if i == 5 {
			status = "failed"
		}
		if _, err := ctx.AppDB().Exec(`UPDATE actors_runs SET status=?,created_at='2026-01-01 00:00:00',output_json=?,error=? WHERE id=?`, status, `{"item_count":2,"items":["`+strings.Repeat("x", 30000)+`"]}`, map[bool]string{true: "100% broken"}[i == 5], out.(map[string]any)["run_id"]); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) (map[string]any, int) {
		w := httptest.NewRecorder()
		app.handleRuns(w, httptest.NewRequest("GET", "/runs?"+query, nil))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
		return out, w.Body.Len()
	}
	count := func(query string) int { out, _ := get(query); return len(out["runs"].([]any)) }
	full, _ := get("limit=1")
	if mapFromAny(mapFromAny(full["runs"].([]any)[0])["details"])["items"] == nil {
		t.Fatal("the default list lost its details")
	}
	summary, size := get("view=summary")
	row := mapFromAny(summary["runs"].([]any)[0])
	if size > 6000 || row["actor_name"] != "fixture" || intFromAny(mapFromAny(row["details"])["item_count"]) != 2 {
		t.Fatalf("summary: %d bytes %v", size, row)
	}
	if intFromAny(row["id"]) != 6 {
		t.Fatalf("equal timestamps must list the newest ID first: %v", row["id"])
	}
	for query, want := range map[string]int{"status=failed": 1, "q=fixt": 6, "q=100%25": 1, "q=1_0": 0, "q=%236": 1, "id=2": 1, "actor_id=1": 6, "actor_id=9": 0, "status=failed&q=nothing": 0} {
		if got := count("view=summary&" + query); got != want {
			t.Errorf("%s: %d rows, want %d", query, got, want)
		}
	}
	if out, _ := get("view=summary&status=failed"); intFromAny(out["total"]) != 1 {
		t.Errorf("total ignores the filter: %v", out["total"])
	}
}
