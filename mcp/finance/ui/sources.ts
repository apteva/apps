export const sources = {
  bills: "Bills",
  billing: "Billing",
  taxes: "Taxes",
  subscriptions: "Subscriptions",
  "crypto-wallet": "Crypto Wallet",
} as const;
export type Source = keyof typeof sources;
export type Selection = {
  project: string;
  app: Source;
  owner: "personal" | "business";
};
export type Project = { id: string; name: string };
export type Entry = Selection & {
  key: string;
  label: string;
  date: string;
  currency: string;
  amount?: number;
  status: string;
  kind: "due" | "payment" | "estimate" | "asset";
  reference: string;
};
type Row = Record<string, any>;

export async function getJSON(path: string, signal: AbortSignal) {
  const res = await fetch(path, {
    credentials: "same-origin",
    cache: "no-store",
    signal,
    redirect: "error",
  });
  if (!res.ok)
    throw Error(
      res.status === 403
        ? "Access denied"
        : res.status === 404
          ? "App unavailable"
          : "Read failed (" + res.status + ")",
    );
  return res.json();
}
export async function viewer(signal: AbortSignal) {
  const [user, projects] = await Promise.all([
    getJSON("/api/auth/me", signal),
    getJSON("/api/projects", signal),
  ]);
  if (!(user?.id ?? user?.user_id) || !Array.isArray(projects))
    throw Error("Project access unavailable");
  return {
    id: String(user.id ?? user.user_id),
    projects: projects.map(({ id, name }: Project) => ({
      id: String(id),
      name,
    })),
  };
}
function check(row: Row, project: string) {
  if (
    String(row.project_id) !== project ||
    !Number.isSafeInteger(row.id) ||
    row.id <= 0
  )
    throw Error("Source returned an unverified project or record");
}
function minor(value: number) {
  if (!Number.isSafeInteger(value)) throw Error("Invalid source amount");
  return value;
}
export function normalize(sel: Selection, path: string, r: Row): Entry | null {
  check(r, sel.project);
  const key = JSON.stringify([sel.project, sel.app, path, r.id]);
  const e: Entry = {
    ...sel,
    key,
    reference: "#" + r.id,
    status: r.status || "recorded",
    label: r.title || r.customer_name || r.vendor_name || sources[sel.app],
    currency: r.currency,
    date: r.due_date || "",
    kind: "due",
  };
  if (
    !/^[A-Z]{3}$/.test(e.currency) ||
    new Intl.NumberFormat("en", {
      style: "currency",
      currency: e.currency,
    }).resolvedOptions().maximumFractionDigits !== 2
  )
    throw Error("Missing or unsupported source currency");
  if (path === "payments") {
    const out = sel.app === "bills";
    const doc = out ? r.bill_id : r.invoice_id;
    e.label = (out ? "Bill" : "Invoice") + (doc ? " #" + doc : "");
    e.kind = "payment";
    e.date = out ? r.sent_at : r.received_at;
    e.amount = minor(r.amount_cents) * (out ? -1 : 1);
    if (r.amount_cents < 0) e.status = "refund / reversal";
  } else if (path === "subscriptions") {
    if (
      !["active", "trialing", "past_due"].includes(r.status) ||
      !r.next_renewal_at
    )
      return null;
    e.kind = "estimate";
    e.date = r.next_renewal_at;
    e.status = "renewal";
  } else if (path === "obligations") {
    if (["paid", "waived", "cancelled", "void"].includes(r.status)) return null;
    e.kind = "estimate";
    e.amount = minor(r.amount_cents) * (r.direction === "payable" ? -1 : 1);
  } else {
    if (
      [
        "draft",
        "void",
        "voided",
        "paid",
        "uncollectible",
        "cancelled",
        "disputed",
      ].includes(r.status)
    )
      return null;
    const due =
      path === "bills"
        ? minor(r.outstanding_minor)
        : minor(r.total_cents) -
          minor(r.amount_paid_cents) -
          minor(r.credit_cents ?? 0);
    if (due <= 0) return null;
    e.amount = path === "bills" ? -due : due;
    if (r.number || r.vendor_invoice_number)
      e.label += " · " + (r.number || r.vendor_invoice_number);
  }
  return e;
}

