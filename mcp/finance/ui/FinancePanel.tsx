// FinancePanel — unified personal-wealth tracker.
//
import { Workspace } from "./Workspace";
import { parseMoneyDecimal } from "./money";

// All money is stored as integer minor units server-side (cents/pence
// etc.); the UI converts to a decimal for display via fmtMoney().
// Colors that ship into SVG are kept in CSS-variable form because the
// dashboard's Tailwind JIT doesn't scan apps/mcp/*/ui/ — class-based
// fill / stroke utilities would render as black.

import { createContext, useContext, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import BankPayments from "./BankPayments";
import EnableBankingConnect from "./EnableBankingConnect";

import { createFinanceAPI, type FinanceAPI } from "./finance-api";

const FinanceAPIContext = createContext<FinanceAPI | null>(null);
// Panel bundles run inside dashboards with different Tailwind builds. Own the
// responsive grid so the wide chart does not depend on the host's utilities.
const FINANCE_LAYOUT_CSS = `
.finance-panel .finance-tools {display:flex;align-items:center;gap:.5rem;flex-wrap:wrap}
.finance-panel .finance-tools .input {width:auto;min-width:0;max-width:100%;padding:.4rem .55rem;border:1px solid var(--border,#8885);border-radius:.45rem;background:transparent;color:inherit}
.finance-panel .finance-calendar {display:grid;grid-template-columns:repeat(7,minmax(0,1fr));gap:.3rem;margin:.5rem 0 1rem}
.finance-panel .finance-calendar>* {text-align:center;font-size:.8rem;padding:.45rem .1rem;border-radius:.45rem}
.finance-panel .finance-calendar button {border:1px solid var(--border,#8885)}
.finance-panel .finance-calendar button[aria-pressed=true] {outline:2px solid currentColor}
.finance-panel .finance-metrics { display:grid;grid-template-columns:repeat(auto-fit,minmax(145px,1fr));gap:1rem;margin-top:.7rem }
.finance-panel .finance-metrics>div {border-inline-start:2px solid currentColor;padding-inline-start:.75rem}
.finance-panel .finance-toolbar, .finance-panel .finance-toolbar>div, .finance-panel .finance-toolbar nav { flex-wrap:wrap;row-gap:.5rem }
.finance-panel .finance-toolbar nav { max-width:100% }
.finance-panel .finance-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 1rem;
}
.finance-panel .finance-grid > * { min-width: 0; }
.finance-panel .finance-history-frame { height: 16rem; width: 100%; min-width: 0; }
@media (min-width: 64rem) {
  .finance-panel .finance-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .finance-panel .finance-wide { grid-column: span 2 / span 2; }
}
`;
function useFinanceAPI(): FinanceAPI {
  const api = useContext(FinanceAPIContext);
  if (!api) throw new Error("Finance panel connection is unavailable");
  return api;
}

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

interface Settings {
  project_id: string;
  base_currency: string;
  week_starts_on: string;
}

interface Account {
  id: number;
  name: string;
  kind: string;
  source: string;
  connection_id?: string;
  external_id?: string;
  currency: string;
  opening_balance: number;
  color: string;
  archived: boolean;
  cash_balance: number;
  holdings_value: number;
  total_value: number;
  created_at: string;
}

interface Instrument {
  id: number;
  kind: string;
  symbol: string;
  name: string;
  quote_currency: string;
}

interface StockSearchHit {
  symbol?: string;
  name?: string;
  exchange?: string;
  sector?: string;
  currency?: string;
  price?: number;
  change_pct?: number;
  yield_pct?: number;
}

interface StockSearchResponse {
  results: StockSearchHit[];
  count: number;
}

interface StockQuote {
  symbol: string;
  name?: string;
  exchange?: string;
  currency: string;
  type?: string;
  price: number;
  price_minor?: number;
  change_pct?: number;
  dividend_yield_pct?: number;
  dividend_frequency?: string;
}

interface Holding {
  id: number;
  account_id: number;
  instrument_id: number;
  instrument?: string;
  symbol?: string;
  quantity: number;
  cost_basis: number;
  current_price?: number | null;
  current_value: number;
  unrealized_pl: number;
  unrealized_pct: number;
  closed_at?: string;
}

interface Transaction {
  id: number;
  account_id: number;
  posted_at: string;
  kind: string;
  amount: number;
  currency: string;
  quantity: number;
  payee: string;
  memo: string;
}

interface CSVImportResult {
  imported: number;
  skipped: number;
  duplicates: number;
}

interface Category {
  id: number;
  parent_id?: number;
  name: string;
  kind: "income" | "expense";
  color: string;
  archived: boolean;
}

interface Budget {
  id: number;
  category_id?: number;
  period: string;
  amount: number;
  currency: string;
}

interface BudgetStatus {
  budget_id: number;
  category_id?: number;
  category_name: string;
  period: string;
  period_start: string;
  period_end: string;
  budgeted: number;
  spent: number;
  remaining: number;
  pct_used: number;
  over: boolean;
  currency: string;
}

type Tab = "activity" | "upcoming" | "connections" | "overview" | "accounts" | "holdings" | "banking";
type CashTxnKind = "deposit" | "withdraw" | "income" | "expense" | "fee" | "tax";
type InvestmentTxnKind = "buy" | "sell" | "dividend";
type TxnKind = CashTxnKind | InvestmentTxnKind;
type TradeInstrumentKind = "stock" | "etf";

interface BankingConnection {
  id: number;
  provider: string;
  app_slug: string;
  name: string;
  status: string;
}

interface BankingAccount {
  needs_reconnect?: boolean;
  external_id: string;
  name: string;
  currency: string;
  kind: string;
  institution?: string;
  mask?: string;
  balance_minor?: number;
}

interface BankingSyncStats {
  provider: string;
  connection_id: number;
  accounts: number;
  imported: number;
  reconciled: number;
  skipped: number;
  dry_run: boolean;
  errors?: string[];
}

const CASH_TXN_OPTIONS: Array<{ value: CashTxnKind; label: string }> = [
  { value: "deposit", label: "Deposit" },
  { value: "withdraw", label: "Withdraw" },
  { value: "income", label: "Income" },
  { value: "expense", label: "Expense" },
  { value: "fee", label: "Fee" },
  { value: "tax", label: "Tax" },
];

const INVESTMENT_TXN_OPTIONS: Array<{ value: InvestmentTxnKind; label: string }> = [
  { value: "buy", label: "Buy stock / ETF" },
  { value: "sell", label: "Sell stock / ETF" },
  { value: "dividend", label: "Dividend" },
];

const INVESTMENT_ACCOUNT_KINDS = new Set(["brokerage", "pension", "crypto"]);

// ─── App-event subscription (inlined, matches calendar's pattern) ─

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
        subscribe(a: string, p: string, fn: (ev: AppEventEnvelope<T>) => void): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) return bridge.subscribe(app, projectId, handler);
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url = `/api/app-events/${encodeURIComponent(app)}?project_id=${encodeURIComponent(projectId)}` +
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

// ─── Helpers ──────────────────────────────────────────────────────

function isInvestmentTxnKind(kind: TxnKind): kind is InvestmentTxnKind {
  return kind === "buy" || kind === "sell" || kind === "dividend";
}

async function resolveTradeInstrument(
  api: FinanceAPI,
  symbolInput: string,
  kind: TradeInstrumentKind,
  accountCurrency: string,
  hint?: StockSearchHit | StockQuote | null,
): Promise<Instrument> {
  const symbol = symbolInput.trim().toUpperCase();
  if (!symbol) throw new Error("symbol required");

  const existing = await api<{ instruments: Instrument[] }>(
    `/instruments?query=${encodeURIComponent(symbol)}&kind=${encodeURIComponent(kind)}`,
  );
  const exact = (existing.instruments ?? []).find(ins => ins.symbol.toUpperCase() === symbol && ins.kind === kind);
  if (exact) return exact;

  let name = hint?.name || hint?.symbol || symbol;
  let exchange = hint?.exchange || "";
  let quoteCurrency = (hint?.currency || accountCurrency).toUpperCase();
  if (!hint) {
    try {
      const body = await api<StockSearchResponse>(`/stocks/search?query=${encodeURIComponent(symbol)}&limit=5`);
      const hit = (body.results ?? []).find(x => (x.symbol ?? "").toUpperCase() === symbol) ?? body.results?.[0];
      if (hit) {
        name = hit.name || hit.symbol || symbol;
        exchange = hit.exchange || "";
        quoteCurrency = (hit.currency || accountCurrency).toUpperCase();
      }
    } catch {}
  }

  return api<Instrument>("/instruments", {
    method: "POST",
    body: JSON.stringify({
      kind,
      symbol,
      name,
      exchange,
      quote_currency: quoteCurrency || accountCurrency,
    }),
  });
}

function parsePositiveQuantity(s: string): number {
  if(!/^\d+(?:[.,]\d+)?$/.test(s.trim()))throw Error("Enter a decimal quantity.");
  const qty = Number(s.trim().replace(",", "."));
  if (!Number.isFinite(qty) || qty <= 0) throw new Error("quantity must be positive");
  return qty;
}

function parseTradeGross(quantity: string, unitPrice: string): number {
  const qty = parsePositiveQuantity(quantity);
  if(!/^\d+(?:[.,]\d+)?$/.test(unitPrice.trim()))throw Error("Enter a decimal price.");
  const price = Number(unitPrice.trim().replace(",", "."));
  if (!Number.isFinite(price) || price <= 0) throw new Error("price must be positive");
  return parseMoneyDecimal((qty * price).toFixed(2));
}

function fmtDecimal(n: number | undefined | null, digits = 2): string {
  if (n == null || !Number.isFinite(n)) return "";
  return n.toFixed(digits).replace(/\.?0+$/, "");
}

function MoneyPreview({value,currency}:{value:string;currency:string}) {
  if(!value.trim())return null;
  try {
    return <small className="text-text-muted">{fmtMoney(parseMoneyDecimal(value,currency),currency)}</small>;
  } catch(e) {
    return <small role="alert" className="text-error">{(e as Error).message}</small>;
  }
}

function fmtMoney(minor: number, currency: string, opts?: { signed?: boolean }): string {
  const v = minor / 100;
  const str = new Intl.NumberFormat(undefined, {
    style: "currency",
    currency,
    maximumFractionDigits: 2,
  }).format(v);
  if (opts?.signed && v > 0) return "+" + str;
  return str;
}

function fmtPct(p: number): string {
  const s = p.toFixed(2);
  return p > 0 ? `+${s}%` : `${s}%`;
}

