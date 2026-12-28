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
  mergeEdits,
  panelView,
  readableResults,
  sortItems,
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

type MountOptions = { brands?: unknown[]; storage?: boolean; files?: unknown[] };
const mountPanel = async (items: unknown[], releases: unknown[], opts: MountOptions = {}) => {
  const calls: { url: string; method: string; body?: string }[] = [];
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    const u = String(url);
    calls.push({ url: u, method: init?.method || "GET", body: init?.body as string | undefined });
    const json = (data: unknown) => new Response(JSON.stringify(data), { status: 200 });
    if (u.startsWith("/api/apps/storage/files?")) return json({ files: opts.files || [] });
    if (u.includes("/integrations"))
      return json({ social: false, campaigns: false, storage: !!opts.storage });
    if (u.includes("/media/refresh")) return json({ checked: 1, missing: 0, updated: 0 });
    if (u.includes("/settings"))
      return json({ brands: opts.brands || [], statuses: ["draft", "published"], formats: ["article"], channels: ["Facebook", "TikTok"], revision: 1 });
    if (init?.method === "PATCH" && /\/items\/\d+/.test(u)) {
      const body = JSON.parse(String(init.body));
      return json({ ...(items[0] as object), ...body.patch, revision: 2, hints: ["Add alt text to the cover."] });
    }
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
  expect(tabs).toEqual(["Post", "Channels (2)", "Media", "History"]);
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

const typeInto = async (el: Element, value: string) => {
  await act(async () => {
    el.dispatchEvent(new window.Event("focusin", { bubbles: true }) as unknown as Event);
    let proto = Object.getPrototypeOf(el);
    while (proto && !Object.getOwnPropertyDescriptor(proto, "value")) proto = Object.getPrototypeOf(proto);
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new window.Event("input", { bubbles: true }) as unknown as Event);
    // happy-dom lacks document.oninput, so React watches keyup instead.
    el.dispatchEvent(new window.Event("keyup", { bubbles: true }) as unknown as Event);
    await new Promise((r) => setTimeout(r, 0));
  });
};
const openFirst = async () => {
  await click(buttons("List")[0]);
  await click(document.querySelector("button.record-title")!);
};

test("Media tab without Storage offers links only and saves them", async () => {
  const calls = await mountPanel([item({ id: 1, title: "Launch post", media: [] })], []);
  await openFirst();
  await click(buttons("Media")[0]);
  expect(buttons("Add link")).toHaveLength(1);
  expect(buttons("Pick from Storage")).toHaveLength(0);
  expect(buttons("Upload")).toHaveLength(0);
  expect(document.querySelector(".ed-storage-hint")!.textContent).toContain("Bind Storage");
  await click(buttons("Add link")[0]);
  await typeInto(document.querySelector('input[aria-label="Media link"]')!, "https://cdn.test/cover.jpg");
  const add = buttons("Add").find((b) => b.textContent === "Add")!;
  await click(add);
  expect(document.querySelectorAll(".ed-media-tile")).toHaveLength(1);
  await click(buttons("Set as cover")[0]);
  expect(document.querySelector(".ed-cover-tag")!.textContent).toBe("Cover");
  await click(buttons("Save content")[0]);
  const patch = calls.find((c) => c.method === "PATCH" && c.url.includes("/items/1"));
  expect(JSON.parse(patch!.body!).patch.media).toEqual([
    { url: "https://cdn.test/cover.jpg", role: "cover", kind: "image" },
  ]);
  // Write-response hints show quietly.
  expect(document.querySelector(".ed-hints")!.textContent).toContain("alt text");
});

