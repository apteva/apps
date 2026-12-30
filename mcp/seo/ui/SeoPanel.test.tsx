import { afterEach, beforeEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import SeoPanel from "./SeoPanel";

const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, {
  window, document: window.document, navigator: window.navigator,
  HTMLElement: window.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true,
});
const originalFetch = globalThis.fetch;
let root: Root;
let container: HTMLElement;
let requests: { tool: string; args: any; signal?: AbortSignal | null }[];
let delayed: ((tool: string, args: any) => Promise<any> | undefined) | undefined;
const domain = (id: number) => ({ id, host: `site${id}.test`, project_id: "p", created_at: "2026-01-01" });

beforeEach(() => {
  requests = [];
  delayed = undefined;
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const path = new URL(String(input), "http://localhost").pathname;
    const { tool = path.split("/").pop(), args = {} } = JSON.parse(String(init?.body || "{}"));
    requests.push({ tool, args: { ...Object.fromEntries(new URL(String(input), "http://localhost").searchParams), ...args }, signal: init?.signal });
    const pending = delayed?.(tool, args);
    // Deliberately ignore abort in the mock to exercise post-response guards.
    const value = pending ? await pending : ({
      providers: { providers: ["dataforseo", "yepapi"], default: "dataforseo" },
      locations: { locations: [] }, domains_list: [domain(1), domain(2)],
      keywords_list: [{ id: 1, text: "seo", location_id: 1, search_engine: "google" }],
      entities_list: [], content_opportunities: { items: [] },
      "keyword-metric-jobs": { jobs: [] }, settings: { enabled: true, monthly_budget_usd: 5, daily_depth: 20, weekly_depth: 100 },
      domains_get: { domain: domain(args.id), metrics: { organic_traffic: args.id * 100 } },
      rankings_for_domain: [], backlink_movement: { points: [], active_links: 0, lost_links: 0, net_change: 0 }, backlinks_list: [],
      keywords_get: { metrics: null }, rankings_for_keyword: [], "rank-tracking": { trackers: [] },
    } as Record<string, any>)[tool] ?? [];
    return new Response(JSON.stringify(value), { status: 200 });
  }) as typeof fetch;
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  globalThis.fetch = originalFetch;
});
async function mount() {
  await act(async () => { root.render(<SeoPanel appName="seo" installId={1} projectId="p" />); });
}
async function settle(ms: number) {
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, ms)); });
}
async function click(text: string) {
  const button = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === text);
  expect(button).toBeDefined();
  await act(async () => { button!.click(); });
}

test("overview skips hidden detail fetches and loads scope data once", async () => {
  await mount();
  for (const tool of ["providers", "locations", "domains_list", "keyword-metric-jobs", "settings"]) {
    expect(requests.filter((r) => r.tool === tool)).toHaveLength(1);
  }
  expect(requests.some((r) => ["domains_get", "rankings_for_domain", "backlink_movement", "keywords_get", "rank-tracking"].includes(r.tool))).toBe(false);
  await click("Domains");
  expect(requests.filter((r) => r.tool === "domains_get")).toHaveLength(1);
  expect(container.textContent).toContain("100");
});

test("late domain response cannot overwrite the new selection", async () => {
  let resolveOld!: (value: any) => void;
  const old = new Promise((resolve) => { resolveOld = resolve; });
  delayed = (tool, args) => tool === "domains_get" && args.id === 1 ? old : undefined;
  await mount();
  await click("Domains");
  // Domain rows include their host plus descriptive text.
  const second = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.includes("site2.test"));
  expect(second).toBeDefined();
  await act(async () => second!.click());
  expect(container.textContent).toContain("200");
  await act(async () => resolveOld({ metrics: { organic_traffic: 987654321 } }));
  expect(container.textContent).not.toContain("987,654,321");
  expect(container.textContent).toContain("200");
  expect(requests.find((r) => r.tool === "domains_get" && r.args.id === 1)?.signal?.aborted).toBe(true);
});

