import { useEffect, useState } from "react";
import type { Bill } from "./BillsPanel";
import { fmtMoney, owed } from "./money";

export type Overview = Record<
  string,
  {
    outstanding: number;
    overdue: number;
    week: number;
    paid: number;
    upcoming: {
      id: number;
      vendor: string;
      amount: number;
      scheduled: boolean;
      day: string;
    }[];
    vendors: Record<string, number>;
    categories: Record<string, number>;
  }
>;
function Breakdown({
  title,
  amounts,
  cur,
}: {
  title: string;
  amounts: Record<string, number>;
  cur: string;
}) {
  const rows = Object.entries(amounts).sort((a, b) => b[1] - a[1]);
  return (
    <section>
      <h3 className="font-medium mb-2">{title}</h3>
      {rows.length === 0 && (
        <p className="text-text-muted">No payments this month</p>
      )}
      {rows.slice(0, 5).map(([name, value]) => (
        <div key={name} className="flex justify-between gap-3 py-1">
          <span className="truncate">{name}</span>
          <span className="tabular-nums">{fmtMoney(value, cur)}</span>
        </div>
      ))}
    </section>
  );
}

export function OverviewPanel({
  data,
  select,
}: {
  data: Overview;
  select: (id: number) => void;
}) {
  const [chosen, setChosen] = useState("");
  const currencies = Object.keys(data).sort();
  const cur = currencies.includes(chosen) ? chosen : currencies[0];
  if (!cur) return null;
  const o = data[cur];
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h2 className="font-semibold text-lg">Accounts payable</h2>
        <select
          aria-label="Dashboard currency"
          className="bg-bg-input border border-border rounded p-1"
          value={cur}
          onChange={(e) => setChosen(e.target.value)}
        >
          {currencies.map((c) => (
            <option key={c}>{c}</option>
          ))}
        </select>
      </div>
      <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
        {(
          [
            ["Outstanding", o.outstanding],
            ["Overdue", o.overdue],
            ["Due this week", o.week],
            ["Paid this month", o.paid],
          ] as const
        ).map(([label, value]) => (
          <div
            key={label}
            className="rounded-lg border border-border p-3 min-w-0"
          >
            <p className="text-xs text-text-muted">{label}</p>
            <p
              className={
                "mt-1 text-lg tabular-nums font-semibold break-words " +
                (label === "Overdue" && value > 0
                  ? "text-orange-700 dark:text-orange-400"
                  : "")
              }
            >
              {fmtMoney(value, cur)}
            </p>
          </div>
        ))}
      </div>
      <div className="grid gap-5 md:grid-cols-3 text-sm">
        <section>
          <h3 className="font-medium mb-2">Upcoming payments</h3>
          {o.upcoming.length === 0 && (
            <p className="text-text-muted">No upcoming dates</p>
          )}
          {o.upcoming.map((d) => (
            <button
              type="button"
              className="flex w-full gap-2 py-1 hover:underline"
              key={d.id}
              onClick={() => select(d.id)}
            >
              <span className="truncate text-left flex-1">
                {d.vendor}
                <small className="block text-text-muted">
                  {d.scheduled ? "Scheduled" : "Due"} {d.day}
                </small>
              </span>
              {fmtMoney(d.amount, cur)}
            </button>
          ))}
        </section>
        <Breakdown
          title="Top vendors this month"
          amounts={o.vendors}
          cur={cur}
        />
        <Breakdown
          title="Top categories this month"
          amounts={o.categories}
          cur={cur}
        />
      </div>
    </div>
  );
}

