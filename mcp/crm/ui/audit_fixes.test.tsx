// Regression tests for the CRM 0.13.0 panel fixes.
import { afterAll, afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import CrmPanel from "./CrmPanel";

const previous = { window: globalThis.window, document: globalThis.document, HTMLElement: globalThis.HTMLElement, fetch: globalThis.fetch, IS_REACT_ACT_ENVIRONMENT: (globalThis as any).IS_REACT_ACT_ENVIRONMENT };
const browser = new Window({ url: "http://localhost" });
Object.assign(globalThis, { window: browser, document: browser.document, HTMLElement: browser.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true });
let root: Root | undefined;
afterEach(async () => { await act(async () => root?.unmount()); root = undefined; document.body.innerHTML = ""; globalThis.fetch = previous.fetch; });
afterAll(() => Object.assign(globalThis, previous));

type Call = { method: string; path: string; body: any; query: URLSearchParams };
type Route = (call: Call) => any;
const page = (rows: any[], call: Call) => rows.slice(Number(call.query.get("offset") || 0)).slice(0, Number(call.query.get("limit") || 50));
const person = (id: number) => ({ id: String(id), display_name: `Person ${id}`, status: "active", primary_email: `p${id}@example.test`, channels: [{ id, kind: "email", value: `p${id}@example.test`, is_primary: true }], tags: [], attributes: [], updated_at: "2026-10-10T10:00:00Z" });
const people = Array.from({ length: 120 }, (_, i) => person(i + 1));
const conversation = { id: "7", contact_id: "1", channel: "email", subject: "Intro", status: "open", priority: "normal", started_at: "2026-10-09T10:00:00Z", last_activity_at: "2026-10-09T10:00:00Z" };
const received = { id: "8", contact_id: "1", conversation_id: "7", kind: "email_received", body: "Hello", occurred_at: "2026-10-09T10:00:00Z", message_addresses: { from: "p1@example.test", to: ["support@example.test"] }, attachments: [] };
const fail = (message: string) => { throw new Error(message); };

async function mount(tab: string, routes: Record<string, Route> = {}) {
  browser.history.replaceState(null, "", tab === "inbox" ? "/?tab=inbox&status=all" : "/");
  const listeners = new Map<string, Set<(event: any) => void>>();
  (browser as any).__aptevaAppEvents = { subscribe: (app: string, _p: string, fn: any) => {
    if (!listeners.has(app)) listeners.set(app, new Set());
    listeners.get(app)!.add(fn);
    return () => listeners.get(app)!.delete(fn);
  } };
  const calls: Call[] = [];
  const defaults: Record<string, Route> = {
    "GET /contacts": (c) => ({ contacts: page(people, c), total: people.length }),
    "GET /contacts/1": () => ({ contact: person(1) }),
    "GET /contacts/1/activities": () => ({ activities: [] }),
    "GET /contacts/1/conversations": () => ({ conversations: [] }),
    "GET /contacts/1/conversations/7": () => ({ conversation, activities: [received], activity_total: 1 }),
    "GET /inbox": () => ({ inbox: [{ ...conversation, id: 7, contact_id: 1, contact_name: "Person 1" }], total: 1 }),
    "GET /messaging/senders": () => ({ senders: [{ channel: "email", address: "support@example.test", is_default: true }] }),
    "GET /messaging/reply-route": () => ({ to: "p1@example.test", from: "support@example.test" }),
    "GET /drafts": () => ({ drafts: [], total: 0 }),
    "GET /lists": () => ({ lists: [{ id: 3, name: "Clients", slug: "clients", member_count: 120 }] }),
  };
  globalThis.fetch = (async (input: any, init: any) => {
    const url = new URL(String(input), "http://localhost");
    const call = { method: init?.method || "GET", path: url.pathname.replace("/api/apps/crm", ""), body: init?.body ? JSON.parse(init.body) : {}, query: url.searchParams };
    calls.push(call);
    const key = `${call.method} ${call.path}`;
    try {
      const out = await (routes[key] || defaults[key] || (() => ({})))(call);
      return new Response(JSON.stringify(out), { status: 200 });
    } catch (e) { return new Response((e as Error).message, { status: 502 }); }
  }) as typeof fetch;
  const host = document.createElement("div");
  document.body.appendChild(host);
  await act(async () => { root = createRoot(host); root.render(<CrmPanel appName="crm" projectId="alpha" installId={99} />); });
  await wait(300); // debounced first search
  return { host, calls, count: (key: string) => calls.filter(c => `${c.method} ${c.path}` === key).length,
    emit: async (topic: string, data: object = {}) => { await act(async () => { listeners.get("crm")?.forEach(fn => fn({ topic, data })); }); await wait(200); } };
}
const wait = (ms: number) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)); });
function button(host: Element, label: string) {
  const found = [...host.querySelectorAll("button")].find(n => n.textContent?.trim() === label);
  if (!found) throw new Error(`Missing button: ${label}`);
  return found as HTMLButtonElement;
}
const has = (host: Element, label: string) => [...host.querySelectorAll("button")].some(n => n.textContent?.trim() === label);
const click = (node: Element) => act(async () => { (node as HTMLElement).click(); });
// React picks its change-event strategy at import time, before happy-dom's
// globals exist, so call the field's own handler with the new value.
async function type(node: Element, value: string) {
  if (node.tagName === "SELECT") {
    await act(async () => { (node as any).value = value; node.dispatchEvent(new (browser as any).Event("change", { bubbles: true })); });
    return;
  }
  const key = Object.keys(node).find(k => k.startsWith("__reactProps$"))!;
  await act(async () => { (node as any)[key].onChange({ target: { value }, currentTarget: { value } }); });
}
const rows = (host: Element) => host.querySelectorAll("aside li").length;

