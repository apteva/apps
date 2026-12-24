package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func seedCampaign(t *testing.T, ctx *sdk.AppCtx, status string, recipients int, edit func(*Campaign)) *Campaign {
	t.Helper()
	c := &Campaign{Name: "Test", Channel: ChannelEmail, Subject: "Hello", BodyText: "Real message", SegmentID: ptrInt64(42)}
	if edit != nil {
		edit(c)
	}
	c, err := dbCampaignCreate(ctx.AppDB(), "test-proj", c)
	if err != nil {
		t.Fatal(err)
	}
	rows := []Recipient{}
	for i := 0; i < recipients; i++ {
		rows = append(rows, Recipient{ContactID: int64(100 + i), Address: fmt.Sprintf("p%d@example.test", i), Status: RecipPending})
	}
	if _, err := runRecipientBulk(ctx, "test-proj", c.ID, rows); err != nil {
		t.Fatal(err)
	}
	if status != StatusDraft {
		if c, err = dbCampaignSetStatus(ctx.AppDB(), "test-proj", c.ID, status, "", false, false); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func assertState(t *testing.T, ctx *sdk.AppCtx, id int64, status string, stats map[string]int64) *Campaign {
	t.Helper()
	c, err := dbCampaignGet(ctx.AppDB(), "test-proj", id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dbRecipientStats(ctx.AppDB(), "test-proj", id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != status || (stats != nil && fmt.Sprint(got) != fmt.Sprint(stats)) {
		t.Fatalf("campaign=%s %v error=%q, want %s %v", c.Status, got, c.Error, status, stats)
	}
	return c
}

func tick(t *testing.T, ctx *sdk.AppCtx, c *Campaign) {
	t.Helper()
	if err := tickCampaign(ctx, "test-proj", c); err != nil {
		t.Fatal(err)
	}
}

func TestPlainTextCampaignKeepsItsMessage(t *testing.T) {
	p := &campaignsPlatform{}
	ctx := newCampaignsTestCtx(t, p)
	tick(t, ctx, seedCampaign(t, ctx, StatusSending, 1, nil))
	in := p.callsTo("messaging", "send_message")[0].Input
	if in["body_html"] != "" {
		t.Fatalf("footer-only HTML hides the message: %q", in["body_html"])
	}
	if body := in["body"].(string); !strings.HasPrefix(body, "Real message") || !strings.Contains(body, "Unsubscribe: https://") {
		t.Fatalf("body=%q", body)
	}
	headers := in["headers"].(map[string]any)
	if !strings.HasPrefix(headers["List-Unsubscribe"].(string), "<https://") || headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
		t.Fatalf("headers=%v", headers)
	}
}

func TestHTMLOnlyCampaignGetsReadableText(t *testing.T) {
	text, htmlBody := buildEmailBodies("", `<html><head><title>x</title><style>p{}</style></head><body><h1>Hi &amp; bye</h1><p>Line one<br>two</p></body></html>`, "https://u.test/x")
	if text != "Hi & bye\nLine one\ntwo\n\n--\nUnsubscribe: https://u.test/x" {
		t.Fatalf("text=%q", text)
	}
	if !strings.HasSuffix(htmlBody, "from these messages.</p></body></html>") {
		t.Fatalf("html=%q", htmlBody)
	}
}

func TestArchivingScheduledCampaignStopsIt(t *testing.T) {
	p := &campaignsPlatform{}
	ctx := newCampaignsTestCtx(t, p)
	app := &App{}
	c := seedCampaign(t, ctx, StatusDraft, 0, nil)
	if _, err := app.toolCampaignsSchedule(ctx, map[string]any{"id": c.ID, "scheduled_at": "2030-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolCampaignsDelete(ctx, map[string]any{"id": c.ID}); err != nil {
		t.Fatal(err)
	}
	if len(p.callsTo("jobs", "jobs_cancel")) != 1 {
		t.Fatal("scheduled job was not cancelled")
	}
	_, _ = app.toolCampaignsMaterialise(ctx, map[string]any{"id": c.ID})
	_, _ = app.toolCampaignsTick(ctx, map[string]any{"id": c.ID})
	if n := len(p.callsTo("messaging", "send_message")); n != 0 {
		t.Fatalf("archived campaign sent %d messages", n)
	}
	assertState(t, ctx, c.ID, StatusCancelled, map[string]int64{})
}

func TestCancelAndPauseStopTheRunningBatch(t *testing.T) {
	for _, action := range []string{"cancel", "pause"} {
		t.Run(action, func(t *testing.T) {
			p := &campaignsPlatform{}
			ctx := newCampaignsTestCtx(t, p)
			c := seedCampaign(t, ctx, StatusSending, 10, nil)
			sends := 0
			p.beforeCall = func(_, tool string, _ map[string]any) {
				if tool != "send_message" {
					return
				}
				if sends++; sends == 3 {
					var err error
					if action == "cancel" {
						_, err = (&App{}).toolCampaignsCancel(ctx, map[string]any{"id": c.ID})
					} else {
						_, err = (&App{}).toolCampaignsPause(ctx, map[string]any{"id": c.ID})
					}
					if err != nil {
						t.Error(err)
					}
				}
			}
			tick(t, ctx, c)
			if sends != 3 {
				t.Fatalf("sends=%d after %s during the third", sends, action)
			}
			if action == "cancel" {
				assertState(t, ctx, c.ID, StatusCancelled, map[string]int64{RecipSent: 3, RecipSkipped: 7})
				return
			}
			assertState(t, ctx, c.ID, StatusPaused, map[string]int64{RecipSent: 3, RecipPending: 7})
			if _, err := (&App{}).toolCampaignsResume(ctx, map[string]any{"id": c.ID}); err != nil {
				t.Fatal(err)
			}
			tick(t, ctx, c)
			assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipSent: 10})
		})
	}
}

func TestRestartMidBatchIsRecovered(t *testing.T) {
	ctx := newCampaignsTestCtx(t, &campaignsPlatform{})
	c := seedCampaign(t, ctx, StatusSending, 3, nil)
	if _, err := dbRecipientClaimBatch(ctx.AppDB(), "test-proj", c.ID, 3); err != nil {
		t.Fatal(err)
	}
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSending, map[string]int64{RecipSending: 3}) // lease not over
	if _, err := ctx.AppDB().Exec(`UPDATE campaign_recipients SET last_attempt_at=datetime('now','-5 minutes')`); err != nil {
		t.Fatal(err)
	}
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipSent: 3})
}

