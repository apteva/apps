package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var outboxDeliveryMu sync.Mutex
var outboxClient = &http.Client{Timeout: 5 * time.Second}

const (
	outboxBatch        = 100
	outboxMaxBatches   = 10
	outboxMaxBackoff   = time.Minute
	outboxNetworkLimit = 3 // unreachable gateway: stop the run after this many projects
)

type outboxEvent struct {
	id                   int64
	project, topic, body string
	attempts             int
}

// outboxRejected is an event the gateway will never accept.
type outboxRejected struct{ reason string }

func (e outboxRejected) Error() string { return e.reason }

// permanentGatewayStatus reports an answer about the event itself. 401 and 404
// are about this install (its token, its row) and can clear up.
func permanentGatewayStatus(status int) bool {
	return status >= 400 && status < 500 && status != http.StatusUnauthorized && status != http.StatusNotFound &&
		status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

func outboxBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > 6 {
		return outboxMaxBackoff
	}
	if wait := time.Second << attempts; wait < outboxMaxBackoff {
		return wait
	}
	return outboxMaxBackoff
}

func sqliteTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// flushCRMEvents delivers queued events at least once. Consumers must
// deduplicate event_id: a crash after gateway acknowledgment but before the
// local update can replay it. Events of one project keep their order. A
// transient failure delays that project only; an event the gateway can never
// accept is parked with its error, and the project goes on.
func flushCRMEvents(cancel context.Context, ctx *sdk.AppCtx) error {
	outboxDeliveryMu.Lock()
	defer outboxDeliveryMu.Unlock()
	db := ctx.AppDB()
	gateway := strings.TrimRight(os.Getenv("APTEVA_GATEWAY_URL"), "/")
	token := os.Getenv("APTEVA_OUTBOUND_TOKEN")
	if token == "" {
		token = os.Getenv("APTEVA_APP_TOKEN")
	}
	delivered, parked, networkFailures := 0, 0, 0
	var firstErr error
	defer func() {
		if delivered > 0 || parked > 0 {
			ctx.Logger().Info("crm event delivery", "delivered", delivered, "parked", parked)
		}
	}()
	for n := 0; n < outboxMaxBatches; n++ {
		batch, err := pendingOutboxEvents(db, time.Now())
		if err != nil {
			return err
		}
		blocked := map[string]bool{}
		for _, e := range batch {
			if err := cancel.Err(); err != nil {
				return err
			}
			if blocked[e.project] {
				continue
			}
			sendErr := sendOutboxEvent(cancel, ctx, gateway, token, e)
			if sendErr == nil {
				if _, err := db.Exec(`UPDATE crm_event_outbox SET delivered_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'),attempts=attempts+1,last_error=NULL,next_attempt_at=NULL WHERE id=?`, e.id); err != nil {
					return err
				}
				delivered++
				networkFailures = 0
				continue
			}
			var rejected outboxRejected
			if errors.As(sendErr, &rejected) {
				if _, err := db.Exec(`UPDATE crm_event_outbox SET parked_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'),attempts=attempts+1,last_error=?,next_attempt_at=NULL WHERE id=?`, sendErr.Error(), e.id); err != nil {
					return err
				}
				parked++
				networkFailures = 0
				ctx.Logger().Warn("crm event parked", "id", e.id, "project_id", e.project, "topic", e.topic, "err", sendErr)
				continue
			}
			if cancel.Err() != nil {
				return cancel.Err() // shutting down; not the event's fault
			}
			blocked[e.project] = true
			if firstErr == nil {
				firstErr = sendErr
			}
			if _, err := db.Exec(`UPDATE crm_event_outbox SET attempts=attempts+1,last_error=?,next_attempt_at=? WHERE id=?`,
				sendErr.Error(), sqliteTime(time.Now().Add(outboxBackoff(e.attempts+1))), e.id); err != nil {
				return err
			}
			var status outboxStatusError
			if !errors.As(sendErr, &status) {
				if networkFailures++; networkFailures >= outboxNetworkLimit {
					return firstErr
				}
			}
		}
		if len(batch) < outboxBatch {
			break
		}
	}
	return firstErr
}

// pendingOutboxEvents is the next batch in id order, without the projects
// that are waiting out a transient failure.
func pendingOutboxEvents(db *sql.DB, now time.Time) ([]outboxEvent, error) {
	rows, err := db.Query(`SELECT id,project_id,topic,payload,attempts FROM crm_event_outbox
		WHERE delivered_at IS NULL AND parked_at IS NULL
		  AND project_id NOT IN (SELECT project_id FROM crm_event_outbox
			WHERE delivered_at IS NULL AND parked_at IS NULL AND next_attempt_at IS NOT NULL AND next_attempt_at>?)
		ORDER BY id LIMIT ?`, sqliteTime(now), outboxBatch)
	if err != nil {
		return nil, err
	}
	batch := []outboxEvent{}
	for rows.Next() {
		var e outboxEvent
		if err := rows.Scan(&e.id, &e.project, &e.topic, &e.body, &e.attempts); err != nil {
			rows.Close()
			return nil, err
		}
		batch = append(batch, e)
	}
	return batch, closeRows(rows)
}

// outboxStatusError is an answer from the gateway that may change later.
type outboxStatusError struct{ status int }

