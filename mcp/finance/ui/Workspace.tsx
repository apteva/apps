import { parseMoneyDecimal } from "./money";
import { useEffect, useMemo, useState } from "react";
import {
  viewer,
  readSource,
  sources,
  projection,
  type Entry,
  type Selection,
  type Project,
  type Source,
} from "./sources";
import type { FinanceAPI } from "./finance-api";
type Account = {
  id: number;
  name: string;
  kind: string;
  cash_balance: number;
  currency: string;
  archived: boolean;
};
type Tx = {
  id: number;
  account_id: number;
  posted_at: string;
  amount: number;
  currency: string;
  kind: string;
  payee: string;
  memo: string;
  external_id?: string;
  transfer_id?: string;
  settlement_kind?: string;
  processor_fee?: number;
};
const money = (n: number, c: string) =>
  new Intl.NumberFormat(undefined, { style: "currency", currency: c }).format(
    n / 100,
  );
const key = (s: Selection) => JSON.stringify([s.project, s.app]);
const card = "rounded-lg border border-border bg-bg-card p-4";
const btn =
  "rounded-md border border-border px-3 py-1.5 text-sm hover:bg-bg-hover";
function amount(n: number, c: string) {
  return (
    <strong className={n < 0 ? "text-error tabular-nums" : "tabular-nums"}>
      {money(n, c)}
    </strong>
  );
}
const date = (t: Date) => t.toISOString().slice(0, 10);
export function Workspace({
  cashReady,
  categories,
  tab,
  api,
  scope,
  revision,
  accounts,
  base,
  onChanged,
}: {
  categories: { id: number; name: string }[];
  cashReady: boolean;
  tab: string;
  api: FinanceAPI;
  scope: string;
  revision: number;
  accounts: Account[];
  base: string;
  onChanged: () => void;
}) {
  useEffect(() => {
    setPicked([]);
    setSearch("");
    setPage(1);
    setDay("");
  }, [tab]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [links, setLinks] = useState<Selection[]>([]);
  const [picked, setPicked] = useState<string[]>([]);
  const [entries, setEntries] = useState<Entry[]>([]);
  const [errors, setErrors] = useState<string[]>([]);
  const [checked, setChecked] = useState("");
  const [loading, setLoading] = useState(false);
  const [retry, setRetry] = useState(0);
  const [owner, setOwner] = useState("personal");
  const [project, setProject] = useState("");
  const [store, setStore] = useState("");
  const [search, setSearch] = useState("");
  const [day, setDay] = useState("");
  const [page, setPage] = useState(1);
  const [flow, setFlow] = useState<{
    total_income: number;
    total_expense: number;
    net: number;
  } | null>(null);
  const [flowError, setFlowError] = useState("");
  const today = date(new Date()),
    end = date(new Date(Date.now() + 30 * 86400000));
  useEffect(() => {
    if (!revision) return;
    const controller = new AbortController(),
      signal = controller.signal;
    const month = today.slice(0, 7) + "-01";
    const tomorrow = date(new Date(Date.now() + 86400000));
    api<any>("/reports/cashflow?from=" + month + "&to=" + tomorrow, { signal })
      .then((v) => {
        if (!signal.aborted) {
          setFlow(v);
          setFlowError("");
        }
      })
      .catch(() => {
        if (!signal.aborted) {
          setFlow(null);
          setFlowError("Monthly cash flow unavailable. Check exchange rates.");
        }
      });
    return () => controller.abort();
  }, [api, revision, retry, today]);
  useEffect(() => {
    const reload = () => setRetry((n) => n + 1);
    const timer = setInterval(() => {
      if (!document.hidden) reload();
    }, 300000);
    window.addEventListener("focus", reload);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", reload);
    };
  }, []);
  useEffect(() => {
    const c = new AbortController(),
      signal = c.signal;
    setEntries([]);
    setErrors([]);
    setChecked("");
    setLoading(true);
    (async () => {
      const v = await viewer(signal);
      const id = "finance:sources:" + JSON.stringify([scope, v.id]);
      const projects = v.projects;
      let selected: Selection[] = [];
      try {
        const saved = JSON.parse(window.localStorage.getItem(id) || "[]");
        selected = saved.filter(
          (s: Selection) =>
            projects.some((p) => p.id === s.project) &&
            Object.hasOwn(sources, s.app) &&
            ["personal", "business"].includes(s.owner),
        );
        selected = Array.from(
          new Map(selected.map((s) => [key(s), s])).values(),
        );
      } catch {}
      if (signal.aborted) return;
      setStore(id);
      setLinks(selected);
      setProjects(projects);
      const rows: Entry[] = [],
        failures: string[] = [];
      const queue = [...selected];
      async function worker() {
        while (queue.length && !signal.aborted) {
          const sel = queue.shift()!;
          try {
            const data = await readSource(sel, signal);
            for (const row of data) rows.push(row);
          } catch (e) {
            failures.push(
              (projects.find((p) => p.id === sel.project)?.name ||
                sel.project) +
                " · " +
                sources[sel.app] +
                " — " +
                (e as Error).message,
            );
          }
        }
      }
      await Promise.all([worker(), worker()]);
      if (!signal.aborted) {
        setEntries(rows);
        setErrors(failures);
        setChecked(new Date().toLocaleTimeString());
      }
    })()
      .catch(() => {
        if (!signal.aborted) {
          setProjects([]);
          setLinks([]);
          setStore("");
          setErrors(["Unable to verify project access."]);
        }
      })
      .finally(() => {
        if (!signal.aborted) setLoading(false);
      });
    return () => c.abort();
  }, [retry, scope]);
  function change(s: Selection, enabled: boolean) {
    const next = links.filter((l) => key(l) !== key(s));
    if (enabled) next.push(s);
    try {
      window.localStorage.setItem(store, JSON.stringify(next));
    } catch {
      setErrors(["Allow local preferences to save connections."]);
      return;
    }
    setEntries([]);
    setLinks(next);
    setProject("");
    setRetry((n) => n + 1);
  }
  const name = (id: string) => projects.find((p) => p.id === id)?.name || id;
  const filtered = useMemo(
    () =>
      entries.filter(
        (e) => (!project || e.project === project) && e.owner === owner,
      ),
    [entries, project, owner],
  );
  useEffect(() => setPicked([]), [owner, project, entries]);
  const payments = filtered.filter(
    (e) => e.kind === "payment" && picked.includes(e.key),
  );
  const totals = projection(filtered, base, today, end);
  const cash = accounts
    .filter((a) => !a.archived && a.kind === "cash" && a.currency === base)
    .reduce((sum, a) => sum + a.cash_balance, 0);
  const upcoming = tab === "upcoming";
  const activity = tab === "activity";
  const matches = filtered
    .filter((e) =>
      upcoming
        ? e.kind === "due" || e.kind === "estimate"
        : activity
          ? e.kind === "payment"
          : e.kind === "asset",
    )
    .filter((e) =>
      (e.label + " " + e.status + " " + e.reference + " " + e.currency)
        .toLowerCase()
        .includes(search.toLowerCase()),
    )
    .sort(
      (a, b) =>
        (a.date || "9999").localeCompare(b.date || "9999") *
        (activity ? -1 : 1),
    );
  const visible =
    upcoming && day
      ? matches.filter((e) => e.date?.slice(0, 10) === day)
      : matches;
  const otherCurrencies = filtered.some(
    (e) => e.kind === "due" && e.currency !== base,
  );
  const controls = (
    <div className="finance-tools text-sm">
      <select
        aria-label="Source ownership"
        className="input"
        value={owner}
        onChange={(e) => {
          setOwner(e.target.value);
          setProject("");
        }}
      >
        <option value="personal">Personal sources</option>
        <option value="business">Business sources</option>
      </select>
      <select
        aria-label="Source project"
        className="input"
        value={project}
        onChange={(e) => setProject(e.target.value)}
      >
        <option value="">All linked projects</option>
        {projects
          .filter((p) =>
            links.some((l) => l.owner === owner && l.project === p.id),
          )
          .map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
      </select>
      <button className={btn} onClick={() => setRetry((n) => n + 1)}>
        Refresh sources
      </button>
      <small>
        {loading ? "Checking access…" : checked && "Checked " + checked}
      </small>
    </div>
  );
  const notices = errors.map((e, i) => (
    <div key={i} role="alert" className="text-sm text-error">
      {e} Linked totals may be incomplete.
    </div>
  ));
  if (tab === "connections")
    return (
      <div className="space-y-3">
        <section className={card}>
          <h2 className="text-lg font-semibold">Project connections</h2>
          <p className="text-sm text-text-muted">
            Read selected sources with your current permissions. Only
            preferences are saved in this browser. Business records stay
            separate from personal cash and net worth.
          </p>
          <div className="my-3">{controls}</div>
          {notices}
          {projects.map((p) => (
            <details key={p.id} className="border-t border-border py-3">
              <summary className="cursor-pointer font-medium">
                {p.name} · {links.filter((l) => l.project === p.id).length}{" "}
                connected
              </summary>
              {(Object.keys(sources) as Source[]).map((app) => {
                const link = links.find(
                  (l) => l.app === app && l.project === p.id,
                );
                return (
                  <div
                    key={app}
                    className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm"
                  >
                    <label>
                      <input
                        disabled={loading}
                        type="checkbox"
                        checked={!!link}
                        onChange={(e) =>
                          change(
                            { app, project: p.id, owner: "business" },
                            e.target.checked,
                          )
                        }
                      />{" "}
                      {sources[app]}
                    </label>
                    {link && (
                      <>
                        <span>
                          {
                            entries.filter(
                              (e) => e.app === app && e.project === p.id,
                            ).length
                          }{" "}
                          records
                        </span>
                        <select
                          className="input"
                          disabled={loading}
                          aria-label={sources[app] + " ownership"}
                          value={link.owner}
                          onChange={(e) =>
                            change(
                              {
                                ...link,
                                owner: e.target.value as Selection["owner"],
                              },
                              true,
                            )
                          }
                        >
                          <option value="business">Business</option>
                          <option value="personal">Personal</option>
                        </select>
                      </>
                    )}
                  </div>
                );
              })}
            </details>
          ))}
        </section>
        {visible.length > 0 && (
          <section className={card}>
            <h3>Wallet balances · excluded from net worth</h3>
            {visible.map((e) => (
              <p key={e.key}>
                {name(e.project)} · {e.label}{" "}
                {e.amount != null && money(e.amount, e.currency)}
              </p>
            ))}
          </section>
        )}
      </div>
    );
  if (!["overview", "upcoming", "activity"].includes(tab)) return null;
  const metrics = (rows: [string, number | undefined][]) => (
    <div className="finance-metrics">
      {rows.map(([title, value]) => (
        <div key={title}>
          <span className="text-xs text-text-muted">{title}</span>
          <div className="text-lg">
            {value == null ? "—" : amount(value, base)}
          </div>
        </div>
      ))}
    </div>
  );
  return (
    <div className="mb-4 space-y-3">
      {tab === "overview" && (
        <section className={card}>
          <h3 className="mb-2 font-semibold">Personal ledger · this month</h3>
          {metrics([
            ["Cash accounts · " + base, cashReady ? cash : undefined],
            ["Income", flow?.total_income],
            ["Spending", flow?.total_expense],
            ["Net cash flow", flow?.net],
          ])}
          {flowError && <small role="alert">{flowError}</small>}
        </section>
      )}
      {activity && (
        <Ledger
          categories={categories}
          api={api}
          payments={payments}
          clear={() => setPicked([])}
          accounts={accounts}
          revision={revision}
          onChanged={onChanged}
        />
      )}
      <section className={card}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="font-semibold">
            {activity ? "Linked payments" : "Next 30 days · including overdue"}
          </h3>
          {controls}
        </div>
        {notices}
        {!links.some((l) => l.owner === owner) ? (
          <p className="mt-2 text-sm text-text-muted">
            Choose projects and ownership in Connections to see {owner} records
            here.
          </p>
        ) : (
          <>
            {!activity && (
              <>
                {metrics([
                  [
                    "Bills due",
                    loading || errors.length ? undefined : totals.outgoing,
                  ],
                  [
                    "Invoices expected",
                    loading || errors.length ? undefined : totals.incoming,
                  ],
                  [
                    owner === "personal"
                      ? "Projected cash · " + base
                      : "Expected change · " + base,
                    loading ||
                    errors.length ||
                    (!cashReady && owner === "personal")
                      ? undefined
                      : (owner === "personal" ? cash : 0) +
                        totals.incoming -
                        totals.outgoing,
                  ],
                ])}
                <p className="text-xs text-text-muted">
                  {totals.overdue} overdue · {base} only. Estimates, undated
                  items and wallet balances excluded.{" "}
                  {otherCurrencies && "Other currencies appear in Upcoming."}
                </p>
              </>
            )}
            {(upcoming || activity) && (
              <>
                {upcoming && (
                  <DueCalendar
                    entries={matches}
                    selected={day}
                    select={setDay}
                  />
                )}
                <input
                  className="input my-3"
                  aria-label="Search linked records"
                  placeholder="Search linked records"
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setPage(1);
                  }}
                />
                <p className="text-xs text-text-muted">
                  {activity
                    ? "Select payments below, then choose a ledger entry above to reconcile. Linking only classifies the existing cash movement."
                    : "Taxes and renewals are reminders. Their amounts may already appear in Bills or Billing."}
                </p>
                {!loading && !visible.length && <p>No matching records.</p>}
                {visible.slice(0, page * 50).map((e) => (
                  <div
                    key={e.key}
                    className="flex flex-wrap items-center justify-between gap-2 border-t border-border py-3 text-sm"
                  >
                    <div>
                      <div className="font-medium">
                        {activity && (
                          <input
                            aria-label={"Select " + e.label + " " + e.reference}
                            type="checkbox"
                            checked={picked.includes(e.key)}
                            onChange={(ev) =>
                              setPicked(
                                ev.target.checked
                                  ? [...picked, e.key]
                                  : picked.filter((k) => k !== e.key),
                              )
                            }
                          />
                        )}{" "}
                        {e.label} {e.reference}
                      </div>
                      <a
                        className="text-xs text-accent"
                        href={
                          "/apps/" +
                          e.app +
                          "/page?project_id=" +
                          encodeURIComponent(e.project)
                        }
                      >
                        {name(e.project)} · {sources[e.app]}
                      </a>
                    </div>
                    <div className="text-right">
                      {e.amount != null && amount(e.amount, e.currency)}
                      <div className="text-xs">
                        {e.date?.slice(0, 10) || "Undated"} ·{" "}
                        {upcoming && e.date && e.date.slice(0, 10) < today
                          ? "Overdue · "
                          : ""}
                        {e.status}
                      </div>
                    </div>
                  </div>
                ))}
                {visible.length > page * 50 && (
                  <button className={btn} onClick={() => setPage(page + 1)}>
                    Show more
                  </button>
                )}
              </>
            )}
          </>
        )}
      </section>
    </div>
  );
}
function Ledger({
  categories,
  payments,
  clear,
  api,
  accounts,
  revision,
  onChanged,
}: {
  categories: { id: number; name: string }[];
  payments: Entry[];
  clear: () => void;
  api: FinanceAPI;
  accounts: Account[];
  revision: number;
  onChanged: () => void;
}) {
  const [rows, setRows] = useState<Tx[]>([]);
  const [text, setText] = useState("");
  const [account, setAccount] = useState("");
  const [kind, setKind] = useState("");
  const [category, setCategory] = useState("");
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [cursor, setCursor] = useState<Tx | null>(null);
  const [more, setMore] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState<Tx | null>(null);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    setCursor(null);
    setRows([]);
    setMore(false);
  }, [account, kind, text, from, to, category, revision, refresh]);
  useEffect(() => {
    const c = new AbortController();
    const query = new URLSearchParams({
      limit: "101",
      payee: text,
      kind,
      account_id: account,
      category_id: category,
      to: to ? date(new Date(Date.parse(to) + 86400000)) : "",
      from,
    });
    if (cursor) {
      query.set("before", cursor.posted_at);
      query.set("before_id", String(cursor.id));
    }
    setBusy(true);
    const timer = setTimeout(
      () =>
        api<{ transactions: Tx[] }>("/txns?" + query, { signal: c.signal })
          .then(({ transactions }) => {
            if (c.signal.aborted) return;
            setRows((old) => [
              ...(cursor ? old : []),
              ...transactions.slice(0, 100),
            ]);
            setMore(transactions.length > 100);
            setError("");
          })
          .catch(() => {
            if (!c.signal.aborted) setError("Cannot load activity.");
          })
          .finally(() => {
            if (!c.signal.aborted) setBusy(false);
          }),
      180,
    );
    return () => {
      clearTimeout(timer);
      c.abort();
    };
  }, [cursor, account, kind, text, from, to, category, api, revision, refresh]);
  const [feeText, setFeeText] = useState("");
  useEffect(() => {
    setFeeText("");
  }, [payments.map((e) => e.key).join("|")]);
  const items = payments.map((e) => ({
    key: e.key,
    currency: e.currency,
    kind: e.app === "bills" ? "expense" : "income",
    amount: e.amount!,
  }));
  const gross = items.reduce((a, b) => a + b.amount, 0);
  const feeAllowed = items[0]?.kind === "income" && gross > 0;
  let fee = 0;
  try {
    if (feeAllowed && feeText) fee = parseMoneyDecimal(feeText);
  } catch {
    fee = -1;
  }
  const valid =
    items.length > 0 &&
    items.length <= 100 &&
    items.every(
      (i) => i.kind === items[0].kind && i.currency === items[0].currency,
    ) &&
    fee >= 0 &&
    Number.isSafeInteger(gross) &&
    (!fee || fee < gross);
  async function settle(t: Tx, undo = false) {
    setBusy(true);
    try {
      await api("/txns/settlement", {
        method: "POST",
        body: JSON.stringify(
          undo ? { id: t.id, undo: true } : { id: t.id, fee, items },
        ),
      });
      clear();
      setFeeText("");
      setSelected(null);
      setRefresh((n) => n + 1);
      onChanged();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  async function match(t: Tx, undo = false) {
    setBusy(true);
    try {
      await api("/txns/match", {
        method: "POST",
        body: JSON.stringify({ id: t.id, other: selected?.id, undo }),
      });
      setSelected(null);
      setRefresh((n) => n + 1);
      onChanged();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  const name = (id: number) =>
    accounts.find((a) => a.id === id)?.name || "Account #" + id;
  return (
    <section className={card}>
      <h2 className="text-lg font-semibold">Ledger activity</h2>
      <div className="finance-tools my-3 text-sm">
        <input
          className="input"
          placeholder="Payee or memo"
          aria-label="Payee or memo"
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <select
          aria-label="Account"
          className="input"
          value={account}
          onChange={(e) => setAccount(e.target.value)}
        >
          <option value="">All accounts</option>
          {accounts.map((a) => (
            <option value={a.id} key={a.id}>
              {a.name}
            </option>
          ))}
        </select>
        <select
          aria-label="Transaction type"
          className="input"
          value={kind}
          onChange={(e) => setKind(e.target.value)}
        >
          <option value="">All types</option>
          {[
            "income",
            "expense",
            "transfer",
            "buy",
            "sell",
            "dividend",
            "deposit",
            "withdraw",
            "tax",
            "fee",
            "interest",
            "valuation",
          ].map((k) => (
            <option key={k}>{k}</option>
          ))}
        </select>
        <select
          aria-label="Category"
          className="input"
          value={category}
          onChange={(e) => setCategory(e.target.value)}
        >
          <option value="">All categories</option>
          {categories.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
        <label>
          From{" "}
          <input
            className="input"
            type="date"
            value={from}
            onChange={(e) => setFrom(e.target.value)}
          />
        </label>
        <label>
          Through{" "}
          <input
            type="date"
            className="input"
            value={to}
            onChange={(e) => setTo(e.target.value)}
          />
        </label>
      </div>
      {!!items.length && (
        <section className={card}>
          <strong>{items.length} payments selected</strong>{" "}
          <button className={btn} onClick={clear}>
            Clear
          </button>
          {feeAllowed && (
            <label>
              {" "}
              Processing fee{" "}
              <input
                className="input"
                inputMode="decimal"
                placeholder="0.00"
                value={feeText}
                onChange={(e) => setFeeText(e.target.value)}
              />
            </label>
          )}
          {valid ? (
            <p>
              Match {money(gross - fee, items[0].currency)} in the ledger below.
              The original amount is preserved.
            </p>
          ) : (
            <p role="alert">
              Choose up to 100 payments of one type and currency with a valid
              fee.
            </p>
          )}
        </section>
      )}
      {selected && (
        <p role="status">
          Match {money(selected.amount, selected.currency)} from{" "}
          {name(selected.account_id)} on {selected.posted_at.slice(0, 10)} with
          its opposite entry.{" "}
          <button className={btn} onClick={() => setSelected(null)}>
            Cancel
          </button>
        </p>
      )}
      {error && (
        <p role="alert">
          {error}{" "}
          <button onClick={() => setRefresh((n) => n + 1)}>Retry</button>
        </p>
      )}
      {!rows.length && !busy && !error && <p>No matching transactions.</p>}
      {rows.map((t) => (
        <div
          key={t.id}
          className="flex flex-wrap items-center justify-between gap-2 border-t border-border py-3 text-sm"
        >
          <div>
            <div className="font-medium">{t.payee || t.memo || t.kind}</div>
            <span className="text-xs text-text-muted">
              {t.posted_at.slice(0, 10)} · {name(t.account_id)} · {t.kind}{" "}
              {t.external_id?.includes(":balance-reconcile:")
                ? "· balance adjustment"
                : ""}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            {t.settlement_kind ? (
              <>
                <small>
                  Matched · {t.settlement_kind}
                  {t.processor_fee
                    ? " · fee " + money(t.processor_fee, t.currency)
                    : ""}
                </small>
                <button
                  className={btn}
                  disabled={busy}
                  onClick={() => settle(t, true)}
                >
                  Unlink payment
                </button>
              </>
            ) : items.length ? (
              valid &&
              items[0].currency === t.currency &&
              gross - fee === t.amount &&
              ["income", "expense", "deposit", "withdraw"].includes(t.kind) &&
              !t.external_id?.includes(":balance-reconcile:") && (
                <button
                  className={btn}
                  disabled={busy}
                  onClick={() => settle(t)}
                >
                  Confirm match
                </button>
              )
            ) : t.transfer_id?.startsWith("matched:") ? (
              <button
                className={btn}
                disabled={busy}
                onClick={() => match(t, true)}
              >
                Unlink transfer
              </button>
            ) : (
              t.external_id?.includes(":bank:") &&
              ["income", "expense"].includes(t.kind) &&
              (!selected ||
                (selected.account_id !== t.account_id &&
                  selected.amount === -t.amount &&
                  selected.currency === t.currency)) && (
                <button
                  className={btn}
                  disabled={busy}
                  onClick={() => (selected ? match(t) : setSelected(t))}
                >
                  {selected ? "Confirm transfer" : "Match transfer"}
                </button>
              )
            )}
            {amount(t.amount, t.currency)}
          </div>
        </div>
      ))}
      {busy ? (
        <p role="status">Loading…</p>
      ) : (
        more && (
          <button className={btn} onClick={() => setCursor(rows.at(-1)!)}>
            Load older activity
          </button>
        )
      )}
    </section>
  );
}

function DueCalendar({
  entries,
  selected,
  select,
}: {
  entries: Entry[];
  selected: string;
  select: (d: string) => void;
}) {
  const [month, setMonth] = useState(() =>
    new Date().toISOString().slice(0, 7),
  );
  const first = new Date(month + "-01T00:00:00Z");
  const shift = (n: number) => {
    const d = new Date(first);
    d.setUTCMonth(d.getUTCMonth() + n);
    setMonth(date(d).slice(0, 7));
    select("");
  };
  const last = new Date(first);
  last.setUTCMonth(last.getUTCMonth() + 1, 0);
  const counts = new Map<string, number>();
  for (const e of entries) {
    if (e.date?.startsWith(month)) {
      const d = e.date.slice(0, 10);
      counts.set(d, (counts.get(d) ?? 0) + 1);
    }
  }
  return (
    <div className="mt-4">
      <div className="finance-tools">
        <button
          className={btn}
          aria-label="Previous month"
          onClick={() => shift(-1)}
        >
          ‹
        </button>
        <strong>
          {first.toLocaleDateString(undefined, {
            month: "long",
            year: "numeric",
            timeZone: "UTC",
          })}
        </strong>
        <button
          className={btn}
          aria-label="Next month"
          onClick={() => shift(1)}
        >
          ›
        </button>
        <button className={btn} onClick={() => select("")}>
          All dates
        </button>
      </div>
      <div className="finance-calendar">
        {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map((d) => (
          <span key={d}>{d}</span>
        ))}
        {Array.from({ length: last.getUTCDate() }, (_, i) => {
          const d = month + "-" + String(i + 1).padStart(2, "0");
          const count = counts.get(d) ?? 0;
          return (
            <button
              key={d}
              disabled={!count}
              aria-pressed={selected === d}
              aria-label={d + " · " + count + " items"}
              className={
                count ? "font-semibold text-accent" : "text-text-muted"
              }
              style={{
                gridColumnStart: i
                  ? undefined
                  : ((first.getUTCDay() + 6) % 7) + 1,
              }}
              onClick={() => select(selected === d ? "" : d)}
            >
              {i + 1}
              {count > 0 && <small> · {count}</small>}
            </button>
          );
        })}
      </div>
    </div>
  );
}
