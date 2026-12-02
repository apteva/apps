package main

import (
	"context"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// A platform caller (a project API key, no agent) reaches every call's
// recordings, including calls an AI agent handled. An agent still reaches only
// the recordings of its own calls.
func TestRecordingToolsPlatformCallerSeesAICallRecordings(t *testing.T) {
	app, ctx := withTelephonyTestContext(t, &answerPlatform{})
	for _, c := range []struct {
		id    string
		agent int64
	}{{"ai-call", 12}, {"adviser-call", 0}} {
		call := testCall(c.id, "completed")
		call.ProjectID = "project-a"
		call.AgentID = c.agent
		if err := app.db().insertCall(call); err != nil {
			t.Fatal(err)
		}
		if _, err := app.db().db.Exec(`INSERT INTO recordings(id,call_id,project_id,provider,carrier_connection_id,provider_recording_id,provider_status,storage_status,created_at) VALUES(?,?,'project-a','telephony',0,?,'completed','stored','2026-12-01T08:10:04Z')`, "rec-"+c.id, c.id, "local-"+c.id); err != nil {
			t.Fatal(err)
		}
	}
	list := func(caller context.Context, args map[string]any) []string {
		t.Helper()
		result, err := app.toolRecordingsList(caller, ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range result.(map[string]any)["recordings"].([]map[string]any) {
			ids = append(ids, r["id"].(string))
		}
		return ids
	}
	get := func(caller context.Context, id string) bool {
		t.Helper()
		out, err := app.toolRecordingGet(caller, ctx, map[string]any{"recording_id": id})
		if err != nil {
			t.Fatal(err)
		}
		result, _ := out.(map[string]any)
		return result["isError"] != true
	}

	platform := context.Background()
	if ids := list(platform, map[string]any{"call_id": "ai-call"}); len(ids) != 1 || ids[0] != "rec-ai-call" {
		t.Fatalf("platform caller listed %v for the AI call", ids)
	}
	if ids := list(platform, map[string]any{}); len(ids) != 2 {
		t.Fatalf("platform caller listed %v, want both calls' recordings", ids)
	}
	if !get(platform, "rec-ai-call") || !get(platform, "rec-adviser-call") {
		t.Fatal("platform caller could not read a project recording")
	}

	aiAgent := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 12})
	if ids := list(aiAgent, map[string]any{}); len(ids) != 1 || ids[0] != "rec-ai-call" {
		t.Fatalf("AI agent listed %v, want only its own call's recording", ids)
	}
	if get(aiAgent, "rec-adviser-call") {
		t.Fatal("AI agent read a recording of a call it did not handle")
	}
	other := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 7})
	if ids := list(other, map[string]any{}); len(ids) != 0 {
		t.Fatalf("another agent listed %v", ids)
	}
	if get(other, "rec-ai-call") {
		t.Fatal("another agent read the AI call's recording")
	}
}
