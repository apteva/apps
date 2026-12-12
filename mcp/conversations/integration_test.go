//go:build integration

package main

// Tier 2 — the real binary, real HTTP. Boot the sidecar, talk MCP +
// REST. Validates the SDK wiring tier 1 cannot see: manifest parsing
// at boot, migrations applied to a fresh on-disk DB, JSON-RPC
// dispatch, route mounting (including the reserved-prefix guard
// against the real mux), /health, and caller-header auth.
//
// Run with:  go test -tags integration ./...

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// mcpErr calls a tool expecting a tool-level failure and returns the
// JSON-RPC error message (tool errors surface as code -32000 through
// the real dispatch, which the testkit helpers treat as fatal).
func mcpErr(t *testing.T, sc *tk.Sidecar, tool string, args map[string]any, agentID int64) string {
	return mcpErrAsThread(t, sc, tool, args, agentID, "main")
}

func mcpErrAsThread(t *testing.T, sc *tk.Sidecar, tool string, args map[string]any, agentID int64, threadID string) string {
	t.Helper()
	msg, ok := mcpCallAsThread(t, sc, tool, args, agentID, threadID)
	if ok {
		t.Fatalf("%s: expected a tool error, got success", tool)
	}
	return msg
}

// mcpOKAsThread calls a tool expecting success and returns its result text.
func mcpOKAsThread(t *testing.T, sc *tk.Sidecar, tool string, args map[string]any, agentID int64, threadID string) string {
	t.Helper()
	text, ok := mcpCallAsThread(t, sc, tool, args, agentID, threadID)
	if !ok {
		t.Fatalf("%s: %s", tool, text)
	}
	return text
}

func mcpCallAsThread(t *testing.T, sc *tk.Sidecar, tool string, args map[string]any, agentID int64, threadID string) (string, bool) {
	t.Helper()
	return mcpCallWithTrace(t, sc, tool, args, agentID, threadID, "")
}

func mcpCallWithTrace(t *testing.T, sc *tk.Sidecar, tool string, args map[string]any, agentID int64, threadID, trace string) (string, bool) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	req, _ := http.NewRequest("POST", sc.URL()+"/mcp", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sc.Token())
	if agentID != 0 {
		req.Header.Set("X-Apteva-Caller-Agent", strconv.FormatInt(agentID, 10))
		req.Header.Set("X-Apteva-Caller-Thread", threadID)
		if trace != "" {
			req.Header.Set(sdk.HeaderActivityTrace, trace)
			req.Header.Set("X-Apteva-Tool-Call-ID", "reused-provider-id")
		}
		req.Header.Set("X-Apteva-Project-ID", itProject)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("mcp request: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Error != nil {
		return out.Error.Message, false
	}
	return string(out.Result), true
}

type telegramGatewayFixture struct {
	mu             sync.Mutex
	webhookURL     string
	webhookSecret  string
	sent           []map[string]any
	nextMessageID  int64
	ensureEventIDs []string
	threadPaths    []string
	threadEvents   int
}

