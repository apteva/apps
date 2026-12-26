import { FilterControl, requestFilters } from "./FilterControl";
import { useLiveRefresh } from "./use-live-refresh";
import SeriesChart from "./SeriesChart";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { goalState } from "./goal-ui";
import {
  areaChartEndMarkerPath,
  areaChartGeometry,
  batchResultsByID,
  dedupeWidgetGoals,
  defaultDashboardFilters,
  formatMetric,
  formatObjectiveValue,
  objectiveProgressWidth,
  resolveMetricConfig,
  scopedAppURL,
  selectDashboardID,
  WINDOW_OPTIONS,
  comparisonText,
  periodOptions,
  defaultPeriodLabel,
  windowLabel,
  withPeriod,
  globalMetricWidget,
  globalWidgetSettings,
  parseGlobalMetrics,
  type GlobalMetricSpec,
} from "./dashboard-ui";

interface HostProps {
  appName?: string;
  projectId?: string;
  dashboardScope?: "project" | "global";
  eventRevision?: number;
  preview?: boolean;
  widgetId?: string;
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
}

interface DashboardWidget {
  id: number;
  type: "stat" | "timeseries" | "top" | "breakdown" | "feed" | "table";
  title: string;
  position: number;
  config: Record<string, unknown>;
}

interface FilterOption {
  label: string;
  value: string;
}

interface DashboardFilter {
  key: string;
  label?: string;
  type?: "select" | "multi_select" | "date_window";
  default?: string;
  options?: Array<FilterOption | string>;
  source?: Record<string, unknown>;
}

interface Dashboard {
  id: number;
  project_id: string;
  name: string;
  description?: string;
  config?: { filters?: DashboardFilter[] };
  widgets?: DashboardWidget[];
}

interface ActivitySummary {
  total: number;
  apps: number;
  topics: number;
  topics_list: Array<{
    app: string;
    topic: string;
    count: number;
    last_ts: number;
  }>;
}
interface GlobalSummary extends ActivitySummary {
  projects: Array<{ id: string; name: string }>;
  selected_project_id?: string;
}

interface GlobalMetricResult {
  spec: GlobalMetricSpec;
  data?: Record<string, any>;
  error?: string;
}

const PREVIEW_SUMMARY: ActivitySummary = {
  total: 12840,
  apps: 6,
  topics: 18,
  topics_list: [
    { app: "website", topic: "page_view", count: 9210, last_ts: Date.now() },
    {
      app: "subscriptions",
      topic: "mrr.snapshot",
      count: 31,
      last_ts: Date.now(),
    },
  ],
};

const GOAL_TEXT = { good: "text-success", warn: "text-warn", bad: "text-error", plain: "text-text-dim" };
const GOAL_BAR = { good: "bg-success", warn: "bg-warn", bad: "bg-error", plain: "bg-accent" };

function settingNumber(
  settings: Record<string, unknown> | undefined,
  key: string,
  fallback: number,
): number {
  const value = Number(settings?.[key]);
  return Number.isFinite(value) ? value : fallback;
}

function settingBoolean(
  settings: Record<string, unknown> | undefined,
  key: string,
  fallback: boolean,
): boolean {
  const value = settings?.[key];
  return typeof value === "boolean" ? value : fallback;
}

function asOptions(raw?: Array<FilterOption | string>): FilterOption[] {
  return (raw ?? []).map((option) =>
    typeof option === "string"
      ? { label: option, value: option }
      : { label: option.label || option.value, value: option.value },
  );
}

function relativeTime(ms: number): string {
  const seconds = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  return hours < 24 ? `${hours}h ago` : `${Math.floor(hours / 24)}d ago`;
}

function Empty({ children }: { children: string }) {
  return (
    <div className="flex min-h-16 items-center text-xs text-text-dim">
      {children}
    </div>
  );
}

