// CRUD, lifecycle, send pipeline, public unsubscribe.
//
// Pipeline summary:
//   schedule         — write campaigns.scheduled_at + jobs once-job
//                      targeting the app-only campaigns_materialise tool
//   materialise      — ask CRM for channel-eligible audience pages,
//                      audit exclusions, transition to 'sending',
//                      schedule jobs every-job targeting campaigns_tick
//   tick             — claim batch, send each via messaging.send_message,
//                      mark sent/failed; when zero pending, cancel tick
//                      job and transition to 'sent'
//   pause / resume   — cancel / re-create the tick job
//   cancel           — cancel both jobs, mark pending recipients skipped

package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func campaignEventPayload(c *Campaign, id int64, status string, extra map[string]any) map[string]any {
	if c != nil {
		id = c.ID
		if status == "" {
			status = c.Status
		}
	}
	payload := map[string]any{
		"campaign_id": id,
		"id":          id,
	}
	if c != nil && c.Name != "" {
		payload["name"] = c.Name
	}
	if status != "" {
		payload["status"] = status
	}
	for k, v := range extra {
		payload[k] = v
	}
	return payload
}

// ─── Authoring tools ──────────────────────────────────────────────

func (a *App) toolCampaignsCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	channel := strings.ToLower(strings.TrimSpace(strArg(args, "channel")))
	c := &Campaign{
		Name:                strArg(args, "name"),
		Description:         strArg(args, "description"),
		Channel:             channel,
		SenderAddress:       strArg(args, "sender_address"),
		Subject:             strArg(args, "subject"),
		BodyText:            strArg(args, "body_text"),
		BodyHTML:            strArg(args, "body_html"),
		TemplateName:        strArg(args, "template_name"),
		BatchSize:           int64(intArg(args, "batch_size", 0)),
		TickIntervalSeconds: int64(intArg(args, "tick_interval_seconds", 0)),
		OpenTracking:        trackingArg(ctx, args, "open_tracking", channel),
		ClickTracking:       trackingArg(ctx, args, "click_tracking", channel),
	}
	if listID := int64Arg(args, "list_id"); listID != 0 {
		c.ListID = &listID
	}
	if segmentID := int64Arg(args, "segment_id"); segmentID != 0 {
		c.SegmentID = &segmentID
	}
	out, err := dbCampaignCreate(ctx.AppDB(), pid, c)
	if err != nil {
		return nil, err
	}
	ctx.Emit("campaign.created", campaignEventPayload(out, 0, "", nil))
	return map[string]any{"campaign": out}, nil
}

func (a *App) toolCampaignsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	out, err := dbCampaignsList(ctx.AppDB(), pid,
		strArg(args, "status"), strArg(args, "channel"),
		boolArg(args, "include_archived"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"campaigns": campaignSummaries(out), "count": len(out)}, nil
}

// campaignSummaries drops message bodies, which made lists hundreds of KB.
func campaignSummaries(in []*Campaign) []*Campaign {
	for _, c := range in {
		c.BodyText, c.BodyHTML = "", ""
	}
	return in
}

func (a *App) toolCampaignsGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return map[string]any{"campaign": nil, "found": false}, nil
	}
	stats, _ := dbRecipientStats(ctx.AppDB(), pid, id)
	c.Stats = stats
	c.Audience = pendingAudienceInfo(ctx, pid, c)
	return map[string]any{"campaign": c, "found": true}, nil
}

func (a *App) toolCampaignsUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	patch, _ := args["patch"].(map[string]any)
	if patch == nil {
		return nil, errors.New("patch object required")
	}
	current, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, errors.New("campaign not found")
	}
	if !validStatusForUpdate(current.Status) {
		return nil, fmt.Errorf("campaign is %s — only draft, paused or failed campaigns can be edited", current.Status)
	}
	out, err := dbCampaignUpdate(ctx.AppDB(), pid, id, patch)
	if err != nil {
		return nil, err
	}
	ctx.Emit("campaign.updated", campaignEventPayload(out, id, "", nil))
	return map[string]any{"campaign": out}, nil
}

func (a *App) toolCampaignsClone(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	src, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, errors.New("campaign not found")
	}
	clone := *src
	clone.ID = 0
	clone.Status = StatusDraft
	clone.JobIDs = ""
	clone.StartedAt = ""
	clone.CompletedAt = ""
	clone.ArchivedAt = ""
	clone.Error = ""
	clone.ScheduledAt = ""
	if name := strArg(args, "name"); name != "" {
		clone.Name = name
	} else {
		clone.Name = src.Name + " (copy)"
	}
	out, err := dbCampaignCreate(ctx.AppDB(), pid, &clone)
	if err != nil {
		return nil, err
	}
	ctx.Emit("campaign.created", campaignEventPayload(out, 0, "", nil))
	return map[string]any{"campaign": out}, nil
}

func (a *App) toolCampaignsDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	// Archiving hides the campaign, so anything still due to send must stop.
	stopped := false
	switch c.Status {
	case StatusScheduled, StatusMaterialising, StatusSending, StatusPaused:
		if _, _, err := stopCampaign(ctx, pid, c, "archived before it finished"); err != nil {
			return nil, err
		}
		stopped = true
	}
	if err := dbCampaignArchive(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	ctx.Emit("campaign.archived", campaignEventPayload(nil, id, "", map[string]any{"archived": true, "cancelled": stopped}))
	return map[string]any{"archived": true, "id": id, "cancelled": stopped}, nil
}