func spawnTelegramHTTPTestSidecar(t *testing.T) (*tk.Sidecar, *telegramGatewayFixture) {
	t.Helper()
	fixture := &telegramGatewayFixture{nextMessageID: 900}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/apps/callback/whoami":
			_, _ = w.Write([]byte(`{"app_name":"conversations","version":"0.13.1","install_id":77,"project_id":"","public_url":"https://agents.example.test","bindings":{"telegram_bot":{"ids":[9],"default_id":9}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/apps/callback/connections/9":
			_, _ = w.Write([]byte(`{"id":9,"app_slug":"telegram","name":"Test bot","status":"active","project_id":"test-proj"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/apps/callback/agents":
			_, _ = w.Write([]byte(`[{"id":41,"name":"Test","status":"running","project_id":"test-proj","attached_to_caller":true}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/apps/callback/integrations/9/execute":
			var body struct {
				Tool  string         `json:"tool"`
				Input map[string]any `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			var data json.RawMessage
			switch body.Tool {
			case "get_me":
				data = json.RawMessage(`{"ok":true,"result":{"id":998877,"username":"sidecar_test_bot"}}`)
			case "set_webhook":
				fixture.webhookURL, _ = body.Input["url"].(string)
				fixture.webhookSecret, _ = body.Input["secret_token"].(string)
				data = json.RawMessage(`{"ok":true,"result":true}`)
			case "get_webhook_info":
				data = json.RawMessage(fmt.Sprintf(`{"ok":true,"result":{"url":%q,"pending_update_count":0}}`, fixture.webhookURL))
			case "delete_webhook":
				fixture.webhookURL = ""
				data = json.RawMessage(`{"ok":true,"result":true}`)
			case "send_message":
				fixture.sent = append(fixture.sent, body.Input)
				fixture.nextMessageID++
				data = json.RawMessage(fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, fixture.nextMessageID))
			case "edit_message_text", "answer_callback_query":
				data = json.RawMessage(`{"ok":true,"result":true}`)
			default:
				http.Error(w, "unexpected tool", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "status": 200, "data": data})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/apps/callback/threads/"):
			var body struct {
				AgentID  int64  `json:"agent_id"`
				ThreadID string `json:"thread_id"`
				Events   []struct {
					ID string `json:"id"`
				} `json:"events"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			accepted := make([]string, 0, len(body.Events))
			fixture.mu.Lock()
			fixture.threadPaths = append(fixture.threadPaths, r.URL.Path)
			for _, event := range body.Events {
				accepted = append(accepted, event.ID)
				fixture.ensureEventIDs = append(fixture.ensureEventIDs, event.ID)
			}
			fixture.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "created",
				"thread": map[string]any{"agent_id": body.AgentID, "thread_id": body.ThreadID},
				"events": map[string]any{"accepted": accepted},
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/apps/callback/agents/"):
			fixture.mu.Lock()
			fixture.threadEvents++
			fixture.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.Error(w, "offline", http.StatusBadGateway)
		}
	}))
	t.Cleanup(gateway.Close)
	return tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL)), fixture
}

const itProject = "test-proj"

func itHTTP(sc *tk.Sidecar, method, path string, body, out any) *tk.Response {
	return sc.RequestWithHeaders(method, path, body, out, map[string]string{
		"X-User-ID": "1", "X-Apteva-Project-ID": itProject,
	})
}

func spawnHTTPTestSidecar(t *testing.T) *tk.Sidecar {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/apps/callback/agents" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":41,"name":"Test","status":"running","project_id":"test-proj","attached_to_caller":true}]`))
			return
		}
		http.Error(w, "offline", http.StatusBadGateway)
	}))
	t.Cleanup(gateway.Close)
	return tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL))
}

func TestSidecar_BootsAndHealthOK(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject))
	var got map[string]any
	resp := sc.GET("/health", &got)
	if resp.Status != 200 {
		t.Fatalf("status=%d", resp.Status)
	}
	if got["ok"] != true {
		t.Errorf("/health body=%v", got)
	}
}

func TestSidecar_ServesPackagedMobileSurface(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject))
	response := sc.GET("/ui/surfaces/conversations.json", nil)
	if response.Status != http.StatusOK {
		t.Fatalf("surface status=%d body=%s", response.Status, response.Body)
	}
	surface, err := sdk.ParseNativeSurface(response.Body)
	if err != nil {
		t.Fatalf("parse packaged surface: %v", err)
	}
	if err := sdk.ValidateNativeSurfaceForDescriptor(surface, (&App{}).Manifest().Provides.UISurfaces[0]); err != nil {
		t.Fatalf("validate packaged surface: %v", err)
	}
}

