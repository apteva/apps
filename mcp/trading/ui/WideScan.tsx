import { Fragment, useCallback, useEffect, useState } from "react";
import type { API } from "./PathReport";

type Cover = { enabled: boolean; interval_seconds: number; at?: string; coins?: number; markets?: number; tokens?: number; wallet_lists?: number; venues?: Record<string, { markets: number; error?: string }>; coin_errors?: Record<string, string> };
export type WideRow = {
  type: "gap" | "funding" | "carry"; coin: string; a: string; b: string; grade: "good" | "check" | "blocked"; reasons?: string[];
  gross_bps: number; fee_bps: number; spread_bps: number; moving_bps: number; net_bps: number; net_usd: number; size_usd: number; room_usd?: number;
  rate_now_bps?: number; rate_week_bps?: number; price_a: number; price_b: number; transfer?: string; network?: string; identity: string; local?: string[]; checked_at: string; since?: string; paper?: string[];
};
type Report = { at: string; opportunities: WideRow[]; counts: Record<string, number>; coverage: Cover };

export const VENUES: Record<string, string> = {
  binance: "Binance", bybit: "Bybit", okx: "OKX", hyperliquid: "Hyperliquid", kraken: "Kraken", coinbase: "Coinbase", bitflyer: "bitFlyer (Japan)", upbit: "Upbit (Korea)", "uniswap-base": "Uniswap on Base",
  aster: "Aster", kucoin: "KuCoin", gate: "Gate", mexc: "MEXC", bitget: "Bitget", htx: "HTX", bitstamp: "Bitstamp", bitfinex: "Bitfinex", cryptocom: "Crypto.com", coinone: "Coinone (Korea)", bitbank: "bitbank (Japan)", bitvavo: "Bitvavo",
  whitebit: "WhiteBIT", poloniex: "Poloniex", xt: "XT", bingx: "BingX", binanceus: "Binance.US", btcturk: "BtcTurk (Turkey)", bitso: "Bitso (Mexico)", luno: "Luno", phemex: "Phemex", dydx: "dYdX", lighter: "Lighter",
  "dex-ethereum": "Swap on Ethereum", "dex-bsc": "Swap on BNB Chain", "dex-solana": "Swap on Solana", "dex-base": "Swap on Base", "dex-arbitrum": "Swap on Arbitrum", "dex-polygon": "Swap on Polygon", "dex-avalanche": "Swap on Avalanche", "dex-optimism": "Swap on Optimism",
};
const TYPES = { gap: "Price gap", funding: "Funding", carry: "Hold and short" };
const pct = (bps: number | undefined, sign = false) => `${sign && (bps ?? 0) > 0 ? "+" : ""}${((bps ?? 0) / 100).toFixed(2)}%`;
const money = (n: number, d = 2) => `${n < 0 ? "-" : ""}$${Math.abs(n).toLocaleString("en-US", { minimumFractionDigits: d, maximumFractionDigits: d })}`;
const price = (n: number) => `$${n >= 1 ? n.toLocaleString("en-US", { maximumFractionDigits: 4 }) : n.toPrecision(4)}`;
const place = (key: string) => { const [venue, kind, pair] = key.split(":"); return `${VENUES[venue] || venue}${kind === "perp" ? " perpetual" : ""} (${pair.split("-").pop()})`; };
export function lasted(since: string | undefined, now: number) {
  if (!since) return "";
  const m = Math.max(0, Math.round((now - new Date(since).getTime()) / 60000));
  return m < 2 ? "just now" : m < 120 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
}
const input = "text-sm px-2 py-1.5 bg-bg-input border border-border rounded text-text";
const button = "text-xs px-3 py-1.5 rounded border border-border text-text hover:bg-bg-hover disabled:opacity-50";
const primary = "text-xs px-3 py-1.5 rounded bg-accent text-bg font-medium disabled:opacity-50";

