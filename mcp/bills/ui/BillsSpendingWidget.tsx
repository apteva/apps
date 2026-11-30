// BillsSpendingWidget - Bills' dashboard Home widget. Headline numbers
// (this month, the period, unpaid, overdue), spending per month and the
// vendors paid most. On the All projects Home it adds up every project the
// viewer can see, with a project filter. Spending is bill payments recorded,
// net of vendor refunds and reversals; money is shown one currency at a time.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  formatMoney,
  spendingAPIURL,
  spendingDelta,
  spendingIsGlobal,
  spendingMonthLabel,
  spendingPageLink,
  spendingPeriodLabel,
  spendingPreferences,
  spendingProjectColor,
  type SpendingHostProps,
  type SpendingResponse,
  type SpendingResponseProject,
  type SpendingStats,
} from "./spending";

// Global scope gets no live app events, so it polls on its own.
const projectRefreshMs = 120000;
const globalRefreshMs = 60000;
const chartHeight = 80;

async function readJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const response = await fetch(url, { credentials: "same-origin", signal });
  if (!response.ok) {
    const body = (await response.text().catch(() => "")).trim();
    let detail = body;
    try {
      const parsed = JSON.parse(body) as { error?: string };
      if (parsed.error) detail = parsed.error;
    } catch {}
    throw new Error(detail || `Request failed (${response.status})`);
  }
  return response.json() as Promise<T>;
}

function Tile({ id, label, value, note, alert }: { id: string; label: string; value: string; note: string; alert?: boolean }) {
  return (
    <div className="min-w-0 rounded-md border border-border bg-bg-input px-2.5 py-2" data-stat={id}>
      <p className="truncate text-[10px] text-text-dim">{label}</p>
      <p className={`mt-0.5 truncate text-lg font-bold leading-none tabular-nums ${alert ? "text-red" : "text-text"}`} title={value}>{value}</p>
      <p className="mt-1 truncate text-[10px] text-text-muted">{note}</p>
    </div>
  );
}

function deltaNote(current: number, previous: number, against: string): string {
  const delta = spendingDelta(current, previous);
  const arrow = delta.direction === "up" ? "▲ " : delta.direction === "down" ? "▼ " : "";
  return delta.direction === "flat" ? `${delta.label} ${against}` : `${arrow}${delta.label} ${against}`;
}

function MonthlyBars({ stats }: { stats: SpendingStats }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const values = stats.months.map(month => month.spent_cents);
  const max = Math.max(1, ...values);
  const hoveredMonth = hovered === null ? null : stats.months[hovered];
  const every = stats.months.length > 12 ? 6 : stats.months.length > 6 ? 3 : 1;
  const gap = stats.months.length > 12 ? 2 : 4;
  return (
    <div>
      <p className="text-[11px] tabular-nums text-text-muted" aria-live="polite">
        {hoveredMonth
          ? `${spendingMonthLabel(hoveredMonth.month, true)}: ${formatMoney(hoveredMonth.spent_cents, stats.currency)} · ${hoveredMonth.payment_count} ${hoveredMonth.payment_count === 1 ? "payment" : "payments"}`
          : `${formatMoney(stats.period_spent_cents, stats.currency)} spent · ${spendingPeriodLabel(stats.period_months).toLowerCase()}`}
      </p>
      <div
        className="mt-1.5 flex items-end border-b border-border"
        style={{ height: chartHeight, gap }}
        role="img"
        aria-label={`Spending per month in ${stats.currency}, ${spendingPeriodLabel(stats.period_months).toLowerCase()}`}
        onMouseLeave={() => setHovered(null)}
      >
        {stats.months.map((month, index) => {
          const value = month.spent_cents;
          const height = value <= 0 ? 0 : Math.max(3, Math.round((value / max) * chartHeight));
          const current = index === stats.months.length - 1;
          return (
            <div
              key={month.month}
              className="flex h-full min-w-0 flex-1 items-end"
              title={`${spendingMonthLabel(month.month, true)}: ${formatMoney(value, stats.currency)}`}
              onMouseEnter={() => setHovered(index)}
              data-month={month.month}
            >
              <div
                className="w-full"
                style={{
                  height,
                  backgroundColor: "var(--accent)",
                  opacity: hovered === null ? (current ? 0.7 : 1) : hovered === index ? 1 : 0.45,
                  borderRadius: "3px 3px 0 0",
                }}
              />
            </div>
          );
        })}
      </div>
      <div className="mt-1 flex text-[10px] tabular-nums text-text-dim" style={{ gap }}>
        {stats.months.map((month, index) => (
          <span key={month.month} className="min-w-0 flex-1 truncate text-center">
            {index % every === (stats.months.length - 1) % every ? spendingMonthLabel(month.month) : ""}
          </span>
        ))}
      </div>
    </div>
  );
}

