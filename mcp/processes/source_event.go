package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// maxSourceEventData only guards worker context against runaway payloads; app
// events are far smaller. A larger payload is flagged data_truncated.
const maxSourceEventData = 256 << 10

// runSourceEvent is the app event that started a triggered run, as Processes
// received it from the platform bus. Workers use it to check where the run
// came from (app install, topic, trigger) and to read the original event
// fields instead of trusting mapped parameters alone. Nil for other runs.
func (a *App) runSourceEvent(r Run) (map[string]any, error) {
	if r.TriggerEventID == "" {
		return nil, nil
	}
	var triggerID, eventID, deliveryID, triggerRaw, eventRaw, receivedAt string
	err := a.db.QueryRow(`SELECT trigger_id,event_id,delivery_id,trigger_json,event_json,created_at FROM process_trigger_events WHERE id=? AND run_id=?`, r.TriggerEventID, r.ID).Scan(&triggerID, &eventID, &deliveryID, &triggerRaw, &eventRaw, &receivedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var event sdk.Event
	if err = json.Unmarshal([]byte(eventRaw), &event); err != nil {
		return nil, err
	}
	var trigger Trigger
	_ = json.Unmarshal([]byte(triggerRaw), &trigger)
	out := map[string]any{
		"trigger_event_id":  r.TriggerEventID,
		"trigger_id":        triggerID,
		"trigger_name":      trigger.Config.Name,
		"source_app":        event.SourceApp,
		"source_install_id": event.SourceInstallID,
		"topic":             str(event.Data, "topic"),
		"event_id":          eventID,
		"delivery_id":       deliveryID,
		"received_at":       receivedAt,
		// Test runs and operator retries are real runs but not original deliveries.
		"test":     strings.HasPrefix(deliveryID, "test:"),
		"retry_of": str(event.Data, "retry_of"),
	}
	if data, ok := event.Data["data"]; ok {
		if raw, _ := json.Marshal(data); len(raw) <= maxSourceEventData {
			out["data"] = data
		} else {
			out["data_truncated"] = true
		}
	}
	return out, nil
}
