import { useEffect, useState } from "react";
import { useScopedRevision } from "./live-events";
import type { Assignment } from "./Assignments";

export type Note = {
  note_id: string;
  body: string;
  standing: boolean;
  state: "open" | "handled" | "dismissed";
  author: string;
  source_run_id?: string;
  outcome?: string;
  handled_by_run_id?: string;
  revision?: number;
  created_at: string;
  run_count?: number;
  skipped?: boolean;
};
type API = (path: string, method?: string, body?: unknown) => Promise<any>;

export const noteAuthor = (author: string) => (author === "operator" ? "Operator" : author.startsWith("agent:") ? `Agent ${author.slice(6)}` : author);

export function noteStatus(n: Note): string {
  if (n.state === "handled") return n.handled_by_run_id ? `Handled by run ${n.handled_by_run_id}` : "Handled";
  if (n.state === "dismissed") return "Dismissed";
  if (n.standing) return "Every run";
  if (n.skipped) return `Not acted on by ${n.run_count} runs`;
  return (n.run_count || 0) > 0 ? "Open, carried over" : "Next run";
}

// Notes left for an assignment's next run: open ones reach every new run
// until a run marks them handled; standing ones reach every run until dismissed.
export default function Notes({ assignment, api }: { assignment: Assignment; api: API }) {
  const [open, setOpen] = useState(false),
    [notes, setNotes] = useState<Note[]>([]),
    [history, setHistory] = useState(false),
    [body, setBody] = useState(""),
    [standing, setStanding] = useState(false),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [count, setCount] = useState<number | null>(null);
  const liveRevision = useScopedRevision(e => e.data?.assignment_id === assignment.id && /^(run|assignment)\./.test(e.topic));
  const base = `/assignments/${assignment.id}/notes`;
  const load = async () => {
    const r = await api(`${base}?state=${history ? "all" : "open"}`);
    const list: Note[] = r.notes || [];
    setNotes(list);
    if (!history) setCount(list.length);
  };
  useEffect(() => {
    let active = true;
    api(`${base}?state=${open && history ? "all" : "open"}`)
      .then(r => {
        if (!active) return;
        const list: Note[] = r.notes || [];
        if (open) setNotes(list);
        if (!(open && history)) setCount(list.length);
      })
      .catch(e => { if (active) setError(String(e?.message || e)); });
    return () => { active = false; };
  }, [open, history, assignment.id, liveRevision]);
  const work = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const add = () => work(async () => {
    await api(base, "POST", { body: body.trim(), standing });
    setBody("");
    setStanding(false);
  });
  const dismiss = (n: Note) => work(async () => {
    await api(`/notes/${n.note_id}`, "POST", { state: "dismissed", expected_revision: n.revision });
  });
  const label = count ? `Notes for next run (${count})` : "Notes for next run";
  return (
    <section style={{ marginTop: 16 }}>
      <button type="button" onClick={() => setOpen(v => !v)} aria-expanded={open}>
        {open ? "Hide notes" : label}
      </button>
      {open && (
        <div className="card" style={{ marginTop: 12 }}>
          <div className="row between">
            <h2>Notes for next run</h2>
            <label className="small">
              <input type="checkbox" checked={history} onChange={e => setHistory(e.target.checked)} /> Show handled and dismissed
            </label>
          </div>
          <p className="small muted">
            The next run gets every open note. A note stays open, and reaches later runs too, until a run marks it handled.
            Standing notes reach every run until you dismiss them.
          </p>
          {error && <div role="alert" className="notice">{error}</div>}
          {assignment.status !== "archived" && (
            <div style={{ marginTop: 8 }}>
              <textarea
                aria-label="New note"
                rows={3}
                maxLength={2048}
                value={body}
                placeholder="e.g. Mention last week's product launch"
                onChange={e => setBody(e.target.value)}
                style={{ width: "100%" }}
              />
              <div className="row between">
                <label className="small">
                  <input type="checkbox" checked={standing} onChange={e => setStanding(e.target.checked)} /> Every run (standing)
                </label>
                <button disabled={busy || !body.trim()} onClick={add}>Add note</button>
              </div>
            </div>
          )}
          {!notes.length && <p className="muted">{history ? "No notes yet." : "No open notes."}</p>}
          {notes.map(n => (
            <div className="card" key={n.note_id} style={{ marginTop: 12 }}>
              <div className="row between">
                <span className={n.skipped ? "pill attention" : "pill"}>{noteStatus(n)}</span>
                {n.state === "open" && (
                  <button disabled={busy} onClick={() => dismiss(n)}>Dismiss</button>
                )}
              </div>
              <p style={{ whiteSpace: "pre-wrap" }}>{n.body}</p>
              <p className="small muted">
                {noteAuthor(n.author)}
                {n.source_run_id ? ` from run ${n.source_run_id}` : ""} · {new Date(n.created_at).toLocaleString()}
              </p>
              {n.outcome && <p className="small">Outcome: {n.outcome}</p>}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

// RunNotes shows what notes a run received and what it left for the next run.
export function RunNotes({ runId, api }: { runId: string; api: API }) {
  const [data, setData] = useState<{ received: Note[]; left_for_next_run: Note[] } | null>(null);
  useEffect(() => {
    let active = true;
    api(`/runs/${runId}/notes`).then(r => { if (active) setData(r); }).catch(() => { if (active) setData(null); });
    return () => { active = false; };
  }, [runId]);
  if (!data || (!data.received?.length && !data.left_for_next_run?.length)) return null;
  return (
    <section className="card" style={{ marginTop: 12 }}>
      {data.received?.length > 0 && (
        <>
          <h3>Notes this run received</h3>
          {data.received.map(n => (
            <div key={n.note_id} style={{ marginTop: 8 }}>
              <span className="pill">{noteStatus(n)}</span> <span style={{ whiteSpace: "pre-wrap" }}>{n.body}</span>
              {n.outcome && <p className="small muted">Outcome: {n.outcome}</p>}
            </div>
          ))}
        </>
      )}
      {data.left_for_next_run?.length > 0 && (
        <>
          <h3>Notes left for the next run</h3>
          {data.left_for_next_run.map(n => (
            <div key={n.note_id} style={{ marginTop: 8 }}>
              <span className="pill">{noteStatus(n)}</span> <span style={{ whiteSpace: "pre-wrap" }}>{n.body}</span>
            </div>
          ))}
        </>
      )}
    </section>
  );
}
