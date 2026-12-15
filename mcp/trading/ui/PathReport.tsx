import { useEffect, useState } from "react";
export type API = <T>(
  method: string,
  path: string,
  params?: Record<string, string>,
  body?: unknown,
) => Promise<T>;
type D = {
  p05: number;
  p50: number;
  p95: number;
  low: number;
  high: number;
  counts: number[];
};
type Results = {
  fan: number[][];
  return_pct: D;
  max_drawdown_pct: D;
  gain_50?: number;
  loss: number;
  breach: number;
  ruin: number;
  first_ruin_step?: D;
  longest_loss_streak: D;
  longest_underwater: D;
  ending_underwater: number;
  var95_pct: number;
  es95_pct: number;
};
export type Report = {
  id: string;
  name: string;
  created: string;
  capital: number;
  unit: string;
  start: string;
  end: string;
  source_backtest_id: number;
  strategy_version: number;
  observations: number;
  config: {
    method: string;
    paths: number;
    block: number;
    horizon: number;
    floor_pct: number;
    drawdown_pct: number;
    scale: number;
    seed: number;
    independent?: boolean;
  };
  assessment: string;
  warnings: string[];
  results: Results;
  baseline?: {
    name: string;
    results: Results;
    outperformance: number;
    excess_pct: D;
  };
};
const pct = (x: number) => x.toFixed(2) + "%";
const freq = (x: number) =>
  x === 0 ? "0 observed" : x < 0.0001 ? "<0.01%" : pct(100 * x);
const dollars = (x: number) =>
  x.toLocaleString("en-US", {
    style: "currency",
    currency: "USD",
    maximumFractionDigits: 0,
  });