test("page SERP reads split more than 200 keyword IDs into valid batches", async () => {
  delayed = (tool) => tool === "rankings_for_domain"
    ? Promise.resolve(Array.from({ length: 201 }, (_, i) => ({
      id: i + 1, keyword_id: i + 1, rank_url: "https://site1.test/page", rank: 1, ts: 100,
    }))) : undefined;
  await mount();
  await click("Domains");
  const batches = requests.filter((r) => r.tool === "rankings_for_keywords");
  expect(batches.map((r) => r.args.keyword_ids.length)).toEqual([200, 1]);
});

test("changing engines does not reload provider settings or domain lists", async () => {
  await mount();
  await click("Keywords");
  const before = requests.length;
  await click("YouTube");
  const extra = requests.slice(before);
  expect(extra.some((r) => r.tool === "keywords_list" && r.args.search_engine === "youtube")).toBe(true);
  expect(extra.some((r) => ["providers", "locations", "domains_list", "settings"].includes(r.tool))).toBe(false);
});


test("domain refresh preserves its configured locale outside the loaded catalog", async () => {
  delayed = (tool) => {
    if (tool === "domains_list") return Promise.resolve([{ ...domain(1), default_location_id: 42 }]);
    if (tool === "locations") return Promise.resolve({ locations: [{
      id: 99, provider: "dataforseo", search_engine: "google", location_name: "Different country", language_code: "en",
    }] });
    return undefined;
  };
  await mount();
  await click("Domains");
  await click("Refresh metrics");
  expect(requests.find((r) => r.tool === "refresh")?.args.location_id).toBe("42");
});

test("partial keyword refresh is successful and explains unavailable fields", async () => {
  delayed = (tool) => tool === "refresh" ? Promise.resolve({
    status: "partial",
    available: ["volume"],
    unavailable: ["difficulty"],
    provider: "dataforseo",
    last_refreshed_at: 100,
  }) : undefined;
  await mount();
  await click("Keywords");
  await click("Refresh Metrics");
  expect(container.textContent).toContain("difficulty unavailable from provider");
  expect(container.textContent).not.toContain("500:");
});

// React loads before happy-dom's globals exist, so DOM input events do not
// reach onChange. Call the handler React attached instead.
async function type(input: Element, value: string) {
  // The key is shared by the whole tree; happy-dom hides it on <select>.
  const key = [input, input.parentElement!].flatMap((el) => Object.keys(el)).find((k) => k.startsWith("__reactProps$"))!;
  await act(async () => { (input as any)[key].onChange({ target: { value } }); });
}

const locales = [
  { id: 1, provider: "dataforseo", search_engine: "google", location_name: "Albania", country_iso: "AL", language_code: "sq" },
  { id: 2, provider: "dataforseo", search_engine: "google", location_name: "United Kingdom", country_iso: "GB", language_code: "en" },
  { id: 3, provider: "dataforseo", search_engine: "google", location_name: "United States", country_iso: "US", language_code: "en" },
];

test("explorer defaults to the project's usual locale, then US English", async () => {
  delayed = (tool) => tool === "locations" ? Promise.resolve({ locations: locales })
    : tool === "keywords_list" ? Promise.resolve([{ id: 1, text: "seo", location_id: 2, search_engine: "google" }]) : undefined;
  await mount();
  await click("Explorer");
  expect((container.querySelector("select") as HTMLSelectElement).value).toBe("2");
  await act(async () => root.unmount());
  root = createRoot(container);
  delayed = (tool) => tool === "locations" ? Promise.resolve({ locations: locales }) : tool === "keywords_list" ? Promise.resolve([]) : undefined;
  await mount();
  await click("Explorer");
  expect((container.querySelector("select") as HTMLSelectElement).value).toBe("3");
});

