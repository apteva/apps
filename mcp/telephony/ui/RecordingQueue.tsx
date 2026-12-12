import {useEffect, useState} from "react";
import {pollQueueResource} from "./queue-refresh";

interface Snapshot {
  pending: number;
  importing: number;
  failed: number;
  running: {id:string; stage:string; elapsed_ms:number; percent?:number}[];
  metrics: {stored:number; failures:number; last_ms:number; total_ms:number; last_encoder?:string};
}

const seconds = (ms:number) => (ms / 1000).toFixed(1) + "s";

export default function RecordingQueue({url}:{url:string}) {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [failed, setFailed] = useState(false);
  useEffect(() => pollQueueResource(async signal => {
    try {
      const response = await fetch(url, {credentials:"same-origin", signal:AbortSignal.any([signal, AbortSignal.timeout(10000)])});
      if (!response.ok) throw new Error();
      const data = await response.json() as Snapshot;
      if (!Array.isArray(data.running) || !data.metrics) throw new Error();
      if (!signal.aborted) {
        setSnapshot(data);
        setFailed(false);
      }
    } catch {
      if (!signal.aborted) setFailed(true);
    }
  }, 2000), [url]);
  const m = snapshot?.metrics;
  return <section id="recording-queue" aria-label="Recording queue" className="shrink-0 max-h-32 overflow-auto border-b border-border px-4 py-2 space-y-1 text-xs tabular-nums">
    {failed && <p role="status" className="text-warn">Queue update failed. Retrying…</p>}
    {!snapshot && !failed && <p>Loading recordings…</p>}
    {snapshot && <div className="flex flex-wrap gap-3 font-medium">
      <span>{snapshot.pending} pending</span><span>{snapshot.importing} processing</span>
      <span className={snapshot.failed ? "text-warn" : ""}>{snapshot.failed} failed</span>
    </div>}
    {snapshot?.running.map(job => <div key={job.id} className="flex items-center gap-2">
      <span className="truncate max-w-48" title={job.id}>{job.id}</span>
      <span className="capitalize">{job.stage}</span>
      <progress aria-label={job.stage} value={job.percent} max={100} className="w-24"/>
      {job.percent !== undefined && <span>≈{job.percent}%</span>}
      <span>{seconds(job.elapsed_ms)}</span>
    </div>)}
    {m && <p className="text-text-muted">Since startup · {m.stored} stored · {m.failures} failed attempts
      {m.stored + m.failures > 0 && <> · Last {seconds(m.last_ms)} · Average {seconds(m.total_ms / (m.stored + m.failures))}</>}
      {m.last_encoder && <> · Last encoder {m.last_encoder === "native" ? "Native LAME" : "WebAssembly"}</>}
    </p>}
  </section>;
}
