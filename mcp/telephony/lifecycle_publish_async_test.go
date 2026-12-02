package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A pick-up saves "answered" and only then connects the caller's audio. The
// platform event for that change is an HTTP round trip to the gateway, which
// on a split deployment goes through a tunnel; the caller must not hear it.
func TestCallStatusChangeDoesNotWaitForLifecycleEventDelivery(t *testing.T) {
	const gatewayDelay = 300 * time.Millisecond
	var mu sync.Mutex
	var delivered []string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Topic string `json:"topic"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		time.Sleep(gatewayDelay)
		mu.Lock()
		delivered = append(delivered, body.Topic)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	t.Setenv("APTEVA_GATEWAY_URL", gateway.URL)
	t.Setenv("APTEVA_APP_TOKEN", "local-test")
	app, ctx := withTelephonyTestContext(t, &answerPlatform{})
	call := recoveryCall(t, app, "async-publish", "telnyx")
	if _, err := ctx.AppDB().Exec(`UPDATE calls SET status = 'initiated' WHERE id = ?`, call.ID); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	for _, status := range []string{"ringing", "answered"} {
		if err := app.db().updateStatus(call.ID, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(started); took >= gatewayDelay {
		t.Fatalf("two status changes took %s; they waited for the gateway", took)
	}

	app.lifecyclePublishes.wait()
	mu.Lock()
	got := append([]string(nil), delivered...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "call.ringing" || got[1] != "call.answered" {
		t.Fatalf("delivered = %v, want [call.ringing call.answered] in order", got)
	}
	var pending int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM call_events WHERE call_id = ? AND published_at = ''`, call.ID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("%d lifecycle events left unpublished", pending)
	}
}
