// Campaigns v0.1 — bulk-send orchestrator.
//
// Layered on top of CRM (audience source: lists + segments) and
// messaging (the actual sender). Jobs drives the materialise → tick
// loop so this app doesn't need its own scheduler.
//
// File map:
//
//	main.go      — manifest, App struct, MCP/HTTP registration, helpers
//	db.go        — SQL layer (campaigns, recipients, unsubscribe tokens)
//	pipeline.go  — handlers: CRUD, lifecycle, send pipeline, public endpoints
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// ─── Manifest (mirrors apteva.yaml; embedded so the binary is self-
// describing for tooling that can read it without filesystem access) ─

const manifestYAML = `schema: apteva-app/v1
name: campaigns
display_name: Campaigns
version: 0.3.0
description: |
  Bulk-send orchestrator. Compose a campaign, target a CRM segment or
  list, schedule it; jobs drives the materialise → tick loop, messaging
  does the sending. Per-recipient state, suppression respect, email
  unsubscribe links backed by persisted tokens, and basic stats.
author: Apteva
icon: /ui/icon.svg
icon_style: monochrome
scopes: [project, global]
requires:
  permissions:
    - db.write.app
    - net.egress
    - platform.instances.read
    - platform.apps.call
  apps:
    - name: messaging
      version: ">=0.13.46"
      reason: Sends campaign recipients and receives message.event delivery/open/bounce updates.
      events:
        - message.event
    - name: crm
      version: ">=0.9.1"
      reason: Resolves channel-specific eligible segment/list recipients and deliverability exclusions.
      events:
        - contact.channel.deliverability.changed
  integrations:
    - role: crm
      kind: app
      compatible_app_names: [crm]
      capabilities: [contacts.list, segments.eval]
      required: true
      label: "CRM (audience source)"
    - role: jobs
      kind: app
      compatible_app_names: [jobs]
      capabilities: [job.schedule]
      required: true
      label: "Jobs (scheduler)"
provides:
  http_routes:
    - prefix: /
    - prefix: /unsubscribe
      no_auth: true
  mcp_tools:
    - name: campaigns_create
      description: Create a new campaign in draft state.
    - name: campaigns_list
      description: List campaigns with status / channel filter.
    - name: campaigns_get
      description: Fetch one campaign with current live stats and CRM audience count / preview. Use this for normal reporting.
    - name: campaigns_update
      description: Partial-patch a draft / paused campaign.
    - name: campaigns_clone
      description: Duplicate a campaign as a new draft.
    - name: campaigns_delete
      description: Archive a campaign.
    - name: campaigns_send_test
      description: Send a single test message to a contact.
    - name: campaigns_schedule
      description: Move a draft to scheduled at a specific timestamp.
    - name: campaigns_start_now
      description: Move a campaign straight to materialising.
    - name: campaigns_pause
      description: Pause a sending campaign.
    - name: campaigns_resume
      description: Resume a paused campaign.
    - name: campaigns_cancel
      description: Cancel a campaign permanently.
    - name: campaigns_recipients
      description: List a campaign's recipients with status filter.
    - name: campaigns_stats
      description: Read-only current recipient counts by status. Prefer this over reconcile for normal stats checks.
    - name: campaigns_reconcile
      description: Maintenance repair only. Backfill recipient delivery/open/click/bounce status from Messaging if events were missed. Mutates recipient statuses; do not use for normal stats checks.
    - name: campaigns_materialise
      exposure: app_only
      description: Internal Jobs target that materialises a scheduled campaign.
    - name: campaigns_tick
      exposure: app_only
      description: Internal Jobs target that advances a sending campaign by one batch.
  ui_panels:
    - slot: project.page
      label: Campaigns
      icon: send
      entry: /ui/CampaignsPanel.mjs
  publishes:
    - name: campaign.created
      description: A campaign draft was created.
    - name: campaign.updated
      description: A draft or paused campaign was edited.
    - name: campaign.archived
      description: A campaign was archived.
    - name: campaign.scheduled
      description: A campaign was scheduled for future materialisation.
    - name: campaign.sending
      description: A campaign materialised its audience and entered sending.
    - name: campaign.paused
      description: A sending campaign was paused.
    - name: campaign.resumed
      description: A paused campaign resumed sending.
    - name: campaign.cancelled
      description: A campaign was cancelled and pending recipients were skipped.
    - name: campaign.sent
      description: A campaign finished attempting all recipients.
    - name: campaign.recipient_updated
      description: A Messaging provider event changed one campaign recipient's status.
      payload:
        campaign_id: integer
        recipient_id: integer
        messaging_id: integer
        status: string
        event_kind: string
        address: string
    - name: campaign.reconciled
      description: Campaign recipient delivery stats were reconciled from Messaging.
      payload:
        campaign_id: integer
        checked: integer
        updated: integer
        failed: integer
        stats: object
    - name: campaign.audience_changed
      description: CRM reported a channel deliverability change; draft and scheduled audience eligibility counts should be refreshed.
    - name: campaign.unsubscribed
      description: A recipient used a campaign unsubscribe link and was added to Messaging suppression.
      payload:
        campaign_id: integer
        recipient_id: integer
        address: string
runtime:
  kind: source
  source:
    repo: github.com/apteva/apps
    ref: campaigns/v0.3.0
    entry: mcp/campaigns
  port: 8080
  health_check: /health
db:
  driver: sqlite
  path: /data/campaigns.db
  migrations: migrations/
config_schema:
  - name: default_batch_size
    type: number
    default: 100
    label: Default tick batch size
    description: Number of recipients claimed per tick. Per-campaign override via campaign.batch_size.
  - name: default_tick_seconds
    type: number
    default: 60
    label: Default tick interval (seconds)
    description: How often the tick job runs while the campaign is sending. Per-campaign override.
  - name: max_bounce_percent
    type: number
    default: 10
    label: Pause when bounces reach (%)
    description: An email campaign pauses itself once this share of its first 100 or more emails has bounced. Resume it to continue anyway. Set 0 to turn this off.
  - name: public_base_url
    type: text
    label: Public base URL for unsubscribe links
    description: Base URL the unsubscribe links point at. Defaults to the platform reverse-proxy URL when blank.
upgrade_policy: auto-patch
`

