package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// forwardFixture is a ring group of three outside numbers (d0, d1, d2) whose
// destination configs the test sets. It inserts no call.
func forwardFixture(t *testing.T, strategy string, configs ...string) (*App, *callsDB, *sdk.AppCtx, *ringTestPlatform, *inboundRoutingPlan) {
	t.Helper()
	app, db, plan := ringFixture(t, strategy)
	platform := &ringTestPlatform{}
	mounted := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil)
	ctx := mounted.WithProject("p1")
	previous := globalCtx
	globalCtx = mounted
	t.Cleanup(func() { globalCtx = previous })
	for i := 0; i < 3; i++ {
		dest := plan.GroupDestinations[fmt.Sprint("d", i)]
		dest.Kind = "pstn"
		dest.ConfigJSON = fmt.Sprintf(`{"phone_number":"+1202555010%d"}`, i)
		if i < len(configs) && configs[i] != "" {
			dest.ConfigJSON = configs[i]
		}
		plan.GroupDestinations[dest.ID] = dest
	}
	return app, db, ctx, platform, plan
}

func forwardRefusalCode(err error) string {
	var refused *forwardRefusal
	if errors.As(err, &refused) {
		return refused.Code
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

func forwardOfferState(t *testing.T, db *callsDB, callID, destination string) (status, lastError string) {
	t.Helper()
	if err := db.db.QueryRow(`SELECT status,last_error FROM call_offers WHERE call_id=? AND destination_id=?`, callID, destination).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	return status, lastError
}

func forwardWait(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A number with no forward settings forwards on its own: nothing to press, no
// limit, hold music for the caller and the company number shown.
func TestForwardSettingsAreAutomaticByDefault(t *testing.T) {
	s, present, err := readForwardSettings(`{"phone_number":"+33612345678"}`)
	if err != nil || present {
		t.Fatalf("plain number: %+v %v %v", s, present, err)
	}
	if s.screens() || s.AcceptKey || s.CallLimit != 0 || s.callerAudio() != forwardAudioMusic || s.showsCaller() {
		t.Fatalf("defaults are not automatic: %+v", s)
	}
	s, present, err = readForwardSettings(`{"forward":{"accept_key":true,"caller_id":"caller","caller_audio":"ringing","concurrent_call_limit":2,"max_duration_sec":600}}`)
	if err != nil || !present || !s.screens() || !s.showsCaller() || s.callerAudio() != forwardAudioRinging || s.CallLimit != 2 || s.MaxDurationSec != 600 {
		t.Fatalf("explicit settings: %+v %v %v", s, present, err)
	}
	if s, _, _ = readForwardSettings(`{"forward":{"announcement":"Call from the shop."}}`); !s.screens() || s.AcceptKey {
		t.Fatalf("announcement alone: %+v", s)
	}
	for _, bad := range []string{
		`{"forward":{"caller_audio":"jazz"}}`,
		`{"forward":{"caller_id":"anything"}}`,
		`{"forward":{"concurrent_call_limit":-1}}`,
		`{"forward":{"concurrent_call_limit":1000}}`,
		`{"forward":{"max_duration_sec":5}}`,
		`{"forward":{"announcement":"` + strings.Repeat("a", forwardAnnouncementMax+1) + `"}}`,
	} {
		if _, _, err := readForwardSettings(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if text := forwardAnnouncementText(forwardSettings{AcceptKey: true}, "+33123456789", "+33612345678", false); !strings.Contains(text, "Press 1") {
		t.Fatalf("accept key text: %q", text)
	}
	if text := forwardAnnouncementText(forwardSettings{}, "+33123456789", "+33612345678", false); text != "" {
		t.Fatalf("automatic forward speaks: %q", text)
	}
}

func TestForwardRulesCountryPremiumAndOwnNumber(t *testing.T) {
	db := testCallsDB(t)
	app := &App{}
	withRoutingTestDB(t, app, db)
	if code := forwardRefusalCode(app.checkForwardTarget("p1", "pstn", `{"phone_number":"+819012345678"}`, "")); code != "" {
		t.Fatalf("project without a number refused a forward: %s", code)
	}
	route := routeRow{ID: "line", ProjectID: "p1", CarrierSlug: "twilio", CarrierConnectionID: 9, PhoneNumber: "+33123456789", Enabled: true, AnswerMode: answerModeHumanBrowser, TimeoutSec: 30}
	if err := db.insertRoute(route); err != nil {
		t.Fatal(err)
	}
	check := func(number string) string {
		return forwardRefusalCode(app.checkForwardTarget("p1", "pstn", fmt.Sprintf(`{"phone_number":%q}`, number), ""))
	}
	for number, want := range map[string]string{
		"+33612345678": "",
		"+32470123456": "country_not_allowed",
		"+33123456789": "own_number",
		"+33899123456": "premium_number",
		"0612345678":   "invalid_number",
	} {
		if got := check(number); got != want {
			t.Fatalf("%s: got %q want %q", number, got, want)
		}
	}
	// The number the caller dialed counts as one of the project's own.
	if code := forwardRefusalCode(app.checkForwardTarget("p1", "pstn", `{"phone_number":"+33987654321"}`, "+33987654321")); code != "own_number" {
		t.Fatalf("dialed line: %s", code)
	}
	if code := forwardRefusalCode(app.checkForwardTarget("p1", "sip", `{"uri":"sip:desk@example.test"}`, "")); code != "" {
		t.Fatalf("SIP address: %s", code)
	}
	rules, err := app.saveForwardRules("p1", forwardRules{AllowedCountryCodes: []string{"33", "+32", "32"}, BlockPremium: true})
	if err != nil || len(rules.AllowedCountryCodes) != 2 {
		t.Fatalf("save rules: %+v %v", rules, err)
	}
	if got := check("+32470123456"); got != "" {
		t.Fatalf("allowed country refused: %s", got)
	}
	if got := check("+819012345678"); got != "country_not_allowed" {
		t.Fatalf("other country: %s", got)
	}
	if _, err = app.saveForwardRules("p1", forwardRules{AllowedCountryCodes: []string{"*"}, BlockPremium: false}); err != nil {
		t.Fatal(err)
	}
	if got := check("+819012345678"); got != "" {
		t.Fatalf("any country: %s", got)
	}
	if got := check("+33899123456"); got != "" {
		t.Fatalf("premium blocking off: %s", got)
	}
	if _, err = app.saveForwardRules("p1", forwardRules{AllowedCountryCodes: []string{"france"}}); err == nil {
		t.Fatal("accepted a country name")
	}
	// Saving an outside number applies the rules.
	if _, err = app.saveForwardRules("p1", forwardRules{BlockPremium: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = app.saveRoutingDestination("p1", "abroad", "Abroad", "pstn", map[string]any{"phone_number": "+819012345678"}, true); forwardRefusalCode(err) != "country_not_allowed" {
		t.Fatalf("save outside the rules: %v", err)
	}
	if _, err = app.saveRoutingDestination("p1", "mobile", "Mobile", "pstn", map[string]any{"phone_number": "+33612345678", "forward": map[string]any{"caller_audio": "jazz"}}, true); err == nil {
		t.Fatal("saved bad forward settings")
	}
	d, err := app.saveRoutingDestination("p1", "mobile", "Mobile", "pstn", map[string]any{"phone_number": "+33612345678", "forward": map[string]any{"accept_key": true, "concurrent_call_limit": 1}}, true)
	if err != nil || !forwardSettingsOf(d.ConfigJSON).AcceptKey {
		t.Fatalf("save: %+v %v", d, err)
	}
}

// A number that takes one call at a time is skipped while it is busy, and
// the next number rings.
func TestForwardCallLimitSkipsBusyNumber(t *testing.T) {
	_, db, _, _, plan := forwardFixture(t, "sequential", `{"phone_number":"+12025550100","forward":{"concurrent_call_limit":1}}`)
	insertRingCall(t, db, plan, "first")
	if status, _ := forwardOfferState(t, db, "first", "d0"); status != "offered" {
		t.Fatalf("first caller not offered to the free number: %s", status)
	}
	insertRingCall(t, db, plan, "second")
	if status, reason := forwardOfferState(t, db, "second", "d0"); status != "failed" || reason != "capacity_unavailable" {
		t.Fatalf("busy number offered again: %s %s", status, reason)
	}
	if status, _ := forwardOfferState(t, db, "second", "d1"); status != "offered" {
		t.Fatalf("next number not rung: %s", status)
	}
}

// No limit is the default: two callers ring the same number.
func TestForwardWithoutCallLimitRingsEveryCaller(t *testing.T) {
	_, db, _, _, plan := forwardFixture(t, "sequential")
	insertRingCall(t, db, plan, "first")
	insertRingCall(t, db, plan, "second")
	if status, _ := forwardOfferState(t, db, "second", "d0"); status != "offered" {
		t.Fatalf("unlimited number refused a second caller: %s", status)
	}
}

// With the accept key on, an answer alone does not take the caller: the
// person at the outside number hears the prompt and presses 1 first.
func TestForwardAcceptKeyGatesTheCaller(t *testing.T) {
	app, db, ctx, _, plan := forwardFixture(t, "sequential", `{"phone_number":"+12025550100","forward":{"accept_key":true}}`)
	insertRingCall(t, db, plan, "screened")
	parent, _ := db.findCall("screened")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	if len(children) != 1 {
		t.Fatalf("legs: %d", len(children))
	}
	child := children[0]
	if err := db.updateStatus(child.ID, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := app.runRingLegTick(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
	}
	if parent, _ = db.findCall(parent.ID); parent.Status != "pending" {
		t.Fatalf("caller connected before the key: %s", parent.Status)
	}
	if status, _ := forwardOfferState(t, db, parent.ID, "d0"); status != "offered" {
		t.Fatalf("offer %s before the key", status)
	}
	server := softphoneTestServer(t, app)
	callee := dialWS(t, server.URL+"/peer/"+child.ID+"/"+child.CallbackSecret)
	// The prompt (two tones when no speech is configured) reaches the phone.
	heard := false
	_ = callee.SetReadDeadline(time.Now().Add(3 * time.Second))
	for !heard {
		data, op, err := wsutil.ReadServerData(callee)
		if err != nil {
			t.Fatalf("no prompt: %v", err)
		}
		if op != ws.OpBinary {
			continue
		}
		for _, b := range data {
			if b != 0 {
				heard = true
				break
			}
		}
	}
	// A wrong key does nothing; 1 takes the call.
	app.noteLegDigit(child.ID, "5")
	time.Sleep(50 * time.Millisecond)
	if status, _ := forwardOfferState(t, db, parent.ID, "d0"); status != "offered" {
		t.Fatalf("wrong key took the call: %s", status)
	}
	app.noteLegDigit(child.ID, "1")
	forwardWait(t, "the caller to be connected", 3*time.Second, func() bool {
		row, _ := db.findCall(parent.ID)
		return row != nil && row.Status == "answered" && row.PeerKind == peerKindExternal
	})
	var accepted string
	if err := db.db.QueryRow(`SELECT accepted_at FROM call_legs WHERE id=?`, child.ID).Scan(&accepted); err != nil || accepted == "" {
		t.Fatalf("accept time not kept: %q %v", accepted, err)
	}
}

// Nobody presses the key (a voicemail answered): the leg is ended and the
// caller moves on to the next number.
func TestForwardUnacceptedLegMovesOn(t *testing.T) {
	previous := forwardAcceptWait
	forwardAcceptWait = 100 * time.Millisecond
	t.Cleanup(func() { forwardAcceptWait = previous })
	app, db, ctx, _, plan := forwardFixture(t, "sequential", `{"phone_number":"+12025550100","forward":{"accept_key":true}}`)
	insertRingCall(t, db, plan, "voicemail")
	parent, _ := db.findCall("voicemail")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	child := children[0]
	if err := db.updateStatus(child.ID, "in-progress", ""); err != nil {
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
	forwardWait(t, "the unaccepted leg to end", 6*time.Second, func() bool {
		status, reason := forwardOfferState(t, db, parent.ID, "d0")
		return status == "failed" && reason == "not_accepted"
	})
	if row, _ := db.findCall(parent.ID); row.Status != "pending" {
		t.Fatalf("caller %s after a refused leg", row.Status)
	}
	ringAdvance(t, db, parent.ID, time.Now())
	if status, _ := forwardOfferState(t, db, parent.ID, "d1"); status != "offered" {
		t.Fatalf("next number not rung: %s", status)
	}
}

// refusingPlatform refuses a call that shows one particular number.
type refusingPlatform struct {
	ringTestPlatform
	refuseFrom string
}

func (p *refusingPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if tool == "dial_call" && p.refuseFrom != "" && input["from"] == p.refuseFrom {
		p.mu.Lock()
		p.integrationCalls = append(p.integrationCalls, integrationCall{Tool: tool, Input: input})
		p.mu.Unlock()
		return &sdk.ExecuteResult{Success: false, Status: 422, Data: json.RawMessage(`{"errors":[{"detail":"Invalid from number"}]}`)}, nil
	}
	return p.ringTestPlatform.ExecuteIntegrationTool(id, tool, input)
}

func (p *refusingPlatform) dials() []integrationCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []integrationCall{}
	for _, c := range p.integrationCalls {
		if c.Tool == "dial_call" || c.Tool == "make_call" {
			out = append(out, c)
		}
	}
	return out
}

// telnyxForwardCall inserts a pending Telnyx call on a line that can place
// outside calls, offered to the fixture's numbers.
func telnyxForwardCall(t *testing.T, db *callsDB, plan *inboundRoutingPlan, id string) *callRow {
	t.Helper()
	route := routeRow{ID: "telnyx-line", ProjectID: "p1", CarrierSlug: "telnyx", CarrierConnectionID: 9, PhoneNumber: "+14155550100", Enabled: true, AnswerMode: answerModeHumanBrowser, TimeoutSec: 30, PreviousVoiceURL: `{"application_id":"app-1"}`}
	if existing, _ := db.findRoute(route.ID); existing == nil {
		if err := db.insertRoute(route); err != nil {
			t.Fatal(err)
		}
	}
	call := testCall(id, "pending")
	call.Direction, call.ProjectID, call.CarrierSlug, call.CarrierSID, call.RouteID = "inbound", "p1", "telnyx", "v3:"+id, route.ID
	call.AgentID, call.ThreadID = 0, "pending-"+id
	call.DeadlineAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if _, _, err := db.insertInboundCallWithEvent(call, "", plan); err != nil {
		t.Fatal(err)
	}
	row, err := db.findCall(id)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	return row
}

// telnyxForwardStart rings d0 for a Telnyx call and returns what was dialed.
func telnyxForwardStart(t *testing.T, id, config, refuseFrom string) (*callsDB, *callRow, []integrationCall) {
	t.Helper()
	app, db, _, _, plan := forwardFixture(t, "sequential", config)
	platform := &refusingPlatform{refuseFrom: refuseFrom}
	mounted := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil)
	ctx := mounted.WithProject("p1")
	globalCtx = mounted
	parent := telnyxForwardCall(t, db, plan, id)
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	return db, parent, platform.dials()
}

const forwardShowCaller = `{"phone_number":"+12025550100","forward":{"caller_id":"caller"}}`

// The caller's own number is shown through a call linked to the inbound call.
func TestForwardShowsCallerNumber(t *testing.T) {
	db, parent, dials := telnyxForwardStart(t, "shown", forwardShowCaller, "")
	if len(dials) != 1 || dials[0].Input["from"] != parent.FromNumber || dials[0].Input["link_to"] != parent.CarrierSID || dials[0].Input["bridge_intent"] != true {
		t.Fatalf("caller's number not shown through a linked call: %+v", dials)
	}
	var shown string
	if err := db.db.QueryRow(`SELECT shown_number FROM call_legs WHERE call_id=? AND status='ringing'`, parent.ID).Scan(&shown); err != nil || shown != parent.FromNumber {
		t.Fatalf("shown number %q %v", shown, err)
	}
}

// The carrier refuses the caller's number: the same phone rings once more,
// with the company number.
func TestForwardFallsBackToCompanyNumber(t *testing.T) {
	db, parent, dials := telnyxForwardStart(t, "refused", forwardShowCaller, "+14155550101")
	if len(dials) != 2 || dials[1].Input["from"] != parent.ToNumber || dials[1].Input["link_to"] != nil {
		t.Fatalf("no retry with the company number: %+v", dials)
	}
	var refused, ringing int
	_ = db.db.QueryRow(`SELECT COUNT(*) FROM call_legs WHERE call_id=? AND error_message=? AND status='finished'`, parent.ID, forwardCallerIDRefused).Scan(&refused)
	_ = db.db.QueryRow(`SELECT COUNT(*) FROM call_legs WHERE call_id=? AND status='ringing' AND shown_number=?`, parent.ID, parent.ToNumber).Scan(&ringing)
	if refused != 1 || ringing != 1 {
		t.Fatalf("legs after a refusal: refused=%d ringing=%d", refused, ringing)
	}
	if status, _ := forwardOfferState(t, db, parent.ID, "d0"); status != "offered" {
		t.Fatalf("offer lost on the retry: %s", status)
	}
}

// The company number is the default, and no link is made.
func TestForwardShowsCompanyNumberByDefault(t *testing.T) {
	_, parent, dials := telnyxForwardStart(t, "company", "", "")
	if len(dials) != 1 || dials[0].Input["from"] != parent.ToNumber || dials[0].Input["link_to"] != nil {
		t.Fatalf("default caller ID: %+v", dials)
	}
}

// A number outside the project's rules is never dialed, whatever the entry
// point: the offer fails at once and the next number rings.
func TestForwardRulesApplyAtRingTime(t *testing.T) {
	app, db, ctx, platform, plan := forwardFixture(t, "sequential", `{"phone_number":"+19005550100"}`)
	insertRingCall(t, db, plan, "premium")
	parent, _ := db.findCall("premium")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); forwardRefusalCode(err) != "premium_number" {
		t.Fatalf("premium number: %v", err)
	}
	if platform.dialCount != 0 {
		t.Fatalf("refused number was dialed %d times", platform.dialCount)
	}
	if status, reason := forwardOfferState(t, db, parent.ID, "d0"); status != "failed" || !strings.Contains(reason, "premium") {
		t.Fatalf("offer after refusal: %s %q", status, reason)
	}
}

func TestForwardedCallsAreReported(t *testing.T) {
	app, db, ctx, _, plan := forwardFixture(t, "sequential")
	insertRingCall(t, db, plan, "reported")
	parent, _ := db.findCall("reported")
	offers, _ := db.activeRingOffers(parent.ID, parent.ProjectID)
	if err := app.startRingLeg(ctx, parent, offers[0]); err != nil {
		t.Fatal(err)
	}
	children, _ := db.listWhere(`ingress_path='ring_group'`)
	if err := db.updateStatus(children[0].ID, "in-progress", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := app.runRingLegTick(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
	}
	parent, _ = db.findCall(parent.ID)
	if parent.PeerKind != peerKindExternal {
		t.Fatalf("not answered by the outside number: %+v", parent)
	}
	out := []map[string]any{{}}
	app.attachForwarded("p1", []callRow{*parent}, out)
	forwarded, _ := out[0]["forwarded_to"].(map[string]any)
	if forwarded == nil || forwarded["destination_id"] != "d0" || forwarded["kind"] != "pstn" || forwarded["answered_at"] == "" || forwarded["shown_number"] != parent.ToNumber {
		t.Fatalf("forwarded_to: %+v", out[0])
	}
	connected := *parent
	connected.MediaConnectedAt = ringTime(time.Now())
	if got := callClassification(connected); got != "forwarded" {
		t.Fatalf("classification %q", got)
	}
	connected.Direction = "outbound"
	if got := callClassification(connected); got != "connected" {
		t.Fatalf("outbound classification %q", got)
	}
	// A call nobody outside answered carries nothing.
	out = []map[string]any{{}}
	human := *parent
	human.PeerKind = peerKindHuman
	app.attachForwarded("p1", []callRow{human}, out)
	if _, ok := out[0]["forwarded_to"]; ok {
		t.Fatalf("adviser call marked forwarded: %+v", out[0])
	}
}

// A queue step can ring an outside number once after a set wait. The caller
// keeps their place: an unanswered ring returns to the queue.
func TestQueueForwardsToOutsideNumberAfterWait(t *testing.T) {
	step := map[string]any{"forward": map[string]any{"destination_id": "mobile", "after_seconds": 30, "ring_seconds": 15}}
	f := newQueueFixture(t, queueSettings{}, step)
	mobile, err := f.a.saveRoutingDestination("p1", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+14155550123"}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.def.Destinations["mobile"] = *mobile
	if errs := f.a.validateQueueNodeReferences("p1", f.def.Nodes[1]); len(errs) > 0 {
		t.Fatalf("step references: %v", errs)
	}
	f.join(t, "c1")
	d := f.decision(t, "c1", "pending")
	q, err := f.a.queueStepOfDecision(d)
	if err != nil || q.Forward == nil || q.Forward.RingSeconds != 15 {
		t.Fatalf("step: %+v %v", q, err)
	}
	if f.a.queueForwardDue(d, q) {
		t.Fatal("forwarded before the wait")
	}
	if _, err = f.db.db.Exec(`UPDATE call_queue_entries SET entered_at=? WHERE call_id='c1'`, ringTime(time.Now().Add(-31*time.Second))); err != nil {
		t.Fatal(err)
	}
	response, reason, _ := f.a.invokeDecision(context.Background(), f.ctx, d)
	if reason != "" || response.Action != "offer" || !response.forward || response.DestinationID != "" {
		t.Fatalf("round after the wait: %+v %q", response, reason)
	}
	if err = f.a.completeDecision(d, response, ""); err != nil {
		t.Fatal(err)
	}
	offers, err := f.db.activeRingOffers("c1", "p1")
	if err != nil || len(offers) != 1 || offers[0].DestinationID != "mobile" || offers[0].Kind != "pstn" {
		t.Fatalf("offers: %+v %v", offers, err)
	}
	// The mobile is dialed: that uses this visit's one forward.
	f.a.useQueueForward("c1", offers[0].ID)
	if f.a.queueForwardDue(d, q) {
		t.Fatal("a second forward in the same visit")
	}
	if e := f.entry(t, "c1"); e.Status != "offering" {
		t.Fatalf("entry while the mobile rings: %+v", e)
	}
	// Nobody answers the mobile: back to the queue, place kept.
	entered := f.entry(t, "c1").EnteredAt
	for _, statement := range []string{`UPDATE call_ring_runs SET status='exhausted' WHERE call_id='c1'`, `UPDATE call_offers SET status='expired' WHERE call_id='c1'`} {
		if _, err = f.db.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.a.finishRingRun(f.ctx, "ring_c1_q", "c1", "q"); err != nil {
		t.Fatal(err)
	}
	e := f.entry(t, "c1")
	if e.Status != "waiting" || e.EnteredAt != entered {
		t.Fatalf("after an unanswered forward: %+v", e)
	}
	next := f.decision(t, "c1", "pending")
	if f.a.queueForwardDue(next, q) {
		t.Fatal("forwarded again after an unanswered ring")
	}

	// A busy number that takes one call at a time is tried on a later round.
	limited, err := f.a.saveRoutingDestination("p1", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+14155550123", "forward": map[string]any{"concurrent_call_limit": 1}}, true)
	if err != nil || forwardSettingsOf(limited.ConfigJSON).CallLimit != 1 {
		t.Fatalf("limit: %+v %v", limited, err)
	}
	f.join(t, "c2")
	if _, err = f.db.db.Exec(`UPDATE call_queue_entries SET entered_at=? WHERE call_id='c2'`, ringTime(time.Now().Add(-31*time.Second))); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.db.Exec(`INSERT INTO call_legs(id,call_id,project_id,destination_id,provider,direction,kind,status,started_at) VALUES('leg_busy','c1','p1','mobile','twilio','outbound','pstn','connected',?)`, ringTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	d2 := f.decision(t, "c2", "pending")
	if f.a.queueForwardDue(d2, q) {
		t.Fatal("forwarded to a busy number")
	}
	if _, err = f.db.db.Exec(`UPDATE call_legs SET status='finished' WHERE id='leg_busy'`); err != nil {
		t.Fatal(err)
	}
	if !f.a.queueForwardDue(d2, q) {
		t.Fatal("not forwarded once the number was free")
	}
}

func TestQueueForwardStepValidation(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	node := func(forward map[string]any) routingNode {
		n := f.def.Nodes[1]
		config := map[string]any{}
		for k, v := range n.Config {
			config[k] = v
		}
		config["forward"] = forward
		n.Config = config
		return n
	}
	for _, bad := range []map[string]any{
		{"after_seconds": 30},
		{"destination_id": "mobile"},
		{"destination_id": "mobile", "after_seconds": 2},
		{"destination_id": "mobile", "after_seconds": 30, "ring_seconds": 500},
	} {
		if _, _, err := parseQueueNode(node(bad)); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	q, _, err := parseQueueNode(node(map[string]any{"destination_id": "mobile", "after_seconds": 30}))
	if err != nil || q.Forward.RingSeconds != 20 {
		t.Fatalf("defaults: %+v %v", q.Forward, err)
	}
	// The target must be an enabled outside number.
	if errs := f.a.validateQueueNodeReferences("p1", node(map[string]any{"destination_id": "alice", "after_seconds": 30})); len(errs) == 0 {
		t.Fatal("a browser adviser accepted as the outside number")
	}
	if errs := f.a.validateQueueNodeReferences("p1", node(map[string]any{"destination_id": "nobody", "after_seconds": 30})); len(errs) == 0 {
		t.Fatal("a missing destination accepted")
	}
}

func TestQueueStatisticsCountForwardedCalls(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	if _, err := f.a.saveRoutingDestination("p1", "mobile", "Duty mobile", "pstn", map[string]any{"phone_number": "+14155550123"}, true); err != nil {
		t.Fatal(err)
	}
	f.join(t, "c1")
	base := time.Now().Add(-10 * time.Minute)
	for id, destination := range map[string]string{"s1": "mobile", "s2": "alice"} {
		if _, err := f.db.db.Exec(`INSERT INTO call_queue_entries(id,project_id,queue_id,call_id,node_id,status,entered_at,deadline_at,connected_at,ended_at,destination_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			id, "p1", "support", "c1", "q", "connected", ringTime(base), ringTime(base.Add(5*time.Minute)), ringTime(base.Add(40*time.Second)), ringTime(base.Add(40*time.Second)), destination); err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.a.queueStatistics("p1", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if s := result["queues"].([]*queueStats)[0]; s.Connected != 2 || s.Forwarded != 1 {
		t.Fatalf("stats: %+v", *s)
	}
}

func TestForwardCallerAudioChoice(t *testing.T) {
	plan := func(configs ...string) *inboundRoutingPlan {
		p := &inboundRoutingPlan{Group: &ringGroupRow{}, GroupDestinations: map[string]routingDestinationRow{}}
		for i, c := range configs {
			kind := "pstn"
			if c == "browser" {
				kind, c = "browser", `{}`
			}
			p.GroupDestinations[fmt.Sprint(i)] = routingDestinationRow{ID: fmt.Sprint(i), Kind: kind, ConfigJSON: c}
		}
		return p
	}
	for want, p := range map[string]*inboundRoutingPlan{
		forwardAudioMusic:   plan(`{"phone_number":"+12025550100"}`),
		forwardAudioRinging: plan(`{"forward":{"caller_audio":"ringing"}}`),
		"":                  plan(`{"forward":{"caller_audio":"silence"}}`, "browser"),
	} {
		if got := forwardCallerAudio(p); got != want {
			t.Fatalf("caller audio %q, want %q", got, want)
		}
	}
	if forwardCallerAudio(plan("browser")) != "" || forwardCallerAudio(nil) != "" {
		t.Fatal("audio chosen for a plan without outside numbers")
	}
	tone := ringbackTone(8000)
	if len(tone) != 40000 || tone[12000-1] != 0 && tone[20000] != 0 {
		t.Fatalf("ringing tone: %d samples", len(tone))
	}
	loud := false
	for _, s := range tone[:12000] {
		if s > 3000 {
			loud = true
		}
	}
	if !loud {
		t.Fatal("ringing tone is silent")
	}
}

func TestForwardUsagePerOutsideNumber(t *testing.T) {
	db := testCallsDB(t)
	app := &App{}
	withRoutingTestDB(t, app, db)
	for id, number := range map[string]string{"mobile": "+14155550123", "office": "+14155550124"} {
		if _, err := app.saveRoutingDestination("p1", id, id, "pstn", map[string]any{"phone_number": number}, true); err != nil {
			t.Fatal(err)
		}
	}
	parent := testCall("usage", "completed")
	parent.ProjectID = "p1"
	if err := db.insertCall(parent); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	leg := func(id, destination, status, message string, started, answered, ended time.Duration) {
		t.Helper()
		at := func(d time.Duration) string {
			if d == 0 {
				return ""
			}
			return ringTime(now.Add(d))
		}
		if _, err := db.db.Exec(`INSERT INTO call_legs(id,call_id,project_id,destination_id,provider,direction,kind,status,started_at,answered_at,ended_at,error_message) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, "usage", "p1", destination, "twilio", "outbound", "pstn", status, at(started), at(answered), at(ended), message); err != nil {
			t.Fatal(err)
		}
	}
	leg("l1", "mobile", "finished", "", -60*time.Minute, -59*time.Minute, -49*time.Minute) // 10 minutes
	leg("l2", "mobile", "canceled", "", -30*time.Minute, 0, -29*time.Minute)               // not answered
	leg("l3", "mobile", "finished", forwardCallerIDRefused, -20*time.Minute, 0, -20*time.Minute)
	leg("l4", "mobile", "connected", "", -2*time.Minute, -time.Minute, 0) // still talking
	leg("old", "mobile", "finished", "", -48*time.Hour, -48*time.Hour+time.Minute, -47*time.Hour)
	usage, err := app.forwardUsage("p1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	rows := usage["numbers"].([]*forwardUsageRow)
	if len(rows) != 2 {
		t.Fatalf("numbers: %+v", rows)
	}
	for _, row := range rows {
		switch row.DestinationID {
		case "mobile":
			if row.Rings != 3 || row.Answered != 2 || row.Seconds != 600 {
				t.Fatalf("mobile: %+v", *row)
			}
		case "office":
			if row.Rings != 0 || row.Answered != 0 || row.Seconds != 0 {
				t.Fatalf("office: %+v", *row)
			}
		}
	}
	if _, err = app.forwardUsage("p1", "yesterday", ""); err == nil {
		t.Fatal("accepted a bad range")
	}
}