test("keyword list loads every page", async () => {
  delayed = (tool, args) => tool === "keywords_list" ? Promise.resolve(
    Array.from({ length: args.offset === 0 ? 1000 : 5 }, (_, i) => ({ id: args.offset + i + 1, text: `k${args.offset + i}`, location_id: 1, search_engine: "google" })),
  ) : undefined;
  await mount();
  expect(requests.filter((r) => r.tool === "keywords_list").map((r) => r.args.offset)).toContain(1000);
  await click("Keywords");
  expect(container.textContent).toContain("1,005 google keywords");
});

test("explorer tables have as many headings as cells", async () => {
  delayed = (tool) => tool === "locations" ? Promise.resolve({ locations: locales })
    : tool === "content_opportunities" ? Promise.resolve({ items: [{ provider: "dataforseo", location_id: 3, keyword: "k", location_name: "United States", metrics_status: "available", opportunity_score: 80, top10_count: 1, result_count: 2 }] })
    : tool === "keyword_ideas" ? Promise.resolve({ items: [{ keyword: "idea", volume: 700, difficulty: 22, cpc: 1.5, term_id: 9, in_project: false }] }) : undefined;
  await mount();
  await click("Explorer");
  await type(container.querySelector("textarea")!, "seed");
  await click("Find Ideas");
  const tables = Array.from(container.querySelectorAll("table"));
  expect(tables.length).toBe(2);
  for (const table of tables) {
    expect(table.querySelectorAll("tbody tr:first-child td").length).toBe(table.querySelectorAll("thead th").length);
  }
});

test("removing asks first and a failure is shown", async () => {
  delayed = (tool) => tool === "domains_remove" ? Promise.reject(new Error("remove failed")) : undefined;
  await mount();
  await click("Domains");
  await click("Remove");
  expect(requests.some((r) => r.tool === "domains_remove")).toBe(false);
  await click("Confirm remove");
  expect(requests.some((r) => r.tool === "domains_remove")).toBe(true);
  expect(container.textContent).toContain("remove failed");
});

test("a failed add keeps the form and shows the error", async () => {
  delayed = (tool) => tool === "domains_add" ? Promise.reject(new Error("host is not valid")) : undefined;
  await mount();
  await click("Domains");
  await click("Add domain");
  const input = container.querySelector('input[placeholder="example.com"]') as HTMLInputElement;
  await type(input, "bad host");
  await click("Add site");
  expect(container.textContent).toContain("host is not valid");
  expect((container.querySelector('input[placeholder="example.com"]') as HTMLInputElement).value).toBe("bad host");
});

const metricJob = (over: object) => ({
  id: 7, project_id: "p", provider: "dataforseo", search_engine: "google", location_id: 1, status: "running", phase: "volume",
  total_keywords: 4, completed_keywords: 0, incomplete_keywords: 0, volume_completed: 2, difficulty_completed: 0,
  volume_unavailable: 0, difficulty_unavailable: 0, created_at: 1, updated_at: 1, ...over,
});

test("a stopped bulk refresh can be resumed and is followed to the end", async () => {
  let status = "failed";
  delayed = (tool) => tool === "keyword-metric-jobs" ? Promise.resolve({ jobs: [metricJob({ status, last_error: "provider timeout" })] })
    : tool === "resume" ? (status = "running", Promise.resolve({ job_id: 7 }))
    : tool === "7" ? Promise.resolve(metricJob({ status: "completed", volume_completed: 4, difficulty_completed: 4 })) : undefined;
  await mount();
  await click("Keywords");
  expect(container.textContent).toContain("provider timeout");
  expect(container.textContent).toContain("25%");
  await click("Resume");
  expect(container.textContent).toContain("Refreshing 4 keywords");
  await settle(1200);
  expect(container.textContent).toContain("Refreshed metrics for 4 keywords");
  expect(container.textContent).not.toContain("provider timeout");
});

test("a refresh the provider had no data for does not ask to be resumed", async () => {
  delayed = (tool) => tool === "keyword-metric-jobs" ? Promise.resolve({ jobs: [metricJob({ status: "partial", phase: "provider_no_data" })] }) : undefined;
  await mount();
  await click("Keywords");
  expect(Array.from(container.querySelectorAll("button")).some((b) => b.textContent === "Resume")).toBe(false);
});

