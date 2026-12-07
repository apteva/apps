// BillingRevenueWidget - Billing's dashboard Home widget. Headline numbers
// (this month, the period, outstanding, overdue) and net revenue per month.
// On the All projects Home it adds up every project the viewer can see, with
// a project filter. Revenue is payments received net of refunds; money is
// shown one currency at a time.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  formatMoney,
  revenueAPIURL,
  revenueDelta,
  revenueIsGlobal,
  revenueMonthChange,
  revenueMonthLabel,
  revenuePageLink,
  revenuePeriodLabel,
  revenuePreferences,
  revenueProjectColor,
  revenueSparkline,
  type RevenueHostProps,
  type RevenueResponse,
  type RevenueResponseProject,
  type RevenueStats,
} from "./revenue";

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
  const delta = revenueDelta(current, previous);
  const arrow = delta.direction === "up" ? "▲ " : delta.direction === "down" ? "▼ " : "";
  return delta.direction === "flat" ? `${delta.label} ${against}` : `${arrow}${delta.label} ${against}`;
}

function MonthlyBars({ stats }: { stats: RevenueStats }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const values = stats.months.map(month => month.revenue_cents);
  const max = Math.max(1, ...values);
  const hoveredMonth = hovered === null ? null : stats.months[hovered];
  const every = stats.months.length > 12 ? 6 : stats.months.length > 6 ? 3 : 1;
  const gap = stats.months.length > 12 ? 2 : 4;
  return (
    <div>
      <p className="text-[11px] tabular-nums text-text-muted" aria-live="polite">
        {hoveredMonth
          ? `${revenueMonthLabel(hoveredMonth.month, true)}: ${formatMoney(hoveredMonth.revenue_cents, stats.currency)} · ${hoveredMonth.payment_count} ${hoveredMonth.payment_count === 1 ? "payment" : "payments"}`
          : `${formatMoney(stats.period_revenue_cents, stats.currency)} · ${revenuePeriodLabel(stats.period_months).toLowerCase()}`}
      </p>
      <div
        className="mt-1.5 flex items-end border-b border-border"
        style={{ height: chartHeight, gap }}
        role="img"
        aria-label={`Revenue per month in ${stats.currency}, ${revenuePeriodLabel(stats.period_months).toLowerCase()}`}
        onMouseLeave={() => setHovered(null)}
      >
        {stats.months.map((month, index) => {
          const value = month.revenue_cents;
          const height = value <= 0 ? 0 : Math.max(3, Math.round((value / max) * chartHeight));
          const current = index === stats.months.length - 1;
          return (
            <div
              key={month.month}
              className="flex h-full min-w-0 flex-1 items-end"
              title={`${revenueMonthLabel(month.month, true)}: ${formatMoney(value, stats.currency)}`}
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
            {index % every === (stats.months.length - 1) % every ? revenueMonthLabel(month.month) : ""}
          </span>
        ))}
      </div>
    </div>
  );
}

// ─── Quarter tile ───────────────────────────────────────────────────────
// One number and one small graph: revenue this month, its change against
// last month, and net revenue per month over the Period setting. Selects,
// tiles, bars and By project stay in the half and full layouts. Sizes are
// inline styles or theme classes: the dashboard does not scan app bundles
// for arbitrary Tailwind values.

const quarterMinHeight = 136;
const sparkWidth = 100;
const sparkHeight = 36;

function ChangeArrow({ direction }: { direction: "up" | "down" }) {
  return (
    <svg aria-hidden="true" viewBox="0 0 10 10" width={10} height={10} style={{ flexShrink: 0 }}>
      <path d={direction === "up" ? "M5 1.5 9 7.5H1z" : "M5 8.5 1 2.5h8z"} fill="currentColor" />
    </svg>
  );
}

function RetryIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width={12} height={12} fill="none" stroke="currentColor" strokeWidth={1.6} strokeLinecap="round" strokeLinejoin="round">
      <path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9" />
      <path d="M13.5 2.5v3h-3" />
    </svg>
  );
}

