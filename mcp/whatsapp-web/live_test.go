package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// TestLiveConnectOutlivesRequest talks to the real WhatsApp servers, so it
// only runs with WHATSAPP_WEB_LIVE=1. It calls the panel's /connect route,
// cancels the request context the way a finished HTTP response does, and
// checks that QR codes still arrive and rotate. In 0.1.0 the socket and the
// QR feed died with the request context.
func TestLiveConnectOutlivesRequest(t *testing.T) {
	if os.Getenv("WHATSAPP_WEB_LIVE") != "1" {
		t.Skip("set WHATSAPP_WEB_LIVE=1 to run against WhatsApp")
	}
	app, _, _ := newTestApp(t)
	_, container := newTestClient(t, nil)
	app.container = container
	t.Cleanup(func() { app.disconnect() })

	reqCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/connect", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	app.handleConnect(rec, req)
	cancel() // the response has been written
	if rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(90 * time.Second)
	first := 0
	for time.Now().Before(deadline) {
		acc := app.accountSnapshot()
		if acc.Status == statusError {
			t.Fatalf("connect failed: %s", acc.LastError)
		}
		if acc.HasQR && first == 0 {
			first = acc.QRVersion
			t.Logf("first QR after request ended (version %d)", first)
		}
		if first > 0 && acc.QRVersion > first && acc.HasQR {
			t.Logf("QR rotated to version %d; connection still alive", acc.QRVersion)
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("no QR rotation within 90s; last state %+v", app.accountSnapshot())
}
