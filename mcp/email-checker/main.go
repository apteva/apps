// Email Checker — stateless email validation.
//
// Local checks cover syntax, RFC-correct MX/A/AAAA routing, Null MX,
// disposable/free/role classification, common domain typos, and an optional
// multi-MX SMTP probe with a generated-recipient catch-all control. No message
// is sent and no result is stored. Bound commercial providers remain optional.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

//go:embed apteva.yaml
var manifestYAML string

type App struct {
	ctxMu sync.RWMutex
	ctx   *sdk.AppCtx
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	a.ctxMu.Lock()
	a.ctx = ctx
	a.ctxMu.Unlock()
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	a.ctxMu.Lock()
	a.ctx = nil
	a.ctxMu.Unlock()
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// ─── HTTP routes ────────────────────────────────────────────────────

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/check", Handler: a.httpCheck},
		{Pattern: "/providers", Handler: a.httpProviders},
	}
}

func (a *App) httpCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "use GET or POST", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid check parameters", http.StatusBadRequest)
		return
	}
	email := strings.TrimSpace(r.Form.Get("email"))
	if email == "" {
		http.Error(w, "email required", http.StatusBadRequest)
		return
	}
	withSMTP := parseBoolQuery(r.Form.Get("smtp"))
	timeout := parseTimeoutSeconds(r.Form.Get("timeout_seconds"))
	opts := CheckOptions{
		SMTP:         withSMTP,
		Timeout:      timeout,
		Provider:     strings.TrimSpace(r.Form.Get("provider")),
		ProviderMode: strings.TrimSpace(r.Form.Get("provider_mode")),
		ConnectionID: parseInt64Query(r.Form.Get("connection_id")),
		IPAddress:    strings.TrimSpace(r.Form.Get("ip_address")),
	}
	if values, ok := r.Form["provider_mode"]; ok && (len(values) != 1 || opts.ProviderMode == "") {
		http.Error(w, "provide one provider_mode value", http.StatusBadRequest)
		return
	}
	if r.Form.Get("connection_id") != "" && opts.ConnectionID <= 0 {
		http.Error(w, "invalid connection_id", http.StatusBadRequest)
		return
	}
	result, err := defaultLocalVerifier.runCheck(r.Context(), a.requestCtx(r), email, opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, result)
}

func (a *App) httpProviders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, listVerificationProviders(a.requestCtx(r)))
}

func (a *App) requestCtx(r *http.Request) *sdk.AppCtx {
	a.ctxMu.RLock()
	ctx := a.ctx
	a.ctxMu.RUnlock()
	if ctx == nil {
		return nil
	}
	if projectID := strings.TrimSpace(r.URL.Query().Get("project_id")); projectID != "" {
		return ctx.WithProject(projectID)
	}
	return ctx
}

// ─── MCP tools ─────────────────────────────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name: "email_check",
			Description: "Validate an email locally with RFC-correct mail routing, classification, typo suggestions, and optional multi-MX SMTP/catch-all probing; optionally use a bound provider. " +
				"Args: email, smtp? (default false), provider? (local|auto|provider slug; default local), " +
				"connection_id?, timeout_seconds? (default 5), ip_address? (ZeroBounce only). " +
				"Set provider_mode=fallback with smtp=true and an explicit provider to use it only after an inconclusive check. Provider calls may consume credits. " +
				"Returns normalized verdict/recommendation, routability, mailbox status, risk level, local signals, and provider details. " +
				"Use mailbox_verified for confirmed positive checks. The legacy valid flag can include routable but unverified addresses. Catch-all and role signals alone do not prove delivery.",
			InputSchema: schemaObject(map[string]any{
				"email": map[string]any{"type": "string"},
				"smtp":  map[string]any{"type": "boolean"},
				"provider": map[string]any{
					"type": "string",
					"enum": []string{"local", "auto", "zerobounce", "bouncer", "neverbounce", "kickbox", "millionverifier", "hunter"},
				},
				"provider_mode":   map[string]any{"type": "string", "enum": []string{"always", "fallback"}, "description": "With a selected provider, always checks passing addresses (default). Fallback requires smtp=true and only uses the provider after a block, temporary failure or inconclusive check. Skips catch-all and conflicting results."},
				"connection_id":   map[string]any{"type": "integer", "minimum": 1},
				"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 60},
				"ip_address":      map[string]any{"type": "string", "description": "Optional signup IP forwarded only to ZeroBounce."},
			}, []string{"email"}),
			HandlerCtx: func(call context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
				email, _ := args["email"].(string)
				if strings.TrimSpace(email) == "" {
					return nil, errors.New("email required")
				}
				withSMTP, _ := args["smtp"].(bool)
				mode := stringArg(args, "provider_mode")
				if _, present := args["provider_mode"]; present && mode == "" {
					return nil, errors.New("invalid provider_mode")
				}
				if _, present := args["connection_id"]; present && int64Arg(args, "connection_id") <= 0 {
					return nil, errors.New("invalid connection_id")
				}
				return defaultLocalVerifier.runCheck(call, ctx, email, CheckOptions{
					SMTP:         withSMTP,
					Timeout:      durationArg(args, "timeout_seconds", 5*time.Second),
					Provider:     stringArg(args, "provider"),
					ProviderMode: mode,
					ConnectionID: int64Arg(args, "connection_id"),
					IPAddress:    stringArg(args, "ip_address"),
				})
			},
		},
		{
			Name:        "email_verification_providers",
			Description: "List verification-provider connections bound to this Email Checker install. This does not call providers or consume credits.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler: func(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
				return listVerificationProviders(ctx), nil
			},
		},
	}
}

func main() { sdk.Run(&App{}) }

// ─── helpers ───────────────────────────────────────────────────────

func schemaObject(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(body)
}

func parseBoolQuery(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "t", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func parseTimeoutSeconds(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 5 * time.Second
	}
	seconds, err := strconv.Atoi(v)
	if err != nil || seconds <= 0 {
		return 5 * time.Second
	}
	return time.Duration(min(60, seconds)) * time.Second
}

func parseInt64Query(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func durationArg(args map[string]any, key string, fallback time.Duration) time.Duration {
	seconds := int64Arg(args, key)
	if seconds <= 0 {
		return fallback
	}
	if seconds > 60 {
		seconds = 60
	}
	return time.Duration(seconds) * time.Second
}

func stringArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func int64Arg(args map[string]any, key string) int64 {
	switch value := args[key].(type) {
	case int:
		return int64(value)
	case int64:
		return value
	case float64:
		if float64(int64(value)) != value {
			return 0
		}
		return int64(value)
	case json.Number:
		n, _ := value.Int64()
		return n
	default:
		return 0
	}
}

func boolPtr(v bool) *bool { return &v }
