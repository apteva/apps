import type { Nav } from "./SaaSPanel";
import { compactNumber, fmtMrr, fmtPrice, mrrByCurrency, plural, statusLabel, STATUS_ORDER, useApi, useLoad } from "./lib";
import type { Plan, PlanSummary, ProductSummary } from "./lib";
import { AUTO_CARDS, Badge, Card, Empty, Mono, Notice, grid } from "./parts";

interface AddonDef {
  key: string;
  name: string;
  description?: string;
  category?: string;
  catalog_price_id?: number;
  plans?: string[];
  quantity?: { min: number; max: number };
  status: string;
}

export function ProductsTab({ products, selectedId, go }: { products: ProductSummary[]; selectedId?: number; go: (n: Nav) => void }) {
  const selected = products.find((p) => p.product_id === selectedId) || products[0];
  if (products.length === 0) return <div className="p-5"><Card><Empty>No products yet.</Empty></Card></div>;
  return (
    <div style={{ ...grid("240px minmax(0, 1fr)", 0), minHeight: "100%" }}>
      <aside className="border-r border-border py-2">
        {products.map((p) => (
          <button key={p.product_id} type="button" onClick={() => go({ tab: "products", productId: p.product_id })}
            className={`w-full text-left px-4 py-2.5 hover:bg-bg-hover ${selected?.product_id === p.product_id ? "bg-bg-hover" : ""}`}>
            <div className="text-sm truncate">{p.name || `Product #${p.product_id}`}</div>
            <div className="text-xs text-text-dim">{plural(p.plans.length, "plan")} · {plural(p.accounts.total, "account")}</div>
          </button>
        ))}
      </aside>
      {selected && <ProductDetail key={selected.product_id} product={selected} go={go} />}
    </div>
  );
}

