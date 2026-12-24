import { PythonLab } from "./PythonLab";
import { HedgeBooks } from "../../trading/ui/HedgeBooks";
import { VenueBooks } from "../../trading/ui/VenueBooks";
import {PathControls} from "./PathControls";
import {RiskReport,type Report as PaperReport} from "../../trading/ui/PathReport";
import { ContractAssignments } from "./ContractAssignments";
import { RuleProgramEditor } from "./RuleProgramEditor";
import { ValidationControls } from "./ValidationControls";
// StrategiesPanel — native React panel for the trading app. Styled with
// the dashboard's Tailwind theme tokens (bg-bg, text-text, border-border,
// text-accent, …) so it matches CRM / Messaging / Storage / Finance.
//
// Talks to /api/apps/strategies/* through the platform proxy.
//
// Tabs: Strategies | Backtests.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

// ─── Inlined SDK app-event subscription ────────────────────────────

interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(
          app: string,
          projectId: string,
          fn: (ev: AppEventEnvelope<T>) => void,
        ): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) return bridge.subscribe(app, projectId, handler);
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

function useDirectAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

// ─── Dashboard telemetry subscription ─────────────────────────────

interface TelemetryEvent {
  id: string;
  instance_id: number;
  thread_id: string;
  type: string;
  time: string;
  data: Record<string, any>;
}

function useEnvironmentAgentTelemetryEvents(
  environmentId: string | undefined | null,
  instanceId: number | undefined | null,
  onEvent: (ev: TelemetryEvent) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!environmentId || !instanceId) return;
    const url =
      `/api/environments/${encodeURIComponent(environmentId)}` +
      `/agents/${encodeURIComponent(String(instanceId))}/events`;
    const es = new EventSource(url, { withCredentials: true });
    es.onmessage = (e) => {
      try { handlerRef.current(JSON.parse(e.data) as TelemetryEvent); } catch {}
    };
    return () => es.close();
  }, [environmentId, instanceId]);
}

// ─── Types ─────────────────────────────────────────────────────────

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}
interface Portfolio {
  id: number;
  name: string;
  agent_id?: string;
  mandate: string;
  allowed_classes: string[];
  starting_cash: number;
  cash: number;
  status: string;
  mode: string;
  execution_environment: "simulation" | "broker_paper" | "broker_live" | "backtest";
  live_armed: boolean;
  broker_slug?: string;
  equity?: number;
  day_pnl?: number;
  day_pnl_pct?: number;
  open_pnl?: number;
  open_pnl_pct?: number;
  realized_pnl?: number;
  fees_paid?: number;
  total_pnl?: number;
  total_pnl_pct?: number;
  buying_power?: number;
  watchlist?: string[];
}
interface ScorecardCriterion { metric: string; operator: "min" | "max"; threshold: number; required: boolean; }
interface StrategyScorecardPolicy {
  portfolio_id: number; strategy_id: number; criteria: ScorecardCriterion[]; min_completed_runs: number;
  require_out_of_sample: boolean; enforcement_enabled: boolean;
  promotion_stage: "research" | "paper_candidate" | "paper" | "live_candidate" | "live" | "suspended";
  policy_hash: string;
}
interface StrategyScorecardEvaluation {
  id: number; strategy_version: number; backtest_run_id: number; evaluation_scope: string;
  passed: boolean; verdict: string; metrics: Record<string, number>; checks: Array<{ metric: string; passed: boolean; detail?: string }>;
  policy_hash: string; dataset_sha256?: string; evaluated_at: string;
}
interface Position {
  symbol: string;
  asset_class: string;
  outcome?: string;
  qty: number;
  avg_cost: number;
  market_price: number;
  market_value: number;
  unrealized_pnl: number;
  unrealized_pnl_pct: number;
  realized_pnl: number;
  weight_pct: number;
}
interface Order {
  id: string;
  portfolio_id: number;
  symbol: string;
  asset_class: string;
  side: string;
  outcome?: string;
  type: string;
  qty: number;
  filled_qty: number;
  avg_fill_price?: number;
  limit_price?: number;
  stop_price?: number;
  tif: string;
  status: string;
  rationale: string;
  source: string;
  rejection_code?: string;
  rejection_detail?: string;
  placed_at: string;
  resolved_at?: string;
}
interface JournalEntry {
  id: number;
  portfolio_id: number;
  kind: string;
  body: string;
  metadata?: Record<string, unknown>;
  created_at: string;
}
interface Mark {
  symbol: string;
  asset_class: string;
  price?: number;
  yes_price?: number;
  no_price?: number;
  prev_close?: number;
  change_pct_24h?: number;
  volume_24h?: number;
  bid_price?: number;
  ask_price?: number;
  bid_size?: number;
  ask_size?: number;
  last_trade_price?: number;
  last_trade_size?: number;
  feed?: string;
  quote_at?: string;
  marked_at: string;
}
interface Agent {
  id: number;
  name: string;
  status: string;
  mode?: string;
  project_id?: string;
}
interface AgentActivity {
  id: string;
  agent_id: number;
  kind: "thinking" | "market" | "portfolio" | "risk" | "order" | "journal" | "alert" | "thread" | "error" | "event";
  summary: string;
  detail?: string;
  tool?: string;
  symbol?: string;
  portfolio_id?: number;
  thread_id?: string;
  time: string;
  status?: "running" | "success" | "error" | "info";
}
interface Bar {
  t: number;
  o?: number; h?: number; l?: number; c?: number; v?: number;
  yes?: number;
}
interface Strategy {
  id: number;
  name: string;
  description: string;
  status: string;
  definition: Record<string, any>;
  version: number;
  created_at: string;
  updated_at: string;
  assignment_status?: "assigned" | "unassigned";
  assignments?: StrategyAssignment[];
}
interface StrategyAssignment {
  id: number;
  portfolio_id: number;
  portfolio_name?: string;
  strategy_version: number;
  cadence: string;
  status: string;
  eligibility?: "eligible" | "waiting";
  eligibility_reason?: string;
  next_eligible_at?: string;
  session_open_at?: string;
  session_close_at?: string;
}
interface StrategyEvaluation {
  strategy_id: number;
  strategy_version: number;
  as_of: string;
  target_allocations: Array<{ symbol: string; weight: number }>;
  decisions: string[];
  warnings?: string[];
}
interface StrategyValidationPeriod {
  label: string;
  run: BacktestRun;
  performance?: BacktestPerformance;
  metrics?: Record<string, number>;
}
interface StrategyValidation {
  strategy_id: number;
  strategy_version: number;
  split_pct: number;
  market_source: string;
  train: StrategyValidationPeriod;
  test: StrategyValidationPeriod;
  verdict: string;
  scorecard?: StrategyScorecardEvaluation;
}
interface BacktestRun {
  id: number;
  portfolio_id: number;
  source_agent_id: number;
  strategy_id?: number;
  run_kind?: "agent" | "strategy" | "hybrid";
  strategy_version?: number;
  environment_id?: string;
  environment_agent_id?: number;
  environment_portfolio_id?: number;
  name: string;
  status: "queued" | "running" | "paused" | "completed" | "failed" | "cancelled";
  symbols: string[];
  start_at: string;
  end_at: string;
  interval: string;
  starting_cash: number;
  fee_bps: number;
  slippage_bps: number;
  current_step: number;
  total_steps: number;
  summary?: {
    prices?: Array<{ symbol: string; price: number; asset_class?: string }>;
    market_source?: string;
    dataset_sha256?: string;
    dataset_rows?: number;
    price_adjustment?: string;
    execution_model?: Record<string, unknown>;
    execution_notes?: string;
    engine_version?: string;
    decision_mode?: string;
    agent_replay_only?: boolean;
    agent_waiting?: boolean;
    validation_suite_id?: number;
    processed_events?: number;
    input_events?: number;
    simulation_time?: string;
    benchmark_symbol?: string;
    result_sha256?: string;
    reproduction_matches?: boolean;
  };
  error?: string;
  created_at: string;
  updated_at: string;
}
interface BacktestEvent {
  id: number;
  run_id: number;
  kind: string;
  message: string;
  data?: Record<string, unknown>;
  created_at: string;
}
interface BacktestLiveEvent {
  id: string;
  kind: AgentActivity["kind"];
  summary: string;
  detail?: string;
  time: string;
  status?: AgentActivity["status"];
}
interface BacktestPerformancePoint {
  step: number;
  equity: number;
  cash: number;
  buying_power?: number;
  open_pnl?: number;
  open_pnl_pct?: number;
  realized_pnl?: number;
  exposure?: number;
  prices?: Array<{ symbol: string; price: number; asset_class?: string }>;
}
interface BacktestPerformance {
  current?: BacktestPerformancePoint;
  series: BacktestPerformancePoint[];
  portfolio?: Portfolio;
  positions: Position[];
  orders: Order[];
  entries?: JournalEntry[];
  metrics: Record<string, number>;
  error?: string;
}
const CHART_RANGES = ["1D", "5D", "1M", "3M", "1Y", "ALL"] as const;
type ChartRange = typeof CHART_RANGES[number];

// ─── Helpers ───────────────────────────────────────────────────────

const API = "/api/apps/strategies";

function formatUSD(n: number | undefined | null): string {
  if (n == null || !isFinite(n)) return "—";
  const abs = Math.abs(n);
  if (abs >= 1_000_000) return `$${(n / 1_000_000).toFixed(2)}M`;
  if (abs >= 10_000) return `$${(n / 1_000).toFixed(1)}k`;
  return `$${n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}
function formatPct(n: number | undefined | null, digits = 2): string {
  if (n == null || !isFinite(n)) return "—";
  const sign = n > 0 ? "+" : "";
  return `${sign}${n.toFixed(digits)}%`;
}
function formatRatio(n: number | undefined | null, digits = 2): string {
  if (n == null || !isFinite(n)) return "—";
  return n.toFixed(digits);
}
function formatQty(n: number | undefined | null, digits = 4): string {
  if (n == null || !isFinite(n)) return "—";
  if (Math.abs(n) >= 100) return n.toFixed(2);
  return n.toFixed(digits).replace(/\.?0+$/, "");
}
function formatPrice(n: number | undefined, assetClass: string): string {
  if (n == null || !isFinite(n)) return "—";
  if (assetClass === "polymarket") return `${(n * 100).toFixed(1)}¢`;
  return `$${n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 4 })}`;
}
function relTime(iso: string | undefined): string {
  if (!iso) return "";
  const t = new Date(iso).getTime();
  if (!isFinite(t)) return "";
  const seconds = Math.floor((Date.now() - t) / 1000);
  if (seconds < 5) return "just now";
  if (seconds < 60) return `${seconds}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)}h ago`;
  return `${Math.floor(seconds / 86_400)}d ago`;
}
function durationLabel(ms: unknown): string {
  if (typeof ms !== "number" || !Number.isFinite(ms)) return "";
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`;
}
function inferAssetClass(symbol: string): string {
  const s = symbol.toUpperCase().trim();
  if (s.startsWith("POLY:")) return "polymarket";
  if (s.endsWith("-USD")) return "crypto";
  return "equity";
}
// Per-asset-class accent — used for chips and badges so the operator
// can scan a mixed-class portfolio quickly. Maps to standard Tailwind
// utility colors the dashboard already ships.
function classBadgeClass(c: string): string {
  switch (c) {
    case "crypto": return "bg-amber/10 text-amber border-amber/40";
    case "equity":
    case "etf": return "bg-blue-500/20 text-blue-400 border-blue-500/30";
    case "polymarket": return "bg-accent/15 text-accent border-accent/50";
    default: return "bg-bg-input text-text-muted border-border";
  }
}

const TRADING_TOOLS = new Set([
  "portfolio_create", "brokers_list", "venue_profiles_list", "venue_profile_update", "portfolio_list", "portfolio_get",
  "account_summary", "positions_list", "orders_list", "order_place",
  "order_cancel", "market_quote", "market_history", "market_source",
  "watchlist_add", "watchlist_remove", "alert_create", "journal_write",
  "journal_read", "portfolio_pause", "strategy_create", "strategy_update",
  "strategy_get", "strategy_list", "strategy_validate", "strategy_evaluate",
  "strategy_assign", "strategy_backtest_create",
  "risk_profiles_list", "portfolio_risk_get", "portfolio_risk_update",
  "portfolio_universe_get", "portfolio_universe_update",
  "portfolio_objective_create", "portfolio_objectives_list", "portfolio_objective_update",
  "strategy_scorecard_get", "strategy_scorecard_update", "strategy_scorecard_evaluate", "strategy_promotion_update",
  "execution_costs_list", "funding_payment_record",
]);

function compactText(value: unknown, fallback = ""): string {
  if (value == null) return fallback;
  const text = String(value).replace(/\s+/g, " ").trim();
  return text || fallback;
}

function parsePayload(value: unknown): unknown {
  if (typeof value !== "string") return value;
  const trimmed = value.trim();
  if (!trimmed || !["{", "["].includes(trimmed.charAt(0))) return value;
  try { return JSON.parse(trimmed); } catch { return value; }
}

function objectPayload(value: unknown): Record<string, any> {
  const parsed = parsePayload(value);
  return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed as Record<string, any> : {};
}

function toolBaseName(name: unknown): string {
  const raw = compactText(name);
  if (!raw) return "";
  const parts = raw.split(/__|[./:]/).filter(Boolean);
  return parts[parts.length - 1] || raw;
}

function tradingToolName(name: unknown): string {
  const base = toolBaseName(name);
  return base.startsWith("trading_") ? base.slice("trading_".length) : base;
}

function toolArgs(data: Record<string, any>): Record<string, any> {
  return objectPayload(data.args ?? data.arguments ?? data.input ?? data.params);
}

function toolResult(data: Record<string, any>): Record<string, any> {
  return objectPayload(data.result ?? data.output ?? data.message);
}

function extractSymbol(payload: Record<string, any>): string | undefined {
  const direct = payload.symbol ?? payload.ticker ?? payload.market_symbol;
  if (typeof direct === "string" && direct.trim()) return direct.trim().toUpperCase();
  const nested = payload.order || payload.quote || payload.position || payload.market;
  if (nested && typeof nested === "object") return extractSymbol(nested as Record<string, any>);
  return undefined;
}

