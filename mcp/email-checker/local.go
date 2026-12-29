package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"time"
)

const dnsTimeout = 3 * time.Second

type CheckResult struct {
	Email           string          `json:"email"`
	MailboxVerified bool            `json:"mailbox_verified"`
	Valid           bool            `json:"valid"`
	Reasons         []string        `json:"reasons"`
	SyntaxOK        bool            `json:"syntax_ok"`
	Domain          string          `json:"domain,omitempty"`
	DomainStatus    string          `json:"domain_status,omitempty"`
	ImplicitMX      bool            `json:"implicit_mx"`
	MX              []string        `json:"mx,omitempty"`
	SuggestedEmail  string          `json:"suggested_email,omitempty"`
	Disposable      bool            `json:"disposable"`
	Role            bool            `json:"role"`
	Free            bool            `json:"free"`
	SMTP            SMTPProbe       `json:"smtp"`
	Verdict         string          `json:"verdict"`
	Confidence      string          `json:"confidence"`
	Recommendation  string          `json:"recommendation"`
	MailboxStatus   string          `json:"mailbox_status"`
	Routable        bool            `json:"routable"`
	RiskLevel       string          `json:"risk_level"`
	Provider        *ProviderResult `json:"provider,omitempty"`
}

type SMTPProbe struct {
	Checked      bool          `json:"checked"`
	Email        string        `json:"email,omitempty"`
	MX           string        `json:"mx,omitempty"`
	RcptStatus   string        `json:"rcpt_status,omitempty"` // ok | reject | blocked | catch_all | conflict | tempfail | timeout | connect_failed | unavailable | unknown
	Code         int           `json:"code,omitempty"`
	EnhancedCode string        `json:"enhanced_code,omitempty"`
	Response     string        `json:"response,omitempty"`
	Informative  *bool         `json:"informative,omitempty"`
	CatchAll     *bool         `json:"catch_all,omitempty"`
	Retryable    bool          `json:"retryable"`
	Note         string        `json:"note,omitempty"`
	Attempts     []SMTPAttempt `json:"attempts,omitempty"`
}

type SMTPAttempt struct {
	MX           string `json:"mx"`
	Kind         string `json:"kind"` // recipient | catch_all
	Status       string `json:"status"`
	Code         int    `json:"code,omitempty"`
	EnhancedCode string `json:"enhanced_code,omitempty"`
	Response     string `json:"response,omitempty"`
}

