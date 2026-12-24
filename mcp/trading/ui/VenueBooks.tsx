import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import type { API } from "./PathReport";
import { VENUES, WideScan } from "./WideScan";
import { AutoTrader } from "./AutoTrader";

type Summary = { book: string; mode: string; status: string; policy: string; capital: number; equity: number; profit: number; trades: number; open: number; last: string; error?: string; halt?: string };
type Snap = { b: [number, number][]; a: [number, number][]; r?: number; h?: number; g?: number; t: string };
type Frame = { at: string; s: Record<string, Snap>; fx: Record<string, { v: number; t: string }> };
type Status = { recording: boolean; config: { markets: string[] | null; interval_seconds: number; retain_days: number }; last: { errors?: Record<string, string>; markets?: number }; last_at: number; observations: number; from: number; to: number };
type Opportunity = { route: string; a: string; b: string; policy: string; dir: number; gross_bps: number; fee_bps: number; spread_and_depth_bps: number; network_bps: number; net_bps: number; notional_usd: number };
type Book = Summary & {
  start: string; max_drawdown_pct: number; frames: number;
  spec: { policy: string; notional_usd: number; routes: { name: string; a: string; b: string }[]; leg_failure_pct?: number };
  balances: Record<string, Record<string, number>>;
  positions: Record<string, { qty: number; avg: number }>;
  holds: Record<string, { dir: number; qty: number; opened: string }>;
  in_transit: { from: string; to: string; to_currency: string; arrives: number; due: string }[];
  stats: { funding: number; fees: number; slippage: number; gas: number; transfer_fees: number; penalties: number; fills: number; failed_legs: number; repairs: number; trades: number; transfers: number; liquidations: number };
};
type Event = { at: string; kind: string; route?: string; market?: string; detail?: Record<string, unknown> };

const parse = (key: string) => { const [venue, kind, pair] = key.split(":"); const [base, quote] = pair.split("-"); return { venue, kind, base, quote }; };
const label = (key: string) => { const m = parse(key); return `${VENUES[m.venue] || m.venue} ${m.base}/${m.quote}${m.kind === "perp" ? " perpetual" : ""}`; };
const num = (n: number | undefined, d = 2) => (n ?? 0).toLocaleString("en-US", { minimumFractionDigits: d, maximumFractionDigits: d });
const usd = (n: number | undefined) => `${(n ?? 0) < 0 ? "-" : ""}$${num(Math.abs(n ?? 0))}`;
const tone = (n: number) => (n > 0 ? "text-green" : n < 0 ? "text-red" : "text-text");
const when = (s?: string) => (!s || s.startsWith("0001") ? "not yet" : new Date(s).toLocaleString());
const day = (offset: number) => new Date(Date.now() + offset * 86400000).toISOString().slice(0, 10);
// What is left of the profit once funding and every cost are taken out.
export const priceResult = (s: any) => s.profit - s.stats.funding + s.stats.fees + s.stats.slippage + s.stats.gas + s.stats.transfer_fees + (s.stats.penalties || 0);
export function reading(s: any) {
  if (s.status === "completed" && !s.stats.fills) return "No trade was made: the difference never covered the costs you set.";
  if (s.spec?.policy !== "gap" && s.stats.repairs && Math.abs(priceResult(s)) > Math.abs(s.stats.funding)) return "Most of this result came from price moves while one leg was missing. That is chance, not funding income, and could as easily have been a loss.";
  return "";
}
const kinds: Record<string, string> = { gap: "Price", funding: "Funding", carry: "Buy and short", move: "Buy, move, sell" };
const policyOf = (a: string, b: string) => (parse(a).kind === "perp" ? "funding" : parse(b).kind === "perp" ? "carry" : "gap");
const words: Record<string, string> = { started: "Started", ordered: "Order placed", fill: "Filled", opened: "Position opened", closed: "Position closed", captured: "Gap captured", not_filled: "Not filled", leg_failed: "Leg failed", legs_mismatched: "One leg missing", repaired: "Exposure closed", funding: "Funding", transfer_sent: "Transfer sent", transfer_arrived: "Transfer arrived", liquidated: "Liquidated", halted: "Halted" };
const input = "w-full text-sm px-2 py-1.5 bg-bg-input border border-border rounded text-text";
const button = "text-xs px-3 py-1.5 rounded border border-border text-text hover:bg-bg-hover disabled:opacity-50";
const primary = "text-xs px-3 py-1.5 rounded bg-accent text-bg font-medium disabled:opacity-50";

