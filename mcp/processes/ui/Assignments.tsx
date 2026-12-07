import Triggers from "./Triggers";
import Notes from "./Notes";
import { useState } from "react";
import { Trash2 } from "lucide-react";
import parameterStyles from "./parameter-editor.css" with { type: "text" };
import { RolesEditor, type Step, type Executor } from "./Workflow";
// The names Core accepts; the platform can't yet list what one agent has.
const PROVIDERS = ["anthropic", "fireworks", "google", "grok-build", "managed", "nvidia", "ollama", "openai", "openai-codex", "opencode-go", "venice", "xai"];
export function WorkerProviders({
  steps,
  roles,
  continuity,
  provider,
  stepProviders,
  onChange,
}: {
  steps: Step[];
  roles: Record<string, Executor>;
  continuity: string;
  provider: string;
  stepProviders: Record<string, string>;
  onChange: (provider: string, stepProviders: Record<string, string>) => void;
}) {
  if (!steps.length) return null;
  const options = (empty: string) => (
    <>
      <option value="">{empty}</option>
      {PROVIDERS.map((name) => <option key={name} value={name}>{name}</option>)}
    </>
  );
  const agentSteps = steps.filter((s) => roles[s.role]?.kind !== "human");
  return (
    <div className="field">
      <label htmlFor="assignment-provider">Worker provider</label>
      <select id="assignment-provider" value={provider} onChange={(e) => onChange(e.target.value, stepProviders)}>
        {options("Agent default")}
      </select>
      <p className="small muted">
        Agent default uses whatever each agent normally runs on. The agent must have the provider you pick,
        or the step waits until it does. The model comes from that provider's settings.
        This choice applies to new runs; running work keeps its original setting.
      </p>
      {agentSteps.length > 1 && (
        <details open={Object.keys(stepProviders).length > 0}>
          <summary>Set a provider for specific steps</summary>
          {agentSteps.map((s) => (
            <div className="field" key={s.key}>
              <label htmlFor={`step-provider-${s.key}`}>{s.name || s.key}</label>
              <select
                id={`step-provider-${s.key}`}
                value={stepProviders[s.key] || ""}
                onChange={(e) => {
                  const next = { ...stepProviders };
                  if (e.target.value) next[s.key] = e.target.value;
                  else delete next[s.key];
                  onChange(provider, next);
                }}
              >
                {options(provider ? `Same as above (${provider})` : "Agent default")}
              </select>
            </div>
          ))}
          <p className="small muted">
            A worker can't change provider, so steps with different providers get separate workers and don't share context.
            {continuity === "per_executor" && " \"Reuse one worker per agent\" can't do that, so saving refuses different providers for one agent."}
          </p>
        </details>
      )}
    </div>
  );
}
export type Parameter = {
  key: string;
  label?: string;
  type: "string" | "number" | "boolean";
  required?: boolean;
  default?: string | number | boolean;
  options?: string[];
};
export type Schedule = {
  kind: string;
  every?: string;
  cron?: string;
  timezone?: string;
};
export type Assignment = {
  control_mode?: "automatic" | "step_by_step";
  worker_continuity?: "auto" | "per_executor" | "isolated";
  provider?: string;
  step_providers?: Record<string, string>;
  roles?: Record<string, Executor>;
  id: string;
  process_id: string;
  revision: number;
  name: string;
  owner_agent_id: number;
  procedure_version: number;
  follow_latest: boolean;
  parameters: Record<string, unknown>;
  instructions?: string;
  schedule?: Schedule;
  status: string;
  sync_pending: boolean;
  sync_error: string;
  next_run_at?: string;
  last_schedule_note?: string;
};
type Version = {
  version: number;
  definition: { parameters?: Parameter[]; steps?: Step[] };
};
export function ParameterValues({
  fields,
  values,
  onChange,
  prefix = "parameter",
}: {
  fields: Parameter[];
  values: Record<string, unknown>;
  onChange: (v: Record<string, unknown>) => void;
  prefix?: string;
}) {
  return (
    <>
      {fields.map((f) => {
        const value = values[f.key] ?? f.default ?? "";
        const set = (v: unknown) => onChange({ ...values, [f.key]: v });
        return (
          <div className="field" key={f.key}>
            <label htmlFor={`${prefix}-${f.key}`}>
              {f.label || f.key}
              {f.required ? " *" : ""}
            </label>
            {f.type === "boolean" ? (
              <select
                id={`${prefix}-${f.key}`}
                value={String(value)}
                onChange={(e) =>
                  set(e.target.value === "" ? null : e.target.value === "true")
                }
                required={f.required}
              >
                <option value="">Choose…</option>
                <option value="true">Yes</option>
                <option value="false">No</option>
              </select>
            ) : f.options?.length ? (
              <select
                id={`${prefix}-${f.key}`}
                value={String(value)}
                required={f.required}
                onChange={(e) => set(e.target.value)}
              >
                <option value="">Choose…</option>
                {f.options.map((o) => (
                  <option key={o}>{o}</option>
                ))}
              </select>
            ) : (
              <input
                id={`${prefix}-${f.key}`}
                type={f.type === "number" ? "number" : "text"}
                step="any"
                required={f.required}
                value={String(value)}
                onChange={(e) =>
                  set(
                    f.type === "number"
                      ? e.target.value === ""
                        ? null
                        : Number(e.target.value)
                      : e.target.value,
                  )
                }
              />
            )}
          </div>
        );
      })}
    </>
  );
}
export function ParameterEditor({
  fields,
  onChange,
}: {
  fields: Parameter[];
  onChange: (v: Parameter[]) => void;
}) {
  const update = (i: number, v: Partial<Parameter>) =>
    onChange(fields.map((f, j) => (i === j ? { ...f, ...v } : f)));
  return (
    <section className="parameter-editor" aria-label="Process parameters">
      <style>{parameterStyles}</style>
      <div className="parameter-editor-heading">
        <h2>Parameters</h2>
        <button
          type="button"
          onClick={() =>
            onChange([
              ...fields,
              { key: "", label: "", type: "string", required: true },
            ])
          }
        >
          Add parameter
        </button>
      </div>
      <p className="small muted">
        Define values that vary between assignments. Use connection references for integrations.
      </p>
      {!fields.length && <p className="small muted parameter-empty">No parameters yet. Add one if assignments need different values.</p>}
      {fields.map((f, i) => (
        <div className="parameter-row" key={i} role="group" aria-label={`Parameter ${i + 1}`}>
          <div className="field parameter-key">
            <label htmlFor={`param-key-${i}`}>Key</label>
            <input
              id={`param-key-${i}`}
              required
              pattern="[a-zA-Z][a-zA-Z0-9_]*"
              value={f.key}
              placeholder="location"
              onChange={(e) => update(i, { key: e.target.value })}
            />
          </div>
          <div className="field parameter-label">
            <label htmlFor={`param-label-${i}`}>Label</label>
            <input
              id={`param-label-${i}`}
              value={f.label || ""}
              placeholder="Location"
              onChange={(e) => update(i, { label: e.target.value })}
            />
          </div>
          <div className="field parameter-type">
            <label htmlFor={`param-type-${i}`}>Type</label>
            <select
              id={`param-type-${i}`}
              value={f.type}
              onChange={(e) =>
                update(i, {
                  type: e.target.value as Parameter["type"],
                  default: undefined,
                  options: undefined,
                })
              }
            >
              <option value="string">Text</option>
              <option value="number">Number</option>
              <option value="boolean">Yes / no</option>
            </select>
          </div>
          <div className="parameter-default">
            <ParameterValues
              fields={[{ ...f, required: false, label: "Default value" }]}
              values={{ [f.key]: f.default }}
              prefix={`default-${i}`}
              onChange={(v) =>
                update(i, {
                  default:
                    v[f.key] === null
                      ? undefined
                      : (v[f.key] as Parameter["default"]),
                })
              }
            />
          </div>
          <label className="parameter-required" htmlFor={`param-required-${i}`}>
            <input
              id={`param-required-${i}`}
              type="checkbox"
              checked={!!f.required}
              onChange={(e) => update(i, { required: e.target.checked })}
            />
            Required
          </label>
          <button
            className="parameter-remove"
            type="button"
            aria-label={`Remove parameter ${i + 1}`}
            title="Remove parameter"
            onClick={() => onChange(fields.filter((_, j) => i !== j))}
          >
            <Trash2 size={16} aria-hidden="true" />
          </button>
        </div>
      ))}
    </section>
  );
}
// Every agent an assignment puts to work: the coordinating owner first, then
// agents bound to roles. Unbound roles fall back to the owner, as the backend does.
// assignment_update merges parameters key by key, so a key the form dropped
// must be sent as null to be removed.
export const assignmentInstructionsLimit = 16 * 1024;