// The 0.5.x agent contract end-to-end over real JSON-RPC: create
// (title-idempotent) → alert into it → list with query → history.
func TestSidecar_AgentToolFlow(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject))

	created := sc.MCPAs("create",
		map[string]any{"title": "Infra monitoring"}, 41, "main", itProject)
	convID, _ := created["conversation_id"].(string)
	if convID == "" || created["created"] != true {
		t.Fatalf("create = %v", created)
	}
	again := sc.MCPAs("create",
		map[string]any{"title": "infra MONITORING"}, 41, "main", itProject)
	if again["conversation_id"] != convID || again["created"] != false {
		t.Fatalf("second create = %v, want reuse of %s", again, convID)
	}

	alerted := sc.MCPAs("alert", map[string]any{
		"conversation_id": convID, "text": "disk almost full", "severity": "warn",
	}, 41, "main", itProject)
	if _, ok := alerted["message_id"]; !ok {
		t.Fatalf("alert = %v", alerted)
	}

	listed := sc.MCPAs("list",
		map[string]any{"query": "infra"}, 41, "main", itProject)
	conversations, _ := listed["conversations"].([]any)
	if len(conversations) != 1 {
		t.Fatalf("list query = %v, want exactly the monitoring conversation", listed)
	}

	history := sc.MCPAs("history",
		map[string]any{"conversation_id": convID}, 41, "main", itProject)
	if !strings.Contains(fmt.Sprint(history), "disk almost full") {
		t.Fatalf("history missing the alert: %v", history)
	}
}

func TestSidecar_FirstChatIsAnsweredByMainWhichStaysGlobal(t *testing.T) {
	sc := spawnHTTPTestSidecar(t)
	create := func(title string) string {
		t.Helper()
		var conv map[string]any
		if resp := itHTTP(sc, "POST", "/chats", map[string]any{"agent_id": 41, "title": title}, &conv); resp.Status != http.StatusOK {
			t.Fatalf("create %s: %d %s", title, resp.Status, resp.Body)
		}
		id, _ := conv["id"].(string)
		return id
	}
	mainID := create("Everyday")
	if resp := itHTTP(sc, "POST", "/messages?chat_id="+mainID, map[string]any{"content": "hello", "client_message_id": "m-1"}, nil); resp.Status != http.StatusOK {
		t.Fatalf("post: %d %s", resp.Status, resp.Body)
	}
	otherID := create("Side task")
	if resp := itHTTP(sc, "POST", "/messages?chat_id="+otherID, map[string]any{"content": "side", "client_message_id": "o-1"}, nil); resp.Status != http.StatusOK {
		t.Fatalf("post: %d %s", resp.Status, resp.Body)
	}

	listed, _ := json.Marshal(sc.MCPAs("list", map[string]any{}, 41, "main", itProject))
	if !strings.Contains(string(listed), "main_conversation_id") || !strings.Contains(string(listed), mainID) {
		t.Fatalf("main list result lacks its conversation: %s", listed)
	}
	sc.MCPAs("send", map[string]any{"conversation_id": mainID, "text": "Answered from main", "phase": "final"}, 41, "main", itProject)
	var transcript []map[string]any
	if resp := itHTTP(sc, http.MethodGet, "/messages?chat_id="+mainID, nil, &transcript); resp.Status != http.StatusOK {
		t.Fatalf("transcript: %d", resp.Status)
	}
	found := false
	for _, row := range transcript {
		found = found || (row["content"] == "Answered from main" && row["thread_id"] == "main")
	}
	if !found {
		t.Fatalf("main reply missing from its conversation: %+v", transcript)
	}
	if msg := mcpErrAsThread(t, sc, "send", map[string]any{"conversation_id": otherID, "text": "not mine"}, 41, "main"); !strings.Contains(msg, "mapped conversation thread") {
		t.Fatalf("main ordinary reply in another conversation error=%q", msg)
	}
	if msg := mcpErrAsThread(t, sc, "send", map[string]any{"conversation_id": mainID, "text": "cross"}, 41, conversationThreadID(otherID)); !strings.Contains(msg, "belongs to conversation "+otherID) {
		t.Fatalf("chat thread crossed into main's conversation: %q", msg)
	}
}

