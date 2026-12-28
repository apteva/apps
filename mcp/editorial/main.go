package main

import (
	"bytes"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"io"
	"math"
	_ "modernc.org/sqlite"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed apteva.yaml
var manifestYAML []byte

//go:embed ui/icon.svg
var iconSVG []byte

// All writes share a lock; revisions protect against stale clients.
type App struct {
	ctx    *sdk.AppCtx
	writes sync.Mutex
	// now is injectable so due-window tests can place themselves in time
	// rather than sleeping against the wall clock.
	now func() time.Time
}

func (a *App) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func main() { sdk.Run(&App{}) }
func (a *App) Manifest() sdk.Manifest {
	m, e := sdk.ParseManifest(manifestYAML)
	if e != nil {
		panic(e)
	}
	return *m
}
func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("editorial requires its own database")
	}
	a.ctx = ctx
	return nil
}
func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	// The SDK fans this out per project on every tick — the pinned project for a
	// project-scoped install, every project the owner can see for a global one —
	// so the body only ever handles one project at a time.
	return []sdk.Worker{{Name: "due_scanner", Schedule: dueSchedule, Run: a.runMaintenance}}
}
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{{Method: "GET", Pattern: "/ui/icon.svg", Handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Write(iconSVG)
	}}, {Method: "GET", Pattern: "/mobile/calendar-summary", Handler: a.mobileCalendarSummary}, {Pattern: "/items", Handler: a.http}, {Pattern: "/items/", Handler: a.http}, {Pattern: "/releases", Handler: a.http}, {Pattern: "/releases/", Handler: a.http}, {Pattern: "/settings", Handler: a.http}, {Pattern: "/integrations", Handler: a.http}, {Pattern: "/calendar", Handler: a.http}, {Pattern: "/attention", Handler: a.http}, {Pattern: "/cleanup", Handler: a.http}, {Pattern: "/brands/", Handler: a.http}}
}
func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func number(m map[string]any, k string) int64 {
	switch v := m[k].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		if v >= 0 && v < math.MaxInt64 && v == math.Trunc(v) {
			return int64(v)
		}
	case json.Number:
		n, e := v.Int64()
		if e == nil {
			return n
		}
	case string:
		n, e := strconv.ParseInt(v, 10, 64)
		if e == nil {
			return n
		}
	}
	return -1
}
func object(p map[string]any, required ...string) map[string]any {
	if p == nil {
		p = map[string]any{}
	}
	r := map[string]any{"type": "object", "properties": p, "additionalProperties": false}
	if len(required) > 0 {
		r["required"] = required
	}
	return r
}

// mediaSchema describes one media list. Exactly one of storage_file_id or url.
var mediaSchema = map[string]any{"type": "array", "maxItems": maxItemMedia, "description": "Optional files for this post or channel. Each entry is {storage_file_id} (a file in the project's Storage; needs Storage bound) or {url} (any http(s) link, e.g. a video embed). role cover marks the main visual; at most one. Name, type and size are filled from Storage.",
	"items": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"storage_file_id": map[string]any{"type": "integer", "minimum": 1},
		"url":             map[string]any{"type": "string"},
		"role":            map[string]any{"type": "string", "enum": []string{"cover", "asset"}},
		"kind":            map[string]any{"type": "string", "enum": mediaKinds},
		"variant":         map[string]any{"type": "string", "description": "Free label like 9:16 or square."},
		"alt":             map[string]any{"type": "string"},
		"name":            map[string]any{"type": "string"}, "mime": map[string]any{"type": "string"}, "size": map[string]any{"type": "integer"},
		"missing": map[string]any{"type": "boolean"}, "from_attachments": map[string]any{"type": "boolean"},
	}}}

// operatingProfileDoc is the brand profile contract agents see. Only the keys
// below are checked; everything else is free-form brand policy.
var operatingProfileDoc = "Canonical brand policy: audience, voice, destinations, enabled formats, production profiles and approval policy. Configuration grants no execution authority. Max 64 KiB per brand: write each rule once, in the one section it belongs to, and have other sections refer to it by name instead of copying it (do not repeat the same block in production_policy and in each production profile). Free-form JSON except: audience, positioning, voice and visual_style must be text; production_profiles is an object keyed by profile name (max 30), each {asset_type (required: " + strings.Join(productionAssetTypes, ", ") + "), required_provider, model, persona_id, persona_style_profile_id, plus any other settings}; required_provider heygen needs asset_type avatar; never put api_key in a profile. Omit operating_profile to keep the stored one; {} clears it. Read an existing brand with editorial_settings_get brand_id for a worked example."

