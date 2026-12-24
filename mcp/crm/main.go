// CRM v0.1 — contacts only.
//
// Multi-value channels, typed custom attributes with provenance,
// append-only activity log, soft-delete + merge. Every row is
// project-partitioned so the same code serves both `scope: project`
// (one install per project) and `scope: global` (one install across
// projects, isolation by project_id).
//
// The agent calls the MCP tools; the dashboard panel calls the REST
// surface. Both end up at the same DB layer through resolveProject(),
// which derives the project_id from either the install's env (project
// scope) or the calling agent / dashboard request (global scope).
package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// ─── Manifest (also lives in apteva.yaml; embedded so the running
// binary is self-describing for `crm --help` etc.) ─────────────────

//go:embed apteva.yaml
var manifestYAML string

type App struct{}

// crmImports reads Pipedrive and Mailchimp into CRM; see import_store.go.
var crmImports = sdk.NewImports(pipedriveImportSource(), mailchimpImportSource())

// importRequestCtx scopes an import route to the request's project.
func importRequestCtx(r *http.Request) *sdk.AppCtx {
	if globalCtx == nil {
		return nil
	}
	if pid, err := resolveProjectFromRequest(r); err == nil {
		return globalCtx.WithProject(pid)
	}
	return globalCtx
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("crm requires a db block")
	}
	// Stash the ctx so HTTP handlers — which the SDK invokes without
	// passing AppCtx — can reach it. The SDK's request signature is
	// (w, r) only; we keep the ctx in a package var until that gets
	// a request-scoped hook.
	globalCtx = ctx
	ctx.Logger().Info("crm mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"))
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return append(a.deliverabilityWorkers(), outboxWorkers()...)
}
func (a *App) EventHandlers() []sdk.EventHandler {
	return []sdk.EventHandler{
		{Event: "message.event", Handler: a.handleMessagingDeliveryEvent},
		{Event: "suppression.changed", Handler: a.handleMessagingSuppressionEvent},
	}
}

// ─── HTTP routes (REST surface for the dashboard panel) ────────────
//
// Reverse-proxied at /api/apps/crm/* by apteva-server. The dashboard
// passes ?project_id=<current> and ?instance_id=<id> on every URL;
// resolveProject() picks the right one based on install scope.

func (a *App) HTTPRoutes() []sdk.Route {
	return append(a.coreHTTPRoutes(), crmImports.Routes(importRequestCtx)...)
}

func (a *App) coreHTTPRoutes() []sdk.Route {
	return []sdk.Route{
		// Method-aware dispatcher for /contacts (collection-level GET/POST).
		{Pattern: "/contacts", Handler: a.handleHTTPContactsCollection},
		// Method-aware dispatcher for /contacts/<id>[/<sub>]. ServeMux
		// only routes by path; method is dispatched inside.
		{Pattern: "/contacts/", Handler: a.handleHTTPContactItem},
		{Pattern: "/attribute-defs", Handler: a.handleHTTPAttrDefs},
		// Inbound webhook from messaging.dispatchInbound. POST only.
		{Pattern: "/inbound", Handler: a.handleInbound},
		// Cross-contact triage queue.
		{Pattern: "/inbox", Handler: a.handleHTTPInbox},
		// Activity stats for the CRM activity widget.
		{Pattern: "/stats", Handler: a.handleHTTPStats},
		{Pattern: "/drafts", Handler: a.handleHTTPDrafts},
		{Pattern: "/drafts/", Handler: a.handleHTTPDrafts},
		// Messaging dependency read surface for the CRM panel. These
		// route through CRM's bound messaging install instead of having
		// the browser guess a messaging install_id.
		{Pattern: "/messaging/delivery-recovery", Handler: a.handleHTTPDeliveryRecovery},
		{Pattern: "/messaging/reply-route", Handler: a.handleHTTPReplyRoute},
		{Pattern: "/messaging/routes", Handler: a.handleHTTPMessagingRoutes},
		{Pattern: "/messaging/senders", Handler: a.handleHTTPMessagingSenders},
		{Pattern: "/messaging/templates", Handler: a.handleHTTPMessagingTemplates},
		{Pattern: "/messaging/whatsapp-session", Handler: a.handleHTTPMessagingWhatsAppSession},
		// Opportunities and sales pipelines.
		{Pattern: "/pipelines", Handler: a.handleHTTPPipelines},
		{Pattern: "/pipelines/", Handler: a.handleHTTPPipelineItem},
		{Pattern: "/opportunities", Handler: a.handleHTTPOpportunities},
		{Pattern: "/opportunities/", Handler: a.handleHTTPOpportunityItem},
		// Inbound routing rules CRUD.
		{Pattern: "/routing-rules", Handler: a.handleHTTPRoutingRules},
		{Pattern: "/routing-rules/", Handler: a.handleHTTPRoutingRuleItem},
		// Lists CRUD + membership management.
		{Pattern: "/lists", Handler: a.handleHTTPLists},
		{Pattern: "/lists/", Handler: a.handleHTTPListItem},
		// Segments CRUD + eval + materialise.
		{Pattern: "/segments", Handler: a.handleHTTPSegments},
		{Pattern: "/segments/", Handler: a.handleHTTPSegmentItem},
	}
}

