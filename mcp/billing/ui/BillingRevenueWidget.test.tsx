import { afterAll, afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import BillingRevenueWidget from "./BillingRevenueWidget";
import { revenueAPIURL, revenueDelta, revenuePageLink, revenuePreferences, type RevenueStats } from "./revenue";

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

function stats(over: Partial<RevenueStats> = {}): RevenueStats {
  return {
    currency: "EUR",
    currencies: ["EUR"],
    period_months: 6,
    months: ["2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11"].map((month, i) => ({
      month, revenue_cents: (i + 1) * 100000, payment_count: i + 1,
    })),
    period_revenue_cents: 2100000,
    previous_period_revenue_cents: 1400000,
    this_month_revenue_cents: 600000,
    last_month_revenue_cents: 500000,
    outstanding_cents: 250000,
    open_invoices: 3,
    overdue_cents: 0,
    overdue_invoices: 0,
    paid_invoices_this_month: 4,
    ...over,
  };
}

function serve(body: unknown, status = 200) {
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requests.push(new URL(String(input), "http://localhost"));
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
}

async function render(props: Parameters<typeof BillingRevenueWidget>[0]) {
  const host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host as unknown as Element);
  await act(async () => root!.render(<BillingRevenueWidget {...props} />));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  return host;
}

const tile = (host: Element, key: string) => host.querySelector(`[data-stat="${key}"]`)?.textContent || "";

test("preferences default to 6 months and accept 12 and 24", () => {
  expect(revenuePreferences({})).toEqual({ months: 6 });
  expect(revenuePreferences({ months: "12" })).toEqual({ months: 12 });
  expect(revenuePreferences({ months: "24" })).toEqual({ months: 24 });
  expect(revenuePreferences({ months: "7" })).toEqual({ months: 6 });
});

test("project URL carries the project; global URL carries scope and the picked project only", () => {
  const project = new URL(revenueAPIURL({ projectId: "p1", installId: 9 }, { months: 12 }), "http://x");
  expect(project.pathname).toBe("/api/apps/billing/stats");
  expect(project.searchParams.get("project_id")).toBe("p1");
  expect(project.searchParams.get("months")).toBe("12");
  expect(project.searchParams.get("install_id")).toBe("9");
  expect(project.searchParams.get("scope")).toBeNull();

  const global = new URL(revenueAPIURL({ dashboardScope: "global", projectId: "ignored" }, { months: 6 }), "http://x");
  expect(global.searchParams.get("scope")).toBe("global");
  expect(global.searchParams.get("project_id")).toBeNull();
  const picked = new URL(revenueAPIURL({ dashboardScope: "global" }, { months: 6 }, "p2", "USD"), "http://x");
  expect(picked.searchParams.get("project_id")).toBe("p2");
  expect(picked.searchParams.get("currency")).toBe("USD");
});

test("page link needs a project", () => {
  expect(revenuePageLink({ projectId: "p1" })).toBe("/apps/billing/page?project_id=p1");
  expect(revenuePageLink({ dashboardScope: "global" })).toBeNull();
  expect(revenuePageLink({ dashboardScope: "global" }, "p2")).toBe("/apps/billing/page?project_id=p2");
});

test("delta labels", () => {
  expect(revenueDelta(600, 500)).toEqual({ label: "+20%", direction: "up" });
  expect(revenueDelta(400, 500)).toEqual({ label: "-20%", direction: "down" });
  expect(revenueDelta(0, 0).direction).toBe("flat");
  expect(revenueDelta(100, 0)).toEqual({ label: "New", direction: "up" });
});

test("project Home shows headline tiles and one bar per month", async () => {
  serve({ stats: stats() });
  const host = await render({ appName: "billing", projectId: "p1" });
  expect(requests[0].searchParams.get("project_id")).toBe("p1");
  expect(tile(host, "this_month")).toContain("+20% vs last month");
  expect(tile(host, "period")).toContain("+50% vs previous");
  expect(tile(host, "outstanding")).toContain("3 open invoices");
  expect(tile(host, "overdue")).toContain("Nothing overdue");
  expect(host.querySelectorAll("[data-month]").length).toBe(6);
  expect(host.querySelector('select[aria-label="Project"]')).toBeNull();
  expect(host.querySelector('select[aria-label="Currency"]')).toBeNull();
  expect(host.querySelector('a[href^="/apps/billing/page"]')).not.toBeNull();
});

test("overdue balance is flagged", async () => {
  serve({ stats: stats({ overdue_cents: 120000, overdue_invoices: 2 }) });
  const host = await render({ projectId: "p1" });
  expect(tile(host, "overdue")).toContain("2 past due");
  expect(host.querySelector('[data-stat="overdue"] .text-red')).not.toBeNull();
});

test("All projects shows the project filter, revenue by project with colours, and no page link", async () => {
  serve({
    stats: stats({
      currencies: ["EUR", "USD"],
      by_project: [
        { project_id: "a", project_name: "Alpha", revenue_cents: 1500000 },
        { project_id: "b", project_name: "Beta", revenue_cents: 600000 },
      ],
    }),
    projects: [{ id: "a", name: "Alpha" }, { id: "b", name: "Beta" }],
  });
  const host = await render({
    dashboardScope: "global",
    widgetContext: { projects: [{ id: "a", name: "Alpha", color: "#ff6600" }, { id: "b", name: "Beta", color: "not-a-colour" }] },
  });
  expect(requests[0].searchParams.get("scope")).toBe("global");
  expect(host.querySelector('select[aria-label="Project"]')).not.toBeNull();
  expect(host.querySelector('select[aria-label="Currency"]')).not.toBeNull();
  expect(host.querySelectorAll("[data-project]").length).toBe(2);
  expect(host.textContent).toContain("across projects");
  expect(host.querySelector('a[href^="/apps/billing/page"]')).toBeNull();
  const dots = host.querySelectorAll('[data-project] span[aria-hidden="true"]');
  expect(dots.length).toBe(1);
});

test("no project on project Home asks for one without fetching", async () => {
  serve({ stats: stats() });
  const host = await render({});
  expect(requests.length).toBe(0);
  expect(host.textContent).toContain("Select a project");
});

test("errors show with a retry", async () => {
  serve({ error: "project is not visible to this user" }, 403);
  const host = await render({ projectId: "p1" });
  expect(host.textContent).toContain("project is not visible to this user");
  expect(host.querySelector("button")?.textContent).toBe("Retry");
});
