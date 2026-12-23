package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// phoneScopedRequest is phoneTestRequest for a login that holds only actions.
func phoneScopedRequest(app *App, identity phoneIdentity, actions []string, method, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("X-Apteva-Project-ID", "project-a")
	r.Header.Set("X-Apteva-Issuer-App", identity.IssuerApp)
	r.Header.Set("X-Apteva-Issuer-Install-ID", identity.IssuerInstallID)
	r.Header.Set("X-Apteva-Subject-Type", identity.SubjectType)
	r.Header.Set("X-Apteva-Subject-ID", identity.SubjectID)
	r.Header.Set("X-Apteva-Organization-ID", identity.OrganizationID)
	scopes, _ := json.Marshal([]map[string]any{{"type": "app_user", "app": "telephony", "actions": actions}})
	r.Header.Set("X-Apteva-Scopes", string(scopes))
	return serveTestRoute(app, r)
}

func serveTestRoute(app *App, r *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	for _, route := range app.HTTPRoutes() {
		mux.HandleFunc(route.Pattern, route.Handler)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func dialBody(to, key string) map[string]any {
	return map[string]any{"to": to, "from": "+13502231050", "idempotency_key": key}
}

func countOutboundRows(t *testing.T, app *App) (n int) {
	t.Helper()
	if err := app.db().db.QueryRow(`SELECT COUNT(*) FROM calls WHERE direction='outbound'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDialRulesApplyToPeopleAndAgents(t *testing.T) {
	app, _ := adviserDialFixture(t)
	t.Setenv("TELEPHONY_MAX_CALLS_PER_MINUTE", "0")
	bob := phoneTestIdentity("bob")
	dial := func(to string) *httptest.ResponseRecorder {
		return phoneTestRequest(app, &bob, "POST", "/softphone/place", dialBody(to, "to-"+to))
	}
	agentDial := func(to string) string {
		out, err := callAccessTool(t, app, globalCtx.WithProject("project-a"), &sdk.Caller{AgentID: 7}, "telephony_place_call", map[string]any{"to": to, "directive": "x"})
		if err != nil {
			t.Fatal(err)
		}
		return toolError(out)
	}
	// Premium numbers are refused without any setting, before a call exists.
	for _, to := range []string{"+881612345678", "+19005550100", "+979123456789", "+33899123456", "+3531550123456"} {
		if w := dial(to); w.Code != 403 || !strings.Contains(w.Body.String(), "does not allow calls to these numbers") {
			t.Fatalf("%s: %d %s", to, w.Code, w.Body)
		}
		if got := agentDial(to); !strings.Contains(got, "does not allow calls to these numbers") {
			t.Fatalf("agent %s: %q", to, got)
		}
	}
	if n := countOutboundRows(t, app); n != 0 {
		t.Fatalf("refused dials left %d calls", n)
	}
	// No country is refused until a list is set. The last is a Dublin landline.
	for _, to := range []string{"+33612345678", "+819012345678", "+35315551234"} {
		if w := dial(to); w.Code != 200 {
			t.Fatalf("%s: %d %s", to, w.Code, w.Body)
		}
	}
	if _, err := app.saveForwardRules("project-a", forwardRules{BlockPremium: true, DialCountryCodes: []string{"+33"}}); err != nil {
		t.Fatal(err)
	}
	if w := dial("+819012345679"); w.Code != 403 || !strings.Contains(w.Body.String(), "Calls to +81 numbers are not allowed") {
		t.Fatalf("country outside the list: %d %s", w.Code, w.Body)
	}
	if got := agentDial("+819012345679"); !strings.Contains(got, "+81") {
		t.Fatalf("agent outside the list: %q", got)
	}
	if w := dial("+33612345679"); w.Code != 200 {
		t.Fatalf("country on the list: %d %s", w.Code, w.Body)
	}
	// A retry of a dial placed before the list still returns its call.
	if w := dial("+819012345678"); w.Code != 200 {
		t.Fatalf("retried dial: %d %s", w.Code, w.Body)
	}
	// Projects that turned the premium block off keep that.
	if _, err := app.saveForwardRules("project-a", forwardRules{BlockPremium: false}); err != nil {
		t.Fatal(err)
	}
	if w := dial("+33899123456"); w.Code != 200 {
		t.Fatalf("premium block off: %d %s", w.Code, w.Body)
	}
}

func TestForwardingSaveKeepsDialCountriesOfOlderClients(t *testing.T) {
	app, _ := adviserDialFixture(t)
	save := func(body map[string]any) []any {
		t.Helper()
		w := phoneTestRequest(app, nil, "POST", "/routing/forwarding/save", body)
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		if nested, ok := out["rules"].(map[string]any); ok {
			out = nested
		}
		codes, ok := out["dial_country_codes"].([]any)
		if !ok {
			t.Fatalf("no dial_country_codes in %s", w.Body)
		}
		return codes
	}
	if got := save(map[string]any{"allowed_country_codes": []string{}, "dial_country_codes": []string{"33", "+32"}}); len(got) != 2 {
		t.Fatalf("saved %v", got)
	}
	if got := save(map[string]any{"allowed_country_codes": []string{"33"}, "block_premium": true}); len(got) != 2 {
		t.Fatalf("an older client cleared the list: %v", got)
	}
	if got := save(map[string]any{"dial_country_codes": []string{}}); len(got) != 0 {
		t.Fatalf("cleared list: %v", got)
	}
}

func TestUserCannotAvoidRecordingOrBuyDetection(t *testing.T) {
	app, _ := adviserDialFixture(t)
	if out, err := callAccessTool(t, app, globalCtx.WithProject("project-a"), nil, "telephony_recording_settings_set", map[string]any{"default_mode": "always"}); err != nil || toolError(out) != "" {
		t.Fatal(out, err)
	}
	bob := phoneTestIdentity("bob")
	basic := []string{"call.read", "call.dial", "call.attach", "call.hangup"}
	place := func(key string, actions []string, extra map[string]any) *callRow {
		t.Helper()
		body := dialBody("+14155550100", key)
		for k, v := range extra {
			body[k] = v
		}
		w := phoneScopedRequest(app, bob, actions, "POST", "/softphone/place", body)
		var got struct {
			CallID string `json:"call_id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		row, err := app.db().findCall(got.CallID)
		if err != nil || row == nil {
			t.Fatalf("%s: %d %s %v", key, w.Code, w.Body, err)
		}
		return row
	}
	off := map[string]any{"recording": false}
	if row := place("no-permission", basic, off); row.RecordingMode != recordingModeAlways {
		t.Fatalf("recording avoided: %q", row.RecordingMode)
	}
	if row := place("permission", append([]string{"call.recording.control"}, basic...), off); row.RecordingMode != recordingModeOff {
		t.Fatalf("recording control ignored: %q", row.RecordingMode)
	}
	premium := map[string]any{"machine_detection": "premium"}
	if row := place("premium", basic, premium); row.MachineDetection != machineDetectionOff && row.MachineDetection != "" {
		t.Fatalf("paid detection the project did not enable: %q", row.MachineDetection)
	}
	if out, err := callAccessTool(t, app, globalCtx.WithProject("project-a"), nil, "telephony_outbound_settings_set", map[string]any{"machine_detection": "detect"}); err != nil || toolError(out) != "" {
		t.Fatal(out, err)
	}
	if row := place("premium-over-detect", basic, premium); row.MachineDetection != "detect" {
		t.Fatalf("detection %q, want the project's detect", row.MachineDetection)
	}
	if row := place("detection-off", basic, map[string]any{"machine_detection": "off"}); row.MachineDetection == "detect" {
		t.Fatal("a user could not turn detection off")
	}
}

func TestDialShareLeavesRoomForOthers(t *testing.T) {
	app, _ := adviserDialFixture(t)
	bob, boss := phoneTestIdentity("bob"), phoneTestIdentity("boss")
	dial := func(who phoneIdentity, n int) *httptest.ResponseRecorder {
		return phoneTestRequest(app, &who, "POST", "/softphone/place", dialBody(fmt.Sprintf("+1415555%04d", n), fmt.Sprint(who.SubjectID, n)))
	}
	for i := range 10 {
		if w := dial(bob, i); w.Code != 200 {
			t.Fatalf("dial %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := dial(bob, 10); w.Code != 429 || !strings.Contains(w.Body.String(), "you can place 10 calls a minute") {
		t.Fatalf("eleventh dial: %d %s", w.Code, w.Body)
	}
	if w := dial(boss, 0); w.Code != 200 {
		t.Fatalf("another user after bob's share: %d %s", w.Code, w.Body)
	}
	if n := countOutboundRows(t, app); n != 11 {
		t.Fatalf("%d calls", n)
	}
	// The project's own limit is a 429 too.
	t.Setenv("TELEPHONY_MAX_CALLS_PER_MINUTE", "11")
	if w := dial(boss, 1); w.Code != 429 || !strings.Contains(w.Body.String(), "this project can place 11 calls a minute") {
		t.Fatalf("project limit: %d %s", w.Code, w.Body)
	}
}

func TestConfiguredCallLimitStaysAvailableToOneAgent(t *testing.T) {
	for _, tc := range []struct {
		configured    string
		person, agent int
	}{{"", 10, 10}, {"60", 20, 60}, {"0", 0, 0}} {
		t.Setenv("TELEPHONY_MAX_CALLS_PER_MINUTE", tc.configured)
		if person, agent := maxCallsPerDialer(), maxCallsPerAgent(); person != tc.person || agent != tc.agent {
			t.Errorf("limit %q: %d a person, %d an agent", tc.configured, person, agent)
		}
	}
}

func TestUserDialRateWindow(t *testing.T) {
	var rate userDialRate
	alice, bob, now := phoneTestIdentity("alice"), phoneTestIdentity("bob"), time.Now()
	undo, ok := rate.take("p", alice, 2, now)
	if !ok {
		t.Fatal("first call refused")
	}
	undo() // a call that was not placed does not count
	for i := range 3 {
		if _, ok := rate.take("p", alice, 2, now.Add(time.Duration(i)*time.Second)); ok != (i < 2) {
			t.Fatalf("call %d: %v", i, ok)
		}
	}
	if _, ok := rate.take("p", bob, 2, now); !ok {
		t.Fatal("bob refused for alice's calls")
	}
	if _, ok := rate.take("p", alice, 2, now.Add(61*time.Second)); !ok {
		t.Fatal("refused after a minute")
	}
	rate.take("p", bob, 2, now.Add(10*time.Minute))
	if len(rate.recent) != 1 {
		t.Fatalf("%d users remembered", len(rate.recent))
	}
}

func TestAgentsCannotLoosenProjectSafety(t *testing.T) {
	app, _ := adviserDialFixture(t)
	ctx := globalCtx.WithProject("project-a")
	row := testCall("live", "in-progress")
	row.ProjectID, row.AgentID, row.ThreadID, row.PlacedAt = "project-a", 7, "tel-live", time.Now().UTC().Format(time.RFC3339)
	if err := app.db().insertCall(row); err != nil {
		t.Fatal(err)
	}
	set := func(caller *sdk.Caller, tool string, args map[string]any) string {
		t.Helper()
		out, err := callAccessTool(t, app, ctx, caller, tool, args)
		if err != nil {
			return err.Error()
		}
		return toolError(out)
	}
	hash := sha256.Sum256([]byte("tel-live"))
	helper := fmt.Sprintf("execution-%x", hash[:10])
	for _, thread := range []string{"tel-live", helper} {
		for tool, args := range map[string]map[string]any{
			"telephony_forwarding_rules_set":   {"dial_country_codes": []any{"33"}},
			"telephony_recording_settings_set": {"default_mode": "always"},
			"telephony_outbound_settings_set":  {"machine_detection": "off"},
			"telephony_numbers_purchase":       {"phone_number": "+13502231051"},
		} {
			if got := set(&sdk.Caller{AgentID: 7, ThreadID: thread}, tool, args); !strings.Contains(got, "during a phone call") {
				t.Fatalf("%s from %s: %q", tool, thread, got)
			}
		}
	}
	person := (*sdk.Caller)(nil)
	agents := []*sdk.Caller{{AgentID: 7}, {AgentID: 7, ThreadID: "main"}, {AgentID: 7, ThreadID: "execution-0123456789abcdef0123"}}
	const rules, recording = "telephony_forwarding_rules_set", "telephony_recording_settings_set"
	for _, agent := range agents {
		if got := set(person, rules, map[string]any{"allowed_country_codes": []any{"33", "32"}, "dial_country_codes": []any{}, "block_premium": true}); got != "" {
			t.Fatal(got)
		}
		if got := set(person, recording, map[string]any{"default_mode": "off"}); got != "" {
			t.Fatal(got)
		}
		for _, step := range []struct {
			tool    string
			args    map[string]any
			allowed bool
		}{
			{rules, map[string]any{"dial_country_codes": []any{"33", "32"}}, true},
			{rules, map[string]any{"dial_country_codes": []any{"33"}}, true},
			{rules, map[string]any{"allowed_country_codes": []any{"33"}}, true},
			{rules, map[string]any{"dial_country_codes": []any{"33", "32"}}, false},
			{rules, map[string]any{"dial_country_codes": []any{}}, false},
			{rules, map[string]any{"allowed_country_codes": []any{"33", "32"}}, false},
			{rules, map[string]any{"allowed_country_codes": []any{"*"}}, false},
			{rules, map[string]any{"block_premium": false}, false},
			{recording, map[string]any{"default_mode": "always"}, true},
			{recording, map[string]any{"channels": "mono"}, true},
			{recording, map[string]any{"default_mode": "off"}, false},
		} {
			got := set(agent, step.tool, step.args)
			if (got == "") != step.allowed || (got != "" && !strings.Contains(got, "a person can change")) {
				t.Fatalf("%+v %s %v: %q", agent, step.tool, step.args, got)
			}
		}
		stored, err := app.forwardRules("project-a")
		if err != nil || !stored.BlockPremium || fmt.Sprint(stored.DialCountryCodes, stored.AllowedCountryCodes) != "[33] [33]" {
			t.Fatalf("stored rules: %+v %v", stored, err)
		}
	}
	if got := set(person, rules, map[string]any{"block_premium": false, "dial_country_codes": []any{}}); got != "" {
		t.Fatalf("a person was refused: %s", got)
	}
}

func TestBoundServiceCannotUseOperatorSettings(t *testing.T) {
	app, _ := adviserDialFixture(t)
	request := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		r.Header.Set("X-Apteva-Project-ID", "project-a")
		r.Header.Set("X-Apteva-Bound-Caller-App", "crm")
		r.Header.Set("X-Apteva-Bound-Caller-Install-ID", "77")
		r.Header.Set("X-Apteva-Bound-Caller-Project-ID", "project-a")
		return serveTestRoute(app, r)
	}
	for _, path := range []string{"/numbers/search", "/numbers/purchase", "/numbers/answer-mode", "/numbers/outbound-policy", "/numbers/routes/enable", "/routing/forwarding/save", "/recording-settings", "/call-control-settings"} {
		if w := request("POST", path); w.Code != 403 {
			t.Errorf("POST %s: %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/recording-settings", "/call-control-settings"} {
		if w := request("GET", path); w.Code != 200 {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := request("POST", "/numbers/connected"); w.Code == 403 {
		t.Errorf("reading connected numbers: %d %s", w.Code, w.Body)
	}
	bound := sdk.WithCaller(context.Background(), &sdk.Caller{AppInstallID: 77, AppName: "crm", ProjectID: "project-a"})
	refused := 0
	for _, tool := range app.MCPTools() {
		blocked := false
		for _, prefix := range boundServiceRefusedTools {
			blocked = blocked || strings.HasPrefix(tool.Name, prefix)
		}
		if !blocked || strings.HasPrefix(tool.Name, "telephony_destinations_") { // the scoped API
			continue
		}
		refused++
		out, err := tool.HandlerCtx(bound, globalCtx.WithProject("project-a"), map[string]any{})
		if raw, _ := json.Marshal(out); err != nil || !strings.Contains(string(raw), "scoped resource administration") {
			t.Errorf("%s: %v %s", tool.Name, err, raw)
		}
	}
	for _, name := range []string{"telephony_numbers_purchase", "telephony_forwarding_rules_set", "telephony_recording_settings_set", "telephony_outbound_settings_set"} {
		if out, _ := callAccessTool(t, app, globalCtx.WithProject("project-a"), &sdk.Caller{AppInstallID: 77, AppName: "crm"}, name, map[string]any{}); !strings.Contains(fmt.Sprint(out), "scoped resource administration") {
			t.Errorf("%s: %v", name, out)
		}
	}
	if refused < 10 {
		t.Fatalf("only %d tools matched", refused)
	}
	if out, err := callAccessTool(t, app, globalCtx.WithProject("project-a"), &sdk.Caller{AppInstallID: 77, AppName: "crm"}, "telephony_recording_settings_get", map[string]any{}); err != nil || toolError(out) != "" {
		t.Fatalf("reading recording settings: %v %v", out, err)
	}
}
