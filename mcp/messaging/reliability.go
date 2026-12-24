package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"net/url"
	"time"
)

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// Insertion and its resumable source commit together. Raw source is internal only
// and removed after successful processing; it is never returned or routed.
func persistInbound(ctx *sdk.AppCtx, pid, kind string, source any, query string, args ...any) (sql.Result, error) {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(query, args...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		id, _ := res.LastInsertId()
		if _, err = tx.Exec(`INSERT INTO inbound_jobs(message_id,project_id,source_kind,source) VALUES(?,?,?,?)`, id, pid, kind, string(mustJSON(source))); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

const maxInboundAttempts = 8

func processInboundJob(ctx *sdk.AppCtx, pid string, id int64, force bool) error {
	now := time.Now().Unix()
	if force {
		if _, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET status='pending',attempts=0,next_attempt=0 WHERE message_id=? AND project_id=? AND lease_until<=?`, id, pid, now); err != nil {
			return err
		}
	}
	leaseToken := rand.Text()
	res, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET lease_token=?,status='running', attempts=attempts+1,lease_until=? WHERE message_id=? AND project_id=? AND status IN ('pending','running') AND lease_until<=? AND next_attempt<=?`, leaseToken, now+600, id, pid, now, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	stopHeartbeat := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopHeartbeat:
				return
			case <-ticker.C:
				_, _ = ctx.AppDB().Exec(`UPDATE inbound_jobs SET lease_until=? WHERE message_id=? AND project_id=? AND status='running' AND lease_token=?`, time.Now().Unix()+600, id, pid, leaseToken)
			}
		}
	}()
	defer func() { close(stopHeartbeat); <-heartbeatDone }()
	var kind, source string
	var attempts int
	err = ctx.AppDB().QueryRow(`SELECT source_kind,source,attempts FROM inbound_jobs WHERE message_id=?`, id).Scan(&kind, &source, &attempts)
	if err == nil {
		err = runInboundJob(ctx, pid, id, kind, source, attempts >= maxInboundAttempts)
	}
	status, lastError, next := "done", "", int64(0)
	if err != nil {
		status = "pending"
		lastError = truncate(err.Error(), 500)
		next = now + int64(30*(1<<min(attempts, 10)))
		if attempts >= maxInboundAttempts {
			status = "failed"
		}
	}
	_, finishErr := ctx.AppDB().Exec(`UPDATE inbound_jobs SET status=?,last_error=?,next_attempt=?,lease_until=0,source=CASE WHEN ?='done' THEN '{}' ELSE source END WHERE message_id=? AND project_id=? AND lease_token=?`, status, lastError, next, status, id, pid, leaseToken)
	if err != nil {
		_, _ = ctx.AppDB().Exec(`UPDATE messages SET route_status=CASE WHEN ?='failed' THEN 'failed' ELSE 'target_failed' END,route_error=? WHERE id=? AND project_id=?`, status, lastError, id, pid)
		return err
	}
	if finishErr == nil {
		message, readErr := dbMessageGet(ctx.AppDB(), pid, id)
		if readErr != nil {
			return readErr
		}
		if message != nil && message.Direction == "out" && kind == "gmail-sent" && message.RouteStatus == "not_applicable" {
			// Refresh Messaging without replaying a historical send into
			// automations or pretending it was an inbound CRM delivery.
			emitMessagingEvent(ctx, pid, "message.event", map[string]any{"id": id, "message_id": id,
				"channel": message.Channel, "direction": "out", "status": message.Status,
				"kind": "synced", "provider": "gmail", "attachment_count": messageAttachmentCount(message)})
		}
		if message != nil && message.Direction == "in" && (message.RouteStatus == "ok" || message.RouteStatus == "inbox_only") && message.MatchedRecipient != "" {
			payload := map[string]any{"id": id, "message_id": id, "channel": message.Channel, "direction": "in",
				"route_status": message.RouteStatus, "matched_recipient": message.MatchedRecipient, "receiving_identity": message.ReceivingIdentity,
				"envelope_recipients": message.EnvelopeRecipients, "from": message.From,
				"idempotency_key": fmt.Sprintf("messaging:%s:%d", pid, id), "attachment_count": messageAttachmentCount(message)}
			if message.Channel == channelEmail {
				payload["to"], payload["cc"] = []string{message.MatchedRecipient}, []string{}
				payload["header_to"], payload["header_cc"] = message.To, message.CC
			}
			emitMessagingEvent(ctx, pid, "message.received", payload)
			emitMessagingEvent(ctx, pid, "message.processed", payload)
		}
	}
	return finishErr
}

