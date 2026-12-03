import { useMemo } from "react";
import {
  apiURL,
  formatBytes,
  formatRate,
  formatUptime,
  healthLabel,
  machineKind,
  MeterBar,
  pageLink,
  relativeTime,
  sampleIsCurrent,
  settingBool,
  settingNumber,
  StatusDot,
  usePolled,
  WidgetFrame,
  WidgetMessage,
  type SummaryResponse,
  type WidgetHostProps,
  type WidgetInstance,
} from "./widget-common";

// Machines: every registered machine with its health and core metrics,
// problems first.

export function machinesShown(instances: WidgetInstance[], problemsOnly: boolean, limit: number): { shown: WidgetInstance[]; hidden: number } {
  const filtered = problemsOnly ? instances.filter((i) => i.health !== "ok" && i.health !== "pending") : instances;
  return { shown: filtered.slice(0, limit), hidden: Math.max(0, filtered.length - limit) };
}

export function machineSubtitle(inst: WidgetInstance, now = Date.now()): string {
  if (inst.health === "offline") return `Offline · last seen ${relativeTime(inst.last_seen_at, now)}`;
  if (inst.health === "error") return inst.error || "Error";
  if (inst.health === "pending") return inst.reasons?.[0] || "Starting";
  if (!inst.metrics) {
    return inst.monitoring === "disabled" ? "Monitoring off" : "Waiting for metrics";
  }
  if (!sampleIsCurrent(inst.metrics)) {
    return `Last metrics ${relativeTime(now - (inst.metrics.sample_age_ms || 0), now)}`;
  }
  const parts: string[] = [];
  if (inst.region) parts.push(inst.region);
  if (inst.size) parts.push(inst.size);
  parts.push(`up ${formatUptime(inst.metrics.uptime_s)}`);
  return parts.join(" · ");
}

function MachineRow({ inst, props, full }: { inst: WidgetInstance; props: WidgetHostProps; full: boolean }) {
  const m = inst.metrics;
  const live = !!m && sampleIsCurrent(m) && inst.health !== "offline" && inst.health !== "error" && inst.health !== "pending";
  const statusTitle = [healthLabel[inst.health], ...(inst.reasons || [])].join(" · ");
  return (
    <a href={pageLink(props, inst.id)} className="block px-4 py-2.5 border-b border-border hover:bg-bg-hover">
      <div className="flex items-center gap-2 min-w-0">
        <StatusDot health={inst.health} title={statusTitle} />
        <span className="text-sm font-medium truncate">{inst.name}</span>
        <span className="text-xs text-text-dim flex-shrink-0">{machineKind(inst)}</span>
        {inst.reasons && inst.reasons.length > 0 && inst.health !== "offline" && inst.health !== "pending" && (
          <span className="ml-auto text-xs truncate" style={{ color: inst.health === "warning" ? "#f59e0b" : "#ef4444" }}>
            {inst.reasons.join(" · ")}
          </span>
        )}
      </div>
      <div className="text-xs text-text-muted truncate" style={{ marginLeft: 16 }}>{machineSubtitle(inst)}</div>
      {live && m && (
        <div style={{ marginLeft: 16, marginTop: 6, display: "grid", gridTemplateColumns: full ? "repeat(5, minmax(0, 1fr))" : "repeat(3, minmax(0, 1fr))", gap: 12 }}>
          <MeterBar label="CPU" pct={m.cpu_pct} detail={`${Math.round(m.cpu_pct)}%${m.cores ? ` of ${m.cores} cores` : ""}, load ${m.load_1.toFixed(2)}`} />
          <MeterBar label="Memory" pct={m.mem_pct} detail={`${formatBytes(m.mem_used_bytes)} of ${formatBytes(m.mem_total_bytes)}`} />
          <MeterBar label="Disk" pct={m.disk_pct} detail={`${formatBytes(m.disk_used_bytes)} of ${formatBytes(m.disk_total_bytes)}${m.disk_mount ? ` on ${m.disk_mount}` : ""}`} />
          {full && (
            <>
              <div className="min-w-0 text-xs">
                <div className="text-text-dim">Load</div>
                <div className="text-text-muted" style={{ fontVariantNumeric: "tabular-nums" }}>{m.load_1.toFixed(2)}{m.cores ? ` / ${m.cores}` : ""}</div>
              </div>
              <div className="min-w-0 text-xs">
                <div className="text-text-dim">Network</div>
                <div className="text-text-muted truncate" style={{ fontVariantNumeric: "tabular-nums" }}>↓ {formatRate(m.rx_bps)} ↑ {formatRate(m.tx_bps)}</div>
              </div>
            </>
          )}
        </div>
      )}
    </a>
  );
}

export default function InstancesMachinesWidget(props: WidgetHostProps) {
  const full = props.widgetSize === "full";
  const problemsOnly = settingBool(props.widgetSettings, "problems_only", false);
  const limit = full ? 50 : settingNumber(props.widgetSettings, "max_machines", 6, 1, 50);
  const { data, error, loading } = usePolled<SummaryResponse>(apiURL(props, "instances-summary"), 30000, props.eventRevision);
  const view = useMemo(() => machinesShown(data?.instances || [], problemsOnly, limit), [data, problemsOnly, limit]);
  const counts = data?.counts;
  const aside = counts ? (
    <span className="text-xs text-text-muted">
      {counts.total} {counts.total === 1 ? "machine" : "machines"} · {counts.online} online
      {counts.offline > 0 ? ` · ${counts.offline} offline` : ""}
      {counts.problems > 0 ? ` · ${counts.problems} need attention` : ""}
      {counts.removing ? ` · ${counts.removing} being removed` : ""}
    </span>
  ) : null;
  return (
    <WidgetFrame title="Machines" link={pageLink(props)} linkLabel="All machines" aside={full ? aside : undefined}>
      {!full && aside && <div className="px-4 pt-2">{aside}</div>}
      {loading && !data ? (
        <WidgetMessage>Loading machines…</WidgetMessage>
      ) : error && !data ? (
        <WidgetMessage error>{error}</WidgetMessage>
      ) : view.shown.length === 0 ? (
        <WidgetMessage>{problemsOnly && (data?.instances.length || 0) > 0 ? "All machines are healthy." : "No machines yet."}</WidgetMessage>
      ) : (
        <div>
          {view.shown.map((inst) => <MachineRow key={inst.id} inst={inst} props={props} full={full} />)}
          {view.hidden > 0 && (
            <a href={pageLink(props)} className="block px-4 py-2 text-center text-xs text-text-muted hover:bg-bg-hover hover:text-text">
              {view.hidden} more {view.hidden === 1 ? "machine" : "machines"}
            </a>
          )}
        </div>
      )}
    </WidgetFrame>
  );
}
