import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import Panel from "./ProcessesPanel";
const originalFetch = globalThis.fetch;
const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, {
  window,
  document: window.document,
  HTMLElement: window.HTMLElement,
  SVGElement: window.SVGElement,
  ResizeObserver: window.ResizeObserver,
  requestAnimationFrame: window.requestAnimationFrame.bind(window),
  cancelAnimationFrame: window.cancelAnimationFrame.bind(window),
  IS_REACT_ACT_ENVIRONMENT: true,
});
let root: Root;
afterEach(async () => {
  await act(async () => root?.unmount());
  document.body.innerHTML = "";
  globalThis.fetch = originalFetch;
});
const process = {
  id: "p",
  name: "Weekly review",
  description: "Review operations",
  status: "paused",
  version: 1,
  execution_mode: "agent",
  owner_agent_id: 7,
  completion_criteria: "Approved report",
  instructions: "Review",
  sync_pending: false,
};
async function mount(
  history: object,
  overrides: object = {},
  projectHistory: object = { runs: [] },
) {
  const selectedProcess = { ...process, ...overrides };
  window.history.replaceState(null, "", "/");
  globalThis.fetch = (async (url: unknown) => {
    const path = String(url).split("?")[0];
    if (path === "/api/agents")
      return Response.json([
        { id: 7, name: "Owner" },
        { id: 8, name: "Cooking agent" },
      ]);
    if (path.endsWith("/processes/runs")) return Response.json(projectHistory);
    if (path.endsWith("/runs")) return Response.json(history);
    if (path.endsWith("/p"))
      return Response.json({
        process: selectedProcess,
        versions: [{ version: 1, definition: selectedProcess }],
      });
    return Response.json({ processes: [selectedProcess] });
  }) as typeof fetch;
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<Panel projectId="project-a" />));
  return container;
}
async function click(text: string) {
  const button = Array.from(document.querySelectorAll("button")).find(
    (b) => b.textContent?.trim() === text,
  );
  expect(button).toBeTruthy();
  await act(async () => button!.click());
}
async function clickContaining(text: string) {
  const button = Array.from(document.querySelectorAll("button")).find(
    (candidate) => candidate.textContent?.includes(text),
  );
  expect(button).toBeTruthy();
  await act(async () => button!.click());
}
test("process creation is unassigned; execution configuration lives in Assignments", async () => {
  await mount({});
  await click("+ New process");
  expect(document.querySelector("#pc-owner")).toBeNull();
  expect(document.querySelector("#pc-mode")).toBeNull();
  expect(document.querySelector("#pc-cadence")).toBeNull();
  expect(document.body.textContent).toContain("Saved as an unassigned draft");
  await click("Cancel");
  await click("Weekly review");
  await click("Assignments");
  await click("Add assignment");
  expect(
    document.querySelector<HTMLSelectElement>("#assignment-agent")!.value,
  ).toBe("0");
  expect(document.body.textContent).toContain(
    "Execution and history are recorded natively",
  );
});

test("run history renders native evidence without external task links", async () => {
  await mount({
    direct_runs: [
      {
        id: "direct",
        version: 1,
        state: "completed",
        result: "Direct report approved",
        progress: 100,
        created_at: "2026-09-12T10:00:00Z",
      },
    ],
  });
  await click("Weekly review");
  await click("Runs");
  expect(document.body.textContent).not.toContain("Direct report approved");
  await clickContaining("Direct agent run");
  await click("View result");
  expect(document.body.textContent).toContain("Direct report approved");
  expect(document.querySelectorAll('a[href*="/apps/tasks/"]').length).toBe(0);
});

test("permanent delivery conflict is shown as repair required, not retry pending", async () => {
  await mount({
    direct_runs: [
      {
        id: "suspended",
        version: 1,
        state: "blocked",
        delivery_suspended: true,
        delivery_warning:
          "HTTP 409: source event id already exists with different content",
        created_at: "2026-10-01T10:00:00Z",
      },
    ],
  });
  await click("Weekly review");
  await click("Runs");
  await clickContaining("Direct agent run");
  expect(document.body.textContent).toContain(
    "Delivery suspended—repair required",
  );
  expect(document.body.textContent).not.toContain("Delivery retry pending");
});

