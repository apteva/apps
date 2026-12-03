import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { RequestLog, TabProps } from "./types";
import { Button, Drawer, EmptyState, KeyValue, ListIcon, MethodBadge, Pill, Segmented, Toggle, errorText, fullTime, grid, inputCls, relTime } from "./ui";
import { TARGET_LABELS, refusalCode, statusTone } from "./format";

type StatusFilter = "all" | "ok" | "client" | "server" | "refused";

export function LogsTab({ data, call }: TabProps) {
  const [logs, setLogs] = useState<RequestLog[]>(data.logs);
  const [status, setStatus] = useState<StatusFilter>("all");
  const [method, setMethod] = useState("");
  const [q, setQ] = useState("");
  const [code, setCode] = useState("");
  const [live, setLive] = useState(false);
  const [selected, setSelected] = useState<RequestLog | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [exhausted, setExhausted] = useState(data.logs.length < 500);
  const routes = useMemo(() => new Map(data.routes.map((r) => [r.id, r])), [data.routes]);
  const apiId = data.api.id;
  const logsRef = useRef(logs); logsRef.current = logs;

  useEffect(() => { setLogs(data.logs); setExhausted(data.logs.length < 500); }, [data.logs]);

  const refresh = useCallback(async () => {
    try {
      const out = await call("api_logs", { api_id: apiId, limit: 200 });
      const fresh: RequestLog[] = out.logs || [];
      const known = new Set(logsRef.current.map((l) => l.id));
      setLogs((cur) => [...fresh.filter((l) => !known.has(l.id)), ...cur]);
      setErr("");
    } catch (e) { setErr(errorText(e)); }
  }, [call, apiId]);

  useEffect(() => {
    if (!live) return;
    const t = setInterval(refresh, 5000);
    return () => clearInterval(t);
  }, [live, refresh]);

  const older = async () => {
    const last = logs[logs.length - 1];
    if (!last) return;
    setBusy(true);
    try {
      const out = await call("api_logs", { api_id: apiId, limit: 500, before_id: last.id });
      const more: RequestLog[] = out.logs || [];
      setLogs((cur) => [...cur, ...more]);
      if (more.length < 500) setExhausted(true);
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };

  const codes = useMemo(() => Array.from(new Set(logs.map(refusalCode).filter(Boolean))).sort(), [logs]);
  const shown = logs.filter((l) => {
    if (status === "ok" && !(l.status_code < 400)) return false;
    if (status === "client" && !(l.status_code >= 400 && l.status_code < 500)) return false;
    if (status === "server" && l.status_code < 500) return false;
    if (status === "refused" && ![401, 403, 429].includes(l.status_code)) return false;
    if (method && l.method !== method) return false;
    if (code && refusalCode(l) !== code) return false;
    if (q) {
      const hay = `${l.path} ${l.subject || ""} ${l.request_id || ""} ${l.error || ""} ${l.hostname}`.toLowerCase();
      if (!hay.includes(q.toLowerCase())) return false;
    }
    return true;
  });

  return (
    <div className="space-y-3">
      <div className="flex items-center gap-2 flex-wrap">
        <Segmented<StatusFilter> value={status} onChange={setStatus} options={[
          { value: "all", label: "All" }, { value: "ok", label: "Success" }, { value: "client", label: "4xx" }, { value: "server", label: "5xx" }, { value: "refused", label: "Refused" },
        ]} />
        <select className={inputCls} style={{ width: 150 }} value={method} onChange={(e) => setMethod(e.target.value)}>
          <option value="">Any method</option>
          {["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"].map((m) => <option key={m}>{m}</option>)}
        </select>
        {codes.length > 0 && (
          <select className={inputCls} style={{ width: 190 }} value={code} onChange={(e) => setCode(e.target.value)}>
            <option value="">Any refusal code</option>
            {codes.map((c) => <option key={c}>{c}</option>)}
          </select>
        )}
        <input className={inputCls} style={{ width: 260 }} placeholder="Path, subject, request ID, error" value={q} onChange={(e) => setQ(e.target.value)} />
        <div className="ml-auto flex items-center gap-3">
          <Toggle checked={live} onChange={setLive} label="Auto-refresh" />
          <Button small onClick={refresh}>Refresh</Button>
        </div>
      </div>
      {err && <div className="text-sm text-red">{err}</div>}

      <div className="border border-border rounded bg-bg-card overflow-hidden">
        <div className="px-4 py-2 border-b border-border text-xs text-text-dim" style={grid("90px 60px 70px minmax(0, 3fr) minmax(0, 2fr) minmax(0, 1.5fr) 70px", 10)}>
          <span>Time</span><span>Status</span><span>Method</span><span>Path</span><span>Target</span><span>Caller</span><span className="text-right">Duration</span>
        </div>
        {shown.length === 0 ? (
          <EmptyState icon={<ListIcon />} title={logs.length ? "No requests match these filters" : "No requests yet"} hint={logs.length ? undefined : "Requests through the gateway are recorded here."} />
        ) : (
          <div className="divide-y divide-border">
            {shown.map((l) => {
              const code = refusalCode(l);
              return (
                <div key={l.id} className="px-4 py-2 text-sm items-center hover:bg-bg-hover cursor-pointer" style={grid("90px 60px 70px minmax(0, 3fr) minmax(0, 2fr) minmax(0, 1.5fr) 70px", 10)} onClick={() => setSelected(l)}>
                  <span className="text-xs text-text-dim" title={fullTime(l.created_at)}>{relTime(l.created_at)}</span>
                  <span><Pill tone={statusTone(l.status_code)}>{l.status_code}</Pill></span>
                  <MethodBadge method={l.method} />
                  <span className="min-w-0">
                    <span className="block font-mono text-xs text-text truncate">{l.path}</span>
                    {(code || l.error) && <span className="block text-xs text-red truncate">{code || l.error}</span>}
                  </span>
                  <span className="text-xs text-text-muted truncate">{TARGET_LABELS[l.target_kind || ""] || l.target_kind || "—"}{l.target_ref ? ` · ${l.target_ref}` : ""}</span>
                  <span className="text-xs text-text-muted truncate font-mono">{l.subject || l.auth_kind || "—"}</span>
                  <span className="text-xs text-text-muted text-right">{l.status_code === 101 ? "stream" : `${l.duration_ms} ms`}</span>
                </div>
              );
            })}
          </div>
        )}
      </div>
      <div className="flex items-center justify-between text-xs text-text-dim">
        <span>{shown.length} of {logs.length} loaded requests</span>
        {!exhausted && <Button small disabled={busy} onClick={older}>{busy ? "Loading…" : "Load older"}</Button>}
      </div>

      {selected && <LogDrawer log={selected} routeLabel={selected.route_id && routes.get(selected.route_id) ? `${routes.get(selected.route_id)!.method} ${routes.get(selected.route_id)!.path_pattern}` : selected.route_id ? `#${selected.route_id} (deleted)` : "no route matched"} onClose={() => setSelected(null)} />}
    </div>
  );
}

function LogDrawer({ log, routeLabel, onClose }: { log: RequestLog; routeLabel: string; onClose(): void }) {
  const ws = log.status_code === 101;
  return (
    <Drawer title={<span className="font-mono">{log.method} {log.path}</span>} subtitle={fullTime(log.created_at)} onClose={onClose} width={520}>
      <div className="flex items-center gap-2">
        <Pill tone={statusTone(log.status_code)}>{log.status_code}</Pill>
        {refusalCode(log) && <Pill tone="error">{refusalCode(log)}</Pill>}
        {ws && <Pill tone="info">WebSocket</Pill>}
      </div>
      {log.error && <div className="px-3 py-2 rounded border border-red/30 bg-red/10 text-sm text-red whitespace-pre-wrap">{log.error}</div>}
      <KeyValue rows={[
        ["Host", <span className="font-mono">{log.hostname || "—"}</span>],
        ["Route", <span className="font-mono">{routeLabel}</span>],
        ["Target", `${TARGET_LABELS[log.target_kind || ""] || log.target_kind || "—"}${log.target_ref ? ` · ${log.target_ref}` : ""}${log.target_stage ? ` @${log.target_stage}` : ""}`],
        ["Auth", log.auth_kind || "—"],
        ["Caller", <span className="font-mono">{log.subject || "—"}</span>],
        ["Duration", ws ? "—" : `${log.duration_ms} ms`],
        ["Stage", log.stage_id ? `#${log.stage_id}` : "live API"],
        ["Configuration", log.configuration_id ? `#${log.configuration_id}` : "—"],
        ["Request ID", <span className="font-mono">{log.request_id || "—"}</span>],
        ...(ws ? [
          ["Bytes in / out", `${log.bytes_in || 0} / ${log.bytes_out || 0}`],
          ["Closed", log.close_code ? `${log.close_code} ${log.close_reason || ""}` : "open"],
        ] as [string, string][] : []),
      ]} />
    </Drawer>
  );
}
