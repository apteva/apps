package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

var leadTestNow = time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

func seedLeadForm(t *testing.T, ctx *sdk.AppCtx, project string, accountID int64, platform, providerType, nativeID, name string, managed bool) int64 {
	t.Helper()
	managedValue := 0
	if managed {
		managedValue = 1
	}
	res, err := ctx.AppDB().Exec(
		`INSERT INTO ad_resources
		 (project_id, ad_account_id, platform, native_asset_id, provider_type, kind, display_name, status, capabilities_json, metadata_json, managed_by_app)
		 VALUES (?, ?, ?, ?, ?, 'lead_form', ?, 'active', '["lead_generation"]', '{}', ?)`,
		project, accountID, platform, nativeID, providerType, name, managedValue,
	)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// fakeCRM records CRM calls and behaves like CRM 0.11 for the tools lead
// sync uses.
type fakeCRM struct {
	mu            sync.Mutex
	calls         []callAppCall
	contacts      map[string]int64
	opportunities []map[string]any
	failCreate    error
	unavailable   bool
}

func newFakeCRM() *fakeCRM { return &fakeCRM{contacts: map[string]int64{}} }

func (c *fakeCRM) count(tool string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, call := range c.calls {
		if call.Tool == tool {
			n++
		}
	}
	return n
}

func (c *fakeCRM) respond(appName, tool string, input map[string]any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, callAppCall{AppName: appName, Tool: tool, Input: input})
	if c.unavailable {
		return nil, errors.New("platform /api/apps/callback/apps/crm/call: http 403: app crm is not bound to this install")
	}
	marshal := func(value any) (json.RawMessage, error) {
		raw, _ := json.Marshal(value)
		return raw, nil
	}
	switch tool {
	case "contacts_upsert_by_channel":
		key := toString(input["kind"]) + ":" + toString(input["value"])
		id, ok := c.contacts[key]
		if !ok {
			id = int64(100 + len(c.contacts))
			c.contacts[key] = id
		}
		return marshal(map[string]any{"contact": map[string]any{"id": id}, "was_created": !ok})
	case "opportunities_search":
		out := []map[string]any{}
		for _, opportunity := range c.opportunities {
			if opportunity["contact_id"] == input["contact_id"] && opportunity["source_site"] == input["source_site"] {
				out = append(out, opportunity)
			}
		}
		return marshal(map[string]any{"opportunities": out, "count": len(out)})
	case "opportunities_create":
		if c.failCreate != nil {
			return nil, c.failCreate
		}
		opportunity := map[string]any{"id": int64(500 + len(c.opportunities)), "contact_id": input["contact_id"], "source": input["source"], "source_site": input["source_site"], "title": input["title"]}
		c.opportunities = append(c.opportunities, opportunity)
		return marshal(map[string]any{"opportunity": opportunity})
	case "contacts_log_activity":
		return marshal(map[string]any{"ok": true})
	}
	return json.RawMessage(`{}`), nil
}

func metaLeadsResponse(leads ...string) *sdk.ExecuteResult {
	return executeJSON(`{"data":[` + strings.Join(leads, ",") + `],"paging":{"cursors":{"after":"end"}}}`)
}

func metaLead(id, created, email string) string {
	return `{"id":"` + id + `","created_time":"` + created + `","form_id":"form_1","ad_id":"ad_1","ad_name":"Deep clean A","adset_id":"as_1","adset_name":"Madrid","campaign_id":"c_1","campaign_name":"Nitida leads",` +
		`"field_data":[{"name":"full_name","values":["Ana Lopez"]},{"name":"email","values":["` + email + `"]},{"name":"phone_number","values":["+34600111222"]},{"name":"how_many_rooms?","values":["3"]}],` +
		`"custom_disclaimer_responses":[{"checkbox_key":"marketing","is_checked":"1"}]}`
}

func newLeadTestApp(t *testing.T, platform *recordingPlatform) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	ctx := newAdsCtx(t, platform)
	recorder := tk.NewEmitRecorder()
	ctx.SetEmitter(recorder)
	app := &App{clock: func() time.Time { return leadTestNow }}
	return app, ctx, recorder
}

