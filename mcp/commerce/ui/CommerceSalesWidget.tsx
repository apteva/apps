// CommerceSalesWidget - Commerce's Sales widget for the dashboard Home.
// Net revenue and orders over the last 7, 30 or 90 days against the period
// before, average order, gross margin where costs are known, a chart and
// the best-selling products. On All projects it adds up every project the
// viewer can see, with a project filter. Money is shown one currency at a
// time; a sale counts once it is paid, net of refunds.

import { useMemo, useState } from "react";
import {
  commercePageLink,
  dayLabel,
  formatMoney,
  marginLabel,
  projectColor,
  salesDays,
  salesDelta,
  widgetAPIURL,
  widgetIsGlobal,
  type SalesResponse,
  type SalesStats,
  type WidgetHostProps,
} from "./widgets";
import { FirstLoad, NoProject, RefreshError, ScopePickers, selectClass, useWidgetData, WidgetFrame } from "./widgetParts";

const chartHeight = 80;

function Tile({ id, label, value, note }: { id: string; label: string; value: string; note: string }) {
  return (
    <div className="min-w-0 rounded-md border border-border bg-bg-input px-2.5 py-2" data-stat={id}>
      <p className="truncate text-[10px] text-text-dim">{label}</p>
      <p className="mt-0.5 truncate text-lg font-bold leading-none tabular-nums text-text" title={value}>{value}</p>
      <p className="mt-1 truncate text-[10px] text-text-muted" title={note}>{note}</p>
    </div>
  );
}

function deltaNote(current: number, previous: number): string {
  const delta = salesDelta(current, previous);
  const arrow = delta.direction === "up" ? "▲ " : delta.direction === "down" ? "▼ " : "";
  return `${arrow}${delta.label} vs previous`;
}

function bucketLabel(stats: SalesStats, start: string, withYear = false): string {
  return stats.bucket_size === "week" ? `Week of ${dayLabel(start, withYear)}` : dayLabel(start, withYear);
}

function SalesBars({ stats }: { stats: SalesStats }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const max = Math.max(1, ...stats.buckets.map(bucket => bucket.net_revenue_cents));
  const hoveredBucket = hovered === null ? null : stats.buckets[hovered];
  const count = stats.buckets.length;
  const every = count > 14 ? 7 : count > 7 ? 3 : 1;
  const gap = count > 14 ? 2 : 4;
  return (
    <div>
      <p className="text-[11px] tabular-nums text-text-muted" aria-live="polite">
        {hoveredBucket
          ? `${bucketLabel(stats, hoveredBucket.start, true)}: ${formatMoney(hoveredBucket.net_revenue_cents, stats.currency)} · ${hoveredBucket.orders} ${hoveredBucket.orders === 1 ? "order" : "orders"}`
          : `Net revenue per ${stats.bucket_size}`}
      </p>
      <div
        className="mt-1.5 flex items-end border-b border-border"
        style={{ height: chartHeight, gap }}
        role="img"
        aria-label={`Net revenue per ${stats.bucket_size} in ${stats.currency}, last ${stats.days} days`}
        onMouseLeave={() => setHovered(null)}
      >
        {stats.buckets.map((bucket, index) => {
          const value = bucket.net_revenue_cents;
          const height = value <= 0 ? 0 : Math.max(3, Math.round((value / max) * chartHeight));
          const current = index === count - 1;
          return (
            <div
              key={bucket.start}
              className="flex h-full min-w-0 flex-1 items-end"
              title={`${bucketLabel(stats, bucket.start, true)}: ${formatMoney(value, stats.currency)}`}
              onMouseEnter={() => setHovered(index)}
              data-bucket={bucket.start}
            >
              <div
                className="w-full"
                style={{
                  height,
                  backgroundColor: "var(--accent)",
                  opacity: hovered === null ? (current ? 0.7 : 1) : hovered === index ? 1 : 0.45,
                  borderRadius: "3px 3px 0 0",
                }}
              />
            </div>
          );
        })}
      </div>
      <div className="mt-1 flex text-[10px] tabular-nums text-text-dim" style={{ gap }}>
        {stats.buckets.map((bucket, index) => (
          // Labels are wider than a bar on 30 days, so they overflow their
          // slot, centred under it, instead of being cut.
          <span key={bucket.start} className="min-w-0 flex-1" style={{ display: "flex", justifyContent: "center", whiteSpace: "nowrap" }}>
            {index % every === (count - 1) % every ? dayLabel(bucket.start) : ""}
          </span>
        ))}
      </div>
    </div>
  );
}

