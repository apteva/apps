package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type outboxRow struct {
	CallID   string
	AgentID  int64
	Message  string
	Attempts int
}

func (c *callsDB) insertInboundCallWithEvent(call callRow, message string, plans ...*inboundRoutingPlan) (*callRow, bool, error) {
	tx, err := c.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var existingID string
	err = tx.QueryRow(`SELECT id FROM calls
        WHERE direction = 'inbound' AND carrier_slug = ? AND carrier_connection_id = ? AND carrier_sid = ?`,
		call.CarrierSlug, call.CarrierConnectionID, call.CarrierSID).Scan(&existingID)
	if err == nil {
		existing, scanErr := scanCall(tx.QueryRow(`SELECT `+callSelectColumns+` FROM calls WHERE id = ?`, existingID))
		return existing, false, scanErr
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	_, err = tx.Exec(`INSERT INTO calls
	        (id, thread_id, direction, agent_id, route_id, carrier_sid, carrier_request_id,
	         carrier_slug, carrier_connection_id, callback_secret, to_number, from_number,
	         forwarded_from, ingress_path, directive, voice, audio_bridge_url, status, placed_at, project_id,
		         idempotency_key, state_expires_at, deadline_at, recording_mode,
		         recording_channels, recording_storage_mode, recording_retention_days,
		         peer_kind, peer_token, handling_reason, announcement_state, announcement_text, error_message,carrier_leg_id,carrier_session_id,carrier_signaling_json,provider_event_id,provider_occurred_at,max_duration_sec,media_recovery_timeout_sec)
		        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		call.ID, call.ThreadID, call.Direction, call.AgentID, call.RouteID, call.CarrierSID, call.CarrierRequestID,
		call.CarrierSlug, call.CarrierConnectionID, call.CallbackSecret, call.ToNumber, call.FromNumber,
		call.ForwardedFrom, call.IngressPath, call.Directive, call.Voice, call.AudioBridgeURL, call.Status, call.PlacedAt, call.ProjectID,
		call.IdempotencyKey, call.StateExpiresAt, call.DeadlineAt,
		firstNonEmpty(call.RecordingMode, recordingModeOff), firstNonEmpty(call.RecordingChannels, "dual"),
		firstNonEmpty(call.RecordingStorageMode, recordingStorageCopy), call.RecordingRetentionDays,
		firstNonEmpty(call.PeerKind, peerKindRealtime), call.PeerToken, call.HandlingReason, call.AnnouncementState, call.AnnouncementText, call.ErrorMessage, call.CarrierLegID, call.CarrierSessionID, firstNonEmpty(call.CarrierSignalingJSON, "{}"), call.ProviderEventID, call.ProviderOccurredAt, callDurationOrDefault(call.MaxDurationSec), mediaRecoveryOrDefault(call.MediaRecoveryTimeoutSec))
	if err != nil {
		return nil, false, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	call.UpdatedAt = now
	if _, err := tx.Exec(`UPDATE calls SET updated_at = ? WHERE id = ?`, now, call.ID); err != nil {
		return nil, false, err
	}
	if _, err := enqueueLifecycleEventTx(tx, &call, "call.incoming", firstNonEmpty(call.ProviderOccurredAt, call.PlacedAt), lifecycleFacts{
		OccurredAt:      firstNonEmpty(call.ProviderOccurredAt, call.PlacedAt),
		Source:          "provider",
		ProviderEventID: firstNonEmpty(call.ProviderEventID, firstNonEmpty(call.CarrierSID, call.ID)+":incoming"),
	}); err != nil {
		return nil, false, err
	}
	// The incoming-call event goes to the call's agent. A call with no agent
	// (a number only people answer) has nobody to tell, and the platform
	// refuses agent 0, so no event is queued.
	if call.AgentID > 0 && !isSuppressedHandlingReason(call.HandlingReason) && (len(plans) == 0 || plans[0] == nil || (plans[0].TerminalType == "destination" && plans[0].Group == nil)) {
		if _, err := tx.Exec(`INSERT INTO inbound_event_outbox
        (call_id, project_id, agent_id, message, next_attempt_at)
        VALUES (?, ?, ?, ?, ?)`, call.ID, call.ProjectID, call.AgentID, message, now); err != nil {
			return nil, false, err
		}
	}
	if isSuppressedHandlingReason(call.HandlingReason) {
		if err := enqueueRoutingEffectTx(tx, call.ID, call.ProjectID, &inboundRoutingPlan{NodeID: "suppression", TerminalType: "reject"}); err != nil {
			return nil, false, err
		}
	}
	if len(plans) > 0 {
		if err := persistRoutingExecutionTx(tx, call.ID, call.ProjectID, plans[0]); err != nil {
			return nil, false, err
		}
	}
	stored, err := scanCall(tx.QueryRow(`SELECT `+callSelectColumns+` FROM calls WHERE id=?`, call.ID))
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	c.committed(call.ProjectID)
	return stored, true, nil
}

// outboxLease bounds how long a claimed-but-unfinished send (e.g. the process
// died mid-send) blocks a retry.
const outboxLease = 60 * time.Second

func (a *App) deliverOutboxCall(ctx *sdk.AppCtx, callID string) error {
	return a.deliverOutboxEvent(ctx, outboxRow{CallID: callID})
}

// claimOutboxEvent leases a due, undelivered row with a fresh token and
// returns the row as claimed. ok=false means another sender holds it, it is
// not yet due, or it was already delivered.
func claimOutboxEvent(ctx *sdk.AppCtx, callID string, now time.Time) (event outboxRow, token string, ok bool, err error) {
	token = newCallID()
	res, err := ctx.AppDB().Exec(`UPDATE inbound_event_outbox SET lease_token = ?, next_attempt_at = ?
        WHERE call_id = ? AND delivered_at = '' AND next_attempt_at <= ?`,
		token, now.Add(outboxLease).Format(time.RFC3339), callID, now.Format(time.RFC3339))
	if err != nil {
		return event, "", false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return event, "", false, err
	}
	err = ctx.AppDB().QueryRow(`SELECT call_id, agent_id, message, attempts
        FROM inbound_event_outbox WHERE call_id = ? AND lease_token = ?`, callID, token).
		Scan(&event.CallID, &event.AgentID, &event.Message, &event.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return event, "", false, nil
	}
	return event, token, err == nil, err
}

func (a *App) deliverOutboxEvent(ctx *sdk.AppCtx, due outboxRow) error {
	now := time.Now().UTC()
	event, token, ok, err := claimOutboxEvent(ctx, due.CallID, now)
	if err != nil || !ok {
		return err
	}
	err = ctx.PlatformAPI().SendEvent(event.AgentID, event.Message)
	if err == nil {
		// Conditional on the lease: a re-arm for a new agent clears the token,
		// so this send cannot mark the new message delivered.
		_, markErr := ctx.AppDB().Exec(`UPDATE inbound_event_outbox
            SET delivered_at = ?, last_error = '', lease_token = '' WHERE call_id = ? AND delivered_at = '' AND lease_token = ?`,
			time.Now().UTC().Format(time.RFC3339), event.CallID, token)
		return markErr
	}
	delaySeconds := math.Min(300, math.Pow(2, float64(min(event.Attempts, 8))))
	_, _ = ctx.AppDB().Exec(`UPDATE inbound_event_outbox
        SET attempts = attempts + 1, last_error = ?, next_attempt_at = ?, lease_token = ''
        WHERE call_id = ? AND delivered_at = '' AND lease_token = ?`,
		err.Error(), time.Now().UTC().Add(time.Duration(delaySeconds)*time.Second).Format(time.RFC3339), event.CallID, token)
	return err
}

func (a *App) enqueueImmediateAnswer(route *routeRow, callID string) {
	if route == nil || route.AnswerMode != answerModeRealtimeImmediate || globalCtx == nil {
		return
	}
	routeCopy := *route
	ctx := globalCtx.WithProject(route.ProjectID)
	runtimeDone, err := a.runtimeBegin(false)
	if err != nil {
		return
	}
	go func() {
		defer runtimeDone()
		if err := a.answerImmediateCall(ctx, &routeCopy, callID); err != nil {
			ctx.Logger().Warn("immediate inbound answer", "call", callID, "route", routeCopy.ID, "err", err)
		}
	}()
}

func (a *App) answerImmediateCall(ctx *sdk.AppCtx, route *routeRow, callID string) error {
	if route == nil || !route.Enabled || route.AnswerMode != answerModeRealtimeImmediate {
		return nil
	}
	row, err := a.db().findCall(callID)
	if err != nil {
		return fmt.Errorf("load call: %w", err)
	}
	if row == nil || row.RouteID != route.ID || row.ProjectID != route.ProjectID || row.AgentID != route.AgentID {
		return nil
	}
	if row.Status != "pending" {
		return nil
	}
	if isSuppressedHandlingReason(row.HandlingReason) {
		return nil
	}
	if !a.callUsesDirectSIP(row) && (row.CarrierSlug == "twilio" || row.CarrierSlug == "plivo") {
		// XML pull transports start media from their authenticated inbound/wait
		// response. A background REST redirect would start it a second time,
		// replacing the first stream while its bridge claim is still active.
		// Recovery may prepare Core, but only that callback activates media.
		_, err = a.prepareInboundRealtime(ctx, row, route.AutoDirective, route.AutoVoice, route.AutoGreeting)
		return err
	}
	_, err = a.answerCall(ctx, row, route.AutoDirective, route.AutoVoice, route.AutoGreeting, true)
	return err
}

func (a *App) runAutoAnswerTick(workerCtx context.Context, ctx *sdk.AppCtx) error {
	project := ctx.CurrentProject()
	if project == "" {
		return nil
	}
	rows, err := ctx.AppDB().Query(`SELECT c.id, r.id
        FROM calls c INDEXED BY idx_calls_pending_answer JOIN inbound_routes r ON r.id = c.route_id
        WHERE c.project_id = ? AND c.direction = 'inbound' AND c.status = 'pending'
	          AND c.handling_reason=''
          AND r.enabled = 1
          AND (c.state_expires_at = '' OR c.state_expires_at > ?)
        ORDER BY c.placed_at LIMIT 20`, project, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	type pendingAnswer struct{ callID, routeID string }
	var pending []pendingAnswer
	for rows.Next() {
		var item pendingAnswer
		if err := rows.Scan(&item.callID, &item.routeID); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	answers := map[string]*routeRow{}
	calls := []string{}
	for _, item := range pending {
		row, err := a.db().findCall(item.callID)
		if err != nil {
			return err
		}
		if row == nil {
			continue
		}
		route, plan, err := a.routingPlanForCall(row, nil)
		if err != nil {
			return err
		}
		if plan != nil && plan.TerminalType != "destination" && plan.TerminalType != "ring_group" {
			continue
		}
		if route == nil || route.AnswerMode != answerModeRealtimeImmediate {
			continue
		}
		answers[item.callID] = route
		calls = append(calls, item.callID)
	}
	return a.forEachCall(workerCtx, project, calls, func(call string) {
		if err := a.answerImmediateCall(ctx, answers[call], call); err != nil {
			ctx.Logger().Warn("recover immediate inbound answer", "call", call, "route", answers[call].ID, "err", err)
		}
	})
}

func (a *App) runLifecycleTick(workerCtx context.Context, ctx *sdk.AppCtx) error {
	if err := a.runRoutingEffects(workerCtx, ctx); err != nil {
		return err
	}
	project := ctx.CurrentProject()
	if project == "" {
		return nil
	}
	now := time.Now().UTC()
	if _, err := ctx.AppDB().ExecContext(workerCtx, `UPDATE call_offers SET status='expired' WHERE project_id=? AND run_id='' AND status='offered' AND expires_at<=?`, project, now.Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if err := a.publishLifecycleEventsContext(workerCtx, ctx, ""); err != nil {
		ctx.Logger().Warn("publish pending call lifecycle events", "err", err)
	}

	if err := a.publishAccountEvents(workerCtx, ctx); err != nil {
		ctx.Logger().Warn("publish pending carrier account events", "err", err)
	}

	rows, err := ctx.AppDB().Query(`SELECT call_id, agent_id, message, attempts
        FROM inbound_event_outbox
        WHERE project_id = ? AND delivered_at = '' AND next_attempt_at <= ?
        ORDER BY next_attempt_at LIMIT 20`, project, now.Format(time.RFC3339))
	if err != nil {
		return err
	}
	var events []outboxRow
	for rows.Next() {
		var event outboxRow
		if err := rows.Scan(&event.CallID, &event.AgentID, &event.Message, &event.Attempts); err != nil {
			rows.Close()
			return err
		}
		events = append(events, event)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, event := range events {
		if err := a.deliverOutboxEvent(ctx, event); err != nil {
			ctx.Logger().Warn("deliver incoming call event", "call", event.CallID, "err", err)
		}
	}

	expired, err := a.db().listWhereOn("idx_calls_live_lifecycle", `project_id = ?
        AND status NOT IN ('completed','failed','no-answer','busy','canceled')
        AND ((state_expires_at <> '' AND state_expires_at <= ?)
          OR (duration_started_at='' AND deadline_at <> '' AND deadline_at <= ?)
 OR (connected_deadline_at<>'' AND connected_deadline_at<=?)
 OR (media_deadline_at<>'' AND media_deadline_at<=?))
        ORDER BY placed_at LIMIT 50`, project, now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		return err
	}
	due := map[string]*callRow{}
	calls := []string{}
	for i := range expired {
		due[expired[i].ID] = &expired[i]
		calls = append(calls, expired[i].ID)
	}
	return a.forEachCall(workerCtx, project, calls, func(call string) {
		row := due[call]
		if err := a.expireCall(ctx, row); err != nil {
			ctx.Logger().Warn("expire call", "call", row.ID, "status", row.Status, "err", err)
			_ = a.db().setStateExpiry(row.ID, now.Add(30*time.Second))
		}
	})
}

func (a *App) expireCall(ctx *sdk.AppCtx, row *callRow) error {
	return a.expireCallAt(ctx, row, time.Now().UTC())
}

// Explicit clock makes multi-hour and boundary tests immediate and deterministic.
func (a *App) expireCallAt(ctx *sdk.AppCtx, row *callRow, now time.Time) error {
	if row == nil {
		return nil
	}
	// The activation journal owns its deadline and failure classification. Do
	// this before taking the claim lock because its driver takes the same lock.
	var activating bool
	if err := a.db().db.QueryRow(`SELECT EXISTS(SELECT 1 FROM carrier_activations WHERE call_id=? AND status IN ('pending','waiting','failed'))`, row.ID).Scan(&activating); err != nil {
		return err
	}
	if activating {
		err := a.driveCarrierActivation(ctx, row.ID)
		if errors.Is(err, errAnswerPreparationInProgress) || errors.Is(err, errAnswerCallEnded) {
			return nil
		}
		return err
	}
	unlock := a.softphones.lockClaim(row.ID)
	defer unlock()
	fresh, err := a.db().findCall(row.ID)
	if err != nil {
		return err
	}
	if fresh == nil || isTerminalStatus(fresh.Status) {
		return nil
	}
	// The worker's snapshot may predate a successful adviser claim or a routing
	// transition that extended the deadline. Recheck while holding the claim lock.
	reasonCode := callExpiryReason(fresh, now)
	if reasonCode == "" {
		return nil
	}
	// A browser pick-up that never attached returns the call to routing.
	if reasonCode == "state_timeout" {
		if handled, err := a.releaseUnattachedClaim(fresh); handled || err != nil {
			return err
		}
	}

	row = fresh
	if reasonCode == terminationTimeLimit {
		// Persist the intentional reason before the carrier can call us back.
		// A failed command stays retryable without losing its classification.
		_, err := a.db().db.Exec(`UPDATE calls SET termination_reason='time_limit',termination_cause='max_duration',termination_initiator='telephony' WHERE id=? AND status NOT IN ('completed','failed','busy','no-answer','canceled')`, row.ID)
		if err != nil {
			return err
		}
	}
	if err := a.terminateCarrierCall(ctx, row); err != nil {
		return fmt.Errorf("carrier termination: %w", err)
	}

	if err := a.killCallThread(ctx, row); err != nil {
		ctx.Logger().Warn("kill expired call thread", "call", row.ID, "err", err)
	}
	if reasonCode == terminationTimeLimit {
		_, err := a.db().updateStatusWithFacts(row.ID, "completed", "", lifecycleFacts{Source: "telephony", OccurredAt: now.Format(time.RFC3339Nano), TerminationCause: "max_duration", TerminationInitiator: "telephony"})
		return err
	}
	status := "failed"
	reason := "call lifecycle deadline exceeded"
	if row.Status == "pending" || row.Status == "answering" || row.Status == "initiated" || row.Status == "ringing" {
		status = "no-answer"
		reason = "call was not connected before its deadline"
	}
	if row.RoutingResolution == "routing_error" && row.ErrorMessage == "carrier action retry limit exceeded" {
		status = "failed"
		reason = row.ErrorMessage
	}
	if reasonCode == "media_timeout" {
		reason = "media transport did not recover before its deadline"
	}
	_, err = a.db().updateStatusWithFacts(row.ID, status, reason, lifecycleFacts{Source: "telephony", OccurredAt: now.Format(time.RFC3339Nano), TerminationCause: reasonCode, TerminationInitiator: "telephony"})
	return err
}
