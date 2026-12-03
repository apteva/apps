import type { Nav } from "./SaaSPanel";
import { fmtAgo, fmtMrr, fmtPrice, mrrByCurrency, plural, statusLabel, useApi, useLoad } from "./lib";
import type { Account, AccountPage, ActivityItem, ProductSummary } from "./lib";
import { AUTO_CARDS, Badge, Card, Empty, Metric, grid } from "./parts";

const ATTENTION_STATUSES = ["past_due", "suspended", "failed", "awaiting_payment"];

export function OverviewTab({ products, loading, go }: { products: ProductSummary[]; loading: boolean; go: (n: Nav) => void }) {
  const api = useApi();
  const byStatus: Record<string, number> = {};
  let total = 0;
  for (const p of products) {
    total += p.accounts.total;
    for (const [s, n] of Object.entries(p.accounts.by_status)) byStatus[s] = (byStatus[s] || 0) + n;
  }
  const mrr = mrrByCurrency(products);

  const attention = useLoad(async () => {
    const pages = await Promise.all(ATTENTION_STATUSES.map((status) =>
      api.getJSON<AccountPage>("/accounts", { status, limit: "10" }).then((p) => p.accounts || []).catch(() => [] as Account[])));
    const problems = await api.call<{ items: ActivityItem[] }>("saas_activity_list", { problems: true, limit: 10 })
      .then((r) => r.items || []).catch(() => [] as ActivityItem[]);
    return { accounts: pages.flat(), problems };
  }, [api]);

  const accounts = attention.data?.accounts || [];
  const problems = attention.data?.problems || [];

  return (
    <div className="p-5 space-y-5">
      <div style={grid("repeat(auto-fit, minmax(150px, 1fr))")}>
        <Metric label="Monthly revenue" value={fmtMrr(mrr)} sub="from active accounts" />
        <Metric label="Active" value={byStatus.active || 0} sub={`${total} accounts in all`}
          onClick={() => go({ tab: "accounts", accountFilter: { status: "active" } })} />
        <Metric label="Trialing" value={byStatus.trialing || 0}
          onClick={() => go({ tab: "accounts", accountFilter: { status: "trialing" } })} />
        <Metric label="Past due" value={byStatus.past_due || 0} warn={(byStatus.past_due || 0) > 0}
          onClick={() => go({ tab: "accounts", accountFilter: { status: "past_due" } })} />
        <Metric label="Suspended" value={byStatus.suspended || 0} warn={(byStatus.suspended || 0) > 0}
          onClick={() => go({ tab: "accounts", accountFilter: { status: "suspended" } })} />
        <Metric label="Cancelled" value={byStatus.cancelled || 0}
          onClick={() => go({ tab: "accounts", accountFilter: { status: "cancelled" } })} />
      </div>

      <Card title={`Needs attention${accounts.length + problems.length ? ` (${accounts.length + problems.length})` : ""}`} padded={false}>
        {attention.loading && !attention.data ? <Empty>Loading...</Empty>
          : accounts.length + problems.length === 0 ? <Empty>Nothing needs attention.</Empty>
            : (
              <ul className="divide-y divide-border">
                {accounts.map((a) => (
                  <li key={a.id}>
                    <button type="button" onClick={() => go({ tab: "accounts", accountId: a.id })}
                      className="w-full text-left px-4 py-2.5 hover:bg-bg-hover flex items-center gap-3">
                      <Badge status={a.status} />
                      <span className="font-mono text-sm truncate">{a.slug}</span>
                      <span className="text-xs text-text-dim truncate">{a.owner_email}</span>
                      <span className="ml-auto text-xs text-text-dim whitespace-nowrap">{a.last_error || `updated ${fmtAgo(a.updated_at)}`}</span>
                    </button>
                  </li>
                ))}
                {problems.map((p) => (
                  <li key={`${p.kind}:${p.id}`}>
                    <button type="button" disabled={!p.account_id}
                      onClick={() => p.account_id && go({ tab: "accounts", accountId: p.account_id })}
                      className="w-full text-left px-4 py-2.5 hover:bg-bg-hover flex items-center gap-3">
                      <Badge status="failed" label={`${statusLabel(p.kind)} failed`} />
                      <span className="text-sm truncate">{p.title}</span>
                      {p.account_slug && <span className="font-mono text-xs text-text-dim">{p.account_slug}</span>}
                      <span className="ml-auto text-xs text-red truncate" style={{ maxWidth: "40%" }}>{p.error}</span>
                      <span className="text-xs text-text-dim whitespace-nowrap">{fmtAgo(p.at)}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
      </Card>

      <div>
        <h2 className="text-sm font-semibold mb-2">Products</h2>
        {loading && products.length === 0 ? <Empty>Loading...</Empty> : products.length === 0 ? (
          <Card><Empty>No plans yet. Create plans with saas_plan_upsert and link them to a Catalog product.</Empty></Card>
        ) : (
          <div style={AUTO_CARDS}>
            {products.map((p) => <ProductCard key={p.product_id} product={p} onOpen={() => go({ tab: "products", productId: p.product_id })} />)}
          </div>
        )}
      </div>
    </div>
  );
}

function ProductCard({ product, onOpen }: { product: ProductSummary; onOpen: () => void }) {
  const mrr = mrrByCurrency([product]);
  const active = product.accounts.by_status.active || 0;
  return (
    <button type="button" onClick={onOpen}
      className="text-left bg-bg-card border border-border rounded-lg hover:border-accent/50 min-w-0 flex flex-col">
      <div className="px-4 pt-3 pb-2 flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-semibold truncate">{product.name || `Product #${product.product_id}`}</div>
          <div className="text-xs text-text-dim">
            {plural(product.plans.length, "plan")}
            {product.addons ? ` · ${plural(product.addons, "add-on")}` : ""}
          </div>
        </div>
        <div className="text-right">
          <div className="text-sm font-semibold tabular-nums">{active}</div>
          <div className="text-xs text-text-dim">active</div>
        </div>
      </div>
      <ul className="px-4 pb-3 space-y-1 flex-1">
        {product.plans.map((plan) => (
          <li key={plan.key} className="flex items-center gap-2 text-xs">
            <span className="truncate flex-1 min-w-0">{plan.name}</span>
            <span className="text-text-dim whitespace-nowrap">{plan.price ? fmtPrice(plan.price) : plan.billing_mode}</span>
            <span className="tabular-nums text-text-dim w-8 text-right">{plan.accounts.total}</span>
          </li>
        ))}
      </ul>
      <div className="px-4 py-2 border-t border-border text-xs text-text-dim flex items-center gap-2">
        <span>{plural(product.accounts.total, "account")}</span>
        {Object.keys(mrr).length > 0 && <span className="ml-auto text-text">{fmtMrr(mrr)} / month</span>}
      </div>
    </button>
  );
}