test("active workflow runs open a live full-width detail with the current step", async () => {
  await mount({
    direct_runs: [
      {
        id: "workflow-live",
        version: 1,
        workflow: true,
        state: "running",
        progress: 25,
        created_at: "2026-10-06T08:00:00Z",
        steps: [
          {
            id: "step-research",
            run_id: "workflow-live",
            key: "research",
            definition: {
              key: "research",
              name: "Research",
              role: "researcher",
              instructions: "Check the configured sources.",
              expected_output: "Research notes",
              depends_on: [],
            },
            executor: { kind: "agent", agent_id: 7 },
            state: "running",
            progress: 25,
            output: "",
            error: "",
            updated_by: "",
            updated_at: "2026-10-06T08:00:10Z",
          },
        ],
      },
    ],
  });
  await click("Weekly review");
  await click("Runs");
  await clickContaining("Team workflow run");
  expect(document.querySelector(".run-detail-page")).toBeTruthy();
  expect(document.querySelector(".run-live")).toBeTruthy();
  expect(document.querySelector(".run-current-step h2")?.textContent).toBe("Step activity");
  expect(document.body.textContent).toContain("Research");
  expect(document.body.textContent).toContain("Worker is working");
  await click("← Back to runs");
  expect(document.querySelector(".run-detail-page")).toBeNull();
});

const assignment = {
  id: "photo",
  process_id: "p",
  revision: 1,
  name: "Photography Patreon",
  owner_agent_id: 7,
  execution_mode: "agent",
  procedure_version: 1,
  follow_latest: true,
  parameters: { page: "photo" },
  status: "active",
  sync_pending: false,
  sync_error: "",
};
test("assignment run sends its ID and opens parameter fields", async () => {
  await mount(
    {},
    {
      status: "active",
      assignments: [
        assignment,
        {
          ...assignment,
          id: "cooking",
          name: "Cooking Patreon",
          owner_agent_id: 8,
          parameters: { page: "cooking" },
        },
      ],
      parameters: [
        { key: "page", label: "Patreon page", type: "string", required: true },
      ],
    },
  );
  await click("Weekly review");
  await click("Assignments");
  const card = Array.from(document.querySelectorAll("article")).find((x) =>
    x.textContent?.includes("Cooking Patreon"),
  )!;
  await act(async () =>
    Array.from(card.querySelectorAll("button"))
      .find((x) => x.textContent === "Run now")!
      .click(),
  );
  expect(document.querySelector("[role=dialog]")?.textContent).toContain(
    "Cooking agent",
  );
  expect(
    document.querySelector<HTMLInputElement>("#run-parameter-page")?.value,
  ).toBe("cooking");
  const read = globalThis.fetch;
  let payload: any;
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    if (init?.method === "POST") {
      payload = JSON.parse(String(init.body));
      return Response.json({ run: { id: "run" } });
    }
    return read(url as string, init);
  }) as typeof fetch;
  await click("Start run");
  expect(payload.control_mode).toBe("automatic");
  expect(payload.assignment_id).toBe("cooking");
  expect(payload.idempotency_key).toBeTruthy();
});
test("process detail exposes event triggers per assignment", async () => {
  await mount({}, { assignments: [assignment] });
  await click("Weekly review");
  await click("Triggers");
  expect(document.body.textContent).toContain("Event triggers");
  expect(document.body.textContent).toContain("Photography Patreon");
  await click("Event triggers");
  expect(document.body.textContent).toContain("No event triggers yet.");
});
test("run history filters independent assignments", async () => {
  const runs = [
    {
      id: "r1",
      assignment_id: "photo",
      assignment,
      version: 1,
      state: "completed",
      result: "Photo result",
      created_at: "2026-09-12T10:00:00Z",
    },
    {
      id: "r2",
      assignment_id: "cooking",
      assignment: { ...assignment, name: "Cooking", owner_agent_id: 8 },
      version: 1,
      state: "blocked",
      error: "Cooking approval needed",
      created_at: "2026-09-12T11:00:00Z",
    },
  ];
  await mount(
    { direct_runs: runs },
    {
      assignments: [
        assignment,
        { ...assignment, id: "cooking", name: "Cooking", owner_agent_id: 8 },
      ],
    },
  );
  await click("Weekly review");
  await click("Runs");
  const select = document.querySelector<HTMLSelectElement>(
    '[aria-label="Filter run assignment"]',
  )!;
  await act(async () => {
    select.value = "photo";
    select.dispatchEvent(
      new window.Event("change", { bubbles: true }) as unknown as Event,
    );
  });
  const runList = document.querySelector('[aria-label="Weekly review runs"]')!;
  expect(runList.textContent).toContain("Photography Patreon");
  expect(runList.textContent).not.toContain("Cooking");
  await clickContaining("Photography Patreon");
  await click("View result");
  expect(document.body.textContent).toContain("Photo result");
});
test("editing a paused assignment preserves parameters and uses revision", async () => {
  await mount(
    {},
    {
      assignments: [
        { ...assignment, status: "paused", worker_continuity: "per_executor" },
      ],
      parameters: [
        { key: "page", label: "Patreon page", type: "string", required: true },
      ],
    },
  );
  await click("Weekly review");
  await click("Assignments");
  await click("Edit assignment");
  expect(document.querySelector("#assignment-target")).toBeNull();
  expect(document.body.textContent).not.toContain("Page, client, or business");
  expect(
    document.querySelector<HTMLInputElement>("#parameter-page")?.value,
  ).toBe("photo");
  const select =
    document.querySelector<HTMLSelectElement>("#assignment-agent")!;
  await act(async () => {
    select.value = "8";
    select.dispatchEvent(
      new window.Event("change", { bubbles: true }) as unknown as Event,
    );
  });
  const read = globalThis.fetch;
  let payload: any;
  let path = "";
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    if (init?.method === "PUT") {
      payload = JSON.parse(String(init.body));
      path = String(url);
      return Response.json({});
    }
    return read(url as string, init);
  }) as typeof fetch;
  await act(async () =>
    document.querySelector("form")!.dispatchEvent(
      new window.Event("submit", {
        bubbles: true,
        cancelable: true,
      }) as unknown as Event,
    ),
  );
  expect(path).toContain("/assignments/photo");
  expect(payload.expected_revision).toBe(1);
  expect(payload.assignment.owner_agent_id).toBe(8);
  expect(payload.assignment.parameters.page).toBe("photo");
  expect(payload.assignment).not.toHaveProperty("target");
  expect(payload.assignment.worker_continuity).toBe("per_executor");
});

