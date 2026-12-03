import { useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";

// Shared plumbing for the Home widgets. Global scope (All projects Home) gets
// no app events, so every widget also polls.

export interface WidgetHostProps {
  appName?: string;
  installId?: number;
  projectId?: string;
  eventRevision?: number;
  dashboardScope?: "project" | "global";
  widgetContext?: { projects?: { id: string; name?: string; color?: string }[] };
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
}

export interface WidgetProject { id: string; name: string }
export interface WidgetEnvelope { projects?: WidgetProject[]; selected_project_id?: string }

export const isGlobal = (p: WidgetHostProps) => p.dashboardScope === "global";

export function widgetURL(p: WidgetHostProps, path: string, selectedProject: string, extra: Record<string, string> = {}): string {
  const q = new URLSearchParams(extra);
  if (p.installId) q.set("install_id", String(p.installId));
  if (isGlobal(p)) {
    q.set("scope", "global");
    if (selectedProject) q.set("project_id", selectedProject);
  } else if (p.projectId) {
    q.set("project_id", p.projectId);
  }
  return `/api/apps/${encodeURIComponent(p.appName || "api")}/widgets/${path}?${q}`;
}

/** Link into the API Gateway page, optionally at one API and tab. */
export function panelLink(p: WidgetHostProps, projectId?: string, apiId?: number, tab?: string): string {
  const q = new URLSearchParams();
  const project = projectId || p.projectId;
  if (project) q.set("project_id", project);
  if (p.installId) q.set("install_id", String(p.installId));
  if (apiId) q.set("api_id", String(apiId));
  if (tab) q.set("tab", tab);
  return `/apps/${encodeURIComponent(p.appName || "api")}/page?${q}`;
}

export function projectColor(p: WidgetHostProps, projectId?: string): string {
  const c = p.widgetContext?.projects?.find((x) => x.id === projectId)?.color?.trim() || "";
  return /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i.test(c) ? c : "";
}

async function readJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin", signal });
  if (!r.ok) {
    const body = (await r.text().catch(() => "")).trim();
    let detail = body;
    try { const parsed = JSON.parse(body) as { error?: string }; if (parsed.error) detail = parsed.error; } catch { /* plain text */ }
    throw new Error(detail || `Request failed (${r.status})`);
  }
  return r.json() as Promise<T>;
}

export function useWidgetData<T extends WidgetEnvelope>(p: WidgetHostProps, path: string, refreshMs: number, extra: Record<string, string> = {}) {
  const [selected, setSelected] = useState("");
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [projects, setProjects] = useState<WidgetProject[]>([]);
  const url = widgetURL(p, path, selected, extra);
  const latest = useRef(0);

  const load = useCallback(async (signal?: AbortSignal) => {
    const n = ++latest.current;
    try {
      const out = await readJSON<T>(url, signal);
      if (n !== latest.current) return;
      setData(out);
      if (out.projects) setProjects(out.projects);
      setError("");
    } catch (e) {
      if (signal?.aborted || n !== latest.current) return;
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [url]);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    const timer = setInterval(() => { if (!document.hidden) void load(); }, refreshMs);
    return () => { controller.abort(); clearInterval(timer); };
  }, [load, refreshMs, p.eventRevision]);

  const select = (id: string) => { setSelected(id); setData(null); };
  return { data, error, reload: () => void load(), projects, selected, select };
}

export function WidgetFrame({ p, title, subtitle, link, linkLabel, projects, selected, onSelect, error, loading, onRetry, children, hasData }: {
  p: WidgetHostProps; title: string; subtitle?: ReactNode; link?: string | null; linkLabel?: string;
  projects: WidgetProject[]; selected: string; onSelect(id: string): void;
  error: string; loading: boolean; hasData: boolean; onRetry(): void; children: ReactNode;
}) {
  return (
    <section className="flex flex-col overflow-hidden rounded-lg border border-border bg-bg-card" style={{ height: "100%", minHeight: 0 }}>
      <header className="flex items-start justify-between gap-3 border-b border-border px-4 py-3" style={{ flexShrink: 0 }}>
        <div className="min-w-0">
          <h2 className="text-sm font-bold text-text">{title}</h2>
          {subtitle && <p className="mt-1 text-xs text-text-dim truncate">{subtitle}</p>}
        </div>
        <div className="flex items-center gap-2" style={{ flexShrink: 0 }}>
          {isGlobal(p) && projects.length > 1 && (
            <select aria-label="Project" value={selected} onChange={(e) => onSelect(e.target.value)}
              className="rounded border border-border bg-bg-input px-2 py-1 text-xs text-text" style={{ maxWidth: 160 }}>
              <option value="">All projects</option>
              {projects.map((x) => <option key={x.id} value={x.id}>{x.name || x.id}</option>)}
            </select>
          )}
          {link && <a href={link} className="text-xs text-text-muted hover:text-text">{linkLabel || "Open"}</a>}
        </div>
      </header>
      {error && hasData && (
        <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-2" role="alert" style={{ flexShrink: 0 }}>
          <p className="truncate text-xs text-red" title={error}>Couldn't refresh: {error}</p>
          <button type="button" onClick={onRetry} className="rounded border border-border px-2 py-1 text-xs text-text-muted hover:bg-bg-hover">Retry</button>
        </div>
      )}
      {!hasData ? (
        <div className="flex flex-col items-start justify-center gap-2 p-4" style={{ minHeight: 120, flex: 1 }}>
          {error ? <>
            <p className="text-xs text-red">{error}</p>
            <button type="button" onClick={onRetry} className="rounded border border-border px-2 py-1 text-xs text-text-muted hover:bg-bg-hover">Retry</button>
          </> : <p className="text-xs text-text-dim">{loading ? "Loading…" : ""}</p>}
        </div>
      ) : (
        <div className="overflow-y-auto" style={{ flex: 1, minHeight: 0 }}>{children}</div>
      )}
    </section>
  );
}

export function ProjectTag({ p, id, name }: { p: WidgetHostProps; id?: string; name?: string }) {
  if (!isGlobal(p) || !name) return null;
  const color = projectColor(p, id);
  return (
    <span className="inline-flex items-center gap-1 rounded border border-border bg-bg-input px-2 text-xs text-text-muted" style={{ maxWidth: 140, flexShrink: 0 }} title={name}>
      {color && <span aria-hidden="true" className="rounded-full" style={{ width: 6, height: 6, backgroundColor: color, flexShrink: 0 }} />}
      <span className="truncate">{name}</span>
    </span>
  );
}

export function headerLink(p: WidgetHostProps, selected: string, tab?: string): string | null {
  if (!isGlobal(p)) return panelLink(p, undefined, undefined, tab);
  return selected ? panelLink(p, selected, undefined, tab) : null;
}