test("keywords show metrics and sort by them", async () => {
  const row = (id: number, text: string, volume: number | null, difficulty: number | null) =>
    ({ id, text, volume, difficulty, location_id: 1, search_engine: "google", metrics_fetched_at: Math.floor(Date.now() / 1000) });
  delayed = (tool) => tool === "keywords_list" ? Promise.resolve([row(1, "aa", null, null), row(2, "bb", 100, 60), row(3, "cc", 900, 70)]) : undefined;
  await mount();
  await click("Keywords");
  const order = () => Array.from(container.querySelectorAll("button")).map((b) => b.textContent || "").filter((t) => /^(aa|bb|cc)/.test(t)).map((t) => t.slice(0, 2));
  expect(order()).toEqual(["aa", "bb", "cc"]);
  expect(container.textContent).toContain("Vol 900 · KD 70");
  expect(container.textContent).toContain("1 of 3 have old or incomplete metrics");
  const sort = container.querySelector('select[aria-label="Sort keywords"]')!;
  await type(sort, "volume");
  expect(order()).toEqual(["cc", "bb", "aa"]);
  await type(sort, "difficulty");
  expect(order()).toEqual(["bb", "cc", "aa"]);
});

test("ideas show metrics, can be added, and say when they were reused", async () => {
  delayed = (tool) => tool === "locations" ? Promise.resolve({ locations: locales })
    : tool === "keyword_ideas" ? Promise.resolve({ cache_hit: true, fetched_at: 100, items: [
      { keyword: "idea", volume: 700, difficulty: 22, cpc: 1.5, term_id: 9, in_project: false },
      { keyword: "old", term_id: 10, in_project: true }] }) : undefined;
  await mount();
  await click("Explorer");
  await type(container.querySelector("textarea")!, "seed");
  await click("Find Ideas");
  expect(container.textContent).toContain("$1.50");
  expect(container.textContent).toContain("Fetch new data");
  await click("Add");
  expect(requests.find((r) => r.tool === "keywords_add_from_library")?.args.term_ids).toEqual([9]);
  expect(Array.from(container.querySelectorAll("button")).some((b) => b.textContent === "Add")).toBe(false);
  await click("Fetch new data");
  expect(requests.filter((r) => r.tool === "keyword_ideas").at(-1)?.args.force).toBe(true);
});

test("tracked results are searched on the server", async () => {
  await mount();
  await click("Explorer");
  await click("Tracked results");
  const before = requests.length;
  await type(container.querySelector('input[placeholder="Find a tracked result"]')!, "acme");
  await settle(400);
  expect(requests.slice(before).map((r) => [r.tool, r.args.query])).toEqual([["entities_list", "acme"]]);
});

const linkStatus = {
  run: {id: 4, own: true, status: "limited", updated_at: 1700000000, pages: 1, total: 3456, fetched: 1000, charged_usd: 0.06},
  settings: {monthly:false, monthly_budget_usd: 1, row_limit: 1000},
  spent_usd: 0.06, held_usd: 0, active: 820, referring_domains: 201,
};
test("backlinks show partial coverage, allow resume and compare cached articles without purchasing", async () => {
  delayed = tool => tool === "backlink_status" ? Promise.resolve(linkStatus)
    : tool === "backlink_referring_domains" ? Promise.resolve({items:[{domain:"source.test",links:3,follow:2,pages:2}]})
    : tool === "backlink_events" ? Promise.resolve({items:[{event:"recovered",source_url:"source",dest_url:"dest",observed_at:1700000000}]})
    : tool === "backlink_gaps" ? Promise.resolve({coverage:{complete:false}, competitor_coverage:{complete:true},items:[
      {keyword:"test term", missing_count:1, missing_domains:["example.test"], referring_domains:1, competitor_referring_domains:2}]})
    : undefined;
  await mount();
  await click("Domains");
  await click("Backlinks");
  expect(container.textContent).toContain("Partial · row limit");
  expect(container.textContent).toContain("source.test");
  await click("Change history");
  expect(container.textContent).toContain("Recovered");
  await click("Article gaps");
  const selector = Array.from(container.querySelectorAll("select")).find(el=>el.textContent?.includes("Select a tracked competitor"));
  await type(selector!, "2");
  expect(container.textContent).toContain("Coverage is incomplete");
  expect(container.textContent).toContain("example.test");
  expect(requests.find(r=>r.tool==="backlink_gaps")?.args).toMatchObject({domain_id:1,competitor_domain_id:2,_project_id:"p"});
  expect(requests.some(r=>r.tool==="refresh"||r.tool==="resume")).toBe(false);
  await click("Resume import");
  expect(requests.filter(r=>r.tool==="resume")).toHaveLength(1);
});

