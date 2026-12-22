import {useState,useRef,useEffect,useCallback} from "react";
import {RequestGate,boundedLog} from "./editorState";
import {DeviceFrame} from "./DeviceFrame";
import {DevicePicker,type DeviceCatalog} from "./DevicePicker";
// ─── DevBar / DevLogsView ─────────────────────────────────────────
//
// Dev runtime UI for the right pane. DevBar is the thin status strip
// above the file editor; it polls /api/repos/<slug>/dev/status every
// 2s and offers Run / Stop. DevLogsView replaces the file editor when
// the user toggles "Logs", streaming the dev process's stdout/stderr
// via SSE on /api/repos/<slug>/dev/log?follow=1.

export interface DevRunWire {
  preview_url?: string;
  id: number;
  status: "starting" | "live" | "stopped" | "crashed" | "orphaned";
  port: number;
  pid: number;
  framework: string;
  run_cmd?: string;
  started_at?: string;
  stopped_at?: string;
  error?: string;
  // Remote-runner fields — populated for mobile repos delegated to the
  // Simulator app. runner="" for local web dev runs.
  runner?: string;
  sim_id?: string;
  stream_url?: string;
  device_name?: string;
  device_family?: string;
  workspace_id?: string;
}

type Api = <T,>(m: string, p: string, b?: unknown, e?: Record<string, string>) => Promise<T>;
interface SavedDevice { platform: string; device_type: string; image?: string; name?: string; }
// platform is "" for repositories that don't run on a device.
interface DeviceSetting { platform: string; selected: SavedDevice | null; }

function devStatusColor(s?: string): string {
  if (s === "live") return "text-green";
  if (s === "starting") return "text-blue";
  if (s === "crashed") return "text-red";
  return "text-text-dim";
}

function uptimeStr(startedAt?: string): string {
  if (!startedAt) return "";
  const ms = Date.now() - new Date(startedAt).getTime();
  if (ms < 0) return "";
  if (ms < 60_000) return `${Math.floor(ms / 1000)}s`;
  if (ms < 3_600_000) return `${Math.floor(ms / 60_000)}m`;
  return `${Math.floor(ms / 3_600_000)}h${Math.floor((ms % 3_600_000) / 60_000)}m`;
}

interface ExecutionPermission { enabled: boolean; source: string; requires_local_execution: boolean; }