test("Media tab with Storage shows the picker, upload, refresh and missing files", async () => {
  const calls = await mountPanel(
    [
      item({
        id: 1,
        title: "Launch post",
        media: [
          { storage_file_id: 5, role: "cover", name: "hero.png", mime: "image/png" },
          { storage_file_id: 6, name: "gone.mp4", mime: "video/mp4", missing: true },
          { url: "https://iframe.mediadelivery.net/embed/1/abc", kind: "video" },
        ],
      }),
    ],
    [],
    { storage: true, files: [{ id: 7, name: "extra.jpg", content_type: "image/jpeg", size_bytes: 2048 }] },
  );
  await openFirst();
  await click(buttons("Media")[0]);
  expect(buttons("Upload")).toHaveLength(1);
  expect(document.querySelector(".ed-storage-hint")).toBeNull();
  const tiles = [...document.querySelectorAll(".ed-media-tile")];
  expect(tiles[0].classList.contains("cover")).toBe(true);
  expect(tiles[0].querySelector("img")!.getAttribute("src")).toBe("/api/apps/storage/files/5/content?project_id=p1");
  expect(tiles[1].textContent).toContain("File no longer in Storage");
  expect(tiles[2].querySelector(".ed-thumb-embed")!.textContent).toContain("Bunny Stream");
  await click(buttons("Refresh").find((b) => b.closest(".ed-media"))!);
  expect(calls.some((c) => c.method === "POST" && c.url.includes("/items/1/media/refresh"))).toBe(true);
  await click(buttons("Pick from Storage")[0]);
  await act(async () => {
    await new Promise((r) => setTimeout(r, 10));
  });
  const picked = document.querySelector(".ed-picker-tile")!;
  expect(picked.textContent).toContain("extra.jpg");
  await click(picked);
  await click(buttons("Add 1")[0]);
  expect(document.querySelectorAll(".ed-media-tile")).toHaveLength(4);
  expect(calls.some((c) => c.url.startsWith("/api/apps/storage/files?") && c.url.includes("project_id=p1"))).toBe(true);
});

