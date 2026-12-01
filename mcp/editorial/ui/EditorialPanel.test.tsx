import { afterEach, expect, mock, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";

mock.module("@apteva/ui-kit", () => ({
  AppIcon: () => null,
  Avatar: () => null,
}));
const {
  default: EditorialPanel,
  calendarEntries,
  effectiveDate,
  isUnscheduled,
  panelView,
  readableResults,
  releaseTone,
} = await import("./EditorialPanel");

const originalFetch = globalThis.fetch;
const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, {
  window,
  document: window.document,
  location: window.location,
  HTMLElement: window.HTMLElement,
  IS_REACT_ACT_ENVIRONMENT: true,
});
let root: Root | undefined;
afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  globalThis.fetch = originalFetch;
});

const item = (over: Record<string, unknown> = {}) => ({
  id: 1,
  revision: 1,
  brand_id: "",
  title: "Launch post",
  body: "",
  format: "article",
  status: "draft",
  owner: "",
  deadline: "",
  planned_at: "",
  approval: "not_required",
  reviewer: "",
  campaign: "",
  sources: [],
  attachments: [],
  tags: [],
  fields: {},
  archived: false,
  ...over,
});
const release = (over: Record<string, unknown> = {}) => ({
  id: 10,
  revision: 1,
  item_id: 1,
  channel: "Facebook",
  planned_at: "",
  published_at: "",
  url: "",
  status: "planned",
  notes: "",
  app: "",
  external_id: 0,
  results: {},
  synced_at: "",
  archived: false,
  ...over,
});

test("old view names land on List", () => {
  expect(panelView("content")).toBe("list");
  expect(panelView("backlog")).toBe("list");
  expect(panelView("board")).toBe("board");
  expect(panelView("settings")).toBe("settings");
  expect(panelView("")).toBe("calendar");
  expect(panelView(null)).toBe("calendar");
});

test("effective date prefers the server value and falls back to the item's own", () => {
  expect(effectiveDate({ planned_at: "", effective_planned_at: "2026-12-04" })).toBe("2026-12-04");
  expect(effectiveDate({ planned_at: "2026-12-02" })).toBe("2026-12-02");
  const rs = [release({ planned_at: "2026-12-05" })];
  expect(isUnscheduled({ id: 1, planned_at: "", effective_planned_at: "2026-12-05" }, rs)).toBe(false);
  expect(isUnscheduled({ id: 2, planned_at: "" }, rs)).toBe(true);
  // An older server without effective_planned_at still counts dated releases.
  expect(isUnscheduled({ id: 1, planned_at: "" }, rs)).toBe(false);
  expect(isUnscheduled({ id: 1, planned_at: "" }, [release({ planned_at: "2026-12-05", archived: true })])).toBe(true);
});

test("one calendar entry per post; other-day releases become part-of entries", () => {
  const items = [item({ id: 1, planned_at: "2026-12-03" })];
  const rs = [
    release({ id: 10, channel: "Facebook", planned_at: "2026-12-03", planned_at_source: "item" }),
    release({ id: 11, channel: "TikTok", planned_at: "2026-12-03" }),
    release({ id: 12, channel: "LinkedIn", planned_at: "2026-12-05" }),
    release({ id: 13, channel: "X", planned_at: "2026-12-05" }),
    release({ id: 14, channel: "Blog", planned_at: "2026-12-06", archived: true }),
  ];
  const out = calendarEntries(items, rs, "planned_at");
  const third = out.get("2026-12-03")!;
  expect(third).toHaveLength(1);
  expect(third[0].kind).toBe("post");
  expect(third[0].releases.map((r) => r.channel)).toEqual(["Facebook", "TikTok"]);
  const fifth = out.get("2026-12-05")!;
  expect(fifth).toHaveLength(1);
  expect(fifth[0].kind).toBe("part");
  expect(fifth[0].releases.map((r) => r.channel)).toEqual(["LinkedIn", "X"]);
  expect(out.has("2026-12-06")).toBe(false);
});