function ShareList({ title, rows, currency, attr }: {
  title: string;
  attr: "data-project" | "data-vendor";
  currency: string;
  rows: { key: string; label: string; cents: number; color?: string }[];
}) {
  const max = Math.max(1, ...rows.map(row => row.cents));
  return (
    <div className="mt-4">
      <p className="text-[11px] font-semibold text-text">{title}</p>
      <ul className="mt-1 divide-y divide-border">
        {rows.map(row => {
          const share = Math.max(0, Math.round((row.cents / max) * 100));
          return (
            <li key={row.key} className="py-1.5" {...{ [attr]: row.key }}>
              <div className="flex min-w-0 items-center gap-2">
                {row.color && <span aria-hidden="true" className="shrink-0 rounded-full" style={{ width: 6, height: 6, backgroundColor: row.color }} />}
                <span className="min-w-0 flex-1 truncate text-xs text-text">{row.label}</span>
                <span className="shrink-0 text-[11px] tabular-nums text-text-muted">{formatMoney(row.cents, currency)}</span>
              </div>
              <div className="mt-1 w-full overflow-hidden rounded-full bg-bg-input" style={{ height: 3 }}>
                <div style={{ width: `${share}%`, height: 3, backgroundColor: row.color || "var(--accent)" }} />
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

export default function BillsSpendingWidget(props: SpendingHostProps) {
  const global = spendingIsGlobal(props);
  const preferences = useMemo(() => spendingPreferences(props.widgetSettings), [props.widgetSettings]);
  const [stats, setStats] = useState<SpendingStats | null>(null);
  const [error, setError] = useState("");
  const [projects, setProjects] = useState<SpendingResponseProject[]>([]);
  const [selectedProject, setSelectedProject] = useState("");
  const [currency, setCurrency] = useState("");
  const request = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    if (!global && !props.projectId) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    try {
      const response = await readJSON<SpendingResponse>(spendingAPIURL(props, preferences, global ? selectedProject : "", currency), controller.signal);
      if (request.current !== controller) return;
      if (global) setProjects(response.projects || []);
      setStats(response.stats);
      setError("");
    } catch (cause) {
      if (controller.signal.aborted || request.current !== controller) return;
      // Keep the last numbers on a failed refresh; the error shows above them.
      setError((cause as Error).message);
    }
  }, [global, selectedProject, currency, props.appName, props.installId, props.projectId, preferences]);

  useEffect(() => {
    void load();
    return () => request.current?.abort();
  }, [load, props.eventRevision]);

  useEffect(() => {
    const refresh = window.setInterval(() => void load(), global ? globalRefreshMs : projectRefreshMs);
    return () => window.clearInterval(refresh);
  }, [load, global]);

  if (!global && !props.projectId) {
    return (
      <section className="flex h-full min-h-0 items-center justify-center rounded-lg border border-border bg-bg-card p-5 text-center">
        <div>
          <p className="text-sm font-semibold text-text">Spending</p>
          <p className="mt-1 text-xs text-text-dim">Select a project to see spending.</p>
        </div>
      </section>
    );
  }

  const full = props.widgetSize === "full";
  const limit = full ? 6 : 3;
  const headerLink = spendingPageLink(props, selectedProject);
  const acrossProjects = global && !selectedProject;
  const cur = stats?.currency || "USD";
  const projectRows = acrossProjects
    ? (stats?.by_project || []).slice(0, limit).map(project => ({
        key: project.project_id,
        label: project.project_name || project.project_id,
        cents: project.spent_cents,
        color: spendingProjectColor(props, project.project_id),
      }))
    : [];
  const vendorRows = acrossProjects
    ? []
    : (stats?.top_vendors || []).slice(0, limit).map(vendor => ({
        key: String(vendor.vendor_id),
        label: vendor.vendor_name || `Vendor ${vendor.vendor_id}`,
        cents: vendor.spent_cents,
      }));

  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card">
      <header className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <h2 className="text-sm font-bold text-text">Spending</h2>
          <p className="mt-0.5 truncate text-[11px] text-text-dim">
            {spendingPeriodLabel(preferences.months)}
            {stats ? ` · ${stats.currency}` : ""}
            {acrossProjects ? " · across projects" : ""}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2 pt-0.5">
          {global && projects.length > 1 && (
            <select
              aria-label="Project"
              value={selectedProject}
              onChange={event => { setSelectedProject(event.target.value); setStats(null); }}
              className="rounded border border-border bg-bg-input px-1.5 py-0.5 text-[11px] text-text"
              style={{ maxWidth: 140 }}
            >
              <option value="">All projects</option>
              {projects.map(project => <option key={project.id} value={project.id}>{project.name || project.id}</option>)}
            </select>
          )}
          {stats && stats.currencies.length > 1 && (
            <select
              aria-label="Currency"
              value={stats.currency}
              onChange={event => setCurrency(event.target.value)}
              className="rounded border border-border bg-bg-input px-1.5 py-0.5 text-[11px] text-text"
            >
              {stats.currencies.map(code => <option key={code} value={code}>{code}</option>)}
            </select>
          )}
          {headerLink && <a href={headerLink} className="text-[11px] text-text-muted hover:text-text">Bills →</a>}
        </div>
      </header>

      {error && stats && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-4 py-2" role="alert">
          <p className="truncate text-[11px] text-red" title={error}>Couldn't refresh: {error}</p>
          <button type="button" onClick={() => void load()} className="shrink-0 rounded border border-border px-2 py-1 text-[10px] text-text-muted hover:bg-bg-hover">Retry</button>
        </div>
      )}

      {!stats ? (
        error ? (
          <div className="flex flex-1 flex-col items-start justify-center gap-2 p-4" style={{ minHeight: 112 }} role="alert">
            <p className="text-xs text-red">{error}</p>
            <button type="button" onClick={() => void load()} className="rounded border border-border px-2 py-1 text-[10px] text-text-muted hover:bg-bg-hover">Retry</button>
          </div>
        ) : (
          <p className="flex flex-1 items-center p-4 text-xs text-text-dim" style={{ minHeight: 112 }}>Loading spending…</p>
        )
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
          <div className="gap-2" style={{ display: "grid", gridTemplateColumns: `repeat(${full ? 4 : 2}, minmax(0, 1fr))` }}>
            <Tile
              id="this_month"
              label="Spent this month"
              value={formatMoney(stats.this_month_spent_cents, cur)}
              note={deltaNote(stats.this_month_spent_cents, stats.last_month_spent_cents, "vs last month")}
            />
            <Tile
              id="period"
              label={spendingPeriodLabel(stats.period_months)}
              value={formatMoney(stats.period_spent_cents, cur)}
              note={deltaNote(stats.period_spent_cents, stats.previous_period_spent_cents, "vs previous")}
            />
            <Tile
              id="unpaid"
              label="To pay"
              value={formatMoney(stats.unpaid_cents, cur)}
              note={`${stats.unpaid_bills} unpaid ${stats.unpaid_bills === 1 ? "bill" : "bills"}`}
            />
            <Tile
              id="overdue"
              label="Overdue"
              value={formatMoney(stats.overdue_cents, cur)}
              note={stats.overdue_bills === 0 ? "Nothing overdue" : `${stats.overdue_bills} past due`}
              alert={stats.overdue_cents > 0}
            />
          </div>

          <div className="mt-4">
            <MonthlyBars stats={stats} />
          </div>

          {projectRows.length > 0 && <ShareList title="By project" attr="data-project" currency={cur} rows={projectRows} />}
          {vendorRows.length > 0 && <ShareList title="Top vendors" attr="data-vendor" currency={cur} rows={vendorRows} />}
        </div>
      )}
    </section>
  );
}
