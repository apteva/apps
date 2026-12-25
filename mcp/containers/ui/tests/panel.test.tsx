import { afterEach, beforeEach, expect, test } from "bun:test";
import { GlobalWindow as Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import ContainersPanel, {
  apiURL,
  cleanLog,
  commandLabel,
  explainError,
  fmtBytes,
  fmtDuration,
  imageName,
  numeric,
  workloadState,
} from "../ContainersPanel";
let root: Root;
let dom: Window;
let requests: Array<{ url: string; init?: RequestInit }>;
let failStop = false;
let hostsReply: any;
let live: any[];
let logText = "";
const originalFetch = globalThis.fetch;
const workload = {
  id: "wrk_one",
  name: "one",
  image: "nginx:alpine",
  status: "running",
  instance_id: 0,
  health_status: "running",
  created_at: "",
  ports: [
    {
      bind_addr: "127.0.0.1",
      host_port: 1234,
      container_port: 80,
      protocol: "tcp",
    },
  ],
};
beforeEach(() => {
  dom = new Window({ url: "http://localhost" });
  for (const name of [
    "window",
    "document",
    "HTMLElement",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "navigator",
  ])
    Object.defineProperty(globalThis, name, {
      configurable: true,
      value: name === "window" ? dom : (dom as any)[name],
    });
  (globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
  const el = document.createElement("div");
  document.body.append(el);
  root = createRoot(el);
  requests = [];
  failStop = false;
  hostsReply = { hosts: [{ id: 0, name: "Local", status: "ready" }] };
  live = [workload];
  logText = "first line\nsecond ERROR line\n";
  globalThis.fetch = (async (input: any, init?: RequestInit) => {
    const url = String(input);
    requests.push({ url, init });
    if (failStop && url.includes("/stop"))
      return new Response("stop deliberately failed", { status: 500 });
    const data = url.includes("/hosts")
      ? hostsReply
      : url.includes("/logs")
        ? { logs: logText }
        : /executions\/exe_1/.test(url)
          ? { output: "3 tests failed", output_truncated: false }
          : url.includes("/executions")
            ? {
                executions: [
                  {
                    id: "exe_1",
                    status: "failed",
                    argv: ["/bin/sh", "-c", "npm test"],
                    exit_code: 2,
                    created_at: "2026-12-25T09:00:00Z",
                    started_at: "2026-12-25T09:00:00Z",
                    finished_at: "2026-12-25T09:01:05Z",
                  },
                ],
                sessions: [],
              }
            : url.includes("/blueprints")
              ? { blueprints: [] }
              : url.includes("status=destroyed")
                ? {
                    workloads: [
                      {
                        ...workload,
                        id: "wrk_retained",
                        name: "retained",
                        status: "destroyed",
                        volumes: [{ name: "data", mount_path: "/data" }],
                      },
                    ],
                  }
                : { workloads: live };
    return Response.json(data);
  }) as typeof fetch;
});
afterEach(async () => {
  await act(async () => root.unmount());
  await dom.happyDOM.close();
  globalThis.fetch = originalFetch;
});
async function settle() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 5));
  });
}
async function render(projectId = "a", installId = 7) {
  await act(async () => {
    root.render(
      <ContainersPanel projectId={projectId} installId={installId} />,
    );
    await new Promise((r) => setTimeout(r, 5));
  });
}
function button(text: string) {
  const b = Array.from(document.querySelectorAll("button")).find(
    (x) => x.textContent === text || x.getAttribute("aria-label") === text,
  );
  expect(b).toBeDefined();
  return b!;
}
async function click(text: string) {
  const b = button(text);
  await act(async () => {
    b.click();
    await new Promise((r) => setTimeout(r, 5));
  });
}
const page = () => document.body.textContent || "";
const posted = () => {
  const post = requests.find(
    (r) => r.init?.method === "POST" && r.url.includes("/workloads?"),
  );
  expect(post).toBeDefined();
  return JSON.parse(String(post!.init!.body));
};
const nameField = () =>
  (document.querySelectorAll("form input")[1] as HTMLInputElement).value;