type App struct{}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("campaigns requires a db block")
	}
	globalCtx = ctx
	ctx.Logger().Info("campaigns mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"))
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{Name: "campaign-recovery", Schedule: "@every 1m", Run: recoverCampaigns}}
}
func (a *App) EventHandlers() []sdk.EventHandler {
	return []sdk.EventHandler{
		{Topic: "message.event", Handler: a.handleMessageEvent},
		{Topic: "contact.channel.deliverability.changed", Handler: a.handleCRMDeliverabilityChanged},
	}
}

func (a *App) handleCRMDeliverabilityChanged(ctx *sdk.AppCtx, ev sdk.Event) error {
	ctx.Emit("campaign.audience_changed", map[string]any{
		"contact_id":  ev.Data["contact_id"],
		"channel_id":  ev.Data["channel_id"],
		"transport":   ev.Data["transport"],
		"messageable": ev.Data["messageable"],
	})
	return nil
}

// ─── HTTP routes ──────────────────────────────────────────────────

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		// Dashboard / agent-callable.
		{Pattern: "/campaigns", Handler: a.handleHTTPCampaigns},
		{Pattern: "/campaigns/", Handler: a.handleHTTPCampaignItem},
		{Pattern: "/audience", Handler: a.handleHTTPAudiencePreview},
		// Public (no auth, token-validated). Mounted at the same root
		// so the platform's reverse proxy serves them under
		// /api/apps/campaigns/unsubscribe.
		{Pattern: "/unsubscribe", NoAuth: true, Handler: a.handleHTTPUnsubscribe},
	}
}

