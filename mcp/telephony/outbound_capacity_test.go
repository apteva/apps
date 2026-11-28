package main

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// adviserDialFixture gives alice one line (concurrent_call_limit 1) through
// the "sales" destination. Dialing goes through a mocked Twilio carrier.
func adviserDialFixture(t *testing.T) (*App, phoneIdentity) {
	t.Helper()
	platform := &answerPlatform{bindings: map[string]any{"carrier": int64(9)}, credentials: &sdk.ConnectionCredentials{Slug: "twilio", Fields: map[string]string{"auth_token": "test-auth-token", "phone_number": "+13502231050"}}, integrationResponse: map[string]json.RawMessage{"make_call": json.RawMessage(`{"sid":"CA-outbound"}`)}}
	app, _ := withTelephonyTestContext(t, platform)
	phoneTestPolicy(t, app)
	alice := phoneTestIdentity("alice")
	if _, err := app.saveRoutingDestination("project-a", "sales", "sales", "browser", map[string]any{"capacity": destinationCapacity{Identity: alice, Limit: 1}}, true); err != nil {
		t.Fatal(err)
	}
	return app, alice
}

// ringAdviser starts an inbound call whose sequential ring group offers it to
// alice's "sales" first and to "support" next, and checks that alice rings.
func ringAdviser(t *testing.T, app *App, id string) {
	t.Helper()
	startRing(t, app, id)
	if status, _ := offerState(t, app, "sales-"+id); status != "offered" {
		t.Fatalf("alice is not ringing: %s", status)
	}
}

