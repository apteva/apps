// Dashboards: saved charts, their filters, and creating new ones.
import { useCallback, useEffect, useRef, useState } from "react";
import { Pencil } from "lucide-react";
import { useAppEvents } from "./use-app-events";
import { useLiveRefresh } from "./use-live-refresh";
import { analyticsRequest, WidgetEditor } from "./Management";
import { FilterControl, requestFilters } from "./FilterControl";
import {
  batchResultsByID, comparisonText, formatMetric, formatObjectiveValue, isCurrentRequest,
  objectiveMatchesMetric, objectiveProgressWidth, objectiveTargetIDs, partitionDashboardWidgets, resolveMetricConfig,
  resolvedWindow, windowLabel, WINDOW_OPTIONS,
} from "./dashboard-ui";
import { describeQuery, goalPace, periodName, widgetGoal } from "./goal-ui";
import { barTone, GoalForm, StateLabel } from "./Objectives";
import SeriesChart from "./SeriesChart";
import TrendChart from "./TrendChart";
import FlowTemplateForm from "./FlowTemplateForm";
import { button, ConfirmButton, Empty, errorText, EventFeed, input, primary, Problem, TopBars } from "./parts";
import type { Dashboard, DashboardFilter, DashboardGoalProgress, DashboardWidget, Objective, ObjectiveTargetChoice } from "./types";

