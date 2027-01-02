import { afterEach, beforeEach, test, expect } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import BillsPanel, { type Bill } from "./BillsPanel";
import { activityRows } from "./ledger";
import { fmtMoney, major, convertCents } from "./money";

const saved = {
  window: globalThis.window,
  document: globalThis.document,
  HTMLElement: globalThis.HTMLElement,
  fetch: globalThis.fetch,
  sessionStorage: globalThis.sessionStorage,
  IS_REACT_ACT_ENVIRONMENT: (globalThis as any).IS_REACT_ACT_ENVIRONMENT,
};
let root: Root;
let bills: Bill[];
let posted: { path: string; body: any }[];
let calls: URL[];
let detail: (id: number) => Promise<Response>;
let emit: () => void;
let summary: object;
let write: (path: string) => Response;
beforeEach(() => {
  const browser = new Window({ url: "http://localhost" });
  Object.assign(browser, {
    __aptevaAppEvents: {
      subscribe: (_app: string, _project: string, cb: () => void) => {
        emit = cb;
        return () => {};
      },
    },
  });
  Object.assign(globalThis, {
    window: browser,
    document: browser.document,
    sessionStorage: browser.sessionStorage,
    HTMLElement: browser.HTMLElement,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  root = createRoot(document.body);
  bills = [1, 2].map((id) => ({
    id,
    vendor_id: id,
    vendor_name: "Shop " + id,
    provider: "local",
    vendor_invoice_number: "INV-" + id,
    total_cents: 10000,
    subtotal_cents: 10000,
    tax_cents: 0,
    amount_paid_cents: 0,
    status: "received",
    currency: "USD",
    due_date: "2020-01-01",
  }));
  detail = async (id) => Response.json({ bill: bills[id - 1] });
  posted = [];
  calls = [];
  summary = { months: [] };
  write = () => Response.json({});
  globalThis.fetch = (async (url: string, opts: RequestInit) => {
    const u = new URL(url, "http://localhost");
    calls.push(u);
    const path = u.pathname.replace("/api/apps/bills", "");
    if (opts.method === "POST") {
      posted.push({
        path,
        body: opts.body ? JSON.parse(String(opts.body)) : null,
      });
      return write(path);
    }
    if (path === "/bills") return Response.json({ bills, total: bills.length });
    if (path === "/bills/summary") return Response.json(summary);
    if (path.includes("/storage/"))
      return new Response("%PDF-1.6", {
        headers: { "Content-Type": "application/pdf" },
      });
    return detail(Number(path.split("/").at(-1)));
  }) as typeof fetch;
});
afterEach(async () => {
  await act(async () => root.unmount());
  Object.assign(globalThis, saved);
});
async function mount() {
  await act(async () =>
    root.render(<BillsPanel appName="bills" projectId="demo" installId={7} />),
  );
}
function button(label: string, parent: ParentNode = document) {
  const node = Array.from(parent.querySelectorAll("button")).find(
    (b) => b.textContent?.trim() === label,
  );
  if (!node)
    throw Error("Missing " + label + " in " + document.body.textContent);
  return node;
}
async function click(label: string, parent: ParentNode = document) {
  await act(async () => button(label, parent).click());
}
async function confirm(label: string) {
  await click(label, document.querySelector('[role="dialog"]')!);
}
test("late result cannot replace the selected bill or redirect approval", async () => {
  const pending = new Map<number, () => void>();
  detail = (id) =>
    new Promise((resolve) =>
      pending.set(id, () => resolve(Response.json({ bill: bills[id - 1] }))),
    );
  await mount();
  await click("INV-1");
  await click("← Dashboard and bills");
  await click("INV-2");
  await act(async () => pending.get(2)!());
  await act(async () => pending.get(1)!());
  expect(document.querySelector("h1")!.textContent).toContain("INV-2");
  await click("Approve");
  const dialog = document.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Shop 2");
  expect(dialog.textContent).toContain("INV-2");
  expect(dialog.textContent).toContain("100.00");
  detail = async () => Response.json({ bill: bills[1] });
  await confirm("Approve");
  expect(posted.map((p) => p.path)).toEqual(["/bills/2/approve"]);
});
test("failed detail has no stale actions and offers retry", async () => {
  await mount();
  detail = async () => new Response("offline", { status: 500 });
  await click("INV-1");
  expect(document.querySelector('[role="alert"]')?.textContent).toContain(
    "offline",
  );
  expect(document.querySelector("h1")).toBeNull();
  detail = async () => Response.json({ bill: bills[0] });
  await click("Retry");
  expect(button("Approve")).toBeDefined();
});
test("fully credited bills offer no payment or scheduling", async () => {
  Object.assign(bills[0], { status: "approved", credit_minor: 10000 });
  await mount();
  await click("INV-1");
  expect(document.body.textContent).not.toContain("Record payment");
  expect(document.body.textContent).not.toContain("Schedule payment");
});
test("selection applies each bulk action to eligible rows only", async () => {
  bills[1].status = "approved";
  await mount();
  const select = () =>
    act(async () =>
      document.querySelector<HTMLInputElement>("thead input")!.click(),
    );
  await select();
  await click("Approve received");
  await confirm("Approve selected");
  expect(posted.map((p) => p.path)).toEqual(["/bills/1/approve"]);
  await select();
  await click("Schedule approved");
  await confirm("Schedule");
  expect(posted[1].path).toBe("/bills/2/schedule");
  expect(posted[1].body.method).toBe("wire");
});
test("filters and ordering go to server, events coalesce", async () => {
  await mount();
  await click("Due date ↕");
  await click("Overdue");
  const list = () => calls.filter((c) => c.pathname.endsWith("/bills"));
  const last = list().at(-1)!;
  expect(last.searchParams.get("sort")).toBe("due");
  expect(last.searchParams.get("quick")).toBe("overdue");
  const n = list().length;
  await act(async () => {
    emit();
    emit();
    emit();
    await new Promise((r) => setTimeout(r, 200));
  });
  expect(list().length).toBe(n + 1);
});
test("dashboard dates open a bill with preview", async () => {
  bills[0].attached_file_id = 44;
  summary = {
    months: [],
    overview: {
      USD: {
        outstanding: 10000,
        overdue: 0,
        week: 0,
        paid: 2345,
        vendors: { Acme: 2345 },
        categories: { Legal: 2345 },
        upcoming: [
          {
            id: 1,
            day: "2026-04-04",
            vendor: "Acme",
            amount: 10000,
            scheduled: true,
          },
        ],
      },
    },
  };
  await mount();
  expect(document.body.textContent).toContain("Legal");
  expect(document.body.textContent).toContain("23.45");
  await act(async () =>
    Array.from(document.querySelectorAll("button"))
      .find((b) => b.textContent?.includes("Scheduled 2026"))!
      .click(),
  );
  expect(document.querySelector("iframe")?.title).toBe("Original invoice");
});
test("currency precision including chart estimates and widget", () => {
  expect(convertCents(10000, "JPY", "USD")).toBe(6500);
  expect(convertCents(6500, "USD", "JPY")).toBe(10000);
  expect(convertCents(10000, "KWD", "USD")).toBeNaN();
  expect(major(1234, "KWD")).toBe(1.234);
  expect(fmtMoney(15000, "JPY")).toContain("15,000");
});
test("activity deduplicates linked refunds and includes credits", () => {
  bills[0].payments = [
    {
      id: 10,
      vendor_id: 1,
      amount_cents: -500,
      currency: "USD",
      method: "refund",
      sent_at: "2026-01-01",
    },
  ];
  bills[0].adjustments = [
    {
      id: 1,
      kind: "refund",
      amount_minor: 500,
      payment_id: 10,
      reason: "Returned",
      created_at: "2026-01-01",
    },
    {
      id: 2,
      kind: "credit",
      amount_minor: 100,
      reason: "Late",
      created_at: "2026-01-02",
    },
  ];
  expect(activityRows(bills[0]).map((r) => r.notes)).toEqual([
    "Late",
    "Returned",
  ]);
});

test("failed bulk action preserves only failed targets for retry", async () => {
  await mount();
  write = (path) =>
    path.includes("/2/")
      ? new Response("changed", { status: 409 })
      : Response.json({});
  await act(async () =>
    document.querySelector<HTMLInputElement>("thead input")!.click(),
  );
  await click("Approve received");
  await confirm("Approve selected");
  expect(posted.length).toBe(2);
  expect(
    Array.from(document.querySelectorAll<HTMLInputElement>("tbody input")).map(
      (el) => el.checked,
    ),
  ).toEqual([false, true]);
  expect(document.body.textContent).toContain("1 of 2 approved");
});
test("JPY payment defaults to the exact net amount and retries reuse a key", async () => {
  Object.assign(bills[0], {
    currency: "JPY",
    status: "approved",
    credit_minor: 75,
    amount_paid_cents: 9000,
  });
  await mount();
  await click("INV-1");
  write = () => new Response("timeout", { status: 503 });
  for (let i = 0; i < 2; i++) {
    await click("Record payment");
    expect(
      document.querySelector<HTMLInputElement>('[role="dialog"] input')?.value,
    ).toBe("925");
    await confirm("Record payment");
  }
  expect(posted[0].body.amount_cents).toBe(925);
  expect(posted[0].body.request_key).toBeTruthy();
  expect(posted[1].body.request_key).toBe(posted[0].body.request_key);
});
test("cancelling never submits a mutation", async () => {
  await mount();
  await click("INV-1");
  await click("Approve");
  await confirm("Cancel");
  expect(posted).toHaveLength(0);
});
