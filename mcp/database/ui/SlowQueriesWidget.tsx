// Home widget: the latest slow queries of this project's databases, with
// their filter shape (field names only, never values) and plan. The log is
// kept in memory by the app, so it starts empty after a restart.

import { useEffect, useState } from "react";
import { fmtAgo, fmtMs, plural } from "./lib";
import type { Database, SlowEntry, SlowList } from "./lib";
import { CONTROL_INLINE } from "./parts";
import { isFullScan, PlanTag, shape } from "./slow";
import { lastDay } from "./health";
import { pageLink, RefreshError, settingBool, settingNumber, useRefreshing, useWidgetApi, WidgetFrame, WidgetMessage } from "./widget";
import type { WidgetProps } from "./widget";

function where(e: SlowEntry): string {
  return e.collection ? `${e.database}.${e.collection}` : e.database;
}

export default function SlowQueriesWidget(props: WidgetProps) {
  const api = useWidgetApi(props);
  const settings = props.widgetSettings || {};
  const max = settingNumber(settings.max_queries, 8, 5, 20);
  const defaultDb = typeof settings.database === "string" ? settings.database.trim() : "";
  const defaultScans = settingBool(settings.full_scans_only, false);
  const [database, setDatabase] = useState(defaultDb);
  const [scansOnly, setScansOnly] = useState(defaultScans);
  useEffect(() => setDatabase(defaultDb), [defaultDb]);
  useEffect(() => setScansOnly(defaultScans), [defaultScans]);

  const databases = useRefreshing<Database[]>(api ? () => api.call<Database[]>("databases_list") : null, [api]);
  const slow = useRefreshing<SlowList>(
    api ? () => api.call<SlowList>("slow_queries_list", { limit: 300, ...(database ? { database } : {}) }) : null,
    [api, database],
    props.eventRevision,
  );

  if (props.dashboardScope === "global" || !api) {
    return <WidgetFrame title="Slow queries"><WidgetMessage>Open a project's Home to see its slow queries.</WidgetMessage></WidgetFrame>;
  }

  const link = { href: pageLink(props, { tab: "performance", database: database || undefined }), label: "Performance" };
  const names = (databases.data || []).map((d) => d.name).sort();
  if (database && !names.includes(database)) names.unshift(database);
  const controls = (
    <div className="flex flex-wrap items-center gap-3 border-b border-border px-4 py-2 text-xs">
      <select aria-label="Database" className={CONTROL_INLINE} value={database} onChange={(e) => setDatabase(e.target.value)} style={{ maxWidth: 200 }}>
        <option value="">All databases</option>
        {names.map((n) => <option key={n} value={n}>{n}</option>)}
      </select>
      <label className="inline-flex items-center gap-1.5 text-text-dim">
        <input type="checkbox" checked={scansOnly} onChange={(e) => setScansOnly(e.target.checked)} /> Full scans only
      </label>
    </div>
  );

  const list = slow.data;
  if (!list) {
    return (
      <WidgetFrame title="Slow queries" link={link}>
        {controls}
        {slow.error
          ? <WidgetMessage onRetry={() => void slow.reload()}><span className="text-red">{slow.error}</span></WidgetMessage>
          : <WidgetMessage>Loading slow queries…</WidgetMessage>}
      </WidgetFrame>
    );
  }

  const entries = [...list.entries].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const recent = lastDay(entries);
  const scans = recent.filter(isFullScan).length;
  const slowest = recent.reduce((m, e) => Math.max(m, e.totalMs), 0);
  const shown = entries.filter((e) => !scansOnly || isFullScan(e)).slice(0, max);
  const sub = recent.length
    ? [`${plural(recent.length, "query", "queries")} over ${fmtMs(list.thresholdMs)} in 24 h`, `slowest ${fmtMs(slowest)}`, scans ? `${scans} read every record` : ""].filter(Boolean).join(" · ")
    : `None over ${fmtMs(list.thresholdMs)} in the last 24 h`;

  return (
    <WidgetFrame title="Slow queries" sub={sub} link={link}>
      {controls}
      {slow.error && <RefreshError error={slow.error} onRetry={() => void slow.reload()} />}
      {shown.length === 0 ? (
        <WidgetMessage>
          {scansOnly
            ? "No logged query read every record."
            : `No query took over ${fmtMs(list.thresholdMs)} since the Database app started.`}
        </WidgetMessage>
      ) : (
        <ul className="divide-y divide-border">
          {shown.map((e) => (
            <li key={e.id}>
              <a href={pageLink(props, { tab: "performance", database: e.database })} className="block px-4 py-2 hover:bg-bg-hover">
                <div className="flex min-w-0 items-center gap-2 text-xs">
                  <span className="text-text-dim">{e.op}</span>
                  <span className="min-w-0 flex-1 truncate font-mono">{where(e)}</span>
                  <span className={`shrink-0 tabular-nums font-semibold ${isFullScan(e) || e.failed ? "text-warn" : ""}`}>{fmtMs(e.totalMs)}</span>
                </div>
                <div className="mt-1 flex min-w-0 items-center gap-2 text-xs">
                  <span className="min-w-0 flex-1 truncate font-mono text-text-dim" title={shape(e)}>{shape(e)}</span>
                  <PlanTag e={e} />
                  <span className="shrink-0 tabular-nums text-text-dim">{fmtAgo(e.at)}</span>
                </div>
              </a>
            </li>
          ))}
        </ul>
      )}
    </WidgetFrame>
  );
}
