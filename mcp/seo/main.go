// Apteva SEO app — generic SEO research workbench.
//
// v0.1 surface:
//   - domains: hostname identity, project-scoped, dedup'd via UNIQUE
//     (project_id, host) where host is normalised (lowercase, no
//     scheme, no leading 'www.', no path).
//   - keywords: (text, country_iso, language_iso) identity, also
//     project-scoped. Text is normalised (trimmed, lowercased).
//
// v0.6 adds budgeted scheduled rank tracking through app-sdk workers and the
// DataForSEO Standard Queue, with durable compact rank history. v0.6.1 adds
// daily, weekly, and monthly cadence choices. v0.6.2 derives backlink
// movement directly from cached provider first_seen/last_seen fields. v0.6.3
// adds cached backlink browsing. v0.7 reorganizes the panel around an overview,
// domain explorer, keywords, research, and settings.
//
// project_id comes from the worker/request AppCtx, then APTEVA_PROJECT_ID;
// ” = global scope. Children (pages, *_metrics, rankings, backlinks) inherit
// scope via FK rather than carrying their own column.
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

const manifestYAML = `schema: apteva-app/v1
name: seo
display_name: SEO
version: 0.9.0
description: Generic SEO research workbench — locale-aware domains, keywords, rankings, backlinks behind one pluggable provider integration. A global install shares market data and a keyword library across projects.
author: Apteva
scopes: [project, global]
requires:
  permissions: [db.write.app, net.egress, platform.connections.execute]
  integrations:
    - role: seo_data_provider
      kind: integration
      mode: multiple
      compatible_slugs: [dataforseo, yepapi]
      capabilities: []
      required: false
      label: "SEO data providers (optional)"
      hint: "Bind DataForSEO, YepAPI, or both. The default binding is used unless a provider is requested."
provides:
  http_routes:
    - prefix: /
  workers:
    - { name: rank_tracking_scheduler, schedule: "@every 15m" }
    - { name: rank_tracking_collector, schedule: "@every 1m" }
  mcp_tools:
    - { name: search_engines_list, description: "List supported search engines and generic SEO capabilities. Google is the default." }
    - { name: providers_list, description: "List bound SEO providers and the default provider." }
    - { name: entities_add, description: "Add a tracked search entity. Args: search_engine? (google default, youtube), entity_type, identifier, label?, url?, location_id? or country_iso+language_code?." }
    - { name: entities_list, description: "List tracked search entities. Args: search_engine?, entity_type?, limit?." }
    - { name: entities_get, description: "Read one tracked search entity. Args: id." }
    - { name: entities_remove, description: "Remove one tracked search entity. Args: id." }
    - { name: serp_search, description: "Run a provider SERP search, or reuse a shared result from the last 24 hours at no charge. Args: search_engine? (google default or youtube), keyword or keyword_id, location_id or country_iso+language_code, depth?, force?, max_age_hours?. YouTube stores video results only." }
    - { name: keyword_ideas, description: "Find keyword/content ideas; shared results from the last 30 days are reused at no charge. Args: search_engine? (google default or youtube), seed_keywords or keywords, location_id or country_iso+language_code, limit?, refresh?, force?, max_age_hours?." }
    - { name: rankings_for_entity, description: "List cached ranking rows for a generic search entity. Args: entity_id, since?, limit?." }
    - { name: rankings_for_keywords, description: "List cached SERP rankings for multiple keywords. Args: keyword_ids, since?, limit?, history?." }
    - { name: rank_trackers_list, description: "List automatic rank trackers, refresh frequency, and status. Args: keyword_id?." }
    - { name: rank_history, description: "Read durable scheduled rank/not-found observations. Args: tracker_id, limit?." }
    - { name: content_opportunities, description: "Summarize latest cached SERP snapshots into provider- and locale-specific content opportunities. Missing metrics return an explicit status and no score. Args: provider? (default binding; all for every provider), search_engine? (google default), limit?. YouTube uses video results only." }
    - { name: locations_list, description: "List active SEO provider locations." }
    - { name: domains_add,    description: "Add a domain (hostname) to track; accepts location_id or country_iso+language_code for the default locale." }
    - { name: domains_list,   description: "List tracked domains in this scope." }
    - { name: domains_get,    description: "Read one domain plus latest metrics." }
    - { name: domains_remove, description: "Remove a domain from this project. Shared market data stays for other projects." }
    - { name: keywords_add,    description: "Add a keyword to track; requires location_id or country_iso+language_code." }
    - { name: keywords_list,   description: "List keywords in this scope. Args: search_engine?, country_iso?, limit?." }
    - { name: keywords_get,    description: "Read one keyword plus latest metrics." }
    - { name: keywords_remove, description: "Remove a keyword from this project. Shared metrics and SERPs stay for other projects." }
    - { name: keyword_library_search, description: "Search the shared keyword library: every keyword any project has seen, with the latest volume, difficulty and CPC. Free; no provider call." }
    - { name: keywords_add_from_library, description: "Add library keywords to this project by term_ids. Free; reuses existing metrics." }
    - { name: domain_library_search, description: "Search the shared domain library with the latest cached metrics. Free; no provider call." }
    - { name: spend_summary, description: "This month's provider calls, cache hits and charged amounts for this project." }
    - { name: library_settings, description: "Read or set whether this project's new discoveries are shared to the library (share_to_library, default true)." }
    - { name: rankings_for_domain,    description: "Cached current rankings for a domain; pass history=true for daily observations." }
    - { name: rankings_for_keyword,   description: "Cached SERP rankings for a keyword with one uniform Google/YouTube result shape." }
    - { name: backlinks_list,         description: "Cached backlinks pointing at a domain." }
    - { name: backlink_movement,      description: "Cached gained/lost backlink trend computed from provider first_seen and last_seen timestamps; no refresh or snapshot." }
    - { name: keyword_volume_history, description: "Monthly search-volume series (cached)." }
  ui_panels:
    - slot: project.page
      label: SEO
      icon: trending-up
      entry: /ui/SeoPanel.mjs
runtime:
  kind: source
  source:
    repo: github.com/apteva/apps
    ref: seo/v0.9.0
    entry: mcp/seo
  port: 8080
  health_check: /health
db:
  driver: sqlite
  path: /data/seo.db
  migrations: migrations/
upgrade_policy: manual
`

// providerRole is the role name in requires.integrations. Refresh
// dispatch reads ctx.IntegrationFor(providerRole) at call time so a
// connection bound after boot is honoured without a restart.
const providerRole = "seo_data_provider"

var globalCtx *sdk.AppCtx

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
		return errors.New("seo requires a db block")
	}
	globalCtx = ctx
	// A process restart interrupts in-flight goroutines. Preserve their item
	// checkpoints and make the jobs explicitly resumable from the panel.
	_, _ = ctx.AppDB().Exec(
		`UPDATE keyword_metric_jobs
		    SET status = 'partial', phase = 'interrupted',
		        last_error = 'refresh interrupted by app restart; resume to continue missing fields',
		        updated_at = ?
		  WHERE status = 'running'`, time.Now().Unix())
	// Shared fetches in flight died with the process; waiting callers would
	// otherwise hold off until the stale timeout.
	_, _ = ctx.AppDB().Exec(`UPDATE seo_fetches SET status = 'failed', completed_at = ?,
		last_error = 'interrupted by app restart' WHERE status = 'running'`, time.Now().Unix())
	go func() {
		for {
			if err := cleanupSharedData(ctx.AppDB(), time.Now()); err != nil {
				ctx.Logger().Warn("seo shared data cleanup failed", "err", err)
			}
			time.Sleep(24 * time.Hour)
		}
	}()
	ctx.Logger().Info("seo mounted")
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "rank_tracking_scheduler", Schedule: "@every 15m", Run: a.runRankTrackingScheduler},
		{Name: "rank_tracking_collector", Schedule: "@every 1m", Run: a.runRankTrackingCollector},
	}
}
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// ─── HTTP routes (refresh lives here, NOT in MCPTools) ───────────
//
// Domain, keyword-metric, and backlink refreshes live on HTTP routes for the
// panel. Explicit SERP searches and refreshed keyword ideas are paid MCP tools;
// cached ranking and opportunity tools remain read-only.

func (a *App) HTTPRoutes() []sdk.Route {
	return requireProjectForRoutes(a.httpRoutes())
}

func (a *App) httpRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/rank-tracking/settings", Handler: a.handleRankTrackingSettings},
		{Pattern: "/rank-tracking/", Handler: a.handleRankTrackingItem},
		{Pattern: "/rank-tracking", Handler: a.handleRankTracking},
		{Pattern: "/rank-history", Handler: a.handleRankHistory},
		{Pattern: "/domains/", Handler: a.handleDomainsItem},
		{Pattern: "/keywords/", Handler: a.handleKeywordsItem},
		{Pattern: "/keyword-metric-jobs", Handler: a.handleKeywordMetricJobs},
		{Pattern: "/keyword-metric-jobs/", Handler: a.handleKeywordMetricJobItem},
		{Pattern: "/locations", Handler: a.handleLocationsList},
		{Pattern: "/locations/sync", Handler: a.handleLocationsSync},
		{Pattern: "/providers", Handler: a.handleProvidersList},
		{Pattern: "/library/settings", Handler: a.handleLibrarySettings},
		{Pattern: "/spend", Handler: a.handleSpend},
		{Pattern: "/tools/call", Handler: a.handleToolsCall},
	}
}

// ─── MCP tools ───────────────────────────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return requireProjectForTools(a.mcpTools())
}

