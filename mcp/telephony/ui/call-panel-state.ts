const terminal = new Set(["completed", "failed", "no-answer", "busy", "canceled"]);
export function panelCalls<T extends {id:string; status:string; placedAt:string}>(live:T[], history:T[]):T[] {
  // History may finish after a live update. It must never resurrect a stale offer.
  const current = new Set(live.map(call => call.id));
  const recent = [...live.filter(call => terminal.has(call.status)),
    ...history.filter(call => terminal.has(call.status) && !current.has(call.id))];
  recent.sort((a,b) => Date.parse(b.placedAt) - Date.parse(a.placedAt));
  return [...live.filter(call => !terminal.has(call.status)), ...recent.slice(0,100)];
}

export function needsRecordingRefresh(call:{status:string; recordingMode:string; answeredAt:string},
  rows:{storage_status:string; retry_blocked?:boolean}[]) {
  if (call.recordingMode !== "always") return false;
  if (!terminal.has(call.status)) return true;
  if (!rows.length) return Boolean(call.answeredAt);
  return rows.some(r => !r.retry_blocked && !["stored","absent","deleted"].includes(r.storage_status));
}
