// Send-path rules shared by the pipeline: what counts as retryable, how
// message bodies are assembled, and how a campaign is checked before launch.

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	// A row still 'sending' after this long was orphaned by a restart.
	// Re-sending is safe: Messaging deduplicates on the idempotency key.
	claimLease = 2 * time.Minute
	// Temporary failures return a recipient to the queue this many times.
	maxTransientAttempts = 60
	// Stop a tick early when a sibling app is clearly unavailable.
	maxConsecutiveTransient = 3
	// Identical refusals in a row mean the campaign is misconfigured
	// (sender, template), not that these recipients are bad.
	maxIdenticalRefusals = 5

	bounceGuardMinSent = 100
	bounceGuardPrefix  = "paused automatically: "

	stalledStartAfter = 10 * time.Minute
	missedStartRetry  = 5 * time.Minute
	missedStartLimit  = 24 * time.Hour
)

// campaignLocks keeps two ticks, or a tick and a start, off the same campaign.
var campaignLocks sync.Map

func tryLockCampaign(pid string, id int64) (func(), bool) {
	v, _ := campaignLocks.LoadOrStore(pid+"/"+strconv.FormatInt(id, 10), &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

// isToolRefusal reports whether a sibling app answered and refused the call.
// Anything else (timeouts, 5xx, connection errors) may succeed later.
func isToolRefusal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "(code=")
}

func isSuppressedRefusal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "recipient_suppressed")
}

// ─── Message content ──────────────────────────────────────────────

// buildEmailBodies adds the unsubscribe footer to the parts the author wrote.
// It never invents an HTML part: mail clients prefer HTML, so a footer-only
// one would hide a plain-text message. Messaging derives HTML from text itself.
func buildEmailBodies(text, htmlBody, unsubURL string) (string, string) {
	if strings.TrimSpace(htmlBody) == "" {
		return appendTextUnsubscribe(text, unsubURL), ""
	}
	if strings.TrimSpace(text) == "" {
		text = htmlToText(htmlBody)
	}
	return appendTextUnsubscribe(text, unsubURL), appendHTMLUnsubscribe(htmlBody, unsubURL)
}

func appendTextUnsubscribe(body, unsubURL string) string {
	if unsubURL == "" {
		return body
	}
	footer := "Unsubscribe: " + unsubURL
	if strings.TrimSpace(body) == "" {
		return footer
	}
	return strings.TrimRight(body, "\r\n") + "\n\n--\n" + footer
}

func appendHTMLUnsubscribe(body, unsubURL string) string {
	if unsubURL == "" || strings.TrimSpace(body) == "" {
		return body
	}
	footer := `<p style="margin-top:24px;color:#666;font-size:12px;line-height:1.4">` +
		`You can <a href="` + escapeHTML(unsubURL) + `">unsubscribe</a> from these messages.</p>`
	if closes := reBodyClose.FindAllStringIndex(body, -1); len(closes) > 0 {
		at := closes[len(closes)-1][0]
		return body[:at] + footer + body[at:]
	}
	return body + footer
}

var (
	reHTMLHidden = regexp.MustCompile(`(?is)<(head|style|script|title)\b.*?</(head|style|script|title)>|<!--.*?-->`)
	reBodyClose  = regexp.MustCompile(`(?i)</body\s*>`)
	reHTMLBreak  = regexp.MustCompile(`(?i)<br\s*/?>|</(p|div|h[1-6]|li|tr|table|ul|ol)>`)
	reHTMLTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpaces     = regexp.MustCompile(`[ \t\r\f\x{00a0}]+`)
	reBlankLines = regexp.MustCompile(`\n\s*\n\s*`)
)

