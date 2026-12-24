export const LIVE_STATUSES = new Set(["initiated", "ringing", "answering", "in-progress", "answered"]);
export const TERMINAL_STATUSES = new Set(["completed", "failed", "no-answer", "busy", "canceled"]);

export function statusClass(status: string): string {
  if (status === "in-progress" || status === "answered") return "bg-success/10 text-success border-success/30";
  if (status === "ringing" || status === "initiated") return "bg-info/10 text-info border-info/30";
  if (status === "failed" || status === "busy" || status === "no-answer") return "bg-error/10 text-error border-error/30";
  if (status === "canceled") return "bg-warn/10 text-warn border-warn/30";
  return "bg-bg-subtle text-text-muted border-border";
}

export function recordingStatusLabel(status: string): string {
  switch (status) {
    case "stored": return "Stored successfully";
    case "provider_only": return "Carrier cloud";
    case "importing": return "Copying to Storage";
    case "pending": return "Processing";
    case "failed": return "Storage import failed";
    case "absent": return "Unavailable";
    default: return status || "Processing";
  }
}

export function parseTime(iso: string): number {
  const value = new Date(iso).getTime();
  return Number.isFinite(value) ? value : 0;
}

export function duration(call: { answeredAt: string; endedAt: string }, now: number): string {
  const start = parseTime(call.answeredAt);
  if (!start) return "";
  const end = parseTime(call.endedAt) || now;
  const total = Math.max(0, Math.floor((end - start) / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  if (hours) return `${hours}h ${minutes}m`;
  if (minutes) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

export function relative(iso: string, now: number): string {
  const time = parseTime(iso);
  if (!time) return "";
  const seconds = Math.max(0, Math.floor((now - time) / 1000));
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  return `${Math.floor(hours / 24)}d ago`;
}

/** A server time in the reader's own time zone and format. */
export function localTime(iso: string): string {
  const time = parseTime(iso);
  return time ? new Date(time).toLocaleString() : "";
}
