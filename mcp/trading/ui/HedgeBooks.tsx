import { useEffect, useState } from "react";
import { RiskReport, type API, type Report } from "./PathReport";

type Summary = { book: string; mode: string; status: string; equity: number };
type State = Summary & {
  rotation_decision?: {
    at: string;
    eligible: number;
    benchmark_pct?: number;
    target_long: number;
    target_short: number;
    vol_reductions: number;
  };
  short_blocks?: Record<string, boolean>;
  allocation_decision?: {
    at: string;
    observations: number;
    annual_vol_pct: number;
    risk_scale: number;
    target_gross: number;
    shares: {
      name: string;
      weight: number;
      annual_vol_pct: number;
      return_pct: number;
      excluded?: boolean;
    }[];
  };
  regime?: {
    at: string;
    reason: string;
    scale: number;
    return_pct?: number;
    daily_vol_pct?: number;
    breadth_pct?: number;
    markets?: number;
  };
  closed_trades?: number;
  stale_penalty?: number;
  stale_exits?: number;
  rank_scores?: Record<string, number>;
  spec: {
    python?: {version:string; window:number; delay_bars:number};
    policy?: string;
    ranking?: Record<string, any>;
    allocation?: { method: string; risk_days: number };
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
const rankFields: typeof fields = fields
  .filter(([name]) => !["top", "min_bps"].includes(name))
  .map(([k, label, value]) => [
    k,
    label,
    k === "band_bps" ? 0 : k === "slippage_bps" ? 9 : value,
  ]);
const ranking: typeof fields = [
  ["long_count", "Long slots", 6],
  ["short_count", "Short slots", 6],
  ["funding_weight", "Funding weight", -1],
  ["momentum_weight", "Momentum weight", 0],
  ["momentum_days", "Momentum days", 14],
  ["history_days", "History days", 28],
  ["min_daily_quote", "7d avg volume · USDT", 10000000],
  ["rebalance_days", "Rebalance days", 1],
  ["volatility_days", "Inverse vol days · 0 off", 0],
  ["short_min_bps", "Min short funding · bp, 0 off", 0],
  ["delay_bars", "Fill delay · 4h bars", 1],
];
// Form defaults only. Every parameter is copied into the submitted paper spec.
const rotationFields: typeof fields = [
  ["volume_weight", "Relative volume weight", 0.75],
  ["volume_days", "Recent volume days", 3],
  ["base_days", "Base volume days", 28],
  ["average_days", "Average targets · days", 3],
  ["liquidity_days", "Liquidity days", 7],
  ["max_markets", "Most liquid markets · 0 all", 0],
  ["risk_days", "Volatility lookback · days", 0],
  ["target_vol_pct", "Annual vol limit per asset (%)", 0],
  ["squeeze_bars", "Short check · 4h bars", 0],
  ["squeeze_pct", "Block short after rise (%)", 0],
  ["switch_days", "Benchmark days", 28],
  ["switch_pct", "Return threshold (%)", 0],
  ["above_long_pct", "Long % above threshold", 75],
  ["below_long_pct", "Long % otherwise", 25],
];
const rotationRanks: typeof fields = ranking.map(([k, label, v]) => [
  k,
  k === "min_daily_quote" ? "Min daily volume · USDT" : label,
  k === "long_count" || k === "short_count"
    ? 3
    : k === "momentum_weight"
      ? 1
      : v,
]);
function rotationSettings(d: FormData) {
  return {
    ...numbers(d, rotationFields),
    benchmark: String(d.get("rotationBenchmark") || "")
      .trim()
      .toUpperCase(),
  };
}
function ScoreInput({ value }: { value?: unknown }) {
  return (
    <details>
      <summary>Custom ranking expression</summary>
      <p className="my-2 text-text-muted">
        Optional JSON rule. Replaces funding, momentum and volume weights.
        Leave blank to use the weights above.
      </p>
      <textarea
        name="scoreExpr"
        aria-label="Custom ranking expression"
        className={field}
        rows={4}
        defaultValue={value ? JSON.stringify(value, null, 2) : ""}
        placeholder='{"metric":"feature","feature":"portfolio","field":"momentum"}'
      />
    </details>
  );
}

function applyScore(data: FormData, rank: Record<string, any>) {
  const text = String(data.get("scoreExpr") ?? "").trim();
  delete rank.score_expr;
  if (!text) return true;
  try {
    const expr = JSON.parse(text);
    if (!expr || typeof expr !== "object" || Array.isArray(expr)) return false;
    rank.score_expr = expr;
    rank.funding_weight = rank.momentum_weight = 0;
    if (rank.rotation) rank.rotation.volume_weight = 0;
    return true;
  } catch {
    return false;
  }
}

function RotationInputs({ settings }: { settings?: Record<string, any> }) {
  return (
    <fieldset className="space-y-3 border border-border p-3 rounded">
      <legend>Market rotation and risk controls</legend>
      <p>
        Rank recent volume relative to the longer base. Average daily targets
        before rebalancing. The benchmark controls the long budget and the rest
        goes short.
      </p>
      <label className="block">
        Benchmark perpetual
        <input
          className={field}
          name="rotationBenchmark"
          defaultValue={settings ? settings.benchmark || "" : "BTCUSDT"}
        />
      </label>
      <Numbers
        rows={rotationFields.map(([k, label, v]) => [
          k,
          label,
          settings ? (settings[k] ?? 0) : v,
        ])}
      />
      <p>
        Set both volatility inputs to zero to disable scaling. Set both short
        check inputs to zero to disable protection. A triggered short closes at
        the following four-hour mark. Prices can move before the fill.
      </p>
      <p>
        For slot-based budgets, clear the benchmark and set the benchmark days,
        threshold and both long percentages to zero.
      </p>
    </fieldset>
  );
}
const sharedRanking: typeof fields = ranking
  .filter(
    ([k]) =>
      ![
        "funding_weight",
        "momentum_weight",
        "momentum_days",
        "short_min_bps",
      ].includes(k),
  )
  .map(([k, label, v]) => [
    k,
    label,
    k === "rebalance_days" ? 3 : k === "volatility_days" ? 14 : v,
  ]);
const riskFields: typeof fields = [
  ["risk_days", "Risk window · days", 30],
  ["max_weight", "Max strategy fraction", 0.5],
  ["target_vol_pct", "Annual risk target % · 0 off", 20],
];
const portfolioFields = rankFields.filter(([k]) => k !== "band_bps");
const initialSleeves = [
  { name: "Carry", funding: -1, momentum: 0.5, days: 14, direction: "any" },
  { name: "Trend", funding: 0, momentum: 1, days: 28, direction: "trend" },
  {
    name: "Reversion",
    funding: 0,
    momentum: -1,
    days: 3,
    direction: "reversal",
  },
];
function PortfolioInputs() {
  const [count, setCount] = useState(3);
  return (
    <fieldset className="space-y-3 border border-border rounded p-3">
      <legend>Strategy allocation</legend>
      <p>
        Each strategy ranks the same eligible markets. Opposing targets cancel
        before fees and fills. Budgets set relative weights until the risk
        window is full.
      </p>
      <div className="grid gap-3 md:grid-cols-2">
        <label>
          Weighting
          <select className={field} name="method">
            <option value="inverse_vol">Inverse volatility</option>
            <option value="fixed">Fixed budgets</option>
          </select>
        </label>
        <label>
          Strategies
          <select
            className={field}
            name="count"
            value={count}
            onChange={(e) => setCount(Number(e.target.value))}
          >
            {[2, 3, 4, 5, 6, 7, 8].map((n) => (
              <option key={n}>{n}</option>
            ))}
          </select>
        </label>
      </div>
      <Numbers rows={riskFields} />
      <label className="block">
        Minimum strategy return over risk window (%)
        <input
          type="number"
          step="any"
          min={-100}
          name="minStrategyReturn"
          placeholder="Off"
          className={field}
        />
      </label>
      <p>
        Below this threshold a strategy receives zero weight until it recovers.
        Budget above the remaining caps stays in cash.
      </p>
      {Array.from({ length: count }, (_, i) => {
        const a = initialSleeves[i] ?? {
          name: "Signal" + (i + 1),
          funding: 0,
          momentum: 1,
          days: 7,
          direction: "any",
        };
        return (
          <fieldset
            key={i}
            className="grid grid-cols-2 md:grid-cols-3 gap-3 border-t border-border pt-3"
          >
            <legend>Strategy {i + 1}</legend>
            <label>
              Name
              <input
                name={"name" + i}
                required
                maxLength={60}
                defaultValue={a.name}
                className={field}
              />
            </label>
            <label>
              Relative budget
              <input
                name={"budget" + i}
                type="number"
                step="any"
                min={0.000001}
                defaultValue={1}
                required
                className={field}
              />
            </label>
            <label>
              Price direction
              <select
                name={"direction" + i}
                className={field}
                defaultValue={a.direction}
              >
                <option value="any">Either</option>
                <option value="trend">Follow trend</option>
                <option value="reversal">Against trend</option>
              </select>
            </label>
            <label>
              Funding weight
              <input
                type="number"
                step="any"
                required
                className={field}
                name={"funding" + i}
                defaultValue={a.funding}
              />
            </label>
            <label>
              Momentum weight
              <input
                type="number"
                step="any"
                required
                className={field}
                name={"momentum" + i}
                defaultValue={a.momentum}
              />
            </label>
            <label>
              Momentum days
              <input
                type="number"
                min={1}
                max={90}
                required
                className={field}
                name={"days" + i}
                defaultValue={a.days}
              />
            </label>
          </fieldset>
        );
      })}
      <p>
        Risk estimates use completed daily returns of separate paper strategies.
        The annual risk target can reduce exposure. It cannot guarantee a
        volatility limit.
      </p>
    </fieldset>
  );
}
const regimeBounds = [
  ["min_return_pct", "Min benchmark return %"],
  ["max_return_pct", "Max benchmark return %"],
  ["max_daily_vol_pct", "Max daily volatility %"],
  ["min_breadth_pct", "Min rising markets %"],
  ["max_breadth_pct", "Max rising markets %"],
] as const;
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
  const [filtered, setFiltered] = useState(false);
  const [rotation, setRotation] = useState(false);
  const [mix, setMix] = useState(false);
  const [ranked, setRanked] = useState(false);
  const [custom, setCustom] = useState(false);
  const b = detail?.state;
  const years =
    b && b.mode === "history" && b.status === "completed"
      ? (Date.parse(b.last) - Date.parse(b.start)) / (365.25 * 86400000)
      : 0;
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
        if (["queued", "active", "closing", "staged"].includes(d.state.status))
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
          <p className="text-text-muted">
            Strategies evaluates rules. Trading provides prices and executes
            paper targets. Keep both apps running.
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
                ...numbers(
                  d,
                  mix ? portfolioFields : ranked ? rankFields : fields,
                ),
                policy: mix || rotation ? "rank" : d.get("policy"),
              };
              const args: Record<string, unknown> = {
                book: String(d.get("book")).trim(),
                spec,
              };
              if (!forward) {
                args.start = d.get("start");
                args.end = d.get("end");
              }
              if (filtered) {
                const filter: Record<string, unknown> = {
                  days: Number(d.get("regimeDays")),
                  off_scale: Number(d.get("offScale")),
                };
                for (const [k] of regimeBounds)
                  if (d.get(k) !== "") filter[k] = Number(d.get(k));
                if (
                  filter.min_return_pct != null ||
                  filter.max_return_pct != null ||
                  filter.max_daily_vol_pct != null
                )
                  filter.benchmark = String(d.get("benchmark"))
                    .trim()
                    .toUpperCase();
                if (
                  filter.min_breadth_pct != null ||
                  filter.max_breadth_pct != null
                )
                  filter.min_markets = Number(d.get("minMarkets"));
                if (!("benchmark" in filter) && !("min_markets" in filter)) {
                  fail("Enter at least one regime threshold.");
                  return;
                }
                spec.regime = filter;
              }
              if (mix) {
                spec.ranking = numbers(d, sharedRanking);
                spec.allocation = {
                  method: d.get("method"),
                  ...numbers(d, riskFields),
                  ...(d.get("minStrategyReturn") !== ""
                    ? {
                        min_strategy_return_pct: Number(
                          d.get("minStrategyReturn"),
                        ),
                      }
                    : {}),
                  sleeves: Array.from(
                    { length: Number(d.get("count")) },
                    (_, i) => ({
                      name: String(d.get("name" + i)).trim(),
                      budget: Number(d.get("budget" + i)),
                      funding_weight: Number(d.get("funding" + i)),
                      momentum_weight: Number(d.get("momentum" + i)),
                      momentum_days: Number(d.get("days" + i)),
                      direction: d.get("direction" + i),
                    }),
                  ),
                };
              } else if (ranked)
                spec.ranking = {
                  ...numbers(d, ranking),
                  ...(rotation ? { rotation: rotationSettings(d) } : {}),
                  trend_filter: d.has("trend_filter"),
                  exit_on_reversal: d.has("exit_on_reversal"),
                };
              if (ranked && !mix && !applyScore(d, spec.ranking as Record<string, any>)) {
                fail("Enter a JSON object for the ranking expression");
                return;
              }
              if (custom && !ranked) {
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
                <select
                  className={field}
                  name="policy"
                  onChange={(e) => {
                    setMix(e.target.value === "mix");
                    setRotation(e.target.value === "rotation");
                    setRanked(
                      ["rank", "mix", "rotation"].includes(e.target.value),
                    );
                  }}
                >
                  <option value="funding">Rank trailing funding</option>
                  <option value="static">Hold fixed basket</option>
                  <option value="rank">Cross-sectional perpetuals</option>
                  <option value="rotation">
                    Ranked rotation · volume and risk
                  </option>
                  <option value="mix">Multi-strategy perpetuals</option>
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
            {!ranked && (
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={custom}
                  onChange={(e) => setCustom(e.target.checked)}
                />
                Custom ratios and multipliers
              </label>
            )}
            {custom && !ranked ? (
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
                {ranked
                  ? "USDT perpetual symbols · up to 100, separated by commas or spaces"
                  : "Matched long spot and short perpetual · one pair per symbol"}
                <input
                  className={field}
                  name="symbols"
                  defaultValue={
                    ranked
                      ? "BTCUSDT ETHUSDT SOLUSDT BNBUSDT XRPUSDT ADAUSDT DOGEUSDT LINKUSDT DOTUSDT AVAXUSDT LTCUSDT BCHUSDT UNIUSDT AAVEUSDT TRXUSDT XLMUSDT"
                      : "BTCUSDT"
                  }
                  key={String(ranked)}
                  required
                />
              </label>
            )}
            <Numbers
              key={mix ? "mix" : String(ranked)}
              rows={mix ? portfolioFields : ranked ? rankFields : fields}
            />
            {ranked && (
              <>
                <p>
                  Higher scores go long and lower scores go short. Use a
                  negative funding weight to buy low funding and a positive
                  momentum weight to favor recent winners. Different markets can
                  move independently.
                </p>
                <Numbers
                  key={rotation ? "rotation" : String(mix)}
                  rows={
                    mix ? sharedRanking : rotation ? rotationRanks : ranking
                  }
                />
                {rotation && <RotationInputs />}
                {!mix && <ScoreInput />}
                {mix ? (
                  <PortfolioInputs />
                ) : (
                  <>
                    <label className="flex gap-2">
                      <input name="trend_filter" type="checkbox" />
                      Require price trend to agree on rebalance days
                    </label>
                    <label className="flex gap-2">
                      <input name="exit_on_reversal" type="checkbox" />
                      Exit against-trend positions between rebalances
                    </label>
                  </>
                )}
                <p>
                  If historical prices stop, the book closes the position at the
                  last mark and charges a 10% penalty. Forward books wait for
                  missing held prices.
                </p>
              </>
            )}
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                name="filtered"
                checked={filtered}
                onChange={(e) => setFiltered(e.target.checked)}
              />
              Filter exposure by market regime
            </label>
            {filtered && (
              <fieldset className="border border-border rounded p-3 space-y-3">
                <legend>Market regime</legend>
                <p>
                  Use a perpetual in this book as the benchmark. Leave unused
                  limits blank. Breadth measures the share of markets with a
                  positive return.
                </p>
                <div className="grid gap-3 grid-cols-2 md:grid-cols-3">
                  <label>
                    Benchmark
                    <input
                      className={field}
                      name="benchmark"
                      defaultValue="BTCUSDT"
                    />
                  </label>
                  <label>
                    Lookback days
                    <input
                      className={field}
                      name="regimeDays"
                      type="number"
                      min={2}
                      max={120}
                      required
                      defaultValue={14}
                    />
                  </label>
                  <label>
                    Minimum markets for breadth
                    <input
                      className={field}
                      name="minMarkets"
                      type="number"
                      min={1}
                      max={100}
                      required
                      defaultValue={1}
                    />
                  </label>
                  {regimeBounds.map(([k, label]) => (
                    <label key={k}>
                      {label}
                      <input
                        className={field}
                        name={k}
                        type="number"
                        step="any"
                        placeholder="Off"
                      />
                    </label>
                  ))}
                  <label>
                    Exposure multiplier outside limits
                    <input
                      name="offScale"
                      className={field}
                      type="number"
                      min={0}
                      max={0.9999}
                      step="any"
                      required
                      defaultValue={0}
                    />
                  </label>
                </div>
                <p>
                  All limits must pass for full sizing. Zero closes the book’s
                  positions on the next eligible fill. Missing inputs force a
                  cash target.
                </p>
              </fieldset>
            )}
            <p className="text-text-muted">
              {ranked
                ? "UTC midnight signals fill after the chosen delay."
                : "Daily targets fill at the next 4h close."}{" "}
              Open slots stay in cash. Funding can reverse. Margin checks use
              sampled prices and can miss intrabar losses.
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
            {b.spec.python && <span className="text-accent" title={b.spec.python.version}>Python · paper only · {b.spec.python.version.slice(0,12)} · {b.spec.python.window} bars · {b.spec.python.delay_bars} bar delay</span>}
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
          {b.mode === "forward" && b.status === "frozen" && (
            <p role="status">Transfer locked. Positions and pending targets are preserved. This book cannot execute.</p>
          )}
          {b.mode === "forward" && b.status === "staged" && (
            <p role="status">Transfer awaiting activation. Scheduling is disabled.</p>
          )}
          {b.mode === "forward" && b.status === "active" &&
            Date.now() >= (b.last.startsWith("0001") ? Date.parse(b.start) : Date.parse(b.last) + 14400000) + 900000 && (
              <p className="text-red-500" role="alert">Market update overdue by at least 15 minutes. Check both paper workers.</p>
          )}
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
                  ...(b.spec.policy === "rank"
                    ? {
                        "Closed trades": b.closed_trades ?? 0,
                        ...(years > 0
                          ? {
                              "Annualized return":
                                amount(
                                  100 *
                                    (Math.pow(
                                      b.equity / b.spec.capital,
                                      1 / years,
                                    ) -
                                      1),
                                ) + "%",
                              "Closed trades / year": amount(
                                (b.closed_trades ?? 0) / years,
                              ),
                            }
                          : {}),
                        "Stale exit penalties": amount(b.stale_penalty ?? 0),
                      }
                    : {}),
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
              {b.rotation_decision && (
                <div className="space-y-1 p-3 border rounded border-border">
                  <strong>
                    Market rotation · {b.rotation_decision.eligible} eligible
                  </strong>
                  <p>
                    {b.rotation_decision.at.slice(0, 16).replace("T", " ")} UTC
                    · target long{" "}
                    {amount(b.rotation_decision.target_long * 100)}% · short{" "}
                    {amount(b.rotation_decision.target_short * 100)}%
                  </p>
                  <p>
                    {b.spec.ranking?.rotation?.benchmark && (
                      <>
                        {b.spec.ranking.rotation.benchmark} return{" "}
                        {b.rotation_decision.benchmark_pct == null
                          ? "unavailable"
                          : amount(b.rotation_decision.benchmark_pct) +
                            "%"}{" "}
                        ·{" "}
                      </>
                    )}
                    {b.rotation_decision.vol_reductions} sized down for
                    volatility
                  </p>
                  <p>
                    Shorts blocked at latest close ·{" "}
                    {Object.keys(b.short_blocks || {})
                      .map((k) => k.replace(/^perp:/, ""))
                      .join(", ") || "none"}
                  </p>
                </div>
              )}
              {b.allocation_decision && (
                <section className="border border-border rounded p-3 space-y-2">
                  <h3 className="font-semibold">
                    Strategy allocation ·{" "}
                    {b.spec.allocation?.method === "inverse_vol"
                      ? "Inverse volatility"
                      : "Fixed budgets"}
                  </h3>
                  <p>
                    {b.allocation_decision.at.slice(0, 10)} UTC ·{" "}
                    {b.allocation_decision.observations} /{" "}
                    {b.spec.allocation?.risk_days} risk days ·{" "}
                    {amount(100 * b.allocation_decision.target_gross)}% gross
                    target after netting and filters
                  </p>
                  <table className="w-full text-left tabular-nums">
                    <thead>
                      <tr>
                        <th>Strategy</th>
                        <th>Weight</th>
                        <th>Window return</th>
                        <th>Annual volatility</th>
                      </tr>
                    </thead>
                    <tbody>
                      {b.allocation_decision.shares.map((x) => (
                        <tr key={x.name}>
                          <td className="break-all">
                            {x.name}
                            {x.excluded ? " · paused" : ""}
                          </td>
                          <td>{amount(100 * x.weight)}%</td>
                          <td>{amount(x.return_pct)}%</td>
                          <td>
                            {b.allocation_decision!.observations < 2
                              ? "—"
                              : amount(x.annual_vol_pct) + "%"}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  <p>
                    Estimated mix volatility{" "}
                    {amount(b.allocation_decision.annual_vol_pct)}% · risk
                    multiplier {amount(b.allocation_decision.risk_scale)}×
                  </p>
                </section>
              )}
              {b.regime && (
                <section className="border border-border rounded p-3 space-y-1">
                  <h3 className="font-semibold">
                    Market regime · {b.regime.reason}
                  </h3>
                  <p>
                    Target exposure multiplier {amount(b.regime.scale)}× ·{" "}
                    {b.regime.at.slice(0, 16).replace("T", " ")} UTC
                  </p>
                  {b.regime.return_pct != null && (
                    <p>
                      Benchmark return {amount(b.regime.return_pct)}% · daily
                      volatility {amount(b.regime.daily_vol_pct ?? 0)}%
                    </p>
                  )}
                  {b.regime.breadth_pct != null && (
                    <p>
                      Rising markets {amount(b.regime.breadth_pct)}% across{" "}
                      {b.regime.markets} markets
                    </p>
                  )}
                </section>
              )}
              <p>
                {b.payment_count} payments · {b.rebalances} basket fills ·{" "}
                {b.fills} leg fills · {b.rejections} rejected baskets
              </p>
              <details open={b.spec.policy !== "rank"} className="space-y-3">
                <summary>
                  Markets and positions ({b.spec.groups.length})
                </summary>
                {b.spec.groups.map((g) => (
                  <div key={g.name} className="border-t border-border pt-2">
                    <strong>{g.name}</strong> ·{" "}
                    {b.spec.allocation
                      ? "Combined target"
                      : b.spec.policy === "rank"
                        ? b.rank_scores?.[g.name] == null
                          ? "Ineligible"
                          : "Score " + amount(b.rank_scores[g.name])
                        : "Trailing funding " +
                          amount(b.score_bps?.[g.name] ?? 0) +
                          " bp"}{" "}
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
                            mark {b.marks?.[key] ?? "—"}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                ))}
              </details>
            </>
          )}
          <details>
            <summary>Strategy settings</summary>
            <pre className="whitespace-pre-wrap break-all">
              {JSON.stringify(b.spec, null, 2)}
            </pre>
          </details>
          {research && b.spec.ranking?.rotation && (
            <details key={b.book} className="border border-border rounded p-3">
              <summary className="text-accent">
                Adjust and copy rotation
              </summary>
              <form
                className="mt-3 space-y-3"
                onSubmit={(ev) => {
                  ev.preventDefault();
                  const data = new FormData(ev.currentTarget);
                  const book = String(data.get("copyName")).trim();
                  if (!book || book === b.book) {
                    fail("Use a new book name");
                    return;
                  }
                  const forwardCopy = data.has("copyForward");
                  let groups;
                  try {
                    groups = JSON.parse(String(data.get("copyGroups")));
                  } catch {
                    fail("Enter valid market groups as JSON");
                    return;
                  }
                  const spec = {
                    ...b.spec,
                    ...numbers(data, rankFields),
                    groups,
                    top: groups?.length,
                    ranking: {
                      ...b.spec.ranking,
                      ...numbers(data, ranking),
                      rotation: rotationSettings(data),
                    },
                  };
                  if (!applyScore(data, spec.ranking)) {
                    fail("Enter a JSON object for the ranking expression");
                    return;
                  }
                  send(forwardCopy ? "start" : "backtest", {
                    book,
                    spec,
                    ...(!forwardCopy
                      ? {
                          start: data.get("copyStart"),
                          end: data.get("copyEnd"),
                        }
                      : {}),
                  });
                }}
              >
                <p>
                  Copy these settings to a separate paper book. The original
                  book and its history stay unchanged.
                </p>
                <label className="block">
                  New book name
                  <input
                    className={field}
                    name="copyName"
                    required
                    maxLength={60}
                  />
                </label>
                <Numbers
                  rows={rankFields.map(([k, label, v]) => [
                    k,
                    label,
                    (b.spec as Record<string, any>)[k] ?? v,
                  ])}
                />
                <Numbers
                  rows={rotationRanks.map(([k, label, v]) => [
                    k,
                    label,
                    b.spec.ranking?.[k] ?? v,
                  ])}
                />
                <RotationInputs settings={b.spec.ranking.rotation} />
                <ScoreInput value={b.spec.ranking.score_expr} />
                <details>
                  <summary>Edit market groups ({b.spec.groups.length})</summary>
                  <textarea
                    name="copyGroups"
                    className={field}
                    rows={8}
                    defaultValue={JSON.stringify(b.spec.groups, null, 2)}
                  />
                </details>
                <div className="grid gap-3 grid-cols-2">
                  <label>
                    Start UTC
                    <input
                      type="date"
                      name="copyStart"
                      className={field}
                      defaultValue={b.start.slice(0, 10)}
                    />
                  </label>
                  <label>
                    End UTC (exclusive)
                    <input
                      type="date"
                      name="copyEnd"
                      className={field}
                      defaultValue={
                        b.mode === "history" ? b.last.slice(0, 10) : end
                      }
                    />
                  </label>
                </div>
                <label className="flex gap-2">
                  <input type="checkbox" name="copyForward" />
                  Start forward paper instead of testing those dates
                </label>
                <button className={button} disabled={pending}>
                  Create separate paper book
                </button>
              </form>
            </details>
          )}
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
