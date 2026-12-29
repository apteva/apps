import { useEffect, useState } from "react";

type Site = { id: number; host: string };
type Policy = { row_limit: number; monthly_budget_usd: number; monthly: boolean; last_month?: string };
type Run = {
  id: number;
  own: boolean;
  status: string;
  updated_at: number;
  fetched: number;
  total: number | null;
  pages: number;
  message?: string;
  charged_usd: number;
  held_usd: number;
};
type Status = {
  settings: Policy;
  run: Run;
  active: number;
  referring_domains: number;
  spent_usd: number;
  held_usd: number;
};
export type LinkAccess = {
  api<T>(
    method: string,
    path: string,
    params?: Record<string, string>,
    body?: unknown,
    signal?: AbortSignal,
  ): Promise<T>;
  callTool<T>(name: string, args?: Record<string, unknown>, signal?: AbortSignal): Promise<T>;
  provider: string;
  reload(domainId: number, signal?: AbortSignal): Promise<void>;
};
type Props = LinkAccess & { site: Site; domains: Site[] };
const button = "rounded border border-border px-3 py-1.5 hover:bg-bg-hover disabled:opacity-50";
const field = "block w-full min-w-0 mt-1 rounded bg-bg-input text-text border border-border px-2 py-1.5";
const money = (dollars: number) =>
  dollars.toLocaleString("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 6 });
const stamp = (ts: number) => new Date(ts * 1000).toLocaleString();
const labels: Record<string, string> = {
  running: "Importing",
  limited: "Partial · row limit",
  budget: "Partial · budget limit",
  paused: "Paused",
  failed: "Interrupted",
  complete: "Complete",
};

export default function BacklinkMonitor(props: Props) {
  const { site, api, callTool, provider, reload } = props;
  const [data, setData] = useState<Status>();
  const [draft, setDraft] = useState<Policy>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [tick, setTick] = useState(0);
  const dfs = provider === "dataforseo";
  const running = data?.run.status === "running";
  const run = data?.run;

  useEffect(() => {
    if (!dfs) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const response = await callTool<Status>("backlink_status", { domain_id: site.id }, signal);
        if (signal.aborted) return;
        setData(response);
        setDraft((old) => old ?? response.settings);
        if (response.run.status === "running") timer = setTimeout(read, 2000);
        else if (response.run.id) await reload(site.id, signal);
      } catch (e) {
        if (!signal.aborted) setError((e as Error).message);
      }
    }
    void read();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [dfs, callTool, site.id, reload, tick]);

  async function submit(action: "refresh" | "settings" | "resume", force = false) {
    setBusy(true);
    setNote("");
    setError("");
    try {
      const result = await api<Status & { cache_hit?: boolean; joined?: boolean }>(
        "POST",
        `/domains/${site.id}/backlinks/${action}`,
        { provider, ...(force ? { force: "true" } : {}) },
        action === "settings" ? draft : undefined,
      );
      if (action === "settings") {
        setDraft(result.settings);
        setData(result);
        setNote("Settings saved");
      } else {
        setNote(
          result.cache_hit
            ? "Reused recent data at no charge."
            : result.joined
              ? "Following an existing import."
              : "Refresh requested",
        );
        if (!dfs) await reload(site.id);
      }
      setTick((n) => n + 1);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const dirty =
    draft &&
    data &&
    (draft.row_limit !== data.settings.row_limit ||
      draft.monthly !== data.settings.monthly ||
      draft.monthly_budget_usd !== data.settings.monthly_budget_usd);
  const disabled = busy || running || !!dirty || !provider || (dfs && !data);
  return (
    <div className="space-y-4 text-sm">
      <section className="border border-border rounded p-4 space-y-3">
        <div className="flex flex-wrap gap-2 justify-between items-center">
          <h3 className="font-semibold">
            {dfs ? "DataForSEO imports" : provider ? "YepAPI import" : "Cached backlinks"}
          </h3>
          <div className="flex flex-wrap gap-2">
            {run?.own && !running && run.status !== "complete" && (
              <button type="button" className={button} disabled={disabled} onClick={() => submit("resume")}>
                Resume import
              </button>
            )}
            <button type="button" className={button} disabled={disabled} onClick={() => submit("refresh")}>
              Refresh backlinks
            </button>
            {run?.id && !running ? (
              <button type="button" className={button} disabled={disabled} onClick={() => submit("refresh", true)}>
                Start fresh import
              </button>
            ) : null}
          </div>
        </div>
        {dfs && data && run && draft ? (
          <>
            <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
              {[
                ["Last import", labels[run.status] || "No import yet"],
                [
                  "Rows fetched",
                  run.id ? `${run.fetched.toLocaleString()} / ${run.total?.toLocaleString() ?? "?"}` : "—",
                ],
                ["Active referring domains", data.referring_domains.toLocaleString()],
                ["Spent this month", `${money(data.spent_usd)} / ${money(data.settings.monthly_budget_usd)}`],
              ].map(([label, value]) => (
                <div key={label}>
                  <div className="text-xs text-text-dim">{label}</div>
                  <div className="font-medium mt-1">{value}</div>
                </div>
              ))}
            </div>
            {running && (
              <progress
                aria-label="Backlink import progress"
                className="w-full"
                max={run.total || 1}
                value={run.total ? run.fetched : undefined}
              />
            )}
            {run.id > 0 && (
              <div className="text-xs text-text-dim">
                {stamp(run.updated_at)} ·{" "}
                {run.own
                  ? `${run.pages} ${run.pages === 1 ? "page" : "pages"} · ${money(run.charged_usd)} charged`
                  : "Shared import"}
                {run.message && <div className="mt-1">{run.message}</div>}
              </div>
            )}
            {data.held_usd > 0 && <div>{money(data.held_usd)} reserved for pending or unconfirmed requests.</div>}
            <form
              className="border-t border-border pt-3 space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                void submit("settings");
              }}
            >
              <div className="flex flex-wrap gap-3 items-end">
                <label className="text-xs flex-1">
                  Rows per import (0 for all)
                  <input
                    className={field}
                    type="number"
                    min="0"
                    max="1000000000"
                    required
                    value={Number.isNaN(draft.row_limit) ? "" : draft.row_limit}
                    onChange={(e) => setDraft({ ...draft, row_limit: e.target.valueAsNumber })}
                  />
                </label>
                <label className="text-xs flex-1">
                  Monthly cap (USD)
                  <input
                    className={field}
                    type="number"
                    min="0"
                    max="1000000"
                    step="0.000001"
                    required
                    value={Number.isNaN(draft.monthly_budget_usd) ? "" : draft.monthly_budget_usd}
                    onChange={(e) => setDraft({ ...draft, monthly_budget_usd: e.target.valueAsNumber })}
                  />
                </label>
                <label className="flex items-center gap-2 py-1.5">
                  <input
                    type="checkbox"
                    checked={draft.monthly}
                    onChange={(e) => setDraft({ ...draft, monthly: e.target.checked })}
                  />
                  Refresh monthly
                </label>
                <button type="submit" className={button} disabled={busy || !dirty}>
                  Save settings
                </button>
              </div>
              <p className="text-xs text-text-dim">
                Applies to {site.host} in this project. A full 1,000-row page costs about $0.06. Schedules run once
                per UTC month. The first check is within 15 minutes of enabling. A $0 cap stops new paid calls.
              </p>
            </form>
          </>
        ) : (
          <p className="text-text-dim">
            {dfs
              ? "Loading import settings…"
              : provider
                ? "Manual, single-page refresh of up to 100 links. DataForSEO budgets and schedules do not apply."
                : "Connect a provider in Settings to refresh links."}
          </p>
        )}
        {note && <p role="status">{note}</p>}
        {error && (
          <div role="alert">
            {error}{" "}
            <button
              type="button"
              className={button}
              onClick={() => {
                setError("");
                setTick((n) => n + 1);
              }}
            >
              Reload status
            </button>
          </div>
        )}
      </section>
      <LinkReports {...props} revision={`${tick}:${run?.status}`} />
    </div>
  );
}

