import { useCallback, useEffect, useState } from "react";
import { analyticsRequest, useLists } from "./Management";
import { button, input } from "./parts";

// Past events: load what an app recorded before Analytics captured a topic,
// when that app offers its history. Each load runs in the background; this
// list shows how far it got.

export type HistoryLoad = {
  id: number; app: string; topic: string; source_install_id: number;
  status: "running" | "done" | "unsupported" | "failed"; loaded: number; skipped: number; error?: string; updated_at: number;
};

export function historyStatusText(load: HistoryLoad): string {
  const counts = `${load.loaded.toLocaleString()} loaded${load.skipped ? `, ${load.skipped.toLocaleString()} skipped` : ""}`;
  switch (load.status) {
    case "running": return `Loading… ${counts}`;
    case "done": return `Done, ${counts}`;
    case "unsupported": return "This app does not offer past events for this topic";
    default: return `Stopped: ${load.error || "unknown error"}`;
  }
}

export default function HistoryLoads({ project }: { project: string }) {
  const [loads, setLoads] = useState<HistoryLoad[]>([]);
  const [app, setApp] = useState("");
  const [topic, setTopic] = useState("");
  const [install, setInstall] = useState("");
  const [error, setError] = useState("");
  const lists = useLists(project);
  const refresh = useCallback(async () => {
    const data = await analyticsRequest(project, "/history");
    setLoads(data.loads ?? []);
  }, [project]);
  useEffect(() => { refresh().catch(e => setError(String(e))); }, [refresh]);
  const running = loads.some(l => l.status === "running");
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => { refresh().catch(() => {}); }, 4000);
    return () => window.clearInterval(timer);
  }, [running, refresh]);
  const start = async (body: { app: string; topic: string; source_install_id?: number }) => {
    setError("");
    try {
      await analyticsRequest(project, "/history", "POST", body);
      await refresh();
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
  };
  return <div className="space-y-3">
    <h3 className="text-text font-medium">Past events</h3>
    <p className="text-sm text-text-dim">
      Capture records events from the moment it is on. An app that offers its history can send what happened before;
      events already recorded count once.
    </p>
    <form className="flex flex-wrap items-end gap-2" onSubmit={e => {
      e.preventDefault();
      start({ app: app.trim(), topic: topic.trim(), ...(Number(install) > 0 ? { source_install_id: Number(install) } : {}) });
    }}>
      <label className="flex flex-col gap-1 text-xs text-text-dim">App<input aria-label="History app" list="history-apps" className={input} value={app} onChange={e => setApp(e.target.value)} /></label>
      <label className="flex flex-col gap-1 text-xs text-text-dim">Topic<input aria-label="History topic" list="history-topics" className={input} value={topic} onChange={e => setTopic(e.target.value)} /></label>
      <label className="flex flex-col gap-1 text-xs text-text-dim">Installation (optional)<input aria-label="History installation" className={input} inputMode="numeric" value={install} onChange={e => setInstall(e.target.value)} /></label>
      <datalist id="history-apps">{lists.apps.map(a => <option key={a} value={a} />)}</datalist>
      <datalist id="history-topics">{lists.topics.map(t => <option key={t} value={t} />)}</datalist>
      <button type="submit" className={button} disabled={!app.trim() || !topic.trim()}>Load past events</button>
    </form>
    {error && <p role="alert" className="text-error text-sm">{error}</p>}
    {loads.length ? <table className="w-full text-sm">
      <thead><tr className="text-left text-text-dim"><th className="py-1">App</th><th>Topic</th><th>Progress</th><th /></tr></thead>
      <tbody>{loads.map(l => <tr key={l.id} className="border-t border-border">
        <td className="py-1">{l.app}</td>
        <td>{l.topic}</td>
        <td className={l.status === "failed" ? "text-error" : "text-text-muted"}>{historyStatusText(l)}</td>
        <td className="text-right">{l.status !== "running" &&
          <button type="button" className={button} onClick={() => start({ app: l.app, topic: l.topic, source_install_id: l.source_install_id })}>Load again</button>}</td>
      </tr>)}</tbody>
    </table> : <p className="text-sm text-text-dim">No past events loaded in this project yet.</p>}
  </div>;
}