function AreaChart({
  rows,
  config,
  gradientId,
  tone,
}: {
  rows: Array<Record<string, unknown>>;
  config: Record<string, unknown>;
  gradientId: string;
  tone: "accent" | "success";
}) {
  if (!rows.length) return <Empty>No values in this window.</Empty>;
  const values = rows.map((row) =>
    row.value === null ? null : Number(row.value ?? row.count ?? 0),
  );
  const { points, linePath, areaPath, baseline } = areaChartGeometry(
    values,
    300,
    72,
    rows.map((row, i) => Number(row.ts) || Date.parse(String(row.bucket)) || i),
  );
  const endMarkerPath = areaChartEndMarkerPath(points, baseline);
  const colorClass = tone === "success" ? "text-success" : "text-accent";
  return (
    <div className="mt-2">
      <svg
        viewBox="0 0 300 72"
        className={`h-24 w-full ${colorClass}`}
        preserveAspectRatio="none"
        role="img"
        aria-label="Metric trend area chart"
      >
        <defs>
          <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="currentColor" stopOpacity="0.38" />
            <stop offset="72%" stopColor="currentColor" stopOpacity="0.1" />
            <stop offset="100%" stopColor="currentColor" stopOpacity="0.02" />
          </linearGradient>
        </defs>
        <g className="text-border" opacity="0.65">
          {[10, 29, 48, 67].map((y) => (
            <line
              key={y}
              x1="0"
              x2="300"
              y1={y}
              y2={y}
              stroke="currentColor"
              strokeWidth="0.7"
              vectorEffect="non-scaling-stroke"
            />
          ))}
        </g>
        <path d={areaPath} fill={`url(#${gradientId})`} />
        <path
          d={linePath}
          fill="none"
          stroke="currentColor"
          strokeWidth="2.25"
          strokeLinecap="round"
          strokeLinejoin="round"
          vectorEffect="non-scaling-stroke"
        />
        <path
          d={endMarkerPath}
          fill="none"
          stroke="currentColor"
          strokeWidth="5.5"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
          aria-hidden="true"
        />
      </svg>
      <div className="flex justify-between text-[10px] text-text-dim">
        <span>{String(rows[0]?.bucket ?? "")}</span>
        <span>{formatMetric(values.at(-1) ?? null, config)}</span>
      </div>
    </div>
  );
}

function GoalProgressRows({
  goals,
  error,
  limit,
}: {
  goals?: Array<Record<string, any>>;
  error?: string;
  limit: number;
}) {
  if (error)
    return (
      <div className="mt-2 truncate text-[10px] text-error" title={error}>
        {error}
      </div>
    );
  if (!goals?.length) return null;
  return (
    <div className="mt-2 space-y-2 border-t border-border pt-2">
      {goals.slice(0, limit).map((goal) => {
        const progress = objectiveProgressWidth(goal.progress_percent);
        const actual =
          goal.actual_value == null
            ? "—"
            : formatObjectiveValue(goal.actual_value, goal.unit, goal.currency);
        const target = formatObjectiveValue(
          goal.target_value,
          goal.unit,
          goal.currency,
        );
        return (
          <div key={goal.target_id} className="min-w-0">
            <div className="flex items-center gap-2 text-[10px]">
              <span
                className="min-w-0 flex-1 truncate text-text-muted"
                title={`${goal.objective_name}: ${goal.name}`}
              >
                {goal.objective_name}: {goal.name}
              </span>
              <span className={`shrink-0 ${GOAL_TEXT[goalState(goal).tone]}`}>{goalState(goal).label}</span>
              <span className="shrink-0 tabular-nums text-text">
                {actual} · {goal.direction === "at_most" ? "≤" : "≥"} {target}
              </span>
            </div>
            {goal.error && (
              <div className="text-error text-[10px]">{goal.error}</div>
            )}
            <div
              className="mt-1 h-1 overflow-hidden rounded bg-bg-input"
              role="progressbar"
              aria-valuenow={progress}
              aria-valuemin={0}
              aria-valuemax={100}
            >
              <div
                className={`h-full ${GOAL_BAR[goalState(goal).tone]}`}
                style={{ width: `${progress}%` }}
              />
            </div>
          </div>
        );
      })}
    </div>
  );
}

