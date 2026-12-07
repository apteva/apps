package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func contextListFixture() map[string]any {
	def := testActorDefinition()
	def["defaults"].(map[string]any)["context_id"] = "ctx-main"
	def["presets"] = map[string]any{
		"store_a": map[string]any{"context_id": "ctx-a", "expected_store_id": "1001", "expected_store_name": "Store A", "secret_note": "not copied"},
		"store_b": map[string]any{"context_id": "ctx-b", "expected_store_id": "2002"},
		"de":      map[string]any{"country": "DE"},
	}
	def["browser"].(map[string]any)["context_id"] = "{{context_id}}"
	return def
}

func contextListResult(t *testing.T, out any) (map[string]any, map[string]map[string]any) {
	t.Helper()
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, c := range res["contexts"].([]any) {
		m := c.(map[string]any)
		byID[m["context_id"].(string)] = m
	}
	return res, byID
}

func TestContextListJoinsPresetsRunsAndComputer(t *testing.T) {
	plat := newFakePlatform()
	plat.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		if tool == "computer.computer_context_list" {
			if in["backend"] != "all" {
				t.Fatalf("context list backend = %v", in["backend"])
			}
			return map[string]any{"contexts": []any{
				map[string]any{"id": "ctx-a", "name": "Store A login", "backend": "browserbase", "last_used_at": "2026-12-01T10:00:00Z"},
				map[string]any{"id": "ctx-spare", "name": "Spare login", "backend": "local"},
			}}
		}
		return nil
	}
	ctx, app := newTestCtx(t, plat)
	rec := saveFixtureActor(t, ctx, app, contextListFixture())

	if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID, "preset": "store_a"}); err != nil {
		t.Fatal(err)
	}
	if run := executeNext(t, ctx, app); run["status"] != "completed" {
		t.Fatalf("store_a run = %v (%v)", run["status"], run["error"])
	}
	if _, err := app.toolActorRun(ctx, map[string]any{"actor_id": rec.ID, "preset": "store_a", "input": map[string]any{"start_url": "https://outside.invalid"}}); err != nil {
		t.Fatal(err)
	}
	if run := executeNext(t, ctx, app); run["status"] != "failed" {
		t.Fatalf("outside run = %v", run["status"])
	}

	out, err := app.toolContextList(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	res, byID := contextListResult(t, out)
	if res["computer_error"] != nil {
		t.Fatalf("computer_error = %v", res["computer_error"])
	}
	for _, id := range []string{"ctx-main", "ctx-a", "ctx-b", "ctx-spare"} {
		if byID[id] == nil {
			t.Fatalf("missing %s in %v", id, res["contexts"])
		}
	}
	if first := res["contexts"].([]any)[0].(map[string]any)["context_id"]; first != "ctx-a" {
		t.Fatalf("most recently run context should come first, got %v", first)
	}

	a := byID["ctx-a"]
	if a["name"] != "Store A login" || a["backend"] != "browserbase" || a["in_computer"] != true {
		t.Fatalf("ctx-a catalog fields = %v", a)
	}
	uses := a["used_by"].([]any)
	if len(uses) != 1 || !strings.Contains(string(mustJSON(uses[0])), `"presets":["store_a"]`) {
		t.Fatalf("ctx-a used_by = %v", uses)
	}
	last := a["last_run"].(map[string]any)
	if last["status"] != "failed" || last["preset"] != "store_a" {
		t.Fatalf("ctx-a last_run = %v", last)
	}
	done := a["last_completed_run"].(map[string]any)
	expected := done["expected"].(map[string]any)
	if expected["expected_store_id"] != "1001" || expected["expected_store_name"] != "Store A" || expected["secret_note"] != nil || len(expected) != 2 {
		t.Fatalf("ctx-a expected = %v", expected)
	}

	main := byID["ctx-main"]
	if main["in_computer"] != false || main["last_run"] != nil {
		t.Fatalf("ctx-main = %v", main)
	}
	if !strings.Contains(string(mustJSON(main["used_by"])), `"default":true`) || !strings.Contains(string(mustJSON(main["used_by"])), `"de"`) {
		t.Fatalf("ctx-main should be the default and the de preset's context: %v", main["used_by"])
	}
	if spare := byID["ctx-spare"]; spare["name"] != "Spare login" || len(spare["used_by"].([]any)) != 0 {
		t.Fatalf("ctx-spare = %v", spare)
	}

	// With actor_id, saved contexts no actor uses are left out.
	out, err = app.toolContextList(ctx, map[string]any{"actor_id": rec.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, byID = contextListResult(t, out)
	if byID["ctx-spare"] != nil || byID["ctx-a"]["name"] != "Store A login" {
		t.Fatalf("actor-scoped list = %v", byID)
	}
}

func TestContextListSurvivesComputerError(t *testing.T) {
	plat := newFakePlatform()
	plat.readViewsResponse = func(tool string, in map[string]any) map[string]any {
		if tool == "computer.computer_context_list" {
			return map[string]any{"contexts": "not a list"}
		}
		return nil
	}
	ctx, app := newTestCtx(t, plat)
	rec := saveFixtureActor(t, ctx, app, contextListFixture())
	out, err := app.toolContextList(ctx, map[string]any{"actor_id": rec.ID})
	if err != nil {
		t.Fatal(err)
	}
	res, byID := contextListResult(t, out)
	if res["computer_error"] == nil || byID["ctx-b"] == nil || byID["ctx-b"]["in_computer"] != false {
		t.Fatalf("result = %v", res)
	}
	if _, err := app.toolContextList(ctx, map[string]any{"actor_id": rec.ID + 99}); err == nil {
		t.Fatal("unknown actor should fail")
	}
}

func TestContextListToolRegistered(t *testing.T) {
	app := &App{}
	for _, tool := range app.actorTools() {
		if tool.Name == "actors_context_list" {
			if !strings.Contains(tool.Description, "no credentials") {
				t.Fatalf("description = %q", tool.Description)
			}
			return
		}
	}
	t.Fatal("actors_context_list not registered")
}
