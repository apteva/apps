// SimulatorPanel — standalone device-farm UI for the Simulator app.
//
// Boot iOS/Android sims, see them live (DeviceFrame), drive input, tail
// logs, take screenshots. Code's panel embeds the same DeviceFrame for
// a repo's dev run; this panel is the direct interface for working with
// devices outside the editor (testing a pre-built flow, hand-driving a
// device, checking capabilities).

import { useCallback, useEffect, useState } from "react";
import { DeviceFrame } from "./components/DeviceFrame";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
}

interface ToolProbe {
  name: string;
  found: boolean;
  path?: string;
  version?: string;
  note?: string;
}
interface PlatformCapability {
  available: boolean;
  reasons: string[];
  build_available?: boolean;
  build_reasons?: string[];
  streaming_available?: boolean;
  streaming_reasons?: string[];
  tools: Record<string, ToolProbe>;
}
interface Capabilities {
  android: PlatformCapability;
  ios: PlatformCapability;
  hosts?: { android?: number; ios?: number };
}

interface Sim {
  id: string;
  platform: string;
  runtime: string;
  device_type: string;
  status: string;
  serial: string;
  runner?: "local" | "instances";
  instance_id?: number;
  booted_at?: string;
}

const API = "/api/apps/simulator/api";

function runnerLabel(sim: Sim) {
  return sim.runner === "instances" && sim.instance_id
    ? `host ${sim.instance_id}`
    : "local";
}