const workflowSteps = [
  {
    key: "write",
    name: "Write post",
    role: "writer",
    instructions: "Write the draft",
    expected_output: "Draft",
    depends_on: [],
  },
  {
    key: "review",
    name: "Review post",
    role: "reviewer",
    instructions: "Review the draft",
    expected_output: "Review findings",
    depends_on: ["write"],
  },
  {
    key: "publish",
    name: "Publish post",
    role: "publisher",
    instructions: "Publish approved draft",
    expected_output: "URL",
    depends_on: ["review"],
  },
];
test("workflow template creates editable generic dependencies", async () => {
  await mount({});
  await click("+ New process");
  await click("Use research → write → review → publish");
  expect(document.querySelectorAll(".pf-step").length).toBe(4);
  const review = document.querySelector<HTMLElement>(
    '[aria-label="Step 3: Review"]',
  )!;
  expect(review).toBeTruthy();
  await act(async () => review.click());
  const inspector = document.querySelector(".pf-inspector")!;
  expect(inspector.querySelector('label[for$="-kind"]')).toBeNull();
  expect(
    inspector.querySelector<HTMLInputElement>('input[id$="-role"]')?.value,
  ).toBe("reviewer");
  expect(
    inspector.querySelectorAll('input[type="checkbox"]:checked').length,
  ).toBe(1);
  expect(
    inspector.querySelectorAll('input[type="checkbox"]:disabled').length,
  ).toBe(1);
  await click("Remove step");
  expect(document.querySelectorAll(".pf-step").length).toBe(3);
  expect(document.querySelector('[aria-label="Step 3: Publish"]')).toBeTruthy();
});
test("assignment saves agent role bindings and defaults every role to owner", async () => {
  await mount(
    {},
    {
      steps: workflowSteps,
      assignments: [{ ...assignment, status: "paused" }],
    },
  );
  await click("Weekly review");
  await click("Assignments");
  await click("Edit assignment");
  expect(
    document.querySelector<HTMLSelectElement>("#role-reviewer")?.value,
  ).toBe("7");
  const select = document.querySelector<HTMLSelectElement>("#role-writer")!;
  await act(async () => {
    select.value = "8";
    select.dispatchEvent(
      new window.Event("change", { bubbles: true }) as unknown as Event,
    );
  });
  const read = globalThis.fetch;
  let payload: any;
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    if (init?.method === "PUT") {
      payload = JSON.parse(String(init.body));
      return Response.json({});
    }
    return read(url as string, init);
  }) as typeof fetch;
  await act(async () =>
    document.querySelector("form")!.dispatchEvent(
      new window.Event("submit", {
        bubbles: true,
        cancelable: true,
      }) as unknown as Event,
    ),
  );
  expect(payload.assignment.roles.writer).toEqual({
    kind: "agent",
    agent_id: 8,
  });
});
test("workflow history offers a generic human step after predecessor completion", async () => {
  await mount({
    direct_runs: [
      {
        id: "team-run",
        workflow: true,
        state: "waiting",
        version: 1,
        created_at: "2026-09-12T10:00:00Z",
        steps: workflowSteps.map((definition, i) => ({
          id: `step-${i}`,
          key: definition.key,
          definition,
          executor:
            i === 1 ? { kind: "human" } : { kind: "agent", agent_id: 7 },
          state: ["completed", "waiting", "pending"][i],
          output: i === 0 ? "Draft evidence" : "",
          updated_at: "2026-09-12T10:00:00Z",
        })),
      },
    ],
  });
  await click("Weekly review");
  await click("Runs");
  await clickContaining("Team workflow run");
  expect(document.body.textContent).toContain("Team workflow run");

  expect(
    Array.from(document.querySelectorAll("button")).filter(
      (b) => b.textContent === "Complete human step",
    ).length,
  ).toBe(1);
  await click("Complete human step");
  expect(document.body.textContent).toContain("Completed inputs");
  expect(document.body.textContent).toContain("Draft evidence");
  expect(
    document.querySelector<HTMLButtonElement>("button.primary:disabled"),
  ).toBeTruthy();
  expect(document.body.textContent).not.toContain("Reject & stop run");
});

