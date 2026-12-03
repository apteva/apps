import { useEffect, useMemo, useState } from "react";
import { AccountPage as AccountDetail } from "./AccountPage";
import type { Nav } from "./SaaSPanel";
import { errorText, fmtAgo, fmtDate, fmtMicros, fmtMoney, fmtPrice, newIdempotencyKey, STATUS_ORDER, statusLabel, useApi, useLoad } from "./lib";
import type { AccountPage, PlanSummary, ProductSummary } from "./lib";
import { Badge, Button, CONTROL, Card, Dialog, Empty, Field, Notice, grid } from "./parts";

const PAGE = 50;
const COLUMNS = "minmax(200px, 2fr) minmax(160px, 1.5fr) 120px 110px 110px 100px";

export function planIndex(products: ProductSummary[]) {
  const out = new Map<string, { plan: PlanSummary; product: ProductSummary }>();
  for (const product of products) for (const plan of product.plans) out.set(plan.key, { plan, product });
  return out;
}

export function AccountsTab({ products, nav, go, onChanged }: {
  products: ProductSummary[];
  nav: Nav;
  go: (n: Nav) => void;
  onChanged: () => void;
}) {
  const [creating, setCreating] = useState(Boolean(nav.creating));
  useEffect(() => { if (nav.creating) setCreating(true); }, [nav.creating]);

  return (
    <>
      {nav.accountId
        ? <AccountDetail accountId={nav.accountId} products={products} back={() => go({ tab: "accounts", accountFilter: nav.accountFilter })} go={go} onChanged={onChanged} />
        : <AccountTable products={products} nav={nav} go={go} />}
      {creating && (
        <NewAccountDialog
          products={products}
          onClose={() => setCreating(false)}
          onOpen={(id) => { setCreating(false); onChanged(); go({ tab: "accounts", accountId: id }); }}
        />
      )}
    </>
  );
}