// brandUpdateProperties reuses the brand item schema from settings_update so
// both tools describe the same fields.
func brandUpdateProperties() map[string]any {
	brand := properties([]string{"brands"})["brands"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	p := map[string]any{
		"revision":      map[string]any{"type": "integer", "minimum": 0},
		"brand_id":      map[string]any{"type": "string", "description": "The brand to change, as in settings_get. Unknown IDs add a new brand."},
		"profile_patch": map[string]any{"type": "object", "description": "JSON merge patch applied to the stored operating_profile. null deletes a key."},
	}
	for k, v := range brand {
		if k != "id" {
			p[k] = v
		}
	}
	return p
}

func properties(keys []string) map[string]any {
	p := map[string]any{}
	for _, k := range keys {
		t := map[string]any{"type": "string"}
		switch k {
		case "id", "revision", "item_id", "release_id", "external_id", "limit", "offset", "approval_hours", "gap_days":
			t = map[string]any{"type": "integer", "minimum": 0}
		case "sources", "attachments", "tags", "statuses", "formats", "channels":
			t = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		case "brands":
			t = map[string]any{"type": "array", "items": object(map[string]any{
				"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "color": map[string]any{"type": "string"}, "logo_url": map[string]any{"type": "string"},
				"logo_storage_file_id": map[string]any{"type": "integer", "minimum": 0, "description": "Brand logo as a Storage file id (needs Storage bound). Wins over logo_url."},
				"social_account_ids":   map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}},
				"campaign_ids":         map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}},
				"persona_id":           map[string]any{"type": "integer", "minimum": 0, "description": "Optional Persona Studio identity; zero means no persona."},
				"operating_profile":    map[string]any{"type": "object", "description": operatingProfileDoc},
			}, "id", "name")}
		case "rename":
			names := map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
			t = object(map[string]any{"statuses": names, "formats": names})
		case "fields", "results":
			t = map[string]any{"type": "object"}
		case "media":
			t = mediaSchema
		case "archived", "include_releases", "unscheduled", "collapse", "apply":
			t = map[string]any{"type": "boolean"}
		}
		p[k] = t
	}
	return p
}

func itemProperties(keys []string) map[string]any {
	p := properties(keys)
	if field, ok := p["status"].(map[string]any); ok {
		field["description"] = "Content workflow status configured by the project. Call editorial_settings_get before supplying it. On create, omit it to use the first configured status. This is separate from release status."
	}
	if field, ok := p["format"].(map[string]any); ok {
		field["description"] = "Content format configured by the project. Call editorial_settings_get before supplying it. On create, omit it to use the first configured format."
	}
	if field, ok := p["approval"].(map[string]any); ok {
		field["enum"] = approvalStates
		field["description"] = "Approval state. The approved value requires a non-empty reviewer. Finish reviewable content before approving because later content changes reset approval to pending."
	}
	if field, ok := p["reviewer"].(map[string]any); ok {
		field["description"] = "Free-text reviewer name. Required when approval is approved."
	}
	if field, ok := p["sources"].(map[string]any); ok {
		field["description"] = "Web links only: each entry must be a full http:// or https:// URL, e.g. https://example.com/brief. Put plain-text source notes (who asked, which conversation, record ids) in body instead."
	}
	if field, ok := p["attachments"].(map[string]any); ok {
		field["description"] = "Web links only: each entry must be a full http:// or https:// URL. For project files use media with storage_file_id."
	}
	return p
}

func releaseProperties(keys []string) map[string]any {
	p := properties(keys)
	if field, ok := p["status"].(map[string]any); ok {
		field["enum"] = releaseStatuses
		field["description"] = "Release delivery status. This is separate from the content item's project-configured workflow status. Omit it on create to use planned."
	}
	return p
}

type toolSpec struct {
	name, description string
	schema            map[string]any
}

