import { test, expect, afterEach } from "bun:test";
import {
  normalize,
  readSource,
  viewer,
  projection,
  type Selection,
} from "./sources";
import { parseMoneyDecimal } from "./money";
const original = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = original;
});
const sel: Selection = { project: "p1", app: "bills", owner: "personal" };
const row = {
  id: 1,
  project_id: "p1",
  currency: "EUR",
  due_date: "2026-03-01",
  status: "approved",
};
const signal = new AbortController().signal;
function mock(fn: (url: URL) => unknown) {
  globalThis.fetch = (async (input: string, init: RequestInit) => {
    expect(init.method || "GET").toBe("GET");
    expect(init.cache).toBe("no-store");
    const data = fn(new URL(input, "http://local"));
    return data instanceof Response ? data : Response.json(data);
  }) as typeof fetch;
}
test("strict entry and exact cents", () => {
  for (const bad of [
    "12.3456",
    "12abc",
    "10.999",
    "1,23.45",
    "-+20.00",
    "12 3",
    "1,234",
    "90071992547409.92",
  ])
    expect(() => parseMoneyDecimal(bad)).toThrow();
  for (const c of ["JPY", "KWD"])
    expect(() => parseMoneyDecimal("10", c)).toThrow();
  for (const s of ["1,234.56", "1.234,56", "1234,56"])
    expect(parseMoneyDecimal(s)).toBe(123456);
  expect(parseMoneyDecimal("(.50)")).toBe(-50);
});
test("bill detail includes credits, partial payments and refunds stay separate", async () => {
  mock((u) => {
    expect(u.searchParams.get("project_id")).toBe("p1");
    if (u.pathname.endsWith("/bills/1"))
      return {
        bill: {
          ...row,
          outstanding_minor: 6000,
          total_cents: 12000,
          amount_paid_cents: 5000,
          credit_minor: 1000,
        },
      };
    if (u.pathname.endsWith("/bills"))
      return { bills: [{ ...row, outstanding_minor: 0 }], has_more: false };
    return {
      payments: [
        { ...row, bill_id: 1, amount_cents: 5000, sent_at: "2026-02-01" },
        {
          ...row,
          id: 2,
          bill_id: 1,
          amount_cents: -1000,
          sent_at: "2026-02-02",
        },
      ],
    };
  });
  const entries = await readSource(sel, signal);
  expect(entries.map((e) => e.amount)).toEqual([-6000, -5000, 1000]);
  expect(await readSource(sel, signal)).toEqual(entries);
  expect(projection(entries, "EUR", "2026-02-20", "2026-03-20")).toEqual({
    incoming: 0,
    outgoing: 6000,
    overdue: 0,
  });
});
test("exclusive date paging preserves timestamp ties and deduplicates replay", async () => {
  const rows = Array.from({ length: 201 }, (_, i) => ({
    ...row,
    id: i + 1,
    sent_at: i < 198 ? "2026-03-01" : "2026-02-28",
    amount_cents: 10,
  }));
  mock((u) =>
    u.pathname.endsWith("/bills")
      ? { bills: [] }
      : {
          payments: u.searchParams.has("until")
            ? rows.slice(198)
            : rows.slice(0, 200),
        },
  );
  expect((await readSource(sel, signal)).length).toBe(201);
});
test("separate projects, repeated pages, permission loss and wrong routing", async () => {
  const bill = { ...row, outstanding_minor: 100 };
  expect(normalize(sel, "bills", bill)?.key).not.toBe(
    normalize({ ...sel, project: "p2" }, "bills", { ...bill, project_id: "p2" })
      ?.key,
  );
  mock(() => ({ bills: [bill], has_more: true }));
  await expect(readSource(sel, signal)).rejects.toThrow("Repeated");
  mock(() => ({ bills: [{ ...bill, project_id: "p2" }] }));
  await expect(readSource(sel, signal)).rejects.toThrow("unverified");
  mock((u) =>
    u.pathname === "/api/auth/me"
      ? { user_id: 2 }
      : u.pathname === "/api/projects"
        ? [{ id: "p2", name: "B" }]
        : new Response(null, { status: 403 }),
  );
  expect((await viewer(signal)).projects).toEqual([{ id: "p2", name: "B" }]);
  await expect(readSource(sel, signal)).rejects.toThrow("Access denied");
});
test("tax obligations and renewals never duplicate invoice forecast", async () => {
  const invoice = normalize({ ...sel, app: "billing" }, "invoices", {
    ...row,
    status: "open",
    total_cents: 10000,
    amount_paid_cents: 2000,
  })!;
  const tax = normalize({ ...sel, app: "taxes" }, "obligations", {
    ...row,
    direction: "payable",
    amount_cents: 3000,
  })!;
  const sub = normalize({ ...sel, app: "subscriptions" }, "subscriptions", {
    ...row,
    status: "active",
    next_renewal_at: row.due_date,
  })!;
  expect(
    projection(
      [invoice, tax, sub, { ...invoice, currency: "USD" }],
      "EUR",
      "2026-03-02",
      "2026-03-31",
    ),
  ).toEqual({ incoming: 8000, outgoing: 0, overdue: 1 });
  expect(normalize(sel, "bills", { ...row, status: "paid" })).toBeNull();
});
test("wallet excludes test networks and never enters cash", async () => {
  mock((u) =>
    u.pathname.endsWith("overview")
      ? {
          wallets: [
            { ...row, testnet: true },
            { ...row, id: 2, name: "Wallet" },
          ],
        }
      : { balances: [{ token: "ETH", amount: "1", usd_micros: 5000000 }] },
  );
  const assets = await readSource({ ...sel, app: "crypto-wallet" }, signal);
  expect(assets.length).toBe(1);
  expect(assets[0].amount).toBe(500);
  expect(assets[0].kind).toBe("asset");
});