// handleHTTPContactsCollection dispatches GET (search) / POST (create)
// at /contacts. The framework's per-route Method filter is bypassed
// here because we register one Pattern and want both verbs.
func (a *App) handleHTTPContactsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPSearch(w, r)
	case http.MethodPost:
		a.handleHTTPCreate(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleHTTPContactItem dispatches /contacts/<id> by method, and
// routes the recognised sub-paths (activities, messages, reply,
// conversations, conversations/<cid>) to their handlers.
func (a *App) handleHTTPContactItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/contacts/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) >= 2 {
		switch parts[1] {
		case "activities":
			switch r.Method {
			case http.MethodGet:
				a.handleHTTPGetOrChild(w, r)
			case http.MethodPost:
				a.handleHTTPPostActivity(w, r)
			default:
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
			}
			return
		case "messages":
			a.handleHTTPSendMessage(w, r)
			return
		case "reply":
			a.handleHTTPReply(w, r)
			return
		case "conversations":
			// parts here come from SplitN(rest,"/",3), so parts[2] is the
			// whole tail after "conversations/". Re-split fully to tell
			// /<cid> apart from /<cid>/status.
			cp := contactsPathParts(r)
			switch {
			case len(cp) == 4 && cp[3] == "unsubscribe":
				a.handleHTTPUnsubscribeEmail(w, r)
			case len(cp) >= 4 && cp[3] == "status":
				a.handleHTTPSetConversationStatus(w, r)
			case len(cp) >= 3 && cp[2] != "":
				a.handleHTTPGetConversation(w, r)
			default:
				a.handleHTTPListConversations(w, r)
			}
			return
		case "attributes":
			a.handleHTTPSetAttribute(w, r)
			return
		case "channels":
			a.handleHTTPVerifyEmail(w, r)
			return
		case "lists":
			a.handleHTTPContactLists(w, r)
			return
		case "opportunities":
			a.handleHTTPContactOpportunities(w, r)
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPGetOrChild(w, r)
	case http.MethodPatch, http.MethodPut:
		// PATCH is canonical (partial-update semantics match the body
		// shape); PUT is accepted as a convenience for clients that
		// don't easily emit PATCH. Both route to the same partial-
		// patch handler — true PUT-as-replacement isn't supported.
		a.handleHTTPUpdate(w, r)
	case http.MethodDelete:
		a.handleHTTPArchive(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleHTTPAttrDefs dispatches GET (list) / POST (define) on
// /attribute-defs.
func (a *App) handleHTTPAttrDefs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPListAttrDefs(w, r)
	case http.MethodPost:
		a.handleHTTPCreateAttrDef(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleHTTPSetAttribute writes an attribute value via POST to
// /contacts/<id>/attributes. Body: { key, value, source? }. Mirrors
// the contacts_set_attribute MCP tool so the panel can edit fields
// without going through /tools/call (CRM doesn't expose one).
func (a *App) handleHTTPSetAttribute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/contacts/")
	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	var body map[string]any
	if err := decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	key, _ := body["key"].(string)
	if key == "" {
		httpErr(w, http.StatusBadRequest, "key required")
		return
	}
	source, _ := body["source"].(string)
	if source == "" {
		source = "human"
	}
	if err := dbSetAttribute(ctx.AppDB(), pid, id, key, body["value"], source); err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c, err := dbGetByID(ctx.AppDB(), pid, id); err == nil && c != nil {
		emitContact(ctx, pid, "contact.updated", c)
	}
	httpJSON(w, map[string]any{"ok": true})
}

// handleHTTPPostActivity creates an activity via POST. Body:
// { kind, body, occurred_at?, source? }.
func (a *App) handleHTTPPostActivity(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/contacts/")
	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	var body map[string]any
	if err := decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	kind, _ := body["kind"].(string)
	bodyText, _ := body["body"].(string)
	if kind == "" || bodyText == "" {
		httpErr(w, http.StatusBadRequest, "kind and body required")
		return
	}
	occurred, _ := body["occurred_at"].(string)
	if occurred == "" {
		occurred = time.Now().UTC().Format(time.RFC3339Nano)
	}
	source, _ := body["source"].(string)
	act, err := dbLogActivity(ctx.AppDB(), pid, id, kind, bodyText, occurred, source)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	emitCRMEvent(ctx, pid, "contact.activity.added", map[string]any{"contact_id": id, "activity_id": act.ID, "kind": act.Kind})
	httpJSON(w, map[string]any{"activity": act})
}

// ─── MCP tools (the agent's surface) ───────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return append(a.coreMCPTools(), crmImports.Tools()...)
}

func (a *App) coreMCPTools() []sdk.Tool {
	return append([]sdk.Tool{
		{
			Name:        "contacts_search",
			Description: "Filtered contact search. Args: q (free text over name/email/phone/company), filters [], limit (default 50, max 200), offset (for paging). Returns {contacts, count, total, offset} — use total + offset to page. Each filter is either a core-field filter {field, op, value} (field ∈ first_name,last_name,display_name,company,job_title,primary_email,primary_phone,status,owner_user_id,source,first_contact_at,last_contact_at,created_at,updated_at), a custom-field filter {attribute: \"<key>\", op, value}, or a list predicate {predicate: \"in_list\"|\"not_in_list\", list_id}. ops: eq,neq,gt,gte,lt,lte,contains,starts_with,is_null,in. Timestamp fields support ISO-8601 values.",
			InputSchema: schemaObject(map[string]any{
				"filters": map[string]any{"type": "array"},
				"q":       map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer"},
				"offset":  map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolSearch,
		},
		{
			Name:        "contacts_get",
			Description: "AUTHORITATIVE CURRENT-STATE READ. Returns core contact fields, all channels, tags, custom attributes, and active list memberships. It deliberately excludes historical activities/notes, conversations/messages, and opportunities; never interpret those as empty from this response. Use contacts_get_context when history or sales context matters. The response declares included and excluded resources. Args: id OR email OR phone.",
			InputSchema: schemaObject(map[string]any{
				"id":    map[string]any{"type": "integer"},
				"email": map[string]any{"type": "string"},
				"phone": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolGet,
		},
		{
			Name:        "contacts_get_context",
			Description: "AUTHORITATIVE PRE-FLIGHT READ. Returns the complete current contact state from contacts_get plus bounded recent activities (including notes), conversations/messages, and opportunities. Inspect collection_info.<resource>.truncated before concluding that the returned history is complete. Args: id OR email OR phone, activity_limit (default 10, max 200), conversation_limit (default 10, max 200), opportunity_limit (default 20, max 200).",
			InputSchema: schemaObject(map[string]any{
				"id":                 map[string]any{"type": "integer"},
				"email":              map[string]any{"type": "string"},
				"phone":              map[string]any{"type": "string"},
				"activity_limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 10},
				"conversation_limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 10},
				"opportunity_limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 20},
			}, nil),
			Handler: a.toolGetContext,
		},
		{
			Name: "contacts_create",
			Description: "Create a contact. Args: first_name, last_name, display_name, company, job_title, channels [{kind,value,label,is_primary}], tags [string], attributes [{key,value,source?}], source, list_ids [int|slug] / list_id (add the new contact to these lists directly). " +
				"attributes only accepts keys already defined for this project: call contacts_attribute_definitions_list first and use only the keys it returns; never invent a key (e.g. an id from another app). Values use native JSON types matching the definition (number=88, bool=false, multi_select=[allowed strings]). " +
				"The create is all-or-nothing: one unknown key or invalid value rejects the whole call and saves nothing. Keep anything without a defined key out of attributes (put it in a note via contacts_log_activity or a tag); call contacts_define_attribute only when the operator asked for a new field. " +
				"Example: {\"display_name\":\"Acme\",\"company\":\"Acme\",\"tags\":[\"prospect\"],\"attributes\":[{\"key\":\"lead_score\",\"value\":88}],\"source\":\"agent:Sales\"}. Read back with contacts_get.",
			InputSchema: schemaObject(map[string]any{
				"first_name":   map[string]any{"type": "string"},
				"last_name":    map[string]any{"type": "string"},
				"display_name": map[string]any{"type": "string"},
				"pronouns":     map[string]any{"type": "string"},
				"company":      map[string]any{"type": "string"},
				"job_title":    map[string]any{"type": "string"},
				"channels":     map[string]any{"type": "array"},
				"tags":         map[string]any{"type": "array"},
				"attributes":   attributeWritesInputSchema("Array of {key,value,source?}, NOT a key/value dictionary. Every key must already be defined for the project (contacts_attribute_definitions_list); an unknown key rejects the whole create."),
				"source":       map[string]any{"type": "string"},
				"list_ids":     map[string]any{"type": "array"},
				"list_id":      map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolCreate,
		},
		{
			Name:        "contacts_update",
			Description: "Partial-patch a contact with id, patch and optional source. Custom attributes MUST be patch.attributes:[{key,value,source?}], NOT a key/value object and not top-level attributes. Discover keys, types, required flags and enum_values with contacts_attribute_definitions_list. Preserve native JSON types: number=88, bool=false, multi_select=[allowed strings]; unlike contacts_set_attribute, patches never convert numeric/boolean strings. Attributes merge by key; omitted keys and [] remain unchanged. Explicit value:null clears an optional attribute; missing value is an error. channels replaces the entire channel list; primary_email/primary_phone are read-only. Optional patch.expected_updated_at guards stale edits. Example: {\"id\":123,\"patch\":{\"attributes\":[{\"key\":\"lead_score\",\"value\":88}]},\"source\":\"agent:Research\"}. Validation failures do not partially update the contact. Read back with contacts_get before promoting workflow readiness.",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "integer"},
				"patch":  contactPatchInputSchema(),
				"source": map[string]any{"type": "string"},
			}, []string{"id", "patch"}),
			Handler: a.toolUpdate,
		},
		{
			Name:        "contacts_upsert_by_channel",
			Description: "Find-or-create by email/phone. Returns {contact, was_created}. Args: kind (email|phone), value, defaults (subset of contact fields used only on create), source, list_ids [int|slug] / list_id (ensure the contact is in these lists, whether found or created). defaults.attributes follows contacts_create: an array of {key,value} using only keys from contacts_attribute_definitions_list; an unknown key rejects the call and creates nothing.",
			InputSchema: schemaObject(map[string]any{
				"kind":     map[string]any{"type": "string"},
				"value":    map[string]any{"type": "string"},
				"defaults": map[string]any{"type": "object"},
				"source":   map[string]any{"type": "string"},
				"list_ids": map[string]any{"type": "array"},
				"list_id":  map[string]any{"type": "string"},
			}, []string{"kind", "value"}),
			Handler: a.toolUpsertByChannel,
		},
		{
			Name:        "contacts_verify_email",
			Description: "Explicitly recheck one CRM email channel through the optional Email Checker app. Always uses provider=local; smtp defaults false and can be enabled for a deeper mailbox probe. Args: contact_id, channel_id, smtp?. Updates the channel's deliverability annotation without changing verified_at.",
			InputSchema: schemaObject(map[string]any{
				"contact_id": map[string]any{"type": "integer"},
				"channel_id": map[string]any{"type": "integer"},
				"smtp":       map[string]any{"type": "boolean", "default": false},
			}, []string{"contact_id", "channel_id"}),
			Handler: a.toolVerifyEmail,
		},
		{
			Name:        "contacts_merge",
			Description: "Merge loser_id into winner_id. Channels and attributes are reassigned, loser is marked status=merged. Args: loser_id, winner_id, notes.",
			InputSchema: schemaObject(map[string]any{
				"loser_id":  map[string]any{"type": "integer"},
				"winner_id": map[string]any{"type": "integer"},
				"notes":     map[string]any{"type": "string"},
				"source":    map[string]any{"type": "string"},
			}, []string{"loser_id", "winner_id"}),
			Handler: a.toolMerge,
		},
		{
			Name:        "contacts_log_activity",
			Description: "Append a row to a contact's timeline. Args: contact_id, kind (email_sent|email_received|sms_sent|sms_received|whatsapp_sent|whatsapp_received|call|meeting|note|system|*_send_failed|*_test_sent), body, occurred_at (RFC3339, default now), source.",
			InputSchema: schemaObject(map[string]any{
				"contact_id":  map[string]any{"type": "integer"},
				"kind":        map[string]any{"type": "string"},
				"body":        map[string]any{"type": "string"},
				"occurred_at": map[string]any{"type": "string"},
				"source":      map[string]any{"type": "string"},
			}, []string{"contact_id", "kind", "body"}),
			Handler: a.toolLogActivity,
		},
		{
			Name:        "contacts_unsubscribe_email",
			Description: "Record an operator-approved email unsubscribe without sending, deleting, closing, or marking spam. Targets the latest inbound email's exact From address belonging to this contact in the current project. Stops all outbound email to that address, including campaigns and manual replies, while preserving incoming replies unless another inbound block exists. Requires Messaging v0.13.59+. dry_run=true (default) previews address and directional blocks; after confirmation pass dry_run=false and that exact expected_address. Readback must confirm the block before success/audit is recorded. Existing spam/domain/bounce blocks are never weakened. Does not parse unsubscribe text automatically or change other projects, domains, addresses, or transports.",
			InputSchema: schemaObject(map[string]any{
				"conversation_id":  map[string]any{"type": "integer", "minimum": 1},
				"id":               map[string]any{"type": "integer", "minimum": 1, "description": "Optional contact ID safety check."},
				"dry_run":          map[string]any{"type": "boolean", "default": true},
				"expected_address": map[string]any{"type": "string", "description": "Exact address from the preview; required when dry_run=false."},
				"source":           map[string]any{"type": "string"},
			}, []string{"conversation_id"}),
			Handler: a.toolUnsubscribeEmail,
		},
		{
			Name:        "contacts_set_attribute",
			Description: "Write one project-defined custom attribute with provenance. Match value to its definition: text/url/date/select use strings, number uses a finite JSON number, bool uses a JSON boolean, multi_select uses an array of allowed strings. For legacy string-based agent adapters only, number and bool definitions also accept their JSON scalar encoded as text; text attributes are never auto-converted. Examples: {\"contact_id\":123,\"key\":\"opportunity_score\",\"value\":88}, {\"contact_id\":123,\"key\":\"do_not_contact\",\"value\":false}. Explicit JSON null clears an optional attribute; omitting value is an error. Read back using contacts_get and verify every workflow-required attribute before marking a dossier solution_ready; a failed write must not advance readiness.",
			InputSchema: schemaObject(map[string]any{
				"contact_id": map[string]any{"type": "integer"},
				"key":        map[string]any{"type": "string"},
				"value":      attributeValueInputSchema(),
				"source":     map[string]any{"type": "string"},
			}, []string{"contact_id", "key", "value"}),
			Handler: a.toolSetAttribute,
		},
		{
			Name:        "contacts_attribute_definitions_list",
			Description: "READ ONLY. List all custom attribute definitions for the current project: attribute_defs:[{key,label,type,enum_values,required,sort_order,is_system}], count. Includes built-in defaults even before the project's first contact; persisted project definitions take precedence. enum_values is an array of allowed strings for select/multi_select and [] for unrestricted types. Types: text/number/date/bool/select/multi_select/url. Use before research-to-CRM promotion, contacts_update or contacts_set_attribute; do not guess keys or allowed values. No arguments required (project scope supplied by the platform). Never creates definitions, modifies contacts, emits events or sends messages. Example call: {}.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false, "openWorldHint": false},
			HandlerCtx:  a.toolAttributeDefinitionsList,
		},
		{
			Name:        "contacts_define_attribute",
			Description: "Create or update an attribute definition. Args: key, label, type (text|number|date|bool|select|multi_select|url), enum_values (when type ∈ select/multi_select).",
			InputSchema: schemaObject(map[string]any{
				"key":         map[string]any{"type": "string"},
				"label":       map[string]any{"type": "string"},
				"type":        map[string]any{"type": "string"},
				"enum_values": map[string]any{"type": "array"},
				"required":    map[string]any{"type": "boolean"},
				"sort_order":  map[string]any{"type": "integer"},
			}, []string{"key", "label", "type"}),
			Handler: a.toolDefineAttribute,
		},

		// ─── messaging-coupled tools ────────────────────────────────
		// These all gate on a bound messaging app — see messaging.go.
		// Calling without messaging installed returns a clear error.
		{
			Name:        "contacts_send_message",
			Description: "REAL EXTERNAL SEND: deliver a message to a contact via the bound Messaging app. Never call this to test availability or sender configuration; use messaging_senders_list for that. For a free-form message, OMIT template_id, content_sid, template_vars, and other unused optional fields. A message may contain body/body_html, a template, attachments, or any combination. attachments accepts Storage IDs, public HTTPS URLs, or base64 files; attachment_storage_ids is shorthand for Storage files (maximum 20 files / 25 MB total). Auto-resolves channel + address, logs one activity, and links one conversation. New standalone emails require subject (standalone templates supply their own). With an email conversation_id, omitted or whitespace-only subject uses the selected/latest inbound subject; legacy conversations inherit Re: <original subject> without duplicating Re:. Nonblank explicit subjects are preserved and unresolved legacy blank subjects are rejected. For normal email replies, Messaging v0.15.0+ derives subject and RFC/Gmail threading from the selected/latest inbound message via reply_to_message_id. Explicit sender/subject overrides retain the regular send contract and the selected RFC reference chain. Subject resolution happens before automatic idempotency calculation. CRM automatically deduplicates identical sends for five minutes; a caller-supplied idempotency_key overrides that window. Sender precedence: from > list.default_sender > install default. For WhatsApp: call messaging_whatsapp_session_check first; if active=false, call messaging_templates_list and send with template_id/template_vars.",
			InputSchema: messageInputSchema(map[string]any{
				"id":                     map[string]any{"type": "integer", "minimum": 1},
				"body":                   map[string]any{"type": "string"},
				"channel":                map[string]any{"type": "string"},
				"subject":                map[string]any{"type": "string", "description": "Email subject. With conversation_id, omitted/blank inherits the selected/latest inbound message subject through Messaging reply mode; legacy conversations inherit Re: <original subject>. Nonblank explicit subjects are preserved using the regular send contract. If the legacy conversation has no nonblank subject, supply one explicitly. New standalone email templates retain their Messaging-rendered subject."},
				"body_html":              map[string]any{"type": "string"},
				"from":                   map[string]any{"type": "string"},
				"list_id":                map[string]any{"type": "integer"},
				"conversation_id":        map[string]any{"type": "integer"},
				"reply_to_activity_id":   map[string]any{"type": "integer", "minimum": 1},
				"template_id":            map[string]any{"type": "integer", "minimum": 0},
				"content_sid":            map[string]any{"type": "string"},
				"template_vars":          map[string]any{"type": "object"},
				"vars":                   map[string]any{"type": "object"},
				"attachments":            map[string]any{"type": "array", "items": messageAttachmentInputSchema(), "maxItems": maxMessageAttachments},
				"attachment_storage_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": maxMessageAttachments},
				"idempotency_key":        map[string]any{"type": "string"},
			}),
			Handler: a.toolSendMessage,
		},
		{
			Name:        "contacts_reply",
			Description: "REAL EXTERNAL SEND: reply on the contact's most-recent inbound conversation (or the one given by conversation_id). Never use this to test configuration. For a free-form reply, OMIT template_id, content_sid, template_vars, and other unused optional fields. A reply may contain body/body_html, a template, attachments, or any combination. attachments accepts Storage IDs, public HTTPS URLs, or base64 files; attachment_storage_ids is shorthand for Storage files (maximum 20 files / 25 MB total). For normal email replies, Messaging v0.15.0+ derives addressing, subject, RFC/Gmail threading and supported ticket identifiers from the selected/latest inbound message via send_message(reply_to_message_id). Explicit sender/subject overrides retain the regular send contract and selected RFC reference chain. Automatically deduplicates identical replies to the same inbound message for five minutes unless idempotency_key is supplied. Sender precedence: from > original receiving identity > list.default_sender > install default. Recipient is selected inbound Reply-To/From; blocked replies never switch addresses. Select a specific inbound message with reply_to_activity_id; conversation_id can be omitted when selecting an activity. For WhatsApp outside 24h, use messaging_templates_list and pass template_id/template_vars. Optional channel defaults to selected/latest inbound phone transport. Explicit SMS/WhatsApp switches keep this conversation and its exact remote phone; select a verified sender for the requested channel. Later replies to that exact sender return to this conversation. Never switch channels without user authorization; email threads cannot change transport.",
			InputSchema: messageInputSchema(map[string]any{
				"id":                     map[string]any{"type": "integer", "minimum": 1},
				"channel":                map[string]any{"type": "string", "enum": []string{"email", "sms", "whatsapp"}, "description": "Optional reply transport. Defaults to selected/latest inbound phone transport. Explicit SMS/WhatsApp switches stay in the same conversation, use its exact remote number, and require a verified sender for that channel. Email cannot switch transport."},
				"body":                   map[string]any{"type": "string"},
				"conversation_id":        map[string]any{"type": "integer"},
				"reply_to_activity_id":   map[string]any{"type": "integer", "minimum": 1},
				"subject":                map[string]any{"type": "string", "description": "Email subject. Omitted/blank inherits the selected/latest inbound message subject through Messaging reply mode; legacy conversations inherit Re: <original subject> without duplicating Re:. Nonblank explicit subjects are preserved using the regular send contract. If a legacy conversation subject is also blank, an explicit subject is required. Resolved before dispatch and automatic idempotency calculation."},
				"body_html":              map[string]any{"type": "string"},
				"from":                   map[string]any{"type": "string"},
				"list_id":                map[string]any{"type": "integer"},
				"template_id":            map[string]any{"type": "integer", "minimum": 0},
				"content_sid":            map[string]any{"type": "string"},
				"template_vars":          map[string]any{"type": "object"},
				"vars":                   map[string]any{"type": "object"},
				"attachments":            map[string]any{"type": "array", "items": messageAttachmentInputSchema(), "maxItems": maxMessageAttachments},
				"attachment_storage_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": maxMessageAttachments},
				"idempotency_key":        map[string]any{"type": "string"},
			}),
			Handler: a.toolReply,
		},
		{
			Name:        "contacts_send_test",
			Description: "REAL EXTERNAL SEND to the contact: use only for an explicitly requested delivery test. This is not a sender/configuration check; use messaging_senders_list for that. For a free-form test, pass body and OMIT template_id, content_sid, template_vars, and other unused optional fields; never generate zero or empty placeholders. Uses the same provider path as contacts_send_message, is automatically deduplicated for five minutes, and is logged as *_test_sent without a conversation. New test emails require subject.",
			InputSchema: messageInputSchema(map[string]any{
				"id":                     map[string]any{"type": "integer", "minimum": 1},
				"body":                   map[string]any{"type": "string"},
				"channel":                map[string]any{"type": "string"},
				"subject":                map[string]any{"type": "string"},
				"body_html":              map[string]any{"type": "string"},
				"from":                   map[string]any{"type": "string"},
				"template_id":            map[string]any{"type": "integer", "minimum": 0},
				"content_sid":            map[string]any{"type": "string"},
				"template_vars":          map[string]any{"type": "object"},
				"vars":                   map[string]any{"type": "object"},
				"attachments":            map[string]any{"type": "array", "items": messageAttachmentInputSchema(), "maxItems": maxMessageAttachments},
				"attachment_storage_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": maxMessageAttachments},
				"idempotency_key":        map[string]any{"type": "string"},
			}),
			Handler: a.toolSendTest,
		},
		{
			Name:        "messaging_senders_list",
			Description: "Read-only sender/configuration check for the bound Messaging app. Use this to verify available senders; never send a placeholder message to test configuration. Args: channel? (email|sms|whatsapp), verified_only? (default true).",
			InputSchema: schemaObject(map[string]any{
				"channel":       map[string]any{"type": "string"},
				"verified_only": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolMessagingSendersList,
		},
		{
			Name:        "messaging_templates_list",
			Description: "List templates from the bound Messaging app. For WhatsApp outside the 24-hour window, pick an approved template and pass its id as template_id to contacts_send_message. Args: channel? (default whatsapp), approved_only? (default true for whatsapp), limit?.",
			InputSchema: schemaObject(map[string]any{
				"channel":       map[string]any{"type": "string"},
				"approved_only": map[string]any{"type": "boolean"},
				"limit":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolMessagingTemplatesList,
		},
		{
			Name:        "messaging_whatsapp_session_check",
			Description: "Check whether WhatsApp free-form sending is allowed. WhatsApp requires an inbound message from the contact to the chosen sender within 24 hours; otherwise use an approved template. Args: id/contact_id? (uses contact phone as recipient), to? (E.164 recipient override), from? (verified WhatsApp sender; defaults to CRM/Messaging WhatsApp sender). Returns active, from, to, since, last_inbound, expires_at, checked_at. The expiry is the latest matching inbound time plus 24 hours; outgoing messages do not extend it. A lookup failure is an error, not a closed window. Messaging rechecks at send time.",
			InputSchema: schemaObject(map[string]any{
				"id":         map[string]any{"type": "integer"},
				"contact_id": map[string]any{"type": "integer"},
				"to":         map[string]any{"type": "string"},
				"from":       map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolMessagingWhatsAppSessionCheck,
		},
		{
			Name:        "contacts_refresh_message_body",
			Description: "Recover one existing inbound email activity from its original in the bound Messaging app. Args: id (contact id), activity_id, dry_run? (default true; pass false to repair), normalize_formatting? (default false; repairs excessive blank lines only when the stored body exactly matches CRM's former HTML conversion), recover_sender? (default false; fills missing From metadata from the verified original). Matches project, source install, and RFC Message-ID. Preserves edited/complete bodies, existing sender metadata, IDs, status, timestamps, attachments, and workflows; never sends or redispatches mail. Returns recoverable, body_repaired, formatting_recoverable/formatting_repaired, and sender_recoverable/sender_repaired.",
			InputSchema: schemaObject(map[string]any{
				"id":                   map[string]any{"type": "integer"},
				"activity_id":          map[string]any{"type": "integer"},
				"dry_run":              map[string]any{"type": "boolean", "default": true},
				"normalize_formatting": map[string]any{"type": "boolean", "default": false},
				"recover_sender":       map[string]any{"type": "boolean", "default": false},
			}, []string{"id", "activity_id"}),
			Handler: a.toolRefreshMessageBody,
		},
		{
			Name:        "messaging_inbound_receive",
			Description: "Receive an inbound message dispatched by Messaging. Email requires matched_recipient or exactly one envelope recipient; visible To is not delivery proof. CRM validates the receiving identity against the bound project's Messaging senders/domains and ignores suppressed, unmatched, or foreign-project deliveries before creating CRM data. Internal plumbing; agents normally should not call this directly.",
			InputSchema: schemaObject(map[string]any{
				"message_id":          map[string]any{"type": "integer"},
				"channel":             map[string]any{"type": "string"},
				"from":                map[string]any{"type": "string"},
				"to":                  map[string]any{"type": "array"},
				"cc":                  map[string]any{"type": "array"},
				"subject":             map[string]any{"type": "string"},
				"body_text":           map[string]any{"type": "string"},
				"body_html":           map[string]any{"type": "string"},
				"message_id_header":   map[string]any{"type": "string"},
				"in_reply_to":         map[string]any{"type": "string"},
				"references":          map[string]any{"type": "array"},
				"headers":             map[string]any{"type": "object"},
				"received_at":         map[string]any{"type": "string"},
				"route_status":        map[string]any{"type": "string", "description": "Suppressed and no_match deliveries are ignored."},
				"envelope_recipients": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Actual SMTP delivery recipients; never inferred from visible To."},
				"matched_recipient":   map[string]any{"type": "string"},
				"matched_pattern":     map[string]any{"type": "string"},
				"to_subaddress":       map[string]any{"type": "string"},
				"attachments":         map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "maxItems": maxMessageAttachments},
			}, []string{"channel", "from"}),
			Handler: a.toolMessagingInboundReceive,
		},
		{
			Name:        "contacts_list_messageable",
			Description: "List contacts reachable on the given channel (or any channel). Automated / no-reply senders (tagged 'automated') are excluded by default — pass include_automated=true to include them. Args: channel? (email|sms|whatsapp), include_automated? (default false), limit? (default 100, max 500), cursor? (next_cursor of the previous page). Newest contacts first; while has_more is true, call again with next_cursor.",
			InputSchema: schemaObject(map[string]any{
				"channel":           map[string]any{"type": "string"},
				"include_automated": map[string]any{"type": "boolean"},
				"limit":             map[string]any{"type": "integer"},
				"cursor":            map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolListMessageable,
		},
		{
			Name:        "contacts_resolve_audience",
			Description: "Resolve exactly one segment, list, or contact into currently messageable recipients for a channel. Returns exact raw/eligible/excluded counts, exclusion reasons, healthy addresses, and cursor pagination. Args: channel (email|sms|whatsapp), exactly one of segment_id/list_id/contact_id, limit? (default 1000, max 5000), after_contact_id?, include_automated? (default false), include_counts? (default true; false skips full-audience counts and returns zero count fields).",
			InputSchema: schemaObject(map[string]any{
				"channel":           map[string]any{"type": "string", "enum": []string{"email", "sms", "whatsapp"}},
				"segment_id":        map[string]any{"type": "integer"},
				"list_id":           map[string]any{"type": "integer"},
				"contact_id":        map[string]any{"type": "integer"},
				"limit":             map[string]any{"type": "integer", "minimum": 1, "maximum": 5000},
				"after_contact_id":  map[string]any{"type": "integer"},
				"include_automated": map[string]any{"type": "boolean"},
				"include_counts":    map[string]any{"type": "boolean"},
			}, []string{"channel"}),
			HandlerCtx: a.toolResolveAudience,
		},
		{
			Name:        "contacts_list_conversations",
			Description: "List a contact's recent conversations, newest first. Each carries status (open|pending|closed|spam) + priority (low|normal|high|urgent). Args: id, channel?, status? (filter), limit? (default 50).",
			InputSchema: schemaObject(map[string]any{
				"id":      map[string]any{"type": "integer"},
				"channel": map[string]any{"type": "string"},
				"status":  map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolListConversations,
		},
		{
			Name:        "contacts_get_conversation",
			Description: "Fetch one conversation with its most recent activity page in chronological order. Args: id (contact id, optional safety check), conversation_id, activity_limit? (default 20, max 500), activity_offset? (from newest), full_bodies? (without activity_limit, a body over 4000 characters is cut and marked body_truncated with its body_length; pass full_bodies=true for whole bodies). While has_more is true, older activities follow at next_activity_offset; activity_total is the full count.",
			InputSchema: schemaObject(map[string]any{
				"id":              map[string]any{"type": "integer"},
				"conversation_id": map[string]any{"type": "integer"},
				"activity_limit":  map[string]any{"type": "integer"},
				"activity_offset": map[string]any{"type": "integer"},
				"full_bodies":     map[string]any{"type": "boolean"},
			}, []string{"conversation_id"}),
			Handler: a.toolGetConversation,
		},
		{
			Name:        "contacts_set_conversation_status",
			Description: "Set a conversation's workflow status and/or priority. status: open (needs us) | pending (waiting on the contact) | closed (resolved) | spam (mark contact spam and best-effort add Messaging suppression). priority: low | normal | high | urgent. Either may be omitted to leave unchanged. Closing an email conversation also marks its Gmail threads read through Messaging (removes UNREAD; the thread stays in the inbox; result in mailbox_update, never blocks the close). Inbound replies auto-reopen pending/closed threads but never spam threads. Args: conversation_id (req), id? (contact-id safety check), status?, priority?, spam_scope? (sender|domain; default sender), force? (allow common-domain suppression).",
			InputSchema: schemaObject(map[string]any{
				"id":              map[string]any{"type": "integer"},
				"conversation_id": map[string]any{"type": "integer"},
				"status":          map[string]any{"type": "string"},
				"priority":        map[string]any{"type": "string"},
				"spam_scope":      map[string]any{"type": "string"},
				"force":           map[string]any{"type": "boolean"},
			}, []string{"conversation_id"}),
			Handler: a.toolSetConversationStatus,
		},
		{
			Name:        "conversations_inbox",
			Description: "Cross-contact triage queue: conversations across all contacts, newest activity first, with contact summary + last-message snippet + automated/priority flags. Args: status? (open [default] | pending | closed | all), limit? (default 50, max 200), offset? (for paging), filters? array of {field, op, value}. Filter fields: channel, from, to, cc, bcc, contact, list, tag, priority. Ops: is, is_not, contains, domain, in.",
			Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false},
			InputSchema: schemaObject(map[string]any{
				"status":   map[string]any{"type": "string"},
				"limit":    map[string]any{"type": "integer"},
				"offset":   map[string]any{"type": "integer"},
				"filters":  map[string]any{"type": "array"},
				"channel":  map[string]any{"type": "string"},
				"from":     map[string]any{"type": "string"},
				"to":       map[string]any{"type": "string"},
				"list_id":  map[string]any{"type": "integer"},
				"tag":      map[string]any{"type": "string"},
				"priority": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolInbox,
		},
		{
			Name:        "pipelines_list",
			Description: "List CRM sales pipelines and their allowed stages. Agents should call this before creating or updating opportunities and use returned stage_id values. Args: include_archived? (default false).",
			InputSchema: schemaObject(map[string]any{
				"include_archived": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolPipelinesList,
		},
		{
			Name:        "pipeline_create",
			Description: "Create a sales pipeline. Args: name, description?, is_default?, stages? array of {name, position?, category? (open|won|lost), probability?}. If stages is omitted, CRM creates default sales stages.",
			InputSchema: schemaObject(map[string]any{
				"name":        map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"is_default":  map[string]any{"type": "boolean"},
				"stages":      map[string]any{"type": "array"},
			}, []string{"name"}),
			Handler: a.toolPipelineCreate,
		},
		{
			Name:        "pipeline_stage_create",
			Description: "Create a stage in a pipeline. Args: pipeline_id, name, position?, category? (open|won|lost, default open), probability?.",
			InputSchema: schemaObject(map[string]any{
				"pipeline_id": map[string]any{"type": "integer"},
				"name":        map[string]any{"type": "string"},
				"position":    map[string]any{"type": "integer"},
				"category":    map[string]any{"type": "string"},
				"probability": map[string]any{"type": "number"},
			}, []string{"pipeline_id", "name"}),
			Handler: a.toolPipelineStageCreate,
		},
		{
			Name:        "pipeline_stage_update",
			Description: "Update a pipeline stage. Args: id, patch. Mutable fields: name, position, category (open|won|lost), probability.",
			InputSchema: schemaObject(map[string]any{
				"id":    map[string]any{"type": "integer"},
				"patch": map[string]any{"type": "object"},
			}, []string{"id", "patch"}),
			Handler: a.toolPipelineStageUpdate,
		},
		{
			Name:        "pipeline_stage_archive",
			Description: "Archive a pipeline stage. Fails if active opportunities still use the stage. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolPipelineStageArchive,
		},
		{
			Name:        "opportunities_create",
			Description: "Create a pipeline-tracked opportunity for a contact. A contact can have multiple opportunities for different offers. Args: contact_id, title?, pipeline_id?, stage_id?, status? (open|won|lost), value?, currency?, offer_key?, offer_name?, source?, source_site?, sender_identity?, owner?, expected_close_date?, closed_at?, lost_reason?, note?.",
			InputSchema: schemaObject(map[string]any{
				"contact_id":          map[string]any{"type": "integer"},
				"title":               map[string]any{"type": "string"},
				"pipeline_id":         map[string]any{"type": "integer"},
				"stage_id":            map[string]any{"type": "integer"},
				"status":              map[string]any{"type": "string"},
				"value":               map[string]any{"type": "number"},
				"currency":            map[string]any{"type": "string"},
				"offer_key":           map[string]any{"type": "string"},
				"offer_name":          map[string]any{"type": "string"},
				"source":              map[string]any{"type": "string"},
				"source_site":         map[string]any{"type": "string"},
				"sender_identity":     map[string]any{"type": "string"},
				"owner":               map[string]any{"type": "string"},
				"expected_close_date": map[string]any{"type": "string"},
				"closed_at":           map[string]any{"type": "string"},
				"lost_reason":         map[string]any{"type": "string"},
				"note":                map[string]any{"type": "string"},
			}, []string{"contact_id"}),
			Handler: a.toolOpportunitiesCreate,
		},
		{
			Name:        "opportunities_update",
			Description: "Update an opportunity or move it to another stage. Args: opportunity_id or id, patch?; mutable fields may also be passed directly.",
			InputSchema: schemaObject(map[string]any{
				"opportunity_id": map[string]any{"type": "integer"},
				"id":             map[string]any{"type": "integer"},
				"patch":          map[string]any{"type": "object"},
				"stage_id":       map[string]any{"type": "integer"},
				"status":         map[string]any{"type": "string"},
				"value":          map[string]any{"type": "number"},
				"note":           map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolOpportunitiesUpdate,
		},
		{
			Name:        "opportunities_search",
			Description: "Search opportunities. Args: q?, status? (open|won|lost|all), contact_id?, pipeline_id?, stage_id?, offer_key?, sender_identity?, source_site?, owner?, list_id?, tag?, limit?, offset?.",
			InputSchema: schemaObject(map[string]any{
				"q":               map[string]any{"type": "string"},
				"status":          map[string]any{"type": "string"},
				"contact_id":      map[string]any{"type": "integer"},
				"pipeline_id":     map[string]any{"type": "integer"},
				"stage_id":        map[string]any{"type": "integer"},
				"offer_key":       map[string]any{"type": "string"},
				"sender_identity": map[string]any{"type": "string"},
				"source_site":     map[string]any{"type": "string"},
				"owner":           map[string]any{"type": "string"},
				"list_id":         map[string]any{"type": "integer"},
				"tag":             map[string]any{"type": "string"},
				"limit":           map[string]any{"type": "integer"},
				"offset":          map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolOpportunitiesSearch,
		},
		{
			Name:        "opportunities_get",
			Description: "Fetch one opportunity with stage history, contact snapshot, recent activities, and recent conversations. Args: opportunity_id or id, activity_limit?, conversation_limit?.",
			InputSchema: schemaObject(map[string]any{
				"opportunity_id":     map[string]any{"type": "integer"},
				"id":                 map[string]any{"type": "integer"},
				"activity_limit":     map[string]any{"type": "integer"},
				"conversation_limit": map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolOpportunitiesGet,
		},
		{
			Name:        "routing_rules_create",
			Description: "Create an inbound routing rule. Matches on recipient (which of our addresses it hit) and/or sender, then adds the contact to a list and/or tags it. Patterns: exact (a@b.com), domain (@b.com or *@b.com), local-any (support@*), or * for any. A rule needs at least one action. Args: name?, match_recipient?, match_sender?, add_list_id?, add_tag?, priority? (lower first), enabled? (default true).",
			InputSchema: schemaObject(map[string]any{
				"name":            map[string]any{"type": "string"},
				"match_recipient": map[string]any{"type": "string"},
				"match_sender":    map[string]any{"type": "string"},
				"add_list_id":     map[string]any{"type": "integer"},
				"add_tag":         map[string]any{"type": "string"},
				"priority":        map[string]any{"type": "integer"},
				"enabled":         map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolRoutingRulesCreate,
		},
		{
			Name:        "routing_rules_list",
			Description: "List inbound routing rules in priority order.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolRoutingRulesList,
		},
		{
			Name:        "routing_rules_delete",
			Description: "Delete (archive) an inbound routing rule. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolRoutingRulesDelete,
		},

		// ─── lists tools ──────────────────────────────────────────────
		// Explicit, configurable buckets of contacts. A contact can be
		// on multiple lists; each list carries its own sender defaults.
		{
			Name:        "lists_create",
			Description: "Create a new list. Args: name, slug? (auto-derived from name), description?, default_sender_email?, default_sender_phone?, inbound_route_pattern?.",
			InputSchema: schemaObject(map[string]any{
				"name":                  map[string]any{"type": "string"},
				"slug":                  map[string]any{"type": "string"},
				"description":           map[string]any{"type": "string"},
				"default_sender_email":  map[string]any{"type": "string"},
				"default_sender_phone":  map[string]any{"type": "string"},
				"inbound_route_pattern": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolListsCreate,
		},
		{
			Name:        "lists_list",
			Description: "List active lists in this project. Args: include_archived? (default false).",
			InputSchema: schemaObject(map[string]any{
				"include_archived": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolListsList,
		},
		{
			Name:        "lists_get",
			Description: "Fetch one list. Args: id OR slug.",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"slug": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolListsGet,
		},
		{
			Name:        "lists_update",
			Description: "Partial-patch a list. Mutable fields: name, description, default_sender_email, default_sender_phone, inbound_route_pattern. Args: id, patch.",
			InputSchema: schemaObject(map[string]any{
				"id":    map[string]any{"type": "integer"},
				"patch": map[string]any{"type": "object"},
			}, []string{"id", "patch"}),
			Handler: a.toolListsUpdate,
		},
		{
			Name:        "lists_archive",
			Description: "Archive a list (soft delete). Members rows are kept. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolListsArchive,
		},
		{
			Name:        "lists_add_contact",
			Description: "Add a contact to a list. Idempotent. Args: list_id, contact_id, source?.",
			InputSchema: schemaObject(map[string]any{
				"list_id":    map[string]any{"type": "integer"},
				"contact_id": map[string]any{"type": "integer"},
				"source":     map[string]any{"type": "string"},
			}, []string{"list_id", "contact_id"}),
			Handler: a.toolListsAddContact,
		},
		{
			Name:        "lists_remove_contact",
			Description: "Remove a contact from a list. Args: list_id, contact_id.",
			InputSchema: schemaObject(map[string]any{
				"list_id":    map[string]any{"type": "integer"},
				"contact_id": map[string]any{"type": "integer"},
			}, []string{"list_id", "contact_id"}),
			Handler: a.toolListsRemoveContact,
		},
		{
			Name:        "lists_membership",
			Description: "Which active lists is a contact on? Args: contact_id.",
			InputSchema: schemaObject(map[string]any{
				"contact_id": map[string]any{"type": "integer"},
			}, []string{"contact_id"}),
			Handler: a.toolListsMembership,
		},
		{
			Name:        "lists_eval",
			Description: "Return the active contact_ids in a list, paged. Same shape as segments_eval so downstream consumers (e.g. campaigns) handle either uniformly. Args: id (list id), limit? (default/max 5000), after_contact_id?. Follow next_after_contact_id until an empty page.",
			InputSchema: schemaObject(map[string]any{
				"id":               map[string]any{"type": "integer"},
				"limit":            map[string]any{"type": "integer"},
				"after_contact_id": map[string]any{"type": "integer", "minimum": 0},
			}, []string{"id"}),
			Handler: a.toolListsEval,
		},

		// ─── segments tools ────────────────────────────────────────
		// Saved filters over contacts. Definition is a JSON array of
		// predicate entries (column-level {field,op,value} or synthetic
		// {predicate, ...}); v0.5 supports tag_in/not_in, attribute,
		// last_activity_within, channel_present, in_list/not_in_list,
		// not_in_segment. Two kinds: dynamic (re-evaluates on every
		// call), static (frozen snapshot via segments_materialise).
		{
			Name:        "segments_create",
			Description: "Create a segment. Args: name, kind (dynamic|static, default dynamic), description?, list_id? (optional list scope), definition. " + segmentDefinitionContract,
			InputSchema: segmentCreateInputSchema(),
			Handler:     a.toolSegmentsCreate,
		},
		{
			Name:        "segments_list",
			Description: "List segments in this project. Args: include_archived? (default false).",
			InputSchema: schemaObject(map[string]any{
				"include_archived": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolSegmentsList,
		},
		{
			Name:        "segments_get",
			Description: "Fetch one segment by id, including its definition.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolSegmentsGet,
		},
		{
			Name:        "segments_update",
			Description: "Partial-patch a segment (name, description, kind, list_id, definition). Mutating definition busts the cached count. " + segmentDefinitionContract,
			InputSchema: segmentUpdateInputSchema(),
			Handler:     a.toolSegmentsUpdate,
		},
		{
			Name:        "segments_delete",
			Description: "Archive a segment (soft-delete). The snapshot rows stay until the segment is hard-deleted.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolSegmentsDelete,
		},
		{
			Name:        "segments_eval",
			Description: "Evaluate a segment and return matching contact IDs. Dynamic kind re-runs the filter; static returns the snapshot. Args: id, limit? (default 200, max 5000), after_contact_id?. Follow next_after_contact_id until an empty page.",
			InputSchema: schemaObject(map[string]any{
				"id":               map[string]any{"type": "integer"},
				"limit":            map[string]any{"type": "integer"},
				"after_contact_id": map[string]any{"type": "integer", "minimum": 0},
			}, []string{"id"}),
			Handler: a.toolSegmentsEval,
		},
		{
			Name:        "segments_count",
			Description: "Cheap segment size — TTL-cached for dynamic segments (5min), exact for static. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolSegmentsCount,
		},
		{
			Name:        "segments_materialise",
			Description: "Freeze a segment's current dynamic membership into a static snapshot. Used by campaigns at start-time so the audience doesn't shift mid-send. Promotes the segment to kind=static. Args: id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolSegmentsMaterialise,
		},
	}, a.draftTools()...)
}

func main() { sdk.Run(&App{}) }

// ─── Project resolution ────────────────────────────────────────────
//
// resolveProject picks the partition key for this call.
//
//   - `scope: project` install — APTEVA_PROJECT_ID env is set at boot.
//     Every call uses it. Args/headers ignored as a defensive measure.
//   - `scope: global` install — env is empty. The caller MUST pass
//     project_id explicitly: agents do it via the `_project_id` arg
//     the platform injects; dashboard requests do it via ?project_id.
//
// Returning ("", error) is the safe-default — handlers refuse to
// touch the DB without a partition key.

func resolveProjectFromArgs(args map[string]any) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if v, ok := args["_project_id"].(string); ok && v != "" {
		return v, nil
	}
	return "", errors.New("project_id missing — pass _project_id when scope=global")
}

func resolveProjectFromRequest(r *http.Request) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if v := r.URL.Query().Get("project_id"); v != "" {
		return v, nil
	}
	return "", errors.New("project_id required in query string when install scope=global")
}

// ─── Domain types ──────────────────────────────────────────────────

type Contact struct {
	MergedIntoID int64 `json:"merged_into_id,omitempty"`
	// ExternalRefs links an imported contact to the services it came from.
	ExternalRefs   []externalRef `json:"external_refs,omitempty"`
	ID             int64         `json:"id"`
	ProjectID      string        `json:"project_id,omitempty"`
	FirstName      string        `json:"first_name,omitempty"`
	LastName       string        `json:"last_name,omitempty"`
	DisplayName    string        `json:"display_name,omitempty"`
	Pronouns       string        `json:"pronouns,omitempty"`
	PrimaryEmail   string        `json:"primary_email,omitempty"`
	PrimaryPhone   string        `json:"primary_phone,omitempty"`
	Company        string        `json:"company,omitempty"`
	JobTitle       string        `json:"job_title,omitempty"`
	OwnerUserID    *int64        `json:"owner_user_id,omitempty"`
	Status         string        `json:"status"`
	Source         string        `json:"source,omitempty"`
	FirstContactAt string        `json:"first_contact_at,omitempty"`
	LastContactAt  string        `json:"last_contact_at,omitempty"`
	CreatedAt      string        `json:"created_at,omitempty"`
	UpdatedAt      string        `json:"updated_at,omitempty"`
	Channels       []Channel     `json:"channels,omitempty"`
	Tags           []string      `json:"tags,omitempty"`
	Attributes     []Attribute   `json:"attributes,omitempty"`
}

type Channel struct {
	ID                         int64                   `json:"id,omitempty"`
	Kind                       string                  `json:"kind"`
	Value                      string                  `json:"value"`
	Label                      string                  `json:"label,omitempty"`
	IsPrimary                  bool                    `json:"is_primary,omitempty"`
	VerifiedAt                 string                  `json:"verified_at,omitempty"`
	Source                     string                  `json:"source,omitempty"`
	VerificationVerdict        string                  `json:"verification_verdict,omitempty"`
	VerificationConfidence     string                  `json:"verification_confidence,omitempty"`
	VerificationReason         string                  `json:"verification_reason,omitempty"`
	VerificationRecommendation string                  `json:"verification_recommendation,omitempty"`
	VerificationSource         string                  `json:"verification_source,omitempty"`
	VerificationSuggestedValue string                  `json:"verification_suggested_value,omitempty"`
	VerificationCheckedAt      string                  `json:"verification_checked_at,omitempty"`
	VerificationDetails        map[string]any          `json:"verification_details,omitempty"`
	Deliverability             []ChannelDeliverability `json:"deliverability,omitempty"`
}

type Attribute struct {
	Key          string `json:"key"`
	Label        string `json:"label,omitempty"`
	Type         string `json:"type,omitempty"`
	Value        any    `json:"value"`
	Source       string `json:"source,omitempty"`
	SourceDetail string `json:"source_detail,omitempty"`
	SetAt        string `json:"set_at,omitempty"`
}

type Activity struct {
	ID               int64                `json:"id"`
	ContactID        int64                `json:"contact_id"`
	Kind             string               `json:"kind"`
	Body             string               `json:"body"`
	BodyTruncated    bool                 `json:"body_truncated,omitempty"`
	BodyLength       int                  `json:"body_length,omitempty"` // full length in characters, when truncated
	OccurredAt       string               `json:"occurred_at"`
	Source           string               `json:"source,omitempty"`
	SourceDetail     string               `json:"-"`
	ConversationID   int64                `json:"conversation_id,omitempty"`
	MessageIDHeader  string               `json:"message_id_header,omitempty"`
	MessagingID      int64                `json:"messaging_id,omitempty"`
	IdempotencyKey   string               `json:"idempotency_key,omitempty"`
	MessageStatus    *MessageStatus       `json:"message_status,omitempty"`
	TemplateSnapshot *TemplateSnapshot    `json:"template_snapshot,omitempty"`
	Attachments      []ActivityAttachment `json:"attachments"`
}

type MessageStatus struct {
	ID                int64                 `json:"id"`
	Direction         string                `json:"direction,omitempty"`
	Status            string                `json:"status"`
	StatusReason      string                `json:"status_reason,omitempty"`
	ProviderMessageID string                `json:"provider_message_id,omitempty"`
	SentAt            string                `json:"sent_at,omitempty"`
	ReceivedAt        string                `json:"received_at,omitempty"`
	LastEventAt       string                `json:"last_event_at,omitempty"`
	EventCounts       map[string]int        `json:"event_counts,omitempty"`
	Events            []*MessageStatusEvent `json:"events,omitempty"`
}

type MessageStatusEvent struct {
	Kind       string `json:"kind"`
	Recipient  string `json:"recipient,omitempty"`
	Reason     string `json:"reason,omitempty"`
	OccurredAt string `json:"occurred_at,omitempty"`
}

// Activity kinds. Stored as TEXT (no SQL CHECK), so adding a new kind
// is purely a Go-side change. Kinds split into three families:
//
//   - "human" kinds the agent or operator logs directly (call, meeting,
//     note, system) — never linked to a conversation.
//   - "message" kinds emitted when a message is sent or received via
//     the messaging app — always linked to a conversation_id.
//   - "*_send_failed" kinds emitted when a send was attempted but the
//     provider rejected it. First-class so the activity timeline shows
//     what was tried, not just what succeeded.
//   - "*_test_sent" kinds for messages flagged as tests; UI filters
//     them out by default but agents can see them on read.
const (
	ActivityKindCall    = "call"
	ActivityKindMeeting = "meeting"
	ActivityKindNote    = "note"
	ActivityKindSystem  = "system"

	ActivityKindEmailSent        = "email_sent"
	ActivityKindEmailReceived    = "email_received"
	ActivityKindSMSSent          = "sms_sent"
	ActivityKindSMSReceived      = "sms_received"
	ActivityKindWhatsAppSent     = "whatsapp_sent"
	ActivityKindWhatsAppReceived = "whatsapp_received"

	ActivityKindEmailSendFailed    = "email_send_failed"
	ActivityKindSMSSendFailed      = "sms_send_failed"
	ActivityKindWhatsAppSendFailed = "whatsapp_send_failed"

	ActivityKindEmailTestSent    = "email_test_sent"
	ActivityKindSMSTestSent      = "sms_test_sent"
	ActivityKindWhatsAppTestSent = "whatsapp_test_sent"
)

// ─── Tool handlers ─────────────────────────────────────────────────

func (a *App) toolSearch(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	q, _ := args["q"].(string)
	limit := intArg(args, "limit", 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := intArg(args, "offset", 0)
	filters, _ := args["filters"].([]any)
	rows, err := dbSearch(ctx.AppReadDB(), pid, q, filters, limit, offset)
	if err != nil {
		return nil, err
	}
	total, err := dbSearchCount(ctx.AppReadDB(), pid, q, filters)
	if err != nil {
		return nil, err
	}
	return map[string]any{"contacts": rows, "count": len(rows), "total": total, "offset": offset}, nil
}

func (a *App) toolGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	c, err := lookupContact(ctx.AppDB(), pid, args)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return contactCurrentStateResponse(nil, nil, false), nil
	}
	syncUncheckedContactSuppressions(ctx, pid, c.ID)
	lists, err := loadContactCurrentState(ctx.AppDB(), pid, c)
	if err != nil {
		return nil, err
	}
	return contactCurrentStateResponse(c, lists, true), nil
}

func (a *App) toolGetContext(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	activityLimit := boundedContactReadLimit(args, "activity_limit", 10)
	conversationLimit := boundedContactReadLimit(args, "conversation_limit", 10)
	opportunityLimit := boundedContactReadLimit(args, "opportunity_limit", 20)
	c, err := lookupContact(ctx.AppDB(), pid, args)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return contactContextResponse(
			nil, nil, nil, nil, nil, false,
			activityLimit, 0, conversationLimit, 0, opportunityLimit, 0,
		), nil
	}
	syncUncheckedContactSuppressions(ctx, pid, c.ID)
	lists, err := loadContactCurrentState(ctx.AppDB(), pid, c)
	if err != nil {
		return nil, err
	}
	activities, err := dbActivities(ctx.AppDB(), pid, c.ID, activityLimit)
	if err != nil {
		return nil, err
	}
	activityTotal, err := dbActivityCount(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return nil, err
	}
	conversations, err := dbConversationsList(ctx.AppDB(), pid, c.ID, "", "", conversationLimit)
	if err != nil {
		return nil, err
	}
	conversationTotal, err := dbConversationCount(ctx.AppDB(), pid, c.ID)
	if err != nil {
		return nil, err
	}
	opportunities, opportunityTotal, err := dbOpportunitiesSearch(ctx.AppDB(), pid, map[string]any{
		"contact_id": c.ID,
		"status":     "all",
		"limit":      opportunityLimit,
	})
	if err != nil {
		return nil, err
	}
	return contactContextResponse(
		c, lists, activities, conversations, opportunities, true,
		activityLimit, activityTotal,
		conversationLimit, conversationTotal,
		opportunityLimit, opportunityTotal,
	), nil
}

func loadContactCurrentState(db *sql.DB, pid string, c *Contact) ([]*List, error) {
	c.ExternalRefs = externalRefsFor(db, pid, refContact, c.ID)
	if err := loadChannels(db, c); err != nil {
		return nil, err
	}
	if err := loadTags(db, c); err != nil {
		return nil, err
	}
	if err := loadAttributes(db, c); err != nil {
		return nil, err
	}
	return dbListsForContact(db, pid, c.ID)
}

func contactCurrentStateResponse(c *Contact, lists []*List, found bool) map[string]any {
	if lists == nil {
		lists = []*List{}
	}
	return map[string]any{
		"contact":  c,
		"lists":    lists,
		"found":    found,
		"included": []string{"contact", "channels", "tags", "attributes", "lists"},
		"excluded": []string{"activities", "conversations", "opportunities"},
	}
}

func contactContextResponse(
	c *Contact,
	lists []*List,
	activities []*Activity,
	conversations []*Conversation,
	opportunities []*Opportunity,
	found bool,
	activityLimit, activityTotal,
	conversationLimit, conversationTotal,
	opportunityLimit, opportunityTotal int,
) map[string]any {
	if lists == nil {
		lists = []*List{}
	}
	if activities == nil {
		activities = []*Activity{}
	}
	if conversations == nil {
		conversations = []*Conversation{}
	}
	if opportunities == nil {
		opportunities = []*Opportunity{}
	}
	return map[string]any{
		"contact":       c,
		"lists":         lists,
		"activities":    activities,
		"conversations": conversations,
		"opportunities": opportunities,
		"found":         found,
		"included":      []string{"contact", "channels", "tags", "attributes", "lists", "activities", "conversations", "opportunities"},
		"excluded":      []string{},
		"collection_info": map[string]any{
			"activities":    collectionReadInfo(len(activities), activityTotal, activityLimit),
			"conversations": collectionReadInfo(len(conversations), conversationTotal, conversationLimit),
			"opportunities": collectionReadInfo(len(opportunities), opportunityTotal, opportunityLimit),
		},
	}
}

func collectionReadInfo(returned, total, limit int) map[string]any {
	return map[string]any{
		"returned":  returned,
		"total":     total,
		"limit":     limit,
		"truncated": total > returned,
	}
}

func boundedContactReadLimit(args map[string]any, key string, defaultValue int) int {
	limit := intArg(args, key, defaultValue)
	if limit <= 0 {
		return defaultValue
	}
	if limit > 200 {
		return 200
	}
	return limit
}

func dbActivityCount(db *sql.DB, pid string, contactID int64) (int, error) {
	var total int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM contact_activities WHERE project_id = ? AND contact_id = ?`,
		pid, contactID,
	).Scan(&total)
	return total, err
}

func dbConversationCount(db *sql.DB, pid string, contactID int64) (int, error) {
	var total int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM contact_conversations WHERE project_id = ? AND contact_id = ?`,
		pid, contactID,
	).Scan(&total)
	return total, err
}

func (a *App) toolCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	listIDs, err := resolveCreateListIDs(ctx.AppDB(), pid, args)
	if err != nil {
		return nil, err
	}
	c, verifications, err := createContactWithEmailVerification(ctx, pid, args, true)
	if err != nil {
		return nil, err
	}
	emitListMembershipsAdded(ctx, pid, c.ID, listIDs)
	emitContact(ctx, pid, "contact.added", c)
	out := map[string]any{"contact": c, "email_verifications": verifications}
	if len(listIDs) > 0 {
		out["lists_added"] = listIDs
	}
	return out, nil
}

func (a *App) toolUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	patch, _ := args["patch"].(map[string]any)
	if id == 0 || patch == nil {
		return nil, errors.New("id and patch required")
	}
	if _, present := args["attributes"]; present {
		return nil, errors.New("attributes must be inside patch.attributes as an array of {key,value,source?}; use contacts_attribute_definitions_list to discover keys and types")
	}
	source, _ := args["source"].(string)
	c, verifications, err := updateContactWithEmailVerification(ctx, pid, id, patch, source)
	if err != nil {
		return nil, err
	}
	if err := loadChannels(ctx.AppDB(), c); err != nil {
		return nil, err
	}
	emitContact(ctx, pid, "contact.updated", c)
	return map[string]any{"contact": c, "email_verifications": verifications}, nil
}

func (a *App) toolUpsertByChannel(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	kind, _ := args["kind"].(string)
	value, _ := args["value"].(string)
	if kind == "" || value == "" {
		return nil, errors.New("kind and value required")
	}
	defaults, _ := args["defaults"].(map[string]any)
	source, _ := args["source"].(string)
	c, created, verifications, err := upsertContactWithEmailVerification(ctx, pid, kind, value, defaults, source, true)
	if err != nil {
		return nil, err
	}
	// Ensure list membership regardless of created/found — "upsert into
	// this list" is the natural semantic (idempotent).
	listsAdded := addContactToLists(ctx, pid, c.ID, args, "contacts_upsert")
	if created {
		emitContact(ctx, pid, "contact.added", c)
	} else {
		emitContact(ctx, pid, "contact.updated", c)
	}
	out := map[string]any{"contact": c, "was_created": created, "email_verifications": verifications}
	if len(listsAdded) > 0 {
		out["lists_added"] = listsAdded
	}
	return out, nil
}

func (a *App) toolVerifyEmail(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	contactID := int64Arg(args, "contact_id")
	channelID := int64Arg(args, "channel_id")
	if contactID == 0 || channelID == 0 {
		return nil, errors.New("contact_id and channel_id required")
	}
	smtp, _ := args["smtp"].(bool)
	contact, result, err := a.verifyContactEmail(ctx, pid, contactID, channelID, smtp)
	if err != nil {
		return nil, err
	}
	return map[string]any{"contact": contact, "email_verification": result}, nil
}

func (a *App) toolMerge(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	loser := int64Arg(args, "loser_id")
	winner := int64Arg(args, "winner_id")
	if loser == 0 || winner == 0 || loser == winner {
		return nil, errors.New("loser_id and winner_id required and must differ")
	}
	notes, _ := args["notes"].(string)
	source, _ := args["source"].(string)
	loserListIDs, listErr := dbActiveListIDsForContact(ctx.AppDB(), pid, loser)
	if listErr != nil {
		ctx.Logger().Warn("merge loser list snapshot failed", "contact_id", loser, "err", listErr)
		loserListIDs = []int64{}
	}
	if err := dbMerge(ctx.AppDB(), pid, loser, winner, notes, source); err != nil {
		return nil, err
	}
	winnerListIDs, listErr := dbActiveListIDsForContact(ctx.AppDB(), pid, winner)
	if listErr != nil {
		ctx.Logger().Warn("merge winner list snapshot failed", "contact_id", winner, "err", listErr)
		winnerListIDs = []int64{}
	}
	if ctx != nil {
		emitCRMEvent(ctx, pid, "contact.merged", map[string]any{
			"winner_id":                   winner,
			"loser_id":                    loser,
			"winner_list_ids":             winnerListIDs,
			"loser_list_ids_before_merge": loserListIDs,
		})
	}
	return map[string]any{"merged": true, "winner_id": winner, "loser_id": loser}, nil
}

// emitContact broadcasts a contact mutation. Best-effort: ctx.Emit is
// fire-and-forget and the DB write has already committed. Subscribers
// re-fetch the row themselves rather than trusting the payload. The shared
// event enricher adds the complete active list membership snapshot.
func emitContact(ctx *sdk.AppCtx, pid, topic string, c *Contact) {
	if ctx == nil || c == nil {
		return
	}
	payload := map[string]any{
		"id":           c.ID,
		"display_name": c.DisplayName,
		"first_name":   c.FirstName,
		"last_name":    c.LastName,
		"archived":     c.Status == "archived",
	}
	emitCRMEvent(ctx, pid, topic, payload)
}

// addContactToLists provides the idempotent best-effort membership semantics
// used by upsert: a found contact is still added to every valid requested
// list, while stale references are skipped. New contact creation uses the
// strict transactional path in dbCreate instead.
func addContactToLists(ctx *sdk.AppCtx, pid string, contactID int64, args map[string]any, source string) []int64 {
	db := ctx.AppDB()
	refs := []any{}
	if arr, ok := args["list_ids"].([]any); ok {
		refs = append(refs, arr...)
	}
	if v, ok := args["list_id"]; ok && v != nil {
		refs = append(refs, v)
	}
	var applied []int64
	for _, ref := range refs {
		lid := resolveListRef(db, pid, ref)
		if lid == 0 {
			continue
		}
		if changed, err := dbListAddContactChanged(db, pid, lid, contactID, source); err == nil && changed {
			applied = append(applied, lid)
			emitCRMEvent(ctx, pid, "list.member.added", map[string]any{"list_id": lid, "contact_id": contactID})
		}
	}
	return applied
}

func emitListMembershipsAdded(ctx *sdk.AppCtx, pid string, contactID int64, listIDs []int64) {
	if ctx == nil {
		return
	}
	for _, listID := range listIDs {
		emitCRMEvent(ctx, pid, "list.member.added", map[string]any{"list_id": listID, "contact_id": contactID})
	}
}

func resolveCreateListIDs(db *sql.DB, pid string, args map[string]any) ([]int64, error) {
	refs := []any{}
	if raw, exists := args["list_ids"]; exists {
		switch items := raw.(type) {
		case []any:
			refs = append(refs, items...)
		case []int64:
			for _, item := range items {
				refs = append(refs, item)
			}
		case []string:
			for _, item := range items {
				refs = append(refs, item)
			}
		default:
			return nil, fmt.Errorf("list_ids: expected array of list ids or slugs, got %T", raw)
		}
	}
	if ref, exists := args["list_id"]; exists && ref != nil {
		refs = append(refs, ref)
	}

	ids := make([]int64, 0, len(refs))
	seen := map[int64]bool{}
	for i, ref := range refs {
		id, err := resolveCreateListRef(db, pid, ref)
		if err != nil {
			return nil, fmt.Errorf("list reference %d: %w", i, err)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func resolveCreateListRef(db *sql.DB, pid string, ref any) (int64, error) {
	var id int64
	switch value := ref.(type) {
	case float64:
		id = int64(value)
		if id <= 0 || float64(id) != value {
			return 0, fmt.Errorf("invalid numeric list id %v", value)
		}
	case int:
		id = int64(value)
	case int64:
		id = value
	case string:
		value = strings.TrimSpace(value)
		if value == "" {
			return 0, errors.New("list id or slug cannot be empty")
		}
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
			id = parsed
		} else {
			list, err := dbListBySlug(db, pid, value)
			if err != nil {
				return 0, err
			}
			if list == nil || list.ArchivedAt != "" {
				return 0, fmt.Errorf("list slug %q not found in this project", value)
			}
			return list.ID, nil
		}
	default:
		return 0, fmt.Errorf("expected list id or slug, got %T", ref)
	}
	if id <= 0 {
		return 0, fmt.Errorf("invalid list id %d", id)
	}
	list, err := dbListGet(db, pid, id)
	if err != nil {
		return 0, err
	}
	if list == nil || list.ArchivedAt != "" {
		return 0, fmt.Errorf("list %d not found in this project", id)
	}
	return list.ID, nil
}

// resolveListRef turns a list reference (numeric id or slug, in either
// JSON-number or string form) into a verified list id, or 0 if it
// doesn't resolve to a real list in this project.
func resolveListRef(db *sql.DB, pid string, ref any) int64 {
	var id int64
	switch v := ref.(type) {
	case float64:
		id = int64(v)
	case int:
		id = int64(v)
	case int64:
		id = v
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			id = n
		} else if l, _ := dbListBySlug(db, pid, s); l != nil {
			return l.ID // dbListBySlug already verified existence
		} else {
			return 0
		}
	default:
		return 0
	}
	if id == 0 {
		return 0
	}
	if l, _ := dbListGet(db, pid, id); l != nil {
		return l.ID
	}
	return 0
}

func (a *App) toolLogActivity(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid := int64Arg(args, "contact_id")
	kind, _ := args["kind"].(string)
	body, _ := args["body"].(string)
	if cid == 0 || kind == "" || body == "" {
		return nil, errors.New("contact_id, kind, body required")
	}
	occurred, _ := args["occurred_at"].(string)
	if occurred == "" {
		occurred = time.Now().UTC().Format(time.RFC3339Nano)
	}
	source, _ := args["source"].(string)
	act, err := dbLogActivity(ctx.AppDB(), pid, cid, kind, body, occurred, source)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		emitCRMEvent(ctx, pid, "contact.activity.added", map[string]any{
			"contact_id":      cid,
			"activity_id":     act.ID,
			"conversation_id": act.ConversationID,
			"kind":            kind,
			"source":          act.Source,
		})
	}
	return map[string]any{"activity": act}, nil
}

func (a *App) toolSetAttribute(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	cid := int64Arg(args, "contact_id")
	key, _ := args["key"].(string)
	if cid == 0 || key == "" {
		return nil, errors.New("contact_id and key required")
	}
	rawValue, present := args["value"]
	if !present {
		return nil, errors.New("value required; use explicit JSON null to clear an optional attribute")
	}
	value, err := normalizeMCPAttributeValue(ctx.AppDB(), pid, key, rawValue)
	if err != nil {
		return nil, err
	}
	source, _ := args["source"].(string)
	if err := dbSetAttribute(ctx.AppDB(), pid, cid, key, value, source); err != nil {
		return nil, err
	}
	if c, err := dbGetByID(ctx.AppDB(), pid, cid); err == nil && c != nil {
		emitContact(ctx, pid, "contact.updated", c)
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) toolDefineAttribute(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	key, _ := args["key"].(string)
	label, _ := args["label"].(string)
	typ, _ := args["type"].(string)
	if key == "" || label == "" || typ == "" {
		return nil, errors.New("key, label, type required")
	}
	enumValues, _ := args["enum_values"].([]any)
	required, _ := args["required"].(bool)
	sortOrder := intArg(args, "sort_order", 0)
	def, err := dbDefineAttribute(ctx.AppDB(), pid, key, label, typ, enumValues, required, sortOrder)
	if err != nil {
		return nil, err
	}
	return map[string]any{"attribute_def": def}, nil
}

// ─── HTTP handlers (delegate to the same DB helpers) ───────────────

func (a *App) handleHTTPSearch(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	// Optional structured filters, passed as a URL-encoded JSON array so
	// the panel can mix core-field {field,op,value} and custom-field
	// {attribute,op,value} entries on a GET.
	var filters []any
	if raw := r.URL.Query().Get("filters"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			httpErr(w, http.StatusBadRequest, "filters must be a JSON array: "+err.Error())
			return
		}
	}
	rows, err := dbSearch(ctx.AppReadDB(), pid, q, filters, limit, offset)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	total, err := dbSearchCount(ctx.AppReadDB(), pid, q, filters)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, map[string]any{"contacts": rows, "total": total, "offset": offset})
}

func (a *App) handleHTTPCreate(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	listIDs, err := resolveCreateListIDs(ctx.AppDB(), pid, body)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, verifications, err := createContactWithEmailVerification(ctx, pid, body, true)
	if err != nil {
		writeContactVerificationHTTPError(w, err)
		return
	}
	emitListMembershipsAdded(ctx, pid, c.ID, listIDs)
	emitContact(ctx, pid, "contact.added", c)
	out := map[string]any{"contact": c, "email_verifications": verifications}
	if len(listIDs) > 0 {
		out["lists_added"] = listIDs
	}
	httpJSON(w, out)
}

// /contacts/<id> — split here between detail GET and the activities sub-route.
func (a *App) handleHTTPGetOrChild(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/contacts/")
	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	if len(parts) == 2 && parts[1] == "activities" {
		acts, err := dbActivities(ctx.AppDB(), pid, id, 50)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"activities": acts})
		return
	}
	c, err := dbGetByID(ctx.AppDB(), pid, id)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	syncUncheckedContactSuppressions(ctx, pid, c.ID)
	_ = loadChannels(ctx.AppDB(), c)
	_ = loadTags(ctx.AppDB(), c)
	_ = loadAttributes(ctx.AppDB(), c)
	httpJSON(w, map[string]any{"contact": c})
}

func (a *App) handleHTTPUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/contacts/"), 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	var patch map[string]any
	if err := decodeJSONBody(w, r, &patch); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	source, _ := patch["source"].(string)
	delete(patch, "source")
	c, verifications, err := updateContactWithEmailVerification(ctx, pid, id, patch, source)
	if err != nil {
		writeContactVerificationHTTPError(w, err)
		return
	}
	emitContact(ctx, pid, "contact.updated", c)
	httpJSON(w, map[string]any{"contact": c, "email_verifications": verifications})
}

func writeContactVerificationHTTPError(w http.ResponseWriter, err error) {
	var policyErr *EmailVerificationPolicyError
	if errors.As(err, &policyErr) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":               err.Error(),
			"email_verifications": policyErr.Results,
		})
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		httpErr(w, http.StatusNotFound, "contact not found")
		return
	}
	httpErr(w, http.StatusInternalServerError, err.Error())
}

func (a *App) handleHTTPVerifyEmail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	parts := contactsPathParts(r)
	if len(parts) != 4 || parts[1] != "channels" || parts[3] != "verify" {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	contactID, _ := strconv.ParseInt(parts[0], 10, 64)
	channelID, _ := strconv.ParseInt(parts[2], 10, 64)
	if contactID == 0 || channelID == 0 {
		httpErr(w, http.StatusBadRequest, "contact_id and channel_id required")
		return
	}
	var body struct {
		SMTP bool `json:"smtp"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, &body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	contact, result, err := a.verifyContactEmail(ctx, pid, contactID, channelID, body.SMTP)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpErr(w, http.StatusNotFound, "email channel not found")
		} else {
			httpErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	httpJSON(w, map[string]any{"contact": contact, "email_verification": result})
}

func (a *App) handleHTTPArchive(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/contacts/"), 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	listIDs, listErr := dbActiveListIDsForContact(ctx.AppDB(), pid, id)
	if listErr != nil {
		ctx.Logger().Warn("contact archive list snapshot failed", "contact_id", id, "err", listErr)
		listIDs = []int64{}
	}
	if _, err := ctx.AppDB().Exec(
		`UPDATE contacts SET status='archived', updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND project_id = ?`, id, pid); err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ctx != nil {
		emitCRMEvent(ctx, pid, "contact.deleted", map[string]any{
			"id":                     id,
			"list_ids_before_delete": listIDs,
		})
	}
	httpJSON(w, map[string]any{"archived": true})
}

func (a *App) handleHTTPListAttrDefs(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defs, err := dbListAttrDefs(ctx.AppDB(), pid)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"attribute_defs": defs})
}

func (a *App) handleHTTPCreateAttrDef(w http.ResponseWriter, r *http.Request) {
	ctx := getAppCtx(r)
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := decodeJSONBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	key, _ := body["key"].(string)
	label, _ := body["label"].(string)
	typ, _ := body["type"].(string)
	if key == "" || label == "" || typ == "" {
		httpErr(w, http.StatusBadRequest, "key, label, type required")
		return
	}
	enumValues, _ := body["enum_values"].([]any)
	required, _ := body["required"].(bool)
	sort, _ := body["sort_order"].(float64)
	def, err := dbDefineAttribute(ctx.AppDB(), pid, key, label, typ, enumValues, required, int(sort))
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"attribute_def": def})
}

// ─── DB helpers ────────────────────────────────────────────────────

type sqlQueryExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func parseContactTags(args map[string]any) ([]string, error) {
	raw, exists := args["tags"]
	if !exists {
		return nil, nil
	}
	var values []any
	switch items := raw.(type) {
	case []any:
		values = items
	case []string:
		values = make([]any, len(items))
		for i := range items {
			values[i] = items[i]
		}
	default:
		return nil, fmt.Errorf("tags: expected array of non-empty strings, got %T", raw)
	}
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for i, rawTag := range values {
		tag, ok := rawTag.(string)
		tag = strings.TrimSpace(tag)
		if !ok || tag == "" {
			return nil, fmt.Errorf("tags[%d]: expected non-empty string", i)
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out, nil
}

func dbCreate(db *sql.DB, pid string, args map[string]any) (*Contact, error) {
	return dbCreateWithChannelVerifications(db, pid, args, nil)
}

func dbCreateWithChannelVerifications(db *sql.DB, pid string, args map[string]any, verifications map[string]channelVerificationRecord) (*Contact, error) {
	if err := seedSystemAttributes(db, pid); err != nil {
		return nil, err
	}
	c := &Contact{
		ProjectID:   pid,
		FirstName:   strArg(args, "first_name"),
		LastName:    strArg(args, "last_name"),
		DisplayName: strArg(args, "display_name"),
		Pronouns:    strArg(args, "pronouns"),
		Company:     strArg(args, "company"),
		JobTitle:    strArg(args, "job_title"),
		Status:      "active",
		Source:      strArg(args, "source"),
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// Validate all relation inputs before opening the write transaction.
	// The same checks run again while writing where necessary so a
	// concurrent definition/list change also rolls the transaction back.
	if rawChannels, ok := args["channels"]; ok {
		if _, err := parseChannelInputs(rawChannels); err != nil {
			return nil, err
		}
	}
	tags, err := parseContactTags(args)
	if err != nil {
		return nil, err
	}
	attributeWrites, err := prepareAttributeWrites(db, pid, args["attributes"], c.Source)
	if err != nil {
		return nil, err
	}
	listIDs, err := resolveCreateListIDs(db, pid, args)
	if err != nil {
		return nil, err
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`INSERT INTO contacts (project_id, first_name, last_name, display_name, pronouns,
			company, job_title, status, source, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ProjectID, c.FirstName, c.LastName, c.DisplayName, c.Pronouns,
		c.Company, c.JobTitle, c.Status, c.Source, now, now)
	if err != nil {
		return nil, err
	}
	c.ID, err = res.LastInsertId()
	if err != nil {
		return nil, err
	}
	c.CreatedAt = now
	c.UpdatedAt = now

	// Channels.
	if rawChannels, ok := args["channels"]; ok {
		if err := applyChannelsPatchTx(tx, pid, c.ID, rawChannels, c.Source, verifications); err != nil {
			return nil, err
		}
	}

	// Tags.
	for _, name := range tags {
		if _, err := tx.Exec(
			`INSERT INTO contact_tags (project_id, contact_id, tag_name) VALUES (?, ?, ?)`,
			pid, c.ID, name,
		); err != nil {
			return nil, err
		}
	}

	// Typed attributes are part of the same contact write. A missing
	// definition, invalid enum value, or type mismatch rolls back every
	// row inserted above.
	if err := applyPreparedAttributeWrites(tx, pid, c.ID, attributeWrites); err != nil {
		return nil, err
	}

	// Initial list membership is also atomic. INSERT ... SELECT repeats
	// the active/project check inside the transaction to close the race
	// between prevalidation and commit.
	for _, listID := range listIDs {
		res, err := tx.Exec(
			`INSERT INTO contact_list_members (list_id, contact_id, project_id, source)
			 SELECT id, ?, ?, ? FROM contact_lists
			 WHERE id = ? AND project_id = ? AND archived_at IS NULL`,
			c.ID, pid, "contacts_create", listID, pid,
		)
		if err != nil {
			return nil, err
		}
		inserted, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if inserted != 1 {
			return nil, fmt.Errorf("list %d is no longer active in this project", listID)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	fresh, err := dbGetByID(db, pid, c.ID)
	if err != nil || fresh == nil {
		if err == nil {
			err = errors.New("created contact could not be reloaded")
		}
		return nil, err
	}
	return fresh, nil
}

func dbGetByID(db sqlQueryExecer, pid string, id int64) (*Contact, error) {
	c, err := scanContact(db.QueryRow(
		`SELECT id, project_id, first_name, last_name, display_name, pronouns,
			primary_email, primary_phone, company, job_title, owner_user_id,
			status, source, first_contact_at, last_contact_at, created_at, updated_at
		 FROM contacts WHERE id = ? AND project_id = ? AND deleted_at IS NULL`,
		id, pid))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err == nil && c != nil && c.Status == "merged" {
		if err = db.QueryRow(`WITH RECURSIVE survivor(id,depth) AS (SELECT ?,0 UNION ALL SELECT m.winner_id,depth+1 FROM contact_merges m JOIN survivor s ON m.loser_id=s.id WHERE m.project_id=? AND depth<100) SELECT id FROM survivor ORDER BY depth DESC LIMIT 1`, id, pid).Scan(&c.MergedIntoID); err != nil {
			return nil, err
		}
	}
	return c, err
}

func scanContact(row interface{ Scan(...any) error }) (*Contact, error) {
	c := &Contact{}
	var ownerID sql.NullInt64
	var first, last, dn, pron, pe, pp, comp, jt, src, fc, lc sql.NullString
	err := row.Scan(
		&c.ID, &c.ProjectID, &first, &last, &dn, &pron,
		&pe, &pp, &comp, &jt, &ownerID,
		&c.Status, &src, &fc, &lc, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	c.FirstName = first.String
	c.LastName = last.String
	c.DisplayName = dn.String
	c.Pronouns = pron.String
	c.PrimaryEmail = pe.String
	c.PrimaryPhone = pp.String
	c.Company = comp.String
	c.JobTitle = jt.String
	c.Source = src.String
	c.FirstContactAt = fc.String
	c.LastContactAt = lc.String
	if ownerID.Valid {
		v := ownerID.Int64
		c.OwnerUserID = &v
	}
	return c, nil
}

func lookupContact(db *sql.DB, pid string, args map[string]any) (*Contact, error) {
	if id := int64Arg(args, "id"); id != 0 {
		return dbGetByID(db, pid, id)
	}
	if email, _ := args["email"].(string); email != "" {
		return dbGetByPrimary(db, pid, "email", normaliseChannel("email", email))
	}
	if phone, _ := args["phone"].(string); phone != "" {
		return dbGetByPrimary(db, pid, "phone", normaliseChannel("phone", phone))
	}
	return nil, errors.New("id, email, or phone required")
}

func dbGetByPrimary(db *sql.DB, pid, kind, value string) (*Contact, error) {
	col := "primary_email"
	if kind == "phone" {
		col = "primary_phone"
	}
	row := db.QueryRow(
		`SELECT id FROM contacts WHERE project_id = ? AND `+col+` = ? AND deleted_at IS NULL AND status != 'merged' LIMIT 1`,
		pid, value)
	var id int64
	if err := row.Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			// Fall back through contact_channels in case the primary
			// flag drifted.
			row = db.QueryRow(
				`SELECT contact_id FROM contact_channels
				 WHERE project_id = ? AND kind = ? AND value = ? LIMIT 1`,
				pid, kind, value)
			if err := row.Scan(&id); err != nil {
				if err == sql.ErrNoRows {
					return nil, nil
				}
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	c, err := dbGetByID(db, pid, id)
	if err != nil || c == nil {
		return c, err
	}
	if err := loadChannels(db, c); err != nil {
		return nil, err
	}
	if err := loadTags(db, c); err != nil {
		return nil, err
	}
	return c, nil
}

// buildSearchWhere assembles the WHERE clauses + args shared by
// dbSearch and dbSearchCount, so the paged list and its total count
// always filter identically.
func buildSearchWhere(pid, q string, filters []any) ([]string, []any, error) {
	where := []string{"project_id = ?", "deleted_at IS NULL", "status != 'merged'"}
	args := []any{pid}

	if q = strings.TrimSpace(q); q != "" {
		// Free-text against name fragments + email/phone via the
		// denormalised columns. Cheap enough on tens of thousands of
		// rows; if it gets slow we add FTS5 in v0.2.
		where = append(where, `(
			COALESCE(first_name,'') LIKE ? OR
			COALESCE(last_name,'')  LIKE ? OR
			COALESCE(display_name,'') LIKE ? OR
			TRIM(COALESCE(first_name,'') || ' ' || COALESCE(last_name,'')) LIKE ? OR
			TRIM(COALESCE(last_name,'') || ' ' || COALESCE(first_name,'')) LIKE ? OR
			COALESCE(primary_email,'') LIKE ? OR
			COALESCE(primary_phone,'') LIKE ? OR
			COALESCE(company,'') LIKE ?
		)`)
		// Full-name queries ("Jordan Lee", "Lee Jordan") match the joined
		// name; collapse internal whitespace so "Jordan  Lee" still hits.
		like := "%" + strings.ToLower(strings.Join(strings.Fields(q), " ")) + "%"
		args = append(args, like, like, like, like, like, like, like, like)
	}

	for _, f := range filters {
		m, ok := f.(map[string]any)
		if !ok {
			continue
		}
		op, _ := m["op"].(string)
		// Custom-field filter: {attribute: "<key>", op, value}. Distinct
		// from core-column filters ({field, op, value}) so the two never
		// collide on a key name.
		if attrKey, ok := m["attribute"].(string); ok && attrKey != "" {
			clause, params, err := buildAttributeFilterClause(pid, attrKey, op, m["value"])
			if err != nil {
				return nil, nil, err
			}
			where = append(where, clause)
			args = append(args, params...)
			continue
		}
		if pred, _ := m["predicate"].(string); pred == "in_list" || pred == "not_in_list" {
			clause, params, err := buildListPredicateFilterClause(pid, pred, m["list_id"])
			if err != nil {
				return nil, nil, err
			}
			where = append(where, clause)
			args = append(args, params...)
			continue
		}
		field, _ := m["field"].(string)
		clause, params, err := buildFilterClause(field, op, m["value"])
		if err != nil {
			return nil, nil, err
		}
		where = append(where, clause)
		args = append(args, params...)
	}
	return where, args, nil
}

// dbSearchCount returns the total number of contacts matching the query
// + filters (ignoring limit/offset) — drives the UI's "X of Y" + paging.
func dbSearchCount(db *sql.DB, pid, q string, filters []any) (int, error) {
	where, args, err := buildSearchWhere(pid, q, filters)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE `+strings.Join(where, " AND "), args...).Scan(&n)
	return n, err
}

func dbSearch(db *sql.DB, pid, q string, filters []any, limit, offset int) ([]*Contact, error) {
	where, args, err := buildSearchWhere(pid, q, filters)
	if err != nil {
		return nil, err
	}
	if offset < 0 {
		offset = 0
	}

	q2 := `SELECT id, project_id, first_name, last_name, display_name, pronouns,
		primary_email, primary_phone, company, job_title, owner_user_id,
		status, source, first_contact_at, last_contact_at, created_at, updated_at
		FROM contacts WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY julianday(updated_at) DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := db.Query(q2, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Contact, 0, limit)
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// buildAttributeFilterClause builds an EXISTS clause that filters
// contacts by a custom-attribute value. Reuses the segment engine's
// type-aware column picker + op SQL so search and segments behave
// identically. Key is bound as a parameter (never interpolated).
func buildAttributeFilterClause(pid, key, op string, val any) (string, []any, error) {
	if op == "" {
		op = "eq"
	}
	if values, ok := val.([]any); ok {
		raw, err := json.Marshal(values)
		if err != nil {
			return "", nil, err
		}
		if op != "eq" && op != "neq" {
			return "", nil, errors.New("array filters support eq or neq")
		}
		comparison := `NOT EXISTS(SELECT value FROM json_each(ca.value_text) EXCEPT SELECT value FROM json_each(?)) AND NOT EXISTS(SELECT value FROM json_each(?) EXCEPT SELECT value FROM json_each(ca.value_text))`
		if op == "neq" {
			comparison = "NOT (" + comparison + ")"
		}
		return `EXISTS(SELECT 1 FROM contact_attributes ca JOIN contact_attribute_defs cad ON cad.id=ca.def_id WHERE ca.contact_id=contacts.id AND ca.project_id=? AND cad.key=? AND cad.type='multi_select' AND ` + comparison + `)`, []any{pid, key, string(raw), string(raw)}, nil
	}
	if op == "contains" {
		return `EXISTS(SELECT 1 FROM contact_attributes ca JOIN contact_attribute_defs cad ON cad.id=ca.def_id WHERE ca.contact_id=contacts.id AND ca.project_id=? AND cad.key=? AND ((cad.type='multi_select' AND EXISTS(SELECT 1 FROM json_each(ca.value_text) WHERE value=?)) OR (cad.type!='multi_select' AND ca.value_text LIKE ?)))`, []any{pid, key, val, "%" + fmt.Sprint(val) + "%"}, nil
	}

	// Choose the stored column from the definition, never from the operand shape.
	col := `(CASE cad.type WHEN 'number' THEN ca.value_number WHEN 'bool' THEN ca.value_bool WHEN 'date' THEN ca.value_date ELSE ca.value_text END)`
	if op == "is_null" || op == "is_not_null" {
		prefix := "NOT EXISTS"
		if op == "is_not_null" {
			prefix = "EXISTS"
		}
		return prefix + ` (SELECT 1 FROM contact_attributes ca JOIN contact_attribute_defs cad ON cad.id=ca.def_id WHERE ca.contact_id=contacts.id AND ca.project_id=? AND cad.key=? AND ` + col + ` IS NOT NULL)`, []any{pid, key}, nil
	}
	_, casted, err := attrColumnForOp(op, val)
	if err != nil {
		return "", nil, err
	}
	opSQL, opArgs, err := attrOpSQL(col, op, casted)
	if err != nil {
		return "", nil, err
	}
	clause := `EXISTS (SELECT 1 FROM contact_attributes ca JOIN contact_attribute_defs cad ON cad.id=ca.def_id WHERE ca.contact_id=contacts.id AND ca.project_id=? AND cad.key=? AND ` + opSQL + `)`
	return clause, append([]any{pid, key}, opArgs...), nil
}

func buildListPredicateFilterClause(pid, pred string, val any) (string, []any, error) {
	listID := int64FromAny(val)
	if listID == 0 {
		return "", nil, fmt.Errorf("%s: list_id required", pred)
	}
	switch pred {
	case "in_list":
		return `EXISTS (SELECT 1 FROM contact_list_members m
			WHERE m.contact_id = contacts.id AND m.project_id = ? AND m.list_id = ?)`,
			[]any{pid, listID}, nil
	case "not_in_list":
		return `NOT EXISTS (SELECT 1 FROM contact_list_members m
			WHERE m.contact_id = contacts.id AND m.project_id = ? AND m.list_id = ?)`,
			[]any{pid, listID}, nil
	}
	return "", nil, fmt.Errorf("unknown predicate %q", pred)
}

// buildFilterClause translates a single Pipedrive-style filter into a
// SQL WHERE fragment. Allow-listed fields only — never interpolate
// raw user input into SQL identifiers.
func buildFilterClause(field, op string, val any) (string, []any, error) {
	allowed := map[string]bool{
		"first_name": true, "last_name": true, "display_name": true,
		"company": true, "job_title": true, "primary_email": true,
		"primary_phone": true, "status": true, "owner_user_id": true,
		"source": true, "first_contact_at": true, "last_contact_at": true,
		"created_at": true, "updated_at": true,
	}
	if !allowed[field] {
		return "", nil, fmt.Errorf("unknown filter field %q", field)
	}
	if dateFilterField(field) {
		switch op {
		case "eq", "":
			return "datetime(" + field + ") = datetime(?)", []any{val}, nil
		case "neq":
			return "datetime(" + field + ") != datetime(?)", []any{val}, nil
		case "gt":
			return "datetime(" + field + ") > datetime(?)", []any{val}, nil
		case "gte":
			return "datetime(" + field + ") >= datetime(?)", []any{val}, nil
		case "lt":
			return "datetime(" + field + ") < datetime(?)", []any{val}, nil
		case "lte":
			return "datetime(" + field + ") <= datetime(?)", []any{val}, nil
		case "is_null":
			return field + " IS NULL", nil, nil
		}
	}
	switch op {
	case "eq", "":
		return field + " = ?", []any{val}, nil
	case "neq":
		return field + " != ?", []any{val}, nil
	case "gt":
		return field + " > ?", []any{val}, nil
	case "gte":
		return field + " >= ?", []any{val}, nil
	case "lt":
		return field + " < ?", []any{val}, nil
	case "lte":
		return field + " <= ?", []any{val}, nil
	case "contains":
		return field + " LIKE ?", []any{"%" + fmt.Sprint(val) + "%"}, nil
	case "starts_with":
		return field + " LIKE ?", []any{fmt.Sprint(val) + "%"}, nil
	case "is_null":
		return field + " IS NULL", nil, nil
	case "in":
		arr, ok := val.([]any)
		if !ok || len(arr) == 0 {
			return "", nil, errors.New("in op requires non-empty array")
		}
		placeholders := strings.Repeat("?,", len(arr))
		placeholders = placeholders[:len(placeholders)-1]
		return field + " IN (" + placeholders + ")", arr, nil
	}
	return "", nil, fmt.Errorf("unknown op %q", op)
}

func dateFilterField(field string) bool {
	switch field {
	case "first_contact_at", "last_contact_at", "created_at", "updated_at":
		return true
	default:
		return false
	}
}

func dbUpdate(db *sql.DB, pid string, id int64, patch map[string]any, source string) (*Contact, error) {
	return dbUpdateWithChannelVerifications(db, pid, id, patch, source, nil)
}

func dbUpdateWithChannelVerifications(db *sql.DB, pid string, id int64, patch map[string]any, source string, verifications map[string]channelVerificationRecord) (*Contact, error) {
	allowed := map[string]bool{
		"first_name": true, "last_name": true, "display_name": true, "pronouns": true,
		"company": true, "job_title": true, "owner_user_id": true,

		"status": true, "first_contact_at": true, "last_contact_at": true,
	}
	if status, ok := patch["status"]; ok && status != "active" && status != "archived" && status != "spam" {
		return nil, errors.New("status must be active, archived, or spam; use merge for merged records")
	}
	for _, key := range []string{"primary_email", "primary_phone"} {
		if _, ok := patch[key]; ok {
			return nil, fmt.Errorf("%s is read-only; update channels instead", key)
		}
	}
	for _, key := range []string{"first_contact_at", "last_contact_at"} {
		if v, ok := patch[key]; ok && v != nil {
			if _, err := time.Parse(time.RFC3339, anyString(v)); err != nil {
				return nil, fmt.Errorf("%s must be RFC3339", key)
			}
		}
	}

	// Validate keys: surface unknown fields rather than silently drop.
	// Pre-v0.5.4 the loop just skipped non-allowed keys, which made
	// patch.attributes a silent no-op — backfill scripts thought they
	// were succeeding. Now we either route the key (attributes →
	// dbSetAttribute) or error.
	known := map[string]bool{"attributes": true, "channels": true, "expected_updated_at": true}
	for k := range allowed {
		known[k] = true
	}
	for k := range patch {
		if !known[k] {
			return nil, fmt.Errorf("unknown patch field %q (allowed: scalar contact columns + 'attributes')", k)
		}
	}

	var channels []channelInput
	if rawChannels, ok := patch["channels"]; ok {
		parsed, err := parseChannelInputs(rawChannels)
		if err != nil {
			return nil, err
		}
		channels = parsed
	}
	attributeWrites, err := prepareAttributeWrites(db, pid, patch["attributes"], source)
	if err != nil {
		return nil, err
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Compare under the writer lock, before any relation update.
	result, err := tx.Exec(`UPDATE contacts SET updated_at=? WHERE project_id=? AND id=? AND deleted_at IS NULL AND status!='merged' AND (?='' OR updated_at=?)`, time.Now().UTC().Format(time.RFC3339Nano), pid, id, strArg(patch, "expected_updated_at"), strArg(patch, "expected_updated_at"))
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errors.New("contact changed or is unavailable; reload before saving")
	}

	sets := []string{}
	args := []any{}
	for k, v := range patch {
		if !allowed[k] {
			continue
		}
		sets = append(sets, k+" = ?")
		args = append(args, v)
	}
	if len(sets) > 0 {
		sets = append(sets, "updated_at = ?")
		args = append(args, time.Now().UTC().Format(time.RFC3339Nano))
		if source != "" {
			sets = append(sets, "source = ?")
			args = append(args, source)
		}
		args = append(args, id, pid)
		if _, err := tx.Exec(
			`UPDATE contacts SET `+strings.Join(sets, ", ")+` WHERE id = ? AND project_id = ?`,
			args...); err != nil {
			return nil, err
		}
	}

	// Attributes: iterate the patch array, call dbSetAttribute per
	// item. Same shape as contacts_set_attribute MCP tool — each item
	// is {key, value, source?}. Per-key source overrides the patch-
	// level source when present.
	if err := applyPreparedAttributeWrites(tx, pid, id, attributeWrites); err != nil {
		return nil, err
	}
	if _, ok := patch["channels"]; ok {
		if err := applyParsedChannelsPatchTx(tx, pid, id, channels, source, verifications); err != nil {
			return nil, err
		}
	}
	// Relation writes may touch timestamps; finish with a fresh revision token.
	if _, err := tx.Exec(`UPDATE contacts SET updated_at=? WHERE project_id=? AND id=?`, time.Now().UTC().Format(time.RFC3339Nano), pid, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	c, err := dbGetByID(db, pid, id)
	if err != nil || c == nil {
		return c, err
	}
	if err := loadChannels(db, c); err != nil {
		return nil, err
	}
	if err := loadTags(db, c); err != nil {
		return nil, err
	}
	return c, nil
}

func applyChannelsPatch(db *sql.DB, pid string, contactID int64, raw any, source string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := applyChannelsPatchTx(tx, pid, contactID, raw, source, nil); err != nil {
		return err
	}
	return tx.Commit()
}

type channelInput struct {
	Kind      string
	Value     string
	Label     string
	IsPrimary bool
}

func parseChannelInputs(raw any) ([]channelInput, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("channels: expected array of {kind,value,label,is_primary}, got %T", raw)
	}
	if len(arr) > 100 {
		return nil, errors.New("at most 100 channels per contact")
	}
	channels := make([]channelInput, 0, len(arr))
	kindHasPrimary := map[string]bool{}
	seenChannel := map[string]bool{}
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("channels[%d]: expected object, got %T", i, item)
		}
		kind := strings.ToLower(strings.TrimSpace(anyString(m["kind"])))
		value := normaliseChannel(kind, anyString(m["value"]))
		if kind == "" || value == "" {
			return nil, fmt.Errorf("channels[%d]: kind and value required", i)
		}
		switch kind {
		case "email", "phone", "linkedin", "twitter", "github", "website", "other_url":
		default:
			return nil, fmt.Errorf("unsupported channel kind %q", kind)
		}
		if kind == "email" {
			addr, err := mail.ParseAddress(value)
			if err != nil || addr.Address != value {
				return nil, fmt.Errorf("invalid email address %q", value)
			}
		}
		channelKey := kind + "\x00" + value
		if seenChannel[channelKey] {
			return nil, fmt.Errorf("channels[%d]: duplicate %s channel %q", i, kind, value)
		}
		seenChannel[channelKey] = true

		ch := channelInput{
			Kind:      kind,
			Value:     value,
			Label:     strings.TrimSpace(anyString(m["label"])),
			IsPrimary: boolFromAny(m["is_primary"]),
		}
		if ch.IsPrimary {
			if kindHasPrimary[kind] {
				return nil, fmt.Errorf("channels[%d]: more than one primary %s channel", i, kind)
			}
			kindHasPrimary[kind] = true
		}
		channels = append(channels, ch)
	}
	for i := range channels {
		if !kindHasPrimary[channels[i].Kind] {
			channels[i].IsPrimary = true
			kindHasPrimary[channels[i].Kind] = true
		}
	}
	return channels, nil
}

func applyChannelsPatchTx(tx *sql.Tx, pid string, contactID int64, raw any, source string, verifications map[string]channelVerificationRecord) error {
	channels, err := parseChannelInputs(raw)
	if err != nil {
		return err
	}
	return applyParsedChannelsPatchTx(tx, pid, contactID, channels, source, verifications)
}

func applyParsedChannelsPatchTx(tx *sql.Tx, pid string, contactID int64, channels []channelInput, source string, verifications map[string]channelVerificationRecord) error {
	if _, err := tx.Exec(`UPDATE contact_channels SET is_primary=0 WHERE project_id=? AND contact_id=?`, pid, contactID); err != nil {
		return err
	}
	seenKind := map[string]bool{}
	wanted := map[string]bool{}
	for _, ch := range channels {
		seenKind[ch.Kind] = true
		wanted[ch.Kind+"\x00"+ch.Value] = true
	}
	rows, err := tx.Query(
		`SELECT id, kind, value FROM contact_channels WHERE project_id = ? AND contact_id = ?`,
		pid, contactID,
	)
	if err != nil {
		return err
	}
	existing := map[string]int64{}
	for rows.Next() {
		var id int64
		var kind, value string
		if err := rows.Scan(&id, &kind, &value); err != nil {
			rows.Close()
			return err
		}
		existing[kind+"\x00"+value] = id
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for key, id := range existing {
		if wanted[key] {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM contact_channels WHERE id = ? AND project_id = ? AND contact_id = ?`, id, pid, contactID); err != nil {
			return err
		}
	}
	var primaryEmail, primaryPhone string
	for _, ch := range channels {
		key := ch.Kind + "\x00" + ch.Value
		if id := existing[key]; id > 0 {
			if _, err := tx.Exec(
				`UPDATE contact_channels SET label = ?, is_primary = ?, source = COALESCE(NULLIF(?, ''), source)
				 WHERE id = ? AND project_id = ? AND contact_id = ?`,
				nullStr(ch.Label), boolToInt(ch.IsPrimary), source, id, pid, contactID,
			); err != nil {
				return err
			}
		} else {
			verification := channelVerificationRecord{}
			if ch.Kind == "email" {
				verification = verifications[ch.Value]
			}
			if _, err := tx.Exec(
				`INSERT INTO contact_channels
					(project_id, contact_id, kind, value, label, is_primary, source,
					 verification_verdict, verification_confidence, verification_reason,
					 verification_recommendation, verification_source, verification_suggested_value,
					 verification_checked_at, verification_details)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				pid, contactID, ch.Kind, ch.Value, nullStr(ch.Label), boolToInt(ch.IsPrimary), source,
				nullStr(verification.Verdict), nullStr(verification.Confidence), nullStr(verification.Reason),
				nullStr(verification.Recommendation), nullStr(verification.Source), nullStr(verification.SuggestedValue),
				nullStr(verification.CheckedAt), nullStr(verification.DetailsJSON),
			); err != nil {
				return err
			}
		}
		if ch.IsPrimary {
			switch ch.Kind {
			case "email":
				if primaryEmail == "" {
					primaryEmail = ch.Value
				}
			case "phone":
				if primaryPhone == "" {
					primaryPhone = ch.Value
				}
			}
		}
	}
	var emailArg, phoneArg any
	if seenKind["email"] && primaryEmail != "" {
		emailArg = primaryEmail
	}
	if seenKind["phone"] && primaryPhone != "" {
		phoneArg = primaryPhone
	}
	_, err = tx.Exec(
		`UPDATE contacts
		 SET primary_email = ?, primary_phone = ?, updated_at = ?
		 WHERE id = ? AND project_id = ?`,
		emailArg, phoneArg, time.Now().UTC().Format(time.RFC3339Nano), contactID, pid,
	)
	return err
}

func boolFromAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "1", "yes", "y":
			return true
		}
	case float64:
		return x != 0
	case int:
		return x != 0
	}
	return false
}

type attributeWrite struct {
	Key    string
	Value  any
	Source string
}

func parseAttributeWrites(raw any, patchSource string) ([]attributeWrite, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("attributes: expected array of {key, value, source?}, got %T", raw)
	}
	writes := make([]attributeWrite, 0, len(arr))
	seen := map[string]bool{}
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("attributes[%d]: expected object, got %T", i, item)
		}
		key := strings.TrimSpace(anyString(m["key"]))
		if key == "" {
			return nil, fmt.Errorf("attributes[%d]: 'key' required", i)
		}
		if seen[key] {
			return nil, fmt.Errorf("attributes[%d]: duplicate key %q", i, key)
		}
		if _, present := m["value"]; !present {
			return nil, fmt.Errorf("attributes[%d]: 'value' required; use explicit null to clear an optional attribute", i)
		}
		seen[key] = true
		src := strings.TrimSpace(anyString(m["source"]))
		if src == "" {
			src = patchSource
		}
		writes = append(writes, attributeWrite{Key: key, Value: m["value"], Source: src})
	}
	return writes, nil
}

func prepareAttributeWrites(db sqlQueryExecer, pid string, raw any, patchSource string) ([]attributeWrite, error) {
	writes, err := parseAttributeWrites(raw, patchSource)
	if err != nil {
		return nil, err
	}
	for i, write := range writes {
		def, err := resolveAttributeDefinition(db, pid, write.Key)
		if err != nil {
			return nil, fmt.Errorf("attributes[%d] %q: %w", i, write.Key, err)
		}
		if write.Value == nil {
			if def.Required {
				return nil, fmt.Errorf("attributes[%d] %q: attribute %q is required", i, write.Key, write.Key)
			}
		} else if err := validateAttributeValue(write.Key, def.Type, def.EnumJSON, write.Value); err != nil {
			return nil, fmt.Errorf("attributes[%d] %q: %w", i, write.Key, err)
		}
	}
	return writes, nil
}

func applyPreparedAttributeWrites(db sqlQueryExecer, pid string, contactID int64, writes []attributeWrite) error {
	for i, write := range writes {
		if err := dbSetAttribute(db, pid, contactID, write.Key, write.Value, write.Source); err != nil {
			return fmt.Errorf("attributes[%d] %q: %w", i, write.Key, err)
		}
	}
	return nil
}

// applyAttributesPatch validates the complete patch before writing any
// attributes. Callers that need atomicity with other contact mutations pass a
// transaction through applyPreparedAttributeWrites directly.
func applyAttributesPatch(db sqlQueryExecer, pid string, contactID int64, raw any, patchSource string) error {
	writes, err := prepareAttributeWrites(db, pid, raw, patchSource)
	if err != nil {
		return err
	}
	return applyPreparedAttributeWrites(db, pid, contactID, writes)
}

func dbUpsertByChannel(db *sql.DB, pid, kind, value string, defaults map[string]any, source string) (*Contact, bool, error) {
	value = normaliseChannel(kind, value)

	// Fast path: do we already have it?
	c, err := dbGetByPrimary(db, pid, kind, value)
	if err != nil {
		return nil, false, err
	}
	if c != nil {
		return c, false, nil
	}

	// Create. Build args by merging defaults + this channel as primary.
	args := map[string]any{}
	for k, v := range defaults {
		args[k] = v
	}
	args["source"] = source
	args["channels"] = []any{
		map[string]any{
			"kind":       kind,
			"value":      value,
			"is_primary": true,
		},
	}
	c, err = dbCreate(db, pid, args)
	if err != nil {
		// Another request may have inserted the same unique channel between
		// the lookup and create. Resolve that race as an idempotent upsert.
		if existing, lookupErr := dbGetByPrimary(db, pid, kind, value); lookupErr == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	return c, true, nil
}

func dbMerge(db *sql.DB, pid string, loserID, winnerID int64, notes, source string) error {
	if loserID == winnerID {
		return errors.New("loser_id and winner_id must be different")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Verify both contacts belong to this project.
	var busyDrafts int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM conversation_drafts WHERE project_id=? AND contact_id IN (?,?) AND status IN ('sending','send_failed')`, pid, loserID, winnerID).Scan(&busyDrafts); err != nil {
		return err
	}
	if busyDrafts > 0 {
		return errors.New("resolve in-progress or uncertain draft sends before merging contacts")
	}
	var n int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM contacts WHERE id IN (?, ?) AND project_id = ? AND deleted_at IS NULL AND status != 'merged'`,
		loserID, winnerID, pid).Scan(&n); err != nil {
		return err
	}
	if n != 2 {
		return errors.New("loser_id or winner_id not found in this project")
	}

	exec := func(query string, args ...any) error {
		_, err := tx.Exec(query, args...)
		return err
	}

	// Prefer existing winner primaries; normalize inherited primaries after moving.
	if err := exec(`UPDATE contact_channels SET is_primary=0 WHERE contact_id=? AND project_id=? AND kind IN (SELECT kind FROM contact_channels WHERE contact_id=? AND project_id=?)`, loserID, pid, winnerID, pid); err != nil {
		return err
	}
	// SMS and WhatsApp have one persistent thread per contact. Consolidate first.
	for _, transport := range []string{"sms", "whatsapp"} {
		var losing, winning int64
		err := tx.QueryRow(`SELECT l.id,w.id FROM contact_conversations l JOIN contact_conversations w ON w.project_id=l.project_id AND w.channel=l.channel WHERE l.project_id=? AND l.contact_id=? AND w.contact_id=? AND l.channel=?`, pid, loserID, winnerID, transport).Scan(&losing, &winning)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if err := exec(`UPDATE contact_activities SET conversation_id=? WHERE project_id=? AND conversation_id=?`, winning, pid, losing); err != nil {
			return err
		}
		if err := exec(`UPDATE conversation_drafts SET conversation_id=?,contact_id=?,revision=revision+1,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE project_id=? AND conversation_id=?`, winning, winnerID, pid, losing); err != nil {
			return err
		}
		if err := exec(`UPDATE OR IGNORE conversation_participants SET conversation_id=? WHERE project_id=? AND conversation_id=?`, winning, pid, losing); err != nil {
			return err
		}
		if err := exec(`UPDATE contact_conversations SET last_activity_at=(SELECT last_activity_at FROM contact_conversations WHERE id IN (?,?) ORDER BY julianday(last_activity_at) DESC LIMIT 1), status=(SELECT status FROM contact_conversations WHERE id IN (?,?) ORDER BY CASE status WHEN 'open' THEN 0 WHEN 'pending' THEN 1 WHEN 'closed' THEN 2 ELSE 3 END LIMIT 1), priority=(SELECT priority FROM contact_conversations WHERE id IN (?,?) ORDER BY CASE priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END LIMIT 1) WHERE id=?`, winning, losing, winning, losing, winning, losing, winning); err != nil {
			return err
		}
		if err := exec(`DELETE FROM contact_conversations WHERE project_id=? AND id=?`, pid, losing); err != nil {
			return err
		}
	}

	// An opt-out or a spam block on either contact applies to the person.
	if err := exec(`UPDATE contact_attributes SET value_bool=1, value_text=l.value_text, source=l.source, set_at=CURRENT_TIMESTAMP
		FROM contact_attributes l JOIN contact_attribute_defs d ON d.id=l.def_id AND d.project_id=l.project_id AND d.key='do_not_contact'
		WHERE l.project_id=? AND l.contact_id=? AND l.value_bool=1
		  AND contact_attributes.project_id=l.project_id AND contact_attributes.contact_id=? AND contact_attributes.def_id=l.def_id
		  AND COALESCE(contact_attributes.value_bool,0)=0`, pid, loserID, winnerID); err != nil {
		return err
	}
	if err := exec(`UPDATE contacts SET status='spam' WHERE project_id=? AND id=? AND status!='spam'
		AND EXISTS(SELECT 1 FROM contacts l WHERE l.project_id=? AND l.id=? AND l.status='spam')`, pid, winnerID, pid, loserID); err != nil {
		return err
	}
	// Imported-record links follow, so the next import updates the winner.
	if err := exec(`UPDATE OR IGNORE crm_external_refs SET local_id=? WHERE project_id=? AND entity='contact' AND local_id=?`, winnerID, pid, loserID); err != nil {
		return err
	}
	if err := exec(`DELETE FROM crm_external_refs WHERE project_id=? AND entity='contact' AND local_id=?`, pid, loserID); err != nil {
		return err
	}

	// Move channels and attributes. Winner values take precedence when
	// both contacts already carry the same unique value.
	if err := exec(
		`UPDATE OR IGNORE contact_channels SET contact_id = ? WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`DELETE FROM contact_channels WHERE contact_id = ? AND project_id = ?`,
		loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`UPDATE OR IGNORE contact_attributes SET contact_id = ? WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`DELETE FROM contact_attributes WHERE contact_id = ? AND project_id = ?`,
		loserID, pid); err != nil {
		return err
	}

	// Move tags (winner inherits the union).
	if err := exec(
		`INSERT OR IGNORE INTO contact_tags (project_id, contact_id, tag_name)
		 SELECT project_id, ?, tag_name FROM contact_tags
		 WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(`DELETE FROM contact_tags WHERE contact_id = ? AND project_id = ?`, loserID, pid); err != nil {
		return err
	}

	// Move every contact-owned relation, not only the visible timeline.
	if err := exec(`UPDATE conversation_drafts SET contact_id=?,revision=revision+1,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE project_id=? AND contact_id=?`, winnerID, pid, loserID); err != nil {
		return err
	}
	if err := exec(
		`UPDATE contact_activities SET contact_id = ? WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`UPDATE contact_conversations SET contact_id = ? WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`UPDATE conversation_participants SET contact_id = ? WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`INSERT OR IGNORE INTO contact_list_members (list_id, contact_id, project_id, added_at, source)
		 SELECT list_id, ?, project_id, added_at, source
		 FROM contact_list_members WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(`DELETE FROM contact_list_members WHERE contact_id = ? AND project_id = ?`, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`INSERT OR IGNORE INTO contact_segment_snapshots (segment_id, contact_id, project_id, snapshotted_at)
		 SELECT segment_id, ?, project_id, snapshotted_at
		 FROM contact_segment_snapshots WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}
	if err := exec(`DELETE FROM contact_segment_snapshots WHERE contact_id = ? AND project_id = ?`, loserID, pid); err != nil {
		return err
	}
	if err := exec(
		`UPDATE crm_opportunities SET contact_id = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE contact_id = ? AND project_id = ?`,
		winnerID, loserID, pid); err != nil {
		return err
	}

	if err := exec(`UPDATE contact_channels SET is_primary=1 WHERE project_id=? AND contact_id=? AND id IN (SELECT MIN(id) FROM contact_channels WHERE project_id=? AND contact_id=? AND kind NOT IN (SELECT kind FROM contact_channels WHERE project_id=? AND contact_id=? AND is_primary=1) GROUP BY kind)`, pid, winnerID, pid, winnerID, pid, winnerID); err != nil {
		return err
	}
	if err := exec(`UPDATE contacts SET first_contact_at=(SELECT first_contact_at FROM contacts WHERE id IN (?,?) AND first_contact_at IS NOT NULL ORDER BY julianday(first_contact_at) LIMIT 1),last_contact_at=(SELECT last_contact_at FROM contacts WHERE id IN (?,?) AND last_contact_at IS NOT NULL ORDER BY julianday(last_contact_at) DESC LIMIT 1) WHERE project_id=? AND id=?`, loserID, winnerID, loserID, winnerID, pid, winnerID); err != nil {
		return err
	}
	// Rebuild the denormalised primary-channel mirrors from the surviving rows.
	if err := exec(
		`UPDATE contacts SET
			primary_email = (SELECT value FROM contact_channels
			                 WHERE project_id = ? AND contact_id = ? AND kind = 'email'
			                 ORDER BY is_primary DESC, id LIMIT 1),
			primary_phone = (SELECT value FROM contact_channels
			                 WHERE project_id = ? AND contact_id = ? AND kind = 'phone'
			                 ORDER BY is_primary DESC, id LIMIT 1),
			updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND project_id = ?`,
		pid, winnerID, pid, winnerID, winnerID, pid); err != nil {
		return err
	}

	// Mark loser as merged. Activities are kept; archive/soft-delete
	// would lose timeline — explicit 'merged' status is clearer.
	if err := exec(
		`UPDATE contacts SET status='merged', primary_email=NULL, primary_phone=NULL, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND project_id = ?`,
		loserID, pid); err != nil {
		return err
	}

	if err := exec(
		`INSERT INTO contact_merges (project_id, loser_id, winner_id, source, notes)
		 VALUES (?, ?, ?, ?, ?)`,
		pid, loserID, winnerID, source, notes); err != nil {
		return err
	}

	return tx.Commit()
}

func dbLogActivity(db *sql.DB, pid string, contactID int64, kind, body, occurredAt, source string) (*Activity, error) {
	// Wrap insert + last_contact_at bump in one tx so a row never
	// lands without its accompanying contact-level recency update.
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM contacts WHERE project_id=? AND id=? AND deleted_at IS NULL AND status!='merged'`, pid, contactID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists != 1 {
		return nil, errors.New("contact not found in this project")
	}
	if _, err := time.Parse(time.RFC3339, occurredAt); err != nil {
		return nil, errors.New("occurred_at must be RFC3339")
	}

	res, err := tx.Exec(
		`INSERT INTO contact_activities (project_id, contact_id, kind, body, occurred_at, source)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		pid, contactID, kind, body, occurredAt, source)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(
		`UPDATE contacts SET last_contact_at = CASE WHEN last_contact_at IS NULL OR julianday(?) > julianday(last_contact_at) THEN ? ELSE last_contact_at END, first_contact_at=CASE WHEN first_contact_at IS NULL OR julianday(?)<julianday(first_contact_at) THEN ? ELSE first_contact_at END, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		 WHERE id = ? AND project_id = ?`,
		occurredAt, occurredAt, occurredAt, occurredAt, contactID, pid); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Activity{
		ID: id, ContactID: contactID, Kind: kind, Body: body,
		OccurredAt: occurredAt, Source: source, Attachments: []ActivityAttachment{},
	}, nil
}

func dbActivities(db *sql.DB, pid string, contactID int64, limit int) ([]*Activity, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// id DESC tiebreaker so events at the same occurred_at sort by
	// insertion order — fixes the audit's stability concern when two
	// agents log to the same microsecond.
	rows, err := db.Query(
		`SELECT id, contact_id, kind, body, occurred_at, COALESCE(source,''),
				COALESCE(conversation_id, 0), COALESCE(source_detail,'')
		 FROM contact_activities
		 WHERE project_id = ? AND contact_id = ?
		 ORDER BY julianday(occurred_at) DESC, id DESC LIMIT ?`,
		pid, contactID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Activity{}
	for rows.Next() {
		a := &Activity{}
		if err := rows.Scan(&a.ID, &a.ContactID, &a.Kind, &a.Body, &a.OccurredAt, &a.Source, &a.ConversationID, &a.SourceDetail); err != nil {
			rows.Close()
			return nil, err
		}
		{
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

type attributeDefinition struct {
	ID       int64
	Type     string
	EnumJSON string
	Required bool
}

func resolveAttributeDefinition(db sqlQueryExecer, pid, key string) (*attributeDefinition, error) {
	def := &attributeDefinition{}
	var required int
	err := db.QueryRow(
		`SELECT id, type, COALESCE(enum_values,''), required
		 FROM contact_attribute_defs WHERE project_id = ? AND key = ?`,
		pid, key,
	).Scan(&def.ID, &def.Type, &def.EnumJSON, &required)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("attribute %q not defined in this project — list the defined keys with contacts_attribute_definitions_list and use one of those, or leave the value out (a note or tag can hold it); call contacts_define_attribute only when the operator asked for a new field", key)
	}
	if err != nil {
		return nil, err
	}
	def.Required = required != 0
	return def, nil
}

func dbSetAttribute(db sqlQueryExecer, pid string, contactID int64, key string, value any, source string) error {
	var contactExists int
	if err := db.QueryRow(
		`SELECT EXISTS(SELECT 1 FROM contacts
		 WHERE id = ? AND project_id = ? AND deleted_at IS NULL AND status != 'merged')`,
		contactID, pid,
	).Scan(&contactExists); err != nil {
		return err
	}
	if contactExists == 0 {
		return errors.New("contact not found in this project")
	}

	// Resolve the project-owned definition and validate before writing.
	def, err := resolveAttributeDefinition(db, pid, key)
	if err != nil {
		return err
	}
	var vt sql.NullString
	var vn sql.NullFloat64
	var vd sql.NullString
	var vb sql.NullBool
	if value == nil {
		if def.Required {
			return fmt.Errorf("attribute %q is required", key)
		}
	} else if err := validateAttributeValue(key, def.Type, def.EnumJSON, value); err != nil {
		return err
	}
	switch def.Type {
	case "text", "url", "select":
		if value != nil {
			vt = sql.NullString{String: value.(string), Valid: true}
		}
	case "number":
		switch v := value.(type) {
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return errors.New("attribute number must be finite")
			}
			vn = sql.NullFloat64{Float64: v, Valid: true}
		case int:
			vn = sql.NullFloat64{Float64: float64(v), Valid: true}
		case int64:
			vn = sql.NullFloat64{Float64: float64(v), Valid: true}
		}
	case "date":
		if value != nil {
			vd = sql.NullString{String: value.(string), Valid: true}
		}
	case "bool":
		if v, ok := value.(bool); ok {
			vb = sql.NullBool{Bool: v, Valid: true}
		}
	case "multi_select":
		if value != nil {
			raw, err := json.Marshal(value)
			if err != nil {
				return fmt.Errorf("attribute %q: encode multi_select: %w", key, err)
			}
			vt = sql.NullString{String: string(raw), Valid: true}
		}
	default:
		return fmt.Errorf("attribute %q has unsupported type %q", key, def.Type)
	}
	_, err = db.Exec(
		`INSERT INTO contact_attributes
			(project_id, contact_id, def_id, value_text, value_number, value_date, value_bool, source, set_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(contact_id, def_id) DO UPDATE SET
			value_text = excluded.value_text,
			value_number = excluded.value_number,
			value_date = excluded.value_date,
			value_bool = excluded.value_bool,
			source = excluded.source,
			set_at = CURRENT_TIMESTAMP`,
		pid, contactID, def.ID, vt, vn, vd, vb, source)
	return err
}

func validateAttributeValue(key, typ, enumJSON string, value any) error {
	allowed := map[string]bool{}
	if enumJSON != "" {
		var values []string
		if err := json.Unmarshal([]byte(enumJSON), &values); err != nil {
			return fmt.Errorf("attribute %q has invalid enum definition", key)
		}
		for _, item := range values {
			allowed[item] = true
		}
	}
	switch typ {
	case "text":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("attribute %q expects a string", key)
		}
	case "url":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("attribute %q expects a URL string", key)
		}
		u, err := url.ParseRequestURI(s)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("attribute %q expects an absolute http(s) URL", key)
		}
	case "select":
		s, ok := value.(string)
		if !ok || !allowed[s] {
			return fmt.Errorf("attribute %q must be one of the declared enum values", key)
		}
	case "number":
		switch value.(type) {
		case float64, int, int64:
		default:
			return fmt.Errorf("attribute %q expects a number", key)
		}
	case "date":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("attribute %q expects a YYYY-MM-DD date", key)
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return fmt.Errorf("attribute %q expects a YYYY-MM-DD date", key)
		}
	case "bool":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("attribute %q expects a boolean", key)
		}
	case "multi_select":
		items, ok := value.([]any)
		if !ok {
			return fmt.Errorf("attribute %q expects an array", key)
		}
		for _, item := range items {
			s, ok := item.(string)
			if !ok || !allowed[s] {
				return fmt.Errorf("attribute %q contains a value outside its declared enum", key)
			}
		}
	default:
		return fmt.Errorf("attribute %q has unsupported type %q", key, typ)
	}
	return nil
}

func dbDefineAttribute(db *sql.DB, pid, key, label, typ string, enumValues []any, required bool, sortOrder int) (map[string]any, error) {
	validTypes := map[string]bool{
		"text": true, "number": true, "date": true, "bool": true,
		"select": true, "multi_select": true, "url": true,
	}
	if !validTypes[typ] {
		return nil, fmt.Errorf("unsupported attribute type %q", typ)
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(label) == "" {
		return nil, errors.New("attribute key and label required")
	}
	if typ == "select" || typ == "multi_select" {
		seen := map[string]bool{}
		for i, raw := range enumValues {
			value, ok := raw.(string)
			value = strings.TrimSpace(value)
			if !ok || value == "" || seen[value] {
				return nil, fmt.Errorf("enum_values[%d] must be a unique non-empty string", i)
			}
			seen[value] = true
			enumValues[i] = value
		}
		if len(enumValues) == 0 {
			return nil, fmt.Errorf("%s attributes require enum_values", typ)
		}
	} else if len(enumValues) > 0 {
		return nil, fmt.Errorf("enum_values are only valid for select and multi_select")
	}
	var existingType string
	err := db.QueryRow(
		`SELECT type FROM contact_attribute_defs WHERE project_id = ? AND key = ?`,
		pid, key,
	).Scan(&existingType)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if existingType != "" && existingType != typ {
		return nil, fmt.Errorf("attribute %q type is %q and cannot be changed to %q", key, existingType, typ)
	}
	enumJSON := ""
	if len(enumValues) > 0 {
		raw, _ := json.Marshal(enumValues)
		enumJSON = string(raw)
	}
	_, err = db.Exec(
		`INSERT INTO contact_attribute_defs (project_id, key, label, type, enum_values, required, sort_order)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(project_id, key) DO UPDATE SET
			label = excluded.label,
			type = excluded.type,
			enum_values = excluded.enum_values,
			required = excluded.required,
			sort_order = excluded.sort_order`,
		pid, key, label, typ, nullStr(enumJSON), boolToInt(required), sortOrder)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"key": key, "label": label, "type": typ,
		"enum_values": enumValues, "required": required, "sort_order": sortOrder,
	}, nil
}

func dbListAttrDefs(db *sql.DB, pid string) ([]map[string]any, error) {
	if err := seedSystemAttributes(db, pid); err != nil {
		return nil, err
	}
	rows, err := db.Query(
		`SELECT key, label, type, COALESCE(enum_values,''), required, sort_order, is_system
		 FROM contact_attribute_defs WHERE project_id = ? ORDER BY sort_order, key`,
		pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var key, label, typ, enumStr string
		var required, isSystem int
		var sortOrder int
		if err := rows.Scan(&key, &label, &typ, &enumStr, &required, &sortOrder, &isSystem); err != nil {
			return nil, err
		}
		var enumVals []any
		if enumStr != "" {
			_ = json.Unmarshal([]byte(enumStr), &enumVals)
		}
		out = append(out, map[string]any{
			"key": key, "label": label, "type": typ,
			"enum_values": enumVals, "required": required != 0,
			"sort_order": sortOrder, "is_system": isSystem != 0,
		})
	}
	return out, rows.Err()
}

func loadChannels(db *sql.DB, c *Contact) error {
	rows, err := db.Query(
		`SELECT id, kind, value, COALESCE(label,''), is_primary, COALESCE(verified_at,''), COALESCE(source,''),
			COALESCE(verification_verdict,''), COALESCE(verification_confidence,''),
			COALESCE(verification_reason,''), COALESCE(verification_recommendation,''),
			COALESCE(verification_source,''), COALESCE(verification_suggested_value,''),
			COALESCE(verification_checked_at,''), COALESCE(verification_details,'')
		 FROM contact_channels
		 WHERE contact_id = ? AND project_id = ?
		 ORDER BY is_primary DESC, kind, id`,
		c.ID, c.ProjectID)
	if err != nil {
		return err
	}
	c.Channels = []Channel{}
	for rows.Next() {
		ch := Channel{}
		var primary int
		var verificationDetails string
		if err := rows.Scan(&ch.ID, &ch.Kind, &ch.Value, &ch.Label, &primary, &ch.VerifiedAt, &ch.Source,
			&ch.VerificationVerdict, &ch.VerificationConfidence, &ch.VerificationReason,
			&ch.VerificationRecommendation, &ch.VerificationSource, &ch.VerificationSuggestedValue,
			&ch.VerificationCheckedAt, &verificationDetails); err != nil {
			rows.Close()
			return err
		}
		{
			ch.IsPrimary = primary != 0
			if verificationDetails != "" {
				_ = json.Unmarshal([]byte(verificationDetails), &ch.VerificationDetails)
			}
			c.Channels = append(c.Channels, ch)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for i := range c.Channels {
		states, err := loadChannelDeliverability(db, c.ProjectID, c.Channels[i].ID)
		if err != nil {
			return err
		}
		c.Channels[i].Deliverability = states
	}
	return nil
}

// dbAddTag idempotently attaches a tag to a contact. Used by the
// inbound classifier to mark automated/no-reply senders.
func dbAddTag(db sqlQueryExecer, pid string, contactID int64, tag string) error {
	_, err := db.Exec(
		`INSERT OR IGNORE INTO contact_tags (project_id, contact_id, tag_name) VALUES (?, ?, ?)`,
		pid, contactID, tag)
	return err
}

func loadTags(db *sql.DB, c *Contact) error {
	rows, err := db.Query(
		`SELECT tag_name FROM contact_tags
		 WHERE contact_id = ? AND project_id = ? ORDER BY tag_name`,
		c.ID, c.ProjectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	c.Tags = []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		{
			c.Tags = append(c.Tags, t)
		}
	}
	return rows.Err()
}

func loadAttributes(db *sql.DB, c *Contact) error {
	rows, err := db.Query(
		`SELECT d.key, d.label, d.type,
			a.value_text, a.value_number, a.value_date, a.value_bool,
			COALESCE(a.source,''), COALESCE(a.set_at,'')
		 FROM contact_attributes a
		 JOIN contact_attribute_defs d
		   ON d.id = a.def_id AND d.project_id = a.project_id
		 WHERE a.contact_id = ? AND a.project_id = ?
		 ORDER BY d.sort_order, d.key`,
		c.ID, c.ProjectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	c.Attributes = []Attribute{}
	for rows.Next() {
		var key, label, typ, src, setAt string
		var vt, vd sql.NullString
		var vn sql.NullFloat64
		var vb sql.NullBool
		if err := rows.Scan(&key, &label, &typ, &vt, &vn, &vd, &vb, &src, &setAt); err != nil {
			return err
		}
		var v any
		switch typ {
		case "text", "url", "select":
			if vt.Valid {
				v = vt.String
			}
		case "number":
			if vn.Valid {
				v = vn.Float64
			}
		case "date":
			if vd.Valid {
				// SQLite's date affinity reformats bare YYYY-MM-DD into
				// YYYY-MM-DDT00:00:00Z on read. Strip the time-of-day
				// part if it's exactly midnight UTC — preserves the
				// caller's intent (a date, not a timestamp).
				s := vd.String
				if strings.HasSuffix(s, "T00:00:00Z") {
					s = strings.TrimSuffix(s, "T00:00:00Z")
				}
				v = s
			}
		case "bool":
			if vb.Valid {
				v = vb.Bool
			}
		case "multi_select":
			if vt.Valid {
				var arr []any
				_ = json.Unmarshal([]byte(vt.String), &arr)
				v = arr
			}
		}
		c.Attributes = append(c.Attributes, Attribute{
			Key: key, Label: label, Type: typ, Value: v,
			Source: src, SetAt: setAt,
		})
	}
	return rows.Err()
}

// ─── Tiny utils ─────────────────────────────────────────────────────

func intArg(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func int64Arg(args map[string]any, key string) int64 {
	switch v := args[key].(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v >= math.MaxInt64 || v < math.MinInt64 {
			return 0
		}
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case string:
		// LLMs frequently emit numeric ids as quoted strings
		// ("1", "42") even when the schema says integer.
		// Parse leniently rather than treating as 0.
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0
		}
		return n
	}
	return 0
}

func boolArg(args map[string]any, key string, def bool) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "y":
			return true
		case "false", "0", "no", "n":
			return false
		}
	}
	return def
}

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullStr(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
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

func messageAttachmentInputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"storage_id":     map[string]any{"type": "integer", "minimum": 1},
			"url":            map[string]any{"type": "string"},
			"content_base64": map[string]any{"type": "string"},
			"filename":       map[string]any{"type": "string"},
			"content_type":   map[string]any{"type": "string"},
			"size_bytes":     map[string]any{"type": "integer", "minimum": 0},
			"content_id":     map[string]any{"type": "string"},
			"disposition":    map[string]any{"type": "string", "enum": []string{"attachment", "inline"}},
		},
	}
}

func messageInputSchema(props map[string]any) map[string]any {
	out := schemaObject(props, []string{"id"})
	out["anyOf"] = []any{
		map[string]any{
			"required": []string{"body"},
			"properties": map[string]any{
				"body": map[string]any{"type": "string", "minLength": 1},
			},
		},
		map[string]any{
			"required": []string{"template_id"},
			"properties": map[string]any{
				"template_id": map[string]any{"type": "integer", "minimum": 1},
			},
		},
		map[string]any{
			"required": []string{"content_sid"},
			"properties": map[string]any{
				"content_sid": map[string]any{"type": "string", "minLength": 1},
			},
		},
		map[string]any{
			"required": []string{"body_html"},
			"properties": map[string]any{
				"body_html": map[string]any{"type": "string", "minLength": 1},
			},
		},
		map[string]any{
			"required": []string{"attachments"},
			"properties": map[string]any{
				"attachments": map[string]any{"type": "array", "minItems": 1, "maxItems": maxMessageAttachments},
			},
		},
		map[string]any{
			"required": []string{"attachment_storage_ids"},
			"properties": map[string]any{
				"attachment_storage_ids": map[string]any{"type": "array", "minItems": 1, "maxItems": maxMessageAttachments},
			},
		},
	}
	return out
}

// normaliseChannel applies the cheap normalisation rules — lowercase
// emails, strip whitespace, hard-tighten phones to digits + leading +.
// This is shape-insensitive by design: "+1 555-123-4567" and
// "+15551234567" both reduce to the latter, which is what makes stored
// channels comparable against addresses handed back by other apps.
// It does not validate country codes or number length; callers that
// need that (see whatsAppAddress in messaging.go) layer an E.164 check
// on top. Full libphonenumber validation would be heavier than
// anything here currently warrants.
func normaliseChannel(kind, value string) string {
	value = strings.TrimSpace(value)
	switch kind {
	case "email":
		return canonicalAddress(channelEmail, strings.TrimPrefix(value, "mailto:"))
	case "phone":
		// Keep only + and digits; drop spaces, dashes, parens.
		var b strings.Builder
		for _, r := range value {
			if r == '+' || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	return value
}

// ─── HTTP utilities ────────────────────────────────────────────────

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

const maxJSONBodyBytes int64 = 1 << 20

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeJSONBodyLimit(w, r, dst, maxJSONBodyBytes)
}

func decodeJSONBodyLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("body must contain exactly one JSON value")
	}
	return nil
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// getAppCtx fetches the AppCtx the SDK threaded into the request via
// a stable global. The SDK does not currently expose a public hook to
// pass the ctx into HTTP handlers, so we keep our own pointer wired
// up at OnMount time.
//
// (If the SDK grows a request-scoped accessor we'll switch to it.)
var globalCtx *sdk.AppCtx

func getAppCtx(_ *http.Request) *sdk.AppCtx { return globalCtx }