function ProductDetail({ product, go }: { product: ProductSummary; go: (n: Nav) => void }) {
  const api = useApi();
  const detail = useLoad(async () => {
    const [plans, addons] = await Promise.all([
      api.call<{ plans: Plan[] }>("saas_plan_list", { catalog_product_id: product.product_id, detail: true, limit: 20 }),
      api.call<{ addons: AddonDef[] }>("saas_addon_list").catch(() => ({ addons: [] as AddonDef[] })),
    ]);
    return { plans: plans.plans || [], addons: addons.addons || [] };
  }, [api, product.product_id]);
  const keys = new Set(product.plans.map((p) => p.key));
  const addons = (detail.data?.addons || []).filter((a) => a.status === "active" && (!a.plans?.length || a.plans.some((k) => keys.has(k))));
  const full = new Map((detail.data?.plans || []).map((p) => [p.key, p]));
  const mrr = mrrByCurrency([product]);

  return (
    <div className="p-5 space-y-4 min-w-0">
      <header className="flex items-start gap-4">
        <div className="min-w-0 flex-1">
          <h2 className="text-lg font-semibold">{product.name || `Product #${product.product_id}`}</h2>
          <div className="text-xs text-text-dim">
            {product.no_product ? "Plans not linked to a Catalog product" : `Catalog product #${product.product_id}${product.slug ? ` · ${product.slug}` : ""}`}
          </div>
        </div>
        <div className="text-right">
          <div className="text-sm font-semibold">{fmtMrr(mrr)} / month</div>
          <div className="text-xs text-text-dim">from active accounts</div>
        </div>
      </header>

      <div className="flex flex-wrap gap-2">
        {STATUS_ORDER.filter((s) => product.accounts.by_status[s]).map((s) => (
          <button key={s} type="button" onClick={() => go({ tab: "accounts", accountFilter: { status: s, productId: product.product_id } })}
            className="inline-flex items-center gap-1.5 px-2 py-1 rounded border border-border hover:bg-bg-hover text-xs">
            <Badge status={s} /> <span className="tabular-nums">{product.accounts.by_status[s]}</span>
          </button>
        ))}
        <button type="button" onClick={() => go({ tab: "accounts", accountFilter: { productId: product.product_id } })}
          className="px-2 py-1 rounded border border-border hover:bg-bg-hover text-xs text-text-dim">
          All {product.accounts.total} accounts
        </button>
      </div>

      {detail.error && <Notice kind="error">{detail.error}</Notice>}
      <div style={AUTO_CARDS}>
        {product.plans.map((plan) => <PlanCard key={plan.key} summary={plan} plan={full.get(plan.key)} loading={detail.loading} />)}
      </div>

      <Card title={`Add-ons (${addons.length})`} padded={false}>
        {addons.length === 0 ? <Empty>No add-ons offered on these plans.</Empty> : (
          <ul className="divide-y divide-border">
            {addons.map((a) => (
              <li key={a.key} className="px-4 py-2.5 flex items-center gap-3 text-sm">
                <span className="font-medium">{a.name}</span>
                <Mono>{a.key}</Mono>
                {a.category && <span className="text-xs text-text-dim">{a.category}</span>}
                <span className="ml-auto text-xs text-text-dim">
                  {a.plans?.length ? a.plans.filter((k) => keys.has(k)).join(", ") : "every plan with a wallet"}
                  {a.quantity && a.quantity.max > 1 ? ` · up to ${a.quantity.max}` : ""}
                  {a.catalog_price_id ? "" : " · free"}
                </span>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
  );
}

interface IncludedItem { source_app?: string; meter?: string; amount?: number; unit?: string; period?: string }

function PlanCard({ summary, plan, loading }: { summary: PlanSummary; plan?: Plan; loading: boolean }) {
  const meta = plan?.metadata || {};
  const included = Array.isArray(meta.included_usage) ? meta.included_usage as IncludedItem[] : [];
  const trialDays = typeof meta.trial_days === "number" ? meta.trial_days : undefined;
  const wallet = typeof meta.credits_unit === "string" ? meta.credits_unit : "";
  return (
    <section className="bg-bg-card border border-border rounded-lg min-w-0 flex flex-col">
      <header className="px-4 py-3 border-b border-border">
        <div className="flex items-center gap-2">
          <h3 className="text-sm font-semibold flex-1 truncate">{summary.name}</h3>
          <Badge label={summary.billing_mode} />
        </div>
        <div className="flex items-baseline gap-2 mt-1">
          <span className="text-lg font-semibold">{summary.price ? fmtPrice(summary.price) : summary.billing_mode === "free" ? "Free" : "No price"}</span>
          {trialDays ? <span className="text-xs text-text-dim">{trialDays}-day trial</span> : null}
        </div>
        <div className="text-xs text-text-dim mt-1 flex flex-wrap gap-x-2">
          <Mono>{summary.key}</Mono>
          <span>{plural(summary.accounts.total, "account")}</span>
          {summary.subscription_required && <span>needs subscription</span>}
          {wallet && <span>wallet in {wallet.toUpperCase()}</span>}
          {summary.addons > 0 && <span>{plural(summary.addons, "add-on")}</span>}
        </div>
      </header>
      {!plan ? <Empty>{loading ? "Loading..." : "Details unavailable."}</Empty> : (
        <div className="px-4 py-3 space-y-3 text-xs">
          <PlanList title="Access" items={(plan.features || []).map((f) => [f.feature_key, f.grant_type && f.grant_type !== "access" ? f.grant_type : ""])} />
          <PlanList title="Limits" items={(plan.limits || []).map((l) => [l.feature_key, compactNumber(l.limit_value)])} />
          <PlanList title="Included each period" items={included.map((i) => [`${i.source_app || ""}${i.meter ? ` · ${i.meter}` : ""}`, `${compactNumber(i.amount)} ${i.unit || ""}${i.period ? ` / ${i.period}` : ""}`])} />
          <PlanList title="Usage sources" items={(plan.usage_sources || []).map((s) => [`${s.app_name}.${s.tool_name}`, s.feature_prefix || ""])} />
          <PlanList title="Fulfillment" items={(plan.actions || []).map((a) => [statusLabel(a.event), `${a.app_name || a.execution_kind || ""}${a.tool_name ? `.${a.tool_name}` : ""}${a.enabled === false ? " (off)" : ""}`])} />
        </div>
      )}
    </section>
  );
}

function PlanList({ title, items }: { title: string; items: Array<[string, string]> }) {
  if (items.length === 0) return null;
  return (
    <div>
      <div className="text-text-dim mb-1">{title}</div>
      <ul className="space-y-0.5">
        {items.map(([k, v], i) => (
          <li key={`${k}-${i}`} className="flex gap-2 min-w-0">
            <span className="font-mono truncate flex-1 min-w-0">{k}</span>
            {v && <span className="text-text-dim truncate">{v}</span>}
          </li>
        ))}
      </ul>
    </div>
  );
}
