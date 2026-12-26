// Small pieces shared by the panel's tabs.
import { useState, type ReactNode } from "react";
import type { ProjectInfo } from "./types";

export const input = "border border-border bg-bg-input rounded px-2 py-1 text-sm text-text min-w-0";
export const button = "border border-border rounded px-3 py-1 text-sm text-text-muted hover:text-text disabled:opacity-50";
export const primary = "px-3 py-1 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50";

export interface EventRow {
  id: number;
  ts: number;
  project_id?: string;
  app: string;
  topic: string;
  source: string;
  user_id?: string;
  session_id?: string;
  props: Record<string, unknown>;
}

export interface TopRow {
  value: string | null;
  count: number;
}

export function fmt(n: number): string {
  return (n ?? 0).toLocaleString();
}

export function relTime(ms: number): string {
  if (!ms) return "";
  const s = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export function Empty({ label }: { label: string }) {
  return <div className="py-6 text-center text-text-muted text-sm">{label}</div>;
}

export function Problem({ text }: { text: string }) {
  if (!text) return null;
  return <div role="alert" className="border border-error rounded text-error text-sm px-3 py-2">{text}</div>;
}

export function Card({ title, actions, children }: { title: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="border border-border rounded p-4 flex flex-col gap-3 min-w-0">
      <div className="flex items-center gap-2 flex-wrap">
        <h3 className="text-text text-sm font-medium">{title}</h3>
        {actions && <div className="ml-auto flex items-center gap-2">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

// ConfirmButton asks in place before doing something that cannot be undone.
export function ConfirmButton({ label, question, onConfirm, children, className = button }: {
  label: string; question: string; onConfirm: () => void; children?: ReactNode; className?: string;
}) {
  const [asking, setAsking] = useState(false);
  if (!asking) {
    return <button type="button" className={className} aria-label={label} title={label} onClick={() => setAsking(true)}>{children ?? label}</button>;
  }
  return (
    <span role="group" aria-label={question} className="inline-flex flex-wrap items-center gap-2 text-xs text-text-muted">
      {question}
      <button type="button" autoFocus className="border border-error rounded px-2 py-1 text-xs text-error" onClick={() => { setAsking(false); onConfirm(); }}>{label}</button>
      <button type="button" className="border border-border rounded px-2 py-1 text-xs text-text-muted hover:text-text" onClick={() => setAsking(false)}>Keep</button>
    </span>
  );
}

export function TopBars({ rows, onPick }: { rows: TopRow[]; onPick?: (value: string) => void }) {
  if (!rows.length) return <Empty label="No values in this period." />;
  const max = Math.max(...rows.map((r) => r.count), 1);
  return (
    <div className="flex flex-col gap-1.5">
      {rows.map((r) => {
        const name = r.value === "" || r.value == null ? "(none)" : String(r.value);
        const inside = (
          <>
            <span className="relative flex-1 min-w-0 rounded overflow-hidden px-2 py-1">
              <span className="absolute left-0 top-0 h-full bg-accent" style={{ width: `${(r.count / max) * 100}%`, opacity: 0.22 }} />
              <span className="relative block truncate text-left text-text">{name}</span>
            </span>
            <span className="shrink-0 text-text-muted tabular-nums text-right" style={{ width: 56 }}>{fmt(r.count)}</span>
          </>
        );
        return onPick && name !== "(none)" ? (
          <button key={name} type="button" title={`Show only ${name}`} onClick={() => onPick(name)} className="flex items-center gap-2 text-xs w-full hover:bg-bg-hover rounded">{inside}</button>
        ) : (
          <div key={name} title={name} className="flex items-center gap-2 text-xs w-full">{inside}</div>
        );
      })}
    </div>
  );
}

export function EventFeed({ rows, projects }: { rows: EventRow[]; projects?: ProjectInfo[] }) {
  if (!rows.length) return <Empty label="No events in this period." />;
  return (
    <div style={{ maxHeight: 320, overflow: "auto" }}>
      {rows.map((e) => (
        <details key={e.id} className="border-t border-border text-xs">
          <summary className="flex items-center gap-3 py-1.5 cursor-pointer">
            <span className="shrink-0 text-text-dim tabular-nums" style={{ width: 56 }} title={new Date(e.ts).toLocaleString()}>{relTime(e.ts)}</span>
            <span className="shrink-0 text-text font-medium truncate" style={{ width: 116 }}>{e.topic}</span>
            <span className="text-text-muted truncate flex-1 min-w-0">{projects && <span className="text-text">{projects.find((p) => p.id === e.project_id)?.name ?? "Another project"} · </span>}{eventSummary(e)}</span>
          </summary>
          <pre className="bg-bg-input rounded p-2 mb-2 text-text-muted overflow-auto" style={{ whiteSpace: "pre-wrap", wordBreak: "break-word" }}>
            {JSON.stringify({ app: e.app, source: e.source, user_id: e.user_id || undefined, session_id: e.session_id || undefined, props: e.props }, null, 2)}
          </pre>
        </details>
      ))}
    </div>
  );
}

function eventSummary(e: EventRow): string {
  const props = Object.entries(e.props ?? {}).slice(0, 4)
    .map(([k, v]) => `${k}: ${typeof v === "object" ? JSON.stringify(v) : String(v)}`);
  return [e.app, ...props].join(" · ");
}