func TestSidecar_PersistedConversationThreadCannotCrossOrManageGlobally(t *testing.T) {
	sc := spawnHTTPTestSidecar(t)
	create := func(title string) string {
		t.Helper()
		var conv map[string]any
		if resp := itHTTP(sc, "POST", "/chats", map[string]any{
			"agent_id": 41, "title": title,
		}, &conv); resp.Status != http.StatusOK {
			t.Fatalf("create %s: %d %s", title, resp.Status, resp.Body)
		}
		id, _ := conv["id"].(string)
		return id
	}
	// The agent's first operator chat is answered by main (v0.27). Give main
	// its conversation first so this test exercises a chat-* thread binding.
	mainID := create("Main conversation")
	if resp := itHTTP(sc, "POST", "/messages?chat_id="+mainID, map[string]any{
		"content": "claim main", "client_message_id": "main-1",
	}, nil); resp.Status != http.StatusOK {
		t.Fatalf("claim main: %d %s", resp.Status, resp.Body)
	}
	ownedID := create("Owned conversation")
	targetID := create("Other conversation")

	// The callback fixture intentionally cannot spawn Core. Conversations must
	// still persist the ownership binding before the attempt, so there is no
	// first-turn window in which this chat thread looks global.
	if resp := itHTTP(sc, "POST", "/messages?chat_id="+ownedID, map[string]any{
		"content": "establish the owning thread", "client_message_id": "bind-1",
	}, nil); resp.Status != http.StatusOK {
		t.Fatalf("bind via inbound message: %d %s", resp.Status, resp.Body)
	}
	threadID := conversationThreadID(ownedID)
	for tool, args := range map[string]map[string]any{
		"send":   {"conversation_id": targetID, "text": "escape"},
		"alert":  {"conversation_id": targetID, "text": "escape", "severity": "error"},
		"report": {"conversation_id": targetID, "title": "Escape", "summary": "Wrong conversation"},
	} {
		msg := mcpErrAsThread(t, sc, tool, args, 41, threadID)
		if !strings.Contains(msg, "belongs to conversation "+ownedID) {
			t.Fatalf("%s cross-conversation error=%q", tool, msg)
		}
	}
	if msg := mcpErrAsThread(t, sc, "create", map[string]any{"title": "Forbidden"}, 41, threadID); !strings.Contains(msg, "parent/main") {
		t.Fatalf("create bound-thread error=%q", msg)
	}
	// Reading another conversation the same person can open is allowed.
	if out := mcpOKAsThread(t, sc, "history", map[string]any{"conversation_id": targetID}, 41, threadID); !strings.Contains(out, "Other conversation") {
		t.Fatalf("cross read result=%s", out)
	}
	if out := mcpOKAsThread(t, sc, "list", map[string]any{}, 41, threadID); !strings.Contains(out, targetID) {
		t.Fatalf("bound-thread list=%s", out)
	}

	var targetTranscript []map[string]any
	var rpc struct {
		Error any
	}
	resp := sc.RequestWithHeaders("POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "report", "arguments": map[string]any{
			"conversation_id": ownedID, "title": "Work complete", "summary": "The requested work is complete.",
		}},
	}, &rpc, map[string]string{
		"Authorization": "Bearer " + sc.Token(), "X-Apteva-Caller-Agent": "41",
		"X-Apteva-Caller-Thread": threadID, "X-Apteva-Project-ID": itProject,
	})
	if resp.Status != http.StatusOK || rpc.Error != nil {
		t.Fatalf("bound report: %d %s", resp.Status, resp.Body)
	}
	if resp := itHTTP(sc, "GET", "/messages?chat_id="+targetID, nil, &targetTranscript); resp.Status != http.StatusOK {
		t.Fatalf("target transcript: %d %s", resp.Status, resp.Body)
	}
	if len(targetTranscript) != 0 {
		t.Fatalf("cross-conversation attempts wrote target transcript: %v", targetTranscript)
	}
}

