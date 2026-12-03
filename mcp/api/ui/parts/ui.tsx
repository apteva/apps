import { useEffect, useRef, useState } from "react";
import type { ReactNode, CSSProperties, ButtonHTMLAttributes } from "react";

// Only theme classes the dashboard stylesheet ships are used here; layout
// grids and one-off sizes use inline styles, because panel sources are not
// scanned by the dashboard's Tailwind build.

export const inputCls =
  "w-full bg-bg-input text-text border border-border rounded px-3 py-1.5 text-sm " +
  "focus:outline-none focus:border-accent disabled:opacity-50";
export const monoInputCls = inputCls + " font-mono";

export function grid(columns: string, gap = 12): CSSProperties {
  return { display: "grid", gridTemplateColumns: columns, gap };
}

type ButtonTone = "primary" | "secondary" | "ghost" | "danger";

export function Button({ tone = "secondary", small, children, className = "", ...rest }: {
  tone?: ButtonTone; small?: boolean; children: ReactNode; className?: string;
} & ButtonHTMLAttributes<HTMLButtonElement>) {
  const base = "inline-flex items-center gap-1 rounded border transition-colors disabled:opacity-50 " +
    (small ? "px-2 py-1 text-xs " : "px-3 py-1.5 text-sm ");
  const tones: Record<ButtonTone, string> = {
    primary: "bg-accent text-bg border-accent hover:bg-accent-hover font-medium",
    secondary: "bg-bg-card text-text border-border hover:bg-bg-hover",
    ghost: "text-text-muted border-transparent hover:text-text hover:bg-bg-hover",
    danger: "text-red border-red/40 hover:bg-red/10",
  };
  return <button type="button" className={base + tones[tone] + " " + className} {...rest}>{children}</button>;
}

export type Tone = "ok" | "warn" | "error" | "info" | "muted" | "accent";

const toneCls: Record<Tone, string> = {
  ok: "bg-green/10 text-green border-green/30",
  warn: "bg-yellow/10 text-yellow border-yellow/30",
  error: "bg-red/10 text-red border-red/30",
  info: "bg-blue/10 text-blue border-blue/40",
  muted: "bg-bg text-text-muted border-border",
  accent: "bg-accent/10 text-accent border-accent/30",
};

export function Pill({ tone = "muted", children, title }: { tone?: Tone; children: ReactNode; title?: string }) {
  return <span title={title} className={"inline-flex items-center gap-1 text-xs px-2 rounded border whitespace-nowrap " + toneCls[tone]} style={{ paddingTop: 1, paddingBottom: 1 }}>{children}</span>;
}

export function Dot({ tone }: { tone: Tone }) {
  const color = { ok: "var(--green, #22c55e)", warn: "var(--yellow, #eab308)", error: "var(--red, #ef4444)", info: "var(--blue, #3b82f6)", muted: "var(--text-dim, #888)", accent: "var(--accent, #f97316)" }[tone];
  return <span aria-hidden="true" style={{ width: 7, height: 7, borderRadius: 999, background: color, display: "inline-block", flexShrink: 0 }} />;
}

const methodTone: Record<string, Tone> = { GET: "info", HEAD: "info", POST: "ok", PUT: "warn", PATCH: "warn", DELETE: "error", ANY: "muted", OPTIONS: "muted" };

export function MethodBadge({ method }: { method: string }) {
  return <span className={"inline-block text-center font-mono text-xs rounded border " + toneCls[methodTone[method] || "muted"]} style={{ minWidth: 58, padding: "1px 4px" }}>{method}</span>;
}

export function Field({ label, hint, children, className = "" }: { label: string; hint?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <label className={"block min-w-0 " + className}>
      <div className="text-xs font-medium text-text-muted mb-1">{label}</div>
      {children}
      {hint && <div className="text-xs text-text-dim mt-1">{hint}</div>}
    </label>
  );
}