export function DevBar({
  slug,
  api,
  withParams,
  showLogs,
  onToggleLogs,
  onError,
  onRunChange,
}: {
  slug: string;
  api: Api;
  withParams: (extra?: Record<string, string>) => string;
  showLogs: boolean;
  onToggleLogs: () => void;
  onError: (msg: string) => void;
  onRunChange?: (run: DevRunWire | null) => void;
}) {
  const [run, setRun] = useState<DevRunWire | null>(null);
  const [busy, setBusy] = useState(false);
  const [permission, setPermission] = useState<ExecutionPermission | null>(null);
  const [permissionDialog, setPermissionDialog] = useState<"run" | "settings" | null>(null);
  const [device, setDevice] = useState<DeviceSetting | null>(null);
  const [catalogs, setCatalogs] = useState<DeviceCatalog[] | null>(null);
  const [pickingDevice, setPickingDevice] = useState(false);
  const devicePath = `/repos/${encodeURIComponent(slug)}/dev/device`;
  const executionPath = `/repos/${encodeURIComponent(slug)}/dev/execution`;
 const alive=useRef(true);const gate=useRef(new RequestGate());
 useEffect(()=>{alive.current=true;return()=>{alive.current=false;gate.current.invalidate();};},[]);

  const refresh = useCallback(async () => {
    const token=gate.current.next();
    try {
      const r = await api<{ dev_run: DevRunWire | null }>("GET", `/repos/${slug}/dev/status`);
      if(!alive.current||!gate.current.current(token))return;
      setRun(r.dev_run);
      onRunChange?.(r.dev_run);
    } catch (e) {
      // Swallow — this polls in the background; the panel-wide error
      // banner is for explicit user actions.
    }
  }, [api, slug, onRunChange]);

  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 2000);
    return () => clearInterval(t);
  }, [refresh]);

  useEffect(() => {
    api<DeviceSetting>("GET", devicePath).then((d) => { if (alive.current) setDevice(d); }).catch(() => {
      // The run bar still works without the device button.
    });
  }, [api, devicePath]);

  const toggleDevicePicker = async () => {
    if (pickingDevice) { setPickingDevice(false); return; }
    setPickingDevice(true);
    setCatalogs(null);
    try {
      const r = await api<{ platforms: DeviceCatalog[] }>("GET", `${devicePath}s`);
      if (alive.current) setCatalogs(r.platforms ?? []);
    } catch (e) {
      if (!alive.current) return;
      setPickingDevice(false);
      onError((e as Error).message);
    }
  };
  const chooseDevice = async (choice: { device_type: string; image?: string; name?: string }) => {
    setBusy(true);
    try {
      const next = await api<DeviceSetting>("PUT", devicePath, choice);
      if (!alive.current) return;
      setDevice(next);
      setPickingDevice(false);
    } catch (e) { if (alive.current) onError("Could not save the device: " + (e as Error).message); }
    finally { if (alive.current) setBusy(false); }
  };

  const start = async () => {
    setPickingDevice(false);
    setBusy(true);
    try {
      const next = await api<ExecutionPermission>("GET", executionPath);
      if (!alive.current) return;
      setPermission(next);
      if (next.requires_local_execution && !next.enabled) {
        setPermissionDialog("run");
        return;
      }
      await api("POST", `/repos/${encodeURIComponent(slug)}/dev/start`, {});
      if (alive.current) await refresh();
    } catch (e) {
      if (alive.current) onError("Run failed: " + (e as Error).message);
    } finally {
      if (alive.current) setBusy(false);
    }
  };

  const showPermission = async () => {
    setBusy(true);
    try {
      const next = await api<ExecutionPermission>("GET", executionPath);
      if (!alive.current) return;
      setPermission(next); setPermissionDialog("settings");
    } catch (e) { if (alive.current) onError((e as Error).message); }
    finally { if (alive.current) setBusy(false); }
  };
  const configurePermission = async (enabled: boolean) => {
    setBusy(true);
    try {
      const next = await api<ExecutionPermission>("PATCH", executionPath, { enabled, confirm: enabled });
      if (!alive.current) return;
      setPermission(next);
      const runAfter = permissionDialog === "run" && enabled;
      setPermissionDialog(null);
      if (runAfter) {
        await api("POST", `/repos/${encodeURIComponent(slug)}/dev/start`, {});
        if (alive.current) await refresh();
      }
    } catch (e) { if (alive.current) onError((e as Error).message); }
    finally { if (alive.current) setBusy(false); }
  };

  const stop = async () => {
    setBusy(true);
    try {
      await api("POST", `/repos/${slug}/dev/stop`, {});
      await refresh();
    } catch (e) {
      if (alive.current) onError("Stop failed: " + (e as Error).message);
    } finally {
      if (alive.current) setBusy(false);
    }
  };

  const status = run?.status ?? "stopped";
  const isLive = status === "live";
  const isBusy = status === "starting" || busy;
  const isRemote = run?.runner === "simulator";

  return (
    <div className="border-b border-border bg-bg-input/40">
    <div className="px-3 py-2 flex items-center gap-2">
      <span className={`text-xs ${devStatusColor(status)}`}>●</span>
      <span className="text-xs text-text-muted">
        {status === "live" && isRemote ? (
          <>
            Running on {run?.device_name || (run?.framework === "ios" ? "iOS Simulator" : "Android emulator")}
            {" "}· {uptimeStr(run?.started_at)}
          </>
        ) : status === "live" ? (
          <>
            {run?.runner === "workspaces" ? "Docker workspace · " : "Running on "}
            <a
              href={run?.preview_url || (typeof window!=="undefined" && ["localhost","127.0.0.1","[::1]"].includes(window.location.hostname) ? `http://127.0.0.1:${run?.port}/` : undefined)}
              target="_blank"
              rel="noreferrer"
              className="text-accent hover:underline font-mono"
            >{run?.preview_url ? "Preview" : `127.0.0.1:${run?.port}`}</a>
            {" "}· {uptimeStr(run?.started_at)} · {run?.framework}
          </>
        ) : status === "starting" ? (
          <>Starting {run?.runner === "workspaces" ? "Docker workspace" : run?.framework}…</>
        ) : status === "crashed" ? (
          <span className="text-red">
            Crashed: <span className="font-mono">{(run?.error || "").split("\n")[0].slice(0, 80)}</span>
          </span>
        ) : (
          <>Dev preview stopped · deploy production from the Deploy app</>
        )}
      </span>
      {run?.status === "live" && run?.error && <span className="text-xs text-red" title={run.error}>{run.error.slice(0, 100)}</span>}
      <span className="flex-1" />
      {device?.platform && !isLive && status !== "starting" && (
        <button
          type="button"
          disabled={busy}
          aria-expanded={pickingDevice}
          onClick={() => void toggleDevicePicker()}
          className="px-2 py-0.5 text-xs border border-border rounded text-text-muted hover:text-text disabled:opacity-50"
        >Device: {device.selected ? device.selected.name || device.selected.device_type : "Default"}</button>
      )}
      <button type="button" disabled={busy} onClick={() => void showPermission()} className="px-2 py-0.5 text-xs border border-border rounded text-text-muted disabled:opacity-50">Execution</button>
      <button
        type="button"
        onClick={onToggleLogs}
        className={`px-2 py-0.5 text-xs border rounded ${showLogs ? "border-accent text-accent" : "border-border text-text-muted hover:text-text"}`}
      >Logs</button>
      {isLive || status === "starting" ? (
        <button
          type="button"
          onClick={stop}
          disabled={busy && status !== "starting"}
          className="px-2 py-0.5 text-xs border border-red text-red rounded hover:bg-red hover:text-white disabled:opacity-50"
        >Stop</button>
      ) : (
        <button
          type="button"
          onClick={start}
          disabled={isBusy}
          className="px-2 py-0.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
        >{isBusy ? "Starting…" : "Run"}</button>
      )}
    </div>
    {pickingDevice && device && !isLive && <div role="dialog" aria-label="Choose a device" className="mx-3 mb-3 p-3 border border-border rounded max-h-80 overflow-auto space-y-3">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="text-text-muted">Runs of <strong>{slug}</strong> use this device until you change it.</span>
        {device.selected && <button type="button" disabled={busy} onClick={() => void chooseDevice({ device_type: "" })} className="text-accent disabled:opacity-50">Use default</button>}
      </div>
      <DevicePicker
        catalogs={catalogs ?? []}
        loading={!catalogs}
        disabled={busy}
        action={(choice) => {
          const current = device.selected?.device_type === choice.deviceType && (device.selected.image ?? "") === choice.image;
          return <button
            type="button"
            disabled={busy || current}
            aria-label={`Use ${choice.label}`}
            onClick={() => void chooseDevice({ device_type: choice.deviceType, image: choice.image, name: choice.label })}
            className="px-2 py-0.5 text-xs border border-accent text-accent rounded disabled:opacity-50"
          >{current ? "Selected" : "Use"}</button>;
        }}
      />
    </div>}
    {permissionDialog && permission && <div role="dialog" aria-label="Local execution permission" className="mx-3 mb-3 p-3 border border-border rounded text-xs space-y-3">
      <strong>{permission.enabled ? "Local execution allowed" : "Allow local execution?"}</strong>
      <p>Scripts and dependency installs in <strong>{slug}</strong> will run with the Code service’s permissions, including access to files and network resources available to it.</p>
      <p className="text-text-muted">This choice is saved for this repository and takes effect immediately. Disabling it prevents future local runs; use Stop to end a running preview.</p>
      <div className="flex gap-3">
        {permission.enabled ? <button disabled={busy} onClick={() => void configurePermission(false)} className="text-red disabled:opacity-50">Disable local execution</button> : <button disabled={busy} onClick={() => void configurePermission(true)} className="text-accent disabled:opacity-50">{busy ? "Allowing…" : permissionDialog === "run" ? "Allow and run" : "Allow local execution"}</button>}
        <button disabled={busy} onClick={() => setPermissionDialog(null)}>Cancel</button>
      </div>
    </div>}
    </div>
  );
}

