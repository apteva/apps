// Small building blocks shared by the SaaS panel tabs.

import type { CSSProperties, ReactNode } from "react";
import { statusLabel } from "./lib";

export const CONTROL = "w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text";

export function grid(columns: string, gap = 12): CSSProperties {
  return { display: "grid", gridTemplateColumns: columns, gap };
}

export const AUTO_CARDS = grid("repeat(auto-fill, minmax(280px, 1fr))");

export function tone(status?: string): string {
  switch (status) {
    case "active":
    case "allowed":
    case "succeeded":
    case "applied":
    case "paid":
      return "bg-green/15 text-green";
    case "trialing":
    case "provisioning":
    case "applying":
    case "running":
    case "pending":
    case "processing":
      return "bg-accent/15 text-accent";
    case "scheduled":
    case "awaiting_payment":
    case "awaiting_payment_method":
    case "past_due":
    case "suspended":
    case "cancelling":
    case "grace":
      return "bg-warn/10 text-warn";
    case "cancelled":
    case "failed":
    case "denied":
    case "revoked":
    case "removed":
      return "bg-red/15 text-red";
    default:
      return "bg-bg-hover text-text-dim";
  }
}

export function Badge({ status, label }: { status?: string; label?: string }) {
  if (!status && !label) return null;
  return (
    <span className={`inline-flex items-center px-1.5 py-0.5 rounded text-xs font-medium whitespace-nowrap ${tone(status)}`}>
      {label || statusLabel(status || "")}
    </span>
  );
}

export function Button({ children, onClick, disabled, kind = "normal", busy, title, type = "button" }: {
  children: ReactNode;
  onClick?: () => void;
  disabled?: boolean;
  kind?: "normal" | "primary" | "danger" | "ghost";
  busy?: boolean;
  title?: string;
  type?: "button" | "submit";
}) {
  const style = {
    normal: "bg-bg-input text-text hover:bg-bg-hover border border-border",
    primary: "bg-accent text-bg hover:bg-accent-hover font-semibold",
    danger: "bg-red/10 text-red hover:bg-red/10 border border-red/30",
    ghost: "text-text-dim hover:text-text hover:bg-bg-hover",
  }[kind];
  return (
    <button
      type={type}
      title={title}
      disabled={disabled || busy}
      onClick={onClick}
      className={`inline-flex items-center justify-center gap-1.5 px-2.5 py-1.5 rounded text-xs whitespace-nowrap disabled:opacity-50 ${style}`}
    >
      {busy ? "Working..." : children}
    </button>
  );
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <label className="block min-w-0">
      <span className="block text-xs text-text-dim mb-1">{label}</span>
      {children}
      {hint && <span className="block text-xs text-text-dim mt-1">{hint}</span>}
    </label>
  );
}

export function Card({ title, actions, children, padded = true }: {
  title?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  padded?: boolean;
}) {
  return (
    <section className="bg-bg-card border border-border rounded-lg min-w-0 overflow-hidden">
      {(title || actions) && (
        <header className="flex items-center gap-2 px-4 py-2.5 border-b border-border">
          <h3 className="text-sm font-semibold flex-1 min-w-0 truncate">{title}</h3>
          {actions}
        </header>
      )}
      <div className={padded ? "p-4" : ""}>{children}</div>
    </section>
  );
}

export function Metric({ label, value, sub, warn, onClick }: {
  label: string;
  value: ReactNode;
  sub?: ReactNode;
  warn?: boolean;
  onClick?: () => void;
}) {
  const body = (
    <>
      <div className="text-xs text-text-dim">{label}</div>
      <div className={`text-2xl font-semibold tabular-nums mt-1 ${warn ? "text-warn" : "text-text"}`}>{value}</div>
      {sub && <div className="text-xs text-text-dim mt-1 truncate">{sub}</div>}
    </>
  );
  const cls = "bg-bg-card border border-border rounded-lg px-4 py-3 min-w-0 text-left";
  return onClick
    ? <button type="button" onClick={onClick} className={`${cls} hover:bg-bg-hover`}>{body}</button>
    : <div className={cls}>{body}</div>;
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="px-4 py-6 text-sm text-text-dim text-center">{children}</div>;
}

export function Notice({ kind = "info", children }: { kind?: "info" | "warn" | "error"; children: ReactNode }) {
  const style = kind === "error"
    ? "border-red/30 bg-red/10 text-red"
    : kind === "warn"
      ? "border-warn/50 bg-warn/10 text-warn"
      : "border-border bg-bg-input text-text-dim";
  return <div className={`border rounded px-3 py-2 text-xs ${style}`}>{children}</div>;
}

/** Key/value rows for detail cards. */
export function Rows({ rows }: { rows: Array<[string, ReactNode]> }) {
  const visible = rows.filter(([, v]) => v !== undefined && v !== null && v !== "" && v !== false);
  return (
    <dl style={grid("minmax(110px, 35%) minmax(0, 1fr)", 6)} className="text-sm">
      {visible.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-text-dim">{k}</dt>
          <dd className="min-w-0 truncate">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Modal dialog over the panel. */
export function Dialog({ title, onClose, children, footer }: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
}) {
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/60"
      onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}
      role="dialog"
      aria-label={title}
    >
      <div className="bg-bg-card border border-border rounded-lg w-full max-w-lg shadow-2xl flex flex-col" style={{ maxHeight: "90vh" }}>
        <header className="flex items-center gap-2 px-4 py-3 border-b border-border">
          <h2 className="text-sm font-semibold flex-1">{title}</h2>
          <Button kind="ghost" onClick={onClose}>Close</Button>
        </header>
        <div className="p-4 space-y-3 overflow-y-auto">{children}</div>
        {footer && <footer className="px-4 py-3 border-t border-border flex items-center justify-end gap-2">{footer}</footer>}
      </div>
    </div>
  );
}

/** A horizontal bar for used / included. */
export function Meter({ used, total }: { used: number; total: number }) {
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  return (
    <div className="h-1.5 rounded-full bg-bg-hover overflow-hidden">
      <div className={`h-full ${pct >= 100 ? "bg-red" : pct >= 80 ? "bg-warn" : "bg-accent"}`} style={{ width: `${pct}%` }} />
    </div>
  );
}

export function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-xs">{children}</span>;
}