test("main Runs tab browses executions across processes", async () => {
  await mount(
    {},
    {},
    {
      runs: [
        {
          id: "active-run",
          process_id: "p",
          process_name: "Weekly review",
          version: 1,
          state: "running",
          current_step: "Checking evidence",
          created_at: "2026-09-23T10:00:00Z",
        },
        {
          id: "other-run",
          process_id: "other",
          process_name: "Publish digest",
          version: 2,
          state: "completed",
          result: "Digest published",
          created_at: "2026-09-23T09:00:00Z",
        },
      ],
    },
  );
  expect(
    Array.from(document.querySelectorAll("nav button")).map((button) =>
      button.textContent?.trim(),
    ),
  ).toEqual(["Processes", "Assignments", "Runs", "Project map"]);
  expect(document.querySelector("tr.process-item")?.textContent).toContain("v1");
  await click("Runs");
  expect(document.body.textContent).toContain("Weekly review");
  expect(document.body.textContent).toContain("Publish digest");
  expect(document.querySelector(".run-list")?.textContent).toContain("· v2 ·");
  expect(document.body.textContent).not.toContain("Digest published");
  expect(document.querySelector('[data-state="running"]')).toBeTruthy();
  expect(document.querySelector('[data-state="completed"]')).toBeTruthy();
  await clickContaining("Publish digest");
  await click("View result");
  expect(document.body.textContent).toContain("Digest published");
  expect(document.querySelector(".run-detail-page")).toBeTruthy();
  expect(document.querySelector(".run-detail-page .run-detail")).toBeTruthy();
  expect(document.querySelector(".run-detail-page .run-list")).toBeNull();
  expect(document.querySelector(".run-list")).toBeNull();
  expect(document.body.textContent).toContain("Procedure v2");
  await click("← Back to runs");
  expect(document.querySelector(".run-detail-page")).toBeNull();
  expect(document.querySelector(".run-list")).toBeTruthy();
});