function fmtDate(s: string): string {
  return new Date(s).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

function fmtHistoryDate(s: string): string {
  return new Date(s).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
}

const KIND_LABEL: Record<string, string> = {
  cash: "Cash",
  brokerage: "Brokerage",
  p2p: "P2P Lending",
  crypto: "Crypto",
  real_estate: "Real Estate",
  vehicle: "Vehicle",
  pension: "Pension",
  loan: "Loan",
  other: "Other",
};

const KIND_ORDER = ["cash", "brokerage", "crypto", "p2p", "real_estate", "vehicle", "pension", "loan", "other"];

// ─── Icons ───────────────────────────────────────────────────────

function Icon({ name, size = 16 }: { name: string; size?: number }) {
  const stroke = "currentColor";
  const sw = 1.75;
  const common = { width: size, height: size, viewBox: "0 0 24 24", fill: "none", stroke, strokeWidth: sw, strokeLinecap: "round" as const, strokeLinejoin: "round" as const };
  switch (name) {
    case "wallet":
      return <svg {...common}><path d="M21 12V7a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-1"/><path d="M16 12h5v4h-5a2 2 0 0 1 0-4z"/></svg>;
    case "plus":
      return <svg {...common}><path d="M12 5v14M5 12h14"/></svg>;
    case "trending-up":
      return <svg {...common}><polyline points="3 17 9 11 13 15 21 7"/><polyline points="14 7 21 7 21 14"/></svg>;
    case "trending-down":
      return <svg {...common}><polyline points="3 7 9 13 13 9 21 17"/><polyline points="14 17 21 17 21 10"/></svg>;
    case "building":
      return <svg {...common}><rect x="4" y="2" width="16" height="20" rx="1"/><path d="M9 22V12h6v10M9 6h.01M15 6h.01M9 10h.01M15 10h.01"/></svg>;
    case "credit-card":
      return <svg {...common}><rect x="2" y="5" width="20" height="14" rx="2"/><path d="M2 10h20"/></svg>;
    case "coins":
      return <svg {...common}><circle cx="8" cy="8" r="6"/><path d="M18.09 10.37A6 6 0 1 1 10.34 18M7 6h1v4M16.71 13.88l.7.71-2.82 2.82"/></svg>;
    case "home":
      return <svg {...common}><path d="M3 9l9-7 9 7v11a2 2 0 0 1-2 2h-3v-7H8v7H5a2 2 0 0 1-2-2z"/></svg>;
    case "car":
      return <svg {...common}><path d="M14 16H9m10 0h2v-3.5a4 4 0 0 0-.65-2.2L19 7a2 2 0 0 0-1.66-1H6.66A2 2 0 0 0 5 7L3.65 10.3A4 4 0 0 0 3 12.5V16h2"/><circle cx="7" cy="17" r="2"/><circle cx="17" cy="17" r="2"/></svg>;
    case "piggy":
      return <svg {...common}><path d="M19 6h-1a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v1H3a1 1 0 0 0-1 1v3a1 1 0 0 0 1 1h1l1 8h13l1-8h2a1 1 0 0 0 1-1V8a1 1 0 0 0-1-1h-1z"/></svg>;
    case "minus":
      return <svg {...common}><path d="M5 12h14"/></svg>;
    case "upload":
      return <svg {...common}><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="M17 8l-5-5-5 5"/><path d="M12 3v12"/></svg>;
    case "x":
      return <svg {...common}><path d="M18 6L6 18M6 6l12 12"/></svg>;
    case "chevron-left":
      return <svg {...common}><polyline points="15 18 9 12 15 6"/></svg>;
    case "chevron-right":
      return <svg {...common}><polyline points="9 18 15 12 9 6"/></svg>;
    case "arrow-up-right":
      return <svg {...common}><line x1="7" y1="17" x2="17" y2="7"/><polyline points="7 7 17 7 17 17"/></svg>;
    case "arrow-down-right":
      return <svg {...common}><line x1="7" y1="7" x2="17" y2="17"/><polyline points="17 7 17 17 7 17"/></svg>;
    default:
      return null;
  }
}

function kindIcon(kind: string): string {
  switch (kind) {
    case "cash": return "wallet";
    case "brokerage": return "trending-up";
    case "crypto": return "coins";
    case "p2p": return "piggy";
    case "real_estate": return "home";
    case "vehicle": return "car";
    case "loan": return "credit-card";
    case "pension": return "building";
    default: return "wallet";
  }
}

// ─── Panel ───────────────────────────────────────────────────────

export default function FinancePanel(props: NativePanelProps) {
  const api = useMemo(() => createFinanceAPI(props.projectId, props.installId), [props.projectId, props.installId]);
  return <FinanceAPIContext.Provider value={api}>
    <FinancePanelContent key={`${props.projectId}:${props.installId}`} {...props} />
  </FinanceAPIContext.Provider>;
}

function FinancePanelContent({ projectId, installId }: NativePanelProps) {
  const api = useFinanceAPI();
  const [tab, setTab] = useState<Tab>("overview");
  const [settings, setSettings] = useState<Settings | null>(null);
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [cashReady,setCashReady]=useState(false);
  const [holdings, setHoldings] = useState<Holding[]>([]);
  const [recentTxns, setRecentTxns] = useState<Transaction[]>([]);
  const [allocation, setAllocation] = useState<AllocationReport | null>(null);
  const [historyRevision, setHistoryRevision] = useState(0);
  const [budgetStatus, setBudgetStatus] = useState<{ budgets: BudgetStatus[]; period_start: string; period_end: string } | null>(null);
  const [categories, setCategories] = useState<Category[]>([]);
  const [showNewAccount, setShowNewAccount] = useState(false);
  const [showNewBudget, setShowNewBudget] = useState(false);
  const [syncingBroker, setSyncingBroker] = useState(false);
  const [error, setError] = useState<string>("");
  const syncInProgress = useRef(false);
  const eventRefreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const refreshGeneration = useRef(0);

  const refresh = useCallback(async (commitDuringSync = false) => {
    const generation = ++refreshGeneration.current;
    try {
      const results = await Promise.allSettled([
        api<Settings>("/settings"),
        api<{accounts:Account[];holdings:Holding[];allocation?:AllocationReport;allocation_error?:string}>("/accounts?overview=1"),
        api<{ transactions: Transaction[] }>("/txns?limit=20"),
        api<{ budgets: BudgetStatus[]; period_start: string; period_end: string }>("/budgets/status?period=monthly"),
        api<{ categories: Category[] }>("/categories"),
      ]);
      if (generation !== refreshGeneration.current || (syncInProgress.current && !commitDuringSync)) return;
      const [s, snapshot, t, bs, cats] = results;
      const labels = ["Settings", "Portfolio", "Activity", "Budgets", "Categories"];
      const errors = results.flatMap((r, i) => r.status === "rejected" ? [labels[i] + " unavailable. Showing previous values if available. " + String(r.reason)] : []);
      if (s.status === "fulfilled") setSettings(s.value);
      setCashReady(snapshot.status==="fulfilled"&&s.status==="fulfilled");
      if (snapshot.status === "fulfilled") {
        const {accounts, holdings, allocation, allocation_error} = snapshot.value;
        setAccounts(accounts ?? []);
        setHoldings(holdings ?? []);
        setAllocation(allocation ?? null);
        if (allocation_error) errors.push(allocation_error);
      }
      if (t.status === "fulfilled") setRecentTxns(t.value.transactions ?? []);
      if (bs.status === "fulfilled") setBudgetStatus(bs.value);
      if (cats.status === "fulfilled") setCategories(cats.value.categories ?? []);
      setHistoryRevision(n => n + 1);
      setError(errors.join(" "));
    } catch (e: unknown) {
      if (generation !== refreshGeneration.current || (syncInProgress.current && !commitDuringSync)) return;
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [api]);

  useEffect(() => { refresh(); }, [refresh]);
  useEffect(() => () => {
    if (eventRefreshTimer.current) clearTimeout(eventRefreshTimer.current);
  }, []);

  useAppEvents("finance", projectId, (ev) => {
    if (ev.install_id !== installId || syncInProgress.current) return;
    if (eventRefreshTimer.current) clearTimeout(eventRefreshTimer.current);
    // A broker import emits one event per transaction. Wait for the burst to
    // settle instead of reloading every report for each imported row.
    eventRefreshTimer.current = setTimeout(() => {
      eventRefreshTimer.current = null;
      void refresh();
    }, ev.topic.endsWith("brokerage.synced") ? 0 : 1500);
  });

  const syncBrokerage = async () => {
    if (syncInProgress.current) return;
    syncInProgress.current = true;
    refreshGeneration.current++;
    if (eventRefreshTimer.current) clearTimeout(eventRefreshTimer.current);
    eventRefreshTimer.current = null;
    setSyncingBroker(true);
    try {
      await api("/brokerage/sync", { method: "POST", body: JSON.stringify({}) });
      await refresh(true);
    } catch (e: unknown) {
      // Some rows may already have been imported when a later page fails.
      await refresh(true);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      syncInProgress.current = false;
      setSyncingBroker(false);
    }
  };

  const base = settings?.base_currency ?? "EUR";

  return (
    <div className="finance-panel flex h-full flex-col gap-3 p-4">
      <style>{FINANCE_LAYOUT_CSS}</style>
      <header className="finance-toolbar flex items-center justify-between">
        <div className="flex items-center gap-3">
          <Icon name="wallet" size={20} />
          <h1 className="text-lg font-semibold">Finance</h1>
        </div>
        <div className="flex items-center gap-2">
          <nav className="flex rounded-md border border-border overflow-hidden text-sm">
            {(["overview", "activity", "upcoming", "accounts", "holdings", "banking", "connections"] as Tab[]).map(t => (
              <button
                key={t}
                onClick={() => setTab(t)}
                className={`px-3 py-1.5 capitalize ${tab === t ? "bg-accent text-bg" : "hover:bg-bg-hover"}`}
              >{t==="holdings"?"Investments":t}</button>
            ))}
          </nav>
          <button
            onClick={() => setShowNewAccount(true)}
            className="flex items-center gap-1.5 rounded-md bg-accent px-3 py-1.5 text-sm text-bg hover:bg-accent-hover"
          >
            <Icon name="plus" size={14} /> Account
          </button>
          <button
            onClick={syncBrokerage}
            disabled={syncingBroker}
            className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-sm text-text hover:bg-bg-hover disabled:opacity-50"
          >
            <Icon name="trending-up" size={14} /> {syncingBroker ? "Syncing..." : "Sync broker"}
          </button>
        </div>
      </header>

      {error && (
        <div className="rounded-md border border-error/30 bg-error/10 px-3 py-2 text-sm text-error border-error/30 bg-error/10 text-error">
          {error} <button className="underline" onClick={()=>refresh()}>Retry</button>
        </div>
      )}
      {syncingBroker && <div role="status" className="rounded-md border border-border bg-bg-card px-3 py-2 text-sm text-text-muted">
        Syncing broker data… Showing the last loaded values until the import finishes.
      </div>}

      <div className="flex-1 overflow-auto">
        <Workspace cashReady={cashReady} categories={categories} scope={JSON.stringify([projectId,installId])} tab={tab} accounts={accounts} base={base} api={api} revision={historyRevision} onChanged={refresh} />
        {tab === "overview" && (
          <OverviewTab
            accounts={accounts}
            holdings={holdings}
            recentTxns={recentTxns}
            allocation={allocation}
            historyRevision={historyRevision}
            budgetStatus={budgetStatus}
            base={base}
            onSetBudget={() => setShowNewBudget(true)}
          />
        )}
        {tab === "accounts" && (
          <AccountsTab accounts={accounts} base={base} onChanged={refresh} />
        )}
        {tab === "holdings" && (
          <HoldingsTab holdings={holdings} accounts={accounts} />
        )}
        {tab === "banking" && (
          <BankingTab key={projectId} accounts={accounts} onChanged={refresh} callbackURL={`${window.location.origin}/api/apps/finance/banking/enable/callback?project_id=${encodeURIComponent(projectId)}&install_id=${installId}`} />
        )}
      </div>

      {showNewAccount && (
        <NewAccountDialog
          onClose={() => setShowNewAccount(false)}
          onCreated={async () => { setShowNewAccount(false); await refresh(); }}
          defaultCurrency={base}
        />
      )}
      {showNewBudget && (
        <NewBudgetDialog
          categories={categories}
          base={base}
          onClose={() => setShowNewBudget(false)}
          onCreated={async () => { setShowNewBudget(false); await refresh(); }}
        />
      )}
    </div>
  );
}

// ─── Overview ────────────────────────────────────────────────────

interface AllocationGroup { kind?: string; currency?: string; value: number; }
interface AllocationReport {
  missing_prices?: number[];
  base_currency: string;
  total: number;
  by_account_kind: AllocationGroup[];
  by_instrument_kind: AllocationGroup[];
  by_currency: AllocationGroup[];
  top_instruments: Array<{ id: number; symbol: string; name: string; kind: string; value: number }>;
}
interface NetWorthSeries {
  series: string;
  base_currency: string;
  from: string;
  to: string;
  points: Array<{ as_of: string; total: number; missing_prices?:number[] }>;
}

type HistoryRange = "1M" | "3M" | "1Y" | "5Y" | "All" | "Custom";
type HistoryResolution = "daily" | "weekly" | "monthly";
const HISTORY_RANGES: HistoryRange[] = ["1M", "3M", "1Y", "5Y", "All", "Custom"];

function OverviewTab({
  accounts, holdings, recentTxns, allocation, historyRevision, budgetStatus, base, onSetBudget,
}: {
  accounts: Account[];
  holdings: Holding[];
  recentTxns: Transaction[];
  allocation: AllocationReport | null;
  historyRevision: number;
  budgetStatus: { budgets: BudgetStatus[]; period_start: string; period_end: string } | null;
  base: string;
  onSetBudget: () => void;
}) {
  const api = useFinanceAPI();
  const total = allocation?.total ?? 0;
  const [range, setRange] = useState<HistoryRange>("1Y");
  const [resolution, setResolution] = useState<HistoryResolution>("weekly");
  const [customFrom, setCustomFrom] = useState("");
  const [customTo, setCustomTo] = useState("");
  const [netWorth, setNetWorth] = useState<NetWorthSeries | null>(null);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyError, setHistoryError] = useState("");

  useEffect(() => {
    if (!historyRevision) return;
    if (range === "Custom" && (!/^\d{4}-\d{2}-\d{2}$/.test(customFrom) || !/^\d{4}-\d{2}-\d{2}$/.test(customTo))) {
      setHistoryError("Choose both dates to show a custom range.");
      setNetWorth(null);
      return;
    }
    const to = range === "Custom" ? `${customTo}T23:59:59Z` : now();
    const from = range === "All" ? "all" : range === "Custom" ? `${customFrom}T00:00:00Z`
      : monthsAgo({ "1M": 1, "3M": 3, "1Y": 12, "5Y": 60 }[range]);
    if (range === "Custom" && customFrom > customTo) {
      setHistoryError("The start date must be on or before the end date.");
      setNetWorth(null);
      return;
    }
    let cancelled = false;
    setHistoryLoading(true);
    setHistoryError("");
    const query = new URLSearchParams({ series: resolution, from, to });
    api<NetWorthSeries>(`/reports/net-worth?${query.toString()}`)
      .then(result => { if (!cancelled) setNetWorth(result); })
      .catch((e: unknown) => { if (!cancelled) setHistoryError(e instanceof Error ? e.message : String(e)); })
      .finally(() => { if (!cancelled) setHistoryLoading(false); });
    return () => { cancelled = true; };
  }, [api, historyRevision, range, resolution, customFrom, customTo]);

  const selectRange = (next: HistoryRange) => {
    setRange(next);
    setResolution(next === "1M" || next === "3M" ? "daily" : next === "1Y" || next === "Custom" ? "weekly" : "monthly");
  };
  const periodDelta = useMemo(() => {
    const pts = netWorth?.points ?? [];
    if (pts.length < 2) return null;
    return pts[pts.length - 1].total - pts[0].total;
  }, [netWorth]);

  // Top movers from current holdings (by unrealized_pct).
  const movers = useMemo(() => {
    const m = [...holdings].filter(h => h.current_price != null);
    m.sort((a, b) => Math.abs(b.unrealized_pct) - Math.abs(a.unrealized_pct));
    return m.slice(0, 4);
  }, [holdings]);

  return (
    <div className="finance-grid">
      <section className="finance-wide min-w-0 rounded-lg border border-border bg-bg-card p-4">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <div className="text-xs uppercase tracking-wide text-text-muted">Net worth</div>
            <div className="mt-1 text-3xl font-semibold tabular-nums">{allocation?fmtMoney(total, base):"—"}</div>
            {!!allocation?.missing_prices?.length && <p role="alert" className="text-sm text-error">Partial total. Missing prices for {holdings.filter(h=>allocation.missing_prices?.includes(h.instrument_id)).map(h=>h.symbol||h.instrument).join(", ")}.</p>}
            {netWorth?.points.some(p=>p.missing_prices?.length)&&<p role="alert" className="text-sm text-error">History incomplete. Some holdings have no price for the selected dates.</p>}
            {periodDelta !== null && (
              <div className={`mt-1 flex items-center gap-1 text-sm ${periodDelta > 0 ? "text-success" : periodDelta < 0 ? "text-error" : "text-text-muted"}`}>
                <Icon name={periodDelta >= 0 ? "trending-up" : "trending-down"} size={14} />
                {fmtMoney(periodDelta, base, { signed: true })} over selected range
              </div>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex flex-wrap rounded-md border border-border p-0.5" role="group" aria-label="Net worth date range">
              {HISTORY_RANGES.map(option => <button key={option} type="button" onClick={() => selectRange(option)}
                aria-pressed={range === option}
                className={`rounded px-2 py-1 text-xs ${range === option ? "bg-accent text-bg" : "text-text-muted hover:bg-bg-hover hover:text-text"}`}>
                {option}
              </button>)}
            </div>
            <label className="flex items-center gap-1.5 text-xs text-text-muted">
              Resolution
              <select value={resolution} onChange={e => setResolution(e.target.value as HistoryResolution)}
                className="rounded-md border border-border bg-bg-card px-2 py-1 text-text">
                <option value="daily">Daily</option>
                <option value="weekly">Weekly</option>
                <option value="monthly">Monthly</option>
              </select>
            </label>
          </div>
        </div>
        {range === "Custom" && <div className="mt-3 flex flex-wrap items-center gap-2 text-xs text-text-muted">
          <label>From <input type="date" value={customFrom} onChange={e => setCustomFrom(e.target.value)} onInput={e => setCustomFrom(e.currentTarget.value)}
            className="ml-1 rounded-md border border-border bg-bg-card px-2 py-1 text-text" /></label>
          <label>To <input type="date" value={customTo} onChange={e => setCustomTo(e.target.value)} onInput={e => setCustomTo(e.currentTarget.value)}
            className="ml-1 rounded-md border border-border bg-bg-card px-2 py-1 text-text" /></label>
        </div>}
        {historyError ? <div role="alert" className="mt-6 rounded-md border border-error/30 bg-error/10 p-3 text-sm text-error">{historyError}</div>
          : netWorth ? <div aria-busy={historyLoading}><NetWorthChart points={netWorth.points} currency={base} /></div>
          : <div className="finance-history-frame grid place-items-center text-sm text-text-muted">Loading history…</div>}
        {netWorth && !historyError && <div className="mt-1 flex flex-wrap items-center justify-between gap-2 text-xs text-text-muted">
          <span>{fmtHistoryDate(netWorth.from)} – {fmtHistoryDate(netWorth.to)} · {netWorth.points.length} {netWorth.series} values</span>
          {historyLoading && <span role="status">Updating history…</span>}
          <span>Historical values are estimates where market prices are missing.</span>
        </div>}
        {netWorth && netWorth.points.length > 0 && <details className="mt-3 border-t border-border pt-2 text-xs">
          <summary className="cursor-pointer text-text-muted hover:text-text">View history values</summary>
          <div className="mt-2 max-h-60 overflow-auto rounded-md border border-border">
            <table className="w-full text-left tabular-nums"><thead className="sticky top-0 bg-bg-card text-text-muted"><tr><th className="px-3 py-2">Date</th><th className="px-3 py-2 text-right">Net worth</th></tr></thead>
              <tbody className="divide-y divide-border-subtle">{netWorth.points.map(p => <tr key={p.as_of}><td className="px-3 py-1.5">{fmtHistoryDate(p.as_of)}</td><td className="px-3 py-1.5 text-right">{fmtMoney(p.total, base)}</td></tr>)}</tbody>
            </table>
          </div>
        </details>}
      </section>

      <section className="rounded-lg border border-border bg-bg-card p-4 border-border bg-bg-card">
        <div className="text-xs uppercase tracking-wide text-text-muted">Allocation</div>
        <AllocationDonut groups={allocation?.by_account_kind ?? []} total={total} />
      </section>

      <BudgetsCard status={budgetStatus} base={base} onSetBudget={onSetBudget} />

      <section className="finance-wide rounded-lg border border-border bg-bg-card p-4 border-border bg-bg-card">
        <div className="mb-3 text-xs uppercase tracking-wide text-text-muted">Top movers</div>
        {movers.length === 0 ? (
          <EmptyState message="No price data yet — set a price on an instrument to see P&L." />
        ) : (
          <ul className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {movers.map(h => {
              const acc = accounts.find(a => a.id === h.account_id);
              const label = h.instrument || h.symbol || `#${h.instrument_id}`;
              return (
                <li key={h.id} className="flex items-center justify-between rounded-md border border-border px-3 py-2 border-border">
                  <div>
                    <div className="text-sm font-medium">{label}</div>
                    <div className="text-xs text-text-muted">{acc?.name ?? "—"} • {h.quantity}</div>
                  </div>
                  <div className={`text-right text-sm ${h.unrealized_pl >= 0 ? "text-success" : "text-error"}`}>
                    <div className="font-medium">{fmtMoney(h.current_value, acc?.currency ?? base)}</div>
                    <div className="text-xs">{fmtPct(h.unrealized_pct)}</div>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <section className="rounded-lg border border-border bg-bg-card p-4 border-border bg-bg-card">
        <div className="mb-3 text-xs uppercase tracking-wide text-text-muted">Recent activity</div>
        {recentTxns.length === 0 ? (
          <EmptyState message="No transactions yet." />
        ) : (
          <ul className="divide-y divide-border-subtle text-sm">
            {recentTxns.slice(0, 8).map(t => (
              <li key={t.id} className="flex items-center justify-between py-2">
                <div>
                  <div className="font-medium">{t.payee || t.memo || KIND_LABEL[t.kind] || t.kind}</div>
                  <div className="text-xs text-text-muted">{fmtDate(t.posted_at)} • {t.kind}</div>
                </div>
                <div className={`text-right ${t.amount >= 0 ? "text-success" : "text-error"}`}>
                  {fmtMoney(t.amount, t.currency, { signed: true })}
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}

function BudgetsCard({
  status, base, onSetBudget,
}: {
  status: { budgets: BudgetStatus[]; period_start: string; period_end: string } | null;
  base: string;
  onSetBudget: () => void;
}) {
  const periodLabel = useMemo(() => {
    if (!status?.period_start) return "This month";
    const d = new Date(status.period_start);
    return d.toLocaleDateString(undefined, { month: "long", year: "numeric" });
  }, [status]);

  return (
    <section className="finance-wide rounded-lg border border-border bg-bg-card p-4 border-border bg-bg-card">
      <header className="mb-3 flex items-center justify-between">
        <div>
          <div className="text-xs uppercase tracking-wide text-text-muted">Budgets — {periodLabel}</div>
        </div>
        <button
          onClick={onSetBudget}
          className="flex items-center gap-1 text-xs text-text-muted hover:text-text"
        >
          <Icon name="plus" size={12} /> Set budget
        </button>
      </header>
      {!status || status.budgets.length === 0 ? (
        <EmptyState message='No budgets yet — set caps per category to track them here.' />
      ) : (
        <ul className="space-y-2">
          {status.budgets.map(b => <BudgetBar key={b.budget_id} b={b} base={base} />)}
        </ul>
      )}
    </section>
  );
}

function BudgetBar({ b, base }: { b: BudgetStatus; base: string }) {
  // Clamp the bar visual at 100% even when over-budget — we badge
  // over-spend separately so the bar stays comparable across rows.
  const pct = Math.min(100, b.pct_used);
  let band: "ok" | "warn" | "over" = "ok";
  if (b.over) band = "over";
  else if (b.pct_used >= 75) band = "warn";
  const barColor =
    band === "over" ? "bg-error"
    : band === "warn" ? "bg-warn"
    : "bg-success";
  const textColor =
    band === "over" ? "text-error"
    : band === "warn" ? "text-warn"
    : "text-text-muted";
  const ccy = b.currency || base;
  return (
    <li>
      <div className="mb-1 flex items-center justify-between text-sm">
        <div className="flex items-center gap-1.5 truncate">
          <span className="truncate">{b.category_name}</span>
          {b.over && <Icon name="trending-up" size={12} />}
        </div>
        <div className={`shrink-0 text-xs tabular-nums ${textColor}`}>
          {fmtMoney(b.spent, ccy)} / {fmtMoney(b.budgeted, ccy)}
          <span className="ml-2">{Math.round(b.pct_used)}%</span>
        </div>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-bg-hover">
        <div className={`h-full rounded-full ${barColor}`} style={{ width: `${pct}%` }} />
      </div>
    </li>
  );
}

function NetWorthChart({ points, currency }: { points: NetWorthSeries["points"]; currency: string }) {
  if (points.length === 0) return <div className="finance-history-frame grid place-items-center text-sm text-text-muted">No history in this range.</div>;
  if (points.length === 1) return <div className="finance-history-frame grid place-items-center text-center text-sm text-text-muted">
    <div><div>{fmtHistoryDate(points[0].as_of)}</div><div className="mt-1 text-lg font-semibold text-text">{fmtMoney(points[0].total, currency)}</div></div>
  </div>;
  const data = points.map(p => ({ ...p, time: Date.parse(p.as_of) }));
  const values = data.map(p => p.total);
  const low = Math.min(...values);
  const high = Math.max(...values);
  const padding = Math.max(100, (high - low) * 0.12);
  const axisLow = low >= 0 ? Math.max(0, low - padding) : low - padding;
  const compact = new Intl.NumberFormat(undefined, { style: "currency", currency, notation: "compact", maximumFractionDigits: 1 });
  return <div className="finance-history-frame mt-4" role="img" aria-label={`Net worth from ${fmtHistoryDate(points[0].as_of)} to ${fmtHistoryDate(points[points.length - 1].as_of)}`}>
    <ResponsiveContainer width="100%" height="100%" minWidth={0} minHeight={256} initialDimension={{ width: 720, height: 256 }}>
      <AreaChart data={data} margin={{ top: 12, right: 12, bottom: 4, left: 0 }}>
        <defs><linearGradient id="financeNetWorthFill" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="var(--accent)" stopOpacity={0.24} />
          <stop offset="100%" stopColor="var(--accent)" stopOpacity={0.015} />
        </linearGradient></defs>
        <CartesianGrid stroke="var(--border)" strokeDasharray="3 4" vertical={false} />
        <XAxis dataKey="time" type="number" domain={["dataMin", "dataMax"]} tickCount={5}
          tickFormatter={value => fmtHistoryDate(new Date(value).toISOString())}
          tick={{ fill: "var(--text-muted)", fontSize: 11 }} axisLine={false} tickLine={false} minTickGap={28} />
        <YAxis width={70} domain={[axisLow, high + padding]}
          tickFormatter={value => compact.format(Number(value) / 100)}
          tick={{ fill: "var(--text-muted)", fontSize: 11 }} axisLine={false} tickLine={false} tickCount={5} />
        <Tooltip cursor={{ stroke: "var(--text-muted)", strokeDasharray: "3 3" }}
          content={({ active, payload }) => {
            if (!active || !payload?.length) return null;
            const point = payload[0].payload as (typeof data)[number];
            return <div className="rounded-md border border-border bg-bg-card px-3 py-2 text-xs shadow-lg">
              <div className="text-text-muted">{fmtHistoryDate(point.as_of)}</div>
              <div className="mt-0.5 font-semibold tabular-nums text-text">{fmtMoney(point.total, currency)}</div>
            </div>;
          }} />
        <Area type="linear" dataKey="total" name="Net worth" stroke="var(--accent)" strokeWidth={2.5}
          fill="url(#financeNetWorthFill)" dot={false} activeDot={{ r: 5, fill: "var(--accent)", stroke: "var(--bg-card)" }} isAnimationActive={false} />
      </AreaChart>
    </ResponsiveContainer>
  </div>;
}

function AllocationDonut({ groups, total }: { groups: AllocationGroup[]; total: number }) {
  const data = groups.filter(g => g.value > 0);
  if (total === 0 || data.length === 0) return <EmptyState message="No allocation yet." />;
  // Donut slice palette — theme-token-driven so it follows light/dark.
  // Six semantic colors, recycled when there are more slices than entries.
  const colors = [
    "var(--accent)",
    "var(--success)",
    "var(--warn)",
    "var(--error)",
    "var(--accent-muted)",
    "var(--text-dim)",
  ];
  const radius = 50;
  const cx = 60, cy = 60;
  let cum = 0;
  const arcs = data.map((g, i) => {
    const frac = g.value / total;
    const start = cum;
    cum += frac;
    const end = cum;
    return { ...g, color: colors[i % colors.length], path: arcPath(cx, cy, radius, start, end) };
  });
  return (
    <div className="mt-2 flex items-center gap-4">
      <svg viewBox="0 0 120 120" className="h-32 w-32 shrink-0">
        {arcs.map((a, i) => (
          <path key={i} d={a.path} fill={a.color} />
        ))}
        <circle cx={cx} cy={cy} r={28} fill="var(--bg-card)" />
      </svg>
      <ul className="flex-1 space-y-1 text-xs">
        {arcs.map((a, i) => (
          <li key={i} className="flex items-center gap-2">
            <span className="h-2 w-2 shrink-0 rounded-sm" style={{ background: a.color }} />
            <span className="flex-1 truncate">{KIND_LABEL[a.kind ?? ""] ?? a.kind ?? a.currency}</span>
            <span className="tabular-nums text-text-muted">{Math.round((a.value / total) * 100)}%</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// arcPath returns an SVG path for a donut slice from `start` to `end`
// as fractions of a full turn (0..1). Drawn as a pie wedge; the inner
// donut hole is painted over with a centered circle.
function arcPath(cx: number, cy: number, r: number, start: number, end: number): string {
  const a0 = start * 2 * Math.PI - Math.PI / 2;
  const a1 = end * 2 * Math.PI - Math.PI / 2;
  const x0 = cx + r * Math.cos(a0);
  const y0 = cy + r * Math.sin(a0);
  const x1 = cx + r * Math.cos(a1);
  const y1 = cy + r * Math.sin(a1);
  const large = end - start > 0.5 ? 1 : 0;
  return `M ${cx} ${cy} L ${x0} ${y0} A ${r} ${r} 0 ${large} 1 ${x1} ${y1} Z`;
}

// ─── Banking tab ─────────────────────────────────────────────────

function BankingTab({ accounts, onChanged, callbackURL }: { accounts: Account[]; onChanged: () => void; callbackURL: string }) {
  const api = useFinanceAPI();
  const [connections, setConnections] = useState<BankingConnection[]>([]);
  const [guidance,setGuidance] = useState<Record<string,{url:string;label:string;description:string}>>({});
  const [selected, setSelected] = useState("");
  const [accessToken, setAccessToken] = useState("");
  const [providerConnectionID, setProviderConnectionID] = useState("");
  const [sessionID,setSessionID]=useState("");
  const [bankAccounts, setBankAccounts] = useState<BankingAccount[]>([]);
  const [syncResult, setSyncResult] = useState<BankingSyncStats | null>(null);
  const [busy, setBusy] = useState("");
  const [err, setErr] = useState("");

  const linked = useMemo(
    () => accounts.filter(a => a.source.startsWith("integration:") && a.kind === "cash"),
    [accounts],
  );

  const loadConnections = useCallback(async () => {
    const body = await api<{ connections: BankingConnection[]; provider_guidance?: typeof guidance }>("/banking/connections");
    const next = body.connections ?? [];
    setConnections(next);
    setGuidance(body.provider_guidance ?? {});
    setSelected(prev => next.some(c => String(c.id) === prev) ? prev : (next[0] ? String(next[0].id) : ""));
  }, [api]);

  useEffect(() => {
    const reload = () => { void loadConnections().catch(e => setErr(e instanceof Error ? e.message : String(e))); };
    reload(); const timer = window.setInterval(reload, 10000);
    window.addEventListener("focus", reload);
    return () => { window.clearInterval(timer); window.removeEventListener("focus", reload); };
  }, [loadConnections]);
  useEffect(() => { setSessionID(""); setBankAccounts([]); setSyncResult(null); }, [selected]);
  useEffect(() => {
    if (!sessionID || !selected) return;
    let cancelled = false;
    setBusy("discover"); setErr("");
    api<{ accounts: BankingAccount[] }>("/banking/discover", { method: "POST", body: JSON.stringify({ connection_id: Number(selected), session_id: sessionID }) })
      .then(out => { if (!cancelled) setBankAccounts(out.accounts ?? []); })
      .catch(e => { if (!cancelled) setErr(e.message); })
      .finally(() => { if (!cancelled) setBusy(""); });
    return () => { cancelled = true; };
  }, [api, selected, sessionID]);

  const selectedConn = connections.find(c => String(c.id) === selected) ?? null;
  const provider = selectedConn?.provider ?? "";

  const providerArgs = () => ({
    connection_id: selectedConn?.id,
    provider,
    ...(accessToken ? { access_token: accessToken } : {}),
    ...(providerConnectionID ? { provider_connection_id: providerConnectionID } : {}),
    ...(sessionID ? { session_id: sessionID } : {}),
  });

  const discover = async () => {
    if (!selectedConn) return;
    setBusy("discover"); setErr(""); setSyncResult(null);
    try {
      const body = await api<{ accounts: BankingAccount[] }>("/banking/discover", {
        method: "POST",
        body: JSON.stringify(providerArgs()),
      });
      setBankAccounts(body.accounts ?? []);
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy("");
    }
  };

  const linkAccount = async (externalID: string) => {
    setBusy(`link:${externalID}`); setErr("");
    try {
      await api("/banking/link", {
        method: "POST",
        body: JSON.stringify({ ...providerArgs(), external_account_id: externalID, create_account: true }),
      });
      await onChanged();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy("");
    }
  };

  const sync = async (dryRun = false) => {
    if (!selectedConn) return;
    setBusy(dryRun ? "dry" : "sync"); setErr("");
    try {
      const body = await api<BankingSyncStats>("/banking/sync", {
        method: "POST",
        body: JSON.stringify({ connection_id: selectedConn?.id, dry_run: dryRun }),
      });
      setSyncResult(body);
      if (!dryRun) await onChanged();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="finance-grid">
      <section className="rounded-lg border border-border bg-bg-card p-4">
        <div className="mb-3 flex items-center justify-between">
          <div>
            <div className="text-xs uppercase tracking-wide text-text-muted">Connections</div>
            <div className="text-sm text-text-muted">Bank accounts and financial providers</div>
          </div>
          <button aria-label="Refresh connections" title="Refresh connections" onClick={() => void loadConnections().catch(e => setErr(e instanceof Error ? e.message : String(e)))} className="text-text-muted hover:text-text">
            <Icon name="arrow-up-right" size={16} />
          </button>
        </div>
        {connections.length === 0 ? (
          <EmptyState message="No financial connection selected yet. Open Finance’s app settings, select your saved bank provider under Financial connections, then return here. This list refreshes automatically." />
        ) : (
          <Field label="Connection">
            <select value={selected} disabled={!!busy} onChange={e => { setSelected(e.target.value); setBankAccounts([]); setSyncResult(null); setAccessToken(""); setProviderConnectionID(""); setSessionID(""); setErr(""); }} className="input">
              {connections.map(c => (
                <option key={c.id} value={c.id}>{c.name || c.provider} - {c.provider} #{c.id}</option>
              ))}
            </select>
          </Field>
        )}
        {guidance[provider] && <div className="my-3 space-y-2 text-sm">
          <p className="text-text-muted">{guidance[provider].description}</p>
          <a className="btn-secondary inline-block" href={guidance[provider].url} target="_blank" rel="noopener noreferrer">{guidance[provider].label} →</a>
        </div>}
        {provider === "plaid" && (
          <Field label="Plaid access token">
            <input type="password" autoComplete="off" value={accessToken} onChange={e => setAccessToken(e.target.value)} className="input" placeholder="access-..." />
          </Field>
        )}
        {provider === "enable-banking" && selectedConn && <EnableBankingConnect key={selected} api={api} connectionId={selectedConn.id} callbackURL={callbackURL} onSession={setSessionID} />}
        {provider === "saltedge" && (
          <Field label="Salt Edge connection id">
            <input value={providerConnectionID} onChange={e => setProviderConnectionID(e.target.value)} className="input" placeholder="connection id" />
          </Field>
        )}
        <div className="mt-3 flex gap-2">
          <button onClick={discover} disabled={!selectedConn || !!busy || provider.endsWith("-payments") || (provider === "enable-banking" && !sessionID)} className="btn-primary">
            {busy === "discover" ? "Discovering..." : "Discover"}
          </button>
          <button onClick={() => void sync(false)} disabled={!selectedConn || !!busy || !linked.some(a => a.connection_id === selected)} className="btn-secondary">
            {busy === "sync" ? "Syncing..." : "Sync linked"}
          </button>
        </div>
      </section>

      <section className="finance-wide rounded-lg border border-border bg-bg-card">
        <header className="flex items-center justify-between border-b border-border-subtle px-4 py-2">
          <div className="text-xs uppercase tracking-wide text-text-muted">Discovered accounts</div>
          <button onClick={() => void sync(true)} disabled={!selectedConn || !!busy || !linked.some(a => a.connection_id === selected)} className="text-xs text-text-muted hover:text-text">
            Dry run sync
          </button>
        </header>
        {err && <div className="m-4 rounded-md border border-error/30 bg-error/10 px-3 py-2 text-sm text-error">{err}</div>}
        {bankAccounts.length === 0 ? (
          <EmptyState message={provider.endsWith("-payments") ? "Use this connection for payments below. Connect a separate account-data provider to sync accounts." : "Choose a connection and discover accounts."} />
        ) : (
          <ul className="divide-y divide-border-subtle">
            {bankAccounts.map(a => {
              const existing = linked.find(x => x.external_id === a.external_id && x.connection_id === selected && x.source === `integration:${provider}`);
              return (
                <li key={a.external_id} className="flex items-center justify-between px-4 py-3">
                  <div className="min-w-0">
                    <div className="truncate text-sm font-medium">{a.name}</div>
                    {a.needs_reconnect && <p className="text-xs text-error">Consent expired — reconnect in the provider app.</p>}
                    <div className="text-xs text-text-muted">
                      {[a.institution, a.mask, a.currency].filter(Boolean).join(" - ")}
                    </div>
                  </div>
                  <div className="flex items-center gap-3">
                    {a.balance_minor != null && <span className="text-sm tabular-nums">{fmtMoney(a.balance_minor, a.currency || "EUR")}</span>}
                    {existing ? (
                      <span className="text-xs text-success">Linked</span>
                    ) : (
                      <button
                        onClick={() => void linkAccount(a.external_id)}
                        disabled={!!busy || a.needs_reconnect}
                        className="btn-secondary"
                      >
                        {busy === `link:${a.external_id}` ? "Linking..." : "Link"}
                      </button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
        {syncResult && (
          <div className="border-t border-border-subtle px-4 py-3 text-sm text-text-muted">
            Synced {syncResult.accounts} accounts: imported {syncResult.imported}, reconciled {syncResult.reconciled}, skipped {syncResult.skipped}.
            {syncResult.errors?.length ? <span className="ml-2 text-error">{syncResult.errors.join("; ")}</span> : null}
          </div>
        )}
      </section>
      <BankPayments connection={selectedConn} accounts={accounts} api={api} />
      <style>{`
        .input { width: 100%; padding: 0.5rem 0.75rem; border-radius: 0.375rem; border: 1px solid var(--border); background: var(--bg-input); color: var(--text); }
        .input:focus { outline: 2px solid var(--accent); outline-offset: -1px; }
        .btn-primary { padding: 0.5rem 1rem; border-radius: 0.375rem; background: var(--accent); color: var(--bg); font-size: 0.875rem; }
        .btn-primary:disabled { opacity: 0.5; }
        .btn-primary:hover:not(:disabled) { background: var(--accent-hover); }
        .btn-secondary { padding: 0.5rem 1rem; border-radius: 0.375rem; background: transparent; color: var(--text); font-size: 0.875rem; border: 1px solid var(--border); }
        .btn-secondary:disabled { opacity: 0.5; }
        .btn-secondary:hover:not(:disabled) { background: var(--bg-hover); }
      `}</style>
    </div>
  );
}

// ─── Accounts tab ────────────────────────────────────────────────

function AccountsTab({ accounts, base, onChanged }: { accounts: Account[]; base: string; onChanged: () => void }) {
  const [selectedId, setSelected] = useState<number | null>(null);
  const selected=accounts.find(a=>a.id===selectedId);
  const grouped = useMemo(() => {
    const m: Record<string, Account[]> = {};
    for (const a of accounts) {
      if (a.archived) continue;
      (m[a.kind] ||= []).push(a);
    }
    return KIND_ORDER.map(k => [k, m[k] ?? []] as const).filter(([, v]) => v.length > 0);
  }, [accounts]);

  if (selected) {
    return <AccountDetail account={selected} onBack={() => setSelected(null)} onChanged={onChanged} />;
  }

  if (accounts.filter(a => !a.archived).length === 0) {
    return <EmptyState message='No accounts yet. Click "Account" above to add one.' />;
  }

  return (
    <div className="space-y-4">
      {grouped.map(([kind, accs]) => {
        const subtotal = accs.reduce((s, a) => s + a.total_value, 0);
        return (
          <section key={kind} className="rounded-lg border border-border bg-bg-card">
            <header className="flex items-center justify-between border-b border-border-subtle px-4 py-2 border-border-subtle">
              <div className="flex items-center gap-2">
                <Icon name={kindIcon(kind)} size={16} />
                <span className="text-sm font-medium">{KIND_LABEL[kind]}</span>
                <span className="text-xs text-text-muted">{accs.length}</span>
              </div>
              <span className="text-sm tabular-nums">{fmtMoney(subtotal, base)}</span>
            </header>
            <ul className="divide-y divide-border-subtle">
              {accs.map(a => (
                <li key={a.id}>
                  <button
                    onClick={() => setSelected(a.id)}
                    className="flex w-full items-center justify-between px-4 py-3 text-left hover:bg-bg-hover"
                  >
                    <div>
                      <div className="text-sm font-medium">{a.name}</div>
                      <div className="text-xs text-text-muted">
                        {a.source === "manual" ? "Manual" : a.source.replace("integration:", "")} • {a.currency}
                      </div>
                    </div>
                    <div className="text-right">
                      <div className="tabular-nums">{fmtMoney(a.total_value, a.currency)}</div>
                      {a.holdings_value > 0 && (
                        <div className="text-xs text-text-muted tabular-nums">
                          cash {fmtMoney(a.cash_balance, a.currency)}
                        </div>
                      )}
                    </div>
                  </button>
                </li>
              ))}
            </ul>
          </section>
        );
      })}
    </div>
  );
}

function AccountDetail({ account, onBack, onChanged }: { account: Account; onBack: () => void; onChanged: () => void }) {
  const api = useFinanceAPI();
  const [txns, setTxns] = useState<Transaction[]>([]);
  const [showNewTxn, setShowNewTxn] = useState(false);
  const [showImportCSV, setShowImportCSV] = useState(false);
  const [hasMore,setHasMore]=useState(false);
  const [loadError,setLoadError]=useState("");
  const [loading,setLoading]=useState(false);
  const generation=useRef(0);
  const refresh = useCallback(async (cursor?:Transaction) => {
    const current=++generation.current;
    setLoading(true);
    try {
      const q=new URLSearchParams({account_id:String(account.id),limit:"201"});
      if(cursor){q.set("before",cursor.posted_at);q.set("before_id",String(cursor.id))}
      const r=await api<{transactions:Transaction[]}>("/txns?"+q);
      if(current!==generation.current)return;
      const rows=r.transactions??[];
      setTxns(prev=>[...(cursor?prev:[]),...rows.slice(0,200)]);
      setHasMore(rows.length>200);setLoadError("");
    }catch{if(current===generation.current)setLoadError("Unable to load ledger.")}
    finally{if(current===generation.current)setLoading(false)}
  }, [account.id,api]);
  useEffect(()=>{void refresh()},[refresh,account.cash_balance]);

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <button onClick={onBack} className="flex items-center gap-1 text-sm text-text-muted hover:text-text">
          <Icon name="chevron-left" size={14} /> Accounts
        </button>
        <div className="flex items-center gap-2">
          {account.kind === "cash" && (
            <button
              onClick={() => setShowImportCSV(true)}
              className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-sm text-text hover:bg-bg-hover"
            >
              <Icon name="upload" size={14} /> CSV
            </button>
          )}
          <button
            onClick={() => setShowNewTxn(true)}
            className="flex items-center gap-1.5 rounded-md bg-accent px-3 py-1.5 text-sm text-bg hover:bg-accent-hover"
          >
            <Icon name="plus" size={14} /> Transaction
          </button>
        </div>
      </div>

      <div className="rounded-lg border border-border bg-bg-card p-4 border-border bg-bg-card">
        <div className="flex items-center justify-between">
          <div>
            <div className="flex items-center gap-2 text-xs uppercase tracking-wide text-text-muted">
              <Icon name={kindIcon(account.kind)} size={14} /> {KIND_LABEL[account.kind]}
            </div>
            <h2 className="mt-1 text-xl font-semibold">{account.name}</h2>
          </div>
          <div className="text-right">
            <div className="text-2xl font-semibold tabular-nums">{fmtMoney(account.total_value, account.currency)}</div>
            <div className="text-xs text-text-muted tabular-nums">
              cash {fmtMoney(account.cash_balance, account.currency)}
              {account.holdings_value !== 0 && <> + holdings {fmtMoney(account.holdings_value, account.currency)}</>}
            </div>
          </div>
        </div>
      </div>

      <div className="rounded-lg border border-border bg-bg-card">
        <header className="border-b border-border-subtle px-4 py-2 text-xs uppercase tracking-wide text-text-muted border-border-subtle">Ledger</header>
        {txns.length === 0 ? (
          <EmptyState message="No transactions yet." />
        ) : (
          <ul className="divide-y divide-border-subtle text-sm">
            {txns.map(t => (
              <li key={t.id} className="flex items-center justify-between px-4 py-2">
                <div>
                  <div className="font-medium">{t.payee || t.memo || KIND_LABEL[t.kind] || t.kind}</div>
                  <div className="text-xs text-text-muted">{fmtDate(t.posted_at)} • {t.kind}{t.quantity !== 0 ? ` • ${t.quantity}` : ""}</div>
                </div>
                <div className={`text-right tabular-nums ${t.amount >= 0 ? "text-success" : "text-error"}`}>
                  {fmtMoney(t.amount, t.currency, { signed: true })}
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>

      {loadError&&<button onClick={()=>refresh()}>{loadError} Retry</button>}
      {hasMore&&<button disabled={loading} onClick={()=>refresh(txns.at(-1))}>Load older transactions</button>}
      {showNewTxn && (
        <NewTxnDialog
          account={account}
          onClose={() => setShowNewTxn(false)}
          onCreated={async () => { setShowNewTxn(false); await refresh(); onChanged(); }}
        />
      )}
      {showImportCSV && (
        <CSVImportDialog
          account={account}
          onClose={() => setShowImportCSV(false)}
          onImported={async () => { await refresh(); onChanged(); }}
        />
      )}
    </div>
  );
}

// ─── Holdings tab ────────────────────────────────────────────────

type SortKey = "value" | "pl" | "pct";

function HoldingsTab({ holdings, accounts }: { holdings: Holding[]; accounts: Account[] }) {
  const api = useFinanceAPI();
  const [sortKey, setSortKey] = useState<SortKey>("value");
  const [instruments, setInstruments] = useState<Record<number, Instrument>>({});

  // Fetch instrument names for the holdings we have. One call per
  // unique id rather than one batch fetch — there's no /instruments?ids
  // endpoint in v0.1.
  useEffect(() => {
    const missing = Array.from(new Set(holdings.map(h => h.instrument_id))).filter(id => !instruments[id]);
    if (missing.length === 0) return;
    let cancelled = false;
    (async () => {
      const updates: Record<number, Instrument> = {};
      for (const id of missing) {
        try {
          const ins = await api<Instrument>(`/instruments/${id}`);
          updates[id] = ins;
        } catch {}
      }
      if (!cancelled && Object.keys(updates).length > 0) {
        setInstruments(prev => ({ ...prev, ...updates }));
      }
    })();
    return () => { cancelled = true; };
  }, [holdings, instruments, api]);

  const sorted = useMemo(() => {
    const arr = [...holdings];
    arr.sort((a, b) => {
      switch (sortKey) {
        case "pl": return b.unrealized_pl - a.unrealized_pl;
        case "pct": return b.unrealized_pct - a.unrealized_pct;
        default: return b.current_value - a.current_value;
      }
    });
    return arr;
  }, [holdings, sortKey]);

  if (holdings.length === 0) {
    return <EmptyState message="No holdings yet — buy an instrument or set a holding manually to track it here." />;
  }

  const Header = ({ k, label, align = "left" }: { k: SortKey; label: string; align?: "left" | "right" }) => (
    <th
      onClick={() => setSortKey(k)}
      className={`cursor-pointer select-none px-3 py-2 text-xs uppercase tracking-wide text-text-muted ${align === "right" ? "text-right" : "text-left"} hover:text-text`}
    >
      {label}{sortKey === k && " ↓"}
    </th>
  );

  return (
    <div className="overflow-hidden rounded-lg border border-border bg-bg-card">
      <table className="w-full text-sm">
        <thead className="border-b border-border-subtle">
          <tr>
            <th className="px-3 py-2 text-left text-xs uppercase tracking-wide text-text-muted">Instrument</th>
            <th className="px-3 py-2 text-left text-xs uppercase tracking-wide text-text-muted">Account</th>
            <th className="px-3 py-2 text-right text-xs uppercase tracking-wide text-text-muted">Qty</th>
            <Header k="value" label="Value" align="right" />
            <th className="px-3 py-2 text-right text-xs uppercase tracking-wide text-text-muted">Cost basis</th>
            <Header k="pl" label="P&L" align="right" />
            <Header k="pct" label="%" align="right" />
          </tr>
        </thead>
        <tbody>
          {sorted.map(h => {
            const acc = accounts.find(a => a.id === h.account_id);
            const ins = instruments[h.instrument_id];
            const symbol = ins?.symbol ?? h.symbol ?? `#${h.instrument_id}`;
            const name = ins?.name ?? h.instrument ?? "";
            return (
              <tr key={h.id} className="border-b border-border-subtle last:border-0 border-border-subtle">
                <td className="px-3 py-2">
                  <div className="font-medium">{symbol}</div>
                  <div className="text-xs text-text-muted">{name}</div>
                </td>
                <td className="px-3 py-2 text-text-muted">{acc?.name ?? "—"}</td>
                <td className="px-3 py-2 text-right tabular-nums">{h.quantity}</td>
                <td className="px-3 py-2 text-right tabular-nums">{fmtMoney(h.current_value, acc?.currency ?? "EUR")}</td>
                <td className="px-3 py-2 text-right tabular-nums text-text-muted">{fmtMoney(h.cost_basis, acc?.currency ?? "EUR")}</td>
                <td className={`px-3 py-2 text-right tabular-nums ${h.unrealized_pl >= 0 ? "text-success" : "text-error"}`}>
                  {fmtMoney(h.unrealized_pl, acc?.currency ?? "EUR", { signed: true })}
                </td>
                <td className={`px-3 py-2 text-right tabular-nums ${h.unrealized_pct >= 0 ? "text-success" : "text-error"}`}>
                  {fmtPct(h.unrealized_pct)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

// ─── Dialogs ─────────────────────────────────────────────────────

function NewAccountDialog({ onClose, onCreated, defaultCurrency }: { onClose: () => void; onCreated: () => void; defaultCurrency: string }) {
  const api = useFinanceAPI();
  const [name, setName] = useState("");
  const [kind, setKind] = useState("cash");
  const [currency, setCurrency] = useState(defaultCurrency);
  const [opening, setOpening] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const submit = async () => {
    setBusy(true); setErr("");
    try {
      const minor = parseMoneyDecimal(opening || "0",currency);
      await api<Account>("/accounts", {
        method: "POST",
        body: JSON.stringify({ name, kind, currency, opening_balance: minor }),
      });
      onCreated();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };
  return (
    <Dialog title="New account" onClose={onClose}>
      <Field label="Name">
        <input value={name} onChange={e => setName(e.target.value)} className="input" autoFocus />
      </Field>
      <Field label="Kind">
        <select value={kind} onChange={e => setKind(e.target.value)} className="input">
          {KIND_ORDER.map(k => <option key={k} value={k}>{KIND_LABEL[k]}</option>)}
        </select>
      </Field>
      <Field label="Currency">
        <input value={currency} onChange={e => setCurrency(e.target.value.toUpperCase())} className="input uppercase" maxLength={3} />
      </Field>
      <Field label="Opening balance (decimal — e.g. 1234.56)">
        <input value={opening} onChange={e => setOpening(e.target.value)} className="input" placeholder="0" />
        <MoneyPreview value={opening} currency={currency} />
      </Field>
      {err && <p className="text-sm text-error">{err}</p>}
      <DialogActions>
        <button onClick={onClose} className="btn-secondary">Cancel</button>
        <button onClick={submit} disabled={busy || !name} className="btn-primary">{busy ? "Creating…" : "Create"}</button>
      </DialogActions>
    </Dialog>
  );
}

function CSVImportDialog({ account, onClose, onImported }: { account: Account; onClose: () => void; onImported: () => void }) {
  const api = useFinanceAPI();
  const [fileName, setFileName] = useState("");
  const [csvText, setCsvText] = useState("");
  const [headers, setHeaders] = useState<string[]>([]);
  const [rowCount, setRowCount] = useState(0);
  const [mapping, setMapping] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [result, setResult] = useState<CSVImportResult | null>(null);

  const setMapped = (field: string, value: string) => {
    setMapping(prev => ({ ...prev, [field]: value }));
    setResult(null);
  };

  const loadFile = async (file: File | undefined) => {
    setErr("");
    setResult(null);
    if (!file) return;
    const text = await file.text();
    const nextHeaders = parseCSVHeader(text);
    setFileName(file.name);
    setCsvText(text);
    setHeaders(nextHeaders);
    setRowCount(Math.max(0, text.split(/\r?\n/).filter(line => line.trim() !== "").length - 1));
    setMapping(detectCSVMapping(nextHeaders));
  };

  const submit = async () => {
    setBusy(true); setErr(""); setResult(null);
    try {
      const bodyMapping: Record<string, string> = {};
      for (const [field, column] of Object.entries(mapping)) {
        if (column) bodyMapping[field] = column;
      }
      const res = await api<CSVImportResult>("/import/csv", {
        method: "POST",
        body: JSON.stringify({ account_id: account.id, csv: csvText, mapping: bodyMapping }),
      });
      setResult(res);
      await onImported();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const canImport = !!csvText && !!mapping.date && (!!mapping.amount || !!mapping.debit || !!mapping.credit);

  return (
    <Dialog title={`Import CSV - ${account.name}`} onClose={onClose}>
      <Field label="CSV file">
        <input
          type="file"
          accept=".csv,text/csv"
          onChange={e => { void loadFile(e.currentTarget.files?.[0]); }}
          className="input"
        />
      </Field>
      {fileName && (
        <div className="rounded-md border border-border-subtle px-3 py-2 text-xs text-text-muted">
          <span className="font-medium text-text">{fileName}</span>
          <span className="ml-2">{rowCount} rows</span>
        </div>
      )}
      {headers.length > 0 && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Date">
            <ColumnSelect headers={headers} value={mapping.date || ""} onChange={v => setMapped("date", v)} required />
          </Field>
          <Field label="Amount">
            <ColumnSelect headers={headers} value={mapping.amount || ""} onChange={v => setMapped("amount", v)} />
          </Field>
          <Field label="Money in">
            <ColumnSelect headers={headers} value={mapping.credit || ""} onChange={v => setMapped("credit", v)} />
          </Field>
          <Field label="Money out">
            <ColumnSelect headers={headers} value={mapping.debit || ""} onChange={v => setMapped("debit", v)} />
          </Field>
          <Field label="Payee">
            <ColumnSelect headers={headers} value={mapping.payee || ""} onChange={v => setMapped("payee", v)} />
          </Field>
          <Field label="Memo">
            <ColumnSelect headers={headers} value={mapping.memo || ""} onChange={v => setMapped("memo", v)} />
          </Field>
          <Field label="External ID">
            <ColumnSelect headers={headers} value={mapping.external_id || ""} onChange={v => setMapped("external_id", v)} />
          </Field>
          <Field label="Kind">
            <ColumnSelect headers={headers} value={mapping.kind || ""} onChange={v => setMapped("kind", v)} />
          </Field>
        </div>
      )}
      {result && (
        <div className="rounded-md border border-border-subtle px-3 py-2 text-sm">
          Imported {result.imported}; skipped {result.skipped}; duplicates {result.duplicates}.
        </div>
      )}
      {err && <p className="text-sm text-error">{err}</p>}
      <DialogActions>
        <button onClick={onClose} className="btn-secondary">Close</button>
        <button onClick={submit} disabled={busy || !canImport} className="btn-primary">
          {busy ? "Importing..." : "Import"}
        </button>
      </DialogActions>
    </Dialog>
  );
}

function ColumnSelect({
  headers, value, onChange, required = false,
}: {
  headers: string[];
  value: string;
  onChange: (value: string) => void;
  required?: boolean;
}) {
  return (
    <select value={value} onChange={e => onChange(e.target.value)} className="input">
      <option value="">{required ? "Choose column" : "None"}</option>
      {headers.map((h, i) => <option key={`${h}-${i}`} value={h}>{h}</option>)}
    </select>
  );
}

function parseCSVHeader(text: string): string[] {
  const firstLine = text.split(/\r?\n/, 1)[0] ?? "";
  const delimiter = (firstLine.match(/;/g)?.length ?? 0) > (firstLine.match(/,/g)?.length ?? 0) ? ";" : ",";
  const out: string[] = [];
  let cur = "";
  let quoted = false;
  for (let i = 0; i < firstLine.length; i++) {
    const ch = firstLine[i];
    if (ch === "\"") {
      if (quoted && firstLine[i + 1] === "\"") {
        cur += "\"";
        i++;
      } else {
        quoted = !quoted;
      }
    } else if (ch === delimiter && !quoted) {
      out.push(cur.trim());
      cur = "";
    } else {
      cur += ch;
    }
  }
  out.push(cur.trim());
  return out.filter(Boolean);
}

function detectCSVMapping(headers: string[]): Record<string, string> {
  const find = (...needles: string[]) => {
    for (const needle of needles) {
      const exact = headers.find(h => normaliseHeader(h) === normaliseHeader(needle));
      if (exact) return exact;
    }
    for (const needle of needles) {
      const fuzzy = headers.find(h => normaliseHeader(h).includes(normaliseHeader(needle)));
      if (fuzzy) return fuzzy;
    }
    return "";
  };
  const date = find("date", "completed date", "booking date", "value date", "transaction date", "started date");
  const amount = find("amount", "transaction amount", "value");
  const credit = amount ? "" : find("paid in", "money in", "credit", "received", "income");
  const debit = amount ? "" : find("paid out", "money out", "debit", "spent", "paid");
  const payee = find("merchant", "description", "counterparty", "payee", "name");
  const memo = find("memo", "note", "notes", "reference", "description");
  const external = find("transaction id", "id", "reference");
  const kind = find("type", "kind");
  return { date, amount, credit, debit, payee, memo, external_id: external, kind };
}

function normaliseHeader(s: string): string {
  return s.toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();
}

function NewTxnDialog({ account, onClose, onCreated }: { account: Account; onClose: () => void; onCreated: () => void }) {
  const api = useFinanceAPI();
  const [kind, setKind] = useState<TxnKind>(INVESTMENT_ACCOUNT_KINDS.has(account.kind) ? "buy" : "expense");
  const [instrumentKind, setInstrumentKind] = useState<TradeInstrumentKind>("stock");
  const [symbol, setSymbol] = useState("");
  const [selectedStock, setSelectedStock] = useState<StockSearchHit | null>(null);
  const [stockMatches, setStockMatches] = useState<StockSearchHit[]>([]);
  const [showSuggestions, setShowSuggestions] = useState(false);
  const [quote, setQuote] = useState<StockQuote | null>(null);
  const [stockStatus, setStockStatus] = useState("");
  const [autoPrice, setAutoPrice] = useState(false);
  const [quantity, setQuantity] = useState("");
  const [unitPrice, setUnitPrice] = useState("");
  const [fee, setFee] = useState("");
  const [amount, setAmount] = useState("");
  const [postedAt, setPostedAt] = useState(() => new Date().toISOString().slice(0, 10));
  const [payee, setPayee] = useState("");
  const [memo, setMemo] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const investment = isInvestmentTxnKind(kind);
  const trade = kind === "buy" || kind === "sell";

  useEffect(() => {
    const q = symbol.trim().toUpperCase();
    if (!investment || q.length < 1) {
      setStockMatches([]);
      setQuote(null);
      setStockStatus("");
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      setStockStatus("Searching stocks...");
      try {
        const search = await api<StockSearchResponse>(`/stocks/search?query=${encodeURIComponent(q)}&limit=6`);
        if (cancelled) return;
        setStockMatches(showSuggestions ? search.results ?? [] : []);
        const exact = (search.results ?? []).find(x => (x.symbol ?? "").toUpperCase() === q);
        if (exact && !selectedStock) setSelectedStock(exact);
        if (exact?.price && trade && (!unitPrice || autoPrice)) {
          setUnitPrice(exact.price.toFixed(2));
          setAutoPrice(true);
        }
        try {
          const gotQuote = await api<StockQuote>(`/stocks/quote?symbol=${encodeURIComponent(q)}&date=${encodeURIComponent(postedAt)}`);
          if (cancelled) return;
          setQuote(gotQuote);
          setStockStatus("");
          if (gotQuote.price > 0 && trade && (!unitPrice || autoPrice)) {
            setUnitPrice(gotQuote.price.toFixed(2));
            setAutoPrice(true);
          }
        } catch {
          if (!cancelled) setStockStatus(search.results?.length ? "" : "Linked stocks has no match yet.");
        }
      } catch {
        if (!cancelled) {
          setStockMatches([]);
          setQuote(null);
          setStockStatus("Link stocks to enable symbol search, quotes, and dividend import.");
        }
      }
    }, 250);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [investment, symbol, kind, postedAt, showSuggestions, api]);

  const applyStockHit = (hit: StockSearchHit) => {
    const next = (hit.symbol ?? "").toUpperCase();
    setSelectedStock(hit);
    setSymbol(next);
    setStockMatches([]);
    setShowSuggestions(false);
    if (hit.price && trade) {
      setUnitPrice(hit.price.toFixed(2));
      setAutoPrice(true);
    }
  };

  const importDividendsFor = async (instrument: Instrument): Promise<void> => {
    await api("/stocks/dividends/import", {
      method: "POST",
      body: JSON.stringify({ account_id: account.id, instrument_id: instrument.id }),
    });
  };

  const submit = async () => {
    setBusy(true); setErr("");
    try {
      const posted_at = postedAt + "T00:00:00Z";
      if (isInvestmentTxnKind(kind)) {
        const instrument = await resolveTradeInstrument(api, symbol, instrumentKind, account.currency, quote ?? selectedStock);
        const baseBody = {
          account_id: account.id,
          instrument_id: instrument.id,
          posted_at,
          memo,
        };
        if (kind === "dividend") {
          const minor = parseMoneyDecimal(amount || "0",account.currency);
          if (minor <= 0) throw new Error("amount must be positive");
          await api<Transaction>("/txns/dividend", {
            method: "POST",
            body: JSON.stringify({ ...baseBody, amount: minor }),
          });
        } else {
          const qty = parsePositiveQuantity(quantity);
          const gross = parseTradeGross(quantity, unitPrice);
          const feeMinor = parseMoneyDecimal(fee || "0");
          if (gross <= 0) throw new Error("amount must be positive");
          if (feeMinor < 0) throw new Error("fee must not be negative");
          await api<Transaction>(`/txns/${kind}`, {
            method: "POST",
            body: JSON.stringify({ ...baseBody, quantity: qty, amount: gross, fee: feeMinor }),
          });
          try {
            await importDividendsFor(instrument);
          } catch {}
        }
      } else {
        const minor = parseMoneyDecimal(amount || "0",account.currency);
        await api<Transaction>("/txns", {
          method: "POST",
          body: JSON.stringify({
            account_id: account.id,
            kind,
            amount: minor,
            posted_at,
            payee, memo,
          }),
        });
      }
      onCreated();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };
  const quoteCurrency = quote?.currency || selectedStock?.currency || account.currency;
  return (
    <Dialog title={`New transaction — ${account.name}`} onClose={onClose}>
      <Field label="Kind">
        <select value={kind} onChange={e => setKind(e.target.value as TxnKind)} className="input">
          {INVESTMENT_TXN_OPTIONS.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
          {CASH_TXN_OPTIONS.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
        </select>
      </Field>
      {investment ? (
        <>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Asset type">
              <select value={instrumentKind} onChange={e => setInstrumentKind(e.target.value as TradeInstrumentKind)} className="input">
                <option value="stock">Stock</option>
                <option value="etf">ETF</option>
              </select>
            </Field>
            <Field label="Symbol">
              <input
                value={symbol}
                onChange={e => { setSymbol(e.target.value.toUpperCase()); setSelectedStock(null); setShowSuggestions(true); }}
                onFocus={() => setShowSuggestions(true)}
                className="input uppercase"
                placeholder="AAPL"
                autoFocus
              />
            </Field>
          </div>
          {(stockMatches.length > 0 || quote || stockStatus) && (
            <div className="rounded-md border border-border-subtle bg-bg-hover/40 p-2 text-xs">
              {showSuggestions && stockMatches.length > 0 && (
                <div className="mb-2 grid gap-1">
                  {stockMatches.slice(0, 4).map(hit => (
                    <button
                      key={`${hit.symbol}-${hit.exchange}`}
                      onClick={() => applyStockHit(hit)}
                      className="flex items-center justify-between rounded px-2 py-1 text-left hover:bg-bg-hover"
                    >
                      <span className="min-w-0">
                        <span className="font-medium">{hit.symbol}</span>
                        <span className="ml-2 truncate text-text-muted">{hit.name}</span>
                      </span>
                      <span className="shrink-0 text-text-muted">
                        {hit.price ? `${hit.currency ?? account.currency} ${fmtDecimal(hit.price)}` : hit.exchange}
                      </span>
                    </button>
                  ))}
                </div>
              )}
              {quote && (
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-text-muted">
                  <span className="font-medium text-text">{quote.symbol}</span>
                  <span>{quoteCurrency} {fmtDecimal(quote.price)}</span>
                  {quote.change_pct != null && <span className={quote.change_pct >= 0 ? "text-success" : "text-error"}>{fmtPct(quote.change_pct)}</span>}
                  {quote.dividend_yield_pct != null && <span>yield {fmtPct(quote.dividend_yield_pct)}</span>}
                  {quote.dividend_frequency && quote.dividend_frequency !== "none" && <span>{quote.dividend_frequency}</span>}
                </div>
              )}
              {!quote && stockStatus && <div className="text-text-muted">{stockStatus}</div>}
            </div>
          )}
          {trade ? (
            <>
              <div className="grid grid-cols-2 gap-3">
                <Field label="Quantity">
                  <input value={quantity} onChange={e => setQuantity(e.target.value)} className="input" placeholder="10" />
                </Field>
                <Field label={`Price / share (${quoteCurrency})`}>
                  <input value={unitPrice} onChange={e => { setUnitPrice(e.target.value); setAutoPrice(false); }} className="input" placeholder="0.00" />
                </Field>
              </div>
              <Field label={`Fee (${account.currency})`}>
                <input value={fee} onChange={e => setFee(e.target.value)} className="input" placeholder="0.00" />
              </Field>
            </>
          ) : (
            <Field label={`Amount (${account.currency})`}>
              <input value={amount} onChange={e => setAmount(e.target.value)} className="input" placeholder="0.00" />
              <MoneyPreview value={amount} currency={account.currency} />
            </Field>
          )}
        </>
      ) : (
        <Field label={`Amount (${account.currency})`}>
          <input value={amount} onChange={e => setAmount(e.target.value)} className="input" placeholder="0.00" autoFocus />
          <MoneyPreview value={amount} currency={account.currency} />
        </Field>
      )}
      <Field label="Date">
        <input type="date" value={postedAt} onChange={e => setPostedAt(e.target.value)} className="input" />
      </Field>
      {!investment && (
        <Field label="Payee">
          <input value={payee} onChange={e => setPayee(e.target.value)} className="input" />
        </Field>
      )}
      <Field label="Memo">
        <input value={memo} onChange={e => setMemo(e.target.value)} className="input" />
      </Field>
      {err && <p className="text-sm text-error">{err}</p>}
      <DialogActions>
        <button onClick={onClose} className="btn-secondary">Cancel</button>
        <button
          onClick={submit}
          disabled={busy || (investment && !symbol) || (trade && (!quantity || !unitPrice)) || (kind === "dividend" && !amount)}
          className="btn-primary"
        >
          {busy ? "Saving…" : "Save"}
        </button>
      </DialogActions>
    </Dialog>
  );
}

function NewBudgetDialog({
  categories, base, onClose, onCreated,
}: {
  categories: Category[];
  base: string;
  onClose: () => void;
  onCreated: () => void;
}) {
  const api = useFinanceAPI();
  // "" = total spend (NULL category_id on the server).
  const [categoryID, setCategoryID] = useState<string>("");
  const [amount, setAmount] = useState("");
  const [period, setPeriod] = useState<"monthly" | "weekly" | "quarterly" | "yearly">("monthly");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  // Only expense categories are meaningful to budget against; sort so
  // top-level parents come first, with children indented underneath.
  const sorted = useMemo(() => {
    const expense = categories.filter(c => c.kind === "expense" && !c.archived);
    const byId = new Map(expense.map(c => [c.id, c] as const));
    const rootIDs = expense.filter(c => !c.parent_id || !byId.has(c.parent_id)).map(c => c.id);
    const out: Array<{ c: Category; depth: number }> = [];
    const visit = (id: number, depth: number) => {
      const c = byId.get(id);
      if (!c) return;
      out.push({ c, depth });
      for (const child of expense) {
        if (child.parent_id === id) visit(child.id, depth + 1);
      }
    };
    for (const id of rootIDs) visit(id, 0);
    return out;
  }, [categories]);

  const submit = async () => {
    setBusy(true); setErr("");
    try {
      const minor = parseMoneyDecimal(amount || "0");
      if (minor <= 0) throw new Error("amount must be positive");
      const body: Record<string, unknown> = { period, amount: minor };
      if (categoryID !== "") body.category_id = Number(categoryID);
      await api<Budget>("/budgets", { method: "POST", body: JSON.stringify(body) });
      onCreated();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };

  return (
    <Dialog title="Set budget" onClose={onClose}>
      <Field label="Category">
        <select value={categoryID} onChange={e => setCategoryID(e.target.value)} className="input">
          <option value="">— Total monthly spend —</option>
          {sorted.map(({ c, depth }) => (
            <option key={c.id} value={c.id}>{" ".repeat(depth * 4) + c.name}</option>
          ))}
        </select>
      </Field>
      <Field label="Period">
        <select value={period} onChange={e => setPeriod(e.target.value as typeof period)} className="input">
          <option value="weekly">Weekly</option>
          <option value="monthly">Monthly</option>
          <option value="quarterly">Quarterly</option>
          <option value="yearly">Yearly</option>
        </select>
      </Field>
      <Field label={`Amount (${base})`}>
        <input value={amount} onChange={e => setAmount(e.target.value)} className="input" placeholder="500.00" autoFocus />
        <MoneyPreview value={amount} currency={base} />
      </Field>
      {err && <p className="text-sm text-error">{err}</p>}
      <DialogActions>
        <button onClick={onClose} className="btn-secondary">Cancel</button>
        <button onClick={submit} disabled={busy || !amount} className="btn-primary">{busy ? "Saving…" : "Save"}</button>
      </DialogActions>
    </Dialog>
  );
}

// ─── Generic UI bits ─────────────────────────────────────────────

function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: React.ReactNode }) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-bg-overlay p-4">
      <div className="w-full max-w-md rounded-lg border border-border bg-bg-card p-5 shadow-xl">
        <header className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">{title}</h3>
          <button onClick={onClose} className="text-text-dim hover:text-text"><Icon name="x" size={18} /></button>
        </header>
        <div className="space-y-3">{children}</div>
        <style>{`
          .input { width: 100%; padding: 0.5rem 0.75rem; border-radius: 0.375rem; border: 1px solid var(--border); background: var(--bg-input); color: var(--text); }
          .input:focus { outline: 2px solid var(--accent); outline-offset: -1px; }
          .btn-primary { padding: 0.5rem 1rem; border-radius: 0.375rem; background: var(--accent); color: var(--bg); font-size: 0.875rem; }
          .btn-primary:disabled { opacity: 0.5; }
          .btn-primary:hover:not(:disabled) { background: var(--accent-hover); }
          .btn-secondary { padding: 0.5rem 1rem; border-radius: 0.375rem; background: transparent; color: var(--text); font-size: 0.875rem; border: 1px solid var(--border); }
          .btn-secondary:hover { background: var(--bg-hover); }
        `}</style>
      </div>
    </div>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1 block text-xs font-medium uppercase tracking-wide text-text-muted">{label}</span>
      {children}
    </label>
  );
}

function DialogActions({ children }: { children: React.ReactNode }) {
  return <div className="mt-4 flex justify-end gap-2">{children}</div>;
}

function EmptyState({ message }: { message: string }) {
  return (
    <div className="flex flex-col items-center gap-2 px-4 py-8 text-center text-sm text-text-muted">
      <Icon name="wallet" size={24} />
      <p>{message}</p>
    </div>
  );
}

// ─── decimal-to-minor helper ─────────────────────────────────────

// Lightweight echo of the server's parseMoneyToMinor. We keep it in
// the UI so the user can type "12.34" or "12,34" naturally and we
// send minor units over the wire.
// ─── time helpers ────────────────────────────────────────────────

function now(): string { return new Date().toISOString(); }
function monthsAgo(n: number): string {
  const d = new Date();
  d.setMonth(d.getMonth() - n);
  return d.toISOString();
}