function AccountTable({ products, nav, go }: { products: ProductSummary[]; nav: Nav; go: (n: Nav) => void }) {
  const api = useApi();
  const [status, setStatus] = useState(nav.accountFilter?.status || "");
  const [productId, setProductId] = useState(nav.accountFilter?.productId !== undefined ? String(nav.accountFilter.productId) : "");
  const [search, setSearch] = useState("");
  const [q, setQ] = useState("");
  const [offset, setOffset] = useState(0);
  useEffect(() => {
    const t = window.setTimeout(() => { setQ(search.trim()); setOffset(0); }, 300);
    return () => window.clearTimeout(t);
  }, [search]);
  const plans = useMemo(() => planIndex(products), [products]);

  const page = useLoad(() => api.getJSON<AccountPage>("/accounts", {
    limit: String(PAGE), offset: String(offset), status, q,
    ...(productId !== "" ? { catalog_product_id: productId } : {}),
  }), [api, status, productId, q, offset]);
  const rows = page.data?.accounts || [];
  const total = page.data?.total || 0;
  const filter = { status: status || undefined, productId: productId !== "" ? Number(productId) : undefined };

  return (
    <div className="p-5 space-y-3">
      <div className="flex flex-wrap items-end gap-2">
        <div style={{ width: 280 }}>
          <input aria-label="Search accounts" value={search} onChange={(e) => setSearch(e.target.value)}
            className={CONTROL} placeholder="Search slug, email or account id" />
        </div>
        <div style={{ width: 200 }}>
          <select aria-label="Filter accounts by product" value={productId}
            onChange={(e) => { setProductId(e.target.value); setOffset(0); }} className={CONTROL}>
            <option value="">All products</option>
            {products.map((p) => <option key={p.product_id} value={String(p.product_id)}>{p.name || `Product #${p.product_id}`}</option>)}
          </select>
        </div>
        <div style={{ width: 170 }}>
          <select aria-label="Filter accounts by status" value={status}
            onChange={(e) => { setStatus(e.target.value); setOffset(0); }} className={CONTROL}>
            <option value="">All statuses</option>
            {STATUS_ORDER.map((s) => <option key={s} value={s}>{statusLabel(s)}</option>)}
          </select>
        </div>
        <div className="ml-auto text-xs text-text-dim">{page.loading ? "Loading..." : `${total} account${total === 1 ? "" : "s"}`}</div>
      </div>
      {page.error && <Notice kind="error">{page.error}</Notice>}

      <Card padded={false}>
        <div className="overflow-x-auto">
          <div style={{ minWidth: 820 }}>
            <div style={grid(COLUMNS, 12)} className="px-4 py-2 border-b border-border text-xs text-text-dim">
              <span>Account</span><span>Product / plan</span><span>Status</span><span>Wallet</span><span>Last paid</span><span>Created</span>
            </div>
            {rows.length === 0 ? <Empty>{page.loading ? "Loading..." : "No accounts match."}</Empty> : rows.map((a) => {
              const p = plans.get(a.plan_key);
              const w = a.wallet?.wallet;
              const paid = a.billing?.net_paid_by_currency;
              return (
                <button key={a.id} type="button" onClick={() => go({ tab: "accounts", accountId: a.id, accountFilter: filter })}
                  style={grid(COLUMNS, 12)} className="w-full text-left px-4 py-2.5 border-b border-border hover:bg-bg-hover items-center">
                  <span className="min-w-0">
                    <span className="block font-mono text-sm truncate">{a.slug}</span>
                    <span className="block text-xs text-text-dim truncate">{a.customer?.name ? `${a.customer.name} · ` : ""}{a.owner_email}</span>
                  </span>
                  <span className="min-w-0">
                    <span className="block text-sm truncate">{p?.plan.name || a.plan_key}</span>
                    <span className="block text-xs text-text-dim truncate">{p?.product.name || "Unknown product"}</span>
                  </span>
                  <span><Badge status={a.status} /></span>
                  <span className="text-xs tabular-nums">{w ? fmtMicros(w.available, w.unit) : <span className="text-text-dim">-</span>}</span>
                  <span className="text-xs text-text-dim">
                    {a.billing?.last_paid_at ? fmtDate(a.billing.last_paid_at) : "never"}
                    {paid && Object.keys(paid).length > 0 && (
                      <span className="block">{Object.entries(paid).map(([c, v]) => fmtMoney(v, c)).join(" + ")}</span>
                    )}
                  </span>
                  <span className="text-xs text-text-dim" title={a.created_at}>{fmtAgo(a.created_at)}</span>
                </button>
              );
            })}
          </div>
        </div>
        <nav aria-label="Account pages" className="flex items-center gap-2 px-4 py-2 text-xs">
          <Button disabled={page.loading || offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>Previous</Button>
          <span className="text-text-dim">{total ? `${offset + 1}–${Math.min(offset + rows.length, total)} of ${total}` : "0 accounts"}</span>
          <Button disabled={page.loading || !page.data?.has_more} onClick={() => setOffset(offset + PAGE)}>Next</Button>
        </nav>
      </Card>
    </div>
  );
}

interface CheckoutResponse {
  checkout: { id: string; status: string; payment_url?: string; account_id?: string; last_error?: string };
  account?: { id: string };
  status: string;
  requires_payment: boolean;
  url?: string;
  pricing?: { currency: string; subtotal_cents: number; discount_cents: number; total_cents: number };
}

function NewAccountDialog({ products, onClose, onOpen }: {
  products: ProductSummary[];
  onClose: () => void;
  onOpen: (accountId: string) => void;
}) {
  const api = useApi();
  const firstPlan = products.find((p) => p.plans.length)?.plans[0];
  const [form, setForm] = useState({
    owner_email: "", customer_name: "", slug: "",
    product: String(firstPlan?.catalog_product_id || products[0]?.product_id || 0),
    plan_key: firstPlan?.key || "", discount_code: "", create_owner_user: true,
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<CheckoutResponse | null>(null);
  const productPlans = products.find((p) => String(p.product_id) === form.product)?.plans || [];
  const plan = productPlans.find((p) => p.key === form.plan_key);

  useEffect(() => {
    const id = result?.checkout.id;
    if (!id || !["processing", "pending", "awaiting_payment", "awaiting_payment_method"].includes(result.status)) return;
    const t = window.setInterval(async () => {
      try { setResult(await api.call<CheckoutResponse>("saas_checkout_get", { checkout_id: id })); } catch { /* keep polling */ }
    }, 3000);
    return () => window.clearInterval(t);
  }, [api, result?.checkout.id, result?.status]);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const email = form.owner_email.trim();
      const slug = form.slug.trim();
      if (!email || !slug || !form.plan_key) throw new Error("Owner email, slug and plan are required.");
      setResult(await api.call<CheckoutResponse>("saas_checkout_create", {
        owner_email: email, customer_name: form.customer_name.trim(), slug, plan_key: form.plan_key,
        discount_code: form.discount_code.trim(), create_owner_user: form.create_owner_user,
        idempotency_key: newIdempotencyKey(`checkout:${slug}`),
      }));
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const accountId = result?.account?.id || result?.checkout.account_id;
  return (
    <Dialog title="New account" onClose={onClose} footer={result ? (
      <>
        {result.url && <Button onClick={() => window.open(result.url, "_blank", "noopener,noreferrer")}>Open payment page</Button>}
        {accountId && <Button kind="primary" onClick={() => onOpen(accountId)}>Open account</Button>}
        <Button onClick={onClose}>Done</Button>
      </>
    ) : (
      <>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} onClick={submit}>Start checkout</Button>
      </>
    )}>
      {result ? (
        <div className="space-y-3 text-sm">
          <div className="flex items-center gap-2"><Badge status={result.status} /><span className="text-text-dim">Checkout {result.checkout.id}</span></div>
          {result.requires_payment && <Notice kind="warn">The customer has to pay before the account is active. Share the payment page.</Notice>}
          {result.pricing && (
            <div className="text-xs text-text-dim">
              {fmtMoney(result.pricing.subtotal_cents, result.pricing.currency)}
              {result.pricing.discount_cents ? ` − ${fmtMoney(result.pricing.discount_cents, result.pricing.currency)} discount` : ""}
              {" = "}<span className="text-text">{fmtMoney(result.pricing.total_cents, result.pricing.currency)}</span>
            </div>
          )}
          {result.checkout.last_error && <Notice kind="error">{result.checkout.last_error}</Notice>}
        </div>
      ) : (
        <>
          <Field label="Owner email">
            <input value={form.owner_email} onChange={(e) => setForm({ ...form, owner_email: e.target.value })} className={CONTROL} placeholder="owner@example.com" />
          </Field>
          <div style={grid("1fr 1fr")}>
            <Field label="Customer name">
              <input value={form.customer_name} onChange={(e) => setForm({ ...form, customer_name: e.target.value })} className={CONTROL} placeholder="Acme Inc" />
            </Field>
            <Field label="Slug">
              <input value={form.slug} onChange={(e) => setForm({ ...form, slug: e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "-") })}
                className={`${CONTROL} font-mono`} placeholder="acme" />
            </Field>
            <Field label="Product">
              <select value={form.product} className={CONTROL}
                onChange={(e) => {
                  const next = products.find((p) => String(p.product_id) === e.target.value);
                  setForm({ ...form, product: e.target.value, plan_key: next?.plans[0]?.key || "", discount_code: "" });
                }}>
                {products.map((p) => <option key={p.product_id} value={String(p.product_id)}>{p.name || `Product #${p.product_id}`}</option>)}
              </select>
            </Field>
            <Field label="Plan">
              <select value={form.plan_key} onChange={(e) => setForm({ ...form, plan_key: e.target.value })} className={CONTROL}>
                {productPlans.map((p) => <option key={p.key} value={p.key}>{p.name}{p.price ? ` · ${fmtPrice(p.price)}` : ""}</option>)}
              </select>
            </Field>
          </div>
          <Field label="Discount code" hint="Optional.">
            <input value={form.discount_code} onChange={(e) => setForm({ ...form, discount_code: e.target.value.toUpperCase().replace(/\s/g, "") })}
              className={`${CONTROL} font-mono`} placeholder="PROMO" />
          </Field>
          <label className="flex items-center gap-2 text-xs text-text-dim">
            <input type="checkbox" checked={form.create_owner_user} onChange={(e) => setForm({ ...form, create_owner_user: e.target.checked })} />
            Create a login for the owner
          </label>
          {plan && plan.billing_mode === "paid" && <Notice>Paid plan: this starts a checkout and returns a payment page for the customer.</Notice>}
          {error && <Notice kind="error">{error}</Notice>}
        </>
      )}
    </Dialog>
  );
}