// Fetch a complete replacement snapshot. No cross-project SQL, API keys,
// write actions or imported ledger rows. Identity is scoped to the source.
export async function readSource(sel: Selection, signal: AbortSignal) {
  const { project, app } = sel;
  if (!Object.hasOwn(sources, app)) throw Error("Unknown source");
  const read = (path: string, params: Record<string, string> = {}) =>
    getJSON(
      "/api/apps/" +
        app +
        "/" +
        path +
        "?" +
        new URLSearchParams({ ...params, project_id: project }),
      signal,
    );
  const entries = new Map<string, Entry>();
  if (app === "crypto-wallet") {
    const { wallets } = await read("api/overview");
    for (const w of wallets) {
      check(w, project);
      if (w.testnet) continue;
      const { balances } = await read("api/wallets/" + w.id + "/balances");
      for (const b of balances) {
        const key = JSON.stringify([project, app, w.id, b.token]);
        entries.set(key, {
          ...sel,
          key,
          kind: "asset",
          reference: "#" + w.id,
          label: w.name + " · " + b.amount + " " + b.token,
          date: "",
          currency: "USD",
          status: "reference only",
          amount:
            b.usd_micros == null
              ? undefined
              : Math.round(minor(b.usd_micros) / 10000),
        });
      }
    }
    return [...entries.values()];
  }
  const paths = {
    bills: ["bills", "payments"],
    billing: ["invoices", "payments"],
    taxes: ["obligations"],
    subscriptions: ["subscriptions"],
  }[app];
  for (const path of paths) {
    let offset = 0,
      until = "";
    const seen = new Set<number>();
    for (let page = 0; ; page++) {
      if (page >= 100)
        throw Error("Source exceeds 20,000 rows. Narrow the source.");
      const byDate = app === "bills" && path === "payments";
      const data = await read(path, {
        limit: "200",
        ...(byDate ? (until ? { until } : {}) : { offset: String(offset) }),
      });
      const rows: Row[] = data[path] === null ? [] : data[path];
      if (!Array.isArray(rows))
        throw Error("Unsupported response from " + sources[app]);
      const more =
        data.has_more ?? (path !== "obligations" && rows.length === 200);
      if (more && !rows.length) throw Error("Incomplete source page");
      // Bills payments support an exclusive date boundary, but no offset.
      // Re-read the final timestamp so ties are never silently truncated.
      if (byDate && more) {
        const boundary = rows[rows.length - 1].sent_at;
        until = rows.findLast((r) => r.sent_at > boundary)?.sent_at;
        if (!until) throw Error("Too many bill payments share one timestamp");
      }
      let fresh = 0;
      for (const r of rows) {
        check(r, project);
        if (seen.has(r.id)) continue;
        seen.add(r.id);
        fresh++;
        // Bills list rows have zero-valued computed fields. Read the
        // open bill to include credits and all partial payments.
        let record = r;
        if (
          path === "bills" &&
          ["received", "approved", "scheduled"].includes(r.status) &&
          !r.outstanding_minor
        ) {
          record = (await read("bills/" + r.id)).bill;
          if (record?.id !== r.id) throw Error("Bill detail mismatch");
        }
        const entry = normalize(sel, path, record);
        if (entry) entries.set(entry.key, entry);
      }
      if (!more) break;
      if (!fresh) throw Error("Repeated source page");
      offset += rows.length;
    }
  }
  return [...entries.values()];
}
export function projection(
  entries: Entry[],
  currency: string,
  today: string,
  end: string,
) {
  let incoming = 0,
    outgoing = 0,
    overdue = 0;
  for (const e of entries) {
    if (
      e.kind !== "due" ||
      e.currency !== currency ||
      !e.date ||
      e.date.slice(0, 10) > end ||
      !e.amount
    )
      continue;
    if (e.amount < 0) outgoing -= e.amount;
    else incoming += e.amount;
    if (e.date.slice(0, 10) < today) overdue++;
  }
  return { incoming, outgoing, overdue };
}