export function activityRows(bill: Bill) {
  const adjustments = bill.adjustments || [];
  const related = new Set(adjustments.map((a) => a.payment_id));
  return [
    ...adjustments.map((a) => ({
      id: "a" + a.id,
      date: a.created_at,
      label: a.kind,
      notes: a.reason,
      value: a.amount_minor,
    })),
    ...(bill.payments || [])
      .filter((p) => !related.has(p.id))
      .map((p) => ({
        id: "p" + p.id,
        date: p.sent_at,
        label: "Payment · " + p.method,
        notes: p.notes || "",
        value: p.amount_cents,
      })),
  ].sort((a, b) => Date.parse(b.date) - Date.parse(a.date));
}
export function Activity({ bill }: { bill: Bill }) {
  const [search, setSearch] = useState("");
  const rows = activityRows(bill);
  if (!rows.length) return null;
  const visible = rows.filter((r) =>
    [r.date, r.label, r.notes, fmtMoney(r.value, bill.currency)]
      .join(" ")
      .toLowerCase()
      .includes(search.trim().toLowerCase()),
  );
  return (
    <section className="space-y-2">
      <h2 className="font-medium">Payments and adjustments</h2>
      <input
        type="search"
        aria-label="Search payments and adjustments"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        placeholder="Search method, reason, date or amount"
        className="w-full rounded border border-border bg-bg-input p-2 text-sm"
      />
      {!visible.length && <p>No matching activity</p>}
      {visible.map((r) => (
        <div
          key={r.id}
          className="text-sm flex justify-between gap-2 border-b border-border py-2"
        >
          <div>
            <strong className="capitalize">{r.label}</strong> ·{" "}
            {r.date.slice(0, 10)}
            <p className="text-text-muted break-words">{r.notes}</p>
          </div>
          <span className="tabular-nums">
            {fmtMoney(r.value, bill.currency)}
          </span>
        </div>
      ))}
    </section>
  );
}