export function Section({ title, description, actions, children, flush }: {
  title: ReactNode; description?: ReactNode; actions?: ReactNode; children: ReactNode; flush?: boolean;
}) {
  return (
    <section className="border border-border rounded bg-bg-card">
      <header className="flex items-center gap-3 px-4 py-3 border-b border-border">
        <div className="min-w-0 flex-1">
          <h3 className="text-sm font-semibold text-text">{title}</h3>
          {description && <p className="text-xs text-text-dim mt-1">{description}</p>}
        </div>
        {actions && <div className="flex items-center gap-2 flex-shrink-0">{actions}</div>}
      </header>
      <div className={flush ? "" : "p-4"}>{children}</div>
    </section>
  );
}

export function StatCard({ label, value, hint, tone }: { label: string; value: ReactNode; hint?: ReactNode; tone?: Tone }) {
  const color = tone === "warn" ? "text-yellow" : tone === "error" ? "text-red" : tone === "ok" ? "text-green" : "text-text";
  return (
    <div className="border border-border rounded bg-bg-card px-4 py-3 min-w-0">
      <div className="text-xs text-text-dim">{label}</div>
      <div className={"text-2xl font-semibold mt-1 " + color}>{value}</div>
      {hint && <div className="text-xs text-text-dim mt-1 truncate">{hint}</div>}
    </div>
  );
}

export function EmptyState({ icon, title, hint, action }: { icon?: ReactNode; title: string; hint?: string; action?: ReactNode }) {
  return (
    <div className="px-6 py-10 text-center">
      {icon && <div className="inline-flex items-center justify-center mb-3 text-text-dim">{icon}</div>}
      <div className="text-text font-medium mb-1">{title}</div>
      {hint && <div className="text-text-dim text-sm mx-auto" style={{ maxWidth: 440 }}>{hint}</div>}
      {action && <div className="mt-4 inline-flex">{action}</div>}
    </div>
  );
}

export function CopyBox({ value, mono = true, label }: { value: string; mono?: boolean; label?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="min-w-0">
      {label && <div className="text-xs text-text-dim mb-1">{label}</div>}
      <div className="flex items-stretch border border-border rounded overflow-hidden">
        <input readOnly value={value} onFocus={(e) => e.currentTarget.select()}
          className={"flex-1 min-w-0 bg-bg-input px-2 py-1.5 text-sm text-text truncate focus:outline-none " + (mono ? "font-mono" : "")} />
        <button type="button" className="px-3 text-xs bg-bg-card text-text-muted hover:text-text border-l border-border"
          onClick={async () => { try { await navigator.clipboard.writeText(value); setCopied(true); setTimeout(() => setCopied(false), 1500); } catch { /* ignore */ } }}>
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
    </div>
  );
}

export function CopyIcon({ value }: { value: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button type="button" title={copied ? "Copied" : "Copy"} className="text-text-dim hover:text-text inline-flex items-center"
      onClick={async (e) => { e.stopPropagation(); try { await navigator.clipboard.writeText(value); setCopied(true); setTimeout(() => setCopied(false), 1200); } catch { /* ignore */ } }}>
      {copied ? <CheckIcon /> : <CopyGlyph />}
    </button>
  );
}

function useEscape(onClose: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
}

export function Modal({ title, children, footer, onClose, width = 520 }: {
  title: ReactNode; children: ReactNode; footer?: ReactNode; onClose: () => void; width?: number;
}) {
  useEscape(onClose);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center" style={{ background: "rgba(0,0,0,0.5)" }}
      onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="bg-bg border border-border rounded shadow-lg flex flex-col" style={{ width, maxWidth: "92vw", maxHeight: "86vh" }}>
        <header className="flex items-center justify-between px-4 py-3 border-b border-border">
          <h3 className="text-text font-semibold">{title}</h3>
          <button type="button" onClick={onClose} className="text-text-dim hover:text-text" title="Close"><CloseIcon /></button>
        </header>
        <div className="p-4 overflow-auto flex-1">{children}</div>
        {footer && <footer className="px-4 py-3 border-t border-border flex justify-end gap-2">{footer}</footer>}
      </div>
    </div>
  );
}

