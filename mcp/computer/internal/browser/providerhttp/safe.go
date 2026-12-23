package providerhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const redacted = "[redacted]"

var (
	urlPattern = regexp.MustCompile(`(?i)\b(?:https?|wss?|socks[45]h?)://[^\s"'<>\\]+`)
	// Session tokens the provider minted are not known in advance, so their
	// usual field names are matched as well.
	secretPattern = regexp.MustCompile(`(?i)((?:api[_-]?key|(?:connect|access|session)[_-]?token|token|signing[_-]?key|password|passwd|secret|authorization)\\?["']?\s*[=:]\s*\\?["']?)(?:bearer\s+)?[^\s&"',;}\\]+`)
)

// StatusError is a provider's refusal, without the raw response body: bodies
// can carry connect tokens or echo back the credentials that were sent.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

// NewStatusError keeps only the provider's own explanation from a response.
func NewStatusError(resp *http.Response, secrets ...string) *StatusError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &StatusError{Status: resp.StatusCode, Message: RedactText(explanation(raw), secrets...)}
}

func explanation(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	var body map[string]any
	if json.Unmarshal(raw, &body) == nil {
		text = ""
		for _, key := range []string{"message", "error", "detail"} {
			switch value := body[key].(type) {
			case string:
				text = value
			case map[string]any:
				text, _ = value["message"].(string)
			}
			if text != "" {
				break
			}
		}
	} else if strings.ContainsAny(text, "{<") {
		text = "" // Truncated JSON or an HTML page explains nothing.
	}
	if runes := []rune(text); len(runes) > 300 {
		text = string(runes[:300])
	}
	return text
}

// NotFound reports that the provider does not know the requested resource.
func NotFound(err error) bool {
	var status *StatusError
	return errors.As(err, &status) && (status.Status == http.StatusNotFound || status.Status == http.StatusGone)
}

// RedactText removes the given secrets, URL credentials and query strings, and
// values that follow a credential-like name.
func RedactText(text string, secrets ...string) string {
	text = urlPattern.ReplaceAllStringFunc(text, func(raw string) string {
		if at := strings.IndexAny(raw, "?#"); at >= 0 {
			raw = raw[:at]
		}
		scheme, rest, _ := strings.Cut(raw, "://")
		host, path, hasPath := strings.Cut(rest, "/")
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		if hasPath {
			host += "/" + path
		}
		return scheme + "://" + host
	})
	for _, secret := range secrets {
		if len(secret) < 4 {
			continue
		}
		for _, form := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
			text = strings.ReplaceAll(text, form, redacted)
		}
	}
	return secretPattern.ReplaceAllString(text, "${1}"+redacted)
}

// Redact returns err with a safe message. errors.Is and errors.As still see the
// original cause, but printing or unwrapping it does not.
func Redact(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	message := RedactText(err.Error(), secrets...)
	if message == err.Error() {
		return err
	}
	return &redactedError{message: message, cause: err}
}

type redactedError struct {
	message string
	cause   error
}

func (e *redactedError) Error() string        { return e.message }
func (e *redactedError) Is(target error) bool { return errors.Is(e.cause, target) }
func (e *redactedError) As(target any) bool   { return errors.As(e.cause, target) }

// ProxySecrets lists the credentials inside a proxy setting: a URL, or any
// nested structure with username and password fields.
func ProxySecrets(values ...any) []string {
	var out []string
	for _, value := range values {
		switch v := value.(type) {
		case string:
			if parsed, err := url.Parse(v); err == nil && parsed.User != nil {
				password, _ := parsed.User.Password()
				out = append(out, password, parsed.User.Username())
			}
		case map[string]any:
			for key, item := range v {
				if text, ok := item.(string); ok && (strings.EqualFold(key, "password") || strings.EqualFold(key, "username")) {
					out = append(out, text)
					continue
				}
				out = append(out, ProxySecrets(item)...)
			}
		case []any:
			out = append(out, ProxySecrets(v...)...)
		case []map[string]any:
			for _, item := range v {
				out = append(out, ProxySecrets(item)...)
			}
		}
	}
	return out
}