func TestLongForgottenBatchIsNotSentLate(t *testing.T) {
	p := &campaignsPlatform{}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusSending, 2, nil)
	if _, err := ctx.AppDB().Exec(`UPDATE campaign_recipients SET status='sending', last_attempt_at=datetime('now','-60 days')`); err != nil {
		t.Fatal(err)
	}
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipFailed: 2})
	if n := len(p.callsTo("messaging", "send_message")); n != 0 {
		t.Fatalf("sent %d stale messages", n)
	}
}

func TestMessagingOutageIsRetried(t *testing.T) {
	p := &campaignsPlatform{callErrors: map[string]error{"messaging.send_message": errors.New("503 restarting")}}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusSending, 20, nil)
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSending, map[string]int64{RecipPending: 20})
	if n := len(p.callsTo("messaging", "send_message")); n != maxConsecutiveTransient {
		t.Fatalf("tried %d sends during an outage", n)
	}
	p.callErrors = nil
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipSent: 20})
}

func TestProviderOutcomeIsRecorded(t *testing.T) {
	for status, want := range map[string]string{
		"failed": RecipFailed, "suppressed": RecipSkipped, "sent": RecipSent, "pending": RecipSent, "bounced": RecipBounced,
	} {
		t.Run(status, func(t *testing.T) {
			p := &campaignsPlatform{replyForCall: func(_, tool string, _ map[string]any) (any, bool) {
				return map[string]any{"id": 9, "status": status, "status_reason": "Illegal address"}, tool == "send_message"
			}}
			ctx := newCampaignsTestCtx(t, p)
			c := seedCampaign(t, ctx, StatusSending, 1, nil)
			tick(t, ctx, c)
			assertState(t, ctx, c.ID, StatusSent, map[string]int64{want: 1})
			rows, _ := dbRecipientsList(ctx.AppDB(), "test-proj", c.ID, "", 1)
			if status == "failed" && rows[0].Error != "Illegal address" {
				t.Fatalf("reason lost: %q", rows[0].Error)
			}
		})
	}
}

