package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Cross-chat context. A thread may read another operator conversation when
// every person who can open the thread's own conversation in the app can also
// open that one, so reading never moves one operator's private chat in front
// of another. Notes and room mentions let an agent ask another conversation's
// thread, or another room participant, for something; both are capped in agent
// hops since a person last wrote, so two agents cannot keep waking each other.

const (
	sendKindNote = "note"
	// maxAgentHops is how many agent-to-agent deliveries one person's message
	// can lead to, counted in each conversation since a person last wrote there.
	maxAgentHops = 3
	// crossReadLimit is the default page when reading a conversation the caller
	// could not read before cross-chat context: its latest messages.
	crossReadLimit = 30
)

// viewerScope is who can open a conversation in the app: everyone in the
// project (owner 0), or its owner plus the people added to it.
type viewerScope struct {
	everyone bool
	users    []int64
}

func (s *store) conversationViewers(conv *Conversation) (viewerScope, error) {
	if conv.OwnerUserID == 0 {
		return viewerScope{everyone: true}, nil
	}
	scope := viewerScope{users: []int64{conv.OwnerUserID}}
	rows, err := s.db.Query(`SELECT DISTINCT user_id FROM participants WHERE conversation_id=? AND user_id>0 AND user_id!=?`, conv.ID, conv.OwnerUserID)
	if err != nil {
		return scope, err
	}
	defer rows.Close()
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			return scope, err
		}
		scope.users = append(scope.users, user)
	}
	return scope, rows.Err()
}

// visibilitySQL is the condition, on conversations c, that every viewer in
// scope can open c: a project-wide conversation, or one each viewer owns or
// was added to.
func (v viewerScope) visibilitySQL() (string, []any) {
	if v.everyone || len(v.users) == 0 {
		return "c.owner_user_id = 0", nil
	}
	var parts []string
	var args []any
	for _, user := range v.users {
		parts = append(parts, "(c.owner_user_id = ? OR EXISTS (SELECT 1 FROM participants vu WHERE vu.conversation_id = c.id AND vu.user_id = ?))")
		args = append(args, user, user)
	}
	return "(c.owner_user_id = 0 OR (" + strings.Join(parts, " AND ") + "))", args
}

// readerScope is the people a caller reads for: those who can open the
// conversation it answers. One rule for every thread that answers a
// conversation: a conversation thread answers the one it is bound to, and main
// answers the one main routing gives it. Main without a conversation reads
// only what everyone in the project can open. Other unbound threads (workers)
// and visitor-facing threads get no cross reads.
func (a *App) readerScope(from *callIdentity) (viewerScope, error) {
	if from.ProjectID == "" {
		return viewerScope{}, errors.New("reading other conversations needs an authenticated project")
	}
	conv, err := a.boundConversation(from)
	if err != nil {
		return viewerScope{}, err
	}
	if conv == nil {
		if from.ThreadID != mainThreadID {
			return viewerScope{}, errors.New("only main and conversation threads read other conversations; report back to the thread that started you")
		}
		if conv = a.sourceConversation(from); conv == nil {
			return viewerScope{everyone: true}, nil
		}
	}
	if conv.Audience == "public" {
		return viewerScope{}, fmt.Errorf("%q is a visitor conversation: its thread reads and writes only that conversation", conv.Title)
	}
	return a.store.conversationViewers(conv)
}

// requireReadable authorizes conversations_history. Anything the caller could
// read before (requireParticipant) stays readable. Otherwise the conversation
// must be an operator conversation in the caller's project that everyone who
// sees the caller's output can open. cross reports that second case.
func (a *App) requireReadable(from *callIdentity, conversationID string) (conv *Conversation, cross bool, err error) {
	conv, ownErr := a.requireParticipant(from, conversationID)
	if ownErr == nil {
		return conv, false, nil
	}
	conv, err = a.requireCrossTarget(from, conversationID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return nil, false, ownErr
		}
		return nil, false, err
	}
	return conv, true, nil
}