func (a *App) toolCampaignsSendTest(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid := int64Arg(args, "id")
	contactID := int64Arg(args, "contact_id")
	if cid == 0 || contactID == 0 {
		return nil, errors.New("id and contact_id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, cid)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	content, templateID, err := resolveCampaignContent(ctx, pid, c)
	if err != nil {
		return nil, err
	}
	// Hand the test through CRM's contacts_send_test tool — keeps the
	// activity-logging + suppression checks consistent with normal sends.
	input := map[string]any{
		"_project_id": pid,
		"id":          contactID,
		"channel":     c.Channel,
		"subject":     content.Subject,
		"body":        content.BodyText,
		"body_html":   content.BodyHTML,
		"from":        c.SenderAddress, // empty falls through to install default
	}
	if templateID != 0 {
		input["template_id"] = templateID
	}
	result, err := callCRMResult(ctx, "contacts_send_test", input)
	if err != nil {
		return nil, fmt.Errorf("crm.contacts_send_test: %w", err)
	}
	return result, nil
}

// ─── Lifecycle tools ──────────────────────────────────────────────

func (a *App) toolCampaignsSchedule(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	scheduledAt := strArg(args, "scheduled_at")
	if id == 0 || scheduledAt == "" {
		return nil, errors.New("id and scheduled_at required")
	}
	if _, err := time.Parse(time.RFC3339, scheduledAt); err != nil {
		return nil, fmt.Errorf("scheduled_at must be RFC3339: %w", err)
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if c.Status != StatusDraft {
		return nil, fmt.Errorf("campaign is %s; only draft can be scheduled", c.Status)
	}
	if err := checkLaunchable(ctx, pid, c); err != nil {
		return nil, err
	}
	// Schedule the materialise job in jobs.
	jobID, err := scheduleMaterialiseJob(ctx, pid, c, scheduledAt)
	if err != nil {
		return nil, fmt.Errorf("schedule materialise: %w", err)
	}
	if _, err := dbCampaignUpdate(ctx.AppDB(), pid, id, map[string]any{
		"scheduled_at": scheduledAt,
	}); err != nil {
		return nil, err
	}
	if err := dbCampaignSetJobIDs(ctx.AppDB(), pid, id, fmt.Sprintf("%d", jobID)); err != nil {
		return nil, err
	}
	out, _ := dbCampaignSetStatus(ctx.AppDB(), pid, id, StatusScheduled, "", false, false)
	ctx.Emit("campaign.scheduled", campaignEventPayload(out, id, StatusScheduled, map[string]any{
		"scheduled_at": scheduledAt,
		"job_id":       jobID,
	}))
	return map[string]any{"campaign": out, "job_id": jobID}, nil
}

// toolCampaignsMaterialise is the private app-to-app entry point used by Jobs.
// Its app_only exposure keeps it out of agent tool catalogs. The status guard
// makes at-least-once Jobs delivery safe.
func (a *App) toolCampaignsMaterialise(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if c.ArchivedAt != "" || (c.Status != StatusScheduled && c.Status != StatusDraft) {
		return map[string]any{"ok": true, "status": c.Status, "noop": true}, nil
	}
	if err := materialiseCampaign(ctx, pid, c); err != nil {
		return nil, err
	}
	out, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "campaign": out}, nil
}

// toolCampaignsTick is the private app-to-app entry point used by the
// recurring Jobs schedule. tickCampaign itself no-ops unless the campaign is
// actively sending, so retries and stale ticks are harmless.
func (a *App) toolCampaignsTick(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if err := tickCampaign(ctx, pid, c); err != nil {
		return nil, err
	}
	out, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "campaign": out}, nil
}

func (a *App) toolCampaignsStartNow(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if c.Status != StatusDraft && c.Status != StatusScheduled && c.Status != StatusFailed {
		return nil, fmt.Errorf("campaign is %s; only draft, scheduled or failed campaigns can be started", c.Status)
	}
	if err := checkLaunchable(ctx, pid, c); err != nil {
		return nil, err
	}
	// Cancel any pre-scheduled materialise job — we're firing manually.
	cancelOwnedJobs(ctx, pid, c)
	// Run materialise inline (synchronously) to give immediate feedback.
	if err := materialiseCampaign(ctx, pid, c); err != nil {
		return nil, fmt.Errorf("materialise: %w", err)
	}
	out, _ := dbCampaignGet(ctx.AppDB(), pid, id)
	return map[string]any{"campaign": out}, nil
}

func (a *App) toolCampaignsPause(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if c.Status != StatusSending {
		return nil, fmt.Errorf("campaign is %s; only sending can be paused", c.Status)
	}
	out, err := pauseCampaign(ctx, pid, c, "")
	if err != nil {
		return nil, err
	}
	return map[string]any{"campaign": out}, nil
}

// pauseCampaign flips the status first, so a batch in progress stops at its
// next recipient, then cancels the tick job.
func pauseCampaign(ctx *sdk.AppCtx, pid string, c *Campaign, reason string) (*Campaign, error) {
	ok, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID, []string{StatusSending}, StatusPaused, reason, false, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("campaign stopped sending before it could be paused")
	}
	cancelOwnedJobs(ctx, pid, c)
	if err := dbCampaignSetJobIDs(ctx.AppDB(), pid, c.ID, ""); err != nil {
		return nil, err
	}
	out, err := dbCampaignGet(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return nil, err
	}
	extra := map[string]any{}
	if reason != "" {
		extra["reason"] = reason
	}
	ctx.Emit("campaign.paused", campaignEventPayload(out, c.ID, StatusPaused, extra))
	return out, nil
}

func (a *App) toolCampaignsResume(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil || c.Status != StatusPaused || c.ArchivedAt != "" {
		return nil, fmt.Errorf("only paused campaigns can be resumed")
	}
	if strings.HasPrefix(c.Error, bounceGuardPrefix) {
		// The operator has seen the warning; do not pause again next tick.
		if _, err := ctx.AppDB().Exec(`UPDATE campaigns SET bounce_guard_off=1 WHERE project_id=? AND id=?`, pid, id); err != nil {
			return nil, err
		}
	}
	ok, err := dbCampaignTransition(ctx.AppDB(), pid, id, []string{StatusPaused}, StatusSending, "", false, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("only paused campaigns can be resumed")
	}
	if err := startTickJob(ctx, pid, c); err != nil {
		_, _ = dbCampaignTransition(ctx.AppDB(), pid, id, []string{StatusSending}, StatusPaused, c.Error, false, false)
		return nil, fmt.Errorf("start tick job: %w", err)
	}
	out, _ := dbCampaignGet(ctx.AppDB(), pid, id)
	ctx.Emit("campaign.resumed", campaignEventPayload(out, id, StatusSending, nil))
	return map[string]any{"campaign": out}, nil
}

func (a *App) toolCampaignsCancel(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	if c.Status == StatusSent || c.Status == StatusCancelled {
		return nil, fmt.Errorf("campaign is %s; no-op", c.Status)
	}
	out, skipped, err := stopCampaign(ctx, pid, c, "cancelled by user")
	if err != nil {
		return nil, err
	}
	return map[string]any{"campaign": out, "skipped_pending": skipped}, nil
}

