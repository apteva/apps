package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventStreamsAreSharedBetweenUsers(t *testing.T) {
	app, _ := adviserDialFixture(t)
	bob, boss := phoneTestIdentity("bob"), phoneTestIdentity("boss")
	var leave []func()
	for range callUserStreamLimit {
		done, ok := app.userStreams.enter("project-a", bob)
		if !ok {
			t.Fatal("refused below the limit")
		}
		leave = append(leave, done)
	}
	if w := phoneTestRequest(app, &bob, "GET", "/calls/events", nil); w.Code != 503 {
		t.Fatalf("stream over the user's limit: %d %s", w.Code, w.Body)
	}
	done, ok := app.userStreams.enter("project-a", boss)
	if !ok {
		t.Fatal("another user was refused")
	}
	done()
	for _, done := range leave {
		done()
	}
	if len(app.userStreams.open) != 0 {
		t.Fatalf("closed streams still count: %v", app.userStreams.open)
	}
}

// sessionLookupFixture is a slow identity provider that knows sessions
// starting with "Bearer real-".
func sessionLookupFixture(t *testing.T) (request func(bearer string) int, lookups, peak *atomic.Int32) {
	t.Helper()
	softphoneTestCtx(t)
	app := &App{installID: 42}
	policy := phoneTestPolicy(t, app)
	lookups, peak = &atomic.Int32{}, &atomic.Int32{}
	var now atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		n := now.Add(1)
		defer now.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		time.Sleep(100 * time.Millisecond)
		if len(r.Header.Get("Authorization")) < 12 || r.Header.Get("Authorization")[:12] != "Bearer real-" {
			http.Error(w, "invalid", 401)
			return
		}
		writeJSON(w, map[string]any{"user": map[string]any{"id": "alice", "organization_id": "org-1", "project_id": "project-a"}})
	}))
	t.Cleanup(provider.Close)
	t.Setenv("APTEVA_GATEWAY_URL", provider.URL)
	policy.Providers = []phoneAuthProvider{{ID: "login", IssuerApp: "auth", IssuerInstallID: "11", URL: provider.URL, Format: "apteva-auth", Actions: []string{"call.read"}}}
	if w := phoneTestRequest(app, nil, "PUT", "/access/policy", policy); w.Code != 200 {
		t.Fatal(w.Body)
	}
	return func(bearer string) int {
		r := httptest.NewRequest("GET", "/user/calls?auth_provider=login", nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		app.handleApplicationSession(w, r)
		return w.Code
	}, lookups, peak
}

func TestFakeSessionsDoNotFloodTheProviderOrLockOutUsers(t *testing.T) {
	request, lookups, peak := sessionLookupFixture(t)
	if code := request("real-session-0001"); code != 200 {
		t.Fatalf("sign-in: %d", code)
	}
	var wg sync.WaitGroup
	for i := range 400 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := request(fmt.Sprintf("fake-session-%04d", i)); code != 401 {
				t.Errorf("fake session: %d", code)
			}
		}()
	}
	for wait := time.Now().Add(3 * time.Second); lookups.Load() < 50 && time.Now().Before(wait); {
		time.Sleep(time.Millisecond)
	}
	begun := time.Now()
	if code := request("real-session-0001"); code != 200 || time.Since(begun) > 2*time.Second {
		t.Errorf("known user during the flood: %d after %s", code, time.Since(begun))
	}
	if code := request("real-session-0002"); code != 200 {
		t.Errorf("new user during the flood: %d", code)
	}
	wg.Wait()
	if n := peak.Load(); n > sessionLookupLimit+1 { // and the known user's
		t.Errorf("%d lookups at once", n)
	}
}

func TestRejectedSessionIsRememberedBriefly(t *testing.T) {
	request, lookups, _ := sessionLookupFixture(t)
	for range 20 {
		if code := request("fake-session-0001"); code != 401 {
			t.Fatalf("fake session: %d", code)
		}
	}
	if n := lookups.Load(); n != 1 {
		t.Fatalf("%d lookups for one rejected session", n)
	}
	for range 3 { // an accepted session is checked every time
		if code := request("real-session-0001"); code != 200 {
			t.Fatalf("real session: %d", code)
		}
	}
	if n := lookups.Load(); n != 4 {
		t.Fatalf("%d lookups, want 4", n)
	}
	var s sessionLookups
	key := sessionKey{1}
	s.rejected = map[sessionKey]time.Time{key: time.Now().Add(-time.Millisecond)}
	if _, rejected, err := s.begin(context.Background(), key, ""); rejected || err != nil {
		t.Fatalf("rejected for longer than %s: %v", sessionRejectedFor, err)
	}
	for i := range sessionRememberedAt + 100 {
		s.refused(sessionKey{2, byte(i), byte(i >> 8)})
	}
	if len(s.rejected) > sessionRememberedAt {
		t.Fatalf("%d sessions remembered", len(s.rejected))
	}
}

func TestSessionLookupsKeepPlacesForOtherAddresses(t *testing.T) {
	var s sessionLookups
	for i := range sessionLookupClient {
		if _, _, err := s.begin(context.Background(), sessionKey{1, byte(i)}, "203.0.113.1"); err != nil {
			t.Fatal(err)
		}
	}
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := s.begin(short, sessionKey{2}, "203.0.113.1"); err == nil {
		t.Fatal("one address has no limit")
	}
	done, _, err := s.begin(context.Background(), sessionKey{3}, "203.0.113.2")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if len(s.clients) != 1 || s.clients["203.0.113.1"].users != sessionLookupClient {
		t.Fatalf("addresses still tracked: %v", s.clients)
	}
}
