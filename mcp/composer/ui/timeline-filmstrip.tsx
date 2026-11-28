// Filmstrip thumbnails for timeline clips, so a clip can be recognised by what
// is in it. A video is sampled once into a small fixed set of frames that
// every zoom level reuses; an image is simply repeated.
import { useEffect, useState } from "react";

const FRAME_COUNT = 16;
const FRAME_HEIGHT = 90;

type Strip = {
  frames: (string | undefined)[];
  duration: number;
  aspect: number;
  failed: boolean;
  listeners: Set<() => void>;
};

// One capture per file for the life of the page, shared by every clip and
// every re-render that uses the file.
const strips = new Map<string, Strip>();

function once(target: HTMLVideoElement, event: string, timeoutMs: number): Promise<void> {
  return new Promise((resolve, reject) => {
    const done = () => { cleanup(); resolve(); };
    const fail = () => { cleanup(); reject(new Error(`video ${event} failed`)); };
    const timer = setTimeout(fail, timeoutMs);
    const cleanup = () => {
      clearTimeout(timer);
      target.removeEventListener(event, done);
      target.removeEventListener("error", fail);
    };
    target.addEventListener(event, done, { once: true });
    target.addEventListener("error", fail, { once: true });
  });
}

async function capture(url: string, strip: Strip) {
  const notify = () => strip.listeners.forEach((listener) => listener());
  const video = document.createElement("video");
  try {
    video.muted = true;
    video.playsInline = true;
    video.preload = "auto";
    video.src = url;
    await once(video, "loadeddata", 30000);
    strip.duration = Number.isFinite(video.duration) ? video.duration : 0;
    strip.aspect = video.videoWidth > 0 && video.videoHeight > 0 ? video.videoWidth / video.videoHeight : 16 / 9;
    const canvas = document.createElement("canvas");
    canvas.height = FRAME_HEIGHT;
    canvas.width = Math.max(1, Math.round(FRAME_HEIGHT * strip.aspect));
    const context = canvas.getContext("2d");
    if (!context) throw new Error("no canvas");
    for (let index = 0; index <= FRAME_COUNT; index++) {
      // The first frame is taken just after the start and always through a
      // seek: drawing right after load can give an empty picture.
      const time = Math.min(Math.max(0, strip.duration - 0.05), Math.max(0.04, (index * strip.duration) / FRAME_COUNT));
      if (Math.abs(video.currentTime - time) > 0.001) {
        video.currentTime = time;
        await once(video, "seeked", 15000);
      }
      context.drawImage(video, 0, 0, canvas.width, canvas.height);
      // A file from another site cannot be read back from the canvas; that
      // throws here and the clip keeps its plain look.
      strip.frames[index] = canvas.toDataURL("image/jpeg", 0.6);
      notify();
    }
  } catch {
    strip.failed = true;
    notify();
  } finally {
    video.removeAttribute("src");
    video.load();
  }
}

function stripFor(url: string): Strip {
  let strip = strips.get(url);
  if (!strip) {
    strip = { frames: [], duration: 0, aspect: 16 / 9, failed: false, listeners: new Set() };
    strips.set(url, strip);
    void capture(url, strip);
  }
  return strip;
}

// Which captured frame shows a given moment of the source file.
export function frameIndexAt(time: number, duration: number, count = FRAME_COUNT): number {
  if (!(duration > 0)) return 0;
  return Math.max(0, Math.min(count, Math.round((time / duration) * count)));
}

// The captured frame closest to a moment of the file, for use as a stand-in
// picture while the real video is still loading or seeking. Falls back to the
// nearest frame captured so far.
export function useVideoPoster(url: string, time: number): string | undefined {
  const [, redraw] = useState(0);
  const strip = url ? stripFor(url) : null;
  useEffect(() => {
    if (!strip) return;
    const listener = () => redraw((value) => value + 1);
    strip.listeners.add(listener);
    return () => { strip.listeners.delete(listener); };
  }, [strip]);
  if (!strip || strip.failed) return undefined;
  const wanted = frameIndexAt(time, strip.duration);
  for (let offset = 0; offset <= FRAME_COUNT; offset++) {
    const frame = strip.frames[wanted - offset] || strip.frames[wanted + offset];
    if (frame) return frame;
  }
  return undefined;
}

export function Filmstrip({
  url,
  kind,
  width,
  height,
  pxPerSecond,
  sourceStart = 0,
  playbackRate = 1,
}: {
  url: string;
  kind: "video" | "image";
  width: number;
  height: number;
  pxPerSecond: number;
  sourceStart?: number;
  playbackRate?: number;
}) {
  const [, redraw] = useState(0);
  const strip = kind === "video" ? stripFor(url) : null;
  useEffect(() => {
    if (!strip) return;
    const listener = () => redraw((value) => value + 1);
    strip.listeners.add(listener);
    return () => { strip.listeners.delete(listener); };
  }, [strip]);
  if (strip?.failed) return null;
  const aspect = strip ? strip.aspect : 16 / 9;
  const tileWidth = Math.max(24, Math.round(height * aspect));
  const tiles = Math.min(60, Math.max(1, Math.ceil(width / tileWidth)));
  return (
    <div aria-hidden className="pointer-events-none" style={{ position: "absolute", inset: 0, display: "flex", overflow: "hidden" }}>
      {Array.from({ length: tiles }, (_, index) => {
        let image = kind === "image" ? url : undefined;
        if (strip) {
          // The moment of the source that sits under the middle of this tile.
          const seconds = sourceStart + (((index + 0.5) * tileWidth) / pxPerSecond) * playbackRate;
          image = strip.frames[frameIndexAt(seconds, strip.duration)];
        }
        return (
          <div
            key={index}
            style={{
              width: tileWidth,
              height: "100%",
              flexShrink: 0,
              backgroundImage: image ? `url("${image}")` : undefined,
              backgroundSize: "cover",
              backgroundPosition: "center",
              borderRight: "1px solid rgba(0, 0, 0, 0.35)",
            }}
          />
        );
      })}
    </div>
  );
}
