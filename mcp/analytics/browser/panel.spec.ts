import { test, expect, type Page, type APIRequestContext } from "@playwright/test";

// Each test has a project of its own, so they do not depend on each other.
const track = (request: APIRequestContext, project: string, event: string, props: object, extra: object = {}) =>
  request.post(`/__test/track?project_id=${project}`, { data: { app: "site", event, props, ...extra } });
const open = async (page: Page, project: string, tab?: string) => {
  await page.goto(`/?projectId=${project}`);
  if (tab) await page.getByRole("button", { name: tab, exact: true }).click();
};
const tile = (page: Page, label: string) => page.getByText(label, { exact: true }).locator("..");

test("Overview leads with visitors and pages, and filters numbers", async ({ page, request }) => {
  for (const [i, path] of ["/", "/", "/pricing"].entries()) {
    expect((await track(request, "web", "page_view", { path, seats: 5, visitor_id: `v${i % 2}` }, { session_id: `s${i}` })).ok()).toBeTruthy();
  }
  await track(request, "web", "signup", { seats: 9 });
  await open(page, "web");
  await expect(tile(page, "Visitors")).toContainText("2");
  await expect(tile(page, "Sessions")).toContainText("3");
  await expect(tile(page, "All events")).toContainText("4");
  await expect(page.getByRole("button", { name: "/pricing 1" })).toBeVisible();
  await expect(page.getByRole("group", { name: /Analytics trend/ })).toBeVisible();

  let summaries = 0;
  page.on("request", (r) => { if (r.url().includes("/summary?")) summaries++; });
  await page.getByLabel("Property", { exact: true }).pressSequentially("seats", { delay: 30 });
  await page.getByLabel("Property value").pressSequentially("5", { delay: 30 });
  await expect(tile(page, "All events")).toContainText("3");
  expect(summaries).toBeLessThanOrEqual(2);

  await page.getByRole("button", { name: "Clear" }).click();
  await expect(tile(page, "All events")).toContainText("4");
  await page.getByRole("button", { name: "/pricing 1" }).click();
  await expect(tile(page, "Page views")).toContainText("1");
});

test("Overview shows a failure as a failure, not as zeros", async ({ page }) => {
  await page.route("**/summary?**", (r) => r.fulfill({ status: 500, body: "database is busy" }));
  await open(page, "failing");
  await expect(page.getByRole("alert")).toContainText("database is busy");
  await expect(page.getByText("Events", { exact: true })).toHaveCount(0);
});

test("a project with no events says how to start", async ({ page }) => {
  await open(page, "nothing");
  await page.getByRole("button", { name: "Set up tracking" }).click();
  await expect(page.getByText("Install on your site")).toBeVisible();
});

test("editing a dashboard keeps the viewer's filters", async ({ page, request }) => {
  await track(request, "keep", "page_view", { path: "/a" });
  const api = "/api/apps/analytics";
  const d = await (await request.post(`${api}/dashboards?project_id=keep`, { data: {
    name: "Filtered", config: { filters: [{ key: "window", label: "Time range", type: "date_window", default: "90d" }] },
  } })).json();
  await request.post(`${api}/dashboards/${d.id}/widgets?project_id=keep`, { data: { type: "stat", title: "Views", config: { topic: "page_view", window: "$filters.window", aggregation: "count" } } });
  await open(page, "keep", "Dashboards");
  await page.getByLabel("Time range").selectOption("7d");
  await page.getByRole("button", { name: "Edit widget" }).click();
  await expect(page.getByLabel("Period", { exact: true })).toHaveValue("$filters.window");
  await page.getByLabel("Widget title").fill("Views now");
  await page.getByRole("button", { name: "Save widget" }).click();
  await expect(page.getByText("Views now", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Time range")).toHaveValue("7d");

  await page.getByRole("button", { name: "Rename" }).click();
  await page.getByLabel("Dashboard name", { exact: true }).fill("Renamed");
  await page.getByRole("button", { name: "Save name" }).click();
  await expect(page.getByRole("heading", { name: "Renamed" })).toBeVisible();
  await expect(page.getByLabel("Time range")).toHaveValue("7d");

  await page.getByLabel("Add widget").selectOption("table");
  await page.getByRole("button", { name: "Save widget" }).click();
  await expect(page.getByRole("cell", { name: "/a" })).toBeVisible();

  await page.getByRole("button", { name: "Delete dashboard" }).click();
  await page.getByRole("button", { name: "Keep" }).click();
  await expect(page.getByRole("heading", { name: "Renamed" })).toBeVisible();
  await page.getByRole("button", { name: "Delete dashboard" }).click();
  await page.getByRole("group", { name: /Delete it with/ }).getByRole("button", { name: "Delete dashboard" }).click();
  await expect(page.getByText("Or start from a template")).toBeVisible();
});

test("a template makes one dashboard, and only when asked", async ({ page, request }) => {
  await open(page, "template", "Dashboards");
  await page.getByRole("button", { name: "Use Website traffic" }).click();
  await expect(page.getByRole("heading", { name: "Website Traffic" })).toBeVisible();
  await page.getByRole("button", { name: "New dashboard" }).click();
  await page.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("button", { name: "Website Traffic", exact: true }).click();
  const { dashboards } = await (await request.get("/api/apps/analytics/dashboards?project_id=template")).json();
  expect(dashboards).toHaveLength(1);
});

test("capture starts at every event and warns at 0%", async ({ page }) => {
  await open(page, "capture", "Capture");
  const share = page.getByLabel("Share of events kept, in percent");
  await expect(share).toHaveValue("100");
  await page.getByLabel("Record events in this project").check();
  await share.fill("0");
  await expect(page.getByRole("alert")).toContainText("0% of events");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/^Not saved/)).toBeVisible();
  await share.fill("100");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Saved", { exact: true })).toBeVisible();
});

test("every tab fits a phone, and nothing overlaps on Dashboards", async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  for (const template of ["website_traffic", "patreon_overview"]) {
    await request.post("/api/apps/analytics/dashboards?project_id=phone", { data: { template } });
  }
  await track(request, "phone", "page_view", { path: "/a-rather-long-path/that-goes-on-and-on-and-on-for-a-while" });
  await open(page, "phone");
  for (const tab of ["Overview", "Dashboards", "Objectives", "Tracking", "Capture", "Catalog", "Manage"]) {
    await page.getByRole("button", { name: tab, exact: true }).click();
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), tab).toBeLessThanOrEqual(0);
  }
  await page.getByRole("button", { name: "Dashboards", exact: true }).click();
  const list = (await page.locator("aside").boundingBox())!;
  const title = (await page.getByRole("heading", { level: 2 }).boundingBox())!;
  expect(title.y).toBeGreaterThanOrEqual(list.y + list.height);
});

test("capture shows past interruptions as information, and only a current error as a warning", async ({ page }) => {
  let last_error = "";
  await page.route("**/capture?**", (r) => r.fulfill({ json: { enabled: true, mode: "all", sample_rate: 1, captured: 5, failed: 0, gaps: 480, last_error } }));
  await open(page, "gaps", "Capture");
  await expect(page.getByText(/Interruptions so far, across all projects: 480/)).toBeVisible();
  await expect(page.getByRole("status")).toHaveCount(0);
  last_error = "unexpected status 503";
  await open(page, "gaps", "Capture");
  await expect(page.getByRole("status")).toContainText("503");
});
