import { useEffect, useState } from "react";

export type Policy = {
  auto_recovery?: boolean;
  events?: SourceEvent[];
  daily_at?: string;
  cadence?: string;
  timezone?: string;
  notifications?: string;
  grace_minutes?: number;
  escalate_after_minutes?: number;
};
export type Objective = {
  aggregation?: string;
  measure?: string;
  filters?: string;
  max_source_lag_minutes?: number;
  statement: string;
  source?: string;
  unit?: string;
  window?: string;
  comparison?: string;
  target?: number;
  warning?: number;
};
type Review = {
  trigger?: string;
  corrects?: string;
  decisions?: { reference: string; action: string; status: string; receipt?: string }[];
  agreement_revision: number;
  recorded_at: string;
  decision?: string;
  health?: string;
  summary: string;
  observations?: {
    objective: number;
    health: string;
    value?: number;
    evidence: string;
    period?: string;
    observed_at?: string;
  }[];
};
export type Link = { parent_mission_id?: number; predecessor_mission_id?: number };
export interface Plan extends Link {
  recurring_budget?: Recurring;
  pending_event?: string;
  checkpoints?: { name: string; due_at: string }[];
  mode?: string;
  review_policy?: Policy;
  standing_review_at?: string;
  round?: number;
  agreement_revision?: number;
  objectives?: Objective[];
  max_interval_minutes?: number;
  health?: string;
  freshness?: string;
  next_review_at?: string;
  pending_review?: Review;
  last_review?: Review;
  verified_at?: string;
  review_notice?: number;
  review_recovery?: { attempts: number; last_attempt_at: string; next_attempt_at?: string; agent_id: number };
}
type RecordView = Plan & {
  id: number;
  lead_agent_id: number;
  status: string;
  outcome: string;
  approvals: string[];
  report?: string;
  checks?: { position: number; statement: string; percent: number; reason?: string; evidence?: { body: string }[] }[];
};
export interface Ledger {
  subscription_pending?: boolean;
  trends?: Trend[];
  related?: { id: number; status: string }[];
  reviews?: Review[];
  history?: { revision: number; at: string; action: string; reason: string; prior: RecordView }[];
}
const labels: Record<string, string> = {
  unknown: "Unknown",
  on_track: "On track",
  off_track: "Off track",
  at_risk: "At risk",
};
const comparisons: Record<string, string> = { gte: "≥", gt: ">", lte: "≤", lt: "<" };
const date = (d: string) => new Date(d).toLocaleString();
const field = "w-full rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text";
const button = "rounded border border-border px-3 py-1.5 text-xs text-text hover:bg-bg-hover disabled:opacity-50";
export function RecoverySwitch({ policy, disabled, onChange }: {
  policy?: Policy;
  disabled?: boolean;
  onChange: (enabled: boolean) => void;
}) {
  const enabled = policy?.auto_recovery !== false;
  return (
    <div className="space-y-1">
      <label className="flex items-center gap-2 text-sm text-text">
        <input type="checkbox" checked={enabled} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
        Automatic review recovery
      </label>
      <p className="text-xs text-text-dim">
        {enabled
          ? "Missions asks the responsible agent to catch up on missed reviews. Retries can use model tokens."
          : "Recovery wakes are off. Overdue reviews and operator alerts remain visible."}
      </p>
    </div>
  );
}

