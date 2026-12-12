import { afterEach, expect, test } from "bun:test";
import { reviewDraft } from "./launch";

const scope = { projectId: "p", installId: 7, appName: "missions" };
const original = globalThis.fetch;
afterEach(() => { globalThis.fetch = original; });

function intercept(stale = false, stopped = false) {
  const calls: { path: string; body: any }[] = [];
  globalThis.fetch = (async (input, init) => {
    const path = String(input);
    const body = JSON.parse(String(init?.body || "{}"));
    calls.push({ path, body });
    if (path === "/api/apps?project_id=p") {
      return Response.json(["missions", "a2a", "storage"].map((name, i) => ({
        name, project_id: "p", installation_key: "default", install_id: 7 + i, status: "running",
      })));
    }
    if (path === "/api/agents") return Response.json({ id: 21, project_id: "p", status: stopped ? "stopped" : "running" });
    if (stale) return new Response("draft replaced", { status: 409 });
    return Response.json({ revision: "abc" });
  }) as typeof fetch;
  return calls;
}

test("launch creates only the approved Manager and binds the receipt to this revision", async () => {
  const calls = intercept();
  await reviewDraft(scope, 14, "abc", "launch", true);
  expect(calls.map(c => c.body.action || c.path)).toEqual(["prepare", "/api/apps?project_id=p", "/api/agents", "launch"]);
  expect(calls[3].path).toBe("/api/apps/missions/missions/14/launch?install_id=7&project_id=p");
  expect(calls[2].body).toMatchObject({
    name: "Manager", mode: "cautious", project_id: "p", labels: { mission_proposal: "abc" },
    idempotency_key: "missions:7:abc:manager", bound_app_install_ids: [7, 8],
  });
  expect(calls[2].body.capabilities[0].allowed_tools).not.toContain("agents_delete");
  expect(calls[3].body).toEqual({ revision: "abc", action: "launch", manager_id: 21 });
});

test("discard, existing lead and stale drafts never provision", async () => {
  const calls = intercept();
  await reviewDraft(scope, 14, "abc", "discard", true);
  await reviewDraft(scope, 14, "abc", "launch", false);
  expect(calls.map(c => c.body.action)).toEqual(["discard", "launch"]);
  const stale = intercept(true);
  await expect(reviewDraft(scope, 14, "abc", "launch", true)).rejects.toThrow("Draft changed");
  expect(stale.length).toBe(1);
});

test("a stopped Manager leaves the draft unlaunched", async () => {
  const calls = intercept(false, true);
  await expect(reviewDraft(scope, 14, "abc", "launch", true)).rejects.toThrow("Start the existing Manager");
  expect(calls.some(c => c.body.action === "launch")).toBe(false);
});
