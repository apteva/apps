// Home widget: the project's databases at a glance. Size, last backup, slow
// queries in the last day, what needs attention and the largest databases.
// Uses only quick calls (no record counting), so it loads in one round trip.

import { fmtAgo, fmtBytes, fmtMs, plural } from "./lib";
import type { BackupList, Database, EngineList, SlowList } from "./lib";
import { healthAttention, lastBackup, lastDay } from "./health";
import { Bar, grid, Tag } from "./parts";
import { isFullScan } from "./slow";
import { pageLink, RefreshError, settingBool, useRefreshing, useWidgetApi, WidgetFrame, WidgetMessage } from "./widget";
import type { WidgetProps } from "./widget";

interface Health {
  databases: Database[];
  engines: EngineList | null;
  backups: BackupList | null;
  slow: SlowList | null;
}

function Tile({ label, value, sub, warn, href }: { label: string; value: string; sub?: string; warn?: boolean; href?: string }) {
  const body = (
    <>
      <p className="truncate text-xs text-text-dim">{label}</p>
      <p className={`mt-0.5 text-lg font-bold leading-none tabular-nums ${warn ? "text-warn" : "text-text"}`}>{value}</p>
      {sub && <p className="mt-1 truncate text-xs text-text-muted">{sub}</p>}
    </>
  );
  const cls = "block min-w-0 rounded-md border border-border bg-bg-input px-2.5 py-2";
  return href ? <a href={href} className={`${cls} hover:bg-bg-hover`}>{body}</a> : <div className={cls}>{body}</div>;
}

export default function DatabaseHealthWidget(props: WidgetProps) {
  const api = useWidgetApi(props);
  const showAttention = settingBool(props.widgetSettings?.show_attention, true);
  const health = useRefreshing<Health>(api ? async () => {
    // Engines, backups and the slow log are extras: the widget still shows
    // the databases if one of them fails.
    const [databases, engines, backups, slow] = await Promise.all([
      api.call<Database[]>("databases_list"),
      api.call<EngineList>("engines_list").catch(() => null),
      api.call<BackupList>("backups_list").catch(() => null),
      api.call<SlowList>("slow_queries_list", { limit: 300 }).catch(() => null),
    ]);
    return { databases, engines, backups, slow };
  } : null, [api], props.eventRevision);

  if (props.dashboardScope === "global" || !api) {
    return <WidgetFrame title="Database health"><WidgetMessage>Open a project's Home to see its databases.</WidgetMessage></WidgetFrame>;
  }
  const h = health.data;
  const full = props.widgetSize === "full";
  const link = { href: pageLink(props, { tab: "overview" }), label: "Open" };
  if (!h) {
    return (
      <WidgetFrame title="Database health" link={link}>
        {health.error
          ? <WidgetMessage onRetry={() => void health.reload()}><span className="text-red">{health.error}</span></WidgetMessage>
          : <WidgetMessage>Loading databases…</WidgetMessage>}
      </WidgetFrame>
    );
  }

  const stored = (h.engines?.engines || []).flatMap((e) => e.available ? e.databases : []);
  const bytes = h.engines ? stored.reduce((n, d) => n + (d.bytes || 0), 0) : null;
  const done = lastBackup(h.backups);
  const recent = lastDay(h.slow?.entries || []);
  const scans = recent.filter(isFullScan).length;
  const attention = healthAttention({ databases: h.databases, backups: h.backups, slow: h.slow?.entries, engines: h.engines });
  const largest = [...stored].sort((a, b) => b.bytes - a.bytes).slice(0, full ? 6 : 3);
  const maxBytes = Math.max(1, ...largest.map((d) => d.bytes));
  const aptevadb = h.databases.filter((d) => d.adapter === "aptevadb").length;

  return (
    <WidgetFrame
      title="Database health"
      sub={[plural(h.databases.length, "database"), bytes !== null ? `${fmtBytes(bytes)} on disk` : ""].filter(Boolean).join(" · ")}
      link={link}
    >
      {health.error && <RefreshError error={health.error} onRetry={() => void health.reload()} />}
      {h.databases.length === 0 ? (
        <WidgetMessage>No databases in this project yet. Apps and agents create them as they need.</WidgetMessage>
      ) : (
        <div className="space-y-4 px-4 py-3">
          <div style={grid(full ? "repeat(4, minmax(0, 1fr))" : "repeat(2, minmax(0, 1fr))", 8)}>
            <Tile label="Databases" value={String(h.databases.length)} sub={aptevadb ? `${aptevadb} AptevaDB` : undefined} />
            <Tile label="On disk" value={fmtBytes(bytes)} />
            <Tile
              label="Last backup"
              value={h.backups ? (done ? fmtAgo(done.finished || done.started) : "never") : "—"}
              warn={!!h.backups && !done}
              href={pageLink(props, { tab: "backups" })}
            />
            <Tile
              label="Slow queries, 24 h"
              value={h.slow ? String(recent.length) : "—"}
              sub={h.slow ? (scans ? `${scans} read every record` : `over ${fmtMs(h.slow.thresholdMs)}`) : undefined}
              warn={scans > 0}
              href={pageLink(props, { tab: "performance" })}
            />
          </div>

          {showAttention && (
            <div>
              <p className="text-xs font-semibold">Needs attention</p>
              {attention.length === 0 ? (
                <p className="mt-1 text-xs text-green">Nothing needs attention.</p>
              ) : (
                <ul className="mt-1 divide-y divide-border">
                  {attention.map((a, i) => (
                    <li key={i} className="flex min-w-0 items-center gap-2 py-1.5 text-xs">
                      <Tag kind={a.kind === "info" ? "accent" : a.kind}>{a.kind === "error" ? "error" : a.kind === "warn" ? "check" : "note"}</Tag>
                      <span className="min-w-0 flex-1">{a.text}</span>
                      {a.action && <a href={pageLink(props, a.action.nav)} className="shrink-0 text-text-muted hover:text-text whitespace-nowrap">{a.action.label} →</a>}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          {largest.length > 0 && (
            <div>
              <p className="text-xs font-semibold">Largest databases</p>
              <ul className="mt-1">
                {largest.map((d) => (
                  <li key={d.id}>
                    <a href={pageLink(props, { tab: "data", database: d.name })} className="items-center gap-3 rounded py-1 text-xs hover:bg-bg-hover" style={{ display: "grid", gridTemplateColumns: "minmax(0, 2fr) minmax(0, 1fr) auto" }}>
                      <span className="truncate font-mono">{d.name}</span>
                      <Bar value={d.bytes / maxBytes} />
                      <span className="tabular-nums text-text-dim whitespace-nowrap">{fmtBytes(d.bytes)}</span>
                    </a>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </WidgetFrame>
  );
}
