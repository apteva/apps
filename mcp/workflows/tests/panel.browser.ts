// Run after building the release panel with bun run tests/panel.browser.ts.
import { chromium, expect, type Page } from "@playwright/test";
import { join } from "node:path";
import { parse } from "yaml";

const build = await Bun.build({
  entrypoints: [join(import.meta.dir, "fixture.tsx")],
  target: "browser",
  define: { "process.env.NODE_ENV": JSON.stringify("production") },
});
if (!build.success) throw new AggregateError(build.logs);
const script = await build.outputs[0].text();
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || "chrome",
});
const errors: Error[] = [];
const initial =
  "name: example\nsteps:\n - {id: first, kind: emit, topic: original}\n - {id: second, kind: emit, topic: after}\n";
let workflow = {
  id: 1,
  name: "example",
  version: 1,
  status: "active",
  source_kind: "inline",
  source: initial,
  trigger_kind: "manual",
};
let failRefresh = false;
let runStatus = "running";
let runInput: unknown;
let saves = 0;
const button = (p: Page, name: string) =>
  p.getByRole("button", { name, exact: true });
const refresh = (p: Page) => p.evaluate(() => window.refreshWorkflow!());

async function openEditor(fromHome = false) {
  const page = await browser.newPage();
  page.setDefaultTimeout(4000);
  page.on("pageerror", (e) => errors.push(e));
  await page.route("**/*", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.pathname === "/") {
      return route.fulfill({
        contentType: "text/html; charset=utf-8",
        body: '<style>svg{width:500px;height:370px}</style><main id="root"></main><script src="/app.js"></script>',
      });
    }
    if (url.pathname === "/app.js")
      return route.fulfill({
        contentType: "text/javascript; charset=utf-8",
        body: script,
      });
    const path = url.pathname.replace("/api/apps/workflows", "");
    const json = (json: unknown, status = 200) =>
      route.fulfill({ json, status });
    switch (path) {
      case "/workflows":
        return json({ workflows: [workflow] });
      case "/stages":
        return json({ stages: [] });
      case "/subscriber/status":
        return json({ state: "idle", healthy: true, lanes: [] });
      case "/workflows/1":
        if (req.method() === "PATCH") {
          const patch = req.postDataJSON();
          if (patch.expected_version !== workflow.version)
            return json({ error: "stale" }, 409);
          saves++;
          workflow = {
            ...workflow,
            version: workflow.version + 1,
            source: patch.source,
          };
        }
        if (failRefresh) return json({ error: "offline" }, 503);
        return json({ workflow });
      case "/workflows/1/runs":
        return json({
          runs: [{ id: 7, status: runStatus, workflow_id: 1, duration_ms: 0 }],
        });
      case "/runs/7/cancel":
        runStatus = "cancelling";
        return json({ cancellation_requested: true });
      case "/workflows/1/run":
        runInput = req.postData();
        return json(
          {
            run: {
              id: 8,
              status: "failed",
              workflow_name: "example",
              steps: [],
              error: "step failed",
            },
          },
          500,
        );
      default:
        return json({}, 404);
    }
  });
  await page.goto(
    "http://workflows.test/" +
      (fromHome ? "?project_id=demo&install_id=2&workflow_id=1" : ""),
  );
  if (!fromHome) await page.locator("tbody tr").click();
  await button(page, "YAML").waitFor();
  return page;
}

try {
  const a = await openEditor(true),
    b = await openEditor();
  console.log("PASS workflow editor link from Home");
  await button(a, "Cancel run").click();
  await expect(button(a, "Cancelling…")).toBeDisabled();
  await expect(button(a, "Replay")).toHaveCount(0);
  console.log("PASS cancellation pending");
  for (const p of [a, b]) await button(p, "YAML").click();
  const draft = initial.replace("original", "draft");
  await a.locator("textarea").fill(draft);
  await b.locator("textarea").fill(initial.replace("original", "external"));
  await button(b, "Save").click();
  await button(b, "Saved").waitFor();
  await button(a, "Save").click();
  await button(a, "Compare versions").click();
  await expect(a.locator("pre").last()).toContainText("external");
  await expect(a.locator("textarea")).toHaveValue(draft);
  await expect(button(a, "Save")).toBeDisabled();
  expect(saves).toBe(1);
  await button(a, "Keep draft for next save").click();
  await button(a, "Save").click();
  await button(a, "Saved").waitFor();
  expect(workflow.source).toBe(draft);
  expect(saves).toBe(2);
  console.log(
    "PASS two editors, stale save, comparison and explicit conflict resolution",
  );

  const textarea = b.locator("textarea");
  await textarea.fill(draft);
  failRefresh = true;
  const failed = b.waitForResponse((r) => r.status() === 503);
  await refresh(b);
  await failed;
  await expect(textarea).toHaveValue(draft);
  failRefresh = false;
  await refresh(b);
  await button(b, "Compare versions").waitFor();
  await expect(textarea).toHaveValue(draft);
  b.once("dialog", (dialog) => dialog.dismiss());
  await button(b, "Close workflow").click();
  await expect(textarea).toHaveValue(draft);
  await button(b, "Compare versions").click();
  b.once("dialog", (dialog) => dialog.accept());
  await button(b, "Discard draft and reload").click();
  await button(b, "Saved").waitFor();
  console.log(
    "PASS failed refresh, live conflict, close protection and reload",
  );

  await textarea.fill("name: example\nsteps: [null]\n");
  await expect(button(b, "Save")).toBeDisabled();
  await button(b, "Edit").click();
  await expect(textarea).toBeVisible();
  await textarea.fill(initial);
  await button(b, "Edit").click();
  await b
    .locator('svg[aria-label^="Workflow graph"]')
    .click({ position: { x: 70, y: 42 } });
  const input = b.locator("aside textarea").last();
  await input.fill("{");
  await expect(button(b, "Save")).toBeDisabled();
  await input.fill('{"ok":true}');
  await input.blur();
  await button(b, "goto").click();
  await b.getByLabel("Target step").selectOption("second");
  await button(b, "YAML").click();
  const first = parse(await textarea.inputValue()).steps[0];
  expect(first.on_error.goto).toBe("second");
  expect(first.input).toEqual({ ok: true });
  console.log("PASS invalid YAML and JSON, step edit and target picker");

  await button(a, "Run…").click();
  await a.locator("textarea").last().fill("false");
  await button(a, "Run").click();
  await expect(a.getByText("example run #8")).toBeVisible();
  expect(runInput).toBe("false");
  const c = await openEditor();
  await button(c, "Close workflow").click();
  await button(c, "+ New workflow").click();
  await c.getByPlaceholder("lead-capture").fill("wildcard");
  await button(c, "event").click();
  await c.getByPlaceholder("tables", { exact: true }).fill("tables");
  await c.getByPlaceholder("row.inserted").fill("*");
  expect(parse(await c.locator("textarea").inputValue()).trigger.topic).toBe(
    "*",
  );
  console.log("PASS wildcard event starter");
  expect(errors).toEqual([]);
  console.log("PASS false input and failed run trace");
} finally {
  await browser.close();
}