func (a *App) handleHTTPAudiencePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channel := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("channel")))
	if channel != ChannelEmail && channel != ChannelSMS && channel != ChannelWhatsApp {
		httpErr(w, http.StatusBadRequest, "channel must be email, sms, or whatsapp")
		return
	}
	campaign := &Campaign{Channel: channel}
	if id, _ := strconv.ParseInt(r.URL.Query().Get("segment_id"), 10, 64); id > 0 {
		campaign.SegmentID = &id
	}
	if id, _ := strconv.ParseInt(r.URL.Query().Get("list_id"), 10, 64); id > 0 {
		if campaign.SegmentID != nil {
			httpErr(w, http.StatusBadRequest, "choose segment_id or list_id")
			return
		}
		campaign.ListID = &id
	}
	if campaign.SegmentID == nil && campaign.ListID == nil {
		httpErr(w, http.StatusBadRequest, "segment_id or list_id required")
		return
	}
	info := campaignAudienceInfo(globalCtx, pid, campaign, 8)
	if info.Error != "" {
		httpErr(w, http.StatusBadGateway, info.Error)
		return
	}
	httpJSON(w, map[string]any{"audience": info})
}

// handleHTTPCampaigns dispatches GET / POST on /campaigns.
func (a *App) handleHTTPCampaigns(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPCampaignsList(w, r)
	case http.MethodPost:
		a.handleHTTPCampaignsCreate(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleHTTPCampaignItem dispatches /campaigns/{id}[/{sub}].
//
// Sub-paths:
//   - recipients          — GET list with status filter
//   - stats               — GET aggregate counts
//   - schedule | start_now| pause | resume | cancel | send_test | reconcile — POST lifecycle
//   - materialise | tick  — POST internal (called by jobs only)
func (a *App) handleHTTPCampaignItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/campaigns/")
	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "campaign id required")
		return
	}
	if len(parts) >= 2 {
		switch parts[1] {
		case "recipients":
			a.handleHTTPRecipientsList(w, r, id)
			return
		case "stats":
			a.handleHTTPStats(w, r, id)
			return
		case "schedule":
			a.handleHTTPSchedule(w, r, id)
			return
		case "start_now":
			a.handleHTTPStartNow(w, r, id)
			return
		case "pause":
			a.handleHTTPPause(w, r, id)
			return
		case "resume":
			a.handleHTTPResume(w, r, id)
			return
		case "cancel":
			a.handleHTTPCancel(w, r, id)
			return
		case "send_test":
			a.handleHTTPSendTest(w, r, id)
			return
		case "reconcile":
			a.handleHTTPReconcile(w, r, id)
			return
		case "materialise":
			a.handleHTTPMaterialise(w, r, id)
			return
		case "tick":
			a.handleHTTPTick(w, r, id)
			return
		case "clone":
			a.handleHTTPClone(w, r, id)
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPCampaignGet(w, r, id)
	case http.MethodPatch:
		a.handleHTTPCampaignUpdate(w, r, id)
	case http.MethodDelete:
		a.handleHTTPCampaignDelete(w, r, id)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ─── MCP tools ────────────────────────────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		// Authoring.
		{
			Name:        "campaigns_create",
			Description: "Create a campaign in draft state. Args: name, channel (email|sms|whatsapp), subject?, body_text?, body_html?, sender_address?, list_id?, segment_id?, batch_size?, tick_interval_seconds?, template_name? (a Messaging template with no variables, or an approved WhatsApp template). Opens and clicks are tracked by the Messaging sender and cannot be switched per campaign.",
			InputSchema: schemaObject(map[string]any{
				"name":                  map[string]any{"type": "string"},
				"description":           map[string]any{"type": "string"},
				"channel":               map[string]any{"type": "string"},
				"sender_address":        map[string]any{"type": "string"},
				"subject":               map[string]any{"type": "string"},
				"body_text":             map[string]any{"type": "string"},
				"body_html":             map[string]any{"type": "string"},
				"template_name":         map[string]any{"type": "string"},
				"list_id":               map[string]any{"type": "integer"},
				"segment_id":            map[string]any{"type": "integer"},
				"batch_size":            map[string]any{"type": "integer"},
				"tick_interval_seconds": map[string]any{"type": "integer"},
			}, []string{"name", "channel"}),
			Handler: a.toolCampaignsCreate,
		},
		{
			Name:        "campaigns_list",
			Description: "List campaigns without their message bodies; use campaigns_get for those. Args: status? (filter), channel? (filter), include_archived? (default false).",
			InputSchema: schemaObject(map[string]any{
				"status":           map[string]any{"type": "string"},
				"channel":          map[string]any{"type": "string"},
				"include_archived": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolCampaignsList,
		},
		{
			Name:        "campaigns_get",
			Description: "Fetch one campaign with current live status counts. Use this for normal campaign reporting. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsGet,
		},
		{
			Name:        "campaigns_update",
			Description: "Partial-patch a draft / paused campaign. Args: id, patch (any subset of editable fields).",
			InputSchema: schemaObject(map[string]any{
				"id":    map[string]any{"type": "integer"},
				"patch": map[string]any{"type": "object"},
			}, []string{"id", "patch"}),
			Handler: a.toolCampaignsUpdate,
		},
		{
			Name:        "campaigns_clone",
			Description: "Duplicate a campaign as a new draft. Args: id, name? (default '<original> (copy)').",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"name": map[string]any{"type": "string"},
			}, []string{"id"}),
			Handler: a.toolCampaignsClone,
		},
		{
			Name:        "campaigns_delete",
			Description: "Archive a campaign. One that is scheduled, sending or paused is cancelled first. Recipient rows are kept.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsDelete,
		},
		{
			Name:        "campaigns_send_test",
			Description: "Send a single test message via this campaign's content + sender to a specific contact. Logged in CRM as <channel>_test_sent. Args: id (campaign), contact_id.",
			InputSchema: schemaObject(map[string]any{
				"id":         map[string]any{"type": "integer"},
				"contact_id": map[string]any{"type": "integer"},
			}, []string{"id", "contact_id"}),
			Handler: a.toolCampaignsSendTest,
		},

		// Lifecycle.
		{
			Name:        "campaigns_schedule",
			Description: "Move a draft to scheduled at scheduled_at (ISO-8601). Schedules a 'once' job in jobs that fires materialise. Args: id, scheduled_at.",
			InputSchema: schemaObject(map[string]any{
				"id":           map[string]any{"type": "integer"},
				"scheduled_at": map[string]any{"type": "string"},
			}, []string{"id", "scheduled_at"}),
			Handler: a.toolCampaignsSchedule,
		},
		{
			Name:        "campaigns_start_now",
			Description: "Skip the scheduled wait and materialise + start sending immediately. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsStartNow,
		},
		{
			Name:        "campaigns_pause",
			Description: "Pause a sending campaign. The tick job is cancelled; resume re-creates it.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsPause,
		},
		{
			Name:        "campaigns_resume",
			Description: "Resume a paused campaign.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsResume,
		},
		{
			Name:        "campaigns_cancel",
			Description: "Cancel a campaign permanently. Pending recipients become 'skipped'.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsCancel,
		},

		// Read-only.
		{
			Name:        "campaigns_recipients",
			Description: "List a campaign's recipients with optional status filter. Args: id, status?, limit? (default 200, max 1000), offset?.",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "integer"},
				"status": map[string]any{"type": "string"},
				"limit":  map[string]any{"type": "integer"},
				"offset": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsRecipients,
		},
		{
			Name:        "campaigns_stats",
			Description: "Read-only current counts per recipient status. Prefer this over campaigns_reconcile for normal stats checks. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsStats,
		},
		{
			Name:        "campaigns_reconcile",
			Description: "Maintenance/repair only: backfill recipient delivery/open/click/bounce status from Messaging if provider events were missed. This mutates recipient statuses and should not be used for normal stats checks. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolCampaignsReconcile,
		},
		{
			Name:        "campaigns_materialise",
			Description: "Internal Jobs target that materialises a scheduled campaign. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Exposure: sdk.ToolExposureAppOnly,
			Handler:  a.toolCampaignsMaterialise,
		},
		{
			Name:        "campaigns_tick",
			Description: "Internal Jobs target that advances a sending campaign by one batch. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Exposure: sdk.ToolExposureAppOnly,
			Handler:  a.toolCampaignsTick,
		},
	}
}

