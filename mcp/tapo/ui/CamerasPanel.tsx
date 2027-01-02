import { useCallback, useEffect, useRef, useState } from "react";
import { api as apiPath, Camera, Feed, request, useVisible } from "./Feed";
type Props = { installId: number; projectId: string };
const css = `
.tc{font:14px/1.5 system-ui,sans-serif;--line:color-mix(in srgb,currentColor 16%,transparent);--muted:color-mix(in srgb,currentColor 73%,transparent);--soft:color-mix(in srgb,currentColor 5%,transparent);--green:#10795e;padding:clamp(10px,2vw,26px);max-width:1800px;margin:auto}
.tc *{box-sizing:border-box}
.tc button,.tc input:not([type=checkbox]),.tc select{border:1px solid var(--line);border-radius:9px;padding:8px 12px;color:inherit;background:var(--soft);min-height:40px;font:inherit;max-width:100%}
.tc option{color:CanvasText;background:Canvas}
.tc button{cursor:pointer;font-weight:550;touch-action:manipulation}
.tc button:hover:not(:disabled),.tc button[aria-pressed=true]{background:#13826626;border-color:#32ac89}
.tc button:disabled{opacity:.5;cursor:default}
.tc button.primary{color:white;background:#10795e}
.tc :focus-visible{outline:3px solid #35b894;outline-offset:2px}
.tc h2,.tc h3,.tc p{margin:0}.tc h2{font-size:24px;letter-spacing:-.7px;font-weight:650}.tc h3{font-size:16px;font-weight:650}
.tc small,.tc p{color:var(--muted);font-size:13px}
.tc-row{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.tc-stack{display:grid;gap:16px;align-content:start;min-width:0}
.tc .tc-box{border:1px solid var(--line);border-radius:16px;overflow:hidden;min-width:0}
.tc button.tc-thumb{display:block;width:100%;border:0;border-radius:0;padding:0;text-align:left}
.tc .tc-box.hot{outline:3px solid #e99936}
.tc [role=alert],.tc .text-error{background:#e783231c;border-left:3px solid #d7802e;padding:10px;overflow-wrap:anywhere}
.tc dialog{background:var(--color-bg,Canvas);color:var(--color-text,CanvasText);padding:20px;max-height:94dvh;max-width:96vw;border-radius:18px;border:1px solid var(--line);margin:auto;box-shadow:0 20px 70px #0004;overflow:auto}
.tc dialog::backdrop{background:#020914a8;backdrop-filter:blur(4px)}
.tc .tc-feed{border-radius:12px;overflow:hidden}
.tc .tc-feed:fullscreen{display:flex;flex-direction:column;justify-content:center;align-items:center}
.tc .tc-feed:fullscreen>div:first-child{width:min(100vw,calc((100dvh - 92px)*1.7778))}
.tc-detail{display:grid;gap:20px;grid-template-columns:minmax(0,1.8fr) minmax(280px,1fr)}
.tc .tc-line{padding:10px 0;border-bottom:1px solid var(--line)}
.tc .tc-row strong{margin-right:auto;overflow-wrap:anywhere}
.tc .tc-pad{display:grid;gap:5px;grid-template-columns:repeat(3,52px);justify-content:center}
.tc .tc-pad button{height:48px;font-size:21px;padding:0}
.tc .tc-pad button:nth-child(3){font-size:13px}
.tc .tc-pad button:first-child,.tc .tc-pad button:last-child{grid-column:2}
.tc .tc-pad button:nth-child(2){grid-column:1}
.tc .block{display:block}.tc .w-full{width:100%}.tc .space-y-3>*+*,.tc .space-y-2>*+*{margin-top:10px}
.tc .tc-event{display:flex;align-items:center;text-align:left;gap:12px;width:100%;padding:8px;margin:6px 0}
.tc .tc-event img{width:92px;height:54px;object-fit:cover;border-radius:6px}
@media(max-width:850px){.tc-detail{grid-template-columns:1fr}.tc dialog{padding:12px}.tc button{min-height:44px}}
`;
function Modal({
  title,
  onClose,
  children,
  wide,
}: {
  title: string;
  onClose: () => void;
  children: React.ReactNode;
  wide?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current!;
    el.showModal();
    return () => el.close();
  }, []);
  return (
    <dialog
      ref={ref}
      aria-label={title}
      style={{ width: wide ? 1160 : 460 }}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
    >
      <div className="tc-row" style={{ marginBottom: 16 }}>
        <h2 style={{ flex: 1 }}>{title}</h2>
        <button aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </div>
      {children}
    </dialog>
  );
}
function useList<T>(install: number, path: string, delay: number) {
  const [items, set] = useState<T[]>([]),
    [error, fail] = useState(""),
    [loading, load] = useState(true);
  const visible = useVisible(),
    current = useRef<AbortController | null>(null);
  const refresh = useCallback(async () => {
    current.current?.abort();
    const a = (current.current = new AbortController());
    try {
      const rows = await request(install, path, undefined, a.signal);
      if (!a.signal.aborted) {
        set(rows);
        fail("");
      }
    } catch (e: any) {
      if (!a.signal.aborted) fail(e.message);
    } finally {
      if (!a.signal.aborted) load(false);
    }
  }, [install, path]);
  useEffect(() => {
    if (!visible) return;
    refresh();
    const id = setInterval(refresh, delay);
    return () => {
      clearInterval(id);
      current.current?.abort();
    };
  }, [refresh, delay, visible]);
  return { items, set, error, loading, refresh };
}
export default function CamerasPanel(p: Props) {
  return <Dashboard key={p.installId + "-" + p.projectId} {...p} />;
}
function Dashboard({ installId: id, projectId }: Props) {
  const {
    items: cams,
    set,
    error,
    loading,
    refresh,
  } = useList<Camera>(id, "/cameras", 15000);
  const [configured, configure] = useState(true);
  useEffect(() => {
    const a = new AbortController();
    request(id, "/credential-status", undefined, a.signal)
      .then((result) => configure(result.configured !== false))
      .catch(() => {});
    return () => a.abort();
  }, [id]);
  const [room, filter] = useState(""),
    [large, size] = useState(false),
    [selected, select] = useState(0),
    [adding, add] = useState(false),
    [history, show] = useState(false);
  const [alerts, mark] = useState<Record<number, string>>({}),
    [tick, update] = useState(0);
  const key = "tapo-favs-" + projectId + "-" + id;
  const [favorites, fav] = useState<number[]>(() => {
    try {
      const stored = JSON.parse(localStorage.getItem(key) || "[]");
      return Array.isArray(stored) ? stored : [];
    } catch {
      return [];
    }
  });
  const cam = cams.find((c) => c.id === selected);
  const rooms = Array.from(
    new Set(cams.map((c) => c.room || "Unassigned")),
  ).sort();
  const visible = useVisible();
  useEffect(() => {
    if (!visible || !projectId || !window.EventSource) return;
    const timers = new Map<number, number>();
    const es = new EventSource(
      "/api/app-events/tapo?project_id=" + encodeURIComponent(projectId),
      { withCredentials: true },
    );
    es.onmessage = (e) => {
      try {
        const { topic, data, source_install_id } = JSON.parse(e.data);
        if (source_install_id && Number(source_install_id) !== id) return;
        if (topic === "tapo.capture") {
          update((n) => n + 1);
          return;
        }
        if (topic !== "tapo.motion" || !data.camera_id) return;
        const camera = Number(data.camera_id);
        mark((a) => ({ ...a, [camera]: data.kind || "motion" }));
        update((n) => n + 1);
        clearTimeout(timers.get(camera));
        timers.set(
          camera,
          window.setTimeout(() => {
            mark((a) => ({ ...a, [camera]: "" }));
            timers.delete(camera);
          }, 12000),
        );
      } catch {}
    };
    return () => {
      es.close();
      timers.forEach((t) => clearTimeout(t));
      mark({});
    };
  }, [projectId, id, visible]);
  function favorite(n: number) {
    const next = favorites.includes(n)
      ? favorites.filter((x) => x !== n)
      : [...favorites, n];
    fav(next);
    try {
      localStorage.setItem(key, JSON.stringify(next));
    } catch {}
  }
  const groups =
    room === "*" ? ["Favorites"] : rooms.filter((x) => !room || room === x);
  return (
    <div className="tc tc-stack">
      <style>{css}</style>
      <header className="tc-row">
        <div style={{ marginRight: "auto" }}>
          <h2>Cameras</h2>
          <p>
            {cams.filter((c) => c.online && !c.paused).length} online ·{" "}
            {cams.filter((c) => c.paused).length} paused ·{" "}
            {cams.filter((c) => !c.online && !c.paused).length} offline
          </p>
        </div>
        <button onClick={() => show(!history)} aria-pressed={history}>
          {history ? "Camera grid" : "Motion history"}
        </button>
        <button
          className="primary"
          disabled={!configured}
          onClick={() => add(true)}
        >
          ＋ Add camera
        </button>
      </header>
      {!configured && (
        <div role="alert">
          Set a valid 32-byte base64 credential encryption secret in Tapo
          settings and restart the app before adding cameras. Legacy plaintext
          credentials remain unencrypted until then. For existing encrypted
          cameras, restore the original key.
        </div>
      )}
      {error && (
        <div role="alert">
          {error} <button onClick={refresh}>Retry</button>
        </div>
      )}
      {loading ? (
        <p>Loading cameras…</p>
      ) : history ? (
        <Timeline install={id} cams={cams} tick={tick} />
      ) : (
        <>
          <div className="tc-row">
            <select
              aria-label="Room"
              value={room}
              onChange={(e) => filter(e.target.value)}
            >
              <option value="">All rooms</option>
              <option value="*">Favorites</option>
              {rooms.map((r) => (
                <option key={r}>{r}</option>
              ))}
            </select>
            <button aria-pressed={large} onClick={() => size(!large)}>
              {large ? "Compact tiles" : "Large tiles"}
            </button>
          </div>
          {!cams.length && !error && (
            <p>Add a camera to see the first preview.</p>
          )}
          {groups.map((g) => {
            const list = cams
              .filter((c) =>
                room === "*"
                  ? favorites.includes(c.id)
                  : (c.room || "Unassigned") === g,
              )
              .sort(
                (a, b) =>
                  Number(favorites.includes(b.id)) -
                  Number(favorites.includes(a.id)),
              );
            return (
              <section className="tc-stack" key={g}>
                <h3>
                  {g} <small> · {list.length}</small>
                </h3>
                {!list.length && (
                  <p>Use the star beside a camera to add it here.</p>
                )}
                <div
                  style={{
                    display: "grid",
                    gap: 16,
                    gridTemplateColumns:
                      "repeat(auto-fill,minmax(min(100%," +
                      (large ? 470 : 305) +
                      "px),1fr))",
                  }}
                >
                  {list.map((c) => (
                    <article
                      key={c.id}
                      className={
                        "tc-box " + (alerts[c.id] && !c.paused ? "hot" : "")
                      }
                    >
                      <button
                        className="tc-thumb"
                        aria-label={"Open " + c.name}
                        onClick={() => select(c.id)}
                      >
                        {!cam && !adding ? (
                          <Feed camera={c} install={id} />
                        ) : (
                          <div
                            style={{
                              aspectRatio: "16/9",
                              background: "#101923",
                            }}
                          />
                        )}
                      </button>
                      <div className="tc-row" style={{ padding: 10 }}>
                        <strong>
                          {c.name}
                          <br />
                          <small>
                            {!c.paused && alerts[c.id]
                              ? alerts[c.id] + " detected"
                              : c.model}
                          </small>
                        </strong>
                        <button
                          aria-label={"Favorite " + c.name}
                          aria-pressed={favorites.includes(c.id)}
                          onClick={() => favorite(c.id)}
                        >
                          {favorites.includes(c.id) ? "★" : "☆"}
                        </button>
                        {c.online && !c.paused && (
                          <a
                            style={{ color: "inherit", padding: 6 }}
                            href={apiPath(id, "/snapshots/" + c.id + ".jpg")}
                            download={c.name + ".jpg"}
                            aria-label={"Save " + c.name + " snapshot"}
                          >
                            Snapshot
                          </a>
                        )}
                        <button onClick={() => select(c.id)}>View</button>
                      </div>
                    </article>
                  ))}
                </div>
              </section>
            );
          })}
        </>
      )}
      {adding && (
        <AddCameraModal
          installId={id}
          onClose={() => add(false)}
          onAdded={() => {
            add(false);
            refresh();
          }}
        />
      )}
      {cam && (
        <Modal wide title={cam.name} onClose={() => select(0)}>
          <Detail
            c={cam}
            id={id}
            tick={tick}
            onChange={(next) => {
              if (next)
                set((prev) => prev.map((x) => (x.id === next.id ? next : x)));
              refresh();
            }}
          />
        </Modal>
      )}
    </div>
  );
}
type EventRow = {
  id: number;
  camera_id: number;
  kind: string;
  occurred_at: string;
  snapshot_file_id?: number;
  capture_status: string;
};
function Timeline({
  install,
  cams,
  tick,
  fixed = false,
}: {
  install: number;
  cams: Camera[];
  tick: number;
  fixed?: boolean;
}) {
  const [kind, choose] = useState(""),
    [day, date] = useState(""),
    [camera, select] = useState(fixed ? cams[0].id : 0),
    [detail, view] = useState(0);
  const params = new URLSearchParams({
    camera_id: String(camera),
    kind,
    limit: "150",
  });
  if (day) {
    const from = new Date(day + "T00:00:00");
    params.set("since", from.toISOString().split(".")[0] + "Z");
    from.setDate(from.getDate() + 1);
    params.set("until", from.toISOString().split(".")[0] + "Z");
  }
  const { items, error, refresh, loading } = useList<EventRow>(
    install,
    "/motion-events?" + params,
    12000,
  );
  useEffect(() => {
    if (!tick) return;
    const t = setTimeout(refresh, 220);
    return () => clearTimeout(t);
  }, [tick, refresh]);
  const current = items.find((e) => e.id === detail);
  const name = (e: EventRow) =>
    cams.find((c) => c.id === e.camera_id)?.name || "Removed camera";
  const src = (e: EventRow) =>
    apiPath(install, "/event-images/" + e.id + ".jpg");
  return (
    <section>
      <h3>Motion history</h3>
      <div className="tc-row" style={{ margin: "12px 0" }}>
        {!fixed && (
          <select
            aria-label="Camera"
            value={camera}
            onChange={(e) => select(Number(e.target.value))}
          >
            <option value={0}>All cameras</option>
            {cams.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        )}
        <select
          aria-label="Event type"
          value={kind}
          onChange={(e) => choose(e.target.value)}
        >
          <option value="">All activity</option>
          <option value="person">Person</option>
          <option value="motion">Motion</option>
        </select>
        <input
          aria-label="Date"
          type="date"
          value={day}
          onChange={(e) => date(e.target.value)}
        />
        <button onClick={refresh}>Refresh</button>
      </div>
      {error ? (
        <div role="alert">{error}</div>
      ) : !items.length ? (
        <p>{loading ? "Loading…" : "No events in this period."}</p>
      ) : (
        <small>Showing the latest {items.length} matching events</small>
      )}
      <div style={{ overflow: "auto", maxHeight: fixed ? 340 : "65vh" }}>
        {items.map((e) => (
          <button key={e.id} className="tc-event" onClick={() => view(e.id)}>
            {e.snapshot_file_id && (
              <img loading="lazy" src={src(e)} alt="Event preview" />
            )}
            <div>
              {name(e)} · {e.kind}
              <br />
              <small>{new Date(e.occurred_at).toLocaleString()}</small>
              {!e.snapshot_file_id && e.capture_status && (
                <div>{e.capture_status}</div>
              )}
            </div>
          </button>
        ))}
      </div>
      {current && (
        <Modal
          wide
          title={name(current) + " · " + current.kind}
          onClose={() => view(0)}
        >
          <p>{new Date(current.occurred_at).toLocaleString()}</p>
          {current.snapshot_file_id ? (
            <a target="_blank" rel="noreferrer" href={src(current)}>
              <img
                alt="Open saved snapshot"
                style={{ width: "100%" }}
                src={src(current)}
              />
            </a>
          ) : (
            <p>{current.capture_status || "No image saved"}</p>
          )}
        </Modal>
      )}
    </section>
  );
}
function Detail({
  c,
  id,
  tick,
  onChange,
}: {
  c: Camera;
  id: number;
  tick: number;
  onChange: (next?: Camera) => void;
}) {
  const [busy, working] = useState(false),
    [error, fail] = useState(""),
    [notice, notify] = useState(""),
    [presets, list] = useState<{ id: string; name: string }[]>([]),
    [name, rename] = useState(""),
    [sensitivity, tune] = useState("");
  const caps = c.capabilities,
    base = "/cameras/" + c.id + "/";
  const control = (action: string, data = {}) =>
    request(id, base + "control", { action, ...data });
  async function run(fn: () => Promise<any>, message = "", stop = false) {
    if (!stop) working(true);
    fail("");
    notify("");
    try {
      await fn();
      notify(message);
    } catch (e: any) {
      fail(e.message);
    } finally {
      if (!stop) working(false);
    }
  }
  async function load() {
    list(await control("presets"));
  }
  function move(direction: string) {
    run(
      () => request(id, base + "ptz", { direction, duration_ms: 350 }),
      "",
      direction === "stop",
    );
  }
  const toggles = [
    ["privacy_lens", "privacy", "Privacy"],
    ["status_led", "led", "Status LED"],
    ["motion_detect", "motion", "Motion detection"],
    ["night_vision", "night", "Night vision"],
  ];
  return (
    <div className="tc-detail">
      <div className="tc-stack">
        <Feed camera={c} install={id} detail />
        <div className="tc-row">
          <strong>
            {c.model} · {c.ip}
          </strong>
          <button
            disabled={busy || c.paused}
            onClick={() =>
              run(async () => {
                const result = await request(id, base + "test", {});
                onChange(result);
                if (!result.online) throw Error("Camera offline");
              }, "Connected")
            }
          >
            Test connection
          </button>
        </div>
        {c.last_seen_at && (
          <p>Last contact {new Date(c.last_seen_at).toLocaleString()}</p>
        )}
        <PauseControls camera={c} installId={id} onChanged={onChange} />
        <Timeline fixed cams={[c]} install={id} tick={tick} />
      </div>
      <div className="tc-stack">
        <h3>Camera controls</h3>
        {error && <div role="alert">{error}</div>}
        {notice && <p role="status">{notice}</p>}
        {caps.ptz && (
          <>
            <div className="tc-pad">
              {["up", "left", "stop", "right", "down"].map((dir, i) => (
                <button
                  key={dir}
                  aria-label={dir}
                  disabled={dir !== "stop" && (busy || !c.online || c.paused)}
                  onClick={() => move(dir)}
                >
                  {["↑", "←", "Stop", "→", "↓"][i]}
                </button>
              ))}
            </div>
            <div className="tc-row">
              <strong>Positions</strong>
              <button
                disabled={busy || c.paused}
                onClick={() => run(load, "Loaded camera presets")}
              >
                Load presets
              </button>
            </div>
            {presets.map((p) => (
              <div key={p.id} className="tc-row">
                <button
                  disabled={busy || c.paused}
                  onClick={() =>
                    run(() => control("recall", { preset_id: p.id }))
                  }
                >
                  {p.name || p.id}
                </button>
                <button
                  disabled={busy || c.paused}
                  onClick={() => {
                    if (confirm("Delete this preset?"))
                      run(async () => {
                        await control("delete", { preset_id: p.id });
                        await load();
                      });
                  }}
                >
                  Delete
                </button>
              </div>
            ))}
            <div className="tc-row">
              <input
                style={{ flex: 1, minWidth: 100 }}
                aria-label="Preset name"
                placeholder="Position name"
                value={name}
                onChange={(e) => rename(e.target.value)}
              />
              <button
                disabled={!name.trim() || busy || c.paused}
                onClick={() =>
                  run(async () => {
                    await control("save", { name });
                    rename("");
                    await load();
                  }, "Position saved")
                }
              >
                Save
              </button>
            </div>
          </>
        )}
        <div>
          {toggles
            .filter(([cap]) => caps[cap])
            .map(([cap, action, label]) => (
              <div key={cap} className="tc-row tc-line">
                <strong>{label}</strong>
                {(action === "night"
                  ? ["auto", "on", "off"]
                  : ["on", "off"]
                ).map((mode) => (
                  <button
                    key={mode}
                    aria-label={label + " " + mode}
                    disabled={busy || !c.online}
                    onClick={() =>
                      run(
                        () =>
                          control(action, {
                            mode,
                            enabled: mode === "on",
                            sensitivity,
                          }),
                        label + " set to " + mode,
                      )
                    }
                  >
                    {mode}
                  </button>
                ))}
              </div>
            ))}
          {caps.motion_detect && (
            <label className="tc-row tc-line">
              Sensitivity when enabling motion
              <select
                value={sensitivity}
                onChange={(e) => tune(e.target.value)}
              >
                <option value="">Unchanged</option>
                <option>low</option>
                <option>medium</option>
                <option>high</option>
              </select>
            </label>
          )}
        </div>
        <p>
          Pause stops Apteva previews and events. Use Privacy to close the
          camera lens on supported models.
        </p>
      </div>
    </div>
  );
}
function AddCameraModal({
  installId,
  onClose,
  onAdded,
}: {
  installId: number;
  onClose: () => void;
  onAdded: () => void;
}) {
  const [name, setName] = useState("");
  const [ip, setIp] = useState("");
  const [room, setRoom] = useState("");
  const [user, setUser] = useState("");
  const [pass, setPass] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const submit = async () => {
    setBusy(true);
    setErr("");
    try {
      const r = await fetch(apiPath(installId, "/cameras"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name,
          ip,
          room,
          username: user,
          password: pass,
        }),
      });
      if (!r.ok) throw new Error(await r.text());
      onAdded();
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal title="Add camera" onClose={onClose}>
      <div className="space-y-3">
        <Field
          label="Name"
          value={name}
          onChange={setName}
          placeholder="Front porch"
        />
        <Field
          label="Room"
          value={room}
          onChange={setRoom}
          placeholder="Outside"
        />
        <Field
          label="IP address"
          value={ip}
          onChange={setIp}
          placeholder="192.168.1.42"
        />
        <Field
          label="Username"
          value={user}
          onChange={setUser}
          placeholder="Local camera username"
        />
        <Field
          label="Password"
          value={pass}
          onChange={setPass}
          type="password"
        />
        <p className="text-xs text-text-dim">
          Enable Third-Party Compatibility in Tapo. Enter the dedicated local
          camera credentials here. Never use your cloud password.
        </p>
        {err && <div className="text-sm text-error">{err}</div>}
        <div className="flex gap-2 justify-end pt-2">
          <button className="px-3 py-1 text-sm" onClick={onClose}>
            Cancel
          </button>
          <button
            className="bg-accent text-bg px-3 py-1 rounded text-sm disabled:opacity-50"
            onClick={submit}
            disabled={busy || !name || !ip || !user || !pass}
          >
            {busy ? "Probing…" : "Add"}
          </button>
        </div>
      </div>
    </Modal>
  );
}

