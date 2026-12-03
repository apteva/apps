import { ProjectTag, WidgetFrame, headerLink, isGlobal, panelLink, useWidgetData, type WidgetEnvelope, type WidgetHostProps } from "./parts/widgetkit";

interface Item {
  kind: string; severity: "error" | "warn" | "info";
  project_id: string; project_name?: string; api_id: number; api_name: string;
  title: string; detail?: string; tab: string;
}
interface AttentionResponse extends WidgetEnvelope { items: Item[]; count: number }

const TONE: Record<Item["severity"], string> = { error: "bg-red", warn: "bg-yellow", info: "bg-blue" };
const ACTION: Record<string, string> = { logs: "Logs", stages: "Stages", keys: "Keys", settings: "Settings" };

const CheckCircle = () => (
  <svg width={22} height={22} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <circle cx="12" cy="12" r="10" /><path d="m8 12 3 3 5-6" />
  </svg>
);

export default function ApiAttentionWidget(props: WidgetHostProps) {
  const w = useWidgetData<AttentionResponse>(props, "attention", 120000);
  const d = w.data;
  const limit = props.widgetSize === "full" ? 20 : 8;
  const errors = d?.items.filter((i) => i.severity === "error").length || 0;
  const subtitle = !d ? "" : d.count === 0 ? "Nothing to act on" : `${d.count} item${d.count === 1 ? "" : "s"}${errors ? `, ${errors} failing` : ""}${isGlobal(props) && !w.selected ? " across projects" : ""}`;
  return (
    <WidgetFrame p={props} title="APIs: needs attention" subtitle={subtitle}
      link={headerLink(props, w.selected)} linkLabel="API Gateway"
      projects={w.projects} selected={w.selected} onSelect={w.select}
      error={w.error} loading={!d} hasData={!!d} onRetry={w.reload}>
      {d && (d.items.length === 0 ? (
        <div className="flex flex-col items-center justify-center gap-2 px-4 py-6 text-center" style={{ minHeight: 140 }}>
          <span className="text-green"><CheckCircle /></span>
          <p className="text-sm font-semibold text-text">All APIs healthy</p>
          <p className="text-xs text-text-dim">No server errors, refusal bursts, stale stages, pending addresses or expiring keys.</p>
        </div>
      ) : (
        <ul className="divide-y divide-border">
          {d.items.slice(0, limit).map((it, i) => (
            <li key={`${it.kind}:${it.project_id}:${it.api_id}:${i}`}>
              <a href={panelLink(props, it.project_id, it.api_id, it.tab)} className="flex items-start gap-3 px-4 py-2 hover:bg-bg-hover">
                <span className={"rounded-full " + TONE[it.severity]} style={{ width: 8, height: 8, marginTop: 5, flexShrink: 0 }} aria-label={it.severity} />
                <span className="min-w-0" style={{ flex: 1 }}>
                  <span className="block truncate text-xs font-semibold text-text font-mono" title={it.title}>{it.title}</span>
                  <span className="block truncate text-xs text-text-dim" title={it.detail}>{it.api_name}{it.detail ? ` · ${it.detail}` : ""}</span>
                </span>
                <ProjectTag p={props} id={it.project_id} name={it.project_name} />
                <span className="text-xs text-text-muted" style={{ flexShrink: 0 }}>{ACTION[it.tab] || "Open"}</span>
              </a>
            </li>
          ))}
          {d.items.length > limit && <li className="px-4 py-2 text-xs text-text-dim">and {d.items.length - limit} more</li>}
        </ul>
      ))}
    </WidgetFrame>
  );
}
