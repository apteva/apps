package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

func TestDisplaySettingsReportInstallDefaults(t *testing.T) {
	get := func(app *App) (int, DisplaySettings) {
		req := httptest.NewRequest("GET", "/display-settings", nil)
		authorizeTestRequest(req)
		rr := httptest.NewRecorder()
		app.handleDisplaySettings(rr, req)
		var body DisplaySettings
		_ = json.Unmarshal(rr.Body.Bytes(), &body)
		return rr.Code, body
	}
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	code, got := get(app)
	want := DisplaySettings{MessageStatus: true, PastedText: true, AgentViews: "operator", Activity: ActivitySettings{Display: "detailed", CompactActivity: CompactActivity{Icon: "tool", Label: "none", AfterReply: "hidden", Expandable: true}}}
	if code != 200 || got != want {
		t.Fatalf("defaults %d %+v", code, got)
	}

	tuned := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(&recordingPlatform{}), tk.WithConfig(map[string]string{
		"message_status": "false", "activity_display": "Auto", "compact_icon": "agent", "compact_label": "title",
		"compact_after_reply": "steps", "compact_expandable": "false", "pasted_text": "false",
	}))
	other := &App{}
	if err := other.OnMount(tuned); err != nil {
		t.Fatal(err)
	}
	defer other.OnUnmount(tuned)
	code, got = get(other)
	want = DisplaySettings{MessageStatus: false, PastedText: false, AgentViews: "operator", Activity: ActivitySettings{Display: "auto", CompactActivity: CompactActivity{Icon: "agent", Label: "title", AfterReply: "steps", Expandable: false}}}
	if code != 200 || got != want {
		t.Fatalf("tuned %d %+v", code, got)
	}

	// Unknown values fall back to the defaults rather than reaching clients.
	odd := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(&recordingPlatform{}), tk.WithConfig(map[string]string{
		"activity_display": "minimal", "compact_icon": "emoji",
	}))
	third := &App{}
	if err := third.OnMount(odd); err != nil {
		t.Fatal(err)
	}
	defer third.OnUnmount(odd)
	if _, got = get(third); got.Activity.Display != "detailed" || got.Activity.Icon != "tool" {
		t.Fatalf("fallbacks %+v", got)
	}
}

func TestConversationActivityDisplayIsSetAndCleared(t *testing.T) {
	app, ctx, _ := newTestEnv(t)
	mountedCtx = ctx
	conv := mkConversation(t, app, 41)
	patch := func(value string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]string{"activity_display": value})
		req := httptest.NewRequest("PATCH", "/chats?id="+conv.ID, bytes.NewReader(body))
		authorizeTestRequest(req)
		rr := httptest.NewRecorder()
		app.handleChats(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}
	if code, out := patch("compact"); code != 200 || out["activity_display"] != "compact" {
		t.Fatalf("set compact %d %+v", code, out)
	}
	if got, err := app.store.GetConversation(conv.ID); err != nil || got.ActivityDisplay != "compact" {
		t.Fatalf("stored %+v %v", got, err)
	}
	if code, _ := patch("minimal"); code != 400 {
		t.Fatalf("unknown value = %d", code)
	}
	if code, out := patch(""); code != 200 || out["activity_display"] != nil {
		t.Fatalf("cleared %d %+v", code, out)
	}
	if got, _ := app.store.GetConversation(conv.ID); got.ActivityDisplay != "" {
		t.Fatalf("not cleared: %q", got.ActivityDisplay)
	}
}
