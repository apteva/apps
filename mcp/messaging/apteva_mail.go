package main

// Apteva Mail provider: email on an Apteva-hosted <name>.apteva.dev domain
// through the customer's apteva-mail connection. Like Gmail, everything goes
// through ExecuteIntegrationTool; no SES, S3, SNS or DNS step runs here.
// Sending calls send_email; receiving polls list_messages with an after_id
// cursor (apteva-mail-sync worker) and imports each message with get_message.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const aptevaMailSlug = "apteva-mail"

// aptevaMailPageLimit bounds one list_messages page; aptevaMailMaxPages bounds
// one tick so a large backlog is drained over several ticks.
const (
	aptevaMailPageLimit = 50
	aptevaMailMaxPages  = 20
)

type aptevaMailAPIError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func aptevaMailErrorBody(res *sdk.ExecuteResult) (code, message string) {
	if res == nil || len(res.Data) == 0 {
		return "", ""
	}
	var body aptevaMailAPIError
	if json.Unmarshal(res.Data, &body) == nil {
		return body.Error.Code, body.Error.Message
	}
	return "", ""
}

// aptevaMailCall runs one tool and turns a non-2xx answer into an error that
// names the API's own message.
func aptevaMailCall(ctx *sdk.AppCtx, connectionID int64, tool string, input map[string]any, out any) (*sdk.ExecuteResult, error) {
	res, err := ctx.PlatformAPI().ExecuteIntegrationTool(connectionID, tool, input)
	if err != nil {
		return nil, err
	}
	if res == nil || !res.Success {
		code, message := aptevaMailErrorBody(res)
		status := 0
		if res != nil {
			status = res.Status
		}
		if message == "" {
			message = truncateResData(res)
		}
		return res, fmt.Errorf("Apteva Mail %s: %d %s %s", tool, status, code, message)
	}
	if out != nil {
		if err := json.Unmarshal(res.Data, out); err != nil {
			return res, fmt.Errorf("Apteva Mail %s: decode response: %w", tool, err)
		}
	}
	return res, nil
}

// aptevaMailDomain returns the connection's mail domain from get_domain.
func aptevaMailDomain(ctx *sdk.AppCtx, connectionID int64) (string, error) {
	var out struct {
		Domain string `json:"domain"`
	}
	if _, err := aptevaMailCall(ctx, connectionID, "get_domain", map[string]any{}, &out); err != nil {
		return "", err
	}
	domain := strings.ToLower(strings.TrimSpace(out.Domain))
	if domain == "" || strings.Contains(domain, "@") {
		return "", errors.New("Apteva Mail get_domain returned no domain")
	}
	return domain, nil
}

// aptevaMailOnDomain reports whether address is the domain itself or an
// address directly on it. Subdomains are other accounts' domains.
func aptevaMailOnDomain(address, domain string) bool {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == domain {
		return true
	}
	return strings.Contains(address, "@") && parentDomainOf(address) == domain
}

// ─── Senders ───────────────────────────────────────────────────────────

