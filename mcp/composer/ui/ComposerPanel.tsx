import OutputPresets from "./output-presets";
import ProcedurePreview from "./procedure-preview";
import { Field } from "./editor-advanced";
import { Filmstrip, useVideoPoster } from "./timeline-filmstrip";
import { Inspector, patchAIInput } from "./editor-inspector";
import { AddMenu, SettingsMenu } from "./editor-menus";
// ComposerPanel - AI-native multi-track editor for the stable Composer timeline.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AudioLines,
  Bot,
  ChevronLeft,
  ChevronRight,
  Copy,
  Film,
  Image as ImageIcon,
  Layers3,
  Maximize2,
  Music2,
  Pause,
  Play,
  Plus,
  Redo2,
  Save,
  Scissors,
  Search,
  Sparkles,
  Trash2,
  Type,
  Undo2,
  Volume2,
  VolumeX,
  WandSparkles,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { platformMediaURL, previewCameraAt, previewCropStyle } from "./composer-preview";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

const API = "/api/apps/composer";

function withProject(path: string, projectId: string): string {
  if (!projectId) return path;
  const sep = path.includes("?") ? "&" : "?";
  return `${path}${sep}project_id=${encodeURIComponent(projectId)}`;
}

interface Composition {
  id: number;
  revision?: number;
  name: string;
  edit_json?: string;
  output_json?: string;
  duration_seconds: number;
  created_at: string;
  updated_at: string;
  latest_render?: RenderRow | null;
}

interface RenderRow {
  id: number;
  executor: string;
  status: "queued" | "rendering" | "complete" | "failed" | "cancelled";
  phase?: string;
  progress_pct?: number;
  storage_id: number;
  duration_ms: number;
  cost_usd: number;
  error: string;
  attempts: number;
  storage_url?: string;
  local_cache_url?: string;
  created_at: string;
  updated_at: string;
}

interface RendererStatus {
  execution_mode: "local" | "component";
  deployed: boolean;
  platform?: string;
  error?: string;
  browser?: { ready?: boolean; error?: string; missing_libraries?: string[] };
}

interface Bindings {
  storage_bound: boolean;
  mediastudio_bound: boolean;
  renderer?: RendererStatus;
  ffmpeg_path: string;
  render_executor?: string;
}

type AssetType = "video" | "image";
type MediaKind = "image" | "video" | "audio_tts" | "audio_sfx" | "music" | "avatar";
type OutputFormat = "mp4" | "mp3" | "wav" | "m4a" | "aac";
type Aspect = "16:9" | "9:16" | "1:1" | "4:3";
type DurationMode = "fixed_trim_pad" | "fit_generated" | "fit_generated_keep_start" | "fit_generated_reflow";
type TextAnimationPreset = "none" | "fade" | "fade_up" | "fade_down" | "slide_left" | "slide_right" | "scale_pop" | "typewriter" | "word_by_word";

interface Timing {
  mode?: "fixed" | "fit_generated" | "fit_source" | "fit_group" | "fit_timeline";
  source?: string;
  padding_after?: number;
  min_length?: number;
  max_length?: number;
  reflow?: "none" | "following" | "track" | "linked_group" | "composition";
  behavior?: "trim" | "pad" | "trim_or_loop" | "loop" | "stretch" | "regenerate";
  fade_out?: number;
}

interface AIAsset {
  media_kind: MediaKind;
  prompt: string;
  model?: string;
  size?: string;
  duration?: number;
  aspect?: string;
  voice?: string;
  avatar?: string;
  source_image?: string;
  source_images?: string[];
  options?: Record<string, unknown>;
  cache_key?: string;
  input_fingerprint?: string;
  continuity_fingerprint?: string;
  cache_policy?: "reuse" | "refresh";
  status?: "draft" | "generating" | "ready" | "failed";
  generation_id?: number;
  provider_request_id?: string;
  storage_id?: number;
  job_id?: number;
  estimated_duration_seconds?: number;
  actual_duration_seconds?: number;
  audio_analysis?: {
    duration_seconds?: number;
    peak_db?: number;
    rms_db?: number;
    sample_rate?: number;
    channels?: number;
    codec?: string;
  };
  peak_db?: number;
  rms_db?: number;
  error?: string;
}

interface AudioFX {
  gain_db?: number;
  normalize?: boolean;
  loudness_target?: number;
  peak_limit_db?: number;
  fade_in_seconds?: number;
  fade_out_seconds?: number;
  trim_silence?: boolean;
}

interface ClipLayout {
  fit?: "crop" | "cover" | "contain" | "stretch" | "none";
  x?: number;
  y?: number;
  width?: number;
  height?: number;
  anchor?: "top-left" | "top" | "top-right" | "left" | "center" | "right" | "bottom-left" | "bottom" | "bottom-right";
  position?: string;
  margin?: number;
  margin_x?: number;
  margin_y?: number;
  opacity?: number;
  scale?: number;
  border_radius?: number;
  shadow?: boolean;
  z_index?: number;
}

interface SourceCrop {
  x: number;
  y: number;
  width: number;
  height: number;
}

interface TransformKeyframe {
  time: number;
  x?: number;
  y?: number;
  scale?: number;
  easing?: "linear" | "ease_in" | "ease_out" | "ease_in_out";
}

interface SourceTransform {
  x?: number;
  y?: number;
  scale?: number;
  keyframes?: TransformKeyframe[];
}

interface TimelineMarker {
  id?: string;
  time: number;
  type: string;
  label?: string;
  value?: unknown;
  duration?: number;
  region?: SourceCrop;
  meta?: Record<string, unknown>;
}

interface ClipDraft {
  id: string;
  track_id?: string;
  section_id?: string;
  group_id?: string;
  asset: { type: AssetType; src: string };
  start: number;
  length: number;
  source_start?: number;
  source_end?: number;
  playback_rate?: number;
  crop?: SourceCrop;
  transform?: SourceTransform;
  source_audio?: "auto" | "keep" | "mute";
  duration_mode?: DurationMode;
  estimated_length?: number;
  actual_length?: number;
  timing?: Timing;
  transition?: { in?: string; out?: string };
  fit?: string;
  width?: number;
  height?: number;
  scale?: number;
  opacity?: number;
  offset?: { x?: number; y?: number };
  layout?: ClipLayout;
  z_index?: number;
  border_radius?: number;
  shadow?: boolean;
  text?: { body: string; position?: "top" | "center" | "bottom"; font_size?: number; color?: string };
  ai?: AIAsset;
}

interface AudioClipDraft {
  id: string;
  section_id?: string;
  group_id?: string;
  asset: { type: "audio" | "silence"; src: string };
  start: number;
  length: number;
  source_start?: number;
  source_end?: number;
  playback_rate?: number;
  duration_mode?: DurationMode;
  estimated_length?: number;
  actual_length?: number;
  volume: number;
  after_clip_id?: string;
  gap_seconds?: number;
  timing?: Timing;
  audio?: AudioFX;
  ai?: AIAsset;
}

interface TextClipDraft {
  id: string;
  start: number;
  length: number;
  asset: {
    type: "text";
    text: string;
    font?: { family?: string; size?: number; weight?: number; color?: string; opacity?: number };
    style?: { letter_spacing?: number; line_height?: number; transform?: "none" | "uppercase" | "lowercase" | "capitalize"; wrap?: boolean; auto_size?: boolean; max_width?: number; max_height?: number; min_font_size?: number; padding?: number; safe_area?: number };
    stroke?: { color?: string; width?: number; opacity?: number };
    shadow?: { color?: string; offset_x?: number; offset_y?: number; blur?: number; opacity?: number };
    align?: { horizontal?: "left" | "center" | "right"; vertical?: "top" | "center" | "bottom" };
  };
  position?: { x?: string; y?: string; anchor?: "top-left" | "top" | "top-right" | "left" | "center" | "right" | "bottom-left" | "bottom" | "bottom-right" };
  animation?: {
    in?: { preset?: TextAnimationPreset; duration?: number; easing?: string };
    out?: { preset?: TextAnimationPreset; duration?: number; easing?: string };
  };
}

interface OutputDraft {
  format: OutputFormat;
  resolution: "sd" | "hd" | "fullhd" | "4k";
  aspect: Aspect;
  fps: 24 | 25 | 30 | 60;
}

interface DraftState {
  name: string;
  clips: ClipDraft[];
  visualTrackOrder?: string[];
  audioClips: AudioClipDraft[];
  textClips: TextClipDraft[];
  soundtrack: { src: string; volume: number; timing?: Timing; ai?: AIAsset } | null;
  markers: TimelineMarker[];
  background: string;
  output: OutputDraft;
}

interface ResolvedAsset {
  src: string;
  url: string;
  kind: "video" | "image" | "audio";
}

interface StorageFile {
  id: number;
  name: string;
  folder?: string;
  content_type?: string;
  size_bytes?: number;
}

interface MediaHistoryGeneration {
  id: number;
  kind: string;
  prompt: string;
  model?: string;
  size?: string;
  duration_ms?: number;
  storage_ids?: number[];
  cache_key?: string;
  status?: string;
  extra_json?: string;
  request_json?: string;
  estimated_duration_seconds?: number;
  actual_duration_seconds?: number;
}

type Tab = "timeline" | "json" | "outputs";
type AssetPickerTarget = { kind: "clip"; clipId: string } | { kind: "audio"; clipId: string } | { kind: "soundtrack" } | { kind: "reference"; clipId: string };

const TEXT_ANIMATIONS: TextAnimationPreset[] = ["none", "fade", "fade_up", "fade_down", "slide_left", "slide_right", "scale_pop", "typewriter", "word_by_word"];

interface DraftExample {
  id: string;
  name: string;
  description: string;
  draft: DraftState;
}

const DEFAULT_DRAFT: DraftState = {
  name: "",
  background: "#000000",
  clips: [],
  visualTrackOrder: ["visual-1"],
  audioClips: [],
  textClips: [],
  markers: [],
  soundtrack: null,
  output: { format: "mp4", resolution: "hd", aspect: "16:9", fps: 30 },
};

function cloneDefault(): DraftState {
  return JSON.parse(JSON.stringify(DEFAULT_DRAFT));
}

function cloneDraft(draft: DraftState): DraftState {
  return JSON.parse(JSON.stringify(draft));
}

function renderSrc(r: RenderRow | null | undefined): string {
  if (!r) return "";
  if (r.storage_url) return platformMediaURL(r.storage_url, window.location.origin);
  if (r.local_cache_url) return r.local_cache_url;
  return "";
}

function pauseAllPanelMedia() {
  if (typeof document === "undefined") return;
  document.querySelectorAll("video,audio").forEach((node) => {
    try {
      (node as HTMLMediaElement).pause();
    } catch {
      // Best-effort cleanup before switching preview owners.
    }
  });
}

function formatCost(n: number): string {
  if (!n || n <= 0) return "";
  if (n >= 0.01) return "$" + n.toFixed(2);
  return "$" + n.toFixed(4);
}

function formatTime(seconds: number): string {
  const safe = Math.max(0, seconds || 0);
  const m = Math.floor(safe / 60);
  const s = Math.floor(safe % 60);
  return `${m}:${String(s).padStart(2, "0")}`;
}

function estimateSpeechSeconds(script: string): number {
  const words = script.trim().split(/\s+/).filter(Boolean).length;
  if (!words) return 0;
  return Math.max(5, Number((words / 2.5).toFixed(1)));
}

function defaultDurationMode(kind: MediaKind | undefined): DurationMode {
  if (kind === "audio_tts") return "fit_generated_reflow";
  if (kind === "avatar") return "fit_generated_keep_start";
  return "fixed_trim_pad";
}

function estimateForAI(ai: AIAsset | undefined): number {
  if (!ai) return 0;
  if (ai.actual_duration_seconds && ai.actual_duration_seconds > 0) return ai.actual_duration_seconds;
  if (ai.estimated_duration_seconds && ai.estimated_duration_seconds > 0) return ai.estimated_duration_seconds;
  if (ai.media_kind === "audio_tts" || ai.media_kind === "avatar") return estimateSpeechSeconds(ai.prompt);
  return ai.duration || 0;
}

function applyAIDuration<T extends { length: number; duration_mode?: DurationMode; estimated_length?: number; actual_length?: number; ai?: AIAsset }>(clip: T): T {
  if (!clip.ai) return clip;
  const estimated = estimateForAI(clip.ai);
  const actual = clip.ai.actual_duration_seconds || clip.actual_length || 0;
  const mode = clip.duration_mode || defaultDurationMode(clip.ai.media_kind);
  const length = fitsGenerated(mode)
    ? Math.max(0.1, actual || estimated || clip.length)
    : Math.max(0.1, clip.length || estimated || clip.ai.duration || 1);
  return {
    ...clip,
    duration_mode: mode,
    estimated_length: clip.estimated_length || estimated || undefined,
    actual_length: clip.actual_length || actual || undefined,
    length,
  };
}

function isAudioFormat(format: string | undefined): boolean {
  return ["mp3", "wav", "m4a", "aac"].includes(String(format || "").toLowerCase());
}

function durationOf(clips: ClipDraft[]): number {
  return clips.reduce((max, c) => Math.max(max, Math.max(0, Number(c.start) || 0) + Math.max(0.1, Number(c.length) || 0)), 0);
}

function durationOfAudio(clips: AudioClipDraft[]): number {
  return clips.reduce((max, c) => Math.max(max, Math.max(0, Number(c.start) || 0) + Math.max(0.1, Number(c.length) || 0)), 0);
}

function durationOfText(clips: TextClipDraft[]): number {
  return clips.reduce((max, c) => Math.max(max, Math.max(0, Number(c.start) || 0) + Math.max(0.1, Number(c.length) || 0)), 0);
}

function durationOfDraft(draft: DraftState): number {
  return Math.max(durationOf(draft.clips), durationOfAudio(draft.audioClips), durationOfText(draft.textClips));
}

function normalizeClips(clips: ClipDraft[]): ClipDraft[] {
  const groups = new Map<string, ClipDraft[]>();
  for (const clip of clips) {
    const trackID = clip.track_id || "visual-1";
    const group = groups.get(trackID) || [];
    group.push(clip);
    groups.set(trackID, group);
  }
  const implicitTracks = new Set<string>();
  for (const [trackID, group] of groups) {
    if (group.length > 1 && group.every((clip) => Math.abs(Number(clip.start) || 0) < 0.001)) implicitTracks.add(trackID);
  }
  const cursors = new Map<string, number>();
  return clips.map((clip, i) => {
    const conformed = applyAIDuration(clip);
    const length = Math.max(0.1, Number(conformed.length) || 1);
    const trackID = clip.track_id || "visual-1";
    const cursor = cursors.get(trackID) || 0;
    const start = implicitTracks.has(trackID) ? cursor : Math.max(0, Number(clip.start) || 0);
    const next = {
      ...conformed,
      id: clip.id || `clip-${i + 1}-${Date.now()}`,
      track_id: trackID,
      start: Number(start.toFixed(3)),
      length,
      asset: {
        type: (clip.asset?.type === "image" ? "image" : "video") as AssetType,
        src: clip.asset?.src || "",
      },
      ai: clip.ai,
    };
    cursors.set(trackID, Math.max(cursor, start + length));
    return next;
  });
}

function normalizeAudioClips(clips: AudioClipDraft[]): AudioClipDraft[] {
  return clips.map((clip, i) => {
    const conformed = applyAIDuration(clip);
    const silence = clip.asset?.type === "silence";
    return {
      ...conformed,
      id: clip.id || `audio-${i + 1}-${Date.now()}`,
      start: Math.max(0, Number(clip.start) || 0),
      length: Math.max(0.1, Number(conformed.length) || 1),
      volume: Math.max(0, Math.min(1, Number(clip.volume) || 1)),
      after_clip_id: clip.after_clip_id || undefined,
      gap_seconds: Math.max(0, Number(clip.gap_seconds) || 0) || undefined,
      audio: clip.audio,
      asset: { type: silence ? "silence" : "audio", src: silence ? "" : (clip.asset?.src || "") },
      ai: clip.ai,
    };
  });
}

function normalizeTextClips(clips: TextClipDraft[]): TextClipDraft[] {
  return clips.map((clip, i) => ({
    ...clip,
    id: clip.id || `text-${i + 1}-${Date.now()}`,
    start: Math.max(0, Number(clip.start) || 0),
    length: Math.max(0.1, Number(clip.length) || 3),
    asset: {
      type: "text",
      text: String(clip.asset?.text || ""),
      font: {
        size: Number(clip.asset?.font?.size) || 64,
        color: clip.asset?.font?.color || "#ffffff",
        weight: Number(clip.asset?.font?.weight) || 800,
        opacity: clip.asset?.font?.opacity,
        family: clip.asset?.font?.family,
      },
      style: clip.asset?.style,
      stroke: {
        color: clip.asset?.stroke?.color || "#000000",
        width: Number(clip.asset?.stroke?.width ?? 3),
        opacity: clip.asset?.stroke?.opacity,
      },
      shadow: clip.asset?.shadow,
      align: {
        horizontal: clip.asset?.align?.horizontal || "center",
        vertical: clip.asset?.align?.vertical || "center",
      },
    },
    position: clip.position,
    animation: clip.animation || { in: { preset: "fade_up", duration: 0.6 }, out: { preset: "fade", duration: 0.35 } },
  }));
}

function prettyJSON(raw: string, fallback: string): string {
  try {
    return JSON.stringify(JSON.parse(raw || "{}"), null, 2);
  } catch {
    return fallback;
  }
}

function visualTracks(tracks: any[]): any[] {
  if (!Array.isArray(tracks)) return [];
  return tracks.filter((track) => {
    const kind = String(track?.type || "visual").toLowerCase();
    return kind !== "audio" && kind !== "sound" && kind !== "music" && kind !== "voice" && kind !== "sfx" &&
      kind !== "overlay" && kind !== "text" && kind !== "title" && kind !== "titles" && kind !== "subtitle" && kind !== "subtitles";
  });
}

function visualTrackIDs(draft: DraftState): string[] {
  const found = Array.from(new Set(draft.clips.map((clip) => clip.track_id || "visual-1")));
  const ordered = (draft.visualTrackOrder || []).filter((id) => found.includes(id));
  for (const id of found) if (!ordered.includes(id)) ordered.push(id);
  return ordered.length ? ordered : ["visual-1"];
}

