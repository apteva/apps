// Helpers for the Billing revenue dashboard widget. Kept free of React so
// they can be tested on their own.

export interface RevenueMonth {
  month: string; // YYYY-MM
  revenue_cents: number;
  payment_count: number;
}

export interface RevenueProject {
  project_id: string;
  project_name?: string;
  revenue_cents: number;
}

export interface RevenueStats {
  currency: string;
  currencies: string[];
  period_months: number;
  months: RevenueMonth[];
  period_revenue_cents: number;
  previous_period_revenue_cents: number;
  this_month_revenue_cents: number;
  last_month_revenue_cents: number;
  outstanding_cents: number;
  open_invoices: number;
  overdue_cents: number;
  overdue_invoices: number;
  paid_invoices_this_month: number;
  by_project?: RevenueProject[];
}

export interface RevenueResponseProject {
  id: string;
  name: string;
}

export interface RevenueResponse {
  stats: RevenueStats;
  projects?: RevenueResponseProject[];
  selected_project_id?: string;
}

export interface RevenueHostProps {
  appName?: string;
  installId?: number;
  projectId?: string;
  eventRevision?: number;
  // "global" on the All projects Home: no projectId, totals from every
  // project the viewer can see.
  dashboardScope?: "project" | "global";
  // Dashboard-supplied project details; color is "#rgb"/"#rrggbb" or "".
  widgetContext?: { projects?: { id: string; name?: string; color?: string }[] };
  // The host offers three-quarter when a widget declares half and full; the
  // widget lays it out like half, as it always has.
  widgetSize?: "quarter" | "half" | "three-quarter" | "full";
  widgetSettings?: Record<string, unknown>;
}

export interface RevenuePreferences {
  months: 6 | 12 | 24;
}

export function revenuePreferences(settings?: Record<string, unknown>): RevenuePreferences {
  const months = Number(settings?.months ?? 6);
  return { months: months === 12 || months === 24 ? months : 6 };
}

export function revenueIsGlobal(props: RevenueHostProps): boolean {
  return props.dashboardScope === "global";
}

// In global scope the request carries scope=global and only the project the
// viewer picked; the backend decides which projects are visible.
export function revenueAPIURL(props: RevenueHostProps, preferences: RevenuePreferences, selectedProject = "", currency = ""): string {
  const query = new URLSearchParams({ months: String(preferences.months) });
  if (currency) query.set("currency", currency);
  if (props.installId) query.set("install_id", String(props.installId));
  if (revenueIsGlobal(props)) {
    query.set("scope", "global");
    if (selectedProject) query.set("project_id", selectedProject);
  } else if (props.projectId) {
    query.set("project_id", props.projectId);
  }
  return `/api/apps/${encodeURIComponent(props.appName || "billing")}/stats?${query.toString()}`;
}

// The Billing page needs one project: in global scope only once the viewer
// picked one.
export function revenuePageLink(props: RevenueHostProps, selectedProject = ""): string | null {
  const project = revenueIsGlobal(props) ? selectedProject : props.projectId || "";
  if (!project) return null;
  const query = new URLSearchParams({ project_id: project });
  if (props.installId) query.set("install_id", String(props.installId));
  return `/apps/${encodeURIComponent(props.appName || "billing")}/page?${query.toString()}`;
}

export function formatMoney(cents: number, currency: string, compact = false): string {
  const code = (currency || "USD").toUpperCase();
  try {
    return new Intl.NumberFormat(undefined, {
      style: "currency",
      currency: code,
      currencyDisplay: "narrowSymbol",
      ...(compact ? { notation: "compact", maximumFractionDigits: 1 } : {}),
    }).format(cents / 100);
  } catch {
    return `${(cents / 100).toFixed(compact ? 0 : 2)} ${code}`;
  }
}

export function revenueMonthLabel(month: string, withYear = false): string {
  const [year, mon] = month.split("-").map(Number);
  if (!year || !mon) return month;
  return new Date(Date.UTC(year, mon - 1, 1)).toLocaleDateString(undefined, {
    month: "short",
    ...(withYear ? { year: "numeric" } : {}),
    timeZone: "UTC",
  });
}

// Change against a previous amount of the same length.
export function revenueDelta(current: number, previous: number): { label: string; direction: "up" | "down" | "flat" } {
  if (current === previous) return { label: previous === 0 ? "No change" : "Same as before", direction: "flat" };
  if (previous <= 0) return { label: current > 0 ? "New" : "Down", direction: current > 0 ? "up" : "down" };
  const pct = Math.round(((current - previous) / previous) * 100);
  if (pct === 0) return { label: "About the same", direction: "flat" };
  return { label: `${pct > 0 ? "+" : ""}${pct}%`, direction: pct > 0 ? "up" : "down" };
}

const hexColor = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;

// The project's colour from the dashboard, or "" for the neutral look.
export function revenueProjectColor(props: RevenueHostProps, projectId?: string): string {
  if (!projectId) return "";
  const color = props.widgetContext?.projects?.find(project => project.id === projectId)?.color?.trim() || "";
  return hexColor.test(color) ? color : "";
}

export function revenuePeriodLabel(months: number): string {
  return `Last ${months} months`;
}

// The quarter tile's change line, against last month.
export function revenueMonthChange(current: number, previous: number): { text: string; direction: "up" | "down" | "flat" } {
  if (current === previous) return { text: "Same as last month", direction: "flat" };
  if (previous <= 0) {
    return current > previous
      ? { text: previous === 0 ? "Up from nothing last month" : "Up on last month", direction: "up" }
      : { text: "Down on last month", direction: "down" };
  }
  const pct = Math.round(((current - previous) / previous) * 100);
  if (pct === 0) return { text: "About the same as last month", direction: "flat" };
  return { text: `${Math.abs(pct)}% vs last month`, direction: pct > 0 ? "up" : "down" };
}

export interface RevenueSparkline {
  // SVG polyline points in a width x height box.
  points: string;
  // The last point, as fractions of the box (0..1), for the end marker.
  last: { x: number; y: number };
  // True when there is nothing to compare: fewer than two months, or every
  // month the same. The line is then a flat baseline.
  flat: boolean;
}

// Scales from the period's minimum, not from zero, so a month made negative
// by refunds still fits and small changes stay visible.
export function revenueSparkline(values: number[], width: number, height: number, pad = 2): RevenueSparkline {
  const inner = Math.max(1, height - pad * 2);
  const min = values.length ? Math.min(...values) : 0;
  const max = values.length ? Math.max(...values) : 0;
  if (values.length < 2 || max === min) {
    const y = height - pad;
    return { points: `0,${y} ${width},${y}`, last: { x: 1, y: y / height }, flat: true };
  }
  const step = width / (values.length - 1);
  const coords = values.map((value, index) => {
    const x = index * step;
    const y = pad + (1 - (value - min) / (max - min)) * inner;
    return [Math.round(x * 100) / 100, Math.round(y * 100) / 100] as const;
  });
  const [lx, ly] = coords[coords.length - 1];
  return { points: coords.map(([x, y]) => `${x},${y}`).join(" "), last: { x: lx / width, y: ly / height }, flat: false };
}