// Bytes as the server counts them (UTF-8), so the limit shown matches the one enforced.
export function instructionBytes(text: string): number {
  return new TextEncoder().encode(text).length;
}

export function AssignmentInstructions({
  value,
  onChange,
}: {
  value: string;
  onChange: (v: string) => void;
}) {
  const bytes = instructionBytes(value);
  const over = bytes > assignmentInstructionsLimit;
  return (
    <div className="field">
      <label htmlFor="assignment-instructions">Assignment instructions</label>
      <textarea
        id="assignment-instructions"
        rows={6}
        value={value}
        placeholder="Rules for this assignment only, e.g. brand voice, accounts to use, calendar exceptions"
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={over || undefined}
        style={{ width: "100%" }}
      />
      <p className={`small ${over ? "notice" : "muted"}`}>
        Workers follow these on top of the shared procedure. Parameters are data; these are instructions.
        Rules every assignment shares belong in the procedure. {Math.ceil(bytes / 1024)} of 16 KB
        {over ? " - too long to save." : "."}
      </p>
    </div>
  );
}

export function parameterChanges(
  saved: Record<string, unknown> | undefined,
  edited: Record<string, unknown>,
): Record<string, unknown> {
  const out: Record<string, unknown> = { ...edited };
  for (const key of Object.keys(saved || {})) {
    if (!(key in edited)) out[key] = null;
  }
  return out;
}