type mailResolver interface {
	LookupMX(context.Context, string) ([]*net.MX, error)
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type smtpHostProbe func(context.Context, mailRoute, string, string) (SMTPAttempt, *SMTPAttempt)

type smtpDialFunc func(context.Context, string, time.Duration) (net.Conn, error)

type localVerifier struct {
	resolver    mailResolver
	probeHost   smtpHostProbe
	randomLocal func() string
}

var defaultLocalVerifier = localVerifier{
	resolver:    mailDNS(),
	probeHost:   probeSMTPHost,
	randomLocal: randomProbeLocal,
}

func (v localVerifier) check(parent context.Context, input string, withSMTP bool, smtpTimeout time.Duration) (res CheckResult) {
	res = CheckResult{
		Email:   strings.TrimSpace(input),
		Reasons: []string{},
		SMTP:    SMTPProbe{Checked: false},
	}
	defer func() { applyLocalDecision(&res) }()

	local, domain, ok := parseMailbox(res.Email)
	if !ok {
		res.Reasons = append(res.Reasons, "bad_syntax")
		return res
	}
	res.SyntaxOK = true
	res.Domain = domain
	res.Email = local + "@" + domain

	classificationLocal := strings.ToLower(local)
	if plus := strings.IndexByte(classificationLocal, '+'); plus >= 0 {
		classificationLocal = classificationLocal[:plus]
	}
	res.Disposable = domainListed(domain, disposableDomains)
	res.Free = domainListed(domain, freeDomains)
	res.Role = roleLocalParts[classificationLocal]
	if res.Disposable {
		res.Reasons = append(res.Reasons, "disposable_domain")
	}
	if res.Role {
		res.Reasons = append(res.Reasons, "role_account")
	}
	if corrected := commonDomainTypos[domain]; corrected != "" {
		res.SuggestedEmail = local + "@" + corrected
		res.Reasons = append(res.Reasons, "possible_typo")
	}

	dnsCtx, cancel := context.WithTimeout(parent, dnsTimeout)
	routes := v.resolveMailRoutes(dnsCtx, domain)
	status := routes.status
	cancel()
	res.DomainStatus = status
	res.ImplicitMX = status == "implicit_mx"
	for _, route := range routes.targets {
		res.MX = append(res.MX, route.host)
	}
	switch status {
	case "null_mx":
		res.Reasons = append(res.Reasons, "domain_does_not_accept_mail")
	case "no_mail_server":
		res.Reasons = append(res.Reasons, "no_mail_server")
	case "dns_error":
		res.Reasons = append(res.Reasons, "dns_temporary_error")
	}

	res.Valid = len(routes.targets) > 0 && !res.Disposable
	if withSMTP && res.Valid {
		res.SMTP = v.checkSMTP(parent, res.Email, routes, smtpTimeout)
	}
	return res
}

// classifyRecipientSMTPReply deliberately distinguishes a missing mailbox from
// a server refusing the verifier. A generic 5xx is only a permanent SMTP
// failure; it is not necessarily evidence that the recipient does not exist.
func classifyRecipientSMTPReply(code int, enhancedCode, message string) string {
	if code >= 400 && code < 500 {
		return "tempfail"
	}
	if code < 500 || code >= 600 {
		return "unknown"
	}

	normalized := strings.ToLower(message)
	if containsAny(normalized,
		"blacklist", "block list", "dnsbl", "spamhaus", "spam source",
		"policy", "not authorized", "not authorised", "authentication required",
		"access denied", "relay denied", "relay not permitted", "reputation",
		"prohibited", "anti-abuse", "security restriction",
	) || strings.HasPrefix(enhancedCode, "5.7.") {
		return "blocked"
	}

	// These enhanced address-status codes describe the destination mailbox,
	// unlike 5.2.x storage/state failures or 5.7.x policy failures.
	switch enhancedCode {
	case "5.1.1", "5.1.3", "5.1.6":
		return "reject"
	}

	// Some older MTAs omit enhanced status codes. Only strong, mailbox-specific
	// wording is safe enough to turn their generic 550 into a definitive reject.
	if enhancedCode == "" && containsAny(normalized,
		"user unknown", "unknown user", "no such user", "no such mailbox",
		"mailbox does not exist", "recipient does not exist", "recipient not found",
		"address not found", "invalid recipient", "unknown recipient",
		"unrouteable address", "undeliverable address",
	) {
		return "reject"
	}
	return "blocked"
}

func parseEnhancedSMTPCode(message string) string {
	fields := strings.Fields(message)
	if len(fields) == 0 {
		return ""
	}
	candidate := strings.Trim(fields[0], "\"'")
	parts := strings.Split(candidate, ".")
	if len(parts) != 3 {
		return ""
	}
	for _, part := range parts {
		if part == "" {
			return ""
		}
		for _, char := range part {
			if char < '0' || char > '9' {
				return ""
			}
		}
	}
	if parts[0] != "2" && parts[0] != "4" && parts[0] != "5" {
		return ""
	}
	return candidate
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func smtpTransportFailure(result SMTPAttempt, err error) SMTPAttempt {
	result.Response = err.Error()
	if code, message := parseSMTPErr(err); code != 0 {
		result.Code = code
		result.Response = message
		if code >= 400 && code < 500 {
			result.Status = "tempfail"
		} else {
			result.Status = "blocked"
		}
		result.EnhancedCode = parseEnhancedSMTPCode(message)
	} else if isTimeout(err) {
		result.Status = "timeout"
	} else {
		result.Status = "connect_failed"
	}
	return result
}

func parseSMTPErr(err error) (int, string) {
	s := err.Error()
	if len(s) < 4 || s[3] != ' ' {
		return 0, s
	}
	code := 0
	for i := 0; i < 3; i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, s
		}
		code = code*10 + int(s[i]-'0')
	}
	return code, strings.TrimSpace(s[4:])
}

func dnsNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

func retryableSMTPStatus(status string) bool {
	return status == "tempfail" || status == "timeout" || status == "connect_failed" || status == "unavailable"
}

func domainListed(domain string, list map[string]bool) bool {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	for {
		if list[domain] {
			return true
		}
		dot := strings.IndexByte(domain, '.')
		if dot < 0 {
			return false
		}
		domain = domain[dot+1:]
	}
}

func randomProbeLocal() string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err == nil {
		return "apteva-check-" + hex.EncodeToString(buffer)
	}
	return "apteva-check-" + time.Now().UTC().Format("20060102150405.000000000")
}