// toolSpecs is the single source of truth for every operation's accepted
// arguments. MCP publishes it as the tool schema; HTTP validates query
// parameters against it.
func toolSpecs() []toolSpec {
	specs := []toolSpec{
		{"items_list", "List planning items and releases with pagination. archived: false, true or all. brand_id: a brand ID, unassigned, or omit for all brands. unscheduled=true lists only posts nothing dates yet. Each item carries effective_planned_at: its own date, else the earliest date of its active releases. A release without its own date shows its item's date with planned_at_source item. delivery sums up the post's channels, for example 2 of 3 published.", object(itemProperties([]string{"q", "brand_id", "status", "format", "owner", "campaign", "approval", "unscheduled", "limit", "offset"}))},
		{"items_get", "Read an item and releases. Set include_history=false and include_results=false for bounded execution reads; field_keys optionally projects custom fields. Omitted options preserve legacy full detail.", object(detailProperties(), "id")},
		{"items_create", "Create a planning item (a post) and, optionally, its channel releases in the same call: releases is a list like [{channel: \"Facebook\"}, {channel: \"TikTok\", planned_at: \"2026-12-05T18:00:00Z\"}]. A release without planned_at follows the item's date. Only title is required. Omit status and format to use the project's first configured values; call editorial_settings_get before supplying either. The approved value requires a reviewer. Finish reviewable content before approving because later content changes reset approval to pending. Dates: YYYY-MM-DD or RFC3339. No external action. Media is optional: when you have an image or video for the post (a Storage file id or a link), attach it in media and mark the main one role cover; leave media empty for text-only posts.", object(itemProperties(itemFields), "title")},
		{"items_update", "Patch with current revision. Content changes invalidate an existing approval. A post cannot be set to scheduled or published while approval is pending or changes_requested. Setting approval to approved requires an existing reviewer or one in the patch. media replaces the whole list; changing which files are attached resets approval. Media is optional: when you have an image or video for the post (a Storage file id or a link), attach it in media and mark the main one role cover; leave media empty for text-only posts.", object(map[string]any{"id": properties([]string{"id"})["id"], "revision": properties([]string{"revision"})["revision"], "patch": object(itemProperties(itemFields))}, "id", "revision", "patch")},
		{"releases_create", "Plan a release; never schedules delivery. Release status is separate from content workflow status and defaults to planned. Omit planned_at to follow the item's date. Optional app/external_id links an existing record. When every active release is scheduled or published, the item's status follows, and it steps back when a release write undoes that. media is this channel's own cut (for example a vertical video for TikTok); omit it to use the post's media.", object(releaseProperties(append(append([]string{}, releaseFields...), "item_id")), "item_id", "channel")},
		{"releases_update", "Update using current revision. Release status is separate from content workflow status. Set planned_at to \"\" (or to the item's date) to follow the item's date again. Does not change the linked publisher record. To record a publish outcome, prefer editorial_releases_record. To take a release before publishing it, set status to scheduled with the revision from release.ready: a conflict means someone else has it. Setting a failed release back to planned asks for another attempt and drops its link to the failed Social post.", object(map[string]any{"id": properties([]string{"id"})["id"], "revision": properties([]string{"revision"})["revision"], "patch": object(releaseProperties(releaseFields))}, "id", "revision", "patch")},
		{"releases_get", "Read one release without history. Results are omitted by default; results_keys selects exact top-level result keys. include_results=true explicitly reads all results.", object(releaseReadProperties(), "id")},
		{"releases_merge_results", "Atomically recursively merge only supplied result keys with a current revision. Unspecified keys/history remain untouched; arrays replace, null is a literal value. Returns compact receipt; never changes the publisher binding or external delivery.", object(map[string]any{"id": properties([]string{"id"})["id"], "revision": properties([]string{"revision"})["revision"], "merge": map[string]any{"type": "object"}}, "id", "revision", "merge")},
		{"releases_record", "Record what happened to a release after publishing or trying to: status (scheduled, published, failed...), url, app + external_id of the publisher record, published_at, error. No revision needed and safe to repeat. published sets published_at to now when missing and clears error. Moves the item to published once every active release is published.", object(map[string]any{"id": properties([]string{"id"})["id"], "status": releaseProperties([]string{"status"})["status"], "url": map[string]any{"type": "string"}, "app": map[string]any{"type": "string"}, "external_id": properties([]string{"external_id"})["external_id"], "published_at": map[string]any{"type": "string"}, "error": map[string]any{"type": "string", "description": "Why the release failed; shown in Needs attention. Empty clears it."}}, "id")},
		{"attention", "What needs a person now: failed releases, posts due within approval_hours (default 48) that are not approved, releases past their date still planned (last 30 days), brands with nothing planned in the next gap_days (default 7), and items whose releases are all published but status lags. Read-only.", object(properties([]string{"brand_id", "approval_hours", "gap_days"}))},
		{"cleanup", "One-time tidy-up for 0.7.0 dates and 0.8.0 media. apply=false (default) only reports. apply=true makes releases dated exactly like their item follow the item, moves items whose active releases are all published (or all scheduled) to that status, and moves Storage links (private or public) of this project's files from attachments into media entries (approval kept; needs Storage bound, links to files Storage does not find here stay in attachments). Never deletes; unknown results keys are only counted.", object(properties([]string{"apply"}))},
		{"releases_refresh", "Refresh linked delivery results and Social destination/parent status. Missing or ambiguous destinations preserve existing state.", object(properties([]string{"id"}), "id")},
		{"calendar", "List dated items and channel releases between from and to (YYYY-MM-DD) as one flat, sorted stream. Defaults to the next 30 days. date_field planned_at or deadline; releases appear on planned_at only. Dates are effective: an undated item sits on its earliest release, an undated release on its item. collapse=true returns one entry per post per day with its channels listed, instead of an item row plus a row per release.", object(properties([]string{"from", "to", "date_field", "brand_id", "include_releases", "collapse", "limit"}))},
		{"media_resolve", "Get fetchable links for a post's media before publishing: the release's own media when release_id is given and it has any, else the post's. Storage files get signed links valid one hour; storage_file_ids lists them for publishers that take ids (Social media_storage_ids). source is release, item or none; none means a text-only post.", object(properties([]string{"item_id", "release_id"}), "item_id")},
		{"media_refresh", "Re-read the Storage record of every file a post and its releases attach. Updates names and types, and marks files deleted from Storage as missing (shown in Needs attention as Broken media). Approval is kept.", object(properties([]string{"item_id"}), "item_id")},
		{"settings_get", "Read project brands, content workflow statuses, formats, channel suggestions and the due-date timezone and time. The first status and format are the defaults used when an item omits them. Brand operating profiles are long: a plain call returns every brand's full profile and can be several hundred KB. To list brands, statuses or formats, pass profiles: \"summary\" (each profile becomes its sections and size in operating_profile_summary); to read one brand's profile, pass brand_id. Writing brands back from a summary read keeps their stored profiles.", object(map[string]any{
			"brand_id": map[string]any{"type": "string", "description": "Return only this brand, with its operating_profile."},
			"profiles": map[string]any{"type": "string", "enum": []string{"full", "summary"}, "description": "full (default) returns operating profiles; summary replaces each with its sections and size. Use summary whenever you do not need profile text."},
		})},
		{"settings_update", "Configure the whole brand list, formats, statuses, channels and when a bare date falls due (timezone as an IANA name, due_time as HH:MM). brands replaces the full list: a brand left out is removed (refused while items use it). To change one brand use editorial_brand_update instead. Brand IDs are stable; keep brands and values used by existing items. Lists you omit stay as stored. rename changes a status or format name and moves every item that uses it, for example {formats: {brief: \"content_brief\"}}; renaming to a name already in the list merges the two. ready, scheduled and published drive automation, so keep those names.", object(properties([]string{"revision", "brands", "statuses", "formats", "channels", "timezone", "due_time", "rename"}), "revision")},
		{"brand_update", "Change one brand without sending the others: fields you pass replace that field, fields you omit stay as stored. Use this instead of settings_update for any per-brand edit. profile_patch merges into the stored operating_profile (JSON merge patch: objects merge key by key, null deletes a key, other values replace), so adding one production profile is {production_profiles: {my_profile: {asset_type: video, ...}}}. operating_profile replaces the whole profile ({} clears it); pass one or the other. An unknown brand_id adds a new brand and needs name. revision is optional; when given it must match settings_get's.", object(brandUpdateProperties(), "brand_id")},
		{"integrations", "Check optional bindings (social, campaigns, storage); pass app social or campaigns to browse existing records, with optional brand_id to apply saved mappings. Never publishes.", object(properties([]string{"app", "brand_id"}))},
	}
	for i := range specs {
		if specs[i].name == "items_list" {
			specs[i].schema["properties"].(map[string]any)["archived"] = map[string]any{"type": "string", "enum": []string{"false", "true", "all"}}
		}
		if specs[i].name == "items_create" {
			specs[i].schema["properties"].(map[string]any)["releases"] = map[string]any{"type": "array", "maxItems": 50, "items": object(releaseProperties(releaseFields), "channel")}
		}
	}
	return specs
}

