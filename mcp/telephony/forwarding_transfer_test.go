package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// outsideTransferFixture is the transfer test project with an outside number
// ("mobile") and a Telnyx line that can place outside calls.
func outsideTransferFixture(t *testing.T, config map[string]string) (*App, *sdk.AppCtx, *ringTestPlatform) {
	t.Helper()
	platform := &ringTestPlatform{}
	opts := []tk.Option{tk.WithProjectID("project-a"), tk.WithPlatform(platform)}
	if config != nil {
		opts = append(opts, tk.WithConfig(config))
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", opts...)
	previous := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = previous })
	app := &App{installID: 42}
	transferTestPolicy(t, app)
	if _, err := app.saveRoutingDestination("project-a", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+13335550123"}, true); err != nil {
		t.Fatal(err)
	}
	route := routeRow{ID: "telnyx-line", ProjectID: "project-a", CarrierSlug: "telnyx", CarrierConnectionID: 9, PhoneNumber: "+13502231050", Enabled: true, AnswerMode: answerModeHumanBrowser, TimeoutSec: 30, PreviousVoiceURL: `{"application_id":"app-1"}`}
	if err := app.db().insertRoute(route); err != nil {
		t.Fatal(err)
	}
	return app, ctx, platform
}

func outsideTransferAICall(t *testing.T, app *App, id string) callRow {
	t.Helper()
	ai := callRow{ID: id, ThreadID: "thread-" + id, Direction: "inbound", CarrierSlug: "telnyx", CarrierConnectionID: 9, CarrierSID: "v3:" + id, RouteID: "telnyx-line", Status: "in-progress", MediaStatus: "connected",
		ProjectID: "project-a", PeerKind: peerKindRealtime, AgentID: 7, PeerToken: "core-token", CallbackSecret: "cb-" + id,
		AudioBridgeURL: "ws://core.invalid/audio", ToNumber: "+13502231050", FromNumber: "+13334445555", PlacedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := app.db().insertCall(ai); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db().db.Exec(`UPDATE calls SET media_status='connected' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	return ai
}

func outsideTransferLeg(t *testing.T, app *App, platform *ringTestPlatform, transferID string) string {
	t.Helper()
	var leg string
	forwardWait(t, "the outside number to ring", 3*time.Second, func() bool {
		_ = app.db().db.QueryRow(`SELECT id FROM call_legs WHERE transfer_id=? AND status='ringing'`, transferID).Scan(&leg)
		return leg != ""
	})
	platform.mu.Lock()
	dials := platform.dialCount
	platform.mu.Unlock()
	if dials != 1 {
		t.Fatalf("dials: %d", dials)
	}
	return leg
}

// An outside number is a transfer target for an AI only when it is named.
func TestTransferToOutsideNumberMustBeNamed(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, nil)
	ai := outsideTransferAICall(t, app, "ai-unnamed")
	var refused *transferError
	_, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if !errors.As(err, &refused) || refused.Code != "target_not_allowed" {
		t.Fatalf("unnamed outside number: %v", err)
	}
	caller := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 7})
	result, err := app.toolTransferTargets(caller, ctx, nil)
	if err != nil || strings.Contains(transferJSON(result), `"mobile"`) || !strings.Contains(transferJSON(result), `"support"`) {
		t.Fatalf("default targets list the outside number: %v %v", result, err)
	}
	if platform.dialCount != 0 {
		t.Fatalf("dialed %d", platform.dialCount)
	}
}

func TestTransferFromAIToOutsideNumber(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, map[string]string{"ai_transfer_targets": "support, mobile"})
	ai := outsideTransferAICall(t, app, "ai-out")
	caller := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 7})
	result, err := app.toolTransferTargets(caller, ctx, nil)
	if err != nil || !strings.Contains(transferJSON(result), `"mobile"`) || !strings.Contains(transferJSON(result), transferTargetOutside) {
		t.Fatalf("named targets: %v %v", result, err)
	}
	tr, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	leg := outsideTransferLeg(t, app, platform, tr.ID)
	child, _ := app.db().findCall(leg)
	if child == nil || child.ToNumber != "+13335550123" || child.FromNumber != ai.ToNumber {
		t.Fatalf("outside leg: %+v", child)
	}
	// Ringing alone changes nothing for the caller.
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := transferTestStatus(t, app, ai.ID); status != transferRinging {
		t.Fatalf("transfer %s while the number rings", status)
	}
	if err = app.db().updateStatus(leg, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tr.done:
	case <-time.After(3 * time.Second):
		t.Fatal("waiting tool not woken")
	}
	fresh, _ := app.db().findCall(ai.ID)
	if fresh.PeerKind != peerKindExternal || fresh.RoutingDestinationID != "mobile" || fresh.AudioBridgeURL != app.peerLoopbackURL(&ai) || fresh.HoldState != "active" || isTerminalStatus(fresh.Status) {
		t.Fatalf("call not handed to the outside number: %+v", fresh)
	}
	if status, _ := transferTestStatus(t, app, ai.ID); status != transferAnswered {
		t.Fatalf("transfer %s", status)
	}
	topics := strings.Join(transferTestTopics(t, app, ai.ID), ",")
	if !strings.Contains(topics, "call.transfer_started") || !strings.Contains(topics, "call.transfer_answered") {
		t.Fatalf("events: %s", topics)
	}
	out := []map[string]any{{}}
	app.attachForwarded("project-a", []callRow{*fresh}, out)
	forwarded, _ := out[0]["forwarded_to"].(map[string]any)
	if forwarded == nil || forwarded["destination_id"] != "mobile" || forwarded["transfer_id"] != tr.ID {
		t.Fatalf("forwarded_to: %+v", out[0])
	}
	// The person at the outside number hangs up: the caller's call ends.
	if err = app.db().updateStatus(leg, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if ended, _ := app.db().findCall(ai.ID); !isTerminalStatus(ended.Status) {
		t.Fatalf("caller left on the line: %s", ended.Status)
	}
}

// Nobody answers the outside number: the AI has the caller back.
func TestTransferToOutsideNumberNoAnswerReturnsCaller(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, map[string]string{"ai_transfer_targets": "mobile"})
	ai := outsideTransferAICall(t, app, "ai-noanswer")
	tr, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	leg := outsideTransferLeg(t, app, platform, tr.ID)
	if err = app.db().updateStatus(leg, "no-answer", ""); err != nil {
		t.Fatal(err)
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tr.done:
	case <-time.After(3 * time.Second):
		t.Fatal("waiting tool not woken")
	}
	if status, _ := transferTestStatus(t, app, ai.ID); status != transferNoAnswer {
		t.Fatalf("transfer %s", status)
	}
	fresh, _ := app.db().findCall(ai.ID)
	if fresh.PeerKind != peerKindRealtime || isTerminalStatus(fresh.Status) {
		t.Fatalf("caller not returned to the AI: %+v", fresh)
	}
}

// An adviser transfers to an outside number they are granted; the project's
// forwarding rules still apply.
func TestTransferFromAdviserToOutsideNumber(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, nil)
	alice := phoneTestIdentity("alice")
	row := transferTestOwnedCall(t, app, "adviser-out")
	// Not granted yet.
	if w := transferTestRequest(app, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "mobile"}); w.Code != 403 || !strings.Contains(w.Body.String(), "target_not_allowed") {
		t.Fatalf("ungranted outside number: %d %s", w.Code, w.Body)
	}
	var policy phonePolicy
	raw := phoneTestRequest(app, nil, "GET", "/access/policy", nil)
	if raw.Code != 200 {
		t.Fatalf("read policy: %d %s", raw.Code, raw.Body)
	}
	if err := json.Unmarshal(raw.Body.Bytes(), &policy); err != nil {
		t.Fatal(err)
	}
	for i := range policy.Groups {
		if policy.Groups[i].ID == "sales-team" {
			policy.Groups[i].TransferTargets = []string{"support", "team", "mobile"}
		}
	}
	if w := phoneTestRequest(app, nil, "PUT", "/access/policy", policy); w.Code != 200 {
		t.Fatalf("grant outside number: %d %s", w.Code, w.Body)
	}
	if w := transferTestRequest(app, &alice, "GET", "/softphone/transfer-targets", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"mobile"`) || !strings.Contains(w.Body.String(), transferTargetOutside) {
		t.Fatalf("alice targets: %d %s", w.Code, w.Body)
	}
	// A carrier that cannot move a connected call refuses in words.
	if w := transferTestRequest(app, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "mobile"}); w.Code != 501 || !strings.Contains(w.Body.String(), "transfer_unsupported") {
		t.Fatalf("twilio call: %d %s", w.Code, w.Body)
	}
	if _, err := app.db().db.Exec(`UPDATE calls SET carrier_slug='telnyx',carrier_connection_id=9,carrier_sid='v3:adviser',route_id='telnyx-line' WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	// The project's rules refuse the number: nothing is dialed.
	if _, err := app.saveForwardRules("project-a", forwardRules{AllowedCountryCodes: []string{"33"}, BlockPremium: true}); err != nil {
		t.Fatal(err)
	}
	if w := transferTestRequest(app, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "mobile"}); w.Code != 409 || !strings.Contains(w.Body.String(), "target_unavailable") {
		t.Fatalf("rules not applied: %d %s", w.Code, w.Body)
	}
	if _, err := app.saveForwardRules("project-a", forwardRules{BlockPremium: true}); err != nil {
		t.Fatal(err)
	}
	w := transferTestRequest(app, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "mobile", "note": "Wants the owner"})
	if w.Code != 200 {
		t.Fatalf("transfer: %d %s", w.Code, w.Body)
	}
	var transferID string
	if err := app.db().db.QueryRow(`SELECT id FROM call_transfers WHERE call_id=? ORDER BY started_at DESC LIMIT 1`, row.ID).Scan(&transferID); err != nil {
		t.Fatal(err)
	}
	leg := outsideTransferLeg(t, app, platform, transferID)
	if held, _ := app.db().findCall(row.ID); held.HoldState != "held" {
		t.Fatalf("caller not held: %q", held.HoldState)
	}
	if err := app.db().updateStatus(leg, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	fresh, _ := app.db().findCall(row.ID)
	if fresh.PeerKind != peerKindExternal || fresh.RoutingDestinationID != "mobile" || fresh.HoldState != "active" {
		t.Fatalf("call not handed to the outside number: %+v", fresh)
	}
	if owner, _, _ := app.phoneOwner(row.ID); owner != "" {
		t.Fatalf("adviser still owns the call: %q", owner)
	}
	if status, _ := transferTestStatus(t, app, row.ID); status != transferAnswered {
		t.Fatalf("transfer %s", status)
	}
}

func TestTransferredAICannotEndTheOutsideCall(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, map[string]string{"ai_transfer_targets": "mobile"})
	ai := outsideTransferAICall(t, app, "ai-gone")
	tr, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	leg := outsideTransferLeg(t, app, platform, tr.ID)
	if err = app.db().updateStatus(leg, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := app.db().findCall(ai.ID); row.PeerKind != peerKindExternal {
		t.Fatalf("not transferred: %s", row.PeerKind)
	}
	if _, message := app.hangupCall(ctx, ai.ID, 7, "project-a", hangupActor{Initiator: terminationByAgent}); message == "" {
		t.Fatal("the AI ended a call it had transferred")
	}
	if row, _ := app.db().findCall(ai.ID); isTerminalStatus(row.Status) {
		t.Fatalf("call ended: %s", row.Status)
	}
	// The project itself still can.
	if _, message := app.hangupCall(ctx, ai.ID, 0, "project-a", hangupActor{Initiator: terminationByTelephony}); message != "" {
		t.Fatalf("operator hang-up refused: %s", message)
	}
}