function GoalProgressRows({
  goals,
  error,
  compact = false,
}: {
  goals?: DashboardGoalProgress[];
  error?: string;
  compact?: boolean;
}) {
  if (error)
    return (
      <div className="text-error text-xs" role="alert">
        {error}
      </div>
    );
  if (!goals?.length) return null;
  return (
    <div className="flex flex-col gap-2 border-t border-border pt-2">
      {goals.slice(0, compact ? 1 : 10).map((goal) => {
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
            <div className="flex items-center gap-2 text-xs">
              <span
                className="truncate text-text-muted"
                title={`${goal.objective_name}: ${goal.name}`}
              >
                {goal.objective_name}: {goal.name}
              </span>
              <StateLabel progress={goal} />
              <span className="ml-auto shrink-0 tabular-nums text-text">
                {actual} · {goal.direction === "at_most" ? "≤" : "≥"} {target}
              </span>
            </div>
            <div
              className="mt-1 h-1.5 overflow-hidden rounded bg-bg-input"
              role="progressbar"
              aria-valuenow={progress}
              aria-valuemin={0}
              aria-valuemax={100}
            >
              <div
                className={`h-full ${barTone(goal)}`}
                style={{ width: `${progress}%` }}
              />
            </div>
            {!compact && (
              <div className="mt-1 flex items-center justify-between text-xs text-text-dim">
                <span>
                  {periodName(goal.period_start, goal.period_end, goal.repeat, goal.timezone)}
                </span>
                <span>{goal.error || goalPace(goal)}</span>
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

function GoalPicker({
  widget,
  targets,
  onChange,
  onNew,
}: {
  widget: DashboardWidget;
  targets: ObjectiveTargetChoice[];
  onNew?: () => void;
  onChange: (ids: number[]) => void;
}) {
  const selected = objectiveTargetIDs(widget.config);
  const ordered = [...targets].sort(
    (a, b) =>
      Number(objectiveMatchesMetric(widget.config, b.query)) -
        Number(objectiveMatchesMetric(widget.config, a.query)) ||
      a.objective_name.localeCompare(b.objective_name) ||
      a.name.localeCompare(b.name),
  );
  return (
    <details className="relative">
      <summary className="cursor-pointer select-none text-xs text-text-dim hover:text-text">
        Goals{selected.length ? ` (${selected.length})` : ""}
      </summary>
      <div className="absolute right-0 z-20 mt-1 max-h-64 w-72 overflow-auto rounded border border-border bg-bg-card p-2 shadow-lg">
        {onNew && (
          <button type="button" className={button + " w-full mb-2"} onClick={(e) => { e.currentTarget.closest("details")?.removeAttribute("open"); onNew(); }}>
            Set a goal for this
          </button>
        )}
        {!ordered.length ? (
          <div className="p-2 text-xs text-text-dim">
            No goals to link yet.
          </div>
        ) : (
          ordered.map((target) => {
            const suggested = objectiveMatchesMetric(
              widget.config,
              target.query,
            );
            return (
              <label
                key={target.id}
                className="flex cursor-pointer items-start gap-2 rounded px-2 py-1.5 text-xs hover:bg-bg-hover"
              >
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={selected.includes(target.id)}
                  onChange={(event) =>
                    onChange(
                      event.target.checked
                        ? [...selected, target.id]
                        : selected.filter((id) => id !== target.id),
                    )
                  }
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-text">
                    {target.objective_name}: {target.name}
                  </span>
                  <span className="block truncate text-text-dim">
                    {describeQuery(target.query)}
                  </span>
                </span>
                {suggested && (
                  <span className="shrink-0 text-xs text-accent">
                    Match
                  </span>
                )}
              </label>
            );
          })
        )}
      </div>
    </details>
  );
}

function filterList(dashboard: Dashboard | null): DashboardFilter[] {
  return Array.isArray(dashboard?.config?.filters)
    ? dashboard.config!.filters!
    : [];
}

function initialFilterValues(
  filters: DashboardFilter[],
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const filter of filters) {
    out[filter.key] =
      filter.default || (filter.type === "date_window" ? "90d" : "all");
  }
  return out;
}

function staticFilterOptions(
  filter: DashboardFilter,
): Array<{ value: string; label: string }> {
  if (filter.type === "date_window" && !(Array.isArray(filter.options) && filter.options.length)) {
    return WINDOW_OPTIONS;
  }
  if (!Array.isArray(filter.options)) return [];
  return filter.options.map((option) =>
    typeof option === "string"
      ? { value: option, label: option }
      : { value: option.value, label: option.label || option.value },
  );
}

const WIDGET_TYPES: Array<[DashboardWidget["type"], string]> = [
  ["stat", "Single number"], ["timeseries", "Chart over time"], ["top", "Top values"],
  ["breakdown", "Breakdown"], ["table", "Table"], ["feed", "Recent events"],
];

function newWidget(type: DashboardWidget["type"], position: number, web: boolean): Partial<DashboardWidget> {
  const from = web ? { topic: "page_view" } : {};
  const noun = web ? "Page views" : "Events";
  const by = web ? "props.path" : "topic";
  switch (type) {
    case "stat":
      return { type, title: noun, position, config: { ...from, window: "7d", aggregation: "count", format: "number", comparison: "previous_period" } };
    case "timeseries":
      return { type, title: `${noun} per day`, position, config: { ...from, window: "30d", interval: "day", aggregation: "count", format: "number" } };
    case "top":
      return { type, title: web ? "Top pages" : "Top events", position, config: { ...from, window: "7d", by, limit: 8 } };
    case "breakdown":
      return { type, title: web ? "Devices" : "Events by app", position, config: { ...from, window: "7d", by: web ? "props.device" : "app", limit: 5 } };
    case "table":
      return { type, title: `${noun} table`, position, config: { ...from, window: "7d", by, aggregation: "count", format: "number" } };
    default:
      return { type: "feed", title: "Recent events", position, config: { ...from, window: "24h", limit: 20 } };
  }
}

function WidgetBody({ widget, data, config }: { widget: DashboardWidget; data: any; config: Record<string, any> }) {
  if (!data) return <Empty label="Loading" />;
  if (data.error) return <Problem text={String(data.error)} />;
  switch (widget.type) {
    case "stat":
      return (
        <div>
          <div className="text-text font-semibold tabular-nums" style={{ fontSize: 30, lineHeight: 1.1 }}>
            {formatMetric(data.value ?? null, config)}
          </div>
          {data.comparison && <div className="text-text-muted text-xs mt-2">{comparisonText(data.comparison)}</div>}
        </div>
      );
    case "timeseries":
      if (Array.isArray(data.multi)) return <SeriesChart multi={data.multi} config={config} />;
      return data.series?.length
        ? <TrendChart rows={data.series} config={config as any} gradientId={`dashboard-trend-${widget.id}`} />
        : <Empty label="No events in this period." />;
    case "table":
      if (!data.rows?.length) return <Empty label="No events in this period." />;
      return (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead><tr className="text-left text-text-dim text-xs">
              <th className="pb-2 font-normal">{String(data.by ?? "").replace(/^props\./, "")}</th>
              <th className="pb-2 font-normal text-right">{data.metric_label || data.metric || data.aggregation}</th>
              {data.aggregation !== "count" && <th className="pb-2 font-normal text-right">Events</th>}
            </tr></thead>
            <tbody>{data.rows.map((row: any) => (
              <tr key={String(row.group)} className="border-t border-border">
                <td className="py-2 text-text">{row.group}</td>
                <td className="py-2 text-right tabular-nums text-text">
                  {row.error ? <span className="text-error text-xs">{row.error}</span> : formatMetric(row.value, config)}
                </td>
                {data.aggregation !== "count" && <td className="py-2 text-right tabular-nums text-text-dim">{row.count}</td>}
              </tr>
            ))}</tbody>
          </table>
        </div>
      );
    case "feed":
      return <EventFeed rows={data.events ?? []} />;
    default:
      return <TopBars rows={data.top ?? []} />;
  }
}

function WidgetView({ project, widget, data, filters, filterKeys, objectiveTargets, editing, setEditing, onChanged, onGoalLinksChange }: {
  project: string;
  widget: DashboardWidget;
  data: any;
  filters: Record<string, string>;
  filterKeys: DashboardFilter[];
  objectiveTargets: ObjectiveTargetChoice[];
  editing: boolean;
  setEditing: (open: boolean) => void;
  onChanged: () => void;
  onGoalLinksChange: (ids: number[]) => void;
}) {
  const [settingGoal, setSettingGoal] = useState(false);
  const single = !Array.isArray(widget.config.series);
  return (
    <section className="border border-border rounded p-4 flex flex-col gap-3 min-w-0" style={editing || settingGoal ? { gridColumn: "1 / -1" } : undefined}>
      <div className="flex items-start gap-3">
        <div className="min-w-0">
          <h3 className="text-text text-sm font-medium truncate" title={widget.title}>{widget.title}</h3>
          <div className="text-text-dim text-xs">{windowLabel(resolvedWindow(widget.config, filters))}</div>
        </div>
        <div className="ml-auto flex items-center gap-3 shrink-0">
          {(widget.type === "stat" || widget.type === "timeseries") && (
            <GoalPicker widget={widget} targets={objectiveTargets} onChange={onGoalLinksChange} onNew={single ? () => setSettingGoal(true) : undefined} />
          )}
          <button type="button" aria-label="Edit widget" aria-expanded={editing} title="Edit widget" onClick={() => setEditing(!editing)}
            className="w-7 h-7 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-text">
            <Pencil size={13} />
          </button>
        </div>
      </div>
      <WidgetBody widget={widget} data={data} config={resolveMetricConfig(widget.config, filters)} />
      <GoalProgressRows goals={data?.goals} error={data?.goal_error} />
      {settingGoal && (
        <GoalForm
          project={project}
          initial={{ name: widget.title, config: widgetGoal(widget.config, filters) }}
          onClose={() => setSettingGoal(false)}
          onSaved={(goal) => onGoalLinksChange([...objectiveTargetIDs(widget.config), ...goal.targets.map((t) => t.id)])}
        />
      )}
      {editing && (
        <WidgetEditor project={project} widget={widget} filters={filterKeys} onClose={() => setEditing(false)} onSaved={onChanged} />
      )}
    </section>
  );
}

function NewDashboard({ projectId, onCreated, onCancel }: { projectId: string; onCreated: (id: number) => void; onCancel?: () => void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [flow, setFlow] = useState(false);
  const create = async (body: Record<string, unknown>) => {
    setBusy(true);
    setError("");
    try {
      onCreated((await analyticsRequest(projectId, "/dashboards", "POST", { project_id: projectId, ...body })).id);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  if (flow) return <FlowTemplateForm projectId={projectId} onCancel={() => setFlow(false)} onApplied={onCreated} />;
  const templates: Array<[string, string, () => void]> = [
    ["Website traffic", "Page views, active sessions, top pages and devices, from the tracking tag.", () => void create({ template: "website_traffic" })],
    ["Money in / out", "Money in, money out and net by month, from the apps you choose.", () => setFlow(true)],
    ["Patreon overview", "Earnings, members and traffic, from the Patreon app.", () => void create({ template: "patreon_overview" })],
  ];
  return (
    <section className="flex flex-col gap-4">
      <div className="flex items-center gap-3">
        <h2 className="text-text font-medium">New dashboard</h2>
        {onCancel && <button type="button" className={button + " ml-auto"} onClick={onCancel}>Cancel</button>}
      </div>
      <Problem text={error} />
      <form className="border border-border rounded p-4 flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); void create({ name }); }}>
        <label className="flex flex-col gap-1 text-xs text-text-dim flex-1" style={{ minWidth: 200 }}>
          Name
          <input aria-label="New dashboard name" className={input} value={name} onChange={(e) => setName(e.target.value)} required />
        </label>
        <button className={primary} disabled={busy}>Create dashboard</button>
      </form>
      <div className="text-text-muted text-sm">Or start from a template</div>
      <div className="grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 220px), 1fr))" }}>
        {templates.map(([title, text, use]) => (
          <div key={title} className="border border-border rounded p-4 flex flex-col gap-2 items-start">
            <div className="text-text text-sm font-medium">{title}</div>
            <p className="text-text-muted text-xs flex-1">{text}</p>
            <button type="button" aria-label={`Use ${title}`} className={button} disabled={busy} onClick={use}>Use template</button>
          </div>
        ))}
      </div>
    </section>
  );
}

export default function DashboardsTab({ projectId }: { projectId: string }) {
  const [dashboards, setDashboards] = useState<Dashboard[] | null>(null);
  const [selectedId, setSelectedId] = useState(0);
  const [selected, setSelected] = useState<Dashboard | null>(null);
  const [creating, setCreating] = useState(false);
  const [renaming, setRenaming] = useState<string | null>(null);
  const [editing, setEditing] = useState(0);
  const [web, setWeb] = useState(false);
  const [widgetData, setWidgetData] = useState<Record<number, any>>({});
  const [filterValues, setFilterValues] = useState<Record<string, string>>({});
  const [filterOptions, setFilterOptions] = useState<Record<string, Array<{ value: string; label: string; count?: number }>>>({});
  const [objectiveTargets, setObjectiveTargets] = useState<ObjectiveTargetChoice[]>([]);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const dashboardRequest = useRef(0);
  const widgetRequest = useRef(0);
  const filterRequest = useRef(0);
  const attempt = async (fn: () => Promise<unknown>) => {
    setError("");
    try { await fn(); } catch (e) { setError(errorText(e)); }
  };

  const loadList = useCallback(async () => {
    const rows: Dashboard[] = (await analyticsRequest(projectId, "/dashboards")).dashboards ?? [];
    setDashboards(rows);
    setSelectedId((current) => rows.some((d) => d.id === current) ? current : rows[0]?.id ?? 0);
  }, [projectId]);

  // Goals are optional here: without them the widgets still work.
  const loadGoals = useCallback(() => {
    analyticsRequest(projectId, "/objectives?limit=500").then((r) => setObjectiveTargets(
      (r.objectives ?? []).flatMap((o: Objective) => o.targets.map((t) => ({ ...t, objective_name: o.name, objective_status: o.status }))),
    )).catch(() => {});
  }, [projectId]);

  // keep: the same dashboard after an edit, so the viewer's filters stay.
  const loadDashboard = useCallback(async (id: number, keep = false) => {
    const sequence = ++dashboardRequest.current;
    widgetRequest.current++;
    if (!keep) {
      setSelected(null);
      setWidgetData({});
      setEditing(0);
      setRenaming(null);
    }
    if (!id) return;
    try {
      const d: Dashboard = await analyticsRequest(projectId, `/dashboards/${id}`);
      if (!isCurrentRequest(sequence, dashboardRequest.current)) return;
      const initial = initialFilterValues(filterList(d));
      setFilterValues((current) => keep
        ? Object.fromEntries(Object.entries(initial).map(([key, value]) => [key, current[key] ?? value]))
        : initial);
      setSelected(d);
      setError("");
    } catch (e) {
      if (isCurrentRequest(sequence, dashboardRequest.current)) setError(errorText(e));
    }
  }, [projectId]);

  const loadFilterOptions = useCallback(async (d: Dashboard | null) => {
    const sequence = ++filterRequest.current;
    const pairs = await Promise.all(filterList(d).map(async (filter) => {
      const fixed = staticFilterOptions(filter);
      if (fixed.length || !filter.source) return [filter.key, fixed] as const;
      const rows = await analyticsRequest(projectId, `/dashboard-filter-options?filter=${encodeURIComponent(JSON.stringify(filter))}`)
        .then((r) => r.options ?? [], () => []);
      return [filter.key, rows] as const;
    }));
    if (isCurrentRequest(sequence, filterRequest.current)) setFilterOptions(Object.fromEntries(pairs));
  }, [projectId]);

  const refreshWidgets = useCallback(async (d: Dashboard | null, filters: Record<string, string>) => {
    if (!d?.widgets?.length) return;
    const sequence = ++widgetRequest.current;
    setRefreshing(true);
    try {
      const payload = await analyticsRequest(projectId, `/query-dashboard?dashboard_id=${d.id}&include_goals=true&filters=${encodeURIComponent(JSON.stringify(requestFilters(filters)))}`);
      if (!isCurrentRequest(sequence, widgetRequest.current)) return;
      setWidgetData(batchResultsByID(Array.isArray(payload.widgets) ? payload.widgets : []));
      setError("");
    } catch (e) {
      if (isCurrentRequest(sequence, widgetRequest.current)) setError(errorText(e));
    } finally {
      if (isCurrentRequest(sequence, widgetRequest.current)) setRefreshing(false);
    }
  }, [projectId]);

  useEffect(() => {
    loadList().catch((e) => { setDashboards([]); setError(errorText(e)); });
    analyticsRequest(projectId, "/dimensions").then((d) => setWeb((d.topics ?? []).includes("page_view"))).catch(() => {});
    loadGoals();
  }, [loadList, loadGoals, projectId]);
  useEffect(() => { void loadDashboard(selectedId); }, [selectedId, loadDashboard]);
  useEffect(() => { void loadFilterOptions(selected); }, [selected, loadFilterOptions]);
  useEffect(() => { void refreshWidgets(selected, filterValues); }, [filterValues, selected, refreshWidgets]);
  const queueRefresh = useLiveRefresh(() => refreshWidgets(selected, filterValues));
  useAppEvents("analytics", projectId, queueRefresh);

  const open = (id: number) => { setCreating(false); setSelectedId(id); };
  const changed = () => { if (selected) void loadDashboard(selected.id, true); };
  const filters = filterList(selected);
  const { stats, charts } = partitionDashboardWidgets(selected?.widgets ?? []);
  const isNew = creating || dashboards?.length === 0;
  const view = (widget: DashboardWidget) => (
    <WidgetView
      key={widget.id}
      project={projectId}
      widget={widget}
      data={widgetData[widget.id]}
      filters={filterValues}
      filterKeys={filters}
      objectiveTargets={objectiveTargets}
      editing={editing === widget.id}
      setEditing={(on) => setEditing(on ? widget.id : 0)}
      onChanged={changed}
      onGoalLinksChange={(ids) => void attempt(async () => {
        await analyticsRequest(projectId, `/widgets/${widget.id}`, "PUT", { ...widget, config: { ...widget.config, objective_target_ids: ids } });
        changed();
        loadGoals();
      })}
    />
  );

  return (
    <div className="analytics-dashboard-shell flex-1 min-h-0 flex">
      <style>{`
        .analytics-dashboard-sidebar { width: 220px; flex-shrink: 0; }
        .analytics-stat-grid { grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); }
        .analytics-chart-grid { grid-template-columns: repeat(auto-fit, minmax(min(100%, 380px), 1fr)); }
        @media (max-width: 760px) {
          .analytics-dashboard-shell { flex-direction: column; }
          .analytics-dashboard-sidebar { width: 100%; max-height: 150px; overflow: auto; border-right: 0; border-bottom: 1px solid var(--color-border); }
        }
      `}</style>
      {!!dashboards?.length && (
        <aside className="analytics-dashboard-sidebar border-r border-border p-3 flex flex-col gap-1 overflow-auto">
          <button type="button" onClick={() => setCreating(true)} className={button + " mb-2 shrink-0"}>New dashboard</button>
          {dashboards.map((d) => {
            const current = !creating && selectedId === d.id;
            return (
              <button key={d.id} type="button" aria-current={current ? "page" : undefined} onClick={() => open(d.id)} title={d.name}
                className={"shrink-0 text-left px-2 py-1.5 text-sm rounded truncate " + (current ? "bg-bg-hover text-text font-medium" : "text-text-muted hover:text-text")}>
                {d.name}
              </button>
            );
          })}
        </aside>
      )}
      <main className="flex-1 min-w-0 min-h-0 overflow-auto p-4 flex flex-col gap-4">
        <Problem text={error} />
        {isNew ? (
          <NewDashboard
            projectId={projectId}
            onCancel={dashboards?.length ? () => setCreating(false) : undefined}
            onCreated={(id) => void attempt(async () => { await loadList(); if (id) open(id); else setCreating(false); })}
          />
        ) : !selected ? <Empty label={error ? "" : "Loading"} /> : (
          <>
            <div className="flex items-center gap-2 flex-wrap">
              {renaming !== null ? (
                <form className="flex items-center gap-2" onSubmit={(e) => {
                  e.preventDefault();
                  void attempt(async () => {
                    await analyticsRequest(projectId, `/dashboards/${selected.id}`, "PUT", { ...selected, name: renaming });
                    setRenaming(null);
                    await Promise.all([loadDashboard(selected.id, true), loadList()]);
                  });
                }}>
                  <input aria-label="Dashboard name" autoFocus required className={input} value={renaming} onChange={(e) => setRenaming(e.target.value)} />
                  <button className={primary}>Save name</button>
                  <button type="button" className={button} onClick={() => setRenaming(null)}>Cancel</button>
                </form>
              ) : (
                <h2 className="text-text font-medium text-lg min-w-0 truncate">{selected.name}</h2>
              )}
              <div className="ml-auto flex items-center gap-2 flex-wrap">
                {renaming === null && <button type="button" className={button} onClick={() => setRenaming(selected.name)}>Rename</button>}
                <ConfirmButton label="Delete dashboard" question="Delete it with all its widgets?" onConfirm={() => void attempt(async () => {
                  await analyticsRequest(projectId, `/dashboards/${selected.id}`, "DELETE");
                  await loadList();
                })} />
                <button type="button" className={button} disabled={refreshing} onClick={() => void refreshWidgets(selected, filterValues)}>Refresh</button>
                <select aria-label="Add widget" value="" className={input} onChange={(e) => {
                  const type = e.target.value as DashboardWidget["type"];
                  void attempt(async () => {
                    const made = await analyticsRequest(projectId, `/dashboards/${selected.id}/widgets`, "POST", newWidget(type, selected.widgets?.length ?? 0, web));
                    await loadDashboard(selected.id, true);
                    if (made?.id) setEditing(made.id);
                  });
                }}>
                  <option value="" disabled>Add widget</option>
                  {WIDGET_TYPES.map(([type, label]) => <option key={type} value={type}>{label}</option>)}
                </select>
              </div>
            </div>
            {filters.length > 0 && (
              <div className="flex items-center gap-3 flex-wrap">
                {filters.map((filter) => (
                  <label key={filter.key} className="flex items-center gap-1.5 text-xs">
                    <span className="text-text-dim">{filter.label}</span>
                    <FilterControl
                      label={filter.label}
                      type={filter.type}
                      value={filterValues[filter.key] ?? filter.default ?? "all"}
                      options={filterOptions[filter.key] ?? []}
                      onChange={(value) => setFilterValues((current) => ({ ...current, [filter.key]: value }))}
                    />
                  </label>
                ))}
              </div>
            )}
            {!selected.widgets?.length && <Empty label="This dashboard is empty. Choose Add widget to put a number or a chart on it." />}
            {stats.length > 0 && <div className="analytics-stat-grid grid gap-4">{stats.map(view)}</div>}
            {charts.length > 0 && <div className="analytics-chart-grid grid gap-4">{charts.map(view)}</div>}
          </>
        )}
      </main>
    </div>
  );
}
