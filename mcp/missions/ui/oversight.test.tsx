import { afterEach, expect, test } from "bun:test";
import { GlobalRegistrator } from "@happy-dom/global-registrator";
if (typeof document === "undefined") GlobalRegistrator.register();
const { act, cleanup, fireEvent, render } = await import("@testing-library/react");
import Panel from "./MissionsPanel";
import { Reviews, Health, PeriodSummary } from "./Oversight";
import Widget from "./MissionWidget";

const original = globalThis.fetch;
afterEach(() => {
  cleanup();
  globalThis.fetch = original;
});
const props = { appName: "missions", installId: 42, projectId: "test" };
const mission = {
  id: 9,
  title: "Bakery",
  outcome: "Maintain sales",
  status: "running",
  lead_agent_id: 2,
  judge_agent_id: 2,
  approvals: [],
  mode: "continuous",
  agreement_revision: 1,
  health: "off_track",
  freshness: "current",
  objectives: [{ statement: "Orders", comparison: "gte", target: 200, source: "Store" }],
  last_review: { observations: [{ objective: 1, value: 140, health: "off_track" }] },
  next_review_at: "2026-12-14T09:00:00Z",
};

test("continuous widget displays health without a completion gauge on reload", async () => {
  globalThis.fetch = (async () => Response.json({ missions: [mission] })) as typeof fetch;
  for (let i = 0; i < 2; i++) {
    const view = render(<Widget {...props} />);
    await act(async () => {});
    expect(view.getByText(/Off track/)).toBeTruthy();
    expect(view.getByText(/Review due/)).toBeTruthy();
    expect(view.queryByText(/% done/)).toBeNull();
    view.unmount();
  }
});

test("operator inspects the verified reading before confirming handover", async () => {
  const posts: string[] = [];
  globalThis.fetch = (async (input, init) => {
    const path = String(input).split("?")[0];
    if (init?.method === "POST") {
      posts.push(path.split("/").pop()!);
      const body = JSON.parse(String(init.body));
      if (path.endsWith("change-preview"))
        return Response.json({ change: body, confirmation: "abc", result_status: "done" });
      expect(body).toEqual({ action: "end", reason: "Closing", confirmation: "abc" });
      return Response.json({ applied: true });
    }
    if (path.endsWith("/missions")) return Response.json({ missions: [mission] });
    return Response.json({ mission, checks: [], team: [], events: [] });
  }) as typeof fetch;
  const view = render(<Panel {...props} />);
  await act(async () => {});
  await act(async () => {
    fireEvent.click(view.getByText("Bakery"));
  });
  expect(view.getByText(/Last reading.*140/)).toBeTruthy();
  expect(view.queryByText("Done")).toBeNull();
  fireEvent.click(view.getByText("end"));
  fireEvent.change(view.getByPlaceholderText(/Handover/), { target: { value: "Closing" } });
  await act(async () => {
    fireEvent.click(view.getByText("Preview change"));
  });
  expect(posts).toEqual(["change-preview"]);
  await act(async () => {
    fireEvent.click(view.getByText("Confirm end"));
  });
  expect(posts).toEqual(["change-preview", "change-apply"]);
});

test("linked oversight saves objectives, event source, timing and recurring cap", async () => {
  const originalMission = { ...mission, mode: "finite", status: "done", percent: 100 };
  let saved: Record<string, unknown> | undefined;
  globalThis.fetch = (async (input, init) => {
    const path = String(input).split("?")[0];
    if (init?.method === "POST") {
      saved = JSON.parse(String(init.body));
      return Response.json({ mission: { id: 10 } });
    }
    if (path.endsWith("/review-sources"))
      return Response.json([{ source_install_id: 42, topic: "sales.changed", app: "Sales" }]);
    if (path.endsWith("/agents")) return Response.json({ agents: [] });
    if (path.endsWith("/missions")) return Response.json({ missions: [originalMission] });
    return Response.json({ mission: originalMission, checks: [], team: [], events: [] });
  }) as typeof fetch;
  const view = render(<Panel {...props} />);
  await act(async () => {});
  await act(async () => {
    fireEvent.click(view.getByText("Bakery"));
  });
  await act(async () => {
    fireEvent.click(view.getByText("New follow-up"));
  });
  await act(async () => {
    fireEvent.change(view.getAllByRole("combobox")[0], { target: { value: "continuous" } });
  });
  fireEvent.change(view.getByLabelText(/Review early on business events/), { target: { value: "0" } });
  fireEvent.change(view.getByLabelText(/Recurring compute budget/), { target: { value: "month" } });
  fireEvent.change(view.getByLabelText(/Tokens per month/), { target: { value: "50000" } });
  fireEvent.change(view.getByPlaceholderText("What should the lead maintain?"), {
    target: { value: "Monitor bakery" },
  });
  fireEvent.change(view.getByPlaceholderText(/verification rubric/), {
    target: { value: "Inspect delivery complaints" },
  });
  fireEvent.change(view.getByPlaceholderText("Europe/Madrid"), { target: { value: "Europe/Madrid" } });
  fireEvent.change(view.getAllByPlaceholderText("No limit")[1], { target: { value: "1" } });
  await act(async () => {
    fireEvent.click(view.getByText("Save draft"));
  });
  expect(saved).toMatchObject({
    mode: "continuous",
    status: "draft",
    predecessor_mission_id: 9,
    max_agents: 1,
    hours: 0,
    objectives: [{ statement: "Inspect delivery complaints" }],
    review_policy: { timezone: "Europe/Madrid", events: [{ source_install_id: 42, topic: "sales.changed" }] },
    recurring_budget: { period: "month", tokens: 50000 },
  });
  expect(saved).not.toHaveProperty("checks");
  expect(saved).not.toHaveProperty("mission_id");
});

