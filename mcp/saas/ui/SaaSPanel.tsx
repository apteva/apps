// SaaS project page (v0.21.0 layout): Overview, Products, Accounts and
// Activity tabs. Each tab loads only its own data when it is open.

import { useCallback, useMemo, useState } from "react";
import { AccountsTab } from "./AccountsTab";
import { ActivityTab } from "./ActivityTab";
import { ApiContext, makeApi, useLoad } from "./lib";
import type { ProductSummary } from "./lib";
import { OverviewTab } from "./OverviewTab";
import { Button, Notice } from "./parts";
import { ProductsTab } from "./ProductsTab";

interface NativePanelProps {
  projectId: string;
  installId: number;
}

export type Tab = "overview" | "products" | "accounts" | "activity";

export interface Nav {
  tab: Tab;
  productId?: number;
  accountId?: string;
  accountFilter?: { status?: string; productId?: number };
  creating?: boolean;
}

const TABS: Array<{ id: Tab; label: string }> = [
  { id: "overview", label: "Overview" },
  { id: "products", label: "Products" },
  { id: "accounts", label: "Accounts" },
  { id: "activity", label: "Activity" },
];

export default function SaaSPanel({ projectId }: NativePanelProps) {
  const api = useMemo(() => makeApi(projectId), [projectId]);
  const [nav, setNav] = useState<Nav>({ tab: "overview" });
  const products = useLoad(
    async () => (await api.call<{ products: ProductSummary[] }>("saas_product_list")).products || [],
    [api],
  );
  const list = products.data || [];
  const totals = useMemo(() => {
    let accounts = 0;
    let plans = 0;
    for (const p of list) {
      accounts += p.accounts.total;
      plans += p.plans.length;
    }
    return { products: list.filter((p) => !p.no_product).length, plans, accounts };
  }, [list]);

  const go = useCallback((next: Nav) => setNav(next), []);

  return (
    <ApiContext.Provider value={api}>
      <div className="h-full min-h-0 flex flex-col bg-bg text-text">
        <header className="flex items-center gap-4 px-5 pt-4 border-b border-border">
          <div className="min-w-0 pb-3">
            <h1 className="text-base font-semibold">SaaS</h1>
            <p className="text-xs text-text-dim">
              {products.loading && !products.data
                ? "Loading..."
                : `${totals.products} product${totals.products === 1 ? "" : "s"} · ${totals.plans} plans · ${totals.accounts} accounts`}
            </p>
          </div>
          <nav className="flex items-end gap-1 self-end" aria-label="SaaS sections">
            {TABS.map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => go({ tab: t.id })}
                aria-current={nav.tab === t.id ? "page" : undefined}
                className={`px-3 py-2 text-sm border-b-2 ${nav.tab === t.id ? "border-accent text-text font-medium" : "border-transparent text-text-dim hover:text-text"}`}
              >
                {t.label}
              </button>
            ))}
          </nav>
          <div className="ml-auto flex items-center gap-2 pb-3">
            <Button onClick={() => products.reload()}>Refresh</Button>
            <Button kind="primary" onClick={() => go({ tab: "accounts", creating: true })}>New account</Button>
          </div>
        </header>
        {products.error && <div className="px-5 pt-3"><Notice kind="error">{products.error}</Notice></div>}
        <main className="flex-1 min-h-0 overflow-y-auto">
          {nav.tab === "overview" && <OverviewTab products={list} loading={products.loading} go={go} />}
          {nav.tab === "products" && <ProductsTab products={list} selectedId={nav.productId} go={go} />}
          {nav.tab === "accounts" && (
            <AccountsTab
              products={list}
              nav={nav}
              go={go}
              onChanged={() => products.reload()}
            />
          )}
          {nav.tab === "activity" && <ActivityTab go={go} />}
        </main>
      </div>
    </ApiContext.Provider>
  );
}