function extractPortfolioID(payload: Record<string, any>): number | undefined {
  const raw = payload.portfolio_id ?? payload.portfolioId ?? payload.id;
  const n = typeof raw === "number" ? raw : Number(raw);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

function portfolioAgentID(portfolio: Portfolio | null): number | undefined {
  const raw = compactText(portfolio?.agent_id);
  if (!raw) return undefined;
  const match = raw.match(/(\d+)$/);
  const n = match ? Number(match[1]) : Number(raw);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

function activityKindForTool(tool: string): AgentActivity["kind"] {
  if (tool.startsWith("market_")) return "market";
  if (tool.includes("position") || tool.includes("risk") || tool.includes("objective") || tool === "account_summary") return "risk";
  if (tool.includes("order")) return "order";
  if (tool.includes("journal")) return "journal";
  if (tool.includes("alert")) return "alert";
  return "portfolio";
}

function labelForTool(tool: string): string {
  switch (tool) {
    case "market_quote": return "checking price";
    case "market_history": return "reading chart";
    case "portfolio_get": return "reviewing portfolio";
    case "account_summary": return "checking account";
    case "positions_list": return "checking exposure";
    case "orders_list": return "reviewing orders";
    case "order_place": return "placing order";
    case "order_cancel": return "cancelling order";
    case "journal_write": return "writing journal";
    case "alert_create": return "setting alert";
    case "portfolio_pause": return "pausing portfolio";
    case "portfolio_risk_update": return "updating risk limits";
    case "portfolio_objective_create": return "setting a trading objective";
    default: return tool.replace(/_/g, " ");
  }
}

function summarizeTradingTool(tool: string, args: Record<string, any>, result?: Record<string, any>): string {
  const symbol = extractSymbol(args);
  const portfolioID = extractPortfolioID(args);
  const target = symbol || (portfolioID ? `portfolio #${portfolioID}` : "");
  if (tool === "order_place") {
    const side = compactText(args.side).toUpperCase();
    const qty = compactText(args.qty);
    const rejected = result?.status === "rejected" || result?.code || result?.detail;
    const order = [side, qty, symbol].filter(Boolean).join(" ");
    return rejected ? `Order rejected: ${compactText(result?.code || result?.detail, order || "order")}` : `Placed ${order || "order"}`;
  }
  if (tool === "market_quote" && symbol) return `Checked ${symbol} price`;
  if (tool === "market_history" && symbol) return `Reviewed ${symbol} chart`;
  if (tool === "positions_list") return "Reviewed open exposure";
  if (tool === "account_summary") return "Checked account risk";
  if (tool === "portfolio_get") return "Reviewed portfolio state";
  if (tool === "journal_write") return "Wrote portfolio journal note";
  if (tool === "alert_create") return `Created alert${target ? ` for ${target}` : ""}`;
  return `${labelForTool(tool)}${target ? ` · ${target}` : ""}`;
}

// ─── Icons (SVG, theme-aware via currentColor) ─────────────────────

const Icon = {
  Plus:  () => <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round"><path d="M12 5v14M5 12h14"/></svg>,
  X:     () => <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M18 6 6 18M6 6l12 12"/></svg>,
  Pause: () => <svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="5" width="4" height="14" rx="1"/><rect x="14" y="5" width="4" height="14" rx="1"/></svg>,
  Play:  () => <svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><path d="M8 5v14l11-7z"/></svg>,
  Refresh: () => <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M3 12a9 9 0 0 1 15-6.7L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-15 6.7L3 16"/><path d="M3 21v-5h5"/></svg>,
  ExternalLink: () => <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M21 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5"/></svg>,
  Trash: () => <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/><path d="M10 11v5M14 11v5"/></svg>,
};

// ─── Chart components (hand-rolled SVG, no chart-lib dep) ─────────

// ─── Chart helpers ────────────────────────────────────────────────

// catmullRomPath — converts a list of points to an SVG `d` string that
// smoothly interpolates between them with cubic Bezier curves derived
// from the Catmull-Rom spline. Tension = 0.5 (the canonical "uniform"
// flavor used by most chart libraries).
function catmullRomPath(points: [number, number][]): string {
  if (points.length === 0) return "";
  if (points.length === 1) return `M ${points[0]![0]} ${points[0]![1]}`;
  if (points.length === 2) return `M ${points[0]![0]} ${points[0]![1]} L ${points[1]![0]} ${points[1]![1]}`;
  let d = `M ${points[0]![0]} ${points[0]![1]}`;
  for (let i = 0; i < points.length - 1; i++) {
    const p0 = points[Math.max(i - 1, 0)]!;
    const p1 = points[i]!;
    const p2 = points[i + 1]!;
    const p3 = points[Math.min(i + 2, points.length - 1)]!;
    const cp1x = p1[0] + (p2[0] - p0[0]) / 6;
    const cp1y = p1[1] + (p2[1] - p0[1]) / 6;
    const cp2x = p2[0] - (p3[0] - p1[0]) / 6;
    const cp2y = p2[1] - (p3[1] - p1[1]) / 6;
    d += ` C ${cp1x.toFixed(2)} ${cp1y.toFixed(2)}, ${cp2x.toFixed(2)} ${cp2y.toFixed(2)}, ${p2[0].toFixed(2)} ${p2[1].toFixed(2)}`;
  }
  return d;
}

// formatYTick — terse number formatter for axis labels. The bottom-row
// formatPrice has the dollar sign + commas; here we want the smallest
// readable form (no `$` to save horizontal room, since the chip is
// narrow and the asset-class chip in the header already conveys the
// currency).
function formatYTick(v: number, assetClass: string): string {
  if (!isFinite(v)) return "—";
  if (assetClass === "polymarket") return `${(v * 100).toFixed(0)}¢`;
  const abs = Math.abs(v);
  if (abs >= 10_000) return v.toLocaleString(undefined, { maximumFractionDigits: 0 });
  if (abs >= 100)    return v.toLocaleString(undefined, { maximumFractionDigits: 1 });
  if (abs >= 1)      return v.toFixed(2);
  return v.toFixed(4);
}

// formatTimeTick — chart x-axis labels per range. Time-of-day for
// intraday, dates for multi-day. Uses Intl.DateTimeFormat for proper
// locale handling.
function formatTimeTick(unixSeconds: number, range: ChartRange): string {
  const d = new Date(unixSeconds * 1000);
  if (!isFinite(d.getTime())) return "";
  switch (range) {
    case "1D":
      return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
    case "5D":
      return d.toLocaleString([], { weekday: "short", hour: "2-digit", hour12: false });
    case "1M":
    case "3M":
      return d.toLocaleDateString([], { month: "short", day: "numeric" });
    case "1Y":
    case "ALL":
      return d.toLocaleDateString([], { month: "short", year: "2-digit" });
  }
}

// ─── Layout primitives ─────────────────────────────────────────────

function Section({ title, action, children }: {
  title: string;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="mb-6">
      <div className="flex items-center justify-between mb-2">
        <h2 className="text-xs font-semibold uppercase tracking-wider text-text-dim">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

function EmptyState({ title, hint }: { title: string; hint?: string }) {
  return (
    <div className="p-8 text-center text-text-muted text-sm">
      <div className="font-medium text-text mb-1">{title}</div>
      {hint && <div className="opacity-80 text-xs">{hint}</div>}
    </div>
  );
}

function ErrorBar({ text, onDismiss }: { text: string; onDismiss: () => void }) {
  return (
    <div className="px-4 py-2 bg-error/10 text-error text-sm flex items-center gap-2 border-b border-error/30">
      <span className="flex-1">{text}</span>
      <button onClick={onDismiss} className="p-1 rounded hover:bg-error/20"><Icon.X /></button>
    </div>
  );
}

function PortfolioStatusPill({ status, mode }: { status: string; mode: string }) {
  const cls =
    status === "active"
      ? "bg-green/10 text-green border-green/40"
      : status === "halted"
      ? "bg-red/10 text-red border-red/40"
      : "bg-amber/10 text-amber border-amber/40";
  return (
    <span className={`text-xs px-2 py-0.5 rounded-full border uppercase tracking-wide font-semibold inline-flex items-center gap-1 ${cls}`}>
      {status}
      {mode !== "paper" && <span className="opacity-70 normal-case">· {mode.replaceAll("_", " ")}</span>}
    </span>
  );
}

function pnlClass(n: number | undefined): string {
  if (n == null || n === 0) return "text-text";
  return n > 0 ? "text-green" : "text-red";
}

// ─── Main ──────────────────────────────────────────────────────────

type TabId = "strategies" | "backtests" | "futures" | "hedges" | "arbitrage" | "python";

export default function StrategiesPanel(props: NativePanelProps) { return <StrategiesPanelInstance key={`${props.projectId}:${props.installId}`} {...props} />; }
function StrategiesPanelInstance({ projectId, installId }: NativePanelProps) {
  const [tab, setTab] = useState<TabId>("strategies");
  const [portfolios, setPortfolios] = useState<Portfolio[]>([]);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [riskRefresh, setRiskRefresh] = useState(0);

  const withParams = useCallback((extra: Record<string, string> = {}) => {
    const u = new URLSearchParams({ project_id: projectId, install_id: String(installId), ...extra });
    return u.toString();
  }, [projectId, installId]);

  const api = useCallback(async <T,>(method: string, path: string, params?: Record<string, string>, body?: unknown): Promise<T> => {
    const opts: RequestInit = { method, credentials: "same-origin", headers: {} };
    if (body !== undefined) {
      (opts.headers as Record<string, string>)["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(`${API}${path}?${withParams(params || {})}`, opts);
    if (!res.ok) {
      let detail = ""; try { detail = await res.text(); } catch {}
      throw new Error(`${res.status}: ${detail || res.statusText}`);
    }
    return res.json() as Promise<T>;
  }, [withParams]);

  const portfolioGeneration = useRef(0);
  const loadPortfolios = useCallback(async () => {
    const generation = ++portfolioGeneration.current;
    try {
      const r = await api<{ portfolios?: Portfolio[] }>("GET", "/portfolios");
      if (generation !== portfolioGeneration.current) return;
      const list = r.portfolios || [];
      setPortfolios(list);
      setSelectedId((cur) => cur ?? (list[0]?.id ?? null));
      setError(null);
    } catch (e) { setError((e as Error).message); }
  }, [api]);

  useEffect(() => { loadPortfolios(); }, [loadPortfolios]);

  useAppEvents("strategies", projectId, (ev) => {
    if (["portfolio.created", "portfolio.status.changed", "portfolio.live_armed.changed", "portfolio.agent.changed", "order.filled", "position.changed", "corporate_action.applied"].includes(ev.topic)) {
      loadPortfolios();
    }
    if (["risk.policy.changed", "risk.limit.breached", "portfolio.objective.changed", "portfolio.performance.updated", "portfolio.universe.changed"].includes(ev.topic)) {
      setRiskRefresh((n) => n + 1);
    }
  });

  const selected = useMemo(
    () => portfolios.find((p) => p.id === selectedId) || null,
    [portfolios, selectedId],
  );

  return (
    <div className="h-full flex flex-col bg-bg text-text text-sm">
      <header className="px-4 py-2 flex items-center gap-3 border-b border-border">
        <h1 className="text-sm font-semibold m-0">Strategies</h1>
        <select
          value={selectedId ?? ""}
          onChange={(e) => setSelectedId(e.target.value ? Number(e.target.value) : null)}
          className="text-xs px-2 py-1 bg-bg-input border border-border rounded text-text"
        >
          <option value="">— Select portfolio —</option>
          {portfolios.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name} {p.execution_environment === "broker_live" ? "(LIVE)" : p.execution_environment === "broker_paper" ? "(PAPER BROKER)" : ""}
            </option>
          ))}
        </select>
        {selected && <PortfolioStatusPill status={selected.status} mode={selected.execution_environment || selected.mode} />}
        <span className="flex-1" />
        <button
          onClick={loadPortfolios}
          title="Refresh"
          disabled={busy}
          className="p-1.5 rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50"
        ><Icon.Refresh /></button>
        <button className="text-xs text-text-dim hover:text-accent" onClick={async () => { setBusy(true); try { await api("POST", "/legacy/import"); await loadPortfolios(); } catch (e) { setError((e as Error).message); } finally { setBusy(false); } }}>Import legacy research</button>
      </header>

      <nav className="flex overflow-x-auto border-b border-border px-3 text-xs">
        {(["strategies","backtests","futures","hedges","arbitrage","python"] as TabId[]).map((id) => {
          const active = id === tab;
          return (
            <button
              key={id}
              onClick={() => setTab(id)}
              className={`px-3 py-2 capitalize ${
                active
                  ? "text-text font-semibold border-b-2 border-accent -mb-px"
                  : "text-text-muted hover:text-text border-b-2 border-transparent -mb-px"
              }`}
            >{id}</button>
          );
        })}
      </nav>

      {error && <ErrorBar text={error} onDismiss={() => setError(null)} />}

      <div className="flex-1 overflow-auto p-4">
        {tab === "python" && <PythonLab key={projectId} api={api} />}
        {tab === "hedges" && <HedgeBooks api={api} research />}
        {tab === "arbitrage" && <VenueBooks api={api} research />}
        {tab === "futures" && <ContractAssignments api={api} />}
        {tab === "strategies" && (
          <StrategiesTab portfolio={selected} api={api} projectId={projectId} setError={setError} />
        )}
        {tab === "backtests" && (
          <BacktestsTab portfolio={selected} api={api} projectId={projectId} setError={setError} />
        )}
      </div>
    </div>
  );
}

// ─── Portfolios tab ────────────────────────────────────────────────

function Stat({ label, value, sub, colorClass }: { label: string; value: string; sub?: string; colorClass?: string }) {
  return (
    <div>
      <div className="text-xs uppercase tracking-wide text-text-dim font-medium">{label}</div>
      <div className={`font-semibold ${colorClass || "text-text"}`}>
        {value}{sub && <span className="text-xs font-normal opacity-80 ml-1">{sub}</span>}
      </div>
    </div>
  );
}

function FieldLabel({ children }: { children: React.ReactNode }) {
  return <label className="block text-xs uppercase tracking-wide font-medium text-text-dim mb-1">{children}</label>;
}
const inputClass = "w-full text-sm px-2 py-1.5 bg-bg-input border border-border rounded text-text";

function Metric({ label, value, sub, colorClass }: {
  label: string;
  value: string;
  sub?: string;
  colorClass?: string;
}) {
  return (
    <div className="p-2 rounded bg-bg-input border border-border">
      <FieldLabel>{label}</FieldLabel>
      <div className={`text-sm font-medium tabular-nums ${colorClass || "text-text"}`}>{value}</div>
      {sub && <div className={`text-xs tabular-nums ${colorClass || "text-text-dim"}`}>{sub}</div>}
    </div>
  );
}

// ─── Trade tab ────────────────────────────────────────────────────

// SymbolSelect — combobox over the engine's known universe. Filters by
// case-insensitive prefix as the operator types, shows asset-class
// chip + current mark per row, commits on click / Enter (so the chart
// doesn't refetch on every keystroke). Free-form text submission still
// works — useful for live brokers (Alpaca, Binance) that support
// thousands of symbols beyond what our universe knows about.
function SymbolSelect({ value, onCommit, universe, allowedClasses }: {
  value: string;
  onCommit: (s: string) => void;
  universe: Mark[];
  allowedClasses?: string[];
}) {
  const [query, setQuery] = useState(value);
  const [open, setOpen] = useState(false);
  const [activeIdx, setActiveIdx] = useState(0);
  const wrapRef = useRef<HTMLDivElement | null>(null);

  // Sync local query with parent's committed value (so click-a-chip
  // updates what's in the box).
  useEffect(() => { setQuery(value); }, [value]);

  // Close dropdown on outside click.
  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onDocClick);
    return () => document.removeEventListener("mousedown", onDocClick);
  }, []);

  const q = query.trim().toUpperCase();
  const matches = useMemo(() => {
    let pool = universe;
    if (allowedClasses && allowedClasses.length > 0) {
      pool = pool.filter((m) => allowedClasses.includes(m.asset_class));
    }
    if (q === "") return pool.slice(0, 50);
    return pool
      .filter((m) => m.symbol.toUpperCase().includes(q))
      .slice(0, 50);
  }, [q, universe, allowedClasses?.join(",")]);

  const commit = (s: string) => {
    const v = s.trim();
    setQuery(v);
    onCommit(v);
    setOpen(false);
  };

  return (
    <div ref={wrapRef} className="relative">
      <input
        value={query}
        onChange={(e) => { setQuery(e.target.value); setOpen(true); setActiveIdx(0); }}
        onFocus={() => setOpen(true)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") { e.preventDefault(); setActiveIdx((i) => Math.min(i + 1, matches.length - 1)); }
          else if (e.key === "ArrowUp") { e.preventDefault(); setActiveIdx((i) => Math.max(i - 1, 0)); }
          else if (e.key === "Enter") {
            e.preventDefault();
            if (open && matches[activeIdx]) commit(matches[activeIdx].symbol);
            else commit(query);
          } else if (e.key === "Escape") setOpen(false);
        }}
        onBlur={() => { /* commit happens via Enter/click; blur just commits typed value too */ commit(query); }}
        className={inputClass}
        placeholder="Search BTC, AAPL, POLY:… (type or pick)"
        autoComplete="off"
      />
      {open && matches.length > 0 && (
        <div className="absolute z-10 left-0 right-0 mt-1 max-h-64 overflow-auto bg-bg-card border border-border rounded shadow-lg">
          {matches.map((m, i) => {
            const active = i === activeIdx;
            const price = m.price ?? m.yes_price;
            const chg = m.change_pct_24h;
            return (
              <div
                key={m.symbol}
                onMouseDown={(e) => { e.preventDefault(); commit(m.symbol); }}
                onMouseEnter={() => setActiveIdx(i)}
                className={`flex items-center gap-2 px-2 py-1.5 text-xs cursor-pointer ${active ? "bg-bg-hover" : ""}`}
              >
                <span className={`px-2 py-0.5 rounded-full border font-semibold text-xs ${classBadgeClass(m.asset_class)}`}
                  style={{ minWidth: 60, textAlign: "center" }}>
                  {m.asset_class}
                </span>
                <span className="font-semibold text-text flex-1">{m.symbol}</span>
                {price != null && (
                  <span className="text-text-muted tabular-nums">{formatPrice(price, m.asset_class)}</span>
                )}
                {chg != null && (
                  <span className={`tabular-nums ${pnlClass(chg)}`} style={{ minWidth: 56, textAlign: "right" }}>
                    {formatPct(chg, 1)}
                  </span>
                )}
              </div>
            );
          })}
        </div>
      )}
      {open && q !== "" && matches.length === 0 && (
        <div className="absolute z-10 left-0 right-0 mt-1 px-2 py-2 bg-bg-card border border-border rounded text-xs text-text-dim">
          No match in known universe — press Enter to use "{query.trim()}" anyway
          (live brokers may support more symbols than we track).
        </div>
      )}
    </div>
  );
}

