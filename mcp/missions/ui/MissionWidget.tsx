import { useCallback, useEffect, useRef, useState } from "react";

interface HostProps {
  appName: string;
  installId: number;
  projectId: string;
  eventRevision?: number;
  widgetActions?: { dispatch: (action: { type: "ask_helper"; prompt: string }) => void };
}

interface Proposal {
  revision: string;
  lead: string;
  judge: string;
  plan: {
    Title: string;
    Outcome: string;
    Checks: { statement: string; weight: number }[];
    Approvals: string[] | null;
    MaxAgents: number;
    Hours: number;
    BudgetUSD: number;
    KeepTeam: boolean;
    Budget: { BudgetTokens: number; HardStop: boolean; PaceAmount: number; PaceUnit: string; PaceWindow: string };
  };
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
  const [outcome, setOutcome] = useState("");
  const ask = (revision = false) =>
    props.widgetActions?.dispatch({
      type: "ask_helper",
      prompt:
        (revision ? "Revise my proposed mission" : "Prepare a mission preview") +
        " in this project. " +
        (outcome.trim() ? "Outcome: " + outcome.trim() : "") +
        " Ask for missing checks, approvals, team and budget limits, and deadline. Choose the Mission Lead and independent Reviewer. Use mission_preview and wait for me to launch it in Mission progress.",
    });
  const [drafts, setDrafts] = useState<Proposal[]>([]);
  const [pending, setPending] = useState("");
  const [notice, setNotice] = useState("");
  const endpoint =
    "/api/apps/" +
    encodeURIComponent(props.appName || "missions") +
    "/proposals?" +
    new URLSearchParams({ install_id: String(props.installId), project_id: props.projectId });
  const [missions, setMissions] = useState<Mission[] | null>(null);
  const [error, setError] = useState("");

  const revision = useRef(0);
  const load = useCallback(async () => {
    const current = ++revision.current;
    const query = new URLSearchParams({
      install_id: String(props.installId),
      project_id: props.projectId,
      status: "running,waiting,paused",
    });
    try {
      const response = await fetch(`/api/apps/${encodeURIComponent(props.appName || "missions")}/missions?${query}`, {
        credentials: "same-origin",
      });
      if (!response.ok) throw new Error(`Request failed (${response.status})`);
      const data = await response.json();
      if (current !== revision.current) return;
      setMissions(data.missions || []);
      const review = await fetch(endpoint, { credentials: "same-origin" });
      if (!review.ok) throw Error("Mission drafts unavailable (" + review.status + ")");
      const plans = await review.json();
      if (current !== revision.current) return;
      setDrafts(plans);
      setError("");
    } catch (reason) {
      if (current !== revision.current) return;
      setDrafts([]);
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [props.appName, props.installId, props.projectId]);

  useEffect(() => {
    setDrafts([]);
    setMissions(null);
    setNotice("");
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

  async function review(revision: string, action: "discard" | "launch") {
    setPending(revision);
    setNotice("");
    try {
      const r = await fetch(endpoint, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ revision, action }),
      });
      if (!r.ok)
        throw Error(
          r.status === 409
            ? "Draft changed. Review the latest proposal."
            : (await r.json().catch(() => ({}))).error || "Review failed. Refresh to check the mission.",
        );
      setNotice(action === "launch" ? "Mission launched." : "Draft discarded.");
      await load();
    } catch (e) {
      setNotice(e instanceof Error ? e.message : "Review failed");
      await load();
    } finally {
      setPending("");
    }
  }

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
            onClick={() => ask(drafts.length > 0)}
          >
            {drafts.length ? "Revise with Helper" : "Plan with Helper"}
          </button>
        </div>
      )}
      {notice && (
        <p role="status" className="text-sm text-text">
          {notice}
        </p>
      )}
      {drafts.map(({ revision, plan: p, lead, judge }) => (
        <section key={revision} className="space-y-3 rounded-xl border border-border p-3 text-xs text-text">
          <div className="text-accent font-medium">Ready for review</div>
          {p.Title && <h3 className="text-sm font-semibold">{p.Title}</h3>}
          <p>{p.Outcome}</p>
          <div className="text-text-muted">
            Lead · {lead}　 Reviewer · {judge}
          </div>
          <ol className="space-y-1 list-decimal pl-4">
            {p.Checks.map((c, i) => (
              <li key={i}>
                {c.statement}
                {c.weight > 0 && " · weight " + c.weight}
              </li>
            ))}
          </ol>
          <p>
            {p.MaxAgents} agents max · {p.Hours} hours · {p.KeepTeam ? "Keep team" : "Request team cleanup"}
          </p>
          <p>
            {p.BudgetUSD > 0 && "$" + p.BudgetUSD + " measured spend · "}
            {p.Budget.BudgetTokens > 0 && p.Budget.BudgetTokens.toLocaleString() + " tokens · "}
            {p.Budget.HardStop ? "Stop on measured limit" : "Budget target only"}
          </p>
          {p.Budget.PaceAmount > 0 && (
            <p>
              {p.Budget.PaceAmount} {p.Budget.PaceUnit} per {p.Budget.PaceWindow}
            </p>
          )}
          {!!p.Approvals?.length && <p>Ask first · {p.Approvals.join(", ")}</p>}
          <p className="text-text-muted">
            Ask Helper to revise this draft before launching. Drafts expire after 24 hours.
          </p>
          <div className="flex gap-2">
            <button
              disabled={!!pending}
              className="rounded-lg bg-accent px-3 py-2 text-bg disabled:opacity-50"
              onClick={() => review(revision, "launch")}
            >
              Launch mission
            </button>
            <button
              disabled={!!pending}
              className="rounded-lg border border-border px-3 py-2"
              onClick={() => review(revision, "discard")}
            >
              Discard
            </button>
          </div>
        </section>
      ))}
      {error && <div className="text-xs text-error">{error}</div>}
      {missions !== null && missions.length === 0 && drafts.length === 0 && !error && !props.widgetActions && (
        <div className="text-xs text-text-dim">
          Describe an outcome to Apteva Helper and ask for a mission preview. Review it here before launching.
        </div>
      )}
      {(missions || []).map((mission) => {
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
            <Bar value={mission.percent} tone="bg-green" />
            <div className="flex justify-between text-xs text-text-dim">
              <span>{mission.percent}% done</span>
              <span>
                {used === null
                  ? mission.spend_known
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
