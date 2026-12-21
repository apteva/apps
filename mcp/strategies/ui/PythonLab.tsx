import { useEffect, useState } from "react";
import { RiskReport, type API, type Report } from "../../trading/ui/PathReport";

type Params = Record<string, number>;
type Program = {
  name: string;
  source: string;
  version: string;
  window: number;
  delay_bars: number;
  params: Params;
  interpreter?: string;
};
type Library = { examples: Program[]; saved: Program[] };
type Row = { book: string; mode: string; status: string };
type Group = { legs: { symbol: string }[] };
type Snapshot = {
  state: Row & {
    equity: number;
    fees: number;
    slippage: number;
    funding: number;
    fills: number;
    max_drawdown_pct: number;
    start: string;
    end: string;
    last: string;
    feed_error?: string;
    spec: {
      capital: number;
      groups: Group[];
      policy: string;
      python?: Program;
      gross: number;
      fee_bps: number;
      slippage_bps: number;
      band_bps: number;
    };
  };
  report?: Report;
};
type Score = {
  params: Params;
  return_pct: number;
  drawdown_pct: number;
  fills: number;
};
type Study = {
  id: string;
  book: string;
  status: string;
  report: {
    error?: string;
    return_pct: number;
    fixed_pct: number;
    config: { grid: Record<string, number[]> };
    windows?: {
      train_start: string;
      test_start: string;
      test_end: string;
      training: Score[];
      test: Score;
      baseline: Score;
    }[];
  };
};
const input =
  "block w-full mt-1 px-2 py-1.5 rounded border border-border bg-bg-input text-text text-xs";
const btn =
  "border border-border rounded px-3 py-1.5 text-xs text-accent hover:bg-bg-hover disabled:opacity-50";
const section = "rounded-lg border border-border p-4 space-y-3";
const fmt = (n: number) =>
  n.toLocaleString("en-US", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  });
const iso = (ago: number) =>
  new Date(Date.now() - 86400000 * ago).toISOString().slice(0, 10);