function PauseControls({
  camera,
  installId,
  onChanged,
}: {
  camera: Camera;
  installId: number;
  onChanged: (camera?: Camera) => void;
}) {
  const [privacy, setPrivacy] = useState(false);
  const [disableMotion, setDisableMotion] = useState(false);
  const [privacyOff, setPrivacyOff] = useState(false);
  const [restoreMotion, setRestoreMotion] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const submit = async () => {
    setBusy(true);
    setErr("");
    try {
      const path = camera.paused ? "resume" : "pause";
      const body = camera.paused
        ? { privacy_off: privacyOff, restore_motion: restoreMotion }
        : { privacy, disable_motion: disableMotion };
      const r = await fetch(
        apiPath(installId, `/cameras/${camera.id}/${path}`),
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        },
      );
      if (!r.ok) throw new Error(await r.text());
      const out = await r.json();
      setErr(
        (out.warnings || []).length
          ? "Apteva updated. Device changes failed: " + out.warnings.join(" · ")
          : "",
      );
      onChanged(out.camera);
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="tc-box space-y-2" style={{ padding: 14 }}>
      <div className="tc-row">
        <div className="flex-1 text-xs text-text-dim">
          {camera.paused
            ? "Apteva is not fetching images or watching events."
            : "Pause Apteva image and event activity for this camera."}
        </div>
        <button
          className="bg-accent text-bg px-3 py-1 rounded text-sm disabled:opacity-50"
          onClick={submit}
          disabled={busy}
        >
          {busy ? "Saving..." : camera.paused ? "Resume" : "Pause"}
        </button>
      </div>
      {camera.paused ? (
        <div className="tc-row">
          <Check
            label="Turn privacy off"
            checked={privacyOff}
            onChange={setPrivacyOff}
          />
          <Check
            label="Restore motion detection"
            checked={restoreMotion}
            onChange={setRestoreMotion}
          />
        </div>
      ) : (
        <div className="tc-row">
          <Check
            label="Turn privacy on"
            checked={privacy}
            onChange={setPrivacy}
          />
          <Check
            label="Disable motion detection"
            checked={disableMotion}
            onChange={setDisableMotion}
          />
        </div>
      )}
      {err && <div role="alert">{err}</div>}
    </div>
  );
}

function Check({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="tc-row">
      <input
        type="checkbox"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>{label}</span>
    </label>
  );
}
function Field({
  label,
  value,
  onChange,
  placeholder,
  type = "text",
}: {
  label: string;
  value: string;
  onChange: (s: string) => void;
  placeholder?: string;
  type?: string;
}) {
  return (
    <label className="block">
      <div className="text-xs text-text-dim mb-1">{label}</div>
      <input
        className="w-full bg-bg-elev border border-border rounded px-2 py-1 text-sm"
        value={value}
        type={type}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value)}
      />
    </label>
  );
}