// Omitting conversation_id must return the teaching error — through
// the real JSON-RPC error surface, not just the in-process handler.
func TestSidecar_AlertWithoutConversationTeachesFlow(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject))
	msg := mcpErr(t, sc, "alert", map[string]any{"text": "orphan"}, 41)
	if !strings.Contains(msg, "conversation_id or topic required") || !strings.Contains(msg, "reuse or create") {
		t.Fatalf("error = %q, want guidance on addressing a conversation or topic", msg)
	}
}

// Fail-closed without caller headers: the platform gateway always
// stamps them; a bare call must not write.
func TestSidecar_AnonymousCallerRefused(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject))
	msg := mcpErr(t, sc, "create", map[string]any{"title": "Anon"}, 0)
	if !strings.Contains(strings.ToLower(msg), "caller identity") {
		t.Fatalf("error = %q, want caller-identity refusal", msg)
	}
}

// The dashboard-facing REST surface against the real mux: user chat
// creation, message append + read-back, inbox visibility, dismissal.
func TestSidecar_HTTPSurface(t *testing.T) {
	sc := spawnHTTPTestSidecar(t)

	var conv map[string]any
	if resp := itHTTP(sc, "POST", "/chats", map[string]any{
		"agent_id": 41, "title": "Ops chat", "project_id": itProject,
	}, &conv); resp.Status != 200 {
		t.Fatalf("create chat: %d %s", resp.Status, resp.Body)
	}
	convID, _ := conv["id"].(string)
	if convID == "" {
		t.Fatalf("chat = %v", conv)
	}

	var msg map[string]any
	if resp := itHTTP(sc, "POST", "/messages?chat_id="+convID, map[string]any{
		"content": "hello over real HTTP", "client_message_id": "it-1",
	}, &msg); resp.Status != 200 {
		t.Fatalf("post message: %d %s", resp.Status, resp.Body)
	}

	var transcript []map[string]any
	if resp := itHTTP(sc, "GET", "/messages?chat_id="+convID, nil, &transcript); resp.Status != 200 {
		t.Fatalf("get messages: %d", resp.Status)
	}
	// Agent delivery failure is stored in the retry ledger, not copied into
	// the human transcript. The one durable user row remains visible.
	if len(transcript) != 1 || transcript[0]["content"] != "hello over real HTTP" {
		t.Fatalf("transcript = %v", transcript)
	}

	// An MCP-raised alert shows up in the REST inbox — the two
	// surfaces share one store in the real binary too.
	alerted := sc.MCPAs("alert", map[string]any{
		"conversation_id": convID, "text": "http-tier alert", "severity": "error",
	}, 41, "main", itProject)
	messageID, ok := alerted["message_id"].(float64)
	if !ok {
		t.Fatalf("alert = %v", alerted)
	}

	var inbox []map[string]any
	if resp := itHTTP(sc, "GET", "/inbox?limit=10", nil, &inbox); resp.Status != 200 {
		t.Fatalf("inbox: %d", resp.Status)
	}
	if len(inbox) != 1 {
		t.Fatalf("inbox = %v, want the alert", inbox)
	}

	var dismissed map[string]any
	if resp := itHTTP(sc, "POST", "/message-dismiss", map[string]any{
		"message_id": int64(messageID),
	}, &dismissed); resp.Status != 200 {
		t.Fatalf("dismiss: %d %s", resp.Status, resp.Body)
	}
	if resp := itHTTP(sc, "GET", "/inbox?limit=10", nil, &inbox); resp.Status != 200 || len(inbox) != 0 {
		t.Fatalf("inbox after dismiss = %v (status %d), want empty", inbox, resp.Status)
	}
}