function MetricCard({
  widget,
  data,
  filters,
  goalLimit,
}: {
  widget: DashboardWidget;
  data?: Record<string, any>;
  filters: Record<string, string>;
  goalLimit: number;
}) {
  const config = resolveMetricConfig(widget.config, filters);
  const aggregation = String(
    data?.aggregation ?? widget.config.aggregation ?? "",
  );
  const comparison =
    data?.comparison && typeof data.comparison === "object"
      ? data.comparison
      : null;
  const comparisonPercent =
    comparison && typeof comparison.change_percent === "number"
      ? comparison.change_percent
      : null;
  const comparisonChange =
    comparison && typeof comparison.change === "number"
      ? comparison.change
      : null;
  const comparisonPositive = (comparisonPercent ?? comparisonChange ?? 0) >= 0;
  return (
    <article className="min-w-0 rounded border border-border bg-bg-subtle/30 px-3 py-3">
      <div
        className="truncate text-[10px] font-bold uppercase tracking-wide text-text-dim"
        title={widget.title}
      >
        {widget.title}
      </div>
      {data?.error ? (
        <div
          className="mt-2 truncate text-xs text-error"
          title={String(data.error)}
        >
          {String(data.error)}
        </div>
      ) : (
        <>
          <div className="mt-1 truncate text-2xl font-semibold tabular-nums text-text">
            {data
              ? formatMetric(
                  data.value == null ? null : Number(data.value),
                  config,
                )
              : "—"}
          </div>
          <div className="mt-1 flex items-center gap-2 text-[10px] text-text-dim">
            {data?.window ? <span>{windowLabel(data.window)}</span> : aggregation && <span className="capitalize">{aggregation}</span>}
            {comparison &&
            (comparisonPercent != null || comparisonChange != null) ? (
              <span
                className={comparisonPositive ? "text-success" : "text-error"}
                title={`Previous value: ${formatMetric(Number(comparison.previous_value ?? 0), config)}`}
              >
                {comparisonText(comparison) || `${comparisonPositive ? "+" : "-"}${formatMetric(Math.abs(comparisonChange ?? 0), config)}`}
              </span>
            ) : (
              typeof data?.change_percent === "number" && (
                <span
                  className={
                    data.change_percent >= 0 ? "text-success" : "text-error"
                  }
                >
                  {data.change_percent >= 0 ? "+" : ""}
                  {data.change_percent.toFixed(1)}%
                </span>
              )
            )}
          </div>
          <GoalProgressRows
            goals={data?.goals}
            error={data?.goal_error}
            limit={goalLimit}
          />
        </>
      )}
    </article>
  );
}

function DetailCard({
  widget,
  data,
  filters,
  goalLimit,
  tone,
}: {
  widget: DashboardWidget;
  data?: Record<string, any>;
  filters: Record<string, string>;
  goalLimit: number;
  tone: "accent" | "success";
}) {
  const config = resolveMetricConfig(widget.config, filters);
  return (
    <article className="min-w-0 rounded border border-border px-3 py-3">
      <div className="flex items-center gap-2">
        <div className="truncate text-[10px] font-bold uppercase tracking-wide text-text-dim">
          {widget.title}
        </div>
        <span className="ml-auto text-[10px] text-text-dim">
          {String(config.window ?? "24h")}
        </span>
      </div>
      {data?.error ? (
        <div className="mt-3 truncate text-xs text-error">
          {String(data.error)}
        </div>
      ) : widget.type === "timeseries" && Array.isArray(data?.multi) ? (
        <div className="mt-2"><SeriesChart multi={data.multi} config={config} height={140} /></div>
      ) : widget.type === "timeseries" ? (
        <AreaChart
          rows={data?.series ?? []}
          config={config}
          gradientId={`analytics-area-${widget.id}`}
          tone={tone}
        />
      ) : widget.type === "feed" ? (
        <div className="mt-2 space-y-1.5">
          {(data?.events ?? []).slice(0, 5).map((event: any) => (
            <div
              key={event.id}
              className="flex items-center gap-2 border-t border-border pt-1.5 text-[10px]"
            >
              <span className="w-12 shrink-0 text-text-dim">
                {relativeTime(event.ts)}
              </span>
              <span className="truncate text-text-muted">
                {event.app}.{event.topic}
              </span>
            </div>
          ))}
          {data && !(data.events ?? []).length && (
            <Empty>No recent events.</Empty>
          )}
        </div>
      ) : widget.type === "table" ? (
        <div className="mt-2 overflow-x-auto"><table className="w-full text-[10px]"><thead><tr className="text-left text-text-dim"><th className="pb-1">{String(data?.by ?? "Group")}</th><th className="pb-1 text-right">{String(data?.aggregation ?? "value")}</th></tr></thead><tbody>{(data?.rows ?? []).slice(0, 10).map((row: any) => <tr key={String(row.group)} className="border-t border-border"><td className="py-1.5 text-text-muted">{row.group}</td><td className="py-1.5 text-right tabular-nums text-text">{formatMetric(Number(row.value), config)}</td></tr>)}</tbody></table></div>
      ) : (
        <div className="mt-2 space-y-1.5">
          {(data?.top ?? [])
            .slice(0, 5)
            .map((row: { value: unknown; count: number }) => (
              <div
                key={String(row.value)}
                className="flex items-center gap-2 text-[10px]"
              >
                <span className="min-w-0 flex-1 truncate text-text-muted">
                  {String(row.value ?? "—")}
                </span>
                <span className="tabular-nums text-text">
                  {row.count.toLocaleString()}
                </span>
              </div>
            ))}
          {data && !(data.top ?? []).length && (
            <Empty>No values in this window.</Empty>
          )}
        </div>
      )}
      <GoalProgressRows
        goals={data?.goals}
        error={data?.goal_error}
        limit={goalLimit}
      />
    </article>
  );
}

