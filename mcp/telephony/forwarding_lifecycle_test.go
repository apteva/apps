package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"github.com/gobwas/ws/wsutil"
)

// unsureDialPlatform fails a dial without a carrier answer, as a request that
// timed out does, or holds it until released.
type unsureDialPlatform struct {
	ringTestPlatform
	timeout bool
	entered chan struct{}
	release chan struct{}
}

func (p *unsureDialPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if tool == "dial_call" && p.timeout {
		p.mu.Lock()
		p.dialCount++
		p.integrationCalls = append(p.integrationCalls, integrationCall{Tool: tool, Input: input})
		p.mu.Unlock()
		return nil, context.DeadlineExceeded
	}
	if tool == "dial_call" && p.release != nil {
		close(p.entered)
		<-p.release
	}
	return p.ringTestPlatform.ExecuteIntegrationTool(id, tool, input)
}

func (p *unsureDialPlatform) calls(tool string) []integrationCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []integrationCall{}
	for _, c := range p.integrationCalls {
		if c.Tool == tool {
			out = append(out, c)
		}
	}
	return out
}

func forwardLegStatus(t *testing.T, db *callsDB, id string) (status, offer, transfer string) {
	t.Helper()
	if err := db.db.QueryRow(`SELECT status,offer_id,transfer_id FROM call_legs WHERE id=?`, id).Scan(&status, &offer, &transfer); err != nil {
		t.Fatal(err)
	}
	return status, offer, transfer
}

// A dial request that got no answer from the carrier may have placed a call.
// It is never dialed again with another number, and a provider ID that turns
// up later is hung up.
func TestForwardUnsureDialNeverRingsTwice(t *testing.T) {
	app, db, _, _, plan := forwardFixture(t, "sequential", forwardShowCaller)
	platform := &unsureDialPlatform{timeout: true}
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil).WithProject("p1")
	globalCtx = ctx
	parent := telnyxForwardCall(t, db, plan, "unsure")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err == nil {
		t.Fatal("a dial without an answer reported as placed")
	}
	if dials := platform.calls("dial_call"); len(dials) != 1 {
		t.Fatalf("dialed %d times after an unsure request", len(dials))
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	if len(children) != 1 {
		t.Fatalf("legs: %d", len(children))
	}
	child := children[0]
	if status, offer, _ := forwardLegStatus(t, db, child.ID); status != "failed" || offer != offers[0].ID {
		t.Fatalf("unsure leg detached from its offer: %s %q", status, offer)
	}
	if status, _ := forwardOfferState(t, db, parent.ID, "d0"); status != "failed" {
		t.Fatalf("offer %s", status)
	}
	// Nothing to hang up yet: the leg waits for the provider ID.
	if err := app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := forwardLegStatus(t, db, child.ID); status != "cancel_pending" {
		t.Fatalf("leg %s while its provider ID is unknown", status)
	}
	if hangups := platform.calls("hangup_call"); len(hangups) != 0 {
		t.Fatalf("hung up without a provider ID: %+v", hangups)
	}
	// The carrier did place the call: its ID arrives, and the call is ended.
	if err := db.updateCarrierIdentity(child.ID, "telnyx-late", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	hangups := platform.calls("hangup_call")
	if len(hangups) != 1 || hangups[0].Input["call_control_id"] != "telnyx-late" {
		t.Fatalf("late call not hung up: %+v", hangups)
	}
	if status, _, _ := forwardLegStatus(t, db, child.ID); status != "canceled" {
		t.Fatalf("leg %s after the late call was ended", status)
	}
}

// A phone that rang and was declined is not rung again with the company
// number; a call the carrier refused for its caller ID is.
func TestForwardDeclinedCallIsNotRungAgain(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		refused    bool
	}{{"declined", "603", false}, {"refused", "403", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, db, _, _, plan := forwardFixture(t, "sequential", forwardShowCaller)
			platform := &unsureDialPlatform{}
			ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil).WithProject("p1")
			globalCtx = ctx
			parent := telnyxForwardCall(t, db, plan, "call-"+tc.name)
			offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
			if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
				t.Fatal(err)
			}
			children, _ := db.listWhere(`ingress_path='ring_group'`)
			child := children[0]
			if _, err := db.updateStatusWithFacts(child.ID, "failed", "", lifecycleFacts{Source: "carrier", TerminationCode: tc.code}); err != nil {
				t.Fatal(err)
			}
			if err := app.runRingLegTick(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
			var refused int
			_ = db.db.QueryRow(`SELECT COUNT(*) FROM call_legs WHERE call_id=? AND error_message=?`, parent.ID, forwardCallerIDRefused).Scan(&refused)
			status, _ := forwardOfferState(t, db, parent.ID, "d0")
			if tc.refused && (refused != 1 || status != "offered") {
				t.Fatalf("refused caller ID not retried: refused=%d offer=%s", refused, status)
			}
			if !tc.refused && (refused != 0 || status != "failed") {
				t.Fatalf("declined call treated as a refused caller ID: refused=%d offer=%s", refused, status)
			}
		})
	}
}

