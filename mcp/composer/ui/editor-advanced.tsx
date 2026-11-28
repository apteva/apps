// Advanced clip editors. Each one is shown inside a collapsed section of the
// inspector, so the everyday controls stay short.
import type {
  AudioClipDraft,
  AudioFX,
  ClipDraft,
  ClipLayout,
  SourceTransform,
  TimelineMarker,
  Timing,
  TransformKeyframe,
} from "./ComposerPanel";

export function VisualLayoutEditor({ clip, onChange }: { clip: ClipDraft; onChange: (patch: Partial<ClipDraft>) => void }) {
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full";
  const layout = clip.layout || {};
  const update = (patch: Partial<ClipLayout>) => onChange({ layout: { ...layout, ...patch } });
  return <div className="space-y-2">
    <div className="grid grid-cols-2 gap-2">
      <Field label="Fit"><select value={layout.fit || clip.fit || "cover"} onChange={(e) => update({ fit: e.target.value as ClipLayout["fit"] })} className={field}><option value="cover">Cover</option><option value="contain">Contain</option><option value="crop">Crop</option><option value="stretch">Stretch</option><option value="none">Original</option></select></Field>
      <Field label="Anchor"><select value={layout.anchor || "top-left"} onChange={(e) => update({ anchor: e.target.value as ClipLayout["anchor"] })} className={field}><option value="top-left">Top left</option><option value="top">Top</option><option value="top-right">Top right</option><option value="left">Left</option><option value="center">Center</option><option value="right">Right</option><option value="bottom-left">Bottom left</option><option value="bottom">Bottom</option><option value="bottom-right">Bottom right</option></select></Field>
      <Field label="Width (0–1 or px)"><input type="number" min={0} step={0.01} value={layout.width ?? 0} onChange={(e) => update({ width: Number(e.target.value) || undefined })} className={field} /></Field>
      <Field label="Height (0–1 or px)"><input type="number" min={0} step={0.01} value={layout.height ?? 0} onChange={(e) => update({ height: Number(e.target.value) || undefined })} className={field} /></Field>
      <Field label="X (0–1 or px)"><input type="number" min={0} step={0.01} value={layout.x ?? 0} onChange={(e) => update({ x: Number(e.target.value) || undefined })} className={field} /></Field>
      <Field label="Y (0–1 or px)"><input type="number" min={0} step={0.01} value={layout.y ?? 0} onChange={(e) => update({ y: Number(e.target.value) || undefined })} className={field} /></Field>
      <Field label={`Opacity ${Math.round((layout.opacity ?? 1) * 100)}%`}><input type="range" min={0.05} max={1} step={0.05} value={layout.opacity ?? 1} onChange={(e) => update({ opacity: Number(e.target.value) })} className="w-full" /></Field>
      <Field label="Corner radius"><input type="number" min={0} step={1} value={layout.border_radius ?? 0} onChange={(e) => update({ border_radius: Number(e.target.value) || undefined })} className={field} /></Field>
    </div>
    <label className="flex items-center gap-2 text-xs text-text-muted"><input type="checkbox" checked={!!layout.shadow} onChange={(e) => update({ shadow: e.target.checked || undefined })} />Drop shadow</label>
  </div>;
}

