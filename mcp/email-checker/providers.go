package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const verificationProviderRole = "verification_providers"

type CheckOptions struct {
	SMTP         bool
	Timeout      time.Duration
	Provider     string
	ProviderMode string
	ConnectionID int64
	IPAddress    string
}

type ProviderResult struct {
	Checked        bool     `json:"checked"`
	Provider       string   `json:"provider"`
	ConnectionID   int64    `json:"connection_id,omitempty"`
	Verdict        string   `json:"verdict,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
	Status         string   `json:"status,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Score          *float64 `json:"score,omitempty"`
	SuggestedEmail string   `json:"suggested_email,omitempty"`
	CatchAll       *bool    `json:"catch_all,omitempty"`
	Disposable     *bool    `json:"disposable,omitempty"`
	Role           *bool    `json:"role,omitempty"`
	Free           *bool    `json:"free,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type ProviderBinding struct {
	Provider     string `json:"provider"`
	ConnectionID int64  `json:"connection_id"`
	Default      bool   `json:"default"`
}

type ProviderList struct {
	Providers []ProviderBinding `json:"providers"`
	Warning   string            `json:"warning,omitempty"`
}

type providerSpec struct {
	Tool  string
	Input func(email string, opts CheckOptions) map[string]any
}

var providerSpecs = map[string]providerSpec{
	"zerobounce": {
		Tool: "validate",
		Input: func(email string, opts CheckOptions) map[string]any {
			input := map[string]any{"email": email, "timeout": boundedSeconds(opts.Timeout, 3, 60)}
			if opts.IPAddress != "" {
				input["ip_address"] = opts.IPAddress
			}
			return input
		},
	},
	"bouncer": {
		Tool: "verify",
		Input: func(email string, opts CheckOptions) map[string]any {
			return map[string]any{"email": email, "timeout": boundedSeconds(opts.Timeout, 1, 30)}
		},
	},
	"neverbounce": {
		Tool: "single_check",
		Input: func(email string, opts CheckOptions) map[string]any {
			return map[string]any{"email": email, "timeout": boundedSeconds(opts.Timeout, 3, 60)}
		},
	},
	"kickbox": {
		Tool: "verify",
		Input: func(email string, opts CheckOptions) map[string]any {
			return map[string]any{"email": email, "timeout": boundedSeconds(opts.Timeout, 1, 30) * 1000}
		},
	},
	"millionverifier": {
		Tool: "verify",
		Input: func(email string, opts CheckOptions) map[string]any {
			return map[string]any{"email": email, "timeout": boundedSeconds(opts.Timeout, 2, 60)}
		},
	},
	"hunter": {
		Tool: "email_verifier",
		Input: func(email string, _ CheckOptions) map[string]any {
			return map[string]any{"email": email}
		},
	},
}

func (v localVerifier) runCheck(call context.Context, ctx *sdk.AppCtx, input string, opts CheckOptions) (CheckResult, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	opts.Timeout = min(opts.Timeout, 60*time.Second)
	if err := call.Err(); err != nil {
		return CheckResult{}, err
	}
	requested := strings.ToLower(strings.TrimSpace(opts.Provider))
	if _, known := providerSpecs[requested]; !known && requested != "" && requested != "local" && requested != "auto" {
		return CheckResult{}, fmt.Errorf("unsupported verification provider %q", requested)
	}
	external := requested != "" && requested != "local"
	switch opts.ProviderMode {
	case "", "always":
	case "fallback":
		if !opts.SMTP || !external {
			return CheckResult{}, fmt.Errorf("provider_mode=fallback requires smtp=true and an explicit verification provider")
		}
	default:
		return CheckResult{}, fmt.Errorf("provider_mode must be always or fallback")
	}
	result := v.check(call, input, opts.SMTP, opts.Timeout)
	if err := call.Err(); err != nil {
		return CheckResult{}, err
	}
	if !external {
		return result, nil
	}

	// Do not spend provider credits on addresses that already fail the cheap,
	// deterministic gate. A caller still gets a complete local result and an
	// explicit explanation of why no provider request was made.
	if localFailureIsDefinitive(result) {
		result.Provider = &ProviderResult{
			Checked:        false,
			Provider:       requested,
			Verdict:        result.Verdict,
			Recommendation: result.Recommendation,
			Reason:         "local_checks_failed",
		}
		return result, nil
	}

	if opts.ProviderMode == "fallback" && !needsProviderFallback(result) {
		result.Provider = &ProviderResult{Provider: requested, Reason: "fallback_not_needed"}
		return result, nil
	}
	bound, err := selectVerificationProvider(ctx, requested, opts.ConnectionID)
	if err != nil {
		if opts.ProviderMode != "fallback" {
			return result, err
		}
		// Preserve the local diagnosis even if the configured binding has gone away.
		mergeProvider(&result, ProviderResult{Provider: requested, Error: err.Error(), Verdict: "unknown", Recommendation: "review"})
		return result, nil
	}
	if err := call.Err(); err != nil {
		return result, err
	}
	providerResult := executeVerificationProvider(call, ctx, bound, result.Email, opts)
	if err := call.Err(); err != nil {
		return result, err
	}
	mergeProvider(&result, providerResult)
	return result, nil
}

// Only escalate transient or inconclusive checks. A catch-all, independent
// risk or disagreement between MX hosts requires a separate decision.
func needsProviderFallback(r CheckResult) bool {
	if r.Verdict != "unknown" || r.RiskLevel == "elevated" {
		return false
	}
	switch r.MailboxStatus {
	case "probe_blocked", "temporarily_unavailable", "unverified":
		return true
	default:
		return false
	}
}

// Preserve independent local evidence. In particular a service error cannot
// disprove a mailbox, and two conflicting checks cannot confirm one.
func mergeProvider(result *CheckResult, p ProviderResult) {
	result.Provider = &p
	if p.Verdict == "unknown" && p.Recommendation != "allow" {
		if result.Verdict != "unknown" || result.MailboxStatus == "catch_all" || result.Recommendation == "retry" {
			return
		}
		result.Valid = false
		result.Recommendation = p.Recommendation
		result.MailboxStatus = "provider_unverified"
		return
	}
	if (result.MailboxStatus == "rejected" && (p.Verdict == "deliverable" || p.Recommendation == "allow")) ||
		(result.MailboxStatus == "verified" && p.Verdict == "undeliverable") ||
		(result.SMTP.RcptStatus == "conflict" && p.Verdict == "deliverable") {
		result.Valid, result.MailboxVerified = false, false
		result.Verdict, result.Confidence, result.Recommendation = "unknown", "low", "review"
		result.MailboxStatus, result.RiskLevel = "conflict", "unassessed"
		result.Reasons = append(result.Reasons, "conflicting_checks")
		return
	}
	if result.RiskLevel == "elevated" && (p.Verdict == "deliverable" || p.Recommendation == "allow") {
		return
	}
	if result.MailboxStatus == "catch_all" && p.Verdict == "deliverable" {
		return
	}
	if p.SuggestedEmail != "" && result.SuggestedEmail == "" {
		result.SuggestedEmail = p.SuggestedEmail
		result.Reasons = append(result.Reasons, "possible_typo")
	}
	if p.Disposable != nil && *p.Disposable && !result.Disposable {
		result.Disposable = true
		result.Reasons = append(result.Reasons, "disposable_domain")
	}
	result.Verdict, result.Recommendation = p.Verdict, p.Recommendation
	switch p.Verdict {
	case "deliverable", "undeliverable":
		result.Confidence = "high"
	case "risky":
		result.Confidence = "medium"
	default:
		result.Confidence = "low"
	}
	result.Valid = p.Verdict == "deliverable" || p.Recommendation == "allow"
	result.MailboxVerified = p.Verdict == "deliverable"
	applyProviderStatus(result, p)
}

func applyLocalDecision(result *CheckResult) {
	applyLocalStatus(result)
	switch {
	case result.Disposable && (result.Routable || result.DomainStatus == "dns_error"):
		result.Valid = false
		result.Verdict = "risky"
		result.Confidence = "medium"
		result.Recommendation = "do_not_send"
	case localFailureIsDefinitive(*result):
		result.Valid = false
		result.Verdict = "undeliverable"
		result.Confidence = "high"
		result.Recommendation = "do_not_send"
	case result.DomainStatus == "dns_error":
		result.Valid = false
		result.Verdict = "unknown"
		result.Confidence = "low"
		result.Recommendation = "retry"
	case result.SMTP.Checked && result.SMTP.Informative != nil && *result.SMTP.Informative && result.SMTP.RcptStatus == "reject":
		result.Valid = false
		result.Verdict = "undeliverable"
		result.Confidence = "high"
		result.Recommendation = "do_not_send"
	case result.SMTP.RcptStatus == "conflict":
		result.Valid = false
		result.Verdict = "unknown"
		result.Confidence = "low"
		result.Recommendation = "review"
		result.Reasons = append(result.Reasons, "conflicting_checks")
	case result.SuggestedEmail != "":
		if result.MailboxStatus == "verified" {
			result.MailboxStatus = "possible_typo"
		}
		result.Valid = false
		result.Verdict = "risky"
		result.Confidence = "medium"
		result.Recommendation = "review"
	case result.SMTP.Checked && result.SMTP.Informative != nil && *result.SMTP.Informative && result.SMTP.RcptStatus == "ok":
		result.MailboxVerified = true
		result.Verdict = "deliverable"
		result.Confidence = "high"
		result.Recommendation = "send"
	case result.SMTP.Checked && result.SMTP.RcptStatus == "catch_all":
		result.Verdict = "unknown"
		result.Confidence = "low"
		result.Recommendation = "allow"
	case result.SMTP.Checked && result.SMTP.Retryable:
		result.Valid = false
		result.Verdict = "unknown"
		result.Confidence = "low"
		result.Recommendation = "retry"
	case result.SMTP.Checked:
		result.Verdict = "unknown"
		result.Confidence = "low"
		if result.SMTP.RcptStatus == "blocked" && result.Routable && result.RiskLevel != "elevated" {
			result.Recommendation = "allow"
		} else {
			result.Valid = false
			result.Recommendation = "review"
		}
	default:
		result.Verdict = "unknown"
		result.Confidence = "low"
		result.Recommendation = "run_smtp_probe"
	}
}

func applyLocalStatus(result *CheckResult) {
	result.Routable = result.SyntaxOK && len(result.MX) > 0 && result.DomainStatus != "dns_error"
	result.RiskLevel = "none"
	if result.Disposable || result.SuggestedEmail != "" {
		result.RiskLevel = "elevated"
	}

	switch {
	case !result.SyntaxOK:
		result.MailboxStatus = "invalid_syntax"
		result.RiskLevel = "not_applicable"
	case result.DomainStatus == "null_mx" || result.DomainStatus == "no_mail_server":
		result.MailboxStatus = "domain_unroutable"
		result.RiskLevel = "not_applicable"
	case result.DomainStatus == "dns_error":
		result.MailboxStatus = "temporarily_unavailable"
	case !result.SMTP.Checked:
		result.MailboxStatus = "not_checked"
	case result.SMTP.Informative != nil && *result.SMTP.Informative && result.SMTP.RcptStatus == "reject":
		result.MailboxStatus = "rejected"
		result.RiskLevel = "not_applicable"
	case result.SMTP.Informative != nil && *result.SMTP.Informative && result.SMTP.RcptStatus == "ok":
		result.MailboxStatus = "verified"
	case result.SMTP.RcptStatus == "catch_all":
		result.MailboxStatus = "catch_all"
		if result.RiskLevel == "none" {
			result.RiskLevel = "unassessed"
		}
	case result.SMTP.RcptStatus == "conflict":
		result.MailboxStatus = "conflict"
		result.RiskLevel = "unassessed"
	case result.SMTP.RcptStatus == "blocked":
		result.MailboxStatus = "probe_blocked"
		if result.RiskLevel == "none" {
			result.RiskLevel = "unassessed"
		}
	case result.SMTP.Retryable:
		result.MailboxStatus = "temporarily_unavailable"
	default:
		result.MailboxStatus = "unverified"
	}
}

func applyProviderStatus(result *CheckResult, provider ProviderResult) {
	switch provider.Verdict {
	case "deliverable":
		result.MailboxStatus = "verified"
		result.RiskLevel = "none"
	case "undeliverable":
		result.MailboxStatus = "rejected"
		result.RiskLevel = "not_applicable"
	case "risky":
		result.MailboxStatus = "provider_risky"
		result.RiskLevel = "elevated"
	default:
		if provider.Recommendation == "allow" && provider.CatchAll != nil && *provider.CatchAll {
			result.MailboxStatus = "catch_all"
			if result.RiskLevel == "none" {
				result.RiskLevel = "unassessed"
			}
		} else {
			result.MailboxStatus = "provider_unverified"
		}
	}
}

func localFailureIsDefinitive(result CheckResult) bool {
	return !result.SyntaxOK || result.Disposable || result.DomainStatus == "null_mx" || result.DomainStatus == "no_mail_server"
}

func listVerificationProviders(ctx *sdk.AppCtx) ProviderList {
	list := ProviderList{Providers: []ProviderBinding{}}
	const unavailable = "Could not load verification connections"
	if ctx == nil || ctx.PlatformAPI() == nil {
		list.Warning = unavailable
		return list
	}
	bindings := ctx.IntegrationsFor(verificationProviderRole)
	// The SDK returns nil for both an empty role and a failed identity lookup.
	// Only recheck the empty case, without executing any provider tools.
	if len(bindings) == 0 {
		id, err := ctx.PlatformAPI().WhoAmI()
		if err != nil || id == nil {
			list.Warning = unavailable
		}
	}
	for _, bound := range bindings {
		if bound == nil || bound.ConnectionID <= 0 {
			continue
		}
		slug := strings.ToLower(strings.TrimSpace(bound.AppSlug))
		if _, supported := providerSpecs[slug]; !supported {
			list.Warning = unavailable
			continue
		}
		list.Providers = append(list.Providers, ProviderBinding{
			Provider:     slug,
			ConnectionID: bound.ConnectionID,
			Default:      bound.IsDefault,
		})
	}
	return list
}

func selectVerificationProvider(ctx *sdk.AppCtx, requested string, connectionID int64) (*sdk.BoundIntegration, error) {
	if ctx == nil || ctx.PlatformAPI() == nil {
		return nil, fmt.Errorf("verification provider %q requested but app context is unavailable", requested)
	}
	bindings := ctx.IntegrationsFor(verificationProviderRole)
	if len(bindings) == 0 {
		return nil, fmt.Errorf("verification provider %q requested but no compatible provider is bound", requested)
	}
	for _, bound := range bindings {
		if bound == nil {
			continue
		}
		slug := strings.ToLower(strings.TrimSpace(bound.AppSlug))
		if connectionID > 0 && bound.ConnectionID != connectionID {
			continue
		}
		if requested != "auto" && slug != requested {
			continue
		}
		if requested == "auto" && connectionID == 0 && !bound.IsDefault {
			continue
		}
		if _, supported := providerSpecs[slug]; supported {
			return bound, nil
		}
	}
	if connectionID > 0 {
		return nil, fmt.Errorf("connection_id %d is not a bound %s verification provider", connectionID, requested)
	}
	return nil, fmt.Errorf("verification provider %q is not bound", requested)
}

func executeVerificationProvider(call context.Context, ctx *sdk.AppCtx, bound *sdk.BoundIntegration, email string, opts CheckOptions) ProviderResult {
	slug := strings.ToLower(strings.TrimSpace(bound.AppSlug))
	result := ProviderResult{Checked: true, Provider: slug, ConnectionID: bound.ConnectionID, Verdict: "unknown", Recommendation: "review"}
	spec, ok := providerSpecs[slug]
	if !ok {
		result.Error = "unsupported provider binding"
		return result
	}
	// Include a small allowance for the platform round trip in addition to
	// the verification window sent to the provider.
	request, cancel := context.WithTimeout(call, max(opts.Timeout, 3*time.Second)+2*time.Second)
	defer cancel()
	response, err := sdk.ExecuteIntegrationToolContext(request, ctx.PlatformAPI(), bound.ConnectionID, spec.Tool, spec.Input(email, opts))
	if err != nil {
		result.Error = "Verification service unavailable"
		return result
	}
	if response == nil {
		result.Error = "provider returned no response"
		return result
	}
	if !response.Success || (response.Status > 0 && (response.Status < 200 || response.Status >= 300)) {
		result.Error = "Verification request failed"
		if response.Status >= 300 {
			result.Error += fmt.Sprintf(" (HTTP %d)", response.Status)
		}
		if response.Status == 429 || response.Status >= 500 {
			result.Recommendation = "retry"
		}
		return result
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Data, &payload); err != nil {
		result.Error = "provider returned invalid JSON"
		return result
	}
	if providerPayloadFailed(payload) {
		result.Error = "Provider reported an error. Check the connection and available credits."
		return result
	}
	data := payload
	if nested, ok := payload["data"].(map[string]any); ok {
		data = nested
	}
	if address, ok := firstValue(data, "email", "address").(string); ok && address != "" && !strings.EqualFold(strings.TrimSpace(address), email) {
		result.Error = "Provider returned a different address"
		return result
	}
	return normalizeProviderResponse(slug, payload, bound.ConnectionID)
}

func normalizeProviderResponse(slug string, payload map[string]any, connectionID int64) ProviderResult {
	result := ProviderResult{Checked: true, Provider: slug, ConnectionID: connectionID}
	data := payload
	if nested, ok := payload["data"].(map[string]any); ok {
		data = nested
	}

	switch slug {
	case "zerobounce":
		result.Status = normalizedString(data["status"])
		result.Reason = normalizedString(data["sub_status"])
		result.SuggestedEmail = providerSuggestion(data["did_you_mean"])
		result.CatchAll = boolValueAny(data["catchall_domain"])
		result.Disposable = boolPtr(strings.Contains(result.Reason, "disposable"))
		result.Role = boolPtr(strings.HasPrefix(result.Reason, "role_based"))
		result.Free = boolValueAny(data["free_email"])
		switch result.Status {
		case "valid":
			setProviderDecision(&result, "deliverable", "send")
		case "invalid":
			setProviderDecision(&result, "undeliverable", "do_not_send")
		case "spamtrap", "abuse", "do_not_mail":
			setProviderDecision(&result, "risky", "do_not_send")
		case "catch_all", "catch-all":
			setProviderDecision(&result, "risky", "review")
		default:
			setProviderDecision(&result, "unknown", "review")
		}

	case "bouncer":
		result.Status = normalizedString(data["status"])
		result.Reason = normalizedString(data["reason"])
		result.Score = floatValue(data["score"])
		result.CatchAll = yesNoValue(nestedValue(data, "domain", "acceptAll"))
		result.Disposable = yesNoValue(nestedValue(data, "domain", "disposable"))
		result.Free = yesNoValue(nestedValue(data, "domain", "free"))
		result.Role = yesNoValue(nestedValue(data, "account", "role"))
		setProviderDecision(&result, mapDirectVerdict(result.Status), recommendationFor(result.Status, result.Disposable))

	case "neverbounce":
		result.Status = normalizedString(data["result"])
		result.Reason = stringSliceValue(data["flags"])
		result.CatchAll = boolPtr(result.Status == "catchall" || strings.Contains(result.Reason, "accepts_all"))
		result.Disposable = boolPtr(result.Status == "disposable" || strings.Contains(result.Reason, "disposable_email"))
		result.Role = boolPtr(strings.Contains(result.Reason, "role_account"))
		result.Free = boolPtr(strings.Contains(result.Reason, "free_email_host"))
		switch result.Status {
		case "valid":
			setProviderDecision(&result, "deliverable", "send")
		case "invalid":
			setProviderDecision(&result, "undeliverable", "do_not_send")
		case "disposable":
			setProviderDecision(&result, "risky", "do_not_send")
		case "catchall":
			setProviderDecision(&result, "risky", "review")
		default:
			setProviderDecision(&result, "unknown", "review")
		}

	case "kickbox":
		result.Status = normalizedString(data["result"])
		result.Reason = normalizedString(data["reason"])
		result.Score = floatValue(data["sendex"])
		result.SuggestedEmail = providerSuggestion(data["did_you_mean"])
		result.CatchAll = boolValueAny(firstValue(data, "accept_all", "acceptAll"))
		result.Disposable = boolValueAny(data["disposable"])
		result.Role = boolValueAny(data["role"])
		result.Free = boolValueAny(firstValue(data, "free", "free_email"))
		setProviderDecision(&result, mapDirectVerdict(result.Status), recommendationFor(result.Status, result.Disposable))

	case "millionverifier":
		result.Status = normalizedString(data["result"])
		result.Reason = normalizedString(data["subresult"])
		result.SuggestedEmail = providerSuggestion(data["didyoumean"])
		result.Disposable = boolPtr(result.Status == "disposable")
		result.CatchAll = boolPtr(result.Status == "catch_all" || result.Status == "catchall")
		result.Role = boolValueAny(data["role"])
		result.Free = boolValueAny(data["free"])
		switch result.Status {
		case "ok", "valid":
			setProviderDecision(&result, "deliverable", "send")
		case "invalid":
			setProviderDecision(&result, "undeliverable", "do_not_send")
		case "disposable":
			setProviderDecision(&result, "risky", "do_not_send")
		case "catch_all", "catchall":
			setProviderDecision(&result, "risky", "review")
		default:
			setProviderDecision(&result, "unknown", "review")
		}

	case "hunter":
		result.Status = normalizedString(data["status"])
		result.Score = floatValue(data["score"])
		result.CatchAll = boolValueAny(data["accept_all"])
		result.Disposable = boolValueAny(data["disposable"])
		result.Free = boolValueAny(data["webmail"])
		switch result.Status {
		case "valid":
			setProviderDecision(&result, "deliverable", "send")
		case "invalid":
			setProviderDecision(&result, "undeliverable", "do_not_send")
		case "disposable":
			setProviderDecision(&result, "risky", "do_not_send")
		case "accept_all", "accept-all":
			setProviderDecision(&result, "risky", "review")
		default:
			setProviderDecision(&result, "unknown", "review")
		}

	default:
		result.Error = "unsupported provider response"
		setProviderDecision(&result, "unknown", "review")
	}
	if result.Status == "" || result.Status == "error" || result.Status == "failed" || result.Status == "failure" {
		result.Error = "Provider returned no usable verification result"
		setProviderDecision(&result, "unknown", "review")
		return result
	}
	explicitCatch := result.Status == "catchall" || result.Status == "catch_all" || result.Status == "accept_all"
	if explicitCatch {
		result.CatchAll = boolPtr(true)
	}
	switch {
	case result.Verdict == "undeliverable" || result.Recommendation == "do_not_send" && result.Verdict == "risky":
		// A catch-all flag never overrides a specific rejection or a safety warning.
	case result.Disposable != nil && *result.Disposable:
		setProviderDecision(&result, "risky", "do_not_send")
	case result.SuggestedEmail != "":
		setProviderDecision(&result, "risky", "review")
	case result.CatchAll != nil && *result.CatchAll:
		if explicitCatch || result.Verdict == "deliverable" || result.Reason == "" || result.Reason == "accept_all" || result.Reason == "catch_all" || result.Reason == "accepts_all" {
			setProviderDecision(&result, "unknown", "allow")
		}
	}
	return result
}

func setProviderDecision(result *ProviderResult, verdict, recommendation string) {
	result.Verdict = verdict
	result.Recommendation = recommendation
}

func mapDirectVerdict(status string) string {
	switch status {
	case "deliverable":
		return "deliverable"
	case "undeliverable":
		return "undeliverable"
	case "risky":
		return "risky"
	default:
		return "unknown"
	}
}

func recommendationFor(status string, disposable *bool) string {
	if disposable != nil && *disposable {
		return "do_not_send"
	}
	switch status {
	case "deliverable":
		return "send"
	case "undeliverable":
		return "do_not_send"
	default:
		return "review"
	}
}

func boundedSeconds(timeout time.Duration, min, max int) int {
	seconds := int(timeout / time.Second)
	if seconds < min {
		return min
	}
	if seconds > max {
		return max
	}
	return seconds
}

func providerPayloadFailed(payload map[string]any) bool {
	if success := boolValueAny(payload["success"]); success != nil && !*success {
		return true
	}
	for _, key := range []string{"error", "error_message", "errors"} {
		switch normalizedString(payload[key]) {
		case "", "false", "0", "[]", "map[]":
		default:
			return true
		}
	}
	switch normalizedString(payload["status"]) {
	case "error", "failed", "failure", "invalid_api_key", "auth_failure", "insufficient_credits":
		return true
	}
	if nested, ok := payload["data"].(map[string]any); ok {
		return providerPayloadFailed(nested)
	}
	return false
}

func providerSuggestion(value any) string {
	text, _ := value.(string)
	local, domain, ok := parseMailbox(strings.TrimSpace(text))
	if !ok {
		return ""
	}
	return local + "@" + domain
}

func normalizedString(value any) string {
	return strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(stringValue(value))))
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func stringSliceValue(value any) string {
	items, ok := value.([]any)
	if !ok {
		return normalizedString(value)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text := normalizedString(item); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, ",")
}

func floatValue(value any) *float64 {
	switch number := value.(type) {
	case float64:
		return &number
	case float32:
		converted := float64(number)
		return &converted
	case int:
		converted := float64(number)
		return &converted
	case int64:
		converted := float64(number)
		return &converted
	default:
		return nil
	}
}

func boolValueAny(value any) *bool {
	switch flag := value.(type) {
	case bool:
		return boolPtr(flag)
	case string:
		return yesNoValue(flag)
	default:
		return nil
	}
}

func yesNoValue(value any) *bool {
	switch normalizedString(value) {
	case "yes", "true", "1":
		return boolPtr(true)
	case "no", "false", "0":
		return boolPtr(false)
	default:
		return nil
	}
}

func nestedValue(data map[string]any, objectKey, valueKey string) any {
	object, _ := data[objectKey].(map[string]any)
	return object[valueKey]
}

func firstValue(data map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := data[key]; ok {
			return value
		}
	}
	return nil
}
