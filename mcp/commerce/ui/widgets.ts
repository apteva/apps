// Helpers for Commerce's dashboard Home widgets (Sales, Orders to handle).
// Kept free of React so they can be tested on their own.

export interface WidgetHostProps {
  appName?: string;
  installId?: number;
  projectId?: string;
  eventRevision?: number;
  // "global" on the All projects Home: no projectId, totals from every
  // project the viewer can see.
  dashboardScope?: "project" | "global";
  // Dashboard-supplied project details; color is "#rgb"/"#rrggbb" or "".
  widgetContext?: { projects?: { id: string; name?: string; color?: string }[] };
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
}

export interface WidgetProject {
  id: string;
  name: string;
}

export interface WidgetStore {
  id: number;
  name: string;
}

export interface SalesBucket {
  start: string; // YYYY-MM-DD, UTC
  net_revenue_cents: number;
  orders: number;
}

export interface SalesStats {
  currency: string;
  currencies: string[];
  days: number;
  bucket_size: "day" | "week";
  net_revenue_cents: number;
  previous_net_revenue_cents: number;
  orders: number;
  previous_orders: number;
  average_order_cents: number;
  gross_profit_cents: number;
  profit_net_revenue_cents: number;
  profit_known_orders: number;
  gross_margin_bps: number;
  buckets: SalesBucket[];
  top_products: { title: string; quantity: number; sales_cents: number }[];
  by_project?: { project_id: string; project_name?: string; net_revenue_cents: number; orders: number }[];
}

export interface SalesResponse {
  stats: SalesStats;
  stores?: WidgetStore[];
  projects?: WidgetProject[];
  selected_project_id?: string;
}

export type OrderKind = "follow_up_failed" | "supplier_review" | "supplier_failed" | "supplier_late" | "refund_unknown";

export interface OrderToHandle {
  kind: OrderKind;
  sale_id: number;
  project_id: string;
  project_name?: string;
  store_name: string;
  reference: string;
  customer: string;
  detail: string;
  amount_cents: number;
  currency: string;
  since: string; // RFC 3339
}

export interface OrdersResponse {
  orders: { items: OrderToHandle[]; total: number; counts: Partial<Record<OrderKind, number>>; late_after_days: number };
  stores?: WidgetStore[];
  projects?: WidgetProject[];
  selected_project_id?: string;
}

export function widgetIsGlobal(props: WidgetHostProps): boolean {
  return props.dashboardScope === "global";
}

export function salesDays(settings?: Record<string, unknown>): 7 | 30 | 90 {
  const days = Number(settings?.days ?? 30);
  return days === 7 || days === 90 ? days : 30;
}

export function lateAfterDays(settings?: Record<string, unknown>): 2 | 3 | 5 {
  const days = Number(settings?.late_after_days ?? 3);
  return days === 2 || days === 5 ? days : 3;
}

// In global scope the request carries scope=global and only the project the
// viewer picked; the backend decides which projects are visible. A store
// only narrows a single project.
export function widgetAPIURL(
  props: WidgetHostProps,
  route: "sales" | "orders",
  params: Record<string, string>,
  selectedProject = "",
  storeId = "",
): string {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) if (value) query.set(key, value);
  if (props.installId) query.set("install_id", String(props.installId));
  if (widgetIsGlobal(props)) {
    query.set("scope", "global");
    if (selectedProject) query.set("project_id", selectedProject);
  } else {
    if (props.projectId) query.set("project_id", props.projectId);
    if (storeId) query.set("store_id", storeId);
  }
  return `/api/apps/${encodeURIComponent(props.appName || "commerce")}/widgets/${route}?${query.toString()}`;
}

// The Commerce page needs one project: in global scope only once the viewer
// picked one, or the project an order belongs to.
export function commercePageLink(props: WidgetHostProps, project = ""): string | null {
  const id = project || (widgetIsGlobal(props) ? "" : props.projectId || "");
  if (!id) return null;
  const query = new URLSearchParams({ project_id: id });
  if (props.installId) query.set("install_id", String(props.installId));
  return `/apps/${encodeURIComponent(props.appName || "commerce")}/page?${query.toString()}`;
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

// Change against a previous amount of the same length.
export function salesDelta(current: number, previous: number): { label: string; direction: "up" | "down" | "flat" } {
  if (current === previous) return { label: previous === 0 ? "No change" : "Same as before", direction: "flat" };
  if (previous <= 0) return { label: current > 0 ? "New" : "Down", direction: current > 0 ? "up" : "down" };
  const pct = Math.round(((current - previous) / previous) * 100);
  if (pct === 0) return { label: "About the same", direction: "flat" };
  return { label: `${pct > 0 ? "+" : ""}${pct}%`, direction: pct > 0 ? "up" : "down" };
}

export function dayLabel(date: string, withYear = false): string {
  const [year, month, day] = date.split("-").map(Number);
  if (!year || !month || !day) return date;
  return new Date(Date.UTC(year, month - 1, day)).toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    ...(withYear ? { year: "numeric" } : {}),
    timeZone: "UTC",
  });
}

export function marginLabel(stats: SalesStats): string {
  if (stats.profit_known_orders === 0) return "No costs known yet";
  const pct = (stats.gross_margin_bps / 100).toFixed(stats.gross_margin_bps % 100 === 0 ? 0 : 1);
  const missing = stats.orders - stats.profit_known_orders;
  return missing > 0 ? `${pct}% margin · ${missing} without costs` : `${pct}% margin`;
}

export const orderKindLabels: Record<OrderKind, string> = {
  follow_up_failed: "Follow-up failed",
  supplier_review: "Supplier order to review",
  supplier_failed: "Supplier order failed",
  supplier_late: "Not shipped yet",
  refund_unknown: "Refund not confirmed",
};

// Shorter names for the count chips.
export const orderKindShort: Record<OrderKind, string> = {
  follow_up_failed: "Follow-up",
  supplier_review: "Review",
  supplier_failed: "Failed",
  supplier_late: "Late",
  refund_unknown: "Refunds",
};

export const orderKinds: OrderKind[] = ["follow_up_failed", "supplier_failed", "refund_unknown", "supplier_review", "supplier_late"];

export function orderIsUrgent(kind: OrderKind): boolean {
  return kind === "follow_up_failed" || kind === "supplier_failed" || kind === "refund_unknown";
}

export function orderDetail(item: OrderToHandle): string {
  switch (item.kind) {
    case "supplier_late":
      return item.detail === "queued" ? "Waiting to be sent to the supplier" : "Sent to the supplier, no shipment yet";
    case "supplier_review":
      return "Waiting for approval before it goes to the supplier";
    case "refund_unknown":
      return `Refund of ${formatMoney(item.amount_cents, item.currency)} is ${item.detail === "unknown" ? "in an unknown state" : "still waiting"}`;
    default:
      return item.detail || "No details";
  }
}

// "3d", "5h", "12m" since the timestamp.
export function ageLabel(since: string, now = Date.now()): string {
  const time = Date.parse(since);
  if (Number.isNaN(time)) return "";
  const minutes = Math.max(0, Math.floor((now - time) / 60000));
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours}h`;
  return `${Math.floor(hours / 24)}d`;
}

const hexColor = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;

// The project's colour from the dashboard, or "" for the neutral look.
export function projectColor(props: WidgetHostProps, projectId?: string): string {
  if (!projectId) return "";
  const color = props.widgetContext?.projects?.find(project => project.id === projectId)?.color?.trim() || "";
  return hexColor.test(color) ? color : "";
}

export async function readJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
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
