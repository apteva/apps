// Pieces both Commerce Home widgets share: the frame, the header pickers,
// the refresh error row and the polling loader.

import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { readJSON, widgetIsGlobal, type WidgetHostProps, type WidgetProject, type WidgetStore } from "./widgets";

// Global scope gets no live app events, so it polls on its own.
const projectRefreshMs = 120000;
const globalRefreshMs = 60000;

export const selectClass = "rounded border border-border bg-bg-input px-1.5 py-0.5 text-[11px] text-text";

export interface Scoped {
  projects?: WidgetProject[];
  stores?: WidgetStore[];
}

// useWidgetData loads url now, on every app event and on a timer. On a
// failed refresh it keeps the last data and reports the error.
export function useWidgetData<T extends Scoped>(props: WidgetHostProps, url: string | null) {
  const global = widgetIsGlobal(props);
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [projects, setProjects] = useState<WidgetProject[]>([]);
  const [stores, setStores] = useState<WidgetStore[]>([]);
  const request = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    if (!url) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    try {
      const response = await readJSON<T>(url, controller.signal);
      if (request.current !== controller) return;
      if (global) setProjects(response.projects || []);
      else setStores(response.stores || []);
      setData(response);
      setError("");
    } catch (cause) {
      if (controller.signal.aborted || request.current !== controller) return;
      setError((cause as Error).message);
    }
  }, [url, global]);

  useEffect(() => {
    void load();
    return () => request.current?.abort();
  }, [load, props.eventRevision]);

  useEffect(() => {
    if (!url) return;
    const refresh = window.setInterval(() => void load(), global ? globalRefreshMs : projectRefreshMs);
    return () => window.clearInterval(refresh);
  }, [load, global, url]);

  return { data, setData, error, projects, stores, load };
}

export function NoProject({ title, text }: { title: string; text: string }) {
  return (
    <section className="flex h-full min-h-0 items-center justify-center rounded-lg border border-border bg-bg-card p-5 text-center">
      <div>
        <p className="text-sm font-semibold text-text">{title}</p>
        <p className="mt-1 text-xs text-text-dim">{text}</p>
      </div>
    </section>
  );
}

export function WidgetFrame({ title, subtitle, controls, children }: { title: string; subtitle: string; controls: ReactNode; children: ReactNode }) {
  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card">
      <header className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <h2 className="text-sm font-bold text-text">{title}</h2>
          <p className="mt-0.5 truncate text-[11px] text-text-dim">{subtitle}</p>
        </div>
        <div className="flex shrink-0 items-center gap-2 pt-0.5">{controls}</div>
      </header>
      {children}
    </section>
  );
}

export function ScopePickers({
  global, projects, selectedProject, onProject, stores, selectedStore, onStore,
}: {
  global: boolean;
  projects: WidgetProject[];
  selectedProject: string;
  onProject: (id: string) => void;
  stores: WidgetStore[];
  selectedStore: string;
  onStore: (id: string) => void;
}) {
  if (global) {
    if (projects.length < 2) return null;
    return (
      <select aria-label="Project" value={selectedProject} onChange={event => onProject(event.target.value)} className={selectClass} style={{ maxWidth: 140 }}>
        <option value="">All projects</option>
        {projects.map(project => <option key={project.id} value={project.id}>{project.name || project.id}</option>)}
      </select>
    );
  }
  if (stores.length < 2) return null;
  return (
    <select aria-label="Store" value={selectedStore} onChange={event => onStore(event.target.value)} className={selectClass} style={{ maxWidth: 140 }}>
      <option value="">All stores</option>
      {stores.map(store => <option key={store.id} value={String(store.id)}>{store.name}</option>)}
    </select>
  );
}

export function RefreshError({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-4 py-2" role="alert">
      <p className="truncate text-[11px] text-red" title={error}>Couldn't refresh: {error}</p>
      <button type="button" onClick={onRetry} className="shrink-0 rounded border border-border px-2 py-1 text-[10px] text-text-muted hover:bg-bg-hover">Retry</button>
    </div>
  );
}

export function FirstLoad({ error, loading, onRetry }: { error: string; loading: string; onRetry: () => void }) {
  if (!error) return <p className="flex flex-1 items-center p-4 text-xs text-text-dim" style={{ minHeight: 112 }}>{loading}</p>;
  return (
    <div className="flex flex-1 flex-col items-start justify-center gap-2 p-4" style={{ minHeight: 112 }} role="alert">
      <p className="text-xs text-red">{error}</p>
      <button type="button" onClick={onRetry} className="rounded border border-border px-2 py-1 text-[10px] text-text-muted hover:bg-bg-hover">Retry</button>
    </div>
  );
}