function endOfVisualTrack(clips: ClipDraft[], trackID: string): number {
  return clips
    .filter((clip) => (clip.track_id || "visual-1") === trackID)
    .reduce((max, clip) => Math.max(max, clip.start + clip.length), 0);
}

function audioTracks(tracks: any[]): any[] {
  if (!Array.isArray(tracks)) return [];
  return tracks.filter((track) => {
    const kind = String(track?.type || "").toLowerCase();
    if (kind === "audio" || kind === "sound" || kind === "music" || kind === "voice" || kind === "sfx") return true;
    if (kind) return false;
    const clips = Array.isArray(track?.clips) ? track.clips : [];
    return clips.length > 0 && clips.every((clip: any) => clip?.asset?.type === "audio" || ["music", "audio_tts", "audio_sfx"].includes(clip?.ai?.media_kind));
  });
}

function textTracks(tracks: any[]): any[] {
  if (!Array.isArray(tracks)) return [];
  return tracks.filter((track) => {
    const kind = String(track?.type || "").toLowerCase();
    return kind === "overlay" || kind === "text" || kind === "title" || kind === "titles" || kind === "subtitle" || kind === "subtitles";
  });
}

function parseComposition(c: Composition | null): DraftState {
  if (!c) return cloneDefault();
  const draft = cloneDefault();
  draft.name = c.name || "";
  try {
    const edit = JSON.parse(c.edit_json || "{}");
    const timeline = edit.timeline || {};
    draft.background = timeline.background || draft.background;
    draft.markers = Array.isArray(timeline.markers)
      ? timeline.markers.map((marker: any, index: number) => ({
          id: String(marker.id || `marker-${index + 1}`),
          time: Math.max(0, Number(marker.time) || 0),
          type: String(marker.type || "event"),
          label: String(marker.label || "") || undefined,
          value: marker.value,
          duration: Math.max(0, Number(marker.duration) || 0) || undefined,
          region: marker.region,
          meta: marker.meta,
        }))
      : [];
    const visuals = visualTracks(timeline.tracks || []);
    draft.visualTrackOrder = visuals.map((track: any, i: number) => String(track?.id || `visual-${i + 1}`));
    const clips = visuals.flatMap((track: any, trackIndex: number) => {
      const trackID = String(track?.id || `visual-${trackIndex + 1}`);
      return (Array.isArray(track?.clips) ? track.clips : []).map((clip: any, clipIndex: number) => ({ clip, trackID, clipIndex }));
    });
    if (clips.length) {
      draft.clips = normalizeClips(clips.map(({ clip, trackID, clipIndex }: any) => ({
        id: String(clip.uid || `${trackID}-clip-${clipIndex + 1}`),
        track_id: trackID,
        section_id: clip.section_id,
        group_id: clip.group_id,
        asset: {
          type: clip.asset?.type === "image" ? "image" : "video",
          src: String(clip.asset?.src || ""),
        },
        start: Number(clip.start) || 0,
        length: Number(clip.length) || 1,
        source_start: Number(clip.source_start || 0) || undefined,
        source_end: Number(clip.source_end || 0) || undefined,
        playback_rate: Number(clip.playback_rate || 0) || undefined,
        crop: clip.crop,
        transform: clip.transform,
        source_audio: clip.source_audio,
        duration_mode: clip.duration_mode || defaultDurationMode(clip.ai?.media_kind),
        estimated_length: Number(clip.estimated_length || clip.ai?.estimated_duration_seconds || 0) || undefined,
        actual_length: Number(clip.actual_length || clip.ai?.actual_duration_seconds || 0) || undefined,
        timing: clip.timing,
        transition: {
          in: clip.transition?.in || "none",
          out: clip.transition?.out || "none",
        },
        fit: clip.fit,
        width: clip.width,
        height: clip.height,
        scale: clip.scale,
        opacity: clip.opacity,
        offset: clip.offset,
        layout: clip.layout,
        z_index: clip.z_index,
        border_radius: clip.border_radius,
        shadow: clip.shadow,
        text: clip.text?.body ? {
          body: String(clip.text.body || ""),
          position: clip.text.position || "bottom",
          font_size: Number(clip.text.font_size) || 32,
          color: clip.text.color || "#ffffff",
        } : undefined,
        ai: clip.ai,
      })));
    }
    const audio = audioTracks(timeline.tracks || []).flatMap((track: any) => Array.isArray(track?.clips) ? track.clips : []);
    if (audio.length) {
      draft.audioClips = normalizeAudioClips(audio.map((clip: any, i: number) => ({
        id: String(clip.uid || `audio-${i + 1}`),
        section_id: clip.section_id,
        group_id: clip.group_id,
        asset: { type: clip.asset?.type === "silence" ? "silence" : "audio", src: String(clip.asset?.src || "") },
        start: Number(clip.start) || 0,
        length: Number(clip.length ?? clip.duration) || 1,
        source_start: Number(clip.source_start || 0) || undefined,
        source_end: Number(clip.source_end || 0) || undefined,
        playback_rate: Number(clip.playback_rate || 0) || undefined,
        duration_mode: clip.duration_mode || defaultDurationMode(clip.ai?.media_kind),
        estimated_length: Number(clip.estimated_length || clip.ai?.estimated_duration_seconds || 0) || undefined,
        actual_length: Number(clip.actual_length || clip.ai?.actual_duration_seconds || 0) || undefined,
        volume: Number(clip.volume) || 1,
        after_clip_id: clip.after_clip_id,
        gap_seconds: Number(clip.gap_seconds || 0) || undefined,
        timing: clip.timing,
        audio: clip.audio,
        ai: clip.ai,
      })));
    }
    const text = textTracks(timeline.tracks || []).flatMap((track: any) => Array.isArray(track?.clips) ? track.clips : []);
    if (text.length) {
      draft.textClips = normalizeTextClips(text.map((clip: any, i: number) => ({
        id: String(clip.uid || `text-${i + 1}`),
        start: Number(clip.start) || 0,
        length: Number(clip.length ?? clip.duration) || 3,
        asset: {
          type: "text",
          text: String(clip.asset?.text || clip.text?.body || ""),
          font: clip.asset?.font || {
            size: Number(clip.text?.font_size) || 64,
            color: clip.text?.color || "#ffffff",
            weight: 800,
          },
          style: clip.asset?.style,
          stroke: clip.asset?.stroke,
          shadow: clip.asset?.shadow,
          align: clip.asset?.align,
        },
        position: clip.position,
        animation: clip.animation,
      })));
    }
    if (timeline.soundtrack?.src) {
      draft.soundtrack = {
        src: String(timeline.soundtrack.src),
        volume: Number(timeline.soundtrack.volume ?? 1),
        timing: timeline.soundtrack.timing,
        ai: timeline.soundtrack.ai,
      };
    } else if (timeline.soundtrack?.ai) {
      draft.soundtrack = {
        src: String(timeline.soundtrack.src || ""),
        volume: Number(timeline.soundtrack.volume ?? 1),
        timing: timeline.soundtrack.timing,
        ai: timeline.soundtrack.ai,
      };
    }
  } catch {}
  try {
    const output = JSON.parse(c.output_json || "{}");
    draft.output = {
      format: ["mp4", "mp3", "wav", "m4a", "aac"].includes(output.format) ? output.format : "mp4",
      resolution: ["sd", "hd", "fullhd", "4k"].includes(output.resolution) ? output.resolution : "hd",
      aspect: ["16:9", "9:16", "1:1", "4:3"].includes(output.aspect) ? output.aspect : "16:9",
      fps: [24, 25, 30, 60].includes(output.fps) ? output.fps : 30,
    };
  } catch {}
  return draft;
}

function draftToBody(draft: DraftState): Record<string, unknown> {
  const clips = normalizeClips(draft.clips).map((clip) => {
    const out: any = {
      uid: clip.id,
      asset: { type: clip.asset.type, src: clip.asset.src.trim() },
      start: clip.start,
      length: clip.length,
    };
    if (clip.section_id) out.section_id = clip.section_id;
    if (clip.group_id) out.group_id = clip.group_id;
    if (clip.source_audio) out.source_audio = clip.source_audio;
    if (clip.source_start) out.source_start = clip.source_start;
    if (clip.source_end) out.source_end = clip.source_end;
    if (clip.playback_rate && clip.playback_rate !== 1) out.playback_rate = clip.playback_rate;
    if (clip.crop) out.crop = clip.crop;
    if (clip.transform) out.transform = clip.transform;
    if (clip.ai) out.ai = clip.ai;
    if (clip.duration_mode) out.duration_mode = clip.duration_mode;
    if (clip.estimated_length) out.estimated_length = clip.estimated_length;
    if (clip.actual_length) out.actual_length = clip.actual_length;
    if (clip.timing) out.timing = clip.timing;
    if ((clip.transition?.in && clip.transition.in !== "none") || (clip.transition?.out && clip.transition.out !== "none")) {
      out.transition = {
        in: clip.transition?.in || "none",
        out: clip.transition?.out || "none",
      };
    }
    if (clip.fit) out.fit = clip.fit;
    if (clip.width) out.width = clip.width;
    if (clip.height) out.height = clip.height;
    if (clip.scale) out.scale = clip.scale;
    if (clip.opacity !== undefined) out.opacity = clip.opacity;
    if (clip.offset) out.offset = clip.offset;
    if (clip.layout) out.layout = clip.layout;
    if (clip.z_index) out.z_index = clip.z_index;
    if (clip.border_radius) out.border_radius = clip.border_radius;
    if (clip.shadow) out.shadow = clip.shadow;
    if (clip.text?.body?.trim()) {
      out.text = {
        body: clip.text.body,
        position: clip.text.position || "bottom",
        font_size: clip.text.font_size || 32,
        color: clip.text.color || "#ffffff",
      };
    }
    out.__track_id = clip.track_id || "visual-1";
    return out;
  });
  const audioClips = normalizeAudioClips(draft.audioClips).map((clip) => {
    const out: any = {
      uid: clip.id,
      asset: { type: clip.asset.type, src: clip.asset.type === "silence" ? "" : clip.asset.src.trim() },
      start: clip.start,
      length: clip.length,
      volume: Math.max(0, Math.min(1, Number(clip.volume) || 1)),
    };
    if (clip.section_id) out.section_id = clip.section_id;
    if (clip.group_id) out.group_id = clip.group_id;
    if (clip.ai) out.ai = clip.ai;
    if (clip.source_start) out.source_start = clip.source_start;
    if (clip.source_end) out.source_end = clip.source_end;
    if (clip.playback_rate && clip.playback_rate !== 1) out.playback_rate = clip.playback_rate;
    if (clip.duration_mode) out.duration_mode = clip.duration_mode;
    if (clip.estimated_length) out.estimated_length = clip.estimated_length;
    if (clip.actual_length) out.actual_length = clip.actual_length;
    if (clip.after_clip_id) out.after_clip_id = clip.after_clip_id;
    if (clip.gap_seconds) out.gap_seconds = clip.gap_seconds;
    if (clip.timing) out.timing = clip.timing;
    if (clip.audio) out.audio = clip.audio;
    return out;
  });
  const textClips = normalizeTextClips(draft.textClips).filter((clip) => clip.asset.text.trim()).map((clip) => ({
    uid: clip.id,
    asset: clip.asset,
    start: clip.start,
    length: clip.length,
    position: clip.position,
    animation: clip.animation,
  }));
  const tracks: any[] = [];
  const groupedVisuals = new Map<string, any[]>();
  for (const clip of clips) {
    const trackID = String(clip.__track_id || "visual-1");
    delete clip.__track_id;
    const group = groupedVisuals.get(trackID) || [];
    group.push(clip);
    groupedVisuals.set(trackID, group);
  }
  for (const trackID of visualTrackIDs(draft)) {
    const trackClips = groupedVisuals.get(trackID);
    if (trackClips?.length) tracks.push({ id: trackID, type: "visual", clips: trackClips });
  }
  if (textClips.length) tracks.push({ type: "overlay", clips: textClips });
  if (audioClips.length) tracks.push({ type: "audio", clips: audioClips });
  const body: Record<string, unknown> = {
    name: draft.name,
    tracks,
    background: draft.background || "#000000",
    markers: draft.markers,
    output: draft.output,
  };
  if (draft.soundtrack?.src?.trim() || draft.soundtrack?.ai) {
    body.soundtrack = {
      src: draft.soundtrack.src.trim(),
      volume: Math.max(0, Math.min(1, Number(draft.soundtrack.volume) || 1)),
      timing: draft.soundtrack.timing,
      ai: draft.soundtrack.ai,
    };
  }
  return body;
}

function bodyFromEditorJSON(name: string, editText: string, outputText: string): Record<string, unknown> {
  const edit = JSON.parse(editText || "{}");
  const output = JSON.parse(outputText || "{}");
  if (isV2CompositionJSON(editText)) {
    return { name, spec: edit, output };
  }
  const timeline = edit.timeline || {};
  return {
    name,
    tracks: Array.isArray(timeline.tracks) ? timeline.tracks : [],
    soundtrack: timeline.soundtrack,
    background: timeline.background,
    markers: timeline.markers,
    output,
  };
}

function editJSONFromDraft(draft: DraftState): string {
  const body = draftToBody(draft);
  return JSON.stringify({
    timeline: {
      tracks: body.tracks,
      soundtrack: body.soundtrack,
      background: body.background,
      markers: body.markers,
    },
  }, null, 2);
}

function outputJSONFromDraft(draft: DraftState): string {
  return JSON.stringify(draft.output, null, 2);
}

function isV2CompositionJSON(raw?: string): boolean {
  if (!raw) return false;
  try {
    const parsed = JSON.parse(raw);
    return parsed?.version === "composer/v2" || Array.isArray(parsed?.scenes) || Array.isArray(parsed?.assets) || Array.isArray(parsed?.audio);
  } catch {
    return false;
  }
}

function hasProceduralClipsJSON(raw?: string): boolean {
  if (!raw) return false;
  try {
    const parsed = JSON.parse(raw);
    return (parsed?.timeline?.tracks || []).some((track: any) =>
      (track?.clips || []).some((clip: any) => !!clip?.asset?.procedure),
    );
  } catch {
    return false;
  }
}

function activeClipAt(clips: ClipDraft[], seconds: number): ClipDraft | null {
  const normalized = normalizeClips(clips);
  if (normalized.length === 0) return null;
  return normalized.find((clip) => seconds >= clip.start && seconds < clip.start + clip.length) || normalized[normalized.length - 1] || null;
}

function aspectRatio(aspect: Aspect): string {
  switch (aspect) {
    case "9:16": return "9 / 16";
    case "1:1": return "1 / 1";
    case "4:3": return "4 / 3";
    default: return "16 / 9";
  }
}

function previewFrameMaxWidth(aspect: Aspect): string {
  switch (aspect) {
    case "9:16": return "360px";
    case "1:1": return "620px";
    case "4:3": return "760px";
    default: return "960px";
  }
}

function assetTypeFromFile(file: StorageFile): AssetType {
  return storageFileKind(file) === "image" ? "image" : "video";
}

function storageFileKind(file: StorageFile): "video" | "image" | "audio" {
  const ct = (file.content_type || "").toLowerCase();
  const name = (file.name || "").toLowerCase();
  if (ct.startsWith("image/") || /\.(png|jpe?g|webp|gif|avif)$/.test(name)) return "image";
  if (ct.startsWith("audio/") || /\.(mp3|wav|m4a|aac|flac)$/.test(name)) return "audio";
  return "video";
}

function fileSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return "";
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function defaultAI(kind: MediaKind, aspect: Aspect): AIAsset {
  return {
    media_kind: kind,
    prompt: "",
    size: kind === "image" ? imageSizeForAspect(aspect) : undefined,
    duration: kind === "image" ? undefined : kind === "music" ? 30 : 5,
    aspect: kind === "video" || kind === "avatar" ? aspect : undefined,
    options: defaultOptionsForAI(kind),
    cache_policy: "reuse",
    status: "draft",
  };
}

function defaultOptionsForAI(kind: MediaKind): Record<string, unknown> | undefined {
  if (kind !== "audio_tts") return undefined;
  return {
    voice_settings: {
      stability: 0.85,
      similarity_boost: 0.95,
      style: 0,
      use_speaker_boost: true,
    },
  };
}

function withDefaultAIOptions(ai: AIAsset): AIAsset {
  if (ai.media_kind !== "audio_tts") return ai;
  const options = ai.options || {};
  const defaults = (defaultOptionsForAI("audio_tts")?.voice_settings || {}) as Record<string, unknown>;
  const settings = options.voice_settings && typeof options.voice_settings === "object" && !Array.isArray(options.voice_settings)
    ? options.voice_settings as Record<string, unknown>
    : {};
  return {
    ...ai,
    options: {
      ...options,
      voice_settings: { ...defaults, ...settings },
    },
  };
}

function imageSizeForAspect(aspect: Aspect): string {
  switch (aspect) {
    case "9:16":
      return "720x1280";
    case "1:1":
      return "1024x1024";
    case "4:3":
      return "1024x768";
    default:
      return "1280x720";
  }
}

function exampleAI(kind: MediaKind, prompt: string, aspect: Aspect, duration?: number): AIAsset {
  const ai = defaultAI(kind, aspect);
  ai.prompt = prompt;
  if (duration) {
    ai.duration = duration;
    ai.estimated_duration_seconds = duration;
  }
  return withDurationEstimate(ai);
}

