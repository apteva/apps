import { PeriodSummary, type Usage, Health, type Plan } from "./Oversight";
import { DraftReview, type Draft } from "./DraftReview";
import { useCallback, useEffect, useRef, useState } from "react";

interface HostProps {
  appName: string;
  installId: number;
  projectId: string;
  eventRevision?: number;
  widgetActions?: { dispatch: (action: { type: "ask_helper"; prompt: string }) => void };
}

interface Mission extends Plan {
  id: number;
  title: string;
  status: string;
  budget_usd: number;
  spent_usd: number;
  spend_known: boolean;
  spend_unpriced?: boolean;
  percent: number;
  budget?: { recurring?:Usage; measured: boolean; used_percent: number; tokens_used: number; over: boolean };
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
  const [outcome, setOutcome] = useState("");
  const ask = () =>
    props.widgetActions?.dispatch({
      type: "ask_helper",
      prompt:
        "Prepare a new mission draft" +
        " in this project. " +
        (outcome.trim() ? "Outcome: " + outcome.trim() : "") +
        " Use continuous mode with objectives for ongoing responsibility. Agree checks and a deadline for finite work. Confirm approvals and team size. Track usage without a budget, pace or hard stop unless I request one. Use mission_preview even if no agents exist. Propose a Manager at launch if needed. The lead reviews by default. Wait for my approval in Missions.",
    });
  const [missions, setMissions] = useState<(Mission | Draft)[] | null>(null);
  const drafts = (missions || []).filter((m): m is Draft => m.status === "draft");
  const launched = (missions || []).filter((m): m is Mission => m.status !== "draft");
  const [error, setError] = useState("");

  const revision = useRef(0);
  const load = useCallback(async () => {
    const current = ++revision.current;
    const query = new URLSearchParams({
      install_id: String(props.installId),
      project_id: props.projectId,
      status: "draft,running,waiting,paused",
    });
    try {
      const response = await fetch(`/api/apps/${encodeURIComponent(props.appName || "missions")}/missions?${query}`, {
        credentials: "same-origin",
      });
      if (!response.ok) throw new Error(`Request failed (${response.status})`);
      const data = await response.json();
      if (current !== revision.current) return;
      setMissions(data.missions || []);
      setError("");
    } catch (reason) {
      if (current !== revision.current) return;
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [props.appName, props.installId, props.projectId]);

  useEffect(() => {
    setMissions(null);
    setOutcome("");
    return () => {
      revision.current++;
    };
  }, [load]);
  useEffect(() => {
    load();
    const timer = setInterval(load, 30000);
    return () => clearInterval(timer);
  }, [load, props.eventRevision]);

  return (
    <div className="flex h-full flex-col gap-3 overflow-y-auto p-4">
      <div className="text-sm font-semibold text-text">Missions</div>
      {props.widgetActions && (
        <div className="space-y-2">
          <textarea
            className="w-full rounded-lg border border-border bg-bg-input px-3 py-2 text-sm text-text"
            aria-label="Desired outcome"
            rows={2}
            maxLength={1500}
            placeholder="What should the team achieve?"
            value={outcome}
            onChange={(e) => setOutcome(e.target.value)}
          />
          <button
            className="rounded-lg border border-border px-3 py-2 text-xs font-medium text-text"
            onClick={ask}
          >
            Plan with Helper
          </button>
        </div>
      )}
      <DraftReview key={props.installId + ":" + props.projectId} scope={props} onChange={load} drafts={drafts} />
      {error && <div className="text-xs text-error">{error}</div>}
      {missions !== null && missions.length === 0 && !error && !props.widgetActions && (
        <div className="text-xs text-text-dim">
          Describe an outcome to Apteva Helper and ask for a mission preview. Review it here before launching.
        </div>
      )}
      {launched.map((mission) => {
        const used = mission.budget?.measured
          ? mission.budget.used_percent
          : mission.spend_known && mission.budget_usd > 0
            ? Math.round((mission.spent_usd / mission.budget_usd) * 100)
            : null;
        return (
          <div key={mission.id} className="space-y-1.5">
            <div className="flex items-baseline gap-2">
              <span className="min-w-0 flex-1 truncate text-sm text-text">{mission.title}</span>
              <span className={`text-xs ${statusTone[mission.status] || "text-text-muted"}`}>
                {statusLabel[mission.status] || mission.status}
              </span>
            </div>
            {mission.mode==="continuous" ? <Health m={mission}/> : <Bar value={mission.percent} tone="bg-green" />}
            <PeriodSummary cap={mission.recurring_budget} usage={mission.budget?.recurring}/>
            <div className="flex justify-between text-xs text-text-dim">
              {mission.mode!=="continuous" && <span>{mission.percent}% done</span>}
              <span>
                {used === null
                  ? mission.budget?.tokens_used
                    ? mission.budget.tokens_used.toLocaleString() + " tokens"
                    : mission.spend_known
                      ? `$${mission.spent_usd.toFixed(2)} spent`
                      : mission.spend_unpriced
                        ? "Spend not measured"
                        : "No spend yet"
                  : `${used}% of budget`}
              </span>
            </div>
          </div>
        );
      })}
    </div>
  );
}
