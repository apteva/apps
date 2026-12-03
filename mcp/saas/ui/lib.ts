// Shared data access, types and formatting for the SaaS panel.
//
// Styling rule for every file in this folder: only Tailwind classes the
// dashboard's own CSS already ships (no bracket values like grid-cols-[...]),
// and grid templates through inline style. See SaaSPanel.test.tsx.

import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";

export const API = "/api/apps/saas";

export interface CatalogProduct { id: number; name: string; slug?: string }

export interface PlanPrice {
  id: number;
  unit_amount_cents: number;
  currency?: string;
  interval?: string;
  interval_count?: number;
  nickname?: string;
}

export interface AccountCounts { total: number; by_status: Record<string, number> }

export interface PlanSummary {
  key: string;
  name: string;
  billing_mode: string;
  catalog_product_id?: number;
  catalog_product?: CatalogProduct;
  catalog_price_id?: number;
  price?: PlanPrice;
  subscription_required: boolean;
  addons: number;
  accounts: AccountCounts;
}

export interface ProductSummary {
  product_id: number;
  name: string;
  slug?: string;
  no_product?: boolean;
  plans: PlanSummary[];
  addons: number;
  accounts: AccountCounts;
}

export interface PlanFeature { feature_key: string; grant_type: string }
export interface PlanLimit { feature_key: string; limit_value: number }
export interface UsageSource { app_name: string; tool_name: string; feature_prefix?: string }
export interface PlanAction {
  id: number;
  event: string;
  app_name?: string;
  tool_name?: string;
  execution_kind?: string;
  enabled?: boolean;
}

export interface Plan {
  key: string;
  name: string;
  billing_mode: string;
  subscription_required: boolean;
  catalog_product_id?: number;
  catalog_product?: CatalogProduct;
  catalog_price_id?: number;
  catalog_discount_id?: number;
  metadata?: Record<string, unknown>;
  features?: PlanFeature[];
  limits?: PlanLimit[];
  usage_sources?: UsageSource[];
  actions?: PlanAction[];
}

export interface Wallet {
  wallet?: { available: number; held: number; unit: string; low_threshold?: number; low_state?: string; status?: string };
  auto_reload?: { enabled: boolean; amount_cents?: number; below_micros?: number };
}

export interface Account {
  id: string;
  customer_id: number;
  auth_org_id?: number;
  auth_user_id?: number;
  subscription_id?: number;
  slug: string;
  owner_email: string;
  plan_key: string;
  status: string;
  last_usage_sync_at?: string;
  last_error?: string;
  metadata?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
  customer?: { id: number; email: string; name?: string; crm_contact_id?: number };
  billing?: {
    has_paid: boolean;
    payment_count: number;
    paid_invoice_count: number;
    first_paid_at?: string;
    last_paid_at?: string;
    net_paid_by_currency?: Record<string, number>;
  };
  wallet?: Wallet;
}

export interface AccountPage {
  accounts: Account[];
  total: number;
  has_more: boolean;
  status_counts?: Record<string, number>;
}

export interface UsageTotal {
  feature_key: string;
  quantity: number;
  limit_value?: number;
  over_limit: boolean;
  observed_at?: string;
}

export interface IncludedRow {
  source_app: string;
  meter: string;
  unit: string;
  period?: string;
  included: number;
  used: number;
  remaining: number;
  resets_at?: string;
}

export interface Charge {
  at: string;
  description: string;
  amount_micros: number;
  currency: string;
  kind: string;
  addon_key?: string;
  quantity?: number;
  receipt_url?: string;
}

export interface ActivityItem {
  at: string;
  kind: string;
  id: string;
  account_id?: string;
  account_slug?: string;
  type: string;
  status?: string;
  title: string;
  error?: string;
  detail?: Record<string, unknown>;
}

// ── API ─────────────────────────────────────────────────────────────

export interface SaaSApi {
  projectId: string;
  getJSON: <T>(path: string, params?: Record<string, string>) => Promise<T>;
  call: <T>(tool: string, args?: Record<string, unknown>) => Promise<T>;
}

export function makeApi(projectId: string): SaaSApi {
  const query = (extra: Record<string, string> = {}) => {
    const q = new URLSearchParams();
    if (projectId) q.set("project_id", projectId);
    for (const [k, v] of Object.entries(extra)) if (v !== "" && v !== undefined) q.set(k, v);
    const s = q.toString();
    return s ? `?${s}` : "";
  };
  return {
    projectId,
    async getJSON<T>(path: string, params: Record<string, string> = {}) {
      const res = await fetch(`${API}${path}${query(params)}`, { credentials: "same-origin" });
      if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => "")}`);
      return await res.json() as T;
    },
    async call<T>(tool: string, args: Record<string, unknown> = {}) {
      const res = await fetch(`${API}/mcp${query()}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          jsonrpc: "2.0",
          id: 1,
          method: "tools/call",
          params: { name: tool, arguments: { _project_id: projectId, ...args } },
        }),
      });
      if (!res.ok) throw new Error(`${tool}: ${res.status} ${await res.text().catch(() => "")}`);
      const body = await res.json();
      if (body.error) throw new Error(body.error.message || tool);
      if (body.result?.isError) throw new Error(body.result?.content?.[0]?.text || `${tool} failed`);
      const text = body.result?.content?.[0]?.text;
      if (!text) return body.result as T;
      try {
        return JSON.parse(text) as T;
      } catch {
        throw new Error(text);
      }
    },
  };
}

