import { PolicyToggle, PathsEditor } from "./RoutingPolicy";
import { pollQueueResource } from "./queue-refresh";
import { useEffect, useMemo, useState } from "react";

// Call queues: shared waiting lines that flows from several numbers and keypad
// branches send callers to. This module holds the queue settings form, the
// live list of waiting callers and the queue statistics, plus the flow-editor
// configuration of a queue step.

export interface QueueMessage { text?: string; storage_file_id?: number }
export interface QueueSettings {
  entry_message: QueueMessage;
  music: { storage_file_id?: number; url?: string; off?: boolean };
  periodic_message: { every_seconds?: number; text?: string; storage_file_id?: number; announce_position?: boolean; position_text?: string };
  max_wait_seconds: number;
  max_callers: number;
  voice?: string;
  language?: string;
}
export interface CallQueue { id: string; name: string; settings: QueueSettings; enabled: boolean; waiting?: number; longest_wait_seconds?: number }
export interface QueueEntry { entry_id: string; queue_id: string; call_id: string; status: string; position?: number; priority: number; caller?: string; entered_at: string; deadline_at: string; waiting_seconds: number; offers: number; destination_id?: string }
export interface QueueStatsRow {
  queue_id: string; name: string; entered: number; connected: number; abandoned: number; timed_out: number; callback: number; full: number; left: number;
  waiting_now: number; answered_within_30s: number; avg_wait_answered_seconds: number; max_wait_answered_seconds: number; avg_wait_abandoned_seconds: number;
  service_level_30s: number; answer_rate: number;
  forwarded?: number; // of connected: answered by an outside number
}

type MusicChoice = "project" | "off" | "url" | "file";

interface QueueForm {
  id: string; name: string; enabled: boolean;
  entryKind: "none" | "text" | "file"; entryText: string; entryFile: string;
  music: MusicChoice; musicURL: string; musicFile: string;
  periodic: boolean; every: string; periodicKind: "none" | "text" | "file"; periodicText: string; periodicFile: string;
  announcePosition: boolean; positionText: string;
  maxWait: string; maxCallers: string; voice: string; language: string;
}

const blankForm: QueueForm = {
  id: "", name: "Main queue", enabled: true,
  entryKind: "text", entryText: "All our advisers are busy. Please stay on the line.", entryFile: "",
  music: "project", musicURL: "", musicFile: "",
  periodic: true, every: "45", periodicKind: "text", periodicText: "Thank you for waiting. An adviser will be with you shortly.", periodicFile: "",
  announcePosition: true, positionText: "You are number {position} in line.",
  maxWait: "300", maxCallers: "50", voice: "", language: "",
};

export function queueFormFrom(q: CallQueue): QueueForm {
  const s = q.settings;
  const p = s.periodic_message || {};
  return {
    id: q.id, name: q.name, enabled: q.enabled,
    entryKind: s.entry_message?.storage_file_id ? "file" : s.entry_message?.text ? "text" : "none",
    entryText: s.entry_message?.text || "", entryFile: s.entry_message?.storage_file_id ? String(s.entry_message.storage_file_id) : "",
    music: s.music?.off ? "off" : s.music?.url ? "url" : s.music?.storage_file_id ? "file" : "project",
    musicURL: s.music?.url || "", musicFile: s.music?.storage_file_id ? String(s.music.storage_file_id) : "",
    periodic: Boolean(p.every_seconds), every: String(p.every_seconds || 45),
    periodicKind: p.storage_file_id ? "file" : p.text ? "text" : "none", periodicText: p.text || "", periodicFile: p.storage_file_id ? String(p.storage_file_id) : "",
    announcePosition: Boolean(p.announce_position), positionText: p.position_text || "You are number {position} in line.",
    maxWait: String(s.max_wait_seconds || 300), maxCallers: String(s.max_callers || 50), voice: s.voice || "", language: s.language || "",
  };
}

