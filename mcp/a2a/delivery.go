package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// saveReply commits the lifecycle, reply content, artifacts and delivery intent
// in one transaction. A terminal task can still have a pending delivery.
func saveReply(db *sql.DB, task *Task, fromID, toID int64, body, event string, artifacts []json.RawMessage) (*committedLeg, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	updatedAt := nowUTC()
	task.UpdatedAt = updatedAt
	raw := json.RawMessage(task.Artifacts)
	if artifacts != nil {
		raw, err = json.Marshal(artifacts)
		if err != nil {
			return nil, err
		}
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`[]`)
	}
	res, err := tx.Exec(`UPDATE a2a_tasks SET status=?, updated_at=?, artifacts_json=?
		WHERE id=? AND project_id=? AND status IN ('submitted','working','input_required')`, task.Status, updatedAt, string(raw), task.ID, task.ProjectID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, sql.ErrNoRows
	}
	messageID, err := insertMessage(tx, task.ID, fromID, toID, body, task.Status)
	if err != nil {
		return nil, err
	}
	var id int64
	if event != "" {
		res, err = tx.Exec(`INSERT INTO a2a_deliveries(task_id,project_id,to_agent_id,event) VALUES(?,?,?,?)`, task.ID, task.ProjectID, toID, event)
		if err != nil {
			return nil, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	leg := "reply"
	if fromID == 0 && task.Direction == "local" {
		leg = "timeout"
	}
	if fromID == task.FromAgentID && task.Status == "canceled" {
		leg = "cancellation"
	}
	saved, err := queueLeg(tx, task, leg, fromID, toID, messageID, body, true)
	if err != nil {
		return nil, err
	}
	saved.deliveryID = id
	return saved, tx.Commit()
}

// A direct delivery has already succeeded. Record the message and its AppBus
// event together. A late follow-up cannot undo a concurrent terminal reply.
func recordLeg(app *sdk.AppCtx, task *Task, leg string, from, to int64, body string) error {
	tx, err := app.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	resume := leg == "follow_up" && task.Status == "input_required" && from == task.FromAgentID
	if leg == "follow_up" {
		next := task.Status
		if resume {
			next = "working"
		}
		task.UpdatedAt = nowUTC()
		err = tx.QueryRow(`UPDATE a2a_tasks SET status=CASE WHEN status=? THEN ? ELSE status END, updated_at=?
          WHERE id=? AND project_id=? RETURNING status`, task.Status, next, task.UpdatedAt, task.ID, task.ProjectID).Scan(&task.Status)
		if err != nil {
			return err
		}
	}
	id, err := insertMessage(tx, task.ID, from, to, body, task.Status)
	if err != nil {
		return err
	}
	// Keep initial and direct messages private. Lifecycle updates preserve
	// the existing async reply body.
	eventBody := ""
	if resume && task.Status == "working" {
		eventBody = body
	}
	saved, err := queueLeg(tx, task, leg, from, to, id, eventBody, false)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	saved.publish(app)
	return nil
}

// A failed direct send has no message row. A retryable durable reply is
// already committed and must never be reported as a failed send.
func recordDeliveryFailure(app *sdk.AppCtx, task *Task, from, to int64, initial bool) error {
	tx, err := app.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if initial {
		task.Status = "failed"
		task.UpdatedAt = nowUTC()
		if _, err = tx.Exec(`UPDATE a2a_tasks SET status='failed',updated_at=? WHERE id=? AND project_id=?`, task.UpdatedAt, task.ID, task.ProjectID); err != nil {
			return err
		}
	}
	saved, err := queueLeg(tx, task, "delivery_failed", from, to, 0, "", false)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	saved.publish(app)
	return nil
}

var deliveryMu sync.Mutex

// Delivery is at least once: a crash after acceptance but before acknowledgement
// may repeat an event, but never silently discards it.
func deliverPending(app *sdk.AppCtx, id int64) error {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	var taskID, toID int64
	var project, event string
	err := app.AppDB().QueryRow(`SELECT task_id,project_id,to_agent_id,event FROM a2a_deliveries WHERE id=? AND delivered=0`, id).Scan(&taskID, &project, &toID, &event)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	task, err := getTask(app.AppDB(), project, taskID)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("delivery task %d not found", taskID)
	}
	if _, err = app.AppDB().Exec(`UPDATE a2a_deliveries SET last_attempt_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
		return err
	}
	if err = deliverToParticipant(app, task, toID, event); err != nil {
		return err
	}
	_, err = app.AppDB().Exec(`UPDATE a2a_deliveries SET delivered=1 WHERE id=?`, id)
	return err
}

func flushDeliveries(ctx context.Context, app *sdk.AppCtx) error {
	rows, err := app.AppDB().Query(`SELECT id FROM a2a_deliveries WHERE project_id=? AND delivered=0 ORDER BY last_attempt_at,id LIMIT 100`, app.CurrentProject())
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := deliverPending(app, id); err != nil {
			app.Logger().Warn("A2A delivery remains pending", "delivery", id, "err", err)
		}
	}
	return nil
}
