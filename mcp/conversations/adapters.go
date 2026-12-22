package main

// adapters.go — the transport seam.
//
// An adapter delivers messages to one internal surface. `web` (the SSE
// hub) is always configured; inbound agent turns, approval results, and
// sibling-app callbacks all use the durable ledger. Telegram implements the first external
// transport through a platform-managed integration connection.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const messageIntentSoftBreak = "soft_break"

type adapter interface {
	// ID is the target prefix this adapter owns (for example "web").
	ID() string
	// Deliver pushes one message to one target address (the part after
	// "<id>:" in a deliveries.target).
	Deliver(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error
}

type adapterRegistry struct {
	byID map[string]adapter
}

func newAdapterRegistry(app *App, h *hub) *adapterRegistry {
	r := &adapterRegistry{byID: map[string]adapter{}}
	r.register(&webAdapter{hub: h})
	r.register(&agentAdapter{app: app})
	r.register(&componentAdapter{app: app})
	r.register(&agentInboundAdapter{app: app})
	r.register(&appCallbackAdapter{})
	r.register(&telegramAdapter{app: app})
	return r
}

func (r *adapterRegistry) register(a adapter) { r.byID[a.ID()] = a }

// dispatch routes "web:user:1" → webAdapter with target "user:1".
func (r *adapterRegistry) dispatch(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	prefix, rest, found := strings.Cut(target, ":")
	if !found {
		return fmt.Errorf("malformed delivery target %q", target)
	}
	a, ok := r.byID[prefix]
	if !ok {
		return fmt.Errorf("no adapter for target %q", target)
	}
	return a.Deliver(app, rest, conv, msg)
}

// ─── web (channel zero) ──────────────────────────────────────────────

// webAdapter delivers to dashboard SSE subscribers. It cannot fail in
// the ledger sense — the hub is in-process and reconnecting clients
// backfill from the store via ?since= — so Deliver always succeeds once
// published.
type webAdapter struct{ hub *hub }

func (w *webAdapter) ID() string { return "web" }

// Web targets are explicit scopes:
//
//	"conv"      → the open chat panel(s) for this conversation
//	"user:<id>" → that user's bell/tray stream
//	"project"   → every connected user-scope stream in this project
func (w *webAdapter) Deliver(_ *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	switch {
	case target == "conv":
		w.hub.publish(conv.ID, *msg)
	case target == "project":
		w.hub.publishProject(conv.ProjectID, *msg)
	default:
		if userID, ok := strings.CutPrefix(target, "user:"); ok && userID != "" && userID != "0" {
			w.hub.publishToUser(conv.ProjectID+":"+userID, *msg)
		}
	}
	return nil
}

// agentAdapter is the durable approval-result transport. Failed agent/thread
// delivery stays in the outbox and is retried by the worker.
type agentAdapter struct{ app *App }

func (*agentAdapter) ID() string { return "agent" }

func (d *agentAdapter) Deliver(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	if app == nil {
		return errors.New("platform unavailable")
	}
	parts := strings.SplitN(target, ":", 2)
	agentID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || agentID <= 0 {
		return fmt.Errorf("malformed agent target %q", target)
	}
	event := sdk.ThreadEvent{ID: fmt.Sprintf("conversation:approval:%d:result", msg.ID), Message: formatApprovalResult(msg.ID, cardStatus(msg), cardNote(msg))}
	if conv != nil {
		event.Message = fmt.Sprint(event.Message) + "\nOriginating conversation_id=" + conv.ID + ". Acknowledge receipt of this decision to the operator in this conversation before continuing any approved work. Receipt does not mean the work has succeeded."
	}
	threadID := "main"
	if len(parts) == 2 && parts[1] != "" {
		raw, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return fmt.Errorf("malformed agent thread target: %w", err)
		}
		threadID = string(raw)
	}
	if strings.HasPrefix(threadID, "voice-") && d.app != nil && conv != nil {
		var status string
		err := d.app.store.db.QueryRow(`SELECT status FROM conversation_voice_sessions WHERE conversation_id=? AND agent_id=? AND thread_id=?`, conv.ID, agentID, threadID).Scan(&status)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows || status != "active" {
			chatThread, _, ensureErr := d.app.ensureConversationThreadForAgent(app, conv, agentID, nil)
			if ensureErr != nil {
				return ensureErr
			}
			if chatThread != "" {
				threadID = chatThread
			} else {
				threadID = "main"
			}
			event.Message = fmt.Sprint(event.Message) + "\nThis approval originated during a voice session that has ended. Continue any approved work in this durable conversation; do not resume the ended voice thread."
		}
	}
	mainRouted := conv != nil && threadID == mainThreadID && d.app != nil && d.app.store.mainRouted(conv.ID, agentID)
	if mainRouted {
		event.Message = fmt.Sprint(event.Message) + fmt.Sprintf("\nYou answer conversation %s from main. Acknowledge with conversations_send conversation_id=%s, phase=acknowledgement, approval_message_id=%d, then continue there as usual.", conv.ID, conv.ID, msg.ID)
	} else if conv != nil && threadID == mainThreadID {
		event.Message = fmt.Sprint(event.Message) + fmt.Sprintf("\nUse conversations_send with conversation_id=%s, phase=acknowledgement, approval_message_id=%d to acknowledge this decision from main. This exception only permits the receipt; ordinary replies remain in their conversation thread.", conv.ID, msg.ID)
	}
	client := app.AgentEventsAPI()
	if client == nil {
		return errors.New("platform does not support idempotent approval receipts")
	}
	// Anchor the new response after the current transcript, not the original
	// approval's creation time: resolving an old card starts a new turn.
	afterID := msg.ID
	if d.app != nil && conv != nil {
		if err := d.app.store.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM messages WHERE conversation_id=?`, conv.ID).Scan(&afterID); err != nil {
			return err
		}
	}
	// Main answering this conversation does the approved work for it, as
	// after a chat message: open a response gated on Core's receipt of the
	// verdict, before sending since Core can start before the receipt
	// returns, so main's calls and headings show here. A response already
	// running in this conversation takes the verdict in its own turn.
	opened := false
	if mainRouted && !d.app.streamer.hasActiveResponse(conv.ID, agentID) {
		d.app.streamer.emitEventAck(conv.ID, threadID, agentID, afterID, fmt.Sprint(event.Message))
		opened = true
	}
	closeResponse := func() {
		if opened {
			d.app.streamer.finishResponse(conv.ID, agentID, afterID)
		}
	}
	receipt, err := client.SendTrackedAgentEvent(sdk.AgentEventRequest{AgentID: agentID, ThreadID: threadID, SourceEventID: event.ID, Message: event.Message})
	if err != nil {
		closeResponse()
		return err
	}
	if receipt == nil || receipt.SourceEventID != event.ID || receipt.ThreadID != threadID || (!receipt.Accepted && !receipt.Duplicate) {
		closeResponse()
		return errors.New("platform did not acknowledge the original approval destination")
	}
	if receipt.Duplicate {
		closeResponse() // Already delivered: no new turn starts.
		return nil
	}
	if d.app != nil && conv != nil && !mainRouted {
		d.app.streamer.emitAck(conv.ID, threadID, agentID, afterID)
	}
	return nil
}

// agentInboundAdapter is the user-message side of the same durable ledger.
// Every retry uses EnsureThread.Events with the same event id; accepted and
// duplicate receipts are both success, so a timeout cannot create two turns.
type agentInboundAdapter struct{ app *App }

func (*agentInboundAdapter) ID() string { return "agent-inbound" }

func (d *agentInboundAdapter) Deliver(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	if app == nil {
		return errors.New("platform unavailable")
	}
	agentID, err := strconv.ParseInt(target, 10, 64)
	if err != nil || agentID <= 0 {
		return fmt.Errorf("malformed inbound agent target %q", target)
	}
	eligible, err := d.app.store.IsParticipantAgent(conv.ID, agentID)
	if err != nil {
		return err
	}
	if !eligible {
		return errors.New("agent is no longer a participant")
	}
	if _, err := d.app.pastedTextBlocks(context.Background(), msg); err != nil {
		return err
	}
	targets := messageTargetAgentIDs(msg)
	event := sdk.ThreadEvent{
		ID:      conversationThreadEventID(conv.ID, msg.ID, agentID),
		Message: d.app.agentEventPayload(conv, msg, agentID, targets),
	}
	// Register before EnsureThread: Core can start before its receipt returns.
	threadID := conversationThreadID(conv.ID)
	if state, _ := d.app.store.AgentThread(conv.ID, agentID); state != nil && state.ThreadID != "" {
		threadID = state.ThreadID
	}
	ack := messageIntent(msg) != messageIntentSoftBreak
	if ack {
		d.app.streamer.emitInboundAck(conv.ID, threadID, agentID, msg)
	}
	if threadID == mainThreadID {
		return d.deliverMain(app, conv, msg, agentID, targets, event, ack)
	}
	resumed := d.app.store.threadDormant(conv.ID, agentID)
	if hasTransferableAttachments(msg) {
		var files sdk.FileReferencesClient
		files, err = sharedFileReferences(app, conv.ProjectID)
		if err == nil {
			// Establish the server-owned scope before granting file access.
			// Bypass the eventless cache so a recreated thread is scoped again.
			threadID, _, err = d.app.ensureConversationThreadForAgent(app, conv, agentID, nil, true)
		}
		if err == nil {
			var refs map[string]sdk.FileHandle
			refs, err = d.app.registerAgentFileReferences(context.Background(), files, conv, msg, agentID, threadID)
			if err == nil {
				event.Message = d.app.agentEventPayloadWithFileRefs(conv, msg, agentID, targets, refs)
			}
		}
	}
	if resumed {
		event.Message = withResumeNotice(event.Message, conv)
	}
	var delivered bool
	if err == nil {
		_, delivered, err = d.app.ensureConversationThreadForAgent(app, conv, agentID, &event)
	}
	if err != nil || !delivered {
		if ack {
			d.app.streamer.finishResponse(conv.ID, agentID, msg.ID)
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("platform did not confirm inbound event %q", event.ID)
	}
	if resumed {
		d.app.store.markThreadActive(conv.ID, agentID)
	}
	// A soft break is sent only while an existing response is active. Keep that
	// response's acknowledgement/stream bubble authoritative instead of
	// replacing it with a second synthetic ack that could settle out of order.
	// The durable "Break requested" transcript row is the immediate feedback.
	return nil
}

// deliverMain hands an inbound message to the agent's main thread. Main is
// never ensured or reconfigured; file references are granted to main itself.
func (d *agentInboundAdapter) deliverMain(app *sdk.AppCtx, conv *Conversation, msg *Message, agentID int64, targets []int64, event sdk.ThreadEvent, ack bool) error {
	var err error
	if hasTransferableAttachments(msg) {
		var files sdk.FileReferencesClient
		files, err = sharedFileReferences(app, conv.ProjectID)
		if err == nil {
			var refs map[string]sdk.FileHandle
			refs, err = d.app.registerAgentFileReferences(context.Background(), files, conv, msg, agentID, mainThreadID)
			if err == nil {
				event.Message = d.app.agentEventPayloadWithFileRefs(conv, msg, agentID, targets, refs)
			}
		}
	}
	if err == nil {
		err = deliverToMain(app, conv, agentID, event)
	}
	if err != nil && ack {
		d.app.streamer.finishResponse(conv.ID, agentID, msg.ID)
	}
	return err
}

type appCallbackAdapter struct{}

func (*appCallbackAdapter) ID() string { return "callback-app" }

func (*appCallbackAdapter) Deliver(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	if app == nil {
		return errors.New("platform unavailable")
	}
	parts := strings.SplitN(target, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("malformed app callback target %q", target)
	}
	var out map[string]any
	return app.WithProject(conv.ProjectID).PlatformAPI().CallAppResult(parts[0], parts[1], map[string]any{
		"operation_id": fmt.Sprintf("conversations:approval:%d", msg.ID),
		"message_id":   msg.ID,
		"action_id":    cardStatus(msg),
		"note":         cardNote(msg),
	}, &out)
}

func approvalDeliveryTarget(m *Message) string {
	if m.SourceApp != "" && m.CallbackTool != "" {
		return "callback-app:" + m.SourceApp + ":" + m.CallbackTool
	}
	if m.AgentID <= 0 {
		return ""
	}
	target := "agent:" + strconv.FormatInt(m.AgentID, 10)
	if m.ThreadID != "" {
		target += ":" + base64.RawURLEncoding.EncodeToString([]byte(m.ThreadID))
	}
	return target
}

// ─── delivery fan-out ────────────────────────────────────────────────

// deliver writes ledger rows for every target a conversation is bound
// to, then attempts each one. Called after every append; also the
// replay path on mount (redeliverPending) for crash recovery.
func (a *App) deliver(app *sdk.AppCtx, conv *Conversation, msg *Message) {
	targets, err := a.deliveryTargets(conv, msg)
	if err != nil {
		if app != nil {
			app.Logger().Warn("delivery target lookup failed", "message", msg.ID, "err", err)
		}
	}
	for _, target := range targets {
		if err := a.store.EnsureDelivery(msg.ID, target); err != nil {
			if app != nil {
				app.Logger().Warn("delivery enqueue failed", "message", msg.ID, "target", target, "err", err)
			}
			continue
		}
		a.dispatchOrQueue(app, target, conv, msg)
	}
}

// appendAndDeliver is the only production append path. Message and initial
// outbox rows commit atomically; immediate dispatch happens after commit.
func (a *App) appendAndDeliver(app *sdk.AppCtx, conv *Conversation, msg *Message) (*Message, bool, error) {
	if msg.Role == "agent" && msg.generatedBy == nil {
		msg.generatedBy = a.streamer.modelFor(msg.AgentID, msg.ThreadID)
	}
	targets, err := a.deliveryTargets(conv, msg)
	if err != nil {
		return nil, false, err
	}
	stored, inserted, err := a.store.AppendMessageWithDeliveries(msg, targets)
	if err != nil {
		return stored, inserted, err
	}
	if inserted && stored.Role == "agent" && stored.AgentID > 0 && a.streamer != nil {
		// The agent answering in this conversation has read what it answers.
		if after, ok := a.streamer.repliedTo(conv.ID, stored.AgentID); ok {
			a.markRead(conv.ID, stored.AgentID, after, time.Now(), true)
		}
	}
	if inserted {
		for _, target := range targets {
			if strings.HasPrefix(target, "agent-inbound:") && stored.QueueBehavior == "queue" && stored.QueueState == "queued" {
				raw := strings.TrimPrefix(target, "agent-inbound:")
				agentID, _ := strconv.ParseInt(raw, 10, 64)
				if a.streamer != nil && a.streamer.responseActive(conv.ID, agentID) {
					continue
				}
			}
			a.dispatchOrQueue(app, target, conv, stored)
		}
	}
	// The confirmed web:conv delivery owns the single created event for
	// visible replies, including retry and recovery. All other notifications
	// retain their original publication path and stable IDs.
	if !outboundActivity(conv, stored) {
		a.publishConversationEvent(app, conv, stored)
	}
	return stored, inserted, nil
}

// releaseQueuedMessages is called after a response settles. One message per
// agent is released at a time; the next response settlement releases the next
// FIFO row. This keeps queued turns from racing the active Core iteration.
// Decisions are serialized, and a released row keeps its agent busy until it
// is delivered (see agentTurnBusy): delivery workers and activity changes
// release concurrently, and one of them used to release the next row too.
func (a *App) releaseQueuedMessages(chat string) {
	if a.store == nil {
		return
	}
	conv, err := a.store.GetConversation(chat)
	if err != nil {
		return
	}
	type release struct {
		agentID int64
		msg     *Message
	}
	var releases []release
	a.queueReleaseMu.Lock()
	agents, err := a.store.AgentParticipants(chat)
	if err != nil {
		agents = []int64{conv.LeadAgentID}
	}
	for _, agentID := range agents {
		if a.agentTurnBusy(chat, agentID) {
			continue
		}
		rows, err := a.store.queuedMessages(chat, agentID)
		if err != nil || len(rows) == 0 {
			continue
		}
		for _, msg := range rows {
			ids := messageTargetAgentIDs(msg)
			matched := false
			for _, id := range ids {
				if id == agentID {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			stillActive := false
			for _, id := range ids {
				if id != agentID && a.agentTurnBusy(chat, id) {
					stillActive = true
					break
				}
			}
			if !stillActive {
				msg, err = a.store.markQueueState(msg.ID, "released")
				if err != nil {
					continue
				}
			}
			releases = append(releases, release{agentID, msg})
			break
		}
	}
	a.queueReleaseMu.Unlock()
	// Synchronous delivery re-enters this function, so dispatch after unlocking.
	for _, r := range releases {
		// Open chats move the row out of the queue tray and into its place.
		if r.msg.QueueState != "queued" && a.hub != nil {
			a.hub.publish(conv.ID, *r.msg)
		}
		a.dispatchOrQueue(mountedCtx, "agent-inbound:"+strconv.FormatInt(r.agentID, 10), conv, r.msg)
	}
}

// agentTurnBusy reports whether agent is in a turn in chat or about to start
// one. The response only becomes active once delivery begins, so a message
// already sent to the agent but not yet delivered counts as well.
func (a *App) agentTurnBusy(chat string, agentID int64) bool {
	if a.streamer != nil && a.streamer.responseActive(chat, agentID) {
		return true
	}
	pending, err := a.store.undeliveredTurn(chat, agentID)
	// An unreadable ledger holds the queue; the delivery-retry worker tries again.
	return err != nil || pending
}

func conversationEventTopic(msg *Message) string {
	if msg == nil {
		return ""
	}
	switch msg.ComponentKind {
	case kindApproval:
		return "conversation.approval.created"
	case kindAlert:
		return "conversation.alert.created"
	case kindReport:
		return "conversation.report.created"
	default:
		return "conversation.message.created"
	}
}

func conversationPreview(content string) string {
	content = strings.Join(strings.Fields(strings.TrimSpace(content)), " ")
	const maxPreviewRunes = 240
	runes := []rune(content)
	if len(runes) <= maxPreviewRunes {
		return content
	}
	return string(runes[:maxPreviewRunes-1]) + "…"
}

type recipientQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func notificationRecipients(db recipientQuerier, conv *Conversation) ([]int64, error) {
	if conv == nil {
		return nil, errors.New("conversation required")
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, 2)
	appendUser := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	appendUser(conv.OwnerUserID)
	rows, err := db.Query(`SELECT DISTINCT user_id FROM participants WHERE conversation_id=? AND user_id>0 ORDER BY user_id`, conv.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		appendUser(id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func conversationAlertLabel(severity string) string {
	switch severity {
	case "info":
		return "Info"
	case "warn":
		return "Warning"
	case "error":
		return "Error"
	default:
		return "Alert"
	}
}

func (a *App) publishConversationEvent(app *sdk.AppCtx, conv *Conversation, msg *Message) {
	if app == nil || conv == nil || msg == nil {
		return
	}
	topic := conversationEventTopic(msg)
	if topic == "" {
		return
	}
	bus := app.EventBusAPI()
	if bus == nil {
		return
	}
	recipients, err := notificationRecipients(a.store.db, conv)
	if err != nil {
		app.Logger().Warn("conversation notification recipients unavailable", "message", msg.ID, "err", err)
		return
	}
	eventID, data := conversationNotification(conv, msg, topic, recipients)
	if err := bus.PublishAppEvent(conv.ProjectID, eventID, topic, data); err != nil {
		// The transcript remains authoritative. A later retry with the same
		// durable message ID is safe because the server deduplicates eventID.
		app.Logger().Warn("conversation notification publication failed", "message", msg.ID, "topic", topic, "err", err)
	}
}

func conversationNotification(conv *Conversation, msg *Message, topic string, recipients []int64) (string, map[string]any) {
	data := map[string]any{
		"alert_label":        conversationAlertLabel(msg.Severity),
		"conversation_id":    conv.ID,
		"conversation_title": conv.Title,
		"message_id":         msg.ID,
		"project_id":         conv.ProjectID,
		"role":               msg.Role,
		"preview":            conversationPreview(messagePreview(msg)),
		"recipient_user_ids": recipients,
		"agent_id":           msg.AgentID,
		"component_kind":     msg.ComponentKind,
		"severity":           msg.Severity,
	}
	eventID := fmt.Sprintf("conversation:%s:message:%d:%s", conv.ID, msg.ID, topic)
	return eventID, data
}

// deliveryTargets uses resource scopes: private rows go only to their owner
// and explicit participants; ownerless cards also reach the project inbox.
func (a *App) deliveryTargets(conv *Conversation, msg *Message) ([]string, error) {
	targets := []string{"web:conv"}
	if conv.OwnerUserID != 0 {
		targets = append(targets, "web:user:"+fmt.Sprint(conv.OwnerUserID))
	}
	users, err := a.store.db.Query(`SELECT DISTINCT user_id FROM participants WHERE conversation_id=? AND user_id>0 AND user_id!=?`, conv.ID, conv.OwnerUserID)
	if err != nil {
		return nil, err
	}
	for users.Next() {
		var user int64
		if err := users.Scan(&user); err != nil {
			users.Close()
			return nil, err
		}
		targets = append(targets, "web:user:"+fmt.Sprint(user))
	}
	err = users.Err()
	users.Close()
	if err != nil {
		return nil, err
	}
	if msg.ComponentKind != "" && conv.OwnerUserID == 0 {
		targets = append(targets, "web:project")
	}
	if msg.Role == "user" {
		agentIDs := messageTargetAgentIDs(msg)
		if len(agentIDs) == 0 && conv.LeadAgentID > 0 {
			agentIDs = []int64{conv.LeadAgentID}
		}
		for _, agentID := range agentIDs {
			targets = append(targets, "agent-inbound:"+strconv.FormatInt(agentID, 10))
		}
	} else if msg.Role == "agent" && agentHop(msg) > 0 {
		// A note or room mention: the addressed agents receive it like a
		// person's message (cross_chat.go caps the chain).
		for _, agentID := range messageTargetAgentIDs(msg) {
			targets = append(targets, "agent-inbound:"+strconv.FormatInt(agentID, 10))
		}
	}
	// Do not echo a Telegram user's inbound update back into Telegram. Every
	// other durable message fans out to each chat explicitly bound to this
	// conversation.
	if messageIntent(msg) != messageIntentSoftBreak && !strings.HasPrefix(msg.ExternalSender, "telegram:") {
		bindings, err := a.store.TelegramBindingsForConversation(conv.ID)
		if err != nil {
			return targets, err
		}
		for _, binding := range bindings {
			targets = append(targets, "telegram:"+binding.ID)
		}
	}
	return targets, nil
}

func messageTargetAgentIDs(msg *Message) []int64 {
	if msg == nil || msg.Metadata == nil {
		return nil
	}
	raw, exists := msg.Metadata["target_agent_ids"]
	if !exists {
		return nil
	}
	seen := map[int64]bool{}
	var out []int64
	appendID := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	switch values := raw.(type) {
	case []int64:
		for _, id := range values {
			appendID(id)
		}
	case []any:
		for _, value := range values {
			switch id := value.(type) {
			case float64:
				appendID(int64(id))
			case int64:
				appendID(id)
			case int:
				appendID(int64(id))
			}
		}
	}
	return out
}

func messageIntent(msg *Message) string {
	if msg == nil || msg.Metadata == nil {
		return ""
	}
	intent, _ := msg.Metadata["intent"].(string)
	return strings.TrimSpace(intent)
}

func (a *App) attemptDelivery(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) {
	claim, err := a.store.ClaimDelivery(msg.ID, target)
	if err != nil {
		if app != nil {
			app.Logger().Warn("delivery claim failed", "err", err)
		}
		return
	}
	if claim == nil {
		return
	}
	stopLease := a.maintainLease(msg.ID, target, claim.Token)
	// Read the payload after claiming its generation. A mutation between the
	// recovery scan and claim must not confirm delivery of stale card content.
	current, readErr := a.store.GetMessage(msg.ID)
	if readErr != nil {
		err = readErr
	} else {
		err = a.adapters.dispatch(app, target, conv, current)
	}
	stopLease()
	onDelivery := func(tx *sql.Tx) error {
		return a.store.recordMessageActivity(tx, conv, current, target)
	}
	if finishErr := a.store.FinishDelivery(msg.ID, target, claim, err, onDelivery); finishErr != nil && app != nil {
		app.Logger().Warn("delivery completion persistence failed", "message", msg.ID, "target", target, "err", finishErr)
	} else if finishErr == nil {
		a.publishReceiptFor(conv.ID, msg.ID, target)
	}
	a.deliveryFinished(conv.ID, target)
}

// deliveryFinished retries the queue once an agent delivery settles. A fast
// turn can finish while its delivery is still in flight; the release attempted
// then waited on this delivery and nothing else would trigger it again.
func (a *App) deliveryFinished(chat, target string) {
	if strings.HasPrefix(target, "agent-inbound:") {
		a.releaseQueuedMessages(chat)
	}
}

// redeliverPending is the crash-recovery half of the ledger: rows the
// previous process recorded but never confirmed go out again.
func (a *App) redeliverPending(app *sdk.AppCtx) (int, error) {
	redelivered := 0
	if err := a.store.RecoverExpiredDeliveries(); err != nil {
		return 0, err
	}
	for batch := 0; batch < 4; batch++ {
		if a.deliveryWorker != nil {
			select {
			case <-a.deliveryWorker.stop:
				return redelivered, nil
			default:
			}
		}
		pending, err := a.store.PendingDeliveries(500)
		if err != nil {
			return redelivered, err
		}
		if len(pending) == 0 {
			return redelivered, nil
		}
		for _, d := range pending {
			msg, err := a.store.GetMessage(d.MessageID)
			if err != nil {
				continue
			}
			conv, err := a.store.GetConversation(msg.ConversationID)
			if err != nil {
				_, cancelErr := a.store.db.Exec(`UPDATE deliveries SET status='cancelled',last_error='Conversation unavailable' WHERE id=? AND status='pending'`, d.ID)
				if cancelErr != nil {
					return redelivered, cancelErr
				}
				continue
			}
			if strings.HasPrefix(d.Target, "agent-inbound:") && msg.QueueBehavior == "queue" && msg.QueueState == "queued" {
				// The active-response check and FIFO release happen through the
				// same durable queue path; never let generic outbox recovery
				// bypass it while a response is still running.
				a.releaseQueuedMessages(conv.ID)
				continue
			}
			a.attemptDelivery(app, d.Target, conv, msg)
			redelivered++
		}
		if len(pending) < 500 {
			return redelivered, nil
		}
	}
	return redelivered, nil
}
