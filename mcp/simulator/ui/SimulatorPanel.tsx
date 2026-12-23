// SimulatorPanel — standalone device-farm UI for the Simulator app.
//
// Boot iOS/Android sims, see them live (DeviceFrame), drive input, tail
// logs, take screenshots. Code's panel embeds the same DeviceFrame for
// a repo's dev run; this panel is the direct interface for working with
// devices outside the editor (testing a pre-built flow, hand-driving a
// device, checking capabilities).

import { useCallback, useEffect, useState } from "react";
import { DeviceFrame } from "./components/DeviceFrame";
import { choiceKey, DevicePicker, familyLabel, type DeviceCatalog, type DeviceChoice } from "./components/DevicePicker";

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
  family: string;
  runtime: string;
  device_type: string;
  status: string;
  serial: string;
  runner?: "local" | "instances";
  instance_id?: number;
  booted_at?: string;
}

const API = "/api/apps/simulator/api";

interface RunResult {
  label: string;
  ok: boolean;
  detail: string;
  screenshot?: string;
}

// Stored Apple runtimes are full identifiers; the device list uses short ids.
function matchesChoice(sim: Sim, choice: DeviceChoice) {
  return sim.platform === choice.platform && sim.device_type === choice.deviceType &&
    (sim.instance_id ?? 0) === choice.hostId &&
    (sim.runtime === choice.image || sim.runtime.endsWith("." + choice.image));
}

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
  const [sidebar, setSidebar] = useState<"devices" | "run" | null>(null);
  const [catalogs, setCatalogs] = useState<DeviceCatalog[]>([]);
  const [catalogsLoading, setCatalogsLoading] = useState(false);
  const [runTargets, setRunTargets] = useState<DeviceChoice[]>([]);
  const [results, setResults] = useState<RunResult[]>([]);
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

  const loadSims = useCallback(async (): Promise<Sim[]> => {
    try {
      const r = await fetch(`${API}/sims?${withParams()}`, { credentials: "same-origin" });
      const j = await r.json();
      const next: Sim[] = j.sims ?? [];
      setSims(next);
      return next;
    } catch {
      /* background poll — ignore */
      return [];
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

  const loadCatalogs = useCallback(async () => {
    setCatalogsLoading(true);
    try {
      const r = await fetch(`${API}/devices?${withParams()}`, { credentials: "same-origin" });
      const j = await r.json();
      if (!r.ok) throw new Error(j.error ?? r.statusText);
      setCatalogs(j.platforms ?? []);
    } catch (e) {
      setError("Failed to load devices: " + (e as Error).message);
    } finally {
      setCatalogsLoading(false);
    }
  }, [withParams]);

  // Listing devices asks the host, so do it when a device list opens.
  useEffect(() => {
    if (sidebar) void loadCatalogs();
  }, [sidebar, loadCatalogs]);

  const boot = async (target: { platform: string; deviceType: string; image: string; hostId: number }) => {
    setBusy(true);
    setError("");
    setScreenshotUrl(null);
    try {
      const r = await fetch(`${API}/sims/boot?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          platform: target.platform,
          device_type: target.deviceType,
          image: target.image,
          host_id: target.hostId,
        }),
      });
      if (!r.ok) throw new Error((await r.json()).error ?? r.statusText);
      const sim: Sim = await r.json();
      await loadSims();
      setStreamUrl(null);
      setSelected(sim.id);
      setSidebar(null);
    } catch (e) {
      setError("Boot failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const postShutdown = async (id: string) => {
    const r = await fetch(`${API}/sims/${encodeURIComponent(id)}/shutdown?${withParams()}`, {
      method: "POST",
      credentials: "same-origin",
    });
    if (!r.ok) throw new Error((await r.json()).error ?? r.statusText);
  };

  const runOn = async (target: DeviceChoice | null) => {
    const fd = new FormData();
    fd.set("framework", runFramework);
    fd.set("source", sourceFile!);
    if (target) {
      fd.set("device_type", target.deviceType);
      fd.set("image", target.image);
      fd.set("host_id", String(target.hostId));
    }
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
    return j as { sim_id: string; stream_url: string; bundle_id: string };
  };

  const captureScreenshot = async (id: string) => {
    // Give the app a moment to draw its first screen.
    await new Promise((resolve) => setTimeout(resolve, 3000));
    const r = await fetch(`${API}/sims/${encodeURIComponent(id)}/screenshot?${withParams()}`, { credentials: "same-origin" });
    if (!r.ok) throw new Error((await r.json()).error ?? r.statusText);
    return URL.createObjectURL(await r.blob());
  };

  // Several devices run one after another. Each device this run started is
  // shut down before the next, so the list can exceed the device limit.
  // The last one stays on for live view.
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
    const chosen = runTargets.filter((t) => t.platform === runFramework);
    const queue: (DeviceChoice | null)[] = chosen.length ? chosen : [null];
    const several = queue.length > 1;
    setBusy(true);
    setError("");
    setScreenshotUrl(null);
    setStreamUrl(null);
    results.forEach((r) => r.screenshot && URL.revokeObjectURL(r.screenshot));
    setResults([]);
    const alreadyOn = new Set((await loadSims()).filter((s) => s.status === "booted").map((s) => s.id));
    for (const [index, target] of queue.entries()) {
      const last = index === queue.length - 1;
      const label = target?.label ?? "Default device";
      setRunStatus(several ? `${label} (${index + 1} of ${queue.length})…` : "Building…");
      try {
        const run = await runOn(target);
        const result: RunResult = { label, ok: true, detail: `Running ${run.bundle_id}` };
        if (several) {
          try {
            result.screenshot = await captureScreenshot(run.sim_id);
          } catch (e) {
            result.detail += `. Screenshot failed: ${(e as Error).message}`;
          }
          setResults((all) => [...all, result]);
        }
        if (last) {
          setSelected(run.sim_id);
          setStreamUrl(run.stream_url);
          setRunStatus(several ? "Finished" : result.detail);
          if (!several) setSidebar(null);
        }
      } catch (e) {
        const message = (e as Error).message;
        if (several) {
          setResults((all) => [...all, { label, ok: false, detail: message }]);
          if (last) setRunStatus("Finished");
        } else {
          setRunStatus("");
          setError("Run failed: " + message);
        }
      }
      const current = await loadSims();
      if (!last) {
        for (const sim of current) {
          if (!target || sim.status !== "booted" || alreadyOn.has(sim.id) || !matchesChoice(sim, target)) continue;
          try {
            await postShutdown(sim.id);
          } catch (e) {
            setError(`Could not shut down ${label}: ${(e as Error).message}`);
          }
        }
      }
    }
    await loadSims();
    setBusy(false);
  };

  const shutdown = async (id: string) => {
    setBusy(true);
    try {
      await postShutdown(id);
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
        {([["run", "Run from source"], ["devices", "Boot device"]] as const).map(([id, label]) => (
          <button
            key={id}
            type="button"
            onClick={() => setSidebar((open) => (open === id ? null : id))}
            aria-pressed={sidebar === id}
            className={`px-2 py-1 text-xs border rounded ${
              sidebar === id
                ? "border-accent bg-accent text-bg"
                : id === "devices"
                  ? "border-accent text-accent hover:bg-accent hover:text-bg"
                  : "border-border text-text-muted hover:bg-bg-input/50"
            }`}
          >
            {label}
          </button>
        ))}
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
                      {familyLabel(s.family)} · {s.status} · {runnerLabel(s)}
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
                  {selectedSim.device_type} · {familyLabel(selectedSim.family)} · {selectedSim.status} · {runnerLabel(selectedSim)}
                </span>
                <span className="flex-1" />
                {selectedSim.status === "shutdown" ? (
                  <button
                    type="button"
                    onClick={() => boot({
                      platform: selectedSim.platform,
                      deviceType: selectedSim.device_type,
                      image: selectedSim.runtime,
                      hostId: selectedSim.instance_id ?? 0,
                    })}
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
                  family={selectedSim.family}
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

        {sidebar === "devices" && (
          <aside className="w-[360px] max-w-[42vw] border-l border-border bg-bg overflow-y-auto">
            <div className="p-4 flex flex-col gap-4">
              <div className="flex items-center gap-2">
                <h2 className="text-xs font-semibold flex-1">Boot device</h2>
                <button
                  type="button"
                  onClick={() => setSidebar(null)}
                  className="px-2 py-0.5 text-xs border border-border text-text-muted rounded hover:bg-bg-input/50"
                >
                  Close
                </button>
              </div>
              <DevicePicker
                catalogs={catalogs}
                loading={catalogsLoading}
                disabled={busy}
                action={(choice) => (
                  <button
                    type="button"
                    onClick={() => void boot(choice)}
                    disabled={busy}
                    aria-label={`Boot ${choice.label}`}
                    className="px-2 py-1 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
                  >
                    {busy ? "Wait…" : "Boot"}
                  </button>
                )}
              />
            </div>
          </aside>
        )}

        {sidebar === "run" && (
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
                  onClick={() => setSidebar(null)}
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
              <div className="flex flex-col gap-2">
                <div className="text-xs text-text-muted">
                  {(() => {
                    const count = runTargets.filter((t) => t.platform === runFramework).length;
                    if (count === 0) return "Devices: a running device or the default. Tick one or more to choose.";
                    return count === 1 ? "Devices: 1 chosen." : `Devices: ${count} chosen. They run one after another.`;
                  })()}
                </div>
                <div className="max-h-64 overflow-y-auto border border-border rounded p-2">
                  <DevicePicker
                    catalogs={catalogs.filter((c) => c.platform === runFramework)}
                    loading={catalogsLoading}
                    disabled={busy}
                    action={(choice) => {
                      const key = choiceKey(choice);
                      return (
                        <input
                          type="checkbox"
                          aria-label={`Run on ${choice.label}`}
                          disabled={busy}
                          checked={runTargets.some((t) => choiceKey(t) === key)}
                          onChange={(e) => {
                            const checked = e.target.checked;
                            setRunTargets((all) => {
                              const rest = all.filter((t) => choiceKey(t) !== key);
                              return checked ? [...rest, choice] : rest;
                            });
                          }}
                        />
                      );
                    }}
                  />
                </div>
                {runTargets.filter((t) => t.platform === runFramework).map((t) => (
                  <div key={choiceKey(t)} className="flex items-center gap-2 text-xs">
                    <span className="flex-1 truncate">{t.label}</span>
                    <button
                      type="button"
                      disabled={busy}
                      aria-label={`Remove ${t.label}`}
                      onClick={() => setRunTargets((all) => all.filter((x) => choiceKey(x) !== choiceKey(t)))}
                      className="text-text-muted hover:text-text disabled:opacity-50"
                    >
                      Remove
                    </button>
                  </div>
                ))}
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
              {results.length > 0 && (
                <ul className="flex flex-col gap-3">
                  {results.map((r, i) => (
                    <li key={i} className="flex flex-col gap-1 text-xs">
                      <span className="font-medium">{r.label}</span>
                      <span className={r.ok ? "text-text-muted" : "text-red"}>{r.detail}</span>
                      {r.screenshot && (
                        <img src={r.screenshot} alt={`${r.label} screenshot`} className="max-h-64 object-contain" />
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </form>
          </aside>
        )}
      </div>
    </div>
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