func (a *App) MCPTools() []sdk.Tool {
	out := []sdk.Tool{}
	for _, s := range toolSpecs() {
		operation := s.name
		out = append(out, sdk.Tool{Name: "editorial_" + s.name, Description: s.description, InputSchema: s.schema, Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) { return a.dispatch(ctx, operation, args) }})
	}
	return out
}

// The gateway forwards a caller's query untouched apart from project_id, so any
// other parameter is the caller's own. An unrecognised filter used to be
// ignored in silence, which answered a deliberately narrow query with a full
// unfiltered page — the worst possible failure for a filter. MCP already
// rejects unknown arguments through additionalProperties; HTTP now matches it.
var infraParams = map[string]bool{"project_id": true, "install_id": true, "api_key": true}

func allowedArgs(op string) map[string]bool {
	allowed := map[string]bool{}
	for _, s := range toolSpecs() {
		if s.name != op {
			continue
		}
		if props, ok := s.schema["properties"].(map[string]any); ok {
			for k := range props {
				allowed[k] = true
			}
		}
	}
	return allowed
}

func unknownKeys(keys, allowed map[string]bool) []string {
	out := []string{}
	for k := range keys {
		if !allowed[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func acceptedList(allowed map[string]bool) string {
	names := []string{}
	for k := range allowed {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// The SDK publishes inputSchema but does not enforce it — tools/call hands a
// tool its arguments verbatim — so additionalProperties:false is advice to
// clients, not a guarantee. dispatch is the one place MCP and HTTP both pass
// through, so an unknown argument fails identically on either door.
func checkArgs(op string, args map[string]any) error {
	allowed := allowedArgs(op)
	keys := map[string]bool{}
	for k := range args {
		keys[k] = true
	}
	unknown := unknownKeys(keys, allowed)
	if len(unknown) == 0 {
		return nil
	}
	message := "unknown argument: " + strings.Join(unknown, ", ")
	if accepted := acceptedList(allowed); accepted != "" {
		message += "; this operation accepts " + accepted
	} else {
		message += "; this operation takes no arguments"
	}
	return invalid(message)
}

func checkQuery(op, method string, query url.Values, idFromPath bool) error {
	allowed := map[string]bool{}
	// Only GET carries arguments in the query; POST and PATCH read the body, so
	// a filter pinned to their query would never have been applied either.
	if method == http.MethodGet {
		allowed = allowedArgs(op)
	}
	if idFromPath {
		delete(allowed, "id")
	}
	keys := map[string]bool{}
	for k := range query {
		if !infraParams[k] {
			keys[k] = true
		}
	}
	unknown := unknownKeys(keys, allowed)
	if len(unknown) == 0 {
		return nil
	}
	message := "unknown query parameter: " + strings.Join(unknown, ", ")
	if accepted := acceptedList(allowed); accepted != "" {
		message += "; this operation accepts " + accepted
	} else {
		message += "; this operation takes its arguments in the request body"
	}
	return invalid(message)
}

// Dashboard widgets refresh off the app bus, so every write that can move
// something on a calendar announces itself. Emission is best-effort by design:
// a dropped event leaves a widget stale until its next render, and must never
// turn a committed write into a failed one.
func (a *App) emitItem(ctx *sdk.AppCtx, pid, topic string, i Item) {
	ctx.Emit(topic, a.itemPayload(ctx, pid, i))
}
func (a *App) emitRelease(ctx *sdk.AppCtx, pid, topic string, r Release) {
	ctx.Emit(topic, a.releasePayload(ctx, pid, r))
}

// Triggers filter on what a post is (brand, format, status, tags), so every
// content and release event carries the same flat, documented fields as the
// due events. Releases copy their post's fields: a trigger on "social posts
// for My Cloud Mac" then works on release topics too. A failed lookup only
// leaves the copied fields empty; it never blocks the write that was made.
func (a *App) itemPayload(ctx *sdk.AppCtx, pid string, i Item) map[string]any {
	brandID, brandName := i.BrandID, ""
	if s, e := getSettings(ctx.AppDB(), pid); e == nil {
		brandID, brandName = brandFields(s, i.BrandID)
	}
	return map[string]any{"id": i.ID, "revision": i.Revision, "brand_id": brandID, "brand": brandName,
		"title": i.Title, "format": i.Format, "status": i.Status, "approval": i.Approval,
		"owner": i.Owner, "reviewer": i.Reviewer, "campaign": i.Campaign, "tags": tagList(i.Tags), "tags_text": tagsText(i.Tags),
		"has_media": len(i.Media) > 0, "planned_at": i.PlannedAt, "deadline": i.Deadline, "archived": i.Archived}
}
func (a *App) releasePayload(ctx *sdk.AppCtx, pid string, r Release) map[string]any {
	out := map[string]any{"id": r.ID, "item_id": r.ItemID, "revision": r.Revision, "channel": r.Channel,
		"status": r.Status, "planned_at": r.PlannedAt, "published_at": r.PublishedAt, "url": r.URL,
		"app": r.App, "has_media": len(r.Media) > 0, "archived": r.Archived,
		"brand_id": "", "brand": "", "title": "", "format": "", "approval": "", "owner": "", "tags": []string{}, "tags_text": ""}
	if parent, e := readItem(ctx.AppDB(), pid, r.ItemID); e == nil {
		p := a.itemPayload(ctx, pid, parent)
		for _, k := range []string{"brand_id", "brand", "title", "format", "approval", "owner", "tags", "tags_text"} {
			out[k] = p[k]
		}
	}
	return out
}

// Archiving is what removes an item from every calendar, so it gets its own
// topic rather than hiding inside the general update stream. The stored state
// decides, not the patch: a client that sends archived=false along with an
// ordinary edit has restored nothing.
func itemTopic(before, after ItemData) string {
	switch {
	case after.Archived && !before.Archived:
		return "content.archived"
	case before.Archived && !after.Archived:
		return "content.restored"
	}
	return "content.updated"
}

// dispatch turns a missing row into a not-found error that names the record.
// Lookups are scoped to the caller's project, so an id that belongs to another
// project (ids come from one shared sequence) or does not exist reads the same.
func (a *App) dispatch(ctx *sdk.AppCtx, op string, args map[string]any) (any, error) {
	result, e := a.dispatchOp(ctx, op, args)
	if e != nil && errors.Is(e, sql.ErrNoRows) {
		return nil, notFound(op, args, e)
	}
	return result, e
}

type notFoundError struct {
	message string
	cause   error
}

func (e notFoundError) Error() string { return e.message }
func (e notFoundError) Unwrap() error { return e.cause }

func notFound(op string, args map[string]any, cause error) error {
	kind, key := "record", "id"
	switch {
	case op == "releases_create":
		kind, key = "item", "item_id"
	case strings.HasPrefix(op, "items_"):
		kind = "item"
	case strings.HasPrefix(op, "releases_"):
		kind = "release"
	}
	if id := number(args, key); id > 0 {
		return notFoundError{fmt.Sprintf("%s %d not found in this project", kind, id), cause}
	}
	return notFoundError{kind + " not found in this project", cause}
}

func (a *App) dispatchOp(ctx *sdk.AppCtx, op string, args map[string]any) (any, error) {
	if ctx == nil || ctx.AppDB() == nil {
		return nil, errors.New("app not mounted")
	}
	pid := strings.TrimSpace(ctx.CurrentProject())
	if pid == "" {
		return nil, invalid("a project context is required")
	}
	argsCopy := map[string]any{}
	for k, v := range args {
		if !infraParams[k] && k != "_project_id" {
			argsCopy[k] = v
		}
	}
	args = argsCopy
	if e := checkArgs(op, args); e != nil {
		return nil, e
	}
	db := ctx.AppDB()
	switch op {
	case "items_list":
		return listItems(db, pid, args)
	case "items_get":
		if e := validateReadOptions(args); e != nil {
			return nil, e
		}
		return itemDetail(db, pid, number(args, "id"), args)
	case "releases_get":
		if e := validateReadOptions(args); e != nil {
			return nil, e
		}
		r, e := readRelease(db, pid, number(args, "id"))
		if e != nil {
			return nil, e
		}
		if r, e = presentedRelease(db, pid, r); e != nil {
			return nil, e
		}
		return releaseView(r, args), nil
	case "calendar":
		return calendarEvents(db, pid, args)
	case "settings_get":
		s, e := getSettings(db, pid)
		if e != nil {
			return s, e
		}
		return settingsView(s, args)
	case "attention":
		return attention(db, pid, args, a.clock())
	case "integrations":
		return integrations(ctx, args)
	case "media_resolve":
		if number(args, "item_id") <= 0 {
			return nil, invalid("item_id is required")
		}
		return a.mediaResolve(ctx, pid, number(args, "item_id"), number(args, "release_id"))
	case "releases_refresh":
		result, e := a.refresh(ctx, number(args, "id"))
		if r, ok := result.(Release); ok && e == nil {
			a.emitRelease(ctx, pid, "release.refreshed", r)
		}
		return result, e
	}
	a.writes.Lock()
	defer a.writes.Unlock()
	switch op {
	case "releases_merge_results":
		id, rev := number(args, "id"), number(args, "revision")
		patch, ok := args["merge"].(map[string]any)
		if id <= 0 || rev <= 0 || !ok {
			return nil, invalid("positive id, revision and merge object required")
		}
		r, e := mergeReleaseResults(db, pid, id, rev, patch)
		if e != nil {
			return nil, e
		}
		a.emitRelease(ctx, pid, "release.updated", r)
		return mergeReceipt(r, patch), nil
	case "media_refresh":
		if number(args, "item_id") <= 0 {
			return nil, invalid("item_id is required")
		}
		return a.mediaRefresh(ctx, pid, number(args, "item_id"))
	case "items_create":
		inline, e := releaseInputs(args["releases"])
		if e != nil {
			return nil, e
		}
		delete(args, "releases")
		if e = prepareMediaPatch(ctx, pid, args, maxItemMedia); e != nil {
			return nil, e
		}
		for _, patch := range inline {
			if e = prepareMediaPatch(ctx, pid, patch, maxReleaseMedia); e != nil {
				return nil, e
			}
		}
		status, _ := args["status"].(string)
		approval, _ := args["approval"].(string)
		if e = checkApprovalGate("", ItemData{Status: status, Approval: approval}); e != nil {
			return nil, e
		}
		i, e := saveItem(db, pid, 0, 0, args)
		if e != nil {
			return i, e
		}
		a.emitItem(ctx, pid, "content.created", i)
		for _, patch := range inline {
			r, e := saveRelease(db, pid, 0, i.ID, 0, patch, false)
			if e != nil {
				return nil, fmt.Errorf("item %d was created but a release was not: %w", i.ID, e)
			}
			a.emitRelease(ctx, pid, "release.created", r)
			i.Releases = append(i.Releases, r)
		}
		if len(inline) > 0 {
			if settled, changed, e := a.settleItem(ctx, pid, i.ID, nil); e == nil && changed {
				i.ItemData, i.Revision, i.UpdatedAt = settled.ItemData, settled.Revision, settled.UpdatedAt
			}
		}
		return withHints(presentedItem(db, pid, i))
	case "releases_record":
		id := number(args, "id")
		if id <= 0 {
			return nil, invalid("positive id required")
		}
		current, e := readRelease(db, pid, id)
		if e != nil {
			return nil, e
		}
		before := releasesOf(db, pid, current.ItemID)
		r, changed, e := recordRelease(db, pid, id, args, a.clock())
		if e != nil {
			return nil, e
		}
		if changed {
			a.emitRelease(ctx, pid, "release.updated", r)
		}
		return a.afterReleaseWrite(ctx, pid, r, before)
	case "cleanup":
		return a.cleanup(ctx, pid, boolArg(args, "apply", false))
	case "items_update", "releases_update":
		id, revision := number(args, "id"), number(args, "revision")
		if id <= 0 || revision <= 0 {
			return nil, invalid("positive id and revision required")
		}
		patch, ok := args["patch"].(map[string]any)
		if !ok {
			return nil, invalid("patch object required")
		}
		max := maxItemMedia
		if op == "releases_update" {
			max = maxReleaseMedia
		}
		if e := prepareMediaPatch(ctx, pid, patch, max); e != nil {
			return nil, e
		}
		if op == "items_update" {
			before, e := readItem(db, pid, id)
			if e != nil {
				return nil, e
			}
			next := before.ItemData
			if v, ok := patch["status"].(string); ok {
				next.Status = v
			}
			if v, ok := patch["approval"].(string); ok {
				next.Approval = v
			}
			if e = checkApprovalGate(before.Status, next); e != nil {
				return nil, e
			}
			i, e := saveItem(db, pid, id, revision, patch)
			if e != nil {
				return i, e
			}
			a.emitItem(ctx, pid, itemTopic(before.ItemData, i.ItemData), i)
			if before.Status != "published" && i.Status == "published" {
				a.emitItem(ctx, pid, "content.published", i)
			}
			return withHints(presentedItem(db, pid, i))
		}
		current, e := readRelease(db, pid, id)
		if e != nil {
			return nil, e
		}
		before := releasesOf(db, pid, current.ItemID)
		// An error describes the failed attempt; leaving that state drops it.
		if next, ok := patch["status"].(string); ok && next != "failed" && current.Error != "" {
			if _, given := patch["error"]; !given {
				patch["error"] = ""
			}
		}
		// A retry starts clean: still linked to the failed Social post, the next
		// sync would read the old failure back and undo it.
		dropped := int64(0)
		if patch["status"] == "planned" && current.Status == "failed" && current.App == "social" {
			app, given := patch["app"]
			if (!given || app == current.App) && (patch["external_id"] == nil || number(patch, "external_id") == current.ExternalID) {
				dropped = current.ExternalID
				patch["app"], patch["external_id"] = "", 0
			}
		}
		r, e := saveRelease(db, pid, id, 0, revision, patch, false)
		if e != nil {
			return r, e
		}
		a.emitRelease(ctx, pid, "release.updated", r)
		if dropped > 0 {
			r.Warnings = append(r.Warnings, fmt.Sprintf("Unlinked from Social post #%d, whose failed result would otherwise undo this retry.", dropped))
		}
		return a.afterReleaseWrite(ctx, pid, r, before)
	case "releases_create":
		id := number(args, "item_id")
		if id <= 0 {
			return nil, invalid("item_id is required")
		}
		delete(args, "item_id")
		if e := prepareMediaPatch(ctx, pid, args, maxReleaseMedia); e != nil {
			return nil, e
		}
		before := releasesOf(db, pid, id)
		r, e := saveRelease(db, pid, 0, id, 0, args, false)
		if e != nil {
			return r, e
		}
		a.emitRelease(ctx, pid, "release.created", r)
		return a.afterReleaseWrite(ctx, pid, r, before)
	case "brand_update":
		next, e := brandUpdateArgs(db, pid, args)
		if e != nil {
			return nil, e
		}
		if e := prepareBrandLogos(ctx, pid, next); e != nil {
			return nil, e
		}
		s, e := saveSettings(db, pid, next)
		if e != nil {
			return nil, e
		}
		ctx.Emit("settings.updated", map[string]any{"revision": s.Revision, "brands": len(s.Brands)})
		return settingsView(s, map[string]any{"brand_id": str(args, "brand_id")})
	case "settings_update":
		if e := prepareBrandLogos(ctx, pid, args); e != nil {
			return nil, e
		}
		s, e := saveSettings(db, pid, args)
		if e == nil {
			ctx.Emit("settings.updated", map[string]any{"revision": s.Revision, "brands": len(s.Brands)})
		}
		return s, e
	}
	return nil, invalid("unknown operation")
}

// withHints adds writer hints to an item a create or update returns.
func withHints(i Item, e error) (Item, error) {
	if e == nil {
		i.Hints = mediaHints(i.ItemData, i.Media)
	}
	return i, e
}

// afterReleaseWrite settles the parent item's status and presents the release.
// The release is already committed, so a settle failure becomes a warning
// rather than failing the write.
func (a *App) afterReleaseWrite(ctx *sdk.AppCtx, pid string, r Release, before []Release) (Release, error) {
	previous := Release{}
	for _, b := range before {
		if b.ID == r.ID {
			previous = b
		}
	}
	if e := rearmReady(ctx.AppDB(), pid, previous, r); e != nil {
		r.Warnings = append(r.Warnings, "the retry was saved but will not be announced: "+e.Error())
	}
	i, _, e := a.settleItem(ctx, pid, r.ItemID, before)
	if e != nil {
		r.Warnings = append(r.Warnings, "item status was not updated from its releases: "+e.Error())
	}
	if r.Status != previous.Status && (r.Status == "scheduled" || r.Status == "published") && unapproved(i.Approval) {
		r.Warnings = append(r.Warnings, fmt.Sprintf("this channel is %s but the post is not approved (%s)", r.Status, strings.ReplaceAll(i.Approval, "_", " ")))
	}
	return presentedRelease(ctx.AppDB(), pid, r)
}

func (a *App) http(w http.ResponseWriter, r *http.Request) {
	ctx := a.ctx
	if ctx == nil {
		respond(w, nil, errors.New("app not mounted"))
		return
	}
	// Pinned installs cannot be switched by a query parameter. On global installs
	// the gateway's authenticated project header takes precedence.
	pid := ctx.CurrentProject()
	if pid == "" {
		pid = r.Header.Get("X-Apteva-Project-Id")
		if pid == "" {
			pid = r.URL.Query().Get("project_id")
		}
	}
	ctx = ctx.WithProject(pid)
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	op := ""
	args := map[string]any{}
	if r.Method == http.MethodGet {
		for k, v := range r.URL.Query() {
			args[k] = v[0]
		}
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if e != nil {
			respond(w, nil, invalid("request body exceeds 2 MB"))
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if e = decoder.Decode(&args); e != nil || args == nil {
				respond(w, nil, invalid("expected a JSON object"))
				return
			}
			if e = decoder.Decode(new(any)); e != io.EOF {
				respond(w, nil, invalid("expected one JSON object"))
				return
			}
		}
	}
	switch {
	case len(path) == 1 && path[0] == "items" && r.Method == "GET":
		op = "items_list"
	case len(path) == 1 && path[0] == "items" && r.Method == "POST":
		op = "items_create"
	case len(path) == 2 && path[0] == "items" && r.Method == "GET":
		op = "items_get"
		args["id"] = path[1]
	case len(path) == 2 && path[0] == "items" && r.Method == "PATCH":
		op = "items_update"
		args["id"] = path[1]
	case len(path) == 1 && path[0] == "releases" && r.Method == "POST":
		op = "releases_create"
	case len(path) == 2 && path[0] == "releases" && r.Method == "GET":
		op = "releases_get"
		args["id"] = path[1]
	case len(path) == 3 && path[0] == "releases" && path[2] == "results" && r.Method == "POST":
		op = "releases_merge_results"
		args["id"] = path[1]
	case len(path) == 2 && path[0] == "releases" && r.Method == "PATCH":
		op = "releases_update"
		args["id"] = path[1]
	case len(path) == 3 && path[0] == "releases" && path[2] == "refresh" && r.Method == "POST":
		op = "releases_refresh"
		args["id"] = path[1]
	case len(path) == 1 && path[0] == "calendar" && r.Method == "GET":
		op = "calendar"
	case len(path) == 3 && path[0] == "releases" && path[2] == "record" && r.Method == "POST":
		op = "releases_record"
		args["id"] = path[1]
	case len(path) == 3 && path[0] == "items" && path[2] == "media" && r.Method == "GET":
		op = "media_resolve"
		args["item_id"] = path[1]
	case len(path) == 4 && path[0] == "items" && path[2] == "media" && path[3] == "refresh" && r.Method == "POST":
		op = "media_refresh"
		args["item_id"] = path[1]
	case len(path) == 1 && path[0] == "attention" && r.Method == "GET":
		op = "attention"
	case len(path) == 1 && path[0] == "cleanup" && r.Method == "POST":
		op = "cleanup"
	case len(path) == 1 && path[0] == "settings" && r.Method == "GET":
		op = "settings_get"
	case len(path) == 1 && path[0] == "settings" && r.Method == "PATCH":
		op = "settings_update"
	case len(path) == 2 && path[0] == "brands" && r.Method == "PATCH":
		op = "brand_update"
		args["brand_id"] = path[1]
	case len(path) == 1 && path[0] == "integrations" && r.Method == "GET":
		op = "integrations"
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if e := checkQuery(op, r.Method, r.URL.Query(), len(path) >= 2); e != nil {
		respond(w, nil, e)
		return
	}
	result, e := a.dispatch(ctx, op, args)
	respond(w, result, e)
}
func respond(w http.ResponseWriter, result any, e error) {
	w.Header().Set("Content-Type", "application/json")
	if e != nil {
		code := 500
		var v validationError
		switch {
		case errors.As(e, &v):
			code = 400
		case errors.Is(e, sql.ErrNoRows):
			code = 404
		case errors.Is(e, errConflict):
			code = 409
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"error": e.Error()})
		return
	}
	json.NewEncoder(w).Encode(result)
}
