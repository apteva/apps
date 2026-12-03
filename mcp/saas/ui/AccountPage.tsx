import { useEffect, useMemo, useState } from "react";
import { AddonsCard, KeysCard, MetadataCard, WalletCard } from "./AccountManage";
import { planIndex } from "./AccountsTab";
import { ActivityList } from "./ActivityTab";
import type { Nav } from "./SaaSPanel";
import { compactNumber, errorText, fmtAgo, fmtDate, fmtMicros, fmtMoney, fmtPrice, newIdempotencyKey, statusLabel, useApi, useLoad } from "./lib";
import type { Account, ActivityItem, Charge, IncludedRow, Plan, ProductSummary, UsageTotal } from "./lib";
import { Badge, Button, CONTROL, Card, Dialog, Empty, Field, Meter, Mono, Notice, Rows, grid } from "./parts";

export function AccountPage({ accountId, products, back, go, onChanged }: {
  accountId: string;
  products: ProductSummary[];
  back: () => void;
  go: (n: Nav) => void;
  onChanged: () => void;
}) {
  const api = useApi();
  const account = useLoad(async () => (await api.call<{ account: Account }>("saas_account_get", { account_id: accountId })).account, [api, accountId]);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [dialog, setDialog] = useState<"" | "cancel" | "plan">("");
  const [version, setVersion] = useState(0);
  const a = account.data;
  const plans = useMemo(() => planIndex(products), [products]);
  const current = a ? plans.get(a.plan_key) : undefined;

  const refresh = async () => {
    await account.reload();
    setVersion((v) => v + 1);
    onChanged();
  };

  const act = async (label: string, tool: string, args: Record<string, unknown> = {}) => {
    if (!a) return;
    setBusy(label);
    setError("");
    setMessage("");
    try {
      await api.call(tool, { account_id: a.id, ...args });
      setMessage(`${label}: done`);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };

  if (account.error && !a) {
    return <div className="p-5 space-y-3"><Button kind="ghost" onClick={back}>← Accounts</Button><Notice kind="error">{account.error}</Notice></div>;
  }
  if (!a) return <div className="p-5"><Empty>Loading account...</Empty></div>;

  const meta = (a.metadata || {}) as Record<string, any>;
  const notices = lifecycleNotices(a, meta);
  const canResume = ["suspended", "past_due", "cancelled"].includes(a.status);

  return (
    <div className="p-5 space-y-4">
      <div>
        <Button kind="ghost" onClick={back}>← Accounts</Button>
      </div>
      <header className="flex flex-wrap items-start gap-4">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <h2 className="text-lg font-semibold font-mono truncate">{a.slug}</h2>
            <Badge status={a.status} />
          </div>
          <div className="text-sm text-text-dim truncate">{a.customer?.name ? `${a.customer.name} · ` : ""}{a.owner_email}</div>
          <div className="text-xs text-text-dim mt-1">
            <button type="button" className="hover:text-text" onClick={() => current && go({ tab: "products", productId: current.product.product_id })}>
              {current?.product.name || "Unknown product"}
            </button>
            {" / "}{current?.plan.name || a.plan_key}
            {current?.plan.price ? ` · ${fmtPrice(current.plan.price)}` : ""}
            {` · created ${fmtDate(a.created_at)}`}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button busy={busy === "Sync usage"} onClick={() => act("Sync usage", "saas_usage_sync")}>Sync usage</Button>
          {a.subscription_id && a.status === "active" && <Button onClick={() => setDialog("plan")}>Change plan</Button>}
          {(a.status === "active" || a.status === "past_due") && (
            <Button busy={busy === "Suspend"} onClick={() => act("Suspend", "saas_account_suspend")}>Suspend</Button>
          )}
          {canResume && (
            <Button busy={busy === "Resume"} onClick={() => act(a.status === "cancelled" ? "Reactivate" : "Resume", "saas_account_resume")}>
              {a.status === "cancelled" ? "Reactivate" : "Resume"}
            </Button>
          )}
          {a.status !== "cancelled" && <Button kind="danger" onClick={() => setDialog("cancel")}>Cancel account</Button>}
        </div>
      </header>

      {error && <Notice kind="error">{error}</Notice>}
      {message && <Notice>{message}</Notice>}
      {a.last_error && <Notice kind="error">Last error: {a.last_error}</Notice>}
      {notices.map((n) => <Notice key={n.text} kind={n.kind}>{n.text}</Notice>)}

      <div style={grid("minmax(0, 2fr) minmax(300px, 1fr)", 16)}>
        <div className="space-y-4 min-w-0">
          <UsageCard account={a} version={version} />
          <AddonsCard account={a} version={version} onChanged={refresh} />
          <ChargesCard accountId={a.id} version={version} />
          <HistoryCard accountId={a.id} version={version} onChanged={refresh} />
        </div>
        <div className="space-y-4 min-w-0">
          <Card title="Details">
            <Rows rows={[
              ["Account id", <Mono>{a.id}</Mono>],
              ["Customer", a.customer ? `#${a.customer_id}${a.customer.name ? ` ${a.customer.name}` : ""}` : `#${a.customer_id}`],
              ["Owner login", a.auth_user_id ? `user #${a.auth_user_id}` : "none"],
              ["Auth org", a.auth_org_id ? `#${a.auth_org_id}` : ""],
              ["Subscription", a.subscription_id ? `#${a.subscription_id}` : "none"],
              ["CRM contact", a.customer?.crm_contact_id ? `#${a.customer.crm_contact_id}` : ""],
              ["Paid invoices", String(a.billing?.paid_invoice_count ?? 0)],
              ["Last paid", a.billing?.last_paid_at ? fmtDate(a.billing.last_paid_at) : "never"],
              ["Total paid", a.billing?.net_paid_by_currency && Object.keys(a.billing.net_paid_by_currency).length
                ? Object.entries(a.billing.net_paid_by_currency).map(([c, v]) => fmtMoney(v, c)).join(" + ") : ""],
              ["Usage synced", a.last_usage_sync_at ? fmtAgo(a.last_usage_sync_at) : "never"],
              ["Updated", fmtAgo(a.updated_at)],
            ]} />
          </Card>
          <WalletCard account={a} onChanged={refresh} />
          <KeysCard account={a} version={version} />
          <MetadataCard account={a} onChanged={refresh} />
          <AccessCard account={a} />
        </div>
      </div>

      {dialog === "cancel" && <CancelDialog account={a} onClose={() => setDialog("")} onDone={async () => { setDialog(""); await refresh(); }} />}
      {dialog === "plan" && current && (
        <ChangePlanDialog account={a} products={products} productId={current.product.product_id}
          onClose={() => setDialog("")} onDone={async () => { await refresh(); }} />
      )}
    </div>
  );
}

function lifecycleNotices(a: Account, meta: Record<string, any>): Array<{ kind: "info" | "warn" | "error"; text: string }> {
  const out: Array<{ kind: "info" | "warn" | "error"; text: string }> = [];
  if (meta.trial_ends_at && a.status === "trialing") out.push({ kind: "info", text: `Trial ends ${fmtDate(meta.trial_ends_at)}.` });
  if (meta.payment_method_missing) out.push({ kind: "warn", text: "No payment method on file." });
  if (meta.past_due_since) out.push({ kind: "warn", text: `Past due since ${fmtDate(meta.past_due_since)}${meta.unpaid_grace_until ? `; access is cut ${fmtDate(meta.unpaid_grace_until)}` : ""}.` });
  if (meta.cancel_at_period_end || meta.cancel_scheduled) out.push({ kind: "warn", text: "Cancels at the end of the paid period." });
  if (meta.cancel_grace_until && a.status === "cancelled") out.push({ kind: "info", text: `Cancelled; data kept and can be reactivated until ${fmtDate(meta.cancel_grace_until)}.` });
  const sub = meta.subscription_cancel;
  if (sub && typeof sub === "object" && sub.status && sub.status !== "done") {
    out.push({ kind: "error", text: `Subscription cancel ${sub.status}${sub.last_error ? `: ${sub.last_error}` : ""}.` });
  }
  return out;
}

function UsageCard({ account, version }: { account: Account; version: number }) {
  const api = useApi();
  const data = useLoad(async () => {
    const [included, live] = await Promise.all([
      api.call<{ included: IncludedRow[]; paid?: { available: number; held: number; unit: string } }>("saas_account_included_usage", { account_id: account.id })
        .catch(() => ({ included: [] as IncludedRow[] })),
      api.getJSON<{ usage: UsageTotal[] | null }>("/usage", { account_id: account.id }).catch(() => ({ usage: [] as UsageTotal[] })),
    ]);
    return { included: included.included || [], live: live.usage || [] };
  }, [api, account.id, version]);
  const included = data.data?.included || [];
  const live = data.data?.live || [];
  return (
    <Card title="Usage" padded={false}>
      {data.loading && !data.data ? <Empty>Loading...</Empty> : included.length + live.length === 0 ? <Empty>No usage recorded on this plan.</Empty> : (
        <div className="divide-y divide-border">
          {included.map((r) => (
            <div key={`${r.source_app}/${r.meter}`} className="px-4 py-2.5 space-y-1.5">
              <div className="flex items-center gap-2 text-sm">
                <span className="truncate flex-1">{r.meter}<span className="text-text-dim"> · {r.source_app}</span></span>
                <span className="tabular-nums text-xs">{compactNumber(r.used)} of {compactNumber(r.included)} {r.unit}</span>
              </div>
              <Meter used={r.used} total={r.included} />
              <div className="text-xs text-text-dim">{compactNumber(r.remaining)} left{r.resets_at ? `, resets ${fmtDate(r.resets_at)}` : ""}</div>
            </div>
          ))}
          {live.map((u) => (
            <div key={u.feature_key} className="px-4 py-2.5 space-y-1.5">
              <div className="flex items-center gap-2 text-sm">
                <Mono>{u.feature_key}</Mono>
                <span className="ml-auto tabular-nums text-xs">{compactNumber(u.quantity)}{u.limit_value ? ` of ${compactNumber(u.limit_value)}` : ""}</span>
                {u.over_limit && <Badge status="failed" label="over limit" />}
              </div>
              {u.limit_value ? <Meter used={u.quantity} total={u.limit_value} /> : null}
            </div>
          ))}
        </div>
      )}
    </Card>
  );
}

function ChargesCard({ accountId, version }: { accountId: string; version: number }) {
  const api = useApi();
  const data = useLoad(() => api.call<{ charges: Charge[] }>("saas_account_charges_list", { account_id: accountId, limit: 20 }), [api, accountId, version]);
  const rows = data.data?.charges || [];
  return (
    <Card title="Charges" padded={false}>
      {data.error ? <div className="p-4"><Notice kind="error">{data.error}</Notice></div>
        : data.loading && !data.data ? <Empty>Loading...</Empty>
          : rows.length === 0 ? <Empty>Nothing charged yet.</Empty> : (
            <ul className="divide-y divide-border">
              {rows.map((c, i) => (
                <li key={`${c.at}-${i}`} style={grid("90px minmax(0, 1fr) auto auto", 12)} className="px-4 py-2 items-center text-sm">
                  <span className="text-xs text-text-dim">{fmtDate(c.at)}</span>
                  <span className="truncate">{c.description}</span>
                  <Badge label={c.kind} />
                  <span className="tabular-nums text-right">
                    {c.receipt_url
                      ? <a href={c.receipt_url} target="_blank" rel="noreferrer" className="hover:text-accent">{fmtMicros(c.amount_micros, c.currency)}</a>
                      : fmtMicros(c.amount_micros, c.currency)}
                  </span>
                </li>
              ))}
            </ul>
          )}
    </Card>
  );
}

const RERUN_EVENTS = ["account_active", "account_suspended", "account_resumed", "account_cancelled", "plan_changed"];

function HistoryCard({ accountId, version, onChanged }: { accountId: string; version: number; onChanged: () => Promise<void> }) {
  const api = useApi();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const data = useLoad(() => api.call<{ items: ActivityItem[] }>("saas_activity_list", { account_id: accountId, limit: 30 }), [api, accountId, version]);
  const failed = useMemo(() => {
    const out = new Set<string>();
    for (const item of data.data?.items || []) if (item.kind === "fulfillment" && item.status === "failed") out.add(item.type);
    return Array.from(out).filter((e) => RERUN_EVENTS.includes(e) || e.startsWith("account_") || e.startsWith("addon_"));
  }, [data.data]);
  const rerun = async (event: string) => {
    setBusy(event);
    setError("");
    try {
      await api.call("saas_fulfillment_run", { account_id: accountId, event });
      await onChanged();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return (
    <Card title="History" padded={false} actions={failed.map((e) => (
      <Button key={e} busy={busy === e} onClick={() => rerun(e)} title={`Run the ${statusLabel(e)} actions again`}>Retry {statusLabel(e)}</Button>
    ))}>
      {error && <div className="p-3"><Notice kind="error">{error}</Notice></div>}
      <ActivityList items={data.data?.items || []} loading={data.loading && !data.data} showAccount={false} />
    </Card>
  );
}

function AccessCard({ account }: { account: Account }) {
  const api = useApi();
  const [open, setOpen] = useState(false);
  const [feature, setFeature] = useState("");
  const [result, setResult] = useState<{ allowed: boolean; status: string; over_limit: boolean } | null>(null);
  const [error, setError] = useState("");
  const plan = useLoad(async () => open
    ? (await api.call<{ plan: Plan }>("saas_plan_get", { plan_key: account.plan_key })).plan
    : null, [api, account.plan_key, open]);
  const features = Array.from(new Set([...(plan.data?.features || []).map((f) => f.feature_key), ...(plan.data?.limits || []).map((l) => l.feature_key)])).sort();
  useEffect(() => { if (!feature && features[0]) setFeature(features[0]); }, [feature, features]);
  const check = async () => {
    setError("");
    try { setResult(await api.call("saas_access_check", { account_id: account.id, feature_key: feature })); } catch (e) { setError(errorText(e)); }
  };
  return (
    <Card title="Access check" actions={<Button kind="ghost" onClick={() => setOpen(!open)}>{open ? "Hide" : "Show"}</Button>}>
      {!open ? <p className="text-xs text-text-dim">Test whether this account may use a feature right now.</p> : (
        <div className="space-y-2">
          <div className="flex items-end gap-2">
            <div className="flex-1 min-w-0">
              <Field label="Feature">
                {features.length ? (
                  <select value={feature} onChange={(e) => { setFeature(e.target.value); setResult(null); }} className={CONTROL}>
                    {features.map((f) => <option key={f} value={f}>{f}</option>)}
                  </select>
                ) : <input value={feature} onChange={(e) => setFeature(e.target.value)} className={`${CONTROL} font-mono`} placeholder="feature:key" />}
              </Field>
            </div>
            <Button disabled={!feature} onClick={check}>Check</Button>
          </div>
          {result && <div className="flex items-center gap-2 text-xs"><Badge status={result.allowed ? "allowed" : "denied"} /> account {statusLabel(result.status)}{result.over_limit ? ", over limit" : ""}</div>}
          {error && <Notice kind="error">{error}</Notice>}
        </div>
      )}
    </Card>
  );
}

function CancelDialog({ account, onClose, onDone }: { account: Account; onClose: () => void; onDone: () => Promise<void> }) {
  const api = useApi();
  const [immediate, setImmediate] = useState(false);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      await api.call("saas_account_cancel", { account_id: account.id, immediate, reason: reason.trim(), actor: "panel" });
      await onDone();
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };
  return (
    <Dialog title={`Cancel ${account.slug}`} onClose={onClose} footer={<>
      <Button onClick={onClose}>Keep account</Button>
      <Button kind="danger" busy={busy} onClick={submit}>{immediate ? "Cancel now" : "Cancel at period end"}</Button>
    </>}>
      <label className="flex items-start gap-2 text-sm">
        <input type="radio" checked={!immediate} onChange={() => setImmediate(false)} className="mt-1" />
        <span><span className="block">At the end of the paid period</span><span className="text-xs text-text-dim">Keeps access until then, when the plan allows it. Otherwise this cancels now.</span></span>
      </label>
      <label className="flex items-start gap-2 text-sm">
        <input type="radio" checked={immediate} onChange={() => setImmediate(true)} className="mt-1" />
        <span><span className="block">Now</span><span className="text-xs text-text-dim">Cuts access and cancels the subscription immediately. Cancel actions run.</span></span>
      </label>
      <Field label="Reason (optional)">
        <input value={reason} onChange={(e) => setReason(e.target.value)} className={CONTROL} />
      </Field>
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

interface PlanChangeResponse {
  plan_change: { id: string; status: string; change_kind: string; target_plan_key: string; proration?: { currency?: string; charge_cents?: number; credit_cents?: number }; last_error?: string };
  status: string;
  url?: string;
}

interface AddonPreview {
  carried?: string[];
  cancelled_at_period_end?: string[];
  now_included?: string[];
  no_longer_included?: string[];
}

function ChangePlanDialog({ account, products, productId, onClose, onDone }: {
  account: Account;
  products: ProductSummary[];
  productId: number;
  onClose: () => void;
  onDone: () => Promise<void>;
}) {
  const api = useApi();
  const options = (products.find((p) => p.product_id === productId)?.plans || []).filter((p) => p.key !== account.plan_key);
  const [form, setForm] = useState({ target: options[0]?.key || "", effective: "immediate", proration: "prorate", discount: "preserve" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<PlanChangeResponse | null>(null);
  const preview = useLoad(async () => form.target
    ? api.call<AddonPreview>("saas_plan_change_addons", { account_id: account.id, plan_key: form.target }).catch(() => null)
    : null, [api, account.id, form.target]);

  useEffect(() => {
    const id = result?.plan_change.id;
    if (!id || !["pending", "scheduled", "awaiting_payment", "applying"].includes(result.status)) return;
    const t = window.setInterval(async () => {
      try {
        const next = await api.call<PlanChangeResponse>("saas_plan_change_get", { change_id: id });
        setResult(next);
        if (next.status === "applied") await onDone();
      } catch { /* keep polling */ }
    }, 3000);
    return () => window.clearInterval(t);
  }, [api, result?.plan_change.id, result?.status, onDone]);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const out = await api.call<PlanChangeResponse>("saas_account_change_plan", {
        account_id: account.id, target_plan_key: form.target, effective_at: form.effective,
        proration_policy: form.effective === "next_cycle" ? "none" : form.proration, discount_policy: form.discount,
        idempotency_key: newIdempotencyKey(`plan:${account.id}:${form.target}`),
      });
      setResult(out);
      if (out.status === "applied") await onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const p = preview.data;
  const addonLines: Array<[string, string[] | undefined]> = [
    ["Stay", p?.carried], ["Cancelled at period end", p?.cancelled_at_period_end],
    ["Now included", p?.now_included], ["No longer included", p?.no_longer_included],
  ];
  return (
    <Dialog title={`Change plan of ${account.slug}`} onClose={onClose} footer={result ? (
      <>
        {result.url && <Button onClick={() => window.open(result.url, "_blank", "noopener,noreferrer")}>Open payment page</Button>}
        <Button onClick={onClose}>Close</Button>
      </>
    ) : (
      <>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} disabled={!form.target} onClick={submit}>Change plan</Button>
      </>
    )}>
      {result ? (
        <div className="space-y-2 text-sm">
          <div className="flex items-center gap-2"><Badge status={result.status} /><span>{result.plan_change.change_kind} to {result.plan_change.target_plan_key}</span></div>
          {result.plan_change.proration?.charge_cents ? <div className="text-xs">Charge: {fmtMoney(result.plan_change.proration.charge_cents, result.plan_change.proration.currency)}</div> : null}
          {result.plan_change.proration?.credit_cents ? <div className="text-xs">Credit: {fmtMoney(result.plan_change.proration.credit_cents, result.plan_change.proration.currency)}</div> : null}
          {result.plan_change.last_error && <Notice kind="error">{result.plan_change.last_error}</Notice>}
        </div>
      ) : options.length === 0 ? <Notice>This product has no other plan.</Notice> : (
        <>
          <Field label="New plan">
            <select value={form.target} onChange={(e) => setForm({ ...form, target: e.target.value })} className={CONTROL}>
              {options.map((o) => <option key={o.key} value={o.key}>{o.name}{o.price ? ` · ${fmtPrice(o.price)}` : ""}</option>)}
            </select>
          </Field>
          <div style={grid("1fr 1fr 1fr")}>
            <Field label="When">
              <select value={form.effective} onChange={(e) => setForm({ ...form, effective: e.target.value })} className={CONTROL}>
                <option value="immediate">Now</option>
                <option value="next_cycle">Next renewal</option>
              </select>
            </Field>
            <Field label="Proration">
              <select value={form.effective === "next_cycle" ? "none" : form.proration} disabled={form.effective === "next_cycle"}
                onChange={(e) => setForm({ ...form, proration: e.target.value })} className={CONTROL}>
                <option value="prorate">Prorate</option>
                <option value="charge_full">Charge full</option>
                <option value="none">None</option>
              </select>
            </Field>
            <Field label="Discount">
              <select value={form.discount} onChange={(e) => setForm({ ...form, discount: e.target.value })} className={CONTROL}>
                <option value="preserve">Keep</option>
                <option value="drop">Remove</option>
              </select>
            </Field>
          </div>
          {p && addonLines.some(([, v]) => v?.length) && (
            <div className="text-xs space-y-1">
              <div className="text-text-dim">Add-ons</div>
              {addonLines.filter(([, v]) => v?.length).map(([k, v]) => <div key={k}>{k}: <span className="font-mono">{v!.join(", ")}</span></div>)}
            </div>
          )}
          {error && <Notice kind="error">{error}</Notice>}
        </>
      )}
    </Dialog>
  );
}
