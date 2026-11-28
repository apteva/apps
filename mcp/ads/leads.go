package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Lead sync pulls submissions from provider lead forms, stores each one once
// per project with its ad attribution, and, when CRM is bound, creates the
// contact and an opportunity. CRM stays an optional dependency: without it,
// leads are stored and listed here and nothing errors.
//
// Each provider plugs in through leadSource. Today Meta (instant forms) and
// Google (lead-form assets) implement it; other networks report that lead
// sync is unavailable.

const (
	leadStatusNew        = "new"
	leadStatusSynced     = "synced"
	leadStatusSyncFailed = "sync_failed"

	leadMaxPagesPerForm  = 20
	leadMaxCRMAttempts   = 10
	leadRetryBatch       = 25
	leadDefaultBackfill  = 0
	leadMaxBackfillDays  = 90
	leadGoogleDateLayout = "2006-01-02 15:04:05-07:00"
)

// leadAnswer is one answered question. Key is a normalized standard key
// (full_name, email, phone, ...) or "custom" for free questions.
type leadAnswer struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type leadConsent struct {
	Key     string `json:"key"`
	Label   string `json:"label,omitempty"`
	Checked bool   `json:"checked"`
}

// normalizedLead is the provider-neutral shape every leadSource returns.
type normalizedLead struct {
	ProviderLeadID string
	SubmittedAt    time.Time
	CampaignID     string
	CampaignName   string
	AdSetID        string
	AdSetName      string
	AdID           string
	AdName         string
	Answers        []leadAnswer
	Consent        []leadConsent
	ClickID        string
	IsTest         bool
}

type leadSyncForm struct {
	ID             int64
	ProjectID      string
	AdAccountID    int64
	Platform       string
	NativeFormID   string
	FormResourceID int64
	FormName       string
	Cursor         time.Time
}

// leadSource is implemented by adapters whose provider exposes submitted
// leads. fetch returns leads submitted strictly after `since`.
type leadSource interface {
	FetchLeads(a *App, ctx *sdk.AppCtx, acct *adAccount, form leadSyncForm, since time.Time) ([]normalizedLead, map[string]any)
}

var leadSources = map[string]leadSource{
	"meta":   metaLeadSource{},
	"google": googleLeadSource{},
}

// ─── Standard answer keys ──────────────────────────────────────────

var leadStandardKeys = map[string]string{
	"full_name": "full_name", "name": "full_name",
	"first_name": "first_name", "last_name": "last_name",
	"email": "email", "work_email": "email",
	"phone": "phone", "phone_number": "phone", "work_phone": "phone",
	"city": "city", "state": "state", "province": "state", "region": "state", "country": "country",
	"zip_code": "postal_code", "zip": "postal_code", "post_code": "postal_code", "postal_code": "postal_code",
	"company_name": "company_name", "company": "company_name",
	"job_title": "job_title",
	"street_address": "street_address",
}

func standardLeadKey(raw string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	if mapped, ok := leadStandardKeys[key]; ok {
		return mapped
	}
	return ""
}

func leadAnswerValue(answers []leadAnswer, key string) string {
	for _, answer := range answers {
		if answer.Key == key && strings.TrimSpace(answer.Value) != "" {
			return strings.TrimSpace(answer.Value)
		}
	}
	return ""
}

func leadContactFields(answers []leadAnswer) (fullName, email, phone string) {
	fullName = leadAnswerValue(answers, "full_name")
	if fullName == "" {
		fullName = strings.TrimSpace(leadAnswerValue(answers, "first_name") + " " + leadAnswerValue(answers, "last_name"))
	}
	return fullName, strings.ToLower(leadAnswerValue(answers, "email")), leadAnswerValue(answers, "phone")
}

// ─── Meta ──────────────────────────────────────────────────────────

type metaLeadSource struct{}

const metaLeadFields = "id,created_time,field_data,ad_id,ad_name,adset_id,adset_name,campaign_id,campaign_name,form_id,is_organic,custom_disclaimer_responses"

// Meta returns form leads newest first. The catalog's leads_get has no
// time filter, so pages are read until a lead at or before the cursor.
func (metaLeadSource) FetchLeads(a *App, ctx *sdk.AppCtx, acct *adAccount, form leadSyncForm, since time.Time) ([]normalizedLead, map[string]any) {
	input := map[string]any{"objectId": form.NativeFormID, "fields": metaLeadFields, "limit": 100}
	out := []normalizedLead{}
	after := ""
	for page := 0; page < leadMaxPagesPerForm; page++ {
		if after != "" {
			input["after"] = after
		} else {
			delete(input, "after")
		}
		parsed, errOut := a.execIntegrationTool(ctx, acct, "leads_get", input)
		if errOut != nil {
			return nil, errOut
		}
		reachedCursor := false
		for _, raw := range anySlice(asMap(parsed)["data"]) {
			lead, ok := normalizeMetaLead(asMap(raw))
			if !ok {
				continue
			}
			if !lead.SubmittedAt.After(since) {
				reachedCursor = true
				continue
			}
			out = append(out, lead)
		}
		next := metaNextCursor(parsed)
		if reachedCursor || next == "" || next == after || firstString(mapAt(asMap(parsed), "paging"), "next") == "" {
			return out, nil
		}
		after = next
	}
	return out, nil
}