export function Health({ m }: { m: Plan }) {
  const tone =
    m.health === "off_track"
      ? "text-error"
      : m.health === "on_track"
        ? "text-green"
        : m.health === "at_risk"
          ? "text-warn"
          : "text-text-muted";
  return (
    <div className="space-y-1 text-xs text-text-dim">
      <strong className={tone}>
        {labels[m.health || "unknown"]} · {m.freshness}
      </strong>
      {m.pending_event && <div>New event · {m.pending_event}</div>}
      {m.pending_review && <div>Awaiting reviewer</div>}
      {m.next_review_at && <div>Review due {date(m.next_review_at)}</div>}
      {m.freshness !== "suspended" &&
        m.checkpoints?.map((cp) => (
          <div key={cp.name}>
            {cp.name} · {date(cp.due_at)}
          </div>
        ))}
      {m.standing_review_at && <div>Standing review {date(m.standing_review_at)}</div>}
      {m.verified_at && <div>Last verified {date(m.verified_at)}</div>}
      {m.review_policy?.auto_recovery === false && <div>Automatic review recovery off</div>}
      {m.review_notice === 2 ? (
        <div className="text-warn">Operator attention needed</div>
      ) : m.review_notice === 1 && (
        <div className="text-warn">
          Review overdue
          {m.review_recovery && m.review_policy?.auto_recovery !== false && (
            <> · Recovery attempt {m.review_recovery.attempts}
              {m.review_recovery.next_attempt_at && <> · Retry due {date(m.review_recovery.next_attempt_at)}</>}
            </>
          )}
        </div>
      )}
    </div>
  );
}
export function Objectives({ m }: { m: Plan }) {
  return (
    <div className="space-y-2 text-sm text-text">
      {m.review_policy && (
        <p className="text-xs text-text-dim">
          {[
            m.review_policy.daily_at && "Daily at " + m.review_policy.daily_at,
            m.review_policy.cadence,
            m.review_policy.timezone,
            m.review_policy.notifications,
          ]
            .filter(Boolean)
            .join(" · ")}
        </p>
      )}
      {m.review_policy?.events?.map((e, i) => (
        <p key={i} className="text-xs text-text-dim">
          Review on {e.topic} from install #{e.source_install_id}
        </p>
      ))}
      {m.objectives?.map((o, i) => {
        const reading = m.last_review?.observations?.find((x) => x.objective === i + 1);
        return (
          <div key={i}>
            <strong>{o.statement}</strong> {o.comparison && comparisons[o.comparison]} {o.target} {o.unit}
            <p className="text-xs text-text-dim">
              {[
                o.source,
                o.measure,
                o.aggregation,
                o.filters,
                o.window,
                o.max_source_lag_minutes && "Fresh within " + o.max_source_lag_minutes + " min",
                o.warning != null && "Warning threshold " + o.warning,
              ]
                .filter(Boolean)
                .join(" · ")}
            </p>
            {reading && (
              <p>
                Last reading · {reading.value} {labels[reading.health]}{" "}
                {reading.observed_at && date(reading.observed_at)}
              </p>
            )}
          </div>
        );
      })}
      <p className="text-xs text-text-dim">
        {m.max_interval_minutes
          ? "Review at least every " + m.max_interval_minutes + " min"
          : "Lead chooses review times"}
      </p>
    </div>
  );
}
export function ObjectiveEditor({
  sourcesURL,
  items,
  set,
  interval,
  setInterval,
  policy,
  setPolicy,
}: {
  sourcesURL: string;
  policy: Policy;
  setPolicy: (v: Policy) => void;
  items: Objective[];
  set: (v: Objective[]) => void;
  interval: number;
  setInterval: (v: number) => void;
}) {
  return (
    <div className="space-y-3 text-xs text-text-muted">
      {items.map((o, i) => {
        const edit = (patch: Partial<Objective>) => set(items.map((old, j) => (j === i ? { ...old, ...patch } : old)));
        return (
          <div className="space-y-2 rounded border border-border p-3" key={i}>
            <div className="flex justify-between">
              Objective {i + 1}
              {items.length > 1 && <button onClick={() => set(items.filter((_, j) => i !== j))}>Remove</button>}
            </div>
            <input
              className={field}
              placeholder="Condition or verification rubric"
              value={o.statement}
              onChange={(e) => edit({ statement: e.target.value })}
            />
            <div className="grid grid-cols-2 gap-2">
              <input
                className={field}
                placeholder="Data source"
                value={o.source || ""}
                onChange={(e) => edit({ source: e.target.value })}
              />
              <input
                className={field}
                placeholder="Measurement window"
                value={o.window || ""}
                onChange={(e) => edit({ window: e.target.value })}
              />
              <input
                className={field}
                type="number"
                min="1"
                placeholder="Max source age (minutes)"
                value={o.max_source_lag_minutes || ""}
                onChange={(e) => edit({ max_source_lag_minutes: +e.target.value || undefined })}
              />
              <select
                className={field}
                value={o.comparison || ""}
                onChange={(e) =>
                  edit(
                    e.target.value
                      ? { comparison: e.target.value }
                      : {
                          comparison: undefined,
                          target: undefined,
                          warning: undefined,
                          unit: undefined,
                          aggregation: undefined,
                        },
                  )
                }
              >
                <option value="">Qualitative</option>
                {Object.entries(comparisons).map(([v, label]) => (
                  <option key={v} value={v}>
                    {label} target
                  </option>
                ))}
              </select>
              <input
                className={field}
                placeholder="Measure and counting method"
                value={o.measure || ""}
                onChange={(e) => edit({ measure: e.target.value })}
              />
              <input
                className={field}
                placeholder="Cohort and exclusions"
                value={o.filters || ""}
                onChange={(e) => edit({ filters: e.target.value })}
              />
              {o.comparison && (
                <>
                  <select
                    className={field}
                    value={o.aggregation || ""}
                    onChange={(e) => edit({ aggregation: e.target.value || undefined })}
                  >
                    <option value="">Direct reading</option>
                    {["sum", "mean", "min", "max", "ratio", "percent"].map((a) => (
                      <option key={a} value={a}>
                        {a}
                      </option>
                    ))}
                  </select>
                  <input
                    type="number"
                    step="any"
                    className={field}
                    placeholder="Target"
                    value={o.target ?? ""}
                    onChange={(e) => edit({ target: e.target.value === "" ? undefined : +e.target.value })}
                  />
                  <input
                    className={field}
                    placeholder="Unit"
                    value={o.unit || ""}
                    onChange={(e) => edit({ unit: e.target.value })}
                  />
                  <input
                    type="number"
                    step="any"
                    className={field}
                    placeholder="Warning (optional)"
                    value={o.warning ?? ""}
                    onChange={(e) => edit({ warning: e.target.value === "" ? undefined : +e.target.value })}
                  />
                </>
              )}
            </div>
          </div>
        );
      })}
      <RecoverySwitch policy={policy} onChange={(auto_recovery) => setPolicy({ ...policy, auto_recovery })} />
      <EventPicker url={sourcesURL} policy={policy} setPolicy={setPolicy} />
      {items.length < 8 && (
        <button className={button} onClick={() => set([...items, { statement: "" }])}>
          Add objective
        </button>
      )}
      <div className="grid grid-cols-2 gap-2">
        <label>
          Review schedule
          <input
            className={field}
            placeholder="Lead decides"
            value={policy.cadence || ""}
            onChange={(e) => setPolicy({ ...policy, cadence: e.target.value })}
          />
        </label>
        <label>
          Local time zone
          <input
            className={field}
            placeholder="Europe/Madrid"
            value={policy.timezone || ""}
            onChange={(e) => setPolicy({ ...policy, timezone: e.target.value })}
          />
        </label>
        <label>
          Daily checkpoint (optional)
          <input
            type="time"
            className={field}
            value={policy.daily_at || ""}
            onChange={(e) => setPolicy({ ...policy, daily_at: e.target.value || undefined })}
          />
        </label>
        <label>
          Overdue after (min)
          <input
            type="number"
            min="1"
            className={field}
            placeholder="2"
            value={policy.grace_minutes || ""}
            onChange={(e) => setPolicy({ ...policy, grace_minutes: +e.target.value || undefined })}
          />
        </label>
        <label>
          Escalate after (min)
          <input
            type="number"
            min="1"
            className={field}
            placeholder={(policy.grace_minutes || 2) >= 15 ? "120" : "15"}
            value={policy.escalate_after_minutes || ""}
            onChange={(e) => setPolicy({ ...policy, escalate_after_minutes: +e.target.value || undefined })}
          />
        </label>
      </div>
      <label className="block">
        Notifications
        <input
          className={field}
          placeholder="Material changes and decisions"
          value={policy.notifications || ""}
          onChange={(e) => setPolicy({ ...policy, notifications: e.target.value })}
        />
      </label>
      <label className="block">
        Maximum minutes between reviews
        <input
          className={field}
          type="number"
          min="1"
          placeholder="Let the lead decide"
          value={interval || ""}
          onChange={(e) => setInterval(+e.target.value)}
        />
      </label>
    </div>
  );
}
export function Reviews({ m, reviews, trends }: { m: Plan; reviews?: Review[]; trends?: Trend[] }) {
  return (
    <div className="space-y-4">
      <Objectives m={m} />
      {trends?.map(
        (t) =>
          m.objectives?.[t.objective - 1] && (
            <MetricHistory key={t.objective} trend={t} objective={m.objectives[t.objective - 1]} />
          ),
      )}
      {m.last_review?.decisions?.map((d) => (
        <p key={d.reference} className="text-xs">
          {d.status} · {d.action} · {d.reference} {d.receipt}
        </p>
      ))}
      <h3 className="text-sm font-semibold">Recent reviews</h3>
      {!reviews?.length && <p className="text-xs text-text-dim">Waiting for the first assessment</p>}
      {reviews?.map((r, i) => (
        <details key={i} className="text-xs text-text-muted">
          <summary className="cursor-pointer">
            v{r.agreement_revision} · {date(r.recorded_at)} · {r.decision || "Assessment"} {labels[r.health || ""]}
          </summary>
          <p className="my-1">
            {r.summary} {r.corrects && " · Corrects " + r.corrects}
          </p>
          {r.decisions?.map((d) => (
            <p key={d.reference}>
              {d.status} · {d.action} · {d.reference} {d.receipt}
            </p>
          ))}
          {r.observations?.map((o) => (
            <p key={o.objective}>
              #{o.objective} · {o.value} {labels[o.health]} · {o.period} {o.evidence}
            </p>
          ))}
        </details>
      ))}
    </div>
  );
}
type Preview = {
  lead_name?: string;
  reviewer_name?: string;
  change: Record<string, unknown>;
  confirmation: string;
  result_status: string;
};
export function Changes({
  sourcesURL,
  m,
  checks,
  history,
  follow,
  post,
  reload,
}: {
  sourcesURL: string;
  m: RecordView;
  checks: NonNullable<RecordView["checks"]>;
  history: Ledger["history"];
  follow: (v: Link) => void;
  post: (path: string, body: unknown) => Promise<unknown>;
  reload: () => Promise<void>;
}) {
  const [action, choose] = useState("");
  const [reason, explain] = useState("");
  const [items, set] = useState(m.objectives || []);
  const [policy, setPolicy] = useState<Policy>(m.review_policy || {});
  const [interval, setInterval] = useState(m.max_interval_minutes || 0);
  const [reset, select] = useState(checks.map((c) => c.position));
  const [lead, assign] = useState("");
  const [outcome, setOutcome] = useState(m.outcome);
  const [approvals, setApprovals] = useState(m.approvals?.join("\n") || "");
  const [preview, show] = useState<Preview>();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const active = ["running", "waiting", "paused"].includes(m.status);
  const ongoing = m.mode === "continuous";
  const run = async (now = false) => {
    wait(true);
    fail("");
    try {
      if (!now && !preview) {
        const change =
          action === "amend"
            ? {
                outcome,
                review_policy: policy,
                objectives: items,
                max_interval_minutes: interval,
                approvals: approvals
                  .split("\n")
                  .map((v) => v.trim())
                  .filter(Boolean),
              }
            : action === "reopen"
              ? { reset_checks: reset, lead_agent_id: +lead || undefined }
              : action === "reassign"
                ? { lead_agent_id: +lead }
                : {};
        show((await post("change-preview", { action, reason, ...change })) as Preview);
      } else {
        if (now) await post("review-now", {});
        else if (preview) await post("change-apply", { ...preview.change, confirmation: preview.confirmation });
        choose("");
        show(undefined);
        explain("");
        await reload();
      }
    } catch (e) {
      fail(String(e));
      show(undefined);
    } finally {
      wait(false);
    }
  };
  return (
    <div className="space-y-3 text-xs text-text-muted">
      <div className="flex flex-wrap items-center gap-2">
        {ongoing ? "Continuous · Agreement v" + m.agreement_revision : "Round " + (m.round || 1)}
        {!!m.predecessor_mission_id && <span>Follow-up to #{m.predecessor_mission_id}</span>}
        {!!m.parent_mission_id && <span>Part of #{m.parent_mission_id}</span>}
        {!action && (
          <>
            {!active && (
              <button className={button} onClick={() => follow({ predecessor_mission_id: m.id })}>
                New follow-up
              </button>
            )}
            {ongoing && m.status === "running" && (
              <>
                <button className={button} onClick={() => follow({ parent_mission_id: m.id })}>
                  New initiative
                </button>
                <button disabled={busy} className={button} onClick={() => run(true)}>
                  Review now
                </button>
              </>
            )}
            {(ongoing && active ? ["amend", "reassign", "end"] : !ongoing && m.status === "done" ? ["reopen"] : []).map(
              (a) => (
                <button className={button + " capitalize"} key={a} onClick={() => choose(a)}>
                  {a}
                </button>
              ),
            )}
          </>
        )}
      </div>
      {action && (
        <div className="space-y-3 rounded border border-border p-3">
          <strong className="capitalize">
            {action} mission #{m.id}
          </strong>
          <fieldset disabled={busy || !!preview} className="space-y-2">
            {action === "amend" && (
              <>
                <label>
                  Responsibility
                  <textarea className={field} value={outcome} onChange={(e) => setOutcome(e.target.value)} />
                </label>
                <ObjectiveEditor
                  sourcesURL={sourcesURL}
                  {...{ items, set, interval, setInterval, policy, setPolicy }}
                />
                <label>
                  Approval rules, one per line
                  <textarea className={field} value={approvals} onChange={(e) => setApprovals(e.target.value)} />
                </label>
              </>
            )}
            {action === "reopen" && (
              <>
                <p>Reset selected checks. Only retain results you have reverified.</p>
                {checks.map((c) => (
                  <label key={c.position} className="block">
                    <input
                      type="checkbox"
                      checked={reset.includes(c.position)}
                      onChange={(e) =>
                        select(e.target.checked ? [...reset, c.position] : reset.filter((p) => p !== c.position))
                      }
                    />{" "}
                    {c.statement}
                  </label>
                ))}
              </>
            )}
            {["reassign", "reopen"].includes(action) && (
              <input
                className={field}
                type="number"
                placeholder={action === "reopen" ? "Replacement lead ID (optional)" : "New lead ID"}
                value={lead}
                onChange={(e) => assign(e.target.value)}
              />
            )}
            <textarea
              className={field}
              placeholder={action === "end" ? "Handover, remaining risks and decisions" : "Reason for this change"}
              value={reason}
              onChange={(e) => explain(e.target.value)}
            />
          </fieldset>
          {preview && (
            <p>
              Result · {preview.result_status}.{" "}
              {preview.lead_name && "Lead " + preview.lead_name + " · Reviewer " + preview.reviewer_name + ". "}Usage
              and limits carry forward.{" "}
              {action === "reopen" ? "The prior report will be archived." : "Outstanding reviews will close."}
            </p>
          )}
          <div className="flex gap-2">
            <button
              className={button}
              disabled={busy || !reason.trim() || (action === "reopen" && !reset.length)}
              onClick={() => run()}
            >
              {preview ? "Confirm " + action : "Preview change"}
            </button>
            <button
              className={button}
              disabled={busy}
              onClick={() => {
                choose("");
                show(undefined);
                fail("");
                explain("");
                assign("");
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      )}
      {error && <p className="text-error">{error}</p>}
      {history?.map((h) => (
        <details key={h.revision}>
          <summary className="cursor-pointer">
            v{h.revision} · {h.action} · {date(h.at)} · {h.reason}
          </summary>
          <p>
            {h.prior.outcome} · Lead #{h.prior.lead_agent_id}
          </p>
          {h.prior.mode === "continuous" ? (
            <Objectives m={h.prior} />
          ) : (
            h.prior.checks?.map((c) => (
              <p key={c.position}>
                {c.statement} · {c.percent}% · {c.reason}
              </p>
            ))
          )}
          <p className="whitespace-pre-wrap">{h.prior.report}</p>
        </details>
      ))}
    </div>
  );
}

type SourceEvent = { source_install_id: number; topic: string; app?: string };
function EventPicker({ url, policy, setPolicy }: { url: string; policy: Policy; setPolicy: (p: Policy) => void }) {
  const [choices, update] = useState<SourceEvent[]>([]);
  const [error, fail] = useState("");
  const selected = policy.events || [];
  useEffect(() => {
    let active = true;
    fetch(url, { credentials: "same-origin" })
      .then(async (response) => {
        if (!response.ok) throw Error();
        const data = await response.json();
        if (active && Array.isArray(data)) update(data);
      })
      .catch(() => {
        if (active) fail("Could not load event sources.");
      });
    return () => {
      active = false;
    };
  }, [url]);
  return (
    <div className="space-y-2">
      <label>
        Review early on business events
        <select
          className={field}
          disabled={selected.length >= 8}
          value=""
          onChange={(e) => {
            const source = choices[Number(e.target.value)];
            if (source)
              setPolicy({
                ...policy,
                events: [...selected, { source_install_id: source.source_install_id, topic: source.topic }],
              });
          }}
        >
          <option value="" disabled>
            {choices.length ? "Choose a published event" : "No published events available"}
          </option>
          {choices.map((s, i) => (
            <option
              value={i}
              key={i}
              disabled={selected.some((x) => x.source_install_id === s.source_install_id && x.topic === s.topic)}
            >
              {s.app} #{s.source_install_id} · {s.topic}
            </option>
          ))}
        </select>
      </label>
      {error && <p className="text-error">{error}</p>}
      {selected.map((s, i) => (
        <div className="flex items-center justify-between" key={i}>
          #{s.source_install_id} · {s.topic}
          <button
            className={button}
            onClick={() => setPolicy({ ...policy, events: selected.filter((_, j) => i !== j) })}
          >
            Remove
          </button>
        </div>
      ))}
    </div>
  );
}
export type Recurring = { period: string; tokens?: number; usd?: number; hard_stop?: boolean };
export type Usage = Recurring & { from: string; until: string; tokens_used: number; spent_usd: number; over: boolean };
export function PeriodSummary({ cap, usage }: { cap?: Recurring; usage?: Usage }) {
  if (!cap) return null;
  return (
    <p className={usage?.over ? "text-xs text-warn" : "text-xs text-text-muted"}>
      UTC {cap.period} ·{" "}
      {!!cap.tokens && (
        <>
          {usage && usage.tokens_used.toLocaleString() + " of "}
          {cap.tokens.toLocaleString()} tokens ·{" "}
        </>
      )}
      {!!cap.usd && (
        <>
          {usage && "$" + usage.spent_usd.toFixed(2) + " of "}${cap.usd} ·{" "}
        </>
      )}
      {cap.hard_stop ? "Hold until operator resumes" : "Advisory"}
      {usage && " · Window ends " + date(usage.until)}
    </p>
  );
}
export function PeriodEditor({ cap, update }: { cap?: Recurring; update: (p?: Recurring) => void }) {
  return (
    <div className="space-y-2 text-xs text-text-muted">
      <label>
        Recurring compute budget
        <select
          className={field}
          value={cap?.period || ""}
          onChange={(e) => update(e.target.value ? { ...cap, period: e.target.value } : undefined)}
        >
          <option value="">None</option>
          <option value="day">Daily · UTC</option>
          <option value="week">Weekly · Monday UTC</option>
          <option value="month">Monthly · UTC</option>
        </select>
      </label>
      {cap && (
        <>
          <div className="grid grid-cols-2 gap-2">
            <label>
              Tokens per {cap.period}
              <input
                className={field}
                type="number"
                min="1"
                value={cap.tokens || ""}
                onChange={(e) => update({ ...cap, tokens: +e.target.value || undefined })}
              />
            </label>
            <label>
              Measured USD per {cap.period}
              <input
                className={field}
                type="number"
                step="any"
                min="0"
                value={cap.usd || ""}
                onChange={(e) => update({ ...cap, usd: +e.target.value || undefined })}
              />
            </label>
          </div>
          <label>
            <input
              type="checkbox"
              checked={!!cap.hard_stop}
              onChange={(e) => update({ ...cap, hard_stop: e.target.checked })}
            />{" "}
            Hold at the measured limit until an operator resumes work
          </label>
          <p>
            Calendar windows include usage already recorded. Lifetime limits remain in force. Calls may exceed a limit
            before usage arrives. Shared agents can count toward several missions. Unpriced calls count toward token
            limits only.
          </p>
        </>
      )}
    </div>
  );
}
export function PeriodSettings({ m, save, busy }: { m: Plan; save: (cap: Recurring) => Promise<void>; busy: boolean }) {
  const [cap, update] = useState(m.recurring_budget);
  return (
    <details className="mt-3 text-xs text-text-muted">
      <summary className="cursor-pointer">Edit recurring budget</summary>
      <PeriodEditor {...{ cap, update }} />
      <button
        className={button + " mt-2"}
        disabled={busy || (!!cap && !cap.tokens && !cap.usd)}
        onClick={() => save(cap || { period: "off" })}
      >
        {cap ? "Save budget" : "Remove recurring budget"}
      </button>
    </details>
  );
}
type Trend = {
  objective: number;
  delta?: number;
  points: { observed_at?: string; verified_at: string; value: number | null; health: string }[];
};
function MetricHistory({ trend, objective }: { trend: Trend; objective: Objective }) {
  const points = trend.points;
  const numbers = points.flatMap((p) => (p.value == null ? [] : [p.value]));
  if (!numbers.length || points.length < 2) return null;
  const min = Math.min(...numbers, objective.target ?? numbers[0]);
  const max = Math.max(...numbers, objective.target ?? numbers[0]);
  const x = (i: number) => 6 + (i * 288) / (points.length - 1);
  const y = (n: number) => (max === min ? 35 : 64 - ((n - min) / (max - min)) * 58);
  return (
    <div className="space-y-1 text-xs text-text-muted">
      <div className="flex justify-between">
        <span>
          {objective.statement} · {points.length} reviews
        </span>
        <strong>
          {trend.delta != null
            ? (trend.delta > 0 ? "+" : "") + Number(trend.delta.toPrecision(5)) + " " + (objective.unit || "")
            : "No comparable change"}
        </strong>
      </div>
      <svg viewBox="0 0 300 70" role="img" aria-label={objective.statement + " verified trend"} className="w-full">
        {objective.target != null && (
          <line
            x1="0"
            x2="300"
            y1={y(objective.target)}
            y2={y(objective.target)}
            stroke="currentColor"
            strokeDasharray="4 4"
            opacity="0.5"
          />
        )}
        {points.map((p, i) => {
          if (p.value == null) return null;
          const last = points[i - 1]?.value;
          return (
            <g
              key={i}
              className={p.health === "off_track" ? "text-error" : p.health === "at_risk" ? "text-warn" : "text-green"}
            >
              {last != null && (
                <line x1={x(i - 1)} x2={x(i)} y1={y(last)} y2={y(p.value)} stroke="currentColor" strokeWidth="1.5" />
              )}
              <circle cx={x(i)} cy={y(p.value)} r="3" fill="currentColor">
                <title>
                  {date(p.observed_at || p.verified_at)} · {p.value}
                </title>
              </circle>
            </g>
          );
        })}
      </svg>
      <div className="flex justify-between text-text-dim">
        <span>{date(points[0].verified_at)}</span>
        <span>Target {objective.target}</span>
        <span>{date(points[points.length - 1].verified_at)}</span>
      </div>
    </div>
  );
}
