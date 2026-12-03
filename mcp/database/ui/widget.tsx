// Shared plumbing for the Database home widgets: host props, the page link,
// and a loader that keeps the last good result while it refreshes.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { Nav } from "./DatabasePanel";
import { makeApi } from "./lib";
import type { Api } from "./lib";

export interface WidgetProps {
  appName?: string;
  installId?: number;
  projectId?: string;
  eventRevision?: number;
  dashboardScope?: "project" | "global";
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
}

// Slow queries publish no event, so widgets also reload on a timer.
export const REFRESH_MS = 60000;

export function useWidgetApi(props: WidgetProps): Api | null {
  return useMemo(() => (props.projectId && props.installId ? makeApi(props.projectId, props.installId) : null), [props.projectId, props.installId]);
}

/** Link to the Database page of this project, opened on a tab. */
export function pageLink(props: WidgetProps, nav: Partial<Nav> = {}): string {
  const q = new URLSearchParams();
  if (props.projectId) q.set("project_id", props.projectId);
  if (props.installId) q.set("install_id", String(props.installId));
  if (nav.tab) q.set("tab", nav.tab);
  if (nav.database) q.set("database", nav.database);
  return `/apps/${encodeURIComponent(props.appName || "database")}/page?${q}`;
}

/** Runs load on mount, on every eventRevision and every REFRESH_MS. A failed
 *  refresh keeps the last data and reports the error next to it. */
export function useRefreshing<T>(load: (() => Promise<T>) | null, deps: unknown[], eventRevision?: number) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const seq = useRef(0);
  const run = useCallback(async () => {
    if (!load) return;
    const mine = ++seq.current;
    try {
      const v = await load();
      if (mine === seq.current) { setData(v); setError(""); }
    } catch (e) {
      if (mine === seq.current) setError((e as Error).message);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  useEffect(() => { void run(); }, [run, eventRevision]);
  useEffect(() => {
    const id = window.setInterval(() => void run(), REFRESH_MS);
    return () => window.clearInterval(id);
  }, [run]);
  useEffect(() => () => { seq.current++; }, []);
  return { data, error, reload: run };
}

export function WidgetFrame({ title, sub, link, controls, children }: {
  title: string;
  sub?: ReactNode;
  link?: { href: string; label: string };
  controls?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card text-text">
      <header className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <h2 className="text-sm font-bold">{title}</h2>
          {sub && <p className="mt-0.5 truncate text-xs text-text-dim">{sub}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {controls}
          {link && <a href={link.href} className="text-xs text-text-muted hover:text-text whitespace-nowrap">{link.label} →</a>}
        </div>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
    </section>
  );
}

export function WidgetMessage({ children, onRetry }: { children: ReactNode; onRetry?: () => void }) {
  return (
    <div className="flex h-full flex-col items-start justify-center gap-2 p-4 text-xs text-text-dim" style={{ minHeight: 112 }}>
      <div>{children}</div>
      {onRetry && <button type="button" onClick={onRetry} className="rounded border border-border px-2 py-1 text-xs text-text-muted hover:bg-bg-hover">Retry</button>}
    </div>
  );
}

export function RefreshError({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-2" role="alert">
      <p className="truncate text-xs text-red" title={error}>Couldn't refresh: {error}</p>
      <button type="button" onClick={onRetry} className="shrink-0 rounded border border-border px-2 py-1 text-xs text-text-muted hover:bg-bg-hover">Retry</button>
    </div>
  );
}

export function settingNumber(v: unknown, def: number, min: number, max: number): number {
  const n = typeof v === "number" ? v : typeof v === "string" && v.trim() ? Number(v) : NaN;
  return Number.isFinite(n) ? Math.min(max, Math.max(min, Math.round(n))) : def;
}

export function settingBool(v: unknown, def: boolean): boolean {
  return typeof v === "boolean" ? v : v === "true" ? true : v === "false" ? false : def;
}
