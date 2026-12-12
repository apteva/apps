package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// asyncTaskNotificationsAvailable reports whether the platform will create
// the stream subscription declared for agent_ask. Older servers keep the
// direct Core delivery path; current servers route requester updates through
// the exact caller thread and the durable app-event outbox.
func asyncTaskNotificationsAvailable(app *sdk.AppCtx) bool {
	if app == nil || app.EventBusAPI() == nil {
		return false
	}
	info, err := app.PlatformInfo()
	if err != nil || info == nil {
		return false
	}
	// AsyncResultNotifications was added after the SDK version used by some
	// existing installations. Read it reflectively so this app remains
	// buildable against those public SDK versions; an SDK that lacks the field
	// safely keeps the legacy event-delivery path.
	value := reflect.ValueOf(info)
	if value.Kind() == reflect.Ptr {
		value = value.Elem()
	}
	capability := value.FieldByName("AsyncResultNotifications")
	if !capability.IsValid() || capability.IsNil() {
		return false
	}
	capability = capability.Elem()
	modes := capability.FieldByName("Modes")
	version := capability.FieldByName("Version")
	if !modes.IsValid() || !version.IsValid() {
		return false
	}
	for i := 0; i < modes.Len(); i++ {
		mode, ok := modes.Index(i).Interface().(string)
		if !ok {
			continue
		}
		if mode == "stream" {
			return version.Int() >= 1
		}
	}
	return false
}

// requesterReplyEvent preserves compatibility with older servers while
// preventing duplicate requester notifications when the async subscription is
// active. The A2A task row and message are still committed by saveReply.
func requesterReplyEvent(app *sdk.AppCtx, task *Task, toAgentID int64, event string) string {
	if task != nil && toAgentID == task.FromAgentID && asyncTaskNotificationsAvailable(app) {
		return ""
	}
	return event
}

// Publish exactly the rows committed with the message. Retries reuse their
// payloads, even when the task has progressed since the original call.
type committedLeg struct {
	deliveryID int64
	rows       []int64
	topic      string
	project    string
	payload    map[string]any
}

func (c *committedLeg) publish(app *sdk.AppCtx) {
	if app.EventBusAPI() == nil {
		app.EmitWithProject(c.topic, c.project, c.payload)
		return
	}
	for _, id := range c.rows {
		publishTaskEventRow(context.Background(), app, id)
	}
}

// task_id identifies the exchange. message_id distinguishes identical bodies
// sent in the same second. from/to remain the original task participants.
func queueLeg(tx *sql.Tx, task *Task, leg string, from, to, messageID int64, body string, notify bool) (*committedLeg, error) {
	topic := "task.updated"
	switch leg {
	case "ask", "message", "delegation":
		topic = "task.created"
	}
	local := !task.unverifiedProject && task.Direction == "local" && task.ProjectID != "" && from > 0 && to > 0 && from != to &&
		((from == task.FromAgentID && to == task.ToAgentID) || (from == task.ToAgentID && to == task.FromAgentID))
	data := map[string]any{
		"id": task.ID, "task_id": task.ID, "kind": task.Kind, "status": task.Status,
		"from": task.FromAgentID, "to": task.ToAgentID, "updated_at": task.UpdatedAt,
		"leg": leg, "local": local, "root_task_id": task.rootID(),
	}
	if from > 0 {
		data["message_from"] = from
	}
	if to > 0 {
		data["message_to"] = to
	}
	if task.ParentTaskID > 0 {
		data["parent_task_id"] = task.ParentTaskID
	}
	if messageID > 0 {
		data["message_id"] = messageID
	} else {
		data["attempt_id"] = randomID("attempt_")
	}
	if strings.TrimSpace(body) != "" {
		data["message"] = body
	}
	topics := []string{topic}
	// Follow-ups have their own direct delivery. Never echo those to the
	// requester's async subscription or reopen a terminal exchange.
	if notify {
		data["notification"] = "requester"
		topics = append(topics, taskTerminalTopics(task.Status)...)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	c := &committedLeg{topic: topic, project: task.ProjectID, payload: data}
	for _, name := range topics {
		result, err := tx.Exec(`INSERT INTO a2a_event_outbox(project_id,event_id,topic,payload_json,next_attempt,created_at) VALUES(?,?,?,?,?,?)`, task.ProjectID, stableTaskEventID(name, raw), name, string(raw), "", nowUTC())
		if err != nil {
			return nil, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		c.rows = append(c.rows, id)
	}
	return c, nil
}

func taskTerminalTopics(status string) []string {
	switch status {
	case "completed":
		return []string{"task.completed"}
	case "failed":
		return []string{"task.failed"}
	case "canceled":
		return []string{"task.canceled"}
	default:
		return nil
	}
}

func stableTaskEventID(topic string, payload []byte) string {
	digest := sha256.Sum256(append([]byte(topic+"\x00"), payload...))
	return "a2a-" + hex.EncodeToString(digest[:])
}

func publishTaskEventRow(ctx context.Context, app *sdk.AppCtx, rowID int64) {
	if app == nil || rowID <= 0 || app.EventBusAPI() == nil {
		return
	}
	var project, eventID, topic, payload string
	var published int
	if err := app.AppDB().QueryRowContext(ctx, `SELECT project_id,event_id,topic,payload_json,published FROM a2a_event_outbox WHERE id=?`, rowID).Scan(&project, &eventID, &topic, &payload, &published); err != nil || published != 0 {
		return
	}
	var data map[string]any
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.UseNumber()
	if decoder.Decode(&data) != nil {
		return
	}
	if err := app.EventBusAPI().PublishAppEvent(project, eventID, topic, data); err != nil {
		var attempts int
		_ = app.AppDB().QueryRow(`SELECT attempts FROM a2a_event_outbox WHERE id=?`, rowID).Scan(&attempts)
		attempts++
		delay := time.Second * time.Duration(1<<minInt(attempts-1, 5))
		_, _ = app.AppDB().Exec(`UPDATE a2a_event_outbox SET attempts=?,next_attempt=?,last_error=? WHERE id=?`, attempts, time.Now().UTC().Add(delay).Format(time.RFC3339Nano), truncateEventError(err.Error()), rowID)
		return
	}
	_, _ = app.AppDB().Exec(`UPDATE a2a_event_outbox SET published=1,last_error='' WHERE id=?`, rowID)
}

func flushTaskEvents(ctx context.Context, app *sdk.AppCtx) error {
	if app == nil || app.EventBusAPI() == nil {
		return nil
	}
	rows, err := app.AppDB().QueryContext(ctx, `SELECT id FROM a2a_event_outbox WHERE published=0 AND (next_attempt='' OR next_attempt<=?) ORDER BY id LIMIT 100`, nowUTC())
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		publishTaskEventRow(ctx, app, id)
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func truncateEventError(s string) string {
	if len(s) > 1000 {
		return s[:1000]
	}
	return fmt.Sprintf("%s", s)
}