func TestSuppressedAddressIsSkippedNotFailed(t *testing.T) {
	p := &campaignsPlatform{callErrors: map[string]error{"messaging.send_message": errors.New(`messaging.send_message: {"code":"recipient_suppressed"} (code=-32000)`)}}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusSending, 8, nil)
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipSkipped: 8})
}

func TestMisconfiguredCampaignPausesInsteadOfFailingEveryone(t *testing.T) {
	p := &campaignsPlatform{callErrors: map[string]error{"messaging.send_message": errors.New("messaging.send_message: sender is not verified (code=-32000)")}}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusSending, 30, nil)
	tick(t, ctx, c)
	got := assertState(t, ctx, c.ID, StatusPaused, map[string]int64{RecipPending: 30})
	if !strings.Contains(got.Error, "sender is not verified") {
		t.Fatalf("error=%q", got.Error)
	}
}

func TestDeliveryEventBeforeSendIsRecorded(t *testing.T) {
	p := &campaignsPlatform{}
	ctx := newCampaignsTestCtx(t, p)
	event := func() error {
		return (&App{}).handleMessageEvent(ctx, sdk.Event{ProjectID: "test-proj", Data: map[string]any{"message_id": 777, "kind": "delivered"}})
	}
	c := seedCampaign(t, ctx, StatusSending, 1, nil)
	p.beforeCall = func(_, tool string, _ map[string]any) {
		if tool == "send_message" {
			if err := event(); err != nil {
				t.Error(err)
			}
		}
	}
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSent, map[string]int64{RecipDelivered: 1})
	// Ordinary mail outside a campaign is not stored.
	if err := (&App{}).handleMessageEvent(ctx, sdk.Event{ProjectID: "test-proj", Data: map[string]any{"message_id": 5, "kind": "delivered"}}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM campaign_early_events`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("early events left=%d err=%v", left, err)
	}
}

func TestLaunchSurvivesCRMOutage(t *testing.T) {
	p := &campaignsPlatform{callErrors: map[string]error{"crm.contacts_resolve_audience": errors.New("502 bad gateway")}}
	ctx := newCampaignsTestCtx(t, p)
	app := &App{}
	c := seedCampaign(t, ctx, StatusScheduled, 0, nil)
	if _, err := app.toolCampaignsMaterialise(ctx, map[string]any{"id": c.ID}); err == nil {
		t.Fatal("Jobs must see the error so it retries")
	}
	if got := assertState(t, ctx, c.ID, StatusScheduled, nil); !strings.Contains(got.Error, "502") {
		t.Fatalf("error=%q", got.Error)
	}
	p.callErrors = nil
	if _, err := app.toolCampaignsMaterialise(ctx, map[string]any{"id": c.ID}); err != nil {
		t.Fatal(err)
	}
	assertState(t, ctx, c.ID, StatusSending, nil)
	if n := len(p.callsTo("messaging", "suppression_check")); n != 0 {
		t.Fatalf("launch made %d per-address calls", n)
	}
}

func TestRefusedLaunchCanBeStartedAgain(t *testing.T) {
	p := &campaignsPlatform{callErrors: map[string]error{"crm.contacts_resolve_audience": errors.New("segment not found (code=-32000)")}}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusDraft, 0, nil)
	if _, err := (&App{}).toolCampaignsStartNow(ctx, map[string]any{"id": c.ID}); err == nil {
		t.Fatal("want error")
	}
	assertState(t, ctx, c.ID, StatusFailed, nil)
	p.callErrors = nil
	if _, err := (&App{}).toolCampaignsStartNow(ctx, map[string]any{"id": c.ID}); err != nil {
		t.Fatal(err)
	}
	assertState(t, ctx, c.ID, StatusSending, nil)
}

func TestSecondStartDoesNotLaunchTwice(t *testing.T) {
	p := &campaignsPlatform{}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusDraft, 0, nil)
	if err := materialiseCampaign(ctx, "test-proj", c); err != nil {
		t.Fatal(err)
	}
	if err := materialiseCampaign(ctx, "test-proj", c); err == nil {
		t.Fatal("stale second start was accepted")
	}
	if n := len(p.callsTo("jobs", "jobs_schedule")); n != 1 {
		t.Fatalf("tick jobs=%d", n)
	}
}

func TestSameAddressIsMailedOnce(t *testing.T) {
	p := &campaignsPlatform{replyForCall: func(_, tool string, in map[string]any) (any, bool) {
		if tool != "contacts_resolve_audience" || in["contact_id"] != nil {
			return nil, false
		}
		return map[string]any{"raw_count": 2, "recipients": []map[string]any{
			{"contact_id": 1, "address": "Same@example.test"}, {"contact_id": 2, "address": "same@example.test"}}}, true
	}}
	ctx := newCampaignsTestCtx(t, p)
	c := seedCampaign(t, ctx, StatusDraft, 0, nil)
	if err := materialiseCampaign(ctx, "test-proj", c); err != nil {
		t.Fatal(err)
	}
	assertState(t, ctx, c.ID, StatusSending, map[string]int64{RecipPending: 1, RecipSkipped: 1})
}

func TestBounceGuardPausesOnceThenRespectsResume(t *testing.T) {
	ctx := newCampaignsTestCtx(t, &campaignsPlatform{})
	c := seedCampaign(t, ctx, StatusSending, 130, func(c *Campaign) { c.BatchSize = 5 })
	if _, err := ctx.AppDB().Exec(`UPDATE campaign_recipients SET status=CASE WHEN contact_id<115 THEN 'bounced' ELSE 'delivered' END WHERE contact_id<200`); err != nil {
		t.Fatal(err)
	}
	tick(t, ctx, c)
	got := assertState(t, ctx, c.ID, StatusPaused, map[string]int64{RecipBounced: 15, RecipDelivered: 85, RecipPending: 30})
	if !strings.Contains(got.Error, "15% of the first 100") {
		t.Fatalf("error=%q", got.Error)
	}
	if _, err := (&App{}).toolCampaignsResume(ctx, map[string]any{"id": c.ID}); err != nil {
		t.Fatal(err)
	}
	tick(t, ctx, c)
	assertState(t, ctx, c.ID, StatusSending, map[string]int64{RecipBounced: 15, RecipDelivered: 85, RecipPending: 25, RecipSent: 5})
}

func TestTemplateIsUsedOrRefused(t *testing.T) {
	templates := []map[string]any{
		{"id": 3, "name": "news", "channel": "email", "subject": "From template", "body_text": "Template text"},
		{"id": 4, "name": "vars", "channel": "email", "body_text": "Hi {{name}}"},
		{"id": 5, "name": "approved", "channel": "whatsapp", "provider_template_id": "HX1"},
	}
	p := &campaignsPlatform{replyForCall: func(_, tool string, _ map[string]any) (any, bool) {
		return map[string]any{"templates": templates}, tool == "template_list"
	}}
	ctx := newCampaignsTestCtx(t, p)
	blank := func(name, channel string) func(*Campaign) {
		return func(c *Campaign) { c.Subject, c.BodyText, c.TemplateName, c.Channel = "", "", name, channel }
	}
	tick(t, ctx, seedCampaign(t, ctx, StatusSending, 1, blank("news", ChannelEmail)))
	in := p.callsTo("messaging", "send_message")[0].Input
	if in["subject"] != "From template" || !strings.HasPrefix(in["body"].(string), "Template text") {
		t.Fatalf("input=%v", in)
	}
	tick(t, ctx, seedCampaign(t, ctx, StatusSending, 1, blank("approved", ChannelWhatsApp)))
	if in := p.callsTo("messaging", "send_message")[1].Input; fmt.Sprint(in["template_id"]) != "5" {
		t.Fatalf("input=%v", in)
	}
	for _, name := range []string{"vars", "missing", ""} {
		if err := checkLaunchable(ctx, "test-proj", seedCampaign(t, ctx, StatusDraft, 0, blank(name, ChannelEmail))); err == nil {
			t.Fatalf("template %q accepted", name)
		}
	}
}

func TestRecoveryWorker(t *testing.T) {
	ctx := newCampaignsTestCtx(t, &campaignsPlatform{})
	set := func(c *Campaign, scheduled, updated string) {
		if _, err := ctx.AppDB().Exec(`UPDATE campaigns SET scheduled_at=`+scheduled+`, updated_at=datetime('now',?) WHERE id=?`, updated, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	stuck := seedCampaign(t, ctx, StatusMaterialising, 0, nil)
	set(stuck, "NULL", "-20 minutes")
	forgotten := seedCampaign(t, ctx, StatusMaterialising, 0, nil)
	set(forgotten, "NULL", "-60 days")
	fresh := seedCampaign(t, ctx, StatusMaterialising, 0, nil)
	overdue := seedCampaign(t, ctx, StatusScheduled, 0, nil)
	set(overdue, "strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 minutes')", "-10 minutes")
	ancient := seedCampaign(t, ctx, StatusScheduled, 0, nil)
	set(ancient, "'2026-01-01T00:00:00Z'", "-10 minutes")
	future := seedCampaign(t, ctx, StatusScheduled, 0, nil)
	set(future, "'2099-01-01T00:00:00Z'", "-10 minutes")
	if err := recoverCampaigns(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	assertState(t, ctx, stuck.ID, StatusSending, nil)
	assertState(t, ctx, forgotten.ID, StatusFailed, nil)
	assertState(t, ctx, fresh.ID, StatusMaterialising, nil)
	assertState(t, ctx, overdue.ID, StatusSending, nil)
	assertState(t, ctx, ancient.ID, StatusFailed, nil)
	assertState(t, ctx, future.ID, StatusScheduled, nil)
}

func TestTimestampsAreMarkedUTCAndListsAreLight(t *testing.T) {
	ctx := newCampaignsTestCtx(t, &campaignsPlatform{})
	seedCampaign(t, ctx, StatusDraft, 5, nil)
	out, err := (&App{}).toolCampaignsList(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	c := out.(map[string]any)["campaigns"].([]*Campaign)[0]
	if !strings.HasSuffix(c.CreatedAt, "Z") || c.BodyText != "" {
		t.Fatalf("campaign=%+v", c)
	}
	page, err := (&App{}).toolCampaignsRecipients(ctx, map[string]any{"id": c.ID, "limit": 2, "offset": 4})
	if err != nil {
		t.Fatal(err)
	}
	if p := page.(map[string]any); p["total"] != int64(5) || p["count"] != 1 || p["has_more"] != false {
		t.Fatalf("page=%v", p)
	}
}

func TestDeliveryEventsUseAnIndex(t *testing.T) {
	ctx := newCampaignsTestCtx(t, &campaignsPlatform{})
	var a, b, c int
	var plan string
	if err := ctx.AppDB().QueryRow(`EXPLAIN QUERY PLAN UPDATE campaign_recipients SET status='x'
		WHERE project_id=? AND messaging_id=?`, "p", 5).Scan(&a, &b, &c, &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "ix_camp_recip_messaging") {
		t.Fatalf("plan=%q", plan)
	}
}

func TestReleaseVersionsMatch(t *testing.T) {
	file, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := sdk.ParseManifest(file)
	if err != nil {
		t.Fatal(err)
	}
	embedded := (&App{}).Manifest()
	if embedded.Version != onDisk.Version || onDisk.Runtime.Source.Ref != "campaigns/v"+onDisk.Version || embedded.Runtime.Source.Ref != onDisk.Runtime.Source.Ref {
		t.Fatalf("embedded %s %s, file %s %s", embedded.Version, embedded.Runtime.Source.Ref, onDisk.Version, onDisk.Runtime.Source.Ref)
	}
}