export default function SimulatorPanel({ projectId }: NativePanelProps) {
  const [caps, setCaps] = useState<Capabilities | null>(null);
  const [sims, setSims] = useState<Sim[]>([]);
  const [selected, setSelected] = useState<string | null>(null);
  const [streamUrl, setStreamUrl] = useState<string | null>(null);
  const [screenshotUrl, setScreenshotUrl] = useState<string | null>(null);
  const [runFramework, setRunFramework] = useState<"android" | "ios">("android");
  const [sourceFile, setSourceFile] = useState<File | null>(null);
  const [androidModule, setAndroidModule] = useState("app");
  const [iosScheme, setIosScheme] = useState("");
  const [buildCmd, setBuildCmd] = useState("");
  const [runStatus, setRunStatus] = useState("");
  const [showSettings, setShowSettings] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const withParams = useCallback(
    (extra?: Record<string, string>) =>
      new URLSearchParams({ project_id: projectId, ...(extra ?? {}) }).toString(),
    [projectId],
  );

  const loadCaps = useCallback(async () => {
    try {
      const r = await fetch(`${API}/capabilities?${withParams()}`, { credentials: "same-origin" });
      setCaps(await r.json());
    } catch (e) {
      setError("Failed to load capabilities: " + (e as Error).message);
    }
  }, [withParams]);

  const loadSims = useCallback(async () => {
    try {
      const r = await fetch(`${API}/sims?${withParams()}`, { credentials: "same-origin" });
      const j = await r.json();
      const next = j.sims ?? [];
      setSims(next);
    } catch {
      /* background poll — ignore */
    }
  }, [withParams]);

  useEffect(() => {
    loadCaps();
    const refresh = () => {
      if (!document.hidden) void loadSims();
    };
    refresh();
    const t = setInterval(refresh, 3000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [loadCaps, loadSims]);

  const boot = async (platform: string) => {
    setBusy(true);
    setError("");
    setScreenshotUrl(null);
    try {
      // Omit image/device_type so the backend applies the operator's install
      // configuration. Hardcoded panel defaults can target the wrong host
      // architecture and override a valid configured system image.
      const payload = { platform };
      const r = await fetch(`${API}/sims/boot?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      if (!r.ok) throw new Error((await r.json()).error ?? r.statusText);
      const sim: Sim = await r.json();
      await loadSims();
      setSelected(sim.id);
    } catch (e) {
      setError("Boot failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const runArchive = async () => {
    if (!sourceFile) {
      setError("Choose a .zip, .tar.gz, or .tgz source archive.");
      return;
    }
    const platformCaps = runFramework === "ios" ? caps?.ios : caps?.android;
    if (!platformCaps?.available || platformCaps.build_available === false) {
      const reasons = platformCaps?.build_available === false ? platformCaps.build_reasons : platformCaps?.reasons;
      setError(`${runFramework} unavailable: ${(reasons ?? []).join("; ")}`);
      return;
    }
    setBusy(true);
    setError("");
    setRunStatus("Building…");
    setScreenshotUrl(null);
    try {
      const fd = new FormData();
      fd.set("framework", runFramework);
      fd.set("source", sourceFile);
      if (runFramework === "android") fd.set("android_module", androidModule);
      if (runFramework === "ios") fd.set("ios_scheme", iosScheme);
      if (buildCmd.trim()) fd.set("build_cmd", buildCmd.trim());
      const r = await fetch(`${API}/run?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
        body: fd,
      });
      const j = await r.json();
      if (!r.ok) throw new Error(j.error ?? r.statusText);
      setSelected(j.sim_id);
      setStreamUrl(j.stream_url);
      setRunStatus(`Running ${j.bundle_id}`);
      setShowSettings(false);
      await loadSims();
    } catch (e) {
      setRunStatus("");
      setError("Run failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const shutdown = async (id: string) => {
    setBusy(true);
    try {
      await fetch(`${API}/sims/${encodeURIComponent(id)}/shutdown?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
      });
      if (selected === id) {
        setSelected(null);
        setStreamUrl(null);
        setScreenshotUrl(null);
      }
      await loadSims();
    } catch (e) {
      setError("Shutdown failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const openStream = useCallback(async (id: string) => {
    setSelected(id);
    setStreamUrl(null);
    setScreenshotUrl(null);
    const sim = sims.find((s) => s.id === id);
    if (sim && sim.status !== "booted") {
      setError("");
      return;
    }
    const platformCaps = sim?.platform === "ios" ? caps?.ios : caps?.android;
    if (platformCaps && platformCaps.streaming_available === false) {
      setError("Live view unavailable: " + (platformCaps.streaming_reasons ?? []).join("; "));
      return;
    }
    try {
      const r = await fetch(`${API}/sims/${encodeURIComponent(id)}/stream-url?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
      });
      if (!r.ok) throw new Error((await r.json()).error ?? r.statusText);
      const j = await r.json();
      setStreamUrl(j.stream_url);
    } catch (e) {
      setError("Stream failed: " + (e as Error).message);
    }
  }, [caps, sims, withParams]);

  const showScreenshot = (id: string) => {
    setStreamUrl(null);
    setError("");
    setScreenshotUrl(`${API}/sims/${encodeURIComponent(id)}/screenshot?${withParams({ t: String(Date.now()) })}`);
  };

  const selectedSim = sims.find((s) => s.id === selected) ?? null;
  const selectedCaps = selectedSim?.platform === "ios" ? caps?.ios : caps?.android;
  const canStreamSelected = selectedCaps?.streaming_available !== false;
  const canInputSelected =
    selectedSim?.platform !== "ios" ||
    !!selectedCaps?.tools?.idb?.found;
  const inputUnavailableReason =
    selectedSim?.platform === "ios"
      ? "iOS clicks need idb. Install with pipx install fb-idb."
      : "Input is unavailable for this device.";

  useEffect(() => {
    if (selectedSim?.status === "shutdown" && streamUrl) {
      setStreamUrl(null);
    } else if (selectedSim?.status === "booted" && canStreamSelected && !streamUrl && !busy) {
      void openStream(selectedSim.id);
    }
  }, [selectedSim?.id, selectedSim?.status, canStreamSelected, streamUrl, busy, openStream]);

  return (
    <div className="h-full flex flex-col bg-bg text-text">
      <header className="px-4 py-3 border-b border-border flex items-center gap-3">
        <h1 className="text-sm font-semibold">Simulator</h1>
        <span className="flex-1" />
        <button
          type="button"
          onClick={() => setShowSettings((v) => !v)}
          className={`px-2.5 py-1 text-xs border rounded ${
            showSettings
              ? "border-accent bg-accent text-bg"
              : "border-border text-text-muted hover:bg-bg-input/50"
          }`}
        >
          Settings
        </button>
        <BootButton
          label={`Boot Android${caps?.hosts?.android ? ` · host ${caps.hosts.android}` : ""}`}
          enabled={!!caps?.android.available && !busy}
          reasons={caps?.android.reasons ?? []}
          onClick={() => boot("android")}
        />
        <BootButton
          label={`Boot iOS${caps?.hosts?.ios ? ` · host ${caps.hosts.ios}` : ""}`}
          enabled={!!caps?.ios.available && !busy}
          reasons={caps?.ios.reasons ?? []}
          onClick={() => boot("ios")}
        />
      </header>

      {error && (
        <div className="px-4 py-2 text-xs text-red border-b border-border bg-red/10">{error}</div>
      )}

      <div className="flex-1 flex overflow-hidden">
        {/* Device list */}
        <aside className="w-64 border-r border-border overflow-y-auto">
          {sims.length === 0 ? (
            <div className="p-4 text-xs text-text-muted">No sims yet. Boot one to begin.</div>
          ) : (
            <ul>
              {sims.map((s) => (
                <li key={s.id}>
                  <button
                    type="button"
                    onClick={() => openStream(s.id)}
                    className={`w-full text-left px-3 py-2 border-b border-border hover:bg-bg-input/40 ${
                      selected === s.id ? "bg-bg-input/60" : ""
                    }`}
                  >
                    <div className="flex items-center gap-2">
                      <StatusDot status={s.status} />
                      <span className="text-xs font-medium truncate">{s.device_type || s.id}</span>
                    </div>
                    <div className="text-[11px] text-text-muted mt-0.5">
                      {s.platform} · {s.status} · {runnerLabel(s)}
                    </div>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </aside>

        {/* Selected device */}
        <main className="flex-1 overflow-y-auto p-4">
          {!selectedSim ? (
            <div className="text-sm text-text-muted text-center mt-12">
              Select a device, or boot one from the header.
            </div>
          ) : (
            <div className="flex flex-col items-center gap-4">
              <div className="w-full flex items-center gap-2">
                <span className="text-xs text-text-muted">
                  {selectedSim.device_type} · {selectedSim.platform} · {selectedSim.status} · {runnerLabel(selectedSim)}
                </span>
                <span className="flex-1" />
                {selectedSim.status === "shutdown" ? (
                  <button
                    type="button"
                    onClick={() => boot(selectedSim.platform)}
                    disabled={busy}
                    className="px-2 py-0.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
                  >
                    Boot
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => shutdown(selectedSim.id)}
                    disabled={busy}
                    className="px-2 py-0.5 text-xs border border-red text-red rounded hover:bg-red hover:text-white disabled:opacity-50"
                  >
                    Shut down
                  </button>
                )}
              </div>

              {selectedSim.status === "booted" && streamUrl ? (
                <DeviceFrame
                  streamUrl={streamUrl}
                  inputUrl={`${API}/sims/${encodeURIComponent(selectedSim.id)}/input?${withParams()}`}
                  platform={selectedSim.platform}
                  inputAvailable={canInputSelected}
                  inputUnavailableReason={inputUnavailableReason}
                />
              ) : selectedSim.status === "booted" && !canStreamSelected ? (
                <div className="flex flex-col items-center gap-3">
                  <div className="max-w-md text-center text-xs text-text-muted">
                    Live view needs idb. The simulator is booted; install idb to stream and send input, or use a screenshot here.
                  </div>
                  <button
                    type="button"
                    onClick={() => showScreenshot(selectedSim.id)}
                    className="px-3 py-1.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg"
                  >
                    Refresh screenshot
                  </button>
                  {screenshotUrl && (
                    <img
                      src={screenshotUrl}
                      alt="Simulator screenshot"
                      className="max-w-[360px] max-h-[70vh] rounded-lg border border-border bg-black object-contain"
                    />
                  )}
                </div>
              ) : selectedSim.status === "booted" ? (
                <button
                  type="button"
                  onClick={() => openStream(selectedSim.id)}
                  className="px-3 py-1.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg"
                >
                  Start live view
                </button>
              ) : (
                <div className="text-xs text-text-muted">Device is {selectedSim.status}.</div>
              )}
            </div>
          )}
        </main>

        {showSettings && (
          <aside className="w-[360px] max-w-[42vw] border-l border-border bg-bg overflow-y-auto">
            <form
              className="p-4 flex flex-col gap-4"
              onSubmit={(e) => {
                e.preventDefault();
                void runArchive();
              }}
            >
              <div className="flex items-center gap-2">
                <h2 className="text-xs font-semibold">Run from source</h2>
                <span className="flex-1" />
                <button
                  type="button"
                  onClick={() => setShowSettings(false)}
                  className="px-2 py-0.5 text-xs border border-border text-text-muted rounded hover:bg-bg-input/50"
                >
                  Close
                </button>
              </div>
              <div className="flex rounded border border-border overflow-hidden self-start">
                {(["android", "ios"] as const).map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => setRunFramework(p)}
                    className={`px-3 py-1.5 text-xs capitalize ${
                      runFramework === p ? "bg-accent text-bg" : "text-text-muted hover:bg-bg-input/50"
                    }`}
                  >
                    {p}
                  </button>
                ))}
              </div>
              <div className="text-[11px] text-text-muted">
                Runs on {runFramework === "ios"
                  ? (caps?.hosts?.ios ? `Instances host ${caps.hosts.ios}` : "this host")
                  : (caps?.hosts?.android ? `Instances host ${caps.hosts.android}` : "this host")}.
                Change the default host in the app configuration.
              </div>
              <label className="flex flex-col gap-1 text-[11px] text-text-muted">
                Source archive
                <input
                  type="file"
                  accept=".zip,.tgz,.tar.gz,application/zip,application/gzip"
                  onChange={(e) => setSourceFile(e.currentTarget.files?.[0] ?? null)}
                  className="text-xs text-text file:mr-2 file:px-2 file:py-1 file:border file:border-border file:bg-bg-input file:text-text file:rounded"
                />
              </label>
              {runFramework === "android" ? (
                <label className="flex flex-col gap-1 text-[11px] text-text-muted">
                  Module
                  <input
                    value={androidModule}
                    onChange={(e) => setAndroidModule(e.target.value)}
                    placeholder="app"
                    className="w-full px-2 py-1.5 text-xs bg-bg-input border border-border rounded text-text"
                  />
                </label>
              ) : (
                <label className="flex flex-col gap-1 text-[11px] text-text-muted">
                  Scheme
                  <input
                    value={iosScheme}
                    onChange={(e) => setIosScheme(e.target.value)}
                    placeholder="auto"
                    className="w-full px-2 py-1.5 text-xs bg-bg-input border border-border rounded text-text"
                  />
                </label>
              )}
              <label className="flex flex-col gap-1 text-[11px] text-text-muted">
                Build command
                <input
                  value={buildCmd}
                  onChange={(e) => setBuildCmd(e.target.value)}
                  placeholder={runFramework === "android" ? "./gradlew :app:assembleDebug" : "xcodebuild ..."}
                  className="w-full px-2 py-1.5 text-xs bg-bg-input border border-border rounded text-text"
                />
              </label>
              <button
                type="submit"
                disabled={busy || !sourceFile}
                className="px-3 py-1.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-40 disabled:cursor-not-allowed"
              >
                {busy && runStatus ? "Running…" : "Run"}
              </button>
              {runStatus && <span className="text-xs text-text-muted truncate">{runStatus}</span>}
            </form>
          </aside>
        )}
      </div>
    </div>
  );
}

function BootButton({
  label,
  enabled,
  reasons,
  onClick,
}: {
  label: string;
  enabled: boolean;
  reasons: string[];
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={!enabled}
      title={enabled ? "" : reasons.join("\n")}
      className="px-2.5 py-1 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-40 disabled:cursor-not-allowed"
    >
      {label}
    </button>
  );
}

function StatusDot({ status }: { status: string }) {
  const cls =
    status === "booted"
      ? "text-green"
      : status === "booting"
        ? "text-blue"
        : status === "crashed"
          ? "text-red"
          : "text-text-dim";
  return <span className={`text-xs ${cls}`}>●</span>;
}