export function Drawer({ title, subtitle, children, footer, onClose, width = 560 }: {
  title: ReactNode; subtitle?: ReactNode; children: ReactNode; footer?: ReactNode; onClose: () => void; width?: number;
}) {
  useEscape(onClose);
  return (
    <div className="fixed inset-0 z-50 flex justify-end" style={{ background: "rgba(0,0,0,0.4)" }}
      onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="h-full bg-bg border-l border-border flex flex-col shadow-lg" style={{ width, maxWidth: "96vw" }}>
        <header className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border">
          <div className="min-w-0">
            <h3 className="text-text font-semibold truncate">{title}</h3>
            {subtitle && <div className="text-xs text-text-dim mt-1">{subtitle}</div>}
          </div>
          <button type="button" onClick={onClose} className="text-text-dim hover:text-text" title="Close"><CloseIcon /></button>
        </header>
        <div className="flex-1 overflow-auto px-5 py-4 space-y-5">{children}</div>
        {footer && <footer className="px-5 py-3 border-t border-border flex justify-end gap-2">{footer}</footer>}
      </div>
    </div>
  );
}

export function FormBlock({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  return (
    <div className="space-y-3">
      <div>
        <div className="text-sm font-semibold text-text">{title}</div>
        {description && <div className="text-xs text-text-dim mt-1">{description}</div>}
      </div>
      {children}
    </div>
  );
}

export function Confirm({ title, message, confirmLabel, danger, typeToConfirm, onConfirm, onClose }: {
  title: string; message: ReactNode; confirmLabel: string; danger?: boolean; typeToConfirm?: string;
  onConfirm: () => Promise<unknown> | void; onClose: () => void;
}) {
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const blocked = !!typeToConfirm && typed !== typeToConfirm;
  return (
    <Modal title={title} onClose={onClose} width={440} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button tone={danger ? "danger" : "primary"} disabled={busy || blocked}
        onClick={async () => { setBusy(true); try { await onConfirm(); onClose(); } finally { setBusy(false); } }}>
        {busy ? "Working…" : confirmLabel}
      </Button>
    </>}>
      <div className="text-sm text-text-muted space-y-3">
        <div>{message}</div>
        {typeToConfirm && <Field label={`Type ${typeToConfirm} to confirm`}><input className={monoInputCls} value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus /></Field>}
      </div>
    </Modal>
  );
}

export function Toggle({ checked, onChange, label, hint }: { checked: boolean; onChange(v: boolean): void; label: ReactNode; hint?: ReactNode }) {
  return (
    <label className="flex items-start gap-2 text-sm text-text cursor-pointer">
      <input type="checkbox" className="mt-1" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span className="min-w-0"><span>{label}</span>{hint && <span className="block text-xs text-text-dim">{hint}</span>}</span>
    </label>
  );
}