export const ApiContext = createContext<SaaSApi | null>(null);

export function useApi(): SaaSApi {
  const api = useContext(ApiContext);
  if (!api) throw new Error("SaaS API missing");
  return api;
}

/** Load data once per key change; reload() refetches. Stale responses are dropped. */
export function useLoad<T>(load: () => Promise<T>, deps: unknown[]): {
  data: T | null; error: string; loading: boolean; reload: () => Promise<void>;
} {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const seq = useRef(0);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const run = useCallback(load, deps);
  const reload = useCallback(async () => {
    const n = ++seq.current;
    setLoading(true);
    try {
      const out = await run();
      if (n !== seq.current) return;
      setData(out);
      setError("");
    } catch (e) {
      if (n !== seq.current) return;
      setError((e as Error).message);
    } finally {
      if (n === seq.current) setLoading(false);
    }
  }, [run]);
  useEffect(() => {
    reload();
    return () => { ++seq.current; };
  }, [reload]);
  return { data, error, loading, reload };
}

// ── Formatting ──────────────────────────────────────────────────────

export function fmtMoney(cents: number, currency = "USD"): string {
  try {
    return new Intl.NumberFormat(undefined, { style: "currency", currency: (currency || "USD").toUpperCase(), currencyDisplay: "narrowSymbol" }).format(cents / 100);
  } catch {
    return `${(cents / 100).toFixed(2)} ${currency}`;
  }
}

/** Wallet and charge amounts are millionths of the unit. */
export function fmtMicros(micros: number, unit = "usd"): string {
  const value = micros / 1_000_000;
  if (value !== 0 && Math.abs(value) < 0.0001) return `< ${fmtMicros(value < 0 ? -100 : 100, unit)}`;
  if (/^[a-z]{3}$/i.test(unit)) {
    try {
      return new Intl.NumberFormat(undefined, {
        style: "currency",
        currency: unit.toUpperCase(),
        currencyDisplay: "narrowSymbol",
        minimumFractionDigits: 2,
        maximumFractionDigits: Math.abs(value) < 1 && value !== 0 ? 4 : 2,
      }).format(value);
    } catch { /* fall through */ }
  }
  return `${value.toLocaleString(undefined, { maximumFractionDigits: 4 })} ${unit}`;
}

export function fmtPrice(price?: PlanPrice): string {
  if (!price) return "";
  const amount = fmtMoney(price.unit_amount_cents, price.currency);
  if (!price.interval) return amount;
  const n = price.interval_count && price.interval_count > 1 ? `${price.interval_count} ${price.interval}s` : price.interval;
  return `${amount} / ${n}`;
}

export function fmtDate(s?: string, withTime = false): string {
  if (!s) return "";
  const d = new Date(s.includes("T") ? s : s.replace(" ", "T") + "Z");
  if (!Number.isFinite(d.getTime())) return s;
  return d.toLocaleString(undefined, withTime
    ? { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }
    : { year: "numeric", month: "short", day: "numeric" });
}

export function fmtAgo(s?: string): string {
  if (!s) return "";
  const d = new Date(s.includes("T") ? s : s.replace(" ", "T") + "Z");
  const diff = Date.now() - d.getTime();
  if (!Number.isFinite(diff)) return s;
  const min = Math.round(diff / 60000);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  const h = Math.round(min / 60);
  if (h < 24) return `${h} h ago`;
  const days = Math.round(h / 24);
  if (days < 30) return `${days} d ago`;
  return fmtDate(s);
}

export function compactNumber(n?: number): string {
  if (n === undefined || n === null) return "-";
  return new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 1 }).format(n);
}

/** Monthly amount of a recurring price, in cents; 0 for one-off prices. */
export function monthlyCents(price?: PlanPrice): number {
  if (!price?.interval) return 0;
  const count = price.interval_count && price.interval_count > 0 ? price.interval_count : 1;
  const perInterval = price.unit_amount_cents / count;
  switch (price.interval) {
    case "day": return perInterval * 30;
    case "week": return perInterval * 52 / 12;
    case "month": return perInterval;
    case "year": return perInterval / 12;
    default: return 0;
  }
}

/** Monthly recurring revenue by currency: plan price × active accounts. */
export function mrrByCurrency(products: ProductSummary[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const product of products) {
    for (const plan of product.plans) {
      const active = plan.accounts.by_status.active || 0;
      const monthly = monthlyCents(plan.price);
      if (!active || !monthly || plan.billing_mode !== "paid") continue;
      const currency = (plan.price?.currency || "USD").toUpperCase();
      out[currency] = (out[currency] || 0) + monthly * active;
    }
  }
  return out;
}

export function fmtMrr(mrr: Record<string, number>): string {
  const entries = Object.entries(mrr);
  if (entries.length === 0) return fmtMoney(0);
  return entries.map(([currency, cents]) => fmtMoney(Math.round(cents), currency)).join(" + ");
}

export const STATUS_ORDER = ["active", "trialing", "provisioning", "awaiting_payment", "past_due", "suspended", "failed", "cancelled"];

export function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

export function statusLabel(status: string): string {
  return status.replace(/_/g, " ");
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export function newIdempotencyKey(prefix: string): string {
  const rnd = typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`;
  return `panel:${prefix}:${rnd}`;
}