func TestMetaLeadSyncStoresPushesToCRMAndEmitsOnce(t *testing.T) {
	platform := newRecordingPlatform()
	crm := newFakeCRM()
	platform.callAppResponder = crm.respond
	platform.executeResponder = func(_ int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
		if tool != "leads_get" {
			t.Fatalf("unexpected provider call %s", tool)
		}
		if input["objectId"] != "form_1" {
			t.Fatalf("leads read from the wrong object: %#v", input)
		}
		return metaLeadsResponse(
			metaLead("lead_2", "2026-11-28T10:05:00+0000", "ANA@example.com"),
			metaLead("lead_1", "2026-11-28T10:01:00+0000", "other@example.com"),
			metaLead("lead_0", "2026-11-28T09:00:00+0000", "old@example.com"),
		), nil
	}
	app, ctx, recorder := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	formID := seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", true)

	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	listed, err := app.toolLeadList(ctx, map[string]any{"ad_account_id": accountID})
	if err != nil {
		t.Fatal(err)
	}
	data := listed.(map[string]any)["data"].([]map[string]any)
	if len(data) != 2 {
		t.Fatalf("leads before the enrollment cursor must be skipped: %#v", data)
	}
	newest := data[0]
	if newest["provider_lead_id"] != "lead_2" || newest["status"] != leadStatusSynced || newest["campaign_name"] != "Nitida leads" || newest["ad_name"] != "Deep clean A" {
		t.Fatalf("lead not stored with attribution and CRM sync: %#v", newest)
	}
	if newest["lead_form_resource_id"] != formID {
		t.Fatalf("lead not linked to its form resource: %#v", newest)
	}
	if email := toString(newest["email"]); strings.Contains(email, "ana@") || !strings.HasSuffix(email, "@example.com") {
		t.Fatalf("lead_list must mask contact fields by default: %q", email)
	}

	full, err := app.toolLeadGet(ctx, map[string]any{"ad_account_id": accountID, "lead_id": newest["id"]})
	if err != nil {
		t.Fatal(err)
	}
	lead := full.(map[string]any)
	if lead["email"] != "ana@example.com" || lead["phone"] != "+34600111222" || lead["full_name"] != "Ana Lopez" {
		t.Fatalf("lead_get must return contact fields: %#v", lead)
	}
	if lead["crm_opportunity_id"] == nil || lead["crm_contact_id"] == nil {
		t.Fatalf("CRM ids not written back: %#v", lead)
	}

	if crm.count("opportunities_create") != 2 || crm.count("contacts_log_activity") != 2 {
		t.Fatalf("each new lead should open one opportunity and log one note: %#v", crm.calls)
	}
	for _, call := range crm.calls {
		if call.Input["_project_id"] != "test-proj" {
			t.Fatalf("CRM call not scoped to the lead's project: %#v", call)
		}
		if call.Tool == "opportunities_create" && (call.Input["source"] != "meta_lead_form" || call.Input["source_site"] != "Deep clean") {
			t.Fatalf("opportunity source wrong: %#v", call.Input)
		}
		if call.Tool == "contacts_log_activity" {
			body := toString(call.Input["body"])
			if !strings.Contains(body, "how_many_rooms?: 3") || !strings.Contains(body, "marketing: checked") || !strings.Contains(body, "Ad: Deep clean A") {
				t.Fatalf("note must carry answers, consent and ad names: %s", body)
			}
		}
	}

	events := recorder.EventsByTopic("lead.received")
	if len(events) != 2 {
		t.Fatalf("lead.received must fire once per new lead: %#v", events)
	}
	raw, _ := json.Marshal(events[0].Data)
	if strings.Contains(string(raw), "@example.com") || strings.Contains(string(raw), "+34600") || strings.Contains(string(raw), "Ana") {
		t.Fatalf("lead.received must not carry contact details: %s", raw)
	}
	if !strings.Contains(string(raw), "crm_opportunity_id") {
		t.Fatalf("lead.received should carry the CRM opportunity id: %s", raw)
	}

	// A second run sees the same leads: nothing new is stored, pushed or emitted.
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	_ = ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM leads`).Scan(&count)
	if count != 2 || crm.count("opportunities_create") != 2 || len(recorder.EventsByTopic("lead.received")) != 2 {
		t.Fatalf("re-running the worker duplicated work: leads=%d creates=%d events=%d", count, crm.count("opportunities_create"), len(recorder.EventsByTopic("lead.received")))
	}
}

func TestLeadSyncReusesOpenOpportunityForRepeatSubmission(t *testing.T) {
	platform := newRecordingPlatform()
	crm := newFakeCRM()
	platform.callAppResponder = crm.respond
	platform.executeResponder = func(_ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
		return metaLeadsResponse(
			metaLead("lead_b", "2026-11-28T10:06:00+0000", "ana@example.com"),
			metaLead("lead_a", "2026-11-28T10:02:00+0000", "ana@example.com"),
		), nil
	}
	app, ctx, _ := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", true)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if crm.count("opportunities_create") != 1 || len(crm.contacts) != 1 {
		t.Fatalf("same email twice must give one contact and one opportunity: contacts=%d creates=%d", len(crm.contacts), crm.count("opportunities_create"))
	}
	if crm.count("contacts_log_activity") != 2 {
		t.Fatalf("each submission still logs its answers: %d", crm.count("contacts_log_activity"))
	}
	var synced int
	_ = ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM leads WHERE status='synced' AND crm_opportunity_id=500`).Scan(&synced)
	if synced != 2 {
		t.Fatalf("both leads should point at the one opportunity: %d", synced)
	}
}