export function Segmented<T extends string>({ value, options, onChange }: { value: T; options: { value: T; label: string }[]; onChange(v: T): void }) {
  return (
    <div className="inline-flex rounded border border-border overflow-hidden text-sm">
      {options.map((o, i) => (
        <button key={o.value} type="button" onClick={() => onChange(o.value)}
          className={"px-3 py-1 " + (i ? "border-l border-border " : "") + (value === o.value ? "bg-bg-hover text-text font-medium" : "bg-bg-card text-text-muted hover:text-text")}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** Editable list of short strings (origins, CIDRs, scopes…). */
export function ListEditor({ values, onChange, placeholder, mono = true }: { values: string[]; onChange(v: string[]): void; placeholder: string; mono?: boolean }) {
  const [draft, setDraft] = useState("");
  const add = () => {
    const parts = draft.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
    if (!parts.length) return;
    onChange(Array.from(new Set([...values, ...parts])));
    setDraft("");
  };
  return (
    <div className="space-y-2">
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {values.map((v) => (
            <span key={v} className={"inline-flex items-center gap-1 text-xs px-2 py-1 rounded border border-border bg-bg-input text-text " + (mono ? "font-mono" : "")}>
              {v}
              <button type="button" className="text-text-dim hover:text-red" title="Remove" onClick={() => onChange(values.filter((x) => x !== v))}><CloseIcon size={12} /></button>
            </span>
          ))}
        </div>
      )}
      <div className="flex gap-2">
        <input className={mono ? monoInputCls : inputCls} value={draft} placeholder={placeholder}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }} />
        <Button onClick={add} disabled={!draft.trim()}>Add</Button>
      </div>
    </div>
  );
}

export interface PickOption { value: string; label: string; detail?: string; muted?: boolean }

/** Searchable dropdown. With allowCustom, typed text that matches nothing can be used as is. */
export function Picker({ value, options, onChange, placeholder = "Choose…", loading, allowCustom = true, mono, emptyText = "Nothing found" }: {
  value: string; options: PickOption[]; onChange(v: string): void; placeholder?: string; loading?: boolean;
  allowCustom?: boolean; mono?: boolean; emptyText?: string;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const [active, setActive] = useState(0);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => { if (box.current && !box.current.contains(e.target as Node)) setOpen(false); };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, [open]);
  const needle = q.trim().toLowerCase();
  const shown = options.filter((o) => !needle || `${o.label} ${o.value} ${o.detail || ""}`.toLowerCase().includes(needle));
  const custom = allowCustom && q.trim() && !options.some((o) => o.value === q.trim()) ? q.trim() : "";
  const rows: PickOption[] = [...shown, ...(custom ? [{ value: custom, label: `Use "${custom}"`, muted: true }] : [])];
  const selected = options.find((o) => o.value === value);
  const pick = (v: string) => { onChange(v); setOpen(false); setQ(""); };
  return (
    <div ref={box} className="relative">
      <button type="button" className={inputCls + " flex items-center gap-2 text-left"} onClick={() => { setOpen((o) => !o); setActive(0); }}>
        <span className={"flex-1 min-w-0 truncate " + (mono ? "font-mono " : "") + (value ? "text-text" : "text-text-dim")}>
          {selected ? selected.label : value || placeholder}
        </span>
        {selected?.detail && <span className="text-xs text-text-dim truncate" style={{ maxWidth: "45%" }}>{selected.detail}</span>}
        <ChevronDown />
      </button>
      {open && (
        <div className="bg-bg border border-border rounded shadow-lg" style={{ position: "absolute", top: "100%", left: 0, minWidth: "100%", width: 340, maxWidth: "80vw", marginTop: 4, zIndex: 60 }}>
          <div className="p-2 border-b border-border">
            <input autoFocus className={inputCls} value={q} placeholder="Search" onChange={(e) => { setQ(e.target.value); setActive(0); }}
              onKeyDown={(e) => {
                if (e.key === "ArrowDown") { e.preventDefault(); setActive((a) => Math.min(a + 1, rows.length - 1)); }
                else if (e.key === "ArrowUp") { e.preventDefault(); setActive((a) => Math.max(a - 1, 0)); }
                else if (e.key === "Enter") { e.preventDefault(); if (rows[active]) pick(rows[active].value); }
                else if (e.key === "Escape") { setOpen(false); }
              }} />
          </div>
          <div style={{ maxHeight: 280, overflowY: "auto" }}>
            {loading && <div className="px-3 py-2 text-sm text-text-dim">Loading…</div>}
            {!loading && rows.length === 0 && <div className="px-3 py-2 text-sm text-text-dim">{emptyText}</div>}
            {rows.map((o, i) => (
              <button key={o.value + i} type="button" onMouseEnter={() => setActive(i)} onClick={() => pick(o.value)}
                className={"w-full flex items-center gap-3 px-3 py-2 text-left text-sm " + (i === active ? "bg-bg-hover" : "") + (o.value === value ? " text-accent" : o.muted ? " text-text-muted" : " text-text")}>
                <span className={"flex-1 min-w-0 truncate " + (mono && !o.muted ? "font-mono" : "")}>{o.label}</span>
                {o.detail && <span className="text-xs text-text-dim truncate" style={{ maxWidth: "50%" }}>{o.detail}</span>}
                {o.value === value && <CheckIcon />}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

/** Picker that collects several values as removable chips. */
export function MultiPicker({ values, options, onChange, placeholder = "Add…", loading, labelFor }: {
  values: string[]; options: PickOption[]; onChange(v: string[]): void; placeholder?: string; loading?: boolean; labelFor?(v: string): ReactNode;
}) {
  return (
    <div className="space-y-2">
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {values.map((v) => (
            <span key={v} className="inline-flex items-center gap-1 text-xs px-2 py-1 rounded border border-border bg-bg-input text-text">
              {labelFor ? labelFor(v) : v}
              <button type="button" className="text-text-dim hover:text-red" title="Remove" onClick={() => onChange(values.filter((x) => x !== v))}><CloseIcon size={12} /></button>
            </span>
          ))}
        </div>
      )}
      <Picker value="" placeholder={placeholder} loading={loading} options={options.filter((o) => !values.includes(o.value))}
        onChange={(v) => { if (v && !values.includes(v)) onChange([...values, v]); }} />
    </div>
  );
}

export function KeyValue({ rows }: { rows: [ReactNode, ReactNode][] }) {
  return (
    <div className="divide-y divide-border">
      {rows.map(([k, v], i) => (
        <div key={i} className="flex justify-between gap-4 py-2 text-sm">
          <span className="text-text-dim flex-shrink-0">{k}</span>
          <span className="text-text text-right min-w-0 truncate">{v}</span>
        </div>
      ))}
    </div>
  );
}

export function Table({ head, children, empty }: { head: ReactNode[]; children: ReactNode; empty?: ReactNode }) {
  return (
    <div className="overflow-auto">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b border-border text-text-dim text-xs">
            {head.map((h, i) => <th key={i} className="text-left font-medium px-4 py-2 whitespace-nowrap">{h}</th>)}
          </tr>
        </thead>
        <tbody className="divide-y divide-border">{children}</tbody>
      </table>
      {empty}
    </div>
  );
}

/** Parses a server timestamp. SQLite's "YYYY-MM-DD HH:MM:SS" is UTC, not local time. */
export function parseTime(value?: string | null): number {
  if (!value) return NaN;
  const v = value.trim();
  return Date.parse(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(:\d{2}(\.\d+)?)?$/.test(v) ? v.replace(" ", "T") + "Z" : v);
}

export function relTime(iso?: string): string {
  if (!iso) return "never";
  const t = parseTime(iso);
  if (Number.isNaN(t)) return iso;
  const diff = Date.now() - t;
  const future = diff < 0;
  const a = Math.abs(diff);
  const unit = a < 60_000 ? "just now" : a < 3_600_000 ? `${Math.floor(a / 60_000)}m` : a < 86_400_000 ? `${Math.floor(a / 3_600_000)}h` : a < 30 * 86_400_000 ? `${Math.floor(a / 86_400_000)}d` : new Date(t).toLocaleDateString();
  if (unit === "just now" || unit.includes("/") || unit.includes(".")) return unit;
  return future ? `in ${unit}` : `${unit} ago`;
}

export function fullTime(iso?: string): string {
  if (!iso) return "";
  const t = parseTime(iso);
  return Number.isNaN(t) ? iso : new Date(t).toLocaleString();
}

export function errorText(e: unknown): string {
  const raw = e instanceof Error ? e.message : String(e);
  const m = raw.match(/^\d{3}: ([\s\S]*)$/);
  const body = m ? m[1] : raw;
  try { const j = JSON.parse(body); if (j && typeof j.error === "string") return j.error; } catch { /* not JSON */ }
  return body || raw;
}

// ─── Icons (inline SVG using currentColor) ─────────────────────────────

function Svg({ size = 16, children }: { size?: number; children: ReactNode }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{children}</svg>;
}
export const GatewayIcon = ({ size = 18 }: { size?: number }) => <Svg size={size}><circle cx="5" cy="6" r="2" /><circle cx="5" cy="18" r="2" /><circle cx="19" cy="12" r="2" /><path d="M7 6h3a3 3 0 0 1 3 3v0a3 3 0 0 0 3 3h1" /><path d="M7 18h3a3 3 0 0 0 3-3v0a3 3 0 0 1 3-3" /></Svg>;
export const CloseIcon = ({ size = 16 }: { size?: number }) => <Svg size={size}><path d="M18 6 6 18" /><path d="m6 6 12 12" /></Svg>;
export const ChevronDown = () => <Svg size={14}><path d="m6 9 6 6 6-6" /></Svg>;
export const PlusIcon = () => <Svg size={14}><path d="M12 5v14" /><path d="M5 12h14" /></Svg>;
export const SearchIcon = () => <Svg size={14}><circle cx="11" cy="11" r="7" /><path d="m21 21-4.3-4.3" /></Svg>;
export const RefreshIcon = () => <Svg size={14}><path d="M21 12a9 9 0 1 1-3-6.7L21 8" /><path d="M21 3v5h-5" /></Svg>;
export const CopyGlyph = () => <Svg size={14}><rect x="9" y="9" width="12" height="12" rx="2" /><path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1" /></Svg>;
export const CheckIcon = () => <Svg size={14}><path d="M20 6 9 17l-5-5" /></Svg>;
export const KeyIcon = ({ size = 24 }: { size?: number }) => <Svg size={size}><circle cx="7.5" cy="15.5" r="4.5" /><path d="m21 2-9.6 9.6" /><path d="m15.5 7.5 3 3L22 7l-3-3" /></Svg>;
export const RouteIcon = ({ size = 24 }: { size?: number }) => <Svg size={size}><circle cx="6" cy="19" r="3" /><path d="M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15" /><circle cx="18" cy="5" r="3" /></Svg>;
export const LayersIcon = ({ size = 24 }: { size?: number }) => <Svg size={size}><path d="m12 2 10 5-10 5L2 7z" /><path d="m2 17 10 5 10-5" /><path d="m2 12 10 5 10-5" /></Svg>;
export const DocIcon = ({ size = 24 }: { size?: number }) => <Svg size={size}><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" /><path d="M14 2v6h6" /><path d="M9 13h6" /><path d="M9 17h4" /></Svg>;
export const ListIcon = ({ size = 24 }: { size?: number }) => <Svg size={size}><path d="M8 6h13" /><path d="M8 12h13" /><path d="M8 18h13" /><path d="M3 6h.01" /><path d="M3 12h.01" /><path d="M3 18h.01" /></Svg>;
export const ExternalIcon = () => <Svg size={13}><path d="M15 3h6v6" /><path d="M10 14 21 3" /><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" /></Svg>;
export const BoltIcon = ({ size = 13 }: { size?: number }) => <Svg size={size}><path d="M13 2 3 14h9l-1 8 10-12h-9z" /></Svg>;
export const AppIcon = ({ size = 13 }: { size?: number }) => <Svg size={size}><rect x="3" y="3" width="7" height="7" rx="1" /><rect x="14" y="3" width="7" height="7" rx="1" /><rect x="3" y="14" width="7" height="7" rx="1" /><rect x="14" y="14" width="7" height="7" rx="1" /></Svg>;
export const GlobeIcon = ({ size = 13 }: { size?: number }) => <Svg size={size}><circle cx="12" cy="12" r="10" /><path d="M2 12h20" /><path d="M12 2a15 15 0 0 1 0 20" /><path d="M12 2a15 15 0 0 0 0 20" /></Svg>;
export const SignalIcon = ({ size = 13 }: { size?: number }) => <Svg size={size}><path d="M2 12h3l3-8 4 16 3-8h7" /></Svg>;
export const TicketIcon = ({ size = 13 }: { size?: number }) => <Svg size={size}><path d="M3 8a2 2 0 0 0 2-2h14a2 2 0 0 0 2 2v2a2 2 0 0 0 0 4v2a2 2 0 0 0-2 2H5a2 2 0 0 0-2-2v-2a2 2 0 0 0 0-4z" /></Svg>;
export const LockIcon = () => <Svg size={13}><rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></Svg>;
