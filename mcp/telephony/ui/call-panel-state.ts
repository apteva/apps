const terminal = new Set(["completed", "failed", "no-answer", "busy", "canceled"]);
export const isEnded = (status: string) => terminal.has(status);

export interface PanelCallOptions<T> {
  /** Finished calls to keep. Pages loaded with "Load more" must not be cut. */
  limit?: number;
  /** Whether a call the live watcher reports belongs in the current search. */
  matches?: (call: T) => boolean;
  /** The list shows only calls in progress, so one that ends leaves it. */
  liveOnly?: boolean;
}

export function panelCalls<T extends {id:string; status:string; placedAt:string}>(live:T[], history:T[], options:PanelCallOptions<T> = {}):T[] {
  const { limit = 100, matches = () => true, liveOnly = false } = options;
  // History may finish after a live update. It must never resurrect a stale offer.
  const current = new Set(live.map(call => call.id));
  const listed = new Set(history.map(call => call.id));
  const recent = liveOnly ? [] : [
    ...live.filter(call => terminal.has(call.status) && (listed.has(call.id) || matches(call))),
    ...history.filter(call => terminal.has(call.status) && !current.has(call.id))];
  recent.sort((a,b) => Date.parse(b.placedAt) - Date.parse(a.placedAt));
  return [...live.filter(call => !terminal.has(call.status) && matches(call)), ...recent.slice(0,limit)];
}

export function needsRecordingRefresh(call:{status:string; recordingMode:string; answeredAt:string},
  rows:{storage_status:string; retry_blocked?:boolean}[]) {
  if (call.recordingMode !== "always") return false;
  if (!terminal.has(call.status)) return true;
  if (!rows.length) return Boolean(call.answeredAt);
  return rows.some(r => !r.retry_blocked && !["stored","absent","deleted"].includes(r.storage_status));
}