test("covers and brand colours show on board, list and calendar", async () => {
  const today = new Date();
  const planned = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, "0")}-15`;
  await mountPanel(
    [
      item({
        id: 1,
        title: "Covered post",
        brand_id: "b1",
        planned_at: planned,
        media: [{ storage_file_id: 5, role: "cover", mime: "image/png" }],
        cover: { storage_file_id: 5, role: "cover", mime: "image/png" },
      }),
      item({ id: 2, title: "Plain post" }),
    ],
    [],
    { brands: [{ id: "b1", name: "Acme", color: "#ff0000", logo_url: "", logo_storage_file_id: 9, social_account_ids: [], campaign_ids: [] }] },
  );
  const event = [...document.querySelectorAll(".event")].find((e) => e.textContent?.includes("Covered post"))!;
  expect(event.getAttribute("style")).toContain("border-left-color");
  expect(event.querySelector(".ed-event-thumb img")!.getAttribute("src")).toContain("/files/5/content");
  const plainEvent = [...document.querySelectorAll(".event")].find((e) => e.textContent?.includes("Plain post"));
  if (plainEvent) expect(plainEvent.querySelector(".ed-format-thumb")).not.toBeNull();
  await click(buttons("Board")[0]);
  const cards = [...document.querySelectorAll(".content-card")];
  const covered = cards.find((c) => c.textContent?.includes("Covered post"))!;
  const plain = cards.find((c) => c.textContent?.includes("Plain post"))!;
  expect(covered.querySelector(".ed-card-cover img")!.getAttribute("src")).toContain("/files/5/content");
  expect(covered.getAttribute("style")).toContain("border-top");
  expect(plain.querySelector(".ed-card-cover")).toBeNull();
  // The brand logo comes from Storage when set.
  expect([...covered.querySelectorAll("img")].some((i) => i.getAttribute("src")?.includes("/files/9/content"))).toBe(true);
  await click(buttons("List")[0]);
  const heads = [...document.querySelectorAll("th")].map((h) => h.textContent);
  expect(heads.slice(0, 3)).toEqual(["", "Content", "Brand"]);
  const rows = [...document.querySelectorAll("tbody tr")];
  expect(rows[0].querySelector(".ed-list-thumb img")).not.toBeNull();
  // No image: the format icon, never the empty-state block.
  expect(rows[1].querySelector(".ed-list-thumb .ed-format-thumb")).not.toBeNull();
  expect(rows[1].querySelector(".empty")).toBeNull();
  // A brand with a logo shows the logo, ringed in its colour; without one, the dot.
  expect(rows[0].querySelector(".ed-brand-logo")!.getAttribute("src")).toContain("/files/9/content");
});

test("channels use the post media unless they pick their own", async () => {
  const calls = await mountPanel(
    [item({ id: 1, title: "Launch post", media: [{ url: "https://cdn.test/a.jpg", kind: "image" }] })],
    [release({ id: 10 }), release({ id: 11, channel: "TikTok", media: [{ url: "https://cdn.test/b.mp4", kind: "video" }] })],
  );
  await openFirst();
  await click(buttons("Channels")[0]);
  const lines = [...document.querySelectorAll(".channel-line")];
  expect(lines[0].textContent).toContain("post media");
  expect(lines[1].textContent).toContain("1 file");
  await click(buttons("Edit")[0]);
  const radios = [...document.querySelectorAll('input[type="radio"]')] as unknown as HTMLInputElement[];
  expect(radios[0].checked).toBe(true);
  await click(buttons("Save channel")[0]);
  let patch = calls.filter((c) => c.method === "PATCH" && c.url.includes("/releases/10")).pop();
  expect(JSON.parse(patch!.body!).patch.media).toEqual([]);
  await click(radios[1]);
  await click(document.querySelector(".ed-from-post .ed-picker-tile")!);
  await click(buttons("Save channel")[0]);
  patch = calls.filter((c) => c.method === "PATCH" && c.url.includes("/releases/10")).pop();
  expect(JSON.parse(patch!.body!).patch.media).toEqual([{ url: "https://cdn.test/a.jpg", role: "asset", kind: "image" }]);
});

const patches = (calls: { url: string; method: string; body?: string }[]) =>
  calls.filter((c) => c.method === "PATCH" && c.url.includes("/items/1")).map((c) => JSON.parse(c.body!));
const bodyBox = () => document.querySelector("textarea.brief") as unknown as HTMLTextAreaElement;
const ownerBox = () =>
  [...document.querySelectorAll(".inspector label.field")].find((l) => l.textContent?.startsWith("Owner"))!.querySelector("input")!;

test("merging keeps both sides' edits and reports only real conflicts", () => {
  const base = { a: 1, b: 1, c: 1, d: { x: 1, y: 2 } };
  const out = mergeEdits(base, { ...base, a: 2, c: 2 }, { a: 1, b: 3, c: 4, d: { y: 2, x: 1 } }, ["a", "b", "c", "d"]);
  expect(out.values).toEqual({ a: 2, b: 3, c: 2, d: { x: 1, y: 2 } });
  expect(out.conflicts).toEqual(["c"]);
  expect(mergeEdits(base, { ...base, a: 5 }, { ...base, a: 5 }, ["a"]).conflicts).toEqual([]);
});

test("opening a post shows the server's version, and a save sends only the edit", async () => {
  const items = [item({ body: "OLD" })];
  const calls = await mountPanel(items, []);
  // An agent rewrote the post after the list was loaded.
  items[0] = item({ body: "AGENT EDIT", owner: "Agent", revision: 2 });
  await openFirst();
  expect(bodyBox().value).toBe("AGENT EDIT");
  await typeInto(ownerBox(), "Sam");
  const before = calls.length;
  await click(buttons("Save content")[0]);
  expect(patches(calls)).toEqual([{ revision: 2, patch: { owner: "Sam" } }]);
  // One save reads one post back, not every page and every brand profile.
  expect(calls.slice(before).map((c) => `${c.method} ${c.url.split("?")[0]}`)).toEqual([
    "PATCH /api/apps/editorial/items/1",
    "GET /api/apps/editorial/items/1",
  ]);
  expect(calls.find((c) => c.url.includes("/settings"))!.url).toContain("profiles=summary");
});

test("a field both sides changed waits for a choice", async () => {
  for (const [choice, sent] of [["Keep mine", "MINE"], ["Use theirs", "THEIRS"]] as const) {
    const items = [item({ body: "OLD" })];
    const calls = await mountPanel(items, [release({ id: 10 })]);
    await openFirst();
    await typeInto(bodyBox(), "MINE");
    items[0] = item({ body: "THEIRS", owner: "Agent", revision: 5 });
    // Any release write reads the post again.
    await click(buttons("Channels")[0]);
    await click(buttons("Mark published")[0]);
    expect(document.querySelector(".inspector [role=alert]")!.textContent).toContain("the post text");
    expect((buttons("Save content")[0] as unknown as HTMLButtonElement).disabled).toBe(true);
    await click(buttons(choice)[0]);
    await click(buttons("Post")[0]);
    expect(bodyBox().value).toBe(sent);
    expect(ownerBox().value).toBe("Agent");
    await click(buttons("Save content")[0]);
    expect(patches(calls)).toEqual(sent === "MINE" ? [{ revision: 5, patch: { body: "MINE" } }] : []);
    await act(async () => root?.unmount());
    document.body.innerHTML = "";
  }
});

test("new content from the board keeps the brand filter", async () => {
  await mountPanel([item()], [], {
    brands: [{ id: "b1", name: "Acme", color: "#ff0000", logo_url: "", social_account_ids: [], campaign_ids: [] }],
  });
  const filter = document.querySelector('[aria-label="Filter by brand"]') as unknown as HTMLSelectElement;
  await act(async () => {
    filter.value = "b1";
    filter.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  await click(buttons("Board")[0]);
  await click(buttons("+ Add content")[0]);
  expect((document.querySelector('[aria-label="Content brand"]') as unknown as HTMLSelectElement).value).toBe("b1");
});

test("delivery is spelled out only when the status does not say it", async () => {
  await mountPanel(
    [
      item({ id: 1, title: "Partly out", status: "draft", delivery: { state: "partial", label: "2 of 3 published" } }),
      item({ id: 2, title: "All out", status: "published", delivery: { state: "published", label: "Published" } }),
      item({ id: 3, title: "Not yet", status: "draft", delivery: { state: "planned", label: "Planned" } }),
    ],
    [],
  );
  await click(buttons("List")[0]);
  expect([...document.querySelectorAll("tbody .delivery")].map((d) => d.textContent)).toEqual(["2 of 3 published"]);
});

test("renaming a format saves at once and keeps other unsaved settings", async () => {
  const calls = await mountPanel([item()], []);
  await click(buttons("Settings")[0]);
  const area = (name: string) =>
    [...document.querySelectorAll("label.field")].find((l) => l.textContent?.startsWith(name))!.querySelector("textarea") as unknown as HTMLTextAreaElement;
  await typeInto(area("Channels"), "Facebook\nBlog");
  const from = document.querySelector('[aria-label="Rename one of formats"]') as unknown as HTMLSelectElement;
  await act(async () => {
    from.value = "article";
    from.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  await typeInto(document.querySelector('[aria-label="New name in formats"]')!, "guide");
  await click(buttons("Rename and move content")[0]);
  const sent = calls.filter((c) => c.method === "PATCH" && c.url.includes("/settings"));
  expect(sent.map((c) => JSON.parse(c.body!))).toEqual([{ revision: 1, rename: { formats: { article: "guide" } } }]);
  expect(area("Formats").value).toBe("guide");
  expect(area("Channels").value).toBe("Facebook\nBlog");
});

const change = async (el: Element | null, value: string) => {
  await act(async () => {
    (el as unknown as HTMLSelectElement).value = value;
    el!.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
    await new Promise((r) => setTimeout(r, 0));
  });
};
const fire = async (el: Element, type: string) => {
  await act(async () => {
    el.dispatchEvent(new window.Event(type, { bubbles: true, cancelable: true }) as unknown as Event);
    await new Promise((r) => setTimeout(r, 0));
  });
};

test("a card moves by drag and by its status menu", async () => {
  const calls = await mountPanel([item()], []);
  await click(buttons("Board")[0]);
  const card = document.querySelector(".content-card")!;
  expect(card.getAttribute("draggable")).toBe("true");
  const column = document.querySelector('section[aria-label="Published"]')!;
  await fire(card, "dragstart");
  await fire(column, "dragover");
  expect(column.classList.contains("drop")).toBe(true);
  await fire(column, "drop");
  expect(patches(calls)).toEqual([{ revision: 1, patch: { status: "published" } }]);
  expect(document.querySelector('section[aria-label="Published"] .content-card')).not.toBeNull();
  expect(document.querySelector(".column.drop")).toBeNull();
  // Dropping where it already is saves nothing.
  await fire(document.querySelector(".content-card")!, "dragstart");
  await fire(document.querySelector('section[aria-label="Published"]')!, "drop");
  expect(patches(calls)).toHaveLength(1);
  await change(document.querySelector('[aria-label="Status of Launch post"]'), "draft");
  expect(patches(calls)[1]).toEqual({ revision: 2, patch: { status: "draft" } });
});

test("busy days fold and open", async () => {
  const now = new Date();
  const date = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-15`;
  await mountPanel(Array.from({ length: 9 }, (_, n) => item({ id: n + 1, title: `Post ${n + 1}`, planned_at: date })), []);
  const cell = () => document.querySelector(`.calendar-day[aria-label="${date}"]`)!;
  expect(cell().querySelectorAll(".event")).toHaveLength(4);
  await click(buttons("+5 more")[0]);
  expect(cell().querySelectorAll(".event")).toHaveLength(9);
  await click(buttons("Show fewer")[0]);
  expect(cell().querySelectorAll(".event")).toHaveLength(4);
});