func startRing(t *testing.T, app *App, id string) {
	t.Helper()
	row := phoneTestCall(t, app, id, "pending")
	sales, err := app.findRoutingDestination(row.ProjectID, "sales")
	if err != nil || sales == nil {
		t.Fatal("sales destination", err)
	}
	now := time.Now().UTC()
	runID := "run-" + id
	for _, item := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO call_route_executions(id,call_id,project_id,flow_id,flow_version_id,status,current_node_id,started_at) VALUES(?,?,?,?,?,'selected','team',?)`, []any{"exec-" + id, id, row.ProjectID, "flow", "version", ringTime(now)}},
		{`INSERT INTO call_ring_runs(id,call_id,project_id,node_id,ring_group_id,strategy,status,started_at,deadline_at) VALUES(?,?,?,'team','team','sequential','ringing',?,?)`, []any{runID, id, row.ProjectID, ringTime(now), ringTime(now.Add(time.Minute))}},
		{`INSERT INTO call_offers(id,call_id,project_id,destination_id,status,offered_at,expires_at,run_id,kind,position,timeout_sec,config_json) VALUES(?,?,?,'sales','queued','','',?,'browser',0,20,?)`, []any{"sales-" + id, id, row.ProjectID, runID, sales.ConfigJSON}},
		{`INSERT INTO call_offers(id,call_id,project_id,destination_id,status,offered_at,expires_at,run_id,kind,position,timeout_sec,config_json) VALUES(?,?,?,'support','queued','','',?,'browser',1,20,'{}')`, []any{"support-" + id, id, row.ProjectID, runID}},
	} {
		if _, err := app.db().db.Exec(item.query, item.args...); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := app.db().db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = advanceRingRunTx(tx, runID, now); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func offerState(t *testing.T, app *App, id string) (status, lastError string) {
	t.Helper()
	if err := app.db().db.QueryRow(`SELECT status,last_error FROM call_offers WHERE id=?`, id).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	return status, lastError
}

func outboundCalls(t *testing.T, app *App) int {
	t.Helper()
	var n int
	if err := app.db().db.QueryRow(`SELECT COUNT(*) FROM calls WHERE direction='outbound'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func adviserDial(app *App, p phoneIdentity, key string) (int, map[string]any) {
	w := phoneTestRequest(app, &p, "POST", "/softphone/place", map[string]any{"to": "+14155550100", "from": "+13502231050", "idempotency_key": key})
	body := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func wantPhoneBusy(t *testing.T, code int, body map[string]any, reason string) {
	t.Helper()
	if code != 409 || body["code"] != "phone_busy" || body["reason"] != reason {
		t.Fatalf("dial = %d %v, want 409 phone_busy %s", code, body, reason)
	}
}

// An outbound dial racing an inbound offer to the same adviser wins: the offer
// is withdrawn and the inbound call rings the next destination.
func TestAdviserDialWithdrawsRingingOffer(t *testing.T) {
	app, alice := adviserDialFixture(t)
	ringAdviser(t, app, "inbound")
	code, body := adviserDial(app, alice, "dial-1")
	if code != 200 {
		t.Fatalf("dial = %d %v", code, body)
	}
	if status, reason := offerState(t, app, "sales-inbound"); status != "failed" || reason != offerWithdrawnAdviserDialing {
		t.Fatalf("alice's offer = %s/%s, want failed/%s", status, reason, offerWithdrawnAdviserDialing)
	}
	if status, _ := offerState(t, app, "support-inbound"); status != "offered" {
		t.Fatalf("inbound call did not move on: support offer %s", status)
	}
	inbound, _ := app.db().findCall("inbound")
	if inbound == nil || inbound.Status != "pending" {
		t.Fatal("inbound call left routing", inbound)
	}
	var held int
	if err := app.db().db.QueryRow(`SELECT COUNT(*) FROM phone_capacity WHERE call_id='inbound'`).Scan(&held); err != nil || held != 0 {
		t.Fatalf("withdrawn offer still holds alice's line: %d %v", held, err)
	}
	callID, _ := body["call_id"].(string)
	if owner, _, err := app.phoneOwner(callID); err != nil || owner != alice.key() {
		t.Fatal("outbound owner missing", owner, err)
	}
	if row, _ := app.db().findCall(callID); row == nil || isTerminalStatus(row.Status) {
		t.Fatal("outbound call failed", row)
	}
}

// A real busy line is a typed 409, with no failed call left behind.
func TestAdviserDialOnACallIsPhoneBusy(t *testing.T) {
	app, alice := adviserDialFixture(t)
	if code, body := adviserDial(app, alice, "first"); code != 200 {
		t.Fatalf("first dial = %d %v", code, body)
	}
	for range 2 { // A retry under the same key gets the same answer.
		code, body := adviserDial(app, alice, "second")
		wantPhoneBusy(t, code, body, phoneBusyOnCall)
	}
	if n := outboundCalls(t, app); n != 1 {
		t.Fatalf("busy dial left %d outbound calls, want 1", n)
	}
	// An inbound call offered meanwhile skips alice instead of taking her line.
	startRing(t, app, "while-busy")
	if status, reason := offerState(t, app, "sales-while-busy"); status != "failed" || reason != "capacity_unavailable" {
		t.Fatalf("busy adviser was offered a call: %s/%s", status, reason)
	}
	if status, _ := offerState(t, app, "support-while-busy"); status != "offered" {
		t.Fatalf("call did not move past the busy adviser: %s", status)
	}
}

// A pick-up already claimed keeps the line: the dial loses and the claim is
// untouched.
func TestAdviserDialLosesToClaimedPickup(t *testing.T) {
	app, alice := adviserDialFixture(t)
	ringAdviser(t, app, "claimed")
	if _, claimed, err := app.db().claimRingOffer("claimed", "project-a", "sales", "browser", 0); err != nil || !claimed {
		t.Fatal("claim", claimed, err)
	}
	code, body := adviserDial(app, alice, "dial")
	wantPhoneBusy(t, code, body, phoneBusyIncomingCall)
	if status, _ := offerState(t, app, "sales-claimed"); status != "claimed" {
		t.Fatalf("claimed offer = %s", status)
	}
	if row, _ := app.db().findCall("claimed"); row == nil || row.Status != "answering" {
		t.Fatal("pick-up disturbed", row)
	}
	if n := outboundCalls(t, app); n != 0 {
		t.Fatalf("busy dial left %d outbound calls", n)
	}
}

// A claim that lands between the preflight and the owner step still makes the
// dial busy, not "could not persist call owner", and keeps the claim.
func TestAdviserDialOwnerStepLosesRaceAsBusy(t *testing.T) {
	app, alice := adviserDialFixture(t)
	ringAdviser(t, app, "raced")
	outbound := phoneTestCall(t, app, "outbound-raced", "dialing")
	outbound.Direction = "outbound"
	if _, err := app.db().db.Exec(`UPDATE calls SET direction='outbound' WHERE id=?`, outbound.ID); err != nil {
		t.Fatal(err)
	}
	principal, err := app.phonePrincipal("project-a", alice)
	if err != nil {
		t.Fatal(err)
	}
	if err = app.outboundCapacityPreflight(&outbound, principal); err != nil {
		t.Fatal("preflight refused a line held only by a ringing offer:", err)
	}
	if _, claimed, err := app.db().claimRingOffer("raced", "project-a", "sales", "browser", 0); err != nil || !claimed {
		t.Fatal("claim", claimed, err)
	}
	err = app.setOutboundOwner(&outbound, principal)
	var busy *phoneBusyError
	if !errors.As(err, &busy) || busy.Reason != phoneBusyIncomingCall {
		t.Fatalf("owner step = %v, want phone busy incoming_call", err)
	}
	if status, _ := offerState(t, app, "sales-raced"); status != "claimed" {
		t.Fatalf("claimed offer = %s", status)
	}
	if owner, _, _ := app.phoneOwner(outbound.ID); owner != "" {
		t.Fatal("busy dial took ownership")
	}

	// placeOutboundLeg records that loss as busy; a retry gets the same 409.
	key := "user-" + phoneHash(alice.key()+"\x00"+"raced-key")
	if _, err = app.db().db.Exec(`UPDATE calls SET status='failed',error_message=?,idempotency_key=?,to_number='+14155550100',from_number='+13502231050' WHERE id=?`, busy.Error(), key, outbound.ID); err != nil {
		t.Fatal(err)
	}
	code, body := adviserDial(app, alice, "raced-key")
	wantPhoneBusy(t, code, body, phoneBusyIncomingCall)
}
