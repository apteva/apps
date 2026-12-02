import { afterAll, afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import CommerceOrdersWidget from "./CommerceOrdersWidget";
import CommerceSalesWidget from "./CommerceSalesWidget";
import {
  ageLabel,
  commercePageLink,
  lateAfterDays,
  marginLabel,
  salesDays,
  widgetAPIURL,
  type OrderToHandle,
  type SalesStats,
} from "./widgets";

const previousGlobals = {
  window: globalThis.window, document: globalThis.document,
  HTMLElement: globalThis.HTMLElement, fetch: globalThis.fetch,
  IS_REACT_ACT_ENVIRONMENT: (globalThis as any).IS_REACT_ACT_ENVIRONMENT,
};
const browser = new Window({ url: "http://localhost" });
Object.assign(globalThis, {
  window: browser, document: browser.document, HTMLElement: browser.HTMLElement,
  IS_REACT_ACT_ENVIRONMENT: true,
});
let root: Root | undefined;
let requests: URL[] = [];
afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  requests = [];
  document.body.innerHTML = "";
});
afterAll(() => Object.assign(globalThis, previousGlobals));

function sales(over: Partial<SalesStats> = {}): SalesStats {
  return {
    currency: "EUR",
    currencies: ["EUR"],
    days: 7,
    bucket_size: "day",
    net_revenue_cents: 60000,
    previous_net_revenue_cents: 50000,
    orders: 6,
    previous_orders: 6,
    average_order_cents: 10000,
    gross_profit_cents: 15000,
    profit_net_revenue_cents: 50000,
    profit_known_orders: 5,
    gross_margin_bps: 3000,
    buckets: ["2026-11-26", "2026-11-27", "2026-11-28", "2026-11-29", "2026-11-30", "2026-12-01", "2026-12-02"].map((start, i) => ({
      start, net_revenue_cents: i * 2000, orders: i,
    })),
    top_products: [{ title: "Mug", quantity: 4, sales_cents: 10000 }, { title: "Poster", quantity: 1.5, sales_cents: 3000 }],
    ...over,
  };
}

function order(over: Partial<OrderToHandle> = {}): OrderToHandle {
  return {
    kind: "supplier_failed", sale_id: 7, project_id: "p1", store_name: "Main", reference: "INV-7",
    customer: "Ada", detail: "address rejected", amount_cents: 4200, currency: "EUR",
    since: new Date(Date.now() - 3 * 86400000).toISOString(), ...over,
  };
}

function serve(body: unknown, status = 200) {
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requests.push(new URL(String(input), "http://localhost"));
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
}

async function render(element: JSX.Element) {
  const host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host as unknown as Element);
  await act(async () => root!.render(element));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  return host;
}

const tile = (host: Element, key: string) => host.querySelector(`[data-stat="${key}"]`)?.textContent || "";

test("settings fall back to 30 days and 3 days", () => {
  expect(salesDays({})).toBe(30);
  expect(salesDays({ days: "7" })).toBe(7);
  expect(salesDays({ days: "90" })).toBe(90);
  expect(salesDays({ days: "14" })).toBe(30);
  expect(lateAfterDays({})).toBe(3);
  expect(lateAfterDays({ late_after_days: "5" })).toBe(5);
  expect(lateAfterDays({ late_after_days: "9" })).toBe(3);
});

test("URLs: project carries project and store; global carries scope and the picked project only", () => {
  const project = new URL(widgetAPIURL({ projectId: "p1", installId: 9 }, "sales", { days: "7", currency: "" }, "", "3"), "http://x");
  expect(project.pathname).toBe("/api/apps/commerce/widgets/sales");
  expect(project.searchParams.get("project_id")).toBe("p1");
  expect(project.searchParams.get("store_id")).toBe("3");
  expect(project.searchParams.get("install_id")).toBe("9");
  expect(project.searchParams.has("currency")).toBe(false);
  expect(project.searchParams.get("scope")).toBeNull();

  const global = new URL(widgetAPIURL({ dashboardScope: "global", projectId: "ignored" }, "orders", {}, "p2", "3"), "http://x");
  expect(global.pathname).toBe("/api/apps/commerce/widgets/orders");
  expect(global.searchParams.get("scope")).toBe("global");
  expect(global.searchParams.get("project_id")).toBe("p2");
  expect(global.searchParams.get("store_id")).toBeNull();
});

test("page link needs a project", () => {
  expect(commercePageLink({ projectId: "p1" })).toBe("/apps/commerce/page?project_id=p1");
  expect(commercePageLink({ dashboardScope: "global" })).toBeNull();
  expect(commercePageLink({ dashboardScope: "global" }, "p2")).toBe("/apps/commerce/page?project_id=p2");
});

test("margin and age labels", () => {
  expect(marginLabel(sales())).toBe("30% margin · 1 without costs");
  expect(marginLabel(sales({ profit_known_orders: 6, gross_margin_bps: 2845 }))).toBe("28.4% margin");
  expect(marginLabel(sales({ profit_known_orders: 0 }))).toBe("No costs known yet");
  const now = Date.parse("2026-12-02T12:00:00Z");
  expect(ageLabel("2026-12-02T11:40:00Z", now)).toBe("20m");
  expect(ageLabel("2026-12-01T12:00:00Z", now)).toBe("24h");
  expect(ageLabel("2026-11-28T12:00:00Z", now)).toBe("4d");
});