// requireCrossTarget checks that the caller may read, and leave a note in,
// another operator conversation.
func (a *App) requireCrossTarget(from *callIdentity, conversationID string) (*Conversation, error) {
	conv, err := a.store.GetConversation(conversationID)
	if err != nil || from.ProjectID == "" || conv.ProjectID != from.ProjectID {
		return nil, fmt.Errorf("conversation not found: %s", conversationID)
	}
	if conv.Audience == "public" {
		return nil, fmt.Errorf("%q is a visitor conversation: other threads cannot read it or leave notes in it", conv.Title)
	}
	scope, err := a.readerScope(from)
	if err != nil {
		return nil, err
	}
	where, args := scope.visibilitySQL()
	var one int
	err = a.store.db.QueryRow(`SELECT 1 FROM conversations c WHERE c.id = ? AND c.archived_at IS NULL AND `+where, append([]any{conv.ID}, args...)...).Scan(&one)
	if err != nil {
		return nil, fmt.Errorf("%q is private to people who cannot see your conversation: you cannot read it or leave notes in it", conv.Title)
	}
	return conv, nil
}

// ReadableConversations lists operator conversations in a project that every
// viewer in scope can open, newest first. own selects conversations agentID
// takes part in; otherwise those of other agents only.
func (s *store) ReadableConversations(projectID string, agentID int64, own bool, scope viewerScope, query string, limit int) ([]Conversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	participation := "NOT EXISTS"
	if own {
		participation = "EXISTS"
	}
	where, args := scope.visibilitySQL()
	rows, err := s.db.Query(`
		SELECT `+prefixCols("c.", conversationCols)+`
		FROM conversations c
		WHERE c.project_id = ? AND c.archived_at IS NULL AND c.audience != 'public'
		  AND instr(lower(c.title), lower(?)) > 0
		  AND `+participation+` (SELECT 1 FROM participants ap WHERE ap.conversation_id = c.id AND ap.agent_id = ?)
		  AND `+where+`
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?`,
		append(append([]any{projectID, query, agentID}, args...), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// LatestTranscript is the newest page of a transcript, oldest first, with
// whether earlier messages exist.
func (s *store) LatestTranscript(conversationID string, limit int) ([]Message, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = crossReadLimit
	}
	rows, err := s.db.Query(`SELECT `+messageCols+` FROM messages
		WHERE conversation_id = ? AND inbox_only = 0
		ORDER BY id DESC LIMIT ?`, conversationID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, more, nil
}

// otherConversation is the agent-facing summary of another agent's
// conversation in conversations_list.
type otherConversation struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Kind          string `json:"kind"`
	LeadAgentID   int64  `json:"lead_agent_id"`
	LeadAgentName string `json:"lead_agent_name,omitempty"`
	UpdatedAt     string `json:"updated_at"`
}

// ─── agent hops ──────────────────────────────────────────────────────

func agentHop(msg *Message) int {
	if msg == nil || msg.Metadata == nil {
		return 0
	}
	switch v := msg.Metadata["agent_hop"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

// chainHop is the highest agent hop delivered in a conversation since a person
// last wrote there; 0 when a person wrote last.
func (s *store) chainHop(conversationID string) int {
	rows, err := s.db.Query(`SELECT metadata_json FROM messages
		WHERE conversation_id = ? AND role = 'agent' AND instr(metadata_json, '"agent_hop"') > 0
		  AND id > (SELECT COALESCE(MAX(id), 0) FROM messages WHERE conversation_id = ? AND role = 'user')`,
		conversationID, conversationID)
	if err != nil {
		return 0
	}
	defer rows.Close()
	hop := 0
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var meta struct {
			Hop int `json:"agent_hop"`
		}
		if json.Unmarshal([]byte(raw), &meta) == nil && meta.Hop > hop {
			hop = meta.Hop
		}
	}
	return hop
}

// sourceConversation is the conversation whose hop chain a caller continues:
// its own, or the one main answers.
func (a *App) sourceConversation(from *callIdentity) *Conversation {
	if bound, err := a.boundConversation(from); err == nil && bound != nil {
		return bound
	}
	if from.ThreadID == mainThreadID {
		if id := a.store.mainConversationID(from.ProjectID, from.AgentID); id != "" {
			if conv, err := a.store.GetConversation(id); err == nil {
				return conv
			}
		}
	}
	return nil
}

// ─── notes ───────────────────────────────────────────────────────────

// toolSendNote leaves a note in another operator conversation. The people
// there see it, and that conversation's lead agent thread receives it as an
// event; the sender gains no other access to that conversation.
func (a *App) toolSendNote(app *sdk.AppCtx, from *callIdentity, args map[string]any) (any, error) {
	targetID := strings.TrimSpace(stringArg(args, "conversation_id"))
	if targetID == "" {
		return nil, errors.New("kind=note needs conversation_id: the other operator conversation to leave the note in (find it with conversations_list)")
	}
	source := a.sourceConversation(from)
	if source != nil && source.ID == targetID {
		return nil, errors.New("kind=note is for another conversation; reply in your own with kind=message")
	}
	target, err := a.requireCrossTarget(from, targetID)
	if err != nil {
		// Main may also leave notes in operator conversations its agent is in.
		if from.ThreadID != mainThreadID {
			return nil, err
		}
		own, ownErr := a.requireParticipant(from, targetID)
		if ownErr != nil || own.Audience == "public" {
			return nil, err
		}
		target = own
	}
	if presentArg(args["components"]) || presentArg(args["attachments"]) {
		return nil, errors.New("a note carries text only")
	}
	text := strings.TrimSpace(stringArg(args, "text"))
	if text == "" {
		return nil, errors.New("text required")
	}
	hop := 1
	if source != nil {
		hop = a.store.chainHop(source.ID) + 1
	}
	if hop > maxAgentHops {
		return nil, fmt.Errorf("not sent: this note would be agent hop %d of %d since a person last wrote. Tell the person in your own conversation instead, and let them decide whether to continue", hop, maxAgentHops)
	}
	note := map[string]any{"from_agent_id": from.AgentID, "from_agent_name": a.agentName(app, from.AgentID)}
	if source != nil {
		note["from_conversation_id"] = source.ID
		note["from_conversation_title"] = source.Title
	}
	recipient := target.LeadAgentID
	msg, inserted, err := a.appendAndDeliver(app, target, &Message{
		ConversationID: target.ID, Role: "agent", Content: text,
		AgentID: from.AgentID, ThreadID: from.ThreadID, Phase: "final",
		ClientID: strings.TrimSpace(stringArg(args, "idempotency_key")), toolCallID: from.ToolCallID,
		Metadata: map[string]any{"note": note, "agent_hop": hop, "target_agent_ids": []int64{recipient}},
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"message_id": msg.ID, "conversation_id": target.ID, "kind": sendKindNote,
		"delivered_to_agent_id": recipient, "agent_hop": hop, "inserted": inserted, "duplicate_suppressed": !inserted}, nil
}

// ─── room mentions ───────────────────────────────────────────────────

// agentMentions returns the room participants an agent's message addresses
// with @name, @id or @all, never the sender itself.
func (a *App) agentMentions(app *sdk.AppCtx, conv *Conversation, text string, sender int64) []int64 {
	if conv.Kind != "room" || !strings.Contains(text, "@") {
		return nil
	}
	participants, err := a.store.AgentParticipants(conv.ID)
	if err != nil {
		return nil
	}
	lower := strings.ToLower(text)
	var out []int64
	if containsRoutingMention(lower, "all") {
		for _, id := range participants {
			if id != sender {
				out = append(out, id)
			}
		}
		return out
	}
	names := a.participantNames(app, conv, participants)
	for _, id := range participants {
		if id == sender {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(names[id]))
		if (name != "" && containsRoutingMention(lower, name)) || containsRoutingMention(lower, fmt.Sprint(id)) {
			out = append(out, id)
		}
	}
	return out
}

func (a *App) participantNames(app *sdk.AppCtx, conv *Conversation, participants []int64) map[int64]string {
	names := map[int64]string{}
	if app == nil {
		return names
	}
	for _, id := range participants {
		names[id] = a.agentName(app, id)
	}
	return names
}

// roomMentionMetadata routes an agent's room message to the participants it
// mentions, within the hop cap. skipped explains a mention left undelivered.
func (a *App) roomMentionMetadata(app *sdk.AppCtx, conv *Conversation, text string, sender int64) (meta map[string]any, skipped string) {
	mentioned := a.agentMentions(app, conv, text, sender)
	if len(mentioned) == 0 {
		return nil, ""
	}
	hop := a.store.chainHop(conv.ID) + 1
	if hop > maxAgentHops {
		return nil, fmt.Sprintf("your mention was not delivered: it would be agent hop %d of %d since a person last wrote. The people here can see your message; let them decide whether to continue", hop, maxAgentHops)
	}
	return map[string]any{"agent_hop": hop, "target_agent_ids": mentioned, "from_agent_name": a.agentName(app, sender)}, ""
}

// ─── inbound event text ──────────────────────────────────────────────

func noteMetadata(msg *Message) map[string]any {
	if msg == nil || msg.Metadata == nil {
		return nil
	}
	note, _ := msg.Metadata["note"].(map[string]any)
	return note
}

// inboundEventText starts every chat event. Core reports its first bytes back
// in event.received, so the acknowledgement preview must use the same text.
func inboundEventText(msg *Message) string {
	return "[chat] " + inboundLead(msg) + msg.Content
}

func inboundLead(msg *Message) string {
	if msg.Role != "agent" || agentHop(msg) == 0 {
		return ""
	}
	if note := noteMetadata(msg); note != nil {
		name := senderName(note["from_agent_name"], msg.AgentID)
		if title, _ := note["from_conversation_title"].(string); title != "" {
			id, _ := note["from_conversation_id"].(string)
			return fmt.Sprintf("Note from %s, sent from conversation %q (%s): ", name, title, id)
		}
		return fmt.Sprintf("Note from %s: ", name)
	}
	return fmt.Sprintf("%s wrote: ", senderName(msg.Metadata["from_agent_name"], msg.AgentID))
}

func senderName(raw any, agentID int64) string {
	if name, _ := raw.(string); strings.TrimSpace(name) != "" {
		return fmt.Sprintf("%s (agent %d)", name, agentID)
	}
	return fmt.Sprintf("agent %d", agentID)
}

// agentMessageGuidance follows an agent-to-agent event, so the receiver knows
// no person wrote it and how far the chain may go.
func agentMessageGuidance(msg *Message) string {
	hop := agentHop(msg)
	if msg.Role != "agent" || hop == 0 {
		return ""
	}
	if note := noteMetadata(msg); note != nil {
		from, _ := note["from_conversation_id"].(string)
		answer := ""
		if from != "" {
			answer = fmt.Sprintf(" Answer the sender with conversations_send kind=note conversation_id=%s only if it asked you something.", from)
		}
		return fmt.Sprintf("\n[Agent note, hop %d of %d] Another agent left this note; no person wrote it. The people in this conversation already see it, so do not repeat it. "+
			"Take it into account for this conversation's work. Reply here only to add what it changes for that work or to ask the people something; otherwise end your turn with pace.%s", hop, maxAgentHops, answer)
	}
	name := senderName(msg.Metadata["from_agent_name"], msg.AgentID)
	return fmt.Sprintf("\n[Agent message, hop %d of %d] %s wrote this in the room; no person did. Answer it here if it asks you something. "+
		"Your reply reaches that agent only if you @mention it, so mention it when it needs your answer, and not just to acknowledge.", hop, maxAgentHops, name)
}

// roomParticipantsLine names the other room participants, so an agent can
// @mention one when it needs that agent's answer.
func (a *App) roomParticipantsLine(conv *Conversation, agentID int64) string {
	participants, err := a.store.AgentParticipants(conv.ID)
	if err != nil || len(participants) < 2 {
		return ""
	}
	names := a.participantNames(mountedCtx, conv, participants)
	var others []string
	for _, id := range participants {
		if id == agentID {
			continue
		}
		if name := strings.TrimSpace(names[id]); name != "" {
			others = append(others, fmt.Sprintf("@%s (agent %d)", name, id))
		} else {
			others = append(others, fmt.Sprintf("@%d", id))
		}
	}
	return " Other participants: " + strings.Join(others, ", ") + ". @mention one only when you need its answer; it then receives your message."
}
