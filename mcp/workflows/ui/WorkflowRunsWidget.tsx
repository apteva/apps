import { Fragment, useEffect, useState } from "react";
import {
  Activity,
  AppWindow,
  Braces,
  CalendarClock,
  ChevronRight,
  CircleCheck,
  CircleX,
  Eye,
  GitBranch,
  Globe,
  Loader,
  Plug,
  Radio,
  Ban,
  Check,
} from "lucide-react";
import { Frame, projectName, useData, type Host, type Scope } from "./widget";
type Step = {
  id: string;
  kind: string;
  app?: string;
  status: string;
  duration_ms?: number;
  attempt?: number;
  error?: string;
};
type Run = {
  id: number;
  project_id: string;
  workflow_id: number;
  version: number;
  name: string;
  status: string;
  started_at: string;
  duration_ms: number;
  stage?: string;
  current?: string;
  steps?: Step[];
  error?: string;
  truncated?: boolean;
};
type Feed = { live: Run[]; recent: Run[] };
type Job = {
  id: number;
  name: string;
  project_id: string;
  next_run_at: string;
  retry: boolean;
};
type Upcoming = { upcoming: Job[]; unavailable: number };
const label = (s: string) => s.replace(/[-_]+/g, " ");
const pretty = (n: number) =>
  n < 1000
    ? Math.round(n) + "ms"
    : n < 60000
      ? (n / 1000).toFixed(1) + "s"
      : Math.floor(n / 60000) + "m " + Math.floor((n % 60000) / 1000) + "s";