// htmlToText gives HTML-only campaigns a readable plain-text part.
func htmlToText(s string) string {
	s = reHTMLHidden.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\n", " ")
	s = reHTMLBreak.ReplaceAllString(s, "\n")
	s = html.UnescapeString(reHTMLTag.ReplaceAllString(s, ""))
	s = reSpaces.ReplaceAllString(s, " ")
	s = reBlankLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// ─── Launch checks ────────────────────────────────────────────────

type messagingTemplate struct {
	ID                 int64  `json:"id"`
	Channel            string `json:"channel"`
	Name               string `json:"name"`
	Subject            string `json:"subject"`
	BodyText           string `json:"body_text"`
	BodyHTML           string `json:"body_html"`
	ProviderTemplateID string `json:"provider_template_id"`
	ProviderStatus     string `json:"provider_status"`
}

// resolveCampaignContent applies the campaign's named Messaging template.
// Local templates fill in whatever the campaign leaves empty. Provider
// templates (WhatsApp) are sent by id, because the provider renders them.
func resolveCampaignContent(ctx *sdk.AppCtx, pid string, c *Campaign) (*Campaign, int64, error) {
	name := strings.TrimSpace(c.TemplateName)
	if name == "" {
		return c, 0, nil
	}
	var found *messagingTemplate
	for offset := 0; found == nil; offset += 500 {
		var page struct {
			Templates []messagingTemplate `json:"templates"`
			HasMore   bool                `json:"has_more"`
		}
		if err := ctx.PlatformAPI().CallAppResult("messaging", "template_list", map[string]any{
			"_project_id": pid, "channel": c.Channel, "limit": 500, "offset": offset,
		}, &page); err != nil {
			return nil, 0, fmt.Errorf("messaging.template_list: %w", err)
		}
		for i := range page.Templates {
			if page.Templates[i].Name == name && page.Templates[i].Channel == c.Channel {
				found = &page.Templates[i]
				break
			}
		}
		if !page.HasMore || len(page.Templates) == 0 {
			break
		}
	}
	if found == nil {
		return nil, 0, &contentError{fmt.Sprintf("Messaging has no %s template named %q", c.Channel, name)}
	}
	if found.ProviderTemplateID != "" {
		return c, found.ID, nil
	}
	filled := *c
	if filled.Subject == "" {
		filled.Subject = found.Subject
	}
	if filled.BodyText == "" && filled.BodyHTML == "" {
		filled.BodyText, filled.BodyHTML = found.BodyText, found.BodyHTML
		if strings.Contains(filled.BodyText+filled.BodyHTML, "{{") {
			return nil, 0, &contentError{fmt.Sprintf("template %q uses variables, which campaigns cannot fill in; write the message in the campaign instead", name)}
		}
	}
	return &filled, 0, nil
}

// contentError is a problem only an edit can fix, so it is never retried.
type contentError struct{ msg string }

func (e *contentError) Error() string { return e.msg }

func isContentError(err error) bool {
	var ce *contentError
	return errors.As(err, &ce)
}

// checkLaunchable stops campaigns that could only send blank or broken mail.
func checkLaunchable(ctx *sdk.AppCtx, pid string, c *Campaign) error {
	if c.ArchivedAt != "" {
		return errors.New("campaign is archived")
	}
	if c.SegmentID == nil && c.ListID == nil {
		return errors.New("campaign needs a segment_id or list_id before it can start")
	}
	content, templateID, err := resolveCampaignContent(ctx, pid, c)
	if err != nil {
		return err
	}
	if templateID != 0 {
		return nil
	}
	if strings.TrimSpace(content.BodyText) == "" && strings.TrimSpace(content.BodyHTML) == "" {
		return errors.New("campaign has no message body")
	}
	if c.Channel == ChannelEmail && strings.TrimSpace(content.Subject) == "" {
		return errors.New("email campaign has no subject")
	}
	return nil
}

// ─── Bounce guard ─────────────────────────────────────────────────

// bounceGuardReason returns why sending should stop, or "".
func bounceGuardReason(ctx *sdk.AppCtx, stats map[string]int64) string {
	limit := 10.0
	if raw := strings.TrimSpace(ctx.Config().Get("max_bounce_percent")); raw != "" {
		if n, err := strconv.ParseFloat(raw, 64); err == nil {
			limit = n
		}
	}
	if limit <= 0 {
		return ""
	}
	var reached int64
	for status, n := range stats {
		switch status {
		case RecipPending, RecipSending, RecipSkipped, RecipFailed:
		default:
			reached += n
		}
	}
	if reached < bounceGuardMinSent {
		return ""
	}
	percent := float64(stats[RecipBounced]) * 100 / float64(reached)
	if percent < limit {
		return ""
	}
	return fmt.Sprintf("%s%.0f%% of the first %d emails bounced (limit %.0f%%). Check the audience, then resume.",
		bounceGuardPrefix, percent, reached, limit)
}

// ─── Recovery ─────────────────────────────────────────────────────

var recoveryMu sync.Mutex

// recoverCampaigns restarts launches lost to a restart or a longer outage of
// CRM or Jobs. Every step is idempotent, and starts more than a day late are
// marked failed rather than sent as a surprise.
func recoverCampaigns(cancel context.Context, ctx *sdk.AppCtx) error {
	if !recoveryMu.TryLock() {
		return nil
	}
	defer recoveryMu.Unlock()
	if _, err := ctx.AppDB().Exec(`DELETE FROM campaign_early_events WHERE created_at < datetime('now','-1 day')`); err != nil {
		return err
	}
	where, args := "", []any{}
	if pid := ctx.CurrentProject(); pid != "" {
		where, args = " AND project_id = ?", append(args, pid)
	}
	rows, err := ctx.AppDB().Query(`SELECT id, project_id, status, COALESCE(scheduled_at,''), COALESCE(updated_at,'')
		FROM campaigns WHERE archived_at IS NULL AND status IN ('scheduled','materialising')`+where, args...)
	if err != nil {
		return err
	}
	type stalled struct {
		id                              int64
		pid, status, scheduled, updated string
	}
	found := []stalled{}
	for rows.Next() {
		var s stalled
		if err := rows.Scan(&s.id, &s.pid, &s.status, &s.scheduled, &s.updated); err != nil {
			rows.Close()
			return err
		}
		found = append(found, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	now := time.Now()
	for _, s := range found {
		if cancel.Err() != nil {
			return cancel.Err()
		}
		idle := now.Sub(parseStamp(s.updated))
		if s.status == StatusMaterialising {
			if idle < stalledStartAfter {
				continue
			}
			unlock, ok := tryLockCampaign(s.pid, s.id)
			if !ok {
				continue // still running in this process
			}
			if idle > missedStartLimit {
				// Old news by now: leave the decision to a person.
				_, err := dbCampaignTransition(ctx.AppDB(), s.pid, s.id, []string{StatusMaterialising}, StatusFailed,
					"interrupted while starting; start it again if it is still wanted", false, true)
				unlock()
				if err != nil {
					return err
				}
				continue
			}
			_, err := ctx.AppDB().Exec(`UPDATE campaigns SET status='scheduled', scheduled_at=COALESCE(scheduled_at, ?)
				WHERE project_id=? AND id=? AND status='materialising'`, now.UTC().Format(time.RFC3339), s.pid, s.id)
			unlock()
			if err != nil {
				return err
			}
			s.scheduled = now.UTC().Format(time.RFC3339)
		} else {
			due := parseStamp(s.scheduled)
			if due.IsZero() || now.Sub(due) < missedStartRetry || idle < missedStartRetry {
				continue
			}
			if now.Sub(due) > missedStartLimit {
				_, _ = dbCampaignTransition(ctx.AppDB(), s.pid, s.id, []string{StatusScheduled}, StatusFailed,
					"missed its start time by more than a day; start it again if it is still wanted", false, true)
				continue
			}
		}
		c, err := dbCampaignGet(ctx.AppDB(), s.pid, s.id)
		if err != nil || c == nil {
			continue
		}
		if err := materialiseCampaign(ctx.WithProject(s.pid), s.pid, c); err != nil {
			ctx.Logger().Warn("campaign recovery: start failed", "campaign_id", s.id, "err", err.Error())
		}
	}
	return nil
}

// ─── Time and early events ────────────────────────────────────────

// parseStamp reads both formats in the table: SQLite's CURRENT_TIMESTAMP
// (UTC without a zone) and RFC 3339.
func parseStamp(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// utcStamp marks zoneless timestamps as UTC. Browsers read them as local time
// otherwise, which showed campaigns starting before their scheduled time.
func utcStamp(s string) string {
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t.Format(time.RFC3339)
	}
	return s
}

// dbEarlyEventSave keeps an unmatched event while a send is in progress in the
// project. Events for ordinary messages are dropped.
func dbEarlyEventSave(db *sql.DB, pid string, messagingID int64, kind, occurredAt, reason string) (bool, error) {
	res, err := db.Exec(`INSERT INTO campaign_early_events (project_id, messaging_id, kind, occurred_at, reason)
		SELECT ?, ?, ?, ?, ? WHERE EXISTS (
			SELECT 1 FROM campaign_recipients WHERE project_id = ? AND status = 'sending')`,
		pid, messagingID, kind, occurredAt, reason, pid)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// applyEarlyEvents replays events that arrived before the send was recorded.
func applyEarlyEvents(ctx *sdk.AppCtx, pid string, messagingID int64) error {
	rows, err := ctx.AppDB().Query(`SELECT kind, COALESCE(occurred_at,''), COALESCE(reason,'')
		FROM campaign_early_events WHERE project_id=? AND messaging_id=? ORDER BY id`, pid, messagingID)
	if err != nil {
		return err
	}
	type early struct{ kind, at, reason string }
	events := []early{}
	for rows.Next() {
		var e early
		if err := rows.Scan(&e.kind, &e.at, &e.reason); err != nil {
			rows.Close()
			return err
		}
		events = append(events, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(events) == 0 {
		return err
	}
	for _, e := range events {
		rec, changed, err := dbRecipientApplyMessageEvent(ctx.AppDB(), pid, messagingID, "",
			campaignRecipientStatusForMessageEvent(e.kind), e.at, e.reason)
		if err != nil {
			return err
		}
		if changed && rec != nil {
			emitRecipientUpdated(ctx, rec, messagingID, e.kind)
		}
	}
	_, err = ctx.AppDB().Exec(`DELETE FROM campaign_early_events WHERE project_id=? AND messaging_id=?`, pid, messagingID)
	return err
}