test("project Assignments tab lists assignments and opens their runs", async () => {
  await mount({}, {}, {
    runs: [
      { id: "r1", process_id: "p", process_name: "Weekly review", version: 1, assignment_id: "a1", state: "running", current_step: "Checking evidence", created_at: "2026-09-23T10:00:00Z" },
    ],
    next_cursor: "older",
  });
  const read = globalThis.fetch;
  const requests: string[] = [];
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    requests.push(String(url));
    if (String(url).split("?")[0].endsWith("/processes/assignments"))
      return Response.json({ assignments: [
        { id: "a1", process_id: "p", name: "Monday digest", owner_agent_id: 7, status: "active", process_name: "Weekly review", process_status: "active", process_version: 4, run_count: 3, ongoing_count: 1, last_run_id: "r1", last_run_state: "running", last_run_at: "2026-09-23T10:00:00Z", parameters: {}, revision: 1, procedure_version: 1, follow_latest: true, sync_pending: false, sync_error: "" },
        { id: "a2", process_id: "p2", name: "Daily Patreon analytics", owner_agent_id: 8, status: "archived", process_name: "Patreon pass", process_status: "active", process_version: 10, run_count: 9, ongoing_count: 0, blocked_count: 1, last_run_id: "r9", last_run_state: "blocked", last_run_at: "2026-11-30T18:00:00Z", parameters: {}, revision: 3, procedure_version: 10, follow_latest: true, sync_pending: false, sync_error: "" },
      ] });
    return read(url as string, init);
  }) as typeof fetch;
  await click("Assignments");
  expect(document.querySelector('table[aria-label="Project assignments"]')?.textContent).toContain("Monday digest");
  expect(document.body.textContent).toContain("1 in progress");
  expect([...document.querySelectorAll('table[aria-label="Project assignments"] .assignment-sop')].map((x) => [...x.children].map((c) => c.textContent).join(" "))).toContain("Weekly review v4 latest");
  // Every row has the same two-line cells.
  expect(document.querySelectorAll('table[aria-label="Project assignments"] tbody tr td:first-child .cell-sub').length).toBe(1);
  // An archived assignment's blocked run is not work in progress.
  expect(document.querySelector('table[aria-label="Project assignments"]')?.textContent).not.toContain("Daily Patreon analytics");
  expect([...document.querySelectorAll(".stat")].find((x) => x.textContent?.includes("Runs in progress"))?.querySelector("strong")?.textContent).toBe("1");
  const statusFilter = document.querySelector<HTMLSelectElement>('[aria-label="Filter assignment status"]')!;
  await act(async () => {
    statusFilter.value = "archived";
    statusFilter.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  expect(document.querySelector('table[aria-label="Project assignments"]')?.textContent).toContain("1 blocked");
  await act(async () => {
    statusFilter.value = "active";
    statusFilter.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
  });
  await click("Monday digest");
  const runsQuery = requests.filter((u) => u.includes("/processes/runs?")).at(-1)!;
  expect(runsQuery).toContain("process_id=p");
  expect(runsQuery).toContain("assignment_id=a1");
  expect(document.querySelector(".filter-chip")?.textContent).toContain("Monday digest");
  // Paging sits after the run cards, inside the list.
  const list = document.querySelector(".run-list")!;
  expect(list.lastElementChild?.textContent).toBe("Load older runs");
  await click("×");
  expect(document.querySelector(".filter-chip")).toBeNull();
});
test("project Assignments tab groups assignments of one SOP into an expandable row", async () => {
  await mount({}, {}, {
    runs: [
      { id: "r1", process_id: "p", process_name: "Weekly review", version: 1, assignment_id: "a1", state: "running", current_step: "Checking evidence", created_at: "2026-09-23T10:00:00Z" },
    ],
    next_cursor: "older",
  });
  const read = globalThis.fetch;
  const requests: string[] = [];
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    requests.push(String(url));
    if (String(url).split("?")[0].endsWith("/processes/assignments"))
      return Response.json({ assignments: [
        { id: "a1", process_id: "p", name: "Monday digest", owner_agent_id: 7, status: "active", process_name: "Weekly review", process_status: "active", process_version: 4, run_count: 3, ongoing_count: 1, last_run_id: "r1", last_run_state: "running", last_run_at: "2026-09-23T10:00:00Z", parameters: {}, revision: 1, procedure_version: 1, follow_latest: true, sync_pending: false, sync_error: "" },
        { id: "a3", process_id: "p", name: "Friday digest", owner_agent_id: 8, status: "active", process_name: "Weekly review", process_status: "active", process_version: 4, run_count: 2, ongoing_count: 0, blocked_count: 1, last_run_id: "r3", last_run_state: "completed", last_run_at: "2026-09-25T10:00:00Z", parameters: {}, revision: 1, procedure_version: 4, follow_latest: false, sync_pending: false, sync_error: "" },
        { id: "a2", process_id: "p2", name: "Daily Patreon analytics", owner_agent_id: 8, status: "archived", process_name: "Patreon pass", process_status: "active", process_version: 10, run_count: 9, ongoing_count: 0, blocked_count: 1, last_run_id: "r9", last_run_state: "blocked", last_run_at: "2026-11-30T18:00:00Z", parameters: {}, revision: 3, procedure_version: 10, follow_latest: true, sync_pending: false, sync_error: "" },
      ] });
    return read(url as string, init);
  }) as typeof fetch;
  await click("Assignments");
  const table = () => document.querySelector('table[aria-label="Project assignments"]')!;
  const group = () => table().querySelector("tr.group")!;
  expect(table().querySelectorAll("tbody tr").length).toBe(1);
  expect(group().getAttribute("aria-expanded")).toBe("false");
  expect(group().textContent).toContain("Weekly review");
  expect(group().textContent).toContain("2 assignments");
  expect(group().textContent).toContain("1 blocked");
  expect(group().textContent).toContain("completed");
  expect(table().textContent).not.toContain("Monday digest");
  await act(async () => { (group().querySelector(".group-toggle") as HTMLButtonElement).click(); });
  expect(group().getAttribute("aria-expanded")).toBe("true");
  expect([...table().querySelectorAll("tr.child")].map((r) => r.querySelector(".assignment-title button")?.textContent)).toEqual(["Monday digest", "Friday digest"]);
  // Searching opens the matching group.
  await act(async () => { (group().querySelector(".group-toggle") as HTMLButtonElement).click(); });
  const search = document.querySelector<HTMLInputElement>('[aria-label="Search assignments"]')!;
  await act(async () => {
    const set = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")!.set!;
    set.call(search, "friday");
    search.dispatchEvent(new window.Event("input", { bubbles: true }) as unknown as Event);
  });
  // One match left: it shows as a plain row.
  expect(table().querySelector("tr.group")).toBeNull();
  expect([...table().querySelectorAll("tbody tr")].map((r) => r.querySelector(".assignment-title button")?.textContent)).toEqual(["Friday digest"]);
  await act(async () => {
    const set = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")!.set!;
    set.call(search, "weekly");
    search.dispatchEvent(new window.Event("input", { bubbles: true }) as unknown as Event);
  });
  // Several matches in one SOP: the group opens on its own.
  expect(group().getAttribute("aria-expanded")).toBe("true");
  expect(table().querySelectorAll("tr.child").length).toBe(2);
  globalThis.fetch = read;
});