test("backlink settings are opt-in and separate from rank tracking", async () => {
  delayed = tool => tool==="backlink_status" || tool==="settings" ? Promise.resolve(linkStatus)
    : tool==="backlink_referring_domains" ? Promise.resolve({items:[]}) : undefined;
  await mount();
  await click("Domains");
  await click("Backlinks");
  const toggle = container.querySelector<HTMLInputElement>('form input[type="checkbox"]')!;
  expect(toggle.checked).toBe(false);
  await act(async()=>toggle.click());
  expect(toggle.checked).toBe(true);
  await act(async () => { toggle.closest("form")!.dispatchEvent(new window.Event("submit", { bubbles:true, cancelable:true }) as unknown as Event); });
  expect(container.textContent).toContain("Settings saved");
  expect(requests.some(r=>r.tool==="refresh")).toBe(false);
});

test("monitoring surfaces partial coverage and billing review without a paid request", async () => {
  const market = { id: 21, location_name: "Ireland", language_code: "en" };
  delayed = (tool) => {
    if (tool === "domain_inventory_status") return Promise.resolve({
      settings: { enabled: false, location_ids: [21], frequency: "monthly", refresh_day: 28, keyword_limit: 1000, monthly_budget_usd: 1 },
      markets: [{ location: market, latest: { run_id: 7, status: "uncertain", keywords: 10, total: 40, message: "Check provider billing" } }],
      aggregate: { unique_keywords: 8, estimated_traffic: 4, markets_reporting: 1, complete_markets: 0, markets: 1 },
      estimated_cost_usd: 0.14412, spent_usd: 0.012, held_usd: 0.132,
    });
    if (tool === "domain_inventory_history" || tool === "domain_keyword_changes") return Promise.resolve({ items: [], comparable: false });
    return undefined;
  };
  await mount();
  await click("Domains");
  await click("Monitoring");
  expect(container.textContent).toContain("Automatic refresh off");
  expect(container.textContent).toContain("Ireland");
  expect(container.textContent).toContain("10 / 40 keywords");
  expect(container.textContent).toContain("Check provider billing");
  await click("Keyword changes");
  expect(container.textContent).toContain("two complete snapshots");
  expect(requests.find(r => r.tool === "domain_keyword_changes")?.args.location_id).toBe(21);
  await click("Resume inventory");
  expect(container.textContent).toContain("Confirm retry");
  expect(requests.some(r => r.tool === "refresh" || r.tool === "resume")).toBe(false);
});

test("domain market selection scopes both cached rankings and metrics", async () => {
  delayed = tool => tool === "locations" ? Promise.resolve({ locations: [
    { id: 87, provider: "dataforseo", search_engine: "google", location_name: "Ireland", language_code: "en" },
  ] }) : undefined;
  await mount();
  await click("Domains");
  const select = container.querySelector("#seo-domain-market") as HTMLSelectElement;
  await act(async () => { select.value = "87"; select.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event); });
  for (const tool of ["domains_get", "rankings_for_domain"]) {
    expect(requests.filter(r=>r.tool === tool).at(-1)?.args.location_id).toBe(87);
  }
  expect(requests.some(r=>r.tool==="refresh")).toBe(false);
});
