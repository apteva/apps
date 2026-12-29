package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type providerPlatform struct {
	sdk.PlatformClient
	bindings    map[string]any
	connections map[int64]string
	response    *sdk.ExecuteResult
	calls       int
	calledID    int64
	calledTool  string
	calledInput map[string]any
}

func providerTestContext(platform sdk.PlatformClient) *sdk.AppCtx {
	manifest := (&App{}).Manifest()
	return sdk.NewAppCtxForTest(&manifest, nil, nil, platform, nil)
}

func (p *providerPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{Bindings: p.bindings}, nil
}

func (p *providerPlatform) GetConnection(id int64) (*sdk.PlatformConnection, error) {
	return &sdk.PlatformConnection{ID: id, AppSlug: p.connections[id], Status: "ready"}, nil
}

func (p *providerPlatform) ExecuteIntegrationToolContext(_ context.Context, id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	p.calls++
	p.calledID = id
	p.calledTool = tool
	p.calledInput = input
	return p.response, nil
}

func TestManifestDeclaresProviderBindings(t *testing.T) {
	manifest := (&App{}).Manifest()
	hasExecute := false
	for _, permission := range manifest.Requires.Permissions {
		if permission == sdk.PermConnectionsExecute {
			hasExecute = true
		}
	}
	if !hasExecute {
		t.Fatal("manifest must declare platform.connections.execute")
	}
	if len(manifest.Requires.Integrations) != 1 {
		t.Fatalf("integration dependencies=%d, want 1", len(manifest.Requires.Integrations))
	}
	dep := manifest.Requires.Integrations[0]
	if dep.Role != verificationProviderRole || dep.Mode != "multiple" || dep.Required {
		t.Fatalf("unexpected provider dependency: %#v", dep)
	}
	want := map[string]bool{
		"zerobounce": true, "bouncer": true, "neverbounce": true,
		"kickbox": true, "millionverifier": true, "hunter": true,
	}
	for _, slug := range dep.CompatibleSlugs {
		delete(want, slug)
	}
	if len(want) != 0 {
		t.Fatalf("missing compatible providers: %#v", want)
	}
}

func TestSelectVerificationProviderUsesDefaultAndExplicitBinding(t *testing.T) {
	platform := &providerPlatform{
		bindings: map[string]any{
			verificationProviderRole: map[string]any{
				"ids":        []any{float64(7), float64(9)},
				"default_id": float64(9),
			},
		},
		connections: map[int64]string{7: "zerobounce", 9: "bouncer"},
	}
	ctx := providerTestContext(platform)

	bound, err := selectVerificationProvider(ctx, "auto", 0)
	if err != nil {
		t.Fatal(err)
	}
	if bound.ConnectionID != 9 || bound.AppSlug != "bouncer" {
		t.Fatalf("auto selected %#v, want default Bouncer connection 9", bound)
	}

	bound, err = selectVerificationProvider(ctx, "zerobounce", 0)
	if err != nil {
		t.Fatal(err)
	}
	if bound.ConnectionID != 7 {
		t.Fatalf("explicit provider selected connection %d, want 7", bound.ConnectionID)
	}
}

func TestExecuteZeroBounceNormalizesAndForwardsSafeOptions(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{
		"status":          "do_not_mail",
		"sub_status":      "disposable",
		"free_email":      false,
		"catchall_domain": false,
		"did_you_mean":    "person@example.com",
		// Provider enrichment is intentionally omitted by the normalized result.
		"firstname": "Private",
		"city":      "Private City",
	})
	platform := &providerPlatform{
		response: &sdk.ExecuteResult{Success: true, Status: 200, Data: payload},
	}
	ctx := providerTestContext(platform)
	result := executeVerificationProvider(context.Background(), ctx, &sdk.BoundIntegration{
		ConnectionID: 42,
		AppSlug:      "zerobounce",
	}, "person@example.com", CheckOptions{
		Timeout:   8 * time.Second,
		IPAddress: "203.0.113.10",
	})

	if platform.calledID != 42 || platform.calledTool != "validate" {
		t.Fatalf("called connection/tool=%d/%q", platform.calledID, platform.calledTool)
	}
	if platform.calledInput["timeout"] != 8 || platform.calledInput["ip_address"] != "203.0.113.10" {
		t.Fatalf("unexpected provider input: %#v", platform.calledInput)
	}
	if result.Verdict != "risky" || result.Recommendation != "do_not_send" || result.Status != "do_not_mail" {
		t.Fatalf("unexpected normalized result: %#v", result)
	}
	if result.Disposable == nil || !*result.Disposable || result.SuggestedEmail != "person@example.com" {
		t.Fatalf("missing normalized signals: %#v", result)
	}
}