func (a *App) sendersCreateAptevaMail(ctx *sdk.AppCtx, pid string, connectionID int64, kind, address string, req sendersCreateReq, resp *sendersCreateResp) (*sendersCreateResp, error) {
	domain, err := aptevaMailDomain(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	if !aptevaMailOnDomain(address, domain) {
		return nil, fmt.Errorf("Apteva Mail can only use %s or addresses on it, not %s", domain, address)
	}
	// One project owns an account's mail: ownership of inbound messages
	// would otherwise be ambiguous and quarantined.
	var other string
	err = ctx.AppDB().QueryRow(`SELECT project_id FROM (
		SELECT project_id FROM senders WHERE channel='email' AND address=? AND deleted_at IS NULL
		UNION SELECT project_id FROM identities WHERE kind='email_domain' AND address=? AND deleted_at IS NULL
	) WHERE project_id<>? LIMIT 1`, address, address, pid).Scan(&other)
	if err == nil {
		return nil, fmt.Errorf("%s is already registered to another project", address)
	} else if err != sql.ErrNoRows {
		return nil, err
	}
	// Place the inbound cursor now, not on the first sync tick: mail that
	// arrives in between would otherwise be skipped.
	if err := aptevaMailStartCursor(ctx, pid, connectionID); err != nil {
		return nil, fmt.Errorf("start Apteva Mail inbox cursor: %w", err)
	}
	if kind == "domain" {
		if _, err := dbUpsertIdentity(ctx.AppDB(), &identityUpsert{
			ProjectID: pid, Kind: "email_domain", Address: domain,
			Provider: aptevaMailSlug, ProviderConnectionID: connectionID, ProviderIdentityID: domain,
			Verified: true, VerificationStatus: "verified", DkimStatus: "SUCCESS",
			InboundBootstrapped: true, MarkSyncedNow: true,
		}); err != nil {
			return nil, err
		}
		resp.Pending = false
		resp.NextStep = fmt.Sprintf("Apteva Mail domain %s registered; send from any address on it", domain)
		resp.Steps = append(resp.Steps, bootstrapStep{Step: "apteva_mail_domain", OK: true})
		return resp, nil
	}
	if _, err := dbUpsertSender(ctx.AppDB(), &senderUpsert{
		ProjectID: pid, Channel: "email", Address: address, Kind: "email_mailbox",
		DisplayName: req.DisplayName, Provider: aptevaMailSlug, ProviderConnectionID: connectionID,
		ProviderIdentityID: address, Verified: true, VerificationStatus: "verified",
		SendingEnabled: true, InboundBootstrapped: true, MarkSyncedNow: true,
	}); err != nil {
		return nil, err
	}
	resp.Pending = false
	resp.NextStep = "Apteva Mail address registered; ready to send and receive"
	resp.Steps = append(resp.Steps, bootstrapStep{Step: "apteva_mail_address", OK: true})
	return resp, nil
}

// refreshAptevaMailSenders disables local rows that are no longer on the
// connection's domain. A failed get_domain keeps the cached state.
func (a *App) refreshAptevaMailSenders(ctx *sdk.AppCtx, pid string, connectionID int64) error {
	var tracked int
	if err := ctx.AppDB().QueryRow(`SELECT count(*) FROM (
		SELECT id FROM senders WHERE project_id=? AND provider=? AND provider_connection_id=? AND deleted_at IS NULL
		UNION ALL SELECT id FROM identities WHERE project_id=? AND provider=? AND provider_connection_id=? AND deleted_at IS NULL)`,
		pid, aptevaMailSlug, connectionID, pid, aptevaMailSlug, connectionID).Scan(&tracked); err != nil || tracked == 0 {
		return err
	}
	domain, err := aptevaMailDomain(ctx, connectionID)
	if err != nil {
		return err
	}
	rows, err := dbListSenders(ctx.AppDB(), pid, "email", false)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Provider != aptevaMailSlug || row.ProviderConnectionID != connectionID {
			continue
		}
		if aptevaMailOnDomain(row.Address, domain) {
			_, err = ctx.AppDB().Exec(`UPDATE senders SET verified=1,sending_enabled=1,verification_status='verified',last_sync_error='',last_synced_at=CURRENT_TIMESTAMP WHERE id=?`, row.ID)
		} else {
			_, err = ctx.AppDB().Exec(`UPDATE senders SET verified=0,sending_enabled=0,verification_status='missing',last_sync_error=?,last_synced_at=CURRENT_TIMESTAMP WHERE id=?`,
				fmt.Sprintf("not on the Apteva Mail domain %s", domain), row.ID)
		}
		if err != nil {
			return err
		}
	}
	_, err = ctx.AppDB().Exec(`UPDATE identities SET verified=CASE WHEN address=? THEN 1 ELSE 0 END,
		verification_status=CASE WHEN address=? THEN 'verified' ELSE 'missing' END,
		last_synced_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND provider=? AND provider_connection_id=? AND deleted_at IS NULL`,
		domain, domain, pid, aptevaMailSlug, connectionID)
	return err
}

// aptevaMailDomainIdentity finds a registered Apteva Mail domain covering an
// address, so any mailbox on a registered domain can send without its own row.
func aptevaMailDomainIdentity(db *sql.DB, pid, address string) (*identityRow, error) {
	domain := parentDomainOf(strings.ToLower(strings.TrimSpace(address)))
	if domain == "" {
		return nil, nil
	}
	identity, err := dbFindIdentity(db, pid, "email_domain", domain)
	if err != nil || identity == nil || identity.DeletedAt != nil || identity.Provider != aptevaMailSlug || !identity.Verified {
		return nil, err
	}
	return identity, nil
}

// ─── Sending ───────────────────────────────────────────────────────────

var errAptevaMailAttachments = errors.New("Apteva Mail cannot send attachments yet; remove them or use another email provider")