function composerExamples(): DraftExample[] {
  const voiceOne = "Welcome to this quick generated audio example.";
  const voiceTwo = "This second generated voice starts after a deliberate pause.";
  const voiceOneLength = estimateSpeechSeconds(voiceOne);
  const voiceTwoLength = estimateSpeechSeconds(voiceTwo);
  return [
    {
      id: "ai-voice-gap",
      name: "AI voice, silence, AI voice",
      description: "MP3 with two TTS clips and a 5 second gap.",
      draft: {
        ...cloneDefault(),
        name: "AI voice with silence gap",
        clips: [],
        audioClips: [
          {
            id: "voice-1",
            asset: { type: "audio", src: "" },
            start: 0,
            length: voiceOneLength,
            duration_mode: "fit_generated_reflow",
            estimated_length: voiceOneLength,
            volume: 1,
            ai: exampleAI("audio_tts", voiceOne, "16:9", voiceOneLength),
          },
          {
            id: "voice-2",
            asset: { type: "audio", src: "" },
            start: voiceOneLength + 5,
            length: voiceTwoLength,
            duration_mode: "fit_generated_reflow",
            estimated_length: voiceTwoLength,
            volume: 1,
            ai: exampleAI("audio_tts", voiceTwo, "16:9", voiceTwoLength),
          },
        ],
        soundtrack: null,
        output: { format: "mp3", resolution: "hd", aspect: "16:9", fps: 30 },
      },
    },
    {
      id: "ai-image-music",
      name: "AI image with AI music",
      description: "Short MP4 using generated image and background music.",
      draft: {
        ...cloneDefault(),
        name: "AI image with music",
        clips: [
          {
            id: "hero-image",
            asset: { type: "image", src: "" },
            start: 0,
            length: 8,
            duration_mode: "fixed_trim_pad",
            ai: exampleAI("image", "A clean cinematic product hero image on a modern studio desk", "16:9"),
            text: { body: "Product launch", position: "bottom", font_size: 36, color: "#ffffff" },
          },
        ],
        audioClips: [
          {
            id: "music-bed",
            asset: { type: "audio", src: "" },
            start: 0,
            length: 8,
            duration_mode: "fixed_trim_pad",
            estimated_length: 8,
            volume: 0.65,
            ai: exampleAI("music", "Minimal optimistic electronic background music for a product reveal", "16:9", 8),
          },
        ],
        soundtrack: null,
        output: { format: "mp4", resolution: "hd", aspect: "16:9", fps: 30 },
      },
    },
    {
      id: "avatar-explainer",
      name: "AI avatar explainer",
      description: "Talking-head avatar clip that fits generated duration.",
      draft: {
        ...cloneDefault(),
        name: "AI avatar explainer",
        clips: [
          {
            id: "avatar-1",
            asset: { type: "video", src: "" },
            start: 0,
            length: 7,
            duration_mode: "fit_generated_keep_start",
            estimated_length: 7,
            ai: exampleAI("avatar", "Hi, this is an example avatar video generated from a short script.", "16:9", 7),
          },
        ],
        audioClips: [],
        soundtrack: null,
        output: { format: "mp4", resolution: "hd", aspect: "16:9", fps: 30 },
      },
    },
  ];
}

function withDurationEstimate(ai: AIAsset): AIAsset {
  ai = withDefaultAIOptions(ai);
  const estimate = estimateForAI(ai);
  if (estimate <= 0) return ai;
  return { ...ai, estimated_duration_seconds: ai.estimated_duration_seconds || estimate };
}

function aiSourceImages(ai: Pick<AIAsset, "source_image" | "source_images"> | undefined): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  const add = (value: string | undefined) => {
    const ref = String(value || "").trim();
    if (!ref || seen.has(ref)) return;
    seen.add(ref);
    out.push(ref);
  };
  for (const ref of ai?.source_images || []) add(ref);
  add(ai?.source_image);
  return out;
}

function parseJSONRecord(raw: string | undefined): Record<string, any> {
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : {};
  } catch {
    return {};
  }
}

function storageIDFromSrc(src: string | undefined): number {
  const match = String(src || "").trim().match(/^storage:(\d+)$/);
  return match ? Number(match[1]) : 0;
}

function aiFromGeneration(g: MediaHistoryGeneration, storageId: number): AIAsset {
  const extra = parseJSONRecord(g.extra_json);
  const req = parseJSONRecord(g.request_json);
  const opts = req.options && typeof req.options === "object" && !Array.isArray(req.options) ? req.options as Record<string, any> : {};
  const sourceImages = stringArray(extra.source_image_refs).length
    ? stringArray(extra.source_image_refs)
    : stringArray(req.source_images);
  const sourceImage = sourceImages[0] || String(extra.source_image_ref || req.source_image || "") || undefined;
  const kind = (g.kind || "audio_tts") as MediaKind;
  const status = g.status === "complete" || g.status === "completed" ? "ready" : (g.status || "ready");
  return {
    media_kind: kind,
    prompt: g.prompt || String(req.prompt || ""),
    model: g.model || String(req.model || "") || undefined,
    size: g.size || String(req.size || "") || undefined,
    duration: Number(req.duration || Math.round((g.duration_ms || 0) / 1000)) || undefined,
    aspect: String(extra.aspect || req.aspect || "") || undefined,
    voice: String(extra.voice || req.voice || "") || undefined,
    avatar: String(extra.avatar || req.avatar || "") || undefined,
    source_image: sourceImage,
    source_images: sourceImages.length ? sourceImages : sourceImage ? [sourceImage] : undefined,
    options: Object.keys(opts).length ? opts : undefined,
    cache_key: g.cache_key || undefined,
    cache_policy: "reuse",
    status: status as AIAsset["status"],
    generation_id: Number(g.id) || undefined,
    storage_id: storageId,
    estimated_duration_seconds: Number(g.estimated_duration_seconds || 0) || undefined,
    actual_duration_seconds: Number(g.actual_duration_seconds || 0) || undefined,
    error: "",
  };
}

function stringArray(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.map((item) => String(item || "").trim()).filter(Boolean);
}

function compositionNeedsAIEnrichment(c: Composition): boolean {
  try {
    const timeline = JSON.parse(c.edit_json || "{}").timeline || {};
    for (const track of timeline.tracks || []) {
      for (const clip of track.clips || []) {
        if (!clip.ai && storageIDFromSrc(clip.asset?.src) > 0) return true;
      }
    }
    if (timeline.soundtrack && !timeline.soundtrack.ai && storageIDFromSrc(timeline.soundtrack.src) > 0) return true;
  } catch {}
  return false;
}

function enrichEditJSONWithGenerations(editJSON: string, byStorage: Map<number, MediaHistoryGeneration>): string {
  if (!byStorage.size) return editJSON;
  try {
    const edit = JSON.parse(editJSON || "{}");
    const timeline = edit.timeline || {};
    let changed = false;
    for (const track of timeline.tracks || []) {
      for (const clip of track.clips || []) {
        if (clip.ai) continue;
        const storageId = storageIDFromSrc(clip.asset?.src);
        const gen = byStorage.get(storageId);
        if (!gen) continue;
        clip.ai = aiFromGeneration(gen, storageId);
        clip.duration_mode = clip.duration_mode || defaultDurationMode(clip.ai.media_kind);
        clip.estimated_length = clip.estimated_length || clip.ai.estimated_duration_seconds;
        clip.actual_length = clip.actual_length || clip.ai.actual_duration_seconds;
        changed = true;
      }
    }
    if (timeline.soundtrack && !timeline.soundtrack.ai) {
      const storageId = storageIDFromSrc(timeline.soundtrack.src);
      const gen = byStorage.get(storageId);
      if (gen) {
        timeline.soundtrack.ai = aiFromGeneration(gen, storageId);
        changed = true;
      }
    }
    return changed ? JSON.stringify(edit) : editJSON;
  } catch {
    return editJSON;
  }
}

async function enrichCompositionsWithMediaStudio(projectId: string, rows: Composition[]): Promise<Composition[]> {
  if (!projectId || !rows.some(compositionNeedsAIEnrichment)) return rows;
  try {
    const url = `/api/apps/media-studio/generations?project_id=${encodeURIComponent(projectId)}&limit=200`;
    const res = await fetch(url, { credentials: "same-origin" });
    if (!res.ok) return rows;
    const data = await res.json();
    const generations: MediaHistoryGeneration[] = Array.isArray(data?.generations) ? data.generations : [];
    const byStorage = new Map<number, MediaHistoryGeneration>();
    for (const gen of generations) {
      for (const id of gen.storage_ids || []) {
        if (id > 0) byStorage.set(id, gen);
      }
    }
    if (!byStorage.size) return rows;
    return rows.map((row) => ({
      ...row,
      edit_json: enrichEditJSONWithGenerations(row.edit_json || "", byStorage),
    }));
  } catch {
    return rows;
  }
}

function fitsGenerated(mode: DurationMode | undefined): boolean {
  return mode === "fit_generated" || mode === "fit_generated_reflow";
}

