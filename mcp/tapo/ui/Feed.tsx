import { useEffect, useRef, useState } from "react";
export type Camera = {
  id: number;
  name: string;
  room: string;
  model: string;
  ip: string;
  online: boolean;
  paused: boolean;
  last_seen_at?: string;
  capabilities: Record<string, boolean>;
};
export function api(id: number, path: string) {
  return (
    "/api/apps/tapo" +
    path +
    (id ? (path.includes("?") ? "&" : "?") + "install_id=" + id : "")
  );
}
export async function request(
  id: number,
  path: string,
  body?: object,
  signal?: AbortSignal,
) {
  const r = await fetch(api(id, path), {
    signal,
    cache: "no-store",
    ...(body
      ? {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }
      : {}),
  });
  if (!r.ok) throw Error((await r.text()).slice(0, 250) || "Request failed");
  return r.status === 204 ? null : r.json();
}
export function useVisible() {
  const [active, set] = useState(!document.hidden);
  useEffect(() => {
    const change = () => set(!document.hidden);
    document.addEventListener("visibilitychange", change);
    return () => document.removeEventListener("visibilitychange", change);
  }, []);
  return active;
}
function download(blob: Blob, name: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 30000);
}
export function Feed({
  camera: c,
  install,
  detail = false,
}: {
  camera: Camera;
  install: number;
  detail?: boolean;
}) {
  const ref = useRef<HTMLCanvasElement>(null),
    box = useRef<HTMLDivElement>(null),
    rec = useRef<MediaRecorder | null>(null);
  const [mediaError, mediaFail] = useState("");
  const [visible, setVisible] = useState(false),
    [quality, setQuality] = useState(detail ? "hd" : "sd"),
    [status, setStatus] = useState("Connecting"),
    [last, setLast] = useState(""),
    [recording, setRecording] = useState(false),
    [error, setError] = useState(""),
    [latency, setLatency] = useState(0);
  const active = useVisible();
  const live = active && visible && !c.paused && c.online;
  useEffect(() => {
    if (!window.IntersectionObserver) {
      setVisible(true);
      return;
    }
    const io = new IntersectionObserver(([e]) => setVisible(e.isIntersecting));
    io.observe(box.current!);
    return () => io.disconnect();
  }, []);
  function stop() {
    if (rec.current?.state === "recording") rec.current.stop();
  }
  useEffect(() => {
    const canvas = ref.current!;
    const ctx = canvas.getContext("2d")!;
    setLast("");
    setStatus("Connecting");
    setError("");
    if (!live) return;
    const abort = new AbortController();
    let timer = 0,
      stale = 0,
      failures = 0,
      previous = "";
    async function load() {
      const start = performance.now();
      const timeout = window.setTimeout(() => controller.abort(), 12500);
      const controller = new AbortController();
      const cancel = () => controller.abort();
      abort.signal.addEventListener("abort", cancel);
      try {
        const r = await fetch(
          api(install, "/snapshots/" + c.id + ".jpg?quality=" + quality),
          { cache: "no-store", signal: controller.signal },
        );
        if (!r.ok)
          throw Error(
            r.status === 409
              ? "Camera paused or unavailable"
              : "Check RTSP credentials and FFmpeg",
          );
        const stamp = r.headers.get("X-Frame-Time") || new Date().toISOString();
        if (stamp === previous) {
          await r.body?.cancel();
          return;
        }
        const image = await createImageBitmap(await r.blob());
        try {
          if (abort.signal.aborted) return;
          if (canvas.width !== image.width || canvas.height !== image.height) {
            canvas.width = image.width;
            canvas.height = image.height;
          }
          ctx.drawImage(image, 0, 0);
        } finally {
          image.close();
        }
        previous = stamp;
        failures = 0;
        setLast(new Date(stamp).toLocaleTimeString());
        setLatency(Math.round(performance.now() - start));
        setError("");
        setStatus(detail ? "Live" : "Preview");
        clearTimeout(stale);
        stale = window.setTimeout(
          () => {
            setStatus("Stale");
            stop();
          },
          detail ? 3000 : 10000,
        );
      } catch (e: any) {
        if (!abort.signal.aborted) {
          stop();
          setStatus(previous ? "Stale" : "Reconnecting");
          setError(e.message);
          failures++;
        }
      } finally {
        clearTimeout(timeout);
        abort.signal.removeEventListener("abort", cancel);
        if (!abort.signal.aborted)
          timer = window.setTimeout(
            load,
            failures
              ? Math.min(30000, 1000 * 2 ** failures)
              : detail
                ? Math.max(30, 170 - (performance.now() - start))
                : 5000,
          );
      }
    }
    load();
    return () => {
      abort.abort();
      clearTimeout(stale);
      clearTimeout(timer);
      stop();
      ctx.clearRect(0, 0, canvas.width, canvas.height);
    };
  }, [live, c.id, quality, install, detail]);
  function record() {
    mediaFail("");
    if (recording) {
      stop();
      return;
    }
    let stream: MediaStream | undefined;
    try {
      stream = ref.current!.captureStream(6);
      const r = new MediaRecorder(stream, { videoBitsPerSecond: 2500000 });
      const parts: Blob[] = [];
      r.ondataavailable = (e) => {
        if (e.data.size) parts.push(e.data);
      };
      r.onerror = () => mediaFail("Recording interrupted");
      r.onstop = () => {
        clearTimeout(limit);
        stream!.getTracks().forEach((t) => t.stop());
        setRecording(false);
        rec.current = null;
        if (parts.length)
          download(
            new Blob(parts, { type: r.mimeType }),
            c.name +
              "-" +
              Date.now() +
              (r.mimeType.includes("mp4") ? ".mp4" : ".webm"),
          );
      };
      rec.current = r;
      r.start(1000);
      setRecording(true);
      const limit = setTimeout(() => {
        if (r.state === "recording") r.stop();
      }, 300000);
    } catch {
      stream?.getTracks().forEach((t) => t.stop());
      mediaFail("Recording unavailable in this browser");
    }
  }
  const label = c.paused
    ? "Paused"
    : !c.online
      ? "Offline"
      : !live
        ? "Idle"
        : status;
  return (
    <div
      ref={box}
      className="tc-feed"
      style={{ background: "#0b131b", color: "white", position: "relative" }}
    >
      <div
        style={{
          position: "relative",
          aspectRatio: "16/9",
          display: "grid",
          placeItems: "center",
        }}
      >
        <canvas
          aria-label={c.name + " camera"}
          ref={ref}
          style={{
            width: "100%",
            height: "100%",
            objectFit: "contain",
            position: "absolute",
            opacity: label === "Stale" ? 0.35 : 1,
          }}
        />
        {(!last || !live || label === "Stale") && (
          <span style={{ position: "relative" }}>
            {label === "Stale" ? "Stale · Reconnecting" : label}
          </span>
        )}
        {last && live && (
          <div
            style={{
              position: "absolute",
              bottom: 10,
              left: 10,
              background: "#040b13ca",
              padding: "4px 8px",
              borderRadius: 6,
              fontSize: 12,
            }}
          >
            <span style={{ color: label === "Stale" ? "#ffc581" : "#68e6b7" }}>
              ●
            </span>{" "}
            {label} · {last}
            {detail ? " · " + latency + " ms" : ""}
          </div>
        )}
        {recording && (
          <strong
            style={{
              position: "absolute",
              top: 10,
              left: 10,
              background: "#b91c1c",
              padding: 6,
            }}
          >
            ● Recording
          </strong>
        )}
      </div>
      {detail && (
        <div className="tc-row" style={{ padding: 10 }}>
          <select
            aria-label="Quality"
            value={quality}
            disabled={recording}
            onChange={(e) => setQuality(e.target.value)}
          >
            <option value="hd">HD</option>
            <option value="sd">SD</option>
          </select>
          <button
            disabled={label !== "Live"}
            onClick={() =>
              ref.current?.toBlob(
                (b) => b && download(b, c.name + "-" + Date.now() + ".jpg"),
                "image/jpeg",
                0.92,
              )
            }
          >
            Snapshot
          </button>
          <button
            disabled={!recording && label !== "Live"}
            title="Download up to 5 minutes of silent video"
            onClick={record}
          >
            {recording ? "Stop & save" : "Record"}
          </button>
          <button
            onClick={async () => {
              try {
                if (document.fullscreenElement) await document.exitFullscreen();
                else await box.current!.requestFullscreen();
              } catch {
                mediaFail("Fullscreen unavailable in this browser");
              }
            }}
          >
            Fullscreen
          </button>
        </div>
      )}
      {(error || mediaError) && (
        <div
          role="status"
          style={{ fontSize: 12, padding: 8, color: "#ffcb93" }}
        >
          {mediaError || error}
        </div>
      )}
    </div>
  );
}