export function queueSettingsFrom(f: QueueForm): QueueSettings {
  const entry: QueueMessage = f.entryKind === "text" ? { text: f.entryText.trim() } : f.entryKind === "file" ? { storage_file_id: Number(f.entryFile) } : {};
  const music = f.music === "off" ? { off: true } : f.music === "url" ? { url: f.musicURL.trim() } : f.music === "file" ? { storage_file_id: Number(f.musicFile) } : {};
  const periodic = f.periodic ? {
    every_seconds: Number(f.every),
    ...(f.periodicKind === "text" ? { text: f.periodicText.trim() } : f.periodicKind === "file" ? { storage_file_id: Number(f.periodicFile) } : {}),
    ...(f.announcePosition ? { announce_position: true, position_text: f.positionText.trim() } : {}),
  } : {};
  return {
    entry_message: entry, music, periodic_message: periodic,
    max_wait_seconds: Number(f.maxWait), max_callers: Number(f.maxCallers),
    ...(f.voice.trim() ? { voice: f.voice.trim() } : {}),
    ...(f.language.trim() ? { language: f.language.trim() } : {}),
  };
}

export function formatWait(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

// formatPercent shows a percentage the server already computed (0–100).
export function formatPercent(value: number): string {
  return `${Math.round(value)}%`;
}

const input = "h-9 w-full rounded border border-border bg-bg px-2 text-sm";

function Text({ label, value, onChange, type = "text", placeholder }: { label: string; value: string; onChange: (value: string) => void; type?: string; placeholder?: string }) {
  return <label className="block"><span className="mb-1 block text-xs text-text-muted">{label}</span><input type={type} value={value} placeholder={placeholder} onChange={(event) => onChange(event.target.value)} className={input} /></label>;
}

function MessageEditor({ label, kind, text, file, onKind, onText, onFile, allowNone = true }: { label: string; kind: "none" | "text" | "file"; text: string; file: string; onKind: (kind: "none" | "text" | "file") => void; onText: (value: string) => void; onFile: (value: string) => void; allowNone?: boolean }) {
  return (
    <div className="space-y-1">
      <label className="block"><span className="mb-1 block text-xs text-text-muted">{label}</span>
        <select value={kind} onChange={(event) => onKind(event.target.value as "none" | "text" | "file")} className={input}>
          {allowNone ? <option value="none">None</option> : null}
          <option value="text">Spoken text</option>
          <option value="file">Recording from Storage</option>
        </select>
      </label>
      {kind === "text" ? <textarea aria-label={`${label} text`} rows={2} value={text} onChange={(event) => onText(event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-1 text-xs" /> : null}
      {kind === "file" ? <Text label="Storage file ID (MP3 or WAV)" type="number" value={file} onChange={onFile} /> : null}
    </div>
  );
}

export function QueuesSection({ api, onChanged }: { api: (path: string) => string; onChanged?: () => void }) {
  const [queues, setQueues] = useState<CallQueue[]>([]);
  const [entries, setEntries] = useState<QueueEntry[]>([]);
  const [stats, setStats] = useState<QueueStatsRow[]>([]);
  const [form, setForm] = useState<QueueForm>(blankForm);
  const [editing, setEditing] = useState(false);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);

  const [revision, setRevision] = useState(0);
  const [stale, setStale] = useState<Record<string,boolean>>({});
  useEffect(() => {
    function watch<T>(path:string, delay:number, apply:(data:T)=>void) {
      return pollQueueResource(async signal => {
        const deadline = AbortSignal.timeout(15000);
        try {
          const url = api("/routing/queues"+path);
          const snapshot = path === "/stats" ? (url.includes("?") ? "&" : "?")+"snapshot=1" : "";
          const res = await fetch(url+snapshot, {
            credentials:"same-origin", signal:AbortSignal.any([signal, deadline]),
          });
          if (!res.ok) throw new Error(String(res.status));
          const data = await res.json() as T;
          if (signal.aborted) return;
          apply(data);
          setStale(old => old[path] ? {...old,[path]:false} : old);
        } catch {
          if (!signal.aborted) setStale(old => ({...old,[path]:true}));
        }
      },delay);
    }
    const stop = [
      watch<{queues:CallQueue[]}>("",60000,data=>setQueues(data.queues || [])),
      watch<{entries:QueueEntry[]}>("/live",5000,data=>setEntries(data.entries || [])),
      watch<{queues:QueueStatsRow[]}>("/stats",60000,data=>setStats(data.queues || [])),
    ];
    return () => stop.forEach(cancel => cancel());
  }, [api, revision]);

  const byQueue = useMemo(() => {
    const groups = new Map<string, QueueEntry[]>();
    for (const entry of entries) {
      const group = groups.get(entry.queue_id);
      if (group) group.push(entry);
      else groups.set(entry.queue_id, [entry]);
    }
    return groups;
  }, [entries]);
  const totals = useMemo(() => new Map(stats.map(row => [row.queue_id,row])), [stats]);

  const set = <K extends keyof QueueForm>(key: K, value: QueueForm[K]) => setForm((current) => ({ ...current, [key]: value }));
  const save = async () => {
    setBusy(true);
    try {
      const res = await fetch(api("/routing/queues/save"), {
        method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: form.id, name: form.name.trim(), enabled: form.enabled, settings: queueSettingsFrom(form) }),
      });
      if (!res.ok) throw new Error((await res.text()).trim());
      setStatus(form.id ? "Queue saved" : "Queue created");
      setEditing(false); setForm(blankForm);
      setRevision(n => n+1); onChanged?.();
    } catch (error) { setStatus((error as Error).message || "Could not save queue"); } finally { setBusy(false); }
  };
  const wake = async (queueId: string) => {
    try {
      const res = await fetch(api("/routing/queues/wake"), { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ queue_id: queueId, reason: "operator" }) });
      if (!res.ok) throw new Error(await res.text());
      setStatus("Queue checked for a free adviser");
    } catch (error) { setStatus((error as Error).message || "Could not wake queue"); }
  };

  return (
    <section className="rounded border border-border p-3 space-y-3" aria-label="Call queues">
      <div className="flex items-center justify-between gap-2">
        <div><h3 className="text-sm font-semibold">Queues</h3><p className="text-xs text-text-muted">Callers wait with music until an adviser is free.</p></div>
        <button type="button" onClick={() => { setForm(blankForm); setEditing(!editing || Boolean(form.id)); }} className="h-8 rounded border border-border px-2 text-xs">{editing && !form.id ? "Close" : "New"}</button>
      </div>
      {status ? <p className="text-xs text-text-muted" role="status">{status}</p> : null}
      {Object.values(stale).some(Boolean) ? <p role="alert" className="text-xs text-warn">Some queue data could not be refreshed and may be out of date.</p> : null}
      {queues.length === 0 && !editing && !stale[""] ? <p className="text-xs text-text-muted">No queues yet. Create one, then add a Queue step to a flow.</p> : null}
      {queues.map((q) => {
        const waiting = byQueue.get(q.id) ?? [];
        const s = totals.get(q.id);
        return (
          <div key={q.id} className="rounded border border-border p-2 space-y-2">
            <div className="flex items-center gap-2">
              <span className="min-w-0 flex-1 truncate text-sm font-medium">{q.name}</span>
              <span className={`rounded border px-1.5 py-0.5 text-xs ${q.enabled ? "border-success/30 bg-success/10 text-success" : "border-border text-text-muted"}`}>{q.enabled ? "Open" : "Closed"}</span>
              <button type="button" onClick={() => { setForm(queueFormFrom(q)); setEditing(true); }} className="h-7 rounded border border-border px-2 text-xs">Edit</button>
            </div>
            <div className="grid grid-cols-3 gap-2 text-xs">
              <div><p className="text-text-muted">Waiting</p><strong className="text-base tabular-nums">{waiting.length}</strong></div>
              <div><p className="text-text-muted">Longest</p><strong className="text-base tabular-nums">{waiting.length ? formatWait(Math.max(...waiting.map((e) => e.waiting_seconds))) : "—"}</strong></div>
              <div><p className="text-text-muted">Answered 24h</p><strong className="text-base tabular-nums">{s ? s.connected : "—"}</strong></div>
            </div>
            {waiting.length ? (
              <ol className="space-y-1" aria-label={`${q.name} waiting callers`}>
                {waiting.map((e) => (
                  <li key={e.entry_id} className="flex items-center gap-2 rounded bg-bg-subtle/40 px-2 py-1 text-xs">
                    <span className="w-5 shrink-0 tabular-nums text-text-dim">{e.position}</span>
                    <span className="min-w-0 flex-1 truncate font-mono">{e.caller || e.call_id}</span>
                    {e.priority > 0 ? <span className="shrink-0 text-warn">P{e.priority}</span> : null}
                    <span className="shrink-0 text-text-muted">{e.status === "offering" ? "Ringing adviser" : "Waiting"}</span>
                    <span className="shrink-0 tabular-nums">{formatWait(e.waiting_seconds)}</span>
                  </li>
                ))}
              </ol>
            ) : null}
            {s && s.entered > 0 ? (
              <p className="text-xs text-text-muted">Last 24h: {s.entered} entered · {s.connected} answered{s.forwarded ? ` (${s.forwarded} by an outside number)` : ""} · {s.abandoned} hung up · {s.timed_out} timed out{s.full ? ` · ${s.full} turned away` : ""} · average wait {formatWait(s.avg_wait_answered_seconds)} · {formatPercent(s.service_level_30s)} answered within 30s</p>
            ) : null}
            {waiting.length ? <button type="button" onClick={() => void wake(q.id)} className="h-7 rounded border border-border px-2 text-xs">Check for a free adviser now</button> : null}
          </div>
        );
      })}
      {editing ? (
        <div className="space-y-2 rounded border border-accent/40 p-2">
          <Text label="Name" value={form.name} onChange={(v) => set("name", v)} />
          <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={form.enabled} onChange={(e) => set("enabled", e.target.checked)} />Accept new callers</label>
          <MessageEditor label="Entry message" kind={form.entryKind} text={form.entryText} file={form.entryFile} onKind={(v) => set("entryKind", v)} onText={(v) => set("entryText", v)} onFile={(v) => set("entryFile", v)} />
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Music</span>
            <select value={form.music} onChange={(e) => set("music", e.target.value as MusicChoice)} className={input}>
              <option value="project">Project hold music</option>
              <option value="file">Recording from Storage</option>
              <option value="url">HTTPS link</option>
              <option value="off">Silence</option>
            </select>
          </label>
          {form.music === "file" ? <Text label="Storage file ID (MP3 or WAV)" type="number" value={form.musicFile} onChange={(v) => set("musicFile", v)} /> : null}
          {form.music === "url" ? <Text label="Music URL (HTTPS)" value={form.musicURL} onChange={(v) => set("musicURL", v)} placeholder="https://" /> : null}
          <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={form.periodic} onChange={(e) => set("periodic", e.target.checked)} />Interrupt the music with a message</label>
          {form.periodic ? (
            <div className="space-y-2 border-l border-border pl-2">
              <Text label="Every (15–600 seconds)" type="number" value={form.every} onChange={(v) => set("every", v)} />
              <MessageEditor label="Message" kind={form.periodicKind} text={form.periodicText} file={form.periodicFile} onKind={(v) => set("periodicKind", v)} onText={(v) => set("periodicText", v)} onFile={(v) => set("periodicFile", v)} />
              <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={form.announcePosition} onChange={(e) => set("announcePosition", e.target.checked)} />Tell callers their position</label>
              {form.announcePosition ? <Text label="Position message (use {position})" value={form.positionText} onChange={(v) => set("positionText", v)} /> : null}
            </div>
          ) : null}
          <div className="grid grid-cols-2 gap-2">
            <Text label="Longest wait (seconds)" type="number" value={form.maxWait} onChange={(v) => set("maxWait", v)} />
            <Text label="Most callers" type="number" value={form.maxCallers} onChange={(v) => set("maxCallers", v)} />
            <Text label="Carrier voice (optional)" value={form.voice} onChange={(v) => set("voice", v)} />
            <Text label="Language (optional)" value={form.language} onChange={(v) => set("language", v)} placeholder="fr-FR" />
          </div>
          <p className="text-xs text-text-muted">Callers waiting longer than the longest wait take the step's timeout branch. When the queue is full or closed, new callers take its full branch.</p>
          <div className="flex gap-2">
            <button type="button" disabled={busy || !form.name.trim()} onClick={() => void save()} className="h-9 flex-1 rounded bg-accent text-sm font-medium text-bg disabled:opacity-50">{form.id ? "Save queue" : "Create queue"}</button>
            <button type="button" onClick={() => { setEditing(false); setForm(blankForm); }} className="h-9 rounded border border-border px-3 text-sm">Cancel</button>
          </div>
        </div>
      ) : null}
    </section>
  );
}

