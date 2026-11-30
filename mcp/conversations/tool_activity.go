package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Only display metadata crosses into a chat; arguments and results stay in
// telemetry. Subject is the one exception: the name of the item a call acted
// on (a todo's title), kept only in operator conversations.
type ToolActivity struct {
	ID             int64    `json:"id"`
	ConversationID string   `json:"chat_id"`
	AgentID        int64    `json:"agent_id"`
	ThreadID       string   `json:"thread_id"`
	CallID         string   `json:"call_id"`
	Name           string   `json:"name"`
	Reason         string   `json:"reason"`
	Status         string   `json:"status"`
	StartedAt      string   `json:"started_at"`
	EndedAt        string   `json:"ended_at"`
	DurationMs     *float64 `json:"duration_ms,omitempty"`
	Revision       int64    `json:"revision"`
	// RequestID is the model response the call came from: calls sharing it
	// with an activity heading's call are grouped under that heading.
	RequestID string `json:"request_id,omitempty"`
	Subject   string `json:"subject,omitempty"`
}

const activityColumns = `id,conversation_id,agent_id,thread_id,call_id,name,reason,status,started_at,ended_at,revision,duration_ms,request_id,subject`

func scanActivity(row interface{ Scan(...any) error }) (ToolActivity, error) {
	var a ToolActivity
	err := row.Scan(&a.ID, &a.ConversationID, &a.AgentID, &a.ThreadID, &a.CallID, &a.Name, &a.Reason, &a.Status, &a.StartedAt, &a.EndedAt, &a.Revision, &a.DurationMs, &a.RequestID, &a.Subject)
	return a, err
}
func (s *store) toolActivities(chat string) ([]ToolActivity, error) {
	rows, err := s.db.Query(`SELECT `+activityColumns+` FROM conversation_tool_activity WHERE conversation_id=? ORDER BY id`, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ToolActivity{}
	for rows.Next() {
		a, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		if visibleActivityTool(a.Name) {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}
func (a *App) handleToolActivity(w http.ResponseWriter, r *http.Request) {
	chat := r.URL.Query().Get("chat_id")
	if _, err := a.authorizeConversation(r, chat); err != nil {
		http.Error(w, "conversation not found", 404)
		return
	}
	rows, err := a.store.toolActivities(chat)
	if err != nil {
		http.Error(w, "activity unavailable", 500)
		return
	}
	writeJSON(w, rows)
}
func visibleActivityTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "search_tools" || name == "send" || name == "pace" || name == "done" || name == "wait" || name == "think" {
		return false
	}
	// An activity heading is shown as the heading over the calls it names,
	// never as a row of its own.
	if isActivityHeadingTool(name) {
		return false
	}
	// Core send reports between threads and is internal conversation plumbing.
	// conversations_send is represented by the resulting chat message and
	// response bubble, so showing a second activity row would duplicate it.
	// Other Conversations tools are meaningful work (for example reading an
	// attachment) and should be visible in the shared activity timeline.
	if visibleConversationTool(name) {
		return false
	}
	return true
}
func activityTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
func (a *App) ingestToolActivity(event string, agent int64, thread, data string, ts time.Time) error {
	if event != "tool.call" && event != "tool.result" {
		return nil
	}
	// Use the same verified participant/thread binding as reply streaming.
	if a.streamer == nil || a.streamer.resolve == nil {
		return nil
	}
	var chat string
	if thread == mainThreadID {
		// Main's background tool calls never appear in the conversation it
		// answers: starts are recorded only while main owns that
		// conversation's response, and results only update rows recorded so.
		if event == "tool.call" {
			if owned, received := a.streamer.mainResponseChat(agent); received {
				chat = owned
			}
		} else {
			chat = a.streamer.resolve(agent, thread)
		}
	} else {
		chat = a.streamer.resolve(agent, thread)
	}
	if chat == "" {
		return nil
	}
	var d struct {
		Name       string         `json:"name"`
		Tool       string         `json:"tool"`
		ID         string         `json:"id"`
		CallID     string         `json:"call_id"`
		ToolCallID string         `json:"tool_call_id"`
		Reason     string         `json:"reason"`
		DurationMs *float64       `json:"duration_ms"`
		Success    *bool          `json:"success"`
		IsError    bool           `json:"is_error"`
		ToolSpanID string         `json:"tool_span_id"`
		RequestID  string         `json:"request_id"`
		Result     string         `json:"result"`
		Args       map[string]any `json:"args"`
	}
	if err := json.Unmarshal([]byte(data), &d); err != nil {
		return nil
	}
	name := firstNonEmptyString(d.Name, d.Tool)
	call := firstNonEmptyString(d.ID, d.CallID, d.ToolCallID)
	if call == "" || len(call) > 1024 {
		return nil
	}
	at := activityTime(ts)
	if event == "tool.call" && isActivityHeadingTool(name) {
		a.ingestHeadingCall(chat, agent, thread, call, d.RequestID, d.Args, at)
		return nil
	}
	if event == "tool.call" && !visibleActivityTool(name) {
		return nil
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var item ToolActivity
	if event == "tool.call" {
		// Replayed starts reuse the row; provider call IDs may be reused in later turns.
		span, spawnThread := "", ""
		if isSpawnTool(name) {
			span = truncateActivity(d.ToolSpanID, 256)
			spawnThread, _ = d.Args["id"].(string)
			spawnThread = truncateActivity(spawnThread, 256)
		}
		_, err = tx.Exec(`INSERT INTO conversation_tool_activity(conversation_id,agent_id,thread_id,call_id,name,reason,started_at,tool_span_id,spawn_thread_id,request_id) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, chat, agent, thread, call, truncateActivity(name, 256), truncateActivity(d.Reason, 500), at, span, spawnThread, truncateActivity(d.RequestID, 256))
		if err != nil {
			return err
		}
		item, err = scanActivity(tx.QueryRow(`SELECT `+activityColumns+` FROM conversation_tool_activity WHERE conversation_id=? AND agent_id=? AND thread_id=? AND call_id=? AND started_at=?`, chat, agent, thread, call, at))
	} else {
		item, err = scanActivity(tx.QueryRow(`SELECT `+activityColumns+` FROM conversation_tool_activity WHERE conversation_id=? AND agent_id=? AND thread_id=? AND call_id=? AND started_at<=? ORDER BY started_at DESC LIMIT 1`, chat, agent, thread, call, at))
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if !visibleActivityTool(item.Name) || item.Status == "completed" || item.Status == "failed" {
			return nil
		}
		item.Status = "completed"
		if d.IsError || (d.Success != nil && !*d.Success) {
			item.Status = "failed"
		}
		item.EndedAt = at
		if d.DurationMs != nil && *d.DurationMs >= 0 {
			item.DurationMs = d.DurationMs
		}
		if item.Subject == "" && operatorConversation(tx, chat) {
			item.Subject = resultSubject(d.Result)
		}
		item.Revision++
		_, err = tx.Exec(`UPDATE conversation_tool_activity SET status=?,ended_at=?,revision=?,duration_ms=?,subject=? WHERE id=?`, item.Status, item.EndedAt, item.Revision, item.DurationMs, item.Subject, item.ID)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.hub.publishStream(StreamFrame{Type: "stream", ConversationID: chat, AgentID: agent, ThreadID: thread, CallID: call, CreatedAt: ts, Activity: &item})
	if event == "tool.call" && isSpawnTool(item.Name) {
		a.noteSpawn(agent, chat)
	}
	return nil
}
func truncateActivity(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// A lost telemetry feed must not leave a permanent running indicator after restart.
func (s *store) interruptToolActivities() error {
	if _, err := s.db.Exec(`UPDATE conversation_tool_activity SET status='interrupted',revision=revision+1 WHERE status='running'`); err != nil {
		return err
	}
	return s.endAllOpenHeadings()
}

// operatorConversation reports whether only operators read the conversation,
// so a call's subject may be shown there. Visitor conversations never get one.
// It reads through the caller's transaction: the store has one connection.
func operatorConversation(q interface {
	QueryRow(string, ...any) *sql.Row
}, chat string) bool {
	var audience string
	if err := q.QueryRow(`SELECT COALESCE(audience,'') FROM conversations WHERE id=?`, chat).Scan(&audience); err != nil {
		return false
	}
	return audience != "public"
}

func (s *store) interruptMainToolActivities() error {
	_, err := s.db.Exec(`UPDATE conversation_tool_activity SET status='interrupted',revision=revision+1 WHERE status='running' AND thread_id=?`, mainThreadID)
	return err
}
