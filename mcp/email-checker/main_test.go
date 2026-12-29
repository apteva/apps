package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestHTTPAndMCPUseTheSameDecision(t *testing.T) {
	previous := defaultLocalVerifier
	t.Cleanup(func() { defaultLocalVerifier = previous })
	defaultLocalVerifier = verifierForTest(&fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}}, nil)
	app := &App{}
	email := "Person+tag@EXAMPLE.org"
	resp, err := app.MCPTools()[0].HandlerCtx(context.Background(), nil, map[string]any{"email": email})
	if err != nil {
		t.Fatal(err)
	}
	want := resp.(CheckResult)
	if want.Email != "Person+tag@example.org" || !want.Routable || want.MailboxVerified || want.Verdict != "unknown" {
		t.Fatalf("unexpected domain-only result %+v", want)
	}
	form := url.Values{"email": {email}}.Encode()
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/check?"+form, nil),
		httptest.NewRequest(http.MethodPost, "/check?project_id=test&install_id=1", strings.NewReader(form)),
	} {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		app.httpCheck(w, req)
		var got CheckResult
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s mismatch: %d %s", req.Method, w.Code, w.Body.String())
		}
	}
}

func TestRejectInvalidConnectionAndCancelledChecks(t *testing.T) {
	app := &App{}
	for _, id := range []string{"0", "-5", "8.1", "abc", "99999999999999999999"} {
		req := httptest.NewRequest("GET", "/check?email=user@example.org&provider=auto&connection_id="+id, nil)
		w := httptest.NewRecorder()
		app.httpCheck(w, req)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "connection_id") {
			t.Errorf("accepted invalid id %q", id)
		}
	}
	if parseTimeoutSeconds("900") != 60*time.Second || parseTimeoutSeconds("-1") != 5*time.Second {
		t.Fatal("unbounded timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := app.MCPTools()[0].HandlerCtx(ctx, nil, map[string]any{"email": "user@example.org", "smtp": true, "provider": "auto"})
	if err != context.Canceled {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestNoProviderCreditsUsedOnLocalOrDefinitiveFailure(t *testing.T) {
	p := &providerPlatform{bindings: map[string]any{verificationProviderRole: float64(7)}, connections: map[int64]string{7: "kickbox"}}
	ctx := providerTestContext(p)
	for _, tc := range []struct{ email, provider, mx string }{
		{"person@example.org", "local", "mx.test."},
		{"person@example.org", "", "mx.test."},
		{"person@example.org", "auto", "."},
		{"person@mailinator.com", "auto", "mx.test."},
		{"person@bad_domain.org", "kickbox", "mx.test."},
	} {
		v := verifierForTest(&fakeResolver{mxs: []*net.MX{{Host: tc.mx}}}, nil)
		got, err := v.runCheck(context.Background(), ctx, tc.email, CheckOptions{Provider: tc.provider})
		if err != nil || p.calledID != 0 || got.MailboxVerified || (got.Provider != nil && got.Provider.Checked) {
			t.Fatalf("unexpected verification %+v, %v", got, err)
		}
	}
}

func TestProviderErrorIsNotEvidenceAboutMailbox(t *testing.T) {
	for _, tc := range []struct {
		data   string
		status int
		want   string
	}{
		{`{"email":"different@example.org","result":"deliverable"}`, 200, "review"},
		{`{"data":{"error":"failure", "result":"deliverable"}}`, 200, "review"},
		{`{"success":false,"result":"deliverable"}`, 200, "review"},
		{`{"result":"deliverable"}`, 429, "retry"},
		{`{"result":"undeliverable"}`, 503, "retry"},
		{`{}`, 200, "review"},
		{`not json`, 200, "review"},
	} {
		p := &providerPlatform{bindings: map[string]any{verificationProviderRole: float64(7)}, connections: map[int64]string{7: "kickbox"}, response: &sdk.ExecuteResult{Success: true, Status: tc.status, Data: json.RawMessage(tc.data)}}
		v := verifierForTest(&fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}}, nil)
		got, err := v.runCheck(context.Background(), providerTestContext(p), "user@example.org", CheckOptions{Provider: "auto"})
		if err != nil || !got.Routable || got.Valid || got.Provider == nil || got.Provider.Error == "" || got.MailboxVerified || got.Verdict != "unknown" || got.Recommendation != tc.want {
			t.Fatalf("unexpected result %+v, %v", got, err)
		}
	}
}

func TestFallbackHTTPAndMCP(t *testing.T) {
	old := defaultLocalVerifier
	t.Cleanup(func() { defaultLocalVerifier = old })
	defaultLocalVerifier = verifierForTest(&fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}}, func(context.Context, string, string, time.Duration) SMTPAttempt {
		return SMTPAttempt{Status: "ok", Code: 250}
	})
	p := &providerPlatform{bindings: map[string]any{verificationProviderRole: float64(7)}, connections: map[int64]string{7: "kickbox"}}
	ctx := providerTestContext(p)
	app := &App{}
	if err := app.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		mode, provider string
		smtp, valid    bool
	}{
		{"fallback", "auto", true, true}, {"unexpected", "auto", true, false}, {"fallback", "local", true, false}, {"fallback", "auto", false, false}, {"", "auto", true, false},
	} {
		args := map[string]any{"email": "user@example.org", "smtp": test.smtp, "provider": test.provider, "provider_mode": test.mode}
		reply, err := app.MCPTools()[0].HandlerCtx(context.Background(), ctx, args)
		if (err == nil) != test.valid {
			t.Fatalf("unexpected MCP outcome for %+v: %v", test, err)
		}
		form := url.Values{"email": {"user@example.org"}, "provider": {test.provider}, "provider_mode": {test.mode}}
		if test.smtp {
			form.Set("smtp", "true")
		}
		req := httptest.NewRequest(http.MethodPost, "/check", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		app.httpCheck(w, req)
		if p.calls != 0 {
			t.Fatal("unwanted paid provider call")
		}
		if !test.valid {
			if w.Code != http.StatusBadRequest {
				t.Fatalf("invalid mode was accepted: %s", w.Body)
			}
			continue
		}
		var got CheckResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, reply) || got.Provider == nil || got.Provider.Reason != "fallback_not_needed" {
			t.Fatalf("inconsistent results: %s", w.Body)
		}
	}
}