// Public audience (0.6.0) through the real binary: keyed creation is
// public find-or-create, inbox kinds are refused via real JSON-RPC,
// and replying still works.
func TestSidecar_PublicConversationFlow(t *testing.T) {
	sc := spawnHTTPTestSidecar(t)

	create := func() map[string]any {
		var conv map[string]any
		if resp := itHTTP(sc, "POST", "/chats", map[string]any{
			"agent_id": 41, "title": "Visitor", "conversation_key": "app:webchat:v-1",
		}, &conv); resp.Status != 200 {
			t.Fatalf("keyed create: %d %s", resp.Status, resp.Body)
		}
		return conv
	}
	conv := create()
	convID, _ := conv["id"].(string)
	if conv["audience"] != "public" || convID == "" {
		t.Fatalf("keyed create = %v, want public", conv)
	}
	if again := create(); again["id"] != convID {
		t.Fatalf("keyed create minted a duplicate: %v vs %v", again["id"], convID)
	}

	msg := mcpErr(t, sc, "alert", map[string]any{
		"conversation_id": convID, "text": "internal", "severity": "error",
	}, 41)
	if !strings.Contains(msg, "operator conversation") {
		t.Fatalf("alert into public = %q, want operator-conversation refusal", msg)
	}

	sent := sc.MCPAs("send", map[string]any{
		"conversation_id": convID, "text": "Happy to help!",
	}, 41, "chat-"+convID, itProject)
	if _, ok := sent["message_id"]; !ok {
		t.Fatalf("send into public conversation = %v", sent)
	}
}

func TestSidecar_TelegramPublicOnboardingWebhookAndOutboundFlow(t *testing.T) {
	sc, fixture := spawnTelegramHTTPTestSidecar(t)
	var enabled map[string]any
	if resp := itHTTP(sc, http.MethodPost, "/telegram-connections", map[string]any{"connection_id": 9}, &enabled); resp.Status != http.StatusOK {
		t.Fatalf("enable Telegram: %d %s", resp.Status, resp.Body)
	}
	var policy map[string]any
	if resp := itHTTP(sc, http.MethodPost, "/telegram-intake", map[string]any{
		"connection_id": 9, "mode": "public", "default_agent_id": 41,
		"default_title": "Telegram support", "require_group_mention": true,
	}, &policy); resp.Status != http.StatusOK {
		t.Fatalf("configure intake: %d %s", resp.Status, resp.Body)
	}

	fixture.mu.Lock()
	webhookURL, webhookSecret := fixture.webhookURL, fixture.webhookSecret
	fixture.mu.Unlock()
	parsed, err := url.Parse(webhookURL)
	if err != nil || webhookSecret == "" {
		t.Fatalf("captured webhook url=%q secret-set=%t err=%v", webhookURL, webhookSecret != "", err)
	}
	key := path.Base(parsed.Path)
	payload := `{"update_id":501,"message":{"message_id":77,"from":{"id":12345,"username":"operator"},"chat":{"id":12345,"type":"private"},"text":"real sidecar inbound"}}`
	req, _ := http.NewRequest(http.MethodPost, sc.URL()+"/telegram-webhook/"+key, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", webhookSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Telegram webhook: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Telegram webhook status=%d", resp.StatusCode)
	}
	var routes struct {
		Bindings []map[string]any `json:"bindings"`
	}
	if got := itHTTP(sc, http.MethodGet, "/telegram-bindings", nil, &routes); got.Status != http.StatusOK || len(routes.Bindings) != 1 {
		t.Fatalf("auto-created route: %d %s %+v", got.Status, got.Body, routes)
	}
	convID, _ := routes.Bindings[0]["conversation_id"].(string)
	if convID == "" || routes.Bindings[0]["audience"] != "public" || routes.Bindings[0]["access_mode"] != "public" {
		t.Fatalf("auto-created generic conversation route = %+v", routes.Bindings[0])
	}

	var transcript []map[string]any
	if got := itHTTP(sc, http.MethodGet, "/messages?chat_id="+convID, nil, &transcript); got.Status != http.StatusOK {
		t.Fatalf("transcript: %d %s", got.Status, got.Body)
	}
	if len(transcript) == 0 || transcript[0]["content"] != "real sidecar inbound" {
		t.Fatalf("Telegram transcript = %+v", transcript)
	}

	sc.MCPAs("send", map[string]any{"conversation_id": convID, "text": "real sidecar outbound"}, 41, conversationThreadID(convID), itProject)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		fixture.mu.Lock()
		ready := len(fixture.sent) == 1 && len(fixture.ensureEventIDs) == 1
		fixture.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.ensureEventIDs) != 1 || fixture.threadEvents != 0 ||
		!strings.Contains(fixture.ensureEventIDs[0], ":message:1:agent:41") ||
		len(fixture.threadPaths) != 1 || fixture.threadPaths[0] != "/api/apps/callback/threads/ensure" {
		t.Fatalf("atomic inbound delivery: paths=%v ensure ids=%v follow-up thread events=%d",
			fixture.threadPaths, fixture.ensureEventIDs, fixture.threadEvents)
	}
	if len(fixture.sent) != 1 || fixture.sent[0]["chat_id"] != "12345" || fixture.sent[0]["text"] != "real sidecar outbound" || fixture.sent[0]["parse_mode"] != "HTML" {
		t.Fatalf("Telegram outbound = %+v", fixture.sent)
	}
}

