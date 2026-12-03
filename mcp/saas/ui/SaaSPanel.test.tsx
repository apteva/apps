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
const { default: SaaSPanel } = await import("./SaaSPanel");
const originalFetch = globalThis.fetch;

let root: ReturnType<typeof createRoot>;
let host: HTMLElement;
let calls: Array<{ tool: string; args: Record<string, unknown> }>;
let gets: URL[];

const products = [
  {
    product_id: 7001, name: "CRM", slug: "crm", addons: 1,
    accounts: { total: 3, by_status: { active: 2, past_due: 1 } },
    plans: [
      { key: "crm-basic", name: "CRM Basic", billing_mode: "paid", catalog_product_id: 7001, catalog_product: { id: 7001, name: "CRM" },
        catalog_price_id: 8001, price: { id: 8001, unit_amount_cents: 2900, currency: "USD", interval: "month", interval_count: 1 },
        subscription_required: true, addons: 1, accounts: { total: 3, by_status: { active: 2, past_due: 1 } } },
      { key: "crm-pro", name: "CRM Pro", billing_mode: "paid", catalog_product_id: 7001, subscription_required: true, addons: 0,
        price: { id: 8002, unit_amount_cents: 9900, currency: "USD", interval: "month" }, accounts: { total: 0, by_status: {} } },
    ],
  },
  {
    product_id: 0, name: "No product", no_product: true, addons: 0,
    accounts: { total: 1, by_status: { active: 1 } },
    plans: [{ key: "free", name: "Free", billing_mode: "free", subscription_required: false, addons: 0, accounts: { total: 1, by_status: { active: 1 } } }],
  },
];

const accounts = Array.from({ length: 51 }, (_, i) => ({
  id: `sac_${i}`, slug: `account-${i}`, owner_email: `owner${i}@example.com`, customer_id: i + 1,
  plan_key: i === 0 ? "crm-basic" : "free", status: i === 0 ? "past_due" : "active",
  created_at: "2026-09-01T00:00:00Z", updated_at: "2026-09-02T00:00:00Z",
  billing: { has_paid: i === 0, payment_count: 0, paid_invoice_count: 0 },
  wallet: i === 0 ? { wallet: { available: 2_500_000, held: 0, unit: "usd", low_threshold: 1_000_000 }, auto_reload: { enabled: false } } : undefined,
}));

const json = (value: unknown) => new Response(JSON.stringify(value), { status: 200 });
const tool = (value: unknown) => json({ jsonrpc: "2.0", id: 1, result: { content: [{ type: "text", text: JSON.stringify(value) }] } });

function accountPage(url: URL) {
  const status = url.searchParams.get("status");
  const q = url.searchParams.get("q") || "";
  const rows = accounts.filter((a) => (!status || a.status === status) && (!q || a.slug.includes(q)));
  const offset = Number(url.searchParams.get("offset") || 0);
  const limit = Number(url.searchParams.get("limit") || 50);
  return { accounts: rows.slice(offset, offset + limit), total: rows.length, has_more: offset + limit < rows.length };
}

function handleTool(name: string, args: Record<string, unknown>) {
  switch (name) {
    case "saas_product_list": return { products, count: products.length };
    case "saas_activity_list": return { items: args.problems ? [
      { at: "2026-12-01T10:00:00Z", kind: "fulfillment", id: "9", account_id: "sac_0", account_slug: "account-0", type: "account_active", status: "failed", title: "mail.mailbox_create", error: "quota exceeded" },
    ] : [
      { at: "2026-12-01T10:00:00Z", kind: "event", id: "1", account_id: "sac_0", account_slug: "account-0", type: "account.created", title: "account.created" },
    ], has_more: false };
    case "saas_plan_list": return { plans: [
      { key: "crm-basic", name: "CRM Basic", billing_mode: "paid", subscription_required: true, features: [{ feature_key: "crm:contacts", grant_type: "access" }],
        limits: [{ feature_key: "crm:seats", limit_value: 5 }], actions: [{ id: 1, event: "account_active", app_name: "mail", tool_name: "mailbox_create" }],
        metadata: { included_usage: [{ source_app: "llm", meter: "model:*", amount: 1000, unit: "requests", period: "month" }] } },
      { key: "crm-pro", name: "CRM Pro", billing_mode: "paid", subscription_required: true },
    ] };
    case "saas_addon_list": return { addons: [{ key: "mail", name: "Mail", status: "active", plans: ["crm-basic"], catalog_price_id: 1 }] };
    case "saas_account_get": return { account: { ...accounts.find((a) => a.id === args.account_id), metadata: { region: "eu", checkout_id: "chk_1" } } };
    case "saas_account_included_usage": return { included: [{ source_app: "llm", meter: "model:*", unit: "requests", included: 1000, used: 250, remaining: 750 }] };
    case "saas_account_addons_list": return { addons: [], available: [{ key: "mail", name: "Mail", catalog_price_id: 1 }] };
    case "saas_account_charges_list": return { charges: [{ at: "2026-12-01T10:00:00Z", description: "CRM Basic", amount_micros: 29_000_000, currency: "usd", kind: "plan" }] };
    case "saas_account_keys_list": return { keys: [] };
    case "saas_account_metadata_set": return { account: {}, set: Object.keys(args.metadata as object), unset: [] };
    default: throw new Error(`unexpected tool ${name}`);
  }
}

