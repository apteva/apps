// CRM ↔ messaging coupling.
//
// CRM is the agent's single interface for talking to people. This
// file wires it to the optional messaging app: outbound via
// contacts_send_message / contacts_reply, inbound via
// messaging_inbound_receive (plus legacy POST /inbound), and
// conversation threading on top.
//
// The messaging dependency is soft: every entry point gates on
// ctx.IntegrationFor("messaging") and returns a clear error when it
// isn't bound. Without messaging installed CRM remains a perfectly
// usable contact store.
package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	channelEmail    = "email"
	channelSMS      = "sms"
	channelWhatsApp = "whatsapp"

	outboundIdempotencyWindow = 5 * time.Minute
)

var outboundSendLocks [64]sync.Mutex

type actionableToolError struct {
	Code             string `json:"error_code"`
	Message          string `json:"message"`
	RequiredField    string `json:"required_field,omitempty"`
	Channel          string `json:"channel,omitempty"`
	DefaultConfigKey string `json:"default_config_key,omitempty"`
	ListID           int64  `json:"list_id,omitempty"`
	Recovery         string `json:"recovery,omitempty"`
}

func (e actionableToolError) Error() string {
	b, err := json.Marshal(e)
	if err != nil {
		return e.Message
	}
	return string(b)
}

func missingSenderError(channel string, listID int64) error {
	hint := map[string]string{channelEmail: "email", channelSMS: "phone", channelWhatsApp: "phone"}[channel]
	if hint == "" {
		hint = "sender"
	}
	configKey := "default_sender_" + hint
	message := fmt.Sprintf("from required (no %s configured)", configKey)
	recovery := fmt.Sprintf("Pass from explicitly, or configure CRM install %s.", configKey)
	if listID != 0 {
		message = fmt.Sprintf("from required (list_id %d has no %s, and no install default configured)", listID, configKey)
		recovery = fmt.Sprintf("Pass from explicitly, configure %s on list_id %d, or configure CRM install %s.", configKey, listID, configKey)
	}
	return actionableToolError{
		Code:             "missing_sender",
		Message:          message,
		RequiredField:    "from",
		Channel:          channel,
		DefaultConfigKey: configKey,
		ListID:           listID,
		Recovery:         recovery,
	}
}

// ─── Conversation type + DB helpers ────────────────────────────────

type Conversation struct {
	ID              int64  `json:"id"`
	ContactID       int64  `json:"contact_id"`
	Channel         string `json:"channel"`
	Subject         string `json:"subject,omitempty"`
	RootMessageID   string `json:"root_message_id,omitempty"`
	Status          string `json:"status"`   // open | pending | closed | spam
	Priority        string `json:"priority"` // low | normal | high | urgent
	StatusChangedAt string `json:"status_changed_at,omitempty"`
	StartedAt       string `json:"started_at"`
	LastActivityAt  string `json:"last_activity_at"`
}

// Conversation status + priority vocabularies. Kept small and explicit —
// see migrations/005 for why we don't carry snooze / on-hold / solved.
var convoStatuses = map[string]bool{"open": true, "pending": true, "closed": true, "spam": true}
var convoPriorities = map[string]bool{"low": true, "normal": true, "high": true, "urgent": true}

// convoColumns is the canonical SELECT list for a Conversation row.
// Every reader scans in this exact order via scanConversation.
const convoColumns = `id, contact_id, channel,
	COALESCE(subject,''), COALESCE(root_message_id,''),
	COALESCE(status,'open'), COALESCE(priority,'normal'),
	COALESCE(status_changed_at,''),
	started_at, last_activity_at`

