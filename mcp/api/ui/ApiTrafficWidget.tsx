import { useState } from "react";
import { ProjectTag, WidgetFrame, headerLink, isGlobal, panelLink, useWidgetData, type WidgetEnvelope, type WidgetHostProps } from "./parts/widgetkit";
import { compactNumber } from "./parts/format";

interface Totals { requests: number; errors: number; refused: number; p95_ms: number }
interface Hour { hour: string; requests: number; errors: number; refused: number }
interface APIRow extends Totals { project_id: string; project_name?: string; api_id: number; name: string; slug: string }
interface TrafficResponse extends WidgetEnvelope { totals: Totals; previous: Totals; hourly: Hour[]; apis: APIRow[] }

function change(now: number, before: number): { text: string; tone: "up" | "down" | "flat" } | null {
  if (!before && !now) return null;
  if (!before) return { text: "new today", tone: "up" };
  const pct = Math.round(((now - before) / before) * 100);
  if (pct === 0) return { text: "same as day before", tone: "flat" };
  return { text: `${pct > 0 ? "+" : ""}${pct}% vs day before`, tone: pct > 0 ? "up" : "down" };
}

const pctText = (n: number, of: number) => (of ? `${((n / of) * 100).toFixed(n / of < 0.1 && n > 0 ? 1 : 0)}%` : "0%");

function Tile({ label, value, sub, tone }: { label: string; value: string; sub?: string | null; tone?: "error" | "warn" }) {
  return (
    <div className="min-w-0 rounded-md border border-border bg-bg-input px-3 py-2">
      <p className="truncate text-xs text-text-dim">{label}</p>
      <p className={"mt-1 text-lg font-bold " + (tone === "error" ? "text-red" : tone === "warn" ? "text-yellow" : "text-text")} style={{ lineHeight: 1 }}>{value}</p>
      <p className="mt-1 truncate text-xs text-text-muted">{sub || " "}</p>
    </div>
  );
}

function HourlyBars({ hours }: { hours: Hour[] }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const max = Math.max(1, ...hours.map((h) => h.requests));
  const h = hovered === null ? null : hours[hovered];
  const label = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return (
    <div>
      <div className="flex items-end" style={{ height: 72, gap: 2 }} onMouseLeave={() => setHovered(null)}>
        {hours.map((x, i) => {
          const total = (x.requests / max) * 100;
          const bad = x.requests ? ((x.errors + x.refused) / x.requests) * total : 0;
          return (
            <div key={x.hour} className="flex flex-col justify-end" style={{ flex: 1, height: "100%", cursor: "default" }} onMouseEnter={() => setHovered(i)}>
              <div className={"rounded-sm " + (hovered === i ? "bg-accent" : "bg-accent/45")} style={{ height: `${Math.max(x.requests ? 3 : 1, total - bad)}%` }} />
              {bad > 0 && <div className="bg-red" style={{ height: `${Math.max(2, bad)}%` }} />}
            </div>
          );
        })}
      </div>
      <div className="mt-1 flex justify-between text-xs text-text-dim">
        {h ? (
          <span className="text-text-muted">{label(h.hour)}: {h.requests.toLocaleString()} requests{h.errors ? `, ${h.errors} server errors` : ""}{h.refused ? `, ${h.refused} refused` : ""}</span>
        ) : <>
          <span>{hours[0] ? label(hours[0].hour) : ""}</span>
          <span>Now</span>
        </>}
      </div>
    </div>
  );
}

export default function ApiTrafficWidget(props: WidgetHostProps) {
  const w = useWidgetData<TrafficResponse>(props, "traffic", 60000);
  const d = w.data;
  const full = props.widgetSize === "full";
  const maxRows = full ? 10 : 5;
  return (
    <WidgetFrame p={props} title="API traffic" subtitle={`Last 24 hours${isGlobal(props) && !w.selected ? " across projects" : ""}`}
      link={headerLink(props, w.selected)} linkLabel="API Gateway"
      projects={w.projects} selected={w.selected} onSelect={w.select}
      error={w.error} loading={!d} hasData={!!d} onRetry={w.reload}>
      {d && (
        <div className="px-4 py-3 space-y-4">
          <div style={{ display: "grid", gridTemplateColumns: `repeat(${full ? 4 : 2}, minmax(0, 1fr))`, gap: 8 }}>
            <Tile label="Requests" value={compactNumber(d.totals.requests)} sub={change(d.totals.requests, d.previous.requests)?.text} />
            <Tile label="Server errors" value={pctText(d.totals.errors, d.totals.requests)} sub={`${d.totals.errors.toLocaleString()} 5xx responses`}
              tone={d.totals.requests && d.totals.errors / d.totals.requests > 0.05 ? "error" : d.totals.errors ? "warn" : undefined} />
            <Tile label="p95 latency" value={d.totals.p95_ms ? `${d.totals.p95_ms} ms` : "—"} sub={d.previous.p95_ms ? `${d.previous.p95_ms} ms the day before` : null} />
            <Tile label="Refused" value={compactNumber(d.totals.refused)} sub="401, 403 and 429" tone={d.totals.refused ? "warn" : undefined} />
          </div>

          <HourlyBars hours={d.hourly} />

          <div>
            <p className="text-xs font-semibold text-text">By API</p>
            {d.apis.length === 0 ? (
              <p className="mt-1 text-xs text-text-dim">No APIs yet.</p>
            ) : (
              <ul className="mt-1 divide-y divide-border">
                {d.apis.slice(0, maxRows).map((a) => (
                  <li key={`${a.project_id}:${a.api_id}`}>
                    <a href={panelLink(props, a.project_id, a.api_id)} className="flex items-center gap-2 py-2 hover:bg-bg-hover" style={{ minWidth: 0 }}>
                      <span className="min-w-0" style={{ flex: 1 }}>
                        <span className="block truncate text-xs font-semibold text-text">{a.name || a.slug}</span>
                        <span className="block truncate text-xs text-text-dim font-mono">/{a.slug}</span>
                      </span>
                      <ProjectTag p={props} id={a.project_id} name={a.project_name} />
                      {a.errors > 0 && <span className="text-xs text-red" style={{ flexShrink: 0 }}>{pctText(a.errors, a.requests)} errors</span>}
                      {a.p95_ms > 0 && full && <span className="text-xs text-text-dim" style={{ flexShrink: 0, minWidth: 64, textAlign: "right" }}>p95 {a.p95_ms} ms</span>}
                      <span className="text-xs font-semibold text-text" style={{ flexShrink: 0, minWidth: 48, textAlign: "right" }}>{compactNumber(a.requests)}</span>
                    </a>
                  </li>
                ))}
              </ul>
            )}
            {d.apis.length > maxRows && <p className="mt-1 text-xs text-text-dim">and {d.apis.length - maxRows} more</p>}
          </div>
        </div>
      )}
    </WidgetFrame>
  );
}