function Field({ name, children }: { name: string; children: React.ReactNode }) {
  return <label className="block"><span className="block text-xs text-text-dim mb-1">{name}</span>{children}</label>;
}
function Figure({ name, value, className = "text-text" }: { name: string; value: string; className?: string }) {
  return <div className="p-2 rounded bg-bg-input border border-border"><div className="text-xs text-text-dim">{name}</div><div className={`text-sm font-medium tabular-nums ${className}`}>{value}</div></div>;
}

function Equity({ points, capital }: { points: [number, number][]; capital: number }) {
  if (points.length < 2) return null;
  const ys = points.map((p) => p[1]).concat(capital);
  const lo = Math.min(...ys), hi = Math.max(...ys), span = hi - lo || 1;
  const x0 = points[0][0], xs = points[points.length - 1][0] - x0 || 1;
  const y = (v: number) => 92 - ((v - lo) / span) * 84;
  const path = points.map((p, i) => `${i ? "L" : "M"}${(((p[0] - x0) / xs) * 600).toFixed(1)},${y(p[1]).toFixed(1)}`).join("");
  return (
    <figure className="m-0">
      <svg viewBox="0 0 600 100" preserveAspectRatio="none" className="w-full h-24" role="img" aria-label={`Value from ${usd(points[0][1])} to ${usd(points[points.length - 1][1])}`}>
        <line x1="0" x2="600" y1={y(capital)} y2={y(capital)} stroke="currentColor" strokeOpacity="0.3" strokeDasharray="4 4" vectorEffect="non-scaling-stroke" />
        <path d={path} fill="none" stroke="currentColor" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
      </svg>
      <figcaption className="flex justify-between text-xs text-text-dim"><span>{new Date(points[0][0] * 1000).toLocaleDateString()}</span><span>Dashed line: starting value</span><span>{new Date(points[points.length - 1][0] * 1000).toLocaleDateString()}</span></figcaption>
    </figure>
  );
}

// buildSpec turns the short form into a complete paper book.
export function buildSpec(form: { a: string; b: string; capital: number; notional: number; entry: number; fail: number; days?: number }, frame: Frame | null) {
  const x = parse(form.a), y = parse(form.b);
  const spec: Record<string, unknown> = {
    policy: policyOf(form.a, form.b),
    routes: [{ name: `${x.base}-${x.venue}-${y.venue}`, a: form.a, b: form.b }],
    notional_usd: form.notional, entry_bps: form.entry, leg_failure_pct: form.fail,
    latency_ms: 500, leg_delay_ms: 500, max_quote_age_ms: 15000,
  };
  if (spec.policy !== "gap") {
    const accounts: { venue: string; currency: string; amount: number }[] = [];
    for (const m of [x, y]) {
      const same = accounts.find((o) => o.venue === m.venue && o.currency === m.quote);
      if (same) same.amount += form.capital; else accounts.push({ venue: m.venue, currency: m.quote, amount: form.capital });
    }
    return { ...spec, horizon_hours: (form.days || 3) * 24, accounts };
  }
  const rate = (c: string) => (c === "USD" ? 1 : frame?.fx[c]?.v || 0);
  const accounts: { venue: string; currency: string; amount: number }[] = [];
  for (const [key, m] of [[form.a, x], [form.b, y]] as const) {
    const snap = frame?.s[key], fx = rate(m.quote);
    if (!snap || !fx) throw new Error(`No current price for ${label(key)}. Check the recorder first.`);
    const price = ((snap.b[0][0] + snap.a[0][0]) / 2) * fx;
    accounts.push({ venue: m.venue, currency: m.quote, amount: Number((form.capital / 2 / fx).toPrecision(8)) }, { venue: m.venue, currency: m.base, amount: Number((form.capital / 2 / price).toPrecision(8)) });
  }
  const coinFee = x.base === "BTC" ? 0.0002 : 0.002;
  const cash = (from: typeof x, to: typeof x) => ({ from: from.venue, to: to.venue, currency: from.quote, to_currency: to.quote, fee_bps: from.quote === to.quote ? 0 : 10, fee_flat: Number((5 / rate(from.quote)).toPrecision(4)), minutes: [from.quote, to.quote].some((q) => ["JPY", "KRW", "TRY", "MXN", "BRL", "ZAR"].includes(q)) ? 1440 : 60 });
  const coin = (from: typeof x, to: typeof x) => ({ from: from.venue, to: to.venue, currency: x.base, fee_flat: coinFee, minutes: 60 });
  return { ...spec, accounts, lanes: [coin(x, y), coin(y, x), cash(x, y), cash(y, x)] };
}

