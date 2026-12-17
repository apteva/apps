package main

// workspace.go — app views opened beside a chat.
//
// An agent may ask for a view to open with components[].workspace on
// conversations_send. That is only a hint: every reader's client decides
// whether to honour it, and saves what it shows here, per reader and per
// conversation, so the same tabs come back after a reload or on another
// device. The saved state holds opaque view keys and a pointer to the message
// that carries each card. It never holds component props.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	workspaceMaxTabs   = 32
	workspaceMaxClosed = 64
	workspaceMaxSeen   = 256
	workspaceTitleMax  = 80
)

var (
	workspaceKeyPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	workspaceSeenPattern = regexp.MustCompile(`^[0-9]{1,15}:[0-9]{1,2}$`)
	errWorkspaceStale    = errors.New("workspace changed elsewhere")
)

// cleanComponentWorkspace keeps a request only where a tab can show it: an
// installed app's display card. Questions and forms belong to their message,
// and Conversations' own widgets have no view to open, so their hint is
// dropped instead of failing the whole send.
func cleanComponentWorkspace(c Component) *ComponentWorkspace {
	w := c.Workspace
	if w == nil || c.Interaction != nil || strings.TrimSpace(c.App) == "conversations" {
		return nil
	}
	title := strings.Join(strings.Fields(w.Title), " ")
	if r := []rune(title); len(r) > workspaceTitleMax {
		title = strings.TrimSpace(string(r[:workspaceTitleMax]))
	}
	open := w.Open || w.Focus
	if !open && title == "" {
		return nil
	}
	return &ComponentWorkspace{Open: open, Focus: w.Focus, Title: title}
}

// WorkspaceTab points at one component of one message in the conversation.
type WorkspaceTab struct {
	Key       string `json:"key"`
	MessageID int64  `json:"message_id"`
	Index     int    `json:"index"`
	By        string `json:"by"`
	Pinned    bool   `json:"pinned,omitempty"`
}

type WorkspaceState struct {
	Tabs   []WorkspaceTab `json:"tabs"`
	Active string         `json:"active"`
	Mode   string         `json:"mode"`
	// Closed: views the reader closed. An agent request does not reopen them.
	Closed []string `json:"closed"`
	// Seen: agent requests already handled, as "<message id>:<component index>".
	Seen []string `json:"seen"`
}

type WorkspaceDocument struct {
	Revision int64          `json:"revision"`
	State    WorkspaceState `json:"state"`
	// Messages carry the cards of open tabs, so a tab comes back even when
	// its message is far up the history.
	Messages []Message `json:"messages"`
}

func emptyWorkspaceState() WorkspaceState {
	return WorkspaceState{Tabs: []WorkspaceTab{}, Mode: "side-panel", Closed: []string{}, Seen: []string{}}
}

// normalizeWorkspaceState bounds and validates what a client saves. Anything
// malformed is an error: this state is only ever written by our own client.
func normalizeWorkspaceState(in WorkspaceState) (WorkspaceState, error) {
	out := emptyWorkspaceState()
	if len(in.Tabs) > workspaceMaxTabs {
		return out, fmt.Errorf("at most %d tabs", workspaceMaxTabs)
	}
	seenKeys := map[string]bool{}
	for _, tab := range in.Tabs {
		if !workspaceKeyPattern.MatchString(tab.Key) || seenKeys[tab.Key] {
			return out, errors.New("invalid or repeated tab key")
		}
		if tab.MessageID <= 0 || tab.Index < 0 || tab.Index >= 20 {
			return out, errors.New("invalid tab source")
		}
		if tab.By != "agent" && tab.By != "user" {
			return out, errors.New("invalid tab origin")
		}
		seenKeys[tab.Key] = true
		out.Tabs = append(out.Tabs, tab)
	}
	if in.Active != "" && !seenKeys[in.Active] {
		return out, errors.New("active tab is not open")
	}
	out.Active = in.Active
	if out.Active == "" && len(out.Tabs) > 0 {
		out.Active = out.Tabs[0].Key
	}
	if in.Mode == "floating" {
		out.Mode = "floating"
	}
	closed := in.Closed
	if len(closed) > workspaceMaxClosed {
		closed = closed[len(closed)-workspaceMaxClosed:]
	}
	for _, key := range closed {
		if !workspaceKeyPattern.MatchString(key) {
			return out, errors.New("invalid closed key")
		}
		if !seenKeys[key] {
			out.Closed = append(out.Closed, key)
		}
	}
	seen := in.Seen
	if len(seen) > workspaceMaxSeen {
		seen = seen[len(seen)-workspaceMaxSeen:]
	}
	for _, entry := range seen {
		if !workspaceSeenPattern.MatchString(entry) {
			return out, errors.New("invalid seen entry")
		}
		out.Seen = append(out.Seen, entry)
	}
	return out, nil
}