test("operator sees trend gaps, upcoming checks and a held recurring budget", () => {
  const at = "2026-12-13T14:00:00Z";
  const cap = { period: "month", tokens: 100, hard_stop: true };
  const view = render(
    <>
      <Reviews
        m={{ objectives: mission.objectives }}
        trends={[
          {
            objective: 1,
            points: [220, null, 140].map((value) => ({
              value,
              verified_at: at,
              health: value == null ? "unknown" : "off_track",
            })),
          },
        ]}
      />
      <Health m={{ checkpoints: [{ name: "Checkout", due_at: at }], freshness: "current", health: "off_track" }} />
      <PeriodSummary cap={cap} usage={{ ...cap, from: at, until: at, over: true, tokens_used: 101, spent_usd: 0 }} />
    </>,
  );
  const chart = view.getByRole("img", { name: "Orders verified trend" });
  expect(chart.querySelectorAll("circle").length).toBe(2);
  expect(chart.querySelectorAll("line").length).toBe(1);
  expect(view.getByText("No comparable change")).toBeTruthy();
  expect(view.getByText(/Checkout/)).toBeTruthy();
  expect(view.getByText(/101 of 100 tokens.*Hold until operator resumes/)).toBeTruthy();
});

test("the dashboard blocks resume while the current recurring hard stop is exhausted", async () => {
  const cap = { period: "month", tokens: 100, hard_stop: true };
  const held = {
    ...mission,
    status: "waiting",
    waiting_reason: "recurring_budget",
    recurring_budget: cap,
    budget: { tokens_used: 105, recurring: { ...cap, tokens_used: 105, over: true, until: "2027-01-01T00:00:00Z" } },
  };
  globalThis.fetch = (async (input) =>
    String(input).split("?")[0].endsWith("/missions")
      ? Response.json({ missions: [held] })
      : Response.json({ mission: held, team: [], checks: [], events: [] })) as typeof fetch;
  const view = render(<Panel {...props} />);
  await act(async () => {});
  await act(async () => {
    fireEvent.click(view.getByText("Bakery"));
  });
  expect(view.getByText(/Recurring budget reached/)).toBeTruthy();
  expect((view.getByRole("button", { name: "Resume" }) as HTMLButtonElement).disabled).toBe(true);
});

test("operator can disable and restore review recovery without pausing", async () => {
  let enabled = true;
  const posts: boolean[] = [];
  globalThis.fetch = (async (input, init) => {
    const path = String(input).split("?")[0];
    if (init?.method === "POST") {
      expect(path.endsWith("/missions/9/recovery")).toBe(true);
      enabled = JSON.parse(String(init.body)).auto_recovery;
      posts.push(enabled);
    }
    const current = { ...mission, review_policy: { auto_recovery: enabled } };
    if (path.endsWith("/missions")) return Response.json({ missions: [current] });
    return Response.json({ mission: current, checks: [], team: [], events: [] });
  }) as typeof fetch;
  const view = render(<Panel {...props} />);
  await act(async () => {});
  await act(async () => { fireEvent.click(view.getByText("Bakery")); });
  const control = () => view.getByLabelText("Automatic review recovery") as HTMLInputElement;
  expect(control().checked).toBe(true);
  await act(async () => { fireEvent.click(control()); });
  expect(control().checked).toBe(false);
  expect(view.getByText("Pause")).toBeTruthy();
  await act(async () => { fireEvent.click(control()); });
  expect(control().checked).toBe(true);
  expect(posts).toEqual([false, true]);
});