test("assignment offers step-by-step run and freezes the selected mode in start", async () => {
  const steps = [
    {
      key: "prepare",
      name: "Prepare",
      role: "worker",
      instructions: "Prepare exact artifact",
      expected_output: "Receipt",
      depends_on: [],
    },
  ];
  await mount({}, { status: "active", assignments: [assignment], steps });
  await click("Weekly review");
  await click("Assignments");
  await click("Run step by step");
  expect(
    document.querySelector<HTMLSelectElement>("#pc-run-control")?.value,
  ).toBe("step_by_step");
  const read = globalThis.fetch;
  let payload: any;
  globalThis.fetch = (async (url: unknown, init?: RequestInit) => {
    if (init?.method === "POST") {
      payload = JSON.parse(String(init.body));
      return Response.json({ run: { id: "r" } });
    }
    return read(url as string, init);
  }) as typeof fetch;
  await click("Start run");
  expect(payload.control_mode).toBe("step_by_step");
  expect(payload.assignment_id).toBe(assignment.id);
});

test("assignment provider controls default to the agent and send only what was chosen", async () => {
  const { WorkerProviders } = await import("./Assignments");
  const changes: any[] = [];
  const container = document.createElement("div");
  document.body.append(container);
  const steps = [
    { key: "draft", name: "Draft", role: "writer" },
    { key: "check", name: "Check", role: "writer" },
    { key: "approve", name: "Approve", role: "operator" },
  ] as any[];
  const view = createRoot(container as unknown as Element);
  await act(async () =>
    view.render(
      <WorkerProviders steps={steps} roles={{ operator: { kind: "human" } } as any} continuity="auto" provider="" stepProviders={{}} onChange={(p, s) => changes.push([p, s])} />,
    ),
  );
  const whole = container.querySelector<HTMLSelectElement>("#assignment-provider")!;
  expect(whole.value).toBe("");
  expect(whole.options[0].textContent).toBe("Agent default");
  expect(container.querySelector("#step-provider-approve")).toBeNull();
  const change = async (el: HTMLSelectElement, value: string) => {
    await act(async () => {
      el.value = value;
      el.dispatchEvent(new window.Event("change", { bubbles: true }) as unknown as Event);
    });
  };
  await change(whole, "opencode-go");
  expect(changes.at(-1)).toEqual(["opencode-go", {}]);
  await change(container.querySelector<HTMLSelectElement>("#step-provider-check")!, "anthropic");
  expect(changes.at(-1)).toEqual(["", { check: "anthropic" }]);
  await act(async () =>
    view.render(
      <WorkerProviders steps={steps} roles={{}} continuity="per_executor" provider="anthropic" stepProviders={{ check: "openai" }} onChange={(p, s) => changes.push([p, s])} />,
    ),
  );
  expect(container.textContent).toContain("Same as above (anthropic)");
  expect(container.textContent).toContain("can't do that");
  await change(container.querySelector<HTMLSelectElement>("#step-provider-check")!, "");
  expect(changes.at(-1)).toEqual(["anthropic", {}]);
  await act(async () => view.unmount());
  container.remove();
});

