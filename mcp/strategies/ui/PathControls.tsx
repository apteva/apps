import { useEffect, useState } from "react";
import {
  modes,
  ReportList,
  type Report,
  type API,
} from "../../trading/ui/PathReport";
type Run = {
  id: number;
  name: string;
  status: string;
  portfolio_id: number;
  strategy_id?: number;
};
const field =
  "w-full mt-1 p-2 rounded border border-border bg-bg-input text-xs";
const tips: Record<string, string> = {
  block:
    "Sample consecutive sessions with replacement. Choose a baseline to compare both on the same sampled dates.",
  shuffle:
    "Reorder the complete set of closed trades to test streaks and drawdowns.",
  trades: "Draw completed trades with replacement using net dollar P&L.",
  portfolio:
    "Sample synchronized asset returns with daily rebalancing. Blank weights use equal amounts.",
  replay:
    "Rerun the saved rules on resampled market sessions with original sizing, execution costs and risk limits.",
};
export function PathControls({
  source,
  runs,
  api,
}: {
  source: Run;
  runs: Run[];
  api: API;
}) {
  const [method, choose] = useState("block"),
    [n, count] = useState(10000),
    [h, period] = useState(21),
    [seed, reseed] = useState(42),
    [block, group] = useState(5),
    [scale, size] = useState(1),
    [floor, setFloor] = useState(50),
    [breach, limit] = useState(10),
    [baseline, compare] = useState(0),
    [weights, weight] = useState(""),
    [independent, stress] = useState(false);
  const [reports, set] = useState<Report[]>([]),
    [busy, wait] = useState(false),
    [error, fail] = useState(""),
    [rev, bump] = useState(0);
  useEffect(() => {
    let active = true;
    api<{ reports: Report[] }>("GET", "/simulations", {
      source_backtest_id: String(source.id),
    })
      .then((r) => {
        if (active) set(r.reports || []);
      })
      .catch((e) => {
        if (active) fail(String(e));
      });
    return () => {
      active = false;
    };
  }, [source.id, api, rev]);
  const run = async () => {
    wait(true);
    fail("");
    try {
      const config = {
        method,
        paths: n,
        seed,
        drawdown_pct: breach,
        floor_pct: floor,
        ...(method === "replay" ? {} : { scale }),
        ...(["shuffle", "replay"].includes(method) ? {} : { horizon: h }),
        ...(["block", "portfolio", "replay"].includes(method) ? { block } : {}),
        ...(method === "block" ? { baseline_id: baseline } : {}),
        ...(method === "portfolio"
          ? { independent, weights: weights.trim() ? JSON.parse(weights) : {} }
          : {}),
      };
      const out = await api<{ report: Report; warning?: string }>(
        "POST",
        "/simulations",
        undefined,
        { source_backtest_id: source.id, config },
      );
      set((old) => [out.report, ...old.filter((x) => x.id !== out.report.id)]);
      bump((x) => x + 1);
      fail(out.warning || "");
    } catch (e) {
      fail(String(e));
    } finally {
      wait(false);
    }
  };
  const input = (
    label: string,
    v: number,
    change: (x: number) => void,
    max: number,
    min = 1,
    step = 1,
  ) => (
    <label>
      {label}
      <input
        className={field}
        type="number"
        value={v}
        max={max}
        min={min}
        step={step}
        onChange={(e) => change(Number(e.target.value))}
        required
      />
    </label>
  );
  return (
    <section className="my-4 p-3 border border-border rounded bg-bg-card space-y-3">
      <strong>Simulations · Monte Carlo</strong>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void run();
        }}
        className="text-xs space-y-3"
      >
        <fieldset
          disabled={busy}
          className="grid gap-3 grid-cols-2 lg:grid-cols-3"
        >
          <label>
            Method
            <select
              className={field}
              value={method}
              onChange={(e) => {
                const m = e.target.value;
                choose(m);
                count(m === "replay" ? 20 : 10000);
                group(m === "block" ? 5 : 1);
              }}
            >
              {Object.entries(modes).map(([v, label]) => (
                <option key={v} value={v}>
                  {label}
                </option>
              ))}
            </select>
          </label>
          {input("Paths", n, count, method === "replay" ? 100 : 20000, 2)}
          {input("Random seed", seed, reseed, 9007199254740991)}
          {!["shuffle", "replay"].includes(method) &&
            input(method === "trades" ? "Trades" : "Sessions", h, period, 1000)}
          {["block", "portfolio", "replay"].includes(method) &&
            input("Block length", block, group, 1000)}
          {method !== "replay" &&
            input("Exposure multiple", scale, size, 5, 0.01, 0.01)}
          {input(
            "Ruin floor (% of initial equity)",
            floor,
            setFloor,
            99.9,
            0.1,
            0.1,
          )}
          {input("Drawdown threshold (%)", breach, limit, 100, 0.1, 0.1)}
          {method === "block" && (
            <label>
              Paired baseline
              <select
                className={field}
                value={baseline}
                onChange={(e) => compare(Number(e.target.value))}
              >
                <option value={0}>None</option>
                {runs
                  .filter(
                    (b) =>
                      b.status === "completed" &&
                      b.portfolio_id === source.portfolio_id &&
                      b.id !== source.id &&
                      b.strategy_id,
                  )
                  .map((b) => (
                    <option key={b.id} value={b.id}>
                      {b.name} #{b.id}
                    </option>
                  ))}
              </select>
            </label>
          )}
          {method === "portfolio" && (
            <>
              <label>
                Weights by symbol (JSON)
                <input
                  className={field}
                  placeholder='{"AAA":0.6,"BBB":0.4}'
                  value={weights}
                  onChange={(e) => weight(e.target.value)}
                />
              </label>
              <label>
                <input
                  type="checkbox"
                  checked={independent}
                  onChange={(e) => stress(e.target.checked)}
                />{" "}
                Stress test independent assets
              </label>
            </>
          )}
        </fieldset>
        <p className="text-text-muted">
          {tips[method]} Reports are saved to this simulation portfolio’s Risk
          tab.
        </p>
        <button
          className="rounded px-3 py-2 bg-accent text-bg disabled:opacity-50"
          disabled={busy}
        >
          {busy ? "Simulating…" : "Run paper simulation"}
        </button>
      </form>
      {error && (
        <p role="alert" className="text-xs text-red">
          {error}
        </p>
      )}
      {reports.length > 0 && (
        <ReportList key={reports[0].id} reports={reports} />
      )}
    </section>
  );
}