func (s *store) Workspace(userID int64, conversationID string) (WorkspaceState, int64, error) {
	var raw string
	var revision int64
	err := s.db.QueryRow(`SELECT state_json, revision FROM conversation_workspaces WHERE user_id=? AND conversation_id=?`, userID, conversationID).Scan(&raw, &revision)
	if err == sql.ErrNoRows {
		return emptyWorkspaceState(), 0, nil
	}
	if err != nil {
		return emptyWorkspaceState(), 0, err
	}
	var state WorkspaceState
	if json.Unmarshal([]byte(raw), &state) != nil {
		return emptyWorkspaceState(), revision, nil
	}
	clean, err := normalizeWorkspaceState(state)
	if err != nil {
		return emptyWorkspaceState(), revision, nil
	}
	return clean, revision, nil
}

// SaveWorkspace stores state when revision is still the saved one, and
// returns the new revision. A stale revision returns errWorkspaceStale.
func (s *store) SaveWorkspace(userID int64, conversationID string, revision int64, state WorkspaceState) (int64, error) {
	clean, err := normalizeWorkspaceState(state)
	if err != nil {
		return 0, err
	}
	for _, tab := range clean.Tabs {
		var one int
		err := s.db.QueryRow(`SELECT 1 FROM messages WHERE id=? AND conversation_id=? AND inbox_only=0`, tab.MessageID, conversationID).Scan(&one)
		if err == sql.ErrNoRows {
			return 0, errors.New("tab message is not in this conversation")
		}
		if err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var result sql.Result
	if revision == 0 {
		result, err = s.db.Exec(`INSERT INTO conversation_workspaces (user_id, conversation_id, state_json, revision, updated_at)
			VALUES (?, ?, ?, 1, ?) ON CONFLICT (user_id, conversation_id) DO NOTHING`, userID, conversationID, string(raw), now)
	} else {
		result, err = s.db.Exec(`UPDATE conversation_workspaces SET state_json=?, revision=revision+1, updated_at=?
			WHERE user_id=? AND conversation_id=? AND revision=?`, string(raw), now, userID, conversationID, revision)
	}
	if err != nil {
		return 0, err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return 0, errWorkspaceStale
	}
	return revision + 1, nil
}

// workspaceDocument adds the messages behind the open tabs. A tab whose
// message is gone is dropped from what the client sees.
func (s *store) workspaceDocument(userID int64, conversationID string) (WorkspaceDocument, error) {
	state, revision, err := s.Workspace(userID, conversationID)
	doc := WorkspaceDocument{Revision: revision, State: state, Messages: []Message{}}
	if err != nil {
		return doc, err
	}
	kept, loaded := []WorkspaceTab{}, map[int64]bool{}
	for _, tab := range state.Tabs {
		if !loaded[tab.MessageID] {
			m, err := s.GetMessage(tab.MessageID)
			if err != nil || m.ConversationID != conversationID || m.InboxOnly {
				continue
			}
			loaded[tab.MessageID] = true
			doc.Messages = append(doc.Messages, *m)
		}
		kept = append(kept, tab)
	}
	doc.State.Tabs = kept
	if doc.State.Active != "" {
		found := false
		for _, tab := range kept {
			found = found || tab.Key == doc.State.Active
		}
		if !found {
			doc.State.Active = ""
			if len(kept) > 0 {
				doc.State.Active = kept[0].Key
			}
		}
	}
	return doc, nil
}

// GET  /workspace?chat_id=            → WorkspaceDocument
// POST /workspace {chat_id, revision, state} → WorkspaceDocument (409 when stale)
func (a *App) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	userID, _, err := requestIdentity(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		chatID := r.URL.Query().Get("chat_id")
		if chatID == "" {
			http.Error(w, "chat_id required", http.StatusBadRequest)
			return
		}
		if _, err := a.authorizeConversation(r, chatID); err != nil {
			http.Error(w, "conversation not found", http.StatusNotFound)
			return
		}
		doc, err := a.store.workspaceDocument(userID, chatID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, doc)
		return
	}
	var body struct {
		ChatID   string         `json:"chat_id"`
		Revision int64          `json:"revision"`
		State    WorkspaceState `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || body.ChatID == "" || body.Revision < 0 {
		http.Error(w, "chat_id, revision and state required", http.StatusBadRequest)
		return
	}
	if _, err := a.authorizeConversation(r, body.ChatID); err != nil {
		http.Error(w, "conversation not found", http.StatusNotFound)
		return
	}
	_, err = a.store.SaveWorkspace(userID, body.ChatID, body.Revision, body.State)
	status := http.StatusOK
	switch {
	case errors.Is(err, errWorkspaceStale):
		status = http.StatusConflict
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	doc, err := a.store.workspaceDocument(userID, body.ChatID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(doc)
}
