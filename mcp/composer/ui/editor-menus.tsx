// Header and toolbar menus for the Composer editor: one Add menu for every
// kind of clip, and one Settings menu for connections and where renders run.
import { useEffect, useRef, useState } from "react";
import {
  AudioLines,
  Bot,
  Film,
  FolderOpen,
  Image as ImageIcon,
  Layers3,
  Mic,
  Music2,
  Plus,
  Settings,
  Square,
  Type,
  VolumeX,
} from "lucide-react";
import type { Bindings } from "./ComposerPanel";

// A menu anchored under its button. It is positioned with fixed coordinates
// because the timeline and header both clip their overflow.
function Popover({
  open,
  anchor,
  width,
  onClose,
  children,
}: {
  open: boolean;
  anchor: React.RefObject<HTMLElement | null>;
  width: number;
  onClose: () => void;
  children: React.ReactNode;
}) {
  const [pos, setPos] = useState<{ top?: number; bottom?: number; left: number; maxHeight: number } | null>(null);
  useEffect(() => {
    if (!open) return;
    const place = () => {
      const rect = anchor.current?.getBoundingClientRect();
      if (!rect) return;
      const left = Math.max(8, Math.min(window.innerWidth - width - 8, rect.right - width));
      // Open towards whichever side of the button has more room.
      const below = window.innerHeight - rect.bottom;
      if (below >= rect.top) setPos({ top: rect.bottom + 6, left, maxHeight: below - 18 });
      else setPos({ bottom: window.innerHeight - rect.top + 6, left, maxHeight: rect.top - 18 });
    };
    place();
    const onKey = (event: KeyboardEvent) => { if (event.key === "Escape") onClose(); };
    window.addEventListener("resize", place);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("keydown", onKey);
    };
  }, [open, width]);
  if (!open || !pos) return null;
  return (
    <>
      <div style={{ position: "fixed", inset: 0, zIndex: 9990 }} onClick={onClose} />
      <div
        role="menu"
        className="bg-bg-card border border-border rounded shadow-xl"
        style={{ position: "fixed", top: pos.top, bottom: pos.bottom, left: pos.left, width, zIndex: 9991, maxHeight: pos.maxHeight, overflowY: "auto" }}
      >
        {children}
      </div>
    </>
  );
}

function MenuLabel({ children }: { children: React.ReactNode }) {
  return <div className="px-3 pt-3 pb-1 uppercase tracking-wide text-text-dim" style={{ fontSize: 10 }}>{children}</div>;
}

function MenuItem({ icon, label, hint, onClick }: { icon: React.ReactNode; label: string; hint: string; onClick: () => void }) {
  return (
    <button type="button" role="menuitem" onClick={onClick} className="w-full text-left px-3 py-2 flex items-center gap-3 hover:bg-bg-input">
      <span className="text-accent shrink-0">{icon}</span>
      <span className="min-w-0">
        <span className="block text-sm text-text">{label}</span>
        <span className="block text-text-dim truncate" style={{ fontSize: 11 }}>{hint}</span>
      </span>
    </button>
  );
}

export function AddMenu({
  onAIVisual,
  onVoice,
  onSoundEffect,
  onMusic,
  onText,
  onStorage,
  onEmptyClip,
  onOverlay,
  onSilence,
}: {
  onAIVisual: (kind: "image" | "video" | "avatar") => void;
  onVoice: () => void;
  onSoundEffect: () => void;
  onMusic: () => void;
  onText: () => void;
  onStorage: () => void;
  onEmptyClip: () => void;
  onOverlay: () => void;
  onSilence: () => void;
}) {
  const [open, setOpen] = useState(false);
  const anchor = useRef<HTMLButtonElement | null>(null);
  const pick = (fn: () => void) => () => { setOpen(false); fn(); };
  return (
    <>
      <button
        ref={anchor}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
        className="h-8 px-3 inline-flex items-center gap-1.5 text-sm bg-accent text-bg rounded font-semibold"
      >
        <Plus size={15} />Add
      </button>
      <Popover open={open} anchor={anchor} width={280} onClose={() => setOpen(false)}>
        <MenuLabel>Generate with AI</MenuLabel>
        <MenuItem icon={<Film size={16} />} label="Video" hint="A shot from a prompt" onClick={pick(() => onAIVisual("video"))} />
        <MenuItem icon={<ImageIcon size={16} />} label="Image" hint="A still from a prompt" onClick={pick(() => onAIVisual("image"))} />
        <MenuItem icon={<Bot size={16} />} label="Avatar" hint="A presenter speaking your script" onClick={pick(() => onAIVisual("avatar"))} />
        <MenuItem icon={<Mic size={16} />} label="Voice-over" hint="Speech from a script" onClick={pick(onVoice)} />
        <MenuItem icon={<Music2 size={16} />} label="Music" hint="A soundtrack under the whole timeline" onClick={pick(onMusic)} />
        <MenuItem icon={<AudioLines size={16} />} label="Sound effect" hint="A short sound from a prompt" onClick={pick(onSoundEffect)} />
        <MenuLabel>Add</MenuLabel>
        <MenuItem icon={<Type size={16} />} label="Text" hint="A title or caption at the playhead" onClick={pick(onText)} />
        <MenuItem icon={<FolderOpen size={16} />} label="From storage" hint="A video or image you already have" onClick={pick(onStorage)} />
        <MenuItem icon={<Layers3 size={16} />} label="Overlay layer" hint="A picture-in-picture track on top" onClick={pick(onOverlay)} />
        <MenuItem icon={<Square size={16} />} label="Empty clip" hint="A slot to fill in later" onClick={pick(onEmptyClip)} />
        <MenuItem icon={<VolumeX size={16} />} label="Silence" hint="A pause on the audio track" onClick={pick(onSilence)} />
        <div style={{ height: 6 }} />
      </Popover>
    </>
  );
}