export function Original({ file, project }: { file: number; project: string }) {
  const [preview, setPreview] = useState<{ url: string; pdf: boolean }>();
  const [error, setError] = useState(false);
  const path =
    "/api/apps/storage/files/" +
    file +
    "/content?project_id=" +
    encodeURIComponent(project);
  useEffect(() => {
    const ctrl = new AbortController();
    let url = "";
    setPreview(undefined);
    setError(false);
    (async () => {
      const res = await fetch(path, {
        signal: ctrl.signal,
        credentials: "same-origin",
      });
      if (!res.ok) throw Error();
      const blob = await res.blob();
      const pdf =
        blob.type === "application/pdf" ||
        (await blob.slice(0, 5).text()) === "%PDF-";
      if (!pdf && !/^image\/(png|jpeg|webp|gif)$/.test(blob.type))
        throw Error();
      if (ctrl.signal.aborted) return;
      url = URL.createObjectURL(
        pdf ? blob.slice(0, blob.size, "application/pdf") : blob,
      );
      setPreview({ url, pdf });
    })().catch(() => {
      if (!ctrl.signal.aborted) setError(true);
    });
    return () => {
      ctrl.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [path]);
  return (
    <section className="min-w-0 space-y-2">
      <a
        className="text-accent underline text-sm"
        href={path}
        target="_blank"
        rel="noreferrer"
      >
        Open original in new tab
      </a>
      {error ? (
        <p>Inline preview unavailable.</p>
      ) : !preview ? (
        <p>Loading original…</p>
      ) : preview.pdf ? (
        <iframe
          title="Original invoice"
          className="w-full rounded border border-border"
          style={{ height: "70vh" }}
          src={preview.url}
        />
      ) : (
        <img alt="Original invoice" className="w-full" src={preview.url} />
      )}
    </section>
  );
}

export function billLabel(b: Bill) {
  return [
    b.vendor_name || "Vendor #" + b.vendor_id,
    b.vendor_invoice_number || "Bill #" + b.id,
    b.currency + " " + fmtMoney(owed(b), b.currency) + " owed",
  ].join(" · ");
}

const columns = [
  ["invoice", "Invoice"],
  ["vendor", "Vendor"],
  ["due", "Due date"],
  ["balance", "Outstanding"],
  ["status", "Status"],
];
export function BillTable({
  rows,
  sort,
  changeSort,
  select,
  checked,
  check,
  disabled,
}: {
  rows: Bill[];
  sort: string;
  changeSort: (value: string) => void;
  select: (id: number) => void;
  checked: number[];
  check: (ids: number[]) => void;
  disabled: boolean;
}) {
  const today = new Date().toISOString().slice(0, 10);
  const eligible = rows
    .filter((b) => owed(b) > 0 && ["received", "approved"].includes(b.status))
    .map((b) => b.id);
  return (
    <div className="overflow-auto">
      <select
        aria-label="Sort bills"
        value={sort}
        disabled={disabled}
        onChange={(e) => changeSort(e.target.value)}
        className="md:hidden m-2 rounded border border-border bg-bg-input text-sm p-2"
      >
        <option value="">Newest invoices</option>
        {columns.flatMap(([k, v]) => [
          <option key={k} value={k}>
            {v} ↑
          </option>,
          <option key={"-" + k} value={"-" + k}>
            {v} ↓
          </option>,
        ])}
      </select>
      <table className="w-full block md:table text-sm text-left">
        <thead className="hidden md:table-header-group">
          <tr className="text-text-muted">
            <th className="p-2">
              <input
                aria-label="Select eligible bills on this page"
                type="checkbox"
                disabled={disabled || !eligible.length}
                checked={
                  eligible.length > 0 &&
                  eligible.every((id) => checked.includes(id))
                }
                onChange={(e) => check(e.target.checked ? eligible : [])}
              />
            </th>
            {columns.map(([key, label]) => (
              <th
                key={key}
                className="p-2 whitespace-nowrap"
                aria-sort={
                  sort === key
                    ? "ascending"
                    : sort === "-" + key
                      ? "descending"
                      : "none"
                }
              >
                <button
                  onClick={() => changeSort(sort === key ? "-" + key : key)}
                >
                  {label} {sort === key ? "↑" : sort === "-" + key ? "↓" : "↕"}
                </button>
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="block md:table-row-group">
          {rows.map((b) => {
            const due = b.due_date?.slice(0, 10);
            const overdue =
              due &&
              due < today &&
              owed(b) > 0 &&
              ["approved", "scheduled", "received"].includes(b.status);
            return (
              <tr
                key={b.id}
                className="grid grid-cols-2 md:table-row border-t border-border hover:bg-bg-input cursor-pointer"
                onClick={() => {
                  if (!disabled) select(b.id);
                }}
              >
                <td
                  className="p-2 row-start-1 col-start-2 text-right md:text-left"
                  onClick={(e) => e.stopPropagation()}
                >
                  <input
                    type="checkbox"
                    aria-label={"Select " + billLabel(b)}
                    disabled={disabled || !eligible.includes(b.id)}
                    checked={checked.includes(b.id)}
                    onChange={(e) =>
                      check(
                        e.target.checked
                          ? [...checked, b.id]
                          : checked.filter((id) => id !== b.id),
                      )
                    }
                  />
                </td>
                <td className="p-2 row-start-1 col-start-1 truncate">
                  <button
                    disabled={disabled}
                    className="text-accent underline text-left whitespace-nowrap"
                    onClick={(e) => {
                      e.stopPropagation();
                      select(b.id);
                    }}
                  >
                    {b.vendor_invoice_number || "#" + b.id}
                  </button>
                </td>
                <td className="p-2 row-start-2 col-start-1 break-words">
                  {b.vendor_name || "Vendor #" + b.vendor_id}
                </td>
                <td
                  className={
                    "p-2 whitespace-nowrap row-start-3 col-start-1 " +
                    (overdue ? "text-orange-700 dark:text-orange-400" : "")
                  }
                >
                  <span className="md:hidden">Due </span>
                  {due || "—"}
                  {overdue && <small className="block">Overdue</small>}
                </td>
                <td className="p-2 tabular-nums row-start-2 col-start-2 text-right md:text-left">
                  {b.currency} {fmtMoney(owed(b), b.currency)}
                  <small className="block text-text-muted">
                    Total {fmtMoney(b.total_cents, b.currency)}
                  </small>
                </td>
                <td className="p-2 capitalize row-start-3 col-start-2 text-right md:text-left">
                  <span className="rounded-full bg-bg-input px-2 py-1 text-xs">
                    {b.status}
                  </span>
                  {owed(b) === 0 && !!b.credit_minor && " · credited"}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
