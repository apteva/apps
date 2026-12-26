// Analytics v0.1 — generic event store for Apteva apps.
//
// V1 surface: explicit-tracking only. Apps call analytics_track when
// they want an event recorded; queries surface aggregates. Auto-
// capture from the platform event firehose is deferred to v0.2 (waits
// on a global app-events stream endpoint in apteva-server).
package main

import (
	_ "embed"
	"errors"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// Embedded manifest. Mirrors apteva.yaml so the binary can validate
// itself at boot and surface its identity over /api/manifest. Keep
// these two files in sync; CI compares.
const manifestYAML = `schema: apteva-app/v1
name: analytics
display_name: Analytics
version: 0.24.0
description: |
  Generic event analytics for Apteva apps. Other apps call
  analytics_track to record typed events; analytics_query / count /
  top / topics surface aggregates over JSON props. Each track emits an
  event.recorded bus event; the dashboard panel is real-time (filters
  by event type / app / props, live event feed). v0.4 adds static-site
  tracking: public write keys + a hosted tag.js + GET /collect, so any
  website can send page views like a classic analytics snippet. v0.6 adds
  opt-in bus auto-capture: analytics subscribes to the platform's all-apps
  event firehose and records what apps already emit — so no app needs a
  dependency on analytics. Toggle it in the panel's Capture tab. v0.7 adds
  saved dashboards with stat, timeseries, top, breakdown, and feed widgets.
  v0.8 adds an event catalog: specs, typed properties, validation,
  spec-driven auto upsert / rollup policies, and analytics_sum.
  v0.8.1 fixes a Catalog load deadlock with the SDK's single SQLite
  connection runtime.
  v0.8.2 lets dashboard stat and timeseries widgets sum numeric event
  fields.
  v0.8.3 adds dashboard-level filters and the Patreon Overview template.
  v0.8.4 scopes agent MCP reads and writes to the platform-assigned
  current project and rejects mismatched project_id args.
  v0.8.5 adds project-safe HTTP APIs, date-correct transactional
  policy ingestion, strict numeric aggregates, and batched dashboards.
  v0.8.6 restores anonymous static-site tracking under the server's
  explicit public-route policy while preserving existing tag URLs.
  v0.8.7 adds Analytics' adaptive themed app icon and updates the app
  to the current Apteva app SDK.
  v0.9 adds measurable objectives and targets over events already stored
  in Analytics. Targets use project-scoped count, sum, or distinct queries;
  no external app dependency or cross-app call is required.
  v0.10 adds a generic project-home widget backed by any saved dashboard,
  plus reusable count, distinct, sum, average, min, max, latest, and change
  aggregations for dashboard stats and timeseries. Existing value/by widgets
  retain their v0.9 sum/distinct behavior without migration.
  v0.11 links objective targets explicitly to saved dashboard metrics and
  renders live goal progress in both the Analytics panel and home widget.
  Objective targets now support every generic numeric aggregation from v0.10;
  dashboard reads evaluate linked progress without writing progress history.
  v0.11.1 renders each linked goal once in the home widget and upgrades metric
  trends to themed filled area charts.
  v0.11.2 keeps area-chart endpoints inside the plot and adds optional generic
  previous-period comparisons for dashboard metrics.
  v0.11.3 keeps trend endpoint markers circular in stretched dashboard cards.
  v0.12 adds read-only mixed-currency aggregation for stats, trends,
  comparisons, and objectives using project-scoped auditable FX rates. Source
  events remain unchanged.
  v0.13 adds generic project-scoped reference sets for governed dimensions,
  active-value validation and discovery, and safe patch semantics for event
  specifications.
  v0.16 adds persisted calculated metrics with validated arithmetic,
  weighted sources, period context, grouped metric tables, and read-only
  global evaluation over projects visible to a global install.
  v0.17.8 ranks calculated metric tables by evaluated value for compact widgets.

  v0.17.9 sorts calculated metric tables after evaluating all groups, so high-rate pages are visible.

  v0.17.10 uses numerator-source candidate groups for calculated tables, keeping conversion rankings responsive.

  v0.17.10 adds GA-style automatic outbound-link measurement to the hosted
  tag.js. External anchor clicks emit outbound_click with destination and
  page context, so sites do not need a handler on every link.

  v0.18.0 adds acquisition attribution and server-side identity. tag.js
  captures the five UTM fields and external referrers as first and latest
  touches (expiring, default 90 days) on every event, retries deliveries
  that failed at the network level, honours data-consent="required", can
  mirror the visitor into an apa_vid cookie, and hands visitors to approved
  domains (data-linker). analytics_identify links a visitor and aliases to
  an authenticated user from a backend and backfills its tag events;
  analytics_user_attribution and analytics_attribution report acquisition
  per user and per lifecycle event. Also: SPA page views carry the new
  page title, outbound link_url drops query strings, origin allowlists work
  on no-referrer sites, and the collector uses the platform-signed client IP.

  v0.18.1 keeps the bus capture inbox small. Events the install will not
  record (capture off, topic filtered, sampled out) are no longer stored,
  and one install-wide worker deletes processed inbox rows after seven
  days in indexed batches, including rows with no project.

  v0.18.2 tightens website tracking. tag.js sends nothing from automated
  browsers (navigator.webdriver, headless Chrome), waits until a
  prerendered page is actually opened, and keeps the first queued time of
  a delivery that fails more than once, so its age stays correct.

  v0.18.3 records the visitor country for website events. /collect takes
  the ISO code Apteva Server resolves from the visitor IP (X-Apteva-Country,
  when the server GeoIP lookup is on) and stores it as country; the IP is
  not kept. Sites need no change.

  v0.18.4 fixes Analytics Trend widgets set to Distinct: they now count the
  Distinct field from the settings form (for example props.visitor_id for
  unique visitors) instead of failing.

  v0.19.0 makes the Analytics widgets work on the global dashboard. Trend
  and Ranking can now be added there; global widgets cover the projects the
  viewer can see (not every project on the install), with a Project filter
  to narrow to one. Agents and app-to-app calls cannot read across projects,
  a viewer with no projects sees nothing, and global widgets refresh on new
  events and every 30 seconds.

  v0.20.0 charts money in, money out and net by month from any apps' events.
  The Money in / out template (also the analytics_template_apply tool) takes
  the topics that bring money in and send it out, records them, counts each
  item once by its id and dates it by its own date, converts currencies, and
  builds a dashboard: this month's in, out and net against last month, and a
  12-month chart with in and out as bars and net as a line. Preview shows
  every change before anything is saved. Widgets gain calendar windows
  (this_month, last_month, this_week, last_week, 6mo, 12mo, 24mo), month and
  week buckets in the widget's timezone, previous-period comparison on
  metric stats, money metrics, and up to 8 series on one chart.

  v0.20.1 gives the All projects Analytics widget the same view as a
  project dashboard. Global metric entries now honour a window (one for the
  widget, or per entry with @window), a timezone, week and month buckets
  and the previous-period comparison, and one timeseries entry can chart
  several metrics as bars and lines (in/bar+out/bar+net/line:timeseries).
  The by-project table now lists each project's own value under its name
  (it was empty, and could hang, for metrics built from other metrics).
  GET /metrics without a project returns the global catalog with no error.

  v0.20.2 polishes the charts: metric labels replace raw keys in titles and
  legends, stats sit three to a row on a full-width All projects widget,
  charts skip empty leading months and label every month (year on the first
  and on January), and the widget leaves room at the bottom.

  v0.21.3 drops "All, combined" from Ranking widgets: with a filter, "All"
  lists every value's rows, each tagged with its value. Trend widgets keep
  both choices.

  v0.22.0 fixes wrong numbers and lost events, and reworks the panel. New
  projects capture every event once capture is on; an event that cannot be
  stored is set aside with its reason and no longer stops capture. A metric's
  own filter now combines with the dashboard's, metric tables group by numbers
  and by (none), each line of a chart follows the dashboard filters, and
  this_month compares with whole days of last month. Restored events stay
  restored. Metric tables, ingestion with specs and filter lists are much
  faster on large projects, and delivery receipts expire after 30 days.
  Tables can count, and take min and max. The Overview leads with visitors,
  sessions and pages; dashboards, widgets and settings are edited from lists.

  v0.22.1 clears the Capture tab's last error once capture reconnects, so a
  restart no longer leaves a "context canceled" warning behind.

  v0.24.0 adds an All projects mode. The panel switches between this project
  and all of the viewer's projects for activity and objectives. An objective
  can cover every project, also later ones, or the ones you choose, on events
  or on the metrics shared by all projects. Amounts convert with each
  project's own exchange rates, any project's data refreshes it, and only
  people who can see every covered project see it. Objectives now show each
  project's part, the result month by month, what every remaining month needs,
  and sources that stopped sending data.

  v0.23.0 reworks goals. Targets can repeat every week, month, quarter or
  year and keep the result of each finished period; totals show whether they
  are ahead or behind and where the current pace ends; a target can follow a
  saved calculated metric. Goals are created and edited in one form, in your
  own timezone, or straight from a dashboard widget, and those that are
  behind come first.

  v0.21.2 gives Trend and Ranking widgets an "All, by <filter>" choice next to
  "All, combined": the trend draws one line per filter value and the ranking
  tags each row with the value it comes from. Chart date labels no longer
  overlap the last one.

  v0.21.1 counts each event once when past events are loaded into a topic
  that was captured before it had a spec: saving an upsert spec now keys the
  events already stored for that topic, so the same event arriving again
  replaces them.
  v0.21.0 loads past events. Capture only sees events from the moment it
  is on; an app that offers its history (event history, app-sdk v0.125)
  can now send what happened before. Management has a "past events" tab,
  the analytics_history_load tool starts a load, and the Money in / out
  template loads each topic's history when "Load past events" is ticked.
  Events already captured count once. Event dates also accept a space
  instead of the T, short offsets such as "+00", and no offset (read in
  the spec's timezone). Needs a server with event history. "This month"
  stats now say they compare with "the same days last month".

  v0.20.5 names the period picker's default by what the widget shows
  ("This month · 12-month chart") instead of "Each widget's period", and
  labels the picker "Period".

  v0.20.4 makes daily buckets follow the widget's timezone: a day runs
  from local midnight to local midnight (23- and 25-hour days included),
  so "Last month" in Europe/Paris is 31 days starting on the 1st. Charts
  label days as "Oct 1". UTC widgets are unchanged.

  v0.20.3 makes periods clear and adds a period filter. Every stat names
  its period ("This month · -24% vs last month"). The All projects widget
  has a Period picker that applies one period to every entry, and the
  Money in / out dashboard gets a Period filter (default: this month for
  stats, the last 12 months for the chart). Under the hood, any dashboard
  can do the same: "$filters.key|fallback" keeps a widget's own value until
  a filter is chosen, and interval "auto" picks day, week or month buckets
  from the range. Re-apply the template to add the filter to an existing
  dashboard.
author: Apteva
tags: [analytics, events, observability]
scopes: [project, global]
min_apteva_version: "0.10.0"
requires:
  permissions:
    - db.write.app
    - platform.apps.call
    - platform.events.history
  apps:
    - name: currencies
      version: ">=0.3.0"
      optional: true
      reason: Optional ECB reference rates for automatic financial reporting.
provides:
  workers:
    - name: analytics-retention
      schedule: "@every 5m"
    - name: analytics-capture-inbox
      schedule: "@every 1m"
    - name: analytics-financial-refresh
      schedule: "@every 1m"
    - name: analytics-history
      schedule: "@every 30s"
    - name: analytics-goal-periods
      schedule: "@every 1m"
  http_routes:
    - prefix: /
    - method: GET
      prefix: /ui/tag.js
      no_auth: true
    - method: GET
      prefix: /collect
      no_auth: true
  permissions:
    - name: events.write
      description: Record events via analytics_track.
    - name: events.read
      description: Query events.
    - name: references.manage
      description: Manage canonical Analytics reference sets and values.
    - name: identity.manage
      description: Link anonymous website visitors to authenticated users via analytics_identify.
    - name: dashboards.manage
      description: Set up capture, event specs, metrics and dashboards from a template via analytics_template_apply.
  mcp_tools:
    - name: analytics_track
      description: Record one event in the current project. Project is assigned automatically from the calling agent; do not pass project_id.
      requires: events.write
    - name: analytics_query
      description: Read events with optional filters and group_by.
      requires: events.read
    - name: analytics_count
      description: Count events matching filters.
      requires: events.read
    - name: analytics_top
      description: Top-N values for a JSON props key.
      requires: events.read
    - name: analytics_topics
      description: List distinct (app, topic) pairs seen.
      requires: events.read
    - name: analytics_sum
      description: Sum a numeric property over events, optionally grouped.
      requires: events.read
    - name: analytics_sum_money
      description: Convert and sum mixed-currency event amounts without changing source events.
      requires: events.read
    - name: analytics_template_apply
      description: Set up an In / Out / Net money view from any apps' events (capture, specs, three metrics, dashboard); dry_run previews.
      requires: dashboards.manage
    - name: analytics_history_load
      description: Load the past events of one topic from the app that published them, so totals start from the beginning; without app and topic, list loads.
      requires: dashboards.manage
    - name: analytics_fx_rate_upsert
      description: Create or update a project-scoped FX reference rate.
      requires: events.write
    - name: analytics_fx_rates_list
      description: List project-scoped FX reference rates.
      requires: events.read
    - name: analytics_reference_set_upsert
      description: Create or update one project-scoped canonical reference set.
      requires: references.manage
    - name: analytics_reference_value_upsert
      description: Create, update, activate, or deactivate a canonical reference value.
      requires: references.manage
    - name: analytics_reference_values_list
      description: List canonical values in one current-project reference set.
      requires: events.read
    - name: analytics_identify
      description: Link an anonymous website visitor (and optional aliases from other apps) to an authenticated user; call from a backend, never with browser-supplied identity. Backfills the visitor's tag events and returns the user's attribution.
      requires: identity.manage
    - name: analytics_user_attribution
      description: First and latest acquisition touch (UTM fields, referrer, landing page) for a user or alias in the current project.
      requires: events.read
    - name: analytics_attribution
      description: Break down events such as sign-ups or payments by the first or latest acquisition touch of the user behind them; actor_key joins events that carry a user ID or alias in a prop.
      requires: events.read
    - name: analytics_event_specs_list
      description: List current-project event specs.
      requires: events.read
    - name: analytics_event_specs_for_app
      description: Show active current-project specs for an app before tracking.
      requires: events.read
    - name: analytics_event_spec_get
      description: Get one event spec with properties.
      requires: events.read
    - name: analytics_event_spec_upsert
      description: Create or safely patch an event spec; omitted properties and policies are preserved.
      requires: events.write
    - name: analytics_event_spec_delete
      description: Delete an event spec.
      requires: events.write
    - name: analytics_event_property_upsert
      description: Create or update one property spec, optionally referencing a canonical reference set.
      requires: events.write
    - name: analytics_event_property_delete
      description: Delete one event property spec.
      requires: events.write
    - name: analytics_event_validate
      description: Validate a sample event against the catalog without storing it.
      requires: events.read
    - name: analytics_validate_track
      description: Dry-run analytics_track in the current project without storing it.
      requires: events.read
    - name: analytics_event_violations
      description: List recent event spec validation violations.
      requires: events.read
    - name: analytics_objectives_create
      description: Create an objective with targets over current-project Analytics data.
      requires: events.write
    - name: analytics_objectives_get
      description: Get one objective and its cached target progress.
      requires: events.read
    - name: analytics_objectives_search
      description: Search current-project objectives.
      requires: events.read
    - name: analytics_objectives_update
      description: Update objective metadata or replace its targets.
      requires: events.write
    - name: analytics_objectives_archive
      description: Archive an objective without deleting its history.
      requires: events.write
    - name: analytics_objective_progress
      description: Evaluate objective targets against stored Analytics events.
      requires: events.read
    - name: analytics_objective_metrics_list
      description: List Analytics metric-query templates for objectives.
      requires: events.read
  ui_panels:
    - slot: project.page
      label: Analytics
      icon: trending-up
      entry: /ui/AnalyticsPanel.mjs
  ui_components:
    - name: analytics-trend
      label: Analytics Trend
      description: A configurable metric trend over time.
      entry: /ui/AnalyticsTrendWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [event.recorded]
      settings_schema:
        type: object
        properties:
          title:
            type: string
            title: Title
            default: Trend
          app:
            type: string
            title: App
            description: Optional event app, for example content.
            default: content
          topic:
            type: string
            title: Event topic
            default: page_view
          aggregation:
            type: string
            title: Metric
            enum: [count, distinct, sum, average]
            default: count
          value:
            type: string
            title: Value field
            description: Numeric field for sum/average, for example props.amount.
          group_by:
            type: string
            title: Distinct field
            description: Field for distinct aggregation.
          filter_field:
            type: string
            title: Filter field
            default: props.host
          filter_value:
            type: string
            title: Filter value
          filter_label:
            type: string
            title: Filter label
            description: Label shown for the filter selector, for example Site.
          filter_options:
            type: string
            title: Allowed filter values
            description: Comma-separated values; All stays within this list.
          event_options:
            type: string
            title: Allowed event topics
            description: Comma-separated event topics shown in the selector.
          show_event_selector:
            type: boolean
            title: Show event selector
            default: true
          window:
            type: string
            title: Window
            enum: [7d, 30d, 90d, this_month, last_month, 12mo, all]
            default: 30d
          interval:
            type: string
            title: Interval
            enum: [hour, day, week, month]
            default: day
    - name: analytics-ranking
      label: Analytics Ranking
      description: A configurable ranking of grouped event values.
      entry: /ui/AnalyticsRankingWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [event.recorded]
      settings_schema:
        type: object
        properties:
          title:
            type: string
            title: Title
            default: Ranking
          app:
            type: string
            title: App
            description: Optional event app, for example content.
            default: content
          topic:
            type: string
            title: Event topic
            default: page_view
          group_by:
            type: string
            title: Group by field
            default: props.path
          aggregation:
            type: string
            title: Metric
            enum: [count, sum, average]
            default: count
          value:
            type: string
            title: Value field
            description: Numeric field for sum/average, for example props.amount.
          filter_field:
            type: string
            title: Filter field
            default: props.host
          filter_value:
            type: string
            title: Filter value
          filter_label:
            type: string
            title: Filter label
            description: Label shown for the filter selector, for example Site.
          filter_options:
            type: string
            title: Allowed filter values
            description: Comma-separated values; All stays within this list.
          event_options:
            type: string
            title: Allowed event topics
            description: Comma-separated event topics shown in the selector.
          show_event_selector:
            type: boolean
            title: Show event selector
            default: true
          window:
            type: string
            title: Window
            enum: [7d, 30d, 90d, this_month, last_month, 12mo, all]
            default: 30d
          limit:
            type: integer
            title: Result limit
            default: 10
            minimum: 1
            maximum: 100
    - name: analytics-dashboard
      label: Analytics
      description: Live saved metrics, trends, and project activity from any Analytics dashboard.
      entry: /ui/AnalyticsDashboardWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      suggested: true
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [event.recorded]
      settings_schema:
        type: object
        properties:
          dashboard_id:
            type: integer
            title: Dashboard ID
            description: Saved Analytics dashboard to show. Leave unset to use the newest dashboard.
            minimum: 1
          show_trends:
            type: boolean
            title: Show trends and details
            default: true
          show_goals:
            type: boolean
            title: Show linked goals
            default: true
          max_metrics:
            type: integer
            title: Maximum metrics
            description: Maximum stat cards displayed before trends and details.
            default: 3
            minimum: 1
            maximum: 6
          global_metrics:
            type: string
            title: Global calculated metrics
            description: "Comma-separated entries for All projects Home, each metric_key:type (stat, timeseries or table). A timeseries can chart several metrics with a style each, for example cash_flow_in/bar+cash_flow_out/bar+cash_flow_net/line:timeseries. Add @window after the type to override the window for one entry, for example cash_flow_net:stat@this_month or ...:timeseries@12mo. Keys name metrics of the global catalog."
            default: monthly_visits:timeseries,monthly_sales:stat
          global_window:
            type: string
            title: Window on All projects
            enum: [all, 7d, 30d, 90d, this_month, last_month, this_week, last_week, 6mo, 12mo, 24mo]
            default: all
          global_interval:
            type: string
            title: Chart interval on All projects
            enum: [day, week, month]
            default: day
          global_timezone:
            type: string
            title: Timezone for days, weeks and months
            description: IANA name such as Europe/Paris. Empty uses the viewer's browser timezone.
          global_compare:
            type: boolean
            title: Compare stats with the previous period
            default: true
runtime:
  kind: source
  source:
    repo: github.com/apteva/apps
    ref: analytics/v0.24.0
    entry: mcp/analytics
  port: 8080
  health_check: /health
db:
  driver: sqlite
  path: /data/analytics.db
  migrations: migrations/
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

//go:embed ui/tag.js
var trackingTagJS []byte

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("analytics requires a db block")
	}
	if err := upgradeLegacyPolicyKeys(ctx.AppDB()); err != nil {
		return err
	}
	globalCtx = ctx
	ctx.Logger().Info("analytics mounted")
	// Bus auto-capture subscriber (idles until enabled in the Capture tab).
	startAutoCapture(ctx)
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	if captureStop != nil {
		captureStop()
	}
	if captureDone != nil {
		<-captureDone
	}
	return nil
}

// HTTPRoutes back the read-only dashboard panel (ui/AnalyticsPanel.mjs).
// Agents use the MCP tools; these endpoints are panel-only aggregates.
func (a *App) HTTPRoutes() []sdk.Route {
	routes := []sdk.Route{
		{Pattern: "/financial-refresh", Handler: a.handleFinancialRefresh},
		{Pattern: "/financial-shares", Handler: a.handleFinancialShares},
		{Pattern: "/financial-mappings", Handler: a.handleFinancialMappings},
		{Pattern: "/references", Handler: a.handleReferences},
		{Pattern: "/fx-rates", Handler: a.handleFX},
		{Pattern: "/retention", Handler: a.handleRetention},
		{Pattern: "/archive/restore", Handler: a.handleArchiveRestore},
		{Pattern: "/diagnostics", Handler: a.handleHealth},
		{Pattern: "/summary", Handler: a.handleSummary},
		{Pattern: "/global-summary", Handler: a.handleGlobalSummary},
		{Pattern: "/series", Handler: a.handleSeries},
		{Pattern: "/top", Handler: a.handleTop},
		// NOT "/events": the app-sdk reserves /events for platform event
		// ingestion (run.go) — registering it here panics the mux at boot.
		{Pattern: "/feed", Handler: a.handleEvents},
		{Pattern: "/dimensions", Handler: a.handleDimensions},
		{Pattern: "/projects", Handler: a.handleProjects},

		// Public static-site tracking. Keep /ui/tag.js stable because existing
		// customer sites already embed that URL. Both routes are also declared
		// no_auth in the manifest so the platform gateway allows them through.
		{Method: "GET", Pattern: "/ui/tag.js", Handler: a.handleTrackingTag, NoAuth: true},
		{Method: "GET", Pattern: "/collect", Handler: a.handleCollect, NoAuth: true},

		// Write-key management is operator-only. The gateway requires auth and
		// the handlers also require X-User-ID. Routes are method-prefixed so
		// GET + POST on /keys don't collide on the ServeMux.
		{Method: "GET", Pattern: "/keys", Handler: a.handleKeysList},
		{Method: "POST", Pattern: "/keys", Handler: a.handleKeysCreate},
		{Method: "POST", Pattern: "/keys/revoke", Handler: a.handleKeysRevoke},

		// Bus auto-capture config — operator-only.
		{Method: "GET", Pattern: "/capture", Handler: a.handleCaptureGet},
		{Method: "POST", Pattern: "/capture", Handler: a.handleCaptureSet},
		{Method: "POST", Pattern: "/templates/in-out-net", Handler: a.handleFlowTemplate},
		{Method: "GET", Pattern: "/history", Handler: a.handleHistory},
		{Method: "POST", Pattern: "/history", Handler: a.handleHistory},

		// Saved dashboards and widget evaluation.
		{Pattern: "/dashboards", Handler: a.handleDashboards},
		{Pattern: "/dashboards/", Handler: a.handleDashboardItem},
		{Pattern: "/widgets/", Handler: a.handleWidgetItem},
		{Pattern: "/query-widget", Handler: a.handleWidgetQuery},
		{Pattern: "/query-dashboard", Handler: a.handleDashboardQuery},
		{Pattern: "/dashboard-filter-options", Handler: a.handleDashboardFilterOptions},
		{Pattern: "/metrics", Handler: a.handleMetrics},
		{Method: "GET", Pattern: "/global-metric", Handler: a.handleGlobalMetric},
		{Method: "POST", Pattern: "/global-query-widget", Handler: a.handleGlobalQueryWidget},

		// Objectives and target progress over already-ingested Analytics data.
		{Pattern: "/objectives", Handler: a.handleObjectives},
		{Pattern: "/objectives/", Handler: a.handleObjectiveItem},
		{Method: "GET", Pattern: "/objective-metrics", Handler: a.handleObjectiveMetrics},

		// Event catalog / tracking plan.
		{Pattern: "/event-specs", Handler: a.handleEventSpecs},
		{Pattern: "/event-specs/", Handler: a.handleEventSpecItem},
		{Pattern: "/event-spec-violations", Handler: a.handleEventSpecViolations},
	}
	for i := range routes {
		routes[i].Handler = boundedHandler(routes[i].Handler)
	}
	return routes
}
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{Name: "analytics-retention", Schedule: "@every 5m", Run: a.retentionWorker}, {Name: "analytics-capture-inbox", Schedule: "@every 1m", Run: a.captureInboxWorker}, {Name: "analytics-financial-refresh", Schedule: "@every 1m", Run: a.financialRefreshWorker}, {Name: "analytics-history", Schedule: "@every 30s", Run: a.historyWorker}, {Name: "analytics-goal-periods", Schedule: "@every 1m", Run: a.goalPeriodsWorker}}
}
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

func (a *App) MCPTools() []sdk.Tool {
	tools := []sdk.Tool{
		{
			Name:        "analytics_track",
			Description: "Record one event in the current project. Args: event (required), props?, app?, user_id?, session_id?, install_id?, ts? (unix ms; defaults to now). Do not pass project_id; the platform assigns it automatically. Returns {id, ts}.",
			InputSchema: schemaObject(map[string]any{
				"event":       map[string]any{"type": "string"},
				"props":       map[string]any{"type": "object"},
				"app":         map[string]any{"type": "string"},
				"user_id":     map[string]any{"type": "string"},
				"session_id":  map[string]any{"type": "string"},
				"install_id":  map[string]any{"type": "integer"},
				"upsert_key":  map[string]any{"type": "string"},
				"delivery_id": map[string]any{"type": "string", "description": "Stable retry identity; reusing it with different data is rejected."},
				"ts":          map[string]any{"type": "integer"},
			}, []string{"event"}),
			Handler: a.toolTrack,
		},
		{
			Name:        "analytics_query",
			Description: "Read events in the current project. Args: app?, topic?, since? (unix ms), until?, where? (map of \"props.X\" → value, equality only), group_by? (array of \"props.X\" / app / topic / source), limit? (default 100, max 1000). Without group_by returns recent rows; with group_by returns aggregate buckets.",
			InputSchema: schemaObject(map[string]any{
				"app":      map[string]any{"type": "string"},
				"topic":    map[string]any{"type": "string"},
				"since":    map[string]any{"type": "integer"},
				"until":    map[string]any{"type": "integer"},
				"where":    map[string]any{"type": "object"},
				"group_by": map[string]any{"type": "array"},
				"limit":    map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolQuery,
		},
		{
			Name:        "analytics_count",
			Description: "Count current-project events matching filters. Args: app?, topic?, since?, until?, where?. Returns {count}.",
			InputSchema: schemaObject(map[string]any{
				"app":   map[string]any{"type": "string"},
				"topic": map[string]any{"type": "string"},
				"since": map[string]any{"type": "integer"},
				"until": map[string]any{"type": "integer"},
				"where": map[string]any{"type": "object"},
			}, nil),
			Handler: a.toolCount,
		},
		{
			Name:        "analytics_top",
			Description: "Top-N values for a JSON props key in the current project. Args: by (required, e.g. \"props.platform\"), app?, topic?, since?, until?, where?, limit? (default 10, max 200). Returns [{value, count}].",
			InputSchema: schemaObject(map[string]any{
				"by":    map[string]any{"type": "string"},
				"app":   map[string]any{"type": "string"},
				"topic": map[string]any{"type": "string"},
				"since": map[string]any{"type": "integer"},
				"until": map[string]any{"type": "integer"},
				"where": map[string]any{"type": "object"},
				"limit": map[string]any{"type": "integer"},
			}, []string{"by"}),
			Handler: a.toolTop,
		},
		{
			Name:        "analytics_topics",
			Description: "List distinct (app, topic) pairs seen. Args: app?. Returns [{app, topic, last_ts, count}].",
			InputSchema: schemaObject(map[string]any{
				"app": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolTopics,
		},
		{
			Name:        "analytics_sum",
			Description: "Sum a numeric current-project event field/path. Args value (required, e.g. props.views), app?, topic?, since?, until?, where?, group_by? (array), limit?. Returns buckets with sum/count.",
			InputSchema: schemaObject(map[string]any{
				"value":    map[string]any{"type": "string"},
				"app":      map[string]any{"type": "string"},
				"topic":    map[string]any{"type": "string"},
				"since":    map[string]any{"type": "integer"},
				"until":    map[string]any{"type": "integer"},
				"where":    map[string]any{"type": "object"},
				"group_by": map[string]any{"type": "array"},
				"limit":    map[string]any{"type": "integer"},
			}, []string{"value"}),
			Handler: a.toolSum,
		},
		{
			Name:        "analytics_sum_money",
			Description: "Read-only mixed-currency sum over current-project events. Converts each amount with the latest project FX rate at or before its event/accounting date and never changes source events.",
			InputSchema: schemaObject(map[string]any{
				"value":              map[string]any{"type": "string", "description": "Numeric amount field, for example props.total_cents."},
				"currency_field":     map[string]any{"type": "string", "description": "Currency field, for example props.currency."},
				"reporting_currency": map[string]any{"type": "string", "description": "Three-letter target currency, for example EUR."},
				"amount_unit":        map[string]any{"type": "string", "enum": []string{"minor", "major"}},
				"rate_date_field":    map[string]any{"type": "string", "description": "Optional props.X date; event timestamp is used when omitted."},
				"app":                map[string]any{"type": "string"},
				"topic":              map[string]any{"type": "string"},
				"since":              map[string]any{"type": "integer"},
				"until":              map[string]any{"type": "integer"},
				"where":              map[string]any{"type": "object"},
			}, []string{"value", "currency_field", "reporting_currency", "amount_unit"}),
			Handler: a.toolSumMoney,
		},
		{
			Name:        "analytics_template_apply",
			Description: "Set up an In / Out / Net money view in the current project from any apps' events: capture for the listed topics, one upsert spec per topic (counted once by id_field, dated by date_field), metrics <name>_in, <name>_out and <name>_net in one currency, and a dashboard. Pass dry_run true first to see what changes. Safe to run again.",
			InputSchema: schemaObject(map[string]any{
				"name":         map[string]any{"type": "string", "description": "Identifier, for example cash_flow."},
				"label":        map[string]any{"type": "string", "description": "Dashboard title, for example Cash flow."},
				"currency":     map[string]any{"type": "string", "description": "Reporting currency, for example EUR."},
				"timezone":     map[string]any{"type": "string", "description": "IANA timezone for months, for example Europe/Paris. Default UTC."},
				"in":           map[string]any{"type": "array", "items": flowSourceSchema, "description": "Topics that bring money in."},
				"out":          map[string]any{"type": "array", "items": flowSourceSchema, "description": "Topics that send money out."},
				"dry_run":      map[string]any{"type": "boolean"},
				"load_history": map[string]any{"type": "boolean", "description": "Also load each topic's past events from its app when the app offers them (see analytics_history_load)."},
			}, []string{"name", "currency", "in", "out"}),
			Handler: a.toolFlowTemplateApply,
		},
		{
			Name:        "analytics_history_load",
			Description: "Load the past events of one topic into the current project from the app that published them, when that app offers its history. Events already captured count once (the topic's spec keys them). Runs in the background; call again without app and topic to see progress. Calling again with the same topic reloads from the start.",
			InputSchema: schemaObject(map[string]any{
				"app":               map[string]any{"type": "string", "description": "App that publishes the topic, for example the one in analytics_topics."},
				"topic":             map[string]any{"type": "string", "description": "Exact topic name."},
				"source_install_id": map[string]any{"type": "integer", "description": "Producer installation; found from captured events when omitted."},
			}, nil),
			Handler: a.toolHistoryLoad,
		},
		{
			Name:        "analytics_fx_rate_upsert",
			Description: "Create or update one project-scoped FX reference rate. This changes only the rate cache, never Analytics events. One base unit equals rate quote units.",
			InputSchema: schemaObject(map[string]any{
				"base_currency":  map[string]any{"type": "string"},
				"quote_currency": map[string]any{"type": "string"},
				"as_of":          map[string]any{"type": "integer", "description": "Unix milliseconds."},
				"rate":           map[string]any{"type": "number"},
				"source":         map[string]any{"type": "string"},
			}, []string{"base_currency", "quote_currency", "as_of", "rate"}),
			Handler: a.toolFXRateUpsert,
		},
		{
			Name:        "analytics_fx_rates_list",
			Description: "List project-scoped FX reference rates for auditing money aggregates.",
			InputSchema: schemaObject(map[string]any{
				"base_currency":  map[string]any{"type": "string"},
				"quote_currency": map[string]any{"type": "string"},
				"since":          map[string]any{"type": "integer"},
				"until":          map[string]any{"type": "integer"},
				"limit":          map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolFXRatesList,
		},
		{
			Name:        "analytics_reference_set_upsert",
			Description: "Create or update one project-scoped reference set. Reference management is separate from event ingestion.",
			InputSchema: schemaObject(map[string]any{
				"key":         map[string]any{"type": "string"},
				"label":       map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
			}, []string{"key", "label"}),
			Handler: a.toolReferenceSetUpsert,
		},
		{
			Name:        "analytics_reference_value_upsert",
			Description: "Create, update, activate, or deactivate one value in a project-scoped reference set.",
			InputSchema: schemaObject(map[string]any{
				"reference_set": map[string]any{"type": "string"},
				"value":         map[string]any{"type": "string"},
				"label":         map[string]any{"type": "string"},
				"status":        map[string]any{"type": "string", "enum": []string{"active", "inactive"}},
				"metadata":      map[string]any{"type": "object"},
			}, []string{"reference_set", "value"}),
			Handler: a.toolReferenceValueUpsert,
		},
		{
			Name:        "analytics_reference_values_list",
			Description: "List canonical values in one current-project reference set. Defaults to active values for agent discovery.",
			InputSchema: schemaObject(map[string]any{
				"reference_set": map[string]any{"type": "string"},
				"status":        map[string]any{"type": "string", "enum": []string{"active", "inactive"}},
				"after":         map[string]any{"type": "integer"},
				"search":        map[string]any{"type": "string"},
				"limit":         map[string]any{"type": "integer"},
			}, []string{"reference_set"}),
			Handler: a.toolReferenceValuesList,
		},
		{
			Name:        "analytics_event_specs_list",
			Description: "List current-project event specs. Args app?, status?. Returns specs with properties.",
			InputSchema: schemaObject(map[string]any{
				"app":    map[string]any{"type": "string"},
				"status": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolEventSpecsList,
		},
		{
			Name:        "analytics_event_specs_for_app",
			Description: "Show active current-project event specs for an app before tracking. Args app (required). Returns required properties, examples, and ingest/upsert policies.",
			InputSchema: schemaObject(map[string]any{
				"app": map[string]any{"type": "string"},
			}, []string{"app"}),
			Handler: a.toolEventSpecsForApp,
		},
		{
			Name:        "analytics_event_spec_get",
			Description: "Get one current-project event spec by id or by app/topic.",
			InputSchema: schemaObject(map[string]any{
				"id":    map[string]any{"type": "integer"},
				"app":   map[string]any{"type": "string"},
				"topic": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolEventSpecGet,
		},
		{
			Name:        "analytics_event_spec_upsert",
			Description: "Create or safely patch an event spec in the current project. Omitted properties and policies are preserved; clearing requires an explicit clear_* flag.",
			InputSchema: schemaObject(map[string]any{
				"id":                  map[string]any{"type": "integer"},
				"app":                 map[string]any{"type": "string"},
				"topic":               map[string]any{"type": "string"},
				"kind":                map[string]any{"type": "string"},
				"display_name":        map[string]any{"type": "string"},
				"description":         map[string]any{"type": "string"},
				"category":            map[string]any{"type": "string"},
				"status":              map[string]any{"type": "string"},
				"validation_mode":     map[string]any{"type": "string"},
				"ingest_mode":         map[string]any{"type": "string"},
				"upsert_policy":       map[string]any{"type": "object", "description": "replace (the default operation) replaces all observation properties: send every required field; omitted optional fields are removed, explicit optional null is stored. Row identity is preserved separately. Numeric aggregation operations retain their accumulation behavior."},
				"rollup_policy":       map[string]any{"type": "object"},
				"properties":          map[string]any{"type": "array"},
				"updated_at":          map[string]any{"type": "integer", "description": "Version from the fetched spec; stale edits are rejected."},
				"clear_properties":    map[string]any{"type": "boolean"},
				"clear_upsert_policy": map[string]any{"type": "boolean"},
				"clear_rollup_policy": map[string]any{"type": "boolean"},
			}, []string{"app", "topic"}),
			Handler: a.toolEventSpecUpsert,
		},
		{
			Name:        "analytics_event_spec_delete",
			Description: "Delete an event spec by id.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolEventSpecDelete,
		},
		{
			Name:        "analytics_event_property_upsert",
			Description: "Create or update one property spec. reference_set optionally enforces an active canonical dimension value.",
			InputSchema: schemaObject(map[string]any{
				"event_spec_id":      map[string]any{"type": "integer"},
				"key":                map[string]any{"type": "string"},
				"type":               map[string]any{"type": "string"},
				"required":           map[string]any{"type": "boolean"},
				"description":        map[string]any{"type": "string"},
				"enum_values":        map[string]any{"type": "array"},
				"reference_set":      map[string]any{"type": "string"},
				"pii_classification": map[string]any{"type": "string"},
				"example_value":      map[string]any{"type": "string"},
			}, []string{"event_spec_id", "key"}),
			Handler: a.toolEventPropertyUpsert,
		},
		{
			Name:        "analytics_event_property_delete",
			Description: "Delete one event property spec.",
			InputSchema: schemaObject(map[string]any{
				"event_spec_id": map[string]any{"type": "integer"},
				"key":           map[string]any{"type": "string"},
			}, []string{"event_spec_id", "key"}),
			Handler: a.toolEventPropertyDelete,
		},
		{
			Name:        "analytics_event_validate",
			Description: "Validate a sample current-project event against specs without storing it.",
			InputSchema: schemaObject(map[string]any{
				"app":        map[string]any{"type": "string"},
				"topic":      map[string]any{"type": "string"},
				"event":      map[string]any{"type": "string"},
				"user_id":    map[string]any{"type": "string"},
				"session_id": map[string]any{"type": "string"},
				"upsert_key": map[string]any{"type": "string"},
				"props":      map[string]any{"type": "object"},
			}, []string{"app"}),
			Handler: a.toolEventValidate,
		},
		{
			Name:        "analytics_validate_track",
			Description: "Dry-run analytics_track in the current project without storing it. Args: app?, event/topic, props?, user_id?, session_id?, upsert_key?, ts?. Returns validation status, required-property hints, example payload, and ingest preview.",
			InputSchema: schemaObject(map[string]any{
				"app":        map[string]any{"type": "string"},
				"topic":      map[string]any{"type": "string"},
				"event":      map[string]any{"type": "string"},
				"user_id":    map[string]any{"type": "string"},
				"session_id": map[string]any{"type": "string"},
				"upsert_key": map[string]any{"type": "string"},
				"props":      map[string]any{"type": "object"},
				"ts":         map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolEventValidate,
		},
		{
			Name:        "analytics_event_violations",
			Description: "List recent current-project event spec violations. Args app?, topic?, since?, limit?.",
			InputSchema: schemaObject(map[string]any{
				"app":   map[string]any{"type": "string"},
				"topic": map[string]any{"type": "string"},
				"since": map[string]any{"type": "integer"},
				"limit": map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolEventViolations,
		},
	}
	tools = append(tools, a.objectiveTools()...)
	return withToolDeadlines(append(tools, a.identityTools()...))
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

func main() {
	sdk.Run(&App{})
}
