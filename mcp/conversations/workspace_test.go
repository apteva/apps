package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func viewKey(seed string) string { return strings.Repeat(seed, 64)[:64] }

func operatorWorkspace(t *testing.T, a *App, user int64, method, chat string, body any) (*httptest.ResponseRecorder, WorkspaceDocument) {
	t.Helper()
	raw, _ := json.Marshal(body)
	path := "/workspace"
	if method == http.MethodGet {
		path += "?chat_id=" + chat
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("X-Apteva-User-ID", fmt.Sprint(user))
	r.Header.Set("X-Apteva-Project-ID", testProject)
	w := httptest.NewRecorder()
	a.handleWorkspace(w, r)
	var doc WorkspaceDocument
	_ = json.Unmarshal(w.Body.Bytes(), &doc)
	return w, doc
}

func cardMessage(t *testing.T, a *App, conv string, title string) *Message {
	t.Helper()
	m, err := a.store.AppendMessage(&Message{ConversationID: conv, Role: "agent", AgentID: 41, Content: "Here it is.", Phase: "final",
		Components: []Component{{App: "view-fixture", Name: "preview-card", Props: map[string]any{"title": title},
			Resource:  &sdk.AppResourceRef{InstallID: 7, ResourceType: "preview.document", ResourceID: title},
			Workspace: &ComponentWorkspace{Open: true, Focus: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSendKeepsWorkspaceHintOnlyOnAppViews(t *testing.T) {
	a, ctx, _ := newTestEnv(t)
	conv := mkConversation(t, a, 41)
	boundConversationCaller(t, a, conv, 41)
	long := strings.Repeat("Long tab name ", 12)
	m := sendInteraction(t, a, ctx, conv, false,
		map[string]any{"app": "view-fixture", "name": "preview-card", "props": map[string]any{"title": "Dispatch"},
			"resource":  map[string]any{"app_install_id": 7, "resource_type": "preview.document", "resource_id": "dispatch"},
			"workspace": map[string]any{"focus": true, "title": "  " + long}},
		map[string]any{"app": "view-fixture", "name": "preview-card", "props": map[string]any{"title": "Plain"}, "workspace": map[string]any{}},
		interactionArgsWithWorkspace("tone"),
	)
	if len(m.Components) != 3 {
		t.Fatalf("components %+v", m.Components)
	}
	if own := cleanComponentWorkspace(Component{App: "conversations", Name: "reply-suggestions", Workspace: &ComponentWorkspace{Open: true}}); own != nil {
		t.Fatalf("Conversations' own widgets have no view to open: %+v", own)
	}
	hint := m.Components[0].Workspace
	if hint == nil || !hint.Open || !hint.Focus {
		t.Fatalf("focus must imply open: %+v", hint)
	}
	if n := len([]rune(hint.Title)); n == 0 || n > workspaceTitleMax || strings.HasPrefix(hint.Title, " ") {
		t.Fatalf("title not cleaned: %q", hint.Title)
	}
	for i := 1; i < 3; i++ {
		if m.Components[i].Workspace != nil {
			t.Fatalf("component %d kept a hint it cannot use: %+v", i, m.Components[i].Workspace)
		}
	}
	// The hint travels with the transcript so each reader's client can act on it.
	page, err := a.store.MessagePage(conv.ID, 0, 10)
	if err != nil || len(page.Messages) == 0 {
		t.Fatalf("transcript: %v", err)
	}
	raw, _ := json.Marshal(page.Messages[len(page.Messages)-1])
	if !strings.Contains(string(raw), `"workspace":{"open":true,"focus":true`) {
		t.Fatalf("transcript lost the hint: %s", raw)
	}
}

func interactionArgsWithWorkspace(id string) map[string]any {
	c := interactionArgs(id, false)
	c["workspace"] = map[string]any{"open": true, "focus": true}
	return c
}

func TestWorkspaceSavedPerReaderWithRevisions(t *testing.T) {
	a, _, _ := newTestEnv(t)
	conv := mkConversation(t, a, 41)
	other := mkConversation(t, a, 41)
	first, second := cardMessage(t, a, conv.ID, "dispatch"), cardMessage(t, a, conv.ID, "inventory")
	foreign := cardMessage(t, a, other.ID, "elsewhere")

	rec, doc := operatorWorkspace(t, a, 1, http.MethodGet, conv.ID, nil)
	if rec.Code != 200 || doc.Revision != 0 || len(doc.State.Tabs) != 0 || doc.State.Mode != "side-panel" {
		t.Fatalf("empty workspace: %d %s", rec.Code, rec.Body)
	}
	state := WorkspaceState{Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: first.ID, By: "agent"}, {Key: viewKey("b"), MessageID: second.ID, By: "user", Pinned: true}},
		Active: viewKey("b"), Mode: "floating", Closed: []string{viewKey("c")}, Seen: []string{fmt.Sprintf("%d:0", first.ID)}}
	rec, doc = operatorWorkspace(t, a, 1, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 0, "state": state})
	if rec.Code != 200 || doc.Revision != 1 || len(doc.State.Tabs) != 2 || doc.State.Active != viewKey("b") || doc.State.Mode != "floating" {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if len(doc.Messages) != 2 || doc.Messages[0].ID != first.ID || len(doc.Messages[0].Components) != 1 {
		t.Fatalf("open tabs must come back with their cards: %s", rec.Body)
	}
	// Another reader of the same conversation has their own workspace.
	if _, mine := operatorWorkspace(t, a, 1, http.MethodGet, conv.ID, nil); mine.Revision != 1 || len(mine.State.Tabs) != 2 || !mine.State.Tabs[1].Pinned {
		t.Fatalf("saved state not returned: %+v", mine)
	}
	if _, err := a.store.db.Exec(`INSERT INTO participants(conversation_id,user_id) VALUES(?,2)`, conv.ID); err != nil {
		t.Fatal(err)
	}
	if rec, theirs := operatorWorkspace(t, a, 2, http.MethodGet, conv.ID, nil); rec.Code != 200 || theirs.Revision != 0 || len(theirs.State.Tabs) != 0 {
		t.Fatalf("another reader saw this reader's tabs: %d %+v", rec.Code, theirs)
	}
	// A second device still on the old revision is refused and gets the current state.
	stale := WorkspaceState{Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: first.ID, By: "agent"}}, Active: viewKey("a")}
	rec, doc = operatorWorkspace(t, a, 1, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 0, "state": stale})
	if rec.Code != http.StatusConflict || doc.Revision != 1 || len(doc.State.Tabs) != 2 {
		t.Fatalf("stale save: %d %s", rec.Code, rec.Body)
	}
	rec, doc = operatorWorkspace(t, a, 1, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 1, "state": stale})
	if rec.Code != 200 || doc.Revision != 2 || len(doc.State.Tabs) != 1 || len(doc.Messages) != 1 {
		t.Fatalf("current save: %d %s", rec.Code, rec.Body)
	}
	// Tabs can only point at this conversation's own messages.
	leak := WorkspaceState{Tabs: []WorkspaceTab{{Key: viewKey("d"), MessageID: foreign.ID, By: "user"}}, Active: viewKey("d")}
	if rec, _ = operatorWorkspace(t, a, 1, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 2, "state": leak}); rec.Code != http.StatusBadRequest {
		t.Fatalf("tab from another conversation accepted: %d %s", rec.Code, rec.Body)
	}
	for name, bad := range map[string]WorkspaceState{
		"key":    {Tabs: []WorkspaceTab{{Key: "not-a-key", MessageID: first.ID, By: "user"}}},
		"origin": {Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: first.ID, By: "admin"}}},
		"active": {Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: first.ID, By: "user"}}, Active: viewKey("e")},
		"seen":   {Seen: []string{"<script>"}},
		"repeat": {Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: first.ID, By: "user"}, {Key: viewKey("a"), MessageID: second.ID, By: "user"}}},
	} {
		if rec, _ = operatorWorkspace(t, a, 1, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 2, "state": bad}); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: malformed state accepted: %d %s", name, rec.Code, rec.Body)
		}
	}
	// Someone outside the conversation gets nothing, read or write.
	if rec, _ = operatorWorkspace(t, a, 999, http.MethodGet, conv.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider read: %d", rec.Code)
	}
	if rec, _ = operatorWorkspace(t, a, 999, http.MethodPost, conv.ID, map[string]any{"chat_id": conv.ID, "revision": 0, "state": stale}); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider write: %d", rec.Code)
	}
	// Deleting the conversation removes every reader's saved views.
	if err := a.store.DeleteConversation(conv.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := a.store.db.QueryRow(`SELECT COUNT(*) FROM conversation_workspaces WHERE conversation_id=?`, conv.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("saved views outlived the conversation: %d %v", left, err)
	}
}