test("reply composer closes when the recipient lookup fails, and Retry recovers it", async () => {
  let broken = true;
  const h = await mount("inbox", { "GET /messaging/reply-route": () => broken ? fail("route offline") : { to: "p1@example.test", from: "support@example.test" } });
  await click(button(h.host.querySelector("main")!, "Reply"));
  expect(h.host.textContent).toContain("route offline");
  // Nothing typed: closes at once.
  await click(button(h.host, "Save & close"));
  expect(h.host.textContent).not.toContain("Reply to Person 1");
  // Typed text: asks before losing it.
  await click(button(h.host.querySelector("main")!, "Reply"));
  await type(h.host.querySelector('textarea[placeholder="Write your message…"]')!, "My answer");
  await click(button(h.host, "Save & close"));
  expect(h.host.textContent).toContain("Your message will be lost.");
  await click(button(h.host, "Cancel"));
  expect(h.host.textContent).toContain("Reply to Person 1");
  broken = false;
  await click(button(h.host, "Retry finding the recipient"));
  expect(h.host.textContent).not.toContain("route offline");
  expect(button(h.host, "Send").disabled).toBe(false);
  broken = true;
});

test("reply composer closes after a failed save, and while the lookup hangs", async () => {
  let hang = false;
  const h = await mount("inbox", {
    "POST /drafts": () => fail("disk full"),
    "GET /messaging/reply-route": () => hang ? new Promise(() => {}) : { to: "p1@example.test", from: "support@example.test" },
  });
  await click(button(h.host.querySelector("main")!, "Reply"));
  await type(h.host.querySelector('textarea[placeholder="Write your message…"]')!, "My answer");
  await click(button(h.host, "Save & close"));
  await wait(0);
  await click(button(h.host, "Close without saving"));
  expect(h.host.textContent).not.toContain("Reply to Person 1");
  hang = true;
  await click(button(h.host.querySelector("main")!, "Reply"));
  expect(h.host.textContent).toContain("Checking reply recipient");
  await click(h.host.querySelector('[aria-label="Close"]')!);
  expect(h.host.textContent).not.toContain("Reply to Person 1");
});

test("Save as segment keeps the list filter and is blocked by a text search", async () => {
  const h = await mount("contacts", { "POST /segments": () => ({}) });
  await type(h.host.querySelector("aside select")!, "3");
  await wait(300);
  const search = [...h.host.querySelectorAll("aside input")][0];
  await type(search, "ann");
  expect(button(h.host, "Save as segment").disabled).toBe(true);
  expect(h.host.textContent).toContain("Clear the text search to save a segment");
  await type(search, "");
  await click(button(h.host, "Save as segment"));
  await type(h.host.querySelector('input[placeholder="Segment name"]')!, "Client segment");
  await click([...h.host.querySelectorAll("aside button")].find(n => n.textContent === "Save")!);
  expect(h.calls.find(c => c.method === "POST" && c.path === "/segments")!.body.definition).toEqual([{ predicate: "in_list", list_id: 3 }]);
});

test("a contact that fails to load shows the error and Retry", async () => {
  let broken = true;
  const h = await mount("contacts", { "GET /contacts/1": () => broken ? fail("detail offline") : { contact: person(1) } });
  await click(h.host.querySelector("aside li")!);
  await wait(0);
  expect(h.host.querySelector("main")!.textContent).toContain("detail offline");
  broken = false;
  await click(button(h.host.querySelector("main")!, "Retry"));
  await wait(0);
  expect(has(h.host, "Send message")).toBe(true);
});

