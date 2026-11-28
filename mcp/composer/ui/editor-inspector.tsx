// The inspector is the one place a composition is edited. With nothing
// selected it shows the composition's settings; with a clip selected it shows
// that clip. Everyday controls are visible; everything else sits in collapsed
// sections so a new AI clip is a prompt and a Generate button.
import { useEffect, useState } from "react";
import { ChevronDown, ChevronLeft, ChevronRight, Plus, Sparkles, Trash2, X } from "lucide-react";
import {
  API,
  TEXT_ANIMATIONS,
  aiSourceImages,
  defaultAI,
  defaultDurationMode,
  estimateForAI,
  fitsGenerated,
  withDurationEstimate,
  withProject,
} from "./ComposerPanel";
import type {
  AIAsset,
  Aspect,
  AudioClipDraft,
  ClipDraft,
  DraftState,
  DurationMode,
  MediaKind,
  TextAnimationPreset,
  TextClipDraft,
} from "./ComposerPanel";
import { platformMediaURL } from "./composer-preview";
import {
  AudioProcessingEditor,
  Field,
  MarkerEditor,
  SourceFramingEditor,
  TimingEditor,
  VisualLayoutEditor,
} from "./editor-advanced";

const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full";
const colorField = "w-full h-9 bg-bg-input border border-border rounded";
const quietButton = "text-xs px-2 py-1.5 border border-border rounded hover:bg-bg-input";

const KIND_LABEL: Record<MediaKind, string> = {
  video: "Video",
  image: "Image",
  avatar: "Avatar",
  audio_tts: "Voice",
  music: "Music",
  audio_sfx: "Sound effect",
};

// Inputs that decide what gets generated. Changing one throws away the
// previous result so the clip is generated again.
const GENERATION_INPUTS = new Set([
  "media_kind", "prompt", "model", "size", "duration", "aspect", "voice", "avatar",
  "source_image", "source_images", "options", "cache_policy",
]);

export function patchAIInput(ai: AIAsset, patch: Partial<AIAsset>): AIAsset {
  const reset = patch.status === undefined && Object.keys(patch).some((key) => GENERATION_INPUTS.has(key));
  const next: AIAsset = { ...ai, ...patch, status: reset ? "draft" : patch.status || ai.status || "draft" };
  if (reset) {
    next.cache_key = undefined;
    next.input_fingerprint = undefined;
    next.continuity_fingerprint = undefined;
    next.storage_id = undefined;
    next.generation_id = undefined;
    next.provider_request_id = undefined;
    next.job_id = undefined;
    next.actual_duration_seconds = undefined;
    next.audio_analysis = undefined;
    next.peak_db = undefined;
    next.rms_db = undefined;
    next.error = "";
  }
  return withDurationEstimate(next);
}

function Section({ title, children, defaultOpen = false }: { title: string; children: React.ReactNode; defaultOpen?: boolean }) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <div className="border-t border-border">
      <button type="button" aria-expanded={open} onClick={() => setOpen((value) => !value)} className="w-full py-2.5 flex items-center gap-2 text-left text-text-muted hover:text-text">
        {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
        <span className="text-xs uppercase tracking-wide">{title}</span>
      </button>
      {open && <div className="pb-3 space-y-2">{children}</div>}
    </div>
  );
}

