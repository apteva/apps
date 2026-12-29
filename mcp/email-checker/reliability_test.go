package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestInvalidMailboxNeverReachesDNS(t *testing.T) {
	for _, email := range []string{
		"a@under_score.com", "a@-example.org", "a@host-.org", "a@localhost", "a@127.0.0.1",
		"a@host.123", "a@" + strings.Repeat("x", 64) + ".org", strings.Repeat("x", 65) + "@example.org",
		"a@" + strings.Repeat("abcd.", 50) + "org",
	} {
		resolver := &fakeResolver{mxs: []*net.MX{{Host: "mx.example.org."}}}
		got := verifierForTest(resolver, nil).check(context.Background(), email, false, time.Second)
		if resolver.mxCalls > 0 || got.SyntaxOK || got.Valid || got.Verdict != "undeliverable" {
			t.Errorf("%q accepted as %q", email, got.Email)
		}
	}
}

func TestInternationalDomainsAndQuotedLocal(t *testing.T) {
	for email, want := range map[string]string{
		"User+tag@BÜCHER.example":  "User+tag@xn--bcher-kva.example",
		`"first last"@Example.org`: `"first last"@example.org`,
	} {
		resolver := &fakeResolver{mxs: []*net.MX{{Host: "mx.example.org."}}}
		got := verifierForTest(resolver, nil).check(context.Background(), email, false, time.Second)
		if got.Email != want || !got.SyntaxOK {
			t.Errorf("got %q, want %q", got.Email, want)
		}
	}
}

func TestProviderContradictions(t *testing.T) {
	for _, tc := range []struct {
		slug                    string
		data                    map[string]any
		verdict, recommendation string
	}{
		{"kickbox", map[string]any{"result": "deliverable", "did_you_mean": false}, "deliverable", "send"},
		{"millionverifier", map[string]any{"result": "error"}, "unknown", "review"},
		{"zerobounce", map[string]any{"status": "catch-all"}, "unknown", "allow"},
		{"hunter", map[string]any{"data": map[string]any{"status": "accept_all"}}, "unknown", "allow"},
		{"kickbox", map[string]any{"result": "deliverable", "accept_all": true}, "unknown", "allow"},
		{"bouncer", map[string]any{"status": "deliverable", "domain": map[string]any{"disposable": "yes"}}, "risky", "do_not_send"},
		{"neverbounce", map[string]any{"result": "valid", "flags": []any{"disposable_email"}}, "risky", "do_not_send"},
		{"kickbox", map[string]any{"result": "risky", "accept_all": true, "reason": "low_quality"}, "risky", "review"},
	} {
		got := normalizeProviderResponse(tc.slug, tc.data, 1)
		if got.Verdict != tc.verdict || got.Recommendation != tc.recommendation {
			t.Errorf("%s: got %s/%s want %s/%s", tc.slug, got.Verdict, got.Recommendation, tc.verdict, tc.recommendation)
		}
	}
}

func TestRuntimeAdvertisesPanel(t *testing.T) {
	m := (&App{}).Manifest()
	if len(m.Provides.UIPanels) != 1 || m.Provides.UIPanels[0].Entry != "/ui/EmailCheckerPanel.mjs" {
		t.Error("missing Email Checker panel")
	}
}

func TestOnlyUseResolvedPublicMXHosts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ip        string
		lookupErr error
		want      string
	}{
		{"dangling MX", "", &net.DNSError{IsNotFound: true}, "no_mail_server"},
		{"transient MX lookup", "", context.DeadlineExceeded, "dns_error"},
		{"loopback", "127.0.0.1", nil, "dns_error"},
		{"private IPv6", "fd00::1", nil, "dns_error"},
		{"link-local", "169.254.169.254", nil, "dns_error"},
		{"shared network", "100.64.10.1", nil, "dns_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}, byHost: map[string][]net.IPAddr{"example.test.": {{IP: net.ParseIP("192.0.2.1")}}}, errByHost: map[string]error{"mx.test.": tc.lookupErr}}
			if tc.ip != "" {
				r.byHost["mx.test."] = []net.IPAddr{{IP: net.ParseIP(tc.ip)}}
			}
			got := verifierForTest(r, nil).check(context.Background(), "a@example.test", true, time.Second)
			if got.DomainStatus != tc.want || got.Valid || got.Routable || got.SMTP.Checked || r.ipCalls != 1 {
				t.Errorf("unexpected result %+v", got)
			}
		})
	}
}

func TestPartialDNSFailureCannotConfirmRejection(t *testing.T) {
	r := &fakeResolver{mxs: []*net.MX{{Host: "one.test."}, {Host: "two.test."}},
		byHost:    map[string][]net.IPAddr{"one.test.": {{IP: net.ParseIP("2001:db8::1")}}},
		errByHost: map[string]error{"two.test.": context.DeadlineExceeded}}
	v := verifierForTest(r, func(_ context.Context, _, _ string, _ time.Duration) SMTPAttempt {
		return SMTPAttempt{Status: "reject", Code: 550}
	})
	got := v.check(context.Background(), "a@example.test", true, time.Second)
	if !got.Routable || got.Verdict != "unknown" || got.Recommendation != "retry" || got.MailboxVerified || *got.SMTP.Informative {
		t.Fatalf("overstated partial result: %+v", got)
	}
}