export function VenueBooks({ api, research = false }: { api: API; research?: boolean }) {
  const path = research ? "/arbitrage" : "/venue-books";
  const [status, setStatus] = useState<Status | null>(null);
  const [frame, setFrame] = useState<Frame | null>(null);
  const [scan, setScan] = useState<Opportunity[]>([]);
  const [books, setBooks] = useState<Summary[]>([]);
  const [open, setOpen] = useState("");
  const [detail, setDetail] = useState<{ state: Book; points: [number, number][]; events: Event[] } | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [days, setDays] = useState(3);
  const [mode, setMode] = useState("backtest");
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const wanted = useRef("");
  const form = useRef<HTMLFormElement>(null);

  const get = useCallback(<T,>(params: Record<string, string>) => api<T>("GET", path, params), [api, path]);
  const load = useCallback(async () => {
    try {
      const [s, l, f, o] = await Promise.all([
        get<Status>({ action: "status" }), get<{ books: Summary[] }>({ action: "list" }), get<{ frame: Frame | null }>({ action: "latest" }),
        research ? get<{ opportunities: Opportunity[] }>({ action: "scan" }) : Promise.resolve({ opportunities: [] }),
      ]);
      setStatus(s); setBooks(l.books || []); setFrame(f.frame || null); setScan(o.opportunities || []);
      if (wanted.current) {
        const book = wanted.current;
        const [d, e, v] = await Promise.all([get<{ state: Book }>({ action: "get", book }), get<{ points: [number, number][] }>({ action: "equity", book }), get<{ events: Event[] }>({ action: "events", book })]);
        if (wanted.current === book) setDetail({ state: d.state, points: e.points || [], events: v.events || [] });
      }
      setError("");
    } catch (e) { setError((e as Error).message); }
  }, [get, research]);
  useEffect(() => { load(); const t = setInterval(load, 15000); return () => clearInterval(t); }, [load]);

  const send = async (body: Record<string, unknown>) => {
    setBusy(true);
    try { await api("POST", path, undefined, body); await load(); return true; }
    catch (e) { setError((e as Error).message); return false; }
    finally { setBusy(false); }
  };
  const show = (book: string) => { wanted.current = book; setOpen(book); setDetail(null); if (book) load(); };

  const markets = useMemo(() => status?.config.markets || [], [status]);
  const partners = useMemo(() => { if (!a) return []; const m = parse(a); return markets.filter((k) => { const o = parse(k); return k !== a && o.base === m.base && (m.kind !== "perp" || o.kind === "perp"); }).sort((p, q) => Number(parse(p).kind === "perp" && m.kind !== "perp") - Number(parse(q).kind === "perp" && m.kind !== "perp")); }, [a, markets]);
  useEffect(() => { if (!a && markets.length) setA(markets.find((k) => parse(k).kind === "perp") || markets[0]); }, [a, markets]);
  useEffect(() => { if (partners.length && !partners.includes(b)) setB(partners[0]); }, [partners, b]);
  const policy = a && b ? policyOf(a, b) : "funding", spot = policy === "gap";
  useEffect(() => { if (spot && mode === "backtest") setMode("start"); }, [spot, mode]);

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const d = new FormData(e.currentTarget);
    const v = (k: string) => Number(d.get(k));
    const book = String(d.get("book") || "").trim();
    try {
      const spec = buildSpec({ a, b, capital: v("capital"), notional: v("notional"), entry: v("entry"), fail: v("fail"), days }, frame);
      const range = mode === "backtest" ? { start: String(d.get("start")), end: String(d.get("end")) } : mode === "replay" && status ? { start: new Date(status.from * 1000).toISOString(), end: new Date(status.to * 1000).toISOString() } : {};
      if (await send({ action: mode, book, spec, ...range })) show(book);
    } catch (x) { setError((x as Error).message); }
  };

  // Paper needs recorded prices, so follow both markets first.
  const paper = async (x: string, y: string, held: number) => {
    const missing = [x, y].filter((k) => !markets.includes(k));
    if (missing.length && !(await send({ action: "record", config: { interval_seconds: status?.config.interval_seconds || 30, retain_days: status?.config.retain_days || 30, markets: [...markets, ...missing] } }))) return;
    setA(x); setB(y); setDays(held); setMode("start");
    setTimeout(() => form.current?.scrollIntoView({ behavior: "smooth", block: "center" }), 50);
  };

  const problems = Object.entries(status?.last?.errors || {});
  const s = detail?.state;
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="flex-1">
          <h2 className="text-base font-semibold m-0">Arbitrage between venues</h2>
          <p className="text-xs text-text-muted m-0 mt-1">Paper only. Real public prices, simulated accounts. Nothing here can place a real order.</p>
        </div>
        <span className="text-xs text-text-muted">{status?.recording ? `Recording ${status.last?.markets ?? 0} of ${markets.length} markets every ${status.config.interval_seconds}s, ${num(status.observations, 0)} saved` : "Recording is off"}</span>
        <button className={status?.recording ? button : primary} disabled={busy || !status} onClick={() => send(status?.recording ? { action: "stop_recording" } : { action: "record", ...(markets.length ? { config: status!.config } : {}) })}>{status?.recording ? "Stop recording" : "Start recording"}</button>
      </div>
      {error && <div role="alert" className="text-xs text-red border border-border rounded p-2">{error}</div>}
      {problems.length > 0 && <div className="text-xs text-text-muted border border-border rounded p-2">Missing from the last reading: {problems.map(([k, v]) => `${k.includes(":") ? label(k) : `${k} rate`} (${v})`).join("; ")}</div>}

      <WideScan api={api} path={path} research={research} onPaper={research ? paper : undefined} />
      {research && <AutoTrader api={api} path={path} onOpen={show} />}

      {research && scan.length > 0 && (
        <section>
          <h3 className="text-sm font-semibold m-0 mb-1">Your recorded markets</h3>
          <p className="text-xs text-text-muted m-0 mb-2">For a $1,000 trade, in basis points (100 = 1%). Funding assumes today's rate lasts three days.</p>
          <div className="overflow-x-auto"><table className="w-full text-xs">
            <thead className="text-text-dim text-left"><tr><th className="py-1 pr-3 font-medium">Buy</th><th className="pr-3 font-medium">Sell</th><th className="pr-3 font-medium">Type</th><th className="pr-3 font-medium text-right">Difference</th><th className="pr-3 font-medium text-right">Costs</th><th className="font-medium text-right">Left over</th></tr></thead>
            <tbody>{scan.slice(0, 12).map((o) => (
              <tr key={o.policy + o.a + o.b} className="border-t border-border"><td className="py-1.5 pr-3">{label(o.dir > 0 ? o.a : o.b)}</td><td className="pr-3">{label(o.dir > 0 ? o.b : o.a)}</td><td className="pr-3">{kinds[o.policy] || o.policy}</td><td className="pr-3 text-right tabular-nums">{num(o.gross_bps, 1)}</td><td className="pr-3 text-right tabular-nums">{num(o.gross_bps - o.net_bps, 1)}</td><td className={`text-right tabular-nums font-medium ${tone(o.net_bps)}`}>{num(o.net_bps, 1)}</td></tr>
            ))}</tbody>
          </table></div>
        </section>
      )}

      {!research && frame && (
        <section>
          <h3 className="text-sm font-semibold m-0 mb-2">Latest prices</h3>
          <div className="overflow-x-auto"><table className="w-full text-xs">
            <thead className="text-text-dim text-left"><tr><th className="py-1 pr-3 font-medium">Market</th><th className="pr-3 font-medium text-right">Bid</th><th className="pr-3 font-medium text-right">Ask</th><th className="pr-3 font-medium text-right">In USD</th><th className="font-medium text-right">Funding per day</th></tr></thead>
            <tbody>{Object.keys(frame.s).sort().map((k) => { const q = frame.s[k], fx = parse(k).quote === "USD" ? 1 : frame.fx[parse(k).quote]?.v; return (
              <tr key={k} className="border-t border-border"><td className="py-1.5 pr-3">{label(k)}</td><td className="pr-3 text-right tabular-nums">{num(q.b[0][0])}</td><td className="pr-3 text-right tabular-nums">{num(q.a[0][0])}</td><td className="pr-3 text-right tabular-nums">{fx ? usd(((q.b[0][0] + q.a[0][0]) / 2) * fx) : "no rate"}</td><td className="text-right tabular-nums">{q.h ? `${num(((q.r || 0) / q.h) * 2400, 4)}%` : ""}</td></tr>
            ); })}</tbody>
          </table></div>
        </section>
      )}

      {research && markets.length > 1 && (
        <form ref={form} onSubmit={submit} className="border border-border rounded p-3 space-y-3">
          <h3 className="text-sm font-semibold m-0">Test a pair</h3>
          <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
            <Field name={policy === "carry" ? "Coin to buy" : "First market"}><select className={input} name="a" value={a} onChange={(e) => setA(e.target.value)}>{markets.map((k) => <option key={k} value={k}>{label(k)}</option>)}</select></Field>
            <Field name={policy === "carry" ? "Perpetual to short" : "Second market"}><select className={input} name="b" value={b} onChange={(e) => setB(e.target.value)}>{partners.map((k) => <option key={k} value={k}>{label(k)}</option>)}</select></Field>
            <Field name="Test type"><select className={input} name="mode" value={mode} onChange={(e) => setMode(e.target.value)}>{!spot && <option value="backtest">Past funding</option>}<option value="replay">Replay recorded prices</option><option value="start">Live paper</option></select></Field>
            <Field name="Name"><input className={input} name="book" required pattern="[A-Za-z0-9_.\-]{1,60}" placeholder="btc-funding-1" /></Field>
            <Field name="Paper money per venue ($)"><input className={input} name="capital" type="number" min="100" step="any" defaultValue="5000" /></Field>
            <Field name="Trade size ($)"><input className={input} name="notional" type="number" min="10" step="any" defaultValue="1000" /></Field>
            <Field name="Minimum left after costs (bps)"><input className={input} name="entry" type="number" step="any" defaultValue="5" /></Field>
            {!spot && <Field name="Expected days held"><input className={input} name="days" type="number" min="1" max="90" value={days} onChange={(e) => setDays(Number(e.target.value))} /></Field>}
            <Field name="Simulated failed orders (%)"><input className={input} name="fail" type="number" min="0" max="90" step="any" defaultValue="5" /></Field>
            {mode === "backtest" && <><Field name="From"><input className={input} name="start" type="date" defaultValue={day(-60)} /></Field><Field name="Until"><input className={input} name="end" type="date" defaultValue={day(-1)} /></Field></>}
          </div>
          <div className="flex items-center gap-3"><button className={primary} disabled={busy || !b}>{mode === "start" ? "Start paper run" : "Run test"}</button><span className="text-xs text-text-muted">{spot ? "Each venue starts half in cash and half in coins. Moving either between venues costs fees and time." : `${policy === "carry" ? "Buys the coin and shorts the same amount of its perpetual. The coins do not count as margin for the short." : "Each venue has its own margin. A gain on one cannot save a loss on the other."}${mode === "start" ? " A live test watches funding for 6 hours before its first trade." : ""}`}</span></div>
        </form>
      )}

      <section>
        <h3 className="text-sm font-semibold m-0 mb-2">Books</h3>
        {books.length === 0 ? <p className="text-xs text-text-muted m-0">{research ? "No tests yet." : "None yet. Create one in the Strategies app."}</p> : (
          <div className="overflow-x-auto"><table className="w-full text-xs">
            <thead className="text-text-dim text-left"><tr><th className="py-1 pr-3 font-medium">Name</th><th className="pr-3 font-medium">Type</th><th className="pr-3 font-medium">State</th><th className="pr-3 font-medium text-right">Trades</th><th className="font-medium text-right">Profit</th></tr></thead>
            <tbody>{books.map((r) => (
              <tr key={r.book} className="border-t border-border"><td className="py-1.5 pr-3"><button className="text-accent hover:underline" onClick={() => show(open === r.book ? "" : r.book)}>{r.book}</button></td><td className="pr-3">{kinds[r.policy] || r.policy}, {r.mode === "forward" ? "live paper" : r.mode === "history" ? "past data" : "replay"}</td><td className="pr-3">{r.halt || r.error || r.status}</td><td className="pr-3 text-right tabular-nums">{r.trades}</td><td className={`text-right tabular-nums ${tone(r.profit)}`}>{usd(r.profit)}</td></tr>
            ))}</tbody>
          </table></div>
        )}
      </section>

      {open && s && (
        <section className="border border-border rounded p-3 space-y-3">
          <div className="flex items-center gap-3"><h3 className="text-sm font-semibold m-0 flex-1">{s.book}</h3>
            {s.mode === "forward" && s.status === "active" && <button className={button} disabled={busy} onClick={() => send({ action: "pause", book: s.book })}>Close positions and pause</button>}
            {s.mode === "forward" && s.status === "paused" && !s.halt && <button className={button} disabled={busy} onClick={() => send({ action: "resume", book: s.book })}>Resume</button>}
          </div>
          <p className="text-xs text-text-muted m-0">{s.spec.routes.map((r) => `${label(r.a)} against ${label(r.b)}`).join("; ")}. Last reading {when(s.last)}.</p>
          <div className="grid grid-cols-2 md:grid-cols-4 gap-2">
            <Figure name="Profit" value={usd(s.profit)} className={tone(s.profit)} /><Figure name="Starting value" value={usd(s.capital)} /><Figure name="Largest fall" value={`${num(s.max_drawdown_pct)}%`} /><Figure name="Trades" value={num(s.stats.trades, 0)} />
            <Figure name="Net funding" value={usd(s.stats.funding)} className={tone(s.stats.funding)} /><Figure name="Trading fees" value={usd(-s.stats.fees)} /><Figure name="Spread and depth" value={usd(-s.stats.slippage)} /><Figure name="Network and transfers" value={usd(-s.stats.gas - s.stats.transfer_fees)} />
            <Figure name="Price differences and moves" value={usd(priceResult(s))} className={tone(priceResult(s))} />
            <Figure name="Failed orders" value={num(s.stats.failed_legs, 0)} /><Figure name="Exposures repaired" value={num(s.stats.repairs, 0)} /><Figure name="Transfers" value={num(s.stats.transfers, 0)} /><Figure name="Liquidations" value={num(s.stats.liquidations, 0)} className={s.stats.liquidations ? "text-red" : "text-text"} />
          </div>
          {reading(s) && <p className="text-sm text-text m-0">{reading(s)}</p>}
          <Equity points={detail!.points} capital={s.capital} />
          <div className="grid md:grid-cols-2 gap-4 text-xs">
            <div><h4 className="text-xs font-semibold m-0 mb-1">Balances</h4>{Object.keys(s.balances).sort().map((v) => <div key={v} className="flex justify-between gap-3 border-t border-border py-1"><span>{VENUES[v] || v}</span><span className="tabular-nums text-right">{Object.keys(s.balances[v]).sort().map((c) => `${num(s.balances[v][c], ["BTC", "ETH"].includes(c) ? 4 : 2)} ${c}`).join(", ")}</span></div>)}
              {Object.entries(s.positions).filter(([, p]) => p.qty !== 0).map(([k, p]) => <div key={k} className="flex justify-between gap-3 border-t border-border py-1"><span>{label(k)}</span><span className="tabular-nums">{p.qty > 0 ? "Long" : "Short"} {num(Math.abs(p.qty), 4)}</span></div>)}
              {(s.in_transit || []).map((t, i) => <div key={i} className="flex justify-between gap-3 border-t border-border py-1"><span>On the way to {VENUES[t.to] || t.to}</span><span className="tabular-nums">{num(t.arrives, 4)} {t.to_currency}, {when(t.due)}</span></div>)}
            </div>
            <div><h4 className="text-xs font-semibold m-0 mb-1">Recent activity</h4>{detail!.events.length === 0 && <span className="text-text-muted">Nothing yet.</span>}{detail!.events.slice(0, 15).map((e, i) => <div key={i} className="flex justify-between gap-3 border-t border-border py-1"><span>{words[e.kind] || e.kind}{e.market ? `, ${label(e.market)}` : ""}</span><span className="text-text-dim">{when(e.at)}</span></div>)}</div>
          </div>
        </section>
      )}
    </div>
  );
}