test("API selectors preserve action query and distinguish installs", () => {
  expect(
    apiURL("/workloads/w?delete_volumes=1", {
      installId: 17,
      projectId: "a b",
    }),
  ).toBe(
    "/api/apps/containers/_install/17/api/workloads/w?delete_volumes=1&project_id=a+b",
  );
  expect(apiURL("/hosts", { installId: 18, projectId: "" })).not.toContain(
    "project_id=",
  );
});
test("numeric validation and registry names", () => {
  for (const v of ["nope", "NaN", "Infinity", "-1", "65536", "1.5"])
    expect(() => numeric(v, "Port", 0, 65535)).toThrow();
  expect(numeric("", "port", 0, 65535)).toBe(0);
  expect(imageName("registry.example:5000/team/nginx:1.2")).toBe("nginx");
});
test("display helpers", () => {
  expect(commandLabel(["/bin/sh", "-c", "npm test && echo ok"])).toBe(
    "npm test && echo ok",
  );
  expect(commandLabel(["echo", "two words"])).toBe('echo "two words"');
  expect(commandLabel(undefined)).toBe("(no command recorded)");
  expect(fmtDuration("2026-12-25T09:00:00Z", "2026-12-25T09:01:05Z")).toBe(
    "1 min 5 s",
  );
  expect(fmtDuration("2026-12-25T09:00:00Z", "")).toBe("");
  expect(fmtBytes(1536)).toBe("1.5 KB");
  expect(cleanLog("\x1b[31mred\x1b[0m\r\n")).toBe("red\n");
});
test("a failing health check is not shown as fine", async () => {
  expect(
    workloadState({ status: "running", health_status: "unhealthy" }).label,
  ).toBe("Unhealthy");
  expect(
    workloadState({ status: "running", health_status: "unreachable" }).label,
  ).toBe("Host not answering");
  live = [
    {
      ...workload,
      health_status: "unhealthy",
      last_error: "Health check failed: HTTP 503",
    },
  ];
  await render();
  expect(page()).toContain("Unhealthy");
  expect(page()).toContain("The health check got HTTP 503.");
});
test("errors are explained and keep their detail", async () => {
  const raw =
    "docker run -d x: exit status 125: Bind for 0.0.0.0:80 failed: port is already allocated";
  expect(explainError(raw).title).toContain("already in use");
  expect(explainError(raw).detail).toBe(raw);
  expect(explainError("Name is required")).toEqual({
    title: "Name is required",
    detail: "",
  });
});
test("all requests change scope and unsaved form is reset", async () => {
  await render();
  await click("New container");
  expect(requests.length).toBeGreaterThan(2);
  expect(
    requests.every(
      (r) => r.url.includes("_install/7/") && r.url.includes("project_id=a"),
    ),
  ).toBe(true);
  const firstName = nameField();
  requests = [];
  await render("b", 8);
  await click("New container");
  expect(
    requests.every(
      (r) => r.url.includes("_install/8/") && r.url.includes("project_id=b"),
    ),
  ).toBe(true);
  expect(nameField()).not.toBe(firstName);
});
test("operation error survives successful refresh", async () => {
  await render();
  failStop = true;
  await click("Stop");
  expect(page()).toContain("stop deliberately failed");
  await click("Refresh");
  expect(page()).toContain("stop deliberately failed");
  await click("Dismiss");
  expect(page()).not.toContain("stop deliberately failed");
});
test("new containers go to the default host and its warning shows", async () => {
  hostsReply = {
    hosts: [
      { id: 0, name: "Local", status: "ready" },
      { id: 5, name: "vps", status: "ready", default: true },
    ],
    default_host_id: 5,
    warning: "Instances did not answer",
  };
  await render();
  expect(page()).toContain("Some hosts could not be listed.");
  expect(page()).toContain("Instances did not answer");
  await click("New container");
  await click("Run container");
  expect(posted()).toMatchObject({ instance_id: 5, use_local: false });
  expect(page()).toContain("one");
});
test("before hosts load, the server picks the default host", async () => {
  const reply = globalThis.fetch;
  globalThis.fetch = (async (input: any, init?: RequestInit) =>
    String(input).includes("/hosts")
      ? new Response("down", { status: 500 })
      : reply(input, init)) as typeof fetch;
  await render();
  await click("New container");
  await click("Run container");
  expect(posted()).toMatchObject({ instance_id: 0, use_local: false });
});
test("choosing the local host is explicit", async () => {
  await render();
  await click("New container");
  await click("Run container");
  expect(posted()).toMatchObject({ instance_id: 0, use_local: true });
});
test("retained volumes are offered for reuse, then forgotten", async () => {
  await render();
  expect(page()).toContain("Retained volumes");
  await click("Reuse in form");
  expect(
    Array.from(document.querySelectorAll("textarea")).some((e) =>
      e.value.includes("data:/data@wrk_retained"),
    ),
  ).toBe(true);
  await click("Run container");
  expect(posted().volumes).toEqual([
    { name: "data", mount_path: "/data", retained_from: "wrk_retained" },
  ]);
  requests = [];
  await click("New container");
  await click("Run container");
  expect(posted()).toMatchObject({ env: {}, volumes: [], files: [] });
});
test("page buttons only show when there is another page", async () => {
  await render();
  expect(page()).not.toContain("Next");
  live = Array.from({ length: 100 }, (_, i) => ({
    ...workload,
    id: `wrk_${i}`,
    name: `w${i}`,
  }));
  await click("Refresh");
  await click("Next");
  expect(requests.some((r) => r.url.includes("offset=100"))).toBe(true);
});
test("runs show command, result, time and output", async () => {
  await render();
  await click("Details of one");
  await click("Runs");
  for (const part of ["npm test", "Failed", "exit code 2", "1 min 5 s"])
    expect(page()).toContain(part);
  const row = document.querySelector("[aria-expanded]") as HTMLElement;
  await act(async () => row.click());
  await settle();
  expect(page()).toContain("3 tests failed");
});
test("logs can be searched and stop loading when not followed", async () => {
  await render();
  await click("Details of one");
  await click("Logs");
  const output = () =>
    document.querySelector('[aria-label="Log output"]')!.textContent;
  expect(output()).toContain("first line");
  const search = document.querySelector(
    '[aria-label="Search logs"]',
  ) as HTMLInputElement;
  await act(async () => {
    // happy-dom does not drive React's input tracking, so call the handler.
    const key = Object.keys(search).find((k) => k.startsWith("__reactProps"))!;
    (search as any)[key].onChange({ target: { value: "error" } });
  });
  expect(output()).toBe("second ERROR line");
  expect(page()).toContain("1 matching line");
  await act(async () =>
    (document.querySelector('input[type="checkbox"]') as HTMLElement).click(),
  );
  logText = "third error line\n";
  await click("Reload");
  expect(output()).toBe("third error line");
});
test("a hidden tab does not poll", async () => {
  await render();
  Object.defineProperty(document, "hidden", {
    configurable: true,
    value: true,
  });
  requests = [];
  await act(async () => {
    document.dispatchEvent(new dom.Event("visibilitychange") as any);
  });
  expect(requests.length).toBe(0);
  Object.defineProperty(document, "hidden", {
    configurable: true,
    value: false,
  });
  await act(async () => {
    document.dispatchEvent(new dom.Event("visibilitychange") as any);
  });
  await settle();
  expect(requests.length).toBe(1);
});
test("deleting volumes says it is permanent", async () => {
  live = [{ ...workload, volumes: [{ name: "data", mount_path: "/data" }] }];
  await render();
  await click("Details of one");
  await click("Destroy");
  expect(page()).toContain("The data in data is kept");
  await act(async () =>
    (
      document.querySelector('[role="alertdialog"] input') as HTMLElement
    ).click(),
  );
  expect(page()).toContain("It cannot be undone.");
  await click("Destroy and delete data");
  expect(
    requests.some(
      (r) => r.init?.method === "DELETE" && r.url.includes("delete_volumes=1"),
    ),
  ).toBe(true);
  expect(document.querySelector('[role="alertdialog"]')).toBeNull();
});
test("destroy dialog traps focus and restores it", async () => {
  await render();
  await click("Details of one");
  const trigger = button("Destroy");
  trigger.focus();
  await click("Destroy");
  const dialog = document.querySelector('[role="alertdialog"]')!;
  expect(dialog.contains(document.activeElement)).toBe(true);
  await act(async () => {
    document.activeElement!.dispatchEvent(
      new dom.KeyboardEvent("keydown", {
        key: "Tab",
        shiftKey: true,
        bubbles: true,
      }) as any,
    );
  });
  expect(dialog.contains(document.activeElement)).toBe(true);
  await click("Cancel");
  expect(document.activeElement === trigger).toBe(true);
});
