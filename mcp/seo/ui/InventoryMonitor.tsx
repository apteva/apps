import { useEffect, useState } from "react";
import type { LinkAccess } from "./BacklinkMonitor";

type Site = { id: number; host: string };
type Locale = { id: number; location_name: string; language_code: string };
type Settings = {
  enabled: boolean;
  frequency: string;
  refresh_day: number;
  keyword_limit: number;
  monthly_budget_usd: number;
  location_ids: number[];
};
type Run = {
  run_id: number;
  status: string;
  scheduled_for?: number;
  updated: number;
  observed_at?: number;
  message: string;
  keywords: number;
  total?: number;
  cost_usd: number;
  held_usd: number;
  cache_hit: boolean;
  estimated_traffic?: number;
  snapshot_id?: number;
};
type Market = { location: Locale; next_due?: number; latest?: Run; last_success?: Run };
type Status = {
  settings: Settings;
  markets: Market[];
  spent_usd: number;
  held_usd: number;
  estimated_cost_usd: number;
  pricing?: { task_micros: number; item_micros: number; batch: number };
  aggregate: {
    unique_keywords: number;
    estimated_traffic: number;
    markets_reporting: number;
    complete_markets: number;
    markets: number;
  };
};
type Props = Pick<LinkAccess, "api" | "callTool"> & {
  site: Site;
  domains: Site[];
  bound: boolean;
  updated: () => void;
};
const button = "rounded border border-border px-3 py-1.5 hover:bg-bg-hover disabled:opacity-50";
const field = "block mt-1 min-w-0 w-full rounded border border-border bg-bg-input px-2 py-1.5";
const muted = "text-xs text-text-dim";
const usd = (n: number) =>
  n.toLocaleString("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 6 });
const stamp = (ts?: number) =>
  ts ? new Date(ts * 1000).toISOString().slice(0, 16).replace("T", " ") + " UTC" : "—";
const locale = (l: Locale) => l.location_name + " · " + l.language_code.toUpperCase();
const active = (r?: Run) => r?.status === "running" || r?.status === "queued";
const delta = (n?: number) => (n == null ? "—" : (n > 0 ? "+" : "") + n.toLocaleString());
const coverage = (r: Run) => r.keywords.toLocaleString() + " / " + (r.total?.toLocaleString() ?? "?");

export default function InventoryMonitor({ site, domains, api, callTool, bound, updated }: Props) {
  const [status, setStatus] = useState<Status>();
  const [draft, setDraft] = useState<Settings>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [query, setQuery] = useState("");
  const [options, setOptions] = useState<Locale[]>([]);
  const [revision, setRevision] = useState(0);
  const [market, setMarket] = useState(0);
  const [confirm, setConfirm] = useState(0);
  const [notice, setNotice] = useState("");
  useEffect(() => {
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let polling = false;
    async function load() {
      try {
        const data = await callTool<Status>("domain_inventory_status", { domain_id: site.id }, c.signal);
        if (c.signal.aborted) return;
        setStatus(data);
        setDraft((old) => old ?? data.settings);
        if (data.markets.some((m) => active(m.latest))) {
          polling = true;
          timer = setTimeout(load, 3000);
        } else if (polling || revision) updated();
      } catch (e) {
        if (!c.signal.aborted) setError((e as Error).message);
      }
    }
    void load();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [callTool, site.id, revision, updated]);
  useEffect(() => {
    const c = new AbortController();
    const timer = setTimeout(
      () => {
        api<{ locations: Locale[] }>(
          "GET",
          "/locations",
          { provider: "dataforseo", search_engine: "google", q: query, limit: "500" },
          undefined,
          c.signal,
        )
          .then((r) => setOptions(r.locations ?? []))
          .catch((e) => {
            if (!c.signal.aborted) setError(e.message);
          });
      },
      query ? 200 : 0,
    );
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [api, query]);
  const [chosen, setChosen] = useState<Locale[]>([]);
  async function post(action: string, body: unknown) {
    setError("");
    setNotice("");
    setBusy(true);
    try {
      const data = await api<Status & { cache_hit?: boolean; joined?: boolean }>(
        "POST",
        `/domains/${site.id}/inventory/${action}`,
        {},
        body,
      );
      if (action === "settings") {
        setStatus(data);
        setDraft(data.settings);
        setNotice("Monitoring settings saved");
      } else if (data.cache_hit) setNotice("Reused a recent inventory at no charge");
      else if (data.joined) setNotice("This market is already refreshing. Check again when it finishes.");
      setConfirm(0);
      setRevision((n) => n + 1);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  if (!status || !draft) return <div role="status">{error || "Loading monitoring…"}</div>;
  const a = status.aggregate;
  const locations = new Map(
    [...chosen, ...options, ...status.markets.map((m) => m.location)].map((l) => [l.id, l]),
  );
  const selected = status.markets.find((m) => m.location.id === market) ?? status.markets[0];
  const dirty = JSON.stringify(status.settings) !== JSON.stringify(draft);
  const price = status.pricing;
  const estimate = !price
    ? status.estimated_cost_usd
    : draft.keyword_limit > 0
      ? (draft.location_ids.length *
          (price.task_micros * (1 + Math.ceil(draft.keyword_limit / price.batch)) +
            price.item_micros * (1 + draft.keyword_limit))) /
        1e6
      : draft.location_ids.length
        ? draft.monthly_budget_usd
        : 0;
  const latest = selected?.latest;
  const resume = latest && ["failed", "paused", "uncertain", "budget"].includes(latest.status);
  return (
    <section className="space-y-5 text-sm">
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div>
          <h3 className="font-semibold">Google keyword inventory</h3>
          <div className={muted}>
            DataForSEO · Organic desktop results ·{" "}
            {status.settings.enabled ? "Automatic refresh on" : "Automatic refresh off"}
          </div>
        </div>
        <button className={button} disabled={busy} onClick={() => setRevision((n) => n + 1)}>
          Check status
        </button>
      </div>
      {!bound && (
        <div role="status">
          Bind DataForSEO to enable paid inventory refreshes. Cached reports remain available.
        </div>
      )}
      <div className="grid grid-cols-2 xl:grid-cols-4 border border-border rounded gap-3 p-4">
        {[
          ["Unique keywords", a.unique_keywords.toLocaleString()],
          ["Estimated traffic", a.estimated_traffic.toLocaleString()],
          ["Complete markets", a.complete_markets + " / " + a.markets],
          ["Spent this month", usd(status.spent_usd) + " / " + usd(status.settings.monthly_budget_usd)],
        ].map(([label, value]) => (
          <div key={label}>
            <div className={muted}>{label}</div>
            <div className="font-semibold mt-1">{value}</div>
          </div>
        ))}
        <div className={muted + " col-span-full"}>
          Latest successful snapshots from {a.markets_reporting} of {a.markets} selected markets. Traffic is summed
          across markets.{" "}
          {status.held_usd > 0 && usd(status.held_usd) + " reserved for pending or unconfirmed charges."}
        </div>
      </div>
      <form
        className="border border-border rounded p-4 space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          void post("settings", draft);
        }}
      >
        <label className="flex items-center gap-2 font-medium">
          <input
            type="checkbox"
            checked={draft.enabled}
            disabled={!bound && !draft.enabled}
            onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
          />
          Automatic inventory refresh
        </label>
        <div className="grid grid-cols-2 xl:grid-cols-4 gap-3">
          <label>
            Frequency
            <select
              className={field}
              value={draft.frequency}
              onChange={(e) =>
                setDraft({
                  ...draft,
                  frequency: e.target.value,
                  refresh_day: e.target.value === "monthly" ? 28 : 1,
                })
              }
            >
              <option value="monthly">Monthly</option>
              <option value="weekly">Weekly</option>
              <option value="daily">Daily</option>
            </select>
          </label>
          {draft.frequency === "weekly" ? (
            <label>
              Weekday
              <select
                className={field}
                value={draft.refresh_day}
                onChange={(e) => setDraft({ ...draft, refresh_day: +e.target.value })}
              >
                {["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"].map((day, i) => (
                  <option key={day} value={i + 1}>
                    {day}
                  </option>
                ))}
              </select>
            </label>
          ) : draft.frequency === "monthly" ? (
            <label>
              Day of month
              <input
                type="number"
                min="1"
                max="28"
                required
                className={field}
                value={draft.refresh_day}
                onChange={(e) => setDraft({ ...draft, refresh_day: +e.target.value })}
              />
            </label>
          ) : (
            <div>Daily at 00:00 UTC</div>
          )}
          <label>
            Keywords per market
            <input
              type="number"
              min="0"
              max="10000000"
              required
              className={field}
              value={draft.keyword_limit}
              onChange={(e) => setDraft({ ...draft, keyword_limit: +e.target.value })}
            />
          </label>
          <label>
            Monthly cap (USD)
            <input
              type="number"
              min="0"
              step="0.000001"
              max="1000000"
              required
              className={field}
              defaultValue={draft.monthly_budget_usd}
              onChange={(e) => setDraft({ ...draft, monthly_budget_usd: +e.target.value })}
            />
          </label>
        </div>
        <div className={muted}>
          Set keywords to 0 for all available results. A $0 cap blocks paid work. Manual and scheduled inventories
          share this cap across markets. Schedules use UTC and are checked every 15 minutes.
        </div>
        <div className="flex flex-wrap gap-2">
          {draft.location_ids.map((id) => (
            <button
              type="button"
              className={button}
              key={id}
              onClick={() => setDraft({ ...draft, location_ids: draft.location_ids.filter((x) => x !== id) })}
            >
              {locations.has(id) ? locale(locations.get(id)!) : "Market " + id} ×
            </button>
          ))}
        </div>
        <div className="grid grid-cols-2 gap-3">
          <input
            aria-label="Find Google market"
            className={field}
            value={query}
            placeholder="Find a country or language"
            onChange={(e) => setQuery(e.target.value)}
          />
          <select
            aria-label="Add Google market"
            className={field}
            value=""
            onChange={(e) => {
              const l = locations.get(+e.target.value);
              if (l) {
                setChosen([...chosen, l]);
                setDraft({ ...draft, location_ids: [...draft.location_ids, l.id] });
              }
            }}
          >
            <option value="">Add market…</option>
            {options
              .filter((l) => !draft.location_ids.includes(l.id))
              .map((l) => (
                <option key={l.id} value={l.id}>
                  {locale(l)}
                </option>
              ))}
          </select>
        </div>
        <div className="flex flex-wrap gap-3 items-center">
          <button
            className={button}
            disabled={busy || !dirty || (draft.enabled && (!bound || !draft.location_ids.length))}
          >
            Save monitoring
          </button>
          <span className={muted}>
            Estimate per cycle {usd(estimate)}{" "}
            {draft.keyword_limit === 0 ? "(budget ceiling)" : "before cache reuse and budget limits"}
          </span>
        </div>
      </form>
      {error && (
        <div role="alert" className="text-red-500">
          {error}
        </div>
      )}
      {notice && <div role="status">{notice}</div>}
      {!selected ? (
        <div>Select a market and save monitoring to start. Sync locations in Settings if the list is empty.</div>
      ) : (
        <>
          <div className="space-y-2">
            <h3 className="font-semibold">Market history</h3>
            {status.markets.map((m) => (
              <button
                key={m.location.id}
                className={button + " w-full text-left space-y-1 " + (m === selected ? "bg-bg-hover" : "")}
                aria-pressed={m === selected}
                onClick={() => {
                  setMarket(m.location.id);
                  setConfirm(0);
                }}
              >
                <div className="flex justify-between gap-3 flex-wrap">
                  <strong>{locale(m.location)}</strong>
                  <span>
                    {m.latest ? m.latest.status + " · " + coverage(m.latest) + " keywords" : "No runs"}{" "}
                    {m.latest?.cache_hit && "· cached"}
                  </span>
                </div>
                <div className={muted}>
                  Last success {stamp(m.last_success?.observed_at)} · Next {stamp(m.next_due)}
                </div>
                {m.latest?.message && <div>{m.latest.message}</div>}
              </button>
            ))}
          </div>
          <div className="flex items-center gap-3 flex-wrap">
            {resume && confirm === latest.run_id ? (
              <>
                <span>
                  Check provider billing first. Retrying an uncertain page may incur another charge. Expired
                  checkpoints start a fresh inventory after 24 hours.
                </span>
                <button
                  className={button}
                  disabled={busy || dirty}
                  onClick={() =>
                    post("resume", {
                      location_id: selected.location.id,
                      run_id: latest.run_id,
                      confirm_retry: true,
                    })
                  }
                >
                  Confirm retry
                </button>
                <button className={button} onClick={() => setConfirm(0)}>
                  Cancel
                </button>
              </>
            ) : (
              <>
                <button
                  className={button}
                  disabled={!bound || busy || dirty || active(latest)}
                  onClick={() =>
                    resume ? setConfirm(latest.run_id) : post("refresh", { location_id: selected.location.id })
                  }
                >
                  {resume ? "Resume inventory" : "Refresh this market"}
                </button>
                <span className={muted}>{locale(selected.location)} · May use provider credit</span>
              </>
            )}
          </div>
          <InventoryReports
            key={selected.location.id}
            {...{ site, domains, callTool }}
            market={selected}
            revision={revision}
          />
        </>
      )}
    </section>
  );
}

const reports = {
  domain_inventory_history: "History",
  domain_keyword_changes: "Keyword changes",
  domain_page_changes: "Page changes",
  domain_keyword_opportunities: "Opportunities",
};
type Report = keyof typeof reports;
type Row = Run & {
  keyword: string;
  rank: number;
  url: string;
  previous_rank?: number;
  previous_url?: string;
  change: string;
  entered_top_3: number;
  entered_top_10: number;
  entered_top_20: number;
  page: string;
  keyword_change: number;
  traffic_change?: number;
  score: number;
  volume?: number;
  difficulty?: number;
  missing_referring_domains?: number;
  etv?: number;
};
type Results = {
  items: Row[];
  has_more: boolean;
  comparable?: boolean;
  traffic_change?: number;
  snapshots?: Run[];
};
function InventoryReports({
  site,
  domains,
  callTool,
  market,
  revision,
}: Pick<Props, "site" | "domains" | "callTool"> & { market: Market; revision: number }) {
  const [report, setReport] = useState<Report>("domain_inventory_history");
  const [offset, setOffset] = useState(0);
  const [run, setRun] = useState(0);
  const [rival, setRival] = useState(0);
  const [data, setData] = useState<Results>();
  const [error, setError] = useState("");
  const id = market.location.id;
  const history = report === "domain_inventory_history";
  const opp = report === "domain_keyword_opportunities";
  useEffect(() => {
    const c = new AbortController();
    setData(undefined);
    setError("");
    callTool<Results>(
      report,
      {
        domain_id: site.id,
        location_id: id,
        offset,
        limit: 25,
        ...(opp && rival ? { competitor_domain_id: rival } : {}),
        ...(run ? { run_id: run } : {}),
      },
      c.signal,
    )
      .then(setData)
      .catch((e) => {
        if (!c.signal.aborted) setError(e.message);
      });
    return () => c.abort();
  }, [
    id,
    site.id,
    report,
    run,
    offset,
    opp,
    rival,
    callTool,
    market.latest?.updated,
    market.latest?.status,
    revision,
  ]);
  return (
    <div className="space-y-3">
      <div className="flex gap-2 flex-wrap">
        {(Object.keys(reports) as Report[]).map((k) => (
          <button
            key={k}
            className={button + (report === k ? " bg-bg-hover font-semibold" : "")}
            aria-pressed={k === report}
            onClick={() => {
              setReport(k);
              setOffset(0);
              setRun(0);
            }}
          >
            {reports[k]}
          </button>
        ))}
      </div>
      {!!run && (
        <button
          className={button}
          onClick={() => {
            setRun(0);
            setOffset(0);
          }}
        >
          ← All runs
        </button>
      )}
      {opp && (
        <>
          <select
            aria-label="Compare competitor"
            className={field}
            value={rival}
            onChange={(e) => {
              setRival(+e.target.value);
              setOffset(0);
            }}
          >
            <option value={0}>No competitor comparison</option>
            {domains
              .filter((d) => d.id !== site.id)
              .map((d) => (
                <option key={d.id} value={d.id}>
                  {d.host}
                </option>
              ))}
          </select>
          <div className={muted}>
            Positions 4–20, sorted by rank, volume, difficulty, traffic potential, momentum and observed referring
            domain gaps. Link counts depend on cached coverage.
          </div>
        </>
      )}
      {data?.snapshots?.length === 2 && (
        <div className={muted}>
          {stamp(data.snapshots[1].observed_at)} → {stamp(data.snapshots[0].observed_at)} · Estimated traffic change{" "}
          {delta(data.traffic_change)}
        </div>
      )}
      {data?.comparable === false && !opp && (
        <p>
          New and lost keywords and page changes require two complete snapshots in this market. Overlapping rankings
          can still show movement.
        </p>
      )}
      {error && <div role="alert">{error}</div>}
      {data?.items.length === 0 && <div className={muted}>No results for this market yet.</div>}
      {data?.items.map((r, i) => (
        <div className="border-t border-border pt-2 break-words" key={i}>
          {history && !run ? (
            <>
              <div className="flex gap-3 flex-wrap items-center">
                <span>
                  {stamp(r.updated)} · {r.scheduled_for ? "Scheduled" : "Manual"} · {r.status} · {coverage(r)}{" "}
                  keywords · {r.cache_hit ? "Cached" : usd(r.cost_usd)}{" "}
                  {r.held_usd > 0 && " + " + usd(r.held_usd) + " held"}
                </span>
                {!!r.snapshot_id && (
                  <button
                    className={button}
                    onClick={() => {
                      setRun(r.run_id);
                      setOffset(0);
                    }}
                  >
                    View keywords
                  </button>
                )}
              </div>
              <div className={muted}>{r.message}</div>
            </>
          ) : report === "domain_page_changes" ? (
            <>
              <div>{r.page}</div>
              <div className={muted}>
                Keywords {delta(r.keyword_change)} · Estimated traffic {delta(r.traffic_change)}
              </div>
            </>
          ) : (
            <>
              <strong>{r.keyword}</strong> · {r.previous_rank && r.previous_rank + " → "}
              {r.rank ?? "—"} {r.change} {!!r.entered_top_3 && " · Top 3"} {!!r.entered_top_10 && " · Top 10"}{" "}
              {!!r.entered_top_20 && " · Top 20"}
              {opp && (
                <>
                  {" "}
                  · Score {r.score}{" "}
                  {r.missing_referring_domains != null &&
                    " · " + r.missing_referring_domains + " missing referring domains"}
                </>
              )}
              <div className={muted}>
                {r.url ?? r.previous_url} ·{" "}
                {opp || history ? (
                  <>
                    Volume {r.volume ?? "—"} · Difficulty {r.difficulty ?? "—"} · Estimated traffic {r.etv ?? "—"}
                  </>
                ) : (
                  "Traffic change " + delta(r.traffic_change)
                )}
              </div>
            </>
          )}
        </div>
      ))}
      {(offset > 0 || data?.has_more) && (
        <div className="flex items-center gap-3">
          <button className={button} disabled={!offset} onClick={() => setOffset(offset - 25)}>
            Previous
          </button>
          Page {offset / 25 + 1}
          <button className={button} disabled={!data?.has_more} onClick={() => setOffset(offset + 25)}>
            Next
          </button>
        </div>
      )}
    </div>
  );
}
