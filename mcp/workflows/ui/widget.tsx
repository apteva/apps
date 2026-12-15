import { useEffect, useRef, useState, type ReactNode } from "react";
import { ArrowUpRight, ChevronLeft } from "lucide-react";

export type Host = {
  appName?: string;
  installId?: number;
  projectId?: string;
  dashboardScope?: "project" | "global";
  eventRevision?: number;
  widgetSize?: "half" | "full";
};
type Envelope = { projects?: { id: string; name: string }[] };
export type Scope = { host: Host; selected: string };
export function url(
  { host: p, selected }: Scope,
  path: string,
  workflow?: number,
) {
  const q = new URLSearchParams();
  if (p.installId) q.set("install_id", String(p.installId));
  const global = p.dashboardScope === "global";
  const pid = global ? selected : p.projectId;
  if (pid) q.set(global && path !== "page" ? "selected" : "project_id", pid);
  if (workflow) q.set("workflow_id", String(workflow));
  const name = encodeURIComponent(p.appName || "workflows");
  if (path === "page") return `/apps/${name}/page?${q}`;
  if (global) q.set("scope", "global");
  return `/api/apps/${name}/widgets/${path}?${q}`;
}

// One request at a time, coalesce bursts of step events, and discard results
// after navigation. Global Home has no event stream, so always poll too.
export function useData<T>(
  scope: Scope,
  path: string,
  interval: number,
  run?: number,
) {
  const [result, set] = useState<{ data?: T & Envelope; error?: string }>({});
  const refresh = useRef<() => void>(() => {});
  const revision = path === "upcoming" ? undefined : scope.host.eventRevision;
  const endpoint = url(scope, path) + (run ? "&run_id=" + run : "");
  useEffect(() => {
    let timer: number | undefined,
      busy = false,
      queued = false,
      last = 0;
    const controller = new AbortController();
    const poll = async () => {
      if (controller.signal.aborted || document.hidden) return;
      if (busy) {
        queued = true;
        return;
      }
      busy = true;
      last = Date.now();
      window.clearTimeout(timer);
      try {
        const res = await fetch(endpoint, {
          credentials: "same-origin",
          signal: controller.signal,
          cache: "no-store",
        });
        if (!res.ok)
          throw new Error(
            res.status === 404 && run
              ? "This run is no longer available."
              : "Could not load workflow data.",
          );
        const data = await res.json();
        if (!controller.signal.aborted) set({ data });
        if (
          run &&
          ["completed", "failed", "cancelled"].includes(data.run?.status)
        ) {
          controller.abort();
        }
      } catch (e) {
        if (!controller.signal.aborted) set({ error: (e as Error).message });
      } finally {
        busy = false;
        if (!controller.signal.aborted)
          timer = window.setTimeout(poll, queued ? 600 : interval);
        queued = false;
      }
    };
    refresh.current = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(poll, Math.max(0, last + 600 - Date.now()));
    };
    const visible = () => {
      if (!document.hidden) void poll();
    };
    document.addEventListener("visibilitychange", visible);
    void poll();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [endpoint, interval]);
  const prev = useRef(revision);
  useEffect(() => {
    if (prev.current !== revision) {
      prev.current = revision;
      refresh.current();
    }
  }, [revision]);
  return { ...result, reload: () => refresh.current() };
}

export function Frame({
  scope,
  title,
  resource,
  select,
  back,
  children,
  icon,
  workflow,
  project,
}: {
  scope: Scope;
  title: string;
  resource: { data?: Envelope; error?: string; reload: () => void };
  select?: (v: string) => void;
  back?: () => void;
  children: ReactNode;
  icon: ReactNode;
  workflow?: number;
  project?: string;
}) {
  const { data, error, reload } = resource;
  const { host, selected } = scope;
  const global = host.dashboardScope === "global";
  const pid = project || selected;
  return (
    <section className="wf-home" data-size={host.widgetSize} aria-label={title}>
      <style>{styles}</style>
      <header>
        {back ? (
          <button type="button" className="wf-title" onClick={back}>
            <ChevronLeft size={16} /> {title}
          </button>
        ) : (
          <h2 className="wf-title">
            {icon}
            {title}
          </h2>
        )}
        <span className="wf-tools">
          {global &&
            select &&
            ((data?.projects?.length || 0) > 1 || selected) && (
              <select
                aria-label="Project"
                value={selected}
                onChange={(e) => select(e.target.value)}
              >
                <option value="">All projects</option>
                {data?.projects?.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name || p.id}
                  </option>
                ))}
              </select>
            )}
          {(!global || pid) && (
            <a
              aria-label={workflow ? "Open workflow editor" : "Open Workflows"}
              title={workflow ? "Open workflow editor" : "Open Workflows"}
              href={url({ host, selected: pid }, "page", workflow)}
            >
              <ArrowUpRight size={16} />
            </a>
          )}
        </span>
      </header>
      {error ? (
        <div className="wf-pad" role="alert">
          {error}{" "}
          <button type="button" onClick={reload}>
            Retry
          </button>
        </div>
      ) : data ? (
        children
      ) : (
        <div className="wf-pad" role="status">
          Loading…
        </div>
      )}
    </section>
  );
}

export function projectName(scope: Scope, data: Envelope, pid: string) {
  return scope.host.dashboardScope === "global" && !scope.selected
    ? data.projects?.find((p) => p.id === pid)?.name || pid
    : "";
}
const styles = `
.wf-home{--ok:var(--success,#17966e);--fail:var(--error,#da5454);--live:var(--info,#3981dd);--muted:var(--text-muted);--edge:var(--border);container-type:inline-size;display:flex;flex-direction:column;min-width:0;height:100%;border:1px solid var(--edge);background:var(--bg-card);border-radius:10px;font:inherit;font-size:13px;line-height:1.45;color:var(--text);font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
.wf-home header,.wf-home .wf-line,.wf-home .wf-tools,.wf-home .wf-title,.wf-home .wf-status{display:flex;align-items:center;gap:7px;min-width:0}
.wf-home header,.wf-home .wf-line{justify-content:space-between}
.wf-home header{flex-wrap:wrap;padding:10px 15px;min-height:50px;border-bottom:1px solid var(--edge)}
.wf-home .wf-title{font-size:14px;font-weight:650;margin:0;color:var(--text)}
.wf-home .wf-title svg{color:var(--accent)}
.wf-home svg{flex:none}
.wf-home button,.wf-home a{cursor:pointer}
.wf-home button:hover,.wf-home a:hover{color:var(--accent)}
.wf-home .wf-tools{margin-left:auto;color:var(--muted)}
.wf-home select{max-width:min(40cqw,170px);font-size:12px;background:var(--bg-input,var(--bg-card));color:var(--text);border:1px solid var(--edge);border-radius:6px;padding:4px}
.wf-home small,.wf-home .wf-sub{font-size:12px;color:var(--muted)}
.wf-home .wf-pad{padding:14px 16px}
.wf-home b{font-weight:600}
.wf-home [role=alert]{color:var(--fail)}
@media(pointer:coarse){.wf-home button,.wf-home .wf-tools a{min-height:40px;display:flex;align-items:center}}
`;