func scanConversation(row interface{ Scan(...any) error }) (*Conversation, error) {
	c := &Conversation{}
	err := row.Scan(&c.ID, &c.ContactID, &c.Channel, &c.Subject, &c.RootMessageID,
		&c.Status, &c.Priority, &c.StatusChangedAt, &c.StartedAt, &c.LastActivityAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func dbConversationCreate(tx *sql.Tx, pid string, contactID int64, channel, subject, rootMsgID, when string) (int64, error) {
	res, err := tx.Exec(
		`INSERT INTO contact_conversations
			(project_id, contact_id, channel, subject, root_message_id,
			 started_at, last_activity_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		pid, contactID, channel, nullStr(subject), nullStr(rootMsgID), when, when,
	)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// dbConversationForChannel returns the persistent (contact, channel)
// conversation for sms/whatsapp. Email always creates a new thread.
func dbConversationForChannel(db *sql.DB, pid string, contactID int64, channel string) (*Conversation, error) {
	if channel == channelEmail {
		return nil, nil
	}
	row := db.QueryRow(
		`SELECT `+convoColumns+`
		 FROM contact_conversations
		 WHERE project_id = ? AND contact_id = ? AND channel = ?
		 ORDER BY id ASC LIMIT 1`,
		pid, contactID, channel,
	)
	c, err := scanConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

func dbConversationByRootMsgID(db *sql.DB, pid, rootMsgID string) (*Conversation, error) {
	if rootMsgID == "" {
		return nil, nil
	}
	row := db.QueryRow(
		`SELECT `+convoColumns+`
		 FROM contact_conversations
		 WHERE project_id = ? AND root_message_id = ? LIMIT 1`,
		pid, rootMsgID,
	)
	c, err := scanConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// dbConversationByActivityMsgID resolves a conversation by finding an
// activity with the given Message-Id header. Used when an inbound's
// In-Reply-To points at a specific outbound rather than the chain root.
func dbConversationByActivityMsgID(db *sql.DB, pid string, contactID int64, msgIDHeader string) (int64, error) {
	if msgIDHeader == "" {
		return 0, nil
	}
	row := db.QueryRow(
		`SELECT conversation_id FROM contact_activities
		 WHERE project_id = ? AND contact_id = ?
		   AND message_id_header = ? AND conversation_id IS NOT NULL
		 ORDER BY id DESC LIMIT 1`,
		pid, contactID, msgIDHeader,
	)
	var id int64
	if err := row.Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return id, nil
}

func dbConversationsList(db *sql.DB, pid string, contactID int64, channel, status string, limit int) ([]*Conversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := "project_id = ? AND contact_id = ?"
	args := []any{pid, contactID}
	if channel != "" {
		where += " AND channel = ?"
		args = append(args, channel)
	}
	if status != "" {
		where += " AND COALESCE(status,'open') = ?"
		args = append(args, status)
	}
	args = append(args, limit)
	rows, err := db.Query(
		`SELECT `+convoColumns+`
		 FROM contact_conversations
		 WHERE `+where+`
		 ORDER BY last_activity_at DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConversation(rows)
		if err == nil {
			out = append(out, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func dbConversationGet(db *sql.DB, pid string, id int64) (*Conversation, error) {
	row := db.QueryRow(
		`SELECT `+convoColumns+`
		 FROM contact_conversations
		 WHERE project_id = ? AND id = ?`,
		pid, id,
	)
	c, err := scanConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// dbConversationSetStatus patches status and/or priority on a
// conversation. Empty string for either means "leave unchanged".
// status_changed_at is stamped only when status actually moves.
// Returns rows affected (0 = conversation not in this project).
func dbConversationSetStatus(db *sql.DB, pid string, id int64, status, priority string) (int64, error) {
	sets := []string{}
	args := []any{}
	if status != "" {
		sets = append(sets, "status = ?", "status_changed_at = ?")
		args = append(args, status, time.Now().UTC().Format(time.RFC3339))
	}
	if priority != "" {
		sets = append(sets, "priority = ?")
		args = append(args, priority)
	}
	if len(sets) == 0 {
		return 0, errors.New("nothing to update")
	}
	args = append(args, pid, id)
	res, err := db.Exec(
		`UPDATE contact_conversations SET `+strings.Join(sets, ", ")+
			` WHERE project_id = ? AND id = ?`,
		args...,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// dbConversationReopenIfClosed flips a non-open conversation back to
// 'open' — called when a new inbound arrives on an existing thread. The
// contact replied, so the ball is back in our court. Spam conversations
// stay spam: inbound spam should not make the thread actionable again.
// No-op (0 rows) on a conversation that's already open, so it's always
// safe to call. Returns true when it actually reopened something.
func dbConversationReopenIfClosed(db *sql.DB, pid string, id int64) (bool, error) {
	res, err := db.Exec(
		`UPDATE contact_conversations
		 SET status = 'open', status_changed_at = ?
		 WHERE project_id = ? AND id = ?
		   AND COALESCE(status,'open') NOT IN ('open', 'spam')`,
		time.Now().UTC().Format(time.RFC3339), pid, id,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// dbConversationMarkPendingAfterOutbound moves an actionable thread to
// pending after we send a reply/message. That keeps the Inbox queue
// focused on conversations that need us. Spam threads stay spam, and
// already-pending threads do not emit a redundant status change.
func dbConversationMarkPendingAfterOutbound(db *sql.DB, pid string, id int64) (*Conversation, bool, error) {
	res, err := db.Exec(
		`UPDATE contact_conversations
		 SET status = 'pending', status_changed_at = ?
		 WHERE project_id = ? AND id = ?
		   AND COALESCE(status,'open') NOT IN ('pending', 'spam')`,
		time.Now().UTC().Format(time.RFC3339), pid, id,
	)
	if err != nil {
		return nil, false, err
	}
	n, _ := res.RowsAffected()
	c, err := dbConversationGet(db, pid, id)
	if err != nil {
		return nil, n > 0, err
	}
	return c, n > 0, nil
}

func dbContactMarkSpam(db *sql.DB, pid string, contactID int64) error {
	if _, err := db.Exec(
		`UPDATE contacts
		 SET status = 'spam', updated_at = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND id = ?`,
		pid, contactID,
	); err != nil {
		return err
	}
	return dbAddTag(db, pid, contactID, "spam")
}

func dbContactIsSpam(db *sql.DB, pid string, contactID int64) (bool, error) {
	var status string
	if err := db.QueryRow(
		`SELECT COALESCE(status,'active')
		 FROM contacts
		 WHERE project_id = ? AND id = ? AND deleted_at IS NULL`,
		pid, contactID,
	).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if strings.EqualFold(status, "spam") {
		return true, nil
	}
	var n int
	if err := db.QueryRow(
		`SELECT COUNT(1) FROM contact_tags
		 WHERE project_id = ? AND contact_id = ? AND LOWER(tag_name) = 'spam'`,
		pid, contactID,
	).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// dbConversationActivities returns activities for a conversation in
// chronological order. ID is the tiebreaker so two messages timestamped
// identically render in insertion order — fixes the audit's stability
// concern for the conversation view.
func dbConversationActivities(db *sql.DB, pid string, conversationID int64, limit, offset int) ([]*Activity, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := db.Query(
		`SELECT id, contact_id, kind, body, occurred_at, source,
				source_detail, conversation_id, message_id_header, messaging_id
		 FROM (
			SELECT id, contact_id, kind, body, occurred_at, COALESCE(source,'') AS source,
				COALESCE(source_detail, '') AS source_detail,
				COALESCE(conversation_id, 0) AS conversation_id,
				COALESCE(message_id_header, '') AS message_id_header,
				COALESCE(messaging_id, 0) AS messaging_id
		 FROM contact_activities
		 WHERE project_id = ? AND conversation_id = ?
		 ORDER BY julianday(occurred_at) DESC, id DESC
		 LIMIT ? OFFSET ?
		 ) recent
		 ORDER BY julianday(occurred_at) ASC, id ASC`,
		pid, conversationID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Activity{}
	for rows.Next() {
		a := &Activity{}
		if err := rows.Scan(&a.ID, &a.ContactID, &a.Kind, &a.Body, &a.OccurredAt, &a.Source,
			&a.SourceDetail, &a.ConversationID, &a.MessageIDHeader, &a.MessagingID); err != nil {
			return nil, err
		} else {
			if a.MessagingID == 0 {
				a.MessagingID = messagingIDFromSourceDetail(a.SourceDetail)
			}
			out = append(out, a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadActivityAttachments(db, pid, out); err != nil {
		return nil, err
	}
	return out, nil
}

func messagingIDFromSourceDetail(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return 0
	}
	return int64FromAny(m["messaging_id"])
}

type messagingMessageGetResponse struct {
	Found   bool                    `json:"found"`
	Message *messagingMessageForCRM `json:"message"`
	Events  []*messagingEventForCRM `json:"events"`
}

type messagingMessageForCRM struct {
	ID                int64                 `json:"id"`
	Direction         string                `json:"direction"`
	Status            string                `json:"status"`
	StatusReason      string                `json:"status_reason"`
	ProviderMessageID string                `json:"provider_message_id"`
	SentAt            string                `json:"sent_at"`
	ReceivedAt        string                `json:"received_at"`
	LastEventAt       string                `json:"last_event_at"`
	EventCounts       map[string]int        `json:"event_counts"`
	Attachments       []messagingAttachment `json:"attachments"`
	TemplateSnapshot  *TemplateSnapshot     `json:"template_snapshot"`
}

type messagingEventForCRM struct {
	Kind       string `json:"kind"`
	Recipient  string `json:"recipient"`
	Reason     string `json:"reason"`
	OccurredAt string `json:"occurred_at"`
}

func enrichActivitiesWithMessagingStatus(ctx *sdk.AppCtx, pid string, activities []*Activity) {
	for _, a := range activities {
		if a != nil {
			a.TemplateSnapshot = recordedTemplateSnapshot(a)
		}
	}
	if ctx == nil || messagingBound(ctx) == nil || len(activities) == 0 {
		return
	}
	boundID := messagingInstallID(ctx)
	eligible := func(a *Activity) bool {
		if a == nil || a.MessagingID == 0 {
			return false
		}
		var detail map[string]any
		if json.Unmarshal([]byte(a.SourceDetail), &detail) != nil {
			return false
		}
		// Unknown legacy provenance cannot safely be assigned to a newly bound install.
		source := int64FromAny(detail["source_install_id"])
		return source > 0 && source == boundID
	}
	ids := []int64{}
	seen := map[int64]bool{}
	for _, a := range activities {
		if !eligible(a) || seen[a.MessagingID] {
			continue
		}
		seen[a.MessagingID] = true
		ids = append(ids, a.MessagingID)
	}
	if len(ids) == 0 {
		return
	}
	statuses := map[int64]*MessageStatus{}
	attachments := map[int64][]messagingAttachment{}
	snapshots := map[int64]*TemplateSnapshot{}
	var statusesMu sync.Mutex
	jobs := make(chan int64)
	var workers sync.WaitGroup
	workerCount := 8
	if len(ids) < workerCount {
		workerCount = len(ids)
	}
	workers.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func() {
			defer workers.Done()
			for id := range jobs {
				out, err := cachedMessagingMessage(ctx, pid, id)
				if err != nil || !out.Found || out.Message == nil {
					continue
				}
				ms := &MessageStatus{
					ID:                out.Message.ID,
					Direction:         out.Message.Direction,
					Status:            out.Message.Status,
					StatusReason:      out.Message.StatusReason,
					ProviderMessageID: out.Message.ProviderMessageID,
					SentAt:            out.Message.SentAt,
					ReceivedAt:        out.Message.ReceivedAt,
					LastEventAt:       out.Message.LastEventAt,
					EventCounts:       out.Message.EventCounts,
				}
				for _, ev := range out.Events {
					if ev == nil {
						continue
					}
					ms.Events = append(ms.Events, &MessageStatusEvent{
						Kind:       ev.Kind,
						Recipient:  ev.Recipient,
						Reason:     ev.Reason,
						OccurredAt: ev.OccurredAt,
					})
				}
				statusesMu.Lock()
				statuses[id] = ms
				attachments[id] = out.Message.Attachments
				if out.Message.ID == id && out.Message.Direction == "out" {
					snapshots[id] = out.Message.TemplateSnapshot
				}
				statusesMu.Unlock()
			}
		}()
	}
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	workers.Wait()
	for _, a := range activities {
		if eligible(a) {
			a.MessageStatus = statuses[a.MessagingID]
			if a.TemplateSnapshot == nil {
				a.TemplateSnapshot = snapshots[a.MessagingID]
			}
			if len(a.Attachments) == 0 && len(attachments[a.MessagingID]) > 0 {
				if err := upsertActivityAttachments(ctx.AppDB(), pid, a.ID, attachments[a.MessagingID]); err != nil {
					ctx.Logger().Warn("crm attachment metadata backfill failed", "activity_id", a.ID, "err", err)
				}
			}
		}
	}
	_ = loadActivityAttachments(ctx.AppDB(), pid, activities)
}

// ─── Atomic activity insert with conversation linkage ──────────────

type logMessageActivityInput struct {
	ProjectID          string
	ContactID          int64
	Kind               string
	Body               string
	OccurredAt         string
	Source             string
	SourceDetail       map[string]any
	ConversationID     int64
	MessageIDHeader    string // outbound: Message-Id we sent; inbound: Message-Id we received
	MessagingInstallID int64
	MessagingID        int64  // messaging-app row id; used for inbound dedup
	IdempotencyKey     string // outbound caller key or CRM-generated short-window key
	Attachments        []messagingAttachment
}

func logMessageActivity(db *sql.DB, in logMessageActivityInput) (*Activity, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	activity, err := logMessageActivityTx(tx, in)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if err = loadActivityAttachments(db, in.ProjectID, []*Activity{activity}); err != nil {
		return nil, err
	}
	return activity, nil
}
func logMessageActivityTx(tx *sql.Tx, in logMessageActivityInput) (*Activity, error) {
	if in.OccurredAt == "" {
		in.OccurredAt = time.Now().UTC().Format(time.RFC3339)
	}

	if in.MessagingInstallID > 0 {
		detail := map[string]any{}
		for k, v := range in.SourceDetail {
			detail[k] = v
		}
		detail["source_install_id"] = in.MessagingInstallID
		in.SourceDetail = detail
	}
	var sdJSON []byte
	if len(in.SourceDetail) > 0 {
		sdJSON, _ = json.Marshal(in.SourceDetail)
	}

	var convoArg, sdArg, msgIDArg, messagingIDArg, idempotencyKeyArg any
	if in.ConversationID > 0 {
		convoArg = in.ConversationID
	}
	if len(sdJSON) > 0 {
		sdArg = string(sdJSON)
	}
	if in.MessageIDHeader != "" {
		msgIDArg = in.MessageIDHeader
	}
	if in.MessagingID > 0 {
		messagingIDArg = in.MessagingID
	}
	if strings.TrimSpace(in.IdempotencyKey) != "" {
		idempotencyKeyArg = strings.TrimSpace(in.IdempotencyKey)
	}

	res, err := tx.Exec(
		`INSERT INTO contact_activities
			(project_id, contact_id, kind, body, occurred_at, source,
			 source_detail, conversation_id, message_id_header, messaging_id,
			 idempotency_key, messaging_install_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.ProjectID, in.ContactID, in.Kind, in.Body, in.OccurredAt, in.Source,
		sdArg, convoArg, msgIDArg, messagingIDArg, idempotencyKeyArg, in.MessagingInstallID,
	)
	if err != nil {
		// Inbound dedup: messaging may retry the same delivery. The
		// UNIQUE index on (project_id, messaging_id) bounces the second
		// insert; surface it as a typed sentinel so the caller can
		// short-circuit cleanly.
		if in.MessagingID > 0 && isUniqueViolation(err) {
			return nil, errDuplicateMessagingID
		}
		return nil, err
	}
	aid, _ := res.LastInsertId()
	if err := insertActivityAttachmentsTx(tx, in.ProjectID, aid, in.Attachments); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(
		`UPDATE contacts SET last_contact_at = CASE WHEN last_contact_at IS NULL OR julianday(?) > julianday(last_contact_at) THEN ? ELSE last_contact_at END, first_contact_at=CASE WHEN first_contact_at IS NULL OR julianday(?) < julianday(first_contact_at) THEN ? ELSE first_contact_at END, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		 WHERE id = ? AND project_id = ?`,
		in.OccurredAt, in.OccurredAt, in.OccurredAt, in.OccurredAt, in.ContactID, in.ProjectID,
	); err != nil {
		return nil, err
	}
	if in.ConversationID > 0 {
		if _, err := tx.Exec(
			`UPDATE contact_conversations SET last_activity_at = CASE WHEN last_activity_at IS NULL OR julianday(?) > julianday(last_activity_at) THEN ? ELSE last_activity_at END
			 WHERE id = ? AND project_id = ?`,
			in.OccurredAt, in.OccurredAt, in.ConversationID, in.ProjectID,
		); err != nil {
			return nil, err
		}
	}
	activity := &Activity{
		ID: aid, ContactID: in.ContactID, Kind: in.Kind, Body: in.Body,
		OccurredAt: in.OccurredAt, Source: in.Source,
		SourceDetail:    string(sdJSON),
		ConversationID:  in.ConversationID,
		MessageIDHeader: in.MessageIDHeader,
		MessagingID:     in.MessagingID,
		IdempotencyKey:  in.IdempotencyKey,
	}
	return activity, nil
}

var errDuplicateMessagingID = errors.New("duplicate messaging_id (inbound already logged)")

func dbActivityByMessagingID(db *sql.DB, pid string, messagingID int64, sourceIDs ...int64) (*Activity, error) {
	sourceID := int64(0)
	if len(sourceIDs) > 0 {
		sourceID = sourceIDs[0]
	}
	if messagingID <= 0 {
		return nil, nil
	}
	a, err := scanActivityRow(db.QueryRow(
		`SELECT id, contact_id, kind, body, occurred_at, COALESCE(source,''),
		        COALESCE(source_detail,''), COALESCE(conversation_id,0),
		        COALESCE(message_id_header,''), COALESCE(messaging_id,0),
		        COALESCE(idempotency_key,'')
		 FROM contact_activities
		 WHERE project_id = ? AND messaging_id = ? AND messaging_install_id=?`,
		pid, messagingID, sourceID,
	))
	if err == nil && a != nil {
		err = loadActivityAttachments(db, pid, []*Activity{a})
	}
	return a, err
}

func dbActivityByIdempotencyKey(db *sql.DB, pid, key, since string) (*Activity, error) {
	if strings.TrimSpace(key) == "" {
		return nil, nil
	}
	a, err := scanActivityRow(db.QueryRow(
		`SELECT id, contact_id, kind, body, occurred_at, COALESCE(source,''),
		        COALESCE(source_detail,''), COALESCE(conversation_id,0),
		        COALESCE(message_id_header,''), COALESCE(messaging_id,0),
		        COALESCE(idempotency_key,'')
		 FROM contact_activities
		 WHERE project_id = ?
		   AND idempotency_key = ?
		   AND (? = '' OR datetime(occurred_at) >= datetime(?))
		 ORDER BY id DESC
		 LIMIT 1`,
		pid, key, since, since,
	))
	if err == nil && a != nil {
		err = loadActivityAttachments(db, pid, []*Activity{a})
	}
	return a, err
}

func scanActivityRow(row *sql.Row) (*Activity, error) {
	a := &Activity{}
	if err := row.Scan(
		&a.ID, &a.ContactID, &a.Kind, &a.Body, &a.OccurredAt, &a.Source,
		&a.SourceDetail, &a.ConversationID, &a.MessageIDHeader, &a.MessagingID,
		&a.IdempotencyKey,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return a, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	// modernc.org/sqlite formats UNIQUE failures as
	// "constraint failed: UNIQUE constraint failed: ..."
	return strings.Contains(s, "UNIQUE constraint failed") ||
		strings.Contains(s, "constraint failed")
}

// ─── Address resolution ───────────────────────────────────────────

type resolvedAddress struct {
	Channel   string
	Address   string
	ChannelID int64
}

// resolveContactAddress picks (channel, address) for a send.
//
//   - preferChannel non-empty → primary_<channel>, fall through to
//     contact_channels of the matching kind, error if none.
//   - empty → channel of the contact's most-recent message activity;
//     final fallback is precedence email > sms > whatsapp.
//   - Ambiguous (no prior activity, multiple kinds available) →
//     "channel required" error listing the options.
func resolveContactAddress(db *sql.DB, pid string, c *Contact, preferChannel string) (*resolvedAddress, error) {
	if c == nil {
		return nil, errors.New("contact required")
	}
	pickFromChannels := func(channel string) (int64, string) {
		kind := contactChannelKindFor(channel)
		if kind == "" {
			return 0, ""
		}
		var id int64
		var v string
		row := db.QueryRow(
			`SELECT c.id, c.value FROM contact_channels c
			 WHERE c.project_id = ? AND c.contact_id = ? AND c.kind = ?
			   AND NOT EXISTS (
				 SELECT 1 FROM contact_channel_delivery_state s
				 WHERE s.project_id = c.project_id AND s.channel_id = c.id AND s.transport = ?
				   AND (s.suppressed = 1 OR s.quarantined = 1
					OR s.status IN ('hard_bounced','complained','unsubscribed'))
			   )
			 ORDER BY is_primary DESC, id ASC LIMIT 1`,
			pid, c.ID, kind, channel,
		)
		_ = row.Scan(&id, &v)
		return id, v
	}

	if preferChannel != "" {
		id, addr := pickFromChannels(preferChannel)
		if addr == "" {
			return nil, fmt.Errorf("contact has no messageable %s address", preferChannel)
		}
		return &resolvedAddress{Channel: preferChannel, Address: addr, ChannelID: id}, nil
	}

	row := db.QueryRow(
		`SELECT kind FROM contact_activities
		 WHERE project_id = ? AND contact_id = ?
		   AND kind IN ('email_sent','email_received',
						'sms_sent','sms_received',
						'whatsapp_sent','whatsapp_received')
		 ORDER BY julianday(occurred_at) DESC, id DESC LIMIT 1`,
		pid, c.ID,
	)
	var kind string
	var lastChannel string
	if err := row.Scan(&kind); err == nil {
		switch {
		case strings.HasPrefix(kind, "email_"):
			lastChannel = channelEmail
		case strings.HasPrefix(kind, "sms_"):
			lastChannel = channelSMS
		case strings.HasPrefix(kind, "whatsapp_"):
			lastChannel = channelWhatsApp
		}
	}
	if lastChannel != "" {
		if id, addr := pickFromChannels(lastChannel); addr != "" {
			return &resolvedAddress{Channel: lastChannel, Address: addr, ChannelID: id}, nil
		}
	}

	available := []string{}
	for _, ch := range []string{channelEmail, channelSMS, channelWhatsApp} {
		if _, addr := pickFromChannels(ch); addr != "" {
			available = append(available, ch)
		}
	}
	switch len(available) {
	case 0:
		return nil, errors.New("contact has no messageable email, SMS, or WhatsApp address")
	case 1:
		id, addr := pickFromChannels(available[0])
		return &resolvedAddress{Channel: available[0], Address: addr, ChannelID: id}, nil
	default:
		return nil, fmt.Errorf("channel required: contact has %s — pass channel arg", strings.Join(available, " and "))
	}
}

// ─── Messaging client wrappers ────────────────────────────────────

func messagingBound(ctx *sdk.AppCtx) *sdk.BoundIntegration {
	if ctx == nil {
		return nil
	}
	return ctx.IntegrationFor("messaging")
}

func callMessagingSend(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("messaging", "send_message", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func messagingSendResponseError(resp map[string]any) error {
	status := strings.ToLower(strings.TrimSpace(anyString(resp["status"])))
	switch status {
	case "failed", "rejected", "bounced", "complained", "suppressed", "rendering_failed":
		reason := strings.TrimSpace(anyString(resp["status_reason"]))
		if reason == "" {
			reason = "message was not accepted by the provider"
		}
		if id := int64FromAny(resp["id"]); id > 0 {
			return fmt.Errorf("message %d status %s: %s", id, status, reason)
		}
		return fmt.Errorf("message status %s: %s", status, reason)
	default:
		return nil
	}
}

func callMessagingTool(ctx *sdk.AppCtx, tool string, args map[string]any, out any) error {
	if messagingBound(ctx) == nil {
		return errors.New("messaging app not bound to CRM")
	}
	return ctx.PlatformAPI().CallAppResult("messaging", tool, args, out)
}

const crmMessagingInboundTool = "messaging_inbound_receive"

func ensureMessagingInboundRoutes(ctx *sdk.AppCtx, pid string) error {
	if messagingBound(ctx) == nil {
		return nil
	}
	for _, channel := range []string{channelEmail, channelSMS, channelWhatsApp} {
		var out map[string]any
		err := callMessagingTool(ctx, "inbound_route_set", map[string]any{
			"_project_id":  pid,
			"channel":      channel,
			"pattern":      "*",
			"target_app":   "crm",
			"target_route": crmMessagingInboundTool,
			"priority":     0,
		}, &out)
		if err != nil {
			return fmt.Errorf("%s route: %w", channel, err)
		}
	}
	return nil
}

// suppressionCheck calls messaging.suppression_check. Returns
// (suppressed, reason). Older messaging versions without this tool
// are treated as not-suppressed — messaging itself will still pre-flight
// against its own suppression list inside send_message.
func suppressionCheck(ctx *sdk.AppCtx, channel, address string) (bool, string) {
	var out struct {
		Suppressed bool   `json:"suppressed"`
		Reason     string `json:"reason"`
	}
	err := ctx.PlatformAPI().CallAppResult("messaging", "suppression_check",
		map[string]any{"channel": channel, "address": address}, &out)
	if err != nil {
		return false, ""
	}
	return out.Suppressed, out.Reason
}

type spamSuppressionResult struct {
	Attempted bool   `json:"attempted"`
	Kind      string `json:"kind,omitempty"`
	Address   string `json:"address,omitempty"`
	Error     string `json:"error,omitempty"`
}

func conversationSpamTarget(db *sql.DB, pid string, convo *Conversation, scope string) (kind, address string, err error) {
	if convo == nil {
		return "", "", errors.New("conversation not found")
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = "sender"
	}
	if scope != "sender" && scope != "domain" {
		return "", "", fmt.Errorf("invalid spam_scope %q (sender|domain)", scope)
	}
	addr := ""
	row := db.QueryRow(
		`SELECT address
		 FROM conversation_participants
		 WHERE project_id = ? AND conversation_id = ? AND role = 'from'
		 ORDER BY CASE WHEN contact_id = ? THEN 0 ELSE 1 END, id DESC
		 LIMIT 1`,
		pid, convo.ID, convo.ContactID,
	)
	if err := row.Scan(&addr); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if strings.TrimSpace(addr) == "" {
		contact, err := dbGetByID(db, pid, convo.ContactID)
		if err != nil {
			return "", "", err
		}
		if contact != nil {
			switch convo.Channel {
			case channelEmail:
				addr = contact.PrimaryEmail
			case channelSMS, channelWhatsApp:
				addr = contact.PrimaryPhone
			}
		}
	}
	addr = canonicalParticipantAddress(convo.Channel, addr)
	if scope == "domain" {
		if convo.Channel != channelEmail {
			return "", "", errors.New("spam_scope=domain is only supported for email conversations")
		}
		domain := domainOf(addr)
		if domain == "" {
			return "", "", errors.New("email sender domain not found")
		}
		return "domain", domain, nil
	}
	if addr == "" {
		return "", "", nil
	}
	return "address", addr, nil
}

func applyConversationSpam(ctx *sdk.AppCtx, pid string, convo *Conversation, scope string, force bool) spamSuppressionResult {
	res := spamSuppressionResult{}
	if ctx == nil || convo == nil {
		return res
	}
	db := ctx.AppDB()
	if err := dbContactMarkSpam(db, pid, convo.ContactID); err != nil {
		res.Error = "mark contact spam: " + err.Error()
		return res
	}
	_, _ = logMessageActivity(db, logMessageActivityInput{
		ProjectID:      pid,
		ContactID:      convo.ContactID,
		Kind:           ActivityKindSystem,
		Body:           "marked conversation as spam",
		Source:         "crm",
		ConversationID: convo.ID,
	})
	kind, address, err := conversationSpamTarget(db, pid, convo, scope)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if address == "" || messagingBound(ctx) == nil {
		return res
	}
	res.Attempted = true
	res.Kind = kind
	res.Address = address
	var out map[string]any
	err = callMessagingTool(ctx, "suppression_add", map[string]any{
		"_project_id": pid,
		"channel":     convo.Channel,
		"address":     address,
		"kind":        kind,
		"reason":      "crm-spam",
		"source":      "crm",
		"force":       force,
	}, &out)
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

func (a *App) toolMessagingSendersList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	call := map[string]any{
		"_project_id":   pid,
		"verified_only": boolArg(args, "verified_only", true),
	}
	if channel := strings.TrimSpace(strArg(args, "channel")); channel != "" {
		call["channel"] = channel
	}
	var out map[string]any
	if err := callMessagingTool(ctx, "senders_list", call, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) toolMessagingTemplatesList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	channel := strings.TrimSpace(strArg(args, "channel"))
	if channel == "" {
		channel = channelWhatsApp
	}
	approvedOnly := boolArg(args, "approved_only", channel == channelWhatsApp)
	call := map[string]any{
		"_project_id": pid,
		"channel":     channel,
		"limit":       intArg(args, "limit", 200),
	}
	var out map[string]any
	if err := callMessagingTool(ctx, "template_list", call, &out); err != nil {
		return nil, err
	}
	if approvedOnly {
		if rows, ok := out["templates"].([]any); ok {
			filtered := make([]any, 0, len(rows))
			for _, row := range rows {
				m, _ := row.(map[string]any)
				if m == nil {
					continue
				}
				if !strings.EqualFold(anyString(m["channel"]), channel) {
					continue
				}
				status := strings.ToLower(strings.TrimSpace(anyString(m["provider_status"])))
				providerID := strings.TrimSpace(anyString(m["provider_template_id"]))
				if channel == channelWhatsApp && (providerID == "" || status != "approved") {
					continue
				}
				filtered = append(filtered, row)
			}
			out["templates"] = filtered
			out["count"] = len(filtered)
		}
	}
	return out, nil
}

func (a *App) toolMessagingWhatsAppSessionCheck(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	to, err := a.resolveWhatsAppSessionRecipient(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	from, err := a.resolveWhatsAppSessionSender(ctx, pid, strArg(args, "from"))
	if err != nil {
		return nil, err
	}
	return a.checkWhatsAppSession(ctx, pid, from, to)
}

func (a *App) resolveWhatsAppSessionRecipient(ctx *sdk.AppCtx, pid string, args map[string]any) (string, error) {
	if raw := strings.TrimSpace(strArg(args, "to")); raw != "" {
		return whatsAppAddress("to", raw)
	}
	cid := int64Arg(args, "id")
	if cid == 0 {
		cid = int64Arg(args, "contact_id")
	}
	if cid == 0 {
		return "", errors.New("to or id/contact_id required")
	}
	c, err := dbGetByID(ctx.AppDB(), pid, cid)
	if err != nil {
		return "", err
	}
	if c == nil {
		return "", errors.New("contact not found")
	}
	addr, err := resolveContactAddress(ctx.AppDB(), pid, c, channelWhatsApp)
	if err != nil {
		return "", err
	}
	return whatsAppAddress("contact WhatsApp address", addr.Address)
}

func (a *App) resolveWhatsAppSessionSender(ctx *sdk.AppCtx, pid, raw string) (string, error) {
	// An explicit from is caller input: a bad one is an error, not a
	// reason to silently fall back to some other sender.
	if strings.TrimSpace(raw) != "" {
		return whatsAppAddress("from", raw)
	}
	// Discovered senders are config, not caller input — skip any that
	// aren't usable and keep looking rather than failing the call.
	if from, err := whatsAppAddress("from", defaultSenderForChannel(ctx, channelWhatsApp)); err == nil {
		return from, nil
	}
	var out struct {
		Senders []struct {
			Channel   string `json:"channel"`
			Address   string `json:"address"`
			IsDefault bool   `json:"is_default"`
		} `json:"senders"`
	}
	err := callMessagingTool(ctx, "senders_list", map[string]any{
		"_project_id":   pid,
		"channel":       channelWhatsApp,
		"verified_only": true,
	}, &out)
	if err != nil {
		return "", err
	}
	for _, s := range out.Senders {
		if s.Channel != channelWhatsApp || !s.IsDefault {
			continue
		}
		if from, err := whatsAppAddress("from", s.Address); err == nil {
			return from, nil
		}
	}
	for _, s := range out.Senders {
		if s.Channel != channelWhatsApp {
			continue
		}
		if from, err := whatsAppAddress("from", s.Address); err == nil {
			return from, nil
		}
	}
	return "", errors.New("no verified WhatsApp sender found in bound Messaging app")
}

func (a *App) checkWhatsAppSession(ctx *sdk.AppCtx, pid, from, to string) (map[string]any, error) {
	from, err := whatsAppAddress("from", from)
	if err != nil {
		return nil, err
	}
	to, err = whatsAppAddress("to", to)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour).Format(time.RFC3339)
	var out struct {
		Messages []struct {
			From             string   `json:"from"`
			To               []string `json:"to"`
			MatchedRecipient string   `json:"matched_recipient"`
			ReceivedAt       string   `json:"received_at"`
			CreatedAt        string   `json:"created_at"`
		} `json:"messages"`
		HasMore bool `json:"has_more"`
	}
	// Messaging filters `address` by exact SQL equality, so `to` has to
	// already be in the canonical form Messaging stores (plain E.164) or
	// the query matches nothing before we ever compare below.
	var last time.Time
	for page := 0; page < 20; page++ {
		out.Messages = nil
		out.HasMore = false
		if err := callMessagingTool(ctx, "message_list", map[string]any{
			"_project_id": pid, "direction": "in", "channel": channelWhatsApp,
			"address": to, "since": since, "limit": 200, "offset": page * 200,
		}, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Messages {
			if waCompareAddress(m.From) != to {
				continue
			}
			matched := waCompareAddress(m.MatchedRecipient) == from
			for _, recipient := range m.To {
				if waCompareAddress(recipient) == from {
					matched = true
					break
				}
			}
			if matched {
				raw := m.ReceivedAt
				if raw == "" {
					raw = m.CreatedAt
				}
				at, err := time.Parse(time.RFC3339Nano, raw)
				if err == nil && !at.After(now) && at.After(last) {
					last = at
				}
			}
		}
		if !out.HasMore {
			break
		}
		if page == 19 {
			return nil, errors.New("unable to check WhatsApp window: too many recent messages; try again or use an approved template")
		}
	}
	lastInbound, expiresAt := "", ""
	active := !last.IsZero() && now.Before(last.Add(24*time.Hour))
	if !last.IsZero() {
		lastInbound = last.UTC().Format(time.RFC3339Nano)
		expiresAt = last.Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)
	}
	return map[string]any{
		"active":       active,
		"from":         from,
		"to":           to,
		"since":        since,
		"last_inbound": lastInbound,
		"expires_at":   expiresAt,
		"checked_at":   now.Format(time.RFC3339Nano),
	}, nil
}

func anyString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func emitCRMEvent(ctx *sdk.AppCtx, pid, topic string, payload map[string]any) {
	if ctx == nil {
		return
	}
	if strings.TrimSpace(pid) == "" {
		ctx.Logger().Warn("crm emit without project", "topic", topic)
		return
	}
	if err := enrichCRMEventListContext(ctx.AppDB(), pid, topic, payload); err != nil {
		ctx.Logger().Warn("crm event list context lookup failed", "topic", topic, "err", err)
		preserveCRMEventListShape(topic, payload)
	}
	if topic != "list.member.added" && topic != "list.member.removed" {
		raw, err := json.Marshal(payload)
		if err != nil {
			ctx.Logger().Warn("crm event encode failed", "err", err)
			return
		}
		if _, err = ctx.AppDB().Exec(`INSERT INTO crm_event_outbox(project_id,topic,payload) VALUES(?,?,?)`, pid, topic, string(raw)); err != nil {
			ctx.Logger().Warn("crm event enqueue failed", "err", err)
			return
		}
	}
	if err := deliverQueuedCRMEvents(ctx); err != nil {
		ctx.Logger().Warn("crm event delivery pending", "err", err)
	}
}

// ─── Tool: contacts_send_message ──────────────────────────────────

func (a *App) toolSendMessage(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.sendMessageImpl(ctx, args, false)
}

func (a *App) toolSendTest(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.sendMessageImpl(ctx, args, true)
}

func positiveMessageInteger(raw any, field string) (int64, error) {
	value, err := parseMessageInteger(raw, field)
	if err != nil {
		return 0, err
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", field)
	}
	return value, nil
}

func optionalPositiveMessageInteger(raw any, field string) (int64, error) {
	value, err := parseMessageInteger(raw, field)
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, fmt.Errorf("%s must be a positive integer or omitted", field)
	}
	return value, nil
}

func parseMessageInteger(raw any, field string) (int64, error) {
	var value int64
	switch typed := raw.(type) {
	case float64:
		value = int64(typed)
		if float64(value) != typed {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
	case int:
		value = int64(typed)
	case int64:
		value = typed
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		value = parsed
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		value = parsed
	default:
		return 0, fmt.Errorf("%s must be an integer", field)
	}
	return value, nil
}

func validateOutboundMessageArgs(args map[string]any) (int64, string, int64, string, error) {
	contactRaw, hasContactID := args["id"]
	if !hasContactID {
		contactRaw, hasContactID = args["contact_id"]
	}
	if !hasContactID {
		return 0, "", 0, "", errors.New("id (contact id) must be a positive integer")
	}
	cid, err := positiveMessageInteger(contactRaw, "id (contact id)")
	if err != nil {
		return 0, "", 0, "", err
	}

	body := ""
	if raw, exists := args["body"]; exists {
		var ok bool
		body, ok = raw.(string)
		if !ok {
			return 0, "", 0, "", errors.New("body must be a string")
		}
	}
	templateID := int64(0)
	if raw, exists := args["template_id"]; exists {
		templateID, err = optionalPositiveMessageInteger(raw, "template_id")
		if err != nil {
			return 0, "", 0, "", err
		}
	}
	contentSID := ""
	if raw, exists := args["content_sid"]; exists {
		var ok bool
		contentSID, ok = raw.(string)
		if !ok {
			return 0, "", 0, "", errors.New("content_sid must be a string")
		}
		contentSID = strings.TrimSpace(contentSID)
	}
	if err := validateOutboundAttachments(args); err != nil {
		return 0, "", 0, "", err
	}
	if strings.TrimSpace(body) == "" && strings.TrimSpace(strArg(args, "body_html")) == "" &&
		templateID == 0 && contentSID == "" && !hasOutboundAttachments(args) {
		return 0, "", 0, "", errors.New("body, body_html, template_id, content_sid, or attachments required")
	}
	return cid, body, templateID, contentSID, nil
}

func hasOutboundAttachments(args map[string]any) bool {
	for _, key := range []string{"attachments", "attachment_storage_ids"} {
		b, err := json.Marshal(args[key])
		if err != nil {
			continue
		}
		var items []any
		if json.Unmarshal(b, &items) == nil && len(items) > 0 {
			return true
		}
	}
	return false
}

// Resolve the effective subject in the shared send path, before validation,
// provider dispatch and automatic idempotency fingerprinting. Caller-supplied
// nonblank subjects stay byte-for-byte unchanged.
func inheritEmailConversationSubject(args map[string]any, channel string, convo *Conversation) {
	if channel != channelEmail || convo == nil || strings.TrimSpace(strArg(args, "subject")) != "" {
		return
	}
	subject := strings.TrimSpace(convo.Subject)
	if subject == "" {
		return
	}
	if len(subject) < 3 || !strings.EqualFold(subject[:3], "Re:") {
		subject = "Re: " + subject
	}
	args["subject"] = subject
}

func validateOutboundEmailSubject(args map[string]any, channel string, templateID int64) error {
	if channel != channelEmail || strings.TrimSpace(strArg(args, "subject")) != "" {
		return nil
	}
	if int64Arg(args, "conversation_id") > 0 {
		return errors.New("subject required for this email conversation: its original subject is blank; pass an explicit nonblank subject")
	}
	// A standalone email template still supplies its own subject in Messaging.
	if templateID > 0 {
		return nil
	}
	return errors.New("subject required for a new email conversation; use contacts_reply or pass conversation_id when replying")
}

func outboundContentFingerprint(
	pid string,
	contactID int64,
	isTest bool,
	sendArgs map[string]any,
) string {
	fingerprint := map[string]any{
		"project_id":             pid,
		"contact_id":             contactID,
		"test":                   isTest,
		"channel":                sendArgs["channel"],
		"to":                     sendArgs["to"],
		"from":                   sendArgs["from"],
		"subject":                sendArgs["subject"],
		"body":                   sendArgs["body"],
		"body_html":              sendArgs["body_html"],
		"template_id":            sendArgs["template_id"],
		"content_sid":            sendArgs["content_sid"],
		"vars":                   sendArgs["vars"],
		"conversation_id":        sendArgs["conversation_id"],
		"attachments":            fingerprintAttachments(sendArgs["attachments"]),
		"attachment_storage_ids": sendArgs["attachment_storage_ids"],
	}
	for _, key := range []string{"reply_to_activity_id", "reply_to_message_id"} {
		if value, ok := sendArgs[key]; ok {
			fingerprint[key] = value
		}
	}
	encoded, _ := json.Marshal(fingerprint)
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", sum[:16])
}

func fingerprintAttachments(raw any) any {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var items []map[string]any
	if json.Unmarshal(b, &items) != nil {
		return raw
	}
	for _, item := range items {
		if encoded := strings.TrimSpace(anyString(item["content_base64"])); encoded != "" {
			sum := sha256.Sum256([]byte(encoded))
			item["content_base64"] = fmt.Sprintf("sha256:%x", sum[:])
		}
	}
	return items
}

func automaticOutboundIdempotencyKey(fingerprint string, now time.Time) string {
	window := now.UTC().Unix() / int64(outboundIdempotencyWindow/time.Second)
	return fmt.Sprintf("crm-auto-v1:%s:%d", fingerprint, window)
}

var sendClock = time.Now // replaced in tests

const (
	// sendOutcomeUncertain: the call to Messaging failed, so the message may
	// have been sent. sendOutcomeFailed: Messaging said it was not.
	sendOutcomeUncertain = "uncertain"
	sendOutcomeFailed    = "failed"
	// uncertainSendWindow is how long a retry of the same content counts as
	// the same message. Later, the same words are a new message.
	uncertainSendWindow = 24 * time.Hour
)

// outboundRetryKey returns the key a send must use because the same content
// failed before, or "" for a normal send. After an uncertain outcome the retry
// reuses that attempt's key, whatever the time window, so Messaging answers
// with the first message instead of sending a second. After a definite
// failure it is a new key, because Messaging would answer the old one with
// the message that failed.
func outboundRetryKey(db *sql.DB, pid string, contactID int64, fingerprint string, now time.Time) (string, error) {
	var id int64
	var key, outcome string
	err := db.QueryRow(`SELECT id, COALESCE(json_extract(source_detail,'$.idempotency_key'),''), COALESCE(json_extract(source_detail,'$.send_outcome'),'')
		FROM contact_activities
		WHERE project_id=? AND contact_id=? AND kind IN (`+statsFailedKinds+`)
		  AND julianday(occurred_at)>=julianday(?) AND json_valid(source_detail) AND json_extract(source_detail,'$.send_fingerprint')=?
		ORDER BY id DESC LIMIT 1`, pid, contactID, now.Add(-uncertainSendWindow).Format(time.RFC3339), fingerprint).Scan(&id, &key, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if outcome != sendOutcomeUncertain {
		key = fmt.Sprintf("crm-auto-v1:%s:after:%d", fingerprint, id)
	}
	// A retry that already went through long ago is settled: this is a new send.
	sent, err := dbActivityByIdempotencyKey(db, pid, key, "")
	if err != nil {
		return "", err
	}
	if sent != nil {
		if at, ok := parseEventTime(sent.OccurredAt); ok && now.Sub(at) > outboundIdempotencyWindow {
			return "", nil
		}
	}
	return key, nil
}

func lockOutboundSend(key string) func() {
	sum := sha256.Sum256([]byte(key))
	lock := &outboundSendLocks[int(sum[0])%len(outboundSendLocks)]
	lock.Lock()
	return lock.Unlock
}

func outboundSendResult(
	act *Activity,
	channel, to, providerMessageID, idempotencyKey string,
	deduped bool,
) map[string]any {
	act.TemplateSnapshot = recordedTemplateSnapshot(act)
	return map[string]any{
		"activity":            act,
		"channel":             channel,
		"to":                  to,
		"messaging_id":        act.MessagingID,
		"provider_message_id": providerMessageID,
		"message_id_header":   act.MessageIDHeader,
		"conversation_id":     act.ConversationID,
		"idempotency_key":     idempotencyKey,
		"deduped":             deduped,
	}
}

func activityProviderMessageID(act *Activity) string {
	if act == nil {
		return ""
	}
	var detail map[string]any
	if json.Unmarshal([]byte(act.SourceDetail), &detail) == nil {
		return strings.TrimSpace(anyString(detail["provider_message_id"]))
	}
	return ""
}

func (a *App) sendMessageImpl(ctx *sdk.AppCtx, args map[string]any, isTest bool) (any, error) {
	input := make(map[string]any, len(args))
	for k, v := range args {
		input[k] = v
	}
	args = input
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid, body, templateID, contentSID, err := validateOutboundMessageArgs(args)
	if err != nil {
		return nil, err
	}

	c, err := dbGetByID(ctx.AppDB(), pid, cid)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("contact not found")
	}

	if c.Status != "active" {
		return nil, errors.New("contact must be active to send messages")
	}
	var dnc int
	if err := ctx.AppDB().QueryRow(`SELECT EXISTS(SELECT 1 FROM contact_attributes a JOIN contact_attribute_defs d ON d.id=a.def_id WHERE a.project_id=? AND a.contact_id=? AND d.key='do_not_contact' AND a.value_bool=1)`, pid, cid).Scan(&dnc); err != nil {
		return nil, err
	}
	if dnc != 0 {
		return nil, errors.New("contact is marked do_not_contact")
	}

	preferChannel := strings.ToLower(strings.TrimSpace(strArg(args, "channel")))
	convoID := int64Arg(args, "conversation_id")
	var addr *resolvedAddress
	var replyActivity *crmReplyActivity
	var replyMessage *crmMessagingReplyMessage
	var replySender string
	if resolve, ok := args["_draft_resolve_address"].(func() (*resolvedAddress, error)); ok {
		addr, err = resolve()
		if err != nil {
			return nil, err
		}
	}
	if convoID > 0 {
		convo, err := dbConversationGet(ctx.AppDB(), pid, convoID)
		if err != nil {
			return nil, err
		}
		if convo == nil || convo.ContactID != cid {
			return nil, errors.New("conversation does not match contact and transport")
		}
		if preferChannel == "" {
			preferChannel = convo.Channel
		}
		if err := validateReplyTransport(convo.Channel, preferChannel); err != nil {
			return nil, err
		}
		if addr == nil {
			replyActivity, err = dbReplyActivity(ctx.AppDB(), pid, cid, convoID, preferChannel, int64Arg(args, "reply_to_activity_id"))
			if err != nil {
				return nil, err
			}
			if replyActivity != nil {
				args["reply_to_activity_id"] = replyActivity.ID
			}
			if preferChannel == channelEmail {
				replyMessage, err = loadMessagingReplyMessage(ctx, pid, replyActivity)
				if err != nil {
					return nil, err
				}
				if replyMessage != nil && strings.TrimSpace(strArg(args, "subject")) == "" {
					args["subject"] = emailReplySubject(replyMessage.Subject)
				}
			}
			route, sender, err := replyRoute(ctx.AppDB(), pid, cid, convoID, preferChannel, int64Arg(args, "reply_to_activity_id"))
			if err != nil {
				return nil, err
			}
			if preferChannel != convo.Channel && route == "" {
				return nil, errors.New("a channel switch requires an inbound phone message in this conversation")
			}
			if route != "" {
				replySender = sender
				addr = &resolvedAddress{Channel: preferChannel, Address: route}
				var blocked int
				err = ctx.AppDB().QueryRow(`SELECT ch.id,EXISTS(SELECT 1 FROM contact_channel_delivery_state ds WHERE ds.project_id=ch.project_id AND ds.channel_id=ch.id AND ds.transport=? AND (ds.suppressed=1 OR ds.quarantined=1 OR ds.status IN ('hard_bounced','complained','unsubscribed'))) FROM contact_channels ch WHERE ch.project_id=? AND ch.contact_id=? AND ch.kind=? AND ch.value=?`, preferChannel, pid, cid, contactChannelKindFor(preferChannel), route).Scan(&addr.ChannelID, &blocked)
				if err != nil && err != sql.ErrNoRows {
					return nil, err
				}
				if blocked != 0 {
					return nil, errors.New("reply address is not messageable")
				}
				if strArg(args, "from") == "" && sender != "" {
					args["from"] = sender
				}
			}
		}
		inheritEmailConversationSubject(args, preferChannel, convo)
	}
	if addr == nil || addr.Address == "" {
		addr, err = resolveContactAddress(ctx.AppDB(), pid, c, preferChannel)
		if err != nil {
			return nil, err
		}
	}
	if expected := strArg(args, "_draft_expected_to"); expected != "" && addr.Address != expected {
		return nil, errors.New("draft reply recipient changed; refusing to send")
	}

	if err := validateOutboundEmailSubject(args, addr.Channel, templateID); err != nil {
		return nil, err
	}
	if messagingBound(ctx) == nil {
		return nil, errors.New("messaging app not bound to CRM: open CRM in the dashboard → Bindings → bind the messaging install to the 'messaging' role. (The app may already be installed in the project; binding is a separate explicit step.)")
	}
	if !isTest {
		for attempts := 0; attempts < 20; attempts++ {
			check, checkErr := suppressionCheckDetailed(ctx, pid, addr.Channel, addr.Address)
			if checkErr != nil {
				// Messaging remains the final enforcement point. A transient
				// preflight read failure must not make the optional CRM cache a
				// second source of truth.
				break
			}
			recordSuppressionPreflight(ctx.AppDB(), pid, addr.ChannelID, addr.Channel, check)
			if !check.Suppressed {
				break
			}
			blockedAddress := addr.Address
			if convoID > 0 || strArg(args, "_draft_expected_to") != "" {
				return nil, fmt.Errorf("reply address suppressed (%s): %s", check.Reason, blockedAddress)
			}
			next, resolveErr := resolveContactAddress(ctx.AppDB(), pid, c, preferChannel)
			if resolveErr != nil || next.Address == blockedAddress {
				return nil, fmt.Errorf("address suppressed (%s): %s", check.Reason, blockedAddress)
			}
			addr = next
		}
	}
	if err := validateOutboundEmailSubject(args, addr.Channel, templateID); err != nil {
		return nil, err
	}

	// Sender resolution precedence: explicit `from` arg > list default
	// (when list_id supplied) > install-level default config.
	from := strArg(args, "from")
	listID := int64Arg(args, "list_id")
	var resolvedList *List
	if listID != 0 {
		l, err := dbListGet(ctx.AppDB(), pid, listID)
		if err != nil {
			return nil, fmt.Errorf("list lookup: %w", err)
		}
		if l == nil {
			return nil, fmt.Errorf("list_id %d not found", listID)
		}
		resolvedList = l
	}
	if from == "" && resolvedList != nil {
		from = resolvedList.defaultSenderForChannel(addr.Channel)
	}
	if from == "" {
		from = defaultSenderForChannel(ctx, addr.Channel)
	}
	if from == "" {
		return nil, missingSenderError(addr.Channel, listID)
	}
	sendArgs := map[string]any{
		"_project_id": pid,
		"channel":     addr.Channel,
		"to":          addr.Address,
		"body":        body,
		"from":        from,
	}
	if subj := strArg(args, "subject"); subj != "" {
		sendArgs["subject"] = subj
	}
	if bodyHTML := strArg(args, "body_html"); bodyHTML != "" {
		sendArgs["body_html"] = bodyHTML
	}
	if templateID != 0 {
		sendArgs["template_id"] = templateID
	}
	if contentSID != "" {
		sendArgs["content_sid"] = contentSID
	}
	if templateID > 0 || contentSID != "" {
		if vars, ok := args["template_vars"].(map[string]any); ok && len(vars) > 0 {
			sendArgs["vars"] = vars
		} else if vars, ok := args["vars"].(map[string]any); ok && len(vars) > 0 {
			sendArgs["vars"] = vars
		}
	}
	if convoID := int64Arg(args, "conversation_id"); convoID > 0 {
		sendArgs["conversation_id"] = convoID
	}
	if raw, ok := args["attachments"]; ok {
		sendArgs["attachments"] = raw
	}
	if raw, ok := args["attachment_storage_ids"]; ok {
		sendArgs["attachment_storage_ids"] = raw
	}
	if replyActivity != nil {
		sendArgs["reply_to_activity_id"] = replyActivity.ID
	}
	anchoredReply := replyMessage != nil && canonicalParticipantAddress(addr.Channel, from) == replySender && strArg(sendArgs, "subject") == emailReplySubject(replyMessage.Subject)
	if anchoredReply {
		sendArgs["reply_to_message_id"] = replyMessage.ID
	}

	type idempotencyCandidate struct {
		key   string
		since string
	}
	now := sendClock().UTC()
	idempotencyKey := strings.TrimSpace(strArg(args, "idempotency_key"))
	lockKey := idempotencyKey
	candidates := []idempotencyCandidate{{key: idempotencyKey}}
	fingerprint := ""
	if idempotencyKey == "" {
		fingerprint = outboundContentFingerprint(pid, cid, isTest, sendArgs)
		idempotencyKey = automaticOutboundIdempotencyKey(fingerprint, now)
		lockKey = "crm-auto-lock:" + fingerprint
		candidates = []idempotencyCandidate{
			{key: idempotencyKey},
			{
				key:   automaticOutboundIdempotencyKey(fingerprint, now.Add(-outboundIdempotencyWindow)),
				since: now.Add(-outboundIdempotencyWindow).Format(time.RFC3339Nano),
			},
		}
	}
	unlock := lockOutboundSend(lockKey)
	defer unlock()
	if fingerprint != "" {
		retryKey, err := outboundRetryKey(ctx.AppDB(), pid, cid, fingerprint, now)
		if err != nil {
			return nil, fmt.Errorf("idempotency lookup: %w", err)
		}
		if retryKey != "" {
			idempotencyKey = retryKey
			candidates = append(candidates, idempotencyCandidate{key: retryKey, since: now.Add(-outboundIdempotencyWindow).Format(time.RFC3339Nano)})
		}
	}
	sendArgs["idempotency_key"] = idempotencyKey

	var existingActivity *Activity
	for _, candidate := range candidates {
		existingActivity, err = dbActivityByIdempotencyKey(ctx.AppDB(), pid, candidate.key, candidate.since)
		if err != nil {
			return nil, fmt.Errorf("idempotency lookup: %w", err)
		}
		if existingActivity == nil {
			continue
		}
		if existingActivity.ContactID != cid {
			return nil, errors.New("idempotency_key already used for a different CRM contact")
		}
		if replyActivity != nil {
			var detail map[string]any
			_ = json.Unmarshal([]byte(existingActivity.SourceDetail), &detail)
			if previous := int64Arg(detail, "reply_to_activity_id"); previous != replyActivity.ID {
				return nil, errors.New("idempotency_key already used for a different reply message")
			}
		}
		return outboundSendResult(
			existingActivity,
			addr.Channel,
			addr.Address,
			activityProviderMessageID(existingActivity),
			candidate.key,
			true,
		), nil
	}

	// Conversation linkage. caller-supplied conversation_id wins; else
	// for sms/whatsapp use the persistent per-channel conversation; for
	// email new sends, a fresh conversation is created post-send when we
	// know the outbound Message-Id.
	convoID = int64Arg(args, "conversation_id")
	var convo *Conversation
	if convoID > 0 {
		convo, err = dbConversationGet(ctx.AppDB(), pid, convoID)
		if err != nil {
			return nil, err
		}
		if convo == nil || convo.ContactID != cid {
			return nil, errors.New("conversation_id does not belong to this contact")
		}
		if convo.Channel == channelEmail && !anchoredReply {
			applyCRMEmailThread(sendArgs, convo, replyActivity, replyMessage)
		}
	} else if !isTest && (addr.Channel == channelSMS || addr.Channel == channelWhatsApp) {
		existing, err := dbConversationForChannel(ctx.AppDB(), pid, cid, addr.Channel)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			convo = existing
		} else {
			tx, err := ctx.AppDB().Begin()
			if err != nil {
				return nil, err
			}
			now := time.Now().UTC().Format(time.RFC3339)
			id, err := dbConversationCreate(tx, pid, cid, addr.Channel, "", "", now)
			if err != nil {
				tx.Rollback()
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			convo, _ = dbConversationGet(ctx.AppDB(), pid, id)
		}
	}
	channelSwitch := convo != nil && convo.Channel != addr.Channel && !isTest
	if channelSwitch {
		from = canonicalParticipantAddress(addr.Channel, from)
		if !looksLikeE164(from) || !looksLikeE164(addr.Address) {
			return nil, errors.New("phone-channel replies require canonical E.164 sender and recipient")
		}
		if err := verifyReplySender(ctx, pid, addr.Channel, from); err != nil {
			return nil, err
		}
		sendArgs["from"] = from
	}

	if before, ok := args["_draft_before_dispatch"].(func() error); ok {
		if err := before(); err != nil {
			return nil, err
		}
	}
	dispatchArgs := make(map[string]any, len(sendArgs))
	for key, value := range sendArgs {
		dispatchArgs[key] = value
	}
	delete(dispatchArgs, "reply_to_activity_id")
	if anchoredReply {
		dispatchArgs = messagingAnchoredReplyArgs(sendArgs)
	}
	resp, sendErr := callMessagingSend(ctx, dispatchArgs)
	if outcome, ok := args["_draft_dispatch_outcome"].(func(map[string]any, error)); ok {
		outcome(resp, sendErr)
	}
	sendOutcome := sendOutcomeUncertain // the call failed; Messaging may still have sent it
	if sendErr == nil {
		if sendErr = messagingSendResponseError(resp); sendErr != nil {
			sendOutcome = sendOutcomeFailed
		}
	}
	attachments, attachmentErr := messagingAttachmentsFromAny(resp["attachments"])
	if attachmentErr != nil {
		ctx.Logger().Warn("crm ignored malformed messaging attachment metadata", "err", attachmentErr)
		attachments = []messagingAttachment{}
	}

	if sendErr != nil {
		if !isTest {
			msgID := int64FromAny(resp["id"])
			providerMsgID := strings.TrimSpace(anyString(resp["provider_message_id"]))
			status := strings.TrimSpace(anyString(resp["status"]))
			statusReason := strings.TrimSpace(anyString(resp["status_reason"]))
			var convoID int64
			if convo != nil {
				convoID = convo.ID
			}
			_, _ = logMessageActivity(ctx.AppDB(), logMessageActivityInput{
				ProjectID: pid,
				ContactID: cid,
				Kind:      failedKindForChannel(addr.Channel),
				Body:      body,
				Source:    "messaging",
				SourceDetail: map[string]any{
					"to":                  addr.Address,
					"error":               sendErr.Error(),
					"messaging_id":        msgID,
					"source_install_id":   messagingInstallID(ctx),
					"provider_message_id": providerMsgID,
					"status":              status,
					"status_reason":       statusReason,
					"idempotency_key":     idempotencyKey,
					"send_fingerprint":    fingerprint,
					"send_outcome":        sendOutcome,
				},
				ConversationID:     convoID,
				MessageIDHeader:    "",
				MessagingID:        msgID,
				MessagingInstallID: messagingInstallID(ctx),
				Attachments:        attachments,
			})
		}
		return nil, fmt.Errorf("messaging.send_message: %w", sendErr)
	}

	providerMsgID, _ := resp["provider_message_id"].(string)
	messageIDHeader := strings.TrimSpace(anyString(resp["message_id_header"]))
	if addr.Channel != channelEmail || !strings.HasPrefix(messageIDHeader, "<") || !strings.HasSuffix(messageIDHeader, ">") {
		messageIDHeader = ""
	}
	msgID := int64FromAny(resp["id"])
	if msgID <= 0 {
		return nil, errors.New("messaging.send_message returned no message id")
	}
	existingActivity, err = dbActivityByMessagingID(ctx.AppDB(), pid, msgID, messagingInstallID(ctx))
	if err != nil {
		return nil, fmt.Errorf("messaging activity lookup: %w", err)
	}
	if existingActivity != nil {
		if existingActivity.ContactID != cid {
			return nil, errors.New("messaging idempotency result belongs to a different CRM contact")
		}
		if err := upsertActivityAttachments(ctx.AppDB(), pid, existingActivity.ID, attachments); err != nil {
			return nil, fmt.Errorf("attachment reconciliation: %w", err)
		}
		if err := loadActivityAttachments(ctx.AppDB(), pid, []*Activity{existingActivity}); err != nil {
			return nil, err
		}
		return outboundSendResult(
			existingActivity,
			addr.Channel,
			addr.Address,
			providerMsgID,
			idempotencyKey,
			true,
		), nil
	}

	// New email thread → create the conversation now, rooted at the
	// outbound RFC Message-ID when Messaging can provide it.
	var createdConversationID int64
	if !isTest && convo == nil && addr.Channel == channelEmail {
		tx, err := ctx.AppDB().Begin()
		if err == nil {
			now := time.Now().UTC().Format(time.RFC3339)
			subj := strArg(args, "subject")
			id, err := dbConversationCreate(tx, pid, cid, channelEmail, subj, messageIDHeader, now)
			if err != nil {
				tx.Rollback()
			} else if err := tx.Commit(); err == nil {
				createdConversationID = id
				convo, _ = dbConversationGet(ctx.AppDB(), pid, id)
			}
		}
	}

	kind := sentKindForChannel(addr.Channel)
	if isTest {
		kind = testSentKindForChannel(addr.Channel)
	}
	activityBody := body
	templateSnapshot := templateSnapshotFromAny(resp["template_snapshot"])
	if templateSnapshot != nil && templateSnapshot.Availability == "complete" && templateSnapshot.BodyText != "" {
		activityBody = templateSnapshot.BodyText
	}
	if activityBody == "" && templateID != 0 {
		activityBody = fmt.Sprintf("(template #%d)", templateID)
	}
	if subj := strArg(args, "subject"); subj != "" && addr.Channel == channelEmail {
		activityBody = subj + "\n\n" + activityBody
	}
	var convoIDForLog int64
	if convo != nil && !isTest {
		convoIDForLog = convo.ID
	}
	act, err := logMessageActivity(ctx.AppDB(), logMessageActivityInput{
		ProjectID: pid,
		ContactID: cid,
		Kind:      kind,
		Body:      activityBody,
		Source:    "messaging",
		SourceDetail: map[string]any{
			"messaging_id":         msgID,
			"source_install_id":    messagingInstallID(ctx),
			"provider_message_id":  providerMsgID,
			"message_id_header":    messageIDHeader,
			"from":                 from,
			"to":                   addr.Address,
			"test":                 isTest,
			"idempotency_key":      idempotencyKey,
			"reply_channel_switch": channelSwitch,
			"template_snapshot":    templateSnapshot,
			"template_id":          templateID,
			"reply_to_activity_id": int64Arg(sendArgs, "reply_to_activity_id"),
			"reply_to_message_id":  int64Arg(sendArgs, "reply_to_message_id"),
		},
		ConversationID:     convoIDForLog,
		MessageIDHeader:    messageIDHeader,
		MessagingID:        msgID,
		MessagingInstallID: messagingInstallID(ctx),
		IdempotencyKey:     idempotencyKey,
		Attachments:        attachments,
	})
	if errors.Is(err, errDuplicateMessagingID) {
		if createdConversationID > 0 {
			_, _ = ctx.AppDB().Exec(
				`DELETE FROM contact_conversations
				 WHERE project_id = ? AND id = ?
				   AND NOT EXISTS (
				     SELECT 1 FROM contact_activities
				     WHERE project_id = ? AND conversation_id = ?
				   )`,
				pid, createdConversationID, pid, createdConversationID,
			)
		}
		existingActivity, lookupErr := dbActivityByMessagingID(ctx.AppDB(), pid, msgID, messagingInstallID(ctx))
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existingActivity == nil {
			return nil, err
		}
		if existingActivity.ContactID != cid {
			return nil, errors.New("messaging idempotency result belongs to a different CRM contact")
		}
		if err := upsertActivityAttachments(ctx.AppDB(), pid, existingActivity.ID, attachments); err != nil {
			return nil, fmt.Errorf("attachment reconciliation: %w", err)
		}
		if err := loadActivityAttachments(ctx.AppDB(), pid, []*Activity{existingActivity}); err != nil {
			return nil, err
		}
		return outboundSendResult(
			existingActivity,
			addr.Channel,
			addr.Address,
			providerMsgID,
			idempotencyKey,
			true,
		), nil
	}
	if err != nil {
		return nil, err
	}
	if convoIDForLog != 0 {
		_ = dbConversationParticipantsAdd(ctx.AppDB(), pid, convoIDForLog, addr.Channel, []conversationParticipant{
			{Role: "from", Address: from},
			{Role: "to", Address: addr.Address, ContactID: cid},
		})
		if updated, changed, err := dbConversationMarkPendingAfterOutbound(ctx.AppDB(), pid, convoIDForLog); err != nil {
			ctx.Logger().Warn("crm outbound pending status update failed", "conversation_id", convoIDForLog, "err", err)
		} else if changed && updated != nil {
			emitCRMEvent(ctx, pid, "conversation.status.changed", map[string]any{
				"conversation_id": convoIDForLog,
				"contact_id":      updated.ContactID,
				"status":          updated.Status,
				"priority":        updated.Priority,
				"reason":          "outbound_message",
			})
		}
	}
	attributedListIDs := []int64{}
	if listID != 0 {
		attributedListIDs = append(attributedListIDs, listID)
	}
	emitCRMEvent(ctx, pid, "contact.activity.added", map[string]any{
		"contact_id":          cid,
		"activity_id":         act.ID,
		"conversation_id":     act.ConversationID,
		"kind":                kind,
		"source":              act.Source,
		"attachment_count":    len(act.Attachments),
		"attributed_list_ids": attributedListIDs,
	})

	return outboundSendResult(
		act,
		addr.Channel,
		addr.Address,
		providerMsgID,
		idempotencyKey,
		false,
	), nil
}

// ─── Tool: contacts_reply ─────────────────────────────────────────

func (a *App) toolReply(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid, body, templateID, contentSID, err := validateOutboundMessageArgs(args)
	if err != nil {
		return nil, err
	}

	convoID := int64Arg(args, "conversation_id")
	replyActivityID := int64Arg(args, "reply_to_activity_id")
	var convo *Conversation
	if convoID > 0 {
		convo, err = dbConversationGet(ctx.AppDB(), pid, convoID)
		if err != nil {
			return nil, err
		}
		if convo == nil || convo.ContactID != cid {
			return nil, errors.New("conversation_id does not belong to this contact")
		}
	} else {
		row := ctx.AppDB().QueryRow(
			`SELECT conversation_id,id FROM contact_activities
			 WHERE project_id = ? AND contact_id = ?
			   AND kind IN ('email_received','sms_received','whatsapp_received')
			   AND conversation_id IS NOT NULL
			   AND (?=0 OR id=?)
			 ORDER BY julianday(occurred_at) DESC, id DESC LIMIT 1`,
			pid, cid, replyActivityID, replyActivityID,
		)
		var lastConvoID int64
		if err := row.Scan(&lastConvoID, &replyActivityID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, errors.New("no matching inbound conversation found; check reply_to_activity_id or use contacts_send_message instead")
			}
			return nil, err
		}
		convo, err = dbConversationGet(ctx.AppDB(), pid, lastConvoID)
		if err != nil || convo == nil {
			return nil, errors.New("conversation lookup failed")
		}
	}

	channel := strings.ToLower(strings.TrimSpace(strArg(args, "channel")))
	if channel == "" {
		channel = convo.Channel
		// Mixed phone conversations default to the selected/latest inbound
		// message's actual transport, not the conversation's original channel.
		if phoneTransport(convo.Channel) {
			var kind string
			activityID := replyActivityID
			err := ctx.AppDB().QueryRow(`SELECT kind FROM contact_activities WHERE project_id=? AND contact_id=? AND conversation_id=? AND (?=0 OR id=?) AND kind IN ('sms_received','whatsapp_received') ORDER BY julianday(occurred_at) DESC,id DESC LIMIT 1`, pid, cid, convo.ID, activityID, activityID).Scan(&kind)
			if err != nil && err != sql.ErrNoRows {
				return nil, err
			}
			if kind == "sms_received" {
				channel = channelSMS
			}
			if kind == "whatsapp_received" {
				channel = channelWhatsApp
			}
		}
	}
	if err := validateReplyTransport(convo.Channel, channel); err != nil {
		return nil, err
	}
	sendArgs := map[string]any{
		"id":              cid,
		"channel":         channel,
		"body":            body,
		"conversation_id": convo.ID,
	}
	if replyActivityID > 0 {
		sendArgs["reply_to_activity_id"] = replyActivityID
	}

	if from := strArg(args, "from"); from != "" {
		sendArgs["from"] = from
	}
	if listID := int64Arg(args, "list_id"); listID != 0 {
		sendArgs["list_id"] = listID
	}
	if bodyHTML := strArg(args, "body_html"); bodyHTML != "" {
		sendArgs["body_html"] = bodyHTML
	}
	if templateID > 0 {
		sendArgs["template_id"] = templateID
	}
	if contentSID != "" {
		sendArgs["content_sid"] = contentSID
	}
	if vars, ok := args["template_vars"].(map[string]any); ok {
		sendArgs["template_vars"] = vars
	} else if vars, ok := args["vars"].(map[string]any); ok {
		sendArgs["vars"] = vars
	}
	if raw, ok := args["attachments"]; ok {
		sendArgs["attachments"] = raw
	}
	if raw, ok := args["attachment_storage_ids"]; ok {
		sendArgs["attachment_storage_ids"] = raw
	}
	if subj := strArg(args, "subject"); subj != "" {
		sendArgs["subject"] = subj
	}
	if idem := strArg(args, "idempotency_key"); idem != "" {
		sendArgs["idempotency_key"] = idem
	}
	for _, key := range []string{"_draft_before_dispatch", "_draft_dispatch_outcome", "_draft_expected_to"} {
		if value, ok := args[key]; ok {
			sendArgs[key] = value
		}
	}
	if pidArg := strArg(args, "_project_id"); pidArg != "" {
		sendArgs["_project_id"] = pidArg
	}
	return a.sendMessageImpl(ctx, sendArgs, false)
}

// ─── Tool: contacts_list_messageable ──────────────────────────────

type MessageableContact struct {
	ID                   int64             `json:"id"`
	DisplayName          string            `json:"display_name,omitempty"`
	PrimaryEmail         string            `json:"primary_email,omitempty"`
	PrimaryPhone         string            `json:"primary_phone,omitempty"`
	MessageableAddresses map[string]string `json:"messageable_addresses"`
}

func (a *App) toolListMessageable(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	channel := strings.ToLower(strings.TrimSpace(strArg(args, "channel")))
	if channel != "" && channel != channelEmail && channel != channelSMS && channel != channelWhatsApp {
		return nil, fmt.Errorf("invalid channel %q (email|sms|whatsapp)", channel)
	}
	limit := intArg(args, "limit", 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	before := int64(0)
	if raw := strings.TrimSpace(anyString(args["cursor"])); raw != "" {
		if before, err = strconv.ParseInt(raw, 10, 64); err != nil || before <= 0 {
			return nil, errors.New("cursor must be the next_cursor of a previous page")
		}
	}

	where := []string{"project_id = ?", "deleted_at IS NULL", "(status IS NULL OR status = 'active')", `NOT EXISTS(SELECT 1 FROM contact_attributes a JOIN contact_attribute_defs d ON d.id=a.def_id WHERE a.contact_id=contacts.id AND a.project_id=contacts.project_id AND d.key='do_not_contact' AND a.value_bool=1)`}
	qargs := []any{pid}
	messageableExists := func(transport string) string {
		qargs = append(qargs, transport)
		return `EXISTS (
			SELECT 1 FROM contact_channels cc
			JOIN contact_channel_delivery_state ds
			  ON ds.project_id = cc.project_id AND ds.channel_id = cc.id
			WHERE cc.project_id = contacts.project_id AND cc.contact_id = contacts.id
			  AND ds.transport = ? AND ds.suppressed = 0 AND ds.quarantined = 0
			  AND ds.status NOT IN ('hard_bounced','complained','unsubscribed')
		)`
	}
	switch channel {
	case channelEmail:
		where = append(where, messageableExists(channelEmail))
	case channelSMS, channelWhatsApp:
		where = append(where, messageableExists(channel))
	case "":
		emailExists := messageableExists(channelEmail)
		smsExists := messageableExists(channelSMS)
		whatsAppExists := messageableExists(channelWhatsApp)
		where = append(where, "("+emailExists+" OR "+smsExists+" OR "+whatsAppExists+")")
	}
	// Exclude automated / no-reply senders from bulk-message audiences by
	// default — you rarely want to blast noreply@…. Individual sends and
	// explicit segments are unaffected; pass include_automated=true to
	// override.
	if includeAutomated, _ := args["include_automated"].(bool); !includeAutomated {
		where = append(where, `NOT EXISTS (SELECT 1 FROM contact_tags t
			WHERE t.project_id = contacts.project_id AND t.contact_id = contacts.id AND t.tag_name = ?)`)
		qargs = append(qargs, tagAutomated)
	}
	// Newest contact first. The id never changes, so an edit between two pages
	// neither repeats nor hides a contact.
	if before > 0 {
		where = append(where, "contacts.id < ?")
		qargs = append(qargs, before)
	}
	qargs = append(qargs, limit+1)
	rows, err := ctx.AppReadDB().Query(
		`SELECT contacts.id, COALESCE(display_name,''), COALESCE(primary_email,''),
				COALESCE(primary_phone,''),
				COALESCE((SELECT cc.value FROM contact_channels cc
					JOIN contact_channel_delivery_state ds ON ds.project_id = cc.project_id AND ds.channel_id = cc.id
					WHERE cc.project_id = contacts.project_id AND cc.contact_id = contacts.id
					  AND ds.transport = 'email' AND ds.suppressed = 0 AND ds.quarantined = 0
					  AND ds.status NOT IN ('hard_bounced','complained','unsubscribed')
					ORDER BY cc.is_primary DESC, cc.id ASC LIMIT 1), ''),
				COALESCE((SELECT cc.value FROM contact_channels cc
					JOIN contact_channel_delivery_state ds ON ds.project_id = cc.project_id AND ds.channel_id = cc.id
					WHERE cc.project_id = contacts.project_id AND cc.contact_id = contacts.id
					  AND ds.transport = 'sms' AND ds.suppressed = 0 AND ds.quarantined = 0
					  AND ds.status NOT IN ('hard_bounced','complained','unsubscribed')
					ORDER BY cc.is_primary DESC, cc.id ASC LIMIT 1), ''),
				COALESCE((SELECT cc.value FROM contact_channels cc
					JOIN contact_channel_delivery_state ds ON ds.project_id = cc.project_id AND ds.channel_id = cc.id
					WHERE cc.project_id = contacts.project_id AND cc.contact_id = contacts.id
					  AND ds.transport = 'whatsapp' AND ds.suppressed = 0 AND ds.quarantined = 0
					  AND ds.status NOT IN ('hard_bounced','complained','unsubscribed')
					ORDER BY cc.is_primary DESC, cc.id ASC LIMIT 1), '')
		 FROM contacts WHERE `+strings.Join(where, " AND ")+`
		 ORDER BY contacts.id DESC LIMIT ?`,
		qargs...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MessageableContact{}
	for rows.Next() {
		var r MessageableContact
		var email, sms, whatsApp string
		if err := rows.Scan(&r.ID, &r.DisplayName, &r.PrimaryEmail, &r.PrimaryPhone, &email, &sms, &whatsApp); err != nil {
			return nil, err
		}
		r.MessageableAddresses = map[string]string{}
		if email != "" {
			r.MessageableAddresses[channelEmail] = email
		}
		if sms != "" {
			r.MessageableAddresses[channelSMS] = sms
		}
		if whatsApp != "" {
			r.MessageableAddresses[channelWhatsApp] = whatsApp
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := map[string]any{"has_more": len(out) > limit}
	if len(out) > limit {
		out = out[:limit]
		result["next_cursor"] = strconv.FormatInt(out[limit-1].ID, 10)
	}
	result["contacts"], result["count"] = out, len(out)
	return result, nil
}

// ─── Tool: contacts_list_conversations / get_conversation ─────────

func (a *App) toolListConversations(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid := int64Arg(args, "id")
	if cid == 0 {
		cid = int64Arg(args, "contact_id")
	}
	if cid == 0 {
		return nil, errors.New("id required")
	}
	channel := strings.ToLower(strArg(args, "channel"))
	status := strings.ToLower(strings.TrimSpace(strArg(args, "status")))
	if status != "" && !convoStatuses[status] {
		return nil, fmt.Errorf("invalid status %q (open|pending|closed|spam)", status)
	}
	limit := intArg(args, "limit", 50)
	out, err := dbConversationsList(ctx.AppDB(), pid, cid, channel, status, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"conversations": out, "count": len(out)}, nil
}

// ─── Tool: contacts_set_conversation_status ───────────────────────

func (a *App) toolSetConversationStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	convoID := int64Arg(args, "conversation_id")
	if convoID == 0 {
		return nil, errors.New("conversation_id required")
	}
	status := strings.ToLower(strings.TrimSpace(strArg(args, "status")))
	if status != "" && !convoStatuses[status] {
		return nil, fmt.Errorf("invalid status %q (open|pending|closed|spam)", status)
	}
	priority := strings.ToLower(strings.TrimSpace(strArg(args, "priority")))
	if priority != "" && !convoPriorities[priority] {
		return nil, fmt.Errorf("invalid priority %q (low|normal|high|urgent)", priority)
	}
	if status == "" && priority == "" {
		return nil, errors.New("status or priority required")
	}

	convo, err := dbConversationGet(ctx.AppDB(), pid, convoID)
	if err != nil {
		return nil, err
	}
	if convo == nil {
		return nil, errors.New("conversation not found")
	}
	// Optional contact-id safety check, matching get_conversation.
	cid := int64Arg(args, "id")
	if cid == 0 {
		cid = int64Arg(args, "contact_id")
	}
	if cid != 0 && convo.ContactID != cid {
		return nil, errors.New("conversation does not belong to this contact")
	}

	if _, err := dbConversationSetStatus(ctx.AppDB(), pid, convoID, status, priority); err != nil {
		return nil, err
	}
	updated, err := dbConversationGet(ctx.AppDB(), pid, convoID)
	if err != nil {
		return nil, err
	}
	var suppression spamSuppressionResult
	if status == "spam" {
		suppression = applyConversationSpam(ctx, pid, updated, strArg(args, "spam_scope"), boolArg(args, "force", false))
	}
	emitCRMEvent(ctx, pid, "conversation.status.changed", map[string]any{
		"conversation_id": convoID,
		"contact_id":      updated.ContactID,
		"status":          updated.Status,
		"priority":        updated.Priority,
	})
	out := map[string]any{"conversation": updated}
	if suppression.Attempted || suppression.Error != "" {
		out["suppression"] = suppression
	}
	// Closing an email conversation marks its mailbox threads read (Gmail).
	// Best effort: the close has already committed.
	if status == "closed" && convo.Status != "closed" {
		if archive := archiveConversationMailbox(ctx, pid, updated); archive != nil {
			out["mailbox_update"] = archive
		}
	}
	return out, nil
}

func (a *App) toolGetConversation(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid := int64Arg(args, "id")
	if cid == 0 {
		cid = int64Arg(args, "contact_id")
	}
	convoID := int64Arg(args, "conversation_id")
	if convoID == 0 {
		return nil, errors.New("conversation_id required")
	}
	convo, err := dbConversationGet(ctx.AppDB(), pid, convoID)
	if err != nil {
		return nil, err
	}
	if convo == nil || (cid != 0 && convo.ContactID != cid) {
		return nil, errors.New("conversation not found")
	}
	// A caller that asks for a number of activities pages through them itself
	// and gets whole bodies; the default read stays small.
	_, paging := args["activity_limit"]
	fullBodies := boolArg(args, "full_bodies", paging)
	activityLimit := intArg(args, "activity_limit", conversationReadDefault)
	if activityLimit <= 0 {
		activityLimit = conversationReadDefault
	}
	if activityLimit > 500 {
		activityLimit = 500
	}
	activityOffset := max(intArg(args, "activity_offset", 0), 0)
	activities, err := dbConversationActivities(ctx.AppDB(), pid, convoID, activityLimit, activityOffset)
	if err != nil {
		return nil, err
	}
	var activityTotal int
	if err := ctx.AppDB().QueryRow(
		`SELECT COUNT(*) FROM contact_activities
		 WHERE project_id = ? AND conversation_id = ?`,
		pid, convoID,
	).Scan(&activityTotal); err != nil {
		return nil, err
	}
	enrichActivitiesWithMessagingStatus(ctx, pid, activities)
	if !fullBodies {
		for _, act := range activities {
			act.shortenBody(conversationBodyLimit)
		}
	}
	out := map[string]any{
		"conversation":    convo,
		"activities":      activities,
		"activity_total":  activityTotal,
		"activity_limit":  activityLimit,
		"activity_offset": activityOffset,
		"has_more":        activityOffset+len(activities) < activityTotal,
	}
	if activityOffset+len(activities) < activityTotal {
		out["next_activity_offset"] = activityOffset + len(activities)
	}
	return out, nil
}

const (
	conversationReadDefault = 20
	conversationBodyLimit   = 4000
)

// shortenBody cuts a long message at limit characters and says so.
func (a *Activity) shortenBody(limit int) {
	runes := []rune(a.Body)
	if len(runes) <= limit {
		return
	}
	a.BodyTruncated, a.BodyLength = true, len(runes)
	a.Body = string(runes[:limit]) + "…"
}

// ─── Conversation participants + Inbox filters ────────────────────

type conversationParticipant struct {
	Role      string
	Address   string
	ContactID int64
}

func dbConversationParticipantsAdd(db interface {
	Prepare(string) (*sql.Stmt, error)
}, pid string, conversationID int64, channel string, parts []conversationParticipant) error {
	if conversationID == 0 || len(parts) == 0 {
		return nil
	}
	stmt, err := db.Prepare(
		`INSERT OR IGNORE INTO conversation_participants
			(project_id, conversation_id, contact_id, role, channel, address, domain)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
	)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range parts {
		role := strings.ToLower(strings.TrimSpace(p.Role))
		if role != "from" && role != "to" && role != "cc" && role != "bcc" {
			continue
		}
		addr := canonicalParticipantAddress(channel, p.Address)
		if addr == "" {
			continue
		}
		var cid any
		if p.ContactID != 0 {
			cid = p.ContactID
		}
		domain := ""
		if channel == channelEmail {
			domain = domainOf(addr)
		}
		if _, err := stmt.Exec(pid, conversationID, cid, role, channel, addr, domain); err != nil {
			return err
		}
	}
	return nil
}

func canonicalParticipantAddress(channel, addr string) string {
	if channel == channelEmail {
		return canonicalAddress(channelEmail, addr)
	}
	if channel == channelSMS || channel == channelWhatsApp {
		return normaliseChannel("phone", addr)
	}
	return strings.ToLower(strings.TrimSpace(addr))
}

type inboxFilter struct {
	Field string
	Op    string
	Value any
}

func inboxFiltersFromArgs(args map[string]any) ([]inboxFilter, error) {
	var out []inboxFilter
	if raw, ok := args["filters"]; ok {
		items, ok := raw.([]any)
		if !ok {
			return nil, errors.New("filters must be an array")
		}
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, errors.New("filters entries must be objects")
			}
			out = append(out, inboxFilter{
				Field: strings.ToLower(strings.TrimSpace(strFromAny(m["field"]))),
				Op:    strings.ToLower(strings.TrimSpace(strFromAny(m["op"]))),
				Value: m["value"],
			})
		}
	}
	for _, f := range []struct {
		arg   string
		field string
	}{
		{"channel", "channel"},
		{"from", "from"},
		{"to", "to"},
		{"cc", "cc"},
		{"bcc", "bcc"},
		{"tag", "tag"},
		{"priority", "priority"},
	} {
		if v := strings.TrimSpace(strArg(args, f.arg)); v != "" {
			out = append(out, inboxFilter{Field: f.field, Op: "is", Value: v})
		}
	}
	if id := int64Arg(args, "list_id"); id != 0 {
		out = append(out, inboxFilter{Field: "list", Op: "is", Value: id})
	}
	if id := int64Arg(args, "contact_id"); id != 0 {
		out = append(out, inboxFilter{Field: "contact", Op: "is", Value: id})
	}
	return out, nil
}

func buildInboxFilterWhere(filters []inboxFilter) ([]string, []any, error) {
	where := []string{}
	args := []any{}
	for _, f := range filters {
		if f.Field == "" {
			continue
		}
		op := f.Op
		if op == "" {
			op = "is"
		}
		clause, vals, err := buildInboxFilterClause(f.Field, op, f.Value)
		if err != nil {
			return nil, nil, err
		}
		if clause != "" {
			where = append(where, clause)
			args = append(args, vals...)
		}
	}
	return where, args, nil
}

func buildInboxFilterClause(field, op string, value any) (string, []any, error) {
	switch field {
	case "channel":
		negative := op == "is_not" || op == "neq"
		if negative {
			op = "is"
		}
		root, rootArgs, err := scalarInboxClause("cc.channel", op, value)
		if err != nil {
			return "", nil, err
		}
		activity, activityArgs, err := scalarInboxClause("substr(ca.kind,1,instr(ca.kind,'_')-1)", op, value)
		if err != nil {
			return "", nil, err
		}
		clause := "(" + root + ` OR EXISTS (SELECT 1 FROM contact_activities ca WHERE ca.project_id=cc.project_id AND ca.conversation_id=cc.id AND ca.kind IN ('email_received','email_sent','sms_received','sms_sent','whatsapp_received','whatsapp_sent') AND ` + activity + "))"
		if negative {
			clause = "NOT " + clause
		}
		return clause, append(rootArgs, activityArgs...), nil
	case "priority":
		return scalarInboxClause("COALESCE(cc.priority,'normal')", op, value)
	case "contact":
		id := int64FromAny(value)
		if id != 0 {
			return "cc.contact_id = ?", []any{id}, nil
		}
		addr := strings.ToLower(strings.TrimSpace(strFromAny(value)))
		if addr == "" {
			return "", nil, errors.New("contact filter requires id or email")
		}
		return `(LOWER(c.primary_email) = ? OR EXISTS (
				SELECT 1 FROM contact_channels ch
				WHERE ch.project_id = cc.project_id AND ch.contact_id = cc.contact_id
				  AND ch.kind = 'email' AND LOWER(ch.value) = ?
			))`, []any{addr, addr}, nil
	case "list", "list_id":
		id := int64FromAny(value)
		if id == 0 {
			return "", nil, errors.New("list filter requires id")
		}
		return `EXISTS (
			SELECT 1 FROM contact_list_members lm
			WHERE lm.project_id = cc.project_id AND lm.contact_id = cc.contact_id AND lm.list_id = ?
		)`, []any{id}, nil
	case "tag":
		tag := strings.TrimSpace(strFromAny(value))
		if tag == "" {
			return "", nil, errors.New("tag filter requires value")
		}
		return `EXISTS (
			SELECT 1 FROM contact_tags t
			WHERE t.project_id = cc.project_id AND t.contact_id = cc.contact_id AND t.tag_name = ?
		)`, []any{tag}, nil
	case "from", "to", "cc", "bcc":
		return participantInboxClause(field, op, value)
	}
	return "", nil, fmt.Errorf("unsupported inbox filter field %q", field)
}

func scalarInboxClause(col, op string, value any) (string, []any, error) {
	v := strings.ToLower(strings.TrimSpace(strFromAny(value)))
	if v == "" {
		return "", nil, errors.New("filter value required")
	}
	switch op {
	case "is", "eq":
		return col + " = ?", []any{v}, nil
	case "is_not", "neq":
		return col + " <> ?", []any{v}, nil
	case "in":
		vals := stringValuesFromAny(value)
		if len(vals) == 0 {
			return "", nil, errors.New("in op requires values")
		}
		ph := strings.TrimRight(strings.Repeat("?,", len(vals)), ",")
		args := make([]any, 0, len(vals))
		for _, s := range vals {
			args = append(args, strings.ToLower(strings.TrimSpace(s)))
		}
		return col + " IN (" + ph + ")", args, nil
	}
	return "", nil, fmt.Errorf("unsupported op %q for %s", op, col)
}

func participantInboxClause(role, op string, value any) (string, []any, error) {
	if op == "in" {
		vals := stringValuesFromAny(value)
		if len(vals) == 0 {
			return "", nil, errors.New("in op requires values")
		}
		args := []any{role}
		for _, v := range vals {
			args = append(args, participantAddressCandidates(v)...)
		}
		ph := strings.TrimRight(strings.Repeat("?,", len(args)-1), ",")
		return `EXISTS (
			SELECT 1 FROM conversation_participants p
			WHERE p.project_id = cc.project_id AND p.conversation_id = cc.id
			  AND p.role = ? AND p.address IN (` + ph + `)
		)`, args, nil
	}
	raw := strings.TrimSpace(strFromAny(value))
	if raw == "" {
		return "", nil, errors.New("participant filter requires value")
	}
	switch op {
	case "is", "eq":
		vals := participantAddressCandidates(raw)
		ph := strings.TrimRight(strings.Repeat("?,", len(vals)), ",")
		args := append([]any{role}, vals...)
		return `EXISTS (
			SELECT 1 FROM conversation_participants p
			WHERE p.project_id = cc.project_id AND p.conversation_id = cc.id
			  AND p.role = ? AND p.address IN (` + ph + `)
		)`, args, nil
	case "is_not", "neq":
		vals := participantAddressCandidates(raw)
		ph := strings.TrimRight(strings.Repeat("?,", len(vals)), ",")
		args := append([]any{role}, vals...)
		return `NOT EXISTS (
			SELECT 1 FROM conversation_participants p
			WHERE p.project_id = cc.project_id AND p.conversation_id = cc.id
			  AND p.role = ? AND p.address IN (` + ph + `)
		)`, args, nil
	case "contains":
		return `EXISTS (
			SELECT 1 FROM conversation_participants p
			WHERE p.project_id = cc.project_id AND p.conversation_id = cc.id
			  AND p.role = ? AND p.address LIKE ?
		)`, []any{role, "%" + strings.ToLower(raw) + "%"}, nil
	case "domain":
		d := strings.TrimPrefix(strings.ToLower(raw), "@")
		return `EXISTS (
			SELECT 1 FROM conversation_participants p
			WHERE p.project_id = cc.project_id AND p.conversation_id = cc.id
			  AND p.role = ? AND p.domain = ?
		)`, []any{role, d}, nil
	}
	return "", nil, fmt.Errorf("unsupported participant op %q", op)
}

func participantAddressCandidates(raw string) []any {
	seen := map[string]bool{}
	out := []any{}
	for _, v := range []string{
		canonicalParticipantAddress(channelEmail, raw),
		canonicalParticipantAddress(channelSMS, raw),
		strings.ToLower(strings.TrimSpace(raw)),
	} {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func strFromAny(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(v)
	}
}

func stringValuesFromAny(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(strFromAny(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return x
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{x}
	default:
		return nil
	}
}

// ─── Inbox (cross-contact triage queue) ───────────────────────────

type inboxRow struct {
	ID                   int64             `json:"id"`
	ContactID            int64             `json:"contact_id"`
	ContactName          string            `json:"contact_name,omitempty"`
	ContactEmail         string            `json:"contact_email,omitempty"`
	ContactPhone         string            `json:"contact_phone,omitempty"`
	Channel              string            `json:"channel"`
	Channels             []string          `json:"channels"`
	Subject              string            `json:"subject,omitempty"`
	Status               string            `json:"status"`
	Priority             string            `json:"priority"`
	LastActivityAt       string            `json:"last_activity_at"`
	Snippet              string            `json:"snippet,omitempty"`
	Automated            bool              `json:"automated,omitempty"`
	LastMessageAddresses *MessageAddresses `json:"last_message_addresses,omitempty"`
	// Set only on the All projects (scope=global) inbox.
	ProjectID   string `json:"project_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
}

// dbInboxConversations returns conversations across all contacts for the
// triage queue. status="" defaults to 'open'; status="all" returns every
// status. Each row carries the contact summary, a last-message snippet,
// and whether the contact is tagged automated.
func dbInboxConversations(db *sql.DB, pid, status string, limit, offset int, filters []inboxFilter) ([]*inboxRow, int, error) {
	rows, total, err := dbInboxConversationsAcross(db, []string{pid}, status, limit, offset, filters)
	for _, row := range rows {
		row.ProjectID = "" // the project inbox response carries no project per row
	}
	return rows, total, err
}

// dbInboxConversationsAcross runs the inbox query over several projects at
// once: one WHERE project_id IN (...), one sort order, one offset, so paging
// has no duplicates or gaps across projects. Rows carry their project_id.
func dbInboxConversationsAcross(db *sql.DB, pids []string, status string, limit, offset int, filters []inboxFilter) ([]*inboxRow, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	if len(pids) == 0 {
		return []*inboxRow{}, 0, nil
	}
	where := "cc.project_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(pids)), ",") + ") AND c.deleted_at IS NULL"
	args := make([]any, 0, len(pids))
	for _, pid := range pids {
		args = append(args, pid)
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "open":
		where += " AND COALESCE(cc.status,'open') = 'open'"
	case "all":
		// no status filter
	default:
		where += " AND COALESCE(cc.status,'open') = ?"
		args = append(args, strings.ToLower(strings.TrimSpace(status)))
	}
	filterWhere, filterArgs, err := buildInboxFilterWhere(filters)
	if err != nil {
		return nil, 0, err
	}
	for _, clause := range filterWhere {
		where += " AND " + clause
	}
	args = append(args, filterArgs...)
	totalArgs := append([]any{}, args...)
	var total int
	if err := db.QueryRow(
		`SELECT COUNT(*)
		 FROM contact_conversations cc
		 JOIN contacts c ON c.id = cc.contact_id AND c.project_id = cc.project_id
		 WHERE `+where,
		totalArgs...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := db.Query(
		`SELECT cc.id, cc.project_id, cc.contact_id, COALESCE(c.display_name,''), COALESCE(c.primary_email,''), COALESCE(c.primary_phone,''),
				cc.channel, COALESCE(cc.subject,''), COALESCE(cc.status,'open'),
				COALESCE(cc.priority,'normal'), cc.last_activity_at,
				COALESCE((SELECT a.body FROM contact_activities a
						  WHERE a.project_id = cc.project_id AND a.conversation_id = cc.id
						  AND a.kind IN ('email_received','email_sent','email_send_failed','email_test_sent','sms_received','sms_sent','sms_send_failed','sms_test_sent','whatsapp_received','whatsapp_sent','whatsapp_send_failed','whatsapp_test_sent')
						  ORDER BY julianday(a.occurred_at) DESC, a.id DESC LIMIT 1), ''),
				EXISTS (SELECT 1 FROM contact_tags t
						WHERE t.contact_id = cc.contact_id AND t.tag_name = ?),
				COALESCE((SELECT json_object('kind', a.kind, 'source_detail', a.source_detail)
					FROM contact_activities a WHERE a.project_id = cc.project_id AND a.conversation_id = cc.id
					AND a.kind IN ('email_received','email_sent','email_send_failed','email_test_sent','sms_received','sms_sent','sms_send_failed','sms_test_sent','whatsapp_received','whatsapp_sent','whatsapp_send_failed','whatsapp_test_sent')
					ORDER BY julianday(a.occurred_at) DESC, a.id DESC LIMIT 1), ''),
				COALESCE((SELECT GROUP_CONCAT(DISTINCT substr(a.kind,1,instr(a.kind,'_')-1)) FROM contact_activities a WHERE a.project_id=cc.project_id AND a.conversation_id=cc.id AND a.kind IN ('email_received','email_sent','sms_received','sms_sent','whatsapp_received','whatsapp_sent')), '')
		 FROM contact_conversations cc
		 JOIN contacts c ON c.id = cc.contact_id AND c.project_id = cc.project_id
		 WHERE `+where+`
		 ORDER BY julianday(cc.last_activity_at) DESC, cc.id DESC LIMIT ? OFFSET ?`,
		append([]any{tagAutomated}, args...)...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*inboxRow{}
	for rows.Next() {
		r := &inboxRow{}
		var autom int
		var latest, channels string
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.ContactID, &r.ContactName, &r.ContactEmail,
			&r.ContactPhone, &r.Channel, &r.Subject, &r.Status, &r.Priority, &r.LastActivityAt,
			&r.Snippet, &autom, &latest, &channels); err != nil {
			return nil, 0, err
		}
		r.Automated = autom != 0
		r.Channels = []string{r.Channel}
		for _, channel := range strings.Split(channels, ",") {
			if channel != "" && channel != r.Channel {
				r.Channels = append(r.Channels, channel)
			}
		}
		var recorded struct {
			Kind   string `json:"kind"`
			Detail string `json:"source_detail"`
		}
		if json.Unmarshal([]byte(latest), &recorded) == nil {
			r.LastMessageAddresses = messageAddresses(recorded.Kind, recorded.Detail)
		}
		r.Snippet = truncate(r.Snippet, 160)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// toolInbox — cross-contact triage queue. Args: status? (open|all|…),
// limit?. Defaults to open conversations, newest activity first.
func (a *App) toolInbox(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	status := strArg(args, "status")
	limit := intArg(args, "limit", 50)
	offset := intArg(args, "offset", 0)
	filters, err := inboxFiltersFromArgs(args)
	if err != nil {
		return nil, err
	}
	items, total, err := dbInboxConversations(ctx.AppReadDB(), pid, status, limit, offset, filters)
	if err != nil {
		return nil, err
	}
	return map[string]any{"inbox": items, "count": len(items), "total": total, "offset": offset}, nil
}

// ─── Routing rules ────────────────────────────────────────────────

func (a *App) toolRoutingRulesCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	r := &routingRule{
		Name:           strArg(args, "name"),
		MatchRecipient: strArg(args, "match_recipient"),
		MatchSender:    strArg(args, "match_sender"),
		AddTag:         strArg(args, "add_tag"),
		Priority:       intArg(args, "priority", 0),
		Enabled:        true,
	}
	if v, ok := args["enabled"].(bool); ok {
		r.Enabled = v
	}
	if lid := int64Arg(args, "add_list_id"); lid != 0 {
		r.AddListID = &lid
	}
	id, err := dbCreateRoutingRule(ctx.AppDB(), pid, r)
	if err != nil {
		return nil, err
	}
	r.ID = id
	return map[string]any{"rule": r}, nil
}

func (a *App) toolRoutingRulesList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	rules, err := dbListRoutingRules(ctx.AppDB(), pid)
	if err != nil {
		return nil, err
	}
	return map[string]any{"rules": rules, "count": len(rules)}, nil
}

func (a *App) toolRoutingRulesDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	if err := dbDeleteRoutingRule(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "id": id}, nil
}

// ─── Inbound webhook ──────────────────────────────────────────────

// inboundPayload mirrors what messaging.dispatchInbound POSTs to us.
// Field names match messaging/main.go:2466-2483.
type inboundPayload struct {
	MessageID          int64                 `json:"message_id"`
	Channel            string                `json:"channel"`
	From               string                `json:"from"`
	To                 []string              `json:"to"`
	CC                 []string              `json:"cc"`
	Subject            string                `json:"subject"`
	BodyText           string                `json:"body_text"`
	BodyHTML           string                `json:"body_html"`
	MessageIDHeader    string                `json:"message_id_header"`
	InReplyTo          string                `json:"in_reply_to"`
	References         []string              `json:"references"`
	Headers            map[string]any        `json:"headers"`
	ReceivedAt         string                `json:"received_at"`
	RouteStatus        string                `json:"route_status"`
	EnvelopeRecipients []string              `json:"envelope_recipients"`
	MatchedRecipient   string                `json:"matched_recipient"`
	MatchedPattern     string                `json:"matched_pattern"`
	ToSubaddress       string                `json:"to_subaddress"`
	Attachments        []messagingAttachment `json:"attachments"`
}

func (a *App) handleInbound(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body inboundPayload
	if err := decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "json: "+err.Error())
		return
	}
	if body.Channel == "" || body.From == "" {
		httpErr(w, http.StatusBadRequest, "channel and from required")
		return
	}
	out, err := ingestInbound(globalCtx, pid, body)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) toolMessagingInboundReceive(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	body := inboundPayload{
		MessageID:          int64Arg(args, "message_id"),
		Channel:            strArg(args, "channel"),
		From:               strArg(args, "from"),
		To:                 stringSliceArg(args, "to"),
		CC:                 stringSliceArg(args, "cc"),
		Subject:            strArg(args, "subject"),
		BodyText:           strArg(args, "body_text"),
		BodyHTML:           strArg(args, "body_html"),
		MessageIDHeader:    strArg(args, "message_id_header"),
		InReplyTo:          strArg(args, "in_reply_to"),
		References:         stringSliceArg(args, "references"),
		ReceivedAt:         strArg(args, "received_at"),
		RouteStatus:        strArg(args, "route_status"),
		EnvelopeRecipients: stringSliceArg(args, "envelope_recipients"),
		MatchedRecipient:   strArg(args, "matched_recipient"),
		MatchedPattern:     strArg(args, "matched_pattern"),
		ToSubaddress:       strArg(args, "to_subaddress"),
	}
	if headers, ok := args["headers"].(map[string]any); ok {
		body.Headers = headers
	} else {
		body.Headers = map[string]any{}
	}
	attachments, err := messagingAttachmentsFromAny(args["attachments"])
	if err != nil {
		return nil, err
	}
	body.Attachments = attachments
	if body.Channel == "" || body.From == "" {
		return nil, errors.New("channel and from required")
	}
	return ingestInbound(ctx, pid, body)
}

func stringSliceArg(args map[string]any, key string) []string {
	switch v := args[key].(type) {
	case []string:
		return append([]string{}, v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s := strings.TrimSpace(anyString(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{strings.TrimSpace(v)}
	default:
		return nil
	}
}

func resolveInboundConversation(db *sql.DB, pid string, contactID int64, p inboundPayload) (int64, bool, error) {
	if p.Channel == channelSMS || p.Channel == channelWhatsApp {
		existing, err := dbConversationForChannel(db, pid, contactID, p.Channel)
		if err != nil {
			return 0, false, err
		}
		if existing != nil {
			return existing.ID, false, nil
		}
		tx, err := db.Begin()
		if err != nil {
			return 0, false, err
		}
		now := p.ReceivedAt
		if now == "" {
			now = time.Now().UTC().Format(time.RFC3339)
		}
		id, err := dbConversationCreate(tx, pid, contactID, p.Channel, "", "", now)
		if err != nil {
			tx.Rollback()
			// The partial unique index serializes concurrent first messages for
			// persistent SMS/WhatsApp conversations. Re-read the winner.
			if existing, lookupErr := dbConversationForChannel(db, pid, contactID, p.Channel); lookupErr == nil && existing != nil {
				return existing.ID, false, nil
			}
			return 0, false, err
		}
		if err := tx.Commit(); err != nil {
			return 0, false, err
		}
		return id, true, nil
	}

	// email — chain match by In-Reply-To then References.
	if p.InReplyTo != "" {
		if id, err := dbConversationByActivityMsgID(db, pid, contactID, p.InReplyTo); err == nil && id != 0 {
			return id, false, nil
		}
		if c, err := dbConversationByRootMsgID(db, pid, p.InReplyTo); err == nil && c != nil && c.ContactID == contactID {
			return c.ID, false, nil
		}
	}
	for _, ref := range p.References {
		if c, err := dbConversationByRootMsgID(db, pid, ref); err == nil && c != nil && c.ContactID == contactID {
			return c.ID, false, nil
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, false, err
	}
	now := p.ReceivedAt
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	id, err := dbConversationCreate(tx, pid, contactID, channelEmail, p.Subject, p.MessageIDHeader, now)
	if err != nil {
		tx.Rollback()
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// matchInboundContact returns the contact matched on exact address
// (primary_* or contact_channels), or nil + a list of fuzzy-candidate
// contact ids the operator should review for merge. Fuzzy matching is
// email-only for v0.1: domain match, then domain+name overlap when the
// inbound carries a display name.
func matchInboundContact(db *sql.DB, pid, channel, from string) (*Contact, []int64, error) {
	if c, _ := dbGetByPrimary(db, pid, contactChannelKindFor(channel), from); c != nil {
		return c, nil, nil
	}
	row := db.QueryRow(
		`SELECT contact_id FROM contact_channels
		 WHERE project_id = ? AND kind = ? AND value = ? LIMIT 1`,
		pid, contactChannelKindFor(channel), from,
	)
	var cid int64
	if err := row.Scan(&cid); err == nil && cid != 0 {
		c, err := dbGetByID(db, pid, cid)
		return c, nil, err
	}

	if channel != channelEmail {
		return nil, nil, nil
	}
	domain := domainOf(from)
	if domain == "" || publicMailDomain(domain) {
		return nil, nil, nil // sharing gmail.com says nothing about who someone is
	}
	rows, err := db.Query(
		`SELECT id FROM contacts
		 WHERE project_id = ? AND deleted_at IS NULL
		   AND (status IS NULL OR status = 'active')
		   AND (
				LOWER(primary_email) LIKE ?
				OR LOWER(COALESCE(company,'')) = ?
		   )
		 LIMIT 20`,
		pid, "%@"+domain, domain,
	)
	if err != nil {
		return nil, nil, nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			out = append(out, id)
		}
	}
	return nil, out, nil
}

// ─── Channel + format helpers ─────────────────────────────────────

func sentKindForChannel(channel string) string {
	switch channel {
	case channelEmail:
		return ActivityKindEmailSent
	case channelSMS:
		return ActivityKindSMSSent
	case channelWhatsApp:
		return ActivityKindWhatsAppSent
	}
	return ""
}
func receivedKindForChannel(channel string) string {
	switch channel {
	case channelEmail:
		return ActivityKindEmailReceived
	case channelSMS:
		return ActivityKindSMSReceived
	case channelWhatsApp:
		return ActivityKindWhatsAppReceived
	}
	return ""
}
func failedKindForChannel(channel string) string {
	switch channel {
	case channelEmail:
		return ActivityKindEmailSendFailed
	case channelSMS:
		return ActivityKindSMSSendFailed
	case channelWhatsApp:
		return ActivityKindWhatsAppSendFailed
	}
	return ""
}
func testSentKindForChannel(channel string) string {
	switch channel {
	case channelEmail:
		return ActivityKindEmailTestSent
	case channelSMS:
		return ActivityKindSMSTestSent
	case channelWhatsApp:
		return ActivityKindWhatsAppTestSent
	}
	return ""
}

func contactChannelKindFor(channel string) string {
	switch channel {
	case channelEmail:
		return "email"
	case channelSMS, channelWhatsApp:
		return "phone"
	}
	return ""
}

func defaultSenderForChannel(ctx *sdk.AppCtx, channel string) string {
	if ctx == nil {
		return ""
	}
	cfg := ctx.Config()
	switch channel {
	case channelEmail:
		return strings.TrimSpace(cfg.Get("default_sender_email"))
	case channelSMS, channelWhatsApp:
		return strings.TrimSpace(cfg.Get("default_sender_phone"))
	}
	return ""
}

func canonicalAddress(channel, addr string) string {
	addr = strings.TrimSpace(addr)
	if channel == channelEmail {
		if a, err := mail.ParseAddress(addr); err == nil {
			return strings.ToLower(a.Address)
		}
		return strings.ToLower(addr)
	}
	return addr
}

func domainOf(email string) string {
	i := strings.LastIndexByte(email, '@')
	if i < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(email[i+1:]))
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// ─── HTTP wrappers (panel surface) ────────────────────────────────

// pathSegmentAfter returns the n-th segment of r.URL.Path under
// /contacts/. e.g. /contacts/42/messages → segmentAt(1)="messages".
func contactsPathParts(r *http.Request) []string {
	rest := strings.TrimPrefix(r.URL.Path, "/contacts/")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, "/")
}

func (a *App) handleHTTPSendMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	parts := contactsPathParts(r)
	if len(parts) < 1 || parts[0] == "" {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	args, err := mustReadJSONArgsLimit(w, r, maxMessageJSONBodyBytes)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	args["id"] = parts[0]
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolSendMessage(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	parts := contactsPathParts(r)
	if len(parts) < 1 || parts[0] == "" {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	args, err := mustReadJSONArgsLimit(w, r, maxMessageJSONBodyBytes)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	args["id"] = parts[0]
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolReply(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPMessagingSenders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	args := map[string]any{
		"_project_id":   pid,
		"verified_only": true,
	}
	if channel := strings.TrimSpace(r.URL.Query().Get("channel")); channel != "" {
		args["channel"] = channel
	}
	var out map[string]any
	if err := callMessagingTool(globalCtx, "senders_list", args, &out); err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPMessagingTemplates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	args := map[string]any{
		"_project_id": pid,
		"limit":       200,
	}
	if channel := strings.TrimSpace(r.URL.Query().Get("channel")); channel != "" {
		args["channel"] = channel
	}
	var out map[string]any
	if err := callMessagingTool(globalCtx, "template_list", args, &out); err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPMessagingWhatsAppSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	from, err := whatsAppAddress("from", r.URL.Query().Get("from"))
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	to, err := whatsAppAddress("to", r.URL.Query().Get("to"))
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Same implementation the MCP tool uses. This used to be a private
	// copy of the lookup, which meant address-matching bugs had to be
	// fixed twice and drifted in between.
	res, err := a.checkWhatsAppSession(globalCtx, pid, from, to)
	if err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpJSON(w, res)
}

func cleanMessagingAddress(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ":"); i > 0 {
		prefix := strings.ToLower(strings.TrimSpace(s[:i]))
		if prefix == "mailto" || prefix == "sms" || prefix == "whatsapp" || prefix == "tel" {
			s = strings.TrimSpace(s[i+1:])
		}
	}
	if strings.Contains(s, "@") {
		return strings.ToLower(s)
	}
	return s
}

// looksLikeE164 reports whether s is a plain E.164 phone number: a
// leading '+', a non-zero country digit, then digits only. Mirrors
// the bound Messaging app's own check (looksLikeE164 there) so CRM
// rejects exactly what Messaging would reject, one hop earlier and
// with an error that names the expected format.
func looksLikeE164(s string) bool {
	if len(s) < 8 || len(s) > 16 || s[0] != '+' {
		return false
	}
	if s[1] < '1' || s[1] > '9' {
		return false
	}
	for i := 2; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// whatsAppAddress canonicalises a caller-supplied WhatsApp address and
// enforces E.164 shape. Without the shape check a non-phone value like
// "banana" flows into a message lookup that can only come back empty,
// which the session check then reports as active:false — a wrong
// answer dressed up as a legitimate one. Callers get a named error
// instead.
func whatsAppAddress(field, raw string) (string, error) {
	if cleanMessagingAddress(raw) == "" {
		return "", fmt.Errorf("%s required", field)
	}
	addr := waCompareAddress(raw)
	if !looksLikeE164(addr) {
		return "", fmt.Errorf("invalid %s %q (expected E.164, e.g. +15551234567)", field, raw)
	}
	return addr, nil
}

// waCompareAddress reduces a WhatsApp address to its canonical E.164
// form for comparison. cleanMessagingAddress alone only trims and
// strips a scheme prefix, so a valid number in a different notation
// ("+1 555-123-4567") would not compare equal to the stored plain
// form ("+15551234567"). Routing through canonicalParticipantAddress
// drops the separators the same way contact channels are stored.
func waCompareAddress(s string) string {
	return canonicalParticipantAddress(channelWhatsApp, cleanMessagingAddress(s))
}

func (a *App) handleHTTPListConversations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	parts := contactsPathParts(r)
	if len(parts) < 1 || parts[0] == "" {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	args := map[string]any{"id": parts[0]}
	if ch := r.URL.Query().Get("channel"); ch != "" {
		args["channel"] = ch
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		args["limit"] = l
	}
	for _, k := range []string{"channel", "from", "to", "cc", "bcc", "tag", "priority"} {
		if v := r.URL.Query().Get(k); v != "" {
			args[k] = v
		}
	}
	if v := r.URL.Query().Get("list_id"); v != "" {
		args["list_id"] = v
	}
	if v := r.URL.Query().Get("contact_id"); v != "" {
		args["contact_id"] = v
	}
	if raw := r.URL.Query().Get("filters"); raw != "" {
		var filters []any
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			httpErr(w, http.StatusBadRequest, "filters must be a JSON array: "+err.Error())
			return
		}
		args["filters"] = filters
	}
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolListConversations(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPGetConversation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	parts := contactsPathParts(r)
	// /contacts/<id>/conversations/<cid>
	if len(parts) < 3 || parts[0] == "" || parts[2] == "" {
		httpErr(w, http.StatusBadRequest, "id and conversation_id required")
		return
	}
	// The panel shows whole messages and pages through them itself.
	args := map[string]any{"id": parts[0], "conversation_id": parts[2], "activity_limit": 200}
	if value := r.URL.Query().Get("activity_limit"); value != "" {
		args["activity_limit"] = value
	}
	if value := r.URL.Query().Get("activity_offset"); value != "" {
		args["activity_offset"] = value
	}
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolGetConversation(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

// handleHTTPSetConversationStatus handles
// POST /contacts/<id>/conversations/<cid>/status  body: {status?, priority?}
func (a *App) handleHTTPSetConversationStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	parts := contactsPathParts(r)
	// /contacts/<id>/conversations/<cid>/status
	if len(parts) < 4 || parts[0] == "" || parts[2] == "" {
		httpErr(w, http.StatusBadRequest, "id and conversation_id required")
		return
	}
	args, err := mustReadJSONArgs(w, r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	args["id"] = parts[0]
	args["conversation_id"] = parts[2]
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolSetConversationStatus(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

// handleHTTPInbox — GET /inbox?status=&limit=&offset=&filters= → cross-contact triage queue.
func (a *App) handleHTTPInbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" && scope != "global" {
		httpErr(w, http.StatusBadRequest, "scope must be global when provided")
		return
	}
	args := map[string]any{}
	if s := r.URL.Query().Get("status"); s != "" {
		args["status"] = s
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil {
			httpErr(w, http.StatusBadRequest, "invalid limit")
			return
		}
		args["limit"] = n
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		n, err := strconv.Atoi(o)
		if err != nil {
			httpErr(w, http.StatusBadRequest, "invalid offset")
			return
		}
		args["offset"] = n
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("filters")); raw != "" {
		var filters []any
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid filters JSON: "+err.Error())
			return
		}
		args["filters"] = filters
	}
	if scope == "global" {
		a.handleHTTPGlobalInbox(w, r, args)
		return
	}
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolInbox(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

type inboxProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// inboxRequestUser is the signed-in user the platform proxy stamped on the
// request; 0 when there is none.
func inboxRequestUser(r *http.Request) int64 {
	raw := strings.TrimSpace(r.Header.Get("X-User-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("X-Apteva-User-ID"))
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

// Delegated application users carry issuer markers the platform signs.
func inboxRequestDelegated(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-App")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-Install-ID")) != ""
}

// handleHTTPGlobalInbox is the All projects Home view of the inbox: the same
// rows across every project the platform lists for this install, in one
// query. The project set always comes from the platform, never the browser;
// a selected project_id must be in it. Actions stay project-scoped.
func (a *App) handleHTTPGlobalInbox(w http.ResponseWriter, r *http.Request, args map[string]any) {
	scope, ok := resolveGlobalProjects(w, r)
	if !ok {
		return
	}
	filters, err := inboxFiltersFromArgs(args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	offset := intArg(args, "offset", 0)
	items, total, err := dbInboxConversationsAcross(scope.ctx.AppReadDB(), scope.ids, strArg(args, "status"), intArg(args, "limit", 50), offset, filters)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, item := range items {
		item.ProjectName = scope.names[item.ProjectID]
	}
	httpJSON(w, map[string]any{
		"inbox": items, "count": len(items), "total": total, "offset": offset,
		"projects": scope.list, "selected_project_id": scope.selected,
	})
}

// globalProjects is the project set an All projects (scope=global) request
// may read: the projects the platform lists for this install, narrowed to the
// selected project_id when one is given.
type globalProjects struct {
	ctx      *sdk.AppCtx
	ids      []string
	names    map[string]string
	list     []inboxProject
	selected string
}

// resolveGlobalProjects applies the All projects rules shared by the global
// inbox and stats: delegated application users 403, no user 401, projects
// only from PlatformAPI().ListProjects() with the viewer's session, and a
// selected project_id outside that list 403. It writes the error itself.
func resolveGlobalProjects(w http.ResponseWriter, r *http.Request) (*globalProjects, bool) {
	if inboxRequestDelegated(r) {
		httpErr(w, http.StatusForbidden, "All projects views are unavailable to delegated application users")
		return nil, false
	}
	if inboxRequestUser(r) <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return nil, false
	}
	ctx := globalCtx.WithUserSession(r)
	if ctx == nil || ctx.PlatformAPI() == nil {
		httpErr(w, http.StatusServiceUnavailable, "platform unavailable")
		return nil, false
	}
	projects, err := ctx.PlatformAPI().ListProjects()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "unable to list projects")
		return nil, false
	}
	out := &globalProjects{ctx: ctx, names: map[string]string{}, ids: []string{}, list: []inboxProject{}}
	for _, project := range projects {
		id := strings.TrimSpace(project.ID)
		if id == "" {
			continue
		}
		if _, seen := out.names[id]; seen {
			continue
		}
		out.names[id] = project.Name
		out.ids = append(out.ids, id)
		out.list = append(out.list, inboxProject{ID: id, Name: project.Name})
	}
	out.selected = strings.TrimSpace(r.URL.Query().Get("project_id"))
	if out.selected != "" {
		if _, ok := out.names[out.selected]; !ok {
			httpErr(w, http.StatusForbidden, "project is not visible to this user")
			return nil, false
		}
		out.ids = []string{out.selected}
	}
	return out, true
}

// handleHTTPRoutingRules — GET /routing-rules (list) / POST (create).
func (a *App) handleHTTPRoutingRules(w http.ResponseWriter, r *http.Request) {
	pid, _ := resolveProjectFromRequest(r)
	switch r.Method {
	case http.MethodGet:
		args := map[string]any{}
		if pid != "" {
			args["_project_id"] = pid
		}
		out, err := a.toolRoutingRulesList(globalCtx, args)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, out)
	case http.MethodPost:
		args, err := mustReadJSONArgs(w, r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		if pid != "" {
			args["_project_id"] = pid
		}
		out, err := a.toolRoutingRulesCreate(globalCtx, args)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, out)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

// handleHTTPRoutingRuleItem — DELETE /routing-rules/<id>.
func (a *App) handleHTTPRoutingRuleItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		httpErr(w, http.StatusMethodNotAllowed, "DELETE only")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/routing-rules/")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	args := map[string]any{"id": id}
	if pid, _ := resolveProjectFromRequest(r); pid != "" {
		args["_project_id"] = pid
	}
	out, err := a.toolRoutingRulesDelete(globalCtx, args)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func mustReadJSONArgs(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	return mustReadJSONArgsLimit(w, r, maxJSONBodyBytes)
}

func mustReadJSONArgsLimit(w http.ResponseWriter, r *http.Request, limit int64) (map[string]any, error) {
	out := map[string]any{}
	if err := decodeJSONBodyLimit(w, r, &out, limit); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// replyRoute reads immutable message-level addressing, with a legacy participant fallback.
func replyRoute(db *sql.DB, pid string, cid, convoID int64, transport string, activityIDs ...int64) (string, string, error) {
	activityID := int64(0)
	if len(activityIDs) > 0 {
		activityID = activityIDs[0]
	}

	activity, err := dbReplyActivity(db, pid, cid, convoID, transport, activityID)
	if err != nil {
		return "", "", err
	}
	if activity == nil {
		return "", "", nil
	}
	original := strings.TrimSuffix(activity.Kind, "_received")
	if err := validateReplyTransport(original, transport); err != nil {
		return "", "", err
	}
	var detail map[string]any
	if err = json.Unmarshal([]byte(activity.SourceDetail), &detail); err != nil {
		return "", "", err
	}
	to := anyString(detail["reply_to"])
	if to == "" {
		to = anyString(detail["from"])
	}
	if to == "" {
		err = db.QueryRow(`SELECT address FROM conversation_participants WHERE project_id=? AND conversation_id=? AND channel=? AND role='from' AND contact_id=? ORDER BY id DESC LIMIT 1`, pid, convoID, original, cid).Scan(&to)
		if err != nil && err != sql.ErrNoRows {
			return "", "", err
		}
	}
	from := anyString(detail["receiving_identity"])
	if from == "" {
		if recipients, ok := detail["to"].([]any); ok && len(recipients) == 1 {
			from = anyString(recipients[0])
		}
	}
	if original != transport {
		// Preserve the exact remote phone; do not reuse a WhatsApp-only
		// sender as an SMS sender. The caller must choose an eligible sender.
		from = ""
	}
	to = canonicalParticipantAddress(transport, to)
	if phoneTransport(transport) && !looksLikeE164(to) {
		return "", "", errors.New("inbound reply phone is missing or invalid; refusing to switch to another contact address")
	}
	return to, canonicalParticipantAddress(transport, from), nil
}

func (a *App) handleHTTPMessagingRoutes(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodGet {
		var out map[string]any
		err = callMessagingTool(globalCtx.WithProject(pid), "inbound_route_list", map[string]any{"_project_id": pid}, &out)
		if err != nil {
			httpErr(w, 502, err.Error())
			return
		}
		httpJSON(w, out)
		return
	}
	if r.Method != http.MethodPost {
		httpErr(w, 405, "GET or POST only")
		return
	}
	var body map[string]any
	if err = decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	channel := strArg(body, "channel")
	if channel != "email" && channel != "sms" && channel != "whatsapp" {
		httpErr(w, 400, "invalid channel")
		return
	}
	var out map[string]any
	err = callMessagingTool(globalCtx.WithProject(pid), "inbound_route_set", map[string]any{"_project_id": pid, "channel": channel, "pattern": "*", "target_app": "crm", "target_route": "messaging_inbound_receive", "priority": 0}, &out)
	if err != nil {
		httpErr(w, 502, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPReplyRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, 405, "GET only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	cid, _ := strconv.ParseInt(r.URL.Query().Get("contact_id"), 10, 64)
	convoID, _ := strconv.ParseInt(r.URL.Query().Get("conversation_id"), 10, 64)
	activityID, _ := strconv.ParseInt(r.URL.Query().Get("activity_id"), 10, 64)
	convo, err := dbConversationGet(globalCtx.AppDB(), pid, convoID)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if convo == nil || convo.ContactID != cid {
		httpErr(w, 404, "conversation not found")
		return
	}
	channel := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("channel")))
	if channel == "" {
		channel = convo.Channel
	}
	if err := validateReplyTransport(convo.Channel, channel); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	to, from, err := replyRoute(globalCtx.AppDB(), pid, cid, convoID, channel, activityID)
	if r.URL.Query().Get("mode") == "message" {
		if channel != convo.Channel {
			httpErr(w, 400, "follow-up must use the conversation channel")
			return
		}
		to, from, err = messageDraftRoute(globalCtx.AppDB(), pid, cid, convoID, channel, "")
	}
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	httpJSON(w, map[string]any{"to": to, "from": from, "channel": channel})
}