export function SourceFramingEditor({ clip, onChange }: { clip: ClipDraft; onChange: (patch: Partial<ClipDraft>) => void }) {
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full";
  const transform = clip.transform;
  const keyframes = transform?.keyframes || [];
  const updateTransform = (patch: Partial<SourceTransform>) => onChange({ transform: { x: 0.5, y: 0.5, scale: 1, ...transform, ...patch } });
  const updateKeyframe = (index: number, patch: Partial<TransformKeyframe>) => {
    const next = keyframes.map((keyframe, current) => current === index ? { ...keyframe, ...patch } : keyframe);
    updateTransform({ keyframes: next.sort((a, b) => a.time - b.time) });
  };
  const addKeyframe = () => {
    const last = keyframes[keyframes.length - 1];
    const time = last ? Math.min(clip.length, last.time + Math.max(0.1, clip.length / 4)) : Math.max(0.1, clip.length / 2);
    updateTransform({ keyframes: [...keyframes, { time, x: last?.x ?? transform?.x ?? 0.5, y: last?.y ?? transform?.y ?? 0.5, scale: last?.scale || transform?.scale || 1, easing: "ease_in_out" }] });
  };
  return <div className="space-y-3">
    <div className="flex items-center gap-2">
      <div className="flex-1" />
      {(clip.source_start || clip.source_end || (clip.playback_rate && clip.playback_rate !== 1) || clip.crop || clip.transform) && <button type="button" onClick={() => onChange({ source_start: undefined, source_end: undefined, playback_rate: undefined, crop: undefined, transform: undefined })} className="text-xs px-2 py-1 border border-border rounded hover:bg-bg-input">Reset</button>}
    </div>
    {clip.asset.type === "video" && <div className="grid grid-cols-2 gap-2">
      <Field label="Source in (seconds)"><input type="number" min={0} step={0.1} value={clip.source_start ?? 0} onChange={(e) => onChange({ source_start: Math.max(0, Number(e.target.value)) || undefined })} className={field} /></Field>
      <Field label="Source out (seconds)"><input type="number" min={0} step={0.1} value={clip.source_end ?? 0} onChange={(e) => onChange({ source_end: Math.max(0, Number(e.target.value)) || undefined })} className={field} /></Field>
      <Field label="Playback rate"><input type="number" min={0.25} max={16} step={0.25} value={clip.playback_rate ?? 1} onChange={(e) => { const rate = Number(e.target.value); onChange({ playback_rate: rate === 1 ? undefined : rate }); }} className={field} /></Field>
    </div>}
    <div className="flex items-center gap-2">
      <label className="flex items-center gap-2 text-xs text-text-muted flex-1"><input type="checkbox" checked={!!clip.crop} onChange={(e) => onChange({ crop: e.target.checked ? { x: 0, y: 0, width: 1, height: 1 } : undefined })} />Crop source</label>
      <label className="flex items-center gap-2 text-xs text-text-muted"><input type="checkbox" checked={!!transform} onChange={(e) => onChange({ transform: e.target.checked ? { x: 0.5, y: 0.5, scale: 1, keyframes: [] } : undefined })} />Pan and zoom</label>
    </div>
    {clip.crop && <div className="grid grid-cols-2 gap-2">
      <Field label="Crop X"><input type="number" min={0} max={1} step={0.01} value={clip.crop.x} onChange={(e) => onChange({ crop: { ...clip.crop!, x: Number(e.target.value) } })} className={field} /></Field>
      <Field label="Crop Y"><input type="number" min={0} max={1} step={0.01} value={clip.crop.y} onChange={(e) => onChange({ crop: { ...clip.crop!, y: Number(e.target.value) } })} className={field} /></Field>
      <Field label="Width"><input type="number" min={0.01} max={1} step={0.01} value={clip.crop.width} onChange={(e) => onChange({ crop: { ...clip.crop!, width: Number(e.target.value) } })} className={field} /></Field>
      <Field label="Height"><input type="number" min={0.01} max={1} step={0.01} value={clip.crop.height} onChange={(e) => onChange({ crop: { ...clip.crop!, height: Number(e.target.value) } })} className={field} /></Field>
    </div>}
    {transform && <div className="space-y-2">
      <div className="grid grid-cols-2 gap-2">
        <Field label="Focus X"><input type="number" min={0} max={1} step={0.01} value={transform.x ?? 0.5} onChange={(e) => updateTransform({ x: Number(e.target.value) })} className={field} /></Field>
        <Field label="Focus Y"><input type="number" min={0} max={1} step={0.01} value={transform.y ?? 0.5} onChange={(e) => updateTransform({ y: Number(e.target.value) })} className={field} /></Field>
        <Field label="Zoom"><input type="number" min={1} max={8} step={0.1} value={transform.scale || 1} onChange={(e) => updateTransform({ scale: Number(e.target.value) })} className={field} /></Field>
      </div>
      {keyframes.map((keyframe, index) => <div key={`${index}-${keyframe.time}`} className="grid grid-cols-2 gap-1.5 items-end border border-border rounded p-2">
        <Field label="Time"><input type="number" min={0} max={clip.length} step={0.1} value={keyframe.time} onChange={(e) => updateKeyframe(index, { time: Number(e.target.value) })} className={field} /></Field>
        <Field label="X"><input type="number" min={0} max={1} step={0.01} value={keyframe.x ?? transform.x ?? 0.5} onChange={(e) => updateKeyframe(index, { x: Number(e.target.value) })} className={field} /></Field>
        <Field label="Y"><input type="number" min={0} max={1} step={0.01} value={keyframe.y ?? transform.y ?? 0.5} onChange={(e) => updateKeyframe(index, { y: Number(e.target.value) })} className={field} /></Field>
        <Field label="Zoom"><input type="number" min={1} max={8} step={0.1} value={keyframe.scale || transform.scale || 1} onChange={(e) => updateKeyframe(index, { scale: Number(e.target.value) })} className={field} /></Field>
        <Field label="Easing"><select value={keyframe.easing || "linear"} onChange={(e) => updateKeyframe(index, { easing: e.target.value as TransformKeyframe["easing"] })} className={field}><option value="linear">Linear</option><option value="ease_in">Ease in</option><option value="ease_out">Ease out</option><option value="ease_in_out">Ease in/out</option></select></Field>
        <button type="button" onClick={() => updateTransform({ keyframes: keyframes.filter((_, current) => current !== index) })} className="h-9 text-xs border border-red/50 text-red rounded hover:bg-red/10">Remove</button>
      </div>)}
      <button type="button" onClick={addKeyframe} className="w-full text-xs px-2 py-1.5 border border-border rounded hover:bg-bg-input">Add pan/zoom keyframe</button>
    </div>}
  </div>;
}