func TestMXDisagreementRequiresReview(t *testing.T) {
	r := &fakeResolver{mxs: []*net.MX{{Host: "one.test."}, {Host: "two.test."}}}
	v := verifierForTest(r, func(_ context.Context, mx, email string, _ time.Duration) SMTPAttempt {
		if mx == "two.test" && email == "a@example.test" {
			return SMTPAttempt{Status: "ok", Code: 250}
		}
		return SMTPAttempt{Status: "reject", Code: 550}
	})
	got := v.check(context.Background(), "a@example.test", true, time.Second)
	if got.MailboxVerified || got.Valid || got.MailboxStatus != "conflict" || got.Recommendation != "review" || got.Verdict != "unknown" {
		t.Fatalf("overstated mixed result: %+v", got)
	}
}

func TestSlowPrimaryLeavesTimeForBackupAndControl(t *testing.T) {
	r := &fakeResolver{mxs: []*net.MX{{Host: "a.test."}, {Host: "b.test."}}}
	v := verifierForTest(r, func(ctx context.Context, mx, email string, _ time.Duration) SMTPAttempt {
		if mx == "a.test" {
			<-ctx.Done()
			return SMTPAttempt{Status: "timeout"}
		}
		if ctx.Err() != nil {
			t.Fatal("no time reserved for backup")
		}
		if email == "a@example.test" {
			return SMTPAttempt{Status: "ok", Code: 250}
		}
		return SMTPAttempt{Status: "reject", Code: 550}
	})
	got := v.check(context.Background(), "a@example.test", true, 300*time.Millisecond)
	if !got.MailboxVerified || got.SMTP.MX != "b.test" || got.SMTP.Retryable {
		t.Fatalf("backup failed: %+v", got)
	}
}

func TestSMTPUsesOneSessionAndPinnedAddress(t *testing.T) {
	route := mailRoute{host: "mx.example.org", ips: []net.IP{net.ParseIP("192.0.2.15")}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dialed := 0
	serverDone := make(chan error, 1)
	dial := func(_ context.Context, address string, _ time.Duration) (net.Conn, error) {
		dialed++
		if address != "192.0.2.15:25" {
			t.Fatalf("unexpected dial: %s", address)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			if _, err := io.WriteString(server, "220 mx.example.org ready\r\n"); err != nil {
				serverDone <- err
				return
			}
			for _, step := range [][2]string{
				{"EHLO ", "250 hello"},
				{"MAIL FROM:", "250 OK"},
				{"RCPT TO:<a@example.org>", "250 2.1.5 OK"},
				{"RCPT TO:<control@example.org>", "550 5.1.1 user unknown"},
				{"QUIT", "221 Bye"},
			} {
				line, err := reader.ReadString('\n')
				if err != nil {
					serverDone <- err
					return
				}
				if !strings.HasPrefix(line, step[0]) {
					serverDone <- fmt.Errorf("unexpected SMTP line %q", line)
					return
				}
				if _, err := io.WriteString(server, step[1]+"\r\n"); err != nil {
					serverDone <- err
					return
				}
			}
			serverDone <- nil
		}()
		return client, nil
	}
	got, control := probeSMTPHostWithDial(ctx, route, "a@example.org", "control@example.org", dial)
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if dialed != 1 || got.Status != "ok" || got.EnhancedCode != "2.1.5" || control == nil || control.Status != "reject" || control.EnhancedCode != "5.1.1" {
		t.Fatalf("bad SMTP result %+v / %+v", got, control)
	}
}

func TestCancelInterruptsSMTPGreeting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	done := make(chan struct{})
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		defer close(done)
		probeSMTPHostWithDial(ctx, mailRoute{host: "mx.test", ips: []net.IP{net.ParseIP("192.0.2.9")}}, "a@example.org", "", func(context.Context, string, time.Duration) (net.Conn, error) {
			close(started)
			return client, nil
		})
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled check waited for the SMTP deadline")
	}
}

func TestProviderCannotEraseIndependentEvidence(t *testing.T) {
	for _, tc := range []struct {
		local, provider, want string
		positive              bool
	}{
		{"verified", "error", "verified", true},
		{"rejected", "error", "rejected", false},
		{"verified", "undeliverable", "conflict", false},
		{"rejected", "deliverable", "conflict", false},
		{"catch_all", "deliverable", "catch_all", false},
		{"typo", "deliverable", "possible_typo", false},
		{"not_checked", "error", "provider_unverified", false},
		{"not_checked", "deliverable", "verified", true},
	} {
		t.Run(tc.local+"-"+tc.provider, func(t *testing.T) {
			r := &fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}}
			v := verifierForTest(r, func(_ context.Context, _, email string, _ time.Duration) SMTPAttempt {
				if tc.local == "rejected" || (tc.local != "catch_all" && strings.HasPrefix(email, "apteva-check-")) {
					return SMTPAttempt{Status: "reject", Code: 550}
				}
				return SMTPAttempt{Status: "ok", Code: 250}
			})
			email := "user@example.org"
			if tc.local == "typo" {
				email = "user@gamil.com"
			}
			data, _ := json.Marshal(map[string]string{"result": tc.provider})
			platform := &providerPlatform{bindings: map[string]any{verificationProviderRole: float64(8)}, connections: map[int64]string{8: "kickbox"}, response: &sdk.ExecuteResult{Success: true, Status: 200, Data: data}}
			got, err := v.runCheck(context.Background(), providerTestContext(platform), email, CheckOptions{SMTP: tc.local != "not_checked", Provider: "auto"})
			if err != nil || got.Provider == nil || !got.Provider.Checked || got.MailboxStatus != tc.want || got.MailboxVerified != tc.positive || (got.Recommendation == "send") != tc.positive {
				t.Fatalf("unexpected decision %+v %v", got, err)
			}
			if tc.local == "typo" && (got.Valid || got.Verdict != "risky" || got.Recommendation != "review") {
				t.Error("typo lost")
			}
		})
	}
}
