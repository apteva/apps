package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// An ActivityHeading is the line an agent writes over a run of its own tool
// calls, in its own words: "Rescheduling 81 todos to 4 dates" while they run,
// then "Rescheduled 81 todos: 11 today, 30 Dec 1" once it closes it. The app
// only groups the calls under it and counts them.
type ActivityHeading struct {
	ID             int64  `json:"id"`
	ConversationID string `json:"chat_id"`
	AgentID        int64  `json:"agent_id"`
	ThreadID       string `json:"thread_id"`
	CallID         string `json:"call_id"`
	// RequestID is the model response the heading's call came from. Calls
	// from the same response belong under it.
	RequestID string `json:"request_id,omitempty"`
	Title     string `json:"title"`
	Result    string `json:"result,omitempty"`
	// running, done or failed as the agent set it; ended when the response
	// finished before the agent closed it. pending is a call Core reported
	// that the tool has not accepted yet; it is never served.
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at,omitempty"`
	Revision  int64  `json:"revision"`
}

const activityToolName = "activity"

// Limits keep a heading to one line in the chat.
const (
	headingTitleRunes  = 160
	headingResultRunes = 240
)

const activityToolDescription = "Put one short heading in the chat over a run of 3 or more similar work tool calls, then close it with the outcome. " +
	"Start: title only, present tense, about 10 words saying what and how many (\"Rescheduling 81 todos to 4 dates\"). Call it first, in the same response as those calls. " +
	"Finish: activity_id, status=done or failed, and result, one past-tense line (\"Rescheduled 81 todos: 11 today, 30 Dec 1\"), in the same response as your next message. " +
	"It is not a reply: the person still gets conversations_send. Skip it for one or two calls."

func activityToolSchema() map[string]any {
	return schemaObject(map[string]any{
		"conversation_id": map[string]any{"type": "string", "description": "Exact id. A conversation thread may omit it; main uses the conversation it answers."},
		"title":           map[string]any{"type": "string", "description": "Start: what the calls do and how many, present tense."},
		"activity_id":     map[string]any{"type": "string", "description": "Finish: the id the start returned."},
		"status":          map[string]any{"type": "string", "enum": []string{"done", "failed"}, "description": "Finish: done, or failed when the calls did not do what the title says."},
		"result":          map[string]any{"type": "string", "description": "Finish: one past-tense line with the outcome and counts."},
	}, nil)
}

// isActivityHeadingTool matches the tool as Core names it for the model
// (conversations_activity) and bare.
func isActivityHeadingTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return name == "conversations_activity" || strings.HasSuffix(name, "_conversations_activity")
}

func headingRef(id int64) string { return fmt.Sprintf("act-%d", id) }

func parseHeadingRef(ref string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(ref), "act-"), 10, 64)
	return id, err == nil && id > 0
}

const headingColumns = `id,conversation_id,agent_id,thread_id,call_id,request_id,title,result,status,started_at,ended_at,revision`

func scanHeading(row interface{ Scan(...any) error }) (ActivityHeading, error) {
	var h ActivityHeading
	err := row.Scan(&h.ID, &h.ConversationID, &h.AgentID, &h.ThreadID, &h.CallID, &h.RequestID, &h.Title, &h.Result, &h.Status, &h.StartedAt, &h.EndedAt, &h.Revision)
	return h, err
}

func (s *store) heading(id int64) (ActivityHeading, error) {
	return scanHeading(s.db.QueryRow(`SELECT `+headingColumns+` FROM conversation_activity_headings WHERE id=?`, id))
}