export default function ComposerPanel({ projectId, installId }: NativePanelProps) {
  const [compositions, setCompositions] = useState<Composition[]>([]);
  const [selectedDetail, setSelectedDetail] = useState<Composition | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [bindings, setBindings] = useState<Bindings | null>(null);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [draft, setDraft] = useState<DraftState>(() => cloneDefault());
  const [selectedClipId, setSelectedClipId] = useState<string>("clip-1");
  const [executor, setExecutor] = useState<"auto" | "local" | "component">("auto");
  const [rendering, setRendering] = useState(false);
  const [status, setStatus] = useState<string>("");
  const [lightbox, setLightbox] = useState<RenderRow | null>(null);
  const [tab, setTab] = useState<Tab>("timeline");
  const [playhead, setPlayhead] = useState(0);
  const [timelineZoom, setTimelineZoom] = useState(1);
  const [playing, setPlaying] = useState(false);
  const [resolved, setResolved] = useState<Record<string, ResolvedAsset>>({});
  const [jsonEdit, setJsonEdit] = useState("");
  const [jsonOutput, setJsonOutput] = useState("");
  const [pickerTarget, setPickerTarget] = useState<AssetPickerTarget | null>(null);
  const [storageFiles, setStorageFiles] = useState<StorageFile[]>([]);
  const [storageLoading, setStorageLoading] = useState(false);
  const [storageError, setStorageError] = useState("");
  const [aiBusy, setAIBusy] = useState("");
  const [libraryOpen, setLibraryOpen] = useState(() => window.innerWidth >= 1120);
  const [inspectorOpen, setInspectorOpen] = useState(() => window.innerWidth >= 1120);
  const editEpoch = useRef(0);
  const activeProject = useRef(projectId);
  activeProject.current = projectId;
  const draftRevision = useRef<number | undefined>(undefined);
  const savingRef = useRef(false);
  const renderBusy = useRef(false);
  const loadedDraftId = useRef<number | null>(null);
  const detailRequest = useRef(0);
  const resolvePending = useRef(new Set<string>());
  const [dirty, setDirty] = useState(false);
  // Set when a generation result lands; the result is then saved with the
  // composition so a reload does not bring back the draft clip.
  const autoSaveAfterAI = useRef(false);
  const undoStack = useRef<DraftState[]>([]);
  const redoStack = useRef<DraftState[]>([]);

  useEffect(() => {
    if (window.innerWidth < 1120) {
      setLibraryOpen(false);
      setInspectorOpen(false);
    }
  }, []);

  const selectedSummary = selectedId != null ? compositions.find((c) => c.id === selectedId) || null : null;
  const selected = selectedId != null && selectedDetail?.id === selectedId ? selectedDetail : selectedSummary;
  const selectedFull = selectedId != null && selectedDetail?.id === selectedId ? selectedDetail : null;
  const examples = useMemo(() => composerExamples(), []);
  const clips = useMemo(() => normalizeClips(draft.clips), [draft.clips]);
  const audioClips = useMemo(() => normalizeAudioClips(draft.audioClips), [draft.audioClips]);
  const textClips = useMemo(() => normalizeTextClips(draft.textClips), [draft.textClips]);
  const totalDuration = useMemo(() => Math.max(durationOf(clips), durationOfAudio(audioClips), durationOfText(textClips)), [clips, audioClips, textClips]);
  const selectedClip = clips.find((clip) => clip.id === selectedClipId) || (!selectedClipId ? clips[0] : null) || null;

  const load = useCallback(async () => {
    try {
      const res = await fetch(withProject(`${API}/compositions?summary=1&limit=100`, projectId), { credentials: "same-origin" });
      if (!res.ok) {
        setStatus(`Error: ${res.status}`);
        return;
      }
      const data = await res.json();
      setCompositions(data.compositions || []);
    } catch (e) {
      setStatus("Error: " + (e as Error).message);
    }
  }, [projectId]);

  const loadCompositionDetail = useCallback(async (id: number) => {
    const request = ++detailRequest.current;
    setDetailLoading(true);
    try {
      const res = await fetch(withProject(`${API}/composition/${id}`, projectId), { credentials: "same-origin" });
      if (!res.ok) {
        setStatus(`Error loading composition #${id}: ${res.status}`);
        return;
      }
      const row = await res.json();
      const [enriched] = await enrichCompositionsWithMediaStudio(projectId, [row]);
      const detail = enriched || row;
      if (request !== detailRequest.current) return;
      setSelectedDetail(detail);
      setCompositions((prev) => prev.map((c) => (c.id === detail.id ? { ...c, ...detail } : c)));
    } catch (e) {
      setStatus("Error: " + (e as Error).message);
    } finally {
      if (request === detailRequest.current) setDetailLoading(false);
    }
  }, [projectId]);

  const loadBindings = useCallback(async () => {
    try {
      const res = await fetch(withProject(`${API}/bindings`, projectId), { credentials: "same-origin" });
      if (!res.ok) return;
      const data = await res.json();
      setBindings(data);
    } catch {
      // Bindings are advisory; rendering still surfaces backend errors.
    }
  }, [projectId]);

  const openLightbox = useCallback((render: RenderRow) => {
    setPlaying(false);
    pauseAllPanelMedia();
    setLightbox(render);
  }, []);

  const closeLightbox = useCallback(() => {
    pauseAllPanelMedia();
    setLightbox(null);
  }, []);

  useEffect(() => {
    detailRequest.current++;
    loadedDraftId.current = null;
    setDraft(cloneDefault());
    setResolved({});
    setDirty(false);
    setSelectedDetail(null);
    setSelectedId(null);
    setPlaying(false);
    pauseAllPanelMedia();
    load();
    loadBindings();
  }, [load, loadBindings, projectId]);

  useEffect(() => {
    if (selectedId == null) {
      setSelectedDetail(null);
      return;
    }
    if (selectedDetail?.id !== selectedId) {
      loadCompositionDetail(selectedId);
    }
  }, [selectedId, selectedDetail?.id, loadCompositionDetail]);

  useEffect(() => {
    const render = selectedFull?.latest_render;
    if (selectedId == null || !render || ["complete", "failed", "cancelled"].includes(render.status)) return;
    const timer = window.setInterval(() => loadCompositionDetail(selectedId), 2500);
    return () => window.clearInterval(timer);
  }, [selectedId, selectedFull?.latest_render?.id, selectedFull?.latest_render?.status, loadCompositionDetail]);

  useEffect(() => {
    if (selectedId == null || !selectedFull || loadedDraftId.current === selectedId) return;
    loadedDraftId.current = selectedId;
    draftRevision.current = selectedFull.revision;
    setDirty(false);
    if (isV2CompositionJSON(selectedFull.edit_json || "") || hasProceduralClipsJSON(selectedFull.edit_json || "")) setTab("json");
    const next = parseComposition(selectedFull);
    undoStack.current = [];
    redoStack.current = [];
    setDraft(next);
    setSelectedClipId(next.clips[0]?.id || next.textClips[0]?.id || next.audioClips[0]?.id || "");
    setPlayhead(0);
    setPlaying(false);
    pauseAllPanelMedia();
    setJsonEdit(selectedFull ? prettyJSON(selectedFull.edit_json || "", editJSONFromDraft(next)) : editJSONFromDraft(next));
    setJsonOutput(selectedFull ? prettyJSON(selectedFull.output_json || "", outputJSONFromDraft(next)) : outputJSONFromDraft(next));
  }, [selectedId, selectedFull?.edit_json, selectedFull?.output_json]);

  useEffect(() => {
    if (!playing) return;
    let last = performance.now();
    const id = window.setInterval(() => {
      const now = performance.now();
      const elapsed = (now - last) / 1000;
      last = now;
      setPlayhead((t) => {
        const next = t + elapsed;
        if (next >= totalDuration) {
          setPlaying(false);
          return 0;
        }
        return next;
      });
    }, 100);
    return () => window.clearInterval(id);
  }, [playing, totalDuration]);

  useEffect(() => {
    const sources = Array.from(new Set([
      ...clips.map((clip) => clip.asset.src.trim()).filter(Boolean),
      ...audioClips.map((clip) => clip.asset.src.trim()).filter(Boolean),
      draft.soundtrack?.src?.trim() || "",
    ].filter(Boolean)));
    for (const src of sources) {
      const requestKey = `${projectId}:${src}`;
      if (resolved[src] || resolvePending.current.has(requestKey)) continue;
      if (src.startsWith("http://") || src.startsWith("https://")) {
        setResolved((prev) => ({ ...prev, [src]: { src, url: src, kind: src.match(/\.(png|jpe?g|webp|gif)(\?|$)/i) ? "image" : "video" } }));
        continue;
      }
      resolvePending.current.add(requestKey);
      fetch(withProject(`${API}/assets/resolve?src=${encodeURIComponent(src)}`, projectId), { credentials: "same-origin" })
        .then((r) => (r.ok ? r.json() : null))
        .then((asset) => {
          if (!asset?.url || activeProject.current !== projectId) return;
          setResolved((prev) => ({ ...prev, [src]: { ...asset, url: platformMediaURL(asset.url, window.location.origin) } }));
        })
        .catch(() => {})
        .finally(() => resolvePending.current.delete(requestKey));
    }
  }, [clips, audioClips, draft.soundtrack?.src, resolved, projectId]);

  const updateDraft = (fn: (draft: DraftState) => DraftState) => {
    editEpoch.current++;
    setDirty(true);
    setDraft((cur) => {
      const next = fn(cur);
      const normalized = { ...next, clips: normalizeClips(next.clips), audioClips: normalizeAudioClips(next.audioClips), textClips: normalizeTextClips(next.textClips) };
      if (JSON.stringify(cur) === JSON.stringify(normalized)) return cur;
      undoStack.current = [...undoStack.current.slice(-79), cloneDraft(cur)];
      redoStack.current = [];
      if (!isV2CompositionJSON(jsonEdit)) {
        setJsonEdit(editJSONFromDraft(normalized));
        setJsonOutput(outputJSONFromDraft(normalized));
      }
      return normalized;
    });
  };

  const restoreDraft = (next: DraftState) => {
    editEpoch.current++; setDirty(true);
    setDraft(next);
    setJsonEdit(editJSONFromDraft(next));
    setJsonOutput(outputJSONFromDraft(next));
    setSelectedClipId((id) => next.clips.some((clip) => clip.id === id) || next.audioClips.some((clip) => clip.id === id) || next.textClips.some((clip) => clip.id === id)
      ? id
      : next.clips[0]?.id || next.audioClips[0]?.id || next.textClips[0]?.id || "");
  };

  const undo = () => {
    const previous = undoStack.current.pop();
    if (!previous) return;
    redoStack.current.push(cloneDraft(draft));
    restoreDraft(previous);
    setStatus("Undid last edit.");
  };

  const redo = () => {
    const next = redoStack.current.pop();
    if (!next) return;
    undoStack.current.push(cloneDraft(draft));
    restoreDraft(next);
    setStatus("Redid edit.");
  };

  // The inspector is the only editing surface: adding or double-clicking a
  // clip selects it and makes sure the inspector is showing.
  const focusClip = (id: string) => {
    setSelectedClipId(id);
    setInspectorOpen(true);
  };

  const updateClip = (id: string, patch: Partial<ClipDraft>) => {
    updateDraft((cur) => ({
      ...cur,
      clips: cur.clips.map((clip) => clip.id === id ? { ...clip, ...patch } : clip),
    }));
  };

  const addClip = () => {
    const id = `clip-${Date.now()}`;
    updateDraft((cur) => {
      const trackID = cur.visualTrackOrder?.[0] || "visual-1";
      return {
        ...cur,
        clips: [...cur.clips, {
          id,
          track_id: trackID,
          asset: { type: "video", src: "" },
          start: endOfVisualTrack(cur.clips, trackID),
          length: 4,
          transition: { in: "none", out: "none" },
        }],
      };
    });
    setSelectedClipId(id);
  };

  const addAIVisualClip = (kind: "image" | "video" | "avatar") => {
    const id = `clip-${Date.now()}`;
    updateDraft((cur) => {
      const trackID = cur.visualTrackOrder?.[0] || "visual-1";
      return {
        ...cur,
        clips: [...cur.clips, {
          id,
          track_id: trackID,
          asset: { type: kind === "image" ? "image" : "video", src: "" },
          start: endOfVisualTrack(cur.clips, trackID),
          length: kind === "image" ? 4 : 5,
          duration_mode: defaultDurationMode(kind),
          transition: { in: "none", out: "none" },
          ai: defaultAI(kind, cur.output.aspect),
        }],
        output: { ...cur.output, format: "mp4" },
      };
    });
    focusClip(id);
  };

  const addClipFromFile = (file: StorageFile) => {
    const id = `clip-${Date.now()}`;
    const type = assetTypeFromFile(file);
    updateDraft((cur) => {
      const trackID = cur.visualTrackOrder?.[0] || "visual-1";
      return {
        ...cur,
        clips: [...cur.clips, {
          id,
          track_id: trackID,
          asset: { type, src: `storage:${file.id}` },
          start: endOfVisualTrack(cur.clips, trackID),
          length: type === "image" ? 4 : 6,
          transition: { in: "none", out: "none" },
        }],
      };
    });
    setSelectedClipId(id);
    setPickerTarget(null);
  };

  const deleteClip = (id: string) => {
    updateDraft((cur) => {
      const next = cur.clips.filter((clip) => clip.id !== id);
      return { ...cur, clips: next };
    });
    setSelectedClipId((cur) => clips.find((clip) => clip.id !== id)?.id || cur);
  };

  const moveClip = (id: string, dir: -1 | 1) => {
    updateDraft((cur) => {
      const next = [...cur.clips];
      const i = next.findIndex((clip) => clip.id === id);
      const j = i + dir;
      if (i < 0 || j < 0 || j >= next.length) return cur;
      [next[i], next[j]] = [next[j], next[i]];
      return { ...cur, clips: next };
    });
  };

  const addVisualLayer = () => {
    const stamp = Date.now();
    const trackID = `visual-layer-${stamp}`;
    const id = `clip-${stamp}`;
    updateDraft((cur) => ({
      ...cur,
      visualTrackOrder: [...(cur.visualTrackOrder || ["visual-1"]), trackID],
      clips: [...cur.clips, {
        id,
        track_id: trackID,
        asset: { type: "image", src: "" },
        start: Math.max(0, playhead),
        length: 5,
        layout: { fit: "cover", width: 0.32, anchor: "bottom-right", margin: 24, opacity: 1, border_radius: 8, shadow: true },
        transition: { in: "fade", out: "fade" },
      }],
    }));
    focusClip(id);
  };

  const duplicateSelectedClip = () => {
    const stamp = Date.now();
    const visual = draft.clips.find((clip) => clip.id === selectedClipId);
    const audio = draft.audioClips.find((clip) => clip.id === selectedClipId);
    const text = draft.textClips.find((clip) => clip.id === selectedClipId);
    if (visual) {
      const id = `clip-${stamp}`;
      updateDraft((cur) => ({ ...cur, clips: [...cur.clips, { ...cloneDraft({ ...DEFAULT_DRAFT, clips: [visual] }).clips[0], id, start: visual.start + visual.length }] }));
      setSelectedClipId(id);
    } else if (audio) {
      const id = `audio-${stamp}`;
      updateDraft((cur) => ({ ...cur, audioClips: [...cur.audioClips, { ...JSON.parse(JSON.stringify(audio)), id, start: audio.start + audio.length }] }));
      setSelectedClipId(id);
    } else if (text) {
      const id = `text-${stamp}`;
      updateDraft((cur) => ({ ...cur, textClips: [...cur.textClips, { ...JSON.parse(JSON.stringify(text)), id, start: text.start + text.length }] }));
      setSelectedClipId(id);
    }
  };

  const splitSelectedClip = () => {
    const splitAt = Number(playhead.toFixed(3));
    const split = <T extends { id: string; start: number; length: number; source_start?: number; source_end?: number; playback_rate?: number; transform?: ClipDraft["transform"]; timing?: Timing; duration_mode?: DurationMode }>(items: T[], prefix: string): T[] => {
      const index = items.findIndex((item) => item.id === selectedClipId);
      if (index < 0) return items;
      const source = items[index];
      if (splitAt <= source.start + 0.1 || splitAt >= source.start + source.length - 0.1) return items;
      const right = { ...JSON.parse(JSON.stringify(source)), id: `${prefix}-${Date.now()}`, start: splitAt, length: source.start + source.length - splitAt } as T;
      const left = { ...source, length: splitAt - source.start };
      const elapsed = splitAt - source.start;
      if (prefix !== "text") {
        right.source_start = (source.source_start ?? 0) + elapsed * (source.playback_rate || 1);
        left.source_end = right.source_start;
        // A manual split defines fixed durations, even for generated clips.
        left.timing = { ...source.timing, mode: "fixed" };
        right.timing = { ...source.timing, mode: "fixed" };
        left.duration_mode = right.duration_mode = "fixed_trim_pad";
      }
      if (source.transform?.keyframes?.length) {
        const atSplit = previewCameraAt(source.transform, elapsed);
        left.transform = { ...source.transform, keyframes: [...source.transform.keyframes.filter(k => k.time < elapsed), { time: elapsed, ...atSplit }] };
        right.transform = { ...atSplit, keyframes: source.transform.keyframes.filter(k => k.time > elapsed).map(k => ({ ...k, time: k.time - elapsed })) };
      }
      const next = [...items];
      next.splice(index, 1, left, right);
      setSelectedClipId(right.id);
      return next;
    };
    updateDraft((cur) => ({
      ...cur,
      clips: split(cur.clips, "clip"),
      audioClips: split(cur.audioClips, "audio"),
      textClips: split(cur.textClips, "text"),
    }));
  };

  const updateAudioClip = (id: string, patch: Partial<AudioClipDraft>) => {
    updateDraft((cur) => ({
      ...cur,
      audioClips: cur.audioClips.map((clip) => clip.id === id ? { ...clip, ...patch } : clip),
    }));
  };

  const updateTextClip = (id: string, patch: Partial<TextClipDraft>) => {
    updateDraft((cur) => ({
      ...cur,
      textClips: cur.textClips.map((clip) => clip.id === id ? { ...clip, ...patch, asset: patch.asset ? { ...clip.asset, ...patch.asset } : clip.asset } : clip),
    }));
  };

  const addTextClip = () => {
    const id = `text-${Date.now()}`;
    updateDraft((cur) => ({
      ...cur,
      textClips: [
        ...cur.textClips,
        {
          id,
          start: Math.max(0, playhead || 0),
          length: 4,
          asset: {
            type: "text",
            text: "CINEMATIC TITLE",
            font: { size: 72, color: "#ffffff", weight: 800 },
            style: { transform: "uppercase", letter_spacing: 2 },
            stroke: { color: "#000000", width: 4, opacity: 0.85 },
            shadow: { color: "#ff2f6d", offset_x: 0, offset_y: 2, opacity: 0.65 },
            align: { horizontal: "center", vertical: "center" },
          },
          animation: { in: { preset: "fade_up", duration: 0.6, easing: "ease_out" }, out: { preset: "fade", duration: 0.35 } },
        },
      ],
      output: { ...cur.output, format: "mp4" },
    }));
    focusClip(id);
  };

  const addAudioClip = (ai: boolean | MediaKind = true) => {
    const id = `audio-${Date.now()}`;
    const aiKind: MediaKind = typeof ai === "string" ? ai : "music";
    const withAI = Boolean(ai);
    updateDraft((cur) => ({
      ...cur,
      audioClips: [
        ...cur.audioClips,
        {
          id,
          asset: { type: "audio", src: "" },
          start: durationOfDraft(cur),
          length: withAI ? 30 : 8,
          duration_mode: withAI ? defaultDurationMode(aiKind) : undefined,
          volume: 1,
          ai: withAI ? defaultAI(aiKind, cur.output.aspect) : undefined,
        },
      ],
      output: cur.clips.length === 0 ? { ...cur.output, format: isAudioFormat(cur.output.format) ? cur.output.format : "mp3" } : cur.output,
    }));
    focusClip(id);
  };

  const addSilenceClip = () => {
    const id = `silence-${Date.now()}`;
    updateDraft((cur) => ({
      ...cur,
      audioClips: [
        ...cur.audioClips,
        {
          id,
          asset: { type: "silence", src: "" },
          start: durationOfDraft(cur),
          length: 5,
          volume: 1,
        },
      ],
      output: cur.clips.length === 0 ? { ...cur.output, format: isAudioFormat(cur.output.format) ? cur.output.format : "mp3" } : cur.output,
    }));
    focusClip(id);
  };

  const editGapAsSilence = (start: number, length: number) => {
    const id = `silence-${Date.now()}`;
    updateDraft((cur) => ({
      ...cur,
      audioClips: [
        ...cur.audioClips,
        {
          id,
          asset: { type: "silence", src: "" },
          start: Number(start.toFixed(3)),
          length: Math.max(0.1, Number(length.toFixed(3))),
          volume: 1,
        },
      ],
      output: cur.clips.length === 0 ? { ...cur.output, format: isAudioFormat(cur.output.format) ? cur.output.format : "mp3" } : cur.output,
    }));
    setPlayhead(start);
    focusClip(id);
  };

  const addAISoundtrack = () => {
    updateDraft((cur) => ({
      ...cur,
      soundtrack: {
        src: cur.soundtrack?.src || "",
        volume: cur.soundtrack?.volume ?? 0.7,
        ai: cur.soundtrack?.ai || defaultAI("music", cur.output.aspect),
      },
    }));
    focusClip("soundtrack");
    setStatus("Music added. Describe it, then generate now or let the render do it.");
  };

  const deleteAudioClip = (id: string) => {
    updateDraft((cur) => ({ ...cur, audioClips: cur.audioClips.filter((clip) => clip.id !== id) }));
  };

  const deleteTextClip = (id: string) => {
    updateDraft((cur) => ({ ...cur, textClips: cur.textClips.filter((clip) => clip.id !== id) }));
  };

  const save = async (): Promise<number | undefined> => {
    if (savingRef.current) { setStatus("Save already in progress."); return; }
    savingRef.current = true;
    const epoch = editEpoch.current;
    setStatus("Saving...");
    try {
      if (tab !== "json" && draft.clips.length === 0 && draft.audioClips.length === 0 && draft.textClips.length === 0) {
        setStatus("Add at least one clip before saving.");
        return;
      }
      const body = tab === "json" ? bodyFromEditorJSON(draft.name, jsonEdit, jsonOutput) : draftToBody(draft);
      if (!(body as any).spec && (!Array.isArray((body as any).tracks) || (body as any).tracks.length === 0)) {
        setStatus("Add at least one track before saving.");
        return;
      }
      if (selectedId != null && draftRevision.current) (body as any).expected_revision = draftRevision.current;
      const url = withProject(selectedId == null ? `${API}/composition/new` : `${API}/composition/${selectedId}`, projectId);
      const method = selectedId == null ? "POST" : "PUT";
      const res = await fetch(url, {
        method,
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const text = await res.text();
      if (!res.ok) {
        setStatus(`Save failed: ${res.status} ${text.slice(0, 300)}`);
        return;
      }
      const result = JSON.parse(text || "{}") as { id?: number; revision?: number };
      setStatus("Saved.");
      if (epoch === editEpoch.current) setDirty(false);
      await load();
      const id = result.id || selectedId || 0;
      draftRevision.current = result.revision;
      loadedDraftId.current = id;
      if (result.id) setSelectedId(result.id);
      if (id > 0) await loadCompositionDetail(id);
      return id || undefined;
    } catch (e) {
      setStatus("Save failed: " + (e as Error).message);
    } finally { savingRef.current = false; }
  };

  const applyJSON = () => {
    try {
      const edit = JSON.parse(jsonEdit);
      const output = JSON.parse(jsonOutput);
      if (isV2CompositionJSON(jsonEdit)) {
        setJsonEdit(JSON.stringify(edit, null, 2));
        setJsonOutput(JSON.stringify(output, null, 2));
        setStatus("Composer v2 JSON is valid. Save to persist it.");
        return;
      }
      const c: Composition = {
        id: selectedId || 0,
        name: draft.name,
        edit_json: JSON.stringify(edit),
        output_json: JSON.stringify(output),
        duration_seconds: 0,
        created_at: "",
        updated_at: "",
      };
      const next = parseComposition(c);
      setDraft(next);
      setSelectedClipId(next.clips[0]?.id || "");
      setPlayhead(0);
      setJsonEdit(JSON.stringify(edit, null, 2));
      setJsonOutput(JSON.stringify(output, null, 2));
      setStatus("JSON applied.");
    } catch (e) {
      setStatus("JSON error: " + (e as Error).message);
    }
  };

  const render = async () => {
    if (selectedId == null && tab !== "json" && draft.clips.length === 0 && draft.audioClips.length === 0 && draft.textClips.length === 0) {
      setStatus("Add at least one clip before rendering.");
      return;
    }
    if (tab !== "json") {
      const noPrompt = (item: any) => item?.ai && !String(item.ai.prompt || "").trim() && !item.asset?.src;
      if ([...draft.clips, ...draft.audioClips].some(noPrompt) || (draft.soundtrack?.ai && !String(draft.soundtrack.ai.prompt || "").trim() && !draft.soundtrack.src)) {
        setStatus("An AI clip has no prompt yet. Describe it, or delete the clip, before rendering.");
        return;
      }
    }
    if (renderBusy.current) return;
    renderBusy.current = true;
    const savedId = await save();
    if (!savedId) { renderBusy.current = false; return; }
    setRendering(true);
    setStatus("Rendering...");
    try {
      const body: Record<string, unknown> = { id: savedId, wait: false, expected_revision: draftRevision.current };
      if (executor !== "auto") body.executor = executor;
      const res = await fetch(withProject(`${API}/render`, projectId), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const text = await res.text();
      if (!res.ok) {
        setStatus(`Render failed: ${res.status} ${text.slice(0, 500)}`);
        return;
      }
      const result = JSON.parse(text);
      setStatus(`Render #${result.render_id} queued. AI generation and rendering will continue automatically.`);
      await load();
      if (selectedId) await loadCompositionDetail(selectedId);
    } catch (e) {
      setStatus("Error: " + (e as Error).message);
    } finally {
      renderBusy.current = false;
      setRendering(false);
    }
  };

  const deleteSelected = async () => {
    if (selectedId == null) return;
    if (!confirm(`Delete composition #${selectedId}?`)) return;
    const response = await fetch(withProject(`${API}/composition/${selectedId}`, projectId), { method: "DELETE", credentials: "same-origin" });
    if (!response.ok) { setStatus(`Delete failed: ${response.status}`); return; }
    setDraft(cloneDefault());
    loadedDraftId.current = null;
    setSelectedId(null);
    await load();
  };

  const loadExample = (example: DraftExample) => {
    if (savingRef.current || renderBusy.current) { setStatus("Wait for the current save or render submission to finish."); return; }
    if (dirty && !confirm("Discard unsaved changes?")) return;
    const next = JSON.parse(JSON.stringify(example.draft)) as DraftState;
    const normalized = { ...next, clips: normalizeClips(next.clips), audioClips: normalizeAudioClips(next.audioClips), textClips: normalizeTextClips(next.textClips) };
    detailRequest.current++;
    loadedDraftId.current = null;
    setDirty(true);
    undoStack.current = []; redoStack.current = [];
    setSelectedId(null);
    setDraft(normalized);
    setSelectedClipId(normalized.clips[0]?.id || normalized.textClips[0]?.id || normalized.audioClips[0]?.id || "");
    setPlayhead(0);
    setTab("timeline");
    setJsonEdit(editJSONFromDraft(normalized));
    setJsonOutput(outputJSONFromDraft(normalized));
    setStatus(`Loaded example: ${example.name}. Save it to create a composition.`);
  };

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      const editing = target?.matches("input, textarea, select, [contenteditable='true']");
      const mod = event.metaKey || event.ctrlKey;
      if (mod && event.key.toLowerCase() === "s") {
        event.preventDefault();
        void save();
        return;
      }
      if (event.key === "Escape") { setPickerTarget(null); closeLightbox(); return; }
      if (editing || lightbox || pickerTarget || target?.closest("button, a, [role='button']")) return;
      if (mod && event.key.toLowerCase() === "z") {
        event.preventDefault();
        event.shiftKey ? redo() : undo();
      } else if (mod && (event.key.toLowerCase() === "y")) {
        event.preventDefault();
        redo();
      } else if (mod && event.key.toLowerCase() === "d") {
        event.preventDefault();
        duplicateSelectedClip();
      } else if (event.key === " " && !mod) {
        event.preventDefault();
        setPlaying((value) => !value);
      } else if (event.key.toLowerCase() === "s" && !mod) {
        event.preventDefault();
        splitSelectedClip();
      } else if (event.key === "Delete" || event.key === "Backspace") {
        event.preventDefault();
        if (draft.clips.some((clip) => clip.id === selectedClipId)) deleteClip(selectedClipId);
        else if (draft.audioClips.some((clip) => clip.id === selectedClipId)) deleteAudioClip(selectedClipId);
        else if (draft.textClips.some((clip) => clip.id === selectedClipId)) deleteTextClip(selectedClipId);
      } else if (event.altKey && (event.key === "ArrowLeft" || event.key === "ArrowRight")) {
        event.preventDefault();
        const delta = (event.shiftKey ? 1 : 0.1) * (event.key === "ArrowLeft" ? -1 : 1);
        if (draft.clips.some((clip) => clip.id === selectedClipId)) updateClip(selectedClipId, { start: Math.max(0, (selectedClip?.start || 0) + delta) });
        const audio = draft.audioClips.find((clip) => clip.id === selectedClipId);
        if (audio) updateAudioClip(audio.id, { start: Math.max(0, audio.start + delta) });
        const text = draft.textClips.find((clip) => clip.id === selectedClipId);
        if (text) updateTextClip(text.id, { start: Math.max(0, text.start + delta) });
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });

  const openPicker = (target: AssetPickerTarget) => {
    setPickerTarget(target);
    setStorageLoading(true);
    setStorageError("");
    fetch(withProject(`${API}/assets/storage?folder=/&recursive=true&limit=200`, projectId), { credentials: "same-origin" })
      .then(async (res) => {
        if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => "")}`);
        return res.json();
      })
      .then((data) => setStorageFiles(data.files || []))
      .catch((e) => {
        setStorageFiles([]);
        setStorageError((e as Error).message);
      })
      .finally(() => setStorageLoading(false));
  };

  const chooseStorageFile = (file: StorageFile) => {
    if (!pickerTarget) return;
    if (pickerTarget.kind === "soundtrack") {
      updateDraft((cur) => ({ ...cur, soundtrack: { src: `storage:${file.id}`, volume: cur.soundtrack?.volume ?? 1 } }));
      setPickerTarget(null);
      return;
    }
    if (pickerTarget.kind === "audio") {
      updateAudioClip(pickerTarget.clipId, { asset: { type: "audio", src: `storage:${file.id}` } });
      setPickerTarget(null);
      return;
    }
    if (pickerTarget.kind === "reference") {
      const target = clips.find((c) => c.id === pickerTarget.clipId);
      if (target?.ai) {
        const refs = Array.from(new Set([...aiSourceImages(target.ai), `storage:${file.id}`]));
        updateClip(target.id, { ai: patchAIInput(target.ai, { source_images: refs, source_image: refs[0] }) });
      }
      setPickerTarget(null);
      return;
    }
    const clip = clips.find((c) => c.id === pickerTarget.clipId);
    if (!clip) {
      addClipFromFile(file);
      return;
    }
    updateClip(clip.id, { asset: { type: assetTypeFromFile(file), src: `storage:${file.id}` } });
    setSelectedClipId(clip.id);
    setPickerTarget(null);
  };

  const callComposerGenerate = async (ai: AIAsset, track?: Record<string, unknown>, clipUID?: string) => {
    const nextAI = withDurationEstimate(ai);
    const body: Record<string, unknown> = track && clipUID
      ? { track, clip_uid: clipUID, project_id: projectId }
      : { ai: nextAI, project_id: projectId };
    const res = await fetch(`/api/apps/composer/ai/generate?project_id=${encodeURIComponent(projectId)}`, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    const text = await res.text();
    if (!res.ok) throw new Error(`${res.status}: ${text.slice(0, 400)}`);
    const data = JSON.parse(text || "{}");
    if (!data.ai) throw new Error("Composer returned no AI asset metadata.");
    return { ai: data.ai as AIAsset, pending: String(data.pending || "") };
  };

  const generateClipAI = async (clip: ClipDraft, quiet = false) => {
    if (!clip.ai) return;
    if (!clip.ai.prompt.trim()) {
      setStatus("AI prompt required.");
      return;
    }
    // quiet: a background check on a job that is already running.
    if (!quiet) {
      setAIBusy(clip.id);
      setStatus("Generating AI clip...");
    }
    try {
      const { ai: nextAI, pending } = await callComposerGenerate(clip.ai);
      if (nextAI.status === "generating") {
        const estimated = Number(nextAI.estimated_duration_seconds || clip.ai.estimated_duration_seconds || estimateForAI(clip.ai) || 0) || undefined;
        updateClip(clip.id, {
          duration_mode: clip.duration_mode || defaultDurationMode(clip.ai.media_kind),
          estimated_length: estimated,
          ai: nextAI,
        });
        if (!quiet) setStatus(pending || `AI clip queued as job #${nextAI.job_id}.`);
        return;
      }
      const storageId = Number(nextAI.storage_id || 0);
      if (!storageId) throw new Error("Media Studio returned no storage id. Make sure Storage is linked to Media Studio.");
      updateClip(clip.id, {
        asset: { type: clip.ai.media_kind === "image" ? "image" : "video", src: `storage:${storageId}` },
        ai: nextAI,
        duration_mode: clip.duration_mode || defaultDurationMode(clip.ai.media_kind),
        estimated_length: nextAI.estimated_duration_seconds || clip.estimated_length,
        actual_length: nextAI.actual_duration_seconds || clip.actual_length,
        length: fitsGenerated(clip.duration_mode || defaultDurationMode(clip.ai.media_kind))
          ? (nextAI.actual_duration_seconds || nextAI.estimated_duration_seconds || clip.length)
          : clip.length,
      });
      autoSaveAfterAI.current = true;
      setStatus(`AI clip ready as storage:${storageId}.`);
    } catch (e) {
      updateClip(clip.id, { ai: { ...clip.ai, status: "failed", error: (e as Error).message } });
      setStatus("AI generation failed: " + (e as Error).message);
    } finally {
      if (!quiet) setAIBusy("");
    }
  };

  const generateSoundtrackAI = async () => {
    const ai = draft.soundtrack?.ai;
    if (!ai) return;
    if (!ai.prompt.trim()) {
      setStatus("AI prompt required.");
      return;
    }
    setAIBusy("soundtrack");
    setStatus("Generating AI soundtrack...");
    try {
      const { ai: nextAI } = await callComposerGenerate(ai);
      if (nextAI.status === "generating" && nextAI.job_id) {
        updateDraft(cur => ({ ...cur, soundtrack: { ...cur.soundtrack, src: cur.soundtrack?.src || "", volume: cur.soundtrack?.volume ?? 1, ai: nextAI } }));
        setStatus(`AI soundtrack job #${nextAI.job_id} queued. Render will wait for it automatically.`);
        return;
      }
      const storageId = Number(nextAI.storage_id || 0);
      if (!storageId) throw new Error("Media Studio returned no storage id. Make sure Storage is linked to Media Studio.");
      updateDraft((cur) => ({
        ...cur,
        soundtrack: {
          src: `storage:${storageId}`,
          volume: cur.soundtrack?.volume ?? 1,
          ai: nextAI,
        },
      }));
      autoSaveAfterAI.current = true;
      setStatus(`AI soundtrack ready as storage:${storageId}.`);
    } catch (e) {
      updateDraft((cur) => ({
        ...cur,
        soundtrack: cur.soundtrack ? { ...cur.soundtrack, ai: { ...ai, status: "failed", error: (e as Error).message } } : cur.soundtrack,
      }));
      setStatus("AI generation failed: " + (e as Error).message);
    } finally {
      setAIBusy("");
    }
  };

  const generateAudioClipAI = async (clip: AudioClipDraft, quiet = false) => {
    if (!clip.ai) return;
    if (!clip.ai.prompt.trim()) {
      setStatus("AI prompt required.");
      return;
    }
    if (!quiet) {
      setAIBusy(clip.id);
      setStatus("Generating AI audio...");
    }
    try {
      const draftBody = draftToBody(draft);
      const audioTrack = ((draftBody.tracks as Record<string, unknown>[]) || []).find((track) => track.type === "audio");
      const { ai: nextAI, pending } = await callComposerGenerate(clip.ai, audioTrack, clip.id);
      if (nextAI.status === "generating") {
        const estimated = Number(nextAI.estimated_duration_seconds || clip.ai.estimated_duration_seconds || estimateForAI(clip.ai) || 0) || undefined;
        updateAudioClip(clip.id, {
          duration_mode: clip.duration_mode || defaultDurationMode(clip.ai.media_kind),
          estimated_length: estimated,
          ai: nextAI,
        });
        if (!quiet) setStatus(pending || `AI audio queued as job #${nextAI.job_id}.`);
        return;
      }
      const storageId = Number(nextAI.storage_id || 0);
      if (!storageId) throw new Error("Media Studio returned no storage id. Make sure Storage is linked to Media Studio.");
      updateAudioClip(clip.id, {
        asset: { type: "audio", src: `storage:${storageId}` },
        ai: nextAI,
        duration_mode: clip.duration_mode || defaultDurationMode(clip.ai.media_kind),
        estimated_length: nextAI.estimated_duration_seconds || clip.estimated_length,
        actual_length: nextAI.actual_duration_seconds || clip.actual_length,
        length: fitsGenerated(clip.duration_mode || defaultDurationMode(clip.ai.media_kind))
          ? (nextAI.actual_duration_seconds || nextAI.estimated_duration_seconds || clip.length)
          : clip.length,
      });
      autoSaveAfterAI.current = true;
      setStatus(`AI audio ready as storage:${storageId}.`);
    } catch (e) {
      updateAudioClip(clip.id, { ai: { ...clip.ai, status: "failed", error: (e as Error).message } });
      setStatus("AI generation failed: " + (e as Error).message);
    } finally {
      if (!quiet) setAIBusy("");
    }
  };

  // A queued Media Studio job finishes on its own schedule. While any clip is
  // waiting on one, ask Composer every few seconds; it resumes the job by id
  // and returns the stored file once it is done, so the clip flips to ready
  // without the user doing anything.
  const pendingJobs = [
    ...clips.filter((clip) => clip.ai?.status === "generating" && clip.ai.job_id).map((clip) => `v:${clip.id}`),
    ...audioClips.filter((clip) => clip.ai?.status === "generating" && clip.ai.job_id).map((clip) => `a:${clip.id}`),
    ...(draft.soundtrack?.ai?.status === "generating" && draft.soundtrack.ai.job_id ? ["s"] : []),
  ].join(",");
  const jobPollBusy = useRef(false);
  const pollJobs = useRef<() => Promise<void>>(async () => {});
  pollJobs.current = async () => {
    if (jobPollBusy.current || aiBusy) return;
    jobPollBusy.current = true;
    try {
      for (const clip of clips) if (clip.ai?.status === "generating" && clip.ai.job_id) await generateClipAI(clip, true);
      for (const clip of audioClips) if (clip.ai?.status === "generating" && clip.ai.job_id) await generateAudioClipAI(clip, true);
      const music = draft.soundtrack?.ai;
      if (music?.status === "generating" && music.job_id) {
        try {
          const { ai: nextAI } = await callComposerGenerate(music);
          const storageId = Number(nextAI.storage_id || 0);
          if (nextAI.status !== "generating" && storageId) {
            updateDraft((cur) => ({ ...cur, soundtrack: { src: `storage:${storageId}`, volume: cur.soundtrack?.volume ?? 1, ai: nextAI } }));
            autoSaveAfterAI.current = true;
            setStatus(`AI soundtrack ready as storage:${storageId}.`);
          }
        } catch (e) {
          updateDraft((cur) => cur.soundtrack?.ai ? { ...cur, soundtrack: { ...cur.soundtrack, ai: { ...cur.soundtrack.ai, status: "failed", error: (e as Error).message } } } : cur);
        }
      }
    } finally {
      jobPollBusy.current = false;
    }
  };
  useEffect(() => {
    if (!autoSaveAfterAI.current) return;
    autoSaveAfterAI.current = false;
    // Only compositions that already exist are saved; a new one is not
    // created behind the user's back.
    if (selectedId == null || tab === "json") return;
    void save().then((id) => { if (id) setStatus("Generated media saved with the composition."); });
  }, [draft]);
  useEffect(() => {
    if (!pendingJobs) return;
    const timer = setInterval(() => { void pollJobs.current(); }, 5000);
    return () => clearInterval(timer);
  }, [pendingJobs]);

  return (
    <div className="h-full flex flex-col bg-bg text-text">
      <style>{`
        @media (max-width: 1119px) {
          .composer-library-panel, .composer-inspector-panel {
            position: absolute !important;
            top: 0;
            bottom: 0;
            z-index: 80;
            box-shadow: 0 18px 50px rgba(0, 0, 0, .55);
          }
          .composer-library-panel { left: 0; width: min(320px, 86vw) !important; }
          .composer-inspector-panel { right: 0; width: min(340px, 90vw) !important; }
        }
        @media (max-width: 639px) {
          .composer-command-title, .composer-executor { display: none !important; }
        }
      `}</style>
      <header className="border-b border-border px-3 py-2 flex items-center gap-2 bg-bg-card">
        <IconButton label={libraryOpen ? "Hide compositions" : "Show compositions"} onClick={() => { setLibraryOpen((value) => !value); if (window.innerWidth < 1120) setInspectorOpen(false); }}>
          {libraryOpen ? <ChevronLeft size={16} /> : <ChevronRight size={16} />}
        </IconButton>
        <div className="composer-command-title min-w-0 flex-1">
          <div className="text-sm font-semibold truncate">{draft.name || selected?.name || "Untitled composition"}</div>
          <div className="text-xs text-text-dim flex items-center gap-2">
            <span>{clips.length + audioClips.length + textClips.length} clips</span>
            <span>{formatTime(totalDuration)}</span>
            <span>{draft.output.aspect}</span>
            <span>{draft.output.resolution}</span>
          </div>
        </div>
        <div className="hidden md:flex items-center gap-1 border-r border-border pr-2 mr-1">
          <IconButton label="Undo (Cmd/Ctrl+Z)" onClick={undo} disabled={undoStack.current.length === 0}><Undo2 size={16} /></IconButton>
          <IconButton label="Redo (Cmd/Ctrl+Shift+Z)" onClick={redo} disabled={redoStack.current.length === 0}><Redo2 size={16} /></IconButton>
          <IconButton label="Split at playhead (S)" onClick={splitSelectedClip}><Scissors size={16} /></IconButton>
          <IconButton label="Duplicate clip (Cmd/Ctrl+D)" onClick={duplicateSelectedClip}><Copy size={16} /></IconButton>
        </div>
        <SettingsMenu bindings={bindings} installId={installId} onChanged={loadBindings} setStatus={setStatus} executor={executor} onExecutor={setExecutor} />
        {tab!=="outputs" && <button onClick={save} className="h-8 px-3 text-sm border border-border rounded flex items-center gap-2 hover:bg-bg-input"><Save size={15} />{dirty ? "Save changes" : "Save"}</button>}
        {tab!=="outputs" && <button
          onClick={render}
          disabled={rendering}
          className="h-8 px-3 text-sm bg-accent text-bg rounded font-semibold flex items-center gap-2 disabled:opacity-50"
        >
          <Sparkles size={15} />{rendering ? "Rendering..." : "Save & render"}
        </button>}
        <IconButton label={inspectorOpen ? "Hide inspector" : "Show inspector"} onClick={() => { setInspectorOpen((value) => !value); if (window.innerWidth < 1120) setLibraryOpen(false); }}>
          {inspectorOpen ? <ChevronRight size={16} /> : <ChevronLeft size={16} />}
        </IconButton>
      </header>

      <div className="composer-workspace flex-1 min-h-0 flex" style={{ position: "relative" }}>
        {libraryOpen && <Sidebar
          compositions={compositions}
          examples={examples}
          selectedId={selectedId}
          onSelect={(id) => {
            if (savingRef.current || renderBusy.current) { setStatus("Wait for the current save or render submission to finish."); return; }
            if (dirty && !confirm("Discard unsaved changes?")) return;
            loadedDraftId.current = null;
            detailRequest.current++;
            setSelectedId(id);
            if (window.innerWidth < 1120) setLibraryOpen(false);
          }}
          onNew={() => {
            if (savingRef.current || renderBusy.current) { setStatus("Wait for the current save or render submission to finish."); return; }
            if (dirty && !confirm("Discard unsaved changes?")) return;
            detailRequest.current++; loadedDraftId.current = null;
            setDraft(cloneDefault()); setDirty(false); setTab("timeline");
            setJsonEdit(editJSONFromDraft(cloneDefault())); setJsonOutput(outputJSONFromDraft(cloneDefault()));
            setSelectedId(null);
            if (window.innerWidth < 1120) setLibraryOpen(false);
          }}
          onLoadExample={(example) => {
            loadExample(example);
            if (window.innerWidth < 1120) setLibraryOpen(false);
          }}
        />}

        <main className="flex-1 min-w-0 flex flex-col">
          <nav className="border-b border-border px-3 pt-2 flex gap-1 text-xs">
            <TabButton active={tab === "timeline"} onClick={() => {
              if (isV2CompositionJSON(jsonEdit)) { setStatus("V2 scene compositions are edited in JSON. The timeline editor supports V1 clips."); return; }
              if (hasProceduralClipsJSON(jsonEdit)) { setStatus("Procedural clips are edited in JSON in this release so their procedure bindings remain intact."); return; }
              setTab("timeline");
            }}>Timeline</TabButton>
            <TabButton active={tab === "outputs"} onClick={() => setTab("outputs")}>Outputs</TabButton>
            <TabButton active={tab === "json"} onClick={() => setTab("json")}>JSON</TabButton>
          </nav>
          {detailLoading && selectedId != null && (
            <div className="px-4 py-2 border-b border-border text-xs text-text-dim">
              Loading composition #{selectedId}...
            </div>
          )}

          {tab === "outputs" ? (selectedId ? <OutputPresets key={selectedId} compositionId={selectedId} projectId={projectId} sourceRevision={selectedFull?.edit_json || ""} /> : <p className="p-4 text-sm">Save the composition to configure its outputs.</p>) : tab === "timeline" ? (
            <div className="flex-1 min-h-0 flex">
              <section className="flex-1 min-w-0 flex flex-col p-4 gap-4 overflow-auto">
                <PreviewStage
                  clips={clips}
                  audioClips={audioClips}
                  textClips={textClips}
                  soundtrack={draft.soundtrack}
                  resolved={resolved}
                  background={draft.background}
                  aspect={draft.output.aspect}
                  resolution={draft.output.resolution}
                  playing={playing}
                  playhead={playhead}
                  duration={totalDuration}
                  onToggle={() => setPlaying((v) => !v)}
                  onSeek={setPlayhead}
                  onAdd={addClip}
                  onBrowse={() => openPicker(clips.length ? { kind: "clip", clipId: clips[0].id } : { kind: "clip", clipId: "" })}
                />
                <Timeline
                  clips={clips}
                  audioClips={audioClips}
                  textClips={textClips}
                  soundtrack={draft.soundtrack}
                  resolved={resolved}
                  markers={draft.markers}
                  selectedClipId={selectedClipId}
                  playhead={playhead}
                  duration={totalDuration}
                  zoom={timelineZoom}
                  onZoom={setTimelineZoom}
                  onSelect={setSelectedClipId}
                  onEdit={focusClip}
                  onEditGap={(start, length) => editGapAsSilence(start, length)}
                  onSeek={setPlayhead}
                  onUpdateVisual={(id, patch) => updateClip(id, patch)}
                  onUpdateAudio={(id, patch) => updateAudioClip(id, patch)}
                  onUpdateText={(id, patch) => updateTextClip(id, patch)}
                  onAddAIVisual={addAIVisualClip}
                  addMenu={<AddMenu
                    onAIVisual={addAIVisualClip}
                    onVoice={() => addAudioClip("audio_tts")}
                    onSoundEffect={() => addAudioClip("audio_sfx")}
                    onMusic={addAISoundtrack}
                    onText={addTextClip}
                    onStorage={() => openPicker({ kind: "clip", clipId: "" })}
                    onEmptyClip={addClip}
                    onOverlay={addVisualLayer}
                    onSilence={addSilenceClip}
                  />}
                  onBrowse={() => openPicker({ kind: "clip", clipId: "" })}
                />
                <RenderPreview render={selectedFull?.latest_render || null} outputFormat={draft.output.format} aspect={draft.output.aspect} onOpen={openLightbox} />
              </section>
              {inspectorOpen && <Inspector
                projectId={projectId}
                draft={draft}
                selectedId={selectedClipId}
                visualClip={clips.find((clip) => clip.id === selectedClipId) || null}
                audioClip={audioClips.find((clip) => clip.id === selectedClipId) || null}
                textClip={textClips.find((clip) => clip.id === selectedClipId) || null}
                onSelect={setSelectedClipId}
                onDraft={updateDraft}
                onClip={updateClip}
                onAudioClip={updateAudioClip}
                onTextClip={updateTextClip}
                onDelete={(id) => { deleteClip(id); setSelectedClipId(""); }}
                onDeleteAudio={(id) => { deleteAudioClip(id); setSelectedClipId(""); }}
                onDeleteText={(id) => { deleteTextClip(id); setSelectedClipId(""); }}
                onMove={moveClip}
                onDeleteComposition={deleteSelected}
                canDeleteComposition={selectedId != null}
                onBrowseClip={(clipId) => openPicker({ kind: "clip", clipId })}
                onBrowseAudio={(clipId) => openPicker({ kind: "audio", clipId })}
                onBrowseSoundtrack={() => openPicker({ kind: "soundtrack" })}
                onPickReference={(clipId) => openPicker({ kind: "reference", clipId })}
                onAddAISoundtrack={addAISoundtrack}
                onGenerateClipAI={generateClipAI}
                onGenerateAudioClipAI={generateAudioClipAI}
                onGenerateSoundtrackAI={generateSoundtrackAI}
                aiBusy={aiBusy}
              />}
            </div>
          ) : (
            <JSONEditor
              projectId={projectId}
              editText={jsonEdit}
              outputText={jsonOutput}
              onEdit={(value) => { editEpoch.current++; setDirty(true); setJsonEdit(value); }}
              onOutput={(value) => { editEpoch.current++; setDirty(true); setJsonOutput(value); }}
              onApply={applyJSON}
            />
          )}

          <footer className="border-t border-border px-3 py-1.5 text-xs text-text-dim min-h-8">{status}</footer>
        </main>
      </div>

      {lightbox && <Lightbox render={lightbox} outputFormat={draft.output.format} onClose={closeLightbox} />}
      {pickerTarget && (
        <StoragePicker
          files={storageFiles}
          loading={storageLoading}
          error={storageError}
          target={pickerTarget.kind}
          onClose={() => setPickerTarget(null)}
          onChoose={chooseStorageFile}
        />
      )}
    </div>
  );
}