test("sorting follows the workflow and keeps empty values last", () => {
  const rows = [
    item({ id: 1, title: "b", status: "ready", planned_at: "" }),
    item({ id: 2, title: "a", status: "idea", planned_at: "2026-12-05" }),
    item({ id: 3, title: "c", status: "review", planned_at: "2026-12-01T09:00:00Z" }),
  ];
  const ids = (key: any, down = false) => sortItems(rows, { key, down }, ["idea", "review", "ready"], []).map((i) => i.id);
  expect(ids("title")).toEqual([2, 1, 3]);
  expect(ids("status")).toEqual([2, 3, 1]);
  expect(ids("planned")).toEqual([3, 2, 1]);
  expect(ids("planned", true)).toEqual([2, 3, 1]);
  expect(sortItems(rows, null, [], [])).toBe(rows);
});

test("list headers sort and selected rows change together", async () => {
  const calls = await mountPanel([item({ id: 1, title: "Zed" }), item({ id: 2, title: "Alpha" }), item({ id: 3, title: "Mid" })], []);
  await click(buttons("List")[0]);
  const titles = () => [...document.querySelectorAll("button.record-title")].map((b) => b.textContent);
  await click(document.querySelector("th button.sort")!);
  expect(titles()).toEqual(["Alpha", "Mid", "Zed"]);
  expect(document.querySelectorAll("th")[1].getAttribute("aria-sort")).toBe("ascending");
  await click(document.querySelector('[aria-label="Select Alpha"]')!);
  await click(document.querySelector('[aria-label="Select Mid"]')!);
  await change(document.querySelector('[aria-label="What to change"]'), "approval");
  await change(document.querySelector('[aria-label="New value"]'), "approved");
  const apply = () => buttons("Apply to 2")[0] as unknown as HTMLButtonElement;
  // The server refuses an approval without a reviewer, so ask first.
  expect(apply().disabled).toBe(true);
  await typeInto(document.querySelector('[aria-label="Reviewer"]')!, "Ana");
  await click(apply());
  const sent = calls.filter((c) => c.method === "PATCH");
  expect(sent.map((c) => c.url.match(/items\/(\d+)/)![1]).sort()).toEqual(["2", "3"]);
  expect(JSON.parse(sent[0].body!)).toEqual({ revision: 1, patch: { approval: "approved", reviewer: "Ana" } });
  expect(document.querySelector(".bulk")!.textContent).toContain("2 changed");
});

