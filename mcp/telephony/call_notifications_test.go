package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func notificationServer(t *testing.T, a *App) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range a.HTTPRoutes() {
		mux.HandleFunc(route.Pattern, route.Handler)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}
func readNotificationStream(t *testing.T, response *http.Response) <-chan string {
	t.Helper()
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream status %d", response.StatusCode)
	}
	events := make(chan string, 16)
	go func() {
		defer close(events)
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data: ") {
				events <- strings.TrimPrefix(scanner.Text(), "data: ")
			}
		}
	}()
	return events
}
func delegatedNotificationRequest(url string, identity phoneIdentity) *http.Request {
	r, _ := http.NewRequest("GET", url, nil)
	r.Header.Set("X-Apteva-Project-ID", "project-a")
	r.Header.Set("X-Apteva-Issuer-App", identity.IssuerApp)
	r.Header.Set("X-Apteva-Issuer-Install-ID", identity.IssuerInstallID)
	r.Header.Set("X-Apteva-Subject-Type", identity.SubjectType)
	r.Header.Set("X-Apteva-Subject-ID", identity.SubjectID)
	r.Header.Set("X-Apteva-Organization-ID", identity.OrganizationID)
	r.Header.Set("X-Apteva-Scopes", `[{"type":"app_user","app":"telephony","actions":["call.read"]}]`)
	return r
}
func TestCallNotificationsFilterOtherUsersAndRevoke(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	policy := phoneTestPolicy(t, a)
	server := notificationServer(t, a)
	req := delegatedNotificationRequest(server.URL+"/calls/events", phoneTestIdentity("alice"))
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	events := readNotificationStream(t, resp)
	receiveSoon(t, events)
	other := testCall("other-user-call", "pending")
	other.Direction = "inbound"
	other.ProjectID = "project-a"
	other.PeerKind = peerKindHuman
	other.RoutingDestinationID = "support"
	if e = a.db().insertCall(other); e != nil {
		t.Fatal(e)
	}
	a.callChanges.notify("project-a")
	select {
	case event := <-events:
		t.Fatalf("other user's call leaked a notification: %s", event)
	case <-time.After(50 * time.Millisecond):
	}
	phoneTestCall(t, a, "own-call", "pending")
	a.callChanges.notify("project-a")
	event := receiveSoon(t, events)
	var changed map[string]string
	if json.Unmarshal([]byte(event), &changed) != nil || changed["type"] != "calls.changed" || len(changed["state"]) != 64 || len(changed) != 2 || strings.Contains(event, "own-call") {
		t.Fatal(event)
	}
	for i := range policy.Users {
		if policy.Users[i].Identity.SubjectID == "alice" {
			policy.Users[i].Enabled = false
		}
	}
	raw, _ := json.Marshal(policy)
	_, _ = a.db().db.Exec(`UPDATE telephony_access_policies SET policy_json=? WHERE project_id='project-a'`, string(raw))
	a.callChanges.notify("project-a")
	if event := receiveSoon(t, events); event != `{"type":"access.revoked"}` {
		t.Fatal(event)
	}
}
func TestCallNotificationsOnlineSessionRevocationAndProjectIsolation(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	policy := phoneTestPolicy(t, a)
	var revoked atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if revoked.Load() {
			http.Error(w, "revoked", 401)
			return
		}
		writeJSON(w, map[string]any{"user": map[string]any{"id": "alice", "organization_id": "org-1", "project_id": "project-a"}})
	}))
	defer provider.Close()
	// Provider URLs must be public HTTPS or the gateway origin; the test provider
	// stands in for the gateway-proxied Auth app.
	t.Setenv("APTEVA_GATEWAY_URL", provider.URL)
	policy.Providers = []phoneAuthProvider{{ID: "auth", IssuerApp: "auth", IssuerInstallID: "11", Format: "apteva-auth", URL: provider.URL, Actions: []string{"call.read"}}}
	if result := phoneTestRequest(a, nil, "PUT", "/access/policy", policy); result.Code != 200 {
		t.Fatal(result.Body)
	}
	server := notificationServer(t, a)
	req, _ := http.NewRequest("GET", server.URL+"/user/calls/events?auth_provider=auth", nil)
	req.Header.Set("Authorization", "Bearer valid-test-session")
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	events := readNotificationStream(t, resp)
	receiveSoon(t, events)
	a.callChanges.notify("other-project")
	select {
	case e := <-events:
		t.Fatal(e)
	case <-time.After(30 * time.Millisecond):
	}
	revoked.Store(true)
	a.callChanges.notify("project-a")
	if event := receiveSoon(t, events); event != `{"type":"access.revoked"}` {
		t.Fatal(event)
	}
	forged := delegatedNotificationRequest(server.URL+"/user/calls/events?auth_provider=auth", phoneTestIdentity("boss"))
	response, e := http.DefaultClient.Do(forged)
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatalf("missing session accepted: %d", response.StatusCode)
	}
}
func TestNotificationHubIsBoundedAndCancelable(t *testing.T) {
	var hub callChangeHub
	var closes []func()
	for range callProjectStreamLimit {
		_, close, e := hub.subscribe("p")
		if e != nil {
			t.Fatal(e)
		}
		closes = append(closes, close)
	}
	if _, _, e := hub.subscribe("p"); e == nil {
		t.Fatal("unbounded project subscribers")
	}
	for _, close := range closes {
		close()
		close()
	}
	if hub.count != 0 {
		t.Fatal("subscriber leak")
	}
	ch, close, e := hub.subscribe("p")
	if e != nil {
		t.Fatal(e)
	}
	defer close()
	for range 10000 {
		hub.notify("p")
	}
	if len(ch) != 1 {
		t.Fatal("notification burst not coalesced")
	}
}
func TestNotificationDisconnectCleansSubscription(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	phoneTestPolicy(t, a)
	server := notificationServer(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	req := delegatedNotificationRequest(server.URL+"/calls/events", phoneTestIdentity("alice")).WithContext(ctx)
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	events := readNotificationStream(t, resp)
	receiveSoon(t, events)
	cancel()
	resp.Body.Close()
	until := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(until) {
		a.callChanges.mu.Lock()
		count := a.callChanges.count
		a.callChanges.mu.Unlock()
		if count == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("disconnected subscriber retained")
}

func TestCallNotificationsAskAuthOnlyWhenNeeded(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	policy := phoneTestPolicy(t, a)
	var requests, answer atomic.Int32
	answer.Store(200)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if code := int(answer.Load()); code != 200 {
			http.Error(w, "not now", code)
			return
		}
		writeJSON(w, map[string]any{"user": map[string]any{"id": "alice", "organization_id": "org-1", "project_id": "project-a"}})
	}))
	defer provider.Close()
	t.Setenv("APTEVA_GATEWAY_URL", provider.URL)
	policy.Providers = []phoneAuthProvider{{ID: "auth", IssuerApp: "auth", IssuerInstallID: "11", Format: "apteva-auth", URL: provider.URL, Actions: []string{"call.read"}}}
	if result := phoneTestRequest(a, nil, "PUT", "/access/policy", policy); result.Code != 200 {
		t.Fatal(result.Body)
	}
	server := notificationServer(t, a)
	req, _ := http.NewRequest("GET", server.URL+"/user/calls/events?auth_provider=auth", nil)
	req.Header.Set("Authorization", "Bearer valid-test-session")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := readNotificationStream(t, resp)
	receiveSoon(t, events)
	next := func(wait time.Duration) string {
		t.Helper()
		deadline := time.After(wait)
		for {
			select {
			case event, open := <-events:
				if !open {
					return "closed"
				}
				if event != `{"type":"heartbeat"}` {
					return event
				}
			case <-deadline:
				return ""
			}
		}
	}

	// Another adviser's calls: nothing to send, so nothing to ask.
	phoneTestCall(t, a, "other", "in-progress")
	callReadExec(t, a, `UPDATE calls SET routing_destination_id='support' WHERE id='other'`)
	before, started := requests.Load(), time.Now()
	for i := range 20 {
		callReadExec(t, a, `UPDATE calls SET hold_state=? WHERE id='other'`, map[bool]string{true: "held", false: "active"}[i%2 == 0])
		a.callChanges.notify("project-a")
		if event := next(30 * time.Millisecond); event != "" {
			t.Fatal("other user's call sent", event)
		}
	}
	// The first change after opening, and any heartbeat, verify the session.
	if asked, allowed := requests.Load()-before, 1+int32(time.Since(started)/callStreamHeartbeat)+1; asked > allowed {
		t.Fatalf("%d Auth requests for changes with nothing to send, allowed %d", asked, allowed)
	}

	// The user's own call is sent only after Auth has confirmed the session.
	before = requests.Load()
	phoneTestCall(t, a, "own", "pending")
	a.callChanges.notify("project-a")
	if event := next(2 * time.Second); !strings.Contains(event, "calls.changed") || requests.Load() == before {
		t.Fatal(event, requests.Load()-before)
	}

	// Auth is down: say nothing, keep the stream, deliver when it is back.
	for _, code := range []int32{503, 502, 429} {
		answer.Store(code)
		callReadExec(t, a, `UPDATE calls SET hold_state=? WHERE id='own'`, "state-"+http.StatusText(int(code)))
		a.callChanges.notify("project-a")
		if event := next(300 * time.Millisecond); event != "" {
			t.Fatalf("sent %q while access could not be checked", event)
		}
		answer.Store(200)
		if event := next(3 * callStreamRecheck); !strings.Contains(event, "calls.changed") {
			t.Fatalf("change lost after a temporary failure: %q", event)
		}
	}

	// Access ended with nothing to send: the heartbeat finds out.
	answer.Store(401)
	a.callChanges.notify("project-a")
	if event := next(callStreamHeartbeat + time.Second); event != `{"type":"access.revoked"}` {
		t.Fatal(event)
	}
	if event := next(time.Second); event != "closed" {
		t.Fatal("stream continued after access ended", event)
	}
}

func TestCallNotificationsRevokedUserGetsNoChange(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	policy := phoneTestPolicy(t, a)
	server := notificationServer(t, a)
	resp, err := http.DefaultClient.Do(delegatedNotificationRequest(server.URL+"/calls/events", phoneTestIdentity("alice")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := readNotificationStream(t, resp)
	receiveSoon(t, events)
	a.callChanges.notify("project-a")
	time.Sleep(60 * time.Millisecond)
	for i := range policy.Users {
		policy.Users[i].Enabled = policy.Users[i].Identity.SubjectID != "alice"
	}
	raw, _ := json.Marshal(policy)
	callReadExec(t, a, `UPDATE telephony_access_policies SET policy_json=? WHERE project_id='project-a'`, string(raw))
	phoneTestCall(t, a, "own-call", "pending")
	a.callChanges.notify("project-a")
	if event := receiveSoon(t, events); event != `{"type":"access.revoked"}` {
		t.Fatal(event)
	}
}
