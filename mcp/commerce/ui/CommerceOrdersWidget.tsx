// CommerceOrdersWidget - Commerce's "Orders to handle" widget for the
// dashboard Home. Paid orders someone has to act on, oldest first: a failed
// follow-up after payment, a supplier order waiting for review or failed,
// a supplier order not shipped after N days, and a refund Billing has not
// confirmed. Orders without a supplier are never listed as late: Commerce
// cannot see how they are shipped.

import { useMemo, useState } from "react";
import {
  ageLabel,
  commercePageLink,
  formatMoney,
  lateAfterDays,
  orderDetail,
  orderIsUrgent,
  orderKindLabels,
  orderKinds,
  orderKindShort,
  projectColor,
  widgetAPIURL,
  widgetIsGlobal,
  type OrderKind,
  type OrdersResponse,
  type WidgetHostProps,
} from "./widgets";
import { FirstLoad, NoProject, RefreshError, ScopePickers, useWidgetData, WidgetFrame } from "./widgetParts";

function CheckIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="12" cy="12" r="9" />
      <path d="m8 12 3 3 5-6" />
    </svg>
  );
}

export default function CommerceOrdersWidget(props: WidgetHostProps) {
  const global = widgetIsGlobal(props);
  const late = useMemo(() => lateAfterDays(props.widgetSettings), [props.widgetSettings]);
  const [selectedProject, setSelectedProject] = useState("");
  const [selectedStore, setSelectedStore] = useState("");
  const [kind, setKind] = useState<OrderKind | "">("");
  const url = !global && !props.projectId
    ? null
    : widgetAPIURL(props, "orders", { late_after_days: String(late) }, selectedProject, selectedStore);
  const { data, setData, error, projects, stores, load } = useWidgetData<OrdersResponse>(props, url);

  if (!url) return <NoProject title="Orders to handle" text="Select a project to see orders that need you." />;

  const orders = data?.orders;
  const full = props.widgetSize === "full";
  const link = commercePageLink(props, selectedProject);
  const items = (orders?.items || []).filter(item => !kind || item.kind === kind);
  const shown = items.slice(0, full ? 12 : 6);
  const hidden = (kind ? orders?.counts[kind] || 0 : orders?.total || 0) - shown.length;
  const kindsWithItems = orderKinds.filter(k => (orders?.counts[k] || 0) > 0);
  const storeName = stores.find(store => String(store.id) === selectedStore)?.name;

  return (
    <WidgetFrame
      title="Orders to handle"
      subtitle={`${orders ? (orders.total === 0 ? "Nothing waiting" : `${orders.total} waiting`) : "Paid orders that need you"}${global && !selectedProject ? " · across projects" : ""}${storeName ? ` · ${storeName}` : ""}`}
      controls={
        <>
          <ScopePickers
            global={global}
            projects={projects}
            selectedProject={selectedProject}
            onProject={id => { setSelectedProject(id); setData(null); }}
            stores={stores}
            selectedStore={selectedStore}
            onStore={setSelectedStore}
          />
          {link && <a href={link} className="text-[11px] text-text-muted hover:text-text">Commerce →</a>}
        </>
      }
    >
      {error && orders && <RefreshError error={error} onRetry={() => void load()} />}
      {!orders ? (
        <FirstLoad error={error} loading="Loading orders…" onRetry={() => void load()} />
      ) : orders.total === 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-1.5 p-4 text-center text-text-dim" style={{ minHeight: 112 }}>
          <CheckIcon />
          <p className="text-xs text-text">All caught up</p>
          <p className="text-[11px]">No paid order is stuck. Supplier orders count as late after {late} days.</p>
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
          {kindsWithItems.length > 1 && (
            <div className="mb-2 flex flex-wrap gap-1.5" role="group" aria-label="Filter by reason">
              {kindsWithItems.map(k => {
                const active = kind === k;
                return (
                  <button
                    key={k}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setKind(active ? "" : k)}
                    className={`rounded-full border px-2 py-0.5 text-[10px] tabular-nums ${active ? "border-border bg-bg-hover text-text" : "border-border text-text-muted hover:bg-bg-hover"}`}
                    data-kind={k}
                  >
                    <span className={orderIsUrgent(k) ? "text-red" : ""}>{orders.counts[k]}</span> {orderKindShort[k]}
                  </button>
                );
              })}
            </div>
          )}
          <ul className="divide-y divide-border">
            {shown.map(item => {
              const color = global ? projectColor(props, item.project_id) : "";
              const itemLink = commercePageLink(props, item.project_id);
              return (
                <li key={`${item.kind}-${item.sale_id}`} className="py-2" data-order={item.sale_id} data-kind={item.kind}>
                  <div className="flex min-w-0 items-center gap-2">
                    <span aria-hidden="true" className="shrink-0 rounded-full" style={{ width: 6, height: 6, backgroundColor: orderIsUrgent(item.kind) ? "var(--color-red)" : "var(--accent)" }} />
                    <span className={`min-w-0 flex-1 truncate text-xs font-semibold ${orderIsUrgent(item.kind) ? "text-red" : "text-text"}`}>{orderKindLabels[item.kind]}</span>
                    <span className="shrink-0 text-[10px] tabular-nums text-text-dim" title={item.since}>{ageLabel(item.since)}</span>
                  </div>
                  <div className="mt-0.5 flex min-w-0 items-center gap-2 pl-4">
                    {itemLink ? (
                      <a href={itemLink} className="shrink-0 text-[11px] text-text hover:underline">{item.reference}</a>
                    ) : (
                      <span className="shrink-0 text-[11px] text-text">{item.reference}</span>
                    )}
                    <span className="min-w-0 flex-1 truncate text-[11px] text-text-muted">
                      {[item.customer, global ? item.project_name : item.store_name].filter(Boolean).join(" · ")}
                    </span>
                    {color && <span aria-hidden="true" className="shrink-0 rounded-full" style={{ width: 6, height: 6, backgroundColor: color }} />}
                    {item.kind !== "refund_unknown" && <span className="shrink-0 text-[11px] tabular-nums text-text-muted">{formatMoney(item.amount_cents, item.currency)}</span>}
                  </div>
                  <p className="mt-0.5 truncate pl-4 text-[10px] text-text-dim" title={orderDetail(item)}>{orderDetail(item)}</p>
                </li>
              );
            })}
          </ul>
          {hidden > 0 && <p className="mt-2 text-[11px] text-text-dim">{hidden} more in Commerce</p>}
        </div>
      )}
    </WidgetFrame>
  );
}