func parseMetaTime(value string) time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range []string{"2006-01-02T15:04:05-0700", time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func normalizeMetaLead(row map[string]any) (normalizedLead, bool) {
	lead := normalizedLead{
		ProviderLeadID: firstString(row, "id"),
		SubmittedAt:    parseMetaTime(firstString(row, "created_time")),
		CampaignID:     firstString(row, "campaign_id"), CampaignName: firstString(row, "campaign_name"),
		AdSetID: firstString(row, "adset_id"), AdSetName: firstString(row, "adset_name"),
		AdID: firstString(row, "ad_id"), AdName: firstString(row, "ad_name"),
	}
	if lead.ProviderLeadID == "" || lead.SubmittedAt.IsZero() {
		return lead, false
	}
	for _, raw := range anySlice(row["field_data"]) {
		field := asMap(raw)
		name := firstString(field, "name")
		values := []string{}
		for _, value := range anySlice(field["values"]) {
			if text := strings.TrimSpace(toString(value)); text != "" {
				values = append(values, text)
			}
		}
		key := standardLeadKey(name)
		if key == "" {
			key = "custom"
		}
		lead.Answers = append(lead.Answers, leadAnswer{Key: key, Label: name, Value: strings.Join(values, ", ")})
	}
	for _, raw := range anySlice(row["custom_disclaimer_responses"]) {
		item := asMap(raw)
		checked := false
		switch value := item["is_checked"].(type) {
		case bool:
			checked = value
		case string:
			checked = value == "1" || strings.EqualFold(value, "true")
		case float64:
			checked = value != 0
		}
		lead.Consent = append(lead.Consent, leadConsent{Key: firstString(item, "checkbox_key"), Checked: checked})
	}
	return lead, true
}

// ─── Google ────────────────────────────────────────────────────────

type googleLeadSource struct{}

// GAQL compares submission_date_time in the account's own timezone, so the
// query filters by day (one day of slack) and the exact cursor is applied
// here; the leads table's unique key absorbs any overlap.
func (googleLeadSource) FetchLeads(a *App, ctx *sdk.AppCtx, acct *adAccount, form leadSyncForm, since time.Time) ([]normalizedLead, map[string]any) {
	day := since.Add(-24 * time.Hour).UTC().Format("2006-01-02")
	query := fmt.Sprintf("SELECT lead_form_submission_data.id, lead_form_submission_data.asset, lead_form_submission_data.campaign, "+
		"lead_form_submission_data.ad_group, lead_form_submission_data.ad_group_ad, lead_form_submission_data.gclid, "+
		"lead_form_submission_data.submission_date_time, lead_form_submission_data.lead_form_submission_fields, "+
		"lead_form_submission_data.custom_lead_form_submission_fields "+
		"FROM lead_form_submission_data WHERE lead_form_submission_data.asset = '%s' "+
		"AND lead_form_submission_data.submission_date_time >= '%s' "+
		"ORDER BY lead_form_submission_data.submission_date_time", gaqlString(form.NativeFormID), day)
	input := map[string]any{"customer_id": acct.NativeAccountID, "query": query}
	out := []normalizedLead{}
	pageToken := ""
	for page := 0; page < leadMaxPagesPerForm; page++ {
		if pageToken != "" {
			input["page_token"] = pageToken
		} else {
			delete(input, "page_token")
		}
		parsed, errOut := a.execIntegrationTool(ctx, acct, "search", input)
		if errOut != nil {
			return nil, errOut
		}
		for _, row := range resultRows(parsed) {
			lead, ok := normalizeGoogleLead(mapAtEither(row, "leadFormSubmissionData", "lead_form_submission_data"))
			if ok && lead.SubmittedAt.After(since) {
				out = append(out, lead)
			}
		}
		next := googleNextPageToken(parsed)
		if next == "" || next == pageToken {
			break
		}
		pageToken = next
	}
	a.nameGoogleLeadEntities(ctx, acct, out)
	return out, nil
}

func gaqlString(value string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value)
}

func lastPathID(resourceName string) string {
	resourceName = strings.TrimSpace(resourceName)
	if i := strings.LastIndex(resourceName, "/"); i >= 0 {
		resourceName = resourceName[i+1:]
	}
	// ad_group_ad resource names end in <adGroupId>~<adId>.
	if i := strings.LastIndex(resourceName, "~"); i >= 0 {
		resourceName = resourceName[i+1:]
	}
	return resourceName
}

func normalizeGoogleLead(row map[string]any) (normalizedLead, bool) {
	submitted, err := time.Parse(leadGoogleDateLayout, firstString(row, "submissionDateTime", "submission_date_time"))
	lead := normalizedLead{
		ProviderLeadID: firstString(row, "id"),
		SubmittedAt:    submitted.UTC(),
		CampaignID:     lastPathID(firstString(row, "campaign")),
		AdSetID:        lastPathID(firstString(row, "adGroup", "ad_group")),
		AdID:           lastPathID(firstString(row, "adGroupAd", "ad_group_ad")),
		ClickID:        firstString(row, "gclid"),
	}
	if lead.ProviderLeadID == "" || err != nil {
		return lead, false
	}
	fields := anySlice(row["leadFormSubmissionFields"])
	if len(fields) == 0 {
		fields = anySlice(row["lead_form_submission_fields"])
	}
	for _, raw := range fields {
		field := asMap(raw)
		fieldType := firstString(field, "fieldType", "field_type")
		key := standardLeadKey(fieldType)
		if key == "" {
			key = "custom"
		}
		lead.Answers = append(lead.Answers, leadAnswer{Key: key, Label: strings.ToLower(fieldType), Value: firstString(field, "fieldValue", "field_value")})
	}
	custom := anySlice(row["customLeadFormSubmissionFields"])
	if len(custom) == 0 {
		custom = anySlice(row["custom_lead_form_submission_fields"])
	}
	for _, raw := range custom {
		field := asMap(raw)
		lead.Answers = append(lead.Answers, leadAnswer{Key: "custom", Label: firstString(field, "questionText", "question_text"), Value: firstString(field, "fieldValue", "field_value")})
	}
	return lead, true
}