function ActivityFallback({ summary }: { summary: ActivitySummary | null }) {
  if (!summary)
    return (
      <div className="p-4">
        <Empty>Loading project activity…</Empty>
      </div>
    );
  return (
    <div className="min-h-0 flex-1 overflow-auto p-3">
      <div className="grid grid-cols-3 gap-2">
        {[
          ["Events", summary.total],
          ["Apps", summary.apps],
          ["Topics", summary.topics],
        ].map(([label, value]) => (
          <div
            key={String(label)}
            className="rounded border border-border px-3 py-2"
          >
            <div className="text-lg font-semibold tabular-nums text-text">
              {Number(value).toLocaleString()}
            </div>
            <div className="text-[9px] uppercase text-text-dim">{label}</div>
          </div>
        ))}
      </div>
      <div className="mt-3 space-y-1">
        {(summary.topics_list ?? []).slice(0, 4).map((topic) => (
          <div
            key={`${topic.app}:${topic.topic}`}
            className="flex items-center gap-2 text-[10px]"
          >
            <span className="min-w-0 flex-1 truncate text-text-muted">
              {topic.app}.{topic.topic}
            </span>
            <span className="tabular-nums text-text">
              {topic.count.toLocaleString()}
            </span>
          </div>
        ))}
      </div>
      {!summary.total && (
        <Empty>
          No analytics yet. Open Analytics to enable capture or tracking.
        </Empty>
      )}
    </div>
  );
}

function GlobalMetricCards({ results, full, interval, periodOf }: { results: GlobalMetricResult[]; full: boolean; interval: string; periodOf: (spec: GlobalMetricSpec) => string }) {
  if (!results.length) return null;
  return (
    <div className="min-h-0 flex-1 overflow-auto p-3" style={{ paddingBottom: 24 }}>
      <div className="grid gap-2" style={{ gridTemplateColumns: full ? "repeat(6, minmax(0, 1fr))" : "minmax(0, 1fr)" }}>
        {results.map(({ spec, data, error }) => {
          const config = {
            format: data?.format ?? data?.multi?.[0]?.format,
            currency: data?.currency ?? data?.multi?.[0]?.currency,
            unit: data?.unit,
            interval,
          };
          const title = data?.metric_label
            || (Array.isArray(data?.multi) ? data.multi.map((s: any) => s.label || s.key).join(" · ") : "")
            || spec.metrics.map((m) => m.key.replaceAll("_", " ")).join(" · ");
          // Full width: stats three to a row, charts and tables across.
          const span = !full ? undefined : spec.type === "stat" ? "span 2" : "1 / -1";
          const compare = comparisonText(data?.comparison);
          return (
            <article key={spec.id} className="min-w-0 rounded border border-border px-3 py-3" style={span ? { gridColumn: span } : undefined}>
              <div className="flex items-baseline gap-2"><div className="min-w-0 truncate text-[10px] font-bold uppercase tracking-wide text-text-dim">{title}</div>{spec.type !== "stat" && windowLabel(periodOf(spec)) ? <div className="ml-auto shrink-0 text-[10px] text-text-dim">{windowLabel(periodOf(spec))}</div> : null}</div>
              {error || data?.error ? (
                <div className="mt-2 truncate text-xs text-error" title={error || String(data?.error)}>{error || String(data?.error)}</div>
              ) : Array.isArray(data?.multi) ? (
                <div className="mt-2"><SeriesChart multi={data.multi} config={config} height={full ? 200 : 150} /></div>
              ) : spec.type === "timeseries" ? (
                <AreaChart rows={data?.series ?? []} config={config} gradientId={`analytics-global-${spec.id.replace(/[^\w-]/g, "-")}`} tone="accent" />
              ) : spec.type === "table" ? (
                <div className="mt-2 overflow-x-auto"><table className="w-full text-[10px]"><thead><tr className="text-left text-text-dim"><th className="pb-1">Project</th><th className="pb-1 text-right">Value</th></tr></thead><tbody>{(data?.rows ?? []).map((row: any) => <tr key={String(row.group)} className="border-t border-border"><td className="py-1.5 text-text-muted">{String(row.label ?? row.group)}</td><td className="py-1.5 text-right tabular-nums text-text">{formatMetric(Number(row.value), config)}</td></tr>)}</tbody></table></div>
              ) : (
                <>
                  <div className="mt-1 truncate text-2xl font-semibold tabular-nums text-text">{formatMetric(data?.value == null ? null : Number(data.value), config)}</div>
                  <div className="mt-0.5 truncate text-[10px] text-text-muted">{[windowLabel(data?.window), compare].filter(Boolean).join(" · ")}</div>
                </>
              )}
            </article>
          );
        })}
      </div>
    </div>
  );
}