export function TimingEditor({
  timing,
  defaultSource,
  onChange,
}: {
  timing?: Timing;
  defaultSource: string;
  onChange: (timing?: Timing) => void;
}) {
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full";
  const nextTiming = timing || {};
  const update = (patch: Partial<Timing>) => onChange({ ...nextTiming, ...patch });
  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2">
        <span className="flex-1" />
        <button type="button" onClick={() => onChange(undefined)} className="text-xs px-2 py-1 border border-border rounded hover:bg-bg-input">
          Clear
        </button>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <Field label="Mode">
          <select value={nextTiming.mode || "fixed"} onChange={(e) => update({ mode: e.target.value as Timing["mode"] })} className={field}>
            <option value="fixed">Fixed</option>
            <option value="fit_source">Fit source</option>
            <option value="fit_group">Fit group</option>
            <option value="fit_timeline">Fit timeline</option>
            <option value="fit_generated">Fit generated</option>
          </select>
        </Field>
        <Field label="Source">
          <input
            value={nextTiming.source || defaultSource}
            onChange={(e) => update({ source: e.target.value })}
            placeholder={defaultSource}
            className={field}
          />
        </Field>
        <Field label="Behavior">
          <select value={nextTiming.behavior || ""} onChange={(e) => update({ behavior: (e.target.value || undefined) as Timing["behavior"] })} className={field}>
            <option value="">Default</option>
            <option value="trim">Trim</option>
            <option value="pad">Pad</option>
            <option value="loop">Loop</option>
            <option value="trim_or_loop">Trim or loop</option>
            <option value="stretch">Stretch</option>
            <option value="regenerate">Regenerate</option>
          </select>
        </Field>
        <Field label="Reflow">
          <select value={nextTiming.reflow || "following"} onChange={(e) => update({ reflow: e.target.value as Timing["reflow"] })} className={field}>
            <option value="none">None</option>
            <option value="following">Following</option>
            <option value="track">Track</option>
            <option value="linked_group">Linked group</option>
            <option value="composition">Composition</option>
          </select>
        </Field>
        <Field label="Padding after">
          <input type="number" min={0} step={0.1} value={nextTiming.padding_after ?? 0} onChange={(e) => update({ padding_after: Number(e.target.value) || undefined })} className={field} />
        </Field>
        <Field label="Max length">
          <input type="number" min={0} step={0.1} value={nextTiming.max_length ?? 0} onChange={(e) => update({ max_length: Number(e.target.value) || undefined })} className={field} />
        </Field>
      </div>
      <button
        type="button"
        onClick={() => onChange({ mode: "fit_source", source: defaultSource, behavior: "loop", reflow: "following" })}
        className="text-xs px-2 py-1.5 border border-border rounded hover:bg-bg-input"
      >
        Fit source with loop
      </button>
    </div>
  );
}

