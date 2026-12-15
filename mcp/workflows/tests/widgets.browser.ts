// Run after building the release bundles. All routes are local fixtures.
import { chromium, expect } from "@playwright/test";
import { join } from "node:path";
const build = await Bun.build({
  entrypoints: [join(import.meta.dir, "home.tsx")],
  target: "browser",
  define: { "process.env.NODE_ENV": JSON.stringify("production") },
});
if (!build.success) throw new AggregateError(build.logs);
const script = await build.outputs[0].text();
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || "chrome",
});
const page = await browser.newPage({ viewport: { width: 960, height: 750 } });
page.setDefaultTimeout(5000);
const errors: Error[] = [];
page.on("pageerror", (e) => errors.push(e));
const projects = [
  { id: "a", name: "Sales" },
  { id: "b", name: "Support" },
];
const run = {
  id: 123,
  project_id: "a",
  workflow_id: 77,
  name: "new-lead-follow-up",
  version: 4,
  status: "running",
  started_at: new Date(Date.now() - 9000).toISOString(),
  steps: [
    {
      id: "verify",
      kind: "app",
      app: "email-checker",
      status: "ok",
      duration_ms: 230,
    },
    { id: "contact", kind: "app", app: "crm", status: "ok", duration_ms: 800 },
    { id: "score_lead", kind: "function", app: "functions", status: "running" },
    { id: "follow_up", app: "tasks", kind: "app", status: "waiting" },
    { id: "notify", kind: "app", app: "messaging", status: "waiting" },
  ],
};
const recent = [
  "sync-contacts",
  "order-confirmation",
  "daily-digest",
  "assign-leads",
].map((name, i) => ({
  ...run,
  id: 122 - i,
  name,
  duration_ms: 2200 + i * 320,
  started_at: new Date(Date.now() - (i + 1) * 120000).toISOString(),
  status: i === 1 ? "failed" : "completed",
  steps: [],
}));
const upcoming = [
  {
    id: 1,
    name: "Daily digest",
    next_run_at: new Date(Date.now() + 300000).toISOString(),
    project_id: "a",
  },
  {
    id: 2,
    name: "Sync contacts",
    next_run_at: new Date(Date.now() + 6550000).toISOString(),
    project_id: "b",
    retry: true,
  },
];
let detail = 0,
  fail = false,
  wrongProject = false;
