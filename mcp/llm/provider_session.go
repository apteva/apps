package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
)

// OpenCode Go refuses requests without an x-opencode-session header ("cannot
// be routed efficiently"). The session is stable per caller (project,
// subject and token), so one workspace's requests share a session and its
// prompt cache, while callers never share one. It is a hash: no ids reach
// the provider.
type providerSessionKey struct{}

const defaultProviderSession = "apteva-llm"

func withProviderSession(ctx context.Context, ident *TokenIdentity) context.Context {
	if ident == nil {
		return ctx
	}
	sum := sha256.Sum256([]byte(ident.ProjectID + "\x00" + ident.SubjectType + "\x00" + ident.SubjectID + "\x00" + strconv.FormatInt(ident.ID, 10)))
	return context.WithValue(ctx, providerSessionKey{}, "apteva-"+hex.EncodeToString(sum[:12]))
}

func providerSession(ctx context.Context) string {
	if s, ok := ctx.Value(providerSessionKey{}).(string); ok && s != "" {
		return s
	}
	return defaultProviderSession
}

// setProviderHeaders adds the headers a provider needs beyond auth.
func setProviderHeaders(req *http.Request, cfg *ProviderConfig) {
	if cfg != nil && normalizeProvider(cfg.Provider) == "opencode-go" {
		req.Header.Set("x-opencode-session", providerSession(req.Context()))
	}
}