// RemoteDeviceView renders the live mobile device for a Simulator-app
// dev run. Mounted by the panel body below the DevBar when the active
// dev run has runner=simulator and a stream URL.
//
// Stream URLs expire after an hour and are checked on every connection, so
// this asks for a new one on opening and again before the hour is up.
const STREAM_URL_MAX_AGE_MS = 50 * 60_000;

export function RemoteDeviceView({ run, slug, api }: { run: DevRunWire; slug: string; api: Api }) {
  const [streamUrl, setStreamUrl] = useState("");
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let closed = false;
    let mintedAt = 0;
    const mint = async () => {
      mintedAt = Date.now();
      try {
        const r = await api<{ stream_url: string }>("POST", `/repos/${encodeURIComponent(slug)}/dev/stream`, {});
        if (closed) return;
        setStreamUrl(r.stream_url);
        setError("");
      } catch (e) {
        if (!closed) setError((e as Error).message);
      }
    };
    void mint();
    const timer = setInterval(() => {
      if (Date.now() - mintedAt > STREAM_URL_MAX_AGE_MS) void mint();
    }, 60_000);
    return () => { closed = true; clearInterval(timer); };
  }, [api, slug, run.sim_id, run.started_at, attempt]);

  if (error) {
    return (
      <div className="p-4 flex flex-col items-start gap-2 text-xs text-text-muted">
        <span>Could not open the device screen: {error}</span>
        <button type="button" onClick={() => { setError(""); setAttempt((n) => n + 1); }} className="px-2 py-0.5 border border-border rounded hover:text-text">Try again</button>
      </div>
    );
  }
  if (!streamUrl) {
    return <div className="p-4 text-xs text-text-muted">Opening the device screen…</div>;
  }
  return (
    <div className="p-4 flex justify-center overflow-auto">
      <DeviceFrame streamUrl={streamUrl} platform={run.framework} family={run.device_family} />
    </div>
  );
}