test("a link opens its post on the named tab", async () => {
  window.history.replaceState(null, "", "/?item=2&tab=channels");
  try {
    const calls = await mountPanel([item(), item({ id: 2, title: "Linked post" })], []);
    expect(calls.some((c) => c.url.includes("/items/2?"))).toBe(true);
    expect(document.querySelector('nav[aria-label="Content sections"] [aria-current=page]')!.textContent).toContain("Channels");
  } finally {
    window.history.replaceState(null, "", "/");
  }
});

test("changes made elsewhere appear without a refresh, and own saves do not refetch", async () => {
  let send: (e: unknown) => void = () => {};
  (window as any).__aptevaAppEvents = {
    subscribe: (_app: string, _project: string, fn: typeof send) => {
      send = fn;
      return () => {};
    },
  };
  const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 340)); });
  try {
    const items = [item({ body: "OLD" })];
    const calls = await mountPanel(items, []);
    await click(buttons("List")[0]);
    let before = calls.length;
    send({ topic: "content.updated", seq: 1, data: { id: 1, revision: 1 } });
    send({ topic: "release.due", seq: 2, data: { id: 10, item_id: 1, revision: 9 } });
    await settle();
    expect(calls).toHaveLength(before);
    items[0] = item({ title: "Retitled by an agent", body: "NEW", revision: 2 });
    send({ topic: "content.updated", seq: 3, data: { id: 1, revision: 2 } });
    await settle();
    expect(document.querySelector("tbody")!.textContent).toContain("Retitled by an agent");
    expect(calls.slice(before).map((c) => c.url.split("?")[0])).toEqual(["/api/apps/editorial/items/1"]);
    // An open editor takes the change in and keeps what is being typed.
    await openFirst();
    await typeInto(ownerBox(), "Sam");
    items[0] = item({ title: "Retitled by an agent", body: "NEWER", revision: 3 });
    before = calls.length;
    send({ topic: "content.updated", seq: 4, data: { id: 1, revision: 3 } });
    await settle();
    expect(bodyBox().value).toBe("NEWER");
    expect(ownerBox().value).toBe("Sam");
    expect(calls.length - before).toBe(1);
  } finally {
    delete (window as any).__aptevaAppEvents;
  }
});

