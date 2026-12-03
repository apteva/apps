import { afterEach, beforeEach, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "fs";
import { join } from "path";
import { Window } from "happy-dom";
import { act } from "react";

const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, {
  window, document: window.document, navigator: window.navigator,
  HTMLElement: window.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true,
});
const { createRoot } = await import("react-dom/client");
const { default: DatabasePanel } = await import("./DatabasePanel");
const originalFetch = globalThis.fetch;

let root: ReturnType<typeof createRoot>;
let host: HTMLElement;
let calls: Array<{ op: string; args: Record<string, unknown> }>;

const now = new Date().toISOString();
const collections = [
  { name: "leads", fields: [{ name: "id", type: "integer" }, { name: "email", type: "text" }, { name: "status", type: "text", nullable: true }], primaryKey: ["id"], indexes: [{ name: "by_status", fields: [{ field: "status" }] }] },
  { name: "calls", fields: [{ name: "id", type: "integer" }, { name: "lead_id", type: "integer" }], primaryKey: ["id"], indexes: [] },
];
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
  slow_queries_list: () => ({ total: 1, thresholdMs: 500, kept: 300, entries: [
    { id: 1, at: now, op: "find", database: "crm", collection: "calls", caller: "agent 12", totalMs: 1800, waitMs: 0, where: ["lead_id eq"], rows: 4, plan: { indexed: false } },
  ] }),
  collections_list: () => collections,
  find: () => ({ records: [{ id: 1, email: "a@example.test", status: "new" }], hasMore: false }),
  count: () => ({ count: "1" }),
  explain: () => ({ index: "by_status" }),
  realtime_describe: () => ({ enabled: false }),
  settings_describe: () => ({ slowQueryMs: 500, slowQueriesKept: 300, backup: { dir: "/data/backups", keep: 7, schedule: "03:00", maxBytesPerSecond: 0 }, engines: [] }),
  engines_list: () => ({ engines: [{ name: "local", available: true, databases: [], bytes: 2050000 }], moves: [] }),
  slow_queries_clear: () => ({ cleared: true }),
};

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
