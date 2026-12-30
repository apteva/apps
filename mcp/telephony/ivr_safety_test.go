package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func (f *carrierSimFixture) safety(t *testing.T, route string, opts map[string]any) map[string]any {
	t.Helper()
	if opts == nil {
		opts = map[string]any{}
	}
	opts["route_id"] = route
	result, err := f.app.toolIVRSafety(context.Background(), f.ctx, opts)
	state, ok := result.(map[string]any)
	if err != nil || !ok || state["isError"] == true {
		t.Fatalf("safety %s: %v %v", route, result, err)
	}
	return state
}

func (f *carrierSimFixture) inviteCountry(t *testing.T, id, number string, decline bool) *callRow {
	t.Helper()
	payload := f.inbound([]string{"G711U"}, "")
	payload["to"] = number
	result, err := f.handOff(t, carrierSimKindInbound, id, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !decline {
		return f.ringingCall(t, id, result)
	}
	record := f.platform.waitFor(t, id, "safe exit", func(r map[string]any) bool { return r["state"] == "ended" })
	if record["sip_status"] != 603 || record["payable"] != false || record["reason"] != "Routing Unavailable" {
		t.Fatalf("unsafe decline: %v", record)
	}
	return nil
}

func TestIVRIndependentCountryPauses(t *testing.T) {
	f := newCarrierSimFixture(t)
	us, err := f.app.db().findRoute("telnyx-sip-route")
	if err != nil || us == nil {
		t.Fatal(err)
	}
	gb := *us
	gb.ID, gb.PhoneNumber = "gb", "+442079460100"
	if err = f.app.db().insertRoute(gb); err != nil {
		t.Fatal(err)
	}
	for i, pair := range [][2]*routeRow{{us, &gb}, {&gb, us}} {
		paused, open := pair[0], pair[1]
		f.safety(t, paused.ID, map[string]any{"paused": true})
		if f.safety(t, paused.ID, nil)["paused"] != true || f.safety(t, open.ID, nil)["paused"] != false {
			t.Fatal("pause leaked")
		}
		f.inviteCountry(t, "decline_"+paused.ID, paused.PhoneNumber, true)
		call := f.inviteCountry(t, "open_"+open.ID, open.PhoneNumber, false)
		if call.RouteID != open.ID {
			t.Fatal("misrouted")
		}
		f.safety(t, open.ID, map[string]any{"paused": true})
		if f.gateway.sessionByCall(call.ID) == nil {
			t.Fatal("pause interrupted existing call")
		}
		f.safety(t, paused.ID, map[string]any{"paused": false})
		if f.safety(t, open.ID, nil)["paused"] != true {
			t.Fatal("resume leaked")
		}
		f.safety(t, open.ID, map[string]any{"paused": false})
		if _, err = f.handOff(t, carrierSimKindHangup, "open_"+open.ID, map[string]any{}); err != nil {
			t.Fatal(i, err)
		}
		f.waitCallEnded(t, call)
	}
}

func ivrBrowserVersion(t *testing.T, a *App, id string) *routingFlowVersionRow {
	t.Helper()
	if _, err := a.saveRoutingDestination("project-a", id, id, "browser", map[string]any{}, true); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(routingDefinition{Entry: "desk", Nodes: []routingNode{{ID: "desk", Type: "destination", Config: map[string]any{"destination_id": id}}}})
	flow, err := a.saveRoutingFlow("project-a", "", id, "", string(data))
	if err != nil {
		t.Fatal(err)
	}
	v, problems, err := a.publishRoutingFlow("project-a", flow.ID)
	if err != nil || len(problems) > 0 {
		t.Fatal(err, problems)
	}
	return v
}

func TestIVRStaffedFallbackAndSafeExit(t *testing.T) {
	f := newCarrierSimFixture(t)
	const route = "telnyx-sip-route"
	const number = "+12025550100"
	primary := ivrBrowserVersion(t, f.app, "primary")
	desk := ivrBrowserVersion(t, f.app, "staff")
	if _, err := f.app.db().db.Exec("UPDATE inbound_routes SET flow_id=?,published_flow_version_id=? WHERE id=?", primary.FlowID, primary.ID, route); err != nil {
		t.Fatal(err)
	}
	f.safety(t, route, map[string]any{"fallback_version_id": desk.ID, "paused": true})
	for _, step := range []struct{ id, want string }{{"paused", "staff"}, {"resumed", "primary"}, {"broken", "staff"}, {"unavailable", ""}} {
		switch step.id {
		case "resumed":
			f.safety(t, route, map[string]any{"paused": false})
		case "broken":
			if _, err := f.app.db().db.Exec("UPDATE inbound_routes SET published_flow_version_id='missing' WHERE id=?", route); err != nil {
				t.Fatal(err)
			}
		case "unavailable":
			if _, err := f.app.db().db.Exec("UPDATE routing_destinations SET enabled=0 WHERE id='staff'"); err != nil {
				t.Fatal(err)
			}
		}
		call := f.inviteCountry(t, step.id, number, step.want == "")
		if call == nil {
			continue
		}
		if call.RoutingDestinationID != step.want {
			t.Fatalf("%s went to %s", step.id, call.RoutingDestinationID)
		}
		if _, err := f.handOff(t, carrierSimKindHangup, step.id, map[string]any{}); err != nil {
			t.Fatal(err)
		}
		f.waitCallEnded(t, call)
	}
}

func TestIVRNonpayableSimulation(t *testing.T) {
	f := newCarrierSimFixture(t)
	call := f.inviteCountry(t, "simulated", "+12025550100", false)
	f.answerWithCore(t, call)
	f.platform.waitFor(t, "simulated", "answer", func(r map[string]any) bool { return r["state"] == "answered" })
	if err := f.gateway.Hangup(call); err != nil {
		t.Fatal(err)
	}
	ended := f.waitCallEnded(t, call)
	check := func(p map[string]any) {
		t.Helper()
		if p["is_test"] != true || p["payable"] != false || p["payout_eligible"] != false {
			t.Fatalf("missing payout exclusion %v", p)
		}
	}
	record, _ := f.platform.record("simulated")
	check(record)
	rows, err := f.app.db().db.Query("SELECT payload_json FROM call_events WHERE call_id=?", call.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var raw string
		var p map[string]any
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		check(p)
		n++
	}
	if rows.Err() != nil || n < 2 {
		t.Fatal(n, rows.Err())
	}
	t.Setenv("APTEVA_ENVIRONMENT_ID", "")
	var publications atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { publications.Add(1); w.WriteHeader(200) }))
	defer gateway.Close()
	t.Setenv("APTEVA_GATEWAY_URL", gateway.URL)
	t.Setenv("APTEVA_APP_TOKEN", "local-test")
	for _, scope := range []string{ended.ID, ""} {
		if err := f.app.publishLifecycleEvents(f.ctx, scope); err != nil {
			t.Fatal(err)
		}
	}
	if publications.Load() != 0 {
		t.Fatal("simulation reached normal event subscribers")
	}
	check(reconciliationCallPublic(*ended))
	check(callsPublic([]callRow{*ended})[0])
	check(callsPanelPublic([]callRow{*ended})[0])
	check(callEventPublic(*ended))
	if !errors.Is(f.app.checkOutboundPlacement(ended), errTestDial) || !errors.Is(f.app.placeForwardLeg(f.ctx, ended, forwardLeg{}), errTestDial) {
		t.Fatal("test call could reach external carrier")
	}
	if callbackEligible(callRow{ID: ended.ID, Direction: "inbound", Status: "no-answer"}) {
		t.Fatal("test call entered callback pool")
	}
	if _, ok := callEventPublic(callRow{ID: newPhoneCallID()})["payable"]; ok {
		t.Fatal("live payment decision changed")
	}
}