test("an item with no own date lands on its effective date with that day's releases", () => {
  const items = [item({ id: 1, effective_planned_at: "2026-12-04" })];
  const out = calendarEntries(items, [release({ planned_at: "2026-12-04" })], "planned_at");
  expect(out.get("2026-12-04")!.map((e) => e.kind)).toEqual(["post"]);
  expect(out.get("2026-12-04")![0].releases).toHaveLength(1);
});

test("deadline calendars show posts only", () => {
  const items = [item({ id: 1, deadline: "2026-12-01", planned_at: "2026-12-03" })];
  const out = calendarEntries(items, [release({ planned_at: "2026-12-03" })], "deadline");
  expect([...out.keys()]).toEqual(["2026-12-01"]);
  expect(out.get("2026-12-01")![0].releases).toHaveLength(0);
});

test("results split into readable sections and keep unknown keys apart", () => {
  const view = readableResults({
    social_delivery: { status: "published", published_at: "2026-12-01T10:00:00Z", url: "https://x.test/p/1", id: 9 },
    campaigns: { stats: { sent: 120, opened: 40 }, name: "Winter" },
    metrics: { reach: 300, note: "manual" },
    execution: [{ at: "a" }, { at: "b" }],
    vendor_blob: { x: 1 },
  });
  expect(view.socialRows.map((r) => r.key)).toEqual(["status", "published_at", "url"]);
  expect(view.campaignRows).toEqual([
    { key: "sent", value: "120" },
    { key: "opened", value: "40" },
    { key: "name", value: "Winter" },
  ]);
  expect(view.metrics).toEqual([
    { key: "reach", value: "300" },
    { key: "note", value: "manual" },
  ]);
  expect(view.executionCount).toBe(2);
  expect(Object.keys(view.other)).toEqual(["vendor_blob"]);
  expect(readableResults({ social: { status: "scheduled" } }).socialRows).toEqual([{ key: "status", value: "scheduled" }]);
});

test("release tones", () => {
  expect(releaseTone("published")).toBe("success");
  expect(releaseTone("failed")).toBe("error");
  expect(releaseTone("planned")).toBe("neutral");
});

const mountPanel = async (items: unknown[], releases: unknown[]) => {
  const calls: { url: string; method: string; body?: string }[] = [];
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    const u = String(url);
    calls.push({ url: u, method: init?.method || "GET", body: init?.body as string | undefined });
    const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200 });
    if (u.includes("/settings"))
      return json({ brands: [], statuses: ["draft", "published"], formats: ["article"], channels: ["Facebook", "TikTok"], revision: 1 });
    if (u.includes("/items?")) return json({ items, releases, total: items.length });
    const detail = u.match(/\/items\/(\d+)/);
    if (detail)
      return json({ item: items[0], releases: releases.filter((r: any) => r.item_id === Number(detail[1])), history: [], history_truncated: false });
    if (u.includes("/record")) return json({ ...(releases[0] as object), status: "published" });
    if (u.endsWith("/releases") || u.includes("/releases?")) return json({ ...release({ id: 99 }), warnings: [] });
    return json({});
  }) as typeof fetch;
  const host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host as unknown as Element);
  await act(async () => {
    root!.render(<EditorialPanel appName="editorial" installId={1} projectId="p1" />);
  });
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
  return calls;
};
const buttons = (text: string) =>
  [...document.querySelectorAll("button")].filter((b) => b.textContent?.trim().startsWith(text));
const click = async (el: Element) => {
  await act(async () => {
    (el as HTMLElement).click();
    await new Promise((r) => setTimeout(r, 0));
  });
};

test("views are Calendar, Board, List, Settings and List filters unscheduled", async () => {
  await mountPanel(
    [
      item({ id: 1, title: "Dated post", planned_at: "2026-12-03" }),
      item({ id: 2, title: "Idea only" }),
    ],
    [],
  );
  const tabs = [...document.querySelectorAll('nav[aria-label="Editorial views"] button')].map((b) => b.textContent);
  expect(tabs).toEqual(["Calendar", "Board", "List", "Settings"]);
  await click(buttons("List")[0]);
  expect(document.body.textContent).toContain("Dated post");
  await click(document.querySelector("button.toggle")!);
  expect(document.querySelector("button.toggle")!.getAttribute("aria-pressed")).toBe("true");
  expect(document.body.textContent).toContain("Idea only");
  expect(document.querySelector("tbody")!.textContent).not.toContain("Dated post");
});

