// Shared building blocks for the Functions panel: status badges, tabs,
// times and sizes. Only dashboard-shipped utility classes are used here (see
// the dashboard's built CSS): panel sources are not scanned by the
// dashboard's Tailwind build.

import type { ReactNode } from "react";

export type Tone = "green" | "red" | "blue" | "accent" | "muted";

const toneClass: Record<Tone, string> = {
  green: "bg-green/15 text-green",
  red: "bg-red/15 text-red",
  blue: "bg-blue/15 text-blue",
  accent: "bg-accent/15 text-accent",
  muted: "bg-border text-text-muted",
};

export function Badge({ tone, children, title }: { tone: Tone; children: ReactNode; title?: string }) {
  return <span title={title} className={`inline-flex items-center rounded px-2 py-0.5 text-xs whitespace-nowrap ${toneClass[tone]}`}>{children}</span>;
}

// A small coloured dot, drawn inline so it never depends on rare utilities.
export function Dot({ tone, title }: { tone: Tone; title?: string }) {
  const color = { green: "var(--success, #22c55e)", red: "var(--error, #ef4444)", blue: "var(--info, #3b82f6)", accent: "var(--accent)", muted: "var(--text-dim)" }[tone];
  return <span title={title} aria-hidden="true" className="inline-block rounded-full flex-shrink-0" style={{ width: 8, height: 8, background: color }} />;
}

export function Tabs<T extends string>({ tabs, value, onChange, label }: {
  tabs: Array<[T, string, ReactNode?]>;
  value: T;
  onChange: (value: T) => void;
  label: string;
}) {
  return (
    <div role="tablist" aria-label={label} className="flex items-center gap-1 overflow-auto">
      {tabs.map(([id, text, extra]) => (
        <button
          key={id}
          type="button"
          role="tab"
          aria-selected={value === id}
          onClick={() => onChange(id)}
          className={`inline-flex items-center gap-2 whitespace-nowrap px-3 py-2 text-sm border-b-2 ${value === id ? "border-accent text-text font-medium" : "border-transparent text-text-muted hover:text-text"}`}
        >{text}{extra}</button>
      ))}
    </div>
  );
}

export function Chip({ active, onClick, children, count }: { active: boolean; onClick: () => void; children: ReactNode; count?: number }) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={`inline-flex items-center gap-1 rounded-full border px-3 py-1 text-xs ${active ? "border-accent text-accent bg-accent/10" : "border-border text-text-muted hover:bg-bg-input"}`}
    >{children}{count != null && <span className="text-text-dim">{count.toLocaleString()}</span>}</button>
  );
}

export function EmptyState({ children }: { children: ReactNode }) {
  return <p className="px-4 py-6 text-sm text-text-muted text-center">{children}</p>;
}

// Parses stored timestamps, including legacy "YYYY-MM-DD HH:MM:SS" (UTC).
export function parseTime(value?: string | null): Date | null {
  if (!value) return null;
  const normalized = /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}/.test(value) ? value.replace(" ", "T") + "Z" : value;
  const d = new Date(normalized);
  return isNaN(d.getTime()) ? null : d;
}

// "just now", "5 min ago", "3 h ago", "2 d ago", "3 wk ago", then a date.
export function ago(value?: string | null, now = Date.now()): string {
  const d = parseTime(value);
  if (!d) return "—";
  const s = Math.max(0, (now - d.getTime()) / 1000);
  if (s < 45) return "just now";
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  if (s < 14 * 86400) return `${Math.round(s / 86400)} d ago`;
  if (s < 60 * 86400) return `${Math.round(s / (7 * 86400))} wk ago`;
  return d.toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
}

export function exactTime(value?: string | null): string {
  const d = parseTime(value);
  return d ? d.toLocaleString() : "";
}

export function bytes(n: number): string {
  if (!n || n < 1024) return `${n || 0} B`;
  const unit = Math.min(4, Math.floor(Math.log2(n) / 10));
  return `${(n / 1024 ** unit).toFixed(1)} ${["B", "KiB", "MiB", "GiB", "TiB"][unit]}`;
}

export function percent(rate: number): string {
  if (!rate) return "0%";
  if (rate < 0.001) return "<0.1%";
  return `${(rate * 100).toFixed(rate < 0.1 ? 1 : 0)}%`;
}

export const inputCls = "bg-bg-input border border-border rounded px-2 py-1 text-sm text-text";
export const buttonCls = "inline-flex items-center gap-1 rounded border border-border px-3 py-1 text-sm text-text-muted hover:bg-bg-input disabled:opacity-50";
export const primaryButtonCls = "inline-flex items-center gap-1 rounded border border-accent px-3 py-1 text-sm text-accent hover:bg-accent hover:text-bg disabled:opacity-50";
