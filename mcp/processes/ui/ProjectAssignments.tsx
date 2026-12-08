import { useEffect, useState, type ReactNode } from "react";
import { assignmentAgentIDs, type Assignment } from "./Assignments";
import type { LiveSnapshot } from "./live-events";
import { useScopedRevision } from "./live-events";
import { SourceIcon, type ToolSource } from "./ExecutionTools";
import { ChevronRight, Clock } from "lucide-react";
import { eventTitle, scheduleTitle } from "./start-labels";
export { eventTitle, scheduleTitle };
export const noteCountLabel = (n: number) => `${n} ${n === 1 ? "note" : "notes"} for next run`;

export type ProjectAssignment = Assignment & {
  process_name: string;
  process_status: string;
  process_version: number;
  run_count: number;
  ongoing_count: number;
  blocked_count?: number;
  open_note_count?: number;
  last_run_id?: string;
  last_run_state?: string;
  last_run_at?: string;
  triggers?: AssignmentTrigger[];
};

export type AssignmentTrigger = {
  id: string;
  name: string;
  topic: string;
  source_install_id: number;
  status: string;
  subscription_enabled: boolean;
  sync_error?: string;
};

const liveTriggers = (x: ProjectAssignment) => (x.triggers || []).filter((t) => t.status !== "archived");
const startsAutomatically = (x: ProjectAssignment) =>
  !!x.schedule || liveTriggers(x).some((t) => t.status === "active" && t.subscription_enabled);

type Props = {
  api: (path: string) => Promise<any>;
  live: LiveSnapshot;
  ownerName: (id: number) => string;
  cadence: (schedule?: Assignment["schedule"]) => string;
  date: (s?: string) => string;
  onRuns: (assignment: ProjectAssignment) => void;
  onRun: (assignment: ProjectAssignment, runID: string) => void;
  onProcess: (assignment: ProjectAssignment) => void;
  sources?: ToolSource[];
};