function IconButton({ label, onClick, disabled, children, active }: { label: string; onClick: () => void; disabled?: boolean; children: React.ReactNode; active?: boolean }) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      title={label}
      aria-label={label}
      className={`w-8 h-8 shrink-0 inline-flex items-center justify-center border rounded transition-colors disabled:opacity-35 disabled:cursor-not-allowed ${active ? "border-accent bg-accent/10 text-accent" : "border-border text-text-muted hover:text-text hover:bg-bg-input"}`}
    >
      {children}
    </button>
  );
}

function TabButton({ active, onClick, children }: { active: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`px-3 py-1.5 rounded-t border-b-2 ${active ? "border-accent text-accent" : "border-transparent text-text-muted hover:text-text"}`}
    >
      {children}
    </button>
  );
}

function Sidebar({
  compositions,
  examples,
  selectedId,
  onSelect,
  onNew,
  onLoadExample,
}: {
  compositions: Composition[];
  examples: DraftExample[];
  selectedId: number | null;
  onSelect: (id: number) => void;
  onNew: () => void;
  onLoadExample: (example: DraftExample) => void;
}) {
  const [query, setQuery] = useState("");
  const filtered = compositions.filter((composition) => !query.trim() || composition.name.toLowerCase().includes(query.trim().toLowerCase()));
  return (
    <aside className="composer-library-panel w-64 2xl:w-72 shrink-0 border-r border-border bg-bg-card flex flex-col">
      <header className="px-3 py-2 border-b border-border flex items-center gap-2 min-h-12">
        <span className="text-text text-xs font-semibold flex-1">Compositions</span>
        <IconButton label="New composition" onClick={onNew}><Plus size={15} /></IconButton>
      </header>
      <div className="p-2 border-b border-border relative">
        <Search size={14} className="absolute left-4 top-1/2 -translate-y-1/2 text-text-dim" />
        <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search compositions" className="w-full h-8 pl-8 pr-2 bg-bg-input border border-border rounded text-xs outline-none focus:border-accent" />
      </div>
      <div className="flex-1 overflow-auto">
        {examples.length > 0 && (
          <section className="border-b border-border">
            <div className="px-3 py-2 text-[10px] uppercase tracking-wide text-text-dim">Examples</div>
            <div className="px-2 pb-2 space-y-1">
              {examples.map((example) => (
                <button
                  key={example.id}
                  type="button"
                  onClick={() => onLoadExample(example)}
                  className="w-full text-left px-2 py-2 rounded border border-border hover:bg-bg-input"
                >
                  <span className="block text-xs text-text font-medium truncate">{example.name}</span>
                  <span className="block text-[11px] text-text-dim leading-snug mt-0.5">{example.description}</span>
                </button>
              ))}
            </div>
          </section>
        )}
        {filtered.length === 0 && <div className="p-3 text-text-dim text-xs">{query ? "No matching compositions." : "No compositions."}</div>}
        {filtered.map((c) => {
          const isSel = c.id === selectedId;
          const r = c.latest_render;
          return (
            <button
              key={c.id}
              onClick={() => onSelect(c.id)}
              className={`w-full text-left px-3 py-2 border-b border-border block hover:bg-bg-input/50 ${isSel ? "bg-bg-input" : ""}`}
            >
              <div className="text-sm text-text font-medium truncate">{c.name || `#${c.id}`}</div>
              <div className="text-xs text-text-dim mt-0.5 flex items-center gap-1.5">
                <span>{formatTime(c.duration_seconds)}</span>
                {r && <StatusPill status={r.status} />}
              </div>
            </button>
          );
        })}
      </div>
    </aside>
  );
}