type Evidence = { complete: boolean; stale?: boolean; status: string; fetched?: number; total?: number };
type Source = { domain: string; links: number; pages: number; follow: number };
type Change = { event: string; observed_at: number; source_url: string; dest_url: string };
type Gap = {
  page_url: string;
  competitor_page_url: string;
  keyword?: string;
  rank?: number;
  competitor_rank?: number;
  referring_domains: number;
  competitor_referring_domains: number;
  missing_count: number;
  missing_domains: string[];
  location_id?: number;
  device?: string;
};
type Report = {
  items: (Source | Change | Gap)[];
  total?: number;
  coverage?: Evidence;
  competitor_coverage?: Evidence;
};
const tabs = { referring_domains: "Referring domains", events: "Change history", gaps: "Article gaps" };
const pageSize = 10;
const eventNames: Record<string, string> = {
  first_seen_lost: "First seen lost",
  discovered: "Discovered",
  lost: "Lost",
  recovered: "Recovered",
};

function LinkReports({ site, domains, provider, callTool, revision }: Props & { revision: string }) {
  const [tab, setTab] = useState<keyof typeof tabs>("referring_domains");
  const [offset, setOffset] = useState(0);
  const [rival, setRival] = useState(0);
  const [pages, setPages] = useState({ page_url: "", competitor_page_url: "" });
  const [query, setQuery] = useState(pages);
  const [report, setReport] = useState<Report>();
  const [error, setError] = useState("");
  const gaps = tab === "gaps";
  useEffect(() => {
    setReport(undefined);
    setError("");
    if (gaps && !rival) return;
    const controller = new AbortController();
    const { signal } = controller;
    void callTool<Report>(
      `backlink_${tab}`,
      {
        domain_id: site.id,
        provider: provider || "dataforseo",
        offset,
        limit: pageSize,
        ...(gaps ? { competitor_domain_id: rival, ...query } : {}),
      },
      signal,
    )
      .then((response) => {
        if (!signal.aborted) setReport(response);
      })
      .catch((e) => {
        if (!signal.aborted) setError(e.message);
      });
    return () => controller.abort();
  }, [callTool, site.id, provider, tab, gaps, rival, query, revision, offset]);
  return (
    <section className="rounded border border-border p-4 space-y-3">
      <div className="flex gap-4 flex-wrap">
        {(Object.keys(tabs) as (keyof typeof tabs)[]).map((id) => (
          <button
            key={id}
            type="button"
            aria-pressed={tab === id}
            className={tab === id ? "font-semibold border-b-2 border-accent pb-1" : "text-text-dim pb-1"}
            onClick={() => {
              setTab(id);
              setOffset(0);
            }}
          >
            {tabs[id]}
          </button>
        ))}
      </div>
      {tab === "events" && (
        <p className="text-xs text-text-dim">
          Dates show when the app observed a change. Initial discoveries can include older links.
        </p>
      )}
      {gaps && (
        <form
          className="space-y-2"
          onSubmit={(e) => {
            e.preventDefault();
            setOffset(0);
            setQuery({ ...pages });
          }}
        >
          <label>
            Compare with
            <select
              className={field}
              value={rival}
              onChange={(e) => {
                setRival(Number(e.target.value));
                setOffset(0);
                setQuery({ page_url: "", competitor_page_url: "" });
                setPages({ page_url: "", competitor_page_url: "" });
              }}
            >
              <option value="0">Select a tracked competitor</option>
              {domains
                .filter((d) => d.id !== site.id)
                .map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.host}
                  </option>
                ))}
            </select>
          </label>
          <p className="text-xs text-text-dim">
            Match the top pages for shared Google keywords or enter two URLs. Pairs with the most missing referring
            domains appear first.
          </p>
          <div className="flex flex-wrap items-end gap-2">
            <label className="flex-1 text-xs">
              Your page
              <input
                className={field}
                type="url"
                required={!!pages.competitor_page_url}
                value={pages.page_url}
                onChange={(e) => setPages({ ...pages, page_url: e.target.value })}
              />
            </label>
            <label className="flex-1 text-xs">
              Competitor page
              <input
                className={field}
                type="url"
                required={!!pages.page_url}
                value={pages.competitor_page_url}
                onChange={(e) => setPages({ ...pages, competitor_page_url: e.target.value })}
              />
            </label>
            <button type="submit" className={button} disabled={!rival}>
              Compare
            </button>
          </div>
          {report?.coverage &&
            [report.coverage, report.competitor_coverage].some((c) => !c?.complete || c.stale) && (
              <p role="status">
                Coverage is incomplete or dated. A gap means the referring domain is missing from this cache.
              </p>
            )}
        </form>
      )}
      {error ? (
        <p role="alert">{error}</p>
      ) : gaps && !rival ? null : !report ? (
        <p>Loading cached data…</p>
      ) : !report.items.length ? (
        <p className="text-text-dim">
          {gaps ? "No matching pages. Try two URLs or refresh rankings." : "No cached results on this page."}
        </p>
      ) : (
        <div className="divide-y divide-border">
          {report.items.map((row, i) => (
            <div className="py-2 break-words" key={i}>
              {"domain" in row ? (
                <div className="flex flex-wrap justify-between gap-2">
                  <span>{row.domain}</span>
                  <span className="text-text-dim">
                    {row.links} links · {row.follow} follow · {row.pages} pages
                  </span>
                </div>
              ) : "event" in row ? (
                <>
                  <div className="font-medium">
                    {eventNames[row.event]} · {stamp(row.observed_at)}
                  </div>
                  <div className="text-xs break-all">
                    {row.source_url} → {row.dest_url}
                  </div>
                </>
              ) : (
                <>
                  <div className="flex flex-wrap justify-between gap-2 font-medium">
                    <span>{row.keyword || "Page comparison"}</span>
                    <span>{row.missing_count} missing domains</span>
                  </div>
                  <div className="text-xs text-text-dim">
                    {row.keyword &&
                      `Location ${row.location_id} · ${row.device} · ranks ${row.rank} vs ${row.competitor_rank} · `}
                    {row.referring_domains} vs {row.competitor_referring_domains} referring domains
                  </div>
                  <div className="text-xs break-all my-1">
                    {row.page_url} ↔ {row.competitor_page_url}
                  </div>
                  <div className="text-xs">
                    {row.missing_domains.join(", ")}
                    {row.missing_count > row.missing_domains.length ? " …" : ""}
                  </div>
                </>
              )}
            </div>
          ))}
        </div>
      )}
      {(offset > 0 || (report?.items.length ?? 0) >= pageSize) && (
        <div className="flex gap-2">
          <button className={button} disabled={!offset} onClick={() => setOffset(offset - pageSize)}>
            Previous
          </button>
          <button
            className={button}
            disabled={
              !report ||
              report.items.length < pageSize ||
              (report.total != null && offset + pageSize >= report.total)
            }
            onClick={() => setOffset(offset + pageSize)}
          >
            Next
          </button>
        </div>
      )}
    </section>
  );
}