export default function AnalyticsDashboardWidget(props: HostProps) {
  return <DashboardWidgetContent key={`${props.dashboardScope || "project"}:${props.projectId || "global"}`} {...props} />;
}
function DashboardWidgetContent(props: HostProps) {
  const appName = props.appName || "analytics";
  const globalMode = props.dashboardScope === "global";
  const projectID = props.projectId || "";
  const full = props.widgetSize === "full";
  const showTrends = settingBoolean(props.widgetSettings, "show_trends", true);
  const showGoals = settingBoolean(props.widgetSettings, "show_goals", true);
  const maxMetrics = Math.floor(
    Math.max(
      1,
      Math.min(6, settingNumber(props.widgetSettings, "max_metrics", 3)),
    ),
  );
  const globalMetrics = useMemo(() => parseGlobalMetrics(props.widgetSettings?.global_metrics), [props.widgetSettings]);
  const globalSettings = useMemo(() => {
    let tz = "UTC";
    try { tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch { /* keep UTC */ }
    return globalWidgetSettings(props.widgetSettings, tz);
  }, [props.widgetSettings]);
  const preferredDashboardID = Math.floor(
    settingNumber(props.widgetSettings, "dashboard_id", 0),
  );
  const storageKey = `apteva:analytics:dashboard-widget:${props.widgetId || projectID || "global"}`;
  const api = `/api/apps/${encodeURIComponent(appName)}`;
  const dashboardSequence = useRef(0);
  const listSequence = useRef(0);
  const querySequence = useRef(0);

  const [dashboards, setDashboards] = useState<Dashboard[]>([]);
  const [dashboardID, setDashboardID] = useState(0);
  const [dashboard, setDashboard] = useState<Dashboard | null>(null);
  const [widgetData, setWidgetData] = useState<
    Record<number, Record<string, any>>
  >({});
  const [filterValues, setFilterValues] = useState<Record<string, string>>({});
  const [filterOptions, setFilterOptions] = useState<
    Record<string, FilterOption[]>
  >({});
  const [fallback, setFallback] = useState<ActivitySummary | null>(
    props.preview ? PREVIEW_SUMMARY : null,
  );
  const [globalSummary, setGlobalSummary] = useState<GlobalSummary | null>(null);
  const [globalMetricResults, setGlobalMetricResults] = useState<GlobalMetricResult[]>([]);
  const [selectedGlobalProject, setSelectedGlobalProject] = useState("");
  const [globalPeriod, setGlobalPeriod] = useState("");
  // All projects gets no live app events, so global data reloads on the
  // host's periodic eventRevision bump and on this widget's own timer.
  const [globalTick, setGlobalTick] = useState(0);
  useEffect(() => {
    if (!globalMode || props.preview) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "hidden") setGlobalTick((tick) => tick + 1);
    }, 30000);
    return () => window.clearInterval(timer);
  }, [globalMode, props.preview]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const getJSON = useCallback(
    async <T,>(path: string): Promise<T> => {
      const scopedPath = globalMode ? `${api}${path}` : scopedAppURL(`${api}${path}`, projectID);
      const response = await fetch(scopedPath, {
        credentials: "same-origin",
      });
      if (!response.ok)
        throw new Error((await response.text()).trim() || response.statusText);
      return response.json();
    },
    [api, globalMode, projectID],
  );

  useEffect(() => {
    if (!globalMode || props.preview) return;
    let cancelled = false;
    const since = Date.now() - 24 * 3600_000;
    void getJSON<GlobalSummary>(
      `/global-summary?since=${since}&limit=6${selectedGlobalProject ? `&project_id=${encodeURIComponent(selectedGlobalProject)}` : ""}`,
    ).then((summary) => {
      if (cancelled) return;
      setGlobalSummary(summary);
      setFallback(summary);
    }).catch((reason) => {
      if (!cancelled) setError(reason instanceof Error ? reason.message : String(reason));
    });
    if (!globalMetrics.length) {
      setGlobalMetricResults([]);
    } else {
      void Promise.all(globalMetrics.map(async (spec): Promise<GlobalMetricResult> => {
        try {
          const response = await fetch(`${api}/global-query-widget`, {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              project_id: selectedGlobalProject || undefined,
              widget: withPeriod(globalMetricWidget(spec, globalSettings), globalPeriod, globalSettings.compare),
            }),
          });
          if (!response.ok) throw new Error((await response.text()).trim() || response.statusText);
          return { spec, data: await response.json() };
        } catch (reason) {
          return { spec, error: reason instanceof Error ? reason.message : String(reason) };
        }
      })).then(setGlobalMetricResults);
    }
    return () => { cancelled = true; };
  }, [api, getJSON, globalMetrics, globalSettings, globalPeriod, globalMode, props.preview, selectedGlobalProject, props.eventRevision, globalTick]);

  const loadDashboards = useCallback(async () => {
    if (globalMode || !projectID || props.preview) return;
    const sequence = ++listSequence.current;
    try {
      const result = await getJSON<{ dashboards: Dashboard[] }>("/dashboards");
      if (sequence !== listSequence.current) return;
      const rows = result.dashboards ?? [];
      setDashboards(rows);
      if (!rows.length) {
        setDashboardID(0);
        setDashboard(null);
        const since = Date.now() - 24 * 3600_000;
        setFallback(
          await getJSON<ActivitySummary>(`/summary?since=${since}&limit=6`),
        );
        return;
      }
      let storedID = 0;
      try {
        storedID = Number(window.localStorage.getItem(storageKey) || 0);
      } catch {
        /* storage is optional */
      }
      setDashboardID((current) =>
        selectDashboardID(rows, current || preferredDashboardID, storedID),
      );
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [getJSON, globalMode, preferredDashboardID, projectID, props.preview, storageKey]);

  useEffect(() => {
    void loadDashboards();
  }, [loadDashboards]);

  useEffect(() => {
    if (globalMode || !dashboardID || !projectID || props.preview) return;
    const sequence = ++dashboardSequence.current;
    querySequence.current++;
    try {
      window.localStorage.setItem(storageKey, String(dashboardID));
    } catch {
      /* storage is optional */
    }
    setLoading(true);
    getJSON<Dashboard>(`/dashboards/${dashboardID}`)
      .then((next) => {
        if (sequence !== dashboardSequence.current) return;
        setDashboard(next);
        setFilterValues(defaultDashboardFilters(next.config?.filters ?? []));
        setWidgetData({});
        setError("");
      })
      .catch((reason) => {
        if (sequence === dashboardSequence.current)
          setError(reason instanceof Error ? reason.message : String(reason));
      })
      .finally(() => {
        if (sequence === dashboardSequence.current) setLoading(false);
      });
  }, [dashboardID, getJSON, globalMode, projectID, props.preview, storageKey]);

  const filters = dashboard?.config?.filters ?? [];
  useEffect(() => {
    if (!filters.length || props.preview) {
      setFilterOptions({});
      return;
    }
    let cancelled = false;
    void Promise.all(
      filters.map(async (filter) => {
        const configured = asOptions(filter.options);
        if (configured.length || !filter.source)
          return [filter.key, configured] as const;
        const rows = await getJSON<{ options: FilterOption[] }>(
          `/dashboard-filter-options?filter=${encodeURIComponent(JSON.stringify(filter))}`,
        );
        return [filter.key, rows.options ?? []] as const;
      }),
    )
      .then((pairs) => {
        if (!cancelled) setFilterOptions(Object.fromEntries(pairs));
      })
      .catch(() => {
        /* keep static/default choices when discovery is unavailable */
      });
    return () => {
      cancelled = true;
    };
  }, [dashboard?.id, getJSON, props.preview]);

  const visibleWidgets = useMemo(() => {
    const widgets = [...(dashboard?.widgets ?? [])].sort(
      (a, b) => a.position - b.position || a.id - b.id,
    );
    const stats = widgets
      .filter((widget) => widget.type === "stat")
      .slice(0, maxMetrics);
    const details = showTrends
      ? widgets
          .filter((widget) => widget.type !== "stat")
          .slice(0, full ? 4 : 1)
      : [];
    return [...stats, ...details];
  }, [dashboard, full, maxMetrics, showTrends]);

  const displayData = useMemo(
    () =>
      dedupeWidgetGoals(
        visibleWidgets.map((widget) => widget.id),
        widgetData,
      ),
    [visibleWidgets, widgetData],
  );

  const refresh = useCallback(async () => {
    if (globalMode || !dashboard || !projectID || props.preview) return;
    const sequence = ++querySequence.current;
    try {
      const payload = await getJSON<{
        widgets?: Array<{
          widget_id: number;
          data?: Record<string, unknown>;
          error?: string;
        }>;
      }>(
        `/query-dashboard?dashboard_id=${dashboard.id}&include_goals=${showGoals}&widget_ids=${encodeURIComponent(JSON.stringify(visibleWidgets.map((w) => w.id)))}&filters=${encodeURIComponent(JSON.stringify(requestFilters(filterValues)))}`,
      );
      if (sequence !== querySequence.current) return;
      setWidgetData(batchResultsByID(payload.widgets ?? []));
      setError("");
    } catch (reason) {
      if (sequence === querySequence.current)
        setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [
    dashboard,
    filterValues,
    getJSON,
    globalMode,
    projectID,
    props.preview,
    showGoals,
    visibleWidgets,
  ]);

  useEffect(() => {
    void refresh();
    return () => {
      querySequence.current++;
    };
  }, [refresh]);
  const queuedRefresh = useLiveRefresh(refresh);
  useEffect(() => {
    queuedRefresh();
  }, [props.eventRevision, queuedRefresh]);
  useEffect(() => {
    if (globalMode || props.preview) return;
    const timer = window.setInterval(async () => {
      if (document.visibilityState === "hidden") return;
      await loadDashboards();
      if (dashboardID) {
        const sequence = ++dashboardSequence.current;
        try {
          const next = await getJSON<Dashboard>(`/dashboards/${dashboardID}`);
          if (sequence === dashboardSequence.current)
            setDashboard((current) =>
              JSON.stringify(current) === JSON.stringify(next) ? current : next,
            );
        } catch (reason) {
          setError(reason instanceof Error ? reason.message : String(reason));
        }
      }
    }, 30000);
    return () => {
      window.clearInterval(timer);
      dashboardSequence.current++;
      listSequence.current++;
    };
  }, [globalMode, props.preview, dashboardID, getJSON, loadDashboards]);

  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden rounded border border-border bg-bg-card">
      <header className="flex shrink-0 items-center gap-3 border-b border-border px-4 py-3">
          <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h2 className="truncate text-sm font-bold text-text">
              {dashboard?.name || "Analytics"}
            </h2>
            <span className="rounded border border-success/25 bg-success/10 px-1.5 py-0.5 text-[8px] font-bold uppercase text-success">
              Live
            </span>
          </div>
          <p className="mt-0.5 truncate text-[10px] text-text-dim">
            {dashboard?.description || "Project activity and saved metrics"}
          </p>
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-2">
          {globalMode && globalMetrics.length ? (
            <label className="flex items-center gap-1 text-[10px] text-text-muted">
              Period
              <select
                aria-label="Analytics period"
                value={globalPeriod}
                onChange={(event) => setGlobalPeriod(event.target.value)}
                className="max-w-48 rounded border border-border bg-bg-input px-2 py-1 text-[10px] text-text"
              >
                {periodOptions(defaultPeriodLabel(globalMetrics, globalSettings)).map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
          ) : null}
          {globalMode && globalSummary?.projects?.length ? (
            <select
              aria-label="Analytics project"
              value={selectedGlobalProject}
              onChange={(event) => setSelectedGlobalProject(event.target.value)}
              className="max-w-40 rounded border border-border bg-bg-input px-2 py-1 text-[10px] text-text"
            >
              <option value="">All projects</option>
              {globalSummary.projects.map((project) => (
                <option key={project.id} value={project.id}>{project.name || project.id}</option>
              ))}
            </select>
          ) : null}
          {dashboards.length > 1 && (
            <select
              aria-label="Analytics dashboard"
              value={dashboardID}
              onChange={(event) => setDashboardID(Number(event.target.value))}
              className="max-w-40 rounded border border-border bg-bg-input px-2 py-1 text-[10px] text-text"
            >
              {dashboards.map((item) => (
                <option key={item.id} value={item.id}>
                  {item.name}
                </option>
              ))}
            </select>
          )}
          <a
            href={`/apps/${encodeURIComponent(appName)}/page`}
            className="text-[10px] text-text-muted hover:text-text"
          >
            Open →
          </a>
        </div>
      </header>

      {!!filters.length && (
        <nav
          className="flex shrink-0 gap-2 overflow-x-auto border-b border-border px-4 py-2"
          aria-label="Dashboard filters"
        >
          {filters.map((filter) => {
            const discovered = filterOptions[filter.key] ?? [];
            const options = discovered.length
              ? discovered
              : filter.type === "date_window"
                ? (Array.isArray(filter.options) && filter.options.length ? asOptions(filter.options) : WINDOW_OPTIONS)
                : asOptions(filter.options);
            return (
              <label
                key={filter.key}
                className="flex shrink-0 items-center gap-1.5 text-[9px] text-text-dim"
              >
                <span>{filter.label || filter.key}</span>
                <FilterControl
                  label={filter.label || filter.key}
                  type={filter.type}
                  value={filterValues[filter.key] || filter.default || "all"}
                  options={options}
                  onChange={(value) =>
                    setFilterValues((current) => ({
                      ...current,
                      [filter.key]: value,
                    }))
                  }
                />
              </label>
            );
          })}
        </nav>
      )}

      {error && (
        <div className="mx-3 mt-3 rounded border border-error/30 bg-error/10 px-3 py-2 text-[10px] text-error">
          {error}
        </div>
      )}
      {globalMode && globalMetricResults.length ? (
        <GlobalMetricCards results={globalMetricResults} full={full} interval={globalPeriod ? "auto" : globalSettings.interval} periodOf={(spec) => globalPeriod || spec.window || globalSettings.window} />
      ) : !dashboard ? (
        <ActivityFallback summary={fallback} />
      ) : loading ? (
        <div className="p-4">
          <Empty>Loading dashboard…</Empty>
        </div>
      ) : !visibleWidgets.length ? (
        <div className="p-4">
          <Empty>This dashboard has no widgets yet.</Empty>
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto p-3">
          <div
            className="grid gap-2"
            style={{
              gridTemplateColumns: `repeat(${Math.max(1, Math.min(3, visibleWidgets.filter((widget) => widget.type === "stat").length))}, minmax(0, 1fr))`,
            }}
          >
            {visibleWidgets
              .filter((widget) => widget.type === "stat")
              .map((widget) => (
                <MetricCard
                  key={widget.id}
                  widget={widget}
                  data={displayData[widget.id]}
                  filters={filterValues}
                  goalLimit={full ? 10 : 1}
                />
              ))}
          </div>
          {showTrends && (
            <div
              className={`mt-2 grid gap-2 ${full ? "grid-cols-2" : "grid-cols-1"}`}
            >
              {visibleWidgets
                .filter((widget) => widget.type !== "stat")
                .map((widget, index) => (
                  <DetailCard
                    key={widget.id}
                    widget={widget}
                    data={displayData[widget.id]}
                    filters={filterValues}
                    goalLimit={full ? 10 : 1}
                    tone={index % 2 === 0 ? "accent" : "success"}
                  />
                ))}
            </div>
          )}
        </div>
      )}
    </section>
  );
}