func main() { sdk.Run(&App{}) }

// ─── Project resolution ────────────────────────────────────────────

func resolveProjectFromArgs(args map[string]any) (string, error) {
	if pid := os.Getenv("APTEVA_PROJECT_ID"); pid != "" {
		return pid, nil
	}
	pid, _ := args["_project_id"].(string)
	if pid == "" {
		pid, _ = args["project_id"].(string)
	}
	if pid == "" {
		return "", errors.New("_project_id required (install scope=global)")
	}
	return pid, nil
}

func resolveProjectFromRequest(r *http.Request) (string, error) {
	if pid := os.Getenv("APTEVA_PROJECT_ID"); pid != "" {
		return pid, nil
	}
	if pid := r.URL.Query().Get("project_id"); pid != "" {
		return pid, nil
	}
	if pid := r.Header.Get("X-Apteva-Project-Id"); pid != "" {
		return pid, nil
	}
	return "", errors.New("project_id required in query string when install scope=global")
}

// ─── Domain types ─────────────────────────────────────────────────

// Status enum for campaigns. Stored as TEXT; new values can be added
// without a migration. See migration 001 for the state-machine
// diagram.
const (
	StatusDraft         = "draft"
	StatusScheduled     = "scheduled"
	StatusMaterialising = "materialising"
	StatusSending       = "sending"
	StatusPaused        = "paused"
	StatusSent          = "sent"
	StatusCancelled     = "cancelled"
	StatusFailed        = "failed"
)

