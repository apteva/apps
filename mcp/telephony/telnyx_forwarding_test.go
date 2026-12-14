package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type forwardingSetupPlatform struct {
	*answerPlatform
	mu                         sync.Mutex
	application                map[string]any
	creates                    int
	lost, hidden, wrongProfile bool
	private                    ed25519.PrivateKey
}

func (p *forwardingSetupPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != 10 {
		return nil, errors.New("wrong carrier account")
	}
	respond := func(data any) (*sdk.ExecuteResult, error) {
		raw, err := json.Marshal(map[string]any{"data": data})
		return &sdk.ExecuteResult{Success: true, Data: raw, Status: 200}, err
	}
	switch tool {
	case "list_call_control_applications":
		if p.application == nil || p.hidden {
			return respond([]any{})
		}
		return respond([]any{p.application})
	case "get_call_control_application":
		if p.application == nil || input["id"] != p.application["id"] {
			return &sdk.ExecuteResult{Status: 404}, nil
		}
		return respond(p.application)
	case "create_call_control_application":
		p.creates++
		input["id"] = "app-external"
		p.application = input
		if p.wrongProfile {
			input["outbound"] = map[string]any{"outbound_voice_profile_id": "other"}
		}
		if p.lost {
			return nil, errors.New("timeout")
		}
		return respond(input)
	case "list_phone_numbers", "list_outbound_voice_profiles":
		return p.answerPlatform.ExecuteIntegrationTool(id, tool, input)
	default:
		panic("unexpected carrier mutation: " + tool)
	}
}

func forwardingSetupFixture(t *testing.T) (*App, *sdk.AppCtx, *forwardingSetupPlatform, *routeRow) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &forwardingSetupPlatform{answerPlatform: multiCarrierPlatform(), private: key}
	p.credentialsByID[10].Fields["public_key"] = base64.StdEncoding.EncodeToString(pub)
	p.integrationResponsesByConn[10]["list_phone_numbers"] = json.RawMessage(`{"data":[{"phone_number":"+33189313431","id":"number-fr","connection_id":"sip-live"}]}`)
	a, ctx := withTelephonyTestContext(t, p)
	route := &routeRow{ID: "line", ProjectID: "project-a", CarrierSlug: "telnyx", CarrierConnectionID: 10, PhoneNumber: "+33189313431", PhoneNumberSID: "number-fr", Enabled: true, Secret: "test-secret", InboundTransport: inboundTransportSIPDirect, TransportConfig: `{"provider":"telnyx","fqdn_connection_id":"sip-live"}`}
	if err := a.db().insertRoute(*route); err != nil {
		t.Fatal(err)
	}
	return a, ctx, p, route
}

