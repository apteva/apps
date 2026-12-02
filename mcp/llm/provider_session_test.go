package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

// OpenCode Go needs x-opencode-session on every request: stable per token,
// different across tokens, and never sent to other providers.
func TestOpenCodeGoGetsAStableSessionPerToken(t *testing.T) {
	sessions := map[string][]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider := strings.TrimPrefix(strings.Split(r.URL.Path, "/chat/")[0], "/")
		sessions[provider] = append(sessions[provider], r.Header.Get("x-opencode-session"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1,\"total_tokens\":4}}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	}))
	defer upstream.Close()

	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("proj-test"), tk.WithConfig(map[string]string{"k": "sk-test"}))
	app := &App{httpClient: upstream.Client()}
	if err := app.OnMount(ctx); err != nil {
		t.Fatalf("mount: %v", err)
	}
	for _, p := range []string{"opencode-go", "openai"} {
		if _, err := dbProviderConfigUpsert(ctx.AppDB(), "proj-test", map[string]any{"provider": p, "base_url": upstream.URL + "/" + p, "key_ref": "k"}); err != nil {
			t.Fatalf("provider %s: %v", p, err)
		}
	}
	if _, err := dbPolicySet(ctx.AppDB(), "proj-test", map[string]any{"allowed_models": []any{"opencode-go/*", "openai/*"}}); err != nil {
		t.Fatalf("policy: %v", err)
	}
	token := func(subject string) string {
		tok, err := createToken(ctx.AppDB(), map[string]any{"project_id": "proj-test", "subject_type": "saas_account", "subject_id": subject})
		if err != nil {
			t.Fatalf("token: %v", err)
		}
		return tok["token"].(string)
	}
	call := func(tok, model string, stream bool) {
		body := `{"model":"` + model + `","messages":[{"role":"user","content":"hello"}]`
		if stream {
			body += `,"stream":true`
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body+"}"))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.handleV1(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s stream=%v: status=%d body=%s", model, stream, rec.Code, rec.Body.String())
		}
	}
	a, b := token("sac_a"), token("sac_b")
	call(a, "opencode-go/deepseek-v4.1-flash", false)
	call(a, "opencode-go/deepseek-v4.1-flash", true)
	call(b, "opencode-go/deepseek-v4.1-flash", false)
	call(a, "openai/gpt-4.1", false)

	got := sessions["opencode-go"]
	if len(got) != 3 || !strings.HasPrefix(got[0], "apteva-") || got[0] != got[1] || got[0] == got[2] {
		t.Fatalf("opencode sessions = %q", got)
	}
	if strings.Contains(got[0], "sac_a") {
		t.Fatalf("session leaks the subject: %q", got[0])
	}
	if s := sessions["openai"]; len(s) != 1 || s[0] != "" {
		t.Fatalf("openai got a session header: %q", s)
	}
}

// Billing apps that count calls settle one per completed request.
func TestSettlementPayloadCountsOneCallPerCompletedRequest(t *testing.T) {
	if q := settlementPayload(&UsageEvent{Status: "completed"}, false)["quantity"]; q != int64(1) {
		t.Fatalf("completed quantity = %v", q)
	}
	if q := settlementPayload(&UsageEvent{Status: "error"}, false)["quantity"]; q != int64(0) {
		t.Fatalf("failed quantity = %v", q)
	}
	if q := settlementPayload(&UsageEvent{Status: "completed"}, true)["quantity"]; q != int64(1) {
		t.Fatalf("partial quantity = %v", q)
	}
}