function PreviewStage({
  clips,
  audioClips,
  textClips,
  soundtrack,
  resolved,
  background,
  aspect,
  resolution,
  playing,
  playhead,
  duration,
  onToggle,
  onSeek,
  onAdd,
  onBrowse,
}: {
  clips: ClipDraft[];
  audioClips: AudioClipDraft[];
  textClips: TextClipDraft[];
  soundtrack: DraftState["soundtrack"];
  resolved: Record<string, ResolvedAsset>;
  background: string;
  aspect: Aspect;
  resolution: OutputDraft["resolution"];
  playing: boolean;
  playhead: number;
  duration: number;
  onToggle: () => void;
  onSeek: (t: number) => void;
  onAdd: () => void;
  onBrowse: () => void;
}) {
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [muted, setMuted] = useState(false);
  const [frameWidth, setFrameWidth] = useState(480);
  useEffect(() => {
    const stage = stageRef.current; if (!stage) return;
    const observer = new ResizeObserver(entries => setFrameWidth(entries[0].contentRect.width));
    observer.observe(stage); return () => observer.disconnect();
  }, []);
  const shortSide = { sd: 480, hd: 720, fullhd: 1080, "4k": 2160 }[resolution];
  const ratio = { "16:9": 16/9, "9:16": 9/16, "1:1": 1, "4:3": 4/3 }[aspect];
  const textScale = frameWidth / (ratio >= 1 ? Math.round(shortSide * ratio / 2) * 2 : shortSide);
  const activeVisuals = clips
    .filter((clip) => playhead >= clip.start && playhead < clip.start + clip.length)
    .sort((a, b) => Number(a.layout?.z_index || a.z_index || 0) - Number(b.layout?.z_index || b.z_index || 0));
  // Video clips close to the playhead stay mounted, hidden and already seeked
  // to where they will start, so moving into them does not begin with an
  // empty player. Only the nearest few, to keep memory in check.
  const warmVisuals = clips
    .filter((clip) => clip.asset.type === "video" && resolved[clip.asset.src]?.url && !activeVisuals.includes(clip))
    .map((clip) => ({ clip, distance: playhead < clip.start ? clip.start - playhead : playhead - (clip.start + clip.length) }))
    .filter((entry) => entry.distance < 30)
    .sort((a, b) => a.distance - b.distance)
    .slice(0, 3)
    .map((entry) => entry.clip);
  const activeAudio = audioClips.filter((clip) => clip.asset.type !== "silence" && playhead >= clip.start && playhead < clip.start + clip.length);
  const activeText = textClips.filter((text) => playhead >= text.start && playhead < text.start + text.length);
  const audioOnly = clips.length === 0 && audioClips.length > 0;
  return (
    <section className="border border-border rounded bg-bg-card overflow-hidden shadow-sm" style={{ flexShrink: 0 }}>
      <div className="h-11 px-3 border-b border-border flex items-center gap-2">
        <IconButton label={playing ? "Pause (Space)" : "Play (Space)"} onClick={onToggle} active={playing}>
          {playing ? <Pause size={16} /> : <Play size={16} />}
        </IconButton>
        <input
          type="range"
          aria-label="Preview playhead"
          min={0}
          max={Math.max(0.1, duration)}
          step={0.1}
          value={Math.min(playhead, duration)}
          onChange={(e) => onSeek(Number(e.target.value))}
          className="flex-1 h-1"
          style={{ accentColor: "var(--apteva-accent, #4ade80)" }}
        />
        <span className="text-xs text-text-dim tabular-nums">{formatTime(playhead)} / {formatTime(duration)}</span>
        <IconButton label={muted ? "Unmute preview" : "Mute preview"} onClick={() => setMuted((value) => !value)}>
          {muted ? <VolumeX size={16} /> : <Volume2 size={16} />}
        </IconButton>
        <IconButton label="Fullscreen preview" onClick={() => stageRef.current?.requestFullscreen?.()}><Maximize2 size={16} /></IconButton>
      </div>
      <div className="p-4 md:p-5 flex items-center justify-center bg-bg min-h-[260px]">
        <div
          ref={stageRef}
          className="relative border border-border overflow-hidden bg-black shadow-lg"
          style={{
            background,
            aspectRatio: aspectRatio(aspect),
            width: `min(100%, ${previewFrameMaxWidth(aspect)})`,
          }}
        >
          {warmVisuals.map((clip) => (
            <PreviewVisualLayer key={clip.id} clip={clip} asset={resolved[clip.asset.src]} playing={false} playhead={playhead} muted base={false} active={false} />
          ))}
          {activeVisuals.map((clip, index) => (
            <PreviewVisualLayer
              key={clip.id}
              clip={clip}
              asset={resolved[clip.asset.src]}
              playing={playing}
              playhead={playhead}
              muted={muted || clip.source_audio === "mute" || (clip.source_audio !== "keep" && (clip.track_id || "visual-1") !== (clips[0]?.track_id || "visual-1"))}
              base={index === 0 && (clip.track_id || "visual-1") === (clips[0]?.track_id || "visual-1")}
            />
          ))}
          {activeVisuals.length === 0 && (
            <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 px-6 text-center">
              {audioOnly ? (
                <>
                  <div className="text-text text-sm font-medium">Audio-only composition</div>
                  <div className="text-text-muted text-xs">
                    {audioClips.length} timed audio clips and silences · {formatTime(duration)}
                  </div>
                </>
              ) : (
                <div className="text-text-muted text-sm">{clips.length ? "No visual at the playhead" : "No visual clips yet"}</div>
              )}
            </div>
          )}
          {activeVisuals.filter((clip) => clip.text?.body).map((clip) => <div key={`${clip.id}-text`} className={`absolute z-40 left-6 right-6 text-center font-medium ${clip.text?.position === "top" ? "top-6" : clip.text?.position === "center" ? "top-1/2 -translate-y-1/2" : "bottom-6"}`} style={{ color: clip.text?.color || "#fff", fontSize: (clip.text?.font_size || 32) * textScale, textShadow: "0 1px 3px rgba(0,0,0,.7)" }}>{clip.text?.body}</div>)}
          {activeText.map((text) => (
            <div
              key={text.id}
              className="absolute font-bold pointer-events-none"
              style={previewTextStyle(text, textScale, playhead - text.start)}
            >
              {previewTextContent(text, playhead - text.start)}
            </div>
          ))}
          {!muted && activeAudio.map((clip) => {
            const url = resolved[clip.asset.src]?.url;
            return url ? <SyncedAudio key={clip.id} src={url} playing={playing} playhead={playhead} start={clip.start} volume={clip.volume} sourceStart={clip.source_start} sourceEnd={clip.source_end} playbackRate={clip.playback_rate} /> : null;
          })}
          {!muted && soundtrack?.src && resolved[soundtrack.src]?.url && (
            <SyncedAudio src={resolved[soundtrack.src].url} playing={playing} playhead={playhead} start={0} volume={soundtrack.volume} loop />
          )}
        </div>
      </div>
    </section>
  );
}

function previewLayerStyle(clip: ClipDraft, base: boolean): React.CSSProperties {
  const layout = clip.layout || {};
  const hasPlacement = layout.width !== undefined || layout.height !== undefined || layout.x !== undefined || layout.y !== undefined || layout.anchor !== undefined || layout.position !== undefined;
  const measure = (value: number | undefined, fallback: string) => value === undefined || value <= 0 ? fallback : value <= 1 ? `${value * 100}%` : `${value}px`;
  const width = measure(layout.width || clip.width, "100%");
  const height = measure(layout.height || clip.height, "100%");
  const margin = layout.margin ?? 20;
  const anchor = layout.anchor || layout.position || "top-left";
  const style: React.CSSProperties = {
    width,
    height,
    opacity: layout.opacity ?? clip.opacity ?? 1,
    borderRadius: layout.border_radius || clip.border_radius || 0,
    boxShadow: layout.shadow || clip.shadow ? "10px 10px 10px rgba(0,0,0,.45)" : undefined,
    overflow: "hidden",
  };
  if (!hasPlacement) return { ...style, inset: 0, width: "100%", height: "100%" };
  if (layout.x !== undefined || layout.y !== undefined) {
    style.left = measure(layout.x, "0");
    style.top = measure(layout.y, "0");
  } else {
    if (anchor.includes("left")) style.left = margin;
    else if (anchor.includes("right")) style.right = margin;
    else { style.left = "50%"; style.transform = "translateX(-50%)"; }
    if (anchor.includes("top")) style.top = margin;
    else if (anchor.includes("bottom")) style.bottom = margin;
    else { style.top = "50%"; style.transform = `${style.transform || ""} translateY(-50%)`.trim(); }
  }
  return style;
}