// Every assignment in the project, with its run activity. Assignment and run
// events from the app bus refresh the list in place.
export default function ProjectAssignments({ api, live, ownerName, cadence, date, onRuns, onRun, onProcess, sources = [] }: Props) {
  const [items, setItems] = useState<ProjectAssignment[] | null>(null);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState("active");
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const revision = useScopedRevision((e) => /^(process|assignment|run)\./.test(e.topic), live);
  useEffect(() => {
    let alive = true;
    api("/assignments")
      .then((r) => { if (alive) { setItems(r.assignments || []); setError(""); } })
      .catch((e) => alive && setError(e.message));
    return () => { alive = false; };
  }, [revision]);
  if (error && !items) return <div role="alert" className="notice">{error}</div>;
  if (!items) return <p className="muted">Loading assignments…</p>;
  const needle = search.trim().toLowerCase();
  const visible = items.filter((x) =>
    (!status || (status === "ongoing" ? x.ongoing_count > 0 : status === "active" ? x.status === "active" || x.ongoing_count > 0 : x.status === status)) &&
    (!needle || [x.name, x.process_name, ownerName(x.owner_agent_id)].some((v) => v?.toLowerCase().includes(needle)) || assignmentAgentIDs(x).some((id) => ownerName(id).toLowerCase().includes(needle))),
  );
  const active = items.filter((x) => x.status === "active").length;
  const automatic = items.filter((x) => x.status === "active" && startsAutomatically(x)).length;
  const ongoing = items.reduce((n, x) => n + x.ongoing_count, 0);
  const count = (v: string) => items.filter((x) => x.status === v).length;
  const rowProps = { ownerName, cadence, date, onRuns, onRun, onProcess, sources };
  return (
    <>
      <div className="stats">
        <div className="stat"><strong>{active}</strong><span>Active assignments</span></div>
        <div className="stat"><strong>{automatic}</strong><span>Start automatically</span></div>
        <div className="stat"><strong>{ongoing}</strong><span>Runs in progress</span></div>
      </div>
      <div className="row filters">
        <input aria-label="Search assignments" placeholder="Search assignments, processes or agents…" value={search} onChange={(e) => setSearch(e.target.value)} />
        <select aria-label="Filter assignment status" value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="active">Active ({active})</option>
          <option value="ongoing">With runs in progress</option>
          <option value="paused">Paused ({count("paused")})</option>
          <option value="archived">Archived ({count("archived")})</option>
          <option value="">All assignments ({items.length})</option>
        </select>
      </div>
      {error && <div role="alert" className="notice">{error}</div>}
      {visible.length ? (
        <div className="table-wrap">
          <table aria-label="Project assignments" className="assignments-table">
            <colgroup>
              <col className="col-assignment" />
              <col className="col-agent" />
              <col className="col-starts hide-small" />
              <col className="col-runs" />
              <col className="col-last" />
            </colgroup>
            <thead>
              <tr>
                <th>Assignment</th>
                <th>Agent</th>
                <th className="hide-small">Starts</th>
                <th>Runs</th>
                <th>Last run</th>
              </tr>
            </thead>
            <tbody>
              {groupBySop(visible).map((g) => {
                if (g.items.length === 1) return <Row key={g.items[0].id} x={g.items[0]} {...rowProps} />;
                const open = !!needle || expanded.has(g.processID);
                const toggle = () => setExpanded((cur) => {
                  const next = new Set(cur);
                  if (next.has(g.processID)) next.delete(g.processID); else next.add(g.processID);
                  return next;
                });
                return [
                  <GroupRow key={`group-${g.processID}`} g={g} open={open} onToggle={toggle} {...rowProps} />,
                  ...(open ? g.items.map((x) => <Row key={x.id} x={x} child {...rowProps} />) : []),
                ];
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="empty">
          <h2>{!items.length ? "No assignments yet" : status === "active" && !needle ? "No active assignments" : "No matching assignments"}</h2>
          <p>{!items.length ? "Assign a process to an agent from the process page to see it here." : status === "active" && !needle ? `${items.length} paused or archived ${items.length === 1 ? "assignment is" : "assignments are"} hidden.` : "Change the search or status filter."}</p>
          {items.length > 0 && status && <button onClick={() => setStatus("")}>Show all assignments</button>}
        </div>
      )}
    </>
  );
}

export type SopGroup = { processID: string; name: string; items: ProjectAssignment[] };

// Assignments of the same procedure, in the order their first one appears.
export function groupBySop(items: ProjectAssignment[]): SopGroup[] {
  const groups: SopGroup[] = [];
  const byID = new Map<string, SopGroup>();
  for (const x of items) {
    let g = byID.get(x.process_id);
    if (!g) {
      g = { processID: x.process_id, name: x.process_name, items: [] };
      byID.set(x.process_id, g);
      groups.push(g);
    }
    g.items.push(x);
  }
  return groups;
}

// What a collapsed group row shows: totals and the soonest/latest times.
export function groupSummary(g: SopGroup) {
  const active = g.items.filter((x) => x.status === "active");
  const nexts = active.map((x) => x.next_run_at).filter((v): v is string => !!v).sort();
  const last = g.items.filter((x) => x.last_run_at).sort((a, b) => (b.last_run_at || "").localeCompare(a.last_run_at || ""))[0];
  const owners = [...new Set(g.items.map((x) => x.owner_agent_id))];
  return {
    active: active.length,
    scheduled: g.items.filter((x) => x.schedule).length,
    triggered: g.items.filter((x) => liveTriggers(x).length > 0).length,
    next: nexts[0] || "",
    runs: g.items.reduce((n, x) => n + x.run_count, 0),
    ongoing: g.items.reduce((n, x) => n + x.ongoing_count, 0),
    blocked: g.items.reduce((n, x) => n + (x.blocked_count || 0), 0),
    last,
    owners,
  };
}

type RowProps = Pick<Props, "ownerName" | "cadence" | "date" | "onRuns" | "onRun" | "onProcess" | "sources">;

// Two lines per cell at most, each cut with an ellipsis, so every row has the
// same height; the full text is in the title.
function Cell({ main, sub, subClass = "", title }: { main: ReactNode; sub?: ReactNode; subClass?: string; title?: string }) {
  return (
    <div className="cell" title={title}>
      <div className="cell-main">{main}</div>
      <div className={`cell-sub ${subClass}`}>{sub ?? "\u00a0"}</div>
    </div>
  );
}

function runsSub(ongoing: number, blocked: number, notes: number) {
  if (blocked > 0) return { text: `${blocked} blocked`, cls: "run-live attention" };
  if (ongoing > 0) return { text: `${ongoing} in progress`, cls: "run-live" };
  if (notes > 0) return { text: noteCountLabel(notes), cls: "muted" };
  return { text: "", cls: "" };
}

function Row({ x, child = false, ownerName, cadence, date, onRuns, onRun, onProcess, sources = [] }: RowProps & { x: ProjectAssignment; child?: boolean }) {
  const helpers = assignmentAgentIDs(x).slice(1).map(ownerName);
  const triggers = liveTriggers(x);
  const version = `v${x.follow_latest ? x.process_version : x.procedure_version}`;
  const pin = x.follow_latest ? "latest" : x.procedure_version < x.process_version ? `pinned (latest v${x.process_version})` : "pinned";
  const extraStarts = (x.schedule ? 1 : 0) + triggers.length - 1;
  const t = triggers[0];
  const source = t ? sources.find((s) => s.key === `app:${t.source_install_id}`) : undefined;
  const app = t ? source?.label || `App #${t.source_install_id}` : "";
  const issue = t ? (t.sync_error ? "Sync error" : t.status !== "active" ? t.status : !t.subscription_enabled ? "Not listening" : "") : "";
  const rs = runsSub(x.ongoing_count, x.blocked_count || 0, x.open_note_count || 0);
  return (
    <tr className={`process-item assignment-row${child ? " child" : ""}`} onClick={() => onRuns(x)}>
      <td>
        <Cell
          title={[x.name, `${x.process_name} ${version} ${pin}`, x.sync_error].filter(Boolean).join("\n")}
          main={<span className="assignment-title"><button onClick={(e) => { e.stopPropagation(); onRuns(x); }}>{x.name || "Untitled assignment"}</button><span className={`pill ${x.status}`}>{x.status}</span></span>}
          sub={x.sync_error ? <span className="start-issue">{x.sync_error}</span> : child ? <span className="assignment-sop"><span className="version-tag">{version}</span><span className="assignment-sop-meta">{pin}</span></span> : (
            <span className="assignment-sop">
              <button className="link" onClick={(e) => { e.stopPropagation(); onProcess(x); }}>{x.process_name || "Process"}</button>
              <span className="version-tag">{version}</span>
              <span className="assignment-sop-meta">{pin}{x.process_status !== "active" && <> · process {x.process_status}</>}</span>
            </span>
          )}
        />
      </td>
      <td>
        <Cell title={[ownerName(x.owner_agent_id), ...helpers].join(", ")} main={ownerName(x.owner_agent_id)} sub={helpers.length ? `+ ${helpers.length === 1 ? helpers[0] : `${helpers.length} more`}` : undefined} subClass="muted" />
      </td>
      <td className="hide-small">
        {x.schedule ? (
          <div className="start-event" title={x.schedule.cron ? `${x.schedule.cron} · ${x.schedule.timezone || "UTC"}` : cadence(x.schedule)}>
            <span className="tool-icon fallback" aria-hidden="true"><Clock size={16} /></span>
            <Cell
              main={<><span className="start-app">Schedule</span><span className="start-event-title">{scheduleTitle(x.schedule)}</span></>}
              sub={(x.status === "active" && x.next_run_at ? `Next ${date(x.next_run_at)}` : "Not scheduled while inactive") + (extraStarts > 0 ? ` · +${extraStarts} more` : "")}
              subClass="muted"
            />
          </div>
        ) : t ? (
          <div className="start-event" title={[`${app} · ${t.topic}`, t.name, t.sync_error].filter(Boolean).join("\n")}>
            <SourceIcon source={source} />
            <Cell
              main={<><span className="start-app">{app}</span><span className="start-event-title">{eventTitle(t.topic)}</span></>}
              sub={issue ? issue : `${t.name || ""}${extraStarts > 0 ? `${t.name ? " · " : ""}+${extraStarts} more` : ""}` || undefined}
              subClass={issue ? "start-issue" : "muted"}
            />
          </div>
        ) : <Cell main={<span className="muted">Manual only</span>} />}
      </td>
      <td><Cell main={x.run_count} sub={rs.text ? <span className={rs.cls}>{rs.text}</span> : undefined} /></td>
      <td>
        {x.last_run_id ? (
          <button className="last-run" onClick={(e) => { e.stopPropagation(); onRun(x, x.last_run_id!); }}>
            <Cell main={<span className={`pill ${x.last_run_state}`}>{x.last_run_state}</span>} sub={date(x.last_run_at)} subClass="muted" />
          </button>
        ) : <Cell main={<span className="muted">Never run</span>} />}
      </td>
    </tr>
  );
}

function GroupRow({ g, open, onToggle, ownerName, date, onRun, onProcess }: RowProps & { g: SopGroup; open: boolean; onToggle: () => void }) {
  const s = groupSummary(g);
  const first = g.items[0];
  const rs = runsSub(s.ongoing, s.blocked, 0);
  const starts = [s.scheduled && `${s.scheduled} scheduled`, s.triggered && `${s.triggered} on events`].filter(Boolean).join(" · ") || "Manual only";
  return (
    <tr className="process-item assignment-row group" aria-expanded={open} onClick={onToggle}>
      <td>
        <Cell
          title={g.name}
          main={
            <span className="assignment-title">
              <button className="group-toggle" aria-label={`${open ? "Collapse" : "Expand"} ${g.name}`} onClick={(e) => { e.stopPropagation(); onToggle(); }}>
                <ChevronRight size={14} className={open ? "open" : ""} aria-hidden="true" />
                <span>{g.name || "Process"}</span>
              </button>
            </span>
          }
          sub={
            <span className="assignment-sop">
              <span className="assignment-sop-meta">{g.items.length} assignments{s.active !== g.items.length ? ` · ${s.active} active` : ""}</span>
              <span className="version-tag">v{first.process_version}</span>
              <button className="link" onClick={(e) => { e.stopPropagation(); onProcess(first); }}>Open SOP</button>
            </span>
          }
        />
      </td>
      <td>
        <Cell title={s.owners.map(ownerName).join(", ")} main={ownerName(s.owners[0])} sub={s.owners.length > 1 ? `+ ${s.owners.length - 1} more` : undefined} subClass="muted" />
      </td>
      <td className="hide-small">
        <div className="start-event">
          <span className="tool-icon fallback" aria-hidden="true"><Clock size={16} /></span>
          <Cell main={<span className="start-event-title">{starts}</span>} sub={s.next ? `Next ${date(s.next)}` : undefined} subClass="muted" />
        </div>
      </td>
      <td><Cell main={s.runs} sub={rs.text ? <span className={rs.cls}>{rs.text}</span> : undefined} /></td>
      <td>
        {s.last?.last_run_id ? (
          <button className="last-run" onClick={(e) => { e.stopPropagation(); onRun(s.last!, s.last!.last_run_id!); }}>
            <Cell main={<span className={`pill ${s.last.last_run_state}`}>{s.last.last_run_state}</span>} sub={date(s.last.last_run_at)} subClass="muted" />
          </button>
        ) : <Cell main={<span className="muted">Never run</span>} />}
      </td>
    </tr>
  );
}

export const projectAssignmentStyles = `
.ap-processes .assignments-table{table-layout:fixed}
.ap-processes .assignments-table .col-assignment{width:34%}.ap-processes .assignments-table .col-agent{width:20%}.ap-processes .assignments-table .col-starts{width:24%}.ap-processes .assignments-table .col-runs{width:9%}.ap-processes .assignments-table .col-last{width:13%}
.ap-processes .assignments-table td{padding:0 16px;height:64px;vertical-align:middle;overflow:hidden}
.ap-processes .assignments-table .cell{min-width:0;flex:1}
.ap-processes .assignments-table .cell-main,.ap-processes .assignments-table .cell-sub{white-space:nowrap;overflow:hidden;text-overflow:ellipsis;line-height:20px}
.ap-processes .assignments-table .cell-main{display:flex;align-items:center;gap:6px;min-width:0}
.ap-processes .assignments-table .cell-sub{font-size:12px;color:var(--pc-muted);display:flex;align-items:center;gap:7px;min-width:0}
.ap-processes .assignments-table .assignment-title{flex-wrap:nowrap;min-width:0}
.ap-processes .assignments-table .assignment-title>button{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ap-processes .assignments-table .assignment-title .pill{flex:none}
.ap-processes .assignments-table .start-event{align-items:center}
.ap-processes .assignments-table .start-app::after{content:"·";margin-left:6px}
.ap-processes .assignments-table td button.last-run{display:block;width:100%}
.ap-processes .assignments-table tr.group td{background:color-mix(in srgb,var(--pc-text) 3%,transparent)}
.ap-processes .assignments-table tr.child td:first-child{padding-left:42px}
.ap-processes .assignments-table .group-toggle{display:inline-flex;align-items:center;gap:6px;min-width:0;font-weight:600}
.ap-processes .assignments-table .group-toggle>span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ap-processes .assignments-table .group-toggle svg{flex:none;color:var(--pc-muted);transition:transform .15s ease}
.ap-processes .assignments-table .group-toggle svg.open{transform:rotate(90deg)}
.ap-processes .version-tag{display:inline-block;font-size:11px;padding:1px 7px;border:1px solid var(--pc-line);border-radius:6px;color:var(--pc-text);font-variant-numeric:tabular-nums}
.ap-processes .assignment-title{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.ap-processes td button.link{font-weight:400;color:var(--pc-muted);text-decoration:underline;text-underline-offset:3px}
.ap-processes td button.link:hover{color:var(--pc-text)}
.ap-processes .assignment-sop{display:flex;align-items:center;gap:7px;max-width:none;white-space:nowrap;min-width:0}
.ap-processes .assignment-sop button.link{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ap-processes .assignment-sop .version-tag,.ap-processes .assignment-sop-meta{flex:none}
.ap-processes td button.last-run{display:flex;flex-direction:column;align-items:flex-start;gap:2px;font-weight:400}
.ap-processes td button.last-run .sub{margin-top:2px}
.ap-processes td.starts{min-width:180px}
.ap-processes .start-line+.start-line{margin-top:8px}
.ap-processes .start-kind{display:inline-block;font-size:10.5px;padding:1px 6px;border:1px solid var(--pc-line);border-radius:5px;color:var(--pc-muted);margin-right:4px}
.ap-processes .start-line .sub{margin-top:3px;overflow-wrap:anywhere}
.ap-processes .start-issue{color:#e3b86d}
.ap-processes .start-event{display:flex;gap:10px;align-items:flex-start}
.ap-processes .start-event .tool-icon{flex:none;width:28px;height:28px;padding:4px}
.ap-processes .start-copy{min-width:0}
.ap-processes .start-head{display:flex;flex-wrap:wrap;align-items:baseline;gap:0 6px}
.ap-processes .start-app{color:var(--pc-muted);font-size:12px}
.ap-processes .start-app::after{content:"·";margin-left:6px}
.ap-processes .start-event-title{font-weight:600}
.ap-processes .start-event .sub{margin-top:2px}
`;