func TestLeadSyncWithoutCRMStoresLeadsAndDoesNotError(t *testing.T) {
	platform := newRecordingPlatform()
	crm := newFakeCRM()
	crm.unavailable = true
	platform.callAppResponder = crm.respond
	platform.executeResponder = func(_ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
		return metaLeadsResponse(metaLead("lead_1", "2026-11-28T10:01:00+0000", "ana@example.com")), nil
	}
	app, ctx, recorder := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", true)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	var status, lastError string
	if err := ctx.AppDB().QueryRow(`SELECT status, last_error FROM leads`).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != leadStatusNew || lastError != "" {
		t.Fatalf("without CRM the lead stays new with no error: status=%s error=%s", status, lastError)
	}
	if len(recorder.EventsByTopic("lead.received")) != 1 {
		t.Fatal("lead.received must still fire without CRM")
	}
	// No retry loop against a missing CRM.
	before := len(crm.calls)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(crm.calls) != before {
		t.Fatalf("leads without CRM must not be retried: %d -> %d calls", before, len(crm.calls))
	}
}

func TestLeadSyncCRMFailureRetriesOnLaterRunWithoutDuplicates(t *testing.T) {
	platform := newRecordingPlatform()
	crm := newFakeCRM()
	crm.failCreate = errors.New("platform /api/apps/callback/apps/crm/call: http 502: target unreachable")
	platform.callAppResponder = crm.respond
	platform.executeResponder = func(_ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
		return metaLeadsResponse(metaLead("lead_1", "2026-11-28T10:01:00+0000", "ana@example.com")), nil
	}
	app, ctx, recorder := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", true)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	var contactID int64
	_ = ctx.AppDB().QueryRow(`SELECT status, COALESCE(crm_contact_id,0) FROM leads`).Scan(&status, &contactID)
	if status != leadStatusSyncFailed || contactID == 0 {
		t.Fatalf("CRM failure must mark sync_failed and keep the contact step: status=%s contact=%d", status, contactID)
	}

	crm.mu.Lock()
	crm.failCreate = nil
	crm.mu.Unlock()
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	_ = ctx.AppDB().QueryRow(`SELECT status FROM leads`).Scan(&status)
	if status != leadStatusSynced {
		t.Fatalf("lead should sync on a later run: %s", status)
	}
	if crm.count("contacts_upsert_by_channel") != 1 || len(crm.opportunities) != 1 || crm.count("contacts_log_activity") != 1 {
		t.Fatalf("retry must resume, not redo: upserts=%d opportunities=%d notes=%d", crm.count("contacts_upsert_by_channel"), len(crm.opportunities), crm.count("contacts_log_activity"))
	}
	if len(recorder.EventsByTopic("lead.received")) != 1 {
		t.Fatal("a retried lead must not emit lead.received again")
	}
}

