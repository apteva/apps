import { afterEach, beforeEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import ComputePanel from "./ComputePanel";

const originalFetch = globalThis.fetch;
const initial = new Window();
Object.assign(globalThis, { window: initial, document: initial.document, IS_REACT_ACT_ENVIRONMENT: true });
const { createRoot } = await import("react-dom/client");
let browser: Window;
let root: Root;
let container: HTMLElement;

const queued = { id: 12, owner_app: "media", status: "queued", can_cancel: true, priority: 10, resource_class: "render", timeout_s: 30, queued_at: "2026-12-06T09:00:00Z" };
const cancelled = { ...queued, status: "cancelled", can_cancel: false };
const completed = { ...queued, id: 9, status: "ok", can_cancel: false, output: "render complete" };
const json = (body: unknown, status = 200) => Response.json(body, { status });

beforeEach(() => {
  browser = new Window();
  Object.assign(globalThis, { window: browser, document: browser.document, HTMLElement: browser.HTMLElement });
  container = browser.document.createElement("div") as unknown as HTMLElement;
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  globalThis.fetch = originalFetch;
  await browser.happyDOM.close();
});

async function open(projectId = "project-one") {
  await act(async () => root.render(<ComputePanel projectId={projectId} installId={17} />));
}

function findButton(label: string) {
  return [...container.querySelectorAll("button")].find(button => button.textContent?.startsWith(label));
}

async function click(label: string) {
  const button = findButton(label);
  expect(button).toBeDefined();
  await act(async () => button!.click());
}

test("lists scoped jobs and fetches output only for the selected run", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (input: string) => {
    calls.push(input);
    if (input.includes("/summary")) return json({ counts: { queued: 1, ok: 1 }, pending: [queued], running: [], recent: [{ ...completed, output: undefined }], enabled: true });
    return json({ job: completed });
  }) as typeof fetch;
  await open();
  expect(calls).toEqual(["/api/apps/compute/summary?project_id=project-one&install_id=17"]);
  expect(findButton("#12")).toBeDefined();
  await click("Recent runs");
  expect(container.querySelector("pre")).toBeNull();
  await click("#9");
  expect(container.querySelector("pre")?.textContent).toBe("render complete");
  expect(calls[1]).toContain("/jobs/9?project_id=project-one&install_id=17");
  expect(findButton("Cancel job")).toBeUndefined();
});

test("cancellation confirms first and updates the UI from the server result", async () => {
  let requested = false;
  globalThis.fetch = (async (input: string, init?: RequestInit) => {
    if (input.includes("/summary")) return json({ counts: requested ? { cancelled: 1 } : { queued: 1 }, pending: requested ? [] : [queued], running: [], recent: requested ? [cancelled] : [], enabled: true });
    if (init?.method === "POST") {
      expect(input).toContain("/jobs/12/cancel?project_id=project-one&install_id=17");
      requested = true;
    }
    return json({ job: requested ? cancelled : queued });
  }) as typeof fetch;
  await open();
  await click("#12");
  await click("Cancel job");
  expect(requested).toBe(false);
  await click("Confirm cancellation");
  expect(requested).toBe(true);
  expect(container.querySelector("aside .compute-status")?.textContent).toBe("Cancelled");
  expect(findButton("Cancel job")).toBeUndefined();
  expect(container.textContent).toContain("No jobs are waiting to run.");
});

test("project changes discard selection and pending responses", async () => {
  let resolveDetail!: (response: Response) => void;
  globalThis.fetch = (async (input: string) => {
    if (input.includes("/jobs/12")) return new Promise<Response>(resolve => { resolveDetail = resolve; });
    return json({ counts: {}, pending: input.includes("project-one") ? [queued] : [], running: [], recent: [], enabled: true });
  }) as typeof fetch;
  await open();
  await click("#12");
  await open("project-two");
  await act(async () => resolveDetail(json({ job: completed })));
  expect(container.querySelector("aside")).toBeNull();
  expect(container.textContent).not.toContain("render complete");
});

test("shows RunPod routing and structured output in job detail", async () => {
  const invocation = { ...completed, target: "text-inference", executor: "runpod", output: undefined, result: { text: "hello" } };
  globalThis.fetch = (async (input: string) => input.includes("/summary")
    ? json({ counts: { ok: 1 }, pending: [], running: [], recent: [{ ...invocation, result: undefined }], enabled: true })
    : json({ job: invocation })) as typeof fetch;
  await open();
  await click("Recent runs");
  await click("#9");
  expect(container.querySelector("aside")?.textContent).toContain("RunPod Serverless");
  expect(container.querySelector("aside")?.textContent).toContain("text-inference");
  expect(container.querySelector("pre")?.textContent).toContain('"text": "hello"');
});

test("explains why a private job shows no result", async () => {
  const invocation = { ...completed, target: "text-inference", executor: "http", output: undefined, private: true };
  globalThis.fetch = (async (input: string) => input.includes("/summary")
    ? json({ counts: { ok: 1 }, pending: [], running: [], recent: [invocation], enabled: true })
    : json({ job: invocation })) as typeof fetch;
  await open();
  await click("Recent runs");
  await click("#9");
  expect(container.querySelector("aside")?.textContent).toContain("This job is private.");
  expect(container.querySelector("pre")).toBeNull();
});

for (const [executor, label] of [["http", "HTTP worker"], ["instances", "Instances"]]) {
  test(`shows ${label} routing and active cancellation availability`, async () => {
    const invocation = { ...queued, target: "document-render", executor, status: "running", phase: "http_request_sent", can_cancel: false };
    globalThis.fetch = (async (input: string) => input.includes("/summary")
      ? json({ counts: { running: 1 }, pending: [], running: [invocation], recent: [], enabled: false })
      : json({ job: invocation })) as typeof fetch;
    await open();
    await click("Active");
    await click("#12");
    const detail = container.querySelector("aside");
    expect(detail?.textContent).toContain(label);
    expect(detail?.textContent).toContain("This worker has no cancellation operation.");
    expect(findButton("Cancel job")).toBeUndefined();
  });
}