type aptevaMailSent struct {
	Message struct {
		ID              any    `json:"id"`
		Status          string `json:"status"`
		MessageIDHeader string `json:"message_id_header"`
	} `json:"message"`
}

func aptevaMailIdempotencyKey(in providerSendInput) string {
	return fmt.Sprintf("messaging-%s-%d", in.ProjectID, in.MessageID)
}

func sendViaAptevaMail(ctx *sdk.AppCtx, connectionID int64, in providerSendInput) (string, string, error) {
	if len(in.Attachments) > 0 {
		return "", "", errAptevaMailAttachments
	}
	from, fromName := in.From, ""
	if parsed, err := mail.ParseAddress(in.From); err == nil {
		from, fromName = parsed.Address, parsed.Name
	}
	payload := map[string]any{
		"from":            strings.ToLower(from),
		"to":              in.To,
		"subject":         in.Subject,
		"idempotency_key": aptevaMailIdempotencyKey(in),
	}
	if fromName != "" {
		payload["from_name"] = fromName
	}
	if len(in.CC) > 0 {
		payload["cc"] = in.CC
	}
	if len(in.BCC) > 0 {
		payload["bcc"] = in.BCC
	}
	if in.BodyText != "" {
		payload["text"] = in.BodyText
	}
	if in.BodyHTML != "" {
		payload["html"] = in.BodyHTML
	}
	if in.ReplyTo != "" {
		payload["reply_to"] = in.ReplyTo
	}
	if in.InReplyTo != "" {
		payload["in_reply_to"] = in.InReplyTo
	}
	if len(in.References) > 0 {
		payload["references"] = strings.Join(in.References, " ")
	}
	res, err := ctx.PlatformAPI().ExecuteIntegrationTool(connectionID, "send_email", payload)
	if err != nil {
		// Unknown whether it went out; a retry with the same key sends once.
		return "", "", &ambiguousSendError{cause: err}
	}
	if res == nil || !res.Success {
		return "", "", aptevaMailSendError(res)
	}
	var out aptevaMailSent
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return "", "", &ambiguousSendError{cause: fmt.Errorf("Apteva Mail accepted send but its answer could not be read: %w", err)}
	}
	id := aptevaMailID(out.Message.ID)
	if id == "" {
		return "", "", &ambiguousSendError{cause: errors.New("Apteva Mail accepted send but returned no message id")}
	}
	if header := strings.TrimSpace(out.Message.MessageIDHeader); header != "" && in.MessageID > 0 {
		if _, err := ctx.AppDB().Exec(`UPDATE messages SET message_id_header=? WHERE id=? AND project_id=?`, header, in.MessageID, in.ProjectID); err != nil {
			ctx.Logger().Warn("apteva-mail: store message_id_header", "id", in.MessageID, "err", err)
		}
	}
	return id, "", nil
}

// aptevaMailSendError classifies a non-2xx send answer.
func aptevaMailSendError(res *sdk.ExecuteResult) error {
	status := 0
	if res != nil {
		status = res.Status
	}
	code, message := aptevaMailErrorBody(res)
	switch {
	case status == 429 || code == "included_exhausted":
		return errors.New("Apteva Mail allowance used up for this period")
	case status == 502 && code == "delivery_failed":
		// Not sent and not counted: a new send is safe.
		return fmt.Errorf("Apteva Mail could not deliver the message: %s", nonEmpty(message, "delivery failed"))
	case status >= 500 || status == 0:
		return &ambiguousSendError{cause: fmt.Errorf("Apteva Mail %d %s", status, nonEmpty(message, truncateResData(res)))}
	default:
		return fmt.Errorf("Apteva Mail rejected the message (%d): %s", status, nonEmpty(message, truncateResData(res)))
	}
}

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func aptevaMailID(v any) string {
	switch id := v.(type) {
	case float64:
		if id > 0 {
			return strconv.FormatInt(int64(id), 10)
		}
	case string:
		return strings.TrimSpace(id)
	case json.Number:
		return id.String()
	}
	return ""
}

// ─── Receiving ─────────────────────────────────────────────────────────