func TestGoogleLeadSyncReadsSubmissionDataGenerically(t *testing.T) {
	platform := newRecordingPlatform()
	crm := newFakeCRM()
	platform.callAppResponder = crm.respond
	queries := []string{}
	platform.executeResponder = func(_ int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
		if tool != "search" {
			t.Fatalf("unexpected provider call %s", tool)
		}
		query := toString(input["query"])
		queries = append(queries, query)
		switch {
		case strings.Contains(query, "FROM lead_form_submission_data"):
			return executeJSON(`{"results":[
				{"leadFormSubmissionData":{"id":"g_9","asset":"customers/123/assets/777","campaign":"customers/123/campaigns/55","adGroup":"customers/123/adGroups/66","adGroupAd":"customers/123/adGroupAds/66~88","gclid":"gclid_x","submissionDateTime":"2026-11-28 11:30:00+01:00",
				 "leadFormSubmissionFields":[{"fieldType":"FULL_NAME","fieldValue":"Luis Perez"},{"fieldType":"EMAIL","fieldValue":"luis@example.com"},{"fieldType":"PHONE_NUMBER","fieldValue":"+34600999888"}],
				 "customLeadFormSubmissionFields":[{"questionText":"Preferred day?","fieldValue":"Monday"}]}},
				{"leadFormSubmissionData":{"id":"g_old","asset":"customers/123/assets/777","submissionDateTime":"2026-11-28 09:30:00+01:00","leadFormSubmissionFields":[{"fieldType":"EMAIL","fieldValue":"old@example.com"}]}}
			]}`), nil
		case strings.Contains(query, "FROM campaign "):
			return executeJSON(`{"results":[{"campaign":{"id":"55","name":"Search leads"}}]}`), nil
		case strings.Contains(query, "FROM ad_group "):
			return executeJSON(`{"results":[{"adGroup":{"id":"66","name":"Deep clean"}}]}`), nil
		}
		return executeJSON(`{"results":[]}`), nil
	}
	app, ctx, _ := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "google", "1234567890")
	seedLeadForm(t, ctx, "test-proj", accountID, "google", "google_lead_form", "customers/123/assets/777", "Quote form", true)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(queries) == 0 || !strings.Contains(queries[0], "lead_form_submission_data.asset = 'customers/123/assets/777'") ||
		!strings.Contains(queries[0], "lead_form_submission_data.submission_date_time >= '2026-11-27'") {
		t.Fatalf("submission query must filter by form and cursor day: %v", queries)
	}
	var count int
	_ = ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM leads`).Scan(&count)
	if count != 1 {
		t.Fatalf("only the lead after the cursor is stored: %d", count)
	}
	lead, err := scanLead(ctx.AppDB().QueryRow(`SELECT ` + leadColumns + ` FROM leads`))
	if err != nil {
		t.Fatal(err)
	}
	if lead.Email != "luis@example.com" || lead.FullName != "Luis Perez" || lead.ClickID != "gclid_x" ||
		lead.CampaignID != "55" || lead.CampaignName != "Search leads" || lead.AdSetName != "Deep clean" || lead.AdID != "88" ||
		lead.SubmittedAt != "2026-11-28T10:30:00Z" || lead.Status != leadStatusSynced {
		t.Fatalf("Google lead not normalized: %#v", lead)
	}
	if leadAnswerValue(lead.Answers, "custom") != "Monday" {
		t.Fatalf("custom answers lost: %#v", lead.Answers)
	}
	for _, call := range crm.calls {
		if call.Tool == "opportunities_create" && call.Input["source"] != "google_lead_form" {
			t.Fatalf("Google leads must use source google_lead_form: %#v", call.Input)
		}
	}
}

func TestLeadFormSyncsIntoOneProjectOnly(t *testing.T) {
	platform := newRecordingPlatform()
	app, ctx, _ := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	formID := seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", false)
	if _, err := ctx.AppDB().Exec(
		`INSERT INTO lead_sync_forms (project_id, ad_account_id, platform, native_form_id, form_name, enabled, cursor_at)
		 VALUES ('other-proj', 999, 'meta', 'form_1', 'Deep clean', 1, ?)`, leadTestNow.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	result, err := app.toolLeadSyncConfigure(ctx, map[string]any{"ad_account_id": accountID, "lead_form_resource_id": formID, "enabled": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mcpErrorTextValue(result.(map[string]any)), "another project") {
		t.Fatalf("a form synced elsewhere must be refused: %#v", result)
	}
	if _, err := ctx.AppDB().Exec(`UPDATE lead_sync_forms SET enabled=0 WHERE project_id='other-proj'`); err != nil {
		t.Fatal(err)
	}
	result, err = app.toolLeadSyncConfigure(ctx, map[string]any{"ad_account_id": accountID, "lead_form_resource_id": formID, "enabled": true, "backfill_days": 7})
	if err != nil {
		t.Fatal(err)
	}
	if result.(map[string]any)["since"] != "2026-11-21T10:00:00Z" {
		t.Fatalf("backfill cursor wrong: %#v", result)
	}
	// Leads stored for another project never show here.
	if _, err := ctx.AppDB().Exec(`INSERT INTO leads (project_id, ad_account_id, platform, provider_lead_id, native_form_id, submitted_at) VALUES ('other-proj', ?, 'meta', 'x', 'form_1', '2026-11-28T10:00:00Z')`, accountID); err != nil {
		t.Fatal(err)
	}
	listed, err := app.toolLeadList(ctx, map[string]any{"ad_account_id": accountID})
	if err != nil {
		t.Fatal(err)
	}
	if total := listed.(map[string]any)["total"]; total != 0 {
		t.Fatalf("another project's leads leaked: %v", total)
	}
}

func TestLeadSyncUnavailableForNetworksWithoutLeadSource(t *testing.T) {
	platform := newRecordingPlatform()
	app, ctx, _ := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "reddit", "t2_acct")
	formID := seedLeadForm(t, ctx, "test-proj", accountID, "reddit", "reddit_lead_form", "rf_1", "Reddit form", false)
	result, err := app.toolLeadSyncConfigure(ctx, map[string]any{"ad_account_id": accountID, "lead_form_resource_id": formID, "enabled": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mcpErrorTextValue(result.(map[string]any)), "not available for reddit") {
		t.Fatalf("expected refusal: %#v", result)
	}
}

func TestLeadCollectorRespectsSharedProviderCooldown(t *testing.T) {
	platform := newRecordingPlatform()
	calls := 0
	platform.executeResponder = func(_ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
		calls++
		return &sdk.ExecuteResult{Success: false, Status: 429, Data: json.RawMessage(`{"error":{"message":"User request limit reached","code":17}}`)}, nil
	}
	app, ctx, _ := newLeadTestApp(t, platform)
	accountID := seedResourceTestAccount(t, ctx, "meta", "act_42")
	seedLeadForm(t, ctx, "test-proj", accountID, "meta", "meta_lead_form", "form_1", "Deep clean", true)
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("a throttled call must not be retried in a loop: %d calls", calls)
	}
	var lastError string
	_ = ctx.AppDB().QueryRow(`SELECT last_error FROM lead_sync_forms`).Scan(&lastError)
	if lastError == "" {
		t.Fatal("the form should record the throttling error")
	}
	if err := app.runLeadCollector(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("the next run must wait out the cooldown: %d calls", calls)
	}
}