beforeEach(() => {
  calls = [];
  gets = [];
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://localhost");
    if (url.pathname.endsWith("/mcp")) {
      const body = JSON.parse(String(init?.body));
      const { name, arguments: args } = body.params;
      calls.push({ tool: name, args });
      return tool(handleTool(name, args));
    }
    gets.push(url);
    if (url.pathname.endsWith("/accounts")) return json(accountPage(url));
    if (url.pathname.endsWith("/usage")) return json({ usage: [] });
    throw new Error(`Unexpected request ${url}`);
  }) as typeof fetch;
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  globalThis.fetch = originalFetch;
});

async function settle() {
  for (let i = 0; i < 5; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
}
async function mount() {
  await act(async () => root.render(<SaaSPanel projectId="p" installId={1} />));
  await settle();
}
function button(label: string | RegExp): HTMLButtonElement {
  const found = Array.from(host.querySelectorAll("button")).find((b) =>
    typeof label === "string" ? b.textContent?.trim() === label : label.test(b.textContent || ""));
  if (!found) throw new Error(`button ${label} not found in: ${host.textContent?.slice(0, 400)}`);
  return found as HTMLButtonElement;
}
async function click(label: string | RegExp) {
  await act(async () => button(label).click());
  await settle();
}
async function change(selector: string, value: string) {
  const el = host.querySelector(selector) as HTMLInputElement | HTMLSelectElement;
  await act(async () => {
    const proto = el instanceof window.HTMLSelectElement ? window.HTMLSelectElement.prototype : window.HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new window.Event(el.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
  });
  await settle();
}

test("overview shows totals, revenue, attention and product cards", async () => {
  await mount();
  const text = host.textContent || "";
  expect(text).toContain("1 product · 3 plans · 4 accounts");
  expect(text).toContain("$58.00"); // 2 active × $29
  expect(text).toContain("Needs attention");
  expect(text).toContain("quota exceeded");
  expect(text).toContain("CRM Basic");
  expect(calls.filter((c) => c.tool === "saas_product_list")).toHaveLength(1);
});

test("products tab shows plan details and add-ons", async () => {
  await mount();
  await click("Products");
  const text = host.textContent || "";
  expect(text).toContain("crm:contacts");
  expect(text).toContain("account active");
  expect(text).toContain("mail.mailbox_create");
  expect(text).toContain("Add-ons (1)");
  expect(calls.find((c) => c.tool === "saas_plan_list")?.args).toMatchObject({ catalog_product_id: 7001, detail: true });
});

test("accounts table pages and filters through the server", async () => {
  await mount();
  await click("Accounts");
  expect(host.textContent).toContain("1–50 of 51");
  await click("Next");
  expect(host.textContent).toContain("51–51 of 51");
  expect(gets.at(-1)?.searchParams.get("offset")).toBe("50");
  await change('[aria-label="Filter accounts by status"]', "past_due");
  expect(gets.at(-1)?.searchParams.get("status")).toBe("past_due");
  expect(gets.at(-1)?.searchParams.get("offset")).toBe("0");
  expect(host.textContent).toContain("1–1 of 1");
});

test("account page loads usage, charges, wallet and metadata", async () => {
  await mount();
  await click("Accounts");
  await click(/account-0owner0@example.com/);
  const text = host.textContent || "";
  expect(text).toContain("250 of 1K requests");
  expect(text).toContain("CRM Basic");
  expect(text).toContain("$2.50");
  expect(text).toContain("region");
  expect(text).not.toContain("chk_1"); // SaaS-owned keys stay folded away
  expect(text).toContain("Add-ons");
  await click("← Accounts");
  expect(host.textContent).toContain("1–50 of 51");
});

test("activity tab filters failures", async () => {
  await mount();
  await click("Activity");
  expect(host.textContent).toContain("account.created");
  await act(async () => (host.querySelector('input[type="checkbox"]') as HTMLInputElement).click());
  await settle();
  expect(calls.at(-1)).toMatchObject({ tool: "saas_activity_list", args: { problems: true } });
  expect(host.textContent).toContain("quota exceeded");
});

test("panel sources use no bracket Tailwind classes", () => {
  // The dashboard only ships utilities it uses itself; bracket values such as
  // grid-cols-[340px_1fr] are missing on prod and collapse the layout. Grid
  // templates and sizes go through inline style instead.
  const dir = import.meta.dir;
  const offenders: string[] = [];
  for (const file of readdirSync(dir).filter((f) => /\.(tsx|ts)$/.test(f) && !f.endsWith(".test.tsx"))) {
    const src = readFileSync(join(dir, file), "utf8");
    for (const m of src.matchAll(/["`]([^"`\n]*)["`]/g)) {
      for (const token of m[1].split(/\s+/)) {
        if (/^[a-z:-]+-\[[^\]]+\]$/.test(token)) offenders.push(`${file}: ${token}`);
      }
    }
  }
  expect(offenders).toEqual([]);
});