export function assignmentAgentIDs(x: { owner_agent_id?: number; roles?: Record<string, Executor> }): number[] {
  const ids = x.owner_agent_id ? [x.owner_agent_id] : [];
  for (const r of Object.values(x.roles || {}))
    if (r?.kind === "agent" && r.agent_id && !ids.includes(r.agent_id)) ids.push(r.agent_id);
  return ids;
}

// Step-by-step executor table for one assignment.
export function StepAssignees({ steps, roles, owner, agentName }: {
  steps: Step[];
  roles?: Record<string, Executor>;
  owner: number;
  agentName: (id: number) => string;
}) {
  if (!steps.length) return null;
  return (
    <div className="step-assignees" aria-label="Who does each step">
      <span className="small muted">Who does each step</span>
      <ol>
        {steps.map((step, i) => {
          const x = roles?.[step.role];
          const who = x?.kind === "human" ? "Human operator" : agentName(x?.agent_id || owner);
          return (
            <li key={step.key}>
              <span className="step-index">{i + 1}</span>
              <span className="step-name">{step.name || step.key}</span>
              <span className="step-role">{step.role}</span>
              <span className={`step-who${x?.kind === "human" ? " human" : ""}`}>
                {who}{!x && " (default)"}
              </span>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

export const stepAssigneeStyles = `
.ap-processes .step-assignees{margin:14px 0 12px;border-top:1px solid var(--pc-line);padding-top:12px}
.ap-processes .step-assignees ol{list-style:none;margin:8px 0 0;padding:0;display:grid;gap:6px}
.ap-processes .step-assignees li{display:grid;grid-template-columns:22px minmax(0,1fr) auto auto;gap:10px;align-items:center;font-size:13px}
.ap-processes .step-assignees .step-index{width:20px;height:20px;border-radius:50%;border:1px solid var(--pc-line);display:grid;place-items:center;font-size:11px;color:var(--pc-muted)}
.ap-processes .step-assignees .step-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ap-processes .step-assignees .step-role{font-size:11px;color:var(--pc-muted);padding:2px 8px;border:1px solid var(--pc-line);border-radius:999px}
.ap-processes .step-assignees .step-who{font-weight:600;text-align:right}
.ap-processes .step-assignees .step-who.human{color:#c5a1ff}
@media(max-width:600px){.ap-processes .step-assignees li{grid-template-columns:22px minmax(0,1fr) auto}.ap-processes .step-assignees .step-role{display:none}}
`;

export default function Assignments({
  items,
  versions,
  agents,
  processStatus,
  api,
  onChanged,
  onRun,
}: {
  items: Assignment[];
  versions: Version[];
  agents: { id: number; name: string }[];
  processStatus: string;
  api: (path: string, method?: string, body?: unknown) => Promise<any>;
  onChanged: () => Promise<void>;
  onRun: (x: Assignment, mode?: "automatic" | "step_by_step") => void;
}) {
  const [draft, setDraft] = useState<Assignment | null>(null),
    [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const current = versions[0]?.version || 1;
  const agentName = (id: number) => agents.find((a) => a.id === id)?.name || `Agent ${id}`;
  const edit = (x?: Assignment) => {
    setError("");
    setDraft(
      x
        ? structuredClone(x)
        : {
            id: "",
            process_id: "",
            revision: 0,
            name: "",
            owner_agent_id: 0,
            procedure_version: current,
            follow_latest: true,
            parameters: {},
            status: "paused",
            sync_pending: false,
            sync_error: "",
          },
    );
  };
  const work = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      await onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const action = (x: Assignment, name: string) =>
    work(async () => {
      await api(`/assignments/${x.id}/${name}`, "POST", {});
    });
  const workflow =
    versions.find(
      (v) =>
        v.version ===
        (draft?.follow_latest ? current : draft?.procedure_version),
    )?.definition.steps || [];
  const schema =
    versions.find(
      (v) =>
        v.version ===
        (draft?.follow_latest ? current : draft?.procedure_version),
    )?.definition.parameters || [];
  const ownerAvailable = !!draft && agents.some((a) => a.id === draft.owner_agent_id);
  const unavailableRole = draft && workflow.find((step) => {
    const executor = draft.roles?.[step.role];
    return executor?.kind === "agent" && !agents.some((a) => a.id === executor.agent_id);
  });
  const set = (v: Partial<Assignment>) =>
    setDraft((d) => (d ? { ...d, ...v } : d));
  return (
    <>
      <div className="row between head">
        <div>
          <h2>Assignments</h2>
          <p className="muted">
            One procedure, different agents, parameter values, and schedules.
          </p>
        </div>
        <button
          className="primary"
          disabled={busy || processStatus === "archived"}
          onClick={() => edit()}
        >
          Add assignment
        </button>
      </div>
      {error && (
        <div role="alert" className="notice">
          {error}
        </div>
      )}
      {!draft && !items.length && (
        <div className="empty">
          <h3>No assignments yet</h3>
          <p>
            This process is ready to configure. Add an assignment to choose its
            agent, parameter values, and schedule.
          </p>
        </div>
      )}
      {draft ? (
        <form
          className="card"
          onSubmit={(e) => {
            e.preventDefault();
            if (!ownerAvailable || unavailableRole) return;
            if (instructionBytes(draft.instructions || "") > assignmentInstructionsLimit) return;
            work(async () => {
              await api(
                `/assignments${draft.id ? `/${draft.id}` : ""}`,
                draft.id ? "PUT" : "POST",
                {
                  assignment: {
                    ...draft,
                    parameters: draft.id
                      ? parameterChanges(
                          items.find((x) => x.id === draft.id)?.parameters,
                          draft.parameters || {},
                        )
                      : draft.parameters,
                    roles: Object.fromEntries(
                      Object.entries(draft.roles || {}).filter(([role]) =>
                        workflow.some((s) => s.role === role),
                      ),
                    ),
                  },
                  expected_revision: draft.revision,
                },
              );
              setDraft(null);
            });
          }}
        >
          <h2>{draft.id ? "Edit assignment" : "New assignment"}</h2>
          {((draft.owner_agent_id > 0 && !ownerAvailable) || unavailableRole) && (
            <p role="alert" className="notice">
              An assigned agent is no longer available in this project. Choose a
              replacement for the coordinator and any unavailable roles before saving.
            </p>
          )}
          <div className="grid">
            <div>
              <div className="field">
                <label htmlFor="assignment-name">Assignment name</label>
                <input
                  id="assignment-name"
                  required
                  maxLength={160}
                  value={draft.name}
                  placeholder="Assignment name"
                  onChange={(e) => set({ name: e.target.value })}
                />
              </div>
              <div className="field">
                <label htmlFor="assignment-agent">
                  Responsible agent / coordinator
                </label>
                <select
                  id="assignment-agent"
                  required
                  value={draft.owner_agent_id}
                  onChange={(e) =>
                    set({ owner_agent_id: Number(e.target.value) })
                  }
                >
                  <option value="0" disabled>
                    Choose an agent
                  </option>
                  {draft.owner_agent_id > 0 && !ownerAvailable && (
                    <option value={draft.owner_agent_id} disabled>
                      Agent {draft.owner_agent_id} unavailable · choose a replacement
                    </option>
                  )}
                  {agents.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor="assignment-version">Procedure version</label>
                <select
                  id="assignment-version"
                  value={
                    draft.follow_latest ? "latest" : draft.procedure_version
                  }
                  onChange={(e) => {
                    const version =
                      e.target.value === "latest"
                        ? current
                        : Number(e.target.value);
                    const fields =
                      versions.find((v) => v.version === version)?.definition
                        .parameters || [];
                    set({
                      follow_latest: e.target.value === "latest",
                      procedure_version: version,
                      parameters: Object.fromEntries(
                        Object.entries(draft.parameters).filter(([key]) =>
                          fields.some((f) => f.key === key),
                        ),
                      ),
                    });
                  }}
                >
                  <option value="latest">Follow latest version</option>
                  {versions.map((v) => (
                    <option key={v.version} value={v.version}>
                      Pin version {v.version}
                    </option>
                  ))}
                </select>
                <p className="small muted">
                  Running work always keeps its original version. New versions
                  take effect when the process is activated.
                </p>
              </div>
              <div className="field">
                <label htmlFor="assignment-continuity">Worker threads</label>
                <select id="assignment-continuity" value={draft.worker_continuity || "auto"}
                  onChange={(e) => set({ worker_continuity: e.target.value as Assignment["worker_continuity"] })}>
                  <option value="auto">Automatic</option>
                  <option value="per_executor">Reuse one worker per agent</option>
                  <option value="isolated">Separate worker for each step</option>
                </select>
                <p className="small muted">
                  Reusing a worker retains context and tools across steps, including dependency joins and delays.
                  Each agent executes one step at a time. Separate workers allow parallel steps.
                  This choice applies to new runs; running work keeps its original setting.
                </p>
              </div>
              <WorkerProviders
                steps={workflow}
                roles={draft.roles || {}}
                continuity={draft.worker_continuity || "auto"}
                provider={draft.provider || ""}
                stepProviders={draft.step_providers || {}}
                onChange={(provider, step_providers) => set({ provider, step_providers })}
              />
              <RolesEditor
                steps={workflow}
                roles={draft.roles || {}}
                owner={draft.owner_agent_id}
                agents={agents}
                onChange={(roles) => set({ roles })}
              />
              <h2>Parameter values</h2>
              {schema.length ? (
                <ParameterValues
                  fields={schema}
                  values={draft.parameters}
                  onChange={(parameters) => set({ parameters })}
                />
              ) : (
                <p className="muted">
                  Add parameters in the shared procedure to configure different
                  inputs here.
                </p>
              )}
              <AssignmentInstructions
                value={draft.instructions || ""}
                onChange={(instructions) => set({ instructions })}
              />
            </div>
            <div>
              <p className="small muted">
                Execution and history are recorded natively in Processes.
              </p>
              <div className="field">
                <label htmlFor="assignment-cadence">Schedule</label>
                <select
                  id="assignment-cadence"
                  value={draft.schedule?.kind || "manual"}
                  onChange={(e) =>
                    set({
                      schedule:
                        e.target.value === "manual"
                          ? undefined
                          : e.target.value === "interval"
                            ? {
                                kind: "interval",
                                every: "24h",
                                timezone: "UTC",
                              }
                            : {
                                kind: "cron",
                                cron: "0 9 * * *",
                                timezone: "UTC",
                              },
                    })
                  }
                >
                  <option value="manual">On demand</option>
                  <option value="interval">Every interval</option>
                  <option value="cron">Calendar schedule</option>
                </select>
              </div>
              {draft.schedule && (
                <>
                  <div className="field">
                    <label htmlFor="assignment-frequency">
                      {draft.schedule.kind === "interval"
                        ? "Interval (e.g. 24h)"
                        : "Calendar expression (minute hour day month weekday)"}
                    </label>
                    <input
                      id="assignment-frequency"
                      required
                      value={
                        draft.schedule.kind === "interval"
                          ? draft.schedule.every
                          : draft.schedule.cron
                      }
                      onChange={(e) =>
                        set({
                          schedule: {
                            ...draft.schedule!,
                            [draft.schedule!.kind === "interval"
                              ? "every"
                              : "cron"]: e.target.value,
                          },
                        })
                      }
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="assignment-timezone">Timezone</label>
                    <input
                      id="assignment-timezone"
                      required
                      value={draft.schedule.timezone || "UTC"}
                      onChange={(e) =>
                        set({
                          schedule: {
                            ...draft.schedule!,
                            timezone: e.target.value,
                          },
                        })
                      }
                    />
                  </div>
                </>
              )}
              <p className="small muted">
                Pause an assignment before changing its settings. Other
                assignments continue independently.
              </p>
            </div>
          </div>
          <div className="row">
            <button
              type="button"
              disabled={busy}
              onClick={() => setDraft(null)}
            >
              Cancel
            </button>
            <button
              className="primary"
              disabled={busy || !ownerAvailable || !!unavailableRole}
            >
              {busy ? "Saving…" : "Save assignment"}
            </button>
          </div>
        </form>
      ) : (
        items.map((x) => (
          <article className="card run" key={x.id}>
            <div className="row between">
              <div>
                <h2>{x.name}</h2>
                <p className="muted">
                  {(() => {
                    const ids = assignmentAgentIDs(x);
                    return ids.length > 1
                      ? `${agentName(x.owner_agent_id)} coordinates · ${ids.length} agents`
                      : `${agentName(x.owner_agent_id)} · Native Process execution`;
                  })()}
                </p>
              </div>
              <span className={`pill ${x.status}`}>
                {x.status}
                {x.status === "active" && processStatus !== "active"
                  ? " · process paused"
                  : ""}
              </span>
            </div>
            <p className="small muted">
              {!x.schedule
                ? "On demand"
                : x.schedule.kind === "interval"
                  ? `Every ${x.schedule.every}`
                  : `${x.schedule.cron} · ${x.schedule.timezone}`}{" "}
              · Procedure v{x.follow_latest ? current : x.procedure_version}
              {x.follow_latest ? " · follows latest" : x.procedure_version < current ? ` · pinned (latest v${current})` : " · pinned"}
              {x.instructions?.trim() ? " · own instructions" : ""}
            </p>
            <StepAssignees
              steps={(versions.find((v) => v.version === (x.follow_latest ? current : x.procedure_version)) || versions[0])?.definition.steps || []}
              roles={x.roles}
              owner={x.owner_agent_id}
              agentName={agentName}
            />
            <p className="small muted">
              Next run:{" "}
              {processStatus === "active" &&
              x.status === "active" &&
              x.next_run_at
                ? new Date(x.next_run_at).toLocaleString()
                : processStatus === "active" &&
                    x.status === "active" &&
                    x.schedule
                  ? "Calculating next run…"
                  : "—"}
            </p>
            {Object.keys(x.parameters || {}).length > 0 && (
              <p className="small prose">
                {Object.entries(x.parameters)
                  .map(([k, v]) => `${k}: ${String(v)}`)
                  .join(" · ")}
              </p>
            )}
            {x.sync_pending && (
              <div role="status" className="notice">
                Synchronization pending:{" "}
                {x.sync_error || "Applying schedule change."}
                <button
                  disabled={busy}
                  onClick={() =>
                    action(
                      x,
                      x.status === "active"
                        ? "activate"
                        : x.status === "archived"
                          ? "archive"
                          : "pause",
                    )
                  }
                >
                  Retry
                </button>
              </div>
            )}
            {x.last_schedule_note && (
              <p className="small muted">{x.last_schedule_note}</p>
            )}
            <div className="row" style={{ marginTop: 15 }}>
              {x.status !== "archived" && (
                <>
                  <button
                    disabled={
                      busy ||
                      processStatus !== "active" ||
                      x.status !== "active" ||
                      x.sync_pending
                    }
                    onClick={() => onRun(x, "automatic")}
                  >
                    Run now
                  </button>
                  {versions.find(v => v.version === x.procedure_version)?.definition.steps?.length ? <button disabled={busy || processStatus !== "active" || x.status !== "active" || x.sync_pending} onClick={() => onRun(x, "step_by_step")}>Run step by step</button> : null}
                  <button
                    disabled={
                      busy ||
                      (x.status !== "active" && processStatus !== "active")
                    }
                    onClick={() =>
                      action(x, x.status === "active" ? "pause" : "activate")
                    }
                  >
                    {x.status === "active" ? "Pause" : "Activate"}
                  </button>
                  <button
                    disabled={
                      busy ||
                      x.sync_pending ||
                      (x.status === "active" && processStatus === "active")
                    }
                    onClick={() => edit(x)}
                  >
                    Edit assignment
                  </button>
                  <button
                    disabled={busy}
                    onClick={() => {
                      if (
                        window.confirm(
                          `Archive ${x.name}? Future runs stop; existing runs continue.`,
                        )
                      )
                        action(x, "archive");
                    }}
                  >
                    Archive
                  </button>
                </>
              )}
            </div>
            <Triggers
              assignment={x}
              parameters={
                versions.find((v) => v.version === x.procedure_version)
                  ?.definition.parameters || []
              }
              api={api}
              processStatus={processStatus}
            />
            <Notes assignment={x} api={api} />
          </article>
        ))
      )}
    </>
  );
}
