import { useCallback, useEffect, useState, type FormEvent } from "react";
import type { API } from "./PathReport";
import { VENUES } from "./WideScan";

export type AutoTrade = { verified_return?: boolean; book: string; type: string; coin: string; a: string; b: string; expected_usd: number; started: string; opened?: string; ended?: string; profit: number; funding: number; costs: number; closing?: boolean; note?: string; stage?: string };
type PeriodResult = { closed: number; wins: number; net_eur: number; costs_eur: number };
type EuroReport = {
  capital_eur: number; equity_eur: number; realized_eur: number; open_eur: number;
  usd_per_eur: number; period: number; start: string; end: string; target_eur: number;
  fee_reserve_pnl_eur?: number; current: PeriodResult; previous?: PeriodResult; remaining_eur: number; stress_25_eur: number;
};
export type Auto = {
  euro?: EuroReport;
  depth?: {universe:number; distinct:number; complete:number; matches:number; liquid:number; shortlist?:string[]; positive?:string[]};
  equity?: number;
  diagnostics?: {sweeps:number; checked:number; qualified:number; earlier:number; lower_floor:number; full:number; resting:number; occupied:number; attempts:number; unfilled:number};
  enabled: boolean; capital: number; config: { notional_usd: number; max_open: number; max_gaps: number; horizon_hours: number; min_net_bps: number; min_minutes: number };
  since?: string; at?: string; profit?: number; profit_per_day?: number; percent_per_day?: number; open?: AutoTrade[]; done?: AutoTrade[]; excluded?: AutoTrade[]; closed?: number; wins?: number; gaps?: { closed: number; wins: number; profit: number }; problem?: string;
};
const usd = (v: number, d = 2) => `${v < 0 ? "-" : ""}$${Math.abs(v).toLocaleString("en-US", { minimumFractionDigits: d, maximumFractionDigits: d })}`;
const types: Record<string, string> = { gap: "Price gap", funding: "Funding", carry: "Buy and short" };
const tone = (v: number) => (v > 0 ? "text-green" : v < 0 ? "text-red" : "text-text");
const market = (k: string) => { const [v, kind, pair] = k.split(":"); return `${VENUES[v] || v}${kind === "perp" ? " perpetual" : ""} ${pair.split("-").pop()}`; };
const input = "w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text";
export function held(from?: string, to?: string) {
  if (!from) return "";
  const m = Math.max(0, Math.round(((to ? new Date(to).getTime() : Date.now()) - new Date(from).getTime()) / 60000));
  return m < 120 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} hours` : `${Math.round(m / 1440)} days`;
}
export function autoState(t: AutoTrade) {
  if (t.note) return t.note;
  if (t.ended) return "Closed";
  if (t.stage) return t.stage === "moving" ? "Moving the coins" : "Selling";
  if (t.closing) return "Closing";
  return t.opened ? "Open" : "Opening";
}

type AutoProps = { api: API; path: string; onOpen: (book: string) => void };

export function AutoTrader(props: AutoProps) {
  const [selected, setSelected] = useState(0);
  return <div className="space-y-2">
    <div role="group" aria-label="Arbitrage paper account" className="flex flex-wrap gap-2">
      {["Mixed account", "Price gaps only", "€1,000 price gaps", "€1,000 depth test", "Compare execution"].map((name, i) =>
        <button key={name} type="button" aria-pressed={selected === i}
          className={`text-xs px-3 py-1.5 rounded border ${selected === i ? "border-accent text-accent" : "border-border text-text-muted"}`}
          onClick={() => setSelected(i)}>{name}</button>)}
    </div>
    {selected === 4 ? <Comparison {...props} /> : <Account key={selected} {...props} gapOnly={selected !== 0} euro={selected >= 2} deep={selected === 3} />}
  </div>;
}

const eur = (v: number) => v.toLocaleString("en-IE", { style: "currency", currency: "EUR" });
function EuroSummary({ data, count }: {data: EuroReport; count: number}) {
  const d = data.current;
  const stamp = (s: string) => new Date(s).toISOString().slice(0,16).replace("T", " ");
  return <div className="space-y-2">
    <p className="text-xs text-text-muted">30-day period {data.period} · {stamp(data.start)} to {stamp(data.end)} UTC</p>
    <div className="grid grid-cols-2 md:grid-cols-3 gap-2">
      {[
        [data.fee_reserve_pnl_eur == null ? "Closed net this period" : "Period net incl. reserve", eur(d.net_eur), tone(d.net_eur)],
        ["Remaining to reach €200", eur(data.remaining_eur), "text-text"],
        ["Closed trades", `${d.wins} wins in ${d.closed}`, "text-text"],
        ["Paper equity", eur(data.equity_eur), "text-text"],
        [`Open P&L · ${count} of 3 slots`, eur(data.open_eur), tone(data.open_eur)],
        ["Modeled costs included", eur(d.costs_eur), "text-text"],
      ].map(([label, value, color]) => <div key={label} className="border border-border rounded p-2">
        <div className="text-xs text-text-dim">{label}</div><div className={`text-sm font-medium tabular-nums ${color}`}>{value}</div>
      </div>)}
    </div>
    <div className="text-xs text-text-muted space-y-1">
      <p>Closed profit since launch {eur(data.realized_eur)} · Net this period with 25% higher costs {eur(data.stress_25_eur)}</p>
      {data.previous && <p>Previous 30 days {eur(data.previous.net_eur)} after costs · {data.previous.closed} closed</p>}
      <p>Only completed trades count toward the target. Costs include modeled fees, spread, slippage and transfers. Actual exchange minimums and extra charges can differ.</p>
      <p>Orders and trade details use USD. Reporting uses the launch rate of {usd(data.usd_per_eur, 6)} per euro. No currency conversion is executed.</p>
    </div>
  </div>;
}

function Account({ api, path, onOpen, gapOnly, euro, deep }: AutoProps & {gapOnly: boolean; euro: boolean; deep:boolean}) {
  const action = deep ? "depth_gap_auto" : euro ? "eur_gap_auto" : gapOnly ? "gap_auto" : "auto";
  const [auto, setAuto] = useState<Auto | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const load = useCallback(async () => { try { setAuto(await api<Auto>("GET", path, { action })); setError(""); } catch (e) { setError((e as Error).message); } }, [api, path, action]);
  useEffect(() => { load(); const t = setInterval(load, 15000); return () => clearInterval(t); }, [load]);
  const send = async (body: Record<string, unknown>) => {
    setBusy(true);
    try { setAuto(await api<Auto>("POST", path, undefined, body)); setError(""); } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  const start = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const d = new FormData(e.currentTarget), v = (k: string) => Number(d.get(k));
    send({ action: action + "_start", config: { notional_usd: v("notional"), max_open: gapOnly ? 0 : v("max"), max_gaps: v("gaps"), horizon_hours: v("days") * 24, min_net_bps: v("net") * 100, min_minutes: v("minutes") } });
  };
  if (!auto) return error ? <div role="alert" className="text-xs text-red border border-border rounded p-2">{error}</div> : null;
  const c = auto.config, open = auto.open || [], done = auto.done || [], begun = open.length + (auto.closed || 0) > 0;
  const excluded = [...(auto.excluded || []), ...open.filter(t => t.type === "gap" && !t.verified_return)];
  const rows = [...open, ...done];
  return (
    <section className="border border-border rounded p-3 space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex-1">
          <h3 className="text-sm font-semibold m-0">{deep ? "€1,000 depth-filtered paper account" : euro ? "€1,000 price-gap paper account" : gapOnly ? "Price-gap paper account" : "Automatic paper trader"}</h3>
          <p className="text-xs text-text-muted m-0 mt-1">{deep ? "KuCoin and Bitget spot gaps. The paper test reserves $10 each for KCS and BGB and models 20% fee discounts, token prices and 0.2% currency conversion each way." : euro ? "Independent simulation with a €200 net target every 30 days. The account shares price signals with the other accounts, so their results can overlap." : gapOnly ? "Simulates buying, transferring and selling across exchanges, including the cost of returning the proceeds. Capital and results are separate from the mixed account." : "Takes the best results that pass every check, one per coin. Funding trades close when their funding turns. Price gaps are bought, moved to the other exchange and sold at the price on arrival."}</p>
        </div>
        {auto.enabled && <button className="px-3 py-1.5 text-xs rounded border border-border text-text hover:bg-bg-hover" disabled={busy} onClick={() => send({ action: action + "_stop" })}>{gapOnly ? "Close gaps and stop this account" : "Close all and stop"}</button>}
      </div>
      {error && <div role="alert" className="text-xs text-red">{error}</div>}
      {auto.problem && <div className="text-xs text-text-muted">Last check: {auto.problem}</div>}
      {!auto.enabled && euro && <button className="px-3 py-1.5 text-xs rounded bg-accent text-bg font-medium" disabled={busy || open.length > 0} onClick={() => send({action: action + "_start"})}>
        {open.length ? "Closing existing trades" : auto.since ? "Resume €1,000 paper test" : "Start €1,000 paper test"}
      </button>}
      {!auto.enabled && !euro && (
        <form onSubmit={start} className="space-y-3">
          {open.length > 0 && <p className="text-xs text-text-muted m-0">Stopping. {open.length} still closing.</p>}
          <div className="grid grid-cols-2 md:grid-cols-6 gap-3">
            {([["Trade size ($)", "notional", c.notional_usd, 50, begun], ["Funding trades at once", "max", c.max_open, 0, begun], ["Price gaps at once", "gaps", c.max_gaps, gapOnly ? 1 : 0, begun && c.max_gaps > 0], ["Expected days held", "days", c.horizon_hours / 24, 1, false], ["Minimum left over (%)", "net", c.min_net_bps / 100, 0, false], ["Lasting at least (min)", "minutes", c.min_minutes, 0, false]] as const).filter(([,name]) => !gapOnly || name !== "max").map(([label, name, value, min, fixed]) => (
              <label key={name} className="text-xs text-text-muted space-y-1 block"><span>{label}</span><input className={input} name={name} type="number" step="any" min={min} defaultValue={value} readOnly={fixed} /></label>
            ))}
          </div>
          <div className="flex items-center gap-3"><button className="px-3 py-1.5 text-xs rounded bg-accent text-bg font-medium" disabled={busy}>{gapOnly ? "Start gap account" : "Start paper trading"}</button><span className="text-xs text-text-muted">Paper money needed: {usd(auto.capital, 0)} at the current settings.</span></div>
        </form>
      )}
      {euro && auto.euro && <EuroSummary data={auto.euro} count={open.length} />}
      {!euro && auto.since && (
        <div className="grid grid-cols-2 md:grid-cols-3 gap-2">
          {([["Profit", usd(auto.profit || 0), tone(auto.profit || 0)], ["Per day", auto.profit_per_day === undefined ? "After one day" : `${usd(auto.profit_per_day)} (${(auto.percent_per_day || 0).toFixed(3)}%)`, auto.profit_per_day === undefined ? "text-text-muted" : tone(auto.profit_per_day)], ["Paper money", usd(auto.capital, 0), "text-text"], ["Open now", `${open.length} of ${c.max_open + c.max_gaps}`, "text-text"], ["Price gaps finished", `${auto.gaps?.closed || 0}: ${usd(auto.gaps?.profit || 0)}`, tone(auto.gaps?.profit || 0)], ["All closed", `${auto.closed || 0}, ${auto.wins || 0} with a gain`, "text-text"]] as const).map(([name, value, color]) => (
            <div key={name} className="border border-border rounded p-2"><div className="text-xs text-text-dim">{name}</div><div className={`text-sm font-medium tabular-nums ${color}`}>{value}</div></div>
          ))}
        </div>
      )}
      {gapOnly && auto.since && <div className="text-xs text-text-muted space-y-1">
        <p>{deep ? usd(c.notional_usd * c.min_net_bps / 10000) + " minimum expected net" : euro ? "$2 minimum expected net" : `Paper equity ${usd(auto.equity ?? auto.capital)}`} · {usd(c.notional_usd * (deep ? .998 : 1), euro ? 2 : 0)} per trade maximum · {(c.min_net_bps/100).toFixed(2)}% minimum · {c.min_minutes} min persistence</p>
        {deep && auto.depth && <div className="space-y-1">
          <p>One extra minute for confirmation · 20% of the quieter venue’s hourly turnover · 0.6% maximum depth cost per side</p>
          <p>{auto.depth.universe} shared listings · {auto.depth.distinct} coins inspected in 24h · {auto.depth.complete} complete book pairs on the last scan</p>
          <p>Latest depth matches: {auto.depth.shortlist?.join(", ") || "None"} · Positive after fees: {auto.depth.positive?.map(x => x.replace("|"," from ")).join(", ") || "None"}</p>
          <p>Fee-token return since launch: {eur(auto.euro?.fee_reserve_pnl_eur ?? 0)}. Entry and exit FX allowances apply once to the account.</p>
        </div>}
        {auto.diagnostics && <details>
          <summary className="cursor-pointer">Entry checks over {auto.diagnostics.sweeps} scans</summary>
          <p>{auto.diagnostics.qualified} of {auto.diagnostics.checked} route observations met the entry thresholds. {auto.diagnostics.occupied} had an open coin, {auto.diagnostics.resting} were cooling down and {auto.diagnostics.full} had no free slot.</p>
          <p>Halving the wait alone would have admitted {auto.diagnostics.earlier} additional observations. Halving the minimum alone would have admitted {auto.diagnostics.lower_floor}. A route can appear on several scans.</p>
          <p>{auto.diagnostics.attempts} attempts · {auto.diagnostics.unfilled} ended without a fill</p>
        </details>}
      </div>}
      {excluded.length > 0 && <div className="text-xs text-text-muted">
        Excluded from performance because the return route was unverified
        {excluded.map(t => <button key={t.book} className="ml-2 text-accent hover:underline" onClick={() => onOpen(t.book)}>{t.book}</button>)}
      </div>}
      {rows.length > 0 && (
        <div className="overflow-x-auto"><table className="w-full text-xs">
          <thead className="text-text-dim text-left"><tr><th className="py-1 pr-3 font-medium">Coin</th><th className="pr-3 font-medium">Type</th><th className="pr-3 font-medium">Buy or go long</th><th className="pr-3 font-medium">Sell or go short</th><th className="pr-3 font-medium">State</th><th className="pr-3 font-medium">Held</th><th className="pr-3 font-medium text-right">Funding</th><th className="pr-3 font-medium text-right">Costs</th><th className="font-medium text-right">Profit</th></tr></thead>
          <tbody>{rows.map((t) => (
            <tr key={t.book} className="border-t border-border"><td className="py-1.5 pr-3"><button className="text-accent hover:underline" onClick={() => onOpen(t.book)}>{t.coin}</button></td><td className="pr-3">{types[t.type] || t.type}</td><td className="pr-3">{market(t.a)}</td><td className="pr-3">{market(t.b)}</td><td className="pr-3">{autoState(t)}</td><td className="pr-3">{held(t.opened, t.ended)}</td><td className="pr-3 text-right tabular-nums">{usd(t.funding)}</td><td className="pr-3 text-right tabular-nums">{usd(-t.costs)}</td><td className={`text-right tabular-nums ${tone(t.profit)}`}>{t.type === "gap" && !t.verified_return ? "Excluded" : usd(t.profit)}</td></tr>
          ))}</tbody>
        </table></div>
      )}
      {!gapOnly && auto.since && <p className="text-xs text-text-muted m-0">A new funding trade starts below zero because opening costs are paid at once and funding arrives over days. A price gap finishes in minutes, but the price can move while the coins travel.</p>}
    </section>
  );
}

type Trial = Auto & { comparison?: {sweeps:number; checked:number; priced:number; enough_depth:number; missing_terms:number; last_scan:string} };
type Trials = { standard: Trial; conservative: Trial };

function Comparison({api, path, onOpen}: AutoProps) {
  const [accounts, setAccounts] = useState<Trials | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    async function read() {
      try {
        const value = await api<Trials>("GET", path, {action:"gap_comparison"});
        if (current) { setAccounts(value); setError(""); }
      } catch(e) { if (current) setError((e as Error).message); }
    }
    if (!busy) read();
    const timer = setInterval(() => { if (!busy) read(); }, 15000);
    return () => { current = false; clearInterval(timer); };
  }, [api,path,busy]);
  const active = accounts?.standard.enabled || accounts?.conservative.enabled;
  async function toggle() {
    setBusy(true);
    try {
      setAccounts(await api<Trials>("POST",path,undefined,{action:active?"gap_comparison_stop":"gap_comparison_start"}));
      setError("");
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  }
  return <section className="space-y-3 rounded border border-border p-3">
    <div className="flex items-center justify-between gap-2">
      <h3 className="font-semibold text-sm">Price gaps · €1,000 per paper account</h3>
      {accounts && <button className="rounded border border-border px-3 py-1 text-xs" disabled={busy} onClick={toggle}>
        {active ? "Stop both paper tests" : accounts.standard.since ? "Resume both paper tests" : "Start both paper tests"}
      </button>}
    </div>
    {error && <p role="alert" className="text-red text-xs">{error}</p>}
    <p className="text-xs text-text-muted">Both accounts scan the same spot markets and start with equal balances on KuCoin, Bitget, Gate and HTX. Each test deducts fills from later quotes, includes fees and transfers, and allows 0.2% for currency conversion each way.</p>
    {accounts && <div className="grid gap-3 lg:grid-cols-2">{(["standard","conservative"] as const).map(key=>{
      const a=accounts[key], stats=a.comparison;
      return <div key={key} className="space-y-2 border border-border rounded p-3">
        <h4 className="text-sm font-semibold">{key==="standard"?"Standard":"Conservative"} · {a.enabled?"Running":"Stopped"}</h4>
        <p className="text-text-muted text-xs">{key==="standard"?"Full displayed size at each price.":"Half the displayed size and 0.25% extra cost per fill."}</p>
        {a.problem && <p className="text-red text-xs">{a.problem}</p>}
        {a.euro && <EuroSummary data={a.euro} count={a.open?.length??0}/>}
        {stats && <p className="text-xs text-text-muted">{stats.sweeps} scans · {stats.checked} routes checked · {stats.priced} with fee data · {stats.enough_depth} with enough depth</p>}
        {[...(a.open??[]),...(a.done??[]).slice(0,8)].map(t=>
          <button key={t.book} onClick={()=>onOpen(t.book)} className="block text-left text-xs hover:underline">
            {t.coin} · {market(t.a)} → {market(t.b)} · {autoState(t)} · {usd(t.profit)}
          </button>)}
      </div>
    })}</div>}
  </section>;
}
