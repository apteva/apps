// Pure helpers for the Backup panel; kept apart from React so bun can test them.

// parseRetention accepts a whole number of 0 or more. An empty field is an
// error, never "0 = keep everything".
export function parseRetention(value: string): number | null {
  const trimmed = value.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const n = Number(trimmed);
  return Number.isSafeInteger(n) ? n : null;
}

// A restore request is one long HTTP call. When a proxy or the browser drops
// it, the server keeps restoring; the panel must not report a plain failure.
export function restoreConnectionDropped(error: unknown): boolean {
  if (error instanceof TypeError) return true; // fetch network failure
  const message = error instanceof Error ? error.message : String(error);
  return /^(502|503|504)(:|$)/.test(message.trim());
}

export interface InstanceOption { id: number | string; eligible: boolean }

// Preselect the original host only when it is still a selectable option, so
// the dialog never sends a host the dropdown does not show.
export function initialRestoreTarget(originalID: string | undefined, instances: InstanceOption[]): string {
  if (!originalID) return "";
  return instances.some((item) => String(item.id) === originalID && item.eligible) ? originalID : "";
}

export function isEligibleTarget(targetID: string, instances: InstanceOption[]): boolean {
  return targetID !== "" && instances.some((item) => String(item.id) === targetID && item.eligible);
}

// Refresh history quickly only while something is queued or running, and not
// at all while the tab is hidden.
export function runsPollInterval(statuses: string[]): number {
  return statuses.some((s) => s === "queued" || s === "running") ? 15_000 : 60_000;
}
