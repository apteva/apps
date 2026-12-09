package main

// receipts.go — sent, delivered and read for a person's message to an agent.
//
//   sent       the message is stored (its agent-inbound row is pending)
//   delivered  the platform accepted its event for the agent (delivered_at)
//   read       the agent's thread started working on it (read_at): the
//              platform's lifecycle callback for the message's event
//              (event.active, else event.settled), or the agent's own reply
//              in the conversation while that response is open
//
// Failed and unconfirmed deliveries keep their own status and retry action
// (deliveries.go); receipts report them so clients can leave the line out.

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// MessageReceipt is one agent's progress on one person's message.
type MessageReceipt struct {
	MessageID   int64      `json:"message_id"`
	AgentID     int64      `json:"agent_id"`
	State       string     `json:"state"` // sent | delivered | read | failed | unconfirmed
	SentAt      time.Time  `json:"sent_at"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	ReadAt      *time.Time `json:"read_at,omitempty"`
}

const receiptCols = `d.message_id, CAST(SUBSTR(d.target, 15) AS INTEGER), d.status, m.created_at, d.delivered_at, d.read_at`

func scanReceipt(row interface{ Scan(...any) error }) (MessageReceipt, error) {
	var r MessageReceipt
	var status, sent string
	var delivered, read sql.NullString
	if err := row.Scan(&r.MessageID, &r.AgentID, &status, &sent, &delivered, &read); err != nil {
		return r, err
	}
	if t, err := parseSQLiteTime(sent); err == nil {
		r.SentAt = t.UTC()
	}
	if t, err := parseSQLiteTime(delivered.String); delivered.Valid && err == nil {
		t = t.UTC()
		r.DeliveredAt = &t
	}
	if t, err := parseSQLiteTime(read.String); read.Valid && err == nil {
		t = t.UTC()
		r.ReadAt = &t
		// Core can start on the event before its delivery receipt is stored.
		if r.DeliveredAt == nil || r.DeliveredAt.After(t) {
			r.DeliveredAt = &t
		}
	}
	switch {
	case r.ReadAt != nil:
		r.State = "read"
	case status == "failed":
		r.State = "failed"
	case status == "ambiguous":
		r.State = "unconfirmed"
	case status == "delivered":
		r.State = "delivered"
	default:
		r.State = "sent"
	}
	return r, nil
}

// Receipts returns the receipts of the conversation's newest person messages.
func (s *store) Receipts(conversationID string, limit int) ([]MessageReceipt, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT `+receiptCols+` FROM deliveries d JOIN messages m ON m.id=d.message_id
		WHERE m.id IN (SELECT id FROM messages WHERE conversation_id=? AND role='user' ORDER BY id DESC LIMIT ?)
		  AND d.target LIKE 'agent-inbound:%' AND d.status<>'cancelled'
		ORDER BY d.message_id, d.target`, conversationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MessageReceipt{}
	for rows.Next() {
		r, err := scanReceipt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Receipt returns one agent's receipt for one message, nil when the message
// has no delivery to that agent.
func (s *store) Receipt(messageID, agentID int64) (*MessageReceipt, error) {
	r, err := scanReceipt(s.db.QueryRow(`SELECT `+receiptCols+` FROM deliveries d JOIN messages m ON m.id=d.message_id
		WHERE d.message_id=? AND d.target=?`, messageID, inboundTarget(agentID)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// MarkRead records when the agent started on a person's message. With upTo,
// every earlier unread message to that agent in the conversation counts as
// read too: an agent's thread takes its events in order. A read time never
// moves once set. It returns the receipts that changed.
func (s *store) MarkRead(conversationID string, agentID, messageID int64, at time.Time, upTo bool) ([]MessageReceipt, error) {
	cmp := "="
	if upTo {
		cmp = "<="
	}
	target := inboundTarget(agentID)
	rows, err := s.db.Query(`SELECT d.message_id FROM deliveries d JOIN messages m ON m.id=d.message_id
		WHERE m.conversation_id=? AND m.role='user' AND d.target=? AND d.read_at IS NULL
		  AND d.status NOT IN ('failed','cancelled') AND d.message_id`+cmp+`?`, conversationID, target, messageID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var changed []MessageReceipt
	stamp := at.UTC().Format(time.RFC3339Nano)
	for _, id := range ids {
		res, err := s.db.Exec(`UPDATE deliveries SET read_at=?, updated_at=CURRENT_TIMESTAMP WHERE message_id=? AND target=? AND read_at IS NULL`, stamp, id, target)
		if err != nil {
			return changed, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if r, err := s.Receipt(id, agentID); err == nil && r != nil {
			changed = append(changed, *r)
		}
	}
	return changed, nil
}

// conversationEventLifecycle handles the platform's lifecycle callbacks for
// events this app sent to agents, other than approval and component results.
// A person's message is read when its event goes active; its settle proves it
// too. Idle checks, dormant checks and stopped helpers need nothing. Every one
// is acknowledged: an error makes the platform retry that callback forever,
// and the same event's later callbacks wait behind it.
func (a *App) conversationEventLifecycle(life *sdk.AgentEventLifecycle) bool {
	id := life.SourceEventID
	if !strings.HasPrefix(id, "conversation:") || strings.HasPrefix(id, "conversation:approval:") || strings.HasPrefix(id, "conversation:component:") {
		return false
	}
	chat, messageID, agentID, ok := parseConversationThreadEventID(id)
	if ok && (life.Type == sdk.AgentEventActive || life.Type == sdk.AgentEventSettled) {
		at := life.Timestamp
		if at.IsZero() {
			at = time.Now()
		}
		a.markRead(chat, agentID, messageID, at, false)
	}
	return true
}

func inboundTarget(agentID int64) string { return "agent-inbound:" + strconv.FormatInt(agentID, 10) }

// markRead stores read times and tells open clients.
func (a *App) markRead(conversationID string, agentID, messageID int64, at time.Time, upTo bool) {
	if a == nil || a.store == nil || conversationID == "" || agentID <= 0 || messageID <= 0 {
		return
	}
	changed, err := a.store.MarkRead(conversationID, agentID, messageID, at, upTo)
	if err != nil && mountedCtx != nil {
		mountedCtx.Logger().Warn("read receipt not stored", "conversation", conversationID, "message", messageID, "agent", agentID, "err", err)
	}
	for _, r := range changed {
		a.publishReceipt(conversationID, r)
	}
}

// publishReceiptFor sends a message's current receipt for an agent target.
func (a *App) publishReceiptFor(conversationID string, messageID int64, target string) {
	raw, ok := strings.CutPrefix(target, "agent-inbound:")
	if !ok || a.store == nil {
		return
	}
	agentID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return
	}
	if r, err := a.store.Receipt(messageID, agentID); err == nil && r != nil {
		a.publishReceipt(conversationID, *r)
	}
}

// Receipt frames are done frames with their own call id, so clients that
// predate receipts drop them like any unrelated completion.
func (a *App) publishReceipt(conversationID string, r MessageReceipt) {
	if a.streamer == nil {
		return
	}
	receipt := r
	a.streamer.publish(StreamFrame{Type: "stream", ConversationID: conversationID, AgentID: r.AgentID,
		CallID: "receipt", Done: true, Receipt: &receipt, CreatedAt: time.Now()})
}

// messageStatusEnabled reads the install's message_status setting (on by
// default). Off hides the status line in every client; times are still kept.
func (a *App) messageStatusEnabled(r *http.Request) bool {
	ctx := a.appCtx(r)
	if ctx == nil {
		return true
	}
	return strings.TrimSpace(strings.ToLower(ctx.Config().Get("message_status"))) != "false"
}

// GET /receipts?chat_id= → {enabled, items}
func (a *App) handleReceipts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("chat_id")
	if _, err := a.authorizeConversation(r, id); err != nil {
		http.Error(w, "conversation not found", http.StatusNotFound)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := a.store.Receipts(id, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"enabled": a.messageStatusEnabled(r), "items": items})
}
