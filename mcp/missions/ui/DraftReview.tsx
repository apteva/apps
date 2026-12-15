import { PeriodSummary, Objectives, type Plan } from "./Oversight";
import { useState } from "react";
import { reviewDraft, type MissionScope } from "./launch";

export interface Draft extends Plan {
  id: number;
  created_by_agent?: number;
  status: "draft";
  draft_revision: string;
  lead_name: string;
  judge_name: string;
  lead_agent_id: number;
  judge_agent_id: number;
  title: string;
  outcome: string;
  checks: { statement: string; weight: number }[];
  approvals: string[];
  max_agents: number;
  hours: number;
  budget_usd: number;
  keep_team: boolean;
  budget: { budget_tokens: number; hard_stop: boolean; pace_amount: number; pace_unit: string; pace_window: string };
}

export function DraftReview({ scope, drafts, onChange, onEdit }: {
  scope: MissionScope;
  drafts: Draft[];
  onChange: () => void;
  onEdit?: (draft: Draft) => void;
}) {
  const [pending, setPending] = useState("");
  const [notice, setNotice] = useState("");

  async function review(draft: Draft, action: "discard" | "launch") {
    setPending(draft.draft_revision);
    setNotice("");
    try {
      await reviewDraft(scope, draft.id, draft.draft_revision, action, draft.lead_agent_id === 0);
      setNotice(action === "launch" ? "Mission launched." : "Draft cancelled.");
    } catch (e) {
      setNotice(e instanceof Error ? e.message : "Review failed");
    } finally {
      await onChange();
      setPending("");
    }
  }

  return (
    <>
      {notice && (
        <p role="status" className="text-sm text-text">
          {notice}
        </p>
      )}
      {drafts.map((p) => (
        <section key={p.id} className="space-y-3 rounded-xl border border-border p-3 text-xs text-text">
          <div className="text-accent font-medium">Draft · Mission #{p.id}</div>
          {p.title && p.title !== p.outcome && <h3 className="text-sm font-semibold">{p.title}</h3>}
          <p>{p.outcome}</p>
          <div className="text-text-muted">
            {p.lead_agent_id === p.judge_agent_id ? `Lead and reviewer · ${p.lead_name}` : `Lead · ${p.lead_name} · Reviewer · ${p.judge_name}`}
          </div>
          {p.lead_agent_id === 0 && (
            <p>Launch creates one Manager in cautious mode with Missions, A2A if available, and permission to list apps, inspect agents, create and start specialists and send them messages. Manager can assign project apps to specialists.</p>
          )}
          {!!p.predecessor_mission_id && <p>Follow-up to #{p.predecessor_mission_id}</p>}
          {!!p.parent_mission_id && <p>Initiative for #{p.parent_mission_id}</p>}
          {p.mode==="continuous" ? <><strong>Continuous oversight</strong><p>Automatic review recovery {p.review_policy?.auto_recovery === false ? "off" : "on"}</p><Objectives m={p}/></> : <ol className="space-y-1 list-decimal pl-4">
            {p.checks.map((c, i) => (
              <li key={i}>
                {c.statement}
                {c.weight !== 1 && " · weight " + c.weight}
              </li>
            ))}
          </ol>}
          <p>
            Up to {p.max_agents} new {p.max_agents === 1 ? "specialist" : "specialists"} · {p.hours ? p.hours+" h from launch" : "No deadline"} · {p.keep_team ? "Keep team" : "Request team cleanup"}
          </p>
          <p>
            {p.budget_usd > 0 && "$" + p.budget_usd + " measured spend · "}
            {p.budget.budget_tokens > 0 && p.budget.budget_tokens.toLocaleString() + " tokens · "}
            {p.budget_usd > 0 || p.budget.budget_tokens > 0
              ? p.budget.hard_stop ? "Wait at measured limit · Calls can exceed it" : "Advisory budget"
              : p.recurring_budget?"Usage tracked":"Usage tracked · No budget limit"}
          </p>
          <PeriodSummary cap={p.recurring_budget}/>
          {p.budget.pace_amount > 0 && (
            <p>
              {p.budget.pace_amount} {p.budget.pace_unit} per {p.budget.pace_window}
            </p>
          )}
          {!!p.approvals?.length && <p>Ask first · {p.approvals.join(", ")}</p>}
          <p className="text-text-muted">
            {p.created_by_agent ? `Ask the author to revise mission #${p.id} before launching.` : "Edit this draft in Missions before launching."}
          </p>
          <div className="flex flex-wrap gap-2">
            <button
              disabled={!!pending}
              className="rounded-lg bg-accent px-3 py-2 text-bg disabled:opacity-50"
              onClick={() => review(p, "launch")}
            >
              {p.lead_agent_id === 0 ? "Create Manager and launch" : "Launch mission"}
            </button>
            {onEdit && <button disabled={!!pending} className="rounded-lg border border-border px-3 py-2" onClick={() => onEdit(p)}>Edit draft</button>}
            <button
              disabled={!!pending}
              className="rounded-lg border border-border px-3 py-2"
              onClick={() => review(p, "discard")}
            >
              Cancel draft
            </button>
          </div>
        </section>
      ))}
    </>
  );
}