func TestTelnyxForwardSetupPreservesSIP(t *testing.T) {
	a, ctx, p, r := forwardingSetupFixture(t)
	args := map[string]any{"route_id": r.ID}
	active := testCall("live", "in-progress")
	active.CarrierConnectionID, active.CarrierSlug, active.RouteID, active.IngressPath, active.Direction = 10, "telnyx", r.ID, "sip_direct", "inbound"
	if err := a.db().insertCall(active); err != nil {
		t.Fatal(err)
	}
	// The active caller arrived before provisioning. A route snapshot must
	// stay pinned, even when the line is configured during the IVR.
	snapshot, err := json.Marshal(routingExecutionContext{Route: *r})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec(`INSERT INTO call_route_executions(id,call_id,project_id,flow_id,flow_version_id,status,context_json,started_at)
		VALUES('exec',?,?,'flow','version','selected',?,?)`, active.ID, active.ProjectID, string(snapshot), active.PlacedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := telnyxForwardConnection(r); err == nil {
		t.Fatal("missing application accepted")
	}
	if got := telnyxRouteApplicationID(r, "sip-live"); got != "" {
		t.Fatal("used the SIP assignment", got)
	}
	preview, err := a.externalForwarding(ctx, args)
	if err != nil || preview["ready"] != false || p.creates != 0 {
		t.Fatal(preview, err)
	}
	args["apply"] = true
	for range 2 {
		result, err := a.externalForwarding(ctx, args)
		if err != nil || result["application_id"] != "app-external" || result["ready"] != true {
			t.Fatal(result, err)
		}
	}
	if p.creates != 1 || forwardingProfile(p.application) != "profile-default" {
		t.Fatal(p.creates)
	}
	stored, err := a.db().findDirectSIPRouteByNumber(r.PhoneNumber)
	if err != nil || stored == nil || stored.TransportConfig != r.TransportConfig || stored.PreviousVoiceURL != "" || stored.PhoneNumberSID != r.PhoneNumberSID || stored.OutboundApplicationID != "app-external" {
		t.Fatal(stored, err)
	}
	row, err := a.db().findCall(active.ID)
	if err != nil || row.Status != active.Status || row.CarrierSID != active.CarrierSID {
		t.Fatal(row, err)
	}
	pinned, err := a.forwardRoute(row)
	if err != nil || pinned.OutboundApplicationID != "" || pinned.TransportConfig != r.TransportConfig {
		t.Fatal("active route changed", pinned, err)
	}
	nextCall := *row
	nextCall.ID = "after-setup"
	carrier, _, err := a.forwardCarrier(ctx, &nextCall, forwardSettings{}, r.PhoneNumber, "", true)
	if err != nil || carrier.(*telnyxCarrier).fields["connection_id"] != "app-external" {
		t.Fatal(err, carrier)
	}
	id, err := a.resolveTelnyxApplicationID(ctx, r.ProjectID, &sdk.BoundIntegration{ConnectionID: 10}, p.credentialsByID[10], r.PhoneNumber)
	if err != nil || id != "app-external" {
		t.Fatal(id, err)
	}
	dest := &routingDestinationRow{Kind: "pstn", ConfigJSON: `{"phone_number":"+33189313432"}`}
	if errs := a.validateForwardForRoute(r.ProjectID, dest, stored); len(errs) > 0 {
		t.Fatal(errs)
	}
	body := `{"data":{"event_type":"call.initiated","payload":{"connection_id":"app-external","call_control_id":"outbound"}}}`
	webhook := p.application["webhook_event_url"].(string)
	if !strings.HasPrefix(webhook, a.carrierCallbackBase()+"/inbound/telnyx/") {
		t.Fatal("wrong installation callback")
	}
	// The gateway removes the installation prefix before dispatch.
	req := httptest.NewRequest("POST", strings.TrimPrefix(webhook, a.carrierCallbackBase()), strings.NewReader(body))
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Telnyx-Timestamp", ts)
	req.Header.Set("Telnyx-Signature-Ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(p.private, []byte(ts+"|"+body))))
	w := httptest.NewRecorder()
	a.handleTelnyxInbound(w, req)
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestTelnyxForwardSetupRecovery(t *testing.T) {
	a, ctx, p, r := forwardingSetupFixture(t)
	args := map[string]any{"route_id": r.ID, "apply": true}
	p.lost, p.hidden = true, true
	for range 2 {
		if _, err := a.externalForwarding(ctx, args); err == nil {
			t.Fatal("unverified application activated")
		}
	}
	p.hidden = false
	if _, err := a.externalForwarding(ctx, args); err != nil || p.creates != 1 {
		t.Fatal(err, p.creates)
	}
}

func TestTelnyxForwardSetupConcurrent(t *testing.T) {
	a, ctx, p, r := forwardingSetupFixture(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := a.externalForwarding(ctx, map[string]any{"route_id": r.ID, "apply": true})
			if err != nil || result["application_id"] != "app-external" {
				t.Errorf("concurrent setup: %v, %v", result, err)
			}
		}()
	}
	wg.Wait()
	stored, err := a.db().findRoute(r.ID)
	if err != nil || stored.OutboundApplicationID != "app-external" || p.creates != 1 {
		t.Fatal(stored, err, p.creates)
	}
}

func TestTelnyxForwardSetupRefusesUnsafeChanges(t *testing.T) {
	for _, scenario := range []string{"unbound", "foreign", "disabled", "wrong-profile", "multiple", "readback"} {
		t.Run(scenario, func(t *testing.T) {
			a, ctx, p, r := forwardingSetupFixture(t)
			args := map[string]any{"route_id": r.ID, "apply": true}
			switch scenario {
			case "unbound":
				p.bindings["carrier"] = 11
			case "foreign":
				ctx = ctx.WithProject("another")
			case "disabled":
				if err := a.db().disableRoute(r.ID); err != nil {
					t.Fatal(err)
				}
			case "wrong-profile":
				args["profile_id"] = "other"
			case "multiple":
				p.integrationResponse["list_outbound_voice_profiles"] = json.RawMessage(`{"data":[{"id":"one","enabled":true},{"id":"two","enabled":true}]}`)
			case "readback":
				p.wrongProfile = true
			}
			if _, err := a.externalForwarding(ctx, args); err == nil {
				t.Fatal("unsafe setup accepted")
			}
			stored, err := a.db().findRoute(r.ID)
			if err != nil || stored.OutboundApplicationID != "" || scenario != "readback" && p.creates != 0 {
				t.Fatal(stored, err, p.creates)
			}
			if scenario == "multiple" {
				args["profile_id"] = "two"
				if _, err := a.externalForwarding(ctx, args); err != nil || forwardingProfile(p.application) != "two" {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTelnyxForwardSetupLegacy(t *testing.T) {
	for _, tc := range []struct{ name, saved, previous, dedicated, want string }{
		{"saved", "legacy", "", "", "legacy"},
		{"previous", "", "old-app", "", "old-app"},
		{"conflict", "legacy", "old-trunk", "", "legacy"},
		{"trunk", "sip-live", "old-app", "", "old-app"},
		{"dedicated", "legacy", "old-app", "separate", "separate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, ctx, p, r := forwardingSetupFixture(t)
			r.PreviousVoiceURL = `{"application_id":"` + tc.saved + `"}`
			r.TransportConfig = `{"fqdn_connection_id":"sip-live","previous_connection_id":"` + tc.previous + `"}`
			r.OutboundApplicationID = tc.dedicated
			if _, err := ctx.AppDB().Exec(`UPDATE inbound_routes SET previous_voice_url=?,transport_config=?,outbound_application_id=? WHERE id=?`, r.PreviousVoiceURL, r.TransportConfig, tc.dedicated, r.ID); err != nil {
				t.Fatal(err)
			}
			p.application = map[string]any{"id": tc.want, "active": true, "outbound": map[string]any{"outbound_voice_profile_id": "profile-default"}}
			if tc.dedicated != "" {
				p.application["webhook_event_url"] = a.inboundRouteURL(*r) + "&outbound_only=1"
			}
			if id, err := telnyxForwardConnection(r); err != nil || id != tc.want || telnyxRouteApplicationID(r, "sip-live") != id {
				t.Fatal(id, err)
			}
			result := numberAccountRequest(t, a, "external-forwarding", `{"route_id":"line","apply":true}`, 200)
			if result["ready"] != true || result["application_id"] != tc.want || p.creates != 0 {
				t.Fatal(result, p.creates)
			}
			stored, err := a.db().findRoute(r.ID)
			if err != nil || stored.OutboundApplicationID != tc.dedicated || stored.PreviousVoiceURL != r.PreviousVoiceURL || stored.TransportConfig != r.TransportConfig {
				t.Fatal(stored, err)
			}
			p.application["active"] = false
			if _, err := a.externalForwarding(ctx, map[string]any{"route_id": r.ID, "apply": true}); err == nil || !strings.Contains(err.Error(), "enable Telnyx") || p.creates != 0 {
				t.Fatal("disabled", err, p.creates)
			}
		})
	}
}

func TestTelnyxForwardSetupMissingApplication(t *testing.T) {
	a, ctx, p, r := forwardingSetupFixture(t)
	if _, err := ctx.AppDB().Exec(`UPDATE inbound_routes SET outbound_application_id='gone' WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	result := numberAccountRequest(t, a, "external-forwarding", `{"route_id":"line"}`, 200)
	if result["ready"] != false || p.creates != 0 {
		t.Fatal(result, p.creates)
	}
	result = numberAccountRequest(t, a, "external-forwarding", `{"route_id":"line","apply":true}`, 200)
	if result["ready"] != true || result["application_id"] != "app-external" || p.creates != 1 {
		t.Fatal(result, p.creates)
	}
}