test("a failed channel can be tried again", async () => {
  const calls = await mountPanel([item()], [release({ status: "failed", error: "Refused" })]);
  await openFirst();
  await click(buttons("Channels")[0]);
  await click(buttons("Try again")[0]);
  const sent = calls.find((c) => c.method === "PATCH" && c.url.includes("/releases/10"));
  expect(JSON.parse(sent!.body!)).toEqual({ revision: 1, patch: { status: "planned" } });
});

test("a phone starts on the list and shows the month as an agenda", async () => {
  const now = new Date();
  const date = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-15`;
  (globalThis as any).matchMedia = () => ({ matches: true, addEventListener() {}, removeEventListener() {} });
  try {
    await mountPanel([item({ planned_at: date })], []);
    expect(document.querySelector('nav[aria-label="Editorial views"] [aria-current=page]')!.textContent).toBe("List");
    await click(buttons("Calendar")[0]);
    expect(document.querySelector(".calendar")).toBeNull();
    expect(document.querySelector(`.agenda section[aria-label="${date}"]`)!.textContent).toContain("Launch post");
  } finally {
    delete (globalThis as any).matchMedia;
  }
});

test("timezone and due time are saved with settings", async () => {
  const calls = await mountPanel([item()], []);
  await click(buttons("Settings")[0]);
  await typeInto(document.querySelector('input[list="editorial-timezones"]')!, "Europe/Paris");
  await click(buttons("Save settings")[0]);
  const sent = JSON.parse(calls.find((c) => c.method === "PATCH" && c.url.includes("/settings"))!.body!);
  expect([sent.timezone, sent.due_time]).toEqual(["Europe/Paris", "09:00"]);
});
