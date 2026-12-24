import { Window } from "happy-dom";
import { afterEach, beforeEach, expect, test } from "bun:test";
const browser = new Window({ url: "https://app.example.test" });
for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "Event", "MouseEvent", "DOMParser", "MutationObserver", "FileReader"]) {
  Object.defineProperty(globalThis, name, { configurable: true, value: name === "window" ? browser : (browser as any)[name] });
}
(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
const { act } = await import("react");
const { createRoot } = await import("react-dom/client");
const { default: MessagingPanel } = await import("./MessagingPanel");
const { default: MessagingWidget } = await import("./MessagingWidget");

type Call = { path: string; params: URLSearchParams; body: any };
let calls: Call[];
let respond: (call: Call) => unknown;
let container: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let emit: (event: any) => void;
const realFetch = globalThis.fetch;

const mailbox = { address: "support@example.com", channel: "email", kind: "email_mailbox", verified: true, verification_status: "verified", is_default: true, sending_enabled: true, inbound_bootstrapped: false };
const wired = { ...mailbox, address: "inbox@example.com", is_default: false, inbound_bootstrapped: true };
const inbound = { id: 7, channel: "email", direction: "in", from: "alice@example.net", to: ["support@example.com"], subject: "Question", body_text: "Hi", status: "received", route_status: "no_match", created_at: "2026-12-20T10:00:00Z", message_id_header: "<a@example.net>" };

function defaults(call: Call): unknown {
  if (call.path === "/senders") return { senders: [mailbox, wired] };
  if (call.path === "/identities") return { identities: [] };
  if (call.path === "/senders/quota") return { sandboxed: false, sent_last_24h: 0, send_quota_24h: 0 };
  if (call.path === "/messages/7") return { message: inbound, events: [] };
  if (call.path === "/messages") {
    const incoming = call.params.get("direction") !== "out";
    return { messages: incoming ? [inbound] : [], total: incoming ? 1 : 0, has_more: false };
  }
  if (call.body?.tool === "template_list") return { templates: [], has_more: false };
  if (call.body?.tool === "send_message") return { status: "sent" };
  if (call.body?.tool === "senders_create") return { address: call.body.args.address, kind: "email", pending: false, steps: [] };
  return {};
}

beforeEach(() => {
  calls = [];
  respond = defaults;
  (globalThis as any).fetch = async (url: string, init: any) => {
    const parsed = new URL(url, "https://app.example.test");
    const call = { path: parsed.pathname.replace(/^.*?\/apps\/messaging/, ""), params: parsed.searchParams, body: init?.body ? JSON.parse(init.body) : undefined };
    calls.push(call);
    try {
      return new Response(JSON.stringify(await respond(call)), { status: 200 });
    } catch (error) {
      return new Response(JSON.stringify({ error: (error as Error).message }), { status: 500 });
    }
  };
  (browser as any).__aptevaAppEvents = { subscribe: (_app: string, _project: string, fn: any) => { emit = fn; return () => {}; } };
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});
afterEach(async () => { await act(async () => root.unmount()); container.remove(); globalThis.fetch = realFetch; });

const settle = (ms = 0) => act(async () => { await new Promise((resolve) => setTimeout(resolve, ms)); });
async function open() { await act(async () => root.render(<MessagingPanel {...({ projectId: "p1", installId: 1 } as any)} />)); await settle(); }
const visible = (element: Element) => !element.closest("[hidden]");
const button = (label: string) => [...container.querySelectorAll("button")].find((b) => visible(b) && (b.textContent || "").startsWith(label))!;
async function click(label: string) { expect(button(label)).toBeTruthy(); await act(async () => button(label).click()); await settle(); }
const area = () => [...container.querySelectorAll("textarea")].find(visible)! as HTMLTextAreaElement;
async function type(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(browser.HTMLTextAreaElement.prototype, "value")!.set!.call(area(), value);
    area().dispatchEvent(new browser.Event("input", { bubbles: true }) as any);
  });
}
async function openInboxMessage() {
  await click("Inbox");
  await act(async () => (container.querySelector("tbody tr") as HTMLElement).click());
  await settle();
}
const sent = () => calls.filter((call) => call.body?.tool === "send_message").map((call) => call.body.args);

test("each tab reads only its own data", async () => {
  await open();
  expect(calls.map((call) => call.path).sort()).toEqual(["/messages", "/messages", "/senders/quota"]);
  calls.length = 0;
  await click("Suppressions");
  expect(calls.map((call) => call.path)).toEqual(["/suppressions"]);
});

test("unsent text survives a tab change", async () => {
  await open();
  await click("Compose");
  await type("Half written");
  await click("Outbox");
  await click("Compose");
  expect(area().value).toBe("Half written");
});

