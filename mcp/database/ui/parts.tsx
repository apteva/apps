// Small building blocks shared by the Database panel's tabs, in the same
// visual language as the SaaS panel.

import { useEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";

export const CONTROL = "w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text";
export const CONTROL_INLINE = "bg-bg-input border border-border rounded px-2 py-1 text-xs text-text";

export function grid(columns: string, gap = 12): CSSProperties {
  return { display: "grid", gridTemplateColumns: columns, gap };
}

export const AUTO_METRICS = grid("repeat(auto-fit, minmax(150px, 1fr))");
export const AUTO_CARDS = grid("repeat(auto-fill, minmax(280px, 1fr))");

export function tone(kind?: string): string {
  switch (kind) {
    case "done":
    case "ready":
    case "live":
    case "indexed":
    case "ok":
      return "bg-green/15 text-green";
    case "running":
    case "building":
    case "moving":
    case "aptevadb":
    case "accent":
      return "bg-accent/15 text-accent";
    case "warn":
    case "scan":
    case "sort":
      return "bg-warn/10 text-warn";
    case "failed":
    case "error":
    case "danger":
      return "bg-red/15 text-red";
    default:
      return "bg-bg-hover text-text-dim";
  }
}

export function Tag({ kind, children, title }: { kind?: string; children: ReactNode; title?: string }) {
  return (
    <span title={title} className={`inline-flex items-center px-1.5 py-0.5 rounded text-xs font-medium whitespace-nowrap ${tone(kind)}`}>
      {children}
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
    danger: "bg-red/10 text-red hover:opacity-80 border border-red/30",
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

/** Underlined section tabs, as in the SaaS header. */
export function Tabs<T extends string>({ tabs, value, onChange, label }: {
  tabs: Array<{ id: T; label: string; count?: number }>;
  value: T;
  onChange: (id: T) => void;
  label: string;
}) {
  return (
    <nav className="flex items-end gap-1 flex-wrap" aria-label={label}>
      {tabs.map((t) => (
        <button
          key={t.id}
          type="button"
          onClick={() => onChange(t.id)}
          aria-current={value === t.id ? "page" : undefined}
          className={`px-3 py-2 text-sm border-b-2 whitespace-nowrap ${value === t.id ? "border-accent text-text font-medium" : "border-transparent text-text-dim hover:text-text"}`}
        >
          {t.label}
          {t.count !== undefined && t.count > 0 && <span className="ml-1.5 text-xs text-text-dim">{t.count}</span>}
        </button>
      ))}
    </nav>
  );
}

/** A compact segmented switch for views inside a section. */
export function Segmented<T extends string>({ options, value, onChange, label }: {
  options: Array<{ id: T; label: string }>;
  value: T;
  onChange: (id: T) => void;
  label: string;
}) {
  return (
    <div role="tablist" aria-label={label} className="inline-flex border border-border rounded overflow-hidden">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          role="tab"
          aria-selected={value === o.id}
          onClick={() => onChange(o.id)}
          className={`px-2.5 py-1 text-xs whitespace-nowrap ${value === o.id ? "bg-bg-hover text-text font-medium" : "text-text-dim hover:text-text"}`}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: ReactNode }) {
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

export function Notice({ kind = "info", children, onClose }: { kind?: "info" | "warn" | "error" | "ok"; children: ReactNode; onClose?: () => void }) {
  const style = kind === "error"
    ? "border-red/30 bg-red/10 text-red"
    : kind === "warn"
      ? "border-warn/50 bg-warn/10 text-warn"
      : kind === "ok"
        ? "border-green/30 bg-green/10 text-green"
        : "border-border bg-bg-input text-text-dim";
  return (
    <div role={kind === "error" ? "alert" : "status"} className={`border rounded px-3 py-2 text-xs flex items-start gap-2 ${style}`}>
      <div className="flex-1 min-w-0">{children}</div>
      {onClose && <button type="button" className="text-xs underline" onClick={onClose} aria-label="Dismiss">Close</button>}
    </div>
  );
}

/** Key/value rows for detail cards. */
export function Rows({ rows }: { rows: Array<[string, ReactNode]> }) {
  const visible = rows.filter(([, v]) => v !== undefined && v !== null && v !== "" && v !== false);
  return (
    <dl style={grid("minmax(110px, 35%) minmax(0, 1fr)", 6)} className="text-sm">
      {visible.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-text-dim">{k}</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Modal dialog over the panel. */
export function Dialog({ title, onClose, children, footer, wide }: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
}) {
  // A stray click or Escape closes the dialog only while nothing was typed.
  const typed = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape" && !typed.current) close.current(); };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/60"
      onMouseDown={(e) => { if (e.target === e.currentTarget && !typed.current) onClose(); }}
      onChange={() => { typed.current = true; }}
      role="dialog"
      aria-modal="true"
      aria-label={title}
    >
      <div className={`bg-bg-card border border-border rounded-lg w-full ${wide ? "max-w-2xl" : "max-w-lg"} shadow-2xl flex flex-col`} style={{ maxHeight: "90vh" }}>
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

/** A destructive action that asks for the object's name before it runs. */
export function ConfirmDialog({ title, name, children, action, onConfirm, onClose, busy }: {
  title: string;
  name: string;
  children: ReactNode;
  action: string;
  onConfirm: () => void;
  onClose: () => void;
  busy?: boolean;
}) {
  const [typed, setTyped] = useState("");
  return (
    <Dialog
      title={title}
      onClose={onClose}
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="danger" busy={busy} disabled={typed !== name} onClick={onConfirm}>{action}</Button>
      </>}
    >
      <div className="text-sm text-text-dim space-y-2">{children}</div>
      <Field label={`Type ${name} to confirm`}>
        <input className={CONTROL} value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus aria-label="Confirm name" />
      </Field>
    </Dialog>
  );
}

/** A horizontal bar; value is a share between 0 and 1. */
export function Bar({ value, kind = "accent" }: { value: number; kind?: "accent" | "warn" | "red" | "green" }) {
  const pct = Math.max(0, Math.min(100, Math.round(value * 1000) / 10));
  const fill = { accent: "bg-accent", warn: "bg-warn", red: "bg-red", green: "bg-green" }[kind];
  return (
    <div className="h-1.5 rounded-full bg-bg-hover overflow-hidden w-full">
      <div className={`h-full ${fill}`} style={{ width: `${pct}%` }} />
    </div>
  );
}

export function Mono({ children, dim }: { children: ReactNode; dim?: boolean }) {
  return <span className={`font-mono text-xs ${dim ? "text-text-dim" : ""}`}>{children}</span>;
}

/** Copies text to the clipboard and says so for a moment. */
export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <Button onClick={() => {
      void navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); }).catch(() => {});
    }}>{done ? "Copied" : label}</Button>
  );
}

/** A table head cell that sorts on click. */
export function SortHead({ label, active, direction, onClick, right, sub }: {
  label: string;
  active: boolean;
  direction: "asc" | "desc";
  onClick: () => void;
  right?: boolean;
  sub?: ReactNode;
}) {
  return (
    <th className={`px-3 py-2 font-medium whitespace-nowrap ${right ? "text-right" : "text-left"}`}>
      <button type="button" onClick={onClick} className={`inline-flex items-center gap-1 hover:text-text ${active ? "text-text" : "text-text-dim"}`}>
        {label}
        <span className="text-xs">{active ? (direction === "asc" ? "↑" : "↓") : ""}</span>
      </button>
      {sub && <div className="text-xs text-text-dim font-normal">{sub}</div>}
    </th>
  );
}