// nameGoogleLeadEntities fills campaign and ad group names. Best effort: a
// failed lookup leaves the ids in place.
func (a *App) nameGoogleLeadEntities(ctx *sdk.AppCtx, acct *adAccount, leads []normalizedLead) {
	campaignIDs, adGroupIDs := map[string]bool{}, map[string]bool{}
	for _, lead := range leads {
		if isDigits(lead.CampaignID) {
			campaignIDs[lead.CampaignID] = true
		}
		if isDigits(lead.AdSetID) {
			adGroupIDs[lead.AdSetID] = true
		}
	}
	lookup := func(entity string, ids map[string]bool) map[string]string {
		names := map[string]string{}
		if len(ids) == 0 {
			return names
		}
		list := make([]string, 0, len(ids))
		for id := range ids {
			list = append(list, id)
		}
		sort.Strings(list)
		query := fmt.Sprintf("SELECT %s.id, %s.name FROM %s WHERE %s.id IN (%s)", entity, entity, entity, entity, strings.Join(list, ","))
		parsed, errOut := a.execIntegrationTool(ctx, acct, "search", map[string]any{"customer_id": acct.NativeAccountID, "query": query})
		if errOut != nil {
			return names
		}
		camel := map[string]string{"campaign": "campaign", "ad_group": "adGroup"}[entity]
		for _, row := range resultRows(parsed) {
			item := mapAtEither(row, camel, entity)
			names[firstString(item, "id")] = firstString(item, "name")
		}
		return names
	}
	campaigns := lookup("campaign", campaignIDs)
	adGroups := lookup("ad_group", adGroupIDs)
	for i := range leads {
		leads[i].CampaignName = campaigns[leads[i].CampaignID]
		leads[i].AdSetName = adGroups[leads[i].AdSetID]
	}
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ─── Sync form registry ───────────────────────────────────────────

// enableLeadSync starts syncing a form for the account's project. It refuses
// when another project already syncs the same provider form.
func (a *App) enableLeadSync(ctx *sdk.AppCtx, acct *adAccount, form *adResource, since time.Time) error {
	if _, ok := leadSources[acct.Platform]; !ok {
		return fmt.Errorf("lead sync is not available for %s lead forms", acct.Platform)
	}
	var owner string
	err := ctx.AppDB().QueryRow(
		`SELECT project_id FROM lead_sync_forms WHERE platform=? AND native_form_id=? AND enabled=1 AND NOT (project_id=? AND ad_account_id=?)`,
		acct.Platform, form.NativeID, acct.ProjectID, acct.ID,
	).Scan(&owner)
	if err == nil {
		return errors.New("this lead form is already synced by another project; disable it there first")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = ctx.AppDB().Exec(
		`INSERT INTO lead_sync_forms (project_id, ad_account_id, platform, native_form_id, form_resource_id, form_name, enabled, cursor_at)
		 VALUES (?, ?, ?, ?, ?, ?, 1, ?)
		 ON CONFLICT(project_id, ad_account_id, native_form_id) DO UPDATE SET
		   enabled=1, form_resource_id=excluded.form_resource_id, form_name=excluded.form_name,
		   cursor_at=CASE WHEN lead_sync_forms.enabled=1 THEN lead_sync_forms.cursor_at ELSE excluded.cursor_at END,
		   last_error='', updated_at=CURRENT_TIMESTAMP`,
		acct.ProjectID, acct.ID, acct.Platform, form.NativeID, form.ID, form.DisplayName, since.UTC().Format(time.RFC3339),
	)
	return err
}

func (a *App) disableLeadSync(ctx *sdk.AppCtx, acct *adAccount, nativeFormID string) error {
	_, err := ctx.AppDB().Exec(
		`UPDATE lead_sync_forms SET enabled=0, updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND ad_account_id=? AND native_form_id=?`,
		acct.ProjectID, acct.ID, nativeFormID,
	)
	return err
}

// enrollManagedLeadForms turns sync on for forms this app created that have
// no sync row yet (forms created before lead sync existed), from now on.
func (a *App) enrollManagedLeadForms(ctx *sdk.AppCtx, projectID string) {
	query := `SELECT r.project_id, r.ad_account_id, r.native_asset_id
	          FROM ad_resources r JOIN ad_accounts acc ON acc.id=r.ad_account_id AND acc.status='active'
	          WHERE r.kind='lead_form' AND r.managed_by_app=1 AND r.status NOT IN ('archived','stale','deleted')
	            AND acc.platform IN ('meta','google')
	            AND NOT EXISTS (SELECT 1 FROM lead_sync_forms f WHERE f.project_id=r.project_id AND f.ad_account_id=r.ad_account_id AND f.native_form_id=r.native_asset_id)`
	args := []any{}
	if projectID != "" {
		query += ` AND r.project_id=?`
		args = append(args, projectID)
	}
	rows, err := ctx.AppDB().Query(query, args...)
	if err != nil {
		return
	}
	type pending struct {
		project string
		account int64
		native  string
	}
	list := []pending{}
	for rows.Next() {
		var item pending
		if rows.Scan(&item.project, &item.account, &item.native) == nil {
			list = append(list, item)
		}
	}
	rows.Close()
	now := a.now()
	for _, item := range list {
		acct, _, errOut := a.resolveAdAccount(ctx, map[string]any{"_project_id": item.project, "ad_account_id": item.account})
		if errOut != nil {
			continue
		}
		form, err := a.resourceByNative(ctx, acct, resourceLeadForm, item.native)
		if err != nil {
			continue
		}
		if err := a.enableLeadSync(ctx, acct, form, now); err != nil {
			ctx.Logger().Info("lead form not enrolled for sync", "form", item.native, "reason", err.Error())
		}
	}
}

func (a *App) resourceByNative(ctx *sdk.AppCtx, acct *adAccount, kind, nativeID string) (*adResource, error) {
	row := ctx.AppDB().QueryRow(
		`SELECT id, ad_account_id, kind, provider_type, native_asset_id,
		        COALESCE(parent_resource_id,0), display_name, status,
		        capabilities_json, metadata_json, managed_by_app,
		        COALESCE(refreshed_at,''), audience_provenance_json
		 FROM ad_resources WHERE project_id=? AND ad_account_id=? AND kind=? AND native_asset_id=?
		 ORDER BY id LIMIT 1`,
		acct.ProjectID, acct.ID, kind, nativeID,
	)
	resource, err := scanResource(row)
	if err != nil {
		return nil, err
	}
	return &resource, nil
}

// ─── Worker ────────────────────────────────────────────────────────

func (a *App) runLeadCollector(runCtx context.Context, ctx *sdk.AppCtx) error {
	a.leadMu.Lock()
	defer a.leadMu.Unlock()
	scope := projectScope(ctx)
	a.enrollManagedLeadForms(ctx, scope)

	query := `SELECT id, project_id, ad_account_id, platform, native_form_id, form_resource_id, form_name, cursor_at
	          FROM lead_sync_forms WHERE enabled=1`
	args := []any{}
	if scope != "" {
		query += ` AND project_id=?`
		args = append(args, scope)
	}
	query += ` ORDER BY COALESCE(last_poll_at,''), id`
	rows, err := ctx.AppDB().Query(query, args...)
	if err != nil {
		return err
	}
	forms := []leadSyncForm{}
	for rows.Next() {
		var form leadSyncForm
		var cursor string
		if err := rows.Scan(&form.ID, &form.ProjectID, &form.AdAccountID, &form.Platform, &form.NativeFormID, &form.FormResourceID, &form.FormName, &cursor); err != nil {
			rows.Close()
			return err
		}
		form.Cursor, _ = time.Parse(time.RFC3339, cursor)
		forms = append(forms, form)
	}
	rows.Close()

	for _, form := range forms {
		if err := runCtx.Err(); err != nil {
			return err
		}
		a.collectFormLeads(ctx, form)
	}
	return a.retryLeadCRMSync(runCtx, ctx, scope)
}

func (a *App) collectFormLeads(ctx *sdk.AppCtx, form leadSyncForm) {
	acct, _, errOut := a.resolveAdAccount(ctx, map[string]any{"_project_id": form.ProjectID, "ad_account_id": form.AdAccountID})
	if errOut != nil {
		return
	}
	// A throttled provider account waits out the shared cooldown.
	if !a.providerCooldownUntil(ctx, acct).IsZero() {
		return
	}
	source, ok := leadSources[acct.Platform]
	if !ok {
		return
	}
	leads, errOut := source.FetchLeads(a, ctx, acct, form, form.Cursor)
	pollAt := a.now().Format(time.RFC3339)
	if errOut != nil {
		_, _ = ctx.AppDB().Exec(`UPDATE lead_sync_forms SET last_poll_at=?, last_error=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, pollAt, mcpErrorMessage(errOut), form.ID)
		return
	}
	sort.Slice(leads, func(i, j int) bool { return leads[i].SubmittedAt.Before(leads[j].SubmittedAt) })
	cursor := form.Cursor
	for _, lead := range leads {
		id, inserted, err := a.storeLead(ctx, acct, form, lead)
		if err != nil {
			ctx.Logger().Warn("store lead failed", "form", form.NativeFormID, "error", err.Error())
			break
		}
		if lead.SubmittedAt.After(cursor) {
			cursor = lead.SubmittedAt
		}
		if !inserted {
			continue
		}
		stored, err := a.loadLead(ctx, form.ProjectID, id)
		if err != nil {
			continue
		}
		a.pushLeadToCRM(ctx, stored)
		if stored, err = a.loadLead(ctx, form.ProjectID, id); err == nil {
			a.emitLeadReceived(ctx, stored)
		}
	}
	_, _ = ctx.AppDB().Exec(
		`UPDATE lead_sync_forms SET cursor_at=?, last_poll_at=?, last_error='', updated_at=CURRENT_TIMESTAMP WHERE id=?`,
		cursor.UTC().Format(time.RFC3339), pollAt, form.ID,
	)
}

func (a *App) storeLead(ctx *sdk.AppCtx, acct *adAccount, form leadSyncForm, lead normalizedLead) (int64, bool, error) {
	answers, _ := json.Marshal(nonNilAnswers(lead.Answers))
	consent, _ := json.Marshal(nonNilConsent(lead.Consent))
	fullName, email, phone := leadContactFields(lead.Answers)
	isTest := 0
	if lead.IsTest {
		isTest = 1
	}
	res, err := ctx.AppDB().Exec(
		`INSERT INTO leads (project_id, ad_account_id, platform, provider_lead_id, native_form_id, form_resource_id, form_name,
		   campaign_id, campaign_name, adset_id, adset_name, ad_id, ad_name, submitted_at, answers_json, consent_json,
		   full_name, email, phone, click_id, is_test, status)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'new')
		 ON CONFLICT(project_id, platform, provider_lead_id) DO NOTHING`,
		acct.ProjectID, acct.ID, acct.Platform, lead.ProviderLeadID, form.NativeFormID, form.FormResourceID, form.FormName,
		lead.CampaignID, lead.CampaignName, lead.AdSetID, lead.AdSetName, lead.AdID, lead.AdName,
		lead.SubmittedAt.UTC().Format(time.RFC3339), string(answers), string(consent), fullName, email, phone, lead.ClickID, isTest,
	)
	if err != nil {
		return 0, false, err
	}
	if changed, _ := res.RowsAffected(); changed == 0 {
		return 0, false, nil
	}
	id, err := res.LastInsertId()
	return id, err == nil, err
}

func nonNilAnswers(values []leadAnswer) []leadAnswer {
	if values == nil {
		return []leadAnswer{}
	}
	return values
}

func nonNilConsent(values []leadConsent) []leadConsent {
	if values == nil {
		return []leadConsent{}
	}
	return values
}

// ─── Stored lead ───────────────────────────────────────────────────

type storedLead struct {
	ID               int64
	ProjectID        string
	AdAccountID      int64
	Platform         string
	ProviderLeadID   string
	NativeFormID     string
	FormResourceID   int64
	FormName         string
	CampaignID       string
	CampaignName     string
	AdSetID          string
	AdSetName        string
	AdID             string
	AdName           string
	SubmittedAt      string
	Answers          []leadAnswer
	Consent          []leadConsent
	FullName         string
	Email            string
	Phone            string
	ClickID          string
	IsTest           bool
	Status           string
	CRMContactID     int64
	CRMOpportunityID int64
	CRMNoteLogged    bool
	CRMAttempts      int
	LastError        string
	CreatedAt        string
}

const leadColumns = `id, project_id, ad_account_id, platform, provider_lead_id, native_form_id, form_resource_id, form_name,
	campaign_id, campaign_name, adset_id, adset_name, ad_id, ad_name, submitted_at, answers_json, consent_json,
	full_name, email, phone, click_id, is_test, status, COALESCE(crm_contact_id,0), COALESCE(crm_opportunity_id,0),
	crm_note_logged, crm_attempts, last_error, created_at`

func scanLead(row rowScanner) (storedLead, error) {
	var lead storedLead
	var answers, consent string
	var isTest, noteLogged int
	err := row.Scan(&lead.ID, &lead.ProjectID, &lead.AdAccountID, &lead.Platform, &lead.ProviderLeadID, &lead.NativeFormID,
		&lead.FormResourceID, &lead.FormName, &lead.CampaignID, &lead.CampaignName, &lead.AdSetID, &lead.AdSetName,
		&lead.AdID, &lead.AdName, &lead.SubmittedAt, &answers, &consent, &lead.FullName, &lead.Email, &lead.Phone,
		&lead.ClickID, &isTest, &lead.Status, &lead.CRMContactID, &lead.CRMOpportunityID, &noteLogged, &lead.CRMAttempts,
		&lead.LastError, &lead.CreatedAt)
	if err != nil {
		return lead, err
	}
	_ = json.Unmarshal([]byte(answers), &lead.Answers)
	_ = json.Unmarshal([]byte(consent), &lead.Consent)
	lead.IsTest, lead.CRMNoteLogged = isTest == 1, noteLogged == 1
	return lead, nil
}

func (a *App) loadLead(ctx *sdk.AppCtx, projectID string, id int64) (storedLead, error) {
	return scanLead(ctx.AppDB().QueryRow(`SELECT `+leadColumns+` FROM leads WHERE project_id=? AND id=?`, projectID, id))
}

func maskEmail(value string) string {
	at := strings.Index(value, "@")
	if at <= 0 {
		return maskTail(value)
	}
	return value[:1] + "***" + value[at:]
}

func maskTail(value string) string {
	runes := []rune(value)
	if len(runes) <= 2 {
		return strings.Repeat("*", len(runes))
	}
	if len(runes) <= 4 {
		return string(runes[:1]) + strings.Repeat("*", len(runes)-1)
	}
	return strings.Repeat("*", len(runes)-2) + string(runes[len(runes)-2:])
}

func (l storedLead) response(includeContact bool) map[string]any {
	out := map[string]any{
		"id": l.ID, "ad_account_id": l.AdAccountID, "platform": l.Platform, "provider_lead_id": l.ProviderLeadID,
		"form_id": l.NativeFormID, "lead_form_resource_id": nullableInt64(l.FormResourceID), "form_name": l.FormName,
		"campaign_id": l.CampaignID, "campaign_name": l.CampaignName, "adset_id": l.AdSetID, "adset_name": l.AdSetName,
		"ad_id": l.AdID, "ad_name": l.AdName, "submitted_at": l.SubmittedAt, "is_test": l.IsTest,
		"status": l.Status, "crm_contact_id": nullableInt64(l.CRMContactID), "crm_opportunity_id": nullableInt64(l.CRMOpportunityID),
		"created_at": l.CreatedAt,
	}
	if l.LastError != "" {
		out["last_error"] = l.LastError
	}
	if includeContact {
		out["full_name"], out["email"], out["phone"] = l.FullName, l.Email, l.Phone
		out["answers"], out["consent"] = nonNilAnswers(l.Answers), nonNilConsent(l.Consent)
		if l.ClickID != "" {
			out["click_id"] = l.ClickID
		}
		return out
	}
	out["full_name"], out["email"], out["phone"] = maskTail(l.FullName), maskEmail(l.Email), maskTail(l.Phone)
	out["answer_count"] = len(l.Answers)
	return out
}

// ─── CRM push ──────────────────────────────────────────────────────

// errCRMUnavailable marks a CRM that is not installed or not bound to this
// install; leads then stay in Ads with status new and nothing errors.
var errCRMUnavailable = errors.New("crm unavailable")

func classifyCRMError(err error) error {
	if err == nil {
		return nil
	}
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "http 403") || strings.Contains(text, "http 404") ||
		strings.Contains(text, "not bound") || strings.Contains(text, "not installed") || strings.Contains(text, "no install") {
		return errCRMUnavailable
	}
	return err
}

func (a *App) crmCall(ctx *sdk.AppCtx, projectID, tool string, input map[string]any, out any) error {
	input["_project_id"] = projectID
	return classifyCRMError(ctx.PlatformAPI().CallAppResult("crm", tool, input, out))
}

func leadSourceTag(platform string) string { return platform + "_lead_form" }

// pushLeadToCRM upserts the contact, finds or opens the opportunity, and logs
// the answers on the contact timeline. Each step's result is saved on the
// lead first, so a retry resumes where the last run stopped instead of
// creating a second opportunity.
func (a *App) pushLeadToCRM(ctx *sdk.AppCtx, lead storedLead) {
	err := a.syncLeadToCRM(ctx, &lead)
	switch {
	case err == nil:
		_, _ = ctx.AppDB().Exec(`UPDATE leads SET status='synced', last_error='', updated_at=CURRENT_TIMESTAMP WHERE id=?`, lead.ID)
	case errors.Is(err, errCRMUnavailable):
		_, _ = ctx.AppDB().Exec(`UPDATE leads SET status='new', last_error='', updated_at=CURRENT_TIMESTAMP WHERE id=? AND status!='synced'`, lead.ID)
	default:
		_, _ = ctx.AppDB().Exec(
			`UPDATE leads SET status='sync_failed', crm_attempts=crm_attempts+1, last_error=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`,
			truncateLeadError(err.Error()), lead.ID,
		)
	}
}

func truncateLeadError(value string) string {
	if len(value) > 500 {
		return value[:500]
	}
	return value
}

func (a *App) syncLeadToCRM(ctx *sdk.AppCtx, lead *storedLead) error {
	pid := lead.ProjectID
	if lead.CRMContactID == 0 {
		kind, value := "email", lead.Email
		if value == "" {
			kind, value = "phone", lead.Phone
		}
		if value == "" {
			return errors.New("lead has no email or phone to match a CRM contact")
		}
		defaults := map[string]any{}
		first, last := leadAnswerValue(lead.Answers, "first_name"), leadAnswerValue(lead.Answers, "last_name")
		if first == "" && last == "" && lead.FullName != "" {
			parts := strings.Fields(lead.FullName)
			first = parts[0]
			if len(parts) > 1 {
				last = strings.Join(parts[1:], " ")
			}
		}
		putNonEmpty(defaults, "first_name", first)
		putNonEmpty(defaults, "last_name", last)
		putNonEmpty(defaults, "display_name", lead.FullName)
		putNonEmpty(defaults, "company", leadAnswerValue(lead.Answers, "company_name"))
		putNonEmpty(defaults, "job_title", leadAnswerValue(lead.Answers, "job_title"))
		var upserted struct {
			Contact struct {
				ID int64 `json:"id"`
			} `json:"contact"`
		}
		if err := a.crmCall(ctx, pid, "contacts_upsert_by_channel", map[string]any{
			"kind": kind, "value": value, "defaults": defaults, "source": leadSourceTag(lead.Platform),
		}, &upserted); err != nil {
			return err
		}
		if upserted.Contact.ID <= 0 {
			return errors.New("CRM did not return a contact id")
		}
		lead.CRMContactID = upserted.Contact.ID
		if _, err := ctx.AppDB().Exec(`UPDATE leads SET crm_contact_id=? WHERE id=?`, lead.CRMContactID, lead.ID); err != nil {
			return err
		}
	}

	if lead.CRMOpportunityID == 0 {
		// One open opportunity per contact and form: a repeat submission, or a
		// retry after a crash, reuses it instead of opening another.
		var found struct {
			Opportunities []struct {
				ID     int64  `json:"id"`
				Source string `json:"source"`
			} `json:"opportunities"`
		}
		if err := a.crmCall(ctx, pid, "opportunities_search", map[string]any{
			"contact_id": lead.CRMContactID, "status": "open", "source_site": lead.FormName, "limit": 20,
		}, &found); err != nil {
			return err
		}
		for _, opportunity := range found.Opportunities {
			if opportunity.Source == leadSourceTag(lead.Platform) {
				lead.CRMOpportunityID = opportunity.ID
				break
			}
		}
		if lead.CRMOpportunityID == 0 {
			var created struct {
				Opportunity struct {
					ID int64 `json:"id"`
				} `json:"opportunity"`
			}
			if err := a.crmCall(ctx, pid, "opportunities_create", map[string]any{
				"contact_id":  lead.CRMContactID,
				"title":       leadOpportunityTitle(*lead),
				"status":      "open",
				"source":      leadSourceTag(lead.Platform),
				"source_site": lead.FormName,
				"note":        "Lead from " + leadProviderName(lead.Platform) + " form " + lead.FormName,
			}, &created); err != nil {
				return err
			}
			if created.Opportunity.ID <= 0 {
				return errors.New("CRM did not return an opportunity id")
			}
			lead.CRMOpportunityID = created.Opportunity.ID
		}
		if _, err := ctx.AppDB().Exec(`UPDATE leads SET crm_opportunity_id=? WHERE id=?`, lead.CRMOpportunityID, lead.ID); err != nil {
			return err
		}
	}

	if !lead.CRMNoteLogged {
		if err := a.crmCall(ctx, pid, "contacts_log_activity", map[string]any{
			"contact_id": lead.CRMContactID, "kind": "note", "body": leadNote(*lead),
			"occurred_at": lead.SubmittedAt, "source": leadSourceTag(lead.Platform),
		}, nil); err != nil {
			return err
		}
		lead.CRMNoteLogged = true
		if _, err := ctx.AppDB().Exec(`UPDATE leads SET crm_note_logged=1 WHERE id=?`, lead.ID); err != nil {
			return err
		}
	}
	return nil
}

func putNonEmpty(dst map[string]any, key, value string) {
	if strings.TrimSpace(value) != "" {
		dst[key] = strings.TrimSpace(value)
	}
}

func leadProviderName(platform string) string {
	switch platform {
	case "meta":
		return "Meta"
	case "google":
		return "Google Ads"
	}
	return platform
}

func leadOpportunityTitle(lead storedLead) string {
	day := lead.SubmittedAt
	if len(day) >= 10 {
		day = day[:10]
	}
	name := lead.FormName
	if name == "" {
		name = leadProviderName(lead.Platform) + " lead form"
	}
	return name + " – " + day
}

func leadNote(lead storedLead) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s lead form: %s\n", leadProviderName(lead.Platform), lead.FormName)
	if lead.IsTest {
		b.WriteString("Test lead\n")
	}
	fmt.Fprintf(&b, "Submitted: %s\n", lead.SubmittedAt)
	if lead.CampaignName != "" || lead.CampaignID != "" {
		fmt.Fprintf(&b, "Campaign: %s\n", firstNonEmpty(lead.CampaignName, lead.CampaignID))
	}
	if lead.AdSetName != "" || lead.AdSetID != "" {
		fmt.Fprintf(&b, "Ad set: %s\n", firstNonEmpty(lead.AdSetName, lead.AdSetID))
	}
	if lead.AdName != "" || lead.AdID != "" {
		fmt.Fprintf(&b, "Ad: %s\n", firstNonEmpty(lead.AdName, lead.AdID))
	}
	if len(lead.Answers) > 0 {
		b.WriteString("\nAnswers:\n")
		for _, answer := range lead.Answers {
			fmt.Fprintf(&b, "- %s: %s\n", firstNonEmpty(answer.Label, answer.Key), answer.Value)
		}
	}
	if len(lead.Consent) > 0 {
		b.WriteString("\nConsent:\n")
		for _, consent := range lead.Consent {
			state := "not checked"
			if consent.Checked {
				state = "checked"
			}
			fmt.Fprintf(&b, "- %s: %s\n", firstNonEmpty(consent.Label, consent.Key), state)
		}
	}
	return strings.TrimSpace(b.String())
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (a *App) retryLeadCRMSync(runCtx context.Context, ctx *sdk.AppCtx, scope string) error {
	query := `SELECT ` + leadColumns + ` FROM leads WHERE status='sync_failed' AND crm_attempts < ?`
	args := []any{leadMaxCRMAttempts}
	if scope != "" {
		query += ` AND project_id=?`
		args = append(args, scope)
	}
	query += ` ORDER BY updated_at, id LIMIT ?`
	args = append(args, leadRetryBatch)
	rows, err := ctx.AppDB().Query(query, args...)
	if err != nil {
		return err
	}
	pending := []storedLead{}
	for rows.Next() {
		lead, err := scanLead(rows)
		if err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, lead)
	}
	rows.Close()
	for _, lead := range pending {
		if err := runCtx.Err(); err != nil {
			return err
		}
		a.pushLeadToCRM(ctx, lead)
	}
	return nil
}

func (a *App) emitLeadReceived(ctx *sdk.AppCtx, lead storedLead) {
	payload := map[string]any{
		"lead_id": lead.ID, "provider_lead_id": lead.ProviderLeadID, "platform": lead.Platform,
		"ad_account_id": lead.AdAccountID, "form_id": lead.NativeFormID, "form_name": lead.FormName,
		"lead_form_resource_id": nullableInt64(lead.FormResourceID),
		"campaign_id":           lead.CampaignID, "campaign_name": lead.CampaignName,
		"submitted_at": lead.SubmittedAt, "is_test": lead.IsTest, "status": lead.Status,
	}
	if lead.CRMOpportunityID > 0 {
		payload["crm_opportunity_id"] = lead.CRMOpportunityID
		payload["crm_contact_id"] = lead.CRMContactID
	}
	ctx.EmitWithProject("lead.received", lead.ProjectID, payload)
}

// ─── MCP tools ─────────────────────────────────────────────────────

func leadListSchema() map[string]any {
	return schemaObject(map[string]any{
		"ad_account_id":         map[string]any{"type": "integer"},
		"lead_form_resource_id": map[string]any{"type": "integer"},
		"campaign_id":           map[string]any{"type": "string"},
		"status":                map[string]any{"type": "string", "enum": []string{leadStatusNew, leadStatusSynced, leadStatusSyncFailed}},
		"since":                 map[string]any{"type": "string", "description": "RFC3339 or YYYY-MM-DD; leads submitted at or after this time."},
		"include_contact":       map[string]any{"type": "boolean", "description": "Return names, emails, phones and answers in full. Masked by default."},
		"limit":                 map[string]any{"type": "integer", "default": 50},
		"offset":                map[string]any{"type": "integer"},
	}, []string{"ad_account_id"})
}

func leadGetSchema() map[string]any {
	return schemaObject(map[string]any{
		"ad_account_id": map[string]any{"type": "integer"},
		"lead_id":       map[string]any{"type": "integer"},
	}, []string{"ad_account_id", "lead_id"})
}

func leadSyncConfigureSchema() map[string]any {
	return schemaObject(map[string]any{
		"ad_account_id":         map[string]any{"type": "integer"},
		"lead_form_resource_id": map[string]any{"type": "integer"},
		"enabled":               map[string]any{"type": "boolean"},
		"backfill_days":         map[string]any{"type": "integer", "description": "When enabling, also pull leads submitted in the last N days (max 90). Default 0: from now on."},
	}, []string{"ad_account_id", "lead_form_resource_id", "enabled"})
}

func leadSyncStatusSchema() map[string]any {
	return schemaObject(map[string]any{"ad_account_id": map[string]any{"type": "integer"}}, []string{"ad_account_id"})
}

func parseLeadSince(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC().Format(time.RFC3339), nil
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed.UTC().Format(time.RFC3339), nil
	}
	return "", errors.New("since must be RFC3339 or YYYY-MM-DD")
}

func (a *App) toolLeadList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	acct, _, errOut := a.resolveAdAccount(ctx, args)
	if errOut != nil {
		return errOut, nil
	}
	where := []string{"project_id=?", "ad_account_id=?"}
	params := []any{acct.ProjectID, acct.ID}
	if formID := int64(intArg(args, "lead_form_resource_id", 0)); formID > 0 {
		where = append(where, "form_resource_id=?")
		params = append(params, formID)
	}
	if campaign := strings.TrimSpace(stringArgAny(args, "campaign_id")); campaign != "" {
		where = append(where, "campaign_id=?")
		params = append(params, campaign)
	}
	if status := strings.TrimSpace(stringArgAny(args, "status")); status != "" {
		where = append(where, "status=?")
		params = append(params, status)
	}
	since, err := parseLeadSince(stringArgAny(args, "since"))
	if err != nil {
		return mcpError(err.Error()), nil
	}
	if since != "" {
		where = append(where, "submitted_at>=?")
		params = append(params, since)
	}
	limit := intArg(args, "limit", 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := intArg(args, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM leads WHERE `+strings.Join(where, " AND "), params...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := ctx.AppDB().Query(`SELECT `+leadColumns+` FROM leads WHERE `+strings.Join(where, " AND ")+
		` ORDER BY submitted_at DESC, id DESC LIMIT ? OFFSET ?`, append(params, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	include, _ := args["include_contact"].(bool)
	data := []map[string]any{}
	for rows.Next() {
		lead, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, lead.response(include))
	}
	return map[string]any{"data": data, "total": total, "limit": limit, "offset": offset}, rows.Err()
}

func (a *App) toolLeadGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	acct, _, errOut := a.resolveAdAccount(ctx, args)
	if errOut != nil {
		return errOut, nil
	}
	lead, err := scanLead(ctx.AppDB().QueryRow(`SELECT `+leadColumns+` FROM leads WHERE project_id=? AND ad_account_id=? AND id=?`,
		acct.ProjectID, acct.ID, int64(intArg(args, "lead_id", 0))))
	if errors.Is(err, sql.ErrNoRows) {
		return mcpError("lead not found in this ad account"), nil
	}
	if err != nil {
		return nil, err
	}
	return lead.response(true), nil
}

func (a *App) toolLeadSyncConfigure(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	acct, _, errOut := a.resolveAdAccount(ctx, args)
	if errOut != nil {
		return errOut, nil
	}
	form, err := a.getResource(ctx, acct, int64(intArg(args, "lead_form_resource_id", 0)))
	if err != nil || form.Kind != resourceLeadForm {
		return mcpError("lead form not found in this ad account"), nil
	}
	enabled, _ := args["enabled"].(bool)
	if !enabled {
		if err := a.disableLeadSync(ctx, acct, form.NativeID); err != nil {
			return nil, err
		}
		return map[string]any{"lead_form_resource_id": form.ID, "enabled": false}, nil
	}
	days := intArg(args, "backfill_days", leadDefaultBackfill)
	if days < 0 || days > leadMaxBackfillDays {
		return mcpError(fmt.Sprintf("backfill_days must be between 0 and %d", leadMaxBackfillDays)), nil
	}
	since := a.now().Add(-time.Duration(days) * 24 * time.Hour)
	// Re-enabling with a backfill rewinds the cursor; already stored leads
	// are skipped by their unique key.
	if days > 0 {
		_, _ = ctx.AppDB().Exec(`UPDATE lead_sync_forms SET enabled=0 WHERE project_id=? AND ad_account_id=? AND native_form_id=?`, acct.ProjectID, acct.ID, form.NativeID)
	}
	if err := a.enableLeadSync(ctx, acct, form, since); err != nil {
		return mcpError(err.Error()), nil
	}
	return map[string]any{"lead_form_resource_id": form.ID, "enabled": true, "since": since.Format(time.RFC3339)}, nil
}

func (a *App) toolLeadSyncStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	acct, _, errOut := a.resolveAdAccount(ctx, args)
	if errOut != nil {
		return errOut, nil
	}
	rows, err := ctx.AppDB().Query(
		`SELECT f.form_resource_id, f.native_form_id, f.form_name, f.enabled, f.cursor_at, COALESCE(f.last_poll_at,''), f.last_error,
		        (SELECT COUNT(*) FROM leads l WHERE l.project_id=f.project_id AND l.ad_account_id=f.ad_account_id AND l.native_form_id=f.native_form_id)
		 FROM lead_sync_forms f WHERE f.project_id=? AND f.ad_account_id=? ORDER BY f.form_name, f.id`, acct.ProjectID, acct.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var resourceID int64
		var native, name, cursor, lastPoll, lastError string
		var enabled, count int
		if err := rows.Scan(&resourceID, &native, &name, &enabled, &cursor, &lastPoll, &lastError, &count); err != nil {
			return nil, err
		}
		item := map[string]any{"lead_form_resource_id": nullableInt64(resourceID), "form_id": native, "form_name": name,
			"enabled": enabled == 1, "cursor": cursor, "last_poll_at": lastPoll, "lead_count": count}
		if lastError != "" {
			item["last_error"] = lastError
		}
		data = append(data, item)
	}
	_, available := leadSources[acct.Platform]
	return map[string]any{"data": data, "lead_sync_available": available}, rows.Err()
}