function Segmented<T extends string>({ options, value, onChange }: { options: { value: T; label: string }[]; value: T; onChange: (value: T) => void }) {
  return (
    <div className="flex border border-border rounded overflow-hidden">
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
          className={`flex-1 px-2 py-1.5 text-xs ${option.value === value ? "bg-accent text-bg font-semibold" : "text-text-muted hover:bg-bg-input"}`}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

function RefThumb({ projectId, src, onRemove }: { projectId: string; src: string; onRemove: () => void }) {
  const [url, setUrl] = useState(/^https?:/.test(src) ? src : "");
  useEffect(() => {
    if (/^https?:/.test(src)) { setUrl(src); return; }
    let cancelled = false;
    fetch(withProject(`${API}/assets/resolve?src=${encodeURIComponent(src)}`, projectId), { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : null))
      .then((asset) => { if (!cancelled && asset?.url) setUrl(platformMediaURL(asset.url, window.location.origin)); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [src, projectId]);
  return (
    <div className="border border-border rounded bg-bg-input overflow-hidden" style={{ position: "relative", width: 56, height: 56 }} title={src}>
      {url && <img src={url} alt="" style={{ width: "100%", height: "100%", objectFit: "cover" }} />}
      <button
        type="button"
        aria-label={`Remove reference ${src}`}
        onClick={onRemove}
        className="bg-bg text-text-muted hover:text-text border border-border rounded"
        style={{ position: "absolute", top: 2, right: 2, width: 18, height: 18, display: "flex", alignItems: "center", justifyContent: "center" }}
      >
        <X size={11} />
      </button>
    </div>
  );
}

function AIForm({
  projectId,
  ai,
  kinds,
  busy,
  showDuration,
  onChange,
  onGenerate,
  onPickReference,
}: {
  projectId: string;
  ai: AIAsset;
  kinds: MediaKind[];
  busy: boolean;
  showDuration: boolean;
  onChange: (ai: AIAsset) => void;
  onGenerate: () => void;
  onPickReference?: () => void;
}) {
  const kind = ai.media_kind;
  const update = (patch: Partial<AIAsset>) => onChange(patchAIInput(ai, patch));
  const speaks = kind === "audio_tts" || kind === "avatar";
  const visual = kind === "image" || kind === "video" || kind === "avatar";
  const [voices, setVoices] = useState<{ id: string; name?: string; language?: string }[]>([]);
  const [avatars, setAvatars] = useState<{ id: string; name?: string }[]>([]);

  useEffect(() => {
    let cancelled = false;
    const load = (path: string, key: string, set: (rows: any[]) => void) => {
      fetch(withProject(path, projectId), { credentials: "same-origin" })
        .then((r) => (r.ok ? r.json() : null))
        .then((data) => { if (!cancelled) set(Array.isArray(data?.[key]) ? data[key] : []); })
        .catch(() => { if (!cancelled) set([]); });
    };
    if (speaks) load(`/api/apps/media-studio/voices?kind=${encodeURIComponent(kind)}`, "voices", setVoices);
    else setVoices([]);
    if (kind === "avatar") load(`/api/apps/media-studio/avatars`, "avatars", setAvatars);
    else setAvatars([]);
    return () => { cancelled = true; };
  }, [kind, projectId]);

  const refs = aiSourceImages(ai);
  const setRefs = (next: string[]) => update({ source_images: next.length ? next : undefined, source_image: next[0] || undefined });
  const ready = ai.status === "ready" && !!ai.storage_id;
  const generating = busy || ai.status === "generating";
  const estimate = estimateForAI(ai);
  return (
    <div className="space-y-3">
      {kinds.length > 1 && (
        <Segmented
          options={kinds.map((value) => ({ value, label: value === "audio_sfx" ? "Effect" : KIND_LABEL[value] }))}
          value={kind}
          onChange={(next) => update({
            media_kind: next,
            size: next === "image" ? ai.size || "1024x1024" : undefined,
            duration: next === "image" ? undefined : ai.duration || (next === "music" ? 30 : 5),
            estimated_duration_seconds: undefined,
            actual_duration_seconds: undefined,
          })}
        />
      )}
      <Field label={speaks ? "Script" : "Prompt"}>
        <textarea
          value={ai.prompt}
          onChange={(e) => update({ prompt: e.target.value, estimated_duration_seconds: undefined, actual_duration_seconds: undefined })}
          className={`${field} resize-y`}
          rows={4}
          placeholder={speaks ? "What should be said" : kind === "music" ? "Minimal upbeat electronic background music" : kind === "audio_sfx" ? "A door slamming in an empty hall" : "Describe what should be on screen"}
        />
      </Field>
      {speaks && estimate > 0 && <div className="text-xs text-text-dim">About {estimate.toFixed(0)} seconds when spoken.</div>}
      {speaks && (
        <Field label="Voice">
          {voices.length > 0 ? (
            <select value={ai.voice || ""} onChange={(e) => update({ voice: e.target.value || undefined })} className={field}>
              <option value="">Automatic</option>
              {voices.map((v) => <option key={v.id} value={v.id}>{v.name || v.id}{v.language ? ` - ${v.language}` : ""}</option>)}
            </select>
          ) : (
            <input value={ai.voice || ""} onChange={(e) => update({ voice: e.target.value || undefined })} placeholder="Automatic" className={field} />
          )}
        </Field>
      )}
      {kind === "avatar" && (
        <Field label="Presenter">
          {avatars.length > 0 ? (
            <select value={ai.avatar || ""} onChange={(e) => update({ avatar: e.target.value || undefined })} className={field}>
              <option value="">Choose a presenter</option>
              {avatars.map((a) => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}
            </select>
          ) : (
            <input value={ai.avatar || ""} onChange={(e) => update({ avatar: e.target.value || undefined })} placeholder="Avatar id" className={field} />
          )}
        </Field>
      )}
      {showDuration && !speaks && kind !== "image" && (
        <Field label="Length (seconds)">
          <input type="number" min={1} step={1} value={ai.duration || ""} onChange={(e) => update({ duration: Number(e.target.value) || undefined, estimated_duration_seconds: Number(e.target.value) || undefined })} className={field} />
        </Field>
      )}
      {visual && onPickReference && (
        <div>
          <span className="text-text-muted text-xs block mb-1">Reference images (optional)</span>
          <div className="flex flex-wrap gap-2">
            {refs.map((src) => <RefThumb key={src} projectId={projectId} src={src} onRemove={() => setRefs(refs.filter((item) => item !== src))} />)}
            <button type="button" onClick={onPickReference} aria-label="Add a reference image" title="Add a reference image" className="border border-dashed border-border rounded text-text-muted hover:text-text hover:bg-bg-input" style={{ width: 56, height: 56, display: "flex", alignItems: "center", justifyContent: "center" }}>
              <Plus size={18} />
            </button>
          </div>
        </div>
      )}
      <button
        type="button"
        onClick={onGenerate}
        disabled={generating || ready || !ai.prompt.trim()}
        className="w-full h-9 text-sm bg-accent text-bg rounded font-semibold inline-flex items-center justify-center gap-2 disabled:opacity-50"
      >
        <Sparkles size={15} />{generating ? "Generating..." : ready ? "Generated" : "Generate"}
      </button>
      {ai.error ? (
        <div className="text-xs text-red whitespace-pre-wrap">{ai.error}</div>
      ) : (
        <div className="text-xs text-text-dim">
          {ai.status === "generating" && ai.job_id
            ? `Media Studio job #${ai.job_id} is running. This updates by itself when it finishes.`
            : ready
              ? `Saved as storage:${ai.storage_id}${ai.actual_duration_seconds ? `, ${ai.actual_duration_seconds.toFixed(1)}s` : ""}. Change the ${speaks ? "script" : "prompt"} to generate a new version.`
              : "You can also leave this: drafts are generated when you render."}
        </div>
      )}
    </div>
  );
}

function AIOptions({ projectId, ai, onChange, onRemove }: { projectId: string; ai: AIAsset; onChange: (ai: AIAsset) => void; onRemove: () => void }) {
  const kind = ai.media_kind;
  const visual = kind === "image" || kind === "video" || kind === "avatar";
  const update = (patch: Partial<AIAsset>) => onChange(patchAIInput(ai, patch));
  const refs = aiSourceImages(ai);
  const setRefs = (next: string[]) => update({ source_images: next.length ? next : undefined, source_image: next[0] || undefined });
  const [models, setModels] = useState<{ id: string; name?: string }[]>([]);
  useEffect(() => {
    let cancelled = false;
    fetch(withProject(`/api/apps/media-studio/models?kind=${encodeURIComponent(kind)}`, projectId), { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : null))
      .then((data) => { if (!cancelled) setModels(Array.isArray(data?.models) ? data.models : []); })
      .catch(() => { if (!cancelled) setModels([]); });
    return () => { cancelled = true; };
  }, [kind, projectId]);
  return (
    <Section title="AI options">
        <Field label="Model">
          {models.length > 0 ? (
            <select value={ai.model || ""} onChange={(e) => update({ model: e.target.value || undefined })} className={field}>
              <option value="">Automatic</option>
              {models.map((m) => <option key={m.id} value={m.id}>{m.name || m.id}</option>)}
            </select>
          ) : (
            <input value={ai.model || ""} onChange={(e) => update({ model: e.target.value || undefined })} placeholder="Automatic" className={field} />
          )}
        </Field>
        {(kind === "video" || kind === "avatar") && (
          <Field label="Aspect">
            <input value={ai.aspect || ""} onChange={(e) => update({ aspect: e.target.value || undefined })} placeholder="16:9" className={field} />
          </Field>
        )}
        {kind === "image" && (
          <Field label="Size">
            <input value={ai.size || ""} onChange={(e) => update({ size: e.target.value || undefined })} placeholder="1024x1024" className={field} />
          </Field>
        )}
        {visual && (
          <Field label="Reference images by id or URL">
            <textarea
              value={refs.join("\n")}
              onChange={(e) => setRefs(e.target.value.split(/\r?\n|,/).map((ref) => ref.trim()).filter(Boolean))}
              placeholder={"storage:1\nhttps://..."}
              className={`${field} resize-y`}
              rows={2}
            />
          </Field>
        )}
        <label className="flex items-center gap-2 text-xs text-text-muted">
          <input type="checkbox" checked={ai.cache_policy === "refresh"} onChange={(e) => update({ cache_policy: e.target.checked ? "refresh" : "reuse" })} />
          Always generate a fresh take, even for an unchanged prompt
        </label>
        <button type="button" onClick={onRemove} className={quietButton}>Use a file instead of AI</button>
    </Section>
  );
}

function SourceField({ value, placeholder, onChange, onBrowse }: { value: string; placeholder: string; onChange: (value: string) => void; onBrowse: () => void }) {
  return (
    <Field label="Source">
      <div className="flex gap-2">
        <input value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} className={field} />
        <button type="button" onClick={onBrowse} className={quietButton}>Browse</button>
      </div>
    </Field>
  );
}

function StartLength({
  start,
  length,
  lengthLocked,
  onStart,
  onLength,
}: {
  start: number;
  length: number;
  lengthLocked?: boolean;
  onStart: (value: number) => void;
  onLength: (value: number) => void;
}) {
  return (
    <div className="grid grid-cols-2 gap-2">
      <Field label="Starts at (s)">
        <input type="number" min={0} step={0.1} value={start} onChange={(e) => onStart(Math.max(0, Number(e.target.value)))} className={field} />
      </Field>
      <Field label="Length (s)">
        <input type="number" title={lengthLocked ? "The length follows the generated voice" : undefined} min={0.1} step={0.1} value={Number(length.toFixed(2))} disabled={lengthLocked} onChange={(e) => onLength(Math.max(0.1, Number(e.target.value)))} className={`${field} disabled:opacity-60`} />
      </Field>
    </div>
  );
}

function DurationModeField({ value, onChange }: { value: DurationMode; onChange: (value: DurationMode) => void }) {
  return (
    <Field label="When the generated length differs">
      <select value={value} onChange={(e) => onChange(e.target.value as DurationMode)} className={field}>
        <option value="fixed_trim_pad">Keep this length (trim or pad)</option>
        <option value="fit_generated_reflow">Use the generated length and shift later clips</option>
        <option value="fit_generated_keep_start">Use the generated length, keep the start</option>
        <option value="fit_generated">Use the generated length</option>
      </select>
    </Field>
  );
}

function PaneHeader({ title, subtitle, onBack, onDelete, deleteLabel }: { title: string; subtitle: string; onBack: () => void; onDelete?: () => void; deleteLabel?: string }) {
  return (
    <div className="flex items-center gap-2">
      <button type="button" onClick={onBack} title="Back to composition settings" aria-label="Back to composition settings" className="w-7 h-7 shrink-0 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-text hover:bg-bg-input">
        <ChevronLeft size={15} />
      </button>
      <div className="min-w-0 flex-1">
        <div className="text-sm font-semibold text-text truncate">{title}</div>
        <div className="text-xs text-text-dim truncate">{subtitle}</div>
      </div>
      {onDelete && (
        <button type="button" onClick={onDelete} title={deleteLabel} aria-label={deleteLabel} className="w-7 h-7 shrink-0 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-red hover:bg-bg-input">
          <Trash2 size={14} />
        </button>
      )}
    </div>
  );
}

function VisualClipPane({
  projectId,
  clip,
  aspect,
  busy,
  onBack,
  onClip,
  onDelete,
  onMove,
  onBrowse,
  onPickReference,
  onGenerate,
}: {
  projectId: string;
  clip: ClipDraft;
  aspect: Aspect;
  busy: boolean;
  onBack: () => void;
  onClip: (patch: Partial<ClipDraft>) => void;
  onDelete: () => void;
  onMove: (dir: -1 | 1) => void;
  onBrowse: () => void;
  onPickReference: () => void;
  onGenerate: () => void;
}) {
  const ai = clip.ai;
  const mode = clip.duration_mode || defaultDurationMode(ai?.media_kind);
  const startAI = (kind: "image" | "video" | "avatar") => onClip({
    asset: { ...clip.asset, type: kind === "image" ? "image" : "video" },
    duration_mode: defaultDurationMode(kind),
    ai: defaultAI(kind, aspect),
  });
  const changeAI = (next: AIAsset) => {
    // Switching kind picks that kind's natural length behaviour.
    const nextMode = ai && next.media_kind !== ai.media_kind ? defaultDurationMode(next.media_kind) : mode;
    const estimate = estimateForAI(next);
    onClip({
      ai: next,
      duration_mode: nextMode,
      estimated_length: estimate || clip.estimated_length,
      length: fitsGenerated(nextMode) ? (estimate || clip.length) : clip.length,
      asset: { ...clip.asset, type: next.media_kind === "image" ? "image" : "video" },
    });
  };
  const changeLength = (length: number) => {
    // One length for an AI video: until it is generated, the requested length
    // follows the clip. Afterwards the clip just trims or pads the result.
    if (ai && ai.media_kind === "video" && ai.status !== "ready") {
      onClip({ length, ai: patchAIInput(ai, { duration: Math.max(1, Math.round(length)), estimated_duration_seconds: undefined }) });
    } else {
      onClip({ length });
    }
  };
  return (
    <div className="p-4 space-y-4">
      <PaneHeader
        title={ai ? `AI ${KIND_LABEL[ai.media_kind].toLowerCase()}` : clip.asset.type === "image" ? "Image clip" : "Video clip"}
        subtitle={`${clip.start.toFixed(1)}s to ${(clip.start + clip.length).toFixed(1)}s`}
        onBack={onBack}
        onDelete={onDelete}
        deleteLabel="Delete clip"
      />
      {ai ? (
        <AIForm
          projectId={projectId}
          ai={ai}
          kinds={["video", "image", "avatar"]}
          busy={busy}
          showDuration={false}
          onChange={changeAI}
          onGenerate={onGenerate}
          onPickReference={onPickReference}
        />
      ) : (
        <div className="space-y-2">
          <SourceField value={clip.asset.src} placeholder="storage:1 or https://..." onChange={(src) => onClip({ asset: { ...clip.asset, src } })} onBrowse={onBrowse} />
          <div className="flex items-center gap-2">
            <span className="text-xs text-text-dim flex-1">Or generate it:</span>
            <button type="button" onClick={() => startAI("video")} className={quietButton}>AI video</button>
            <button type="button" onClick={() => startAI("image")} className={quietButton}>AI image</button>
            <button type="button" onClick={() => startAI("avatar")} className={quietButton}>AI avatar</button>
          </div>
        </div>
      )}
      <StartLength
        start={clip.start}
        length={clip.length}
        lengthLocked={!!ai && ai.media_kind === "avatar" && fitsGenerated(mode)}
        onStart={(start) => onClip({ start })}
        onLength={changeLength}
      />
      <div>
        {ai && <AIOptions projectId={projectId} ai={ai} onChange={changeAI} onRemove={() => onClip({ ai: undefined })} />}
        <Section title="Layout">
          <VisualLayoutEditor clip={clip} onChange={onClip} />
        </Section>
        <Section title="Trim, crop and motion">
          <SourceFramingEditor clip={clip} onChange={onClip} />
        </Section>
        <Section title="Transitions and sound">
          <div className="grid grid-cols-2 gap-2">
            <Field label="Fade in">
              <select value={clip.transition?.in || "none"} onChange={(e) => onClip({ transition: { ...clip.transition, in: e.target.value } })} className={field}>
                <option value="none">None</option>
                <option value="fade">Fade</option>
              </select>
            </Field>
            <Field label="Fade out">
              <select value={clip.transition?.out || "none"} onChange={(e) => onClip({ transition: { ...clip.transition, out: e.target.value } })} className={field}>
                <option value="none">None</option>
                <option value="fade">Fade</option>
              </select>
            </Field>
          </div>
          {clip.asset.type === "video" && (
            <Field label="Sound from this video">
              <select value={clip.source_audio || "auto"} onChange={(e) => onClip({ source_audio: e.target.value as ClipDraft["source_audio"] })} className={field}>
                <option value="auto">Automatic</option>
                <option value="keep">Keep</option>
                <option value="mute">Mute</option>
              </select>
            </Field>
          )}
        </Section>
        <Section title="Caption" defaultOpen={!!clip.text?.body}>
          <textarea
            value={clip.text?.body || ""}
            onChange={(e) => onClip({ text: e.target.value ? { ...(clip.text || {}), body: e.target.value, position: clip.text?.position || "bottom" } : undefined })}
            placeholder="Text shown on this clip"
            className={`${field} resize-y`}
            rows={2}
          />
          {clip.text?.body && (
            <div className="grid grid-cols-3 gap-2">
              <Field label="Position">
                <select value={clip.text.position || "bottom"} onChange={(e) => onClip({ text: { ...clip.text!, position: e.target.value as "top" | "center" | "bottom" } })} className={field}>
                  <option value="top">Top</option>
                  <option value="center">Center</option>
                  <option value="bottom">Bottom</option>
                </select>
              </Field>
              <Field label="Size">
                <input type="number" min={12} max={96} value={clip.text.font_size || 32} onChange={(e) => onClip({ text: { ...clip.text!, font_size: Number(e.target.value) } })} className={field} />
              </Field>
              <Field label="Color">
                <input type="color" value={clip.text.color || "#ffffff"} onChange={(e) => onClip({ text: { ...clip.text!, color: e.target.value } })} className={colorField} />
              </Field>
            </div>
          )}
        </Section>
        <Section title="Advanced timing">
          {ai && <DurationModeField value={mode} onChange={(duration_mode) => onClip({ duration_mode })} />}
          <TimingEditor timing={clip.timing} defaultSource="track:audio" onChange={(timing) => onClip({ timing })} />
          <div className="grid grid-cols-2 gap-2">
            {!ai && (
              <Field label="Source type">
                <select value={clip.asset.type} onChange={(e) => onClip({ asset: { ...clip.asset, type: e.target.value as "video" | "image" } })} className={field}>
                  <option value="video">Video</option>
                  <option value="image">Image</option>
                </select>
              </Field>
            )}
            <Field label="Track">
              <input value={clip.track_id || "visual-1"} onChange={(e) => onClip({ track_id: e.target.value || "visual-1" })} className={field} />
            </Field>
          </div>
          <div className="flex items-center gap-2">
            <span className="text-xs text-text-dim flex-1">Stacking order</span>
            <button type="button" onClick={() => onMove(-1)} className={quietButton}>Earlier</button>
            <button type="button" onClick={() => onMove(1)} className={quietButton}>Later</button>
          </div>
        </Section>
      </div>
    </div>
  );
}

function AudioClipPane({
  projectId,
  clip,
  aspect,
  busy,
  onBack,
  onClip,
  onDelete,
  onBrowse,
  onGenerate,
}: {
  projectId: string;
  clip: AudioClipDraft;
  aspect: Aspect;
  busy: boolean;
  onBack: () => void;
  onClip: (patch: Partial<AudioClipDraft>) => void;
  onDelete: () => void;
  onBrowse: () => void;
  onGenerate: () => void;
}) {
  const ai = clip.ai;
  const silence = clip.asset.type === "silence";
  const mode = clip.duration_mode || defaultDurationMode(ai?.media_kind);
  const startAI = (kind: MediaKind) => onClip({ duration_mode: defaultDurationMode(kind), ai: defaultAI(kind, aspect) });
  const changeAI = (next: AIAsset) => {
    const nextMode = ai && next.media_kind !== ai.media_kind ? defaultDurationMode(next.media_kind) : mode;
    const estimate = estimateForAI(next);
    onClip({
      ai: next,
      duration_mode: nextMode,
      estimated_length: estimate || clip.estimated_length,
      length: fitsGenerated(nextMode) ? (estimate || clip.length) : clip.length,
    });
  };
  const changeLength = (length: number) => {
    if (ai && ai.media_kind !== "audio_tts" && ai.status !== "ready") {
      onClip({ length, ai: patchAIInput(ai, { duration: Math.max(1, Math.round(length)), estimated_duration_seconds: undefined }) });
    } else {
      onClip({ length });
    }
  };
  return (
    <div className="p-4 space-y-4">
      <PaneHeader
        title={silence ? "Silence" : ai ? `AI ${KIND_LABEL[ai.media_kind].toLowerCase()}` : "Audio clip"}
        subtitle={`${clip.start.toFixed(1)}s to ${(clip.start + clip.length).toFixed(1)}s`}
        onBack={onBack}
        onDelete={onDelete}
        deleteLabel="Delete clip"
      />
      {!silence && (ai ? (
        <AIForm
          projectId={projectId}
          ai={ai}
          kinds={["audio_tts", "music", "audio_sfx"]}
          busy={busy}
          showDuration={false}
          onChange={changeAI}
          onGenerate={onGenerate}
        />
      ) : (
        <div className="space-y-2">
          <SourceField value={clip.asset.src} placeholder="storage:1 or https://..." onChange={(src) => onClip({ asset: { type: "audio", src } })} onBrowse={onBrowse} />
          <div className="flex items-center gap-2">
            <span className="text-xs text-text-dim flex-1">Or generate it:</span>
            <button type="button" onClick={() => startAI("audio_tts")} className={quietButton}>Voice</button>
            <button type="button" onClick={() => startAI("music")} className={quietButton}>Music</button>
            <button type="button" onClick={() => startAI("audio_sfx")} className={quietButton}>Effect</button>
          </div>
        </div>
      ))}
      <StartLength
        start={clip.start}
        length={clip.length}
        lengthLocked={!!ai && ai.media_kind === "audio_tts" && fitsGenerated(mode)}
        onStart={(start) => onClip({ start })}
        onLength={changeLength}
      />
      {!silence && (
        <Field label={`Volume ${Math.round(clip.volume * 100)}%`}>
          <input type="range" min={0} max={1} step={0.05} value={clip.volume} onChange={(e) => onClip({ volume: Number(e.target.value) })} className="w-full" style={{ accentColor: "var(--apteva-accent, #4ade80)" }} />
        </Field>
      )}
      <div>
        {ai && !silence && <AIOptions projectId={projectId} ai={ai} onChange={changeAI} onRemove={() => onClip({ ai: undefined })} />}
        {!silence && (
          <Section title="Trim and speed">
            <div className="grid grid-cols-3 gap-2">
              <Field label="From (s)"><input type="number" min={0} step={0.1} value={clip.source_start ?? 0} onChange={(e) => onClip({ source_start: Math.max(0, Number(e.target.value)) || undefined })} className={field} /></Field>
              <Field label="To (s)"><input type="number" min={0} step={0.1} value={clip.source_end ?? 0} onChange={(e) => onClip({ source_end: Math.max(0, Number(e.target.value)) || undefined })} className={field} /></Field>
              <Field label="Speed"><input type="number" min={0.25} max={16} step={0.25} value={clip.playback_rate ?? 1} onChange={(e) => { const rate = Number(e.target.value); onClip({ playback_rate: rate === 1 ? undefined : rate }); }} className={field} /></Field>
            </div>
          </Section>
        )}
        {!silence && (
          <Section title="Sound processing">
            <AudioProcessingEditor clip={clip} onChange={onClip} />
          </Section>
        )}
        <Section title="Advanced timing">
          {ai && <DurationModeField value={mode} onChange={(duration_mode) => onClip({ duration_mode })} />}
          <TimingEditor timing={clip.timing} defaultSource="self" onChange={(timing) => onClip({ timing })} />
          <Field label="Clip type">
            <select value={clip.asset.type} onChange={(e) => onClip({ asset: { type: e.target.value as "audio" | "silence", src: e.target.value === "silence" ? "" : clip.asset.src } })} className={field}>
              <option value="audio">Audio</option>
              <option value="silence">Silence</option>
            </select>
          </Field>
        </Section>
      </div>
    </div>
  );
}

function TextClipPane({ clip, onBack, onClip, onDelete }: { clip: TextClipDraft; onBack: () => void; onClip: (patch: Partial<TextClipDraft>) => void; onDelete: () => void }) {
  const asset = clip.asset;
  const setAsset = (patch: Partial<TextClipDraft["asset"]>) => onClip({ asset: { ...asset, ...patch } });
  const setFont = (patch: NonNullable<TextClipDraft["asset"]["font"]>) => setAsset({ font: { ...(asset.font || {}), ...patch } });
  const setStyle = (patch: NonNullable<TextClipDraft["asset"]["style"]>) => setAsset({ style: { ...(asset.style || {}), ...patch } });
  const setAlign = (patch: NonNullable<TextClipDraft["asset"]["align"]>) => setAsset({ align: { ...(asset.align || {}), ...patch } });
  const setStroke = (patch: NonNullable<TextClipDraft["asset"]["stroke"]>) => setAsset({ stroke: { ...(asset.stroke || {}), ...patch } });
  const setAnimation = (side: "in" | "out", patch: { preset?: TextAnimationPreset; duration?: number }) => onClip({ animation: { ...(clip.animation || {}), [side]: { ...(clip.animation?.[side] || {}), ...patch } } });
  const style = asset.style || {};
  return (
    <div className="p-4 space-y-4">
      <PaneHeader title="Text" subtitle={`${clip.start.toFixed(1)}s to ${(clip.start + clip.length).toFixed(1)}s`} onBack={onBack} onDelete={onDelete} deleteLabel="Delete text" />
      <Field label="Text">
        <textarea value={asset.text} onChange={(e) => setAsset({ text: e.target.value })} className={`${field} resize-y`} rows={3} />
      </Field>
      <StartLength start={clip.start} length={clip.length} onStart={(start) => onClip({ start })} onLength={(length) => onClip({ length })} />
      <div className="grid grid-cols-2 gap-2">
        <Field label="Size">
          <input type="number" min={12} max={180} value={asset.font?.size || 64} onChange={(e) => setFont({ size: Number(e.target.value) })} className={field} />
        </Field>
        <Field label="Color">
          <input type="color" value={asset.font?.color || "#ffffff"} onChange={(e) => setFont({ color: e.target.value })} className={colorField} />
        </Field>
        <Field label="Across">
          <select value={asset.align?.horizontal || "center"} onChange={(e) => setAlign({ horizontal: e.target.value as "left" | "center" | "right" })} className={field}>
            <option value="left">Left</option>
            <option value="center">Center</option>
            <option value="right">Right</option>
          </select>
        </Field>
        <Field label="Up and down">
          <select value={asset.align?.vertical || "center"} onChange={(e) => setAlign({ vertical: e.target.value as "top" | "center" | "bottom" })} className={field}>
            <option value="top">Top</option>
            <option value="center">Center</option>
            <option value="bottom">Bottom</option>
          </select>
        </Field>
        <Field label="Appears with">
          <select value={clip.animation?.in?.preset || "fade_up"} onChange={(e) => setAnimation("in", { preset: e.target.value as TextAnimationPreset })} className={field}>
            {TEXT_ANIMATIONS.map((name) => <option key={name} value={name}>{name.replace(/_/g, " ")}</option>)}
          </select>
        </Field>
        <Field label="Leaves with">
          <select value={clip.animation?.out?.preset || "fade"} onChange={(e) => setAnimation("out", { preset: e.target.value as TextAnimationPreset })} className={field}>
            {TEXT_ANIMATIONS.map((name) => <option key={name} value={name}>{name.replace(/_/g, " ")}</option>)}
          </select>
        </Field>
      </div>
      <div>
        <Section title="Lettering">
          <div className="grid grid-cols-2 gap-2">
            <Field label="Weight">
              <input type="number" min={100} max={900} step={100} value={asset.font?.weight || 800} onChange={(e) => setFont({ weight: Number(e.target.value) })} className={field} />
            </Field>
            <Field label="Case">
              <select value={style.transform || "uppercase"} onChange={(e) => setStyle({ transform: e.target.value as "none" | "uppercase" | "lowercase" | "capitalize" })} className={field}>
                <option value="none">As typed</option>
                <option value="uppercase">Uppercase</option>
                <option value="lowercase">Lowercase</option>
                <option value="capitalize">Capitalize</option>
              </select>
            </Field>
            <Field label="Letter spacing">
              <input type="number" min={0} max={40} value={style.letter_spacing || 0} onChange={(e) => setStyle({ letter_spacing: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Line height">
              <input type="number" min={0.5} max={4} step={0.05} value={style.line_height || 1.22} onChange={(e) => setStyle({ line_height: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Outline width">
              <input type="number" min={0} max={20} value={asset.stroke?.width ?? 3} onChange={(e) => setStroke({ width: Number(e.target.value) })} className={field} />
            </Field>
            <Field label="Outline color">
              <input type="color" value={asset.stroke?.color || "#000000"} onChange={(e) => setStroke({ color: e.target.value })} className={colorField} />
            </Field>
            <Field label="Glow color">
              <input type="color" value={asset.shadow?.color || "#ff2f6d"} onChange={(e) => setAsset({ shadow: { ...(asset.shadow || {}), color: e.target.value, offset_y: asset.shadow?.offset_y ?? 2, opacity: asset.shadow?.opacity ?? 0.65 } })} className={colorField} />
            </Field>
            <Field label="Appear time (s)">
              <input type="number" min={0} step={0.1} value={clip.animation?.in?.duration ?? 0.6} onChange={(e) => setAnimation("in", { duration: Number(e.target.value) })} className={field} />
            </Field>
          </div>
        </Section>
        <Section title="Fitting">
          <label className="flex items-center gap-2 text-xs text-text-muted"><input type="checkbox" checked={!!style.wrap} onChange={(e) => setStyle({ wrap: e.target.checked || undefined })} />Wrap long text onto new lines</label>
          <label className="flex items-center gap-2 text-xs text-text-muted"><input type="checkbox" checked={!!style.auto_size} onChange={(e) => setStyle({ auto_size: e.target.checked || undefined })} />Shrink text to fit</label>
          <div className="grid grid-cols-2 gap-2">
            <Field label="Max width (0-1)">
              <input type="number" min={0} step={0.05} value={style.max_width || 0.84} onChange={(e) => setStyle({ max_width: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Max height (0-1)">
              <input type="number" min={0} step={0.05} value={style.max_height || 0.8} onChange={(e) => setStyle({ max_height: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Smallest size">
              <input type="number" min={8} max={512} step={1} value={style.min_font_size || 12} onChange={(e) => setStyle({ min_font_size: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Padding">
              <input type="number" min={0} step={1} value={style.padding || 0} onChange={(e) => setStyle({ padding: Number(e.target.value) || undefined })} className={field} />
            </Field>
            <Field label="Safe area (0-0.49)">
              <input type="number" min={0} max={0.49} step={0.01} value={style.safe_area || 0.05} onChange={(e) => setStyle({ safe_area: Number(e.target.value) || undefined })} className={field} />
            </Field>
          </div>
        </Section>
      </div>
    </div>
  );
}

function SoundtrackPane({
  projectId,
  draft,
  busy,
  onBack,
  onDraft,
  onBrowse,
  onStartAI,
  onGenerate,
}: {
  projectId: string;
  draft: DraftState;
  busy: boolean;
  onBack: () => void;
  onDraft: (fn: (draft: DraftState) => DraftState) => void;
  onBrowse: () => void;
  onStartAI: () => void;
  onGenerate: () => void;
}) {
  const soundtrack = draft.soundtrack;
  return (
    <div className="p-4 space-y-4">
      <PaneHeader
        title="Soundtrack"
        subtitle="Plays under the whole timeline"
        onBack={onBack}
        onDelete={soundtrack ? () => { onDraft((cur) => ({ ...cur, soundtrack: null })); onBack(); } : undefined}
        deleteLabel="Remove soundtrack"
      />
      {soundtrack?.ai ? (
        <AIForm
          projectId={projectId}
          ai={soundtrack.ai}
          kinds={["music"]}
          busy={busy}
          showDuration
          onChange={(ai) => onDraft((cur) => ({ ...cur, soundtrack: { src: cur.soundtrack?.src || "", volume: cur.soundtrack?.volume ?? 1, ai } }))}
          onGenerate={onGenerate}
        />
      ) : (
        <div className="space-y-2">
          <SourceField
            value={soundtrack?.src || ""}
            placeholder="storage:99 or https://..."
            onChange={(src) => onDraft((cur) => ({ ...cur, soundtrack: src ? { src, volume: cur.soundtrack?.volume ?? 1 } : null }))}
            onBrowse={onBrowse}
          />
          <div className="flex items-center gap-2">
            <span className="text-xs text-text-dim flex-1">Or generate it:</span>
            <button type="button" onClick={onStartAI} className={quietButton}>AI music</button>
          </div>
        </div>
      )}
      {soundtrack?.ai && (
        <div>
          <AIOptions
            projectId={projectId}
            ai={soundtrack.ai}
            onChange={(ai) => onDraft((cur) => ({ ...cur, soundtrack: { src: cur.soundtrack?.src || "", volume: cur.soundtrack?.volume ?? 1, ai } }))}
            onRemove={() => onDraft((cur) => ({ ...cur, soundtrack: cur.soundtrack ? { src: cur.soundtrack.src, volume: cur.soundtrack.volume } : null }))}
          />
        </div>
      )}
      {soundtrack && (
        <Field label={`Volume ${Math.round(soundtrack.volume * 100)}%`}>
          <input
            type="range"
            min={0}
            max={1}
            step={0.05}
            value={soundtrack.volume}
            onChange={(e) => onDraft((cur) => ({ ...cur, soundtrack: cur.soundtrack ? { ...cur.soundtrack, volume: Number(e.target.value) } : null }))}
            className="w-full"
            style={{ accentColor: "var(--apteva-accent, #4ade80)" }}
          />
        </Field>
      )}
    </div>
  );
}

function CompositionPane({
  draft,
  onDraft,
  onSelect,
  onDeleteComposition,
  canDeleteComposition,
}: {
  draft: DraftState;
  onDraft: (fn: (draft: DraftState) => DraftState) => void;
  onSelect: (id: string) => void;
  onDeleteComposition: () => void;
  canDeleteComposition: boolean;
}) {
  const output = draft.output;
  const setOutput = (patch: Partial<DraftState["output"]>) => onDraft((cur) => ({ ...cur, output: { ...cur.output, ...patch } }));
  const soundtrack = draft.soundtrack;
  const soundtrackLabel = soundtrack?.ai ? (soundtrack.ai.prompt.trim() || "AI music, no prompt yet") : soundtrack?.src || "";
  return (
    <div className="p-4 space-y-4">
      <div>
        <div className="text-sm font-semibold text-text">Composition</div>
        <div className="text-xs text-text-dim">Select a clip on the timeline to edit it.</div>
      </div>
      <Field label="Name">
        <input value={draft.name} onChange={(e) => onDraft((cur) => ({ ...cur, name: e.target.value }))} placeholder="Untitled composition" className={field} />
      </Field>
      <div className="grid grid-cols-2 gap-2">
        <Field label="Shape">
          <select value={output.aspect} onChange={(e) => setOutput({ aspect: e.target.value as Aspect })} className={field}>
            <option value="16:9">16:9 wide</option>
            <option value="9:16">9:16 vertical</option>
            <option value="1:1">1:1 square</option>
            <option value="4:3">4:3</option>
          </select>
        </Field>
        <Field label="Quality">
          <select value={output.resolution} onChange={(e) => setOutput({ resolution: e.target.value as DraftState["output"]["resolution"] })} className={field}>
            <option value="sd">SD</option>
            <option value="hd">HD</option>
            <option value="fullhd">Full HD</option>
            <option value="4k">4K</option>
          </select>
        </Field>
      </div>
      <div>
        <span className="text-text-muted text-xs block mb-1">Soundtrack</span>
        {soundtrack ? (
          <button type="button" onClick={() => onSelect("soundtrack")} className="w-full text-left border border-border rounded px-2 py-1.5 hover:bg-bg-input flex items-center gap-2">
            <span className="text-sm text-text truncate flex-1">{soundtrackLabel}</span>
            <span className="text-xs text-accent">Edit</span>
          </button>
        ) : (
          <button type="button" onClick={() => onSelect("soundtrack")} className={`${quietButton} w-full`}>Add a soundtrack</button>
        )}
      </div>
      <div>
        <Section title="Output format">
          <div className="grid grid-cols-2 gap-2">
            <Field label="File type">
              <select value={output.format} onChange={(e) => setOutput({ format: e.target.value as DraftState["output"]["format"] })} className={field}>
                <option value="mp4">MP4 video</option>
                <option value="mp3">MP3 audio</option>
                <option value="wav">WAV audio</option>
                <option value="m4a">M4A audio</option>
                <option value="aac">AAC audio</option>
              </select>
            </Field>
            <Field label="Frames per second">
              <select value={output.fps} onChange={(e) => setOutput({ fps: Number(e.target.value) as DraftState["output"]["fps"] })} className={field}>
                <option value={24}>24</option>
                <option value={25}>25</option>
                <option value={30}>30</option>
                <option value={60}>60</option>
              </select>
            </Field>
            <Field label="Background">
              <input type="color" value={draft.background} onChange={(e) => onDraft((cur) => ({ ...cur, background: e.target.value }))} className={colorField} />
            </Field>
          </div>
        </Section>
        <Section title={`Event markers${draft.markers.length ? ` (${draft.markers.length})` : ""}`}>
          <MarkerEditor markers={draft.markers} onChange={(markers) => onDraft((cur) => ({ ...cur, markers }))} />
        </Section>
        {canDeleteComposition && (
          <Section title="Delete">
            <button type="button" onClick={onDeleteComposition} className="w-full text-sm px-3 py-1.5 border border-red/50 text-red rounded hover:bg-red/10">Delete this composition</button>
          </Section>
        )}
      </div>
    </div>
  );
}

export function Inspector({
  projectId,
  draft,
  selectedId,
  visualClip,
  audioClip,
  textClip,
  onSelect,
  onDraft,
  onClip,
  onAudioClip,
  onTextClip,
  onDelete,
  onDeleteAudio,
  onDeleteText,
  onMove,
  onDeleteComposition,
  canDeleteComposition,
  onBrowseClip,
  onBrowseAudio,
  onBrowseSoundtrack,
  onPickReference,
  onAddAISoundtrack,
  onGenerateClipAI,
  onGenerateAudioClipAI,
  onGenerateSoundtrackAI,
  aiBusy,
}: {
  projectId: string;
  draft: DraftState;
  selectedId: string;
  visualClip: ClipDraft | null;
  audioClip: AudioClipDraft | null;
  textClip: TextClipDraft | null;
  onSelect: (id: string) => void;
  onDraft: (fn: (draft: DraftState) => DraftState) => void;
  onClip: (id: string, patch: Partial<ClipDraft>) => void;
  onAudioClip: (id: string, patch: Partial<AudioClipDraft>) => void;
  onTextClip: (id: string, patch: Partial<TextClipDraft>) => void;
  onDelete: (id: string) => void;
  onDeleteAudio: (id: string) => void;
  onDeleteText: (id: string) => void;
  onMove: (id: string, dir: -1 | 1) => void;
  onDeleteComposition: () => void;
  canDeleteComposition: boolean;
  onBrowseClip: (clipId: string) => void;
  onBrowseAudio: (clipId: string) => void;
  onBrowseSoundtrack: () => void;
  onPickReference: (clipId: string) => void;
  onAddAISoundtrack: () => void;
  onGenerateClipAI: (clip: ClipDraft) => void;
  onGenerateAudioClipAI: (clip: AudioClipDraft) => void;
  onGenerateSoundtrackAI: () => void;
  aiBusy: string;
}) {
  const back = () => onSelect("");
  const aspect = draft.output.aspect;
  // A key per clip resets the collapsed sections when the selection changes.
  let pane: React.ReactNode;
  if (visualClip) {
    pane = <VisualClipPane
      key={visualClip.id}
      projectId={projectId}
      clip={visualClip}
      aspect={aspect}
      busy={aiBusy === visualClip.id}
      onBack={back}
      onClip={(patch) => onClip(visualClip.id, patch)}
      onDelete={() => onDelete(visualClip.id)}
      onMove={(dir) => onMove(visualClip.id, dir)}
      onBrowse={() => onBrowseClip(visualClip.id)}
      onPickReference={() => onPickReference(visualClip.id)}
      onGenerate={() => onGenerateClipAI(visualClip)}
    />;
  } else if (audioClip) {
    pane = <AudioClipPane
      key={audioClip.id}
      projectId={projectId}
      clip={audioClip}
      aspect={aspect}
      busy={aiBusy === audioClip.id}
      onBack={back}
      onClip={(patch) => onAudioClip(audioClip.id, patch)}
      onDelete={() => onDeleteAudio(audioClip.id)}
      onBrowse={() => onBrowseAudio(audioClip.id)}
      onGenerate={() => onGenerateAudioClipAI(audioClip)}
    />;
  } else if (textClip) {
    pane = <TextClipPane key={textClip.id} clip={textClip} onBack={back} onClip={(patch) => onTextClip(textClip.id, patch)} onDelete={() => onDeleteText(textClip.id)} />;
  } else if (selectedId === "soundtrack") {
    pane = <SoundtrackPane
      projectId={projectId}
      draft={draft}
      busy={aiBusy === "soundtrack"}
      onBack={back}
      onDraft={onDraft}
      onBrowse={onBrowseSoundtrack}
      onStartAI={onAddAISoundtrack}
      onGenerate={onGenerateSoundtrackAI}
    />;
  } else {
    pane = <CompositionPane draft={draft} onDraft={onDraft} onSelect={onSelect} onDeleteComposition={onDeleteComposition} canDeleteComposition={canDeleteComposition} />;
  }
  return (
    <aside className="composer-inspector-panel shrink-0 border-l border-border bg-bg-card overflow-auto" style={{ width: 340 }}>
      {pane}
    </aside>
  );
}
