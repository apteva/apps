import { afterEach, beforeEach, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "fs";
import { join } from "path";
import { Window } from "happy-dom";
import { act } from "react";

const window = new Window({ url: "http://localhost" });
// happy-dom builds selector errors from its window, which has no SyntaxError here.
(window as any).SyntaxError = SyntaxError;
Object.assign(globalThis, {
  window, document: window.document, navigator: window.navigator,
  HTMLElement: window.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true,
});
const { createRoot } = await import("react-dom/client");
const { default: DatabasePanel, initialNav } = await import("./DatabasePanel");
const { default: DatabaseHealthWidget } = await import("./DatabaseHealthWidget");
const { default: SlowQueriesWidget } = await import("./SlowQueriesWidget");
const { buildWhere } = await import("./lib");
const originalFetch = globalThis.fetch;

let root: ReturnType<typeof createRoot>;
let host: HTMLElement;
let calls: Array<{ op: string; args: Record<string, unknown> }>;

const now = new Date().toISOString();
const collections = [
  { name: "leads", fields: [{ name: "id", type: "integer" }, { name: "email", type: "text" }, { name: "status", type: "text", nullable: true }, { name: "score", type: "number" }, { name: "extra", type: "json", nullable: true }], primaryKey: ["id"], indexes: [{ name: "by_status", fields: [{ field: "status" }] }] },
  { name: "calls", fields: [{ name: "id", type: "integer" }, { name: "lead_id", type: "integer" }], primaryKey: ["id"], indexes: [] },
];
const realtime = { enabled: false };
const responses: Record<string, (args: Record<string, unknown>) => unknown> = {
  databases_list: () => [{ id: "1", name: "crm", adapter: "aptevadb" }, { id: "2", name: "logs", adapter: "sqlite" }],
  backups_list: () => ({ dir: "/data/backups", keep: 7, schedule: "03:00", backups: [
    { id: "b2", kind: "incremental", state: "failed", started: now, bytes: 0, error: "disk full", databases: [], skipped: [] },
    { id: "b1", kind: "full", state: "done", started: now, finished: now, bytes: 4096, databases: [{ name: "crm" }], skipped: [], label: "before import" },
  ] }),
  collection_stats: (a) => ({
    database: a.database, adapter: "aptevadb", bytes: a.database === "crm" ? 2_000_000 : 50_000, measuredAt: now, tookMs: 3,
    collections: a.database === "crm"
      ? [{ name: "leads", records: "1200", fields: 3, indexes: 1, avgRecordBytes: 300, estimatedBytes: 360000 }, { name: "calls", records: "90", fields: 2, indexes: 0, avgRecordBytes: 80, estimatedBytes: 7200 }]
      : [],
  }),
  slow_queries_list: (a) => ({ total: 2, thresholdMs: 500, kept: 300, entries: [
    { id: 1, at: now, op: "find", database: "crm", collection: "calls", caller: "agent 12", totalMs: 1800, waitMs: 0, where: ["lead_id eq"], rows: 4, plan: { indexed: false } },
    { id: 2, at: now, op: "aggregate", database: "logs", collection: "events", caller: "app", totalMs: 700, waitMs: 0, where: ["kind eq"], rows: 1, plan: { indexed: true, index: "by_kind" } },
  ].filter((e) => !a.database || e.database === a.database) }),
  collections_list: () => collections,
  find: () => ({ records: [{ id: 1, email: "a@example.test", status: "new", score: 5, extra: { a: 1 }, _version: 7 }], hasMore: false }),
  count: () => ({ count: "1" }),
  explain: () => ({ index: "by_status" }),
  realtime_describe: () => ({ ...realtime }),
  realtime_configure: (a) => { realtime.enabled = !!a.enabled; return { ...realtime }; },
  update: () => ({ affected: 1 }),
  aggregate: () => ({ rows: [{ phone: "0612345678", year: 2026, records: "12345" }] }),
  settings_describe: () => ({ slowQueryMs: 500, slowQueriesKept: 300, backup: { dir: "/data/backups", keep: 7, schedule: "03:00", maxBytesPerSecond: 0 }, engines: [] }),
  engines_list: () => ({ engines: [{ name: "local", available: true, bytes: 2050000, databases: [
    { id: "1", name: "crm", adapter: "aptevadb", open: true, bytes: 2_000_000 },
    { id: "2", name: "logs", adapter: "sqlite", open: true, bytes: 50_000 },
  ] }], moves: [] }),
  slow_queries_clear: () => ({ cleared: true }),
};
const twoDatabases = responses.databases_list;

beforeEach(() => {
  calls = [];
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://localhost");
    const op = url.pathname.split("/").pop() || "";
    const args = init?.body ? JSON.parse(String(init.body)) : {};
    calls.push({ op, args });
    const handler = responses[op];
    if (!handler) return new Response(JSON.stringify({ error: { message: `no mock for ${op}` } }), { status: 500 });
    return new Response(JSON.stringify(handler(args)), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  host = document.createElement("div") as unknown as HTMLElement;
  document.body.appendChild(host as never);
  root = createRoot(host as never);
});

afterEach(async () => {
  await act(async () => root.unmount());
  (host as unknown as { remove: () => void }).remove();
  globalThis.fetch = originalFetch;
});

async function settle() {
  for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
}
async function mount() {
  await act(async () => root.render(<DatabasePanel projectId="p1" installId={9} />));
  await settle();
}
async function click(text: string) {
  const el = [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === text);
  if (!el) throw new Error(`no button "${text}" in: ${host.textContent?.slice(0, 400)}`);
  await act(async () => (el as unknown as HTMLButtonElement).click());
  await settle();
}

test("overview shows totals, attention and database cards", async () => {
  await mount();
  const text = host.textContent || "";
  expect(text).toContain("2 databases");
  expect(text).toContain("Records1,290");
  expect(text).toContain("The last backup failed: disk full");
  expect(text).toContain("1 slow query in the last day read every record");
  expect(text).toContain("leads");
  expect(host.querySelectorAll("tbody tr").length).toBe(2);
  expect(calls.filter((c) => c.op === "collection_stats").map((c) => c.args.database).sort()).toEqual(["crm", "logs"]);
});

test("data tab lists collections with counts and shows records", async () => {
  await mount();
  await click("Data");
  const text = host.textContent || "";
  expect(text).toContain("1,200 records");
  expect(text).toContain("a@example.test");
  expect(calls.some((c) => c.op === "find" && c.args.collection === "leads")).toBe(true);
});

test("indexes view suggests the scanned filter", async () => {
  await mount();
  await click("Data");
  const select = host.querySelector('select[aria-label="Collection"]') as unknown as HTMLSelectElement;
  await act(async () => {
    select.value = "calls";
    select.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  await settle();
  await click("Indexes");
  expect(host.textContent).toContain("lead_id eq");
  expect(host.textContent).toContain("full scan");
});

test("performance tab compares collections and clears the log in two steps", async () => {
  await mount();
  await click("Performance");
  const text = host.textContent || "";
  expect(text).toContain("crm.calls");
  expect(text).toContain("≈352 KiB");
  expect(text).toContain("agent 12");
  await click("Clear");
  expect(calls.some((c) => c.op === "slow_queries_clear")).toBe(false);
  await click("Clear log");
  expect(calls.some((c) => c.op === "slow_queries_clear")).toBe(true);
});

test("performance database filter also filters the collections", async () => {
  await mount();
  await click("Performance");
  expect(host.textContent).toContain("crm.calls");
  const select = host.querySelector('select[aria-label="Filter by database"]') as unknown as HTMLSelectElement;
  await act(async () => {
    select.value = "logs";
    select.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  await settle();
  expect(host.textContent).not.toContain("crm.calls");
  expect(host.textContent).not.toContain("agent 12");
  expect(host.textContent).toContain("Collections in logs");
});

test("backups and settings tabs render", async () => {
  await mount();
  await click("Backups");
  expect(host.textContent).toContain("before import");
  expect(host.textContent).toContain("disk full");
  await click("Settings");
  expect(host.textContent).toContain("Drop crm");
  expect(host.textContent).toContain("daily at 03:00 UTC");
});

test("panel sources use no bracket Tailwind classes", () => {
  const dir = import.meta.dir;
  const offenders: string[] = [];
  for (const file of readdirSync(dir).filter((f) => /\.(tsx|ts)$/.test(f) && !f.includes(".test."))) {
    const src = readFileSync(join(dir, file), "utf8");
    for (const m of src.matchAll(/["`]([^"`\n]*)["`]/g)) {
      for (const token of m[1].split(/\s+/)) {
        if (/^[a-z:-]+-\[[^\]]+\]$/.test(token)) offenders.push(`${file}: ${token}`);
      }
    }
  }
  expect(offenders).toEqual([]);
});

const DEAD_CLASSES = ["h-64", "w-80", "align-top", "border-red/20", "hover:bg-red/15"];
test("panel sources avoid classes the dashboard does not ship", () => {
  const dir = import.meta.dir;
  for (const file of readdirSync(dir).filter((f) => /\.tsx$/.test(f) && !f.includes(".test."))) {
    const words = readFileSync(join(dir, file), "utf8").split(/[\s"'`{}]+/);
    expect({ file, found: DEAD_CLASSES.filter((c) => words.includes(c)) }).toEqual({ file, found: [] });
  }
});

async function type(label: string, value: string) {
  const el = host.querySelector(`[aria-label="${label}"]`) as any;
  if (!el) throw new Error(`no field "${label}"`);
  await act(async () => {
    const proto = Object.getPrototypeOf(el);
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new window.Event(el.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
  });
  await settle();
}
async function editFirstRecord() {
  await mount();
  await click("Data");
  await act(async () => (host.querySelector("tbody tr") as any).click());
  await settle();
  await click("Edit");
}

test("editing sends only the changed fields with the version read", async () => {
  await editFirstRecord();
  await type("status", "won");
  await click("Save changes");
  expect(calls.find((c) => c.op === "update")?.args).toEqual({ database: "crm", collection: "leads", key: { id: 1 }, set: { status: "won" }, ifVersion: 7 });
});

test("editing refuses a cleared number and broken JSON", async () => {
  await editFirstRecord();
  await type("score", "");
  await click("Save changes");
  expect(host.textContent).toContain("score needs a number");
  await type("score", "6");
  await type("extra", "{a:");
  await click("Save changes");
  expect(host.textContent).toContain("extra needs valid JSON");
  expect(calls.some((c) => c.op === "update")).toBe(false);
});

test("Escape keeps a dialog that has typed input", async () => {
  const escape = async () => { await act(async () => { document.dispatchEvent(new window.KeyboardEvent("keydown", { key: "Escape" }) as any); }); };
  await editFirstRecord();
  await type("status", "won");
  await escape();
  expect(host.querySelector("[role=dialog]")).not.toBeNull();
  await click("Cancel");
  await click("Edit");
  await escape();
  expect(host.querySelector("[role=dialog]")).toBeNull();
});

test("in-list filters trim their values", () => {
  expect(buildWhere([{ field: "status", op: "in", value: "green, red," }], [{ name: "status", type: "text" }])).toEqual({ field: "status", op: "in", value: ["green", "red"] });
});

test("the Live button never turns capture off", async () => {
  realtime.enabled = true;
  responses.databases_list = () => [{ id: "1", name: "crm", adapter: "aptevadb" }];
  try {
    await mount();
    await click("Data");
    const button = [...host.querySelectorAll("button")].find((b) => b.title === "Stop following changes on this page") as any;
    await act(async () => button.click());
    await settle();
    expect(host.textContent).toContain("Paused");
    expect(calls.some((c) => c.op === "realtime_configure")).toBe(false);
    await click("Settings");
    await click("Turn off");
    expect(calls.some((c) => c.op === "realtime_configure")).toBe(false);
    expect(host.textContent).toContain("change history is deleted");
  } finally {
    realtime.enabled = false;
    responses.databases_list = twoDatabases;
  }
});

test("switching database never shows the previous one's collections", async () => {
  await mount();
  await click("Data");
  expect(host.textContent).toContain("a@example.test");
  const answer = responses.collections_list;
  const slow = globalThis.fetch;
  globalThis.fetch = ((u: any, i: any) => String(u).includes("collections_list") ? new Promise(() => {}) : slow(u, i)) as typeof fetch;
  await type("Database", "logs");
  expect(host.textContent).not.toContain("a@example.test");
  expect(host.textContent).not.toContain("1.91 MiB");
  responses.collections_list = answer;
});

test("the header follows a backup to its end and Refresh measures again", async () => {
  await mount();
  await click("Refresh");
  expect(calls.filter((c) => c.op === "collection_stats").at(-1)?.args.refresh).toBe(true);
  expect(host.textContent).toContain("last backup");
});

test("query results keep digits as stored and pipelines go without a collection", async () => {
  await mount();
  await click("Data");
  await click("Query");
  await click("JSON");
  await click("aggregate");
  await type("Query JSON", JSON.stringify({ pipeline: { stages: [] }, metrics: [{ name: "records", op: "count" }] }));
  await click("Run");
  expect(calls.find((c) => c.op === "aggregate")?.args.collection).toBeUndefined();
  expect(host.textContent).toContain("0612345678");
  expect(host.textContent).toContain("2026");
  expect(host.textContent).toContain("12,345");
});

test("a running move shows its progress", async () => {
  const engines = responses.engines_list;
  responses.engines_list = () => ({ engines: [], moves: [{ database: "crm", id: "1", from: "local", to: "engine-1", state: "moving", bytesDone: 1024, bytesTotal: 2048, started: now }] });
  try {
    await mount();
    await click("Settings");
    expect(host.textContent).toContain("1.00 KiB of 2.00 KiB");
  } finally { responses.engines_list = engines; }
});

async function render(node: JSX.Element) {
  await act(async () => root.render(node));
  await settle();
}

test("links open the panel on the asked tab and database", () => {
  expect(initialNav("?tab=performance&database=crm&project_id=p1")).toEqual({ tab: "performance", database: "crm" });
  expect(initialNav("?tab=nope")).toEqual({ tab: "overview" });
});

test("health widget shows size, backup, slow queries and attention without counting records", async () => {
  await render(<DatabaseHealthWidget projectId="p1" installId={9} widgetSize="half" />);
  const text = host.textContent || "";
  expect(text).toContain("2 databases");
  expect(text).toContain("On disk1.96 MiB");
  expect(text).toContain("Slow queries, 24 h2");
  expect(text).toContain("1 read every record");
  expect(text).toContain("The last backup failed: disk full.");
  expect(text).toContain("Largest databases");
  expect(calls.some((c) => c.op === "collection_stats")).toBe(false);
  const links = [...host.querySelectorAll("a")].map((a) => a.getAttribute("href") || "");
  expect(links).toContain("/apps/database/page?project_id=p1&install_id=9&tab=performance");
  expect(links).toContain("/apps/database/page?project_id=p1&install_id=9&tab=data&database=crm");
});

test("health widget can hide the attention list and asks for a project on All projects", async () => {
  await render(<DatabaseHealthWidget projectId="p1" installId={9} widgetSettings={{ show_attention: false }} />);
  expect(host.textContent).not.toContain("Needs attention");
  await render(<DatabaseHealthWidget dashboardScope="global" installId={9} />);
  expect(host.textContent).toContain("Open a project's Home");
});

test("slow queries widget lists shapes and plans and filters by database and full scans", async () => {
  await render(<SlowQueriesWidget projectId="p1" installId={9} />);
  let text = host.textContent || "";
  expect(text).toContain("2 queries over 500 ms in 24 h");
  expect(text).toContain("crm.calls");
  expect(text).toContain("where lead_id eq");
  expect(text).toContain("full scan");
  expect(text).toContain("index by_kind");

  const box = host.querySelector("input[type=checkbox]") as unknown as HTMLInputElement;
  await act(async () => box.click());
  await settle();
  text = host.textContent || "";
  expect(text).toContain("crm.calls");
  expect(text).not.toContain("logs.events");

  await render(<SlowQueriesWidget key="logs" projectId="p1" installId={9} widgetSettings={{ database: "logs" }} />);
  expect(calls.filter((c) => c.op === "slow_queries_list").at(-1)?.args.database).toBe("logs");
  text = host.textContent || "";
  expect(text).toContain("logs.events");
  expect(text).not.toContain("crm.calls");
});