const css = `*{box-sizing:border-box}body{font-family:Arial;--text:#20242a;--text-muted:#626b76;--bg-hover:#f6f7f9;--bg-card:#fff;--bg-subtle:#f6f7f9;--border:#e4e6eb;--accent:#c25210}main{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}button,a{font:inherit;background:none;border:0;padding:0;color:inherit;text-align:left}h2{margin:0}@media(max-width:725px){main{grid-template-columns:minmax(0,1fr)}}`;
await page.route("**/*", async (route) => {
  const u = new URL(route.request().url()),
    q = u.searchParams,
    path = u.pathname;
  const json = (data: object) => route.fulfill({ json: { projects, ...data } });
  if (path === "/")
    return route.fulfill({
      contentType: "text/html; charset=utf-8",
      body:
        "<!doctype html><style>" +
        css +
        '</style><main></main><script src="/app.js"></script>',
    });
  if (path === "/app.js")
    return route.fulfill({
      contentType: "application/javascript",
      body: script,
    });
  if (path.endsWith("icon.svg")) {
    const slug = path.split("/")[3];
    if (slug === "tasks") return route.fulfill({ status: 404 });
    return route.fulfill({
      contentType: "image/svg+xml",
      body: await Bun.file(
        join(import.meta.dir, "../../", slug, "ui/icon.svg"),
      ).text(),
    });
  }
  if (
    q.get("install_id") !== "42" ||
    !(q.get("project_id") === "a" || q.get("scope") === "global")
  )
    wrongProject = true;
  const empty = q.get("selected") === "b";
  if (path.endsWith("/overview"))
    return json({
      active: empty ? 0 : 12,
      start: new Date(Date.now() - 86400000).toISOString(),
      hours: Array.from({ length: 24 }, (_, i) =>
        empty
          ? {}
          : {
              completed: 3 + (i % 7),
              failed: i === 6 ? 4 : 0,
              running: i === 23 ? 1 : 0,
              cancelled: i === 15 ? 2 : 0,
            },
      ),
    });
  if (path.endsWith("/upcoming"))
    return json({
      upcoming: empty
        ? []
        : upcoming.filter(
            (j) => !q.get("project_id") || q.get("project_id") === j.project_id,
          ),
      unavailable: empty ? 1 : 0,
    });
  if (path.endsWith("/runs")) {
    if (fail) return route.fulfill({ status: 503 });
    if (q.get("run_id") === "123") {
      detail++;
      return json({
        run:
          detail === 1
            ? run
            : {
                ...run,
                status: "completed",
                duration_ms: 14000,
                steps: run.steps.map((s) => ({ ...s, status: "ok" })),
              },
      });
    }
    if (q.has("run_id"))
      return json({
        run: {
          ...recent[1],
          steps: [
            {
              id: "send_receipt",
              kind: "app",
              app: "messaging",
              status: "error",
              error: "Missing email address",
            },
          ],
          error: "Delivery failed",
        },
      });
    return json(empty ? { live: [], recent: [] } : { live: [run], recent });
  }
  return route.fulfill({ status: 404 });
});
const shot = async (name: string) => {
  if (process.env.WIDGET_SHOTS)
    await page.screenshot({
      path: join(process.env.WIDGET_SHOTS, name + ".png"),
      fullPage: true,
    });
};
try {
  await page.goto("http://local.test/");
  const watch = page.getByRole("button", { name: "Watch live" });
  await watch.waitFor();
  await expect(
    page.locator(".wf-schedules").getByText("Daily digest"),
  ).toBeVisible();
  await expect(page.locator(".wf-bars>div")).toHaveCount(24);
  expect(
    await page
      .locator(".wf-bars>div>div")
      .first()
      .evaluate((n) => n.getBoundingClientRect().height),
  ).toBeGreaterThan(0);
  await expect(page.locator(".wf-track img")).toHaveCount(4);
  await shot("home");
  await watch.click();
  await expect(page.getByText("score lead")).toBeVisible();
  await expect(
    page.getByRole("link", { name: "Open workflow editor" }),
  ).toHaveAttribute("href", /project_id=a.*workflow_id=77/);
  await shot("live");
  await expect(page.getByText("completed", { exact: true })).toBeVisible({
    timeout: 5000,
  });
  await page.getByRole("button", { name: "Workflow runs" }).click();
  await page.getByText("order-confirmation").click();
  await expect(page.getByText("Missing email address")).toBeVisible();
  await page.getByRole("button", { name: "Workflow runs" }).click();
  console.log(
    "PASS live updates, app fallback, failure details and editor link",
  );
  await page
    .getByRole("region", { name: "Workflow runs" })
    .getByRole("combobox")
    .selectOption("b");
  await expect(page.getByText("No workflows running")).toBeVisible();
  await expect(page.getByText(/Jobs schedules unavailable/)).toBeVisible();
  await expect(
    page.locator(".wf-schedules").getByText("Daily digest"),
  ).toHaveCount(0);
  await page.getByRole("combobox").first().selectOption("b");
  await expect(page.getByText("No runs yet")).toBeVisible();
  await expect(page.getByText("—", { exact: true })).toBeVisible();
  console.log(
    "PASS global scope, independent filtering, unavailable schedules and empty states",
  );
  await page.setViewportSize({ width: 320, height: 760 });
  fail = true;
  await page.goto("http://local.test/?project=a&full");
  await expect(page.getByRole("alert")).toBeVisible();
  fail = false;
  await page.getByRole("alert").getByRole("button").click();
  await watch.waitFor();
  await page.locator(".wf-schedules").getByText("Daily digest").waitFor();
  await expect(page.getByRole("combobox")).toHaveCount(0);
  await shot("mobile");
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(320);
  expect(wrongProject).toBe(false);
  expect(errors).toEqual([]);
  console.log("PASS project scope, retry, narrow viewport and full width");
} finally {
  await browser.close();
}