func TestIVRSafetyAuthorizationAndInvalidFallback(t *testing.T) {
	f := newCarrierSimFixture(t)
	const id = "telnyx-sip-route"
	for _, caller := range []*sdk.Caller{{AgentID: 7}, {AppInstallID: 1}, {SubjectID: "2"}} {
		result, err := f.app.toolIVRSafety(sdk.WithCaller(context.Background(), caller), f.ctx, map[string]any{"route_id": id, "paused": true})
		if err == nil && result.(map[string]any)["isError"] != true {
			t.Fatal("unauthorized change")
		}
	}
	for _, args := range []map[string]any{{"route_id": id, "paused": "true"}, {"route_id": id, "paused": true, "fallback_version_id": "missing"}, {"route_id": "other", "paused": true}} {
		result, err := f.app.toolIVRSafety(context.Background(), f.ctx, args)
		if err == nil && result.(map[string]any)["isError"] != true {
			t.Fatal("invalid setting accepted")
		}
	}
	if f.safety(t, id, nil)["paused"] != false {
		t.Fatal("invalid request changed route")
	}
	f.safety(t, id, map[string]any{"paused": true})
	if _, err := f.app.applyRouteTransport(f.ctx, id, inboundTransportProgrammable, 0); err == nil {
		t.Fatal("transport bypassed pause")
	}
}

func TestIVRCountryHours(t *testing.T) {
	for _, c := range []struct{ zone, at, want string }{
		{"Europe/London", "2026-07-06T08:00:00Z", "partner"},
		{"America/New_York", "2026-07-06T08:00:00Z", "exit"},
		{"Europe/London", "2026-07-06T17:00:00Z", "exit"},
		{"America/New_York", "2026-07-06T17:00:00Z", "partner"},
		{"America/New_York", "2026-07-05T17:00:00Z", "exit"},
	} {
		def := routingDefinition{Entry: "hours", Nodes: []routingNode{
			{ID: "hours", Type: "schedule", Config: map[string]any{"timezone": c.zone, "days": []any{"mon"}, "start": "09:00", "end": "18:00"}, Branches: map[string]string{"open": "partner", "closed": "exit"}},
			{ID: "partner", Type: "destination", Config: map[string]any{"destination_id": "partner"}},
			{ID: "exit", Type: "hangup"},
		}}
		got := simulateRoutingDefinition(def, routingSimulationContext{At: c.at})
		if !got.Valid || got.TerminalNodeID != c.want {
			t.Fatalf("%v: %v", c, got)
		}
	}
}
