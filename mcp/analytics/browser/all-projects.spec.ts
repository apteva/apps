import { test, expect, type Page, type APIRequestContext } from "@playwright/test";

const DAY = 86_400_000;
const API = "/api/apps/analytics";
const PROJECTS = [{ id: "shop", name: "Shop" }, { id: "studio", name: "Studio" }, { id: "office", name: "Office" }];
const money = (topic: string) => ({ source: { aggregation: "sum_money", app: "books", topic, value: "props.cents", currency_field: "props.currency", amount_unit: "minor" } });

const event = async (request: APIRequestContext, project: string, topic: string, cents: number, daysAgo = 0) => {
  const r = await request.post(`/__test/track?project_id=${project}`, { data: { app: "books", event: topic, ts: Date.now() - daysAgo * DAY, props: { cents, currency: "EUR" } } });
  expect(r.ok(), await r.text()).toBeTruthy();
};
const prepare = async (request: APIRequestContext) => {
  await request.post("/__test/reset");
  expect((await request.post("/__test/projects", { data: PROJECTS })).ok()).toBeTruthy();
  for (const m of [
    { key: "money_in", label: "Money in", format: "currency", currency: "EUR", expression: money("payment") },
    { key: "money_out", label: "Money out", format: "currency", currency: "EUR", expression: money("bill") },
    { key: "cost_share", label: "Costs of income", format: "percent", currency: "EUR", expression: { op: "divide", left: { metric: "money_out" }, right: { metric: "money_in" } } },
  ]) expect((await request.post(`${API}/metrics?scope=global`, { data: m })).ok()).toBeTruthy();
  await event(request, "shop", "payment", 900_000, 1);
  await event(request, "studio", "payment", 300_000, 40);
  for (const ago of [80, 81, 82]) await event(request, "office", "bill", 100_000, ago);
};
const openAll = async (page: Page) => {
  await page.goto("/?projectId=shop");
  await page.getByRole("button", { name: "All projects", exact: true }).click();
};
const day = (offset: number) => new Date(Date.now() + offset * DAY).toISOString().slice(0, 10);

test.describe.configure({ mode: "serial" });

test("All projects adds up the activity and can show one of them", async ({ page, request }) => {
  await prepare(request);
  await openAll(page);
  await expect(page.getByRole("button", { name: "Tracking", exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "All", exact: true }).click();
  const events = page.getByText("Events", { exact: true }).locator("..");
  await expect(events).toContainText("5");
  await expect(page.getByText("Office · ").first()).toBeVisible();
  await page.getByLabel("Project filter").selectOption("studio");
  await expect(events).toContainText("1");
  await page.getByRole("button", { name: "This project", exact: true }).click();
  await expect(page.getByRole("button", { name: "Tracking", exact: true })).toBeVisible();
  await expect(page.getByLabel("Project filter")).toHaveCount(0);
});

test("a goal can cover every project or chosen ones", async ({ page, request }) => {
  await openAll(page);
  await page.getByRole("button", { name: "Objectives", exact: true }).click();
  await page.getByRole("button", { name: "New objective" }).click();
  await page.getByLabel("Objective name").fill("The business");
  await page.getByLabel("Saved metric").selectOption("money_in");
  await page.getByLabel("Target value (EUR)").fill("45000");
  await page.getByLabel("Period", { exact: true }).selectOption("custom");
  await page.getByLabel("First day").fill(day(-100));
  await page.getByLabel("Last day").fill(day(265));
  await page.getByRole("button", { name: "Add another target" }).click();
  const second = page.getByRole("group", { name: "Target 2" });
  await second.getByLabel("Saved metric").selectOption("cost_share");
  await second.getByLabel("Goal", { exact: true }).selectOption("at_most");
  await second.getByLabel("Target value (25 means 25%)").fill("30");
  await second.getByLabel("Period", { exact: true }).selectOption("custom");
  await second.getByLabel("First day").fill(day(-100));
  await second.getByLabel("Last day").fill(day(265));
  await page.getByRole("button", { name: "Create objective" }).click();

  const card = page.getByRole("region", { name: "The business" });
  await expect(card).toContainText("All projects");
  await expect(card).toContainText(/12,000.* of .*45,000/);
  await expect(card).toContainText(/Needs .*3,\d{3}.* a month/);
  await expect(card).toContainText("25% limit 30%");
  await expect(card).toContainText("Nothing new since: Office, bill (");
  await card.getByText("By project").first().click();
  await expect(card.getByRole("row", { name: /Shop.*9,000/ })).toBeVisible();
  await expect(card.getByRole("row", { name: /Studio.*3,000/ })).toBeVisible();
  await card.getByText("Month by month").click();
  await expect(card.getByRole("row", { name: /3,750/ }).first()).toBeVisible();

  // Only one project counts from now on.
  await card.getByRole("button", { name: "Edit objective" }).click();
  await card.getByLabel("Projects", { exact: true }).selectOption("some");
  await card.getByRole("button", { name: "Save objective" }).click();
  await expect(card.getByRole("alert")).toContainText("Choose at least one project");
  await card.getByLabel("Studio").check();
  await card.getByRole("button", { name: "Save objective" }).click();
  await expect(card).toContainText(/3,000.* of .*45,000/);

  // It stays out of the projects' own lists.
  await page.getByRole("button", { name: "This project", exact: true }).click();
  await expect(page.getByText("No objectives yet.")).toBeVisible();
});

test("next year's goal says what every month needs before it starts", async ({ page, request }) => {
  await prepare(request);
  const year = new Date().getUTCFullYear() + 1;
  const r = await request.post(`${API}/objectives?scope=global`, { data: { name: "Next year", targets: [{ name: "Revenue", target_value: 45000, unit: "money", currency: "EUR", direction: "at_least",
    first_day: `${year}-01-01`, last_day: `${year}-12-31`, timezone: "Europe/Paris", query: { metric: "money_in" } }] } });
  expect(r.ok(), await r.text()).toBeTruthy();
  await openAll(page);
  await page.getByRole("button", { name: "Objectives", exact: true }).click();
  const card = page.getByRole("region", { name: "Next year" });
  await expect(card).toContainText("Not started");
  await expect(card).toContainText(/Needs .*3,750.* a month/);
});