func runInboundJob(ctx *sdk.AppCtx, pid string, id int64, kind, source string, lastAttempt bool) error {
	m, err := dbMessageGet(ctx.AppDB(), pid, id)
	if err != nil {
		return err
	}
	if m == nil {
		return errors.New("message missing")
	}
	if kind == "gmail-sent" {
		if m.Direction != "out" || m.ProviderSlug != "gmail" {
			return errors.New("invalid Gmail sent import job")
		}
		if _, owned, err := gmailOwnedMailbox(ctx, pid, m.ProviderConnectionID); err != nil || !owned {
			if err != nil {
				return err
			}
			_, err = ctx.AppDB().Exec(`UPDATE messages SET route_status='quarantined',route_error='Gmail mailbox/project ownership mismatch' WHERE id=? AND project_id=?`, id, pid)
			return err
		}
	} else {
		if m.Direction != "in" {
			return errors.New("outbound messages cannot enter inbound routing")
		}
		if eligible, err := ensureInboundEmailOwnership(ctx, pid, m); err != nil || !eligible {
			return err
		}
	}
	// STOP is applied on every attempt, including retries after a failed write.
	if m.Channel != channelEmail && isStopKeyword(m.BodyText) {
		address := canonicalAddrForChannel(m.Channel, m.From)
		existing, err := dbSuppressionGetExact(ctx.AppDB(), pid, m.Channel, "address", address)
		if err != nil {
			return err
		}
		if existing == nil || existing.Direction != "both" {
			if _, err := upsertSuppressionAndEmit(ctx, pid, m.Channel, "address", address, "stop-keyword", "auto"); err != nil {
				return err
			}
		}
	}

	var verdicts map[string]string
	_ = json.Unmarshal(m.Verdicts, &verdicts)
	if verdicts["virus"] == "FAIL" {
		return quarantineInbound(ctx, pid, id, "SES virus verdict failed")
	}
	var inputs []providerAttachment
	switch kind {
	case "email", "gmail-sent", "telnyx":
		if source != "{}" {
			if err := json.Unmarshal([]byte(source), &inputs); err != nil {
				return err
			}
		}
	case "twilio":
		var form url.Values
		if err := json.Unmarshal([]byte(source), &form); err != nil {
			return err
		}
		if len(form) > 0 {
			var sender *senderRow
			if len(m.To) > 0 {
				sender, _ = dbFindSender(ctx.AppDB(), pid, m.Channel, m.To[0])
			}
			connectionID := m.ProviderConnectionID
			if connectionID == 0 {
				if legacy := ctx.IntegrationFor("phone_provider"); legacy != nil {
					connectionID = legacy.ConnectionID
				}
			}
			bound, bindErr := choosePhoneBinding(ctx, connectionID, sender, m.Channel)
			if bindErr != nil || bound == nil {
				return errors.New("phone provider missing")
			}
			token := phoneCredential(ctx, bound.ConnectionID, "auth_token")
			if token == "" {
				return errors.New("Twilio credentials unavailable")
			}
			inputs = twilioInboundAttachments(form, m.ProviderMessageID, form.Get("AccountSid"), token)
		}
	}
	ready := map[string]bool{}
	for _, att := range m.Attachments {
		if att.ProcessingStatus == "ready" {
			ready[att.ProviderRef] = true
		}
	}
	pending := []providerAttachment{}
	for _, att := range inputs {
		if !ready[att.ProviderRef] {
			pending = append(pending, att)
		}
	}
	processed := prepareInboundAttachments(ctx, pid, pending)
	if err := dbInsertMessageAttachments(ctx.AppDB(), pid, id, processed); err != nil {
		return err
	}
	for _, att := range processed {
		// Only a failure that can clear up is worth holding the message for, and
		// not beyond the last attempt: the message matters more than the file.
		if att.ProcessingStatus != "ready" && att.Transient && !lastAttempt {
			return fmt.Errorf("attachment %s: %s", att.Filename, att.ProcessingError)
		}
	}
	m, err = dbMessageGet(ctx.AppDB(), pid, id)
	if err != nil {
		return err
	}
	if kind == "gmail-sent" {
		_, err = ctx.AppDB().Exec(`UPDATE messages SET route_status='not_applicable',route_error='' WHERE id=? AND project_id=?`, id, pid)
		return err
	}
	if inboxOnly, err := phoneInboxOnly(ctx, m); inboxOnly || err != nil {
		return err
	}
	return dispatchInbound(ctx, pid, m)
}