function Sparkline({ stats }: { stats: RevenueStats }) {
  const line = revenueSparkline(stats.months.map(month => month.revenue_cents), sparkWidth, sparkHeight);
  return (
    <div
      className="relative w-full"
      style={{ height: sparkHeight }}
      role="img"
      aria-label={`Net revenue per month in ${stats.currency}, ${revenuePeriodLabel(stats.period_months).toLowerCase()}`}
      data-sparkline={line.flat ? "flat" : "line"}
    >
      <svg viewBox={`0 0 ${sparkWidth} ${sparkHeight}`} preserveAspectRatio="none" width="100%" height={sparkHeight} style={{ display: "block", overflow: "visible" }}>
        <polyline
          points={line.points}
          fill="none"
          stroke={line.flat ? "var(--border-strong, var(--border))" : "var(--accent)"}
          strokeWidth={1.5}
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
      {!line.flat && (
        <span
          aria-hidden="true"
          className="absolute rounded-full"
          data-sparkline-end=""
          style={{
            width: 6,
            height: 6,
            left: `calc(${line.last.x * 100}% - 3px)`,
            top: `calc(${line.last.y * 100}% - 3px)`,
            backgroundColor: "var(--accent)",
            boxShadow: "0 0 0 2px var(--bg-card)",
          }}
        />
      )}
    </div>
  );
}

function QuarterRevenue({ stats, error, link, onRetry }: { stats: RevenueStats | null; error: string; link: string | null; onRetry: () => void }) {
  const shell = "flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card p-3";
  if (!stats) {
    if (error) {
      return (
        <section className={shell} style={{ minHeight: quarterMinHeight }} data-size="quarter" role="alert">
          <p className="text-xs font-semibold text-text-muted">Revenue</p>
          <p className="mt-2 line-clamp-2 text-xs text-red" title={error}>Couldn't load revenue.</p>
          <button type="button" onClick={onRetry} className="mt-2 self-start rounded border border-border px-2 py-1 text-xs text-text-muted hover:bg-bg-hover">Retry</button>
        </section>
      );
    }
    return (
      <section className={shell} style={{ minHeight: quarterMinHeight }} data-size="quarter" aria-busy="true" aria-label="Loading revenue">
        <p className="text-xs font-semibold text-text-muted">Revenue</p>
        <div className="mt-2 animate-pulse rounded bg-bg-input" style={{ height: 26, width: "60%" }} />
        <div className="mt-2 animate-pulse rounded bg-bg-input" style={{ height: 12, width: "45%" }} />
        <div className="mt-auto animate-pulse rounded bg-bg-input" style={{ height: sparkHeight - 12 }} />
      </section>
    );
  }
  const change = revenueMonthChange(stats.this_month_revenue_cents, stats.last_month_revenue_cents);
  const changeColor = change.direction === "up" ? "var(--success)" : change.direction === "down" ? "var(--error)" : "var(--text-muted)";
  const overdue = stats.overdue_cents > 0;
  const body = (
    <>
      <p
        className="truncate whitespace-nowrap text-2xl font-bold leading-tight tabular-nums text-text"
        title={formatMoney(stats.this_month_revenue_cents, stats.currency)}
        data-stat="this_month"
      >
        {formatMoney(stats.this_month_revenue_cents, stats.currency, true)}
      </p>
      <p className="mt-0.5 flex min-w-0 items-center gap-1 text-xs" style={{ color: changeColor }} data-stat="change">
        {change.direction !== "flat" && <ChangeArrow direction={change.direction} />}
        <span className="truncate">{change.text}</span>
      </p>
      <div className="mt-auto pt-2">
        <Sparkline stats={stats} />
      </div>
    </>
  );
  return (
    <section className={shell} style={{ minHeight: quarterMinHeight }} data-size="quarter">
      <div className="flex min-w-0 items-center gap-1.5">
        <p className="min-w-0 truncate text-xs font-semibold text-text-muted">
          Revenue{stats.currencies.length > 1 ? <span className="font-normal text-text-dim"> · {stats.currency}</span> : null}
        </p>
        {overdue && (
          <span
            className="shrink-0 rounded-full"
            role="img"
            aria-label={`${stats.overdue_invoices} overdue`}
            title={`${stats.overdue_invoices} overdue ${stats.overdue_invoices === 1 ? "invoice" : "invoices"} · ${formatMoney(stats.overdue_cents, stats.currency)}`}
            data-overdue=""
            style={{ width: 7, height: 7, backgroundColor: "var(--error)" }}
          />
        )}
        {error && (
          <button
            type="button"
            onClick={onRetry}
            className="ml-auto shrink-0 rounded p-0.5 text-text-dim hover:bg-bg-hover hover:text-text"
            title={`Couldn't refresh: ${error}. Retry`}
            aria-label="Couldn't refresh. Retry"
            data-retry=""
          >
            <RetryIcon />
          </button>
        )}
      </div>
      {link ? (
        <a href={link} className="mt-1.5 flex min-h-0 flex-1 flex-col text-text no-underline" aria-label="Open Billing">{body}</a>
      ) : (
        <div className="mt-1.5 flex min-h-0 flex-1 flex-col">{body}</div>
      )}
    </section>
  );
}

