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

const DAY = 86400000;
const monthsAgo = (n: number, day = 2) => { const d = new Date(); return Date.UTC(d.getUTCFullYear(), d.getUTCMonth() - n, day, 12); };
const goals = async (request: APIRequestContext, project: string) => (await (await request.get(`/api/apps/analytics/objectives?project_id=${project}`)).json()).objectives;
const addGoal = async (request: APIRequestContext, project: string, name: string, target: object, extra: object = {}) => {
  const r = await request.post(`/api/apps/analytics/objectives?project_id=${project}`, { data: { name, targets: [{ name, unit: "count", direction: "at_least", timezone: "UTC", query: { aggregation: "count", topic: "signup" }, ...target }], ...extra } });
  expect(r.ok(), await r.text()).toBeTruthy();
};

test("a monthly goal is made in one form, in the viewer's timezone", async ({ page, request }) => {
  await track(request, "newgoal", "signup", {});
  await open(page, "newgoal", "Objectives");
  await page.getByRole("button", { name: "New objective" }).click();
  await page.getByLabel("Objective name").fill("Grow");
  await page.getByLabel("Event topic").fill("signup");
  await page.getByLabel("Target value").fill("500");
  await page.getByText("Owner, notes and status").click();
  await page.getByLabel("Owner", { exact: true }).selectOption("user");
  await page.getByLabel("Owner name").fill("Sam");
  await page.getByRole("button", { name: "Create objective" }).click();
  const card = page.getByRole("region", { name: "Grow" });
  await expect(card).toContainText("Number of signup events");
  await expect(card).toContainText("1 of 500");
  await expect(card).toContainText("Owner: Sam");
  const [goal] = await goals(request, "newgoal");
  expect(goal.targets[0].repeat).toBe("month");
  expect(goal.targets[0].timezone).toBe(await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone));

  // Editing one thing changes nothing else.
  await card.getByRole("button", { name: "Edit objective" }).click();
  await card.getByLabel("Target value").fill("600");
  await card.getByRole("button", { name: "Save objective" }).click();
  await expect(card).toContainText("1 of 600");
  const [edited] = await goals(request, "newgoal");
  const same = ({ target_value, updated_at, last_progress, ...t }: any) => t;
  expect(same(edited.targets[0])).toEqual(same(goal.targets[0]));
  expect(edited.owner_id).toBe("Sam");
});

test("goals that are behind come first and past periods are listed", async ({ page, request }) => {
  for (const [ago, n] of [[2, 3], [1, 1]]) for (let i = 0; i < n; i++) await track(request, "history", "signup", {}, { ts: monthsAgo(ago) });
  await track(request, "history", "trial", {});
  for (let i = 0; i < 2; i++) await track(request, "history", "signup", {});
  await addGoal(request, "history", "Fine", { target_value: 0, repeat: "month" });
  await addGoal(request, "history", "Late", { target_value: 100, query: { aggregation: "count", topic: "trial" }, period_start: Date.now() - 20 * DAY, period_end: Date.now() + 5 * DAY });
  await addGoal(request, "history", "Monthly", { target_value: 2, repeat: "month", first_day: new Date(monthsAgo(2)).toISOString().slice(0, 10) });
  expect((await request.post("/__test/goal-periods?project_id=history")).ok()).toBeTruthy();
  await open(page, "history", "Objectives");
  await expect(page.getByRole("heading", { level: 3 }).first()).toHaveText("Late");
  await expect(page.getByRole("region", { name: "Late" })).toContainText(/Behind.*On pace for 1, should be 80 by now/);
  const card = page.getByRole("region", { name: "Monthly" });
  await expect(card).toContainText("Met 1 of the last 2 months");
  await card.getByText("Met 1 of the last 2 months").click();
  await expect(card.getByRole("row").nth(1)).toContainText("Missed");
  await expect(card.getByRole("row").nth(2)).toContainText("Met");
});

test("a goal can follow a saved metric and switch back to events", async ({ page, request }) => {
  await track(request, "metricgoal", "signup", {});
  const count = (topic: string) => ({ source: { topic, aggregation: "count" } });
  expect((await request.post("/api/apps/analytics/metrics?project_id=metricgoal", { data: { key: "rate", label: "Conversion rate", format: "percent", expression: { op: "safe_divide", left: count("signup"), right: count("signup") } } })).ok()).toBeTruthy();
  await open(page, "metricgoal", "Objectives");
  await page.getByRole("button", { name: "New objective" }).click();
  await page.getByLabel("Objective name").fill("Convert");
  await page.getByLabel("Saved metric").selectOption("rate");
  await page.getByLabel("Target value (25 means 25%)").fill("30");
  await page.getByRole("button", { name: "Create objective" }).click();
  const card = page.getByRole("region", { name: "Convert" });
  await expect(card).toContainText("100% of 30%");
  await card.getByRole("button", { name: "Edit objective" }).click();
  await card.getByLabel("Saved metric").selectOption("");
  await card.getByLabel("Target value").fill("5");
  await card.getByRole("button", { name: "Save objective" }).click();
  await expect(card).toContainText("1 of 5");
});

test("a goal set from a widget is filled in and linked to it", async ({ page, request }) => {
  await track(request, "widgetgoal", "signup", {});
  const d = await (await request.post("/api/apps/analytics/dashboards?project_id=widgetgoal", { data: { project_id: "widgetgoal", name: "Main" } })).json();
  const w = await request.post(`/api/apps/analytics/dashboards/${d.id}/widgets?project_id=widgetgoal`, { data: { type: "stat", title: "Signups", config: { topic: "signup", aggregation: "count", window: "30d" } } });
  expect(w.ok(), await w.text()).toBeTruthy();
  await open(page, "widgetgoal", "Dashboards");
  await page.getByText("Goals", { exact: true }).click();
  await page.getByRole("button", { name: "Set a goal for this" }).click();
  await expect(page.getByLabel("Objective name")).toHaveValue("Signups");
  await expect(page.getByLabel("Event topic")).toHaveValue("signup");
  await page.getByLabel("Target value").fill("40");
  await page.getByRole("button", { name: "Create objective" }).click();
  await expect(page.getByText("Goals (1)")).toBeVisible();
  await expect(page.getByText("1 · ≥ 40")).toBeVisible();
  // The period is named in the goal's own timezone.
  const month = await page.evaluate(() => new Date().toLocaleDateString("en-GB", { month: "long", year: "numeric" }));
  await expect(page.getByText(month, { exact: true })).toBeVisible();
});