func (a *App) retryMessagingWork(ctx *sdk.AppCtx) error {
	rows, err := ctx.AppDB().Query(`SELECT message_id,project_id FROM inbound_jobs WHERE status IN ('pending','running') AND next_attempt<=? AND lease_until<=? ORDER BY message_id LIMIT 25`, time.Now().Unix(), time.Now().Unix())
	if err != nil {
		return err
	}
	type job struct {
		id  int64
		pid string
	}
	jobs := []job{}
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.pid); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := processInboundJob(ctx.WithProject(j.pid), j.pid, j.id, false); err != nil {
			ctx.Logger().Warn("inbound retry", "message_id", j.id, "err", err)
		}
	}
	if err := replayProviderEvents(ctx); err != nil {
		return err
	}
	if err := pruneProcessedWork(ctx); err != nil {
		ctx.Logger().Warn("messaging retention", "err", err)
	}
	return reconcilePendingAutoResponses(ctx)
}

func queueProviderEvents(ctx *sdk.AppCtx, pid, topic string, events []providerEvent) error {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, ev := range events {
		if ev.ProviderEventID == "" {
			ev.ProviderEventID = stableProviderEventID(&Message{}, ev)
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO unmatched_provider_events(project_id,provider_id,event_id,topic_arn,payload) VALUES(?,?,?,?,?)`, pid, ev.ProviderMessageID, ev.ProviderEventID, topic, string(mustJSON(ev))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// replayProviderEvents applies queued events whose message is now known. An
// event that still cannot be applied backs off, so it never blocks later ones.
func replayProviderEvents(ctx *sdk.AppCtx) error {
	return replayQueuedEvents(ctx, `e.next_attempt<=? AND EXISTS(SELECT 1 FROM messages m WHERE m.provider_message_id=e.provider_id AND (e.project_id='' OR m.project_id=e.project_id)) ORDER BY e.next_attempt,e.id`, time.Now().Unix())
}

// replayProviderEventsFor is the send path's version: one provider ID, indexed.
func replayProviderEventsFor(ctx *sdk.AppCtx, providerID string) error {
	if providerID == "" {
		return nil
	}
	return replayQueuedEvents(ctx, `e.provider_id=? ORDER BY e.id`, providerID)
}

func replayQueuedEvents(ctx *sdk.AppCtx, where string, args ...any) error {
	rows, err := ctx.AppDB().Query(`SELECT e.id,e.project_id,e.topic_arn,e.payload,e.attempts FROM unmatched_provider_events e WHERE `+where+` LIMIT 200`, args...)
	if err != nil {
		return err
	}
	type pendingEvent struct {
		id              int64
		pid, topic, raw string
		attempts        int
	}
	pending := []pendingEvent{}
	for rows.Next() {
		var p pendingEvent
		if err := rows.Scan(&p.id, &p.pid, &p.topic, &p.raw, &p.attempts); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, p := range pending {
		applied, err := replayQueuedEvent(ctx, p.pid, p.topic, p.raw)
		if err != nil {
			ctx.Logger().Warn("provider event replay", "event_id", p.id, "err", err)
		}
		if applied {
			_, err = ctx.AppDB().Exec(`DELETE FROM unmatched_provider_events WHERE id=?`, p.id)
		} else {
			// 1 minute, doubling to at most about 17 hours.
			next := time.Now().Unix() + int64(60*(1<<min(p.attempts, 10)))
			_, err = ctx.AppDB().Exec(`UPDATE unmatched_provider_events SET attempts=attempts+1,next_attempt=? WHERE id=?`, next, p.id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func replayQueuedEvent(ctx *sdk.AppCtx, pid, topic, raw string) (bool, error) {
	var ev providerEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return false, err
	}
	var m *Message
	var err error
	if ev.ConnectionID > 0 {
		m, err = providerMessageForAccount(ctx, pid, ev.Provider, ev.ConnectionID, ev.ProviderMessageID)
	} else if ev.Provider == "twilio" {
		legacy := ctx.IntegrationFor("phone_provider")
		if legacy == nil {
			return false, nil
		}
		m, err = providerMessageForAccount(ctx, pid, "twilio", legacy.ConnectionID, ev.ProviderMessageID)
	} else {
		m, err = dbMessageByProviderID(ctx.AppDB(), pid, ev.ProviderMessageID)
	}
	if err != nil || m == nil {
		return false, err
	}
	if topic != "" && !snsTopicAuthorized(ctx, m.ProjectID, topic, "ses_bounce_topic_arn") {
		return false, nil
	}
	if _, err := persistAndEmitProviderEvent(ctx, m, ev); err != nil {
		return false, err
	}
	return true, nil
}

func scheduleInboundRetry(ctx *sdk.AppCtx, pid string, id int64) error {
	_, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET next_attempt=0 WHERE message_id=? AND project_id=? AND status='pending'`, id, pid)
	return err
}
