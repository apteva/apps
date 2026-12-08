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

export interface SelectedScope { kind: "platform" | "fleet_tenant" | "app_data"; id?: string; source_app?: string }

// Scope selector keys: "platform", "fleet:<tenant>", "app:<provider app>".
// Instance keys ("instance:<id>") carry folder paths and are built elsewhere.
export function scopeFromKey(key: string): SelectedScope {
  if (key.startsWith("fleet:")) return { kind: "fleet_tenant", id: key.slice(6), source_app: "fleet" };
  if (key.startsWith("app:")) return { kind: "app_data", id: key.slice(4), source_app: key.slice(4) };
  return { kind: "platform" };
}

// History filter for a selector key: scope_kind plus scope_id when narrowed.
export function historyFilterForKey(key: string): { scope_kind: string; scope_id?: string } {
  if (key.startsWith("instance:")) return { scope_kind: "instance", scope_id: key.slice(9) };
  const scope = scopeFromKey(key);
  return scope.id ? { scope_kind: scope.kind, scope_id: scope.id } : { scope_kind: scope.kind };
}