function PreviewVisualLayer({ clip, asset, playing, playhead, muted, base, active = true }: { clip: ClipDraft; asset?: ResolvedAsset; playing: boolean; playhead: number; muted: boolean; base: boolean; active?: boolean }) {
  const mediaRef = useRef<HTMLVideoElement | null>(null);
  const url = asset?.url || "";
  const localTime = Math.max(0, playhead - clip.start);
  useEffect(() => {
    const media = mediaRef.current;
    if (!media) return;
    const playbackRate = clip.playback_rate || 1;
    const sourceStart = clip.source_start || 0;
    const end = Math.min(clip.source_end ?? Infinity, media.duration);
    const span = end - sourceStart;
    const loop = clip.timing?.behavior === "loop" || clip.timing?.behavior === "trim_or_loop" || (clip.timing as any)?.mode === "loop";
    const elapsed = localTime * playbackRate;
    const sourceTime = sourceStart + (loop && span > 0 && Number.isFinite(span) ? elapsed % span : elapsed);
    const cappedTime = clip.source_end ? Math.min(sourceTime, Math.max(0, clip.source_end - 0.01)) : sourceTime;
    if (Number.isFinite(media.duration) && Math.abs(media.currentTime - cappedTime) > 0.35) media.currentTime = Math.min(cappedTime, Math.max(0, media.duration - 0.05));
    media.playbackRate = playbackRate;
    if (playing) media.play().catch(() => {}); else media.pause();
  }, [playing, playhead, clip.start, clip.source_start, clip.source_end, clip.playback_rate, localTime, url]);
  const [loadFailed, setLoadFailed] = useState(false);
  // The video is only shown once it has a frame, and not while a paused seek
  // is in flight; a captured frame of the same moment stands in meanwhile, so
  // scrubbing never shows an empty player or a frame from somewhere else.
  const [hasFrame, setHasFrame] = useState(false);
  const [seeking, setSeeking] = useState(false);
  useEffect(() => { setLoadFailed(false); setHasFrame(false); setSeeking(false); }, [url]);
  const poster = useVideoPoster(clip.asset.type === "video" ? url : "", (clip.source_start || 0) + localTime * (clip.playback_rate || 1));
  const showVideo = hasFrame && !(seeking && !playing && poster);
  const fit = clip.layout?.fit || clip.fit || "cover";
  const camera = previewCameraAt(clip.transform, localTime);
  const crop = clip.crop;
  const mediaStyle = previewCropStyle(crop, fit, camera) as React.CSSProperties;
  return (
    <div className="absolute" style={active ? previewLayerStyle(clip, base) : { ...previewLayerStyle(clip, base), visibility: "hidden", pointerEvents: "none" }}>
      {!url ? <div className="w-full h-full border border-dashed border-border bg-bg-card flex items-center justify-center text-xs text-text-dim">{clip.ai?.status === "generating" ? "Generating..." : clip.ai ? "Not generated yet" : "Source missing"}</div>
        : loadFailed ? <div className="w-full h-full border border-dashed border-border bg-bg-card flex flex-col items-center justify-center gap-2 text-xs text-text-dim p-4 text-center">
            <span>This {clip.asset.type === "image" ? "image" : "video"} could not be loaded for the preview. It can still render.</span>
            <a href={url} target="_blank" rel="noreferrer" className="text-accent underline">Open the file</a>
          </div>
        : clip.asset.type === "image" ? <img src={url} alt="" draggable={false} style={mediaStyle} onError={() => setLoadFailed(true)} />
          : <>
            {poster && <img src={poster} alt="" draggable={false} style={mediaStyle} />}
            {!poster && !hasFrame && <div className="w-full h-full flex items-center justify-center text-xs text-text-dim">Loading video...</div>}
            <video
              ref={mediaRef}
              src={url}
              muted={muted}
              playsInline
              preload="auto"
              style={{ ...mediaStyle, opacity: showVideo ? 1 : 0 }}
              onLoadedData={() => setHasFrame(true)}
              onSeeking={() => setSeeking(true)}
              onSeeked={() => setSeeking(false)}
              onError={() => setLoadFailed(true)}
            />
          </>}
    </div>
  );
}

function SyncedAudio({ src, playing, playhead, start, volume, loop, sourceStart = 0, sourceEnd, playbackRate = 1 }: { src: string; playing: boolean; playhead: number; start: number; volume: number; loop?: boolean; sourceStart?: number; sourceEnd?: number; playbackRate?: number }) {
  const ref = useRef<HTMLAudioElement | null>(null);
  useEffect(() => {
    const audio = ref.current;
    if (!audio) return;
    const elapsed = Math.max(0, playhead - start) * playbackRate;
    const span = Math.min(sourceEnd ?? Infinity, audio.duration) - sourceStart;
    const local = sourceStart + (loop && Number.isFinite(span) && span > 0 ? elapsed % span : elapsed);
    const capped = sourceEnd ? Math.min(local, Math.max(0, sourceEnd - 0.01)) : local;
    if (Math.abs(audio.currentTime - capped) > 0.35) audio.currentTime = Math.min(capped, Math.max(0, (audio.duration || capped + 1) - 0.05));
    audio.volume = Math.max(0, Math.min(1, volume ?? 1));
    audio.playbackRate = playbackRate;
    if (playing) audio.play().catch(() => {}); else audio.pause();
  }, [playing, playhead, start, src, volume, loop, sourceStart, sourceEnd, playbackRate]);
  return <audio ref={ref} src={src} preload="metadata" />;
}

function previewTextStyle(text: TextClipDraft, scale = 1, localTime = 0): React.CSSProperties {
  const align = text.asset.align || {};
  const position = text.position || {};
  const anchor = position.anchor || "center";
  let left = position.x || (align.horizontal === "left" ? "8%" : align.horizontal === "right" ? "92%" : "50%");
  let top = position.y || (align.vertical === "top" ? "12%" : align.vertical === "bottom" ? "84%" : "50%");
  let transform = "";
  if (anchor.includes("right") || anchor === "right") transform += " translateX(-100%)";
  else if (!anchor.includes("left") && anchor !== "left") transform += " translateX(-50%)";
  if (anchor.includes("bottom") || anchor === "bottom") transform += " translateY(-100%)";
  else if (!anchor.includes("top") && anchor !== "top") transform += " translateY(-50%)";
  return {
    left,
    top,
    transform: `${transform} ${previewTextMotion(text, localTime, scale)}`.trim() || undefined,
    color: text.asset.font?.color || "#ffffff",
    fontSize: (text.asset.font?.size || 64) * scale,
    fontWeight: text.asset.font?.weight || 800,
    opacity: (text.asset.font?.opacity ?? 1) * previewTextOpacity(text, localTime),
    textTransform: text.asset.style?.transform === "uppercase" ? "uppercase" : text.asset.style?.transform === "lowercase" ? "lowercase" : undefined,
    letterSpacing: text.asset.style?.letter_spacing ? `${text.asset.style.letter_spacing}px` : undefined,
    textAlign: align.horizontal || "center",
    WebkitTextStroke: `${(text.asset.stroke?.width ?? 3) * scale}px ${text.asset.stroke?.color || "#000000"}`,
    textShadow: text.asset.shadow ? `${(text.asset.shadow.offset_x || 0) * scale}px ${(text.asset.shadow.offset_y || 2) * scale}px 0 ${text.asset.shadow.color || "#ff2f6d"}` : "0 1px 0 rgba(0,0,0,.8)",
    whiteSpace: "pre-wrap",
    overflowWrap: text.asset.style?.wrap ? "anywhere" : undefined,
    lineHeight: text.asset.style?.line_height || 1.22,
    padding: text.asset.style?.padding ? `${text.asset.style.padding * scale}px` : undefined,
    boxSizing: "border-box",
    maxWidth: text.asset.style?.max_width
      ? (text.asset.style.max_width <= 1 ? `${text.asset.style.max_width * 100}%` : `${text.asset.style.max_width * scale}px`)
      : "84%",
    maxHeight: text.asset.style?.max_height
      ? (text.asset.style.max_height <= 1 ? `${text.asset.style.max_height * 100}%` : `${text.asset.style.max_height * scale}px`)
      : undefined,
  };
}

function shortPrompt(prompt: string | undefined, fallback: string): string {
  const text = (prompt || "").trim();
  if (!text) return fallback;
  return text.length > 46 ? text.slice(0, 43) + "..." : text;
}

function aiKindLabel(kind: string | undefined): string {
  switch (kind) {
    case "audio_tts": return "AI voice";
    case "audio_sfx": return "AI SFX";
    case "music": return "AI music";
    case "avatar": return "AI avatar";
    case "image": return "AI image";
    case "video": return "AI video";
    default: return "AI";
  }
}

function visualClipLabel(clip: ClipDraft): string {
  if (clip.ai) return `${aiKindLabel(clip.ai.media_kind)} - ${shortPrompt(clip.ai.prompt, clip.asset.src || "draft")}`;
  return clip.asset.src || "empty source";
}

function audioClipLabel(clip: AudioClipDraft): string {
  if (clip.asset.type === "silence") return "Silence";
  if (clip.ai) return `${aiKindLabel(clip.ai.media_kind)} - ${shortPrompt(clip.ai.prompt, clip.asset.src || "draft")}`;
  return clip.asset.src || "empty audio";
}

function audioClipSubtitle(clip: AudioClipDraft): string {
  const status = clip.ai?.status || clip.asset.type;
  const storage = clip.ai?.storage_id ? `storage:${clip.ai.storage_id}` : clip.asset.src;
  return `${status}${storage ? ` - ${storage}` : ""} - ${clip.length.toFixed(1)}s @ ${clip.start.toFixed(1)}s`;
}