// stopCampaign ends a campaign for good. The status changes first so a batch
// in progress sees it before its next recipient.
func stopCampaign(ctx *sdk.AppCtx, pid string, c *Campaign, reason string) (*Campaign, int64, error) {
	ok, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID,
		[]string{StatusDraft, StatusScheduled, StatusMaterialising, StatusSending, StatusPaused, StatusFailed},
		StatusCancelled, reason, false, true)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, errors.New("campaign already finished")
	}
	cancelOwnedJobs(ctx, pid, c)
	skipped, err := dbRecipientCancelPending(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return nil, 0, err
	}
	if err := dbCampaignSetJobIDs(ctx.AppDB(), pid, c.ID, ""); err != nil {
		return nil, 0, err
	}
	out, err := dbCampaignGet(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return nil, 0, err
	}
	ctx.Emit("campaign.cancelled", campaignEventPayload(out, c.ID, StatusCancelled, map[string]any{"skipped": skipped}))
	return out, skipped, nil
}

func (a *App) toolCampaignsRecipients(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	limit, offset := recipientPage(intArg(args, "limit", 200), intArg(args, "offset", 0))
	out, total, err := dbRecipientsPage(ctx.AppDB(), pid, id, strArg(args, "status"), limit, offset)
	if err != nil {
		return nil, err
	}
	return map[string]any{"recipients": out, "count": len(out), "total": total, "offset": offset,
		"has_more": int64(offset+len(out)) < total}, nil
}

func (a *App) toolCampaignsStats(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	stats, err := dbRecipientStats(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"stats": stats}, nil
}

func (a *App) toolCampaignsReconcile(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	c, err := dbCampaignGet(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("campaign not found")
	}
	recips, err := dbRecipientsToReconcile(ctx.AppDB(), pid, id, 1000)
	if err != nil {
		return nil, err
	}
	checked, updated, failed := 0, 0, 0
	for _, r := range recips {
		if r.MessagingID == nil || *r.MessagingID == 0 {
			continue
		}
		checked++
		events, messageStatus, err := callMessagingMessageEvents(ctx, pid, *r.MessagingID)
		if err != nil {
			failed++
			continue
		}
		current := r.Status
		applied := false
		for _, ev := range events {
			status := campaignRecipientStatusForMessageEvent(strArg(ev, "kind"))
			if !shouldApplyCampaignRecipientStatus(current, status) {
				continue
			}
			rec, changed, err := dbRecipientApplyMessageEvent(ctx.AppDB(), pid, *r.MessagingID, strArg(ev, "recipient"), status, strArg(ev, "occurred_at"), strArg(ev, "reason"))
			if err != nil {
				failed++
				continue
			}
			if changed && rec != nil {
				current = rec.Status
				updated++
				applied = true
				emitRecipientUpdated(ctx, rec, *r.MessagingID, strArg(ev, "kind"))
			}
		}
		if applied {
			continue
		}
		status := campaignRecipientStatusForMessageEvent(messageStatus)
		if !shouldApplyCampaignRecipientStatus(current, status) {
			continue
		}
		rec, changed, err := dbRecipientApplyMessageEvent(ctx.AppDB(), pid, *r.MessagingID, "", status, "", "")
		if err != nil {
			failed++
			continue
		}
		if changed && rec != nil {
			updated++
			emitRecipientUpdated(ctx, rec, *r.MessagingID, messageStatus)
		}
	}
	stats, _ := dbRecipientStats(ctx.AppDB(), pid, id)
	payload := campaignEventPayload(c, id, "", map[string]any{
		"checked": checked,
		"updated": updated,
		"failed":  failed,
		"stats":   stats,
	})
	ctx.Emit("campaign.reconciled", payload)
	return map[string]any{"checked": checked, "updated": updated, "failed": failed, "stats": stats}, nil
}

// ─── Send pipeline core ───────────────────────────────────────────

// materialiseCampaign expands the audience into campaign_recipients
// rows and transitions the campaign to 'sending'. Idempotent on
// re-run (INSERT OR IGNORE on the unique campaign_id+contact_id).
//
// CRM resolves channel-specific messageability in bulk. Excluded contacts are
// retained as skipped rows for an auditable raw → eligible count, while
// Messaging remains the final suppression backstop.
func materialiseCampaign(ctx *sdk.AppCtx, pid string, c *Campaign) error {
	if c == nil {
		return errors.New("nil campaign")
	}
	unlock, ok := tryLockCampaign(pid, c.ID)
	if !ok {
		return errors.New("campaign is already starting")
	}
	defer unlock()
	// Claiming the transition is what makes a double click, or a job retry
	// racing a manual start, launch once.
	started, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID,
		[]string{StatusDraft, StatusScheduled, StatusFailed}, StatusMaterialising, "", true, false)
	if err != nil {
		return err
	}
	if !started {
		return errors.New("campaign already started")
	}
	// A refusal needs an edit, so it fails visibly. An outage puts the
	// campaign back where it was, so Jobs or the recovery worker can retry.
	giveBack := func(step string, cause error) error {
		status := c.Status
		if isToolRefusal(cause) || isContentError(cause) || status == StatusFailed {
			status = StatusFailed
		}
		if _, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID, []string{StatusMaterialising}, status,
			fmtError("%s: %s", step, cause.Error()), false, status == StatusFailed); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}

	var rawCount int64
	afterID := int64(0)
	includeCounts := true
	seen := map[string]bool{}
	for {
		page, err := resolveCampaignAudiencePage(ctx, pid, c, afterID, 5000, includeCounts)
		if err != nil {
			return giveBack("audience", err)
		}
		if includeCounts {
			rawCount = page.RawCount
			includeCounts = false
		}
		rows := make([]Recipient, 0, len(page.Exclusions)+len(page.Recipients))
		for _, excluded := range page.Exclusions {
			rows = append(rows, Recipient{ContactID: excluded.ContactID, Status: RecipSkipped, Error: "crm: " + excluded.Reason})
		}
		// CRM already excludes suppressed addresses, and Messaging checks
		// again on every send, so there is no per-address call here.
		for _, recipient := range page.Recipients {
			row := Recipient{ContactID: recipient.ContactID, Address: recipient.Address, Status: RecipPending}
			key := strings.ToLower(strings.TrimSpace(recipient.Address))
			if seen[key] {
				row.Status, row.Error = RecipSkipped, "same address as another contact"
			}
			seen[key] = true
			rows = append(rows, row)
		}
		if _, err := runRecipientBulk(ctx, pid, c.ID, rows); err != nil {
			return giveBack("insert recipients", err)
		}
		if !page.HasMore {
			break
		}
		if page.NextAfterContactID <= afterID {
			return giveBack("audience", errors.New("CRM audience pagination did not advance"))
		}
		afterID = page.NextAfterContactID
	}
	if rawCount == 0 {
		_, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID, []string{StatusMaterialising}, StatusSent, "no recipients", false, true)
		return err
	}

	// Schedule the tick job.
	if err := startTickJob(ctx, pid, c); err != nil {
		return giveBack("start tick", err)
	}
	sending, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID, []string{StatusMaterialising}, StatusSending, "", false, false)
	if err != nil {
		return err
	}
	if !sending {
		// Cancelled while the audience was loading.
		if current, err := dbCampaignGet(ctx.AppDB(), pid, c.ID); err == nil && current != nil {
			cancelOwnedJobs(ctx, pid, current)
			_ = dbCampaignSetJobIDs(ctx.AppDB(), pid, c.ID, "")
			_, _ = dbRecipientCancelPending(ctx.AppDB(), pid, c.ID)
		}
		return nil
	}
	ctx.Emit("campaign.sending", campaignEventPayload(c, 0, StatusSending, map[string]any{"audience_size": rawCount}))
	return nil
}

