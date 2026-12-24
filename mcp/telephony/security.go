package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	twilioclient "github.com/twilio/twilio-go/client"
)

const maxCarrierFrameBytes = 1 << 20

// maxCallsPerMinute is a project's limit on outbound calls. The default lets
// three people or agents dial at their own limit, see maxCallsPerDialer.
func maxCallsPerMinute() int {
	value := 30
	if raw := strings.TrimSpace(os.Getenv("TELEPHONY_MAX_CALLS_PER_MINUTE")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 && parsed <= 1000 {
			value = parsed
		}
	}
	return value
}

func validE164(value string) bool {
	if len(value) < 9 || len(value) > 16 || value[0] != '+' || value[1] == '0' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func validVoice(value string) bool {
	if value == "" {
		return true
	}
	if len(value) > 64 {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return true
}

func (a *App) validatePublicEndpoint() error {
	base := a.publicBase()
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("server public URL must be configured as an externally reachable https:// URL before placing or routing calls")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("server public URL must not contain credentials, a query, or a fragment")
	}
	return nil
}

func secureEqual(left, right string) bool {
	if left == "" || right == "" || len(left) != len(right) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func (a *App) authorizeCallRequest(r *http.Request, row *callRow) error {
	token := r.URL.Query().Get("token")
	if strings.HasPrefix(r.URL.Path, "/media/") {
		token = mediaTokenFromPath(r.URL.Path)
	}
	if row == nil || !secureEqual(token, row.CallbackSecret) {
		return errors.New("invalid callback token")
	}
	if row.CarrierSlug == "twilio" {
		return a.verifyTwilioRequest(r, row.CarrierConnectionID)
	}
	if strings.HasPrefix(r.URL.Path, "/media/") {
		return nil
	}
	if row.CarrierSlug == "bandwidth" {
		username, password, ok := r.BasicAuth()
		validPassword := secureEqual(password, row.CallbackSecret)
		if row.Direction == "inbound" && row.RouteID != "" {
			route, err := a.db().findRoute(row.RouteID)
			if err != nil {
				return err
			}
			validPassword = route != nil && route.ProjectID == row.ProjectID && secureEqual(password, route.Secret)
		}
		if !ok || username != "apteva" || !validPassword {
			return errors.New("invalid Bandwidth callback credentials")
		}
		return nil
	}
	if row.CarrierSlug == "sinch" {
		if globalCtx == nil || globalCtx.PlatformAPI() == nil {
			return errors.New("Sinch credential service is unavailable")
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil || len(body) > 1<<20 {
			return errors.New("invalid Sinch callback body")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		creds, err := globalCtx.PlatformAPI().GetConnectionCredentials(row.CarrierConnectionID)
		if err != nil || creds == nil {
			return errors.New("load Sinch signing credential")
		}
		serviceID := strings.TrimSpace(creds.Fields["service_id"])
		serviceSecret := strings.TrimSpace(creds.Fields["service_secret"])
		callbackURL, err := url.Parse(a.statusCallbackURL(row.ID, row.CallbackSecret, row.ProjectID))
		if err != nil {
			return err
		}
		return verifySinchWebhook(r, body, serviceID, serviceSecret, callbackURL.EscapedPath(), time.Now())
	}
	if row.CarrierSlug == "plivo" {
		return a.verifyPlivoRequest(r, row.CarrierConnectionID)
	}
	if row.CarrierSlug == "telnyx" {
		body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil {
			return fmt.Errorf("read Telnyx callback: %w", err)
		}
		if len(body) > 1<<20 {
			return errors.New("Telnyx callback exceeds 1 MB")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if globalCtx == nil || globalCtx.PlatformAPI() == nil {
			return errors.New("Telnyx credential service is unavailable")
		}
		creds, err := globalCtx.PlatformAPI().GetConnectionCredentials(row.CarrierConnectionID)
		if err != nil {
			return fmt.Errorf("load Telnyx signing credential: %w", err)
		}
		if creds == nil {
			return errors.New("load Telnyx signing credential")
		}
		publicKey := strings.TrimSpace(creds.Fields["public_key"])
		if publicKey == "" {
			return errors.New("Telnyx connection has no public key for webhook verification")
		}
		return verifyTelnyxSignature(publicKey, r.Header.Get("Telnyx-Timestamp"), r.Header.Get("Telnyx-Signature-Ed25519"), body, time.Now())
	}
	return nil
}

func (a *App) verifyPlivoRequest(r *http.Request, connectionID int64) error {
	if globalCtx == nil || globalCtx.PlatformAPI() == nil {
		return errors.New("app context unavailable")
	}
	creds, err := globalCtx.PlatformAPI().GetConnectionCredentials(connectionID)
	if err != nil {
		return fmt.Errorf("load Plivo signing credential: %w", err)
	}
	authToken := strings.TrimSpace(firstNonEmpty(creds.Fields["password"], creds.Fields["auth_token"]))
	if authToken == "" {
		return errors.New("Plivo connection has no auth token for request verification")
	}
	if err := r.ParseForm(); err != nil {
		return fmt.Errorf("parse Plivo request: %w", err)
	}
	params := make(map[string]string, len(r.PostForm))
	for key, values := range r.PostForm {
		if len(values) > 0 {
			params[key] = values[0]
		}
	}
	for _, fullURL := range a.publicRequestURLs(r) {
		if verifyPlivoSignatureV3(fullURL, r.Method, r.Header.Get("X-Plivo-Signature-V3-Nonce"),
			r.Header.Get("X-Plivo-Signature-V3"), authToken, params) {
			return nil
		}
	}
	return errors.New("invalid Plivo request signature")
}

func verifyPlivoSignatureV3(fullURL, method, nonce, expected, authToken string, params map[string]string) bool {
	if fullURL == "" || nonce == "" || expected == "" || authToken == "" {
		return false
	}
	u, err := url.Parse(fullURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	base := u.Scheme + "://" + u.Host + u.Path
	query := make(map[string]string, len(u.Query()))
	for key, values := range u.Query() {
		if len(values) > 0 {
			query[key] = values[0]
		}
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	var canonical string
	switch method {
	case http.MethodGet:
		for key, value := range params {
			query[key] = value
		}
		canonical = base
		if len(query) > 0 {
			canonical += "?" + plivoSortedParams(query, true)
		}
	case http.MethodPost:
		canonical = base
		if len(query) > 0 || len(params) > 0 {
			canonical += "?"
		}
		if len(query) > 0 {
			canonical += plivoSortedParams(query, true)
			if len(params) > 0 {
				canonical += "."
			}
		}
		if len(params) > 0 {
			canonical += plivoSortedParams(params, false)
		}
	default:
		return false
	}
	mac := hmac.New(sha256.New, []byte(authToken))
	_, _ = mac.Write([]byte(canonical + "." + nonce))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, candidate := range strings.Split(expected, ",") {
		if hmac.Equal([]byte(want), []byte(strings.TrimSpace(candidate))) {
			return true
		}
	}
	return false
}

func plivoSortedParams(params map[string]string, query bool) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out strings.Builder
	for i, key := range keys {
		if query && i > 0 {
			out.WriteByte('&')
		}
		out.WriteString(key)
		if query {
			out.WriteByte('=')
		}
		out.WriteString(params[key])
	}
	return out.String()
}

func (a *App) verifyTwilioRequest(r *http.Request, connectionID int64) error {
	if globalCtx == nil || globalCtx.PlatformAPI() == nil {
		return errors.New("app context unavailable")
	}
	creds, err := globalCtx.PlatformAPI().GetConnectionCredentials(connectionID)
	if err != nil {
		return fmt.Errorf("load Twilio signing credential: %w", err)
	}
	authToken := strings.TrimSpace(creds.Fields["auth_token"])
	if authToken == "" {
		return errors.New("Twilio connection has no auth_token for request verification")
	}
	candidates := a.publicRequestURLs(r)
	signature := strings.TrimSpace(r.Header.Get("X-Twilio-Signature"))
	validator := twilioclient.NewRequestValidator(authToken)
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil || len(body) > 1<<20 {
			return errors.New("read Twilio request body")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		for _, fullURL := range candidates {
			if validator.ValidateBody(fullURL, body, signature) {
				return nil
			}
		}
		return errors.New("invalid Twilio request signature")
	}
	if err := r.ParseForm(); err != nil {
		return fmt.Errorf("parse Twilio request: %w", err)
	}
	params := make(map[string]string, len(r.PostForm))
	for key, values := range r.PostForm {
		if len(values) > 0 {
			params[key] = values[0]
		}
	}
	for _, fullURL := range candidates {
		if validator.Validate(fullURL, params, signature) {
			return nil
		}
	}
	return errors.New("invalid Twilio request signature")
}

func (a *App) publicRequestURL(r *http.Request) string {
	return a.publicRequestURLs(r)[0]
}

// publicRequestURLs lists the public URLs a carrier may have signed for this
// request. The platform proxy strips the mount prefix, so the app cannot tell
// whether the carrier called the install-scoped form (current) or the
// name-only form (routes configured before 0.28.0). Both are this app's own
// URLs; a signature must validate against one of them.
func (a *App) publicRequestURLs(r *http.Request) []string {
	if strings.HasPrefix(r.URL.Path, "/media/") {
		return []string{a.publicWSMediaBase() + r.URL.RequestURI()}
	}
	out := []string{a.carrierCallbackBase() + r.URL.RequestURI()}
	if legacy := a.publicAppURL() + r.URL.RequestURI(); legacy != out[0] {
		out = append(out, legacy)
	}
	return out
}

func verifyTwilioSignature(fullURL string, form url.Values, authToken, expected string) bool {
	if fullURL == "" || authToken == "" || expected == "" {
		return false
	}
	params := make(map[string]string, len(form))
	for key, values := range form {
		if len(values) > 0 {
			params[key] = values[0]
		}
	}
	validator := twilioclient.NewRequestValidator(authToken)
	return validator.Validate(fullURL, params, expected)
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	query := u.Query()
	for _, key := range []string{"token", "secret", "sig", "key", "auth"} {
		if query.Has(key) {
			query.Set(key, "REDACTED")
		}
	}
	u.RawQuery = query.Encode()
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// Carrier streams end /media/<provider>/<call>/<secret>; the browser
	// softphone leg ends /softphone/media/<call>/<token>.
	if len(parts) >= 4 && (parts[len(parts)-4] == "media" || parts[len(parts)-4] == "softphone" && parts[len(parts)-3] == "media") {
		parts[len(parts)-1] = "REDACTED"
		u.Path = "/" + strings.Join(parts, "/")
	}
	return u.String()
}