function Timeline({
  clips,
  audioClips,
  textClips,
  soundtrack,
  resolved,
  markers,
  selectedClipId,
  playhead,
  duration,
  zoom,
  onZoom,
  onSelect,
  onEdit,
  onEditGap,
  onSeek,
  onUpdateVisual,
  onUpdateAudio,
  onUpdateText,
  onAddAIVisual,
  addMenu,
  onBrowse,
}: {
  clips: ClipDraft[];
  audioClips: AudioClipDraft[];
  textClips: TextClipDraft[];
  soundtrack: DraftState["soundtrack"];
  resolved: Record<string, ResolvedAsset>;
  markers: TimelineMarker[];
  selectedClipId: string;
  playhead: number;
  duration: number;
  zoom: number;
  onZoom: (zoom: number) => void;
  onSelect: (id: string) => void;
  onEdit: (id: string) => void;
  onEditGap: (start: number, length: number) => void;
  onSeek: (t: number) => void;
  onUpdateVisual: (id: string, patch: Partial<ClipDraft>) => void;
  onUpdateAudio: (id: string, patch: Partial<AudioClipDraft>) => void;
  onUpdateText: (id: string, patch: Partial<TextClipDraft>) => void;
  onAddAIVisual: (kind: "image" | "video" | "avatar") => void;
  addMenu: React.ReactNode;
  onBrowse: () => void;
}) {
  const hasSoundtrack = !!(soundtrack?.src || soundtrack?.ai);
  const hasAny = clips.length > 0 || audioClips.length > 0 || textClips.length > 0 || hasSoundtrack;
  const trackIDs = Array.from(new Set(clips.map((clip) => clip.track_id || "visual-1")));
  const laneInset = 104;
  const pxPerSecond = Math.max(3, 24 * Math.max(0.25, zoom));
  const laneWidth = Math.max(820, Math.ceil(Math.max(duration, 1) * pxPerSecond));
  const timelineWidth = laneWidth + laneInset;
  const rulerHeight = 28;
  const laneHeight = 72;
  const laneCount = trackIDs.length + (textClips.length ? 1 : 0) + 1 + (hasSoundtrack ? 1 : 0);
  const timelineHeight = rulerHeight + laneCount * laneHeight;
  const snapPoints = [0, playhead, ...markers.map((marker) => marker.time), ...clips.flatMap((clip) => [clip.start, clip.start + clip.length]), ...audioClips.flatMap((clip) => [clip.start, clip.start + clip.length]), ...textClips.flatMap((clip) => [clip.start, clip.start + clip.length])];
  const sortedAudio = [...audioClips].sort((a, b) => a.start - b.start);
  const gaps: { start: number; length: number }[] = [];
  let audioCursor = 0;
  for (const clip of sortedAudio) {
    if (clip.start - audioCursor > 0.05) {
      gaps.push({ start: audioCursor, length: clip.start - audioCursor });
    }
    audioCursor = Math.max(audioCursor, clip.start + clip.length);
  }
  if (duration - audioCursor > 0.05) gaps.push({ start: audioCursor, length: duration - audioCursor });
  const tickEvery = pxPerSecond >= 80 ? 1 : pxPerSecond >= 30 ? 5 : pxPerSecond >= 12 ? 10 : 30;
  const ticks = Array.from({ length: Math.floor(Math.max(duration, 1) / tickEvery) + 2 }, (_, i) => i * tickEvery);
  const laneTop = (index: number) => rulerHeight + index * laneHeight;
  return (
    <section className="border border-border rounded bg-bg-card overflow-hidden shadow-sm" style={{ flexShrink: 0 }}>
      <header className="min-h-12 px-3 py-2 border-b border-border flex items-center gap-1.5 flex-wrap">
        <h2 className="text-xs font-semibold uppercase tracking-wide text-text-dim mr-auto">Timeline</h2>
        {addMenu}
        <div className="w-px h-6 bg-border mx-1" />
        <IconButton label="Zoom out" onClick={() => onZoom(Math.max(0.25, Number((zoom / 1.4).toFixed(2))))}><ZoomOut size={15} /></IconButton>
        <button type="button" onClick={() => onZoom(1)} className="h-8 px-2 text-[11px] border border-border rounded hover:bg-bg-input" title="Reset timeline zoom">{Math.round(zoom * 100)}%</button>
        <IconButton label="Zoom in" onClick={() => onZoom(Math.min(16, Number((zoom * 1.4).toFixed(2))))}><ZoomIn size={15} /></IconButton>
      </header>
      <div>
        {!hasAny ? (
          <div className="m-3 border border-dashed border-border rounded bg-bg px-4 py-10 text-center">
            <WandSparkles size={24} className="mx-auto mb-3 text-accent" />
            <div className="text-text text-sm font-medium">Build the first scene</div>
            <div className="text-text-muted text-xs mt-1">Describe a shot and generate it, or bring in a file. Use Add for voice, music and text.</div>
            <div className="mt-3 flex items-center justify-center gap-2 flex-wrap">
              <button type="button" onClick={() => onAddAIVisual("video")} className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-semibold">AI video</button>
              <button type="button" onClick={() => onAddAIVisual("image")} className="px-3 py-1.5 text-sm border border-border rounded hover:bg-bg-input">AI image</button>
              <button type="button" onClick={onBrowse} className="px-3 py-1.5 text-sm border border-border rounded hover:bg-bg-input">From storage</button>
            </div>
          </div>
        ) : (
          <div className="overflow-x-auto overflow-y-hidden bg-bg">
            <div
              role="presentation"
              onClick={(e) => {
                const rect = e.currentTarget.getBoundingClientRect();
                const x = Math.max(0, e.clientX - rect.left - laneInset);
                onSeek(Math.min(duration, x / pxPerSecond));
              }}
              className="bg-bg select-none"
              style={{ position: "relative", display: "block", minHeight: timelineHeight, width: timelineWidth, minWidth: timelineWidth, overflow: "hidden", cursor: "default" }}
            >
              <div className="absolute top-0 left-0 h-7 bg-bg-card border-r border-b border-border z-30" style={{ width: laneInset }} />
              <div className="absolute top-0 h-7 border-b border-border bg-bg-card" style={{ left: laneInset, width: laneWidth }}>
                {ticks.map((tick) => <div key={tick} className="absolute top-0 bottom-0 border-l border-border/80 text-[9px] text-text-dim pt-1 pl-1" style={{ left: tick * pxPerSecond }}>{formatTime(tick)}</div>)}
                {markers.map((marker, index) => (
                  <button
                    key={marker.id || `${marker.type}-${marker.time}-${index}`}
                    type="button"
                    className="absolute top-0 h-7 w-3 -ml-1.5 z-20 group"
                    style={{ left: Math.max(0, marker.time) * pxPerSecond }}
                    title={`${marker.label || marker.type} · ${formatTime(marker.time)}`}
                    onClick={(event) => { event.stopPropagation(); onSeek(marker.time); }}
                  >
                    <span className="block mx-auto w-0 h-0 border-l-[5px] border-r-[5px] border-t-[7px] border-l-transparent border-r-transparent border-t-amber-400" />
                    <span className="block mx-auto h-5 w-px bg-amber-400/80" />
                  </button>
                ))}
              </div>
              <div
                className="bg-accent z-40 pointer-events-none"
                style={{ position: "absolute", top: 0, bottom: 0, left: laneInset + Math.min(laneWidth, Math.max(0, playhead) * pxPerSecond), width: 1 }}
              />
              {trackIDs.map((trackID, index) => <TimelineLane key={trackID} label={index === 0 ? "Main visual" : `Visual ${index + 1}`} icon={<Film size={13} />} top={laneTop(index)} laneInset={laneInset} laneWidth={laneWidth}>
                {clips.filter((clip) => (clip.track_id || "visual-1") === trackID).map((clip) => <TimelineClipBlock key={clip.id} id={clip.id} kind="visual" media={resolved[clip.asset.src]?.url ? { url: resolved[clip.asset.src].url, kind: clip.asset.type === "image" ? "image" : "video", sourceStart: clip.source_start, playbackRate: clip.playback_rate } : undefined} start={clip.start} length={clip.length} pxPerSecond={pxPerSecond} selected={clip.id === selectedClipId} label={visualClipLabel(clip)} subtitle={`${clip.ai?.status || clip.asset.type} · ${clip.length.toFixed(1)}s`} snapPoints={snapPoints} onSelect={() => { onSelect(clip.id); onSeek(clip.start); }} onEdit={() => onEdit(clip.id)} onCommit={(start, length) => onUpdateVisual(clip.id, { start, length })} />)}
              </TimelineLane>)}
              {textClips.length > 0 && <TimelineLane label="Text" icon={<Type size={13} />} top={laneTop(trackIDs.length)} laneInset={laneInset} laneWidth={laneWidth}>
                {textClips.map((clip) => <TimelineClipBlock key={clip.id} id={clip.id} kind="text" start={clip.start} length={clip.length} pxPerSecond={pxPerSecond} selected={clip.id === selectedClipId} label={clip.asset.text || "Text"} subtitle={`${clip.length.toFixed(1)}s`} snapPoints={snapPoints} onSelect={() => { onSelect(clip.id); onSeek(clip.start); }} onEdit={() => onEdit(clip.id)} onCommit={(start, length) => onUpdateText(clip.id, { start, length })} />)}
              </TimelineLane>}
              <TimelineLane label="Audio" icon={<AudioLines size={13} />} top={laneTop(trackIDs.length + (textClips.length ? 1 : 0))} laneInset={laneInset} laneWidth={laneWidth}>
                {gaps.map((gap, index) => {
                  return <TimelineClipBlock key={`gap-${index}-${gap.start}`} id={`gap-${index}`} kind="gap" start={gap.start} length={gap.length} pxPerSecond={pxPerSecond} label="Silence" subtitle={`${gap.length.toFixed(1)}s`} snapPoints={snapPoints} onSelect={() => onSeek(gap.start)} onEdit={() => onEditGap(gap.start, gap.length)} />;
                })}
                {audioClips.map((clip) => <TimelineClipBlock key={clip.id} id={clip.id} kind={clip.asset.type === "silence" ? "silence" : "audio"} start={clip.start} length={clip.length} pxPerSecond={pxPerSecond} selected={clip.id === selectedClipId} label={audioClipLabel(clip)} subtitle={audioClipSubtitle(clip)} snapPoints={snapPoints} onSelect={() => { onSelect(clip.id); onSeek(clip.start); }} onEdit={() => onEdit(clip.id)} onCommit={(start, length) => onUpdateAudio(clip.id, { start, length })} />)}
              </TimelineLane>
              {hasSoundtrack && <TimelineLane label="Soundtrack" icon={<Music2 size={13} />} top={laneTop(trackIDs.length + (textClips.length ? 1 : 0) + 1)} laneInset={laneInset} laneWidth={laneWidth}>
                <TimelineClipBlock id="soundtrack" kind="music" start={0} length={Math.max(0.1, duration)} pxPerSecond={pxPerSecond} label={soundtrack?.ai ? `${aiKindLabel(soundtrack.ai.media_kind)} - ${shortPrompt(soundtrack.ai.prompt, "soundtrack")}` : soundtrack?.src || "Soundtrack"} subtitle={`full timeline · volume ${(soundtrack?.volume ?? 1).toFixed(2)}`} snapPoints={snapPoints} selected={selectedClipId === "soundtrack"} onSelect={() => onSelect("soundtrack")} onEdit={() => onEdit("soundtrack")} />
              </TimelineLane>}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}


function TimelineLane({ label, icon, top, laneInset, laneWidth, children }: { label: string; icon: React.ReactNode; top: number; laneInset: number; laneWidth: number; children: React.ReactNode }) {
  return <div className="absolute border-b border-border/70" style={{ position: "absolute", top, left: 0, width: laneInset + laneWidth, height: 72 }}>
    <div className="absolute z-20 bg-bg-card border-r border-border px-3 flex items-center gap-2 text-[10px] uppercase tracking-wide text-text-dim" style={{ position: "absolute", left: 0, top: 0, bottom: 0, width: laneInset }}>{icon}<span className="truncate">{label}</span></div>
    <div className="absolute" style={{ position: "absolute", left: laneInset, top: 6, bottom: 6, width: laneWidth }}>{children}</div>
  </div>;
}

type TimelineBlockKind = "visual" | "audio" | "music" | "silence" | "gap" | "text";

function snapTimelineValue(value: number, points: number[], threshold: number): number {
  const rounded = Math.round(value * 10) / 10;
  let best = rounded;
  let distance = threshold;
  for (const point of points) {
    const nextDistance = Math.abs(point - value);
    if (nextDistance < distance) { best = point; distance = nextDistance; }
  }
  return Math.max(0, Number(best.toFixed(3)));
}

function TimelineClipBlock({ id, kind, media, start, length, pxPerSecond, selected, label, subtitle, snapPoints, onSelect, onEdit, onCommit }: { id: string; kind: TimelineBlockKind; media?: { url: string; kind: "video" | "image"; sourceStart?: number; playbackRate?: number }; start: number; length: number; pxPerSecond: number; selected?: boolean; label: string; subtitle: string; snapPoints: number[]; onSelect: () => void; onEdit: () => void; onCommit?: (start: number, length: number) => void }) {
  const gesture = useRef<{ mode: "move" | "left" | "right"; x: number; start: number; length: number } | null>(null);
  const [preview, setPreview] = useState<{ start: number; length: number } | null>(null);
  const current = preview || { start, length };
  const colors: Record<TimelineBlockKind, string> = {
    visual: "bg-accent/10 border-accent/45",
    audio: "bg-emerald-500/10 border-emerald-500/45",
    music: "bg-fuchsia-500/10 border-fuchsia-500/45",
    silence: "bg-bg-input border-border border-dashed",
    gap: "bg-transparent border-border border-dashed text-text-dim",
    text: "bg-sky-500/10 border-sky-500/45",
  };
  const begin = (event: React.PointerEvent<HTMLDivElement>, mode: "move" | "left" | "right") => {
    if (!onCommit || kind === "gap") return;
    event.stopPropagation();
    event.currentTarget.setPointerCapture(event.pointerId);
    gesture.current = { mode, x: event.clientX, start, length };
    onSelect();
  };
  const move = (event: React.PointerEvent<HTMLDivElement>) => {
    const active = gesture.current;
    if (!active) return;
    const delta = (event.clientX - active.x) / pxPerSecond;
    const threshold = 8 / pxPerSecond;
    if (active.mode === "move") setPreview({ start: snapTimelineValue(active.start + delta, snapPoints, threshold), length: active.length });
    if (active.mode === "left") {
      const nextStart = snapTimelineValue(Math.min(active.start + active.length - 0.1, active.start + delta), snapPoints, threshold);
      setPreview({ start: nextStart, length: Math.max(0.1, active.start + active.length - nextStart) });
    }
    if (active.mode === "right") {
      const nextEnd = snapTimelineValue(Math.max(active.start + 0.1, active.start + active.length + delta), snapPoints, threshold);
      setPreview({ start: active.start, length: Math.max(0.1, nextEnd - active.start) });
    }
  };
  const finish = () => {
    if (preview && onCommit) onCommit(preview.start, Number(preview.length.toFixed(3)));
    gesture.current = null;
    setPreview(null);
  };
  return <div role="button" aria-label={`${label}, starts at ${current.start.toFixed(1)} seconds, length ${current.length.toFixed(1)} seconds`} tabIndex={0} title={`${label} · ${current.start.toFixed(1)}s–${(current.start + current.length).toFixed(1)}s`} onClick={(event) => { event.stopPropagation(); onSelect(); }} onDoubleClick={(event) => { event.stopPropagation(); onEdit(); }} onKeyDown={(event) => { if (event.key === "Enter") onEdit(); }} onPointerDown={(event) => begin(event, "move")} onPointerMove={move} onPointerUp={finish} onPointerCancel={finish} className={`absolute border rounded overflow-hidden cursor-grab active:cursor-grabbing ${colors[kind]} ${selected ? "ring-2 ring-accent ring-offset-1 ring-offset-bg z-10" : "hover:border-text-muted"}`} style={{ position: "absolute", top: 0, bottom: 0, left: current.start * pxPerSecond, width: Math.max(28, current.length * pxPerSecond), touchAction: "none" }}>
    {onCommit && <div className="absolute w-2 cursor-ew-resize z-20" style={{ position: "absolute", left: 0, top: 0, bottom: 0 }} onPointerDown={(event) => begin(event, "left")} />}
    {media && <Filmstrip url={media.url} kind={media.kind} width={Math.max(28, current.length * pxPerSecond)} height={60} pxPerSecond={pxPerSecond} sourceStart={media.sourceStart} playbackRate={media.playbackRate} />}
    {media ? (
      // Over thumbnails the label sits on a dark band so it stays readable.
      <div className="pointer-events-none min-w-0" style={{ position: "absolute", left: 0, right: 0, bottom: 0, padding: "10px 8px 3px", background: "linear-gradient(to top, rgba(0,0,0,0.85), rgba(0,0,0,0))", display: "flex", gap: 6, alignItems: "baseline" }}>
        <span className="font-medium truncate" style={{ fontSize: 11, color: "#fff" }}>{label}</span>
        <span className="truncate" style={{ fontSize: 10, color: "rgba(255,255,255,0.7)", flexShrink: 0 }}>{subtitle}</span>
      </div>
    ) : (
      <div className="h-full px-2.5 flex flex-col justify-center pointer-events-none min-w-0">
        <span className="text-[11px] font-medium text-text truncate">{label}</span>
        <span className="text-[10px] text-text-dim truncate mt-0.5">{subtitle}</span>
      </div>
    )}
    {onCommit && <div className="absolute w-2 cursor-ew-resize z-20" style={{ position: "absolute", right: 0, top: 0, bottom: 0 }} onPointerDown={(event) => begin(event, "right")} />}
  </div>;
}

function JSONEditor({
  projectId,
  editText,
  outputText,
  onEdit,
  onOutput,
  onApply,
}: {
  projectId: string;
  editText: string;
  outputText: string;
  onEdit: (s: string) => void;
  onOutput: (s: string) => void;
  onApply: () => void;
}) {
  const mono = "ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace";
  return (
    <div className="flex-1 overflow-auto p-4 space-y-4">
      <ProcedurePreview projectId={projectId} editText={editText} outputText={outputText} onEdit={onEdit} />
      <Field label="Edit JSON">
        <textarea
          value={editText}
          onChange={(e) => onEdit(e.target.value)}
          spellCheck={false}
          style={{ fontFamily: mono, minHeight: 360 }}
          className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-xs"
        />
      </Field>
      <Field label="Output JSON">
        <textarea
          value={outputText}
          onChange={(e) => onOutput(e.target.value)}
          spellCheck={false}
          style={{ fontFamily: mono, minHeight: 120 }}
          className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-xs"
        />
      </Field>
      <button onClick={onApply} className="px-3 py-1.5 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg">
        Apply JSON
      </button>
    </div>
  );
}

function StatusPill({ status }: { status: RenderRow["status"] }) {
  const cls =
    status === "complete"
      ? "bg-accent/10 text-accent"
      : status === "failed"
        ? "bg-red/15 text-red"
        : "bg-border text-text-muted";
  return <span className={`text-[10px] px-1.5 py-0.5 rounded ${cls}`}>{status}</span>;
}

function StoragePicker({
  files,
  loading,
  error,
  target,
  onClose,
  onChoose,
}: {
  files: StorageFile[];
  loading: boolean;
  error: string;
  target: AssetPickerTarget["kind"];
  onClose: () => void;
  onChoose: (file: StorageFile) => void;
}) {
  const mediaFiles = files.filter((file) => {
    const kind = storageFileKind(file);
    if (target === "soundtrack") return kind === "audio" || kind === "video";
    if (target === "audio") return kind === "audio";
    if (target === "reference") return kind === "image";
    return kind === "video" || kind === "image";
  });
  return (
    <div className="fixed inset-0 bg-black/60 flex items-center justify-center p-6" style={{ zIndex: 9998 }}>
      <div className="bg-bg border border-border rounded shadow-xl w-full max-w-3xl max-h-[82vh] flex flex-col">
        <header className="px-4 py-3 border-b border-border flex items-center gap-2">
          <div className="text-sm text-text font-medium flex-1">Browse storage</div>
          <button onClick={onClose} className="text-text-dim hover:text-text px-2 text-lg leading-none">x</button>
        </header>
        <div className="flex-1 overflow-auto">
          {loading && <div className="p-4 text-text-muted text-sm">Loading storage...</div>}
          {error && <div className="p-4 text-red text-sm whitespace-pre-wrap">{error}</div>}
          {!loading && !error && mediaFiles.length === 0 && (
            <div className="p-4 text-text-muted text-sm">No media files found in storage.</div>
          )}
          {!loading && !error && mediaFiles.length > 0 && (
            <ul className="divide-y divide-border">
              {mediaFiles.map((file) => (
                <li key={file.id}>
                  <button
                    type="button"
                    onClick={() => onChoose(file)}
                    className="w-full text-left px-4 py-3 hover:bg-bg-input flex items-center gap-3"
                  >
                    <span className="text-[10px] px-1.5 py-0.5 rounded bg-border text-text-muted uppercase">
                      {storageFileKind(file)}
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="block text-sm text-text truncate">{file.name || `file #${file.id}`}</span>
                      <span className="block text-xs text-text-dim truncate">
                        {file.folder || "/"} · storage:{file.id}{file.content_type ? ` · ${file.content_type}` : ""}{fileSize(file.size_bytes) ? ` · ${fileSize(file.size_bytes)}` : ""}
                      </span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
}

function RenderPreview({ render, outputFormat, aspect, onOpen }: { render: RenderRow | null; outputFormat: string; aspect: Aspect; onOpen: (r: RenderRow) => void }) {
  if (!render) return null;
  const url = renderSrc(render);
  const audio = isAudioFormat(outputFormat);
  if (render.status !== "complete") {
    return (
      <div className="p-3 border border-border rounded bg-bg-card text-xs">
        <div className="flex items-center gap-2">
          <StatusPill status={render.status} />
          <span className="text-text-muted">render #{render.id} via {render.executor}</span>
        </div>
        {render.status !== "failed" && render.status !== "cancelled" && (
          <div className="mt-2">
            <div className="h-1.5 bg-bg-input rounded overflow-hidden"><div className="h-full bg-accent transition-all duration-300" style={{ width: `${Math.max(2, Math.min(100, render.progress_pct || 0))}%` }} /></div>
            <div className="mt-1 text-text-dim">{Math.round(render.progress_pct || 0)}% · {render.phase || "queued"}</div>
          </div>
        )}
        {render.error && <pre className="mt-2 text-text-muted whitespace-pre-wrap break-all text-[10px]">{render.error}</pre>}
      </div>
    );
  }
  return (
    <section className="border border-border rounded bg-bg-card overflow-hidden">
      <header className="px-3 py-2 border-b border-border flex items-center gap-2 text-xs">
        <span className="text-text font-medium flex-1">Latest render</span>
        <span className="text-text-dim">{(render.duration_ms / 1000).toFixed(1)}s render</span>
        {formatCost(render.cost_usd) && <span className="text-accent">{formatCost(render.cost_usd)}</span>}
        {url && (
          <button type="button" onClick={() => onOpen(render)} className="px-2 py-1 border border-border rounded hover:bg-bg-input text-text">
            Open
          </button>
        )}
      </header>
      {url ? (
        audio
          ? <div className="p-3"><audio controls src={url} className="w-full" /></div>
          : (
            <div className="p-3 flex justify-center bg-bg">
              <video
                controls
                src={url}
                className="block object-contain border border-border bg-black"
                style={{ aspectRatio: aspectRatio(aspect), width: `min(100%, ${previewFrameMaxWidth(aspect)})` }}
              />
            </div>
          )
      ) : <div className="py-12 text-center text-text-muted text-xs">no source</div>}
    </section>
  );
}

function Lightbox({ render, outputFormat, onClose }: { render: RenderRow; outputFormat: string; onClose: () => void }) {
  const url = renderSrc(render);
  const audio = isAudioFormat(outputFormat);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div
      onClick={onClose}
      className="fixed inset-0 bg-black/85 flex flex-col items-center justify-center p-6"
      style={{ zIndex: 9999 }}
    >
      <div onClick={(e) => e.stopPropagation()} className="flex flex-col items-center gap-3">
        {url && (audio
          ? <audio controls src={url} style={{ width: "min(720px, 92vw)" }} />
          : <video controls src={url} style={{ maxWidth: "92vw", maxHeight: "82vh" }} />
        )}
        <div className="text-text-dim text-xs">render #{render.id} - {render.executor} - {(render.duration_ms / 1000).toFixed(1)}s</div>
        {url && (
          <a href={url} target="_blank" rel="noopener" className="text-xs px-3 py-1.5 border border-border rounded text-text">
            Open original
          </a>
        )}
      </div>
    </div>
  );
}

function previewTextOpacity(text: TextClipDraft, time: number): number {
 const enter = text.animation?.in, exit = text.animation?.out;
 const fadeIn = enter && !["none", "typewriter", "word_by_word"].includes(enter.preset || "none") ? Math.min(1, Math.max(0, time / Math.max(.001, enter.duration ?? .6))) : 1;
 const fadeOut = exit && exit.preset !== "none" ? Math.min(1, Math.max(0, (text.length - time) / Math.max(.001, exit.duration ?? .35))) : 1;
 return fadeIn * fadeOut;
}
function previewTextContent(text: TextClipDraft, time: number): string {
 const enter = text.animation?.in;
 const p = Math.min(1, Math.max(0, time / Math.max(.001, enter?.duration ?? .6)));
 if (enter?.preset === "typewriter") return Array.from(text.asset.text).slice(0, Math.ceil(Array.from(text.asset.text).length * p)).join("");
 if (enter?.preset === "word_by_word") { const words = text.asset.text.split(/\s+/); return words.slice(0, Math.ceil(words.length * p)).join(" "); }
 return text.asset.text;
}
function previewTextMotion(text: TextClipDraft, time: number, scale: number): string {
 const enter = text.animation?.in;
 const p = 1 - Math.min(1, Math.max(0, time / Math.max(.001, enter?.duration ?? .6)));
 const distance = 40 * scale * p;
 switch (enter?.preset) {
 case "fade_up": return `translateY(${distance}px)`;
 case "fade_down": return `translateY(${-distance}px)`;
 case "slide_left": return `translateX(${distance}px)`;
 case "slide_right": return `translateX(${-distance}px)`;
 case "scale_pop": return `scale(${1 - .2*p})`;
 default: return "";
 }
}

// Shared with the editor-*.tsx files. Kept at the end of the file so the
// helper block above stays free of export statements.
export { API, TEXT_ANIMATIONS, aiSourceImages, defaultAI, defaultDurationMode, estimateForAI, fitsGenerated, formatTime, withDurationEstimate, withProject };
export type {
  AIAsset, Aspect, AudioClipDraft, AudioFX, Bindings, ClipDraft, ClipLayout, DraftState, DurationMode, MediaKind,
  SourceTransform, TextAnimationPreset, TextClipDraft, TimelineMarker, Timing, TransformKeyframe,
};