const (
	RecipPending      = "pending"
	RecipSending      = "sending"
	RecipSent         = "sent"
	RecipDelivered    = "delivered"
	RecipOpened       = "opened"
	RecipClicked      = "clicked"
	RecipBounced      = "bounced"
	RecipComplained   = "complained"
	RecipFailed       = "failed"
	RecipSkipped      = "skipped"
	RecipUnsubscribed = "unsubscribed"
)

const (
	ChannelEmail    = "email"
	ChannelSMS      = "sms"
	ChannelWhatsApp = "whatsapp"
)

type Campaign struct {
	ID                  int64  `json:"id"`
	ProjectID           string `json:"project_id,omitempty"`
	Name                string `json:"name"`
	Description         string `json:"description,omitempty"`
	Status              string `json:"status"`
	Channel             string `json:"channel"`
	SenderAddress       string `json:"sender_address,omitempty"`
	Subject             string `json:"subject,omitempty"`
	BodyText            string `json:"body_text,omitempty"`
	BodyHTML            string `json:"body_html,omitempty"`
	TemplateName        string `json:"template_name,omitempty"`
	ListID              *int64 `json:"list_id,omitempty"`
	SegmentID           *int64 `json:"segment_id,omitempty"`
	ScheduleKind        string `json:"schedule_kind"`
	ScheduledAt         string `json:"scheduled_at,omitempty"`
	BatchSize           int64  `json:"batch_size,omitempty"`
	TickIntervalSeconds int64  `json:"tick_interval_seconds,omitempty"`
	OpenTracking        bool   `json:"open_tracking"`
	ClickTracking       bool   `json:"click_tracking"`
	JobIDs              string `json:"job_ids,omitempty"`
	BounceGuardOff      bool   `json:"bounce_guard_off,omitempty"`
	CreatedAt           string `json:"created_at,omitempty"`
	UpdatedAt           string `json:"updated_at,omitempty"`
	StartedAt           string `json:"started_at,omitempty"`
	CompletedAt         string `json:"completed_at,omitempty"`
	ArchivedAt          string `json:"archived_at,omitempty"`
	Error               string `json:"error,omitempty"`

	// Optional populated only when the caller asks for stats.
	Stats    map[string]int64 `json:"stats,omitempty"`
	Audience *AudienceInfo    `json:"audience,omitempty"`
}