func TestNormalizeProviderResponses(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		payload   map[string]any
		verdict   string
		recommend string
		status    string
	}{
		{
			name: "Bouncer deliverable", provider: "bouncer",
			payload: map[string]any{
				"status": "deliverable", "reason": "accepted_email", "score": float64(99),
				"domain":  map[string]any{"acceptAll": "no", "disposable": "no", "free": "no"},
				"account": map[string]any{"role": "no"},
			},
			verdict: "deliverable", recommend: "send", status: "deliverable",
		},
		{
			name: "NeverBounce catchall", provider: "neverbounce",
			payload: map[string]any{"result": "catchall", "flags": []any{"has_dns_mx", "accepts_all"}},
			verdict: "unknown", recommend: "allow", status: "catchall",
		},
		{
			name: "Kickbox rejected", provider: "kickbox",
			payload: map[string]any{"result": "undeliverable", "reason": "rejected_email", "sendex": 0.05},
			verdict: "undeliverable", recommend: "do_not_send", status: "undeliverable",
		},
		{
			name: "MillionVerifier disposable", provider: "millionverifier",
			payload: map[string]any{"result": "disposable", "subresult": "disposable", "role": false},
			verdict: "risky", recommend: "do_not_send", status: "disposable",
		},
		{
			name: "Hunter envelope", provider: "hunter",
			payload: map[string]any{"data": map[string]any{"status": "accept_all", "score": float64(82), "accept_all": true}},
			verdict: "unknown", recommend: "allow", status: "accept_all",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeProviderResponse(tc.provider, tc.payload, 17)
			if got.Verdict != tc.verdict || got.Recommendation != tc.recommend || got.Status != tc.status {
				t.Fatalf("normalize=%#v", got)
			}
		})
	}
}

func TestProviderCatchAllStatusRemainsAllowed(t *testing.T) {
	result := CheckResult{Valid: true, Routable: true, MailboxStatus: "not_checked", RiskLevel: "none"}
	provider := ProviderResult{Verdict: "unknown", Recommendation: "allow", CatchAll: boolPtr(true)}
	applyProviderStatus(&result, provider)
	if result.MailboxStatus != "catch_all" || result.RiskLevel != "unassessed" {
		t.Fatalf("provider catch-all was not neutral: %#v", result)
	}
}

func TestProviderCatchAllDoesNotEraseIndependentRisk(t *testing.T) {
	result := CheckResult{Valid: true, Routable: true, MailboxStatus: "not_checked", RiskLevel: "elevated"}
	provider := ProviderResult{Verdict: "unknown", Recommendation: "allow", CatchAll: boolPtr(true)}
	applyProviderStatus(&result, provider)
	if result.RiskLevel != "elevated" {
		t.Fatalf("catch-all erased independent risk: %#v", result)
	}

	normalized := normalizeProviderResponse("zerobounce", map[string]any{
		"status": "catch_all", "catchall_domain": true, "did_you_mean": "person@example.com",
	}, 17)
	if normalized.Recommendation == "allow" {
		t.Fatalf("provider suggestion was incorrectly treated as catch-all only: %#v", normalized)
	}
}

func TestProviderErrorInsideSuccessfulHTTPResponseIsNotTreatedAsAVerdict(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{"error": "Invalid API key or no credits"})
	platform := &providerPlatform{
		response: &sdk.ExecuteResult{Success: true, Status: 200, Data: payload},
	}
	ctx := providerTestContext(platform)
	result := executeVerificationProvider(context.Background(), ctx, &sdk.BoundIntegration{
		ConnectionID: 42,
		AppSlug:      "zerobounce",
	}, "person@example.com", CheckOptions{Timeout: 5 * time.Second})
	if result.Error == "" || result.Verdict != "unknown" || result.Recommendation != "review" {
		t.Fatalf("provider error was not preserved safely: %#v", result)
	}
}