// Every coin on every exchange. Trading shows what is being followed;
// Strategies adds what it found.
export function WideScan({ api, path, research, onPaper }: { api: API; path: string; research: boolean; onPaper?: (a: string, b: string, days: number) => void }) {
  const [report, setReport] = useState<Report | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [usd, setUsd] = useState("1000");
  const [days, setDays] = useState("7");
  const [grade, setGrade] = useState<WideRow["grade"]>("good");
  const [type, setType] = useState("");
  const [find, setFind] = useState("");
  const [local, setLocal] = useState(true);
  const [open, setOpen] = useState("");

  const load = useCallback(async () => {
    try {
      if (research) setReport(await api<Report>("GET", path, { action: "opportunities", notional_usd: String(Number(usd) || 1000), horizon_hours: String((Number(days) || 7) * 24) }));
      else setReport({ at: "", opportunities: [], counts: {}, coverage: await api<Cover>("GET", path, { action: "coverage" }) });
      setError("");
    } catch (e) { setError((e as Error).message); }
  }, [api, path, research, usd, days]);
  useEffect(() => { const first = setTimeout(load, 250); const t = setInterval(load, 20000); return () => { clearTimeout(first); clearInterval(t); }; }, [load]);

  const c = report?.coverage;
  const toggle = async () => {
    setBusy(true);
    try { await api("POST", path, undefined, { action: c?.enabled ? "wide_stop" : "wide_start" }); await load(); }
    catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  };
  const venues = Object.entries(c?.venues || {}).sort((a, b) => a[0].localeCompare(b[0]));
  const failing = venues.filter(([, v]) => v.error);
  const rows = (report?.opportunities || []).filter((r) => (!type || r.type === type) && (local || !r.local?.length) && r.coin.includes(find.trim().toUpperCase()));
  const shown = rows.filter((r) => r.grade === grade);
  const now = Date.now();
  const tabs: [WideRow["grade"], string][] = [["good", "Passed every check"], ["check", "Needs a look"], ["blocked", "Blocked"]];
  const help = { good: "Profitable after all known costs, with real order books read in the last few minutes.", check: "Profitable on paper, but something is risky or cannot be confirmed. Open a row to see what.", blocked: "Looks profitable but cannot be done now. This is usually why the difference exists." }[grade];

  return (
    <section className="border border-border rounded p-3 space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex-1">
          <h3 className="text-sm font-semibold m-0">Every coin, every exchange</h3>
          <p className="text-xs text-text-muted m-0 mt-1">{!c ? "Loading." : !c.enabled ? "Off. Turn it on to find and follow every market automatically." : !c.at ? "Taking the first reading. This takes about a minute." : `Following ${(c.coins || 0).toLocaleString("en-US")} coins in ${(c.markets || 0).toLocaleString("en-US")} markets on ${new Set(venues.map(([k]) => k.split(" ")[0]).filter((k) => k !== "on")).size} exchanges and 8 blockchains. Last reading ${new Date(c.at).toLocaleTimeString()}.`}</p>
        </div>
        <button className={c?.enabled ? button : primary} disabled={busy || !c} onClick={toggle}>{c?.enabled ? "Stop following" : "Follow every market"}</button>
      </div>
      {error && <div role="alert" className="text-xs text-red">{error}</div>}

      {research && c?.enabled && c.at && <>
        <div className="flex flex-wrap items-end gap-3">
          <div className="flex rounded border border-border overflow-hidden" role="group" aria-label="Result">
            {tabs.map(([k, name]) => <button key={k} aria-pressed={grade === k} className={`text-xs px-3 py-1.5 ${grade === k ? "bg-accent text-bg font-medium" : "text-text hover:bg-bg-hover"}`} onClick={() => setGrade(k)}>{name} ({rows.filter((r) => r.grade === k).length})</button>)}
          </div>
          <label className="block"><span className="block text-xs text-text-dim mb-1">Type</span><select className={input} value={type} onChange={(e) => setType(e.target.value)}><option value="">All types</option>{Object.entries(TYPES).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select></label>
          <label className="block"><span className="block text-xs text-text-dim mb-1">Coin</span><input className={`${input} w-24`} value={find} onChange={(e) => setFind(e.target.value)} placeholder="Any" /></label>
          <label className="block"><span className="block text-xs text-text-dim mb-1">Trade size ($)</span><input className={`${input} w-24`} type="number" min="50" value={usd} onChange={(e) => setUsd(e.target.value)} /></label>
          <label className="block"><span className="block text-xs text-text-dim mb-1">Days held</span><input className={`${input} w-20`} type="number" min="1" max="90" value={days} onChange={(e) => setDays(e.target.value)} /></label>
          <label className="flex items-center gap-2 text-xs text-text py-1.5"><input type="checkbox" checked={!local} onChange={(e) => setLocal(!e.target.checked)} />Hide exchanges that need a local account</label>
        </div>
        <p className="text-xs text-text-muted m-0">{help}</p>
        {shown.length === 0 ? <p className="text-sm text-text-muted m-0">Nothing here right now.</p> : (
          <div className="overflow-x-auto"><table className="w-full text-xs">
            <thead className="text-text-dim text-left"><tr><th className="py-1 pr-3 font-medium">Coin</th><th className="pr-3 font-medium">Buy or go long</th><th className="pr-3 font-medium">Sell or go short</th><th className="pr-3 font-medium">Type</th><th className="pr-3 font-medium text-right">Before costs</th><th className="pr-3 font-medium text-right">Costs</th><th className="pr-3 font-medium text-right">Left over</th><th className="pr-3 font-medium text-right">Per trade</th><th className="font-medium">Lasting</th></tr></thead>
            <tbody>{shown.slice(0, 100).map((r) => { const id = r.type + r.a + r.b, on = open === id; return (
              <Fragment key={id}>
                <tr className="border-t border-border"><td className="py-1.5 pr-3"><button className="text-accent hover:underline font-medium" aria-expanded={on} onClick={() => setOpen(on ? "" : id)}>{r.coin}</button></td><td className="pr-3">{place(r.a)}</td><td className="pr-3">{place(r.b)}</td><td className="pr-3">{TYPES[r.type]}</td><td className="pr-3 text-right tabular-nums">{pct(r.gross_bps)}</td><td className="pr-3 text-right tabular-nums">{pct(r.gross_bps - r.net_bps)}</td><td className={`pr-3 text-right tabular-nums font-medium ${r.grade === "blocked" ? "text-text-muted" : "text-green"}`}>{pct(r.net_bps, true)}</td><td className="pr-3 text-right tabular-nums">{money(r.net_usd)}{r.size_usd < Number(usd) * 0.95 && <span className="block text-text-dim">on {money(r.size_usd, 0)} only</span>}</td><td className="text-text-dim">{lasted(r.since, now)}</td></tr>
                {on && <tr><td /><td colSpan={8} className="pb-3 text-text-muted"><div className="space-y-1">
                  {(r.reasons || []).map((x) => <div key={x} className="text-text">{x}.</div>)}
                  <div>Fees {pct(r.fee_bps)}. Spread and depth {pct(r.spread_bps)}. {r.type === "gap" ? "Withdrawal, conversion and network" : "Network"} {pct(r.moving_bps)}. Prices {price(r.price_a)} and {price(r.price_b)}.</div>
                  {r.type === "gap" ? <div>{r.identity === "same" ? "Same contract on both sides, confirmed." : "Matched by name and price."} {r.transfer === "open" ? `Transfers are open${r.network && r.network !== "*" ? ` on ${r.network}` : ""}.` : ""} Up to {money(r.room_usd || 0, 0)} can be traded before the gain is gone.</div>
                    : <div>{r.type === "carry" ? "Buy the coin and short the perpetual." : "Long one perpetual and short the other."} Over {days} days: {pct(r.rate_now_bps, true)} at today's rates{r.rate_week_bps === undefined ? ", last week unknown" : `, ${pct(r.rate_week_bps, true)} at last week's average`}. The lower one is used.</div>}
                  {!!r.local?.length && <div>Needs an account in {r.local.join(" and ")}.</div>}
                  <div>Checked {new Date(r.checked_at).toLocaleTimeString()}.</div>
                  {r.paper && onPaper && <button className={button} onClick={() => onPaper(r.paper![0], r.paper![1], Number(days) || 7)}>Set up a paper test</button>}
                </div></td></tr>}
              </Fragment>
            ); })}</tbody>
          </table></div>
        )}
        {!!report?.counts.mismatched && <p className="text-xs text-text-dim m-0">Left out {report.counts.mismatched} large gaps between coins that only share a name.</p>}
      </>}

      {c?.enabled && venues.length > 0 && <details className="text-xs text-text-muted">
        <summary className="cursor-pointer">{failing.length ? `${failing.length} exchange lists failed in the last reading` : "All exchanges answered in the last reading"}</summary>
        <div className="grid grid-cols-2 md:grid-cols-4 gap-x-4 gap-y-1 mt-2">{venues.map(([k, v]) => { const [n, kind] = k.split(" "); return <div key={k} className={v.error ? "text-red" : ""} title={v.error}>{n === "on" ? "On blockchains" : `${VENUES[n] || n}${kind === "perp" ? " perpetuals" : ""}`}: {v.error ? "failed" : v.markets.toLocaleString("en-US")}</div>; })}</div>
        <p className="m-0 mt-2">{(c.tokens || 0).toLocaleString("en-US")} token contracts are followed on blockchains. {c.wallet_lists || 0} exchanges publish whether coins can be moved.</p>
      </details>}
    </section>
  );
}