interface StepNode { id: string; label?: string; config?: Record<string, unknown>; branches?: Record<string, string> }
interface StepDestination { id: string; name: string; kind: string; enabled: boolean; config: Record<string, unknown> }
interface StepGroup { id: string; name: string; strategy: string }

export function queueStepDefaults(queues: CallQueue[]): { config: Record<string, unknown>; branches: Record<string, string> } {
  return {
    config: { queue_id: queues[0]?.id || "", selection: "decision", decision: { function_id: 0, timeout_ms: 2000, ring_timeout_seconds: 20, destination_ids: [] }, priority: 0, retry_seconds: 5 },
    branches: { timeout: "", full: "" },
  };
}

// QueueStepConfiguration edits a flow's queue step: which queue, how the
// adviser is chosen, the optional callback key and where callers go next.
export function QueueStepConfiguration({ node, nodes, queues, destinations, groups, update }: { node: StepNode; nodes: StepNode[]; queues: CallQueue[]; destinations: StepDestination[]; groups: StepGroup[]; update: (patch: { config?: Record<string, unknown>; branches?: Record<string, string> }) => void }) {
  const config = node.config || {};
  const decision = (config.decision || {}) as Record<string, unknown>;
  const selection = String(config.selection || "decision");
  const digit = String(config.callback_digit || "");
  const setConfig = (key: string, value: unknown) => update({ config: { ...config, [key]: value } });
  const setDecision = (key: string, value: unknown) => setConfig("decision", { ...decision, [key]: value });
  const setBranch = (key: string, value: string) => {
    const branches = { ...(node.branches || {}) };
    if (value === "" && (key === "callback" || key==="exit")) delete branches[key]; else branches[key] = value;
    update({ branches });
  };
  const options = nodes.filter((item) => item.id !== node.id);
  const Next = ({ label, branch }: { label: string; branch: string }) => (
    <label className="block"><span className="mb-1 block text-xs text-text-muted">{label}</span>
      <select value={node.branches?.[branch] || ""} onChange={(event) => setBranch(branch, event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
        <option value="">{branch === "full" ? "Same as timeout" : branch==="exit" ? "No exit outcome" : "Select next step"}</option>
        {options.map((item) => <option key={item.id} value={item.id}>{item.label || item.id}</option>)}
      </select>
    </label>
  );
  const ids = (decision.destination_ids || []) as string[];
  const forward = (config.forward && typeof config.forward === "object" ? config.forward : null) as { policy?:Record<string,unknown>; targets?:Record<string,string>; destination_id?: string; after_seconds?: number; ring_seconds?: number } | null;
  const outside = destinations.filter((d) => d.enabled && (d.kind === "pstn" || d.kind === "sip"));
  const setForward = (patch: Record<string, unknown> | null) => {
    if (!patch) { const next = { ...config }; delete next.forward; update({ config: next }); return; }
    setConfig("forward", { destination_id: "", after_seconds: 60, ring_seconds: 20, ...(forward || {}), ...patch });
  };
  return (
    <>
      <label className="block"><span className="mb-1 block text-xs text-text-muted">Queue</span>
        <select value={String(config.queue_id || "")} onChange={(event) => setConfig("queue_id", event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
          <option value="">Select queue</option>
          {queues.map((q) => <option key={q.id} value={q.id}>{q.name}{q.enabled ? "" : " (closed)"}</option>)}
        </select>
      </label>
      <label className="block"><span className="mb-1 block text-xs text-text-muted">Choose the adviser with</span>
        <select value={selection} onChange={(event) => setConfig("selection", event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
          <option value="decision">Routing function</option>
          <option value="ring_group">Ring group</option>
        </select>
      </label>
      {selection === "decision" ? (
        <>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Function ID (bound Functions app)</span><input type="number" value={String(decision.function_id || "")} onChange={(event) => setDecision("function_id", Number(event.target.value))} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Decision deadline (100–5000 ms)</span><input type="number" value={String(decision.timeout_ms ?? 2000)} onChange={(event) => setDecision("timeout_ms", Number(event.target.value))} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Ring time per adviser (5–60 seconds)</span><input type="number" value={String(decision.ring_timeout_seconds ?? 20)} onChange={(event) => setDecision("ring_timeout_seconds", Number(event.target.value))} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
          <label className="block md:col-span-2"><span className="text-xs text-text-muted">Allowed destination prefixes (optional)</span><input key={node.id+"-prefixes"} className="w-full rounded border border-border bg-bg p-2 text-sm" placeholder="desk-east-, desk-west-" defaultValue={((decision.destination_prefixes || []) as string[]).join(", ")} onChange={e=>setDecision("destination_prefixes",e.target.value.split(/[,\s]+/).filter(Boolean))}/><span className="block text-xs text-text-muted">Include future browser lines. End each prefix with a hyphen. Exact selections keep their published owner.</span></label><div className="md:col-span-2"><span className="text-xs text-text-muted">Advisers the function may choose</span>{destinations.filter((d) => d.enabled && d.kind === "browser" && d.config.capacity).map((d) => <label key={d.id} className="flex items-center gap-2 py-1 text-xs"><input type="checkbox" checked={ids.includes(d.id)} onChange={(event) => setDecision("destination_ids", event.target.checked ? [...ids, d.id] : ids.filter((id) => id !== d.id))} />{d.name}</label>)}</div>
        </>
      ) : (
        <>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Ring group</span>
            <select value={String(config.ring_group_id || "")} onChange={(event) => setConfig("ring_group_id", event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
              <option value="">Select group</option>
              {groups.map((g) => <option key={g.id} value={g.id}>{g.name} · {g.strategy}</option>)}
            </select>
          </label>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Check again every (1–30 seconds)</span><input type="number" value={String(config.retry_seconds ?? 5)} onChange={(event) => setConfig("retry_seconds", Number(event.target.value))} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
        </>
      )}
      <label className="block"><span className="mb-1 block text-xs text-text-muted">Priority (0–9, higher is served first)</span><input type="number" min="0" max="9" value={String(config.priority ?? 0)} onChange={(event) => setConfig("priority", Number(event.target.value))} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
      <label className="block"><span className="mb-1 block text-xs text-text-muted">Callback key (optional)</span>
        <select value={digit} onChange={(event) => { setConfig("callback_digit", event.target.value); if (!event.target.value) setBranch("callback", ""); }} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
          <option value="">None</option>
          {"0123456789*#".split("").map((d) => <option key={d} value={d}>{d}</option>)}
        </select>
      </label>
      <PolicyToggle title="Decide before each queue round" value={config.round_policy} choices={["continue","wait",...(node.branches?.exit?["exit"]:[])]}
        fallback="On error, wait for the next round. Continue runs normal selection and forwarding."
        update={round_policy=>{const branches={...node.branches};if(!round_policy)delete branches.exit;update({config:{...config,round_policy},branches})}}/>
      {!!config.round_policy&&<Next label="Optional exit step" branch="exit"/>}
      <label className="block"><span className="mb-1 block text-xs text-text-muted">After a wait, also ring an outside number (optional)</span>
        <select value={forward?.destination_id || ""} onChange={(event) => setForward(event.target.value ? { destination_id: event.target.value } : null)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs">
          <option value="">No</option>
          {outside.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
      </label>
      {forward ? (
        <>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Ring it after waiting (5–1800 seconds)</span><input type="number" min="5" max="1800" value={String(forward.after_seconds ?? 60)} onChange={(event) => setForward({ after_seconds: Number(event.target.value) })} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Ring it for (5–120 seconds)</span><input type="number" min="5" max="120" value={String(forward.ring_seconds ?? 20)} onChange={(event) => setForward({ ring_seconds: Number(event.target.value) })} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs" /></label>
          <PolicyToggle title="Decide before forwarding" value={forward.policy} choices={["allow","deny","defer",...Object.keys(forward.targets??{})]}
            update={policy=>setForward(policy?{policy}:{policy:undefined,targets:undefined})}
            fallback="Deny or an error skips this forward for the visit. Defer checks again next round. Both keep the caller eligible for advisers."/>
          {forward.policy&&<div className="space-y-2 md:col-span-2">
            <h4 className="text-xs font-semibold">Other outcomes and outside numbers</h4>
            <PathsEditor paths={forward.targets??{}} choices={outside} reserved={["allow","deny","defer"]} placeholder="Select outside number" update={targets=>setForward({targets})}/>
          </div>}
          <p className="text-xs text-text-dim md:col-span-2">The outside number rings once per caller. The caller keeps their place and the waiting audio; if nobody there takes the call, the wait carries on.</p>
        </>
      ) : null}
      <Next label="When the wait runs out" branch="timeout" />
      <Next label="When the queue is full or closed" branch="full" />
      {digit ? <Next label={`When the caller presses ${digit}`} branch="callback" /> : null}
    </>
  );
}