type AudienceInfo struct {
	Kind             string                      `json:"kind,omitempty"`
	ID               int64                       `json:"id,omitempty"`
	Count            int64                       `json:"count"`
	RawCount         int64                       `json:"raw_count"`
	EligibleCount    int64                       `json:"eligible_count"`
	ExcludedCount    int64                       `json:"excluded_count"`
	ExcludedByReason map[string]int64            `json:"excluded_by_reason,omitempty"`
	ContactIDs       []int64                     `json:"contact_ids,omitempty"`
	Recipients       []CampaignAudienceRecipient `json:"recipients,omitempty"`
	Error            string                      `json:"error,omitempty"`
}

type CampaignAudienceRecipient struct {
	ContactID int64  `json:"contact_id"`
	Address   string `json:"address"`
}

type campaignAudienceExclusion struct {
	ContactID int64  `json:"contact_id"`
	Reason    string `json:"reason"`
}

type campaignAudiencePage struct {
	RawCount           int64                       `json:"raw_count"`
	EligibleCount      int64                       `json:"eligible_count"`
	ExcludedCount      int64                       `json:"excluded_count"`
	ExcludedByReason   map[string]int64            `json:"excluded_by_reason"`
	Recipients         []CampaignAudienceRecipient `json:"recipients"`
	Exclusions         []campaignAudienceExclusion `json:"exclusions"`
	NextAfterContactID int64                       `json:"next_after_contact_id"`
	HasMore            bool                        `json:"has_more"`
}

type Recipient struct {
	ID            int64  `json:"id"`
	CampaignID    int64  `json:"campaign_id"`
	ContactID     int64  `json:"contact_id"`
	Address       string `json:"address"`
	Status        string `json:"status"`
	MessagingID   *int64 `json:"messaging_id,omitempty"`
	AttemptCount  int64  `json:"attempt_count"`
	LastAttemptAt string `json:"last_attempt_at,omitempty"`
	SentAt        string `json:"sent_at,omitempty"`
	DeliveredAt   string `json:"delivered_at,omitempty"`
	Error         string `json:"error,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
}

// ─── Helpers ──────────────────────────────────────────────────────

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func schemaObject(props map[string]any, required []string) map[string]any {
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func nullStr(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func intArg(args map[string]any, key string, def int) int {
	if v, ok := args[key].(float64); ok {
		return int(v)
	}
	if v, ok := args[key].(int); ok {
		return v
	}
	if v, ok := args[key].(int64); ok {
		return int(v)
	}
	return def
}

func int64Arg(args map[string]any, key string) int64 {
	switch v := args[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func boolArg(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

func trackingArg(ctx *sdk.AppCtx, args map[string]any, key, channel string) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	if channel != ChannelEmail {
		return false
	}
	return configBool(ctx, "default_"+key, true)
}

func configBool(ctx *sdk.AppCtx, key string, def bool) bool {
	if ctx == nil || ctx.Config() == nil {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(ctx.Config().Get(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func errString(e error) string {
	if e == nil {
		return ""
	}
	return e.Error()
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// validStatusForUpdate gates campaigns_update to states where mutation
// is safe. Mid-send mutation would race with the tick loop; only draft
// and paused are mutable.
func validStatusForUpdate(s string) bool {
	return s == StatusDraft || s == StatusPaused || s == StatusFailed
}

// validChannel returns true for the three channels we support.
func validChannel(c string) bool {
	return c == ChannelEmail || c == ChannelSMS || c == ChannelWhatsApp
}

// fmtError wraps a status-update with a concise error string.
func fmtError(format string, args ...any) string {
	return truncate(fmt.Sprintf(format, args...), 1000)
}

// globalCtx — the SDK doesn't thread AppCtx through HTTP handlers
// today, so we stash it at OnMount. Same pattern CRM and messaging use.
var globalCtx *sdk.AppCtx