const active = (s: string) => ["running", "cancelling", "pending"].includes(s);
function relative(at: string, now: number, future = false) {
  const seconds = ((Date.parse(at) - now) / 1000) * (future ? 1 : -1);
  if (seconds <= 0) return future ? "Due now" : "Just now";
  if (future && seconds >= 3600 && seconds < 86400) {
    const mins = Math.ceil(seconds / 60);
    return (
      "in " +
      Math.floor(mins / 60) +
      "h" +
      (mins % 60 ? " " + (mins % 60) + "m" : "")
    );
  }
  const round = future && seconds < 3600 ? Math.ceil : Math.floor;
  const n =
    seconds < 60
      ? "<1m"
      : seconds < 3600
        ? round(seconds / 60) + "m"
        : seconds < 86400
          ? round(seconds / 3600) + "h"
          : round(seconds / 86400) + "d";
  return future ? "in " + n : n + " ago";
}
function useTime(ms: number) {
  const [now, set] = useState(Date.now);
  useEffect(() => {
    const tick = () => {
      if (!document.hidden) set(Date.now());
    };
    const timer = setInterval(tick, ms);
    document.addEventListener("visibilitychange", tick);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [ms]);
  return now;
}
function Elapsed({ run }: { run: Run }) {
  const now = useTime(1000);
  const seconds = Math.max(
    0,
    Math.floor((now - Date.parse(run.started_at)) / 1000),
  );
  return (
    <span>
      {String(Math.floor(seconds / 60)).padStart(2, "0")}:
      {String(seconds % 60).padStart(2, "0")}
    </span>
  );
}
function Status({ status }: { status: string }) {
  const [Icon, color] =
    status === "completed" || status === "ok"
      ? ([CircleCheck, "var(--ok)"] as const)
      : active(status)
        ? ([Loader, "var(--live)"] as const)
        : status === "failed" || status === "error"
          ? ([CircleX, "var(--fail)"] as const)
          : ([Ban, "var(--muted)"] as const);
  return (
    <Icon
      size={16}
      color={color}
      aria-label={status}
      className={active(status) ? "wf-spin" : ""}
    />
  );
}
function AppIcon({ step, project }: { step: Step; project: string }) {
  const [missing, setMissing] = useState("");
  const app = step.app;
  const kind = step.kind;
  const slug = app && /^[a-z0-9][a-z0-9-]*$/.test(app) ? app : "";
  const src = slug
    ? `/api/apps/${slug}/ui/icon.svg?project_id=${encodeURIComponent(project)}`
    : "";
  const Fallback =
    (
      {
        function: Braces,
        branch: GitBranch,
        http: Globe,
        integration: Plug,
        emit: Radio,
      } as Record<string, typeof Globe>
    )[kind] || AppWindow;
  const name = [label(step.id), app || kind, step.status].join(" · ");
  return (
    <span
      className="wf-tile"
      data-state={step.status}
      title={name}
      aria-label={name}
      role="img"
    >
      {src && missing !== src ? (
        <img
          alt=""
          src={src}
          width="20"
          height="20"
          onError={() => setMissing(src)}
        />
      ) : (
        <Fallback size={18} />
      )}
      {step.status === "ok" && (
        <span>
          <Check size={10} strokeWidth={3} />
        </span>
      )}
    </span>
  );
}

export default function WorkflowRunsWidget(host: Host) {
  return (
    <Runs
      key={JSON.stringify([
        host.projectId,
        host.installId,
        host.dashboardScope,
      ])}
      {...host}
    />
  );
}
function Runs(host: Host) {
  const [selected, select] = useState("");
  const [watch, open] = useState<number>();
  const scope = { host, selected };
  return (
    <>
      <style>{styles}</style>
      {watch ? (
        <Detail
          key={watch}
          id={watch}
          scope={scope}
          back={() => open(undefined)}
        />
      ) : (
        <List key={selected} scope={scope} select={select} open={open} />
      )}
    </>
  );
}

function List({
  scope,
  select,
  open,
}: {
  scope: Scope;
  select: (id: string) => void;
  open: (id: number) => void;
}) {
  const result = useData<Feed>(scope, "runs", 5000);
  const data = result.data;
  const now = useTime(15000);
  function row(run: Run) {
    const pid = projectName(scope, data!, run.project_id);
    return (
      <button
        key={run.id}
        type="button"
        className="wf-row"
        onClick={() => open(run.id)}
      >
        <Status status={run.status} />
        <span className="wf-name">
          {run.name}
          {(pid || run.stage) && (
            <small>{[pid, run.stage].filter(Boolean).join(" · ")}</small>
          )}
        </span>
        <small title={new Date(run.started_at).toLocaleString()}>
          {active(run.status) ? run.status : relative(run.started_at, now)}
        </small>
        <small>
          {active(run.status) ? <Elapsed run={run} /> : pretty(run.duration_ms)}
        </small>
        <ChevronRight size={13} />
      </button>
    );
  }
  const first = data?.live[0];
  return (
    <Frame
      scope={scope}
      select={select}
      resource={result}
      title="Workflow runs"
      icon={<Activity size={17} />}
    >
      {data && (
        <>
          {first ? (
            <>
              <Featured
                run={first}
                open={() => open(first.id)}
                project={projectName(scope, data, first.project_id)}
              />
              {data.live.length > 1 && (
                <div className="wf-list">{data.live.slice(1).map(row)}</div>
              )}
            </>
          ) : (
            <small className="wf-pad">No workflows running</small>
          )}
          <Schedules scope={scope} />
          <div className="wf-line wf-heading">
            <b>Recent runs</b>
          </div>
          {data.recent.length ? (
            <div className="wf-list">{data.recent.map(row)}</div>
          ) : (
            <small className="wf-pad">No finished runs yet</small>
          )}
        </>
      )}
    </Frame>
  );
}
function Featured({
  run,
  project,
  open,
}: {
  run: Run;
  project: string;
  open: () => void;
}) {
  const steps = run.steps || [];
  const current = steps.find((s) => active(s.status));
  const index = steps.findIndex((s) => active(s.status));
  const start = Math.max(0, Math.min(index - 2, steps.length - 5));
  const path = steps.slice(start, start + 5);
  return (
    <div className="wf-pad">
      <div className="wf-line">
        <div>
          <b>{run.name}</b>
          <div className="wf-sub">
            {[project, run.stage, "#" + run.id, run.status]
              .filter(Boolean)
              .join(" · ")}{" "}
            · <Elapsed run={run} />
          </div>
        </div>
        <button type="button" className="wf-watch wf-status" onClick={open}>
          <Eye size={15} /> Watch live
        </button>
      </div>
      {path.length > 0 && (
        <div className="wf-track">
          {(start > 0 || run.truncated) && <small>…</small>}
          {path.map((step, i) => (
            <Fragment key={i + step.id}>
              {i > 0 && (
                <i
                  style={{
                    background:
                      step.status === "waiting" ? "var(--edge)" : "var(--ok)",
                  }}
                />
              )}
              <AppIcon step={step} project={run.project_id} />
            </Fragment>
          ))}
          {start + path.length < steps.length && <small>…</small>}
        </div>
      )}
      {current && (
        <div className="wf-status" aria-live="polite">
          <Status status={run.status} />
          <span>
            {label(current.id)} <small> · {current.app || current.kind}</small>
          </span>
        </div>
      )}
    </div>
  );
}

function Schedules({ scope }: { scope: Scope }) {
  const { data, error, reload } = useData<Upcoming>(scope, "upcoming", 30000);
  const now = useTime(10000);
  return (
    <>
      <div className="wf-line wf-heading">
        <b className="wf-status">
          <CalendarClock size={14} /> Up next
        </b>
        <small>Jobs · local time</small>
      </div>
      <div className="wf-list wf-schedules">
        {data?.upcoming.map((j) => {
          const at = new Date(j.next_run_at);
          const date = at.toLocaleTimeString([], {
            hour: "2-digit",
            minute: "2-digit",
            ...(at.toDateString() === new Date(now).toDateString()
              ? {}
              : { month: "short", day: "numeric" }),
          });
          const pid = projectName(scope, data, j.project_id);
          return (
            <div
              key={j.project_id + ":" + j.id}
              className="wf-line"
              title={at.toLocaleString()}
            >
              <span className="wf-name">
                {j.name || "Job #" + j.id}
                {(pid || j.retry) && (
                  <small>
                    {[pid, j.retry && "Retry"].filter(Boolean).join(" · ")}
                  </small>
                )}
              </span>
              <small>{date}</small>
              <small>{relative(j.next_run_at, now, true)}</small>
            </div>
          );
        })}
        {error || data?.unavailable ? (
          <small role="status">
            {data?.upcoming.length
              ? "Some schedules unavailable"
              : "Jobs schedules unavailable"}{" "}
            ·{" "}
            <button type="button" onClick={reload}>
              Retry
            </button>
          </small>
        ) : !data ? (
          <small>Checking schedules…</small>
        ) : !data.upcoming.length ? (
          <small>No scheduled workflow calls</small>
        ) : null}
      </div>
    </>
  );
}
function Detail({
  scope,
  id,
  back,
}: {
  scope: Scope;
  id: number;
  back: () => void;
}) {
  const resource = useData<{ run: Run }>(scope, "runs", 2000, id);
  const run = resource.data?.run;
  const pid = run ? projectName(scope, resource.data!, run.project_id) : "";
  return (
    <Frame
      scope={scope}
      resource={resource}
      back={back}
      title="Workflow runs"
      workflow={run?.workflow_id}
      project={run?.project_id}
      icon={null}
    >
      {run && (
        <>
          <div className="wf-line wf-pad">
            <div>
              <b>{run.name}</b>
              <div className="wf-sub">
                {[pid, "#" + run.id, "v" + run.version, run.stage]
                  .filter(Boolean)
                  .join(" · ")}
              </div>
            </div>
            <div>
              <span className="wf-status" aria-live="polite">
                <Status status={run.status} />
                {run.status}
              </span>
              <small>
                {active(run.status) ? (
                  <Elapsed run={run} />
                ) : (
                  pretty(run.duration_ms)
                )}
              </small>
            </div>
          </div>
          {run.truncated && (
            <small className="wf-pad">Latest 100 attempts shown</small>
          )}
          <div
            className="wf-detail"
            ref={(el) => {
              if (el) {
                const row = el.querySelector<HTMLElement>(
                  "[data-current=true]",
                );
                if (row && row.dataset.followed !== "yes") {
                  row.dataset.followed = "yes";
                  el.scrollTop = row.offsetTop - el.clientHeight / 2;
                }
              }
            }}
          >
            {run.steps?.map((s, i) => (
              <div
                className="wf-step"
                key={s.id + i + s.status}
                data-current={active(s.status)}
              >
                <AppIcon step={s} project={run.project_id} />
                <span className="wf-name">
                  {label(s.id)}
                  <small>
                    {s.app || s.kind}
                    {(s.attempt || 0) > 1 ? " · Attempt " + s.attempt : ""}
                  </small>
                  {s.error && <span className="wf-problem">{s.error}</span>}
                </span>
                <small className="wf-status">
                  {active(s.status) ||
                  ["waiting", "skipped", "cancelled"].includes(s.status)
                    ? s.status
                    : pretty(s.duration_ms ?? 0)}
                  {s.status !== "waiting" && <Status status={s.status} />}
                </small>
              </div>
            ))}
            {!run.steps?.length && (
              <small className="wf-pad">No steps recorded yet</small>
            )}
          </div>
          {run.error && <div className="wf-pad wf-problem">{run.error}</div>}
        </>
      )}
    </Frame>
  );
}
const styles = `
.wf-home .wf-watch{flex:none;padding:7px 10px;color:var(--live);border:1px solid color-mix(in srgb,var(--live) 30%,var(--edge));background:color-mix(in srgb,var(--live) 6%,transparent);font-weight:600;border-radius:7px;font-size:12px}
.wf-home .wf-track{display:flex;align-items:center;margin:15px 3px 12px;max-width:510px;gap:3px}
.wf-track i{height:2px;flex:1}
.wf-home .wf-tile{width:33px;height:33px;border-radius:9px;display:grid;place-items:center;position:relative;background:var(--bg-subtle);color:var(--muted);flex:none}
.wf-home .wf-tile[data-state=waiting]{opacity:.55}
.wf-home .wf-tile:is([data-state=running],[data-state=cancelling]){outline:2px solid var(--live);outline-offset:2px;color:var(--live)}
.wf-home .wf-tile[data-state=ok]{background:color-mix(in srgb,var(--ok) 10%,var(--bg-card))}
.wf-home .wf-tile[data-state=error]{outline:1px solid var(--fail)}
.wf-home .wf-tile>span{display:grid;place-items:center;position:absolute;right:-4px;bottom:-4px;width:16px;height:16px;color:var(--bg-card);background:var(--ok);border-radius:50%;border:2px solid var(--bg-card)}
.wf-home .wf-tile img{width:19px;height:19px;object-fit:contain}
[data-mode=dark] .wf-home .wf-tile img{filter:brightness(0) invert(1)}
.wf-home .wf-heading{border-top:1px solid var(--edge);margin:0 15px;padding:10px 0 5px;font-size:12px}
.wf-home .wf-list{max-height:212px;overflow:auto;scrollbar-width:thin;padding-bottom:7px}
.wf-home .wf-schedules{max-height:106px;padding:0 15px 8px}
.wf-schedules .wf-line{min-height:32px}
.wf-schedules small{flex:none}
.wf-schedules .wf-line>small:last-child{min-width:50px;text-align:right}
.wf-home .wf-row,.wf-home .wf-step{display:flex;width:100%;align-items:center;gap:9px;padding:8px 15px;text-align:left}
.wf-home .wf-row:hover{background:var(--bg-hover)}
.wf-home .wf-row>small{min-width:44px;text-align:right}
.wf-home .wf-name{flex:1;min-width:0;font-weight:500}
.wf-home .wf-name small,.wf-home .wf-problem{display:block;font-weight:400}
.wf-home .wf-problem{color:var(--fail);font-size:12px}
.wf-home .wf-detail{max-height:375px;overflow:auto;position:relative;padding-bottom:10px}
.wf-home[data-size=full] .wf-detail{max-height:520px}
.wf-home .wf-step{gap:13px}
.wf-home .wf-step[data-current=true]{background:color-mix(in srgb,var(--live) 6%,transparent)}
@container(max-width:315px){.wf-home .wf-row{padding-inline:9px;gap:5px}.wf-home .wf-tile{width:27px;height:27px}.wf-home .wf-pad{padding-inline:10px}}
@media(prefers-reduced-motion:no-preference){.wf-home .wf-spin{animation:wf-rotate 1.5s linear infinite}}
@keyframes wf-rotate{to{transform:rotate(360deg)}}
`;