test("Sales on a project Home: tiles, a bar per day, best sellers and a store picker", async () => {
  serve({ stats: sales(), stores: [{ id: 1, name: "Main" }, { id: 2, name: "Outlet" }] });
  const host = await render(<CommerceSalesWidget appName="commerce" projectId="p1" widgetSettings={{ days: "7" }} />);
  expect(requests[0].searchParams.get("days")).toBe("7");
  expect(tile(host, "net_revenue")).toContain("+20% vs previous");
  expect(tile(host, "orders")).toContain("Same as before");
  expect(tile(host, "gross_profit")).toContain("30% margin");
  expect(host.querySelectorAll("[data-bucket]").length).toBe(7);
  expect(host.querySelectorAll("[data-product]").length).toBe(2);
  expect(host.textContent).toContain("1.50 sold");
  expect(host.querySelector('select[aria-label="Store"]')).not.toBeNull();
  expect(host.querySelector('select[aria-label="Project"]')).toBeNull();
  expect(host.querySelector('a[href^="/apps/commerce/page"]')).not.toBeNull();
});

test("Sales on All projects: project filter, currency picker, by project, no page link", async () => {
  serve({
    stats: sales({
      currencies: ["EUR", "USD"],
      by_project: [
        { project_id: "a", project_name: "Alpha", net_revenue_cents: 40000, orders: 4 },
        { project_id: "b", project_name: "Beta", net_revenue_cents: 20000, orders: 2 },
      ],
    }),
    projects: [{ id: "a", name: "Alpha" }, { id: "b", name: "Beta" }],
  });
  const host = await render(
    <CommerceSalesWidget dashboardScope="global" widgetContext={{ projects: [{ id: "a", color: "#ff6600" }, { id: "b", color: "nope" }] }} />,
  );
  expect(requests[0].searchParams.get("scope")).toBe("global");
  expect(host.querySelector('select[aria-label="Project"]')).not.toBeNull();
  expect(host.querySelector('select[aria-label="Currency"]')).not.toBeNull();
  expect(host.querySelector('select[aria-label="Store"]')).toBeNull();
  expect(host.querySelectorAll("[data-project]").length).toBe(2);
  expect(host.querySelectorAll('[data-project] span[aria-hidden="true"]').length).toBe(1);
  expect(host.textContent).toContain("across projects");
  expect(host.querySelector('a[href^="/apps/commerce/page"]')).toBeNull();
});

test("Orders to handle lists items with count filters", async () => {
  serve({
    orders: {
      items: [
        order(),
        order({ kind: "supplier_late", sale_id: 8, reference: "INV-8", detail: "submitted" }),
        order({ kind: "refund_unknown", sale_id: 9, reference: "INV-9", detail: "unknown", amount_cents: 700 }),
      ],
      total: 3, counts: { supplier_failed: 1, supplier_late: 1, refund_unknown: 1 }, late_after_days: 3,
    },
    stores: [{ id: 1, name: "Main" }],
  });
  const host = await render(<CommerceOrdersWidget projectId="p1" />);
  expect(requests[0].searchParams.get("late_after_days")).toBe("3");
  expect(host.querySelectorAll("[data-order]").length).toBe(3);
  expect(host.textContent).toContain("3 waiting");
  expect(host.textContent).toContain("Supplier order failed");
  expect(host.textContent).toContain("address rejected");
  expect(host.textContent).toContain("Sent to the supplier, no shipment yet");
  expect(host.textContent).toContain("Refund of");
  expect(host.querySelector('[data-order="7"] a')?.getAttribute("href")).toBe("/apps/commerce/page?project_id=p1");
  expect(host.querySelector('select[aria-label="Store"]')).toBeNull(); // one store only

  const late = host.querySelector('button[data-kind="supplier_late"]') as HTMLButtonElement;
  await act(async () => late.click());
  expect(host.querySelectorAll("[data-order]").length).toBe(1);
  expect(host.querySelector("[data-order]")?.getAttribute("data-kind")).toBe("supplier_late");
});

test("Orders to handle: all caught up", async () => {
  serve({ orders: { items: [], total: 0, counts: {}, late_after_days: 5 } });
  const host = await render(<CommerceOrdersWidget projectId="p1" widgetSettings={{ late_after_days: "5" }} />);
  expect(host.textContent).toContain("All caught up");
  expect(host.textContent).toContain("after 5 days");
  expect(host.querySelector("svg")).not.toBeNull();
});

test("Orders on All projects name the project and link to it", async () => {
  serve({
    orders: { items: [order({ project_id: "b", project_name: "Beta" })], total: 1, counts: { supplier_failed: 1 }, late_after_days: 3 },
    projects: [{ id: "a", name: "Alpha" }, { id: "b", name: "Beta" }],
  });
  const host = await render(<CommerceOrdersWidget dashboardScope="global" />);
  expect(host.textContent).toContain("Beta");
  expect(host.querySelector('a[href="/apps/commerce/page?project_id=b"]')).not.toBeNull();
  expect(host.querySelector('select[aria-label="Project"]')).not.toBeNull();
});

test("no project on project Home asks for one without fetching", async () => {
  serve({});
  const host = await render(<><CommerceSalesWidget /><CommerceOrdersWidget /></>);
  expect(requests.length).toBe(0);
  expect(host.textContent).toContain("Select a project to see sales");
  expect(host.textContent).toContain("Select a project to see orders");
});

test("errors show with a retry", async () => {
  serve({ error: "project is not visible to this user" }, 403);
  const host = await render(<CommerceOrdersWidget projectId="p1" />);
  expect(host.textContent).toContain("project is not visible to this user");
  expect(host.querySelector("button")?.textContent).toBe("Retry");
});
