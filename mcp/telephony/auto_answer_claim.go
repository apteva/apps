package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Registered before the policy lock. A check-in can run while an answer is
// waiting for that lock. Never block a different browser's heartbeat.
type autoPickupKey struct{ project, principal, session string }

func (a *App) protectingPickup(project, principal, session, call string) bool {
	v, ok := a.autoPickups.Load(autoPickupKey{project, principal, session})
	return ok && (call == "" || v == call)
}

var errAutoReservationExpired = errors.New("automatic answer reservation expired")
var errAutoDisabled = errors.New("automatic answering is now disabled")

func refuseAutomaticPickup(w http.ResponseWriter, err error, record func(string)) {
	code, status := "auto_answer_unavailable", http.StatusServiceUnavailable
	switch {
	case errors.Is(err, errAutoReservationExpired):
		code, status = "auto_answer_reservation_expired", 409
	case errors.Is(err, errAutoDisabled):
		code, status = "auto_answer_disabled", 409
	case err.Error() == "auto_answer_warning_required":
		code, status = "auto_answer_warning_required", 409
	}
	record(code)
	message := err.Error()
	if status == 503 {
		message = "Automatic answer validation unavailable"
	}
	writeJSONStatus(w, status, map[string]any{"code": code, "message": message})
}

// Use the call's revision sequence and outbox. Only retain a reason code,
// never browser tokens or the text of internal database errors.
func (a *App) recordPickupRefusal(call, project, reason string, automatic bool) error {
	tx, err := a.db().db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revision int64
	if err = tx.QueryRow(`UPDATE calls SET lifecycle_revision=lifecycle_revision+1 WHERE id=? AND project_id=? RETURNING lifecycle_revision`, call, project).Scan(&revision); err != nil {
		return err
	}
	const topic = "telephony.routing.offer.answer_refused"
	at, id := ringTime(time.Now()), "refusal_"+newCallID()
	eventFields := map[string]any{"event_id": id, "call_id": call, "project_id": project, "revision": revision, "topic": topic, "reason": reason, "automatic": automatic, "occurred_at": at}
	markTestCall(eventFields, call)
	raw, err := json.Marshal(eventFields)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO call_events(event_id,call_id,project_id,topic,revision,occurred_at,payload_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, id, call, project, topic, revision, at, string(raw), at); err != nil {
		return err
	}
	return tx.Commit()
}
