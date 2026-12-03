import { ProjectTag, WidgetFrame, headerLink, isGlobal, panelLink, useWidgetData, type WidgetEnvelope, type WidgetHostProps } from "./parts/widgetkit";
import { MethodBadge, Pill, relTime } from "./parts/ui";
import { statusTone } from "./parts/format";

interface Row {
  id: number; project_id: string; project_name?: string; api_id: number; api_name: string; api_slug: string;
  method: string; path: string; status_code: number; duration_ms: number; subject?: string; auth_kind?: string; created_at: string;
}
interface RecentResponse extends WidgetEnvelope { requests: Row[]; count: number }

export default function ApiRecentWidget(props: WidgetHostProps) {
  const full = props.widgetSize === "full";
  const w = useWidgetData<RecentResponse>(props, "recent", 10000, { limit: "20" });
  const d = w.data;
  return (
    <WidgetFrame p={props} title="Live API requests" subtitle={`Newest first, refreshed every 10 seconds${isGlobal(props) && !w.selected ? " · all projects" : ""}`}
      link={headerLink(props, w.selected, "logs")} linkLabel="Logs"
      projects={w.projects} selected={w.selected} onSelect={w.select}
      error={w.error} loading={!d} hasData={!!d} onRetry={w.reload}>
      {d && (d.requests.length === 0 ? (
        <p className="px-4 py-6 text-xs text-text-dim">No requests yet. Calls through the gateway show up here.</p>
      ) : (
        <ul className="divide-y divide-border">
          {d.requests.map((r) => (
            <li key={r.id}>
              <a href={panelLink(props, r.project_id, r.api_id, "logs")} className="flex items-center gap-2 px-4 py-2 hover:bg-bg-hover">
                <span className="text-xs text-text-dim" style={{ width: 64, flexShrink: 0 }} title={r.created_at}>{relTime(r.created_at)}</span>
                <span style={{ flexShrink: 0 }}><Pill tone={statusTone(r.status_code)}>{r.status_code}</Pill></span>
                <span style={{ flexShrink: 0 }}><MethodBadge method={r.method} /></span>
                <span className="min-w-0" style={{ flex: 1 }}>
                  <span className="block truncate text-xs text-text font-mono" title={r.path}>{r.path}</span>
                  <span className="block truncate text-xs text-text-dim">{r.api_name || r.api_slug || "no API matched"}{full && (r.subject || r.auth_kind) ? ` · ${r.subject || r.auth_kind}` : ""}</span>
                </span>
                <ProjectTag p={props} id={r.project_id} name={r.project_name} />
                <span className="text-xs text-text-muted" style={{ flexShrink: 0, minWidth: 52, textAlign: "right" }}>{r.status_code === 101 ? "stream" : `${r.duration_ms} ms`}</span>
              </a>
            </li>
          ))}
        </ul>
      ))}
    </WidgetFrame>
  );
}