func TestLocalInvalidAddressDoesNotNeedAProvider(t *testing.T) {
	result, err := defaultLocalVerifier.runCheck(context.Background(), nil, "not-an-email", CheckOptions{Provider: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Verdict != "undeliverable" || result.Recommendation != "do_not_send" {
		t.Fatalf("unexpected local decision: %#v", result)
	}
	if result.Provider == nil || result.Provider.Checked || result.Provider.Reason != "local_checks_failed" {
		t.Fatalf("expected provider credit-saving skip, got %#v", result.Provider)
	}
}

func TestFallbackOnlyCallsOnceForInconclusiveResults(t *testing.T) {
	for _, tc := range []struct {
		local, provider, want string
		calls                 int
	}{
		{"blocked", "deliverable", "verified", 1},
		{"blocked", "undeliverable", "rejected", 1},
		{"blocked", "unknown", "provider_unverified", 1},
		{"timeout", "deliverable", "verified", 1},
		{"dns_error", "deliverable", "verified", 1},
		{"unverified", "deliverable", "verified", 1},
		{"reject", "deliverable", "rejected", 0},
		{"ok", "undeliverable", "verified", 0},
		{"catch_all", "deliverable", "catch_all", 0},
		{"conflict", "deliverable", "conflict", 0},
		{"typo", "deliverable", "probe_blocked", 0},
		{"null_mx", "deliverable", "domain_unroutable", 0},
		{"disposable", "deliverable", "not_checked", 0},
	} {
		t.Run(tc.local+"-"+tc.provider, func(t *testing.T) {
			resolver := &fakeResolver{mxs: []*net.MX{{Host: "a.test."}}}
			email := "user@example.org"
			switch tc.local {
			case "null_mx":
				resolver.mxs = []*net.MX{{Host: "."}}
			case "dns_error":
				resolver.mxs = nil
				resolver.mxErr = context.DeadlineExceeded
			case "conflict":
				resolver.mxs = append(resolver.mxs, &net.MX{Host: "b.test."})
			case "disposable":
				email = "user@mailinator.com"
			case "typo":
				email = "user@gamil.com"
			}
			v := verifierForTest(resolver, func(_ context.Context, mx, addr string, _ time.Duration) SMTPAttempt {
				switch tc.local {
				case "ok", "conflict":
					if addr != email || tc.local == "conflict" && mx == "a.test" {
						return SMTPAttempt{Status: "reject", Code: 550}
					}
					return SMTPAttempt{Status: "ok", Code: 250}
				case "catch_all":
					return SMTPAttempt{Status: "ok", Code: 250}
				case "unverified":
					if addr == email {
						return SMTPAttempt{Status: "ok", Code: 250}
					}
					return SMTPAttempt{Status: "unknown", Code: 252}
				case "blocked", "typo":
					return SMTPAttempt{Status: "blocked", Code: 550, EnhancedCode: "5.7.1"}
				default:
					return SMTPAttempt{Status: tc.local}
				}
			})
			data, _ := json.Marshal(map[string]string{"result": tc.provider})
			platform := &providerPlatform{bindings: map[string]any{verificationProviderRole: float64(8)}, connections: map[int64]string{8: "kickbox"}, response: &sdk.ExecuteResult{Success: true, Status: 200, Data: data}}
			got, err := v.runCheck(context.Background(), providerTestContext(platform), email, CheckOptions{SMTP: true, Provider: "auto", ProviderMode: "fallback"})
			if err != nil || got.Provider == nil || got.Provider.Checked != (tc.calls > 0) || platform.calls != tc.calls || got.MailboxStatus != tc.want || got.MailboxVerified != (tc.want == "verified") {
				t.Fatalf("calls=%d result=%+v err=%v", platform.calls, got, err)
			}
			if tc.calls == 1 && platform.calledInput["email"] != email {
				t.Error("wrong recipient sent to provider")
			}
			if tc.local == "blocked" && (len(got.SMTP.Attempts) != 1 || got.SMTP.Attempts[0].EnhancedCode != "5.7.1") {
				t.Error("lost original block")
			}
		})
	}
}

func TestFallbackWithUnavailableBindingRetainsLocalCheck(t *testing.T) {
	v := verifierForTest(&fakeResolver{mxs: []*net.MX{{Host: "mx.test."}}}, func(context.Context, string, string, time.Duration) SMTPAttempt {
		return SMTPAttempt{Status: "blocked", Code: 550}
	})
	got, err := v.runCheck(context.Background(), nil, "me@example.org", CheckOptions{SMTP: true, Provider: "auto", ProviderMode: "fallback"})
	if err != nil || got.Provider == nil || got.Provider.Checked || got.Provider.Error == "" || got.SMTP.RcptStatus != "blocked" || got.MailboxVerified || got.Verdict != "unknown" {
		t.Fatalf("expected unverified local result %+v %v", got, err)
	}
}