export const modes: Record<string, string> = {
  block: "Session blocks",
  trades: "Trade bootstrap",
  shuffle: "Trade shuffle",
  portfolio: "Portfolio paths",
  replay: "Rule replay",
};
function Band({ rows }: { rows: number[][] }) {
  const top = Math.max(0.01, ...rows.map((v) => v[3])),
    bottom = Math.min(-0.01, ...rows.map((v) => v[1]));
  const x = (t: number) => 62 + (t / rows[rows.length - 1][0]) * 528,
    y = (p: number) => 22 + ((top - p) / (top - bottom)) * 142;
  const points = (k: number) => rows.map((v) => x(v[0]) + "," + y(v[k]));
  return (
    <svg
      viewBox="0 0 606 192"
      width="100%"
      role="img"
      aria-label="Equity return band with median and pointwise 5th and 95th percentiles"
    >
      {[top, 0, bottom].map((v) => (
        <g key={v}>
          <path
            d={"M62 " + y(v) + " H590"}
            stroke="currentColor"
            opacity={v === 0 ? 0.34 : 0.12}
            strokeDasharray={v === 0 ? "4 3" : undefined}
          />
          {(v === 0 || Math.abs(y(v) - y(0)) > 14) && (
            <text
              x="54"
              y={y(v) + 4}
              fontSize={11}
              textAnchor="end"
              fill="currentColor"
            >
              {pct(v)}
            </text>
          )}
        </g>
      ))}
      <polygon
        points={[...points(1), ...points(3).reverse()].join(" ")}
        fill="#479fe8"
        opacity=".21"
      />
      {[1, 3, 2].map((k) => (
        <polyline
          key={k}
          points={points(k).join(" ")}
          fill="none"
          stroke={k === 2 ? "#0ca58e" : "#479fe8"}
          strokeWidth={k === 2 ? 2.8 : 1}
        />
      ))}
      <text x="62" y="185" fill="currentColor" fontSize="11">
        Start
      </text>
      <text x="590" y="185" fill="currentColor" textAnchor="end" fontSize="11">
        Step {rows[rows.length - 1][0]}
      </text>
    </svg>
  );
}
function Hist({
  d,
  title,
  draw = false,
}: {
  d: D;
  title: string;
  draw?: boolean;
}) {
  const peak = Math.max(1, ...d.counts),
    w = 284 / d.counts.length;
  return (
    <div>
      <strong>{title}</strong>
      <svg viewBox="0 0 300 110" width="100%" role="img" aria-label={title}>
        {d.counts.map((n, i) => {
          const a = d.low + ((d.high - d.low) * i) / d.counts.length,
            b = a + (d.high - d.low) / d.counts.length,
            h = (n / peak) * 72;
          return (
            <rect
              key={i}
              x={8 + i * w}
              y={84 - h}
              width={w - 1.6}
              height={h}
              rx="1.5"
              fill={draw ? "#e99e54" : a + b < 0 ? "#db6970" : "#0ca58e"}
            >
              <title>
                {pct(a)} to {pct(b)} · {n} paths
              </title>
            </rect>
          );
        })}
        <text x="8" y="102" fill="currentColor" fontSize="11">
          {pct(d.low)}
        </text>
        <text
          x="292"
          y="102"
          textAnchor="end"
          fill="currentColor"
          fontSize="11"
        >
          {pct(d.high)}
        </text>
      </svg>
    </div>
  );
}
export function RiskReport({
  r,
  compact = false,
}: {
  r: Report;
  compact?: boolean;
}) {
  const money = r.unit === "days" && !r.source_backtest_id ? (x: number) => x.toFixed(2) + " USDT" : dollars;
  const d = r.results,
    c = r.config,
    b = r.baseline;
  const stats = [
    ["Median return", pct(d.return_pct.p50)],
    ["Loss frequency", freq(d.loss)],
    ["95th percentile drawdown", pct(d.max_drawdown_pct.p95)],
    ["Equity ≤ " + c.floor_pct + "% of start", freq(d.ruin)],
  ];
  return (
    <div className="space-y-3 text-xs">
      <div>
        <strong>
          {r.name} · v{r.strategy_version}
        </strong>
        <div className="text-text-muted mt-1">
          {modes[c.method]}
          {c.independent ? " · independent stress" : ""} ·{" "}
          {c.paths.toLocaleString()} paths × {c.horizon} {r.unit} · {c.scale}×
          exposure · {r.observations} source {r.unit}
        </div>
      </div>
      <div className="grid gap-2 grid-cols-2 xl:grid-cols-4">
        {stats.map(([label, val]) => (
          <div key={label} className="rounded border border-border p-2">
            <div className="text-text-muted">{label}</div>
            <div className="text-base font-semibold tabular-nums">{val}</div>
          </div>
        ))}
      </div>
      {d.gain_50!=null && <p>Gain of 50% or more at horizon · {freq(d.gain_50)}</p>}
      <div className="text-amber-500">{r.assessment}</div>
      {!compact && (
        <>
          <div>
            <strong>Simulated return</strong> · median and middle 90% at each
            step
            <Band rows={d.fan} />
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            <Hist title="Ending return" d={d.return_pct} />
            <Hist title="Maximum drawdown" d={d.max_drawdown_pct} draw />
          </div>
          <div className="space-y-1">
            <p>
              5th / 50th / 95th return percentiles · {pct(d.return_pct.p05)} /{" "}
              {pct(d.return_pct.p50)} / {pct(d.return_pct.p95)}
            </p>
            <p>
              95% value at risk · {pct(d.var95_pct)} (
              {money((d.var95_pct * r.capital) / 100)}) · Expected shortfall ·{" "}
              {pct(d.es95_pct)} ({money((d.es95_pct * r.capital) / 100)})
            </p>
            <p>
              Drawdown ≥ {c.drawdown_pct}% · {freq(d.breach)} · First equity
              floor hit ·{" "}
              {d.first_ruin_step
                ? "median step " +
                  d.first_ruin_step.p50.toFixed(1) +
                  " among breaches"
                : "none observed"}
            </p>
            <p>
              95th percentile longest losing streak ·{" "}
              {Math.ceil(d.longest_loss_streak.p95)} {r.unit} · Time below peak
              · {Math.ceil(d.longest_underwater.p95)} {r.unit} · Unrecovered at
              end · {freq(d.ending_underwater)}
            </p>
          </div>
          {b && (
            <div className="border border-border rounded p-3">
              <strong>Paired baseline · {b.name}</strong>
              <p>
                Median {pct(b.results.return_pct.p50)} · Loss{" "}
                {freq(b.results.loss)} · 95th percentile drawdown{" "}
                {pct(b.results.max_drawdown_pct.p95)}
              </p>
              <p>
                Strategy beat baseline in {freq(b.outperformance)} of
                simulations · Median difference {b.excess_pct.p50.toFixed(2)}{" "}
                percentage points
              </p>
            </div>
          )}
          <div className="text-text-muted">
            {r.source_backtest_id ? "Run #"+r.source_backtest_id : "Paper hedge"} · {r.start.slice(0, 10)} –{" "}
            {r.end.slice(0, 10)} · {money(r.capital)} · seed {c.seed} · block{" "}
            {c.block}
          </div>
          {r.warnings.map((x) => (
            <div className="text-text-muted" key={x}>
              {x}
            </div>
          ))}
          <details>
            <summary>Inputs and reproducibility</summary>
            <pre className="whitespace-pre-wrap break-all">
              {JSON.stringify(
                { ...r, results: undefined, baseline: r.baseline?.name },
                null,
                2,
              )}
            </pre>
          </details>
        </>
      )}
      <p className="text-text-dim">
        Paper simulation only. Frequencies depend on the sampled history and
        assumptions. Zero observed breaches still allow future losses.
      </p>
    </div>
  );
}
export function ReportList({
  reports,
  compact = false,
}: {
  reports: Report[];
  compact?: boolean;
}) {
  const [id, choose] = useState("");
  const r = reports.find((v) => v.id === id) || reports[0];
  if (!r)
    return (
      <p className="text-xs text-text-muted">
        Run a simulation on a completed backtest in Strategies for this paper
        portfolio.
      </p>
    );
  return (
    <div className="space-y-3">
      {!compact && reports.length > 1 && (
        <select
          aria-label="Simulation report"
          value={r.id}
          onChange={(e) => choose(e.target.value)}
          className="w-full text-xs bg-bg-input border border-border rounded p-2"
        >
          {reports.map((v) => (
            <option key={v.id} value={v.id}>
              {modes[v.config.method]} · {v.config.scale}× · {v.name} ·{" "}
              {new Date(v.created).toLocaleString()}
            </option>
          ))}
        </select>
      )}
      <RiskReport r={r} compact={compact} />
    </div>
  );
}
export function PaperRisk({
  portfolio,
  api,
  compact = false,
}: {
  portfolio: number;
  api: API;
  compact?: boolean;
}) {
  const [reports, set] = useState<Report[]>([]),
    [error, fail] = useState("");
  useEffect(() => {
    let alive = true;
    const load = () =>
      api<{ reports: Report[] }>("GET", "/paper-risk", {
        portfolio_id: String(portfolio),
      })
        .then((x) => {
          if (alive) {
            set(x.reports || []);
            fail("");
          }
        })
        .catch((e) => {
          if (alive) fail(String(e));
        });
    load();
    const t = setInterval(load, 30000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [portfolio, api]);
  return (
    <section className="mb-4 p-3 border border-border rounded bg-bg-card space-y-3">
      <strong>
        Simulated risk{compact ? " · latest report" : " · simulations"}
      </strong>
      {error ? (
        <p>{error}</p>
      ) : (
        <ReportList reports={reports} compact={compact} />
      )}
    </section>
  );
}
