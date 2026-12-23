package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type placementTimeoutPlatform struct {
	ringTestPlatform
	hangupError error
}

func (p *placementTimeoutPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	res, err := p.ringTestPlatform.ExecuteIntegrationTool(id, tool, input)
	switch tool {
	case "dial_call":
		return nil, context.DeadlineExceeded
	case "hangup_call":
		if p.hangupError != nil {
			return nil, p.hangupError
		}
	}
	return res, err
}

// The dial request timed out, but the carrier placed the call. Its first
// events must end it: nobody here can hear the person who answers.
func TestLatePlacementAfterTimeoutIsHungUp(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	platform := &placementTimeoutPlatform{hangupError: errors.New("carrier unavailable")}
	platform.credentials = &sdk.ConnectionCredentials{Slug: "telnyx", Fields: map[string]string{"public_key": base64.StdEncoding.EncodeToString(pub)}}
	app, ctx := withTelephonyTestContext(t, platform)
	place := func(id string) {
		t.Helper()
		row := &callRow{ID: id, Direction: "outbound", CarrierSlug: "telnyx", CarrierConnectionID: 17, Status: "initiated", ProjectID: ctx.CurrentProject(), PeerKind: peerKindHuman, ThreadID: "human-" + id, PeerToken: "peer", CallbackSecret: "cb", ToNumber: "+13335550123", FromNumber: "+13335550100", PlacedAt: ringTime(time.Now())}
		carrier := &telnyxCarrier{app: app, connID: 17, fields: map[string]string{"connection_id": "app-1"}}
		if err := app.placeOutboundLeg(ctx, carrier, row, 30, 3600, nil); err == nil {
			t.Fatal("placement succeeded")
		}
	}
	send := func(id, event, sid string) int {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"id": event + sid, "event_type": event, "occurred_at": time.Now().UTC().Format(time.RFC3339Nano), "payload": map[string]any{"call_control_id": sid, "call_leg_id": "leg", "call_session_id": "sess", "direction": "outgoing"}}})
		req := httptest.NewRequest("POST", "/webhook/status/"+id+"?token=cb", strings.NewReader(string(body)))
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		req.Header.Set("Telnyx-Timestamp", stamp)
		req.Header.Set("Telnyx-Signature-Ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte(stamp+"|"), body...))))
		w := httptest.NewRecorder()
		app.handleStatusCallback(w, req)
		return w.Code
	}
	hangups := func() (out []any) {
		platform.mu.Lock()
		defer platform.mu.Unlock()
		for _, c := range platform.integrationCalls {
			if c.Tool == "hangup_call" {
				out = append(out, c.Input["call_control_id"])
			}
		}
		return out
	}
	place("late")
	if code := send("late", "call.initiated", "v3:late"); code != http.StatusServiceUnavailable {
		t.Fatalf("a failed hang-up must be retried: %d", code)
	}
	platform.hangupError = nil
	if code := send("late", "call.answered", "v3:late"); code != http.StatusNoContent {
		t.Fatalf("callback: %d", code)
	}
	if got := hangups(); len(got) != 2 || got[1] != "v3:late" {
		t.Fatalf("hang-ups %v", got)
	}
	if row, _ := app.db().findCall("late"); row.Status != "failed" || row.CarrierSID != "v3:late" {
		t.Fatalf("status=%s sid=%s", row.Status, row.CarrierSID)
	}
	// It is over: its last events change nothing.
	send("late", "call.hangup", "v3:late")
	if got := hangups(); len(got) != 2 {
		t.Fatalf("hang-ups %v", got)
	}

	// The same carrier call now belongs to a later request that wants it.
	place("first")
	if err := app.db().insertCall(callRow{ID: "second", Direction: "outbound", CarrierSlug: "telnyx", CarrierConnectionID: 17, CarrierSID: "v3:shared", Status: "in-progress", ProjectID: ctx.CurrentProject(), PeerKind: peerKindHuman, ThreadID: "human-second", ToNumber: "+13335550123", FromNumber: "+13335550100", PlacedAt: ringTime(time.Now())}); err != nil {
		t.Fatal(err)
	}
	send("first", "call.answered", "v3:shared")
	if got := hangups(); len(got) != 2 {
		t.Fatalf("a call in use was hung up: %v", got)
	}
}