// DevLogsView streams the dev run log via SSE. Auto-scrolls to bottom
// unless the user scrolls up; resumes auto-scroll when they scroll
// back to the bottom. Each run has a distinct stream identity and a bounded
// browser tail; EventSource sends Last-Event-ID when reconnecting.
export function DevLogsView({
  slug,
  withParams,
}: {
  slug: string;
  withParams: (extra?: Record<string, string>) => string;
}) {
  const [lines, setLines] = useState<string>("");
  const containerRef = useRef<HTMLPreElement | null>(null);
  const stickToBottom = useRef(true);

  useEffect(() => {
    setLines("");
    const url = `/api/apps/code/api/repos/${slug}/dev/log?${withParams({ follow: "1" })}`;
    const es = new EventSource(url, { withCredentials: true });
    es.onmessage = (e) => {
      // SSE delivers each `data:` line as a separate message; the
      // server emits them line-by-line so we just append.
      setLines((prev) => boundedLog(prev,e.data));
    };
    es.addEventListener("reset",()=>setLines(""));
    es.onerror = () => {
      // EventSource auto-reconnects; nothing to do.
    };
    return () => es.close();
  }, [slug, withParams]);

  useEffect(() => {
    if (stickToBottom.current && containerRef.current) {
      containerRef.current.scrollTop = containerRef.current.scrollHeight;
    }
  }, [lines]);

  const onScroll = (e: React.UIEvent<HTMLPreElement>) => {
    const el = e.currentTarget;
    const distFromBottom = el.scrollHeight - el.clientHeight - el.scrollTop;
    stickToBottom.current = distFromBottom < 24;
  };

  return (
    <pre
      ref={containerRef}
      onScroll={onScroll}
      className="flex-1 overflow-auto bg-bg text-text font-mono text-[11px] p-3 whitespace-pre"
    >
      {lines.length === 0 ? (
        <span className="text-text-dim">Waiting for output…</span>
      ) : (
        lines
      )}
    </pre>
  );
}