test("the contact list tells loading, error and empty apart, and a live event keeps loaded pages", async () => {
  let mode: "hold" | "fail" | "empty" | "rows" = "hold";
  const h = await mount("contacts", { "GET /contacts": (c) => mode === "hold" ? new Promise(() => {}) : mode === "fail" ? fail("list offline") : mode === "empty" ? { contacts: [], total: 0 } : { contacts: page(people, c), total: people.length } });
  expect(h.host.textContent).toContain("Loading contacts…");
  mode = "fail"; await h.emit("contact.added");
  expect(h.host.textContent).toContain("Could not load contacts");
  mode = "empty"; await click(button(h.host, "Retry")); await wait(0);
  expect(h.host.textContent).toContain("No contacts.");
  mode = "rows"; await h.emit("contact.added");
  expect(rows(h.host)).toBe(50);
  await click([...h.host.querySelectorAll("aside button")].find(n => n.textContent?.startsWith("Load 50 more"))!); await wait(0);
  expect(rows(h.host)).toBe(100);
  await h.emit("contact.updated");
  expect(rows(h.host)).toBe(100);
});

test("inbox text filters apply on Enter or blur, and a live event keeps loaded pages", async () => {
  const queue = Array.from({ length: 250 }, (_, i) => ({ ...conversation, id: i + 7, contact_id: 1, contact_name: `Person ${i}` }));
  const h = await mount("inbox", { "GET /inbox": (c) => ({ inbox: page(queue, c), total: queue.length }) });
  const more = () => [...h.host.querySelectorAll("aside button")].find(n => n.textContent?.startsWith("Load "))!;
  await click(more()); await wait(0);
  await click(more()); await wait(0);
  expect(h.host.textContent).toContain("250 of 250");
  await h.emit("conversation.message.received", { conversation_id: 7 });
  expect(h.host.textContent).toContain("250 of 250");

  const before = h.count("GET /inbox");
  const from = h.host.querySelector('input[placeholder="from email or @domain"]')!;
  await type(from, "@exam"); await type(from, "@example.test");
  expect(h.count("GET /inbox")).toBe(before);
  await act(async () => { from.dispatchEvent(new (browser as any).KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
  await wait(0);
  expect(h.count("GET /inbox")).toBe(before + 1);
  expect(h.calls.filter(c => c.path === "/inbox").at(-1)!.query.get("filters")).toContain("example.test");
  expect(h.host.textContent).toContain("100 of 250");
});

test("Spam and Block domain ask first, and a refused block is shown", async () => {
  const h = await mount("inbox", { "POST /contacts/1/conversations/7/status": () => ({ conversation, suppression: { attempted: true, address: "example.test", error: "public mail domain" } }) });
  await click(button(h.host, "Block domain"));
  expect(h.host.textContent).toContain("block everyone at example.test");
  expect(h.count("POST /contacts/1/conversations/7/status")).toBe(0);
  await click(button(h.host, "Cancel"));
  await click(button(h.host, "Spam"));
  await click(button(h.host, "Mark as spam"));
  await wait(0);
  expect(h.count("POST /contacts/1/conversations/7/status")).toBe(1);
  expect(h.host.querySelector("main")!.textContent).toContain("example.test was not blocked: public mail domain");
});

test("list members are not duplicated when lists refresh after Load more", async () => {
  const members: Route = (c) => ({ contacts: people.filter(p => Number(p.id) > Number(c.query.get("after_contact_id") || 0)).slice(0, Number(c.query.get("limit"))) });
  const h = await mount("contacts", { "GET /lists/3/members": members });
  await click(button(h.host, "Lists")); await wait(0);
  await click(button(h.host, "Load more members")); await wait(0);
  const open = () => [...h.host.querySelectorAll("section li")].length;
  expect(open()).toBe(120);
  await h.emit("list.member.added", { contact_id: 5 });
  expect(open()).toBe(120);
});

test("removing a channel asks first", async () => {
  const h = await mount("contacts", { "PATCH /contacts/1": () => ({ contact: person(1) }) });
  await click(h.host.querySelector("aside li")!); await wait(0);
  await click([...h.host.querySelectorAll("main button")].find(n => /remove/i.test(`${n.textContent} ${n.getAttribute("aria-label")} ${n.getAttribute("title")}`))!);
  expect(h.count("PATCH /contacts/1")).toBe(0);
  await click([...h.host.querySelectorAll("button")].filter(n => n.textContent === "Remove").at(-1)!); await wait(0);
  expect(h.count("PATCH /contacts/1")).toBe(1);
});