func (s *store) headings(chat string) ([]ActivityHeading, error) {
	rows, err := s.db.Query(`SELECT `+headingColumns+` FROM conversation_activity_headings WHERE conversation_id=? AND status<>'pending' ORDER BY id`, chat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityHeading{}
	for rows.Next() {
		h, err := scanHeading(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// endOpenHeadingsTx ends the thread's running headings in a conversation,
// except keep (a heading being started), and returns them.
func endOpenHeadingsTx(tx *sql.Tx, chat string, agent int64, thread string, keep int64, at string) ([]ActivityHeading, error) {
	rows, err := tx.Query(`SELECT `+headingColumns+` FROM conversation_activity_headings WHERE conversation_id=? AND agent_id=? AND thread_id=? AND status='running' AND id<>?`, chat, agent, thread, keep)
	if err != nil {
		return nil, err
	}
	var ended []ActivityHeading
	for rows.Next() {
		h, err := scanHeading(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		ended = append(ended, h)
	}
	rows.Close()
	for i := range ended {
		ended[i].Status, ended[i].EndedAt = "ended", at
		ended[i].Revision++
		if _, err := tx.Exec(`UPDATE conversation_activity_headings SET status='ended',ended_at=?,revision=? WHERE id=?`, at, ended[i].Revision, ended[i].ID); err != nil {
			return nil, err
		}
	}
	return ended, nil
}

// startHeading records a heading the agent started. Core's tool.call event
// for the same call may have recorded it first (pending) with its response
// id; that row is kept and shown from now on.
func (s *store) startHeading(chat string, agent int64, thread, call, title, at string) (ActivityHeading, []ActivityHeading, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ActivityHeading{}, nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO conversation_activity_headings(conversation_id,agent_id,thread_id,call_id,title,started_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(agent_id,call_id) DO UPDATE SET conversation_id=excluded.conversation_id,thread_id=excluded.thread_id,title=excluded.title,
		status=CASE WHEN status='pending' THEN 'running' ELSE status END,revision=revision+1`,
		chat, agent, thread, call, title, at); err != nil {
		return ActivityHeading{}, nil, err
	}
	h, err := scanHeading(tx.QueryRow(`SELECT `+headingColumns+` FROM conversation_activity_headings WHERE agent_id=? AND call_id=?`, agent, call))
	if err != nil {
		return ActivityHeading{}, nil, err
	}
	ended, err := endOpenHeadingsTx(tx, chat, agent, thread, h.ID, at)
	if err != nil {
		return ActivityHeading{}, nil, err
	}
	return h, ended, tx.Commit()
}

// noteHeadingCall records the response a heading's call came from and the
// time Core dispatched it, which is also when the calls beside it start. A
// call the tool has not accepted yet stays pending: a start the tool rejects
// never shows.
func (s *store) noteHeadingCall(chat string, agent int64, thread, call, request, title, at string) (ActivityHeading, error) {
	if _, err := s.db.Exec(`INSERT INTO conversation_activity_headings(conversation_id,agent_id,thread_id,call_id,request_id,title,status,started_at) VALUES(?,?,?,?,?,?,'pending',?)
		ON CONFLICT(agent_id,call_id) DO UPDATE SET request_id=excluded.request_id,started_at=excluded.started_at,
		title=CASE WHEN title='' THEN excluded.title ELSE title END,revision=revision+1`,
		chat, agent, thread, call, request, title, at); err != nil {
		return ActivityHeading{}, err
	}
	return scanHeading(s.db.QueryRow(`SELECT `+headingColumns+` FROM conversation_activity_headings WHERE agent_id=? AND call_id=?`, agent, call))
}

// openHeading is the thread's latest running heading.
func (s *store) openHeading(agent int64, thread string) (int64, bool) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM conversation_activity_headings WHERE agent_id=? AND thread_id=? AND status='running' ORDER BY id DESC LIMIT 1`, agent, thread).Scan(&id)
	return id, err == nil
}

func (s *store) finishHeading(h ActivityHeading) error {
	_, err := s.db.Exec(`UPDATE conversation_activity_headings SET title=?,result=?,status=?,ended_at=?,revision=? WHERE id=?`,
		h.Title, h.Result, h.Status, h.EndedAt, h.Revision, h.ID)
	return err
}

// endOpenHeadings ends what the agent left running when its response ends.
func (s *store) endOpenHeadings(chat string, agent int64, thread, at string) ([]ActivityHeading, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ended, err := endOpenHeadingsTx(tx, chat, agent, thread, 0, at)
	if err != nil {
		return nil, err
	}
	return ended, tx.Commit()
}

// A restart loses the telemetry feed, so no running heading can be closed by
// its response any more.
func (s *store) endAllOpenHeadings() error {
	_, err := s.db.Exec(`UPDATE conversation_activity_headings SET status='ended',ended_at=?,revision=revision+1 WHERE status='running'`, activityTime(time.Now()))
	return err
}

func (a *App) publishHeading(h ActivityHeading) {
	if a.hub == nil {
		return
	}
	at, _ := time.Parse(time.RFC3339Nano, h.StartedAt)
	a.hub.publishStream(StreamFrame{Type: "stream", ConversationID: h.ConversationID, AgentID: h.AgentID, ThreadID: h.ThreadID, CallID: h.CallID, CreatedAt: at, ActivityHeading: &h})
}

// closeHeadings ends the agent's running headings in a conversation once it
// has sent its final message there.
func (a *App) closeHeadings(chat string, agent int64, thread string) {
	ended, err := a.store.endOpenHeadings(chat, agent, thread, activityTime(time.Now()))
	if err != nil {
		return
	}
	for _, h := range ended {
		a.publishHeading(h)
	}
}

func (a *App) toolActivity(ctx context.Context, _ *sdk.AppCtx, args map[string]any) (any, error) {
	from, err := requireAgentCaller(ctx)
	if err != nil {
		return nil, err
	}
	title := truncateActivity(strings.Join(strings.Fields(stringArg(args, "title")), " "), headingTitleRunes)
	result := truncateActivity(strings.Join(strings.Fields(stringArg(args, "result")), " "), headingResultRunes)
	status := strings.ToLower(strings.TrimSpace(stringArg(args, "status")))
	now := activityTime(time.Now())
	ref := strings.TrimSpace(stringArg(args, "activity_id"))
	// A finish without activity_id closes the thread's open heading.
	if ref == "" && title == "" && (status != "" || result != "") {
		if id, ok := a.store.openHeading(from.AgentID, from.ThreadID); ok {
			ref = headingRef(id)
		}
	}
	if ref != "" {
		id, ok := parseHeadingRef(ref)
		var h ActivityHeading
		if ok {
			h, err = a.store.heading(id)
		}
		if !ok || err != nil || h.AgentID != from.AgentID || h.ThreadID != from.ThreadID || h.Status == "pending" {
			return nil, fmt.Errorf("activity %s not found for this thread: pass the activity_id the start returned", ref)
		}
		if status != "done" && status != "failed" {
			return nil, errors.New("finish with status=done or status=failed and a one-line result")
		}
		if result == "" {
			return nil, errors.New("result required: one past-tense line saying what the calls did, with counts")
		}
		if title != "" {
			h.Title = title
		}
		h.Result, h.Status, h.EndedAt = result, status, now
		h.Revision++
		if err := a.store.finishHeading(h); err != nil {
			return nil, err
		}
		a.publishHeading(h)
		return map[string]any{"activity_id": headingRef(h.ID), "status": h.Status}, nil
	}
	if title == "" {
		return nil, errors.New("title required to start a heading (what the calls do and how many); to finish one, pass activity_id, status and result")
	}
	if status != "" || result != "" {
		return nil, errors.New("status and result finish a heading: pass the activity_id the start returned")
	}
	// Main's heading goes to the conversation it answers unless it names one.
	if strings.TrimSpace(stringArg(args, "conversation_id")) == "" && from.ThreadID == mainThreadID {
		if id := a.store.mainConversationID(from.ProjectID, from.AgentID); id != "" {
			args = map[string]any{"conversation_id": id}
		}
	}
	conv, err := a.resolveDestination(from, args, false)
	if err != nil {
		return nil, err
	}
	if from.ThreadID == mainThreadID && !a.store.mainRouted(conv.ID, from.AgentID) {
		return nil, errors.New("main puts activity headings only in the conversation it answers; its tool calls show nowhere else")
	}
	call := strings.TrimSpace(from.ToolCallID)
	if call == "" {
		call = fmt.Sprintf("local-%d", time.Now().UnixNano())
	}
	h, ended, err := a.store.startHeading(conv.ID, from.AgentID, from.ThreadID, call, title, now)
	if err != nil {
		return nil, err
	}
	for _, e := range ended {
		a.publishHeading(e)
	}
	a.publishHeading(h)
	return map[string]any{"activity_id": headingRef(h.ID), "status": "running"}, nil
}

// ingestHeadingCall notes a heading's start call from Core's tool.call event.
// Finishing calls carry activity_id and are handled by the tool alone.
func (a *App) ingestHeadingCall(chat string, agent int64, thread, call, request string, args map[string]any, at string) {
	if stringArg(args, "activity_id") != "" {
		return
	}
	title := truncateActivity(strings.Join(strings.Fields(stringArg(args, "title")), " "), headingTitleRunes)
	if title == "" {
		return
	}
	h, err := a.store.noteHeadingCall(chat, agent, thread, call, truncateActivity(request, 256), title, at)
	if err == nil && h.Status != "pending" {
		a.publishHeading(h)
	}
}

func (a *App) handleActivityHeadings(w http.ResponseWriter, r *http.Request) {
	chat := r.URL.Query().Get("chat_id")
	if _, err := a.authorizeConversation(r, chat); err != nil {
		http.Error(w, "conversation not found", http.StatusNotFound)
		return
	}
	rows, err := a.store.headings(chat)
	if err != nil {
		http.Error(w, "activity unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, rows)
}

// resultSubject names the item a call acted on from its result: the
// top-level "title", "name" or "subject" of a JSON object, read in order so a
// result cut short after those fields still works.
func resultSubject(result string) string {
	result = strings.TrimSpace(result)
	if !strings.HasPrefix(result, "{") {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(result))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	found := map[string]string{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		key, _ := tok.(string)
		if key == "title" || key == "name" || key == "subject" {
			var s string
			if dec.Decode(&s) == nil {
				found[key] = s
			}
			if found["title"] != "" {
				break
			}
			continue
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			break
		}
	}
	for _, key := range []string{"title", "name", "subject"} {
		if s := strings.Join(strings.Fields(found[key]), " "); s != "" {
			return truncateActivity(s, 120)
		}
	}
	return ""
}
