import { useCallback, useEffect, useState } from "react";

interface HostProps {
  appName: string;
  installId: number;
  projectId: string;
  eventRevision?: number;
}

interface Mission {
  id: number;
  title: string;
  status: string;
  budget_usd: number;
  spent_usd: number;
  spend_known: boolean;
  spend_unpriced?: boolean;
  percent: number;
  budget?: { measured: boolean; used_percent: number; tokens_used: number; over: boolean };
}

const statusLabel: Record<string, string> = { running: "Running", waiting: "Waiting for you", paused: "Paused" };
const statusTone: Record<string, string> = { running: "text-accent", waiting: "text-warn", paused: "text-text-muted" };

function Bar({ value, tone }: { value: number; tone: string }) {
  return (
    <div className="h-1.5 w-full overflow-hidden rounded bg-bg-input">
      <div className={`h-full rounded ${tone}`} style={{ width: `${Math.max(0, Math.min(100, value))}%` }} />
    </div>
  );
}

export default function MissionWidget(props: HostProps) {
  const [missions, setMissions] = useState<Mission[] | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    const query = new URLSearchParams({ install_id: String(props.installId), project_id: props.projectId, status: "running,waiting,paused" });
    try {
      const response = await fetch(`/api/apps/${encodeURIComponent(props.appName || "missions")}/missions?${query}`, { credentials: "same-origin" });
      if (!response.ok) throw new Error(`Request failed (${response.status})`);
      const data = await response.json();
      setMissions(data.missions || []);
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [props.appName, props.installId, props.projectId]);

  useEffect(() => {
    load();
    const timer = setInterval(load, 30000);
    return () => clearInterval(timer);
  }, [load, props.eventRevision]);

  return (
    <div className="flex h-full flex-col gap-3 overflow-y-auto p-4">
      <div className="text-sm font-semibold text-text">Missions</div>
      {error && <div className="text-xs text-error">{error}</div>}
      {missions !== null && missions.length === 0 && !error && <div className="text-xs text-text-dim">No mission is running.</div>}
      {(missions || []).map((mission) => {
        const used = mission.budget?.measured ? mission.budget.used_percent : mission.spend_known && mission.budget_usd > 0 ? Math.round((mission.spent_usd / mission.budget_usd) * 100) : null;
        return (
          <div key={mission.id} className="space-y-1.5">
            <div className="flex items-baseline gap-2">
              <span className="min-w-0 flex-1 truncate text-sm text-text">{mission.title}</span>
              <span className={`text-xs ${statusTone[mission.status] || "text-text-muted"}`}>{statusLabel[mission.status] || mission.status}</span>
            </div>
            <Bar value={mission.percent} tone="bg-green" />
            <div className="flex justify-between text-xs text-text-dim">
              <span>{mission.percent}% done</span>
              <span>{used === null ? (mission.spend_known ? `$${mission.spent_usd.toFixed(2)} spent` : (mission.spend_unpriced ? "Spend not measured" : "No spend yet")) : `${used}% of budget`}</span>
            </div>
          </div>
        );
      })}
    </div>
  );
}