func TestWorkspaceForVisitorsStaysInTheirOwnChat(t *testing.T) {
	a, _, _ := newTestEnv(t)
	create := func(subject string) Conversation {
		t.Helper()
		rec := visitorRequest(a, subject, "POST", "/chats", map[string]any{"agent_ids": []int{41}, "lead_agent_id": 41, "conversation_key": "same", "title": subject}, visitorActions)
		var c Conversation
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &c) != nil {
			t.Fatalf("create %s: %d %s", subject, rec.Code, rec.Body)
		}
		return c
	}
	alice, bob := create("alice"), create("bob")
	card := cardMessage(t, a, alice.ID, "dispatch")
	state := WorkspaceState{Tabs: []WorkspaceTab{{Key: viewKey("a"), MessageID: card.ID, By: "user"}}, Active: viewKey("a")}
	rec := visitorRequest(a, "alice", "POST", "/workspace", map[string]any{"chat_id": alice.ID, "revision": 0, "state": state}, visitorActions)
	if rec.Code != 200 {
		t.Fatalf("visitor save in own chat: %d %s", rec.Code, rec.Body)
	}
	var doc WorkspaceDocument
	rec = visitorRequest(a, "alice", "GET", "/workspace?chat_id="+alice.ID, nil, visitorActions)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &doc) != nil || len(doc.State.Tabs) != 1 || len(doc.Messages) != 1 {
		t.Fatalf("visitor read own chat: %d %s", rec.Code, rec.Body)
	}
	operator, _ := a.store.CreateConversation(CreateConversationInput{ProjectID: testProject, LeadAgentID: 41, OwnerUserID: 1})
	for _, chat := range []string{bob.ID, operator.ID} {
		if rec := visitorRequest(a, "alice", "GET", "/workspace?chat_id="+chat, nil, visitorActions); rec.Code < 400 {
			t.Fatalf("visitor read another chat's views: %d", rec.Code)
		}
		if rec := visitorRequest(a, "alice", "POST", "/workspace", map[string]any{"chat_id": chat, "revision": 0, "state": emptyWorkspaceState()}, visitorActions); rec.Code < 400 {
			t.Fatalf("visitor wrote another chat's views: %d", rec.Code)
		}
	}
	// The two routes ride on permissions visitor tokens already carry.
	if rec := visitorRequest(a, "alice", "GET", "/workspace?chat_id="+alice.ID, nil, []string{"chat.read"}); rec.Code < 400 {
		t.Fatal("reading saved views requires message.read")
	}
	if rec := visitorRequest(a, "alice", "POST", "/workspace", map[string]any{"chat_id": alice.ID, "revision": 1, "state": state}, []string{"message.read"}); rec.Code < 400 {
		t.Fatal("saving views requires chat.seen")
	}
}

func TestDisplaySettingsReportWhoGetsAgentViews(t *testing.T) {
	a, _, _ := newTestEnv(t)
	r := httptest.NewRequest(http.MethodGet, "/display-settings", nil)
	if got := a.displaySettings(r).AgentViews; got != "operator" {
		t.Fatalf("default agent views %q", got)
	}
}