test("board cards hide approval unless it needs attention", async () => {
  await mountPanel(
    [
      item({ id: 1, title: "Approved one", approval: "approved" }),
      item({ id: 2, title: "Pending one", approval: "pending" }),
    ],
    [release({ item_id: 1, status: "published" })],
  );
  await click(buttons("Board")[0]);
  const cards = [...document.querySelectorAll(".content-card")];
  const approved = cards.find((c) => c.textContent?.includes("Approved one"))!;
  const pending = cards.find((c) => c.textContent?.includes("Pending one"))!;
  expect(approved.querySelector(".ed-status")).toBeNull();
  expect(pending.querySelector(".ed-status")!.textContent).toContain("Pending");
  expect(approved.querySelector('.channel-chip[data-tone="success"]')).not.toBeNull();
});

test("Channels tab lists releases and records a publish", async () => {
  const calls = await mountPanel(
    [item({ id: 1, title: "Launch post", planned_at: "2026-12-03" })],
    [
      release({ id: 10, channel: "Facebook", planned_at: "2026-12-03", planned_at_source: "item" }),
      release({ id: 11, channel: "TikTok", planned_at: "2026-12-05", planned_at_source: "release", error: "Token expired" }),
    ],
  );
  await click(buttons("List")[0]);
  await click(document.querySelector("button.record-title")!);
  const tabs = [...document.querySelectorAll('nav[aria-label="Content sections"] button')].map((b) => b.textContent);
  expect(tabs).toEqual(["Post", "Channels (2)", "History"]);
  expect(document.querySelector(".more-details summary")!.textContent).toBe("More details");
  await click(buttons("Channels")[0]);
  const lines = [...document.querySelectorAll(".channel-line")];
  expect(lines).toHaveLength(2);
  expect(lines[0].textContent).toContain("with post");
  expect(lines[1].textContent).toContain("Token expired");
  await click(lines[0].querySelector("button")!);
  const record = calls.find((c) => c.url.includes("/releases/10/record"));
  expect(record?.method).toBe("POST");
  expect(JSON.parse(record!.body!)).toEqual({ status: "published" });
  await click(buttons("+ Add channel")[0]);
  await click(buttons("TikTok").find((b) => b.closest(".quick-picks"))!);
  const created = calls.find((c) => c.method === "POST" && /\/releases\?/.test(c.url));
  expect(JSON.parse(created!.body!)).toEqual({ item_id: 1, channel: "TikTok" });
});

test("release editor shows readable results and follows the post date", async () => {
  const calls = await mountPanel(
    [item({ id: 1, title: "Launch post", planned_at: "2026-12-03" })],
    [
      release({
        id: 10,
        planned_at: "2026-12-03",
        planned_at_source: "item",
        results: { metrics: { reach: 5 }, execution: [{ a: 1 }], vendor: { z: 1 } },
      }),
    ],
  );
  await click(buttons("List")[0]);
  await click(document.querySelector("button.record-title")!);
  await click(buttons("Channels")[0]);
  await click(buttons("Edit")[0]);
  expect(document.body.textContent).toContain("Delivery log (1 entry)");
  expect(document.body.textContent).toContain("Other data (vendor)");
  expect(document.body.textContent).not.toContain("Publication results");
  const follow = [...document.querySelectorAll("label.follow input")][0] as unknown as HTMLInputElement;
  expect(follow.checked).toBe(true);
  await click(buttons("Save channel")[0]);
  const patch = calls.find((c) => c.method === "PATCH" && c.url.includes("/releases/10"));
  const body = JSON.parse(patch!.body!);
  expect(body.patch.planned_at).toBe("");
  // Results are untouched unless metrics change.
  expect("results" in body.patch).toBe(false);
});