// runRecipientBulk inserts the materialise output. Differs from
// dbRecipientsBulkInsert in that it preserves per-row status + error
// strings (so pre-flight skips show up immediately).
func runRecipientBulk(ctx *sdk.AppCtx, pid string, campaignID int64, rows []Recipient) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(
		`INSERT OR IGNORE INTO campaign_recipients
			(campaign_id, project_id, contact_id, address, status, error, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
	)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var inserted int64
	for _, r := range rows {
		var errArg any
		if r.Error != "" {
			errArg = truncate(r.Error, 500)
		}
		res, err := stmt.Exec(campaignID, pid, r.ContactID, r.Address, r.Status, errArg)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		inserted += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// tickCampaign claims a batch and sends each. When the queue is
// empty we cancel the tick job and transition to 'sent'.
func tickCampaign(ctx *sdk.AppCtx, pid string, c *Campaign) error {
	if c == nil {
		return errors.New("nil campaign")
	}
	unlock, ok := tryLockCampaign(pid, c.ID)
	if !ok {
		return nil // the previous tick is still sending
	}
	defer unlock()
	c, err := dbCampaignGet(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return err
	}
	if c == nil || c.Status != StatusSending || c.ArchivedAt != "" {
		// Pause / cancel happened between scheduling and tick — no-op.
		return nil
	}
	if err := dbRecipientReclaimStale(ctx.AppDB(), pid, c.ID, claimLease); err != nil {
		return err
	}
	if c.Channel == ChannelEmail && !c.BounceGuardOff {
		stats, err := dbRecipientStats(ctx.AppDB(), pid, c.ID)
		if err != nil {
			return err
		}
		if reason := bounceGuardReason(ctx, stats); reason != "" {
			_, err := pauseCampaign(ctx, pid, c, reason)
			return err
		}
	}
	content, templateID, err := resolveCampaignContent(ctx, pid, c)
	if err != nil {
		if isToolRefusal(err) || isContentError(err) {
			_, pauseErr := pauseCampaign(ctx, pid, c, fmtError("template: %s", err.Error()))
			return pauseErr
		}
		return err
	}
	batch := int(c.BatchSize)
	if batch <= 0 {
		batch = 100
		if n, err := strconv.Atoi(strings.TrimSpace(ctx.Config().Get("default_batch_size"))); err == nil && n > 0 {
			batch = n
		}
	}
	claimed, err := dbRecipientClaimBatch(ctx.AppDB(), pid, c.ID, batch)
	if err != nil {
		return err
	}

	transient := 0
	refusal, refused := "", []Recipient{}
	for i, r := range claimed {
		active, err := dbCampaignIsSending(ctx.AppDB(), pid, c.ID)
		if err != nil || !active || transient >= maxConsecutiveTransient {
			// Paused, cancelled, or a sibling app is down: hand back the rest.
			return errors.Join(err, dbRecipientsUnclaim(ctx.AppDB(), pid, claimed[i:]))
		}
		sendErr := sendToRecipient(ctx, pid, c, content, templateID, r)
		switch {
		case sendErr == nil:
			transient, refusal, refused = 0, "", refused[:0]
			continue
		case !isToolRefusal(sendErr):
			transient++
			if r.AttemptCount >= maxTransientAttempts {
				err = dbRecipientMarkFailed(ctx.AppDB(), pid, r.ID, sendErr.Error())
			} else {
				err = dbRecipientReturnPending(ctx.AppDB(), pid, r.ID, "will retry: "+sendErr.Error())
			}
		default:
			transient = 0
			if sendErr.Error() != refusal {
				refusal, refused = sendErr.Error(), refused[:0]
			}
			refused = append(refused, r)
			err = dbRecipientMarkFailed(ctx.AppDB(), pid, r.ID, sendErr.Error())
		}
		if err != nil {
			return err
		}
		ctx.Logger().Warn("campaign tick: send failed",
			"campaign_id", c.ID, "recipient_id", r.ID, "err", sendErr.Error())
		if len(refused) >= maxIdenticalRefusals {
			if err := dbRecipientsRequeue(ctx.AppDB(), pid, append(refused, claimed[i+1:]...)); err != nil {
				return err
			}
			_, err := pauseCampaign(ctx, pid, c, fmtError("paused automatically: every send was refused: %s", refusal))
			return err
		}
	}

	// Wind down. When pending == 0 and nothing's still in 'sending'
	// (claimed but not finalised), we're done.
	pending, err := dbRecipientCountPending(ctx.AppDB(), pid, c.ID)
	if err != nil || pending > 0 {
		return err
	}
	finished, err := dbCampaignTransition(ctx.AppDB(), pid, c.ID, []string{StatusSending}, StatusSent, "", false, true)
	if err != nil || !finished {
		return err
	}
	cancelOwnedJobs(ctx, pid, c)
	_ = dbCampaignSetJobIDs(ctx.AppDB(), pid, c.ID, "")
	stats, _ := dbRecipientStats(ctx.AppDB(), pid, c.ID)
	ctx.Emit("campaign.sent", campaignEventPayload(c, 0, StatusSent, map[string]any{"stats": stats}))
	return nil
}

// sendToRecipient sends one message and records the outcome Messaging
// reported. A returned error means nothing was recorded.
func sendToRecipient(ctx *sdk.AppCtx, pid string, c, content *Campaign, templateID int64, r Recipient) error {
	resolved, exclusion, err := resolveCampaignContact(ctx, pid, c.Channel, r.ContactID)
	if err != nil {
		return fmt.Errorf("CRM recheck: %w", err)
	}
	if exclusion != "" || resolved.Address == "" {
		if exclusion == "" {
			exclusion = "unmessageable"
		}
		return dbRecipientMarkSkipped(ctx.AppDB(), pid, r.ID, "crm: "+exclusion)
	}
	if resolved.Address != r.Address {
		r.Address = resolved.Address
		if err := dbRecipientUpdateAddress(ctx.AppDB(), pid, r.ID, r.Address); err != nil {
			return err
		}
	}
	input := map[string]any{
		"_project_id":     pid,
		"channel":         c.Channel,
		"to":              r.Address,
		"subject":         content.Subject,
		"body":            content.BodyText,
		"body_html":       content.BodyHTML,
		"from":            c.SenderAddress,
		"idempotency_key": fmt.Sprintf("campaign:%d:recipient:%d", c.ID, r.ID),
	}
	if templateID != 0 {
		input["template_id"] = templateID
	}
	if c.Channel == ChannelEmail {
		token, err := dbUnsubscribeTokenForRecipient(ctx.AppDB(), pid, r.ID, c.ID)
		if err != nil {
			return fmt.Errorf("unsubscribe token: %w", err)
		}
		unsubURL := unsubscribeURL(ctx, token)
		input["body"], input["body_html"] = buildEmailBodies(content.BodyText, content.BodyHTML, unsubURL)
		if strings.HasPrefix(unsubURL, "https://") {
			// One-click unsubscribe (RFC 8058), which Gmail and Yahoo
			// require from bulk senders.
			input["headers"] = map[string]any{
				"List-Unsubscribe":      "<" + unsubURL + ">",
				"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
			}
		}
	}
	out, err := callMessagingSend(ctx, input)
	if err != nil {
		if isSuppressedRefusal(err) {
			return dbRecipientMarkSkipped(ctx.AppDB(), pid, r.ID, "messaging suppression")
		}
		return fmt.Errorf("messaging: %w", err)
	}
	messagingID := int64Value(out["id"])
	reason := strArg(out, "status_reason")
	// Messaging reports a provider rejection as a normal result with a
	// failed status, not as an error.
	switch status := strArg(out, "status"); status {
	case "failed", "rejected":
		if reason == "" {
			reason = "the provider rejected this message"
		}
		return dbRecipientMarkFailedMessage(ctx.AppDB(), pid, r.ID, messagingID, reason)
	case "suppressed":
		return dbRecipientMarkSkipped(ctx.AppDB(), pid, r.ID, "messaging suppression")
	case "pending":
		if err := dbRecipientMarkSent(ctx.AppDB(), pid, r.ID, messagingID); err != nil {
			return err
		}
		if _, err := ctx.AppDB().Exec(`UPDATE campaign_recipients SET error=? WHERE id=? AND project_id=?`,
			truncate("not confirmed by the provider: "+reason, 500), r.ID, pid); err != nil {
			return err
		}
	default:
		if err := dbRecipientMarkSent(ctx.AppDB(), pid, r.ID, messagingID); err != nil {
			return err
		}
		// A deduplicated retry can return a message that already moved on.
		if known := campaignRecipientStatusForMessageEvent(status); known != "" {
			if _, _, err := dbRecipientApplyMessageEvent(ctx.AppDB(), pid, messagingID, "", known, "", reason); err != nil {
				return err
			}
		}
	}
	return applyEarlyEvents(ctx, pid, messagingID)
}

func unsubscribeURL(ctx *sdk.AppCtx, token string) string {
	base := publicBaseURL(ctx)
	if base == "" {
		base = "/api/apps/campaigns"
	}
	base = strings.TrimRight(base, "/")
	return base + "/unsubscribe?t=" + url.QueryEscape(token)
}

// ─── Cross-app helpers (CRM / messaging / jobs) ───────────────────

// pendingAudienceInfo resolves the live audience only while it still decides who
// gets the campaign. Afterwards the recipient rows are the record.
func pendingAudienceInfo(ctx *sdk.AppCtx, pid string, c *Campaign) *AudienceInfo {
	switch c.Status {
	case StatusDraft, StatusScheduled, StatusFailed:
		return campaignAudienceInfo(ctx, pid, c, 10)
	}
	return nil
}

func campaignAudienceInfo(ctx *sdk.AppCtx, pid string, c *Campaign, limit int) *AudienceInfo {
	if c == nil {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	var kind string
	var id int64
	if c.SegmentID != nil && *c.SegmentID != 0 {
		kind, id = "segment", *c.SegmentID
	} else if c.ListID != nil && *c.ListID != 0 {
		kind, id = "list", *c.ListID
	} else {
		return nil
	}
	info := &AudienceInfo{Kind: kind, ID: id}
	page, err := resolveCampaignAudiencePage(ctx, pid, c, 0, limit, true)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Count = page.EligibleCount
	info.RawCount = page.RawCount
	info.EligibleCount = page.EligibleCount
	info.ExcludedCount = page.ExcludedCount
	info.ExcludedByReason = page.ExcludedByReason
	info.Recipients = page.Recipients
	for _, recipient := range page.Recipients {
		info.ContactIDs = append(info.ContactIDs, recipient.ContactID)
	}
	return info
}

func resolveCampaignAudiencePage(ctx *sdk.AppCtx, pid string, c *Campaign, afterID int64, limit int, includeCounts bool) (*campaignAudiencePage, error) {
	if c == nil {
		return nil, errors.New("campaign required")
	}
	args := map[string]any{
		"_project_id": pid, "channel": c.Channel, "limit": limit,
		"after_contact_id": afterID, "include_counts": includeCounts,
	}
	if c.SegmentID != nil && *c.SegmentID != 0 {
		args["segment_id"] = *c.SegmentID
	} else if c.ListID != nil && *c.ListID != 0 {
		args["list_id"] = *c.ListID
	} else {
		return nil, errors.New("no audience source")
	}
	var out campaignAudiencePage
	if err := ctx.PlatformAPI().CallAppResult("crm", "contacts_resolve_audience", args, &out); err != nil {
		return nil, fmt.Errorf("crm.contacts_resolve_audience: %w", err)
	}
	return &out, nil
}

func resolveCampaignContact(ctx *sdk.AppCtx, pid, channel string, contactID int64) (CampaignAudienceRecipient, string, error) {
	var out campaignAudiencePage
	err := ctx.PlatformAPI().CallAppResult("crm", "contacts_resolve_audience", map[string]any{
		"_project_id": pid, "channel": channel, "contact_id": contactID,
		"limit": 1, "include_counts": false, "include_automated": false,
	}, &out)
	if err != nil {
		return CampaignAudienceRecipient{}, "", err
	}
	if len(out.Recipients) > 0 {
		return out.Recipients[0], "", nil
	}
	if len(out.Exclusions) > 0 {
		return CampaignAudienceRecipient{}, out.Exclusions[0].Reason, nil
	}
	return CampaignAudienceRecipient{}, "not_found", nil
}

// callMessagingSend invokes messaging.send_message and returns the
// unwrapped JSON-RPC envelope payload as a map.
func callMessagingSend(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("messaging", "send_message", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// callCRMResult is a thin wrapper for crm tool invocations. Returns
// the unwrapped JSON-RPC payload as map[string]any.
func callCRMResult(ctx *sdk.AppCtx, tool string, args map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := ctx.PlatformAPI().CallAppResult("crm", tool, args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) handleMessageEvent(ctx *sdk.AppCtx, ev sdk.Event) error {
	pid := ev.ProjectID
	if pid == "" {
		pid = ctx.CurrentProject()
	}
	if pid == "" {
		return errors.New("message.event missing project_id")
	}
	messageID := int64Value(ev.Data["message_id"])
	if messageID == 0 {
		messageID = int64Value(ev.Data["id"])
	}
	status := campaignRecipientStatusForMessageEvent(strArg(ev.Data, "kind"))
	if messageID == 0 || status == "" {
		return nil
	}
	rec, changed, err := dbRecipientApplyMessageEvent(ctx.AppDB(), pid, messageID, "", status,
		strArg(ev.Data, "occurred_at"), strArg(ev.Data, "reason"))
	if err != nil {
		return err
	}
	if !changed || rec == nil {
		known, err := dbRecipientByMessagingID(ctx.AppDB(), pid, messageID, "")
		if err != nil || known != nil {
			return err
		}
		saved, err := dbEarlyEventSave(ctx.AppDB(), pid, messageID, strArg(ev.Data, "kind"),
			strArg(ev.Data, "occurred_at"), strArg(ev.Data, "reason"))
		if err != nil || !saved {
			return err
		}
		// The send may have been recorded between the two lookups.
		if known, err = dbRecipientByMessagingID(ctx.AppDB(), pid, messageID, ""); err != nil || known == nil {
			return err
		}
		return applyEarlyEvents(ctx, pid, messageID)
	}
	emitRecipientUpdated(ctx, rec, messageID, strArg(ev.Data, "kind"))
	return nil
}

func emitRecipientUpdated(ctx *sdk.AppCtx, rec *Recipient, messageID int64, eventKind string) {
	ctx.Emit("campaign.recipient_updated", map[string]any{
		"campaign_id":  rec.CampaignID,
		"recipient_id": rec.ID,
		"messaging_id": messageID,
		"status":       rec.Status,
		"event_kind":   eventKind,
		"address":      rec.Address,
	})
}

func campaignRecipientStatusForMessageEvent(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "delivered", "opened", "clicked":
		if strings.EqualFold(strings.TrimSpace(kind), "opened") {
			return RecipOpened
		}
		if strings.EqualFold(strings.TrimSpace(kind), "clicked") {
			return RecipClicked
		}
		return RecipDelivered
	case "bounced":
		return RecipBounced
	case "complained":
		return RecipComplained
	case "failed", "rejected", "rendering_failed":
		return RecipFailed
	default:
		return ""
	}
}

func shouldApplyCampaignRecipientStatus(current, next string) bool {
	if next == "" || current == next {
		return false
	}
	if current == RecipBounced || current == RecipComplained || current == RecipFailed || current == RecipSkipped || current == RecipUnsubscribed {
		return false
	}
	if next == RecipDelivered && (current == RecipOpened || current == RecipClicked) {
		return false
	}
	if next == RecipOpened && current == RecipClicked {
		return false
	}
	return true
}

func callMessagingMessageEvents(ctx *sdk.AppCtx, pid string, messagingID int64) ([]map[string]any, string, error) {
	var out struct {
		Found   bool             `json:"found"`
		Message map[string]any   `json:"message"`
		Events  []map[string]any `json:"events"`
	}
	if err := ctx.PlatformAPI().CallAppResult("messaging", "message_get", map[string]any{
		"_project_id": pid,
		"id":          messagingID,
	}, &out); err != nil {
		return nil, "", err
	}
	if !out.Found {
		return nil, "", nil
	}
	return out.Events, strArg(out.Message, "status"), nil
}

func int64Value(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	default:
		return 0
	}
}

// publicBaseURL returns the URL prefix tracking links use. Reads
// install config first, falls back to platform's reverse-proxy URL.
func publicBaseURL(ctx *sdk.AppCtx) string {
	if v := strings.TrimSpace(ctx.Config().Get("public_base_url")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if info, err := ctx.PlatformInfo(); err == nil && info != nil {
		if v := strings.TrimSpace(info.PublicURL); v != "" {
			return strings.TrimRight(v, "/") + "/api/apps/campaigns"
		}
	}
	// Last-resort dashboard-relative fallback. Operators should set
	// public_base_url or run on a platform that exposes PublicURL for
	// externally delivered email.
	return "/api/apps/campaigns"
}

// ─── Jobs integration ─────────────────────────────────────────────

func scheduleMaterialiseJob(ctx *sdk.AppCtx, pid string, c *Campaign, scheduledAt string) (int64, error) {
	args := map[string]any{
		"_project_id": pid,
		"name":        fmt.Sprintf("campaign-%d-materialise", c.ID),
		"owner_app":   "campaigns",
		"schedule": map[string]any{
			"kind":   "once",
			"run_at": scheduledAt,
		},
		"target": map[string]any{
			"kind": "app_tool",
			"app":  "campaigns",
			"tool": "campaigns_materialise",
			"input": map[string]any{
				"_project_id": pid,
				"id":          c.ID,
			},
		},
		"max_retries": 3,
	}
	return callJobsSchedule(ctx, args)
}

func startTickJob(ctx *sdk.AppCtx, pid string, c *Campaign) error {
	tickInterval := int(c.TickIntervalSeconds)
	if tickInterval <= 0 {
		// Read install default config.
		if v := ctx.Config().Get("default_tick_seconds"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				tickInterval = n
			}
		}
	}
	if tickInterval <= 0 {
		tickInterval = 60
	}
	args := map[string]any{
		"_project_id": pid,
		"name":        fmt.Sprintf("campaign-%d-tick", c.ID),
		"owner_app":   "campaigns",
		"schedule": map[string]any{
			"kind":          "every",
			"every_seconds": tickInterval,
		},
		"target": map[string]any{
			"kind": "app_tool",
			"app":  "campaigns",
			"tool": "campaigns_tick",
			"input": map[string]any{
				"_project_id": pid,
				"id":          c.ID,
			},
		},
		"max_retries": 3,
	}
	jobID, err := callJobsSchedule(ctx, args)
	if err != nil {
		return err
	}
	current, _ := dbCampaignGet(ctx.AppDB(), pid, c.ID)
	prefix := ""
	if current != nil && current.JobIDs != "" {
		prefix = current.JobIDs + ","
	}
	return dbCampaignSetJobIDs(ctx.AppDB(), pid, c.ID, prefix+fmt.Sprintf("%d", jobID))
}

// callJobsSchedule wraps the jobs MCP tool. Returns the job id.
func callJobsSchedule(ctx *sdk.AppCtx, args map[string]any) (int64, error) {
	var out struct {
		Job struct {
			ID int64 `json:"id"`
		} `json:"job"`
	}
	if err := ctx.PlatformAPI().CallAppResult("jobs", "jobs_schedule", args, &out); err != nil {
		return 0, err
	}
	return out.Job.ID, nil
}

// cancelOwnedJobs cancels every job id stored in c.JobIDs. Best-
// effort; failure to cancel one doesn't block the others.
func cancelOwnedJobs(ctx *sdk.AppCtx, pid string, c *Campaign) {
	if c == nil || c.JobIDs == "" {
		return
	}
	for _, s := range strings.Split(c.JobIDs, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			continue
		}
		if _, err := ctx.PlatformAPI().CallApp("jobs", "jobs_cancel",
			map[string]any{"_project_id": pid, "id": id}); err != nil {
			ctx.Logger().Warn("cancelOwnedJobs: cancel failed", "id", id, "err", err.Error())
		}
	}
}

// ─── HTTP wrappers ────────────────────────────────────────────────

func (a *App) handleHTTPCampaignsList(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	includeArchived := q.Get("include_archived") == "1" || q.Get("include_archived") == "true"
	out, err := dbCampaignsList(globalCtx.AppDB(), pid, q.Get("status"), q.Get("channel"), includeArchived)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"campaigns": campaignSummaries(out), "count": len(out)})
}

func (a *App) handleHTTPCampaignsCreate(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	body["_project_id"] = pid
	out, err := a.toolCampaignsCreate(globalCtx, body)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPCampaignGet(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := dbCampaignGet(globalCtx.AppDB(), pid, id)
	if err != nil || c == nil {
		httpErr(w, http.StatusNotFound, "campaign not found")
		return
	}
	stats, _ := dbRecipientStats(globalCtx.AppDB(), pid, id)
	c.Stats = stats
	c.Audience = pendingAudienceInfo(globalCtx, pid, c)
	httpJSON(w, map[string]any{"campaign": c})
}

func (a *App) handleHTTPCampaignUpdate(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var patch map[string]any
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	out, err := a.toolCampaignsUpdate(globalCtx, map[string]any{"_project_id": pid, "id": id, "patch": patch})
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPCampaignDelete(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := a.toolCampaignsDelete(globalCtx, map[string]any{"_project_id": pid, "id": id})
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleHTTPRecipientsList(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, offset = recipientPage(limit, offset)
	out, total, err := dbRecipientsPage(globalCtx.AppDB(), pid, id, q.Get("status"), limit, offset)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"recipients": out, "count": len(out), "total": total, "offset": offset})
}

func (a *App) handleHTTPStats(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	stats, err := dbRecipientStats(globalCtx.AppDB(), pid, id)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stats": stats})
}

// One-shot lifecycle wrappers — all just thin forwarders to the MCP
// handlers so the panel can use a unified API helper.

func (a *App) handleHTTPSchedule(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "schedule")
}
func (a *App) handleHTTPStartNow(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "start_now")
}
func (a *App) handleHTTPPause(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "pause")
}
func (a *App) handleHTTPResume(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "resume")
}
func (a *App) handleHTTPCancel(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "cancel")
}
func (a *App) handleHTTPSendTest(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "send_test")
}
func (a *App) handleHTTPReconcile(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "reconcile")
}
func (a *App) handleHTTPClone(w http.ResponseWriter, r *http.Request, id int64) {
	a.runLifecycle(w, r, id, "clone")
}

func (a *App) runLifecycle(w http.ResponseWriter, r *http.Request, id int64, action string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body == nil {
		body = map[string]any{}
	}
	body["_project_id"] = pid
	body["id"] = id
	var out any
	switch action {
	case "schedule":
		out, err = a.toolCampaignsSchedule(globalCtx, body)
	case "start_now":
		out, err = a.toolCampaignsStartNow(globalCtx, body)
	case "pause":
		out, err = a.toolCampaignsPause(globalCtx, body)
	case "resume":
		out, err = a.toolCampaignsResume(globalCtx, body)
	case "cancel":
		out, err = a.toolCampaignsCancel(globalCtx, body)
	case "send_test":
		out, err = a.toolCampaignsSendTest(globalCtx, body)
	case "clone":
		out, err = a.toolCampaignsClone(globalCtx, body)
	case "reconcile":
		out, err = a.toolCampaignsReconcile(globalCtx, body)
	default:
		httpErr(w, http.StatusBadRequest, "unknown action")
		return
	}
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

// ─── Internal pipeline endpoints (called by jobs) ─────────────────

func (a *App) handleHTTPMaterialise(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := dbCampaignGet(globalCtx.AppDB(), pid, id)
	if err != nil || c == nil {
		httpErr(w, http.StatusNotFound, "campaign not found")
		return
	}
	if c.ArchivedAt != "" || (c.Status != StatusScheduled && c.Status != StatusDraft) {
		// Idempotent guard — jobs may retry.
		httpJSON(w, map[string]any{"ok": true, "status": c.Status, "noop": true})
		return
	}
	if err := materialiseCampaign(globalCtx, pid, c); err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"ok": true})
}

func (a *App) handleHTTPTick(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := dbCampaignGet(globalCtx.AppDB(), pid, id)
	if err != nil || c == nil {
		httpErr(w, http.StatusNotFound, "campaign not found")
		return
	}
	if err := tickCampaign(globalCtx, pid, c); err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"ok": true})
}

// ─── Public unsubscribe ───────────────────────────────────────────
//
// Token is a 32-byte random string base64url-encoded (43 chars).
// Generated at materialise-time, persisted, and looked up here. No
// HMAC verification needed because the token itself is the secret.

// Opening the link only shows a button: mail scanners and link previews fetch
// every URL in a message, and used to unsubscribe people who never clicked.
// The button, and a mail client's one-click request, both arrive as POST.
func (a *App) handleHTTPUnsubscribe(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := r.URL.Query().Get("t")
	if token == "" {
		http.Error(w, "missing token", http.StatusBadRequest)
		return
	}
	u, pid, err := dbUnsubscribeTokenLookup(globalCtx.AppDB(), token)
	if err != nil {
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return
	}
	if u == nil {
		http.Error(w, "invalid token", http.StatusNotFound)
		return
	}
	rec, err := dbRecipientByID(globalCtx.AppDB(), pid, u.RecipientID)
	if err != nil || rec == nil {
		http.Error(w, "recipient gone", http.StatusGone)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if u.UsedAt == "" {
		if r.Method != http.MethodPost {
			_, _ = w.Write([]byte(unsubscribeButtonHTML(rec.Address)))
			return
		}
		if err := dbRecipientMarkUnsubscribed(globalCtx.AppDB(), pid, rec.ID); err != nil {
			http.Error(w, "could not save, please try again", http.StatusInternalServerError)
			return
		}
		// Mirror to messaging's suppression list so future campaigns from any
		// sender skip this address. The token stays unused until this works,
		// so the person can retry instead of being told it is done.
		var ignored map[string]any
		if err := globalCtx.PlatformAPI().CallAppResult("messaging", "suppression_add", map[string]any{
			"_project_id": pid,
			"channel":     ChannelEmail,
			"address":     rec.Address,
			"reason":      "unsubscribe",
		}, &ignored); err != nil {
			globalCtx.Logger().Error("unsubscribe: suppression_add failed",
				"campaign_id", u.CampaignID, "recipient_id", u.RecipientID, "err", err.Error())
			http.Error(w, "could not finish, please try again in a minute", http.StatusServiceUnavailable)
			return
		}
		if err := dbUnsubscribeTokenMarkUsed(globalCtx.AppDB(), token); err != nil {
			globalCtx.Logger().Warn("unsubscribe: token not marked used", "err", err.Error())
		}
		globalCtx.EmitWithProject("campaign.unsubscribed", pid, map[string]any{
			"id":           u.CampaignID,
			"campaign_id":  u.CampaignID,
			"recipient_id": u.RecipientID,
			"address":      rec.Address,
		})
	}
	_, _ = w.Write([]byte(unsubscribeConfirmationHTML(rec.Address)))
}

func unsubscribeButtonHTML(addr string) string {
	return unsubscribePageHTML("Unsubscribe", `<h1>Unsubscribe?</h1>
<p>Stop sending emails to <code>`+escapeHTML(addr)+`</code>.</p>
<form method="post"><button type="submit">Unsubscribe</button></form>`)
}

func unsubscribeConfirmationHTML(addr string) string {
	return unsubscribePageHTML("Unsubscribed", `<h1>You're unsubscribed.</h1>
<p>We've removed <code>`+escapeHTML(addr)+`</code> from this list and won't send to it again.</p>
<p>If this was a mistake, reply to any prior message from us and we'll fix it.</p>`)
}

func unsubscribePageHTML(title, content string) string {
	return `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>` + title + `</title>
<style>
body{font-family:system-ui,-apple-system,sans-serif;margin:0;padding:48px 24px;background:#fafafa;color:#222}
.card{max-width:520px;margin:0 auto;background:#fff;border:1px solid #e5e5e5;border-radius:8px;padding:32px}
h1{margin:0 0 12px;font-size:20px}
p{margin:8px 0;line-height:1.5;color:#555}
code{background:#f0f0f0;padding:2px 6px;border-radius:4px;font-size:13px}
button{margin-top:16px;padding:10px 18px;font:inherit;color:#fff;background:#222;border:0;border-radius:6px;cursor:pointer}
</style></head><body>
<div class="card">
` + content + `
</div></body></html>`
}

func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// generateUnsubscribeToken — random 32 bytes, base64url-no-padding.
// Written via dbUnsubscribeTokenCreate during materialise. (For v0.1
// tokens are actually issued lazily — at first send, not at
// materialise — so the unsubscribe footer can include them.)
func generateUnsubscribeToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}