function StatusRow({ label, ok, detail }: { label: string; ok: boolean; detail: string }) {
  return (
    <div className="flex items-center gap-2 text-sm">
      <span style={{ width: 8, height: 8, borderRadius: 4, flexShrink: 0 }} className={ok ? "bg-accent" : "bg-border"} />
      <span className="text-text flex-1">{label}</span>
      <span className="text-text-dim text-xs truncate" style={{ maxWidth: 150 }} title={detail}>{detail}</span>
    </div>
  );
}

export function SettingsMenu({
  bindings,
  installId,
  onChanged,
  setStatus,
  executor,
  onExecutor,
}: {
  bindings: Bindings | null;
  installId: number;
  onChanged: () => void;
  setStatus: (message: string) => void;
  executor: "auto" | "local" | "component";
  onExecutor: (value: "auto" | "local" | "component") => void;
}) {
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const anchor = useRef<HTMLButtonElement | null>(null);
  const renderer = bindings?.renderer;
  const mode = renderer?.execution_mode ?? "local";
  const needsAttention = !!bindings && (!bindings.storage_bound || !bindings.mediastudio_bound || (mode === "component" && !renderer?.deployed));
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full disabled:opacity-50";
  // The renderer is a private component placed by Server; this only selects
  // where renders run. Deployment happens through the Components API.
  const saveMode = async (next: string) => {
    if (!installId) {
      setStatus("Cannot save render execution: install id missing.");
      return;
    }
    setSaving(true);
    try {
      const res = await fetch(`/api/apps/installs/${installId}/config`, {
        method: "PUT",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ config: { execution_mode: next } }),
      });
      const text = await res.text();
      if (!res.ok) throw new Error(`${res.status}: ${text.slice(0, 300)}`);
      setStatus(next === "component" ? "Composer renders now run on the renderer component." : "Composer renders set to local ffmpeg.");
      onChanged();
    } catch (e) {
      setStatus("Render execution save failed: " + (e as Error).message);
    } finally {
      setSaving(false);
    }
  };
  return (
    <>
      <button
        ref={anchor}
        type="button"
        title="Connections and rendering"
        aria-label="Connections and rendering"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
        className={`w-8 h-8 shrink-0 inline-flex items-center justify-center border rounded ${open ? "border-accent text-accent" : "border-border text-text-muted hover:text-text hover:bg-bg-input"}`}
        style={{ position: "relative" }}
      >
        <Settings size={16} />
        {needsAttention && <span className="bg-red" style={{ position: "absolute", top: 4, right: 4, width: 6, height: 6, borderRadius: 3 }} />}
      </button>
      <Popover open={open} anchor={anchor} width={300} onClose={() => setOpen(false)}>
        <MenuLabel>Connections</MenuLabel>
        <div className="px-3 py-1 space-y-2">
          <StatusRow label="Storage" ok={!!bindings?.storage_bound} detail={bindings?.storage_bound ? "Connected" : "Not connected"} />
          <StatusRow label="Media Studio" ok={!!bindings?.mediastudio_bound} detail={bindings?.mediastudio_bound ? "Connected" : "Needed for AI clips"} />
          <StatusRow
            label="Renderer"
            ok={!!renderer?.deployed}
            detail={renderer?.deployed
              ? `Deployed${renderer.platform ? ` (${renderer.platform})` : ""}${renderer.browser?.error ? `. Browser: ${renderer.browser.error}` : ""}`
              : renderer?.error || "Not deployed"}
          />
        </div>
        <MenuLabel>Rendering</MenuLabel>
        <div className="px-3 pt-1 pb-3 space-y-2">
          <label className="block">
            <span className="text-text-muted text-xs block mb-1">Renders run on</span>
            <select value={mode} onChange={(e) => saveMode(e.target.value)} disabled={saving || !bindings} className={field}>
              <option value="local">This server (local FFmpeg)</option>
              <option value="component">The renderer component</option>
            </select>
          </label>
          <label className="block">
            <span className="text-text-muted text-xs block mb-1">For renders started here</span>
            <select value={executor} onChange={(e) => onExecutor(e.target.value as "auto" | "local" | "component")} className={field}>
              <option value="auto">Use the setting above</option>
              <option value="local">Force this server</option>
              <option value="component">Force the renderer</option>
            </select>
          </label>
        </div>
      </Popover>
    </>
  );
}