export function MarkerEditor({ markers, onChange }: { markers: TimelineMarker[]; onChange: (markers: TimelineMarker[]) => void }) {
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-xs w-full";
  const update = (index: number, patch: Partial<TimelineMarker>) => onChange(markers.map((marker, current) => current === index ? { ...marker, ...patch } : marker));
  const add = () => {
    const lastTime = markers.reduce((latest, marker) => Math.max(latest, marker.time), 0);
    onChange([...markers, { id: `marker-${Date.now()}`, time: lastTime, type: "event", label: "Event" }]);
  };
  return <div className="space-y-2">
    <div className="flex items-center gap-2">
      <div className="flex-1" />
      <button type="button" onClick={add} className="text-xs px-2 py-1 border border-accent text-accent rounded hover:bg-accent hover:text-bg">Add</button>
    </div>
    {markers.length === 0 ? <div className="text-xs text-text-muted border border-dashed border-border rounded p-2">Paste or generate markers through the API, or add one here.</div> : markers.map((marker, index) => <div key={marker.id || index} className="border border-border rounded p-2 bg-bg space-y-1.5">
      <div className="grid grid-cols-2 gap-1.5">
        <Field label="Time"><input type="number" min={0} step={0.1} value={marker.time} onChange={(e) => update(index, { time: Math.max(0, Number(e.target.value)) })} className={field} /></Field>
        <Field label="Type"><input value={marker.type} onChange={(e) => update(index, { type: e.target.value })} placeholder="click" className={field} /></Field>
      </div>
      <Field label="Label"><input value={marker.label || ""} onChange={(e) => update(index, { label: e.target.value || undefined })} placeholder="Send" className={field} /></Field>
      <Field label="Value"><input value={typeof marker.value === "string" || typeof marker.value === "number" ? String(marker.value) : ""} onChange={(e) => update(index, { value: e.target.value || undefined })} placeholder="thinking" className={field} /></Field>
      <div className="flex items-center gap-2">
        <span className="text-[10px] text-text-dim flex-1">{marker.region ? "Includes active-region coordinates" : "Timeline event"}</span>
        <button type="button" onClick={() => onChange(markers.filter((_, current) => current !== index))} className="text-xs px-2 py-1 border border-red/50 text-red rounded hover:bg-red/10">Remove</button>
      </div>
    </div>)}
  </div>;
}

export function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="block">
      <span className="text-text-muted text-xs block mb-1">{label}</span>
      {children}
    </label>
  );
}

export function AudioProcessingEditor({
  clip,
  onChange,
}: {
  clip: AudioClipDraft;
  onChange: (patch: Partial<AudioClipDraft>) => void;
}) {
  const field = "bg-bg-input border border-border rounded px-2 py-1.5 text-sm w-full";
  const fx = clip.audio || {};
  const updateFX = (patch: Partial<AudioFX>) => onChange({ audio: { ...fx, ...patch } });
  return (
    <div className="space-y-2">
      <div className="grid grid-cols-2 gap-2">
        <Field label="Gain dB">
          <input type="number" min={-60} max={24} step={0.5} value={fx.gain_db ?? 0} onChange={(e) => updateFX({ gain_db: Number(e.target.value) || undefined })} className={field} />
        </Field>
        <Field label="Fade in">
          <input type="number" min={0} step={0.1} value={fx.fade_in_seconds ?? 0} onChange={(e) => updateFX({ fade_in_seconds: Number(e.target.value) || undefined })} className={field} />
        </Field>
        <Field label="Fade out">
          <input type="number" min={0} step={0.1} value={fx.fade_out_seconds ?? 0} onChange={(e) => updateFX({ fade_out_seconds: Number(e.target.value) || undefined })} className={field} />
        </Field>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <label className="flex items-center gap-2 text-xs text-text-muted">
          <input type="checkbox" checked={!!fx.normalize} onChange={(e) => updateFX({ normalize: e.target.checked || undefined })} />
          Normalize
        </label>
        <label className="flex items-center gap-2 text-xs text-text-muted">
          <input type="checkbox" checked={!!fx.trim_silence} onChange={(e) => updateFX({ trim_silence: e.target.checked || undefined })} />
          Trim silence
        </label>
      </div>
      {clip.ai?.audio_analysis && (
        <div className="text-[11px] text-text-dim">
          actual {clip.ai.audio_analysis.duration_seconds?.toFixed(1)}s
          {clip.ai.audio_analysis.peak_db ? ` · peak ${clip.ai.audio_analysis.peak_db.toFixed(1)} dB` : ""}
          {clip.ai.audio_analysis.rms_db ? ` · rms ${clip.ai.audio_analysis.rms_db.toFixed(1)} dB` : ""}
        </div>
      )}
    </div>
  );
}