// Exercise the executable's asynchronous delivery and SDK outbox workers.
func TestSidecar_ConversationActivityRoundTrip(t *testing.T) {
	manifest := (&App{}).Manifest()
	signals := make(chan *sdk.ProjectedActivity, 8)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/apps/callback/agents":
			_, _ = w.Write([]byte(`[{"id":41,"name":"Test","status":"running","project_id":"test-proj","attached_to_caller":true}]`))
		case "/api/apps/callback/agents/41/event":
			var receipt sdk.AgentEventReceipt
			if err := json.NewDecoder(r.Body).Decode(&receipt); err != nil || receipt.SourceEventID == "" || receipt.ThreadID != "main" {
				t.Errorf("unexpected tracked event: %+v %v", receipt, err)
				w.WriteHeader(400)
				return
			}
			receipt.Accepted = true
			_ = json.NewEncoder(w).Encode(receipt)
		case "/api/app-events/internal/emit":
			var event struct {
				Project string          `json:"project_id"`
				Topic   string          `json:"topic"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil || event.Project != itProject {
				t.Errorf("invalid event scope: %q, %v", event.Project, err)
				w.WriteHeader(400)
				return
			}
			e, err := manifest.Provides.ProjectActivity(manifest.Name, event.Topic, event.Data)
			if err != nil {
				t.Error(err)
			}
			if e != nil {
				signals <- e
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gateway.Close)
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID(itProject), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL))
	var c Conversation
	if r := itHTTP(sc, "POST", "/chats", map[string]any{"agent_id": 41}, &c); r.Status != 200 {
		t.Fatal(r.Status)
	}
	if r := itHTTP(sc, "POST", "/messages?chat_id="+c.ID, map[string]any{"content": "PRIVATE request"}, nil); r.Status != 200 {
		t.Fatal(r.Status)
	}
	expect := func(kind string) {
		t.Helper()
		select {
		case e := <-signals:
			if kind == "conversation.outbound" && e.Metadata.TraceID != "trace-for-send" {
				t.Fatalf("outbound trace %q", e.Metadata.TraceID)
			}
			if e.Type != kind || e.AgentID != 41 || e.Metadata.Conversation.ConversationID != c.ID {
				t.Fatalf("expected %s, got %+v", kind, e)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
	expect("conversation.routed")
	if result, ok := mcpCallWithTrace(t, sc, "send", map[string]any{"conversation_id": c.ID, "text": "PRIVATE answer"}, 41, "main", "trace-for-send"); !ok {
		t.Fatal(result)
	}
	expect("conversation.outbound")
}
