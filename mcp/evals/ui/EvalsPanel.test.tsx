import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import React, { act } from "react";
const window = new Window({ url:"http://localhost" });
Object.assign(globalThis,{window,document:window.document,navigator:window.navigator,HTMLElement:window.HTMLElement,IS_REACT_ACT_ENVIRONMENT:true});
const { createRoot } = await import("react-dom/client");
const { EnvironmentPicker } = await import("./EvalsPanel");
let root: ReturnType<typeof createRoot>;
const originalFetch=globalThis.fetch;
afterEach(async()=>{if(root) await act(async()=>root.unmount());document.body.innerHTML="";globalThis.fetch=originalFetch;});
test("saved-environment picker pages summaries without fetching specifications",async()=>{
 const requests:string[]=[];
 globalThis.fetch=(async(input:any)=>{
  const url=new URL(String(input),window.location.origin);requests.push(url.pathname+url.search);
  const next=!!url.searchParams.get("cursor");
  return new Response(JSON.stringify({items:[{id:next?"b":"a",name:next?"Beta":"Alpha"}],next_cursor:next?null:"opaque",has_more:!next}));
 }) as any;
 const host=document.createElement("div");document.body.appendChild(host);root=createRoot(host);
 await act(async()=>root.render(<EnvironmentPicker value="saved-outside-page" onChange={()=>{}} />));
 expect(document.querySelector("select")?.value).toBe("saved-outside-page");
 expect(document.body.textContent).toContain("Alpha");
 const next=Array.from(document.querySelectorAll("button")).find(b=>b.textContent==="Next environments")!;
 await act(async()=>next.click());
 expect(document.body.textContent).toContain("Beta");expect(document.body.textContent).not.toContain("Alpha");
 expect(requests.length).toBe(2);expect(requests[1]).toContain("cursor=opaque");
 expect(requests.every(path=>!path.includes("/environments/"))).toBe(true);
});

const { default: Panel } = await import("./EvalsPanel");
const goal = { text: "Answer", weight: 5, critical: true, category: "quality" };
const scenario = { id: "c", name: "Scenario", prompt: "Help", goals: [goal, "Finish"], assertions: null, enabled: true };
const suite = { id: "s", name: "Example", enabled: true, required_pass_rate: 1, cases: [scenario] };
const summary = { total: 1, cancelled: 1, scored: 0, passed: 0, failed: 0, errors: 0, queued: 0, running: 0, pass_rate: 0 };
const run = { id: "r", case: scenario, target: { agent_name: "Bot" }, repetition: 1, status: "cancelled" };
const experiment = { id: "a", suite_id: "s", name: "First", status: "completed", created_at: "2026-01-01", summary, runs: [run] };

async function mount(route: (key: string, url: URL, init?: RequestInit) => unknown) {
  globalThis.fetch = (async (input: string, init?: RequestInit) => {
    const url = new URL(input, window.location.origin);
    const key = url.pathname.split("/").pop()!;
    const result = await route(key, url, init);
    if (result instanceof Response) return result;
    return Response.json(result ?? ({ suites: [suite], experiments: [experiment], a: experiment, r: run } as any)[key] ?? {});
  }) as any;
  const host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root.render(<Panel installId={42} projectId="" />));
}
function button(label: string) {
  return Array.from(document.querySelectorAll("button")).find(item => item.textContent === label)!;
}
const click = async (item: HTMLElement) => { await act(async () => item.click()); };

test("empty suite stays editable when the catalog fails and dialog restores focus", async () => {
  await mount(key => key === "suites" ? [{ ...suite, cases: undefined }] :
    key === "catalog" ? Response.json({ error: "Offline" }, { status: 503 }) : key === "experiments" ? [] : undefined);
  expect(document.body.textContent).toContain("Offline");
  expect(document.body.textContent).toContain("No scenarios configured");
  const opener = button("Add scenario");
  opener.focus();
  await click(opener);
  expect(document.querySelector('[role="dialog"]')?.getAttribute("aria-label")).toBe("New scenario");
  await act(async () => { document.dispatchEvent(new window.KeyboardEvent("keydown", { key: "Escape" }) as any); });
  expect(document.activeElement === opener).toBe(true);
});

test("cancelled experiments stay unscored and criterion metadata survives editing and reordering", async () => {
  let payload: any;
  await mount((key, _, init) => { if (key === "c" && init?.method === "PUT") payload = JSON.parse(String(init.body)); });
  const labels = Array.from(document.querySelectorAll(".ev-status")).map(item => item.textContent);
  expect(labels).toContain("Cancelled");
  expect(labels).not.toContain("Regression");
  expect(labels).not.toContain("pass");
  await click(document.querySelector(".ev-scenario")!);
  const field = document.querySelector('textarea[aria-label="Criterion 1"]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value")!.set!.call(field, "Revised");
    field.dispatchEvent(new window.Event("input", { bubbles: true }) as any);
  });
  await click(button("Move down"));
  await click(button("Save scenario"));
  expect(payload.goals).toEqual(["Finish", { ...goal, text: "Revised" }]);
});