func (a *App) mcpTools() []sdk.Tool {
	return []sdk.Tool{
		{Name: "search_engines_list",
			Description: "List supported search engines and their generic SEO capabilities. Args: none. Google is the default search_engine.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolSearchEnginesList},
		{Name: "providers_list",
			Description: "List bound SEO data providers and the default provider. DataForSEO and YepAPI may be bound together. Args: none.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolProvidersList},
		{Name: "entities_add",
			Description: "Add a tracked entity. Args: search_engine? (google default, youtube), entity_type (domain/page/channel/video), identifier (domain, URL, channel id/handle, or video id), label?, url?, location_id? or country_iso+language_code?.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}},
				"search_engine": map[string]any{"type": "string"},
				"entity_type":   map[string]any{"type": "string"},
				"identifier":    map[string]any{"type": "string"},
				"label":         map[string]any{"type": "string"},
				"url":           map[string]any{"type": "string"},
				"location_id":   map[string]any{"type": "integer"},
				"country_iso":   map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
			}, []string{"entity_type", "identifier"}),
			Handler: a.toolEntitiesAdd},
		{Name: "entities_list",
			Description: "List tracked entities. Args: search_engine? (omitted means all), entity_type?, query? (matches identifier or label), limit? (default 200, max 1000), offset?. When a page returns as many rows as limit, ask again with a higher offset.",
			InputSchema: schemaObject(map[string]any{
				"search_engine": map[string]any{"type": "string"},
				"entity_type":   map[string]any{"type": "string"},
				"query":         map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
				"offset":        map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolEntitiesList},
		{Name: "entities_get",
			Description: "Read one tracked entity. Args: id.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolEntitiesGet},
		{Name: "entities_remove",
			Description: "Remove one tracked entity. Args: id.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolEntitiesRemove},
		{Name: "serp_search",
			Description: "Run a provider SERP search and cache ranked results. A shared result for the same keyword, location, device and depth from the last 24 hours is reused at no charge (cache_hit=true, charged=false). Args: provider? (default binding), search_engine? (google default or youtube), keyword or keyword_id, location_id or country_iso+language_code, depth?, force? (always fetch new data), max_age_hours?. YouTube stores video results only.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}},
				"search_engine": map[string]any{"type": "string"},
				"keyword":       map[string]any{"type": "string"},
				"keyword_id":    map[string]any{"type": "integer"},
				"location_id":   map[string]any{"type": "integer"},
				"country_iso":   map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
				"depth":         map[string]any{"type": "integer"},
				"device":        map[string]any{"type": "string"},
				"force":         map[string]any{"type": "boolean"},
				"max_age_hours": map[string]any{"type": "number"},
			}, nil),
			Handler: a.toolSERPSearch},
		{Name: "keyword_ideas",
			Description: "Find keyword/content ideas. Google calls the selected provider, reusing a shared result for the same seeds from the last 30 days at no charge; YouTube derives ideas from cached or freshly fetched YouTube SERPs. Args: provider? (default binding), search_engine?, seed_keywords or keywords, location_id or country_iso+language_code, limit?, refresh?, force? (always fetch new data), max_age_hours?.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}},
				"search_engine": map[string]any{"type": "string"},
				"seed_keywords": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"keywords":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"location_id":   map[string]any{"type": "integer"},
				"country_iso":   map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
				"refresh":       map[string]any{"type": "boolean"},
				"force":         map[string]any{"type": "boolean"},
				"max_age_hours": map[string]any{"type": "number"},
			}, nil),
			Handler: a.toolKeywordIdeas},
		{Name: "rankings_for_entity",
			Description: "List cached ranking rows for a generic entity. Args: entity_id, provider? (default binding; all for every provider), since?, limit?. For YouTube channel entities, matches cached video results by channel id/handle/title when available.",
			InputSchema: schemaObject(map[string]any{
				"entity_id": map[string]any{"type": "integer"},
				"provider":  map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"since":     map[string]any{"type": "integer"},
				"limit":     map[string]any{"type": "integer"},
			}, []string{"entity_id"}),
			Handler: a.toolRankingsForEntity},
		{Name: "rank_trackers_list",
			Description: "List automatic rank trackers, refresh frequency, and status. Args: keyword_id?.",
			InputSchema: schemaObject(map[string]any{
				"keyword_id": map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolRankTrackersList},
		{Name: "rank_history",
			Description: "Read durable scheduled rank history, including explicit not-found observations. Args: tracker_id, limit?.",
			InputSchema: schemaObject(map[string]any{
				"tracker_id": map[string]any{"type": "integer"},
				"limit":      map[string]any{"type": "integer"},
			}, []string{"tracker_id"}),
			Handler: a.toolRankHistory},
		{Name: "rankings_for_keywords",
			Description: "List cached SERP rankings for multiple keywords in one call. Returns the latest snapshot for each keyword by default, or retained snapshots with history=true. Args: keyword_ids, provider? (default binding; all for every provider), since?, limit?, history?.",
			InputSchema: schemaObject(map[string]any{
				"keyword_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
				"provider":    map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"since":       map[string]any{"type": "integer"},
				"limit":       map[string]any{"type": "integer"},
				"history":     map[string]any{"type": "boolean"},
			}, []string{"keyword_ids"}),
			Handler: a.toolRankingsForKeywords},
		{Name: "content_opportunities",
			Description: "Summarize latest cached SERP snapshots into provider- and locale-specific content opportunities. Missing metrics return an explicit status and no score. Args: provider? (default binding; all for every provider), search_engine? (google default), limit?. YouTube uses video results only.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"search_engine": map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolContentOpportunities},
		{Name: "domains_add",
			Description: "Add a domain (hostname) to track. Host is normalised. Args: host (required), label?, location_id? or country_iso+language_code? to set a default locale.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}},
				"host":          map[string]any{"type": "string"},
				"label":         map[string]any{"type": "string"},
				"location_id":   map[string]any{"type": "integer"},
				"country_iso":   map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
				"search_engine": map[string]any{"type": "string"},
			}, []string{"host"}),
			Handler: a.toolDomainsAdd},
		{Name: "domains_list",
			Description: "List tracked domains in this project scope.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolDomainsList},
		{Name: "domains_get",
			Description: "Read one domain plus its latest metrics snapshot. Args: id, provider? (default binding; all for newest across providers).",
			InputSchema: schemaObject(map[string]any{
				"id":       map[string]any{"type": "integer"},
				"provider": map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
			}, []string{"id"}),
			Handler: a.toolDomainsGet},
		{Name: "domains_remove",
			Description: "Remove a domain from this project, with its trackers. Shared metrics, rankings, pages and backlinks stay in the library for other projects. Args: id.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolDomainsRemove},

		{Name: "keywords_add",
			Description: "Add a keyword to track. Args: text (required), location_id or country_iso+language_code. No implicit default locale is applied.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}},
				"text":          map[string]any{"type": "string"},
				"location_id":   map[string]any{"type": "integer"},
				"country_iso":   map[string]any{"type": "string"},
				"language_iso":  map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
				"search_engine": map[string]any{"type": "string"},
			}, []string{"text"}),
			Handler: a.toolKeywordsAdd},
		{Name: "keywords_list",
			Description: "List keywords in this project scope. Args: provider? (default binding; all for every provider), search_engine? (google, youtube), country_iso? (filter), sort? (text default, volume highest first, difficulty lowest first), limit? (default 200, max 1000), offset?. Rows carry the newest known volume, difficulty and cpc_usd. When a page returns as many rows as limit, ask again with a higher offset.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"search_engine": map[string]any{"type": "string"},
				"country_iso":   map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
				"sort":          map[string]any{"type": "string", "enum": []string{"text", "volume", "difficulty"}},
				"offset":        map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolKeywordsList},
		{Name: "keywords_get",
			Description: "Read one keyword plus its latest metrics snapshot. Args: id, provider? (default binding; all for newest across providers).",
			InputSchema: schemaObject(map[string]any{
				"id":       map[string]any{"type": "integer"},
				"provider": map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
			}, []string{"id"}),
			Handler: a.toolKeywordsGet},
		{Name: "keywords_remove",
			Description: "Remove a keyword from this project, with its trackers. Shared metrics, volume history and SERPs stay in the library for other projects. Args: id.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolKeywordsRemove},

		// ── shared library (v0.8) ───────────────────────────────
		{Name: "keyword_library_search",
			Description: "Search the shared keyword library: every keyword any project in this install has added, researched or seen ranking, with the latest volume, difficulty and CPC. Free; makes no provider call. Projects that turned sharing off only see their own private terms plus shared ones. Args: query?, search_engine?, location_id?, country_iso?, language_code?, min_volume?, max_difficulty?, has_metrics?, not_in_project?, sort? (volume default, difficulty, cpc, last_seen, keyword), limit? (default 50, max 500), offset?.",
			InputSchema: schemaObject(map[string]any{
				"query":          map[string]any{"type": "string"},
				"search_engine":  map[string]any{"type": "string"},
				"location_id":    map[string]any{"type": "integer"},
				"country_iso":    map[string]any{"type": "string"},
				"language_code":  map[string]any{"type": "string"},
				"min_volume":     map[string]any{"type": "integer"},
				"max_difficulty": map[string]any{"type": "integer"},
				"has_metrics":    map[string]any{"type": "boolean"},
				"not_in_project": map[string]any{"type": "boolean"},
				"sort":           map[string]any{"type": "string", "enum": []string{"volume", "difficulty", "cpc", "last_seen", "keyword"}},
				"limit":          map[string]any{"type": "integer"},
				"offset":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolKeywordLibrarySearch},
		{Name: "keywords_add_from_library",
			Description: "Add keywords from the shared library to this project by term id (from keyword_library_search). Free; the project sees the existing metrics at once. Terms already in the project are returned unchanged. Args: term_ids.",
			InputSchema: schemaObject(map[string]any{
				"term_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
			}, []string{"term_ids"}),
			Handler: a.toolKeywordsAddFromLibrary},
		{Name: "domain_library_search",
			Description: "Search the shared domain library: every host any project has tracked, with the latest cached traffic and backlink metrics. Free; makes no provider call. Args: query?, has_metrics?, not_in_project?, sort?, limit?, offset?.",
			InputSchema: schemaObject(map[string]any{
				"query":          map[string]any{"type": "string"},
				"has_metrics":    map[string]any{"type": "boolean"},
				"not_in_project": map[string]any{"type": "boolean"},
				"sort":           map[string]any{"type": "string"},
				"limit":          map[string]any{"type": "integer"},
				"offset":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolDomainLibrarySearch},
		{Name: "spend_summary",
			Description: "This month's SEO provider usage for this project: provider calls it paid for, cache hits it got free, and charged dollars where the provider reports a price. The project that starts a fetch pays; reusing shared data is free. Args: none.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolSpendSummary},
		{Name: "library_settings",
			Description: "Read or change whether this project's new keyword and domain discoveries go to the shared library. Sharing is on by default. Turning it off keeps future discoveries private; data already shared stays shared. Args: share_to_library? (omit to read).",
			InputSchema: schemaObject(map[string]any{
				"share_to_library": map[string]any{"type": "boolean"},
			}, nil),
			Handler: a.toolLibrarySettings},

		// ── read-only views (v0.2) ──────────────────────────────
		{Name: "rankings_for_domain",
			Description: "List a domain's current rankings by default, or daily ranking observations with history=true. Args: domain_id, provider? (default binding; all for every provider), since?, limit?, history?.",
			InputSchema: schemaObject(map[string]any{
				"domain_id": map[string]any{"type": "integer"},
				"provider":  map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"since":     map[string]any{"type": "integer"},
				"limit":     map[string]any{"type": "integer"},
				"history":   map[string]any{"type": "boolean"},
			}, []string{"domain_id"}),
			Handler: a.toolRankingsForDomain},
		{Name: "rankings_for_keyword",
			Description: "List cached SERP rankings for a keyword using the same result shape for Google and YouTube. Returns the latest snapshot by default, or retained snapshots with history=true. Args: keyword_id, provider? (default binding; all for every provider), since?, limit?, history?.",
			InputSchema: schemaObject(map[string]any{
				"keyword_id": map[string]any{"type": "integer"},
				"provider":   map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"since":      map[string]any{"type": "integer"},
				"limit":      map[string]any{"type": "integer"},
				"history":    map[string]any{"type": "boolean"},
			}, []string{"keyword_id"}),
			Handler: a.toolRankingsForKeyword},
		{Name: "backlinks_list",
			Description: "List backlinks pointing at a domain (cached). Args: domain_id, provider? (default binding; all for every provider), lost?, dofollow?, limit?.",
			InputSchema: schemaObject(map[string]any{
				"domain_id": map[string]any{"type": "integer"},
				"provider":  map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"lost":      map[string]any{"type": "boolean"},
				"dofollow":  map[string]any{"type": "boolean"},
				"limit":     map[string]any{"type": "integer"},
			}, []string{"domain_id"}),
			Handler: a.toolBacklinksList},
		{Name: "backlinks_browse",
			Description: "Browse cached backlinks with pagination and search. Args: domain_id, provider? (default binding; all for every provider), status? (all, active, lost), query?, dofollow?, limit?, offset?.",
			InputSchema: schemaObject(map[string]any{
				"domain_id": map[string]any{"type": "integer"},
				"provider":  map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"status":    map[string]any{"type": "string", "enum": []string{"all", "active", "lost"}},
				"query":     map[string]any{"type": "string"},
				"dofollow":  map[string]any{"type": "boolean"},
				"limit":     map[string]any{"type": "integer"},
				"offset":    map[string]any{"type": "integer"},
			}, []string{"domain_id"}),
			Handler: a.toolBacklinksBrowse},
		{Name: "backlink_movement",
			Description: "Summarize cached backlink gains and losses from provider first_seen/last_seen timestamps. No refresh or snapshot is created. Args: domain_id, provider? (default binding; all for every provider), days? (default 90, max 730).",
			InputSchema: schemaObject(map[string]any{
				"domain_id": map[string]any{"type": "integer"},
				"provider":  map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
				"days":      map[string]any{"type": "integer", "minimum": 1, "maximum": 730},
			}, []string{"domain_id"}),
			Handler: a.toolBacklinkMovement},
		{Name: "keyword_volume_history",
			Description: "Monthly search-volume series for a keyword (cached). Args: keyword_id, provider? (default binding; all for every provider).",
			InputSchema: schemaObject(map[string]any{
				"keyword_id": map[string]any{"type": "integer"},
				"provider":   map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi", "all"}},
			}, []string{"keyword_id"}),
			Handler: a.toolKeywordVolumeHistory},
		{Name: "locations_list",
			Description: "List active SEO provider locations. Args: provider? (default binding; all for every provider), search_engine?, country_iso?, language_code?, q?, limit?. Sync locations from the UI/HTTP route first.",
			InputSchema: schemaObject(map[string]any{
				"provider":      map[string]any{"type": "string"},
				"search_engine": map[string]any{"type": "string"},
				"country_iso":   map[string]any{"type": "string"},
				"language_code": map[string]any{"type": "string"},
				"language_iso":  map[string]any{"type": "string"},
				"q":             map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolLocationsList},
	}
}

// ─── Models ──────────────────────────────────────────────────────

type Domain struct {
	ID                int64  `json:"id"`
	ProjectID         string `json:"project_id"`
	HostID            int64  `json:"host_id"`
	Host              string `json:"host"`
	Label             string `json:"label,omitempty"`
	DefaultLocationID *int64 `json:"default_location_id,omitempty"`
	CreatedAt         string `json:"created_at"`
	// privateScope is the project id when the project keeps its discoveries
	// out of the shared library; providers stamp it on new terms and hosts.
	privateScope string
}

type Keyword struct {
	ID           int64  `json:"id"`
	ProjectID    string `json:"project_id"`
	TermID       int64  `json:"term_id"`
	SearchEngine string `json:"search_engine"`
	Text         string `json:"text"`
	LocationID   int64  `json:"location_id"`
	CountryISO   string `json:"country_iso"`
	LanguageISO  string `json:"language_iso"`
	CreatedAt    string `json:"created_at"`
	// Newest shared metrics, filled in by keywords_list only.
	Volume           *int64   `json:"volume,omitempty"`
	Difficulty       *int64   `json:"difficulty,omitempty"`
	CPCUSD           *float64 `json:"cpc_usd,omitempty"`
	MetricsFetchedAt *int64   `json:"metrics_fetched_at,omitempty"`
}

type SEOLocation struct {
	ID           int64   `json:"id"`
	Provider     string  `json:"provider"`
	SearchEngine string  `json:"search_engine"`
	LocationCode *int64  `json:"location_code,omitempty"`
	LocationName string  `json:"location_name"`
	CountryISO   *string `json:"country_iso,omitempty"`
	LanguageCode string  `json:"language_code"`
	LanguageName string  `json:"language_name,omitempty"`
	IsActive     int64   `json:"is_active"`
	SyncedAt     *int64  `json:"synced_at,omitempty"`
	CreatedAt    string  `json:"created_at"`
}

type DomainMetrics struct {
	ID                    int64    `json:"id"`
	DomainID              int64    `json:"domain_id"`
	LocationID            int64    `json:"location_id"`
	Provider              string   `json:"provider"`
	TS                    int64    `json:"ts"`
	CountryISO            *string  `json:"country_iso,omitempty"`
	AuthorityScore        *int64   `json:"authority_score,omitempty"`
	SpamScore             *float64 `json:"spam_score,omitempty"`
	OrganicTraffic        *int64   `json:"organic_traffic,omitempty"`
	OrganicKeywords       *int64   `json:"organic_keywords,omitempty"`
	PaidTraffic           *int64   `json:"paid_traffic,omitempty"`
	PaidKeywords          *int64   `json:"paid_keywords,omitempty"`
	BacklinksCount        *int64   `json:"backlinks_count,omitempty"`
	ReferringDomainsCount *int64   `json:"referring_domains_count,omitempty"`
}

type KeywordMetrics struct {
	ID           int64    `json:"id"`
	KeywordID    int64    `json:"keyword_id"`
	LocationID   int64    `json:"location_id"`
	Provider     string   `json:"provider"`
	TS           int64    `json:"ts"`
	Volume       *int64   `json:"volume,omitempty"`
	Difficulty   *int64   `json:"difficulty,omitempty"`
	CPCUSD       *float64 `json:"cpc_usd,omitempty"`
	Clicks       *int64   `json:"clicks,omitempty"`
	OrganicCTR   *float64 `json:"organic_ctr,omitempty"`
	IntentJSON   string   `json:"intent_json"`
	SerpFeatJSON string   `json:"serp_features_json"`
}

type SearchEngineDef struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Default      bool     `json:"default,omitempty"`
	EntityTypes  []string `json:"entity_types"`
	Capabilities []string `json:"capabilities"`
}

type SearchEntity struct {
	ID                int64  `json:"id"`
	ProjectID         string `json:"project_id"`
	SearchEngine      string `json:"search_engine"`
	EntityType        string `json:"entity_type"`
	Identifier        string `json:"identifier"`
	Label             string `json:"label,omitempty"`
	URL               string `json:"url,omitempty"`
	DefaultLocationID *int64 `json:"default_location_id,omitempty"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

type SearchRanking struct {
	ID                int64  `json:"id"`
	SnapshotID        int64  `json:"snapshot_id"`
	EntityID          *int64 `json:"entity_id,omitempty"`
	SearchEngine      string `json:"search_engine"`
	KeywordID         *int64 `json:"keyword_id,omitempty"`
	KeywordText       string `json:"keyword_text"`
	LocationID        *int64 `json:"location_id,omitempty"`
	Provider          string `json:"provider"`
	TS                int64  `json:"ts"`
	Rank              *int64 `json:"rank,omitempty"`
	ResultType        string `json:"result_type,omitempty"`
	Title             string `json:"title,omitempty"`
	URL               string `json:"url,omitempty"`
	Identifier        string `json:"identifier,omitempty"`
	ChannelIdentifier string `json:"channel_identifier,omitempty"`
	ChannelTitle      string `json:"channel_title,omitempty"`
	Snippet           string `json:"snippet,omitempty"`
	PublishedAt       string `json:"published_at,omitempty"`
}

type keywordIdea struct {
	Keyword          string   `json:"keyword"`
	SourceKeyword    string   `json:"source_keyword"`
	OpportunityScore int64    `json:"opportunity_score"`
	Reason           string   `json:"reason"`
	ExampleTitles    []string `json:"example_titles"`
	TopChannels      []string `json:"top_channels"`
}

// ─── Scope ───────────────────────────────────────────────────────

func projectScope(ctxs ...*sdk.AppCtx) string {
	if len(ctxs) > 0 && ctxs[0] != nil {
		if pid := strings.TrimSpace(ctxs[0].CurrentProject()); pid != "" {
			return pid
		}
	}
	return strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")) // '' = global
}

func projectScopeFromArgs(ctx *sdk.AppCtx, args map[string]any) string {
	if args != nil {
		if pid := strings.TrimSpace(strArg(args, "_project_id", "")); pid != "" {
			return pid
		}
	}
	return projectScope(ctx)
}

// ─── Normalisation ───────────────────────────────────────────────

// normaliseHost takes user input (may include scheme, www., path,
// trailing slash, mixed case) and returns the canonical hostname.
// "https://Www.Nike.com/running-shoes/" → "nike.com"
// "blog.nike.com" → "blog.nike.com"
// Returns "" if the input doesn't yield a usable host.
func normaliseHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Add scheme so url.Parse extracts host even when user typed bare host.
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	// Drop port.
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	// Drop leading 'www.' so 'www.nike.com' and 'nike.com' collapse to one row.
	host = strings.TrimPrefix(host, "www.")
	return host
}

// normaliseKeyword trims whitespace and lowercases.
func normaliseKeyword(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ─── DB helpers ──────────────────────────────────────────────────

func scanLocation(s interface{ Scan(...any) error }) (*SEOLocation, error) {
	var l SEOLocation
	var code sql.NullInt64
	var country sql.NullString
	var synced sql.NullInt64
	err := s.Scan(&l.ID, &l.Provider, &l.SearchEngine, &code, &l.LocationName,
		&country, &l.LanguageCode, &l.LanguageName, &l.IsActive, &synced, &l.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if code.Valid {
		l.LocationCode = &code.Int64
	}
	if country.Valid {
		l.CountryISO = &country.String
	}
	if synced.Valid {
		l.SyncedAt = &synced.Int64
	}
	return &l, nil
}

const locationSelectCols = `id, provider, search_engine, location_code, location_name,
       country_iso, language_code, language_name, is_active, synced_at, created_at`

func getLocation(db *sql.DB, id int64) (*SEOLocation, error) {
	if id == 0 {
		return nil, invalidInputf("location_id required")
	}
	l, err := scanLocation(db.QueryRow(
		`SELECT `+locationSelectCols+` FROM seo_locations WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, notFoundf("location %d not found; sync provider locations first", id)
	}
	if l.IsActive == 0 {
		return nil, fmt.Errorf("location %d is inactive", id)
	}
	return l, nil
}

func resolveLocationFromArgs(db *sql.DB, args map[string]any, defaultID *int64) (*SEOLocation, error) {
	rawEngine := strings.TrimSpace(strArg(args, "search_engine", ""))
	requestedEngine, err := normalizeSearchEngine(rawEngine)
	if err != nil {
		return nil, err
	}
	requestedProvider := strings.ToLower(strings.TrimSpace(strArg(args, "provider", "")))
	validate := func(loc *SEOLocation, err error) (*SEOLocation, error) {
		if err != nil || loc == nil {
			return loc, err
		}
		if rawEngine != "" && loc.SearchEngine != requestedEngine {
			return nil, &requestValidationError{Message: fmt.Sprintf("location %d belongs to search_engine %s, not %s", loc.ID, loc.SearchEngine, requestedEngine)}
		}
		if requestedProvider != "" && loc.Provider != requestedProvider {
			mapped, mapErr := equivalentProviderLocation(db, loc, requestedProvider)
			if mapErr != nil {
				return nil, mapErr
			}
			return mapped, nil
		}
		return loc, nil
	}
	if id := toInt64(args["location_id"]); id != 0 {
		return validate(getLocation(db, id))
	}
	if defaultID != nil && *defaultID != 0 {
		return validate(getLocation(db, *defaultID))
	}
	country := strings.ToUpper(strings.TrimSpace(strArg(args, "country_iso", "")))
	lang := strings.ToLower(strings.TrimSpace(strArg(args, "language_code", strArg(args, "language_iso", ""))))
	if country == "" || lang == "" {
		return nil, invalidInputf("location_id or country_iso + language_code are required; sync provider locations first")
	}
	if requestedProvider == "" {
		requestedProvider = "dataforseo"
	}
	l, err := scanLocation(db.QueryRow(
		`SELECT `+locationSelectCols+`
		   FROM seo_locations
		  WHERE provider = ? AND search_engine = ? AND country_iso = ?
		    AND language_code = ? AND is_active = 1
		  ORDER BY CASE WHEN location_name = country_iso THEN 0 ELSE 1 END, location_name
		  LIMIT 1`,
		requestedProvider, requestedEngine, country, lang))
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, fmt.Errorf("no active %s/%s location for %s/%s; sync locations before creating or refreshing SEO data", requestedProvider, requestedEngine, country, lang)
	}
	return l, nil
}

func equivalentProviderLocation(db *sql.DB, source *SEOLocation, provider string) (*SEOLocation, error) {
	if source == nil {
		return nil, invalidInputf("source location required")
	}
	var country any
	if source.CountryISO != nil && *source.CountryISO != "" {
		country = strings.ToUpper(*source.CountryISO)
	}
	loc, err := scanLocation(db.QueryRow(
		`SELECT `+locationSelectCols+` FROM seo_locations
		  WHERE provider = ? AND search_engine = ? AND language_code = ? AND is_active = 1
		    AND ((location_code = ? AND ? IS NOT NULL) OR (country_iso = ? AND ? IS NOT NULL))
		  ORDER BY CASE WHEN location_code = ? THEN 0 ELSE 1 END, id
		  LIMIT 1`,
		provider, source.SearchEngine, source.LanguageCode,
		source.LocationCode, source.LocationCode, country, country, source.LocationCode))
	if err != nil {
		return nil, err
	}
	if loc == nil {
		return nil, fmt.Errorf("no %s equivalent for location %d (%s/%s); sync %s locations first",
			provider, source.ID, source.SearchEngine, source.LanguageCode, provider)
	}
	return loc, nil
}

func listLocations(db *sql.DB, args map[string]any) ([]SEOLocation, error) {
	provider := strings.ToLower(strings.TrimSpace(strArg(args, "provider", "")))
	searchEngine := strings.ToLower(strings.TrimSpace(strArg(args, "search_engine", "")))
	country := strings.ToUpper(strings.TrimSpace(strArg(args, "country_iso", "")))
	lang := strings.ToLower(strings.TrimSpace(strArg(args, "language_code", strArg(args, "language_iso", ""))))
	q := strings.ToLower(strings.TrimSpace(strArg(args, "q", "")))
	limit, offset := listPage(args)
	sqlText := `SELECT ` + locationSelectCols + ` FROM seo_locations WHERE is_active = 1`
	qargs := []any{}
	if provider != "" {
		sqlText += ` AND provider = ?`
		qargs = append(qargs, provider)
	}
	if searchEngine != "" {
		sqlText += ` AND search_engine = ?`
		qargs = append(qargs, searchEngine)
	}
	if country != "" {
		sqlText += ` AND country_iso = ?`
		qargs = append(qargs, country)
	}
	if lang != "" {
		sqlText += ` AND language_code = ?`
		qargs = append(qargs, lang)
	}
	if q != "" {
		sqlText += ` AND (lower(location_name) LIKE ? OR lower(language_name) LIKE ? OR lower(language_code) LIKE ?)`
		like := "%" + q + "%"
		qargs = append(qargs, like, like, like)
	}
	sqlText += ` ORDER BY provider, search_engine, location_name, language_code, id LIMIT ? OFFSET ?`
	qargs = append(qargs, limit, offset)
	rows, err := db.Query(sqlText, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SEOLocation{}
	for rows.Next() {
		l, err := scanLocation(rows)
		if err != nil {
			return nil, err
		}
		if l != nil {
			out = append(out, *l)
		}
	}
	return out, rows.Err()
}

func getDomain(db *sql.DB, pid string, id int64) (*Domain, error) {
	var d Domain
	var defaultLoc sql.NullInt64
	err := db.QueryRow(
		`SELECT id, project_id, COALESCE(host_id, 0), host, label, default_location_id, created_at
		   FROM domains WHERE id = ? AND project_id = ?`, id, pid,
	).Scan(&d.ID, &d.ProjectID, &d.HostID, &d.Host, &d.Label, &defaultLoc, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("domain %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	if defaultLoc.Valid {
		d.DefaultLocationID = &defaultLoc.Int64
	}
	return &d, nil
}

func listDomains(db *sql.DB, pid string) ([]Domain, error) {
	rows, err := db.Query(
		`SELECT id, project_id, COALESCE(host_id, 0), host, label, default_location_id, created_at
		   FROM domains WHERE project_id = ? ORDER BY host`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Domain{}
	for rows.Next() {
		var d Domain
		var defaultLoc sql.NullInt64
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.HostID, &d.Host, &d.Label, &defaultLoc, &d.CreatedAt); err != nil {
			return nil, err
		}
		if defaultLoc.Valid {
			d.DefaultLocationID = &defaultLoc.Int64
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// latestDomainMetrics returns the most recent shared domain_metrics row for a
// host, optionally scoped to one provider. DomainID is filled in with the
// caller's project domain id. Nil + no error if there are none.
func latestDomainMetrics(db *sql.DB, d *Domain, provider string) (*DomainMetrics, error) {
	query := `SELECT id, ?, location_id, provider, ts, country_iso,
		        authority_score, spam_score, organic_traffic,
		        organic_keywords, paid_traffic, paid_keywords,
		        backlinks_count, referring_domains_count
		   FROM domain_metrics WHERE host_id = ?`
	args := []any{d.ID, d.HostID}
	if provider != "" {
		query += ` AND provider = ?`
		args = append(args, strings.ToLower(provider))
	}
	query += ` ORDER BY ts DESC LIMIT 1`
	row := db.QueryRow(query, args...)
	var m DomainMetrics
	err := row.Scan(&m.ID, &m.DomainID, &m.LocationID, &m.Provider, &m.TS, &m.CountryISO,
		&m.AuthorityScore, &m.SpamScore, &m.OrganicTraffic,
		&m.OrganicKeywords, &m.PaidTraffic, &m.PaidKeywords,
		&m.BacklinksCount, &m.ReferringDomainsCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func getKeyword(db *sql.DB, pid string, id int64) (*Keyword, error) {
	var k Keyword
	err := db.QueryRow(
		`SELECT k.id, k.project_id, COALESCE(k.term_id, 0), COALESCE(NULLIF(l.search_engine, ''), NULLIF(k.search_engine, ''), 'google') AS search_engine,
		        k.text, k.location_id, k.country_iso, k.language_iso, k.created_at
		   FROM keywords k
		   LEFT JOIN seo_locations l ON l.id = k.location_id
		  WHERE k.id = ? AND k.project_id = ?`, id, pid,
	).Scan(&k.ID, &k.ProjectID, &k.TermID, &k.SearchEngine, &k.Text, &k.LocationID, &k.CountryISO, &k.LanguageISO, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("keyword %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func listKeywords(db *sql.DB, pid, countryISO string, limit int) ([]Keyword, error) {
	return listKeywordsWithSearchEngine(db, pid, "", "", countryISO, limit)
}

func listKeywordsWithSearchEngine(db *sql.DB, pid, provider, searchEngine, countryISO string, limit int) ([]Keyword, error) {
	return listKeywordsPage(db, pid, provider, searchEngine, countryISO, limit, 0)
}

const (
	defaultListLimit = 200
	maxListLimit     = 1000
)

// listPage clamps a requested page. A limit above the maximum returns the
// maximum, never the smaller default.
func listPage(args map[string]any) (int, int) {
	return clampListLimit(int(toInt64(args["limit"]))), max(0, int(toInt64(args["offset"])))
}

func clampListLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	return min(limit, maxListLimit)
}

func listKeywordsPage(db *sql.DB, pid, provider, searchEngine, countryISO string, limit, offset int, sortBy ...string) ([]Keyword, error) {
	limit = clampListLimit(limit)
	sqlText := `SELECT k.id, k.project_id, COALESCE(k.term_id, 0), COALESCE(NULLIF(l.search_engine, ''), NULLIF(k.search_engine, ''), 'google') AS search_engine,
	                   k.text, k.location_id, k.country_iso, k.language_iso, k.created_at,
	                   t.volume, t.difficulty, t.cpc_usd, t.metrics_fetched_at
	              FROM keywords k
	              LEFT JOIN seo_terms t ON t.id = k.term_id
	              LEFT JOIN seo_locations l ON l.id = k.location_id
	             WHERE k.project_id = ?`
	qargs := []any{pid}
	if searchEngine != "" {
		sqlText += ` AND COALESCE(NULLIF(l.search_engine, ''), NULLIF(k.search_engine, ''), 'google') = ?`
		qargs = append(qargs, searchEngine)
	}
	if provider != "" {
		sqlText += ` AND l.provider = ?`
		qargs = append(qargs, strings.ToLower(provider))
	}
	if countryISO != "" {
		sqlText += ` AND k.country_iso = ?`
		qargs = append(qargs, strings.ToUpper(countryISO))
	}
	order := ""
	if len(sortBy) > 0 {
		switch sortBy[0] {
		case "", "text":
		case "volume":
			order = `t.volume IS NULL, t.volume DESC, `
		case "difficulty":
			order = `t.difficulty IS NULL, t.difficulty ASC, `
		default:
			return nil, invalidInputf("sort must be text, volume, or difficulty")
		}
	}
	sqlText += ` ORDER BY ` + order + `k.text, k.id LIMIT ? OFFSET ?`
	qargs = append(qargs, limit, offset)
	rows, err := db.Query(sqlText, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Keyword{}
	for rows.Next() {
		var k Keyword
		if err := rows.Scan(&k.ID, &k.ProjectID, &k.TermID, &k.SearchEngine, &k.Text, &k.LocationID, &k.CountryISO, &k.LanguageISO, &k.CreatedAt,
			&k.Volume, &k.Difficulty, &k.CPCUSD, &k.MetricsFetchedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// latestKeywordMetrics returns the newest shared metrics for a keyword's term.
// Each field comes from the newest row that has it, so a later partial or
// empty provider answer does not hide values the project already has. The
// row id and time are those of the newest row holding any metric. KeywordID
// is filled in with the caller's project keyword id.
func latestKeywordMetrics(db *sql.DB, k *Keyword, provider string) (*KeywordMetrics, error) {
	query := `SELECT id, ?, location_id, provider, ts, volume, difficulty,
		        cpc_usd, clicks, organic_ctr, intent_json, serp_features_json
		   FROM keyword_metrics WHERE term_id = ?`
	args := []any{k.ID, k.TermID}
	if provider != "" {
		query += ` AND provider = ?`
		args = append(args, strings.ToLower(provider))
	}
	query += ` ORDER BY (volume IS NULL AND difficulty IS NULL AND cpc_usd IS NULL), ts DESC, id DESC`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var latest *KeywordMetrics
	for rows.Next() {
		var m KeywordMetrics
		if err := rows.Scan(&m.ID, &m.KeywordID, &m.LocationID, &m.Provider, &m.TS,
			&m.Volume, &m.Difficulty, &m.CPCUSD, &m.Clicks, &m.OrganicCTR,
			&m.IntentJSON, &m.SerpFeatJSON); err != nil {
			return nil, err
		}
		if latest == nil {
			latest = &m
			continue
		}
		latest.Volume = firstInt64Ptr(latest.Volume, m.Volume)
		latest.Difficulty = firstInt64Ptr(latest.Difficulty, m.Difficulty)
		latest.CPCUSD = firstFloat64Ptr(latest.CPCUSD, m.CPCUSD)
		latest.Clicks = firstInt64Ptr(latest.Clicks, m.Clicks)
		latest.OrganicCTR = firstFloat64Ptr(latest.OrganicCTR, m.OrganicCTR)
	}
	return latest, rows.Err()
}

func (a *App) toolDomainsAdd(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	host := normaliseHost(strArg(args, "host", ""))
	if host == "" {
		return nil, invalidInputf("host required (e.g. 'nike.com' or 'https://www.nike.com')")
	}
	label := strings.TrimSpace(strArg(args, "label", ""))
	pid := projectScopeFromArgs(ctx, args)
	db := ctx.AppDB()
	var locID any
	if hasLocationArgs(args) {
		locArgs, err := locationArgsWithDefaultProvider(ctx, args)
		if err != nil {
			return nil, err
		}
		loc, err := resolveLocationFromArgs(db, locArgs, nil)
		if err != nil {
			return nil, err
		}
		locID = loc.ID
	}
	id, err := upsertDomainRecord(db, pid, host, label, locID)
	if err != nil {
		return nil, err
	}
	return getDomain(db, pid, id)
}

func upsertDomainRecord(db *sql.DB, pid, host, label string, locID any) (int64, error) {
	hostID, err := upsertHost(db, host, privateScopeFor(db, pid))
	if err != nil {
		return 0, err
	}
	_, err = db.Exec(
		`INSERT INTO domains (project_id, host, label, default_location_id, host_id) VALUES (?, ?, ?, ?, ?)
		   ON CONFLICT(project_id, host) DO UPDATE SET
		     label = CASE WHEN excluded.label != '' THEN excluded.label ELSE domains.label END,
		     default_location_id = COALESCE(excluded.default_location_id, domains.default_location_id),
		     host_id = excluded.host_id`,
		pid, host, label, locID, hostID)
	if err != nil {
		return 0, fmt.Errorf("insert domain: %w", err)
	}
	var id int64
	if err := db.QueryRow(
		`SELECT id FROM domains WHERE project_id = ? AND host = ?`,
		pid, host).Scan(&id); err != nil {
		return 0, fmt.Errorf("read domain after insert: %w", err)
	}
	return id, nil
}

func (a *App) toolDomainsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return listDomains(ctx.AppDB(), projectScopeFromArgs(ctx, args))
}

func (a *App) toolDomainsGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	d, err := getDomain(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	m, err := latestDomainMetrics(ctx.AppDB(), d, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"domain": d, "metrics": m}, nil
}

func (a *App) toolDomainsRemove(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	pid := projectScopeFromArgs(ctx, args)
	if _, err := getDomain(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	if _, err := ctx.AppDB().Exec(`DELETE FROM domains WHERE id = ? AND project_id = ?`, id, pid); err != nil {
		return nil, err
	}
	return map[string]any{"removed": id}, nil
}

func (a *App) toolKeywordsAdd(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	text := normaliseKeyword(strArg(args, "text", ""))
	if text == "" {
		return nil, invalidInputf("text required")
	}
	pid := projectScopeFromArgs(ctx, args)
	db := ctx.AppDB()
	locArgs, err := locationArgsWithDefaultProvider(ctx, args)
	if err != nil {
		return nil, err
	}
	loc, err := resolveLocationFromArgs(db, locArgs, nil)
	if err != nil {
		return nil, err
	}
	country := ""
	if loc.CountryISO != nil {
		country = strings.ToUpper(*loc.CountryISO)
	}
	if country == "" {
		return nil, invalidInputf("location %d has no country_iso; choose a country-scoped location for keyword metrics", loc.ID)
	}
	lang := strings.ToLower(loc.LanguageCode)
	id, err := insertKeywordRecord(db, pid, loc.SearchEngine, text, loc.ID, country, lang)
	if err != nil {
		return nil, err
	}
	return getKeyword(db, pid, id)
}

func insertKeywordRecord(db *sql.DB, pid, searchEngine, text string, locID int64, country, lang string) (int64, error) {
	termID, err := upsertTerm(db, searchEngine, text, locID, country, lang, "manual", privateScopeFor(db, pid))
	if err != nil {
		return 0, err
	}
	_, err = db.Exec(
		`INSERT INTO keywords (project_id, search_engine, text, location_id, country_iso, language_iso, term_id)
		   VALUES (?, ?, ?, ?, ?, ?, ?)
		   ON CONFLICT(project_id, text, location_id) DO UPDATE SET term_id = excluded.term_id`,
		pid, searchEngine, text, locID, country, lang, termID)
	if err != nil {
		return 0, fmt.Errorf("insert keyword: %w", err)
	}
	var id int64
	if err := db.QueryRow(
		`SELECT id FROM keywords
		   WHERE project_id = ? AND text = ? AND location_id = ?`,
		pid, text, locID).Scan(&id); err != nil {
		return 0, fmt.Errorf("read keyword after insert: %w", err)
	}
	return id, nil
}

func (a *App) toolKeywordsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	limit, offset := listPage(args)
	searchEngine := ""
	if raw := strings.TrimSpace(strArg(args, "search_engine", "")); raw != "" {
		var err error
		searchEngine, err = normalizeSearchEngine(raw)
		if err != nil {
			return nil, err
		}
	}
	country := strArg(args, "country_iso", "")
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	return listKeywordsPage(ctx.AppDB(), projectScopeFromArgs(ctx, args), provider, searchEngine, country, limit, offset,
		strings.ToLower(strings.TrimSpace(strArg(args, "sort", ""))))
}

func (a *App) toolKeywordsGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	k, err := getKeyword(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	m, err := latestKeywordMetrics(ctx.AppDB(), k, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"keyword": k, "metrics": m}, nil
}

func (a *App) toolKeywordsRemove(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	pid := projectScopeFromArgs(ctx, args)
	if _, err := getKeyword(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	if _, err := ctx.AppDB().Exec(`DELETE FROM keywords WHERE id = ? AND project_id = ?`, id, pid); err != nil {
		return nil, err
	}
	return map[string]any{"removed": id}, nil
}

// ─── Read-only tool handlers (v0.2) ─────────────────────────────

type Ranking struct {
	ID               int64  `json:"id"`
	DomainID         int64  `json:"domain_id"`
	KeywordID        int64  `json:"keyword_id"`
	KeywordText      string `json:"keyword_text"`
	LocationID       int64  `json:"location_id"`
	Provider         string `json:"provider"`
	TS               int64  `json:"ts"`
	ObservedDate     string `json:"observed_date,omitempty"`
	Rank             *int64 `json:"rank,omitempty"`
	RankURL          string `json:"rank_url,omitempty"`
	Device           string `json:"device"`
	SerpFeaturesJSON string `json:"serp_features_json"`
}

type Backlink struct {
	ID              int64  `json:"id"`
	DomainID        int64  `json:"domain_id"`
	Provider        string `json:"provider"`
	SourceURL       string `json:"source_url"`
	DestURL         string `json:"dest_url"`
	Anchor          string `json:"anchor"`
	IsDofollow      *int64 `json:"is_dofollow,omitempty"`
	IsNofollow      *int64 `json:"is_nofollow,omitempty"`
	IsUGC           *int64 `json:"is_ugc,omitempty"`
	IsSponsored     *int64 `json:"is_sponsored,omitempty"`
	SourceAuthority *int64 `json:"source_authority,omitempty"`
	FirstSeen       *int64 `json:"first_seen,omitempty"`
	LastSeen        *int64 `json:"last_seen,omitempty"`
	IsLost          int64  `json:"is_lost"`
}

type BacklinkPage struct {
	Rows     []Backlink `json:"rows"`
	Total    int64      `json:"total"`
	Limit    int        `json:"limit"`
	Offset   int        `json:"offset"`
	Status   string     `json:"status"`
	Provider string     `json:"provider"`
	Query    string     `json:"query,omitempty"`
}

type BacklinkMovementPoint struct {
	Date   string `json:"date"`
	Gained int64  `json:"gained"`
	Lost   int64  `json:"lost"`
}

type BacklinkMovement struct {
	DomainID       int64                   `json:"domain_id"`
	Provider       string                  `json:"provider"`
	Days           int                     `json:"days"`
	FromDate       string                  `json:"from_date"`
	ToDate         string                  `json:"to_date"`
	ActiveLinks    int64                   `json:"active_links"`
	LostLinks      int64                   `json:"lost_links"`
	GainedInRange  int64                   `json:"gained_in_range"`
	LostInRange    int64                   `json:"lost_in_range"`
	NetChange      int64                   `json:"net_change"`
	KnownFirstSeen int64                   `json:"known_first_seen"`
	KnownLostDate  int64                   `json:"known_lost_date"`
	Points         []BacklinkMovementPoint `json:"points"`
	DataBasis      string                  `json:"data_basis"`
}

type VolumeHistoryRow struct {
	Provider   string `json:"provider"`
	LocationID int64  `json:"location_id"`
	Year       int    `json:"year"`
	Month      int    `json:"month"`
	Volume     int64  `json:"volume"`
}

func (a *App) toolRankingsForDomain(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["domain_id"])
	if id == 0 {
		return nil, invalidInputf("domain_id required")
	}
	d, err := getDomain(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	since := toInt64(args["since"])
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	var rows *sql.Rows
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if boolArg(args, "history", false) {
		query := `SELECT r.id, ?, k.id, k.text, r.location_id, r.provider, r.ts, r.observed_date,
			        r.rank, r.rank_url, r.device, r.serp_features_json
			   FROM rankings r
			   JOIN keywords k ON k.project_id = ? AND k.term_id = r.term_id
			   WHERE r.host_id = ? AND r.ts >= ?`
		qargs := []any{d.ID, d.ProjectID, d.HostID, since}
		if provider != "" {
			query += ` AND r.provider = ?`
			qargs = append(qargs, provider)
		}
		query += ` ORDER BY r.ts DESC, r.rank ASC LIMIT ?`
		qargs = append(qargs, limit)
		rows, err = ctx.AppDB().Query(query, qargs...)
	} else {
		return currentRankingsForDomainProvider(ctx.AppDB(), d, since, limit, provider)
	}
	if err != nil {
		return nil, err
	}
	return scanRankings(rows)
}

func currentRankingsForDomain(db *sql.DB, d *Domain, since int64, limit int) ([]Ranking, error) {
	return currentRankingsForDomainProvider(db, d, since, limit, "")
}

// currentRankingsForDomainProvider reads the host's latest shared ranking
// observation, limited to keywords the project follows (ranked keywords are
// added to the project when it refreshes the domain).
func currentRankingsForDomainProvider(db *sql.DB, d *Domain, since int64, limit int, provider string) ([]Ranking, error) {
	providerFilter := ""
	args := []any{d.HostID, since}
	if provider != "" {
		providerFilter = ` AND provider = ?`
		args = append(args, provider)
	}
	args = append(args, d.ID, d.ProjectID, limit)
	rows, err := db.Query(
		`WITH latest_observations AS (
			    SELECT host_id, location_id, provider, device, MAX(observed_date) AS observed_date
			      FROM ranking_observations
			     WHERE host_id = ? AND ts >= ?`+providerFilter+`
			     GROUP BY host_id, location_id, provider, device
			  )
			  SELECT r.id, ?, k.id, k.text, r.location_id, r.provider, r.ts, r.observed_date,
			         r.rank, r.rank_url, r.device, r.serp_features_json
			    FROM rankings r
			    JOIN keywords k ON k.project_id = ? AND k.term_id = r.term_id
			    JOIN latest_observations latest
			      ON latest.host_id = r.host_id
			     AND latest.location_id = r.location_id
			     AND latest.provider = r.provider
			     AND latest.device = r.device
			     AND latest.observed_date = r.observed_date
			   ORDER BY r.ts DESC, r.rank ASC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	return scanRankings(rows)
}

func (a *App) toolRankingsForKeyword(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["keyword_id"])
	if id == 0 {
		return nil, invalidInputf("keyword_id required")
	}
	pid := projectScopeFromArgs(ctx, args)
	if _, err := getKeyword(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	since := toInt64(args["since"])
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	return searchRankingsForKeywordsProvider(ctx.AppDB(), pid, []int64{id}, since, limit, boolArg(args, "history", false), provider)
}

func (a *App) toolRankingsForKeywords(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	ids := int64SliceArg(args, "keyword_ids")
	if len(ids) == 0 {
		return nil, invalidInputf("keyword_ids required")
	}
	if len(ids) > 200 {
		return nil, invalidInputf("keyword_ids supports at most 200 ids per call")
	}
	pid := projectScopeFromArgs(ctx, args)
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 2000 {
		limit = 1000
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	return searchRankingsForKeywordsProvider(ctx.AppDB(), pid, ids, toInt64(args["since"]), limit, boolArg(args, "history", false), provider)
}

func searchRankingsForKeywords(db *sql.DB, pid string, keywordIDs []int64, since int64, limit int, history bool) ([]SearchRanking, error) {
	return searchRankingsForKeywordsProvider(db, pid, keywordIDs, since, limit, history, "")
}

func searchRankingsForKeywordsProvider(db *sql.DB, pid string, keywordIDs []int64, since int64, limit int, history bool, provider string) ([]SearchRanking, error) {
	if len(keywordIDs) == 0 {
		return []SearchRanking{}, nil
	}
	ids := make([]any, 0, len(keywordIDs))
	for _, id := range keywordIDs {
		ids = append(ids, id)
	}
	args := []any{pid}
	args = append(args, ids...)
	args = append(args, since)
	providerFilter := ""
	if provider = strings.ToLower(strings.TrimSpace(provider)); provider != "" {
		providerFilter = " AND s.provider = ?"
		args = append(args, provider)
	}
	latestFilter := ""
	if !history {
		latestFilter = " AND snapshot_rank = 1"
	}
	q := `WITH matched_snapshots AS (
		SELECT k.id AS resolved_keyword_id, s.id AS snapshot_id, s.search_engine, s.keyword_text,
		       s.location_id, s.provider, s.ts,
		       ROW_NUMBER() OVER (PARTITION BY k.id, s.provider, s.location_id ORDER BY s.ts DESC, s.id DESC) AS snapshot_rank
		  FROM keywords k
		  JOIN search_serp_snapshots s ON s.term_id = k.term_id
		 WHERE k.project_id = ? AND k.id IN (` + placeholders(len(keywordIDs)) + `) AND s.ts >= ?` + providerFilter + `
	), selected_snapshots AS (
		SELECT * FROM matched_snapshots WHERE 1 = 1` + latestFilter + `
	)
	SELECT r.id, r.snapshot_id, e.id, s.search_engine, s.resolved_keyword_id, s.keyword_text,
	       s.location_id, s.provider, s.ts, r.rank, r.result_type, r.title, r.url,
	       r.identifier, r.channel_identifier, r.channel_title, r.snippet, r.published_at
	  FROM selected_snapshots s
	  JOIN search_serp_results r ON r.snapshot_id = s.snapshot_id
	  LEFT JOIN search_entities e ON e.project_id = ? AND e.search_engine = s.search_engine
	       AND e.entity_type = r.entity_type AND e.identifier = r.identifier AND r.entity_type <> ''
	 WHERE s.search_engine != 'youtube' OR r.result_type = 'video'
	 ORDER BY s.ts DESC, s.resolved_keyword_id, r.rank ASC
	 LIMIT ?`
	args = append(args, pid, limit)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	out, err := scanSearchRankings(rows)
	if err != nil {
		return nil, err
	}
	found := map[int64]bool{}
	for _, row := range out {
		if row.KeywordID != nil {
			found[*row.KeywordID] = true
		}
	}
	missing := make([]int64, 0, len(keywordIDs))
	for _, id := range keywordIDs {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 || len(out) >= limit {
		return out, nil
	}
	fallback, err := legacyGoogleRankingsAsSearchResultsProvider(db, pid, missing, since, limit-len(out), history, provider)
	if err != nil {
		return nil, err
	}
	return append(out, fallback...), nil
}

func legacyGoogleRankingsAsSearchResults(db *sql.DB, pid string, keywordIDs []int64, since int64, limit int, history bool) ([]SearchRanking, error) {
	return legacyGoogleRankingsAsSearchResultsProvider(db, pid, keywordIDs, since, limit, history, "")
}

func legacyGoogleRankingsAsSearchResultsProvider(db *sql.DB, pid string, keywordIDs []int64, since int64, limit int, history bool, provider string) ([]SearchRanking, error) {
	if len(keywordIDs) == 0 || limit <= 0 {
		return []SearchRanking{}, nil
	}
	args := []any{pid}
	for _, id := range keywordIDs {
		args = append(args, id)
	}
	args = append(args, since)
	providerFilter := ""
	if provider = strings.ToLower(strings.TrimSpace(provider)); provider != "" {
		providerFilter = " AND r.provider = ?"
		args = append(args, provider)
	}
	snapshotFilter := ""
	if !history {
		snapshotFilter = ` AND NOT EXISTS (
		    SELECT 1 FROM search_serp_snapshots s
		     WHERE s.term_id = k.term_id AND s.search_engine = k.search_engine
		       AND s.provider = r.provider AND s.ts >= ?
		)`
		args = append(args, since)
	}
	observationJoin := ""
	if !history {
		observationJoin = `JOIN (
		    SELECT host_id, location_id, provider, device, MAX(observed_date) AS observed_date
		      FROM ranking_observations
		     GROUP BY host_id, location_id, provider, device
		  ) latest
		    ON latest.host_id = r.host_id AND latest.location_id = r.location_id
		   AND latest.provider = r.provider AND latest.device = r.device
		   AND latest.observed_date = r.observed_date`
	}
	q := `SELECT r.id, 0, NULL, 'google', k.id, k.text,
	             r.location_id, r.provider, r.ts, r.rank, 'tracked_domain',
	             CASE WHEN d.label != '' THEN d.label ELSE d.host END,
	             r.rank_url, d.host, '', '', '', ''
	        FROM rankings r
	        JOIN keywords k ON k.term_id = r.term_id
	        JOIN domains d ON d.host_id = r.host_id AND d.project_id = k.project_id
	        ` + observationJoin + `
	       WHERE k.project_id = ? AND k.id IN (` + placeholders(len(keywordIDs)) + `) AND r.ts >= ?` + providerFilter + snapshotFilter + `
	       ORDER BY r.ts DESC, k.id, r.rank ASC
	       LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	return scanSearchRankings(rows)
}

func scanRankings(rows *sql.Rows) ([]Ranking, error) {
	defer rows.Close()
	out := []Ranking{}
	for rows.Next() {
		var r Ranking
		var observed sql.NullString
		if err := rows.Scan(&r.ID, &r.DomainID, &r.KeywordID, &r.KeywordText, &r.LocationID, &r.Provider, &r.TS,
			&observed, &r.Rank, &r.RankURL, &r.Device, &r.SerpFeaturesJSON); err != nil {
			return nil, err
		}
		if observed.Valid {
			r.ObservedDate = observed.String
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (a *App) toolBacklinksList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["domain_id"])
	if id == 0 {
		return nil, invalidInputf("domain_id required")
	}
	d, err := getDomain(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	limit, _ := listPage(args)
	// `lost` defaults to false: callers only see live links unless
	// they ask for the lost set. dofollow nil → no filter.
	wantLost := boolArg(args, "lost", false)
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	q := `SELECT id, ?, provider, source_url, dest_url, anchor,
	             is_dofollow, is_nofollow, is_ugc, is_sponsored,
	             source_authority, first_seen, last_seen, is_lost
	        FROM backlinks
	       WHERE host_id = ? AND is_lost = ?`
	qargs := []any{d.ID, d.HostID, boolToInt(wantLost)}
	if provider != "" {
		q += ` AND provider = ?`
		qargs = append(qargs, provider)
	}
	if v, ok := args["dofollow"].(bool); ok {
		q += ` AND is_dofollow = ?`
		qargs = append(qargs, boolToInt(v))
	}
	q += ` ORDER BY last_seen DESC LIMIT ?`
	qargs = append(qargs, limit)
	rows, err := ctx.AppDB().Query(q, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Backlink{}
	for rows.Next() {
		var b Backlink
		if err := rows.Scan(&b.ID, &b.DomainID, &b.Provider, &b.SourceURL, &b.DestURL, &b.Anchor,
			&b.IsDofollow, &b.IsNofollow, &b.IsUGC, &b.IsSponsored,
			&b.SourceAuthority, &b.FirstSeen, &b.LastSeen, &b.IsLost); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (a *App) toolBacklinksBrowse(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["domain_id"])
	if id == 0 {
		return nil, invalidInputf("domain_id required")
	}
	d, err := getDomain(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	var dofollow *bool
	if value, ok := args["dofollow"].(bool); ok {
		dofollow = &value
	}
	return cachedBacklinksPage(
		ctx.AppDB(),
		d.ID,
		d.HostID,
		provider,
		strArg(args, "status", "all"),
		strArg(args, "query", ""),
		dofollow,
		int(toInt64(args["limit"])),
		int(toInt64(args["offset"])),
	)
}

// cachedBacklinksPage pages through a host's shared backlinks; domainID is the
// caller's project domain id, echoed on each row.
func cachedBacklinksPage(db *sql.DB, domainID, hostID int64, provider, status, query string, dofollow *bool, limit, offset int) (*BacklinkPage, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		status = "all"
	}
	if status != "all" && status != "active" && status != "lost" {
		return nil, invalidInputf("status must be all, active, or lost")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	query = strings.TrimSpace(query)

	where := ` WHERE host_id = ?`
	args := []any{hostID}
	if provider != "" {
		where += ` AND provider = ?`
		args = append(args, provider)
	}
	switch status {
	case "active":
		where += ` AND is_lost = 0`
	case "lost":
		where += ` AND is_lost = 1`
	}
	if dofollow != nil {
		where += ` AND is_dofollow = ?`
		args = append(args, boolToInt(*dofollow))
	}
	if query != "" {
		pattern := backlinkSearchPattern(query)
		where += ` AND (LOWER(source_url) LIKE ? ESCAPE '\' OR LOWER(dest_url) LIKE ? ESCAPE '\' OR LOWER(anchor) LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern, pattern)
	}

	var total int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM backlinks`+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rowArgs := append(append([]any{domainID}, args...), limit, offset)
	rows, err := db.Query(`SELECT id, ?, provider, source_url, dest_url, anchor,
		is_dofollow, is_nofollow, is_ugc, is_sponsored,
		source_authority, first_seen, last_seen, is_lost
		FROM backlinks`+where+` ORDER BY is_lost ASC, last_seen DESC, id DESC LIMIT ? OFFSET ?`, rowArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Backlink{}
	for rows.Next() {
		var item Backlink
		if err := rows.Scan(&item.ID, &item.DomainID, &item.Provider, &item.SourceURL, &item.DestURL, &item.Anchor,
			&item.IsDofollow, &item.IsNofollow, &item.IsUGC, &item.IsSponsored,
			&item.SourceAuthority, &item.FirstSeen, &item.LastSeen, &item.IsLost); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	displayProvider := provider
	if displayProvider == "" {
		displayProvider = "all"
	}
	return &BacklinkPage{
		Rows: items, Total: total, Limit: limit, Offset: offset,
		Status: status, Provider: displayProvider, Query: query,
	}, nil
}

func backlinkSearchPattern(query string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(query))
	return "%" + escaped + "%"
}

func (a *App) toolBacklinkMovement(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["domain_id"])
	if id == 0 {
		return nil, invalidInputf("domain_id required")
	}
	d, err := getDomain(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	days := int(toInt64(args["days"]))
	return cachedBacklinkMovement(ctx.AppDB(), d.ID, d.HostID, provider, days, time.Now().UTC())
}

func cachedBacklinkMovement(db *sql.DB, domainID, hostID int64, provider string, days int, now time.Time) (*BacklinkMovement, error) {
	if days <= 0 {
		days = 90
	}
	if days > 730 {
		days = 730
	}
	now = now.UTC()
	toDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	fromDay := toDay.AddDate(0, 0, -(days - 1))
	endExclusive := toDay.AddDate(0, 0, 1)

	provider = strings.ToLower(strings.TrimSpace(provider))
	where := ` FROM backlinks WHERE host_id = ?`
	args := []any{hostID}
	if provider != "" {
		where += ` AND provider = ?`
		args = append(args, provider)
	}
	result := &BacklinkMovement{
		DomainID: domainID, Provider: provider, Days: days,
		FromDate: fromDay.Format("2006-01-02"), ToDate: toDay.Format("2006-01-02"),
		Points: make([]BacklinkMovementPoint, days), DataBasis: "provider_first_seen_last_seen",
	}
	if result.Provider == "" {
		result.Provider = "all"
	}
	for i := range result.Points {
		result.Points[i].Date = fromDay.AddDate(0, 0, i).Format("2006-01-02")
	}
	// Aggregate by UTC day on the covering index. Avoid decoding each link's
	// timestamps into Go values and allocating date strings for every row.
	query := `SELECT first_seen / 86400, last_seen / 86400, is_lost, COUNT(*),
		COUNT(CASE WHEN first_seen > 0 THEN 1 END),
		COUNT(CASE WHEN last_seen > 0 THEN 1 END)` + where + `
		GROUP BY provider, first_seen / 86400, last_seen / 86400, is_lost`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	firstDay, lastDay := fromDay.Unix()/86400, endExclusive.Unix()/86400
	for rows.Next() {
		var gainedDay, lostDay sql.NullInt64
		var isLost, count, knownFirst, knownLast int64
		if err := rows.Scan(&gainedDay, &lostDay, &isLost, &count, &knownFirst, &knownLast); err != nil {
			return nil, err
		}
		if isLost == 0 {
			result.ActiveLinks += count
		} else {
			result.LostLinks += count
			result.KnownLostDate += knownLast
		}
		result.KnownFirstSeen += knownFirst
		if gainedDay.Valid && gainedDay.Int64 >= firstDay && gainedDay.Int64 < lastDay {
			result.Points[gainedDay.Int64-firstDay].Gained += knownFirst
			result.GainedInRange += knownFirst
		}
		if isLost != 0 && lostDay.Valid && lostDay.Int64 >= firstDay && lostDay.Int64 < lastDay {
			result.Points[lostDay.Int64-firstDay].Lost += knownLast
			result.LostInRange += knownLast
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result.NetChange = result.GainedInRange - result.LostInRange
	return result, nil
}

func (a *App) toolKeywordVolumeHistory(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["keyword_id"])
	if id == 0 {
		return nil, invalidInputf("keyword_id required")
	}
	k, err := getKeyword(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
	if err != nil {
		return nil, err
	}
	query := `SELECT provider, location_id, year, month, volume
		   FROM keyword_volume_history
		   WHERE term_id = ?`
	qargs := []any{k.TermID}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if provider != "" {
		query += ` AND provider = ?`
		qargs = append(qargs, provider)
	}
	query += ` ORDER BY year DESC, month DESC`
	rows, err := ctx.AppDB().Query(query, qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VolumeHistoryRow{}
	for rows.Next() {
		var v VolumeHistoryRow
		if err := rows.Scan(&v.Provider, &v.LocationID, &v.Year, &v.Month, &v.Volume); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *App) toolLocationsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	resolved := copyArgs(args)
	if provider == "" {
		delete(resolved, "provider")
	} else {
		resolved["provider"] = provider
	}
	return listLocations(ctx.AppDB(), resolved)
}

func (a *App) toolSearchEnginesList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return map[string]any{
		"default":        "google",
		"search_engines": searchEngineDefs(),
	}, nil
}

func (a *App) toolProvidersList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return providersStatus(ctx)
}

func searchEngineDefs() []SearchEngineDef {
	return []SearchEngineDef{
		{
			ID:          "google",
			Label:       "Google",
			Default:     true,
			EntityTypes: []string{"domain", "page"},
			Capabilities: []string{
				"locations", "languages", "keyword_metrics", "keyword_ideas",
				"serp_search", "rankings", "backlinks", "trends",
			},
		},
		{
			ID:          "youtube",
			Label:       "YouTube",
			EntityTypes: []string{"channel", "video"},
			Capabilities: []string{
				"locations", "languages", "serp_search", "entity_info",
				"transcripts", "comments", "rankings", "content_opportunities",
			},
		},
	}
}

func normalizeSearchEngine(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return "google", nil
	}
	switch p {
	case "google", "youtube":
		return p, nil
	case "yt":
		return "youtube", nil
	default:
		return "", fmt.Errorf("unsupported search_engine %q; supported search engines: google, youtube", raw)
	}
}

func search_engineFromArg(raw string) string {
	p, err := normalizeSearchEngine(raw)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return p
}

func normalizeEntityInput(search_engine, entityType, identifier, rawURL string) (etype string, ident string, urlText string, err error) {
	etype = strings.ToLower(strings.TrimSpace(entityType))
	ident = strings.TrimSpace(identifier)
	urlText = strings.TrimSpace(rawURL)
	if ident == "" {
		return "", "", "", invalidInputf("identifier required")
	}
	switch search_engine {
	case "google":
		switch etype {
		case "domain":
			ident = normaliseHost(ident)
			if ident == "" {
				return "", "", "", invalidInputf("domain identifier must be a hostname or URL")
			}
			if urlText == "" {
				urlText = "https://" + ident
			}
		case "page":
			u := strings.TrimSpace(ident)
			if !strings.Contains(u, "://") {
				u = "https://" + u
			}
			parsed, parseErr := url.Parse(u)
			if parseErr != nil || parsed.Host == "" {
				return "", "", "", invalidInputf("page identifier must be a URL")
			}
			ident = parsed.String()
			if urlText == "" {
				urlText = ident
			}
		default:
			return "", "", "", invalidInputf("google entity_type must be domain or page, got %q", entityType)
		}
	case "youtube":
		switch etype {
		case "channel":
			ident = strings.TrimSpace(ident)
		case "video":
			ident = youtubeVideoID(ident)
			if ident == "" {
				return "", "", "", invalidInputf("video identifier must be a YouTube video id or URL")
			}
			if urlText == "" {
				urlText = "https://www.youtube.com/watch?v=" + ident
			}
		default:
			return "", "", "", invalidInputf("youtube entity_type must be channel or video, got %q", entityType)
		}
	default:
		return "", "", "", fmt.Errorf("unsupported search_engine %q", search_engine)
	}
	return etype, ident, urlText, nil
}

func youtubeVideoID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err == nil {
			if v := u.Query().Get("v"); v != "" {
				return v
			}
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) > 0 {
				return parts[len(parts)-1]
			}
		}
	}
	return s
}

func youtubeChannelID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) > 0 {
				return parts[len(parts)-1]
			}
		}
	}
	return s
}

func youtubePlaylistID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err == nil {
			if v := u.Query().Get("list"); v != "" {
				return v
			}
		}
	}
	return s
}

func (a *App) toolEntitiesAdd(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	search_engine, err := normalizeSearchEngine(strArg(args, "search_engine", "google"))
	if err != nil {
		return nil, err
	}
	etype, ident, urlText, err := normalizeEntityInput(search_engine, strArg(args, "entity_type", ""), strArg(args, "identifier", ""), strArg(args, "url", ""))
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(strArg(args, "label", ""))
	pid := projectScopeFromArgs(ctx, args)
	var locID any
	if hasLocationArgs(args) {
		locArgs, err := locationArgsWithDefaultProvider(ctx, args)
		if err != nil {
			return nil, err
		}
		locArgs["search_engine"] = search_engine
		loc, err := resolveLocationFromArgs(ctx.AppDB(), locArgs, nil)
		if err != nil {
			return nil, err
		}
		locID = loc.ID
	}
	id, err := upsertSearchEntity(ctx.AppDB(), pid, search_engine, etype, ident, label, urlText, locID, "{}")
	if err != nil {
		return nil, err
	}
	return getSearchEntity(ctx.AppDB(), pid, id)
}

func (a *App) toolEntitiesList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	search_engine := ""
	if raw := strings.TrimSpace(strArg(args, "search_engine", "")); raw != "" {
		var err error
		search_engine, err = normalizeSearchEngine(raw)
		if err != nil {
			return nil, err
		}
	}
	etype := strings.ToLower(strings.TrimSpace(strArg(args, "entity_type", "")))
	limit, offset := listPage(args)
	sqlText := `SELECT id, project_id, search_engine, entity_type, identifier, label, url,
	                   default_location_id, created_at, updated_at
	              FROM search_entities
	             WHERE project_id = ?`
	qargs := []any{projectScopeFromArgs(ctx, args)}
	if search_engine != "" {
		sqlText += ` AND search_engine = ?`
		qargs = append(qargs, search_engine)
	}
	if etype != "" {
		sqlText += ` AND entity_type = ?`
		qargs = append(qargs, etype)
	}
	if query := strings.TrimSpace(strArg(args, "query", "")); query != "" {
		sqlText += ` AND (identifier LIKE ? ESCAPE '\' OR label LIKE ? ESCAPE '\')`
		pattern := backlinkSearchPattern(query)
		qargs = append(qargs, pattern, pattern)
	}
	sqlText += ` ORDER BY search_engine, entity_type, identifier, id LIMIT ? OFFSET ?`
	qargs = append(qargs, limit, offset)
	rows, err := ctx.AppDB().Query(sqlText, qargs...)
	if err != nil {
		return nil, err
	}
	return scanSearchEntities(rows)
}

func (a *App) toolEntitiesGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	return getSearchEntity(ctx.AppDB(), projectScopeFromArgs(ctx, args), id)
}

func (a *App) toolEntitiesRemove(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["id"])
	if id == 0 {
		return nil, invalidInputf("id required")
	}
	pid := projectScopeFromArgs(ctx, args)
	if _, err := getSearchEntity(ctx.AppDB(), pid, id); err != nil {
		return nil, err
	}
	if _, err := ctx.AppDB().Exec(`DELETE FROM search_entities WHERE id = ? AND project_id = ?`, id, pid); err != nil {
		return nil, err
	}
	return map[string]any{"removed": id}, nil
}

func getSearchEntity(db *sql.DB, pid string, id int64) (*SearchEntity, error) {
	var e SearchEntity
	var defaultLoc sql.NullInt64
	err := db.QueryRow(
		`SELECT id, project_id, search_engine, entity_type, identifier, label, url,
		        default_location_id, created_at, updated_at
		   FROM search_entities
		  WHERE id = ? AND project_id = ?`, id, pid,
	).Scan(&e.ID, &e.ProjectID, &e.SearchEngine, &e.EntityType, &e.Identifier, &e.Label, &e.URL, &defaultLoc, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("entity %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	if defaultLoc.Valid {
		e.DefaultLocationID = &defaultLoc.Int64
	}
	return &e, nil
}

func scanSearchEntities(rows *sql.Rows) ([]SearchEntity, error) {
	defer rows.Close()
	out := []SearchEntity{}
	for rows.Next() {
		var e SearchEntity
		var defaultLoc sql.NullInt64
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.SearchEngine, &e.EntityType, &e.Identifier, &e.Label, &e.URL, &defaultLoc, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		if defaultLoc.Valid {
			e.DefaultLocationID = &defaultLoc.Int64
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func upsertSearchEntity(db execer, pid, search_engine, entityType, identifier, label, urlText string, defaultLocationID any, rawJSON string) (int64, error) {
	if rawJSON == "" {
		rawJSON = "{}"
	}
	if _, err := db.Exec(
		`INSERT INTO search_entities
		    (project_id, search_engine, entity_type, identifier, label, url, default_location_id, raw_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(project_id, search_engine, entity_type, identifier) DO UPDATE SET
		    label = CASE WHEN excluded.label != '' THEN excluded.label ELSE search_entities.label END,
		    url = CASE WHEN excluded.url != '' THEN excluded.url ELSE search_entities.url END,
		    default_location_id = COALESCE(excluded.default_location_id, search_entities.default_location_id),
		    raw_json = CASE WHEN excluded.raw_json != '{}' THEN excluded.raw_json ELSE search_entities.raw_json END,
		    updated_at = CURRENT_TIMESTAMP`,
		pid, search_engine, entityType, identifier, label, urlText, defaultLocationID, rawJSON); err != nil {
		return 0, err
	}
	qr, ok := db.(queryRower)
	if !ok {
		return 0, errors.New("database handle cannot query inserted search_engine entity")
	}
	var id int64
	row := qr.QueryRow(
		`SELECT id FROM search_entities
		  WHERE project_id = ? AND search_engine = ? AND entity_type = ? AND identifier = ?`,
		pid, search_engine, entityType, identifier)
	if err := row.Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

type queryRower interface {
	QueryRow(string, ...any) *sql.Row
}

type normalizedSERPItem struct {
	Rank              *int64
	ResultType        string
	EntityType        string
	Identifier        string
	Title             string
	URL               string
	ChannelIdentifier string
	ChannelTitle      string
	Snippet           string
	PublishedAt       string
	RawJSON           string
}

func (a *App) toolSERPSearch(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	search_engine, err := normalizeSearchEngine(strArg(args, "search_engine", "google"))
	if err != nil {
		return nil, err
	}
	pid := projectScopeFromArgs(ctx, args)
	db := ctx.AppDB()
	var keywordText string
	var defaultLoc *int64
	if id := toInt64(args["keyword_id"]); id != 0 {
		k, err := getKeyword(db, pid, id)
		if err != nil {
			return nil, err
		}
		if k.SearchEngine != "" && k.SearchEngine != search_engine {
			return nil, invalidInputf("keyword %d belongs to search_engine %s, not %s", id, k.SearchEngine, search_engine)
		}
		keywordText = k.Text
		defaultLoc = &k.LocationID
	} else {
		keywordText = normaliseKeyword(strArg(args, "keyword", ""))
	}
	if keywordText == "" {
		return nil, invalidInputf("keyword or keyword_id required")
	}
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	locArgs := copyArgs(args)
	locArgs["search_engine"] = search_engine
	locArgs["provider"] = provider.Slug()
	loc, err := resolveLocationFromArgs(db, locArgs, defaultLoc)
	if err != nil {
		return nil, err
	}
	if err := validateProviderLocation(provider, loc); err != nil {
		return nil, err
	}
	depth := int(toInt64(args["depth"]))
	if depth <= 0 {
		depth = 20
	}
	if depth > 100 {
		depth = 100
	}
	device := strings.ToLower(strings.TrimSpace(strArg(args, "device", "desktop")))
	if device == "" {
		device = "desktop"
	}
	country, lang := locationLocale(loc)
	termID, err := upsertTerm(db, search_engine, keywordText, loc.ID, country, lang, "serp", privateScopeFor(db, pid))
	if err != nil {
		return nil, err
	}
	var tool string
	outcome, err := runSharedFetch(db, pid, fetchKindSERP, strconv.FormatInt(termID, 10), provider.Slug(), device, depth,
		freshnessFromArgs(fetchKindSERP, args), func() error {
			providerResponse, err := provider.SERPSearch(ctx, search_engine, keywordText, loc, depth, device)
			if err != nil {
				return err
			}
			tool = providerResponse.Tool
			_, _, err = persistSERPSnapshot(db, &termID, search_engine, keywordText, loc.ID, provider.Slug(), device, depth, providerResponse)
			return err
		})
	if err != nil {
		return nil, err
	}
	snapshotID, ok := latestSnapshotForTerm(db, termID, provider.Slug(), device, depth)
	if !ok {
		return nil, fmt.Errorf("no cached SERP for %q; retry with force=true", keywordText)
	}
	if err := applySERPToProject(db, pid, snapshotID); err != nil {
		return nil, err
	}
	stored, err := snapshotRankingsForProject(db, pid, snapshotID)
	if err != nil {
		return nil, err
	}
	if depth > 0 && len(stored) > depth {
		stored = stored[:depth]
	}
	return outcome.apply(map[string]any{
		"provider":      provider.Slug(),
		"tool":          tool,
		"search_engine": search_engine,
		"keyword":       keywordText,
		"location_id":   loc.ID,
		"snapshot_id":   snapshotID,
		"results":       stored,
		"count":         len(stored),
	}), nil
}

// persistSERPSnapshot stores a shared SERP snapshot. It is used by live
// searches and the scheduled DataForSEO queue collector. Project entities and
// visibility are applied separately (applySERPToProject); compact tracked-rank
// observations are written by completeRefreshJob.
func persistSERPSnapshot(db *sql.DB, termID *int64, searchEngine string,
	keywordText string, locationID int64, provider, device string, depth int, response *providerSERPResponse) (int64, []SearchRanking, error) {
	items, err := decodeSERPItems(response.ResultRaw)
	if err != nil {
		return 0, nil, err
	}
	if device == "" {
		device = "desktop"
	}
	now := time.Now().Unix()
	tx, err := db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`INSERT INTO search_serp_snapshots
		    (term_id, search_engine, keyword_text, location_id, provider, device, depth, ts, raw_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		termID, searchEngine, keywordText, locationID, provider, device, depth, now, string(response.Raw))
	if err != nil {
		return 0, nil, err
	}
	snapshotID, _ := res.LastInsertId()
	stored := []SearchRanking{}
	for index, raw := range items {
		item := normalizeSERPItem(searchEngine, raw)
		if item.Rank == nil {
			rank := int64(index + 1)
			item.Rank = &rank
		}
		if searchEngine == "youtube" && item.ResultType != "video" {
			continue
		}
		if item.Identifier == "" && item.URL == "" && item.Title == "" {
			continue
		}
		if depth > 0 && len(stored) >= depth {
			break
		}
		entityType := ""
		if item.EntityType != "" && item.Identifier != "" {
			entityType = item.EntityType
		}
		rowRes, err := tx.Exec(
			`INSERT INTO search_serp_results
			    (snapshot_id, entity_type, rank, result_type, title, url, identifier,
			     channel_identifier, channel_title, snippet, published_at, raw_json)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			snapshotID, entityType, item.Rank, item.ResultType, item.Title, item.URL, item.Identifier,
			item.ChannelIdentifier, item.ChannelTitle, item.Snippet, item.PublishedAt, item.RawJSON)
		if err != nil {
			return 0, nil, err
		}
		resultID, _ := rowRes.LastInsertId()
		stored = append(stored, SearchRanking{
			ID: resultID, SnapshotID: snapshotID, SearchEngine: searchEngine,
			KeywordText: keywordText, LocationID: &locationID,
			Provider: provider, TS: now, Rank: item.Rank, ResultType: item.ResultType,
			Title: item.Title, URL: item.URL, Identifier: item.Identifier,
			ChannelIdentifier: item.ChannelIdentifier, ChannelTitle: item.ChannelTitle,
			Snippet: item.Snippet, PublishedAt: item.PublishedAt,
		})
	}
	if err := pruneSERPSnapshots(tx, searchEngine, keywordText, locationID, provider, device, 30); err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return snapshotID, stored, nil
}

func pruneSERPSnapshots(tx *sql.Tx, searchEngine, keywordText string, locationID int64, provider, device string, keep int) error {
	if keep <= 0 {
		return nil
	}
	_, err := tx.Exec(
		`DELETE FROM search_serp_snapshots
		  WHERE id IN (
		        SELECT id
		          FROM search_serp_snapshots
		         WHERE search_engine = ? AND keyword_text = ? AND location_id = ?
		           AND provider = ? AND device = ?
		         ORDER BY ts DESC, id DESC
		         LIMIT -1 OFFSET ?
		  )`, searchEngine, keywordText, locationID, provider, device, keep)
	if err != nil {
		return fmt.Errorf("prune SERP snapshots: %w", err)
	}
	return nil
}

func decodeSERPItems(rowRaw []byte) ([]map[string]any, error) {
	if rowRaw == nil {
		return nil, errors.New("provider returned zero SERP rows")
	}
	var obj map[string]any
	if err := json.Unmarshal(rowRaw, &obj); err != nil {
		return nil, fmt.Errorf("parse SERP result: %w", err)
	}
	rawItems, _ := obj["items"].([]any)
	if rawItems == nil {
		rawItems, _ = obj["results"].([]any)
	}
	if rawItems == nil {
		rawItems, _ = obj["data"].([]any)
	}
	out := []map[string]any{}
	for _, raw := range rawItems {
		if m, ok := raw.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func normalizeSERPItem(search_engine string, raw map[string]any) normalizedSERPItem {
	rawText, _ := json.Marshal(raw)
	item := normalizedSERPItem{
		Rank:        intPtr(firstNumber(raw, "rank_absolute", "rank_group", "rank", "position")),
		ResultType:  strings.ToLower(firstString(raw, "type", "item_type", "se_type")),
		Title:       firstString(raw, "title", "name"),
		URL:         firstString(raw, "url", "link"),
		Snippet:     firstString(raw, "description", "snippet"),
		PublishedAt: firstString(raw, "timestamp", "published_date", "publishedAt", "publishDate", "date"),
		RawJSON:     string(rawText),
	}
	switch search_engine {
	case "youtube":
		item.ChannelIdentifier = firstString(raw, "channel_id", "channelId", "channel_url", "author_url", "channelHandle")
		item.ChannelTitle = firstString(raw, "channel_name", "channel_title", "channelTitle", "author")
		item.ResultType = normalizeYouTubeResultType(item.ResultType, item.URL, raw)
		switch item.ResultType {
		case "channel":
			item.EntityType = "channel"
			item.Identifier = firstString(raw, "channel_id", "channel_url", "author_url")
			if item.Identifier == "" {
				item.Identifier = item.URL
			}
			item.Identifier = youtubeChannelID(item.Identifier)
		case "playlist":
			item.EntityType = ""
			item.Identifier = youtubePlaylistID(firstString(raw, "playlist_id", "playlist_url", "url", "link"))
		case "video":
			item.EntityType = "video"
			item.Identifier = firstString(raw, "video_id", "videoId", "id")
			if item.Identifier == "" {
				item.Identifier = youtubeVideoID(item.URL)
			}
			if item.URL == "" && item.Identifier != "" {
				item.URL = "https://www.youtube.com/watch?v=" + item.Identifier
			}
		default:
			item.EntityType = ""
			item.Identifier = ""
		}
	case "google":
		item.EntityType = "page"
		item.Identifier = item.URL
		if item.Identifier == "" {
			if domain := firstString(raw, "domain"); domain != "" {
				item.EntityType = "domain"
				item.Identifier = normaliseHost(domain)
			}
		}
	}
	return item
}

func normalizeYouTubeResultType(rawType, rawURL string, raw map[string]any) string {
	t := strings.ToLower(strings.TrimSpace(rawType))
	t = strings.TrimPrefix(t, "youtube_")
	t = strings.TrimPrefix(t, "organic_")
	switch t {
	case "channel", "channel_info":
		return "channel"
	case "playlist":
		return "playlist"
	case "video":
		return "video"
	case "organic", "":
		// Fall through to URL/field checks below.
	default:
		if strings.Contains(t, "channel") {
			return "channel"
		}
		if strings.Contains(t, "playlist") {
			return "playlist"
		}
		if strings.Contains(t, "video") {
			return "video"
		}
	}
	if firstString(raw, "video_id", "videoId") != "" {
		return "video"
	}
	if firstString(raw, "playlist_id", "playlist_url") != "" {
		return "playlist"
	}
	u := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(u, "/watch?"), strings.Contains(u, "youtu.be/"), strings.Contains(u, "/shorts/"):
		return "video"
	case strings.Contains(u, "playlist?list="):
		return "playlist"
	case strings.Contains(u, "/@"), strings.Contains(u, "/channel/"), strings.Contains(u, "/c/"), strings.Contains(u, "/user/"):
		return "channel"
	default:
		return "unknown"
	}
}

func (a *App) toolRankingsForEntity(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := toInt64(args["entity_id"])
	if id == 0 {
		return nil, invalidInputf("entity_id required")
	}
	pid := projectScopeFromArgs(ctx, args)
	e, err := getSearchEntity(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	since := toInt64(args["since"])
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	q := `SELECT r.id, r.snapshot_id, CASE WHEN r.entity_type = ? AND r.identifier = ? THEN ? END,
	             s.search_engine, k.id, s.keyword_text,
	             s.location_id, s.provider, s.ts, r.rank, r.result_type, r.title, r.url,
	             r.identifier, r.channel_identifier, r.channel_title, r.snippet, r.published_at
	        FROM search_serp_results r
	        JOIN search_serp_snapshots s ON s.id = r.snapshot_id
	        LEFT JOIN keywords k ON k.project_id = ? AND k.term_id = s.term_id
	       WHERE s.term_id IN (` + projectVisibleTermsSQL + `)
	         AND s.search_engine = ? AND s.ts >= ?
	         AND ((r.entity_type = ? AND r.identifier = ?)`
	qargs := []any{e.EntityType, e.Identifier, id, pid, pid, pid, e.SearchEngine, since, e.EntityType, e.Identifier}
	if e.SearchEngine == "youtube" && e.EntityType == "channel" {
		q += ` OR lower(r.channel_identifier) = lower(?) OR lower(r.channel_title) = lower(?)`
		qargs = append(qargs, e.Identifier, strings.TrimPrefix(e.Identifier, "@"))
	}
	q += `)`
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if provider != "" {
		q += ` AND s.provider = ?`
		qargs = append(qargs, provider)
	}
	q += ` ORDER BY s.ts DESC, r.rank ASC LIMIT ?`
	qargs = append(qargs, limit)
	rows, err := ctx.AppDB().Query(q, qargs...)
	if err != nil {
		return nil, err
	}
	return scanSearchRankings(rows)
}

func scanSearchRankings(rows *sql.Rows) ([]SearchRanking, error) {
	defer rows.Close()
	out := []SearchRanking{}
	for rows.Next() {
		var r SearchRanking
		if err := rows.Scan(&r.ID, &r.SnapshotID, &r.EntityID, &r.SearchEngine, &r.KeywordID,
			&r.KeywordText, &r.LocationID, &r.Provider, &r.TS, &r.Rank, &r.ResultType,
			&r.Title, &r.URL, &r.Identifier, &r.ChannelIdentifier, &r.ChannelTitle,
			&r.Snippet, &r.PublishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (a *App) toolKeywordIdeas(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	search_engine, err := normalizeSearchEngine(strArg(args, "search_engine", "google"))
	if err != nil {
		return nil, err
	}
	seeds := stringSliceArg(args, "seed_keywords")
	if len(seeds) == 0 {
		seeds = stringSliceArg(args, "keywords")
	}
	if len(seeds) == 0 {
		if s := strings.TrimSpace(strArg(args, "keyword", "")); s != "" {
			seeds = []string{s}
		}
	}
	for i := range seeds {
		seeds[i] = normaliseKeyword(seeds[i])
	}
	seeds = nonEmptyStrings(seeds)
	if len(seeds) == 0 {
		return nil, invalidInputf("seed_keywords required")
	}
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if search_engine == "google" {
		return googleKeywordIdeasViaProvider(ctx, args, seeds, limit)
	}
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	locArgs := copyArgs(args)
	locArgs["search_engine"] = "youtube"
	locArgs["provider"] = provider.Slug()
	loc, err := resolveLocationFromArgs(ctx.AppDB(), locArgs, nil)
	if err != nil {
		return nil, err
	}
	if err := validateProviderLocation(provider, loc); err != nil {
		return nil, err
	}
	outcome := fetchOutcome{CacheHit: true}
	if boolArg(args, "refresh", true) {
		for _, seed := range seeds {
			searchArgs := copyArgs(args)
			searchArgs["search_engine"] = "youtube"
			searchArgs["keyword"] = seed
			searchArgs["provider"] = provider.Slug()
			if _, ok := searchArgs["depth"]; !ok {
				searchArgs["depth"] = int64(20)
			}
			result, err := a.toolSERPSearch(ctx, searchArgs)
			if err != nil {
				return nil, err
			}
			if fields, ok := result.(map[string]any); ok {
				hit, _ := fields["cache_hit"].(bool)
				outcome.CacheHit = outcome.CacheHit && hit
				// Report the age of the oldest search the ideas come from.
				if at := toInt64(fields["fetched_at"]); outcome.FetchedAt == 0 || at < outcome.FetchedAt {
					outcome.FetchedAt = at
				}
			}
		}
	}
	ideas, err := youtubeIdeasFromCachedSERPs(ctx.AppDB(), seeds, loc.ID, limit, provider.Slug())
	if err != nil || outcome.FetchedAt == 0 {
		return ideas, err
	}
	return outcome.apply(ideas), nil
}

func googleKeywordIdeasViaProvider(ctx *sdk.AppCtx, args map[string]any, seeds []string, limit int) (any, error) {
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	pid := projectScopeFromArgs(ctx, args)
	locArgs := copyArgs(args)
	locArgs["search_engine"] = "google"
	locArgs["provider"] = provider.Slug()
	loc, err := resolveLocationFromArgs(db, locArgs, nil)
	if err != nil {
		return nil, err
	}
	if err := validateProviderLocation(provider, loc); err != nil {
		return nil, err
	}
	seedsKey := keywordIdeaSeedsKey(seeds)
	// One stored list per seed set serves every smaller request. A new fetch
	// never shrinks it.
	fetchLimit := limit
	var storedLimit int
	if err := db.QueryRow(`SELECT item_limit FROM seo_keyword_idea_sets WHERE provider = ? AND location_id = ? AND seeds_key = ?`,
		provider.Slug(), loc.ID, seedsKey).Scan(&storedLimit); err == nil {
		fetchLimit = max(limit, storedLimit)
	}
	fetchKey := strconv.FormatInt(loc.ID, 10) + ":" + seedsKey
	privateScope := privateScopeFor(db, pid)
	outcome, err := runSharedFetch(db, pid, fetchKindKeywordIdeas, fetchKey, provider.Slug(), "desktop", fetchLimit,
		freshnessFromArgs(fetchKindKeywordIdeas, args), func() error {
			response, err := provider.KeywordIdeas(ctx, seeds, loc, fetchLimit)
			if err != nil {
				return err
			}
			return storeKeywordIdeaSet(db, provider.Slug(), loc, seedsKey, fetchLimit, response, privateScope)
		})
	if err != nil {
		return nil, err
	}
	set, err := loadKeywordIdeaSet(db, pid, provider.Slug(), loc.ID, seedsKey)
	if err != nil {
		return nil, err
	}
	if len(set.Items) > limit {
		set.Items = set.Items[:limit]
	}
	return outcome.apply(map[string]any{
		"provider":      provider.Slug(),
		"search_engine": "google",
		"capability":    "keyword_ideas",
		"location_id":   loc.ID,
		"tool":          set.Tool,
		"items":         set.Items,
	}), nil
}

type keywordIdeaSet struct {
	Tool  string
	Items []map[string]any
}

// storeKeywordIdeaSet saves every idea as a library keyword with the metrics
// the provider returned, and caches the result list for the seed set.
func storeKeywordIdeaSet(db *sql.DB, provider string, loc *SEOLocation, seedsKey string, limit int, response *providerKeywordIdeasResponse, privateScope string) error {
	country, lang := locationLocale(loc)
	now := time.Now().Unix()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO seo_keyword_idea_sets (provider, location_id, seeds_key, item_limit, tool, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider, location_id, seeds_key) DO UPDATE SET
		  item_limit = excluded.item_limit, tool = excluded.tool, fetched_at = excluded.fetched_at`,
		provider, loc.ID, seedsKey, limit, response.Tool, now); err != nil {
		return err
	}
	var setID int64
	if err := tx.QueryRow(`SELECT id FROM seo_keyword_idea_sets WHERE provider = ? AND location_id = ? AND seeds_key = ?`,
		provider, loc.ID, seedsKey).Scan(&setID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM seo_keyword_idea_items WHERE set_id = ?`, setID); err != nil {
		return err
	}
	termIDs := []int64{}
	for position, item := range response.Items {
		keyword := normaliseKeyword(fmt.Sprint(item["keyword"]))
		if keyword == "" {
			continue
		}
		termID, err := upsertTerm(tx, "google", keyword, loc.ID, country, lang, "ideas", privateScope)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(item)
		if _, err := tx.Exec(`INSERT INTO seo_keyword_idea_items (set_id, position, term_id, raw_json) VALUES (?, ?, ?, ?)`,
			setID, position, termID, string(raw)); err != nil {
			return err
		}
		volume, difficulty, cpc := ideaNumber(item["volume"]), ideaNumber(item["difficulty"]), item["cpc"]
		if volume != nil || difficulty != nil || cpc != nil {
			if _, err := tx.Exec(`INSERT INTO keyword_metrics (term_id, location_id, provider, ts, volume, difficulty, cpc_usd, raw_json)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, termID, loc.ID, provider, now, volume, difficulty, cpc, string(raw)); err != nil {
				return err
			}
			termIDs = append(termIDs, termID)
		}
	}
	if err := refreshTermLibraryMetrics(tx, termIDs...); err != nil {
		return err
	}
	return tx.Commit()
}

func ideaNumber(value any) any {
	switch v := value.(type) {
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil {
			return int64(f)
		}
	}
	return nil
}

func loadKeywordIdeaSet(db *sql.DB, pid, provider string, locationID int64, seedsKey string) (*keywordIdeaSet, error) {
	var setID int64
	out := &keywordIdeaSet{Items: []map[string]any{}}
	err := db.QueryRow(`SELECT id, tool FROM seo_keyword_idea_sets WHERE provider = ? AND location_id = ? AND seeds_key = ?`,
		provider, locationID, seedsKey).Scan(&setID, &out.Tool)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT i.term_id, i.raw_json, k.id FROM seo_keyword_idea_items i
		LEFT JOIN keywords k ON k.project_id = ? AND k.term_id = i.term_id
		WHERE i.set_id = ? ORDER BY i.position`, pid, setID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var termID int64
		var raw string
		var keywordID sql.NullInt64
		if err := rows.Scan(&termID, &raw, &keywordID); err != nil {
			return nil, err
		}
		item := map[string]any{}
		_ = json.Unmarshal([]byte(raw), &item)
		item["term_id"] = termID
		item["in_project"] = keywordID.Valid
		if keywordID.Valid {
			item["keyword_id"] = keywordID.Int64
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

// youtubeIdeasFromCachedSERPs derives ideas from the shared YouTube SERPs for
// the seeds. Search results are market data, so any project's cached search
// for the same seed and locale is used.
func youtubeIdeasFromCachedSERPs(db *sql.DB, seeds []string, locationID int64, limit int, provider string) (map[string]any, error) {
	rows, err := db.Query(
		`WITH latest_snapshots AS (
		    SELECT id, keyword_text,
		           ROW_NUMBER() OVER (PARTITION BY keyword_text ORDER BY ts DESC, id DESC) AS rn
		      FROM search_serp_snapshots
		     WHERE search_engine = 'youtube' AND location_id = ? AND provider = ?
		       AND keyword_text IN (`+placeholders(len(seeds))+`)
		)
		 SELECT s.keyword_text, r.title, r.channel_title, r.published_at, r.rank, r.url
		   FROM search_serp_results r
		   JOIN latest_snapshots s ON s.id = r.snapshot_id AND s.rn = 1
		  WHERE r.result_type = 'video'
		  ORDER BY s.keyword_text, r.rank ASC`,
		append([]any{locationID, provider}, stringsToAny(seeds)...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ideas := map[string]*keywordIdea{}
	for rows.Next() {
		var seed, title, channel, published, urlText string
		var rank *int64
		if err := rows.Scan(&seed, &title, &channel, &published, &rank, &urlText); err != nil {
			return nil, err
		}
		for _, kw := range titleIdeas(seed, title) {
			it := ideas[kw]
			if it == nil {
				it = &keywordIdea{Keyword: kw, SourceKeyword: seed, OpportunityScore: 50}
				ideas[kw] = it
			}
			if rank != nil && *rank <= 10 {
				it.OpportunityScore += 3
			}
			if published == "" {
				it.OpportunityScore += 2
			}
			if len(it.ExampleTitles) < 3 && title != "" && !containsString(it.ExampleTitles, title) {
				it.ExampleTitles = append(it.ExampleTitles, title)
			}
			if len(it.TopChannels) < 3 && channel != "" && !containsString(it.TopChannels, channel) {
				it.TopChannels = append(it.TopChannels, channel)
			}
			if it.Reason == "" {
				it.Reason = "Derived from recurring phrases in ranking YouTube videos."
			}
		}
		_ = urlText
	}
	out := []*keywordIdea{}
	for _, it := range ideas {
		if it.OpportunityScore > 100 {
			it.OpportunityScore = 100
		}
		out = append(out, it)
	}
	sortIdeas(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return map[string]any{
		"provider":      provider,
		"search_engine": "youtube",
		"capability":    "keyword_ideas",
		"location_id":   locationID,
		"items":         out,
		"cached":        true,
	}, rows.Err()
}

func (a *App) toolContentOpportunities(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	search_engine, err := normalizeSearchEngine(strArg(args, "search_engine", "google"))
	if err != nil {
		return nil, err
	}
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	provider, err := cachedProviderFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	return contentOpportunitiesProvider(ctx.AppDB(), projectScopeFromArgs(ctx, args), search_engine, limit, provider)
}

func contentOpportunities(db *sql.DB, pid, searchEngine string, limit int) (any, error) {
	return contentOpportunitiesProvider(db, pid, searchEngine, limit, "")
}

func contentOpportunitiesProvider(db *sql.DB, pid, searchEngine string, limit int, provider string) (any, error) {
	where := `s.snapshot_rank = 1`
	qargs := []any{pid, pid, searchEngine}
	snapshotProviderFilter := ""
	if provider = strings.ToLower(strings.TrimSpace(provider)); provider != "" {
		snapshotProviderFilter = ` AND s.provider = ?`
		qargs = append(qargs, provider)
	}
	if searchEngine == "youtube" {
		where += ` AND r.result_type = 'video'`
	}
	qargs = append(qargs, pid, limit)
	rows, err := db.Query(
		`WITH ranked_snapshots AS (
		    SELECT s.*,
		           ROW_NUMBER() OVER (
		             PARTITION BY s.search_engine, s.keyword_text, s.location_id
		             ORDER BY s.ts DESC, s.id DESC
		           ) AS snapshot_rank
		      FROM search_serp_snapshots s
		     WHERE s.term_id IN (`+projectVisibleTermsSQL+`) AND s.search_engine = ?`+snapshotProviderFilter+`
		), resolved_snapshots AS (
		    SELECT s.*, k.id AS resolved_keyword_id
		      FROM ranked_snapshots s
		      LEFT JOIN keywords k
		        ON k.project_id = ?
		       AND k.term_id = s.term_id
		), latest_keyword_metrics AS (
		    SELECT p.term_id, p.provider, p.ts,
		           (SELECT m.volume FROM keyword_metrics m
		             WHERE m.term_id = p.term_id AND m.provider = p.provider AND m.volume IS NOT NULL
		             ORDER BY m.ts DESC, m.id DESC LIMIT 1) AS volume,
		           (SELECT m.difficulty FROM keyword_metrics m
		             WHERE m.term_id = p.term_id AND m.provider = p.provider AND m.difficulty IS NOT NULL
		             ORDER BY m.ts DESC, m.id DESC LIMIT 1) AS difficulty
		      FROM (SELECT term_id, provider, MAX(ts) AS ts FROM keyword_metrics GROUP BY term_id, provider) p
		)
		 SELECT s.id,
		        s.resolved_keyword_id,
		        s.keyword_text,
		        s.location_id,
		        l.location_name,
		        l.country_iso,
		        l.language_code,
		        s.provider,
		        COUNT(*) AS result_count,
		        SUM(CASE WHEN r.rank <= 10 THEN 1 ELSE 0 END) AS top10_count,
		        s.ts AS latest_ts,
		        GROUP_CONCAT(CASE WHEN r.rank <= 5 THEN r.title ELSE NULL END, ' || ') AS titles,
		        MAX(km.volume) AS volume,
		        MAX(km.difficulty) AS difficulty,
		        MAX(km.ts) AS metrics_ts
		   FROM resolved_snapshots s
		   JOIN search_serp_results r ON r.snapshot_id = s.id
		   JOIN seo_locations l ON l.id = s.location_id
		   LEFT JOIN latest_keyword_metrics km
		     ON km.term_id = s.term_id
		    AND km.provider = s.provider
		  WHERE `+where+`
		  GROUP BY s.id, s.resolved_keyword_id, s.keyword_text, s.location_id,
		           l.location_name, l.country_iso, l.language_code, s.provider, s.ts
		  ORDER BY s.ts DESC, s.id DESC
		  LIMIT ?`,
		qargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var keyword, locationName, languageCode, resultProvider, titles string
		var keywordID sql.NullInt64
		var countryISO, titlesNull sql.NullString
		var snapshotID, locationID int64
		var resultCount, top10Count, latestTS int64
		var volume, difficulty, metricsTS sql.NullInt64
		if err := rows.Scan(&snapshotID, &keywordID, &keyword, &locationID, &locationName, &countryISO,
			&languageCode, &resultProvider, &resultCount, &top10Count, &latestTS,
			&titlesNull, &volume, &difficulty, &metricsTS); err != nil {
			return nil, err
		}
		if titlesNull.Valid {
			titles = titlesNull.String
		}
		var score any
		metricsStatus := "unavailable"
		reason := "Opportunity score unavailable because this locale has no cached volume or difficulty metrics."
		if volume.Valid && difficulty.Valid {
			metricsStatus = "available"
			reason = "Score combines current search volume and keyword difficulty for this provider and locale."
			calculated := int64(50)
			switch {
			case volume.Int64 >= 10000:
				calculated += 20
			case volume.Int64 >= 1000:
				calculated += 15
			case volume.Int64 >= 100:
				calculated += 8
			}
			switch {
			case difficulty.Int64 <= 30:
				calculated += 20
			case difficulty.Int64 <= 50:
				calculated += 10
			case difficulty.Int64 >= 80:
				calculated -= 15
			}
			score = minInt64(calculated, 100)
		} else if volume.Valid || difficulty.Valid {
			metricsStatus = "partial"
			reason = "Opportunity score pending because this provider and locale has only partial keyword metrics."
		}
		out = append(out, map[string]any{
			"project_id":                pid,
			"source_snapshot_id":        snapshotID,
			"search_engine":             searchEngine,
			"provider":                  resultProvider,
			"keyword_id":                nullableInt64(keywordID),
			"keyword":                   keyword,
			"location_id":               locationID,
			"location_name":             locationName,
			"country_iso":               nullableString(countryISO),
			"language_code":             languageCode,
			"opportunity_score":         score,
			"metrics_status":            metricsStatus,
			"metrics_last_refreshed_at": nullableInt64(metricsTS),
			"result_count":              resultCount,
			"top10_count":               top10Count,
			"latest_ts":                 latestTS,
			"example_titles":            splitLimited(titles, " || ", 5),
			"reason":                    reason,
			"volume":                    nullableInt64(volume),
			"difficulty":                nullableInt64(difficulty),
		})
	}
	return map[string]any{"search_engine": searchEngine, "items": out}, rows.Err()
}

func copyArgs(args map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		out[k] = v
	}
	return out
}

func stringSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := []string{}
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		parts := strings.Split(x, ",")
		out := []string{}
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func int64SliceArg(args map[string]any, key string) []int64 {
	v, ok := args[key]
	if !ok {
		return nil
	}
	out := []int64{}
	seen := map[int64]bool{}
	appendID := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	switch xs := v.(type) {
	case []int64:
		for _, id := range xs {
			appendID(id)
		}
	case []int:
		for _, id := range xs {
			appendID(int64(id))
		}
	case []any:
		for _, raw := range xs {
			appendID(toInt64(raw))
		}
	}
	return out
}

func nullableInt64(v sql.NullInt64) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

func nullableString(v sql.NullString) any {
	if !v.Valid {
		return nil
	}
	return v.String
}

func nonEmptyStrings(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func stringsToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func placeholders(n int) string {
	if n <= 0 {
		return "NULL"
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ",")
}

func firstNumber(obj map[string]any, keys ...string) (int64, bool) {
	for _, key := range keys {
		if v, ok := obj[key]; ok {
			switch x := v.(type) {
			case float64:
				return int64(x), true
			case int64:
				return x, true
			case int:
				return int64(x), true
			case json.Number:
				n, err := x.Int64()
				return n, err == nil
			}
		}
	}
	return 0, false
}

func intPtr(v int64, ok bool) *int64 {
	if !ok {
		return nil
	}
	return &v
}

func titleIdeas(seed, title string) []string {
	seed = normaliseKeyword(seed)
	clean := cleanIdeaText(title)
	if clean == "" {
		return []string{seed}
	}
	out := []string{seed}
	if len(clean) <= 90 {
		out = append(out, clean)
	}
	for _, sep := range []string{" - ", " | ", ": ", "? "} {
		if i := strings.Index(clean, sep); i > 0 {
			out = append(out, strings.TrimSpace(clean[:i]))
		}
	}
	words := strings.Fields(clean)
	for size := 3; size <= 5; size++ {
		for i := 0; i+size <= len(words); i++ {
			phrase := strings.Join(words[i:i+size], " ")
			if usefulIdeaPhrase(phrase) {
				out = append(out, phrase)
			}
		}
	}
	return nonEmptyStrings(out)
}

func cleanIdeaText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	repl := strings.NewReplacer(
		"(", " ", ")", " ", "[", " ", "]", " ", "{", " ", "}", " ",
		"\"", " ", "'", " ", ",", " ", ".", " ", "!", " ", "\n", " ",
		"\t", " ", "#", " ", "*", " ",
	)
	s = repl.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func usefulIdeaPhrase(s string) bool {
	if len(s) < 10 || len(s) > 70 {
		return false
	}
	stopStarts := []string{"the ", "and ", "for ", "with ", "from ", "this ", "that "}
	for _, p := range stopStarts {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	return true
}

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func sortIdeas(ideas []*keywordIdea) {
	sort.SliceStable(ideas, func(i, j int) bool {
		if ideas[i].OpportunityScore == ideas[j].OpportunityScore {
			return ideas[i].Keyword < ideas[j].Keyword
		}
		return ideas[i].OpportunityScore > ideas[j].OpportunityScore
	})
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func splitLimited(s, sep string, limit int) []string {
	if s == "" || limit <= 0 {
		return nil
	}
	parts := strings.Split(s, sep)
	out := []string{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || containsString(out, p) {
			continue
		}
		out = append(out, p)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ─── HTTP panel helpers ──────────────────────────────────────────

func (a *App) handleLocationsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	args := map[string]any{}
	for _, k := range []string{"provider", "search_engine", "country_iso", "language_code", "language_iso", "q", "limit"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			if k == "limit" {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					args[k] = n
				}
			} else {
				args[k] = v
			}
		}
	}
	out, err := a.toolLocationsList(mustCtx(r), args)
	writeJSONOrErr(w, map[string]any{"locations": out}, err)
}

func (a *App) handleLocationsSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	out, err := syncLocations(mustCtx(r), map[string]any{"provider": strings.TrimSpace(r.URL.Query().Get("provider"))})
	writeJSONOrErr(w, out, err)
}

func (a *App) handleProvidersList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	out, err := providersStatus(mustCtx(r))
	writeJSONOrErr(w, out, err)
}

func (a *App) handleToolsCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Tool string         `json:"tool"`
		Args map[string]any `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.Tool == "" {
		http.Error(w, "tool required", http.StatusBadRequest)
		return
	}
	if body.Args == nil {
		body.Args = map[string]any{}
	}
	if _, ok := body.Args["_project_id"]; !ok {
		if pid := strings.TrimSpace(r.URL.Query().Get("project_id")); pid != "" {
			body.Args["_project_id"] = pid
		}
	}
	for _, t := range a.MCPTools() {
		if t.Name == body.Tool {
			out, err := t.Handler(mustCtx(r), body.Args)
			writeJSONOrErr(w, out, err)
			return
		}
	}
	http.Error(w, "unknown tool: "+body.Tool, http.StatusNotFound)
}

// ─── HTTP refresh dispatchers (NOT exposed as MCP) ───────────────
//
// Routes:
//   POST /domains/{id}/refresh             → refreshDomain
//   POST /domains/{id}/backlinks/refresh   → refreshBacklinks
//   POST /keywords/{id}/refresh            → refreshKeyword
//
// Each route is a thin wrapper around an internal Go func. These particular
// refreshes are unexported and are not registered as MCP tools.

func (a *App) handleDomainsItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/domains/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		http.Error(w, "expected /domains/{id}/refresh or /domains/{id}/backlinks/refresh", http.StatusNotFound)
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid domain id", http.StatusBadRequest)
		return
	}
	ctx := mustCtx(r)
	args := locationArgsFromQuery(r)
	switch {
	case len(parts) == 2 && parts[1] == "refresh":
		out, err := refreshDomain(ctx, id, args)
		writeJSONOrErr(w, out, err)
	case len(parts) == 3 && parts[1] == "backlinks" && parts[2] == "refresh":
		out, err := refreshBacklinks(ctx, id, args)
		writeJSONOrErr(w, out, err)
	default:
		http.Error(w, "unknown subroute", http.StatusNotFound)
	}
}

func (a *App) handleKeywordsItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/keywords/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[1] != "refresh" {
		http.Error(w, "expected /keywords/{id}/refresh", http.StatusNotFound)
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid keyword id", http.StatusBadRequest)
		return
	}
	out, err := refreshKeyword(mustCtx(r), id, locationArgsFromQuery(r))
	writeJSONOrErr(w, out, err)
}

func locationArgsFromQuery(r *http.Request) map[string]any {
	args := map[string]any{}
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("location_id")); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			args["location_id"] = id
		}
	}
	for _, k := range []string{"country_iso", "language_code", "language_iso", "search_engine", "provider", "force", "max_age_hours"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			args[k] = v
		}
	}
	if pid := strings.TrimSpace(q.Get("project_id")); pid != "" {
		args["_project_id"] = pid
	}
	return args
}

type requestValidationError struct{ Message string }

func (e *requestValidationError) Error() string { return e.Message }

type notFoundError struct{ Message string }

func (e *notFoundError) Error() string { return e.Message }

func invalidInputf(format string, args ...any) error {
	return &requestValidationError{Message: fmt.Sprintf(format, args...)}
}

func notFoundf(format string, args ...any) error {
	return &notFoundError{Message: fmt.Sprintf(format, args...)}
}

func writeJSONOrErr(w http.ResponseWriter, payload any, err error) {
	if err != nil {
		// 503 reads better than 500 for "no provider bound" — it's a
		// configuration state, not a code fault.
		code := http.StatusInternalServerError
		if errors.Is(err, errProviderUnbound) {
			code = http.StatusServiceUnavailable
		} else if validationErr := (*requestValidationError)(nil); errors.As(err, &validationErr) {
			code = http.StatusBadRequest
		} else if missing := (*notFoundError)(nil); errors.As(err, &missing) || errors.Is(err, sql.ErrNoRows) {
			code = http.StatusNotFound
		} else if providerCode := providerHTTPStatus(err); providerCode != 0 {
			code = providerCode
		}
		var requestErr *providerRequestError
		if errors.As(err, &requestErr) && requestErr.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(requestErr.RetryAfter))
		}
		http.Error(w, err.Error(), code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func mustCtx(_ *http.Request) *sdk.AppCtx { return globalCtx }

// errProviderUnbound is returned from refresh* funcs when no SEO data
// provider integration is bound. Callers translate to HTTP 503.
var errProviderUnbound = errors.New("no SEO data provider is bound - connect DataForSEO or YepAPI in Integrations")

// ─── Internal refresh orchestrators ──────────────────────────────
//
// One function per refreshable entity resolves the requested/default provider
// and delegates through providerAdapter. DB writes remain in provider
// normalizers; HTTP and credential handling remain in the integration runner.

func refreshDomain(ctx *sdk.AppCtx, domainID int64, args map[string]any) (any, error) {
	db := ctx.AppDB()
	pid := projectScopeFromArgs(ctx, args)
	d, err := getDomain(db, pid, domainID)
	if err != nil {
		return nil, err
	}
	if d.HostID == 0 {
		return nil, fmt.Errorf("domain %d has no shared host; re-add it", domainID)
	}
	d.privateScope = privateScopeFor(db, pid)
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	locArgs := copyArgs(args)
	locArgs["provider"] = provider.Slug()
	loc, err := resolveLocationFromArgs(db, locArgs, d.DefaultLocationID)
	if err != nil {
		return nil, err
	}
	if err := validateProviderLocation(provider, loc); err != nil {
		return nil, err
	}
	var fetched map[string]any
	outcome, err := runSharedFetch(db, pid, fetchKindDomain, keyPair(d.HostID, loc.ID), provider.Slug(), "desktop", 0,
		freshnessFromArgs(fetchKindDomain, args), func() error {
			out, err := provider.RefreshDomain(ctx, d, loc)
			if err != nil {
				return err
			}
			fetched, _ = out.(map[string]any)
			return refreshHostLibraryMetrics(db, d.HostID)
		})
	if err != nil {
		return nil, err
	}
	created, err := applyRankedKeywordsToProject(db, pid, d.HostID, loc.ID, provider.Slug())
	if err != nil {
		return nil, err
	}
	result := map[string]any{}
	for k, v := range fetched {
		result[k] = v
	}
	result["domain_id"] = d.ID
	result["location_id"] = loc.ID
	result["provider"] = provider.Slug()
	result["keyword_rows"] = created
	if outcome.CacheHit {
		if m, err := latestDomainMetricsAt(db, d, provider.Slug(), loc.ID); err == nil && m != nil {
			result["snapshot_id"] = m.ID
			result["organic_kw"] = m.OrganicKeywords
			result["organic_etv"] = m.OrganicTraffic
			result["paid_kw"] = m.PaidKeywords
			result["paid_etv"] = m.PaidTraffic
		}
		var rankingRows int
		_ = db.QueryRow(`SELECT COALESCE(MAX(result_count), 0) FROM ranking_observations
			WHERE host_id = ? AND location_id = ? AND provider = ? AND device = 'desktop'
			  AND observed_date = (SELECT MAX(observed_date) FROM ranking_observations
			                        WHERE host_id = ? AND location_id = ? AND provider = ? AND device = 'desktop')`,
			d.HostID, loc.ID, provider.Slug(), d.HostID, loc.ID, provider.Slug()).Scan(&rankingRows)
		result["ranking_rows"] = rankingRows
	}
	return outcome.apply(result), nil
}

func latestDomainMetricsAt(db *sql.DB, d *Domain, provider string, locationID int64) (*DomainMetrics, error) {
	var m DomainMetrics
	err := db.QueryRow(`SELECT id, ?, location_id, provider, ts, country_iso,
		        authority_score, spam_score, organic_traffic,
		        organic_keywords, paid_traffic, paid_keywords,
		        backlinks_count, referring_domains_count
		   FROM domain_metrics WHERE host_id = ? AND provider = ? AND location_id = ?
		  ORDER BY ts DESC, id DESC LIMIT 1`, d.ID, d.HostID, provider, locationID).
		Scan(&m.ID, &m.DomainID, &m.LocationID, &m.Provider, &m.TS, &m.CountryISO,
			&m.AuthorityScore, &m.SpamScore, &m.OrganicTraffic,
			&m.OrganicKeywords, &m.PaidTraffic, &m.PaidKeywords,
			&m.BacklinksCount, &m.ReferringDomainsCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &m, err
}

func refreshKeyword(ctx *sdk.AppCtx, keywordID int64, args map[string]any) (any, error) {
	db := ctx.AppDB()
	pid := projectScopeFromArgs(ctx, args)
	k, err := getKeyword(db, pid, keywordID)
	if err != nil {
		return nil, err
	}
	if k.SearchEngine != "" && k.SearchEngine != "google" {
		return nil, invalidInputf("%s keyword metrics are not supported; refresh %s SERP data with serp_search or keyword_ideas refresh=true", k.SearchEngine, k.SearchEngine)
	}
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	locArgs := copyArgs(args)
	locArgs["provider"] = provider.Slug()
	loc, err := resolveLocationFromArgs(db, locArgs, &k.LocationID)
	if err != nil {
		return nil, err
	}
	if err := validateProviderLocation(provider, loc); err != nil {
		return nil, err
	}
	f := freshnessFromArgs(fetchKindKeywordMetrics, args)
	key := keyPair(k.TermID, loc.ID)
	if !f.Force {
		if at, ok := latestFetchAt(db, fetchKindKeywordMetrics, key, provider.Slug(), "desktop", 0); ok && time.Since(time.Unix(at, 0)) <= f.MaxAge {
			logSpend(db, pid, fetchKindKeywordMetrics, provider.Slug(), key, 1, true, nil)
			metrics, err := latestKeywordMetrics(db, k, provider.Slug())
			if err != nil {
				return nil, err
			}
			out := map[string]any{
				"status": "completed", "keyword_id": k.ID, "location_id": loc.ID,
				"provider": provider.Slug(), "last_refreshed_at": at,
			}
			available, unavailable := []string{}, []string{}
			for _, field := range []struct {
				name string
				has  bool
			}{{"difficulty", metrics != nil && metrics.Difficulty != nil}, {"volume", metrics != nil && metrics.Volume != nil}} {
				if field.has {
					available = append(available, field.name)
				} else {
					unavailable = append(unavailable, field.name)
				}
			}
			out["available"], out["unavailable"] = available, unavailable
			if len(unavailable) > 0 {
				out["status"] = "partial"
			}
			if metrics != nil {
				out["snapshot_id"] = metrics.ID
				out["volume"] = metrics.Volume
				out["difficulty"] = metrics.Difficulty
			}
			return fetchOutcome{CacheHit: true, FetchedAt: at}.apply(out), nil
		}
	}
	out, err := provider.RefreshKeyword(ctx, k, loc)
	if err != nil {
		return nil, err
	}
	if err := refreshTermLibraryMetrics(db, k.TermID); err != nil {
		return nil, err
	}
	result, _ := out.(map[string]any)
	if result == nil {
		return out, nil
	}
	if provider.Slug() != "dataforseo" {
		// DataForSEO refreshes log spend through the metric job.
		logSpend(db, pid, fetchKindKeywordMetrics, provider.Slug(), key, 1, false, nil)
	}
	return fetchOutcome{FetchedAt: time.Now().Unix()}.apply(result), nil
}

func refreshBacklinks(ctx *sdk.AppCtx, domainID int64, args map[string]any) (any, error) {
	db := ctx.AppDB()
	pid := projectScopeFromArgs(ctx, args)
	d, err := getDomain(db, pid, domainID)
	if err != nil {
		return nil, err
	}
	if d.HostID == 0 {
		return nil, fmt.Errorf("domain %d has no shared host; re-add it", domainID)
	}
	provider, err := selectProvider(ctx, strArg(args, "provider", ""))
	if err != nil {
		return nil, err
	}
	var fetched map[string]any
	outcome, err := runSharedFetch(db, pid, fetchKindBacklinks, strconv.FormatInt(d.HostID, 10), provider.Slug(), "desktop", 0,
		freshnessFromArgs(fetchKindBacklinks, args), func() error {
			out, err := provider.RefreshBacklinks(ctx, d)
			if err != nil {
				return err
			}
			fetched, _ = out.(map[string]any)
			return nil
		})
	if err != nil {
		return nil, err
	}
	result := map[string]any{}
	for k, v := range fetched {
		result[k] = v
	}
	result["domain_id"] = d.ID
	result["provider"] = provider.Slug()
	if outcome.CacheHit {
		var rows int64
		_ = db.QueryRow(`SELECT COUNT(*) FROM backlinks WHERE host_id = ? AND provider = ?`, d.HostID, provider.Slug()).Scan(&rows)
		result["rows_cached"] = rows
		result["rows_upserted"] = 0
	}
	return outcome.apply(result), nil
}

// ─── Tiny arg helpers (mirrors the pattern in todo/calendar apps) ─

func schemaObject(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strArg(args map[string]any, key, def string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return def
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

func boolArg(args map[string]any, key string, def bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return def
}

func hasLocationArgs(args map[string]any) bool {
	if toInt64(args["location_id"]) != 0 {
		return true
	}
	for _, key := range []string{"country_iso", "language_code", "language_iso"} {
		if strings.TrimSpace(strArg(args, key, "")) != "" {
			return true
		}
	}
	return false
}

func locationArgsWithDefaultProvider(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	out := copyArgs(args)
	if strings.TrimSpace(strArg(out, "provider", "")) != "" || toInt64(out["location_id"]) != 0 {
		return out, nil
	}
	provider, err := selectProvider(ctx, "")
	if err != nil {
		return nil, err
	}
	out["provider"] = provider.Slug()
	return out, nil
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// ─── main ────────────────────────────────────────────────────────

func main() {
	sdk.Run(&App{})
}

// ─── Shared library tools (v0.8) ─────────────────────────────────

func (a *App) toolKeywordLibrarySearch(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return searchKeywordLibrary(ctx.AppDB(), projectScopeFromArgs(ctx, args), args)
}

func (a *App) toolKeywordsAddFromLibrary(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	ids := int64SliceArg(args, "term_ids")
	if len(ids) == 0 {
		return nil, invalidInputf("term_ids required")
	}
	keywords, err := addKeywordsFromLibrary(ctx.AppDB(), projectScopeFromArgs(ctx, args), ids)
	if err != nil {
		return nil, err
	}
	return map[string]any{"keywords": keywords, "count": len(keywords)}, nil
}

func (a *App) toolDomainLibrarySearch(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return searchDomainLibrary(ctx.AppDB(), projectScopeFromArgs(ctx, args), args)
}

func (a *App) toolSpendSummary(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return projectSpendSummary(ctx.AppDB(), projectScopeFromArgs(ctx, args), time.Now())
}

func (a *App) toolLibrarySettings(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := ctx.AppDB()
	pid := projectScopeFromArgs(ctx, args)
	settings := getProjectSettings(db, pid)
	if _, ok := args["share_to_library"]; ok {
		settings.ShareToLibrary = boolArg(args, "share_to_library", true)
		if err := saveProjectSettings(db, settings); err != nil {
			return nil, err
		}
	}
	return settings, nil
}

func (a *App) handleLibrarySettings(w http.ResponseWriter, r *http.Request) {
	ctx := mustCtx(r)
	args := map[string]any{"_project_id": projectScopeFromRequest(ctx, r)}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch, http.MethodPost, http.MethodPut:
		var body struct {
			ShareToLibrary *bool `json:"share_to_library"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if body.ShareToLibrary != nil {
			args["share_to_library"] = *body.ShareToLibrary
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	out, err := a.toolLibrarySettings(ctx, args)
	writeJSONOrErr(w, out, err)
}

func (a *App) handleSpend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := mustCtx(r)
	out, err := projectSpendSummary(ctx.AppDB(), projectScopeFromRequest(ctx, r), time.Now())
	writeJSONOrErr(w, out, err)
}
