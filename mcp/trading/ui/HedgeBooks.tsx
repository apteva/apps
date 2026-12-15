import { useEffect, useState } from "react";
import { RiskReport, type API, type Report } from "./PathReport";

type Summary = { book: string; mode: string; status: string; equity: number };
type State = Summary & {
  spec: {
    capital: number;
    groups: {
      name: string;
      legs: { kind: string; symbol: string; ratio: number }[];
    }[];
  };
  start: string;
  last: string;
  funding: number;
  price_pnl: number;
  fees: number;
  slippage: number;
  payment_count: number;
  max_drawdown_pct: number;
  rebalances: number;
  fills: number;
  rejections: number;
  free_cash: number;
  margin: number;
  maintenance: number;
  gross_notional: number;
  feed_error?: string;
  positions: Record<string, number>;
  marks: Record<string, number>;
  base_imbalance: Record<string, number>;
  score_bps: Record<string, number>;
};
type Snapshot = { state: State; report?: Report };
const field =
  "block mt-1 w-full text-sm bg-bg-input text-text border border-border rounded px-2 py-1.5";
const button =
  "px-3 py-1.5 rounded border border-border text-accent disabled:opacity-50";
const amount = (n: number) =>
  n.toLocaleString("en-US", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  });
const today = new Date();
const end = new Date(today.getTime() - 300000).toISOString().slice(0, 10);
const fields: [string, string, number][] = [
  ["capital", "Starting USDT", 10000],
  ["gross", "Gross fraction", 1],
  ["lookback_days", "Trailing days", 14],
  ["top", "Max groups", 1],
  ["min_bps", "Minimum carry (bp)", 0],
  ["band_bps", "Rebalance band (bp)", 500],
  ["fee_bps", "Fee per side (bp)", 6],
  ["slippage_bps", "Slippage per side (bp)", 4],
  ["initial_margin", "Initial margin", 0.2],
  ["maintenance_margin", "Maintenance", 0.08],
];
const simulation: [string, string, number][] = [
  ["paths", "Paths", 10000],
  ["block", "Block days", 14],
  ["horizon", "Horizon days", 365],
  ["seed", "Seed", 42],
  ["drawdown_pct", "Drawdown %", 10],
  ["floor_pct", "Ruin floor %", 50],
];
function Numbers({ rows }: { rows: typeof fields }) {
  return (
    <div className="grid gap-3 grid-cols-2 md:grid-cols-4">
      {rows.map(([name, label, n]) => (
        <label key={name}>
          {label}
          <input
            className={field}
            name={name}
            type="number"
            step="any"
            defaultValue={n}
            required
          />
        </label>
      ))}
    </div>
  );
}
function numbers(data: FormData, rows: typeof fields) {
  return Object.fromEntries(rows.map(([k]) => [k, Number(data.get(k))]));
}
export function HedgeBooks({
  api,
  research = false,
}: {
  api: API;
  research?: boolean;
}) {
  const [list, setList] = useState<Summary[]>([]);
  const [id, choose] = useState("");
  const [detail, show] = useState<Snapshot>();
  const [error, fail] = useState("");
  const [pending, wait] = useState(false);
  const [version, refresh] = useState(0);
  const [forward, setForward] = useState(false);
  const [custom, setCustom] = useState(false);
  const b = detail?.state;
  useEffect(() => {
    let ok = true;
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const rows =
          (await api<{ books: Summary[] }>("GET", "/hedge-books")).books || [];
        if (!ok) return;
        setList(rows);
        if (!id && rows.length) {
          choose(rows[0].book);
          return;
        }
        if (!id) return;
        const d = await api<Snapshot>("GET", "/hedge-books", { book: id });
        if (!ok) return;
        show(d);
        if (["queued", "active", "closing"].includes(d.state.status))
          timer = setTimeout(load, d.state.status === "queued" ? 5000 : 60000);
      } catch (e) {
        if (ok) fail(String(e));
      }
    }
    load();
    return () => {
      ok = false;
      clearTimeout(timer);
    };
  }, [id, api, version]);
  async function send(action: string, params: Record<string, unknown> = {}) {
    wait(true);
    fail("");
    try {
      await api("POST", "/hedge-books", undefined, {
        action,
        book: id,
        ...params,
      });
      if (params.book) {
        show(undefined);
        choose(String(params.book));
      }
      refresh((v) => v + 1);
    } catch (e) {
      fail(String(e));
    } finally {
      wait(false);
    }
  }
  return (
    <section className="space-y-4 text-xs text-text">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold">Paper hedges</h2>
          <p className="text-text-muted">
            Binance spot and USDT perpetuals · 4h observations · No broker
            access
          </p>
        </div>
        <button
          className={button}
          onClick={() => {
            fail("");
            refresh((v) => v + 1);
          }}
        >
          Refresh
        </button>
      </div>
      {research && (
        <details
          className="border border-border rounded p-3"
          open={!list.length}
        >
          <summary className="text-accent font-semibold">
            New multi-leg strategy
          </summary>
          <form
            className="space-y-3 mt-4"
            onSubmit={(e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              const spec: Record<string, unknown> = {
                ...numbers(d, fields),
                policy: d.get("policy"),
              };
              const args: Record<string, unknown> = {
                book: String(d.get("book")).trim(),
                spec,
              };
              if (!forward) {
                args.start = d.get("start");
                args.end = d.get("end");
              }
              if (custom) {
                try {
                  spec.groups = JSON.parse(String(d.get("groups")));
                } catch {
                  fail("Enter a JSON array of leg groups");
                  return;
                }
              } else
                args.symbols = String(d.get("symbols"))
                  .trim()
                  .split(/[,\s]+/);
              send(forward ? "start" : "backtest", args);
            }}
          >
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <label>
                Book name
                <input
                  className={field}
                  name="book"
                  required
                  placeholder="btc-carry-1"
                  maxLength={60}
                />
              </label>
              <label>
                Mode
                <select
                  className={field}
                  value={forward ? "forward" : "history"}
                  onChange={(e) => setForward(e.target.value === "forward")}
                >
                  <option value="history">Historical test</option>
                  <option value="forward">Forward paper only</option>
                </select>
              </label>
              <label>
                Signal
                <select className={field} name="policy">
                  <option value="funding">Rank trailing funding</option>
                  <option value="static">Hold fixed basket</option>
                </select>
              </label>
            </div>
            {!forward && (
              <div className="grid grid-cols-2 gap-3">
                <label>
                  Start UTC
                  <input
                    className={field}
                    type="date"
                    name="start"
                    defaultValue={String(today.getUTCFullYear() - 1) + "-01-01"}
                    required
                  />
                </label>
                <label>
                  End UTC (exclusive)
                  <input
                    className={field}
                    type="date"
                    name="end"
                    defaultValue={end}
                    max={end}
                    required
                  />
                </label>
              </div>
            )}
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={custom}
                onChange={(e) => setCustom(e.target.checked)}
              />
              Custom ratios and multipliers
            </label>
            {custom ? (
              <label className="block">
                Leg groups (JSON)
                <textarea
                  required
                  className={field + " font-mono"}
                  name="groups"
                  rows={5}
                  defaultValue={JSON.stringify(
                    [
                      {
                        name: "BTC",
                        step: 0.000001,
                        neutral: true,
                        legs: [
                          { symbol: "BTCUSDT", kind: "spot", ratio: 1 },
                          { symbol: "BTCUSDT", kind: "perp", ratio: -1 },
                        ],
                      },
                    ],
                    null,
                    2,
                  )}
                />
              </label>
            ) : (
              <label className="block">
                Matched long spot and short perpetual · one pair per symbol
                <input
                  className={field}
                  name="symbols"
                  defaultValue="BTCUSDT"
                  required
                />
              </label>
            )}
            <Numbers rows={fields} />
            <p className="text-text-muted">
              Daily targets fill at the next 4h close. Open slots stay in cash.
              Funding can reverse. Margin checks use sampled prices and can miss
              intrabar losses.
            </p>
            <button className={button} disabled={pending}>
              {forward ? "Start forward paper book" : "Queue backtest"}
            </button>
          </form>
        </details>
      )}
      {error && (
        <p role="alert" className="text-red-500">
          {error}
        </p>
      )}
      {!list.length ? (
        <p className="text-text-muted">
          Create a paper book in Strategies → Hedges.
        </p>
      ) : (
        <label className="block">
          Paper book
          <select
            className={field}
            value={id}
            onChange={(e) => {
              show(undefined);
              fail("");
              choose(e.target.value);
            }}
          >
            {list.map((x) => (
              <option key={x.book} value={x.book}>
                {x.book} · {x.mode} · {x.status}
              </option>
            ))}
          </select>
        </label>
      )}
      {b && b.book === id && (
        <>
          <div className="flex flex-wrap gap-3 items-center">
            <strong>{b.status}</strong>
            <span>
              {b.start.slice(0, 16).replace("T", " ")} UTC{" "}
              {b.last.startsWith("0001")
                ? "· awaiting observations"
                : " → " + b.last.slice(0, 16).replace("T", " ") + " UTC"}
            </span>
            {b.status === "failed" && (
              <button
                className={button}
                disabled={pending}
                onClick={() => send("retry")}
              >
                Retry download
              </button>
            )}
            {b.mode === "forward" &&
              ["active", "paused"].includes(b.status) && (
                <button
                  disabled={pending}
                  className={button}
                  onClick={() =>
                    send(b.status === "active" ? "pause" : "resume")
                  }
                >
                  {b.status === "active"
                    ? "Pause and flatten at next observation"
                    : "Resume paper"}
                </button>
              )}
          </div>
          {b.feed_error && (
            <p className="text-red-500" role="alert">
              {b.feed_error}
            </p>
          )}
          {b.status === "queued" && (
            <p>Waiting for historical market data and settlements…</p>
          )}
          {!b.last.startsWith("0001") && (
            <>
              <div className="grid grid-cols-2 md:grid-cols-4 gap-2">
                {Object.entries({
                  "Equity · USDT": amount(b.equity),
                  "Net return":
                    amount((b.equity / b.spec.capital - 1) * 100) + "%",
                  "Max drawdown": amount(b.max_drawdown_pct) + "%",
                  "Net funding": amount(b.funding),
                  "Price P&L": amount(b.price_pnl),
                  "Fees + slippage": amount(b.fees + b.slippage),
                  "Free cash": amount(b.free_cash),
                  "Initial / maintenance":
                    amount(b.margin) + " / " + amount(b.maintenance),
                }).map(([k, v]) => (
                  <div key={k} className="p-3 border border-border rounded">
                    <div className="text-text-muted">{k}</div>
                    <div className="text-sm font-semibold tabular-nums mt-1">
                      {v}
                    </div>
                  </div>
                ))}
              </div>
              <p>
                {b.payment_count} payments · {b.rebalances} basket fills ·{" "}
                {b.fills} leg fills · {b.rejections} rejected baskets
              </p>
              <div className="space-y-3">
                {b.spec.groups.map((g) => (
                  <div key={g.name} className="border-t border-border pt-2">
                    <strong>{g.name}</strong> · Trailing funding{" "}
                    {amount(b.score_bps?.[g.name] ?? 0)} bp{" "}
                    {b.base_imbalance?.[g.name] != null &&
                      " · Net base " + b.base_imbalance[g.name].toPrecision(4)}
                    {g.legs.map((l) => {
                      const key = l.kind + ":" + l.symbol;
                      return (
                        <div
                          key={key}
                          className="flex justify-between gap-2 mt-1 tabular-nums"
                        >
                          <span>{key}</span>
                          <span>
                            {+(b.positions[key] || 0).toPrecision(8)} units ·
                            mark {b.marks[key]}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                ))}
              </div>
            </>
          )}
          <details>
            <summary>Strategy settings</summary>
            <pre className="whitespace-pre-wrap break-all">
              {JSON.stringify(b.spec, null, 2)}
            </pre>
          </details>
          {research && b.status === "completed" && (
            <form
              className="space-y-3 border-t border-border pt-4"
              onSubmit={(e) => {
                e.preventDefault();
                send("simulate", {
                  config: {
                    method: "block",
                    ...numbers(new FormData(e.currentTarget), simulation),
                  },
                });
              }}
            >
              <h3 className="font-semibold text-sm">
                Monte Carlo · linked daily returns
              </h3>
              <Numbers rows={simulation} />
              <button className={button} disabled={pending}>
                {pending ? "Working…" : "Run simulation"}
              </button>
            </form>
          )}
          {detail.report && <RiskReport r={detail.report} />}
        </>
      )}
    </section>
  );
}
