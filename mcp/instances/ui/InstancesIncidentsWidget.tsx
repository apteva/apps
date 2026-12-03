import { useMemo } from "react";
import {
  apiURL,
  formatDuration,
  healthLabel,
  pageLink,
  relativeTime,
  settingNumber,
  StatusDot,
  usePolled,
  WidgetFrame,
  WidgetMessage,
  type IncidentsResponse,
  type SummaryResponse,
  type WidgetHostProps,
  type WidgetIncident,
  type WidgetInstance,
} from "./widget-common";

// Incidents: CPU spikes recorded on any machine, plus machines that are down
// right now (offline, in error, or with a failing collector).

export function attentionMachines(instances: WidgetInstance[]): WidgetInstance[] {
  return instances.filter((i) => i.health === "offline" || i.health === "error" || i.monitoring === "error" || i.monitoring === "stale");
}

export function attentionText(inst: WidgetInstance, now = Date.now()): string {
  if (inst.health === "offline") return `Offline since ${relativeTime(inst.last_seen_at, now)}`;
  if (inst.health === "error") return inst.error || "In error";
  if (inst.monitoring === "error") return "Monitoring collector failing";
  return "Metrics stale";
}

// Core incidents are about one busy core: show that core's peak too.
export function incidentPeak(ev: Pick<WidgetIncident, "peak" | "core_peak" | "reason">): string {
  const cpu = `CPU peak ${Math.round(ev.peak)}%`;
  return ev.reason.startsWith("Core") && ev.core_peak > 0 ? `${cpu} · busiest core ${Math.round(ev.core_peak)}%` : cpu;
}

export function incidentSummary(incidents: WidgetIncident[], hours: number, total = incidents.length): string {
  const open = incidents.filter((i) => i.open).length;
  const window = hours === 24 ? "24 h" : hours % 24 === 0 ? `${hours / 24} d` : `${hours} h`;
  if (total === 0) return `No CPU spikes in ${window}`;
  const shown = total > incidents.length ? ` · latest ${incidents.length} shown` : "";
  return `${total} ${total === 1 ? "spike" : "spikes"} in ${window}${open ? ` · ${open} ongoing` : ""}${shown}`;
}

function IncidentRow({ ev, props, now }: { ev: WidgetIncident; props: WidgetHostProps; now: number }) {
  return (
    <a href={pageLink(props, ev.instance_id)} className="block px-4 py-2.5 border-b border-border hover:bg-bg-hover">
      <div className="flex items-center gap-2 min-w-0">
        <StatusDot health={ev.open ? "critical" : "warning"} title={ev.open ? "Ongoing" : "Ended"} />
        <span className="text-sm font-medium truncate">{ev.instance_name}</span>
        <span className="text-xs text-text-muted truncate">{ev.reason}</span>
        <span className="ml-auto text-xs text-text-dim flex-shrink-0">{relativeTime(ev.start, now)}</span>
      </div>
      <div className="text-xs text-text-muted truncate" style={{ marginLeft: 16 }}>
        {incidentPeak(ev)} · {ev.open ? "ongoing for " : "lasted "}{formatDuration(ev.duration_ms)}
        {ev.top_process ? ` · top: ${ev.top_process} (${Math.round(ev.top_process_cpu || 0)}%)` : ""}
      </div>
    </a>
  );
}

export default function InstancesIncidentsWidget(props: WidgetHostProps) {
  const full = props.widgetSize === "full";
  const hours = settingNumber(props.widgetSettings, "hours", 24, 1, 720);
  const limit = full ? 50 : settingNumber(props.widgetSettings, "max_incidents", 6, 1, 50);
  const incidents = usePolled<IncidentsResponse>(apiURL(props, "instances-incidents", { hours: String(hours), limit: String(limit) }), 60000, props.eventRevision);
  const summary = usePolled<SummaryResponse>(apiURL(props, "instances-summary"), 60000, props.eventRevision);
  const down = useMemo(() => attentionMachines(summary.data?.instances || []), [summary.data]);
  const now = Date.now();
  const list = incidents.data?.incidents || [];
  const loading = incidents.loading && !incidents.data;
  return (
    <WidgetFrame title="Machine incidents" link={pageLink(props)} linkLabel="All machines">
      {down.length > 0 && (
        <div className="border-b border-border">
          {down.map((inst) => (
            <a key={inst.id} href={pageLink(props, inst.id)} className="flex items-center gap-2 px-4 py-2 hover:bg-bg-hover">
              <StatusDot health={inst.health === "offline" || inst.health === "error" ? inst.health : "warning"} title={healthLabel[inst.health]} />
              <span className="text-sm font-medium truncate">{inst.name}</span>
              <span className="text-xs text-text-muted truncate">{attentionText(inst, now)}</span>
            </a>
          ))}
        </div>
      )}
      <div className="px-4 pt-2 pb-1 text-xs text-text-dim">{incidents.data ? incidentSummary(list, incidents.data.hours, incidents.data.total) : ""}</div>
      {loading ? (
        <WidgetMessage>Loading incidents…</WidgetMessage>
      ) : incidents.error && !incidents.data ? (
        <WidgetMessage error>{incidents.error}</WidgetMessage>
      ) : list.length === 0 ? (
        down.length === 0 ? <WidgetMessage>All quiet: no spikes and every machine is up.</WidgetMessage> : null
      ) : (
        <div>{list.map((ev) => <IncidentRow key={`${ev.instance_id}:${ev.id}`} ev={ev} props={props} now={now} />)}</div>
      )}
    </WidgetFrame>
  );
}