// The ring time keeps running after the outside phone is picked up. It must
// not end while the person there listens to the announcement: the offer is
// held open until the key can be pressed.
func TestForwardAcceptKeyHoldsTheOfferOpen(t *testing.T) {
	app, db, ctx, _, plan := forwardFixture(t, "sequential", `{"phone_number":"+12025550100","forward":{"accept_key":true}}`)
	insertRingCall(t, db, plan, "held")
	parent, _ := db.findCall("held")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	child := children[0]
	if err := db.updateStatus(child.ID, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	// The phone was picked up one second before the ring time ends.
	ends := time.Now().Add(time.Second)
	if _, err := db.db.Exec(`UPDATE call_offers SET expires_at=? WHERE id=?`, ringTime(ends), offers[0].ID); err != nil {
		t.Fatal(err)
	}
	server := softphoneTestServer(t, app)
	callee := dialWS(t, server.URL+"/peer/"+child.ID+"/"+child.CallbackSecret)
	go func() {
		for {
			if _, _, err := wsutil.ReadServerData(callee); err != nil {
				return
			}
		}
	}()
	forwardWait(t, "the offer to be held open", 3*time.Second, func() bool {
		var expires string
		_ = db.db.QueryRow(`SELECT expires_at FROM call_offers WHERE id=?`, offers[0].ID).Scan(&expires)
		return expires > ringTime(ends.Add(5*time.Second))
	})
	// The original ring time passes while the announcement plays.
	ringAdvance(t, db, parent.ID, ends.Add(2*time.Second))
	if status, _ := forwardOfferState(t, db, parent.ID, "d0"); status != "offered" {
		t.Fatalf("offer %s while the person listens", status)
	}
	if fresh, _ := db.findCall(child.ID); app.forwardScreeningOverdue(fresh) {
		t.Fatal("a running screening counted as overdue")
	}
	app.noteLegDigit(child.ID, "1")
	forwardWait(t, "the caller to be connected", 3*time.Second, func() bool {
		row, _ := db.findCall(parent.ID)
		return row != nil && row.Status == "answered" && row.PeerKind == peerKindExternal
	})
}

// The same holds for a transfer: it does not end as unanswered while the
// person at the outside number is being asked to press the key.
func TestTransferAcceptKeyHoldsTheTransferOpen(t *testing.T) {
	app, ctx, platform := outsideTransferFixture(t, map[string]string{"ai_transfer_targets": "mobile"})
	if _, err := app.saveRoutingDestination("project-a", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+13335550123", "forward": map[string]any{"accept_key": true}}, true); err != nil {
		t.Fatal(err)
	}
	ai := outsideTransferAICall(t, app, "ai-held")
	tr, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	leg := outsideTransferLeg(t, app, platform, tr.ID)
	child, _ := app.db().findCall(leg)
	// The phone is picked up one second before the transfer would give up.
	ends := time.Now().Add(time.Second)
	tr.mu.Lock()
	tr.ExpiresAt = ends
	tr.mu.Unlock()
	if err = app.db().updateStatus(leg, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	server := softphoneTestServer(t, app)
	callee := dialWS(t, server.URL+"/peer/"+child.ID+"/"+child.CallbackSecret)
	go func() {
		for {
			if _, _, err := wsutil.ReadServerData(callee); err != nil {
				return
			}
		}
	}()
	forwardWait(t, "the transfer to be held open", 3*time.Second, func() bool {
		return tr.expiry().After(ends.Add(5 * time.Second))
	})
	time.Sleep(time.Until(ends) + 200*time.Millisecond)
	if err = app.runCallTransfers(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := transferTestStatus(t, app, ai.ID); status != transferRinging {
		t.Fatalf("transfer %s while the person listens", status)
	}
	app.noteLegDigit(leg, "1")
	select {
	case <-tr.done:
	case <-time.After(3 * time.Second):
		t.Fatal("transfer not answered after the key")
	}
	if status, _ := transferTestStatus(t, app, ai.ID); status != transferAnswered {
		t.Fatalf("transfer %s after the key", status)
	}
}

// A transfer that ends while its outside call is still being placed leaves no
// call ringing: the call is hung up as soon as the carrier names it.
func TestTransferEndedWhileDialingHangsUpTheCall(t *testing.T) {
	platform := &unsureDialPlatform{entered: make(chan struct{}), release: make(chan struct{})}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-a"), tk.WithPlatform(platform), tk.WithConfig(map[string]string{"ai_transfer_targets": "mobile"}))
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
	ai := outsideTransferAICall(t, app, "ai-dialing")
	tr, err := app.startTransfer(ctx, transferRequest{CallID: ai.ID, ProjectID: "project-a", Source: transferSourceAI, TargetID: "mobile", AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-platform.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("outside call not dialed")
	}
	var leg string
	if err = app.db().db.QueryRow(`SELECT id FROM call_legs WHERE transfer_id=?`, tr.ID).Scan(&leg); err != nil {
		t.Fatal(err)
	}
	// The transfer is canceled before the carrier answered the dial request.
	if !app.finishTransfer(ctx, tr, transferCanceled, "canceled") {
		t.Fatal("transfer not canceled")
	}
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := forwardLegStatus(t, app.db(), leg); status != "cancel_pending" {
		t.Fatalf("leg %s while its dial request is out", status)
	}
	// A leg that waits for its provider ID is left out of the work batch.
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if hangups := platform.calls("hangup_call"); len(hangups) != 0 {
		t.Fatalf("hung up without a provider ID: %+v", hangups)
	}
	close(platform.release)
	forwardWait(t, "the dial request to return", 3*time.Second, func() bool {
		child, _ := app.db().findCall(leg)
		return child != nil && child.CarrierSID != ""
	})
	if err = app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	hangups := platform.calls("hangup_call")
	if len(hangups) != 1 || hangups[0].Input["call_control_id"] != "telnyx-1" {
		t.Fatalf("outside call left ringing: %+v", hangups)
	}
	if status, _, _ := forwardLegStatus(t, app.db(), leg); status != "canceled" {
		t.Fatalf("leg %s after the call was ended", status)
	}
}

// A transfer leg whose call was never created is closed instead of being read
// on every pass, and a leg whose provider ID never came is given up.
func TestTransferLegWithoutACallIsClosed(t *testing.T) {
	app, ctx, _ := outsideTransferFixture(t, map[string]string{"ai_transfer_targets": "mobile"})
	ai := outsideTransferAICall(t, app, "ai-legs")
	db := app.db()
	insert := func(id, status string, age time.Duration, withCall bool) {
		t.Helper()
		if _, err := db.db.Exec(`INSERT INTO call_legs(id,call_id,project_id,destination_id,provider,direction,kind,status,started_at,transfer_id) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, ai.ID, "project-a", "mobile", "telnyx", "outbound", "pstn", status, ringTime(time.Now().Add(-age)), "transfer-"+id); err != nil {
			t.Fatal(err)
		}
		if withCall {
			call := callRow{ID: id, ThreadID: "external-" + id, Direction: "outbound", CarrierSlug: "telnyx", CarrierConnectionID: 9, Status: "canceled", ProjectID: "project-a",
				CallbackSecret: "cb-" + id, ToNumber: "+13335550123", FromNumber: "+13502231050", PlacedAt: time.Now().UTC().Format(time.RFC3339), PeerKind: peerKindExternal}
			if err := db.insertCall(call); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert("leg_nocall", "failed", time.Second, false)
	insert("leg_waiting", "cancel_pending", time.Minute, true)
	insert("leg_given_up", "cancel_pending", forwardLateIDWait+time.Minute, true)
	if err := app.runRingLegTick(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"leg_nocall": "canceled", "leg_waiting": "cancel_pending", "leg_given_up": "canceled"} {
		if status, _, _ := forwardLegStatus(t, db, id); status != want {
			t.Fatalf("%s is %s, want %s", id, status, want)
		}
	}
}

func queueForwardFixture(t *testing.T, step map[string]any) (*queueTestFixture, queueNodeConfig) {
	t.Helper()
	config := map[string]any{"forward": map[string]any{"destination_id": "mobile", "after_seconds": 30, "ring_seconds": 15}}
	for k, v := range step {
		config[k] = v
	}
	f := newQueueFixture(t, queueSettings{}, config)
	mobile, err := f.a.saveRoutingDestination("p1", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+14155550123"}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.def.Destinations["mobile"] = *mobile
	f.join(t, "c1")
	q, err := f.a.queueStepOfDecision(f.decision(t, "c1", "pending"))
	if err != nil || q.Forward == nil {
		t.Fatalf("step: %+v %v", q, err)
	}
	if _, err = f.db.db.Exec(`UPDATE call_queue_entries SET entered_at=? WHERE call_id='c1'`, ringTime(time.Now().Add(-31*time.Second))); err != nil {
		t.Fatal(err)
	}
	return f, q
}

// forwardRound runs one queue round that rings the outside number, and
// returns the offer it made.
func (f *queueTestFixture) forwardRound(t *testing.T, callID string) ringOffer {
	t.Helper()
	d := f.decision(t, callID, "pending")
	response, reason, _ := f.a.invokeDecision(context.Background(), f.ctx, d)
	if reason != "" || !response.forward {
		t.Fatalf("round did not forward: %+v %q", response, reason)
	}
	if err := f.a.completeDecision(d, response, ""); err != nil {
		t.Fatal(err)
	}
	offers, err := f.db.activeRingOffers(callID, "p1")
	if err != nil || len(offers) != 1 || offers[0].DestinationID != "mobile" {
		t.Fatalf("forward offers: %+v %v", offers, err)
	}
	return offers[0]
}

// A round that could not ring the outside number leaves the visit's forward
// for a later round, a few times at most. Once the number has rung the
// forward is used.
func TestQueueForwardIsUsedOnlyWhenTheNumberRings(t *testing.T) {
	f, q := queueForwardFixture(t, nil)
	forwarded := func() string {
		var at string
		_ = f.db.db.QueryRow(`SELECT forwarded_at FROM call_queue_entries WHERE call_id='c1'`).Scan(&at)
		return at
	}
	fail := func(offer ringOffer, node string) {
		t.Helper()
		// The number could not be rung: the offer fails and the round ends.
		for _, statement := range []string{`UPDATE call_ring_runs SET status='exhausted' WHERE call_id='c1'`, `UPDATE call_offers SET status='failed',last_error='dial failed' WHERE call_id='c1' AND status='offered'`} {
			if _, err := f.db.db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.a.finishRingRun(f.ctx, "ring_c1_"+node, "c1", node); err != nil {
			t.Fatal(err)
		}
	}
	offer := f.forwardRound(t, "c1")
	if forwarded() != "" {
		t.Fatal("forward used before the number rang")
	}
	fail(offer, "q")
	// The next rounds try again; the third failure is the last.
	for attempt := 2; attempt <= queueForwardAttempts; attempt++ {
		d := f.decision(t, "c1", "pending")
		offer = f.forwardRound(t, "c1")
		if forwarded() != "" {
			t.Fatal("forward used before the number rang")
		}
		fail(offer, d.NodeID)
	}
	if f.a.queueForwardDue(f.decision(t, "c1", "pending"), q) {
		t.Fatalf("forward tried more than %d times", queueForwardAttempts)
	}

	// A second caller's forward rings: that uses it.
	f.join(t, "c2")
	if _, err := f.db.db.Exec(`UPDATE call_queue_entries SET entered_at=? WHERE call_id='c2'`, ringTime(time.Now().Add(-31*time.Second))); err != nil {
		t.Fatal(err)
	}
	offer = f.forwardRound(t, "c2")
	ring := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, &ringTestPlatform{}, nil).WithProject("p1")
	caller, _ := f.db.findCall("c2")
	if err := f.a.startRingLeg(ring, caller, offer); err != nil {
		t.Fatal(err)
	}
	var at string
	_ = f.db.db.QueryRow(`SELECT forwarded_at FROM call_queue_entries WHERE call_id='c2'`).Scan(&at)
	if at == "" {
		t.Fatal("forward not used once the number rang")
	}
	// An offer to one of the queue's own advisers uses nothing.
	f.join(t, "c3")
	d3 := f.decision(t, "c3", "pending")
	if err := f.a.completeDecision(d3, decisionResponse{DecisionID: d3.ID, Action: "offer", DestinationID: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	advisers, err := f.db.activeRingOffers("c3", "p1")
	if err != nil || len(advisers) != 1 || advisers[0].DestinationID != "alice" {
		t.Fatalf("adviser offer: %+v %v", advisers, err)
	}
	f.a.queueForwardRang("c3", advisers[0].ID)
	_ = f.db.db.QueryRow(`SELECT forwarded_at FROM call_queue_entries WHERE call_id='c3'`).Scan(&at)
	if at != "" {
		t.Fatal("an adviser offer used the forward")
	}
}

// While one caller rings at the queue step's outside number no adviser is
// busy: the queue's ring group keeps serving the other callers.
func TestQueueForwardLeavesAdvisersToOtherCallers(t *testing.T) {
	f, _ := queueForwardFixture(t, map[string]any{"selection": "ring_group", "ring_group_id": "team", "decision": nil, "retry_seconds": 3})
	f.join(t, "c2")
	f.forwardRound(t, "c1")
	if e := f.entry(t, "c1"); e.Status != "offering" {
		t.Fatalf("entry while the mobile rings: %+v", e)
	}
	d2 := f.decision(t, "c2", "pending")
	if busy, err := f.a.queueRingGroupBusy(d2); err != nil || busy {
		t.Fatalf("a forward kept the ring group busy: %v %v", busy, err)
	}
	ds, err := f.a.queueDispatchOrder(context.Background(), "p1", time.Now())
	if err != nil || len(ds) != 1 || ds[0].CallID != "c2" {
		t.Fatalf("c2 not served while c1 rings outside: %+v %v", ds, err)
	}
	// An adviser round for c2 does keep the group busy for a third caller.
	if err = f.a.completeDecision(d2, decisionResponse{DecisionID: d2.ID, Action: "offer"}, ""); err != nil {
		t.Fatal(err)
	}
	f.join(t, "c3")
	if busy, err := f.a.queueRingGroupBusy(f.decision(t, "c3", "pending")); err != nil || !busy {
		t.Fatalf("ring group not busy while advisers ring: %v %v", busy, err)
	}
}

// A carrier that no longer knows a call has nothing left to hang up.
func TestHangUpOutsideLegToleratesAnEndedCall(t *testing.T) {
	app, db, _, _, plan := forwardFixture(t, "sequential", "")
	platform := &unsureDialPlatform{}
	platform.failTool = "hangup_call"
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil).WithProject("p1")
	globalCtx = ctx
	parent := telnyxForwardCall(t, db, plan, "ended")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	child := children[0]
	// A refusal that does not say the call is gone is an error...
	if err := app.hangUpOutsideLeg(ctx, &child); err == nil {
		t.Fatal("a refused hang-up reported as done")
	}
	// ...one that says it is gone is not.
	gone := &goneCallPlatform{}
	ctx = sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, gone, nil).WithProject("p1")
	if err := app.hangUpOutsideLeg(ctx, &child); err != nil {
		t.Fatalf("an ended call kept as an error: %v", err)
	}
}

type goneCallPlatform struct{ ringTestPlatform }

func (p *goneCallPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if tool == "hangup_call" {
		return &sdk.ExecuteResult{Success: false, Status: 422, Data: json.RawMessage(`{"errors":[{"detail":"Call has already ended"}]}`)}, nil
	}
	return p.ringTestPlatform.ExecuteIntegrationTool(id, tool, input)
}