test("multi-agent assignment lists every agent and who does each step", async () => {
  const steps = [
    { key: "read", name: "Read CRM totals", role: "crm_reader", instructions: "Read", expected_output: "Totals", depends_on: [] },
    { key: "send", name: "Send Pushover summary", role: "notifier", instructions: "Send", expected_output: "Receipt", depends_on: ["read"] },
    { key: "review", name: "Review", role: "reviewer", instructions: "Check", expected_output: "OK", depends_on: ["send"] },
  ];
  const multi = { ...assignment, roles: { crm_reader: { kind: "agent", agent_id: 7 }, notifier: { kind: "agent", agent_id: 8 } } };
  await mount({}, { status: "active", assignments: [multi], steps });
  const row = document.querySelector("tr.process-item")!;
  expect(row.textContent).toContain("Owner, Cooking agent");
  await click("Weekly review");
  await click("Assignments");
  expect(document.body.textContent).toContain("Owner coordinates · 2 agents");
  const items = Array.from(document.querySelectorAll(".step-assignees li")).map((li) => li.textContent);
  expect(items).toEqual([
    "1Read CRM totalscrm_readerOwner",
    "2Send Pushover summarynotifierCooking agent",
    "3ReviewreviewerOwner (default)",
  ]);
});
test("an active assignment on an active process can be edited without pausing", async () => {
  await mount({}, { status: "active", assignments: [assignment] });
  await click("Weekly review");
  await click("Assignments");
  const edit = [...document.querySelectorAll("button")].find(
    (b) => b.textContent === "Edit assignment",
  )!;
  expect(edit.disabled).toBe(false);
  await click("Edit assignment");
  expect(document.querySelector("#assignment-agent")).not.toBeNull();
  expect(document.body.textContent).toContain("edited live");
});