test("late detail cannot replace a newer selection", async () => {
  const b = { ...experiment, name: "Second", id: "b" };
  const pending = Promise.withResolvers<Response>();
  await mount(key => key === "experiments" ? [experiment, b] : key === "a" ? pending.promise : key === "b" ? b : undefined);
  await click(button("All runs"));
  await click(document.querySelectorAll<HTMLButtonElement>(".ev-run-row")[1]);
  await act(async () => pending.resolve(Response.json(experiment)));
  expect(document.querySelector(".ev-detail-title")?.textContent).toBe("Second");
});

test("cancel and retry use the selected IDs and load evidence on demand", async () => {
  let current = { ...experiment, status: "running", summary: { ...summary, cancelled: 0, running: 1 } };
  const calls: string[] = [];
  await mount((key, url, init) => {
    if (init?.method === "POST") calls.push(url.pathname);
    if (key === "cancel") current = { ...current, status: "completed", summary: { ...current.summary, running: 0, errors: 1 } };
    if (key === "experiments") return [current];
    if (key === "a") return current;
    if (key === "r") {
      calls.push("inspect");
      return { ...run, status: "error", attempts: [{ attempt: 1, status: "error", cleanup: { request_error: "Stop failed" } }] };
    }
  });
  await click(button("Cancel experiment"));
  expect(calls).toEqual(["/api/apps/evals/api/experiments/a/cancel"]);
  await click(document.querySelector(".ev-table-row.ev-case-grid")!);
  expect(document.body.textContent).toContain("Stop failed");
  await click(button("Retry run"));
  expect(calls.slice(1)).toEqual(["inspect", "/api/apps/evals/api/runs/r/retry"]);
});

test("global history and suite history have independent filters and page boundaries", async () => {
  const pages: URL[] = [];
  await mount((key, url) => {
    if (key !== "experiments" || url.searchParams.has("latest")) return;
    pages.push(url);
    if (url.searchParams.get("offset") === "25") return [experiment];
    return Array.from({ length: 26 }, (_, n) => ({ ...experiment, id: n ? String(n) : "a" }));
  });
  expect(pages.at(-1)?.searchParams.get("suite_id")).toBe("s");
  await click(button("All runs"));
  expect(pages.at(-1)?.searchParams.has("suite_id")).toBe(false);
  await click(button("Next"));
  expect(pages.at(-1)?.searchParams.get("offset")).toBe("25");
  expect(button("Next").disabled).toBe(true);
});

test("a training round is applied only after the trade-off is accepted and approved", async () => {
  const side = { runs: 3, scored: 3, passed: 1, errors: 0, pass_rate: 1 / 3, cases: 1, consistent_cases: 0, average_score: 33, average_cost_usd: 0.01, average_tokens: 900, average_duration_ms: 4200, p50_duration_ms: 4000, p95_duration_ms: 5000, average_turns: 1, average_tool_calls: 0 };
  const better = { ...side, passed: 3, pass_rate: 1, consistent_cases: 1 };
  const split = { baseline: side, candidate: better, pass_rate_change_points: 67, cost_change: 0.2 };
  const caseSide = { runs: 3, scored: 3, passed: 1, errors: 0, average_score: 33 };
  const improvement = {
    id: "i", suite_id: "s", agent_id: 7, agent_name: "Returns desk", status: "ready", repetitions: 3, created_at: "2026-01-01",
    base_directive: "Answer briefly.", candidate_directive: "Answer briefly. Late returns get store credit.", candidate_source: "proposer",
    hypothesis: "The policy for late returns was missing.", changes: ["Added the late-return rule"], failures: null,
    scorecard: { training: split, held_out: split, cases: [{ case_id: "c", name: "Late return", held_out: true, baseline: caseSide, candidate: { ...caseSide, passed: 3 }, change: "improved" }], regressions: null, held_out_looks: 1 },
    gate: { passed: true, generalizes: true, needs_acceptance: ["cost_within_limit"], checks: [{ name: "cost_within_limit", passed: false, kind: "tradeoff", detail: "Cost rose 20%, limit 10%" }] },
  };
  const posts: string[] = [];
  await mount((key, url, init) => {
    if (key === "trainings") return [improvement];
    if (init?.method === "POST") { posts.push(url.pathname.split("/").slice(-2).join("/") + " " + init.body); return {}; }
  });
  await click(button("Training"));
  expect(document.body.textContent).toContain("Awaiting approval");
  expect(document.body.textContent).toContain("Over limit");
  expect(document.body.textContent).toContain("Late returns get store credit.");
  const approve = button("Approve and apply to agent") as HTMLButtonElement;
  expect(approve.disabled).toBe(true);
  const accept = Array.from(document.querySelectorAll("label")).find(item => item.textContent?.includes("more expensive"))!.querySelector("input")!;
  await click(accept);
  expect(approve.disabled).toBe(false);
  await click(approve);
  expect(posts).toEqual(['i/promote {"accept_tradeoffs":true}']);
});