export default function BillingRevenueWidget(props: RevenueHostProps) {
  const global = revenueIsGlobal(props);
  const preferences = useMemo(() => revenuePreferences(props.widgetSettings), [props.widgetSettings]);
  const [stats, setStats] = useState<RevenueStats | null>(null);
  const [error, setError] = useState("");
  const [projects, setProjects] = useState<RevenueResponseProject[]>([]);
  const [selectedProject, setSelectedProject] = useState("");
  const [currency, setCurrency] = useState("");
  const request = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    if (!global && !props.projectId) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    try {
      const response = await readJSON<RevenueResponse>(revenueAPIURL(props, preferences, global ? selectedProject : "", currency), controller.signal);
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
          <p className="text-sm font-semibold text-text">Revenue</p>
          <p className="mt-1 text-xs text-text-dim">Select a project to see revenue.</p>
        </div>
      </section>
    );
  }

  // Quarter shows the cross-project total on All projects: no project or
  // currency select at this size.
  if (props.widgetSize === "quarter") {
    return <QuarterRevenue stats={stats} error={error} link={revenuePageLink(props)} onRetry={() => void load()} />;
  }

  const full = props.widgetSize === "full";
  const headerLink = revenuePageLink(props, selectedProject);
  const byProject = global && !selectedProject ? (stats?.by_project || []).slice(0, full ? 6 : 3) : [];
  const projectMax = Math.max(1, ...byProject.map(project => project.revenue_cents));
  const cur = stats?.currency || "USD";

  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card">
      <header className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <h2 className="text-sm font-bold text-text">Revenue</h2>
          <p className="mt-0.5 truncate text-[11px] text-text-dim">
            {revenuePeriodLabel(preferences.months)}
            {stats ? ` · ${stats.currency}` : ""}
            {global && !selectedProject ? " · across projects" : ""}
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
          {headerLink && <a href={headerLink} className="text-[11px] text-text-muted hover:text-text">Billing →</a>}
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
          <p className="flex flex-1 items-center p-4 text-xs text-text-dim" style={{ minHeight: 112 }}>Loading revenue…</p>
        )
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
          <div className="gap-2" style={{ display: "grid", gridTemplateColumns: `repeat(${full ? 4 : 2}, minmax(0, 1fr))` }}>
            <Tile
              id="this_month"
              label="This month"
              value={formatMoney(stats.this_month_revenue_cents, cur)}
              note={deltaNote(stats.this_month_revenue_cents, stats.last_month_revenue_cents, "vs last month")}
            />
            <Tile
              id="period"
              label={revenuePeriodLabel(stats.period_months)}
              value={formatMoney(stats.period_revenue_cents, cur)}
              note={deltaNote(stats.period_revenue_cents, stats.previous_period_revenue_cents, "vs previous")}
            />
            <Tile
              id="outstanding"
              label="Outstanding"
              value={formatMoney(stats.outstanding_cents, cur)}
              note={`${stats.open_invoices} open ${stats.open_invoices === 1 ? "invoice" : "invoices"}`}
            />
            <Tile
              id="overdue"
              label="Overdue"
              value={formatMoney(stats.overdue_cents, cur)}
              note={stats.overdue_invoices === 0 ? "Nothing overdue" : `${stats.overdue_invoices} past due`}
              alert={stats.overdue_cents > 0}
            />
          </div>

          <div className="mt-4">
            <MonthlyBars stats={stats} />
          </div>

          {byProject.length > 0 && (
            <div className="mt-4">
              <p className="text-[11px] font-semibold text-text">By project</p>
              <ul className="mt-1 divide-y divide-border">
                {byProject.map(project => {
                  const color = revenueProjectColor(props, project.project_id);
                  const share = Math.max(0, Math.round((project.revenue_cents / projectMax) * 100));
                  return (
                    <li key={project.project_id} className="py-1.5" data-project={project.project_id}>
                      <div className="flex min-w-0 items-center gap-2">
                        {color && <span aria-hidden="true" className="shrink-0 rounded-full" style={{ width: 6, height: 6, backgroundColor: color }} />}
                        <span className="min-w-0 flex-1 truncate text-xs text-text">{project.project_name || project.project_id}</span>
                        <span className="shrink-0 text-[11px] tabular-nums text-text-muted">{formatMoney(project.revenue_cents, cur)}</span>
                      </div>
                      <div className="mt-1 w-full overflow-hidden rounded-full bg-bg-input" style={{ height: 3 }}>
                        <div style={{ width: `${share}%`, height: 3, backgroundColor: color || "var(--accent)" }} />
                      </div>
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