// WatchlistChips — click-to-load symbol chips above the chart. Each
// chip shows the symbol's current mark + 24h change; clicking sets
// the symbol input so the chart renders and the order form is ready
// to fill. The "+" button on the right adds the current symbol input
// to the watchlist if it's typed in but not yet tracked.
function WatchlistChips({ portfolio, api, currentSymbol, onSelect, setError }: {
  portfolio: Portfolio;
  api: <T>(m: string, p: string, q?: Record<string, string>, b?: unknown) => Promise<T>;
  currentSymbol: string;
  onSelect: (s: string) => void;
  setError: (e: string | null) => void;
}) {
  const watchlist = portfolio.watchlist || [];
  const [quotes, setQuotes] = useState<Record<string, Mark>>({});
  const [busy, setBusy] = useState(false);

  // Per-symbol quote fetch. Parallel, stale-while-revalidate — the
  // chips render with whatever marks we already cached; new arrivals
  // patch into the map.
  useEffect(() => {
    let cancelled = false;
    Promise.all(
      watchlist.map(async (sym) => {
        try {
          const r = await api<Mark>("GET", `/quotes/${encodeURIComponent(sym)}`);
          return [sym, r] as const;
        } catch { return null; }
      }),
    ).then((rows) => {
      if (cancelled) return;
      const next: Record<string, Mark> = {};
      for (const r of rows) if (r) next[r[0]] = r[1];
      setQuotes(next);
    });
    return () => { cancelled = true; };
  }, [watchlist.join(","), api]);

  const typed = currentSymbol.trim();
  const inWatchlist = typed && watchlist.some((s) => s.toUpperCase() === typed.toUpperCase());
  const canAdd = typed && !inWatchlist;

  const addToWatchlist = async () => {
    if (!canAdd) return;
    setBusy(true);
    try {
      await api("POST", `/portfolios/${portfolio.id}/watchlist`, undefined, { symbol: typed });
      // No need to mutate local watchlist — the portfolio reload via
      // SSE (watchlist.changed) will refresh selected.watchlist.
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };

  const removeFromWatchlist = async (sym: string) => {
    setBusy(true);
    try {
      await api("DELETE", `/portfolios/${portfolio.id}/watchlist`, { symbol: sym });
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };

  return (
    <Section
      title="Watchlist"
      action={canAdd && (
        <button
          onClick={addToWatchlist}
          disabled={busy}
          className="px-2 py-0.5 text-xs rounded border border-border text-text-muted hover:bg-bg-hover inline-flex items-center gap-1"
          title={`Track ${typed}`}
        ><Icon.Plus /> Add {typed}</button>
      )}
    >
      {watchlist.length === 0 ? (
        <div className="px-3 py-2 text-xs text-text-dim bg-bg-card border border-border rounded">
          No symbols tracked. Type a symbol below (e.g. <code>BTC-USD</code>, <code>AAPL</code>, <code>POLY:btc-100k-2026</code>) and click + Add.
        </div>
      ) : (
        <div className="flex gap-2 flex-wrap">
          {watchlist.map((sym) => {
            const q = quotes[sym];
            const active = currentSymbol.trim().toUpperCase() === sym.toUpperCase();
            const cls = inferAssetClass(sym);
            const price = q?.price ?? q?.yes_price;
            const chg = q?.change_pct_24h;
            return (
              <div
                key={sym}
                className={`group flex items-center gap-2 px-2 py-1 rounded border cursor-pointer transition-colors ${
                  active
                    ? "border-accent bg-accent/15"
                    : "border-border bg-bg-card hover:bg-bg-hover"
                }`}
                onClick={() => onSelect(sym)}
              >
                <span className={`text-xs font-semibold ${active ? "text-accent" : "text-text"}`}>{sym}</span>
                {price != null && (
                  <span className="text-xs text-text-muted tabular-nums">
                    {formatPrice(price, cls)}
                  </span>
                )}
                {chg != null && (
                  <span className={`text-xs tabular-nums ${pnlClass(chg)}`}>{formatPct(chg, 1)}</span>
                )}
                <button
                  onClick={(e) => { e.stopPropagation(); removeFromWatchlist(sym); }}
                  className="opacity-0 group-hover:opacity-100 text-text-dim hover:text-red"
                  title="Remove"
                ><Icon.X /></button>
              </div>
            );
          })}
        </div>
      )}
    </Section>
  );
}

// ─── Positions tab ────────────────────────────────────────────────

// ─── Agents tab ───────────────────────────────────────────────────

// ─── Strategies tab ───────────────────────────────────────────────

function StrategiesTab({ portfolio, api, projectId, setError }: {
  portfolio: Portfolio | null;
  api: <T>(m: string, p: string, q?: Record<string, string>, b?: unknown) => Promise<T>;
  projectId: string;
  setError: (e: string | null) => void;
}) {
  const [strategies, setStrategies] = useState<Strategy[]>([]);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [name, setName] = useState("Momentum rotation");
  const [description, setDescription] = useState("");
  const [definitionText, setDefinitionText] = useState("");
  const [evaluation, setEvaluation] = useState<StrategyEvaluation | null>(null);
  const [validation, setValidation] = useState<StrategyValidation | null>(null);
  const [ruleTape,setRuleTape]=useState("[]");
  const [ruleSimulation,setRuleSimulation]=useState("{}");
  const draftDefinition=useMemo(()=>{try{return JSON.parse(definitionText)}catch{return null}},[definitionText]);
  const [scorecard, setScorecard] = useState<StrategyScorecardPolicy | null>(null);
  const [riskEvidence, setRiskEvidence] = useState<PaperReport[]>([]);
  const [scorecardHistory, setScorecardHistory] = useState<StrategyScorecardEvaluation[]>([]);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const r = await api<{ strategies: Strategy[] }>("GET", "/strategies");
      const list = r.strategies || [];
      setStrategies(list);
      setSelectedId((cur) => cur ?? list[0]?.id ?? null);
    } catch (e) { setError((e as Error).message); }
  }, [api, setError]);

  useEffect(() => { load(); }, [load]);
  useEffect(() => {
    if (!portfolio) return;
    const symbols = cleanSymbolList(portfolio.watchlist?.length ? portfolio.watchlist : ["SPY", "QQQ", "TLT"]);
    setDefinitionText(JSON.stringify(defaultStrategyDefinition(symbols), null, 2));
  }, [portfolio?.id]);

  const selected = useMemo(
    () => strategies.find((s) => s.id === selectedId) || null,
    [strategies, selectedId],
  );
  const loadScorecard = useCallback(async () => {
    if (!portfolio || !selectedId) { setScorecard(null); setScorecardHistory([]); return; }
    try {
      const out = await api<{ policy: StrategyScorecardPolicy; evaluations: StrategyScorecardEvaluation[]; simulation_reports?:PaperReport[] }>("GET", `/strategies/${selectedId}/scorecard`, { portfolio_id: String(portfolio.id) });
      setRiskEvidence(out.simulation_reports || []); setScorecard(out.policy); setScorecardHistory(out.evaluations || []);
    } catch (e) { setError((e as Error).message); }
  }, [portfolio?.id, selectedId, api, setError]);
  useEffect(() => { loadScorecard(); }, [loadScorecard]);
  useAppEvents("strategies", projectId, (ev) => {
    const eventData = (ev.data || {}) as Record<string, any>;
    const eventPortfolioID = Number(eventData.portfolio_id || 0);
    const eventStrategyID = Number(eventData.strategy_id || eventData.id || 0);
    if (["strategy.created", "strategy.updated", "strategy.assigned"].includes(ev.topic)) load();
    if (["strategy.scorecard.policy.changed", "strategy.scorecard.evaluated", "strategy.promotion.changed"].includes(ev.topic)
      && (!eventPortfolioID || eventPortfolioID === portfolio?.id)
      && (!eventStrategyID || eventStrategyID === selectedId)) loadScorecard();
  });

  const create = async () => {
    setBusy(true);
    try {
      const definition = JSON.parse(definitionText);
      const r = await api<{ strategy: Strategy }>("POST", "/strategies", undefined, {
        name,
        description,
        status: "active",
        definition,
      });
      setSelectedId(r.strategy.id);
      setEvaluation(null);
      setValidation(null);
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const evaluate = async (strategy: Strategy) => {
    setBusy(true);
    try {
      const r = await api<{ evaluation: StrategyEvaluation }>("POST", `/strategies/${strategy.id}/evaluate`);
      setEvaluation(r.evaluation);
      setValidation(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const assign = async (strategy: Strategy) => {
    if (!portfolio) return;
    setBusy(true);
    try {
      await api("POST", `/strategies/${strategy.id}/assign`, undefined, {
        portfolio_id: portfolio.id,
        control_mode: "strategy",
        cadence: programTimeframe(strategy.definition),
      });
      await load();
      setError(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const validate = async (strategy: Strategy) => {
    if (!portfolio) return;
    setBusy(true);
    try {
      const r = await api<{ validation: StrategyValidation }>("POST", `/strategies/${strategy.id}/validate`, undefined, {
        portfolio_id: portfolio.id,
        name: `${strategy.name} validation`,
        start_at: defaultDate(-90),
        end_at: defaultDate(0),
        interval: programTimeframe(strategy.definition),
        split_pct: 0.7,
        starting_cash: portfolio.starting_cash || portfolio.cash || 100000,
        fee_bps: 1,
        slippage_bps: 5,
      });
      setValidation(r.validation);
      if (r.validation.scorecard) await loadScorecard();
      setEvaluation(null);
      setError(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const saveScorecard = async () => {
    if (!selected || !portfolio || !scorecard) return;
    setBusy(true);
    try {
      await api("PUT", `/strategies/${selected.id}/scorecard`, undefined, scorecard);
      await loadScorecard(); setError(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };
  const changePromotion = async (promotion_stage: StrategyScorecardPolicy["promotion_stage"]) => {
    if (!selected || !portfolio) return;
    setBusy(true);
    try {
      await api("POST", `/strategies/${selected.id}/promotion`, undefined, { portfolio_id: portfolio.id, promotion_stage });
      await loadScorecard(); setError(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const createBacktest = async (strategy: Strategy) => {
    if (!portfolio) return;
    setBusy(true);
    try {
      const simulation = JSON.parse(ruleSimulation || "{}");
      const inputs = ruleTape.trim() ? JSON.parse(ruleTape) : [];
      if (!Array.isArray(inputs)) throw new Error("The event tape must be a JSON array.");
      if (inputs.some((i: { type?: string }) => String(i?.type || "").startsWith("market."))) {
        // A complete supplied tape replaces captured history.
        await api("POST",`/portfolios/${portfolio.id}/backtests`,undefined,{name:`${strategy.name} rule replay`,strategy_id:strategy.id,starting_cash:portfolio.starting_cash||100000,inputs,simulation});
        setError(null);return;
      }
      const symbols = cleanSymbolList(programSymbols(strategy.definition));
      await api<{ backtest: BacktestRun }>("POST", `/portfolios/${portfolio.id}/backtests`, undefined, {
        name: `${strategy.name} replay`,
        strategy_id: strategy.id,
        symbols,
        simulation,
        ...(inputs.length ? { inputs } : {}),
        start_at: defaultDate(-90),
        end_at: defaultDate(0),
        interval: programTimeframe(strategy.definition),
        starting_cash: portfolio.starting_cash || portfolio.cash || 100000,
        fee_bps: 1,
        slippage_bps: 5,
      });
      setError(null);
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  if (!portfolio) return <EmptyState title="Pick a portfolio" hint="No portfolio selected." />;

  return (
    <div className="grid gap-4" style={{ gridTemplateColumns: "minmax(280px, 380px) minmax(0, 1fr)" }}>
      <Section title="Saved strategies">
        {strategies.length === 0 ? (
          <EmptyState title="No strategies" hint="Create a strategy definition." />
        ) : (
          <div className="divide-y divide-border border border-border rounded overflow-hidden">
            {strategies.map((strategy) => (
              <button
                key={strategy.id}
                onClick={() => { setSelectedId(strategy.id); setEvaluation(null); }}
                className={`w-full text-left px-3 py-2 hover:bg-bg-hover ${selectedId === strategy.id ? "bg-bg-input" : "bg-bg-card"}`}
              >
                <div className="flex items-center gap-2">
                  <span className="font-medium text-sm truncate">{strategy.name}</span>
                  <span className={`text-xs px-1.5 py-0.5 rounded font-semibold ${strategy.assignment_status === "assigned" ? "bg-green/10 text-green" : "bg-bg-input text-text-dim"}`}>
                    {strategy.assignment_status === "assigned" ? "assigned" : "unassigned"}
                  </span>
                  <span className="ml-auto text-xs text-text-dim">v{strategy.version}</span>
                </div>
                <div className="mt-1 text-xs text-text-dim truncate">
                  {programSymbols(strategy.definition).join(", ")}
                </div>
              </button>
            ))}
          </div>
        )}
        {selected && (
          <div className="mt-3">
            <div className="flex flex-wrap gap-2">
            <button disabled={busy} onClick={() => evaluate(selected)} className="px-2 py-1 text-xs rounded bg-accent text-bg font-medium disabled:opacity-50">
              Evaluate
            </button>
            <button disabled={busy} onClick={() => assign(selected)} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">
              Assign
            </button>
            <button disabled={busy} onClick={() => createBacktest(selected)} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">
              Backtest
            </button>
            <button disabled={busy} onClick={() => validate(selected)} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">
              Validate
            </button>
            </div>
            {selected.definition?.program && <div className="mt-3 grid gap-2 text-xs">
              <p>Backtests capture the last 90 days of the program's symbols at its timeframe. To replay your own data instead, import a sourced OHLC and quote tape; feature events alone are added to captured history. The configuration below sets costs, contracts and shorts. Live assignment evaluates each closed bar with the same engine; programs that short, use protective stops, limit entries or features stay backtest-only.</p>
              <label>Import event tape or result bundle<input type="file" accept=".json,application/json" className="block mt-1" onChange={async(e)=>{const file=e.target.files?.[0];if(!file)return;try{const raw=JSON.parse(await file.text());const inputs=Array.isArray(raw)?raw:raw.inputs;if(!Array.isArray(inputs))throw new Error("File must contain an event array or inputs field.");setRuleTape(JSON.stringify(inputs,null,2));if(raw.simulation||raw.spec?.config)setRuleSimulation(JSON.stringify(raw.simulation||raw.spec.config,null,2));setError(null);}catch(error){setError((error as Error).message)}}}/></label>
              <label>Market and clock events<textarea rows={6} className={`${inputClass} font-mono mt-1`} value={ruleTape} onChange={e=>setRuleTape(e.target.value)}/></label>
              <label>Execution configuration (contract multiplier, currency conversion, margin and costs)<textarea rows={5} className={`${inputClass} font-mono mt-1`} value={ruleSimulation} onChange={e=>setRuleSimulation(e.target.value)}/></label>
            </div>}
            {(selected.assignments || []).length > 0 && (
              <div className="mt-3 border border-border rounded overflow-hidden">
                {(selected.assignments || []).map((assignment) => (
                  <div key={assignment.id} className="px-3 py-2 text-xs border-t first:border-t-0 border-border bg-bg-card">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-text truncate">{assignment.portfolio_name || `Portfolio #${assignment.portfolio_id}`}</span>
                      <span className={`ml-auto px-1.5 py-0.5 rounded font-semibold ${assignment.eligibility === "eligible" ? "bg-green/10 text-green" : "bg-amber/10 text-amber"}`}>
                        {assignment.eligibility || "waiting"}
                      </span>
                    </div>
                    <div className="mt-1 text-text-dim">
                      v{assignment.strategy_version} · {assignment.cadence} · {(assignment.eligibility_reason || "schedule pending").replace(/_/g, " ")}
                    </div>
                    {assignment.next_eligible_at && (
                      <div className="mt-0.5 text-text-muted">Next eligible {new Date(assignment.next_eligible_at).toLocaleString()}</div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </Section>

      <div className="grid gap-4">
        <Section title="New strategy">
          <StrategyPresetPicker api={api} symbols={portfolio?.watchlist || []} onSelect={(preset)=>{setName(preset.name);setDescription(preset.description);setDefinitionText(JSON.stringify(preset.definition,null,2));if(preset.simulation)setRuleSimulation(JSON.stringify(preset.simulation,null,2));}} />
          <div className="grid gap-3" style={{ gridTemplateColumns: "minmax(180px, 1fr) minmax(180px, 1fr)" }}>
            <label className="text-xs">
              <FieldLabel>Name</FieldLabel>
              <input value={name} onChange={(e) => setName(e.target.value)} className={inputClass} />
            </label>
            <label className="text-xs">
              <FieldLabel>Description</FieldLabel>
              <input value={description} onChange={(e) => setDescription(e.target.value)} className={inputClass} />
            </label>
          </div>
          <button type="button" className="mt-2 px-2 py-1 text-xs rounded border border-border" onClick={()=>setDefinitionText(JSON.stringify({program:{version:"trading-rules/1",symbols:[portfolio.watchlist?.[0]||"SPY"],timeframe:"1h",timezone:"UTC",rules:[{id:"entry",on:"bar.close",when:{op:"crosses_above",args:[{metric:"ema",period:20},{metric:"sma",period:50}]},actions:[{kind:"enter",side:"buy",stop_pct:.01,sizing:{mode:"fixed_risk",amount:100}}]}]}},null,2))}>New trade rule strategy</button>
          {draftDefinition?.program && <details open className="mt-3"><summary className="cursor-pointer text-sm font-semibold">Visual rule builder</summary><div className="mt-2"><RuleProgramEditor program={draftDefinition.program} onChange={program=>setDefinitionText(JSON.stringify({program},null,2))}/></div></details>}
          <label className="block mt-3 text-xs">
            <FieldLabel>Definition JSON</FieldLabel>
            <textarea
              value={definitionText}
              onChange={(e) => setDefinitionText(e.target.value)}
              className={`${inputClass} font-mono h-72 resize-y`}
              spellCheck={false}
            />
          </label>
          <div className="mt-3 flex justify-end">
            <button disabled={busy || !name.trim()} onClick={create} className="px-3 py-1.5 text-xs rounded bg-accent text-bg font-medium hover:opacity-90 disabled:opacity-50">
              Create strategy
            </button>
          </div>
        </Section>

        <Section title="Evaluation">
          {validation ? (
            <StrategyValidationPanel validation={validation} />
          ) : evaluation ? (
            <div className="grid gap-3">
              <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(160px, 1fr))" }}>
                {evaluation.target_allocations.length === 0 ? (
                  <Stat label="Target" value="Cash" />
                ) : evaluation.target_allocations.map((a) => (
                  <Stat key={a.symbol} label={a.symbol} value={formatPct(a.weight * 100)} />
                ))}
              </div>
              <div className="text-xs text-text-dim">as of {new Date(evaluation.as_of).toLocaleString()}</div>
              <div className="space-y-1">
                {evaluation.decisions.map((d, i) => (
                  <div key={i} className="text-sm text-text">{d}</div>
                ))}
              </div>
              {evaluation.warnings && evaluation.warnings.length > 0 && (
                <div className="text-xs text-amber">{evaluation.warnings.join(" · ")}</div>
              )}
            </div>
          ) : (
            <EmptyState title="No evaluation" hint="Select a saved strategy and evaluate or validate it." />
          )}
        </Section>
        <Section title="Strategy scorecard & promotion">
          {!selected || !scorecard ? <EmptyState title="Select a strategy" hint="Scorecards are specific to a strategy and portfolio." /> : <div className="p-3 border border-border rounded bg-bg-card grid gap-3">
            <div className="flex items-center gap-2"><span className={`px-2 py-1 rounded text-xs font-semibold uppercase ${scorecard.promotion_stage === "suspended" ? "bg-red/10 text-red" : scorecard.promotion_stage === "live" ? "bg-green/10 text-green" : "bg-bg-input text-text-muted"}`}>{scorecard.promotion_stage.replaceAll("_", " ")}</span><span className="text-xs text-text-dim">{scorecardHistory.filter((e) => e.passed && e.policy_hash === scorecard.policy_hash).length} current passing evaluation(s)</span></div>
            <div className="grid grid-cols-2 gap-2">{scorecard.criteria.map((criterion, index) => <div key={`${criterion.metric}-${index}`} className="grid grid-cols-[1fr_70px_90px_auto] gap-1 items-end"><label className="text-xs text-text-muted">Metric<input value={criterion.metric} onChange={(e) => setScorecard({ ...scorecard, criteria: scorecard.criteria.map((c, i) => i === index ? { ...c, metric: e.target.value } : c) })} className={`${inputClass} mt-1 font-mono`} /></label><select value={criterion.operator} onChange={(e) => setScorecard({ ...scorecard, criteria: scorecard.criteria.map((c, i) => i === index ? { ...c, operator: e.target.value as "min" | "max" } : c) })} className={inputClass}><option value="min">min</option><option value="max">max</option></select><input type="number" step="any" value={criterion.threshold} onChange={(e) => setScorecard({ ...scorecard, criteria: scorecard.criteria.map((c, i) => i === index ? { ...c, threshold: Number(e.target.value) } : c) })} className={`${inputClass} font-mono`} /><div className="flex items-center gap-1 pb-1"><label className="text-[10px] text-text-dim flex items-center gap-1"><input type="checkbox" checked={criterion.required} onChange={(e) => setScorecard({ ...scorecard, criteria: scorecard.criteria.map((c, i) => i === index ? { ...c, required: e.target.checked } : c) })} />required</label><button title="Remove criterion" disabled={scorecard.criteria.length === 1} onClick={() => setScorecard({ ...scorecard, criteria: scorecard.criteria.filter((_, i) => i !== index) })} className="px-1 text-red disabled:opacity-30">×</button></div></div>)}</div>
            <button onClick={() => setScorecard({ ...scorecard, criteria: [...scorecard.criteria, { metric: `metric_${scorecard.criteria.length + 1}`, operator: "min", threshold: 0, required: true }] })} className="justify-self-start px-2 py-1 rounded border border-border text-xs">Add metric criterion</button>
            <div className="grid grid-cols-3 gap-3 text-xs"><label>Required passing runs<input type="number" min="1" value={scorecard.min_completed_runs} onChange={(e) => setScorecard({ ...scorecard, min_completed_runs: Number(e.target.value) })} className={`${inputClass} mt-1`} /></label><label className="flex items-center gap-2 mt-5"><input type="checkbox" checked={scorecard.require_out_of_sample} onChange={(e) => setScorecard({ ...scorecard, require_out_of_sample: e.target.checked })} />Require out-of-sample</label><label className="flex items-center gap-2 mt-5"><input type="checkbox" checked={scorecard.enforcement_enabled} onChange={(e) => setScorecard({ ...scorecard, enforcement_enabled: e.target.checked })} />Enforce paper/live gate</label></div>
            <button disabled={busy} onClick={saveScorecard} className="px-3 py-1.5 rounded bg-accent text-bg text-xs font-semibold">Save scorecard</button>
            <div className="flex flex-wrap gap-2 border-t border-border pt-3">{(["research", "paper_candidate", "paper", "live_candidate", "live"] as const).map((stage) => <button key={stage} disabled={busy || stage === scorecard.promotion_stage} onClick={() => changePromotion(stage)} className="px-2 py-1 rounded border border-border text-xs disabled:opacity-40">{stage.replaceAll("_", " ")}</button>)}<button disabled={busy} onClick={() => changePromotion("suspended")} className="px-2 py-1 rounded border border-red/40 text-red text-xs">Suspend</button></div>
            <div className="grid gap-1">{riskEvidence.filter(r=>r.strategy_version===selected?.version).slice(0,1).map(r=><details key={r.id}><summary className="text-xs cursor-pointer">Paper readiness · {r.assessment}</summary><RiskReport r={r}/></details>)}
            {scorecardHistory.slice(0, 5).map((entry) => { const current = entry.policy_hash === scorecard.policy_hash; return <div key={entry.id} className="flex justify-between text-xs border-t border-border pt-1"><span>run #{entry.backtest_run_id} · {entry.evaluation_scope} · v{entry.strategy_version}</span><span className={!current ? "text-text-dim" : entry.passed ? "text-green" : "text-red"}>{entry.verdict}{current ? "" : " · superseded"}</span></div>; })}</div>
          </div>}
        </Section>
      </div>
    </div>
  );
}

function StrategyValidationPanel({ validation }: { validation: StrategyValidation }) {
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className={`px-2 py-0.5 rounded font-semibold uppercase tracking-wide ${validation.verdict === "pass" ? "bg-green/10 text-green" : validation.verdict === "overfit_risk" ? "bg-amber/10 text-amber" : "bg-red/10 text-red"}`}>
          {validation.verdict.replace(/_/g, " ")}
        </span>
        <span className="text-text-dim">
          {Math.round(validation.split_pct * 100)}% in sample · {Math.round((1 - validation.split_pct) * 100)}% out of sample
        </span>
        <span className="text-text-dim">{validation.market_source}</span>
      </div>
      <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(210px, 1fr))" }}>
        <StrategyValidationPeriodCard title="In sample" period={validation.train} />
        <StrategyValidationPeriodCard title="Out of sample" period={validation.test} />
      </div>
    </div>
  );
}

function StrategyValidationPeriodCard({ title, period }: { title: string; period: StrategyValidationPeriod }) {
  const metrics = period.metrics || period.performance?.metrics || {};
  return (
    <div className="rounded border border-border bg-bg-input p-3">
      <div className="flex items-center gap-2 mb-2">
        <div className="text-xs font-semibold uppercase tracking-wide text-text-dim">{title}</div>
        <span className="ml-auto text-xs text-text-dim">run #{period.run.id}</span>
      </div>
      <div className="grid grid-cols-2 gap-2 text-xs">
        <Metric label="Return" value={formatPct(metrics.return_pct)} colorClass={pnlClass(metrics.return_pct)} />
        <Metric label="Sharpe" value={formatRatio(metrics.sharpe_ratio)} colorClass={pnlClass(metrics.sharpe_ratio)} />
        <Metric label="Max DD" value={formatPct(metrics.max_drawdown_pct)} colorClass={pnlClass(metrics.max_drawdown_pct)} />
        <Metric label="Equity" value={formatUSD(metrics.equity ?? period.run.starting_cash)} />
      </div>
      <div className="mt-2 text-xs text-text-dim">
        {period.run.start_at} to {period.run.end_at} · {period.run.current_step}/{period.run.total_steps}
      </div>
    </div>
  );
}

type IndicatorPreset = {id:string;name:string;description:string;definition:Record<string,unknown>;simulation?:Record<string,unknown>};
type IndicatorCatalog = {presets:IndicatorPreset[];rule_presets?:IndicatorPreset[];limitations:string;rule_engine?:{authoring?:Record<string,unknown>}};
export function StrategyPresetPicker({api,symbols,onSelect}:{api:<T>(m:string,p:string,q?:Record<string,string>,b?:unknown)=>Promise<T>;symbols:string[];onSelect:(preset:IndicatorPreset)=>void}) {
 const [catalog,setCatalog]=useState<IndicatorCatalog|null>(null);
 const [error,setCatalogError]=useState("");
 useEffect(()=>{let active=true;api<IndicatorCatalog>("GET","/strategies/catalog",{symbols:symbols.join(",")}).then(r=>{if(active){setCatalog(r);setCatalogError("")}}).catch(e=>{if(active)setCatalogError(e.message)});return()=>{active=false}},[api,symbols.join(",")]);
 return <div className="mb-3 p-3 rounded border border-border bg-bg-input">
  <div className="text-sm font-semibold">Strategy templates</div>
  <p className="my-2 text-xs text-text-muted">Templates build on your watchlist; trade examples name their instrument. Load a draft, review the rules and execution assumptions, then backtest.</p>
  {error&&<p className="text-xs text-red">{error}</p>}
  <div className="flex flex-wrap gap-2">{[...(catalog?.presets||[]),...(catalog?.rule_presets||[])].map(p=><button type="button" key={p.id} title={p.description} onClick={()=>onSelect(p)} className="text-xs px-2 py-1 border border-border rounded hover:bg-bg-hover">{p.name}</button>)}</div>
  {catalog&&<details className="mt-3 text-xs"><summary className="cursor-pointer">Rule syntax</summary><dl className="space-y-2 my-2">{Object.entries(catalog.rule_engine?.authoring||{}).map(([k,v])=><div key={k}><dt className="font-mono font-semibold">{k}</dt><dd className="text-text-muted whitespace-pre-wrap">{typeof v==="string"?v:JSON.stringify(v)}</dd></div>)}</dl><p className="my-2 text-text-muted">{catalog.limitations}</p></details>}
 </div>
}

type StrategyDefinitionShape = { program?: { symbols?: string[]; timeframe?: string } };
function programSymbols(def?: StrategyDefinitionShape | Record<string, any>): string[] {
  return (def as StrategyDefinitionShape | undefined)?.program?.symbols || [];
}
function programTimeframe(def?: StrategyDefinitionShape | Record<string, any>): string {
  return (def as StrategyDefinitionShape | undefined)?.program?.timeframe || "1d";
}

// A month-end rotation: hold the two strongest symbols by 20-bar return that
// trade above their 20-bar average, equal weight.
function defaultStrategyDefinition(symbols: string[]) {
  const clean = cleanSymbolList(symbols.length ? symbols : ["SPY", "QQQ", "TLT"]);
  const ret = { metric: "return", period: 20 };
  return {
    program: {
      version: "trading-rules/1",
      symbols: clean,
      timeframe: "1d",
      timezone: "America/New_York",
      initial: { last_month: 0 },
      rules: [{
        id: "rotate",
        on: "bar.close",
        repeat: "always",
        when: { op: "!=", args: [{ metric: "month" }, { name: "last_month" }] },
        actions: [
          {
            kind: "target",
            weight: { op: "if", args: [{ op: "and", args: [{ op: "top", args: [ret, { value: Math.min(2, clean.length) }] }, { op: ">", args: [{ metric: "close" }, { metric: "sma", period: 20 }] }] }, { value: 1 }, { value: 0 }] },
            construct: { normalize: "gross", gross: 1, max_position: 0.6 },
          },
          { kind: "set", name: "last_month", value: { metric: "month" } },
        ],
      }],
    },
  };
}

// ─── Backtests tab ────────────────────────────────────────────────

function BacktestsTab({ portfolio, api, projectId, setError }: {
  portfolio: Portfolio | null;
  api: <T>(m: string, p: string, q?: Record<string, string>, b?: unknown) => Promise<T>;
  projectId: string;
  setError: (e: string | null) => void;
}) {
  const [runs, setRuns] = useState<BacktestRun[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<number | null>(null);
  const [events, setEvents] = useState<BacktestEvent[]>([]);
  const [liveEvents, setLiveEvents] = useState<BacktestLiveEvent[]>([]);
  const [performance, setPerformance] = useState<BacktestPerformance | null>(null);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [agentDirective, setAgentDirective] = useState("");
  const [agentTriggers, setAgentTriggers] = useState("market.quote,feature.*,news.*,execution.fill");
  const [extraEvents, setExtraEvents] = useState("[]");
  const [decisionBudget, setDecisionBudget] = useState("1000");
  const [symbolQuery, setSymbolQuery] = useState("");
  const [selectedSymbols, setSelectedSymbols] = useState<string[]>([]);
  const [universe, setUniverse] = useState<Mark[]>([]);
  const [startAt, setStartAt] = useState(defaultDate(-90));
  const [endAt, setEndAt] = useState(defaultDate(0));
  const [interval, setBacktestInterval] = useState("1d");
  const [startingCash, setStartingCash] = useState("");
  const [feeBps, setFeeBps] = useState("1");
  const [slippageBps, setSlippageBps] = useState("5");
  const liveSeenRef = useRef<Set<string>>(new Set());

  const load = useCallback(async () => {
    if (!portfolio) return;
    try {
      const r = await api<{ backtests: BacktestRun[] }>("GET", `/portfolios/${portfolio.id}/backtests`);
      const list = r.backtests || [];
      setRuns(list);
      setSelectedRunId((cur) => cur ?? list[0]?.id ?? null);
      setError(null);
    } catch (e) { setError((e as Error).message); }
  }, [portfolio?.id, api, setError]);

  const selectedRun = useMemo(
    () => runs.find((r) => r.id === selectedRunId) || null,
    [runs, selectedRunId],
  );
  const liveEnvironmentID = selectedRun?.environment_id || null;
  const liveAgentID = selectedRun?.environment_agent_id || null;

  const loadEvents = useCallback(async () => {
    if (!selectedRun) {
      setEvents([]);
      return;
    }
    try {
      const r = await api<{ events: BacktestEvent[] }>("GET", `/backtests/${selectedRun.id}/events`, { limit: "80" });
      setEvents(r.events || []);
      if (selectedRun.summary?.engine_version) {
        setLiveEvents((r.events||[]).filter(ev=>ev.kind==="fill"||ev.kind==="strategy.decision"||ev.kind.startsWith("order.")).map((ev):BacktestLiveEvent=>{
          const data=(ev.data||{}) as Record<string,any>;
          return {id:`simulation:${ev.id}`,kind:ev.kind==="strategy.decision"?"thinking":"order",summary:ev.kind==="strategy.decision"?(data.decisions||[data.rule&&`${data.rule}: ${data.status}`].filter(Boolean)).join("; "):`${ev.kind} · ${[data.side,data.qty,data.symbol].filter(x=>x!==undefined).join(" ")}${data.price?` @ ${formatUSD(data.price)}`:""}`,detail:ev.message.split(" · ")[0],time:ev.created_at};
        }));
      }
    } catch (e) { setError((e as Error).message); }
  }, [selectedRun?.id, api, setError]);
  const loadPerformance = useCallback(async () => {
    if (!selectedRun) {
      setPerformance(null);
      return;
    }
    if (!selectedRun.summary?.engine_version && selectedRun.run_kind !== "strategy" && (!selectedRun.environment_id || !selectedRun.environment_portfolio_id)) {
      setPerformance(null);
      return;
    }
    try {
      const r = await api<{ performance: BacktestPerformance }>("GET", `/backtests/${selectedRun.id}/performance`);
      setPerformance(r.performance || null);
    } catch (e) { setError((e as Error).message); }
  }, [selectedRun?.id, selectedRun?.run_kind, selectedRun?.environment_id, selectedRun?.environment_portfolio_id, api, setError]);

  useEffect(() => { load(); }, [load]);
  useEffect(() => { loadEvents(); }, [loadEvents]);
  useEffect(() => { loadPerformance(); }, [loadPerformance]);
  useEffect(() => {
    if (selectedRun?.status !== "running") return;
    const t = window.setInterval(() => { load(); loadEvents(); loadPerformance(); }, 2000);
    return () => window.clearInterval(t);
  }, [selectedRun?.status, loadPerformance]);
  useEffect(() => {
    liveSeenRef.current = new Set();
    setLiveEvents([]);
    setPerformance(null);
  }, [selectedRun?.id]);
  useEffect(() => {
    if (!liveAgentID) return;
    let cancelled = false;
    fetch(`/api/telemetry?agent_id=${encodeURIComponent(String(liveAgentID))}&limit=80`, {
      credentials: "include",
    })
      .then((r) => r.ok ? r.json() : Promise.reject(new Error(`telemetry backfill: ${r.status}`)))
      .then((events: TelemetryEvent[]) => {
        if (cancelled) return;
        const items = (events || [])
          .slice()
          .reverse()
          .map(summarizeBacktestTelemetryEvent)
          .filter((item): item is BacktestLiveEvent => !!item);
        if (items.length === 0) return;
        setLiveEvents((prev) => mergeBacktestLiveEvents(prev, items, liveSeenRef.current));
      })
      .catch(() => undefined);
    return () => { cancelled = true; };
  }, [liveAgentID, selectedRun?.id]);
  useEffect(() => {
    api<{ symbols: Mark[] }>("GET", "/universe")
      .then((r) => setUniverse(r.symbols || []))
      .catch(() => undefined);
  }, [api]);
  useAppEvents("strategies", projectId, (ev) => {
    if (ev.topic.startsWith("trading.backtest.")) {
      const data = (ev.data || {}) as Record<string, any>;
      if (data.backtest_id && data.backtest_id !== selectedRunId) return;
      load();
      loadEvents();
      loadPerformance();
    }
  });
  useEnvironmentAgentTelemetryEvents(liveEnvironmentID, liveAgentID, (ev) => {
    if (!liveAgentID || ev.instance_id !== liveAgentID) return;
    const item = summarizeBacktestTelemetryEvent(ev);
    if (!item) return;
    setLiveEvents((prev) => mergeBacktestLiveEvents(prev, [item], liveSeenRef.current));
  });
  useDirectAppEvents("trading", liveEnvironmentID, (ev) => {
    if (!liveEnvironmentID || ev.project_id !== liveEnvironmentID) return;
    if (ev.topic === "tick") return;
    const key = `app:${ev.seq}:${ev.topic}`;
    if (liveSeenRef.current.has(key)) return;
    liveSeenRef.current.add(key);
    const item = summarizeBacktestAppEvent(key, ev.topic, (ev.data || {}) as Record<string, any>, ev.time);
    if (!item) return;
    setLiveEvents((prev) => [item, ...prev.filter((x) => x.id !== item.id)].slice(0, 80));
    if (ev.topic === "order.filled" || ev.topic === "position.changed" || ev.topic === "trading.backtest.market_step") {
      loadPerformance();
    }
  });

  useEffect(() => {
    if (!portfolio) return;
    setName(`${portfolio.name} replay`);
    setAgentDirective(portfolio.mandate || "Evaluate the supplied events and manage the portfolio conservatively.");
    setExtraEvents("[]");
    setSelectedSymbols(cleanSymbolList(portfolio.watchlist || []));
    setSymbolQuery("");
    setStartingCash(String(Math.round(portfolio.starting_cash || portfolio.cash || 100000)));
    setBacktestInterval("1d");
  }, [portfolio?.id]);

  if (!portfolio) return <EmptyState title="Pick a portfolio" hint="No portfolio selected." />;

  const estimatedSteps = estimateBacktestSteps(startAt, endAt, interval, selectedSymbols);
  const estimatedRows = estimatedSteps * Math.max(selectedSymbols.length, 1);

  const create = async () => {
    setBusy(true);
    try {
      const body = {
        agent_simulation: {directive:agentDirective,trigger_types:agentTriggers.split(",").map(s=>s.trim()).filter(Boolean),max_decisions:Number(decisionBudget)||1000},
        inputs: JSON.parse(extraEvents),
        name,
        symbols: selectedSymbols,
        start_at: startAt,
        end_at: endAt,
        interval,
        starting_cash: Number(startingCash) || portfolio.starting_cash || portfolio.cash,
        fee_bps: Number(feeBps) || 0,
        slippage_bps: Number(slippageBps) || 0,
      };
      const r = await api<{ backtest: BacktestRun }>("POST", `/portfolios/${portfolio.id}/backtests`, undefined, body);
      setSelectedRunId(r.backtest.id);
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  const addSymbol = (symbol: string) => {
    const next = symbol.trim().toUpperCase();
    if (!next) return;
    setSelectedSymbols((prev) => prev.some((s) => s.toUpperCase() === next)
      ? prev
      : [...prev, next]);
    setSymbolQuery("");
  };
  const removeSymbol = (symbol: string) => {
    setSelectedSymbols((prev) => prev.filter((s) => s.toUpperCase() !== symbol.toUpperCase()));
  };

  const action = async (run: BacktestRun, op: "start" | "run" | "pause" | "step" | "cancel") => {
    setBusy(true);
    try {
      const r = await api<{ backtest?: BacktestRun; status?: string }>("POST", `/backtests/${run.id}/${op}`);
      if (r.backtest) {
        setRuns((prev) => prev.map((x) => x.id === r.backtest!.id ? r.backtest! : x));
      }
      await load();
      await loadEvents();
      await loadPerformance();
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };

  return (
    <>
      <Section title="New agent event simulation">
        <p className="text-xs text-text-dim mb-3">Uses the portfolio’s bound agent. Each decision runs against recorded events and portfolio state; simulated time pauses while the agent reasons.</p>
        <div className="grid gap-3 mb-3">
          <label><FieldLabel>Agent directive</FieldLabel><textarea className={inputClass} value={agentDirective} onChange={e=>setAgentDirective(e.target.value)} /></label>
          <label><FieldLabel>Events that trigger decisions (comma separated)</FieldLabel><input className={inputClass} value={agentTriggers} onChange={e=>setAgentTriggers(e.target.value)} /></label>
          <label><FieldLabel>Maximum agent decisions</FieldLabel><input type="number" min="1" max="10000" className={inputClass} value={decisionBudget} onChange={e=>setDecisionBudget(e.target.value)} /></label>
          <label><FieldLabel>Additional events (JSON)</FieldLabel><textarea className={inputClass} rows={4} value={extraEvents} onChange={e=>setExtraEvents(e.target.value)} placeholder='[{"id":"news-1","type":"news.article","symbol":"AAPL","event_time":"2026-01-05T15:00:00Z","available_at":"2026-01-05T15:00:05Z","metadata":{"headline":"Example"}}]' /></label>
        </div>
        <div className="grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))" }}>
          <label className="text-xs">
            <FieldLabel>Name</FieldLabel>
            <input value={name} onChange={(e) => setName(e.target.value)} className={inputClass} />
          </label>
          <div className="text-xs md:col-span-2">
            <FieldLabel>Symbols</FieldLabel>
            <SymbolSelect
              value={symbolQuery}
              onCommit={addSymbol}
              universe={universe}
              allowedClasses={portfolio.allowed_classes}
            />
            <div className="mt-2 flex flex-wrap gap-1 min-h-6">
              {selectedSymbols.length === 0 ? (
                <span className="text-xs text-text-dim">No symbols selected</span>
              ) : selectedSymbols.map((sym) => {
                const mark = universe.find((m) => m.symbol.toUpperCase() === sym.toUpperCase());
                const cls = mark?.asset_class || inferAssetClass(sym);
                return (
                  <button
                    key={sym}
                    type="button"
                    onClick={() => removeSymbol(sym)}
                    className={`text-xs px-2 py-0.5 rounded-full border font-semibold inline-flex items-center gap-1 ${classBadgeClass(cls)}`}
                    title={`Remove ${sym}`}
                  >
                    {sym} <Icon.X />
                  </button>
                );
              })}
            </div>
          </div>
          <label className="text-xs">
            <FieldLabel>Start</FieldLabel>
            <input type="date" value={startAt} onChange={(e) => setStartAt(e.target.value)} className={inputClass} />
          </label>
          <label className="text-xs">
            <FieldLabel>End</FieldLabel>
            <input type="date" value={endAt} onChange={(e) => setEndAt(e.target.value)} className={inputClass} />
          </label>
          <label className="text-xs">
            <FieldLabel>Interval</FieldLabel>
            <select value={interval} onChange={(e) => setBacktestInterval(e.target.value)} className={inputClass}>
              {backtestIntervals.map((opt) => (
                <option key={opt.value} value={opt.value}>{opt.label}</option>
              ))}
            </select>
          </label>
          <label className="text-xs">
            <FieldLabel>Cash</FieldLabel>
            <input value={startingCash} onChange={(e) => setStartingCash(e.target.value)} className={inputClass} inputMode="decimal" />
          </label>
          <label className="text-xs">
            <FieldLabel>Fee bps</FieldLabel>
            <input value={feeBps} onChange={(e) => setFeeBps(e.target.value)} className={inputClass} inputMode="decimal" />
          </label>
          <label className="text-xs">
            <FieldLabel>Slippage bps</FieldLabel>
            <input value={slippageBps} onChange={(e) => setSlippageBps(e.target.value)} className={inputClass} inputMode="decimal" />
          </label>
          <div className="flex items-end">
            <button
              onClick={create}
              disabled={busy || !portfolioAgentID(portfolio) || selectedSymbols.length === 0}
              className="w-full px-3 py-1.5 text-xs rounded bg-accent text-bg font-medium hover:opacity-90 disabled:opacity-50"
            >
              Create
            </button>
          </div>
        </div>
        <div className="mt-2 text-xs text-text-dim">
          Estimated replay: {estimatedSteps.toLocaleString()} steps · approximately {estimatedRows.toLocaleString()} stored market rows
        </div>
        {!portfolioAgentID(portfolio) && (
          <div className="mt-2 text-xs text-amber">Bind a portfolio agent before creating a backtest.</div>
        )}
      </Section>

      <Section title="Runs">
        <label className="inline-flex mb-3 px-3 py-2 border border-border rounded cursor-pointer text-xs">
          Import result bundle
          <input className="hidden" type="file" accept="application/json,.json" onChange={async (ev) => {
            const file=ev.currentTarget.files?.[0]; if (!file || !portfolio) return;
            try { const artifact=JSON.parse(await file.text()); const r=await api<{backtest:BacktestRun}>("POST","/backtests/import",undefined,{portfolio_id:portfolio.id,artifact}); setSelectedRunId(r.backtest.id);await load();setError(null); }
            catch(error){setError((error as Error).message);}
            ev.target.value="";
          }} />
        </label>
        {runs.length === 0 ? (
          <EmptyState title="No backtests" hint="Create a run for this portfolio." />
        ) : (
          <div className="grid gap-3" style={{ gridTemplateColumns: "minmax(260px, 360px) minmax(0, 1fr)" }}>
            <div className="border border-border rounded bg-bg-card overflow-hidden">
              {runs.map((run) => (
                <button
                  key={run.id}
                  onClick={() => setSelectedRunId(run.id)}
                  className={`w-full text-left px-3 py-2 border-t first:border-t-0 border-border hover:bg-bg-hover ${selectedRunId === run.id ? "bg-bg-input" : ""}`}
                >
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-sm truncate">{run.name}</span>
                    <BacktestStatus status={run.status} />
                  </div>
                  <div className="mt-1 text-xs text-text-dim">
                    {(run.run_kind || "agent")} · {run.start_at} to {run.end_at} · {run.interval} · {run.current_step}/{run.total_steps}
                  </div>
                </button>
              ))}
            </div>
            <div>
              {selectedRun ? (
                <>
                  {selectedRun.summary?.engine_version && !selectedRun.summary?.agent_replay_only && !selectedRun.summary?.validation_suite_id && <SimulationControls run={selectedRun} api={api} onChange={load} setError={setError} />}
                  <BacktestRunDetail run={selectedRun} events={events} liveEvents={liveEvents} performance={performance} busy={busy} onAction={action} />
 {selectedRun.status === "completed" && !!selectedRun.strategy_id && selectedRun.summary?.engine_version && <PathControls key={"paths"+selectedRun.id} source={selectedRun} runs={runs} api={api}/>}
 {selectedRun.summary?.engine_version && !selectedRun.summary?.agent_replay_only && <ValidationControls key={selectedRun.id} sourceId={selectedRun.id} agent={selectedRun.run_kind === "agent"} api={api} setError={setError} />}
                </>
              ) : (
                <EmptyState title="Select a run" />
              )}
            </div>
          </div>
        )}
      </Section>
    </>
  );
}

export function SimulationControls({run, api, onChange, setError}: {
  run: BacktestRun;
  api: <T>(m:string,p:string,q?:Record<string,string>,b?:unknown)=>Promise<T>;
  onChange:()=>Promise<void>;
  setError:(error:string|null)=>void;
}) {
  const [config,setConfig]=useState<Record<string,any>>({});
  const [inputs,setInputs]=useState("[]");
  const [saving,setSaving]=useState(false);
  useEffect(()=>{ if(run.status!=="queued")return; let active=true; api<{config:Record<string,any>;inputs:unknown[]}>("GET",`/backtests/${run.id}/simulation`).then(r=>{if(active){setConfig(r.config);setInputs(JSON.stringify(r.inputs||[],null,2))}}).catch(e=>setError(e.message));return()=>{active=false};},[run.id,run.status]);
  const download=async()=>{try{const bundle=await api<unknown>("GET",`/backtests/${run.id}/artifact`);const url=URL.createObjectURL(new Blob([JSON.stringify(bundle,null,2)],{type:"application/json"}));const a=document.createElement("a");a.href=url;a.download=`backtest-${run.id}.json`;a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);}catch(e){setError((e as Error).message)}};
  return <div className="p-3 mb-3 border border-border rounded bg-bg-card space-y-3">
    <div className="flex items-center justify-between"><span className="text-sm font-semibold">Event simulation</span><button className="text-xs border border-border px-2 py-1 rounded" onClick={download}>Download result bundle</button></div>
    <p className="text-xs text-amber">{run.summary?.execution_notes || `Execution uses captured quotes. With ${run.interval || "bar"} replay, even a small positive latency can miss a bar open and delay the fill until the next quote.`}</p>
    {run.summary?.result_sha256 && <div className="text-xs text-text-dim break-all">Result SHA-256: {run.summary.result_sha256}</div>}
    {run.status==="queued" && <details><summary className="cursor-pointer text-xs">Execution settings and additional inputs</summary>
      <div className="grid grid-cols-2 gap-2 mt-3">
        {([["seed","Random seed"],["submission_latency_ms","Order latency (ms)"],["cancellation_latency_ms","Cancel latency (ms)"],["latency_jitter_ms","Latency jitter (ms)"],["max_fill_qty","Maximum fill per quote (0 = unlimited)"],["participation_rate","Volume participation (0–1; 0 = unlimited)"]] as const).map(([key,label])=><label key={key} className="text-xs">{label}<input type="number" min="0" step="any" value={config[key]??0} onChange={e=>setConfig({...config,[key]:Number(e.target.value)})} className="w-full mt-1 p-2 rounded border border-border bg-bg-input"/></label>)}
        <label className="text-xs">Benchmark<select value={config.benchmark_symbol||run.symbols[0]} onChange={e=>setConfig({...config,benchmark_symbol:e.target.value})} className="w-full mt-1 p-2 rounded border border-border bg-bg-input">{run.symbols.map(symbol=><option key={symbol}>{symbol}</option>)}</select></label>
      </div>
      <button type="button" className="my-2 px-2 py-1 text-xs border border-border rounded" onClick={()=>setConfig({...config,submission_latency_ms:0,cancellation_latency_ms:0,latency_jitter_ms:0})}>Use idealized next-open timing (zero latency)</button>
      <p className="my-2 text-xs text-text-dim">Imported features become visible at their availability time. Strategies can reference indicators such as feature:sentiment.score. Bar replay estimates liquidity from the previous completed bar; fills wait for the next available quote after latency.</p>
      <label className="text-xs">Additional input events (JSON array)<textarea rows={5} value={inputs} onChange={e=>setInputs(e.target.value)} className="block w-full my-2 p-2 rounded border border-border bg-bg-input font-mono text-xs" placeholder='[{"id":"sentiment-1","type":"feature.sentiment","symbol":"AAPL","event_time":"2026-01-05T10:00:00Z","available_at":"2026-01-05T10:05:00Z","data":{"score":0.8}}]' /></label>
      <button disabled={saving} className="px-3 py-2 text-xs rounded bg-accent text-bg disabled:opacity-50" onClick={async()=>{setSaving(true);try{const extra=JSON.parse(inputs);if(!Array.isArray(extra))throw new Error("Inputs must be a JSON array");await api("PUT",`/backtests/${run.id}/inputs`,undefined,{simulation:config,inputs:extra});await onChange();setError(null);}catch(e){setError((e as Error).message)}finally{setSaving(false)}}}>Save simulation settings</button>
    </details>}
  </div>;
}

export function BacktestRunDetail({ run, events, liveEvents, performance, busy, onAction }: {
  run: BacktestRun;
  events: BacktestEvent[];
  liveEvents: BacktestLiveEvent[];
  performance: BacktestPerformance | null;
  busy: boolean;
  onAction: (run: BacktestRun, op: "start" | "run" | "pause" | "step" | "cancel") => void;
}) {
  const done = run.summary?.processed_events ?? run.current_step;
  const total = run.summary?.input_events ?? run.total_steps;
  const pct = run.status === "completed" ? 100 : total > 0 ? Math.min(99, Math.round(done / total * 100)) : 0;
  const prices = run.summary?.prices || [];
  return (
    <div className="space-y-3">
      <div className="p-3 border border-border rounded bg-bg-card">
        <div className="flex flex-wrap items-center gap-2">
          <strong className="text-sm">{run.name}</strong>
          {run.summary?.engine_version && <span className="text-xs text-text-dim">{done}/{total} events · {run.summary.simulation_time || "Awaiting start"}</span>}
          {run.summary?.reproduction_matches !== undefined && <span className={run.summary.reproduction_matches ? "text-green text-xs" : "text-red text-xs"}>{run.summary.reproduction_matches ? "Reproduction verified" : "Result differs from imported bundle"}</span>}
          <BacktestStatus status={run.status} />
          {run.summary?.validation_suite_id && <span className="text-xs text-text-dim">Managed by validation suite #{run.summary.validation_suite_id}</span>}
          {run.summary?.agent_waiting && <span className="text-xs text-text-dim">Agent deciding · simulated clock paused</span>}
          {run.run_kind === "strategy" ? (
            <span className="text-xs text-text-dim">strategy #{run.strategy_id}</span>
          ) : (
            <span className="text-xs text-text-dim">agent #{run.source_agent_id}</span>
          )}
          {run.environment_id && <span className="text-xs text-text-dim">env {run.environment_id}</span>}
          <span className="flex-1" />
          {!run.summary?.validation_suite_id && (run.status === "queued" || run.status === "failed") ? (
            <button disabled={busy} onClick={() => onAction(run, "start")} className="px-2 py-1 text-xs rounded bg-accent text-bg font-medium disabled:opacity-50">Start</button>
          ) : null}
          {!run.summary?.validation_suite_id && ["queued", "failed", "running", "paused"].includes(run.status) && (run.summary?.engine_version || run.current_step < run.total_steps) && (
            <button disabled={busy} onClick={() => onAction(run, "run")} className="px-2 py-1 text-xs rounded bg-accent text-bg font-medium disabled:opacity-50">Run</button>
          )}
          {!run.summary?.validation_suite_id && run.status === "running" && (
            <>
              <button disabled={busy} onClick={() => onAction(run, "step")} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">Step</button>
              <button disabled={busy} onClick={() => onAction(run, "pause")} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">Pause</button>
              <button disabled={busy} onClick={() => onAction(run, "cancel")} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">Cancel</button>
            </>
          )}
          {!run.summary?.validation_suite_id && run.status === "paused" && (
            <>
              <button disabled={busy} onClick={() => onAction(run, "step")} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">Step</button>
              <button disabled={busy} onClick={() => onAction(run, "cancel")} className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:bg-bg-hover disabled:opacity-50">Cancel</button>
            </>
          )}
        </div>
        <div className="mt-3 h-2 rounded bg-bg-input overflow-hidden">
          <div className="h-full bg-accent" style={{ width: `${pct}%` }} />
        </div>
        <div className="mt-2 grid grid-cols-2 md:grid-cols-5 gap-2 text-xs">
          <Metric label="Step" value={`${run.current_step}/${run.total_steps}`} />
          <Metric label="Interval" value={run.interval} />
          <Metric label="Cash" value={formatUSD(run.starting_cash)} />
          <Metric label="Fee" value={`${run.fee_bps} bps`} />
          <Metric label="Slippage" value={`${run.slippage_bps} bps`} />
        </div>
        {prices.length > 0 && (
          <div className="mt-3 flex flex-wrap gap-1">
            {prices.map((p) => (
              <span key={p.symbol} className="text-xs px-2 py-0.5 rounded bg-bg-input text-text-muted">
                {p.symbol} {formatPrice(p.price, p.asset_class || inferAssetClass(p.symbol))}
              </span>
            ))}
          </div>
        )}
        {run.error && <div className="mt-2 text-xs text-red">{run.error}</div>}
      </div>
      <BacktestPerformancePanel run={run} performance={performance} />
      <div className="border border-border rounded bg-bg-card overflow-hidden">
        <div className="px-3 py-2 border-b border-border text-xs font-semibold uppercase tracking-wide text-text-dim">
          {run.run_kind === "strategy" ? "Strategy activity" : "Live agent activity"}
        </div>
        {liveEvents.length === 0 ? (
          <EmptyState title="No live activity yet" />
        ) : liveEvents.map((ev) => (
          <div key={ev.id} className="px-3 py-2 border-t first:border-t-0 border-border flex gap-2">
            <span className={`mt-1 w-2 h-2 rounded-full shrink-0 ${liveEventDotClass(ev)}`} />
            <div className="min-w-0 flex-1">
              <div className="flex gap-2 text-xs">
                <span className="font-semibold uppercase tracking-wide text-accent">{ev.kind}</span>
                <span className="text-text-dim">{relTime(ev.time)}</span>
                {ev.detail && <span className="text-text-dim truncate">{ev.detail}</span>}
              </div>
              <div className="text-sm mt-0.5 break-words">{ev.summary}</div>
            </div>
          </div>
        ))}
      </div>
      <div className="border border-border rounded bg-bg-card overflow-hidden">
        <div className="px-3 py-2 border-b border-border text-xs font-semibold uppercase tracking-wide text-text-dim">
          Backtest events
        </div>
        {events.length === 0 ? (
          <EmptyState title="No events" />
        ) : events.map((ev) => (
          <div key={ev.id} className="px-3 py-2 border-t first:border-t-0 border-border">
            <div className="flex gap-2 text-xs">
              <span className="font-semibold uppercase tracking-wide text-accent">{ev.kind}</span>
              <span className="text-text-dim">{relTime(ev.created_at)}</span>
            </div>
            <div className="text-sm mt-0.5">{ev.message}</div>
          </div>
        ))}
      </div>
    </div>
  );
}

function BacktestPerformancePanel({ run, performance }: {
  run: BacktestRun;
  performance: BacktestPerformance | null;
}) {
  if (!run.summary?.engine_version && !run.environment_id && run.run_kind !== "strategy") {
    return (
      <div className="border border-border rounded bg-bg-card overflow-hidden">
        <div className="px-3 py-2 border-b border-border text-xs font-semibold uppercase tracking-wide text-text-dim">
          Performance
        </div>
        <EmptyState title="Start the run to see performance" />
      </div>
    );
  }
  const metrics = performance?.metrics || {};
  const series = performance?.series || [];
  const current = performance?.current;
  const pnl = metrics.total_pnl;
  const ret = metrics.return_pct;
  const orders = performance?.orders || [];
  const positions = performance?.positions || [];
  return (
    <div className="border border-border rounded bg-bg-card overflow-hidden">
      <div className="px-3 py-2 border-b border-border flex items-center gap-2">
        <div className="text-xs font-semibold uppercase tracking-wide text-text-dim">Performance</div>
        <span className="flex-1" />
        {performance?.error && <span className="text-xs text-amber truncate">{performance.error}</span>}
      </div>
      <div className="p-3">
        <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-xs">
          <Metric label="Equity" value={formatUSD(metrics.equity ?? current?.equity ?? run.starting_cash)} />
          <Metric label="P&L" value={formatUSD(pnl)} sub={formatPct(ret)} colorClass={pnlClass(pnl)} />
          <Metric label="Cash" value={formatUSD(metrics.cash ?? current?.cash)} />
          <Metric label="Max DD" value={formatPct(metrics.max_drawdown_pct)} colorClass={pnlClass(metrics.max_drawdown_pct)} />
          <Metric label="Sharpe" value={formatRatio(metrics.sharpe_ratio)} colorClass={pnlClass(metrics.sharpe_ratio)} />
          <Metric label="Sortino" value={formatRatio(metrics.sortino_ratio)} colorClass={pnlClass(metrics.sortino_ratio)} />
          <Metric label="CAGR" value={formatPct(metrics.cagr_pct)} colorClass={pnlClass(metrics.cagr_pct)} />
          <Metric label="Volatility" value={formatPct(metrics.annualized_volatility_pct)} />
          <Metric label="Calmar" value={formatRatio(metrics.calmar_ratio)} colorClass={pnlClass(metrics.calmar_ratio)} />
          <Metric label="Turnover" value={formatPct(metrics.turnover_pct)} />
          <Metric label="Open P&L" value={formatUSD(metrics.open_pnl)} sub={formatPct(metrics.open_pnl_pct)} colorClass={pnlClass(metrics.open_pnl)} />
          <Metric label="Exposure" value={formatPct(metrics.exposure)} />
          <Metric label="Positions" value={String(positions.length)} />
          <Metric label="Orders" value={String(orders.length)} />
          {run.summary?.engine_version && <>
            <Metric label={`Benchmark · ${run.summary.benchmark_symbol || "buy & hold"}`} value={formatUSD(metrics.benchmark_equity)} sub={formatPct(metrics.benchmark_return_pct)} />
            <Metric label="Excess return" value={formatPct(metrics.excess_return_pct)} />
            <Metric label="Execution fees" value={formatUSD(metrics.fees)} />
            <Metric label="Realized P&L" value={formatUSD(metrics.realized_pnl)} />
          </>}
        </div>
        {run.summary?.market_source && (
          <div className="mt-3 px-3 py-2 rounded border border-border bg-bg-input text-xs text-text-dim mono">
            Data: {run.summary.market_source} · {run.summary.dataset_rows ?? "?"} rows · {run.summary.price_adjustment || "provider default"}
            {run.summary.dataset_sha256 ? ` · sha256 ${run.summary.dataset_sha256.slice(0, 12)}…` : ""}
          </div>
        )}
        <div className="mt-3">
          <EquityCurve series={series} startingCash={run.starting_cash} />
        </div>
        <div className="mt-3 grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))" }}>
          <BacktestPositionsMini positions={positions} />
          <BacktestOrdersMini orders={orders} />
        </div>
      </div>
    </div>
  );
}

function EquityCurve({ series, startingCash }: {
  series: BacktestPerformancePoint[];
  startingCash: number;
}) {
  const points = series.length > 0 ? series : [{ step: 0, equity: startingCash, cash: startingCash }];
  const width = 640;
  const height = 180;
  const padX = 16;
  const padY = 14;
  const values = points.map((p) => Number(p.equity) || 0);
  const min = Math.min(...values, startingCash);
  const max = Math.max(...values, startingCash);
  const range = max - min || 1;
  const maxStep = Math.max(1, ...points.map((p) => Number(p.step) || 0));
  const x = (step: number) => padX + ((Number(step) || 0) / maxStep) * (width - padX * 2);
  const y = (value: number) => padY + (height - padY * 2) * (1 - ((Number(value) || 0) - min) / range);
  const pts = points.map((p) => [x(p.step), y(p.equity)] as [number, number]);
  const d = pts.length > 1 ? catmullRomPath(pts) : "";
  const baseY = y(startingCash);
  const last = points[points.length - 1];
  const up = (last?.equity || startingCash) >= startingCash;
  return (
    <div className="rounded border border-border bg-bg-input overflow-hidden">
      <div className="px-3 py-2 flex items-center gap-2 text-xs border-b border-border">
        <span className="font-semibold text-text">Equity curve</span>
        <span className="text-text-dim">step {last?.step ?? 0}</span>
        <span className={`ml-auto tabular-nums ${pnlClass((last?.equity || startingCash) - startingCash)}`}>
          {formatUSD(last?.equity || startingCash)}
        </span>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} className="block w-full h-44">
        <line x1={padX} x2={width - padX} y1={baseY} y2={baseY} stroke="currentColor" className="text-border" strokeDasharray="4 4" />
        {d && <path d={d} fill="none" stroke={up ? "#22c55e" : "#ef4444"} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />}
        {pts.map(([px, py], i) => (
          <circle key={i} cx={px} cy={py} r={i === pts.length - 1 ? 3 : 2} fill={up ? "#22c55e" : "#ef4444"} />
        ))}
        <text x={padX} y={height - 4} className="fill-current text-text-dim" style={{ fontSize: 10 }}>0</text>
        <text x={width - padX - 36} y={height - 4} className="fill-current text-text-dim" style={{ fontSize: 10 }}>step {maxStep}</text>
      </svg>
    </div>
  );
}

function BacktestPositionsMini({ positions }: { positions: Position[] }) {
  return (
    <div className="rounded border border-border bg-bg-input overflow-hidden">
      <div className="px-3 py-2 border-b border-border text-xs font-semibold uppercase tracking-wide text-text-dim">Positions</div>
      {positions.length === 0 ? (
        <EmptyState title="No positions" />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="text-text-dim">
              <tr><th className="text-left px-3 py-2">Symbol</th><th className="text-right px-3 py-2">Qty</th><th className="text-right px-3 py-2">Value</th><th className="text-right px-3 py-2">P&L</th></tr>
            </thead>
            <tbody>
              {positions.slice(0, 6).map((p) => (
                <tr key={`${p.symbol}:${p.outcome || ""}`} className="border-t border-border">
                  <td className="px-3 py-2 font-medium">{p.symbol}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{formatQty(p.qty)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{formatUSD(p.market_value)}</td>
                  <td className={`px-3 py-2 text-right tabular-nums ${pnlClass(p.unrealized_pnl)}`}>{formatUSD(p.unrealized_pnl)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function BacktestOrdersMini({ orders }: { orders: Order[] }) {
  return (
    <div className="rounded border border-border bg-bg-input overflow-hidden">
      <div className="px-3 py-2 border-b border-border text-xs font-semibold uppercase tracking-wide text-text-dim">Orders</div>
      {orders.length === 0 ? (
        <EmptyState title="No orders" />
      ) : (
        <div className="divide-y divide-border">
          {orders.slice(0, 6).map((o) => (
            <div key={o.id} className="px-3 py-2 text-xs">
              <div className="flex items-center gap-2">
                <span className={o.side === "buy" || o.side === "yes" ? "text-green font-semibold" : "text-red font-semibold"}>{o.side.toUpperCase()}</span>
                <span className="font-medium">{formatQty(o.qty)} {o.symbol}</span>
                <span className="ml-auto text-text-dim">{o.status}</span>
              </div>
              <div className="mt-0.5 text-text-dim truncate">
                {o.avg_fill_price ? `avg ${formatPrice(o.avg_fill_price, o.asset_class)}` : o.type} · {relTime(o.resolved_at || o.placed_at)}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function summarizeBacktestTelemetryEvent(ev: TelemetryEvent): BacktestLiveEvent | null {
  const data = ev.data || {};
  const key = `telemetry:${ev.id || `${ev.instance_id}:${ev.thread_id}:${ev.type}:${ev.time}`}`;
  if (ev.type === "event.received") {
    return {
      id: key,
      kind: "event",
      summary: compactText(data.message || "Replay step received"),
      time: ev.time,
      status: "info",
    };
  }
  if (ev.type === "llm.start") {
    return { id: key, kind: "thinking", summary: "Agent thinking", time: ev.time, status: "running" };
  }
  if (ev.type === "llm.done") {
    const summary = compactText(data.message || data.summary, "Agent finished thinking");
    return { id: key, kind: "thinking", summary: summary.slice(0, 220), time: ev.time, status: "success" };
  }
  if (ev.type === "tool.call" || ev.type === "tool.result") {
    const tool = tradingToolName(data.name || data.tool);
    if (!TRADING_TOOLS.has(tool)) return null;
    const args = toolArgs(data);
    const result = ev.type === "tool.result" ? toolResult(data) : undefined;
    return {
      id: key,
      kind: activityKindForTool(tool),
      summary: summarizeTradingTool(tool, args, result),
      detail: ev.type === "tool.call" ? "running" : durationLabel(data.duration_ms),
      time: ev.time,
      status: ev.type === "tool.call" ? "running" : (data.is_error ? "error" : "success"),
    };
  }
  if (ev.type.includes("error")) {
    return {
      id: key,
      kind: "error",
      summary: compactText(data.error || data.message || ev.type, ev.type),
      time: ev.time,
      status: "error",
    };
  }
  return null;
}

function mergeBacktestLiveEvents(
  previous: BacktestLiveEvent[],
  incoming: BacktestLiveEvent[],
  seen: Set<string>,
): BacktestLiveEvent[] {
  let next = previous;
  for (const item of incoming) {
    if (seen.has(item.id)) continue;
    seen.add(item.id);
    next = [item, ...next.filter((x) => x.id !== item.id)];
  }
  return next.slice(0, 80);
}

function summarizeBacktestAppEvent(id: string, topic: string, data: Record<string, any>, time: string): BacktestLiveEvent | null {
  const symbol = compactText(data.symbol || data.order?.symbol || data.position?.symbol);
  if (topic === "trading.backtest.market_step") {
    return { id, kind: "market", summary: "Loaded replay market prices", time, status: "info" };
  }
  if (topic === "order.placed") {
    const side = compactText(data.side || data.order?.side).toUpperCase();
    const qty = compactText(data.qty || data.order?.qty);
    return { id, kind: "order", summary: `Order placed ${[side, qty, symbol].filter(Boolean).join(" ")}`, time, status: "running" };
  }
  if (topic === "order.filled") {
    const side = compactText(data.side || data.order?.side).toUpperCase();
    const qty = compactText(data.qty || data.filled_qty || data.order?.qty);
    const price = Number(data.avg_fill_price || data.price || data.order?.avg_fill_price);
    const px = Number.isFinite(price) ? ` @ ${formatPrice(price, inferAssetClass(symbol))}` : "";
    return { id, kind: "order", summary: `Order filled ${[side, qty, symbol].filter(Boolean).join(" ")}${px}`, time, status: "success" };
  }
  if (topic === "journal.appended") {
    return { id, kind: "journal", summary: compactText(data.body || data.kind || "Journal entry added").slice(0, 220), time, status: "success" };
  }
  if (topic === "position.changed") {
    return { id, kind: "risk", summary: `Position updated${symbol ? ` · ${symbol}` : ""}`, time, status: "success" };
  }
  return { id, kind: "event", summary: topic, time, status: "info" };
}

function liveEventDotClass(ev: BacktestLiveEvent): string {
  if (ev.status === "error") return "bg-red";
  if (ev.status === "running") return "bg-amber animate-pulse";
  if (ev.kind === "order") return "bg-green";
  if (ev.kind === "market") return "bg-accent";
  return "bg-text-dim";
}

function BacktestStatus({ status }: { status: BacktestRun["status"] }) {
  const cls = status === "running" ? "bg-amber/10 text-amber" :
    status === "paused" ? "bg-blue-500/20 text-blue-400" :
    status === "completed" ? "bg-green/10 text-green" :
    status === "failed" || status === "cancelled" ? "bg-red/10 text-red" :
    "bg-bg-input text-text-muted";
  return <span className={`text-xs px-2 py-0.5 rounded uppercase font-semibold ${cls}`}>{status}</span>;
}

function defaultDate(offsetDays: number) {
  const d = new Date();
  d.setDate(d.getDate() + offsetDays);
  return d.toISOString().slice(0, 10);
}

function cleanSymbolList(symbols: string[]) {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const symbol of symbols) {
    const next = symbol.trim().toUpperCase();
    if (!next || seen.has(next)) continue;
    seen.add(next);
    out.push(next);
  }
  return out;
}

const backtestIntervals = [
  { value: "5m", label: "5 min" },
  { value: "15m", label: "15 min" },
  { value: "1h", label: "1 hour" },
  { value: "4h", label: "4 hours" },
  { value: "1d", label: "1 day" },
  { value: "1w", label: "1 week" },
];

function estimateBacktestSteps(startAt: string, endAt: string, interval: string, symbols: string[]) {
  const start = new Date(`${startAt}T00:00:00Z`).getTime();
  const end = new Date(`${endAt}T00:00:00Z`).getTime();
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return 0;
  const days = Math.floor((end - start) / 86400000) + 1;
  const crypto = symbols.length > 0 && symbols.every((symbol) => inferAssetClass(symbol) === "crypto");
  let sessions = days;
  if (!crypto) {
    sessions = 0;
    for (let at = start; at <= end; at += 86400000) {
      const weekday = new Date(at).getUTCDay();
      if (weekday !== 0 && weekday !== 6) sessions += 1;
    }
  }
  switch (interval) {
    case "5m": return sessions * (crypto ? 288 : 78);
    case "15m": return sessions * (crypto ? 96 : 26);
    case "1h": return sessions * (crypto ? 24 : 7);
    case "4h": return sessions * (crypto ? 6 : 2);
    case "1w": return Math.ceil(days / 7);
    default: return sessions;
  }
}

// ─── Brokers tab ──────────────────────────────────────────────────

// CatalogApp — minimal subset of the platform's catalog response we
// actually need to render the form. apteva-server's
// /api/integrations/catalog/<slug> returns much more (tool defs,
// webhooks, etc.); we ignore the rest.
interface CatalogApp {
  slug: string;
  name: string;
  description?: string;
  auth: {
    types: string[];
    credential_fields?: Array<{
      name: string;
      label?: string;
      description?: string;
      required?: boolean;
      type?: string; // "password" | "text" | etc
      default?: string;
    }>;
  };
}

// BrokerConnectModal — inline credential form for any broker integration
// in our compatible_slugs set. Mirrors the dashboard's "Connect" flow:
// fetch the catalog entry to know what fields to render, then POST
// /api/connections with {source: "local", app_slug, auth_type,
// credentials, ...}. Reuses the user's session cookie (same origin),
// so no API token needed.
//
// We don't handle OAuth here — none of the current brokers
// (binance-trading, alpaca-trading, polymarket-clob) use OAuth. If a
// future broker does, the social app's popup flow is the reference.
function BrokerConnectModal({ slug, onClose, onConnected, setError }: {
  slug: string;
  onClose: () => void;
  onConnected: () => void;
  setError: (e: string | null) => void;
}) {
  const [app, setApp] = useState<CatalogApp | null>(null);
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [submitting, setSubmitting] = useState(false);
  const [localErr, setLocalErr] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    fetch(`/api/integrations/catalog/${encodeURIComponent(slug)}`, { credentials: "same-origin" })
      .then((r) => r.ok ? r.json() : Promise.reject(new Error(`HTTP ${r.status}`)))
      .then((data: CatalogApp) => {
        if (cancelled) return;
        setApp(data);
        // Seed the connection name with the slug so the operator
        // doesn't have to type anything for the common case.
        setName(data.name || slug);
        // Pre-fill any fields that declare a default in the catalog
        // (e.g. alpaca-trading's `host` defaults to paper-api).
        const seed: Record<string, string> = {};
        for (const f of data.auth?.credential_fields || []) {
          if (f.default) seed[f.name] = f.default;
        }
        setValues(seed);
        setLoading(false);
      })
      .catch((e) => {
        if (cancelled) return;
        setLocalErr((e as Error).message);
        setLoading(false);
      });
    return () => { cancelled = true; };
  }, [slug]);

  const submit = async () => {
    if (!app) return;
    setSubmitting(true);
    setLocalErr(null);
    try {
      const authType = (app.auth.types || ["api_key"])[0];
      const res = await fetch("/api/connections", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          source: "local",
          app_slug: slug,
          name: name.trim() || slug,
          auth_type: authType,
          credentials: values,
          // The trading panel binds via portfolio.broker_slug — we don't
          // want apteva-server auto-creating an mcp_servers row here.
          auto_mcp: false,
          created_via: "app_install",
        }),
      });
      if (!res.ok) {
        const body = await res.text().catch(() => "");
        throw new Error(`${res.status}: ${body}`);
      }
      onConnected();
    } catch (e) {
      setLocalErr((e as Error).message);
      setError((e as Error).message);
    } finally {
      setSubmitting(false);
    }
  };

  const fields = app?.auth?.credential_fields || [];
  const requiredMissing = fields.some((f) => f.required !== false && !((values[f.name] || "").trim()));

  // Heuristic: any field whose name or label suggests a secret gets
  // type=password so it's masked in the input. Avoids surprising the
  // operator if the catalog forgets to declare `type: password`.
  const isSensitive = (name: string, declared?: string) => {
    if (declared === "password") return true;
    const n = name.toLowerCase();
    return n.includes("secret") || n.includes("private_key") || n.includes("passphrase") || n.includes("password");
  };

  return (
    <div
      className="fixed inset-0 bg-black/60 grid place-items-center z-50"
      onClick={onClose}
    >
      <div
        className="bg-bg-card border border-border rounded p-4 w-full max-w-md max-h-[90vh] overflow-auto"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between mb-3">
          <div className="text-text font-medium">Connect {app?.name || slug}</div>
          <button onClick={onClose} className="text-text-muted hover:text-text"><Icon.X /></button>
        </div>

        {loading ? (
          <div className="py-6 text-center text-text-dim text-sm">Loading credential schema…</div>
        ) : !app ? (
          <div className="py-6 text-center text-red text-sm">{localErr || "Couldn't load catalog"}</div>
        ) : (
          <>
            {app.description && (
              <div className="text-xs text-text-muted mb-3">{app.description}</div>
            )}
            <div className="mb-3">
              <FieldLabel>Connection name</FieldLabel>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                className={inputClass}
                placeholder={slug}
              />
            </div>
            {fields.map((f) => (
              <div key={f.name} className="mb-3">
                <FieldLabel>{f.label || f.name}{f.required !== false ? "" : " (optional)"}</FieldLabel>
                <input
                  value={values[f.name] || ""}
                  onChange={(e) => setValues((v) => ({ ...v, [f.name]: e.target.value }))}
                  type={isSensitive(f.name, f.type) ? "password" : "text"}
                  className={inputClass}
                  autoComplete="off"
                  spellCheck={false}
                />
                {f.description && (
                  <div className="text-xs text-text-dim mt-1">{f.description}</div>
                )}
              </div>
            ))}
            {localErr && (
              <div className="mb-3 p-2 text-xs bg-error/10 border border-error/30 rounded text-error">
                {localErr}
              </div>
            )}
            <div className="flex gap-2 justify-end">
              <button onClick={onClose} className="px-3 py-1 text-sm rounded border border-border text-text hover:bg-bg-hover">Cancel</button>
              <button
                onClick={submit}
                disabled={submitting || requiredMissing}
                className="px-3 py-1 text-sm rounded bg-accent text-bg font-medium hover:opacity-90 disabled:opacity-50"
              >{submitting ? "Connecting…" : "Connect"}</button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

// ─── Journal tab ──────────────────────────────────────────────────