type aptevaMailMessage struct {
	ID          any      `json:"id"`
	Direction   string   `json:"direction"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Cc          []string `json:"cc"`
	Subject     string   `json:"subject"`
	Text        string   `json:"text"`
	HTML        string   `json:"html"`
	MessageID   string   `json:"message_id"`
	InReplyTo   string   `json:"in_reply_to"`
	References  []string `json:"references"`
	DeliveredTo []string `json:"delivered_to"`
	ThreadID    string   `json:"thread_id"`
	CreatedAt   string   `json:"created_at"`
}

type aptevaMailPage struct {
	Messages    []aptevaMailMessage `json:"messages"`
	HasMore     bool                `json:"has_more"`
	NextAfterID *int64              `json:"next_after_id"`
}

// aptevaMailProjects lists the projects whose senders or domains use this
// connection. They own its mail.
func aptevaMailProjects(ctx *sdk.AppCtx, connectionID int64) ([]string, error) {
	rows, err := ctx.AppDB().Query(`SELECT project_id FROM senders WHERE provider=? AND provider_connection_id=? AND channel='email' AND deleted_at IS NULL
		UNION SELECT project_id FROM identities WHERE provider=? AND provider_connection_id=? AND kind='email_domain' AND deleted_at IS NULL`,
		aptevaMailSlug, connectionID, aptevaMailSlug, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

func (a *App) syncAptevaMailboxes(ctx *sdk.AppCtx) error {
	var firstErr error
	for _, bound := range ctx.IntegrationsFor("email_provider") {
		if bound.AppSlug != aptevaMailSlug {
			continue
		}
		projects, err := aptevaMailProjects(ctx, bound.ConnectionID)
		if err != nil {
			return err
		}
		for _, pid := range projects {
			if scoped := os.Getenv("APTEVA_PROJECT_ID"); scoped != "" && pid != scoped {
				continue
			}
			// Global workers are dispatched once per project.
			if scoped := ctx.CurrentProject(); scoped != "" && pid != scoped {
				continue
			}
			if err := a.syncAptevaMailbox(ctx.WithProject(pid), pid, bound.ConnectionID); err != nil {
				ctx.Logger().Warn("apteva-mail sync failed", "project_id", pid, "connection_id", bound.ConnectionID, "err", err)
				_, _ = ctx.AppDB().Exec(`UPDATE apteva_mail_sync_state SET last_error=? WHERE project_id=? AND connection_id=?`, truncate(err.Error(), 500), pid, bound.ConnectionID)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

// aptevaMailStartCursor places the inbound cursor at the account's newest
// message, once per project and connection. senders_create calls it so mail
// that arrives before the first sync tick is imported; starting from 0 would
// pull in the account's whole history. An existing cursor is kept.
func aptevaMailStartCursor(ctx *sdk.AppCtx, pid string, connectionID int64) error {
	var existing int64
	err := ctx.AppDB().QueryRow(`SELECT after_id FROM apteva_mail_sync_state WHERE project_id=? AND connection_id=?`, pid, connectionID).Scan(&existing)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	var newest aptevaMailPage
	if _, err := aptevaMailCall(ctx, connectionID, "list_messages", map[string]any{"direction": "in", "limit": 1}, &newest); err != nil {
		return err
	}
	var cursor int64
	if len(newest.Messages) > 0 {
		if n, err := strconv.ParseInt(aptevaMailID(newest.Messages[0].ID), 10, 64); err == nil {
			cursor = n
		}
	}
	_, err = ctx.AppDB().Exec(`INSERT OR IGNORE INTO apteva_mail_sync_state(project_id,connection_id,after_id) VALUES(?,?,?)`, pid, connectionID, cursor)
	return err
}

func (a *App) syncAptevaMailbox(ctx *sdk.AppCtx, pid string, connectionID int64) error {
	var cursor int64
	err := ctx.AppDB().QueryRow(`SELECT after_id FROM apteva_mail_sync_state WHERE project_id=? AND connection_id=?`, pid, connectionID).Scan(&cursor)
	if err == sql.ErrNoRows {
		// Registered before 0.20.0, which placed no cursor at registration.
		return aptevaMailStartCursor(ctx, pid, connectionID)
	}
	if err != nil {
		return err
	}
	for page := 0; page < aptevaMailMaxPages; page++ {
		var data aptevaMailPage
		if _, err := aptevaMailCall(ctx, connectionID, "list_messages", map[string]any{"direction": "in", "after_id": cursor, "limit": aptevaMailPageLimit}, &data); err != nil {
			return err // includes 503 unavailable: keep the cursor and retry next tick
		}
		if data.NextAfterID == nil {
			return errors.New("Apteva Mail list_messages returned no next_after_id")
		}
		for _, ref := range data.Messages {
			if err := a.ingestAptevaMailMessage(ctx, pid, connectionID, aptevaMailID(ref.ID)); err != nil {
				return err // retry from the stored cursor; remote ids deduplicate
			}
		}
		next := *data.NextAfterID
		if next < cursor {
			return fmt.Errorf("Apteva Mail cursor went backwards (%d after %d)", next, cursor)
		}
		if _, err := ctx.AppDB().Exec(`UPDATE apteva_mail_sync_state SET after_id=?,last_synced_at=CURRENT_TIMESTAMP,last_error='' WHERE project_id=? AND connection_id=?`, next, pid, connectionID); err != nil {
			return err
		}
		if !data.HasMore {
			return nil
		}
		if next == cursor && len(data.Messages) == 0 {
			return errors.New("Apteva Mail cursor did not advance")
		}
		cursor = next
	}
	return nil
}

func (a *App) ingestAptevaMailMessage(ctx *sdk.AppCtx, pid string, connectionID int64, remoteID string) error {
	if remoteID == "" {
		return nil
	}
	if bound, err := emailBinding(ctx, connectionID); err != nil || bound.AppSlug != aptevaMailSlug {
		return errors.New("Apteva Mail connection is not bound")
	}
	var existing int64
	err := ctx.AppDB().QueryRow(`SELECT id FROM messages WHERE project_id=? AND provider_slug=? AND provider_connection_id=? AND provider_message_id=? AND direction='in'`, pid, aptevaMailSlug, connectionID, remoteID).Scan(&existing)
	if err == nil {
		return scheduleInboundRetry(ctx, pid, existing)
	}
	if err != sql.ErrNoRows {
		return err
	}
	id, err := strconv.ParseInt(remoteID, 10, 64)
	if err != nil {
		return fmt.Errorf("Apteva Mail message id %q is not a number", remoteID)
	}
	var got struct {
		Message aptevaMailMessage `json:"message"`
	}
	res, err := aptevaMailCall(ctx, connectionID, "get_message", map[string]any{"message_id": id}, &got)
	if err != nil {
		if res != nil && res.Status == 404 {
			return nil // no longer this account's message
		}
		return err
	}
	msg := got.Message
	if msg.Direction != "" && msg.Direction != "in" {
		return nil
	}
	recipients, err := canonicalSMTPRecipients(msg.DeliveredTo)
	if err != nil || len(recipients) == 0 {
		ctx.Logger().Warn("apteva-mail: message without delivered_to skipped", "remote_id", remoteID)
		return nil
	}
	owner, _, err := inboundEmailOwnership(ctx, recipients, aptevaMailSlug, connectionID)
	if errors.Is(err, errInboundOwnership) || (err == nil && owner != pid) {
		return nil // another project's address, or not registered here
	}
	if err != nil {
		return err
	}
	from := normaliseEmailFromHeader(msg.From)
	if from == "" {
		from = "unknown@invalid"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	occurred := now
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(msg.CreatedAt)); err == nil {
		occurred = t.UTC().Format(time.RFC3339Nano)
	}
	headers := map[string]string{}
	if msg.MessageID != "" {
		headers["Message-ID"] = msg.MessageID
	}
	if msg.InReplyTo != "" {
		headers["In-Reply-To"] = msg.InReplyTo
	}
	if len(msg.References) > 0 {
		headers["References"] = strings.Join(msg.References, " ")
	}
	if len(msg.DeliveredTo) > 0 {
		headers["Delivered-To"] = strings.Join(msg.DeliveredTo, ", ")
	}
	references := msg.References
	if references == nil {
		references = []string{}
	}
	result, err := persistInbound(ctx, pid, "email", []providerAttachment{},
		`INSERT OR IGNORE INTO messages(project_id,channel,direction,from_addr,to_addrs,cc_addrs,subject,body_text,body_html,headers,message_id_header,in_reply_to,references_json,status,route_status,created_at,received_at,last_event_at,provider_message_id,provider_slug,provider_connection_id,provider_thread_id,envelope_recipients,receiving_identity)
		 VALUES (?, 'email', 'in', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'received', 'pending', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pid, from, string(mustJSON(normaliseEmailListPlain(msg.To))), string(mustJSON(normaliseEmailListPlain(msg.Cc))),
		msg.Subject, msg.Text, msg.HTML, string(mustJSON(headers)), msg.MessageID, msg.InReplyTo, string(mustJSON(references)),
		occurred, occurred, now, remoteID, aptevaMailSlug, connectionID, msg.ThreadID, string(mustJSON(recipients)), recipients[0])
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return nil
	}
	rowID, _ := result.LastInsertId()
	return processGmailImport(ctx, pid, rowID)
}