const pretty = (x: unknown) => JSON.stringify(x, null, 2);
function compare(a: Snapshot, b: Snapshot) {
  const x = a.state,
    y = b.state;
  return (
    x.start === y.start &&
    x.last === y.last &&
    x.spec.capital === y.spec.capital &&
    x.spec.fee_bps === y.spec.fee_bps &&
    x.spec.slippage_bps === y.spec.slippage_bps &&
    x.spec.gross === y.spec.gross &&
    JSON.stringify(x.spec.groups) === JSON.stringify(y.spec.groups)
  );
}
export function PythonLab({ api }: { api: API }) {
  const [library, setLibrary] = useState<Library>({ saved: [], examples: [] });
  const [books, setBooks] = useState<Row[]>([]);
  const [draft, setDraft] = useState<Program>();
  const [params, setParams] = useState("{}");
  const [symbols, setSymbols] = useState("BTCUSDT, ETHUSDT, SOLUSDT");
  const [start, setStart] = useState(iso(365)),
    [end, setEnd] = useState(iso(1));
  const [replay, setReplay] = useState("");
  const [name, setName] = useState("");
  const [settings, setSettings] = useState({
    capital: 10000,
    gross: 1,
    fee_bps: 6,
    slippage_bps: 9,
    band_bps: 0,
  });
  const [current, choose] = useState(""),
    [reference, baseline] = useState("");
  const [run, setRun] = useState<Snapshot>(),
    [ref, setRef] = useState<Snapshot>();
  const [studies, setStudies] = useState<Study[]>([]);
  const [grid, setGrid] = useState("{}");
  const [folds, setFolds] = useState({
    train_days: 90,
    test_days: 30,
    folds: 3,
  });
  const [pending, busy] = useState(false),
    [error, fail] = useState(""),
    [notice, tell] = useState("");
  const post = <T,>(action: string, extra: object = {}) =>
    api<T>("POST", "/hedge-books", undefined, { action, ...extra });
  const get = (book: string) => api<Snapshot>("GET", "/hedge-books", { book });
  const update = async (fn: () => Promise<void>) => {
    busy(true);
    fail("");
    tell("");
    try {
      await fn();
    } catch (e) {
      fail(String(e));
    } finally {
      busy(false);
    }
  };
  function edit(p: Program) {
    setDraft(p);
    setParams(pretty(p.params ?? {}));
    tell("");
  }
  async function refresh() {
    const [b, s] = await Promise.all([
      api<{ books: Row[] }>("GET", "/hedge-books"),
      post<{ studies: Study[] }>("python_studies"),
    ]);
    setBooks(b.books ?? []);
    setStudies(s.studies ?? []);
  }
  useEffect(() => {
    void update(async () => {
      const l = await post<Library>("python_library");
      setLibrary(l);
      edit(l.saved[0] ?? l.examples[0]);
      await refresh();
    });
  }, [api]);
  useEffect(() => {
    let stopped = false;
    async function load() {
      try {
        const [a, b] = await Promise.all([
          current ? get(current) : undefined,
          reference ? get(reference) : undefined,
        ]);
        if (stopped) return;
        setRun(a);
        setRef(b);
      } catch (e) {
        if (!stopped) fail(String(e));
      }
    }
    void load();
    const t = setInterval(() => {
      void load();
      void refresh().catch((e) => fail(String(e)));
    }, 12000);
    return () => {
      stopped = true;
      clearInterval(t);
    };
  }, [api, current, reference]);
  const snapshot = run?.state.book === current ? run : undefined;
  const py = snapshot?.state.spec.python;
  useEffect(() => {
    const p = py?.params ?? {};
    const k = Object.keys(p)[0];
    setGrid(k ? pretty({ [k]: [p[k], p[k] + 1] }) : "{}");
  }, [current, py?.version]);
  async function save() {
    if (!draft) throw Error("Choose a template");
    const config = {
      name: draft.name,
      source: draft.source,
      window: draft.window,
      delay_bars: draft.delay_bars,
      params: JSON.parse(params),
    };
    const result = await post<Program>("python_save", config);
    setLibrary(await post<Library>("python_library"));
    tell(
      "Saved " +
        result.version.slice(0, 12) +
        " · CPython " +
        result.interpreter,
    );
    return {
      version: result.version,
      window: config.window,
      delay_bars: config.delay_bars,
      params: config.params,
    };
  }
  async function startBook(forward: boolean) {
    if (!name.trim() || books.some((b) => b.book === name.trim()))
      throw Error("Use a new book name");
    const python = await save();
    const spec = { ...settings, policy: "rank", ranking: {}, python };
    const source = replay ? await get(replay) : undefined;
    const universe = source
      ? { spec: { ...spec, groups: source.state.spec.groups } }
      : {
          spec,
          symbols: symbols
            .toUpperCase()
            .split(/[,\s]+/)
            .filter(Boolean),
        };
    await post(forward ? "start" : "backtest", {
      ...universe,
      book: name.trim(),
      ...(forward ? {} : { start, end, replay_book: replay }),
    });
    choose(name.trim());
    baseline(forward ? "" : replay);
    tell(forward ? "Forward paper book started" : "Backtest queued");
    setName("");
    await refresh();
  }
  const programs = [...library.examples, ...library.saved];
  const options = books.map((x) => (
    <option key={x.book} value={x.book}>
      {x.book} · {x.status}
    </option>
  ));
  const done =
    snapshot?.state.status === "completed" && snapshot.state.mode === "history";
  return (
    <div className="space-y-4 max-w-7xl mx-auto">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="font-semibold">Python strategy lab</h2>
          <p className="text-xs text-text-muted">
            Paper only · 4-hour closes · USDT perpetuals · no broker access
          </p>
        </div>
        <button className={btn} onClick={() => update(refresh)}>
          Refresh
        </button>
      </div>
      {error && (
        <p role="alert" className="text-red-500 break-words">
          {error}
        </p>
      )}
      {notice && (
        <p role="status" className="text-accent">
          {notice}
        </p>
      )}
      {draft && (
        <fieldset
          disabled={pending}
          className="grid gap-4 lg:grid-cols-3 text-xs"
        >
          <div className={section + " lg:col-span-2 min-w-0"}>
            <div className="grid gap-3 sm:grid-cols-2">
              <label>
                Template or saved version
                <select
                  className={input}
                  value=""
                  onChange={(e) => edit(programs[+e.target.value])}
                >
                  <option disabled value="">
                    Load version…
                  </option>
                  {programs.map((p, i) => (
                    <option key={i} value={i}>
                      {p.name} ·{" "}
                      {i < library.examples.length
                        ? "Example"
                        : p.version.slice(0, 10)}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                Strategy name
                <input
                  className={input}
                  value={draft.name}
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                />
              </label>
            </div>
            <label className="block">
              Python source
              <textarea
                aria-label="Python source"
                className={input + " font-mono leading-5 h-80"}
                wrap="off"
                spellCheck={false}
                value={draft.source}
                onChange={(e) => setDraft({ ...draft, source: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === "Tab" && !e.shiftKey) {
                    e.preventDefault();
                    const node = e.currentTarget;
                    node.setRangeText(
                      "    ",
                      node.selectionStart,
                      node.selectionEnd,
                      "end",
                    );
                    setDraft({ ...draft, source: node.value });
                  }
                }}
              />
            </label>
            <details>
              <summary className="text-accent cursor-pointer">
                Strategy API and limits
              </summary>
              <p className="py-2">
                Define on_bar(ctx). Return a symbol-to-weight dictionary to
                rebalance, an empty dictionary for cash, or None to wait. Use
                negative weights to short. The sum of absolute weights cannot
                exceed gross exposure.
              </p>
              <p>
                ctx keys include bars, symbols, start, at, positions, state,
                equity, params, gross and block. Each bar contains UTC seconds,
                closes, quote volumes and signed funding rates in symbol order.
                Missing prices are zero. Only state persists between calls (8
                KiB JSON). Append symbols to block for short protection at the
                next close.
              </p>
              <p>
                Use plain functions, arithmetic, comprehensions, for loops and
                built-ins such as sqrt, log and sorted. Imports, files and
                network access are disabled.
              </p>
            </details>
            <div className="grid gap-3 sm:grid-cols-2">
              <label>
                Numeric parameters · JSON
                <textarea
                  className={input + " font-mono"}
                  rows={6}
                  value={params}
                  onChange={(e) => setParams(e.target.value)}
                />
              </label>
              <div className="space-y-2">
                {(["window", "delay_bars"] as const).map((k) => (
                  <label key={k} className="block">
                    {k === "window"
                      ? "History including current bar (1–1200)"
                      : "Fill delay (1–5 bars)"}
                    <input
                      type="number"
                      min={1}
                      max={k === "window" ? 1200 : 5}
                      className={input}
                      value={draft[k]}
                      onChange={(e) =>
                        setDraft({ ...draft, [k]: +e.target.value })
                      }
                    />
                  </label>
                ))}
                <button
                  className={btn}
                  onClick={() =>
                    update(async () => {
                      await save();
                    })
                  }
                >
                  Check syntax and save version
                </button>
              </div>
            </div>
          </div>
          <div className={section}>
            <h3 className="text-sm font-semibold">Run settings</h3>
            <label className="block">
              Market data
              <select
                className={input}
                value={replay}
                onChange={(e) => {
                  const key = e.target.value;
                  if (!key) {
                    setReplay("");
                    return;
                  }
                  void update(async () => {
                    const { state: b } = await get(key);
                    if (b.spec.policy !== "rank")
                      throw Error("Select a ranked perpetual history");
                    setReplay(key);
                    setStart(b.start.slice(0, 10));
                    setEnd(b.end.slice(0, 10));
                    setSymbols(
                      b.spec.groups.map((g) => g.legs[0].symbol).join(", "),
                    );
                    const { capital, gross, fee_bps, slippage_bps, band_bps } =
                      b.spec;
                    setSettings({
                      capital,
                      gross,
                      fee_bps,
                      slippage_bps,
                      band_bps,
                    });
                  });
                }}
              >
                <option value="">Public data · new history</option>
                {books
                  .filter(
                    (x) => x.mode === "history" && x.status === "completed",
                  )
                  .map((x) => (
                    <option value={x.book} key={x.book}>
                      Replay {x.book}
                    </option>
                  ))}
              </select>
            </label>
            <label className="block">
              Markets
              <textarea
                className={input}
                disabled={!!replay}
                value={symbols}
                rows={3}
                onChange={(e) => setSymbols(e.target.value)}
              />
            </label>
            <div className="grid sm:grid-cols-2 gap-2">
              <label>
                Start UTC
                <input
                  type="date"
                  disabled={!!replay}
                  className={input}
                  value={start}
                  onChange={(e) => setStart(e.target.value)}
                />
              </label>
              <label>
                End exclusive
                <input
                  type="date"
                  disabled={!!replay}
                  className={input}
                  value={end}
                  onChange={(e) => setEnd(e.target.value)}
                />
              </label>
              {Object.entries(settings).map(([k, v]) => (
                <label key={k}>
                  {k.replaceAll("_", " ")}
                  <input
                    type="number"
                    step="any"
                    className={input}
                    value={v}
                    onChange={(e) =>
                      setSettings({ ...settings, [k]: +e.target.value })
                    }
                  />
                </label>
              ))}
            </div>
            <label className="block">
              New paper book
              <input
                className={input}
                placeholder="Unique name"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <button
              className="w-full bg-accent text-bg rounded py-2 font-semibold"
              onClick={() => update(() => startBook(false))}
            >
              Save and backtest
            </button>
            <details>
              <summary className="cursor-pointer">
                Forward paper simulation
              </summary>
              <p className="my-2">
                Starts flat on the next close with the displayed markets and
                fresh public data. Existing books remain unchanged.
              </p>
              <button
                className={btn}
                onClick={() => update(() => startBook(true))}
              >
                Start separate forward paper book
              </button>
            </details>
          </div>
        </fieldset>
      )}
      <div className={section}>
        <h3 className="font-semibold">Compare paper results</h3>
        <div className="grid grid-cols-2 gap-3 text-xs">
          <label>
            Result
            <select
              className={input}
              value={current}
              onChange={(e) => choose(e.target.value)}
            >
              <option value="">Choose a run…</option>
              {options}
            </select>
          </label>
          <label>
            Reference
            <select
              className={input}
              value={reference}
              onChange={(e) => baseline(e.target.value)}
            >
              <option value="">No comparison</option>
              {options}
            </select>
          </label>
        </div>
        {snapshot && ref && !compare(snapshot, ref) && (
          <p className="text-amber-500">
            Dates, universe, capital, costs or exposure differ.
          </p>
        )}
        <div className="overflow-auto">
          <table className="w-full text-xs text-right tabular-nums">
            <thead>
              <tr>
                {[
                  "Book",
                  "Equity",
                  "Return",
                  "Max DD",
                  "Fills",
                  "Funding",
                  "Costs",
                  "MC +50%",
                ].map((k) => (
                  <th className="p-2" key={k}>
                    {k}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {[snapshot, ref].map(
                (x, i) =>
                  x && (
                    <tr key={i} className="border-t border-border">
                      {[
                        x.state.book,
                        fmt(x.state.equity),
                        fmt(100 * (x.state.equity / x.state.spec.capital - 1)) +
                          "%",
                        fmt(x.state.max_drawdown_pct) + "%",
                        x.state.fills,
                        fmt(x.state.funding),
                        fmt(x.state.fees + x.state.slippage),
                        x.report?.results.gain_50 == null
                          ? "—"
                          : fmt(x.report.results.gain_50 * 100) + "%",
                      ].map((v, j) => (
                        <td key={j} className="whitespace-nowrap p-2">
                          {v}
                        </td>
                      ))}
                    </tr>
                  ),
              )}
            </tbody>
          </table>
        </div>
        {snapshot?.state.feed_error && (
          <p role="alert">{snapshot.state.feed_error}</p>
        )}
        {py && (
          <p className="text-xs text-text-muted">
            Python version {py.version.slice(0, 12)} · {py.window} bars · Open
            Hedges to inspect fills, positions and simulation settings.
          </p>
        )}
        {done && (
          <button
            className={btn}
            disabled={pending}
            onClick={() =>
              update(async () => {
                await post("simulate", {
                  book: current,
                  config: {
                    method: "block",
                    paths: 10000,
                    horizon: 365,
                    seed: 42,
                    block: 14,
                    floor_pct: 50,
                    drawdown_pct: 25,
                  },
                });
                setRun(await get(current));
              })
            }
          >
            Run Monte Carlo · 10,000 paths · 365 days
          </button>
        )}
        {snapshot?.report && <RiskReport r={snapshot.report} />}
      </div>
      <div className={section}>
        <h3 className="font-semibold">Walk-forward parameter search</h3>
        <p className="text-xs text-text-muted">
          Select a completed Python result. Each window tests up to 24
          combinations and the original settings on the training days. The best
          net return advances to the following unseen period. Both books start
          flat in each period and close at its end.
        </p>
        {done && py && (
          <div className="grid gap-3 sm:grid-cols-2 text-xs">
            <label>
              Grid of parameter values · JSON
              <textarea
                className={input + " font-mono"}
                rows={6}
                value={grid}
                onChange={(e) => setGrid(e.target.value)}
              />
            </label>
            <div className="grid grid-cols-2 gap-2 items-end">
              {Object.entries(folds).map(([k, v]) => (
                <label key={k}>
                  {k.replaceAll("_", " ")}
                  <input
                    className={input}
                    type="number"
                    value={v}
                    onChange={(e) =>
                      setFolds({ ...folds, [k]: +e.target.value })
                    }
                  />
                </label>
              ))}
              <button
                className={btn}
                disabled={pending}
                onClick={() =>
                  update(async () => {
                    await post("python_study", {
                      book: current,
                      config: { ...folds, grid: JSON.parse(grid) },
                    });
                    await refresh();
                  })
                }
              >
                Queue search
              </button>
            </div>
          </div>
        )}
        {studies.map((s) => (
          <details key={s.id} className="text-xs border-t border-border pt-3">
            <summary className="cursor-pointer">
              {s.book} · {s.status}{" "}
              {s.status === "completed" &&
                " · Held out " +
                  fmt(s.report.return_pct) +
                  "% · Fixed " +
                  fmt(s.report.fixed_pct) +
                  "%"}
            </summary>
            <p>{s.report.error}</p>
            {s.report.windows?.map((w) => (
              <div key={w.test_start} className="py-2">
                Trained from {w.train_start} · Tested {w.test_start} to{" "}
                {w.test_end} · Selected {fmt(w.test.return_pct)}% vs fixed{" "}
                {fmt(w.baseline.return_pct)}% · Drawdown{" "}
                {fmt(w.test.drawdown_pct)}%
                <pre className="overflow-auto">
                  {w.training
                    .map(
                      (x) =>
                        Object.keys(s.report.config.grid)
                          .map((k) => k + "=" + x.params[k])
                          .join(", ") +
                        "   " +
                        fmt(x.return_pct) +
                        "% training",
                    )
                    .join("\n")}
                </pre>
              </div>
            ))}
          </details>
        ))}
      </div>
    </div>
  );
}