func (e outboxStatusError) Error() string {
	return fmt.Sprintf("event gateway returned %d", e.status)
}

func sendOutboxEvent(cancel context.Context, ctx *sdk.AppCtx, gateway, token string, e outboxEvent) error {
	var payload map[string]any
	if err := json.Unmarshal([]byte(e.body), &payload); err != nil || payload == nil {
		return outboxRejected{"payload is not a JSON object"}
	}
	payload["event_id"] = fmt.Sprintf("crm:%s:%d", os.Getenv("APTEVA_INSTALL_ID"), e.id)
	if gateway == "" || token == "" {
		// Embedded/test contexts have a synchronous supplied emitter.
		ctx.EmitWithProject(e.topic, e.project, payload)
		return nil
	}
	body, err := json.Marshal(map[string]any{"topic": e.topic, "project_id": e.project, "data": payload})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(cancel, http.MethodPost, gateway+"/api/app-events/internal/emit", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := outboxClient.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case permanentGatewayStatus(res.StatusCode):
		return outboxRejected{fmt.Sprintf("event gateway rejected the event with %d", res.StatusCode)}
	default:
		return outboxStatusError{status: res.StatusCode}
	}
}

// pruneCRMEvents keeps acknowledgments for seven days and parked events for
// thirty. Pending events are never discarded.
func pruneCRMEvents(_ context.Context, ctx *sdk.AppCtx) error {
	if _, err := ctx.AppDB().Exec(`DELETE FROM crm_event_outbox WHERE id IN (SELECT id FROM crm_event_outbox WHERE delivered_at < strftime('%Y-%m-%dT%H:%M:%fZ','now','-7 days') LIMIT 5000)`); err != nil {
		return err
	}
	_, err := ctx.AppDB().Exec(`DELETE FROM crm_event_outbox WHERE id IN (SELECT id FROM crm_event_outbox WHERE parked_at < strftime('%Y-%m-%dT%H:%M:%fZ','now','-30 days') LIMIT 1000)`)
	return err
}

// processedEventRetention outlives any redelivery of a Messaging event, so
// removing an older row cannot let the same event count twice.
const processedEventRetention = 90 * 24 * time.Hour

// pruneProcessedEvents trims the tables that protect against duplicate
// Messaging events. A soft bounce that still counts towards an address's
// quarantine is kept: a late auto-reply correction needs it.
func pruneProcessedEvents(_ context.Context, ctx *sdk.AppCtx) error {
	cutoff := time.Now().Add(-processedEventRetention).UTC().Format("2006-01-02 15:04:05")
	if _, err := ctx.AppDB().Exec(`DELETE FROM crm_processed_messaging_events WHERE rowid IN (SELECT rowid FROM crm_processed_messaging_events WHERE processed_at < ? LIMIT 10000)`, cutoff); err != nil {
		return err
	}
	_, err := ctx.AppDB().Exec(`DELETE FROM crm_delivery_event_contributions WHERE rowid IN (SELECT rowid FROM crm_delivery_event_contributions WHERE active_soft=0 AND datetime(occurred_at) < ? LIMIT 10000)`, cutoff)
	return err
}

type workerRunKey struct {
	db   *sql.DB
	name string
}

var workerRuns = struct {
	sync.Mutex
	finished map[workerRunKey]time.Time
}{finished: map[workerRunKey]time.Time{}}

// oncePerTick wraps a worker whose body covers every project. The SDK calls
// a worker once per project on each tick; only the first call of a tick runs.
func oncePerTick(name string, every time.Duration, run func(context.Context, *sdk.AppCtx) error) func(context.Context, *sdk.AppCtx) error {
	return func(cancel context.Context, ctx *sdk.AppCtx) error {
		key := workerRunKey{ctx.AppDB(), name}
		workerRuns.Lock()
		last, ran := workerRuns.finished[key]
		workerRuns.Unlock()
		if ran && time.Since(last) < every/2 {
			return nil
		}
		err := run(cancel, ctx)
		workerRuns.Lock()
		workerRuns.finished[key] = time.Now()
		workerRuns.Unlock()
		return err
	}
}

func outboxWorkers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "crm-event-outbox", Schedule: "@every 1s", Run: oncePerTick("crm-event-outbox", time.Second, flushCRMEvents)},
		{Name: "crm-event-outbox-retention", Schedule: "@every 1m", Run: oncePerTick("crm-event-outbox-retention", time.Minute, pruneCRMEvents)},
		{Name: "crm-processed-events-retention", Schedule: "@every 1h", Run: oncePerTick("crm-processed-events-retention", time.Hour, pruneProcessedEvents)},
		{Name: "crm-contact-name-cleanup", Schedule: "@every 5m", Run: oncePerTick("crm-contact-name-cleanup", 5*time.Minute, decodeStoredNames)},
	}
}

// Production delivery is handled by the bounded worker; request handlers never
// wait on a slow event gateway. Embedded contexts use their synchronous emitter.
func deliverQueuedCRMEvents(ctx *sdk.AppCtx) error {
	if os.Getenv("APTEVA_GATEWAY_URL") != "" {
		return nil
	}
	return flushCRMEvents(context.Background(), ctx)
}