test("compose after a reply is a clean new message, and the reply is kept", async () => {
  await open();
  await openInboxMessage();
  await click("Reply");
  await type("My reply");
  await click("Compose");
  expect(area().value).toBe("");
  expect(container.textContent).toContain("unsent reply to message #7");
  const to = [...container.querySelectorAll("input")].filter(visible).map((input) => (input as HTMLInputElement).value);
  expect(to.join("")).not.toContain("alice@example.net");
  await click("Continue reply");
  expect(area().value).toBe("My reply");
  const form = area().closest("form")!;
  await act(async () => { form.dispatchEvent(new browser.Event("submit", { bubbles: true, cancelable: true }) as any); });
  await settle();
  expect(sent()[0].in_reply_to).toBe("<a@example.net>");
  await click("Compose");
  expect(container.textContent).not.toContain("unsent reply");
});

test("a failed detail load says so and can be retried", async () => {
  let fail = true;
  respond = (call) => { if (call.path === "/messages/7" && fail) throw new Error("database is busy"); return defaults(call); };
  await open();
  await openInboxMessage();
  expect(container.querySelector('[role="alert"]')!.textContent).toContain("database is busy");
  fail = false;
  await click("Retry");
  expect(container.textContent).not.toContain("database is busy");
});

test("recheck setup keeps a send-only address send-only", async () => {
  await open();
  await click("Senders");
  const rechecks = [...container.querySelectorAll("button")].filter((b) => b.textContent === "Recheck setup");
  expect(rechecks).toHaveLength(2);
  for (const recheck of rechecks) { await act(async () => recheck.click()); await settle(); }
  const modes = Object.fromEntries(calls.filter((call) => call.body?.tool === "senders_create").map((call) => [call.body.args.address, call.body.args.inbound]));
  expect(modes).toEqual({ "support@example.com": "false", "inbox@example.com": "auto" });
});

test("the inbox can be filtered to routing problems", async () => {
  await open();
  await click("Inbox");
  const select = [...container.querySelectorAll("select")].find((s) => (s.textContent || "").includes("Any routing problem"))! as HTMLSelectElement;
  await act(async () => {
    Object.getOwnPropertyDescriptor(browser.HTMLSelectElement.prototype, "value")!.set!.call(select, "failed,target_failed,no_match,quarantined");
    select.dispatchEvent(new browser.Event("change", { bubbles: true }) as any);
  });
  calls.length = 0;
  await act(async () => { select.closest("form")!.dispatchEvent(new browser.Event("submit", { bubbles: true, cancelable: true }) as any); });
  await settle();
  const filtered = calls.find((call) => call.params.get("route_status"))!;
  expect(filtered.params.get("route_status")).toBe("failed,target_failed,no_match,quarantined");
  expect(filtered.params.get("status")).toBeNull();
});

test("live events never overlap refreshes", async () => {
  await open();
  let running = 0, most = 0, reads = 0;
  respond = async (call) => {
    if (call.path === "/messages") {
      reads++; most = Math.max(most, ++running);
      await new Promise((resolve) => setTimeout(resolve, 300));
      running--;
    }
    return defaults(call);
  };
  const event = { topic: "message.sent", data: {} };
  emit(event);
  await settle(260);
  for (let i = 0; i < 20; i++) emit(event);
  await settle(1100);
  expect(most).toBe(1);
  expect(reads).toBe(2);
});

test("the widget keeps a draft per conversation and retries a failure with a new key", async () => {
  const text = (id: number, peer: string, own: string) => ({ id, channel: "sms", direction: "in", from: peer, to: [own], body_text: "Hello", status: "received", created_at: `2026-12-20T10:0${id}:00Z` });
  let status = "failed";
  respond = (call) => {
    if (call.path === "/messages") return { messages: call.params.get("channel") === "sms" ? [text(1, "+15551110000", "+15550000002"), text(2, "+15552220000", "+15550000003")] : [] };
    if (call.body?.tool === "send_message") return { status, status_reason: "Carrier rejected" };
    return {};
  };
  await act(async () => root.render(<MessagingWidget {...({ appName: "messaging", projectId: "p1", installId: 1, widgetSize: "full" } as any)} />));
  await settle();
  const pick = async (peer: string) => { await act(async () => [...container.querySelectorAll("button")].find((b) => (b.textContent || "").includes(peer))!.click()); await settle(); };
  await pick("+15551110000");
  await type("For the first customer");
  await pick("+15552220000");
  expect(area().value).toBe("");
  await pick("+15551110000");
  expect(area().value).toBe("For the first customer");
  const submit = async () => { await act(async () => { area().closest("form")!.dispatchEvent(new browser.Event("submit", { bubbles: true, cancelable: true }) as any); }); await settle(); };
  await submit();
  expect(area().value).toBe("For the first customer");
  status = "sent";
  await submit();
  expect(sent().map((args) => args.from)).toEqual(["+15550000002", "+15550000002"]);
  expect(sent()[0].idempotency_key).not.toBe(sent()[1].idempotency_key);
  expect(area().value).toBe("");
});