export default function CommerceSalesWidget(props: WidgetHostProps) {
  const global = widgetIsGlobal(props);
  const days = useMemo(() => salesDays(props.widgetSettings), [props.widgetSettings]);
  const [selectedProject, setSelectedProject] = useState("");
  const [selectedStore, setSelectedStore] = useState("");
  const [currency, setCurrency] = useState("");
  const url = !global && !props.projectId
    ? null
    : widgetAPIURL(props, "sales", { days: String(days), currency }, selectedProject, selectedStore);
  const { data, setData, error, projects, stores, load } = useWidgetData<SalesResponse>(props, url);

  if (!url) return <NoProject title="Sales" text="Select a project to see sales." />;

  const stats = data?.stats;
  const full = props.widgetSize === "full";
  const link = commercePageLink(props, selectedProject);
  const cur = stats?.currency || "USD";
  const byProject = global && !selectedProject ? (stats?.by_project || []).slice(0, full ? 6 : 3) : [];
  const projectMax = Math.max(1, ...byProject.map(project => project.net_revenue_cents));
  const top = (stats?.top_products || []).slice(0, full ? 5 : 3);
  const storeName = stores.find(store => String(store.id) === selectedStore)?.name;

  return (
    <WidgetFrame
      title="Sales"
      subtitle={`Last ${days} days${stats ? ` · ${stats.currency}` : ""}${global && !selectedProject ? " · across projects" : ""}${storeName ? ` · ${storeName}` : ""}`}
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
          {stats && stats.currencies.length > 1 && (
            <select aria-label="Currency" value={stats.currency} onChange={event => setCurrency(event.target.value)} className={selectClass}>
              {stats.currencies.map(code => <option key={code} value={code}>{code}</option>)}
            </select>
          )}
          {link && <a href={link} className="text-[11px] text-text-muted hover:text-text">Commerce →</a>}
        </>
      }
    >
      {error && stats && <RefreshError error={error} onRetry={() => void load()} />}
      {!stats ? (
        <FirstLoad error={error} loading="Loading sales…" onRetry={() => void load()} />
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
          <div className="gap-2" style={{ display: "grid", gridTemplateColumns: `repeat(${full ? 4 : 2}, minmax(0, 1fr))` }}>
            <Tile id="net_revenue" label="Net revenue" value={formatMoney(stats.net_revenue_cents, cur)} note={deltaNote(stats.net_revenue_cents, stats.previous_net_revenue_cents)} />
            <Tile id="orders" label="Orders" value={String(stats.orders)} note={deltaNote(stats.orders, stats.previous_orders)} />
            <Tile id="average_order" label="Average order" value={stats.orders ? formatMoney(stats.average_order_cents, cur) : "–"} note={stats.orders ? "Net of refunds" : "No paid orders yet"} />
            <Tile
              id="gross_profit"
              label="Gross profit"
              value={stats.profit_known_orders ? formatMoney(stats.gross_profit_cents, cur) : "–"}
              note={marginLabel(stats)}
            />
          </div>

          <div className="mt-4">
            <SalesBars stats={stats} />
          </div>

          {top.length > 0 && (
            <div className="mt-4">
              <p className="text-[11px] font-semibold text-text">Best sellers</p>
              <ul className="mt-1 divide-y divide-border">
                {top.map((product, index) => (
                  <li key={`${product.title}-${index}`} className="flex min-w-0 items-center gap-2 py-1.5" data-product={product.title}>
                    <span className="min-w-0 flex-1 truncate text-xs text-text" title={product.title}>{product.title}</span>
                    <span className="shrink-0 text-[11px] tabular-nums text-text-dim">{Number.isInteger(product.quantity) ? product.quantity : product.quantity.toFixed(2)} sold</span>
                    <span className="shrink-0 text-[11px] tabular-nums text-text-muted">{formatMoney(product.sales_cents, cur)}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {byProject.length > 0 && (
            <div className="mt-4">
              <p className="text-[11px] font-semibold text-text">By project</p>
              <ul className="mt-1 divide-y divide-border">
                {byProject.map(project => {
                  const color = projectColor(props, project.project_id);
                  const share = Math.max(0, Math.round((project.net_revenue_cents / projectMax) * 100));
                  return (
                    <li key={project.project_id} className="py-1.5" data-project={project.project_id}>
                      <div className="flex min-w-0 items-center gap-2">
                        {color && <span aria-hidden="true" className="shrink-0 rounded-full" style={{ width: 6, height: 6, backgroundColor: color }} />}
                        <span className="min-w-0 flex-1 truncate text-xs text-text">{project.project_name || project.project_id}</span>
                        <span className="shrink-0 text-[11px] tabular-nums text-text-dim">{project.orders} {project.orders === 1 ? "order" : "orders"}</span>
                        <span className="shrink-0 text-[11px] tabular-nums text-text-muted">{formatMoney(project.net_revenue_cents, cur)}</span>
                      </div>
                      <div className="mt-1 w-full overflow-hidden rounded-full bg-bg-input" style={{ height: 3 }}>
                        <div style={{ width: `${share}%`, height: 3, backgroundColor: color || "var(--accent)" }} />
                      </div>
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
        </div>
      )}
    </WidgetFrame>
  );
}
