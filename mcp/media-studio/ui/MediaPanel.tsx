// MediaPanel — media generation gallery + per-kind composer.
// Loaded by the dashboard via dynamic import; uses host React via
// importmap; talks to the media-studio sidecar at /api/apps/media-studio/*.

import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type DragEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { AudioLines, Maximize2, Pause, Play, Plus, Upload, Volume2, VolumeX, X } from "lucide-react";
import {
  buildVideoReferencePayload,
  clampDuration, initialMusic, musicLimits, musicPayload, type MusicSettings,
  DEFAULT_IMAGE_FORMAT,
  formatMediaTime,
  imageGenerationOptions,
  insertPromptToken,
  isDurableMediaReference,
  isReferenceToVideoModel,
  mergeHistoryPage,
  projectScopedStorageContentURL,
  providerFromQualifiedId,
  selectedModelProvider,
  shouldClearSubmittedPrompt,
  shouldCommitScopedResponse,
  shouldReplaceVoiceSelection,
  shouldSendVideoAspect,
  ttsOutputFormats,
  ttsProviderUsesSeparateVoice,
  uploadValidationError,
  videoReferenceImageLimit,
  videoPromptReferences,
  videoSourceRequired,
  voiceProviderSupportsCreation,
  voiceProviderSupportsPrompt,
  voicesForProvider,
  estimateHeyGenAvatarCostUSD,
  heygenAvatarEngineOptions,
  heygenSupportsFast,
  heygenEngineBlocked,
  heygenEngineChoices,
  heygenEngineLabel,
  heygenEngineMotion,
  heygenEngineResolutions,
  heygenExpressivenessLevels,
  heygenResolutionLabel,
  type DurationKind,
  type VideoReferencePurpose,
  parseServerTimestamp,
} from "./mediaPanelLogic";

// Inlined SDK app-event subscription. Each app ships its own copy
// because panels are bundled standalone and apps install independently.
interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(
          app: string,
          projectId: string,
          fn: (ev: AppEventEnvelope<T>) => void,
        ): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) {
      return bridge.subscribe(app, projectId, handler);
    }
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

type Kind = "image" | "video" | "audio_tts" | "audio_sfx" | "music" | "avatar";

interface Generation {
  id: number;
  kind: Kind;
  prompt: string;
  revised_prompt?: string;
  provider: string;
  model: string;
  size: string;
  duration_ms: number;
  storage_ids: number[];
  storage_urls: string[];
  upstream_urls: string[];
  thumbnail_b64: string;
  local_cache_url?: string;
  count: number;
  cost_usd: number;
  status?: "draft" | "generating" | "queued" | "ready" | "failed" | string;
  request_json?: string;
  created_at: string;
}

interface GenerationEstimate {
  kind: Kind;
  provider?: string;
  model?: string;
  capability?: string;
  cost_usd: number;
  available: boolean;
  source: string;
  estimated_duration_seconds?: number;
}

interface VideoJob {
  id: number;
  kind?: string;
  queue_id: string;
  generation_id?: number;
  provider?: string;
  model: string;
  prompt: string;
  status: string;
  error: string;
  cost_usd?: number;
  estimated_duration_seconds?: number;
  created_at?: string;
}

// LiveModel mirrors the sidecar's modelEntry JSON. Constraints arrays
// are empty when the model doesn't pre-enumerate options (e.g.
// pixel-sized image models that accept arbitrary WxH).
interface LiveModel {
  id: string;
  label: string;
  provider?: string;
  size_modes?: string[];
  model_type?: string;
  pixel_sizes?: string[];
  aspect_ratios?: string[];
  default_aspect_ratio?: string;
  resolutions?: string[];
  default_resolution?: string;
  durations?: string[];
  supports_image_to_video?: boolean;
  supports_image_edit?: boolean;
  max_source_images?: number;
  audio_configurable?: boolean;
  steps_default?: number;
  steps_max?: number;
  prompt_char_limit?: number;
  price_usd?: number;
}

// formatCost renders the per-generation USD figure. Trims trailing
// zeros so $0.0400 reads as "$0.04" but $0.0009 still keeps precision.
function formatCost(n: number): string {
  if (!n || n <= 0) return "";
  if (n >= 0.01) return "$" + n.toFixed(2);
  if (n >= 0.001) return "$" + n.toFixed(4);
  return "$" + n.toFixed(6);
}

interface BindingsStatus {
  image: BindingStatus;
  video: BindingStatus;
  audio_tts: BindingStatus;
  audio_sfx: BindingStatus;
  music: { bound: boolean; slug?: string };
  avatar: { bound: boolean; slug?: string };
  storage: { bound: boolean; app?: string };
}

interface ProviderBinding {
  connection_id: number;
  slug: string;
  default?: boolean;
}

interface BindingStatus {
  bound: boolean;
  slug?: string;
  providers?: ProviderBinding[];
  capability_supported?: boolean;
}

interface AvatarEntry {
  id: string;
  name: string;
  thumbnail?: string;
  thumbnail_type?: "image" | "video" | string;
  status?: string;
  default_voice_id?: string;
  supported_api_engines?: string[];
  avatar_type?: string;
  ownership?: string;
}

interface AvatarCreateJob {
  id: number;
  provider: string;
  source_type: "photo" | "prompt" | "video" | string;
  name: string;
  provider_avatar_id?: string;
  provider_group_id?: string;
  status: string;
  error: string;
  created_at: string;
  updated_at: string;
}

interface AvatarCapabilities {
  bound: boolean;
  provider?: string;
  source_types: string[];
  notes?: string;
}

interface VoiceEntry {
  id: string;
  name: string;
  provider?: string;
  language?: string;
  gender?: string;
  preview?: string;
}

interface MediaIdentity {
  id: number;
  kind: "voice" | "avatar" | string;
  provider: string;
  name: string;
  source_type: string;
  provider_identity_id: string;
  provider_job_id?: string;
  preview_url?: string;
  status: string;
  prompt?: string;
  error?: string;
  created_at?: string;
}

interface SourceImageRef {
  value: string;
  label: string;
}

const API = "/api/apps/media-studio";
const HISTORY_PAGE_SIZE = 24;

const TAB_LABELS: Record<Exclude<Kind, "audio_sfx">, string> = {
  image: "Images",
  video: "Videos",
  audio_tts: "Audio",
  music: "Music",
  avatar: "Avatar",
};

const KIND_SINGULAR: Record<Kind, string> = {
  image: "image",
  video: "video",
  audio_tts: "voiceover",
  audio_sfx: "sound effect",
  music: "music track",
  avatar: "avatar video",
};

// Image-specific option matrices, lifted from the old StudioPanel.
type ImageModel = string;

const IMAGE_MODEL_LABELS: Record<string, string> = {
  "gpt-image-2": "GPT Image 2 (current)",
  "gpt-image-1.5": "GPT Image 1.5",
  "gpt-image-1": "GPT Image 1",
  "gpt-image-1-mini": "GPT Image 1 Mini",
  "dall-e-3": "DALL·E 3 (legacy)",
  "dall-e-2": "DALL·E 2 (legacy)",
};
const IMAGE_MODELS: ImageModel[] = [
  "gpt-image-2",
  "gpt-image-1.5",
  "gpt-image-1",
  "gpt-image-1-mini",
  "dall-e-3",
  "dall-e-2",
];
const IMAGE_SIZES: Record<string, string[]> = {
  "gpt-image-2": ["1024x1024", "1024x1536", "1536x1024", "2048x2048", "3840x2160"],
  "gpt-image-1.5": ["1024x1024", "1024x1536", "1536x1024"],
  "gpt-image-1": ["1024x1024", "1024x1536", "1536x1024"],
  "gpt-image-1-mini": ["1024x1024", "1024x1536", "1536x1024"],
  "dall-e-3": ["1024x1024", "1792x1024", "1024x1792"],
  "dall-e-2": ["256x256", "512x512", "1024x1024"],
};
const GPT_IMAGE_QUALITIES = ["auto", "low", "medium", "high"];
const DALLE3_QUALITIES = ["standard", "hd"];

function isGptImage(m: ImageModel) {
  return m.startsWith("gpt-image");
}

function modelLabel(m: LiveModel): string {
  const bits = [m.label || m.id];
  if (m.model_type === "image-to-video") bits.push("img→vid");
  if (m.size_modes && m.size_modes.length > 0) bits.push(m.size_modes.join("+"));
  const price = formatCost(m.price_usd || 0);
  if (price) bits.push(price);
  return bits.join(" · ");
}

function providerLabel(provider: string): string {
  if (provider === "fish-audio") return "Fish Audio";
  if (provider === "elevenlabs") return "ElevenLabs";
  if (provider === "deepgram") return "Deepgram";
  if (provider === "cartesia") return "Cartesia";
  if (provider === "minimax-audio") return "MiniMax";
  return provider;
}

// Edit-capable models (Venice). Used when the user supplies a reference
// image — the manifest's image.edit capability routes to /image/edit
// which only accepts these. Default firered-image-edit per Venice docs.
const EDIT_MODELS = [
  "firered-image-edit",
  "qwen-edit",
  "grok-imagine-edit",
  "flux-2-max-edit",
  "gpt-image-2-edit",
] as const;
type EditModel = string;
const EDIT_MODEL_SOURCE_LIMITS: Record<string, number> = {
  "firered-image-edit": 3,
  "qwen-edit": 3,
  "grok-imagine-edit": 3,
  "flux-2-max-edit": 3,
  "gpt-image-2-edit": 3,
};

// Small inline SVG icons — no emoji, no Tailwind color classes inside
// the SVG (dashboard's JIT doesn't scan apps/mcp/*/ui/, so color
// utilities inside SVG silently no-op). Use currentColor + className
// on the wrapping element if you need theming.
function IconImage() {
  return (
    <svg aria-hidden="true" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
      <rect x="1.5" y="2.5" width="13" height="11" rx="1" />
      <circle cx="5.5" cy="6" r="1" />
      <path d="M2 12l3.5-3.5 3 3L11 7l3 3" />
    </svg>
  );
}
function IconVideo() {
  return (
    <svg aria-hidden="true" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
      <rect x="1.5" y="3.5" width="10" height="9" rx="1" />
      <path d="M11.5 7l3-2v6l-3-2z" />
    </svg>
  );
}
function IconAudio() {
  return (
    <svg aria-hidden="true" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
      <path d="M3 6v4h2l3 2.5v-9L5 6H3z" />
      <path d="M10 5.5a3 3 0 010 5" />
      <path d="M12 3.5a6 6 0 010 9" />
    </svg>
  );
}
function IconMusic() {
  return (
    <svg aria-hidden="true" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
      <path d="M6 12V3l7-1.5v9" />
      <circle cx="4.5" cy="12" r="1.5" />
      <circle cx="11.5" cy="10.5" r="1.5" />
    </svg>
  );
}

function imageSrc(g: Generation): string {
  // Prefer storage (persistent, sharable) > local sidecar cache
  // (full-resolution original kept when storage is unbound) >
  // thumbnail (lossy 256px JPEG, last-resort).
  if (g.storage_urls && g.storage_urls.length > 0) return g.storage_urls[0];
  if (g.local_cache_url) return g.local_cache_url;
  if (g.thumbnail_b64) return `data:image/jpeg;base64,${g.thumbnail_b64}`;
  return "";
}

export default function MediaPanel({ projectId }: NativePanelProps) {
  // Two state axes: the visible tab and (for audio) the sub-kind.
  const [tab, setTab] = useState<"image" | "video" | "audio" | "music" | "avatar">("image");
  const [audioSubKind, setAudioSubKind] = useState<"audio_tts" | "audio_sfx">("audio_tts");
  const activeKind: Kind =
    tab === "audio" ? audioSubKind : (tab as Kind);

  const [items, setItems] = useState<Generation[]>([]);
  const [historyCursor, setHistoryCursor] = useState("");
  const [historyHasMore, setHistoryHasMore] = useState(false);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyLoadingMore, setHistoryLoadingMore] = useState(false);
  const [bindings, setBindings] = useState<BindingsStatus | null>(null);
  const [status, setStatus] = useState("");
  const [generating, setGenerating] = useState(false);
  // Snapshot of the request in flight so its placeholder card stays on the
  // tab it was submitted from and keeps the submitted prompt and model.
  const [inFlight, setInFlight] = useState<{ kind: string; prompt: string; model: string; costUSD: number } | null>(null);
  const [creatingDraft, setCreatingDraft] = useState(false);
  const [generatingDraftId, setGeneratingDraftId] = useState<number | null>(null);
  const [deletingId, setDeletingId] = useState<number | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<Generation | null>(null);
  const [deleteError, setDeleteError] = useState("");
  const [selected, setSelected] = useState<Generation | null>(null);
  // Details belong to the tab they were opened from: switching media
  // type closes them instead of showing an image's details over videos.
  useEffect(() => {
    setSelected((cur) => (cur && cur.kind !== activeKind ? null : cur));
  }, [activeKind]);
  const [lightbox, setLightbox] = useState<Generation | null>(null);
  const [createOpen, setCreateOpen] = useState(false);

  // Per-kind composer state.
  const [prompt, setPrompt] = useState("");
  const [imageModel, setImageModel] = useState<ImageModel>("gpt-image-2");
  const [imageSize, setImageSize] = useState("1024x1024");
  const [imageResolution, setImageResolution] = useState("1K");
  const [imageQuality, setImageQuality] = useState("auto");
  const [imageFormat, setImageFormat] = useState(DEFAULT_IMAGE_FORMAT);
  const [durations, setDurations] = useState<Record<DurationKind, number>>({
    video: 5,
    audio_sfx: 5,
    music: 30,
  });
  const [aspect, setAspect] = useState("16:9");
  const [videoNoSound, setVideoNoSound] = useState(false);
  const [videoResolution, setVideoResolution] = useState("720p");
  const [videoReferencePurpose, setVideoReferencePurpose] =
    useState<VideoReferencePurpose>("identity");
  const [voice, setVoice] = useState("");
  // Video model picker — live-loaded from /models?kind=video.
  // Auto-snaps to the first listed model when the dropdown lands.
  const [videoModel, setVideoModel] = useState<string>("");
  const [audioModel, setAudioModel] = useState<string>("");
  const [sfxModel, setSfxModel] = useState<string>("");
  const [musicModel, setMusicModel] = useState<string>("");
  const [music, setMusic] = useState<MusicSettings>(initialMusic);
  const [sunoUnavailable, setSunoUnavailable] = useState(false);
  useEffect(() => {
    setMusic(initialMusic);
    setMusicModel("");
    setSunoUnavailable(false);
  }, [projectId]);
  const changeMusicModel = (model: string) => {
    setMusicModel(model);
    setMusic(cur => ({...cur, editId: 0, plan: "", seed: ""}));
  };
  // safe_mode (image gen + edit) — Venice's own default is true (blurs
  // adult-classified output); sidecar defaults to false so the API
  // returns whatever the model produced. Panel flag mirrors that.
  const [safeMode, setSafeMode] = useState(false);
  // Avatar (talking-head) state — replica/avatar picker + selection.
  const [avatars, setAvatars] = useState<AvatarEntry[]>([]);
  const [selectedAvatar, setSelectedAvatar] = useState("");
  const [avatarEngine, setAvatarEngine] = useState("avatar_v");
  const [avatarFast, setAvatarFast] = useState(false);
  const [avatarResolution, setAvatarResolution] = useState("1080p");
  const [avatarAspect, setAvatarAspect] = useState("16:9");
  const [avatarMotionPrompt, setAvatarMotionPrompt] = useState("");
  const [avatarExpressiveness, setAvatarExpressiveness] = useState("");
  const [avatarCaps, setAvatarCaps] = useState<AvatarCapabilities | null>(null);
  const [avatarCreateJobs, setAvatarCreateJobs] = useState<AvatarCreateJob[]>([]);
  const [avatarCreateOpen, setAvatarCreateOpen] = useState(false);
  const [avatarCreateName, setAvatarCreateName] = useState("");
  const [avatarCreateSourceType, setAvatarCreateSourceType] = useState<"photo" | "prompt" | "video">("photo");
  const [avatarCreateSource, setAvatarCreateSource] = useState("");
  const [avatarCreatePrompt, setAvatarCreatePrompt] = useState("");
  const [avatarCreating, setAvatarCreating] = useState(false);
  // Voices — HeyGen needs an explicit voice_id (Tavus bakes voice into
  // the replica, so this stays empty there). Reuses the `voice` state.
  const [voices, setVoices] = useState<VoiceEntry[]>([]);
  const [voiceIdentities, setVoiceIdentities] = useState<MediaIdentity[]>([]);
  const [voiceCreateOpen, setVoiceCreateOpen] = useState(false);
  const [voiceCreateName, setVoiceCreateName] = useState("");
  const [voiceCreateProvider, setVoiceCreateProvider] = useState("");
  const [voiceCreateSourceType, setVoiceCreateSourceType] = useState<"prompt" | "audio">("prompt");
  const [voiceCreateDescription, setVoiceCreateDescription] = useState("");
  const [voiceCreateModel, setVoiceCreateModel] = useState("eleven_ttv_v3");
  const [voiceCreatePreviewText, setVoiceCreatePreviewText] = useState("");
  const [voiceCreateEnhance, setVoiceCreateEnhance] = useState(true);
  const [voiceCreateAudio, setVoiceCreateAudio] = useState("");
  const [voiceCreateAudioFilename, setVoiceCreateAudioFilename] = useState("");
  const [voiceCreateTranscript, setVoiceCreateTranscript] = useState("");
  const [voiceCreateLanguage, setVoiceCreateLanguage] = useState("en");
  const [voiceCreating, setVoiceCreating] = useState(false);
  const [audioFormat, setAudioFormat] = useState("mp3");
  const [audioSpeed, setAudioSpeed] = useState(1);
  // Reference-image state. When one or more source images are present,
  // image generation routes through image.edit. Models expose a max source
  // image count; the panel enforces that before submit.
  const [sourceImages, setSourceImages] = useState<SourceImageRef[]>([]);
  const [editModel, setEditModel] = useState<EditModel>("firered-image-edit");
  const isEditMode = activeKind === "image" && sourceImages.length > 0;
  // Live-loaded model lists for the bound provider, refreshed on tab
  // switch and binding change. Image generation and image edit can be
  // different provider-side buckets (Venice image vs inpaint), so keep
  // edit models separate.
  const [liveModels, setLiveModels] = useState<LiveModel[] | null>(null);
  const [editLiveModels, setEditLiveModels] = useState<LiveModel[] | null>(null);
  const [liveProvider, setLiveProvider] = useState<string>("");
  const [modelsLoading, setModelsLoading] = useState(false);
  const [editModelsLoading, setEditModelsLoading] = useState(false);
  // In-flight video jobs (queued / polling). Shown as a small badge
  // above the video gallery so the user knows something is cooking
  // between submit and the eventual media.generated event.
  const [videoJobs, setVideoJobs] = useState<VideoJob[]>([]);
  const [estimate, setEstimate] = useState<GenerationEstimate | null>(null);
  const [estimateLoading, setEstimateLoading] = useState(false);
  const [storageFolders, setStorageFolders] = useState<Record<Kind, string>>({
    image: "",
    video: "",
    audio_tts: "",
    audio_sfx: "",
    music: "",
    avatar: "",
  });
  const [folderSuggestions, setFolderSuggestions] = useState<string[]>([]);
  const activeKindRef = useRef<Kind>(activeKind);
  const promptRef = useRef(prompt);
  const promptInputRef = useRef<HTMLTextAreaElement | null>(null);
  const historyRequestRef = useRef(0);
  activeKindRef.current = activeKind;
  promptRef.current = prompt;
  const durationKind: DurationKind | null =
    activeKind === "video" || activeKind === "audio_sfx" || activeKind === "music"
      ? activeKind
      : null;
  const duration = durationKind ? durations[durationKind] : durations.video;
  const setDuration = (value: number) => {
    if (!durationKind) return;
    setDurations((current) => ({
      ...current,
      [durationKind]: clampDuration(durationKind, value),
    }));
  };
  const storageFolder = storageFolders[activeKind] || "";
  const setStorageFolder = (v: string) =>
    setStorageFolders((cur) => ({ ...cur, [activeKind]: v }));

  const loadBindings = useCallback(async () => {
    try {
      const res = await fetch(`${API}/bindings?project_id=${encodeURIComponent(projectId)}`, {
        credentials: "same-origin",
      });
      if (!res.ok) return;
      const data = (await res.json()) as BindingsStatus;
      setBindings(data);
    } catch {}
  }, [projectId]);

  const loadGenerations = useCallback(async (cursor = "") => {
    const requestedKind = activeKind;
    const requestID = ++historyRequestRef.current;
    const append = cursor !== "";
    if (append) setHistoryLoadingMore(true);
    else setHistoryLoading(true);
    try {
      const params = new URLSearchParams({
        project_id: projectId,
        kind: activeKind,
        limit: String(HISTORY_PAGE_SIZE),
      });
      if (cursor) params.set("cursor", cursor);
      const res = await fetch(
        `${API}/generations?${params.toString()}`,
        { credentials: "same-origin" },
      );
      if (requestID !== historyRequestRef.current || !shouldCommitScopedResponse(requestedKind, activeKindRef.current)) return;
      if (!res.ok) {
        setStatus(`Error: ${res.status}`);
        return;
      }
      const data = await res.json();
      if (requestID !== historyRequestRef.current || !shouldCommitScopedResponse(requestedKind, activeKindRef.current)) return;
      const incoming: Generation[] = Array.isArray(data.generations) ? data.generations : [];
      setItems((current) => mergeHistoryPage(current, incoming, append));
      setHistoryCursor(String(data.next_cursor || ""));
      setHistoryHasMore(Boolean(data.has_more));
      setStatus("");
    } catch (e) {
      if (requestID === historyRequestRef.current && shouldCommitScopedResponse(requestedKind, activeKindRef.current)) {
        setStatus("Error: " + (e as Error).message);
      }
    } finally {
      if (requestID === historyRequestRef.current && shouldCommitScopedResponse(requestedKind, activeKindRef.current)) {
        setHistoryLoading(false);
        setHistoryLoadingMore(false);
      }
    }
  }, [projectId, activeKind]);

  const loadAvatars = useCallback(async () => {
    try {
      const res = await fetch(`${API}/avatars?project_id=${encodeURIComponent(projectId)}`, {
        credentials: "same-origin",
      });
      if (!res.ok) return;
      const data = await res.json();
      const list: AvatarEntry[] = Array.isArray(data.avatars) ? data.avatars : [];
      setAvatars(list);
      if (list.length > 0 && !list.some((x) => x.id === selectedAvatar)) {
        setSelectedAvatar(list[0].id);
      }
    } catch {}
  }, [projectId, selectedAvatar]);

  const loadAvatarCreateJobs = useCallback(async () => {
    try {
      const res = await fetch(`${API}/avatar-create-jobs?project_id=${encodeURIComponent(projectId)}`, {
        credentials: "same-origin",
      });
      if (!res.ok) return [];
      const data = await res.json();
      const jobs: AvatarCreateJob[] = Array.isArray(data.jobs) ? data.jobs : [];
      setAvatarCreateJobs(jobs);
      return jobs;
    } catch {
      return [];
    }
  }, [projectId]);

  const loadAvatarCapabilities = useCallback(async () => {
    try {
      const res = await fetch(
        `${API}/avatar-capabilities?project_id=${encodeURIComponent(projectId)}`,
        { credentials: "same-origin" },
      );
      if (!res.ok) return;
      const data = await res.json();
      setAvatarCaps({
        bound: !!data.bound,
        provider: data.provider || "",
        source_types: Array.isArray(data.source_types) ? data.source_types : [],
        notes: data.notes || "",
      });
    } catch {}
  }, [projectId]);

  const loadVoiceIdentities = useCallback(async () => {
    try {
      const res = await fetch(
        `${API}/identities?project_id=${encodeURIComponent(projectId)}&kind=voice`,
        { credentials: "same-origin" },
      );
      if (!res.ok) return;
      const data = await res.json();
      setVoiceIdentities(Array.isArray(data.identities) ? data.identities : []);
    } catch {}
  }, [projectId]);

  const loadVoices = useCallback(async () => {
    const requestedKind = activeKind;
    try {
      const res = await fetch(
        `${API}/voices?project_id=${encodeURIComponent(projectId)}&kind=${encodeURIComponent(activeKind)}`,
        { credentials: "same-origin" },
      );
      if (!shouldCommitScopedResponse(requestedKind, activeKindRef.current)) return;
      if (!res.ok) return;
      const data = await res.json();
      if (!shouldCommitScopedResponse(requestedKind, activeKindRef.current)) return;
      const list: VoiceEntry[] = Array.isArray(data.voices) ? data.voices : [];
      setVoices(list);
    } catch {}
  }, [activeKind, projectId]);

  useEffect(() => {
    loadBindings();
  }, [loadBindings]);
  useEffect(() => {
    setItems([]);
    setHistoryCursor("");
    setHistoryHasMore(false);
    loadGenerations();
  }, [loadGenerations]);

  useEffect(() => {
    if (!bindings?.storage?.bound) {
      setFolderSuggestions([]);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(() => {
      const params = new URLSearchParams({
        project_id: projectId,
        folder: "/",
        recursive: "true",
        limit: "240",
      });
      if (storageFolder.trim()) params.set("q", storageFolder.trim());
      fetch(`${API}/storage-files?${params.toString()}`, { credentials: "same-origin" })
        .then((r) => (r.ok ? r.json() : null))
        .then((data) => {
          if (cancelled || !data) return;
          setFolderSuggestions(storageFoldersFromFiles(data.files || []));
        })
        .catch(() => {
          if (!cancelled) setFolderSuggestions([]);
        });
    }, 250);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [bindings?.storage?.bound, projectId, storageFolder]);

  useEffect(() => {
    const types = avatarCaps?.source_types || [];
    if (types.length > 0 && !types.includes(avatarCreateSourceType)) {
      const next = types.find((x) => x === "photo" || x === "prompt" || x === "video");
      if (next) setAvatarCreateSourceType(next as "photo" | "prompt" | "video");
    }
  }, [avatarCaps, avatarCreateSourceType]);

  // Poll in-flight video jobs every 5s while the Videos tab is active.
  // 5s is finer than the sidecar's 15s worker tick so the user sees the
  // failed→cleared transition promptly when the worker gives up. When
  // a job transitions queued|polling|finalizing → complete we also force a
  // gallery refresh — belt-and-suspenders for the rare case where the
  // media.generated event was dropped or missed by the EventSource.
  useEffect(() => {
    if (activeKind !== "video" && activeKind !== "avatar" && activeKind !== "music") return;
    let cancelled = false;
    let prevInFlight = new Set<number>();
    const load = () => {
      fetch(`${API}/video-jobs?project_id=${encodeURIComponent(projectId)}`, {
        credentials: "same-origin",
      })
        .then((r) => (r.ok ? r.json() : null))
        .then((data) => {
          if (cancelled || !data) return;
          const jobs = Array.isArray(data.jobs) ? data.jobs : [];
          setVideoJobs(jobs);
          const nowInFlight = new Set<number>(
            jobs
              .filter(
                (j: { status: string }) =>
                  j.status === "queued" || j.status === "polling" || j.status === "finalizing",
              )
              .map((j: { id: number }) => j.id),
          );
          // Any job that was in-flight last tick and isn't now → either
          // completed or failed. Refresh the gallery to surface the new row.
          let transitioned = false;
          for (const id of prevInFlight) if (!nowInFlight.has(id)) transitioned = true;
          if (transitioned) loadGenerations();
          prevInFlight = nowInFlight;
        })
        .catch(() => {});
    };
    load();
    const t = window.setInterval(load, 5000);
    return () => {
      cancelled = true;
      window.clearInterval(t);
    };
  }, [activeKind, projectId, loadGenerations]);

  useEffect(() => {
    if (!status.startsWith("Error") && !status.startsWith("Delete failed")) return;
    const current = status;
    const timer = window.setTimeout(() => {
      setStatus((value) => (value === current ? "" : value));
    }, 12000);
    return () => window.clearTimeout(timer);
  }, [status]);

  useEffect(() => {
    if (activeKind !== "avatar") return;
    let cancelled = false;
    let prevInFlight = new Set<number>();
    const load = async () => {
      const jobs = await loadAvatarCreateJobs();
      if (cancelled) return;
      const nowInFlight = new Set<number>(
        jobs.filter((j) => j.status === "queued" || j.status === "training").map((j) => j.id),
      );
      let transitioned = false;
      for (const id of prevInFlight) if (!nowInFlight.has(id)) transitioned = true;
      if (transitioned) loadAvatars();
      prevInFlight = nowInFlight;
    };
    loadAvatarCapabilities();
    load();
    const t = window.setInterval(load, 5000);
    return () => {
      cancelled = true;
      window.clearInterval(t);
    };
  }, [activeKind, loadAvatarCapabilities, loadAvatarCreateJobs, loadAvatars]);

  // Load the avatar/replica list and provider voice catalog when the
  // active path needs voice selection. Avatar reads avatar_provider;
  // audio_tts reads audio_provider (ElevenLabs).
  useEffect(() => {
    if (activeKind !== "avatar" && activeKind !== "audio_tts") return;
    if (activeKind === "avatar") {
      loadAvatars();
    }
    loadVoices();
    if (activeKind === "audio_tts") loadVoiceIdentities();
  }, [activeKind, bindings, loadAvatars, loadVoiceIdentities, loadVoices, projectId]);

  // Live-load the model list whenever the active kind or the bound
  // provider for that kind changes. The sidecar caches per-(provider,
  // kind) for 10 min so this is cheap on tab switches.
  useEffect(() => {
    const currentBoundSlug = bindings?.[activeKind]?.slug || "";
    if (!currentBoundSlug) {
      setLiveModels(null);
      setEditLiveModels(null);
      setLiveProvider("");
      setModelsLoading(false);
      setEditModelsLoading(false);
      return;
    }
    let cancelled = false;
    setLiveModels(null);
    setLiveProvider("");
    setModelsLoading(true);
    fetch(
      `${API}/models?project_id=${encodeURIComponent(projectId)}&kind=${encodeURIComponent(activeKind)}`,
      { credentials: "same-origin" },
    )
      .then((r) => r.ok ? r.json() : null)
      .then((data) => {
        if (cancelled || !data) return;
        if (Array.isArray(data.models)) {
          setLiveModels(data.models);
          setLiveProvider(String(data.provider || ""));
          if (activeKind === "music") setSunoUnavailable(!!data.unavailable?.includes("suno"));
          // Snap the active model to the first live option when the
          // current selection isn't in the new list (e.g. user switched
          // provider, or first load of a kind whose model state is "").
          if (data.models.length > 0) {
            if (activeKind === "image") {
              const have = data.models.some(
                (m: { id: string }) => m.id === imageModel,
              );
              if (!have) setImageModel(data.models[0].id as ImageModel);
            } else if (activeKind === "video") {
              const have = data.models.some(
                (m: { id: string }) => m.id === videoModel,
              );
              if (!have) setVideoModel(data.models[0].id);
            } else if (activeKind === "audio_tts") {
              const have = data.models.some(
                (m: { id: string }) => m.id === audioModel,
              );
              if (!have) setAudioModel(data.models[0].id);
            } else if (activeKind === "audio_sfx") {
              const have = data.models.some(
                (m: { id: string }) => m.id === sfxModel,
              );
              if (!have) setSfxModel(data.models[0].id);
            } else if (activeKind === "music") {
              const have = data.models.some(
                (m: { id: string }) => m.id === musicModel,
              );
              if (!have) changeMusicModel(data.models[0].id);
            }
          }
        }
      })
      .catch(() => {
        if (!cancelled) setLiveModels(null);
      })
      .finally(() => {
        if (!cancelled) setModelsLoading(false);
      });
    if (activeKind === "image") {
      setEditLiveModels(null);
      setEditModelsLoading(true);
      fetch(
        `${API}/models?project_id=${encodeURIComponent(projectId)}&kind=image&capability=image.edit`,
        { credentials: "same-origin" },
      )
        .then((r) => r.ok ? r.json() : null)
        .then((data) => {
          if (cancelled || !data) return;
          const models = Array.isArray(data.models) ? data.models : [];
          setEditLiveModels(models);
          if (models.length > 0 && !models.some((m: LiveModel) => m.id === editModel)) {
            setEditModel(models[0].id);
          }
        })
        .catch(() => {
          if (!cancelled) setEditLiveModels(null);
        })
        .finally(() => {
          if (!cancelled) setEditModelsLoading(false);
        });
    } else {
      setEditLiveModels(null);
      setEditModelsLoading(false);
    }
    return () => {
      cancelled = true;
    };
  }, [activeKind, bindings, projectId]);

  // Live refresh — dispatcher fires media.generated on every success.
  // Refresh when the event's kind matches the current tab; otherwise
  // just refresh bindings (cheap) so the badge updates without
  // shuffling the visible gallery.
  useAppEvents<{ kind: Kind }>("media-studio", projectId, (ev) => {
    if (ev.topic === "media.generated") {
      if (ev.data?.kind === activeKind) loadGenerations();
    }
  });

  const currentBinding = bindings ? bindings[activeKind] : null;
  const isBound = !!currentBinding?.bound;

  // Find the currently-selected model's full entry so the composer
  // can render constrained dropdowns (aspect / duration / resolution)
  // and decide whether to show the reference-image input for
  // image-to-video models.
  const currentModelId =
    activeKind === "image"
      ? (isEditMode ? editModel : imageModel)
      : activeKind === "video"
        ? videoModel
        : activeKind === "audio_tts"
          ? audioModel
          : activeKind === "audio_sfx"
            ? sfxModel
            : activeKind === "music"
              ? musicModel
              : "";
  const currentModelList = activeKind === "image" && isEditMode ? editLiveModels : liveModels;
  const currentModel: LiveModel | undefined =
    currentModelList?.find((m) => m.id === currentModelId);
  const selectedImageProvider = selectedModelProvider(
    currentModel?.provider,
    imageModel,
    liveProvider,
  );
  const audioProviders: ProviderBinding[] = bindings?.audio_tts.providers?.length
    ? bindings.audio_tts.providers
    : bindings?.audio_tts.slug
      ? [{ connection_id: 0, slug: bindings.audio_tts.slug, default: true }]
      : [];
  const voiceProviderCount = audioProviders.filter((item) =>
    voiceProviderSupportsCreation(item.slug)
  ).length;
  const selectedAudioProvider = currentModel?.provider || providerFromQualifiedId(audioModel) || audioProviders[0]?.slug || "";
  useEffect(() => {
    if (activeKind !== "audio_tts" || !selectedAudioProvider) return;
    const candidates = voices.filter((item) => !item.provider || item.provider === selectedAudioProvider);
    const trackedVoiceIDs = voiceIdentities
      .filter((identity) => identity.status === "ready" && identity.provider === selectedAudioProvider)
      .map((identity) => voiceProviderCount > 1
        ? `${identity.provider}:${identity.provider_identity_id}`
        : identity.provider_identity_id);
    if (shouldReplaceVoiceSelection(voice, candidates.map((item) => item.id), trackedVoiceIDs)) {
      setVoice(candidates[0]?.id || trackedVoiceIDs[0] || "");
    }
  }, [activeKind, selectedAudioProvider, voiceIdentities, voiceProviderCount, voices, voice]);
  useEffect(() => {
    const formats = ttsOutputFormats(selectedAudioProvider);
    if (formats.length > 0 && !formats.includes(audioFormat)) {
      setAudioFormat(formats[0]);
    }
  }, [selectedAudioProvider, audioFormat]);
  const promptLength = Array.from(prompt).length;
  const promptLimit =
    currentModel?.prompt_char_limit ||
    (activeKind === "video" && currentBinding?.slug === "venice-ai" ? 2500 : 0);
  const promptTooLong = promptLimit > 0 && promptLength > promptLimit;
  const activeGeneratingModel =
    activeKind === "image"
      ? (isEditMode ? editModel : imageModel)
      : activeKind === "video"
        ? videoModel
        : activeKind === "audio_tts"
          ? audioModel
          : activeKind === "audio_sfx"
            ? sfxModel
            : activeKind === "music"
              ? musicModel
              : selectedAvatar;
  const pendingVideoJobs =
    activeKind === "video" || activeKind === "avatar" || activeKind === "music"
      ? videoJobs.filter(
          (j) =>
            (j.kind || "video") === activeKind &&
            (j.status === "queued" || j.status === "polling" || j.status === "finalizing"),
        )
      : [];
  // Video reference-image is allowed for both standard (text-to-video)
  // and image-to-video models — required for the latter, optional
  // hint for the former (Venice's queue accepts image_url on most).
  const videoNeedsSource =
    activeKind === "video" && videoSourceRequired(currentModel?.model_type, videoModel);
  const showVideoRefInput =
    activeKind === "video" && (!!currentModel?.supports_image_to_video || videoNeedsSource);
  const videoIsReferenceModel =
    activeKind === "video" && isReferenceToVideoModel(videoModel);
  const videoSourceMissing = videoNeedsSource && sourceImages.length === 0;
  const draftHasInlineSource = sourceImages.some((source) => !isDurableMediaReference(source.value));
  const editSourceLimit =
    activeKind === "image"
      ? currentModel?.max_source_images || EDIT_MODEL_SOURCE_LIMITS[editModel] || 1
      : 1;
  const videoSourceLimit =
    activeKind === "video" && showVideoRefInput
      ? isReferenceToVideoModel(videoModel)
        ? Math.min(
            currentModel?.max_source_images || videoReferenceImageLimit(videoModel, videoReferencePurpose),
            videoReferenceImageLimit(videoModel, videoReferencePurpose),
          )
        : currentModel?.max_source_images || 1
      : 1;
  const referenceInputMax = activeKind === "image" ? editSourceLimit : videoSourceLimit;
  const promptReferences = videoIsReferenceModel
    ? videoPromptReferences(videoModel, videoReferencePurpose, sourceImages.length)
    : [];

  const addSourceImage = (value: string, label: string) => {
    const trimmed = value.trim();
    if (!trimmed) return;
    setSourceImages((cur) => {
      const withoutExisting = cur.filter((x) => x.value !== trimmed);
      return [...withoutExisting, { value: trimmed, label }].slice(0, referenceInputMax);
    });
  };
  const removeSourceImage = (index: number) => {
    setSourceImages((cur) => cur.filter((_, i) => i !== index));
  };
  const insertVideoPromptReference = (token: string) => {
    const input = promptInputRef.current;
    const selectionStart = input?.selectionStart ?? prompt.length;
    const selectionEnd = input?.selectionEnd ?? selectionStart;
    const next = insertPromptToken(prompt, token, selectionStart, selectionEnd);
    setPrompt(next.value);
    window.requestAnimationFrame(() => {
      const current = promptInputRef.current;
      if (!current) return;
      current.focus();
      current.setSelectionRange(next.cursor, next.cursor);
    });
  };

  // Auto-snap aspect / duration / resolution when the user picks a
  // different model whose constraint set doesn't include the current
  // value. Defaults to the model's default* field when set, else the
  // first listed option.
  useEffect(() => {
    if (!currentModel) return;
    if (activeKind === "image" && !isEditMode) {
      const pixelSizes = currentModel.pixel_sizes && currentModel.pixel_sizes.length > 0
        ? currentModel.pixel_sizes
        : IMAGE_SIZES[imageModel] || [];
      if (pixelSizes.length > 0 && !pixelSizes.includes(imageSize)) {
        setImageSize(pixelSizes[0]);
      }
      if (currentModel.resolutions && currentModel.resolutions.length > 0
          && !currentModel.resolutions.includes(imageResolution)) {
        setImageResolution(currentModel.default_resolution || currentModel.resolutions[0]);
      }
      if (currentModel.aspect_ratios && currentModel.aspect_ratios.length > 0
          && !currentModel.aspect_ratios.includes(aspect)) {
        setAspect(currentModel.default_aspect_ratio || currentModel.aspect_ratios[0]);
      }
      if (!selectedImageProvider || selectedImageProvider === "openai-api" || selectedImageProvider === "openai-codex") {
        if (isGptImage(imageModel) && !GPT_IMAGE_QUALITIES.includes(imageQuality)) {
          setImageQuality("auto");
        } else if (imageModel === "dall-e-3" && !DALLE3_QUALITIES.includes(imageQuality)) {
          setImageQuality("standard");
        }
      }
    }
    if (currentModel.aspect_ratios && currentModel.aspect_ratios.length > 0
        && !currentModel.aspect_ratios.includes(aspect)) {
      setAspect(currentModel.default_aspect_ratio || currentModel.aspect_ratios[0]);
    }
    if (activeKind === "video" && currentModel.resolutions && currentModel.resolutions.length > 0
        && !currentModel.resolutions.includes(videoResolution)) {
      setVideoResolution(currentModel.default_resolution || currentModel.resolutions[0]);
    }
    if (currentModel.durations && currentModel.durations.length > 0) {
      const want = `${duration}s`;
      if (!currentModel.durations.includes(want)) {
        const first = currentModel.durations[0];
        const n = parseInt(first.replace(/[^\d]/g, ""), 10);
        if (!isNaN(n)) setDuration(n);
      }
    }
  }, [currentModelId, activeKind, isEditMode]); // eslint-disable-line react-hooks/exhaustive-deps

  const createAvatar = async () => {
    if (avatarCreating) return;
    const requestedKind: Kind = "avatar";
    const commitStatus = (message: string) => {
      if (shouldCommitScopedResponse(requestedKind, activeKindRef.current)) setStatus(message);
    };
    const name = avatarCreateName.trim();
    if (!name) {
      setStatus("Avatar name required.");
      return;
    }
    if (avatarCreateSourceType === "photo" && !avatarCreateSource.trim()) {
      setStatus("Photo avatar source required.");
      return;
    }
    if (avatarCreateSourceType === "prompt" && !avatarCreatePrompt.trim()) {
      setStatus("Prompt avatar text required.");
      return;
    }
    setAvatarCreating(true);
    setStatus("Creating avatar…");
    try {
      const body: Record<string, unknown> = {
        project_id: projectId,
        name,
        source_type: avatarCreateSourceType,
      };
      if (avatarCreateSourceType === "photo") body.source_image = avatarCreateSource.trim();
      if (avatarCreateSourceType === "prompt") body.prompt = avatarCreatePrompt.trim();
      if (avatarCreateSourceType === "video") body.source_video = avatarCreateSource.trim();
      const res = await fetch(`${API}/avatar-create?project_id=${encodeURIComponent(projectId)}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const text = await res.text();
      if (!res.ok) {
        commitStatus(`Error ${res.status}: ${text.slice(0, 300)}`);
        return;
      }
      let result: { isError?: boolean; content?: { type: string; text?: string }[]; _meta?: { status?: string } } = {};
      try {
        result = JSON.parse(text);
      } catch {}
      if (result.isError) {
        const msg = result.content?.find((c) => c.type === "text")?.text || "avatar creation failed";
        commitStatus(`Error: ${msg}`);
        return;
      }
      commitStatus(result._meta?.status === "completed" ? "Avatar created." : "Avatar creation started.");
      setAvatarCreateName("");
      setAvatarCreateSource("");
      setAvatarCreatePrompt("");
      await loadAvatarCreateJobs();
      await loadAvatars();
    } catch (e) {
      commitStatus("Error: " + (e as Error).message);
    } finally {
      setAvatarCreating(false);
    }
  };

  const createVoice = async () => {
    if (voiceCreating) return;
    const requestedKind: Kind = "audio_tts";
    const commitStatus = (message: string) => {
      if (shouldCommitScopedResponse(requestedKind, activeKindRef.current)) setStatus(message);
    };
    const name = voiceCreateName.trim();
    const description = voiceCreateDescription.trim();
    const voiceCapableProviders = audioProviders.filter((item) =>
      voiceProviderSupportsCreation(item.slug)
    );
    const provider = voiceCreateProvider ||
      voiceCapableProviders.find((item) => item.slug === selectedAudioProvider)?.slug ||
      voiceCapableProviders[0]?.slug;
    const sourceType = voiceProviderSupportsPrompt(provider) ? voiceCreateSourceType : "audio";
    if (!name) {
      setStatus("Voice name required.");
      return;
    }
    if (!provider) {
      setStatus("Voice provider required.");
      return;
    }
    if (sourceType === "prompt" && description.length < 20) {
      setStatus("Voice description must be at least 20 characters.");
      return;
    }
    if (sourceType === "audio" && !voiceCreateAudio.trim()) {
      setStatus("Voice audio sample required.");
      return;
    }
    setVoiceCreating(true);
    setStatus("Creating voice…");
    try {
      const options: Record<string, unknown> = sourceType === "prompt"
        ? provider === "minimax-audio"
          ? { preview_text: voiceCreatePreviewText.trim() || "Hello, this is a preview of my new voice." }
          : {
            model_id: voiceCreateModel,
            auto_generate_text: !voiceCreatePreviewText.trim(),
            should_enhance: voiceCreateEnhance,
            quality: 0.9,
            loudness: 0.5,
            output_format: "mp3_44100_128",
          }
        : provider === "fish-audio"
          ? { visibility: "private", enhance_audio_quality: voiceCreateEnhance, generate_sample: true }
          : provider === "minimax-audio"
            ? {
              need_noise_reduction: voiceCreateEnhance,
              need_volume_normalization: voiceCreateEnhance,
              language_boost: "auto",
            }
            : provider === "elevenlabs"
              ? { remove_background_noise: voiceCreateEnhance }
              : {};
      if (sourceType === "prompt" && provider === "elevenlabs" && voiceCreatePreviewText.trim()) {
        options.text = voiceCreatePreviewText.trim();
      }
      const request: Record<string, unknown> = {
        project_id: projectId,
        kind: "voice",
        provider,
        name,
        source_type: sourceType,
        voice_description: description,
        preview_text: voiceCreatePreviewText.trim(),
        language: voiceCreateLanguage.trim() || "en",
        labels: { created_in: "media-studio" },
        options,
      };
      if (sourceType === "audio") {
        request.source_audio = voiceCreateAudio.trim();
        if (voiceCreateAudioFilename.trim()) request.source_audio_filename = voiceCreateAudioFilename.trim();
        if (voiceCreateTranscript.trim()) request.transcripts = [voiceCreateTranscript.trim()];
      }
      const res = await fetch(
        `${API}/identity-create?project_id=${encodeURIComponent(projectId)}`,
        {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(request),
        },
      );
      const text = await res.text();
      if (!res.ok) {
        commitStatus(`Error ${res.status}: ${text.slice(0, 300)}`);
        return;
      }
      let result: {
        isError?: boolean;
        content?: { type: string; text?: string }[];
        _meta?: { provider_identity_id?: string; identity?: MediaIdentity };
      } = {};
      try {
        result = JSON.parse(text);
      } catch {}
      if (result.isError) {
        const msg = result.content?.find((c) => c.type === "text")?.text || "voice creation failed";
        commitStatus(`Error: ${msg}`);
        return;
      }
      const providerVoiceID = result._meta?.provider_identity_id || result._meta?.identity?.provider_identity_id || "";
      const routedVoiceID = providerVoiceID && voiceCapableProviders.length > 1
        ? `${provider}:${providerVoiceID}`
        : providerVoiceID;
      const providerModel = liveModels?.find((item) => item.provider === provider);
      if (providerModel) setAudioModel(providerModel.id);
      if (routedVoiceID) setVoice(routedVoiceID);
      setVoiceCreateName("");
      setVoiceCreateDescription("");
      setVoiceCreatePreviewText("");
      setVoiceCreateAudio("");
      setVoiceCreateAudioFilename("");
      setVoiceCreateTranscript("");
      setVoiceCreateLanguage("en");
      setVoiceCreateOpen(false);
      commitStatus("Voice created.");
      await loadVoiceIdentities();
      await loadVoices();
      if (routedVoiceID) setVoice(routedVoiceID);
    } catch (e) {
      commitStatus("Error: " + (e as Error).message);
    } finally {
      setVoiceCreating(false);
    }
  };

  const buildGenerationBody = (mode: "generate" | "plan" | "estimate" = "estimate"): Record<string, unknown> | null => {
    const body: Record<string, unknown> = {
      kind: activeKind,
      prompt,
      project_id: projectId,
    };
    if (storageFolder.trim()) body.storage_folder = storageFolder.trim();
    if (activeKind === "image") {
      if (isEditMode) {
        if (sourceImages.length > editSourceLimit) {
          setStatus(`Error: ${editModel} supports at most ${editSourceLimit} source image${editSourceLimit === 1 ? "" : "s"}.`);
          return null;
        }
        body.model = editModel;
        if (sourceImages.length === 1) {
          body.source_image = sourceImages[0].value;
        } else {
          body.source_images = sourceImages.map((x) => x.value);
        }
        body.options = { output_format: imageFormat, safe_mode: safeMode };
      } else {
        body.model = imageModel;
        const wantsAspect = !!currentModel?.aspect_ratios?.length;
        const wantsResolution = !!currentModel?.resolutions?.length;
        const wantsPixelSize = !wantsAspect || !!currentModel?.pixel_sizes?.length;
        if (wantsPixelSize) body.size = imageSize;
        if (wantsAspect) body.aspect = aspect;
        if (wantsResolution) body.resolution = imageResolution;
        body.options = imageGenerationOptions(
          selectedImageProvider,
          imageModel,
          imageQuality,
          imageFormat,
          safeMode,
        );
      }
    } else if (activeKind === "video") {
      if (videoModel) body.model = videoModel;
      body.duration = duration;
      if (shouldSendVideoAspect(currentModel?.aspect_ratios, !!currentModel)) {
        body.aspect = aspect;
      }
      const videoOptions: Record<string, unknown> = {};
      if (currentModel?.resolutions?.length) {
        videoOptions.resolution = videoResolution;
      }
      if (videoNoSound) {
        videoOptions.audio = false;
      }
      if (Object.keys(videoOptions).length > 0) {
        body.options = videoOptions;
      }
      // R2V references use a provider-neutral group. The sidecar maps
      // identity groups to Kling elements and flattens them for models
      // whose native API accepts ordered reference images.
      if (showVideoRefInput && sourceImages.length > 0) {
        if (sourceImages.length > videoSourceLimit) {
          setStatus(
            `Error: ${videoModel} supports at most ${videoSourceLimit} ` +
            `${videoReferencePurpose === "identity" ? "identity" : "reference"} images.`,
          );
          return null;
        }
        Object.assign(
          body,
          buildVideoReferencePayload(
            videoModel,
            videoReferencePurpose,
            sourceImages.map((x) => x.value),
          ),
        );
      }
    } else if (activeKind === "audio_tts") {
      if (audioModel) body.model = audioModel;
      if (voice && ttsProviderUsesSeparateVoice(selectedAudioProvider)) body.voice = voice;
      if (selectedAudioProvider === "fish-audio") {
        body.options = {
          output_format: audioFormat,
          prosody: { speed: audioSpeed, normalize_loudness: true },
        };
      } else if (selectedAudioProvider === "deepgram") {
        body.options = { output_format: audioFormat };
      } else if (selectedAudioProvider === "cartesia") {
        body.options = {
          output_format: audioFormat,
          generation_config: { speed: audioSpeed },
        };
      } else if (selectedAudioProvider === "minimax-audio") {
        body.options = {
          output_format: audioFormat,
          voice_setting: { speed: audioSpeed },
        };
      }
    } else if (activeKind === "audio_sfx") {
      if (sfxModel) body.model = sfxModel;
      body.duration = duration;
    } else if (activeKind === "music") {
      if (!currentModel || !musicModel) return null;
      try {
        Object.assign(body, musicPayload(musicModel, duration, music, mode === "plan"));
      } catch {
        if (mode !== "estimate") setStatus("Error: check the composition plan JSON and selected model.");
        return null;
      }
    } else if (activeKind === "avatar") {
      // prompt carries the spoken script; avatar = replica/avatar id.
      body.avatar = selectedAvatar;
      if (voice) body.voice = voice;
      if (currentBinding?.slug === "heygen") {
        const selected = avatars.find((x) => x.id === selectedAvatar);
        const options: Record<string, unknown> = {
          resolution: avatarResolution,
          aspect: avatarAspect,
          estimated_duration_seconds: estimateSpeechSeconds(prompt),
        };
        Object.assign(options, heygenAvatarEngineOptions(avatarEngine, avatarMotionPrompt, avatarExpressiveness, avatarFast));
        if (selected?.avatar_type) options.avatar_type = selected.avatar_type;
        body.options = options;
      }
    }
    return body;
  };

  useEffect(() => {
    if (!prompt.trim() || !isBound || promptTooLong) {
      setEstimate(null);
      setEstimateLoading(false);
      return;
    }
    const body = buildGenerationBody();
    if (!body) {
      setEstimate(null);
      setEstimateLoading(false);
      return;
    }
    let cancelled = false;
    setEstimateLoading(true);
    const timer = window.setTimeout(() => {
      fetch(`${API}/estimate?project_id=${encodeURIComponent(projectId)}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      })
        .then((res) => (res.ok ? res.json() : null))
        .then((data) => {
          if (cancelled) return;
          setEstimate(data || null);
        })
        .catch(() => {
          if (!cancelled) setEstimate(null);
        })
        .finally(() => {
          if (!cancelled) setEstimateLoading(false);
        });
    }, 350);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [
    projectId,
    prompt,
    promptTooLong,
    isBound,
    activeKind,
    isEditMode,
    imageModel,
    editModel,
    imageSize,
    imageResolution,
    imageQuality,
    imageFormat,
    safeMode,
    videoModel,
    duration,
    aspect,
    videoNoSound,
    videoResolution,
    videoReferencePurpose,
    audioModel,
    audioFormat,
    audioSpeed,
    selectedAudioProvider,
    sfxModel,
    musicModel,
    music,
    voice,
    selectedAvatar,
    avatarEngine,
    avatarFast,
    avatarResolution,
    avatarAspect,
    avatarMotionPrompt,
    avatarExpressiveness,
    storageFolder,
    sourceImages,
  ]);

  const submitGeneration = async (mode: "generate" | "draft" | "plan"): Promise<boolean> => {
    if (!prompt.trim() || generating || creatingDraft) return false;
    if (promptTooLong) {
      setStatus(`Error: prompt is ${promptLength} characters; this model allows ${promptLimit}.`);
      return false;
    }
    if (videoSourceMissing) {
      setStatus("Error: the selected video model requires at least one source image.");
      return false;
    }
    if (mode === "draft" && draftHasInlineSource) {
      setStatus("Error: drafts require Storage references or HTTP(S) source URLs.");
      return false;
    }
    if (activeKind === "music" && (!currentModel || modelsLoading || !musicModel)) return false;
    if (activeKind === "music" && musicModel.startsWith("mureka:") && !music.instrumental && !music.lyrics.trim()) {
      setStatus("Error: add lyrics for Mureka vocals.");
      return false;
    }
    const submittedKind = activeKind;
    const submittedPrompt = prompt;
    const commitStatus = (message: string) => {
      if (shouldCommitScopedResponse(submittedKind, activeKindRef.current)) {
        setStatus(message);
      }
    };
    const clearPromptIfUnchanged = () => {
      if (shouldClearSubmittedPrompt(
        submittedKind,
        activeKindRef.current,
        submittedPrompt,
        promptRef.current,
      )) {
        setPrompt("");
      }
    };
    if (mode !== "draft") {
      setGenerating(true);
      setInFlight({
        kind: submittedKind,
        prompt: submittedPrompt,
        model: activeGeneratingModel,
        costUSD: estimate?.cost_usd || 0,
      });
      setStatus("Generating…");
    } else {
      setCreatingDraft(true);
      setStatus("Saving draft…");
    }
    try {
      const body = buildGenerationBody(mode === "plan" ? "plan" : "generate");
      if (!body) return false;
      if (mode === "draft") body.mode = "draft";
      const res = await fetch(`${API}/generate?project_id=${encodeURIComponent(projectId)}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const text = await res.text();
      if (!res.ok) {
        commitStatus(`Error ${res.status}: ${text.slice(0, 300)}`);
        return false;
      }
      let result: { isError?: boolean; content?: { type: string; text?: string }[] } = {};
      try {
        result = JSON.parse(text);
      } catch {}
      if (result.isError) {
        const msg = result.content?.find((c) => c.type === "text")?.text || "generation failed";
        commitStatus(`Error: ${msg}`);
        return false;
      }
      // Async kinds (video today) return _meta.status === "queued".
      // Tell the user the bytes will arrive later via the event/poll loop.
      const meta = (result as unknown as {
        _meta?: { status?: string; job_id?: number; generation_id?: number; cost_usd?: number };
      })._meta;
      if (mode === "plan") {
        const plan = (result as { _meta?: { composition_plan?: unknown } })._meta?.composition_plan;
        if (!plan) { commitStatus("Error: no composition plan returned."); return false; }
        setMusic(cur => cur === music ? {...cur, plan: JSON.stringify(plan, null, 2)} : cur);
        commitStatus("Review your plan before generating audio.");
        return true;
      }
      if (meta?.status === "draft") {
        clearPromptIfUnchanged();
        const costStr = meta.cost_usd ? ` · est. ${formatCost(meta.cost_usd)}` : "";
        commitStatus(`Draft saved.${costStr}`);
        loadGenerations();
        return true;
      }
      if (meta?.status === "queued") {
        const queuedPrompt = submittedPrompt;
        clearPromptIfUnchanged();
        const costStr = meta.cost_usd ? ` · est. ${formatCost(meta.cost_usd)}` : "";
        commitStatus(`Generating…${costStr}`);
        if (meta.job_id && (submittedKind === "video" || submittedKind === "avatar" || submittedKind === "music")) {
          setVideoJobs((cur) => {
            if (cur.some((j) => j.id === meta.job_id)) return cur;
            return [
              {
                id: meta.job_id || 0,
                kind: submittedKind,
                queue_id: "",
                model: activeGeneratingModel,
                prompt: queuedPrompt,
                status: "queued",
                error: "",
                generation_id: meta.generation_id || 0,
                cost_usd: meta.cost_usd || 0,
              },
              ...cur,
            ];
          });
        }
        return true;
      }
      clearPromptIfUnchanged();
      commitStatus("Done.");
      loadGenerations();
      return true;
    } catch (e) {
      commitStatus("Error: " + (e as Error).message);
      return false;
    } finally {
      setGenerating(false);
      setInFlight(null);
      setCreatingDraft(false);
    }
  };

  const generate = async () => {
    if (await submitGeneration("generate")) {
      if (activeKind === "music") setMusic(cur => cur === music ? initialMusic : cur);
      setCreateOpen(false);
    }
  };
  const createDraft = async () => {
    if (await submitGeneration("draft")) setCreateOpen(false);
  };

  const generateDraft = async (g: Generation) => {
    if (generatingDraftId || g.status !== "draft") return;
    const requestedKind = g.kind;
    const commitStatus = (message: string) => {
      if (shouldCommitScopedResponse(requestedKind, activeKindRef.current)) setStatus(message);
    };
    setGeneratingDraftId(g.id);
    setStatus("Generating draft…");
    try {
      const res = await fetch(`${API}/generate?project_id=${encodeURIComponent(projectId)}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ generation_id: g.id, project_id: projectId }),
      });
      const text = await res.text();
      if (!res.ok) {
        commitStatus(`Error ${res.status}: ${text.slice(0, 300)}`);
        return;
      }
      let result: { isError?: boolean; content?: { type: string; text?: string }[]; _meta?: { status?: string; job_id?: number; generation_id?: number; cost_usd?: number } } = {};
      try {
        result = JSON.parse(text);
      } catch {}
      if (result.isError) {
        const msg = result.content?.find((c) => c.type === "text")?.text || "generation failed";
        commitStatus(`Error: ${msg}`);
        return;
      }
      const meta = result._meta;
      if (meta?.status === "queued") {
        const costStr = meta.cost_usd ? ` · est. ${formatCost(meta.cost_usd)}` : "";
        commitStatus(`Generating…${costStr}`);
        if (meta.job_id && (g.kind === "video" || g.kind === "avatar" || g.kind === "music")) {
          setVideoJobs((cur) => {
            if (cur.some((j) => j.id === meta.job_id)) return cur;
            return [
              {
                id: meta.job_id || 0,
                kind: g.kind,
                queue_id: "",
                model: g.model,
                prompt: g.prompt,
                status: "queued",
                error: "",
                generation_id: meta.generation_id || g.id,
                cost_usd: meta.cost_usd || g.cost_usd || 0,
              },
              ...cur,
            ];
          });
        }
      } else {
        commitStatus("Done.");
      }
      loadGenerations();
    } catch (e) {
      commitStatus("Error: " + (e as Error).message);
    } finally {
      setGeneratingDraftId(null);
    }
  };

  const requestDelete = (g: Generation) => {
    if (deletingId) return;
    setDeleteError("");
    setConfirmDelete(g);
  };

  // deleteGeneration runs after the user confirms in ConfirmDeleteDialog.
  // Failures stay in the dialog so the user can retry or cancel.
  const deleteGeneration = async (g: Generation) => {
    if (deletingId) return;
    const requestedKind = g.kind;
    const commitStatus = (message: string) => {
      if (shouldCommitScopedResponse(requestedKind, activeKindRef.current)) setStatus(message);
    };
    setDeletingId(g.id);
    setDeleteError("");
    try {
      const res = await fetch(`${API}/delete?project_id=${encodeURIComponent(projectId)}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: g.id, delete_storage: true }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok || data.error) {
        setDeleteError(String(data.error || `The server returned ${res.status}.`));
        return;
      }
      setConfirmDelete(null);
      setItems((cur) => cur.filter((x) => x.id !== g.id));
      setSelected((cur) => (cur?.id === g.id ? null : cur));
      setLightbox((cur) => (cur?.id === g.id ? null : cur));
      setVideoJobs((cur) => cur.filter((x) => x.generation_id !== g.id));
      commitStatus("Deleted.");
    } catch (e) {
      setDeleteError((e as Error).message || "Network error.");
    } finally {
      setDeletingId(null);
    }
  };
  const generationCountLabel = `${items.length}${historyHasMore ? "+" : ""} generation${items.length === 1 && !historyHasMore ? "" : "s"}`;

  return (
    <div className="h-full flex flex-col">
      <style>{`
        .ms-media-main { flex-direction: row; overflow: hidden; }
        .ms-media-content { padding: 12px; }
        .ms-media-detail { width: 384px; border-left-width: 1px; border-left-style: solid; }
        .ms-kind-tabs { scrollbar-width: none; }
        .ms-kind-tabs::-webkit-scrollbar { display: none; }
        .ms-detail-header { display: flex; flex-direction: column; gap: 10px; padding: 14px 16px 12px; }
        .ms-detail-title {
          flex: 1;
          min-width: 0;
          margin: 0;
          font-size: 14px;
          line-height: 1.4;
          display: -webkit-box;
          -webkit-line-clamp: 2;
          -webkit-box-orient: vertical;
          overflow: hidden;
          overflow-wrap: anywhere;
        }
        .ms-detail-close {
          flex-shrink: 0;
          display: inline-flex;
          align-items: center;
          justify-content: center;
          width: 28px;
          height: 28px;
          margin: -4px -6px 0 0;
          border-radius: 6px;
        }
        .ms-detail-close:hover { background: var(--bg-input); }
        .ms-detail-request summary { cursor: pointer; padding: 8px 10px; user-select: none; }
        .ms-detail-request[open] summary { border-bottom: 1px solid var(--border); }
        .ms-detail-request pre {
          margin: 0;
          padding: 10px;
          max-height: 260px;
          overflow: auto;
          font-size: 11px;
          line-height: 1.5;
          white-space: pre-wrap;
          overflow-wrap: anywhere;
        }
        .ms-btn-icon { display: inline-flex; align-items: center; justify-content: center; gap: 6px; }
        .ms-btn-danger {
          color: var(--error);
          background: transparent;
          border: 1px solid color-mix(in srgb, var(--error) 45%, transparent);
          transition: background-color 120ms ease, border-color 120ms ease;
        }
        .ms-btn-danger:hover:not(:disabled) {
          background: color-mix(in srgb, var(--error) 12%, transparent);
          border-color: var(--error);
        }
        .ms-btn-danger:disabled { opacity: .5; }
        .ms-btn-danger-solid {
          color: #fff;
          background: var(--error);
          border: 1px solid var(--error);
          transition: filter 120ms ease;
        }
        .ms-btn-danger-solid:hover:not(:disabled) { filter: brightness(1.1); }
        .ms-btn-danger-solid:disabled { opacity: .7; cursor: progress; }
        .ms-btn-danger:focus-visible, .ms-btn-danger-solid:focus-visible {
          outline: 2px solid color-mix(in srgb, var(--error) 60%, transparent);
          outline-offset: 2px;
        }
        .ms-confirm-backdrop {
          position: fixed;
          inset: 0;
          z-index: 10000;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.72);
        }
        .ms-confirm-dialog {
          width: min(460px, 100%);
          border: 1px solid var(--border);
          background: var(--bg-card);
          box-shadow: 0 24px 64px rgba(0, 0, 0, 0.45);
          overflow: hidden;
        }
        .ms-confirm-body { display: flex; gap: 14px; padding: 20px 20px 18px; }
        .ms-confirm-body h2 { margin: 2px 0 12px; }
        .ms-confirm-icon {
          flex-shrink: 0;
          display: flex;
          align-items: center;
          justify-content: center;
          width: 36px;
          height: 36px;
          border-radius: 999px;
          color: var(--error);
          background: color-mix(in srgb, var(--error) 14%, transparent);
        }
        .ms-confirm-item { display: flex; align-items: center; gap: 10px; padding: 8px; margin-bottom: 12px; }
        .ms-confirm-thumb {
          flex-shrink: 0;
          width: 48px;
          height: 48px;
          border-radius: 4px;
          object-fit: cover;
          background: var(--bg);
        }
        .ms-confirm-thumb-icon { display: flex; align-items: center; justify-content: center; }
        .ms-confirm-prompt {
          margin: 0 0 2px;
          display: -webkit-box;
          -webkit-line-clamp: 2;
          -webkit-box-orient: vertical;
          overflow: hidden;
          overflow-wrap: anywhere;
          line-height: 1.35;
        }
        .ms-confirm-error {
          margin-top: 12px;
          padding: 8px 10px;
          color: var(--error);
          background: color-mix(in srgb, var(--error) 10%, transparent);
          border: 1px solid color-mix(in srgb, var(--error) 35%, transparent);
        }
        .ms-confirm-actions { display: flex; justify-content: flex-end; gap: 8px; padding: 12px 20px; background: var(--bg); }
        .ms-confirm-spinner {
          width: 13px;
          height: 13px;
          border-radius: 999px;
          border: 2px solid rgba(255, 255, 255, 0.4);
          border-top-color: #fff;
          animation: ms-confirm-spin 0.8s linear infinite;
        }
        @keyframes ms-confirm-spin { to { transform: rotate(360deg); } }
        .ms-tile-media {
          display: flex;
          align-items: center;
          justify-content: center;
          width: 100%;
          aspect-ratio: 1 / 1;
          overflow: hidden;
        }
        .ms-tile-media img { width: 100%; height: 100%; object-fit: contain; display: block; }
        .ms-tile-empty { flex-direction: column; gap: 8px; font-size: 12px; }
        .ms-tile-failed { color: var(--error); }
        .ms-card-selected { box-shadow: 0 0 0 1px var(--accent); }
        .ms-media-card.ms-card-selected { border-color: var(--accent); }
        .ms-create-backdrop {
          position: fixed;
          inset: 0;
          z-index: 9998;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.72);
        }
        .ms-create-dialog {
          width: min(960px, calc(100vw - 48px));
          max-height: min(820px, calc(100vh - 48px));
          display: flex;
          flex-direction: column;
          overflow: hidden;
        }
        .ms-create-body { overflow: auto; padding: 20px; }
        .ms-create-body > * + * { margin-top: 16px; }
        .ms-composer { display: flex; flex-direction: column; gap: 20px; }
        .ms-prompt-input { min-height: 156px; line-height: 1.5; }
        .ms-composer-options {
          display: grid;
          grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
          gap: 14px;
          align-items: end;
        }
        .ms-composer-options select,
        .ms-composer-options input[type="text"],
        .ms-composer-options input[type="number"] { width: 100%; min-width: 0 !important; }
        .ms-option-wide { grid-column: 1 / -1; }
        .ms-gen-card {
          align-self: start;
          display: flex;
          flex-direction: column;
          border: 1px solid var(--border);
          background: var(--bg-card);
          animation: ms-gen-enter 200ms ease-out both;
        }
        .ms-gen-stage {
          position: relative;
          width: 100%;
          overflow: hidden;
          background: var(--bg-input);
          display: flex;
          align-items: center;
          justify-content: center;
        }
        .ms-gen-stage-square { aspect-ratio: 1 / 1; }
        .ms-gen-stage-wide { aspect-ratio: 16 / 10; }
        .ms-gen-stage-short { min-height: 140px; }
        .ms-gen-center {
          display: flex;
          flex-direction: column;
          align-items: center;
          gap: 10px;
        }
        .ms-gen-dots { display: flex; gap: 5px; }
        .ms-gen-dots span {
          width: 5px;
          height: 5px;
          border-radius: 999px;
          background: var(--text-muted);
          animation: ms-gen-bounce 1.4s ease-in-out infinite;
        }
        .ms-gen-dots span:nth-child(2) { animation-delay: 0.16s; }
        .ms-gen-dots span:nth-child(3) { animation-delay: 0.32s; }
        .ms-gen-label {
          display: flex;
          align-items: baseline;
          gap: 6px;
          font-size: 11px;
          color: var(--text-muted);
        }
        .ms-gen-time { color: var(--text-dim); font-variant-numeric: tabular-nums; }
        .ms-gen-progress {
          position: absolute;
          left: 0;
          right: 0;
          bottom: 0;
          height: 1px;
          background: var(--border);
        }
        .ms-gen-progress-fill {
          height: 100%;
          background: var(--text-muted);
          transition: width 1s linear;
        }
        .ms-gen-meta { padding: 8px; display: flex; flex-direction: column; gap: 4px; min-width: 0; }
        .ms-gen-prompt {
          font-size: 12px;
          color: var(--text-muted);
          white-space: nowrap;
          overflow: hidden;
          text-overflow: ellipsis;
        }
        .ms-gen-facts {
          display: flex;
          justify-content: space-between;
          gap: 8px;
          font-size: 10px;
          color: var(--text-dim);
          min-width: 0;
        }
        .ms-gen-cost { flex-shrink: 0; }
        @keyframes ms-gen-enter { from { opacity: 0; } to { opacity: 1; } }
        @keyframes ms-gen-bounce { 0%, 80%, 100% { transform: translateY(0); opacity: 0.35; } 40% { transform: translateY(-3px); opacity: 1; } }
        @media (prefers-reduced-motion: reduce) {
          .ms-gen-card, .ms-gen-dots span { animation: none; }
          .ms-gen-dots span { opacity: 0.7; }
        }
        .ms-option-check { min-height: 34px; }
        .ms-lightbox {
          position: fixed;
          inset: 0;
          z-index: 9999;
          display: flex;
          flex-direction: column;
          align-items: center;
          gap: 12px;
          padding: clamp(12px, 3vw, 24px);
          background: rgba(0, 0, 0, 0.88);
        }
        .ms-lightbox:focus { outline: none; }
        .ms-lightbox-close {
          position: absolute;
          top: 12px;
          right: 12px;
          z-index: 1;
          width: 34px;
          height: 34px;
          display: flex;
          align-items: center;
          justify-content: center;
          border-radius: 6px;
          border: 1px solid var(--border);
          background: var(--bg-card);
          color: var(--text-muted);
        }
        .ms-lightbox-close:hover { color: var(--text); }
        .ms-lightbox-media {
          flex: 1 1 auto;
          min-height: 0;
          width: 100%;
          display: flex;
          align-items: center;
          justify-content: center;
        }
        .ms-lightbox-media img {
          max-width: 100%;
          max-height: 100%;
          object-fit: contain;
          border-radius: 4px;
        }
        .ms-lightbox-info {
          flex: 0 0 auto;
          width: min(820px, 100%);
          display: flex;
          flex-direction: column;
          gap: 10px;
          padding: 12px 14px;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
        }
        .ms-lightbox-prompt {
          font-size: 13px;
          line-height: 1.5;
          color: var(--text);
          white-space: pre-wrap;
          overflow-wrap: anywhere;
          display: -webkit-box;
          -webkit-line-clamp: 3;
          -webkit-box-orient: vertical;
          overflow: hidden;
        }
        .ms-lightbox-prompt.is-open {
          display: block;
          max-height: 32vh;
          overflow-y: auto;
          padding-right: 4px;
        }
        .ms-lightbox-bar {
          display: flex;
          flex-wrap: wrap;
          align-items: center;
          justify-content: space-between;
          gap: 8px 16px;
        }
        .ms-lightbox-meta {
          display: flex;
          flex-wrap: wrap;
          gap: 4px 12px;
          min-width: 0;
          font-size: 11px;
          color: var(--text-dim);
        }
        .ms-lightbox-actions { display: flex; flex-wrap: wrap; gap: 6px; }
        .ms-lightbox-actions button,
        .ms-lightbox-actions a {
          font-size: 12px;
          padding: 5px 10px;
          border: 1px solid var(--border);
          border-radius: 4px;
          color: var(--text-muted);
          background: transparent;
          text-decoration: none;
        }
        .ms-lightbox-actions button:hover,
        .ms-lightbox-actions a:hover { color: var(--text); border-color: var(--text-dim); }
        .ms-tts-settings {
          grid-column: 1 / -1;
          display: flex;
          flex-direction: column;
          gap: 16px;
          min-width: 0;
        }
        .ms-tts-controls {
          display: grid;
          grid-template-columns: minmax(240px, 1.6fr) minmax(140px, 0.8fr) minmax(120px, 0.6fr);
          gap: 14px;
          align-items: end;
        }
        .ms-tts-controls > div { min-width: 0; }
        .ms-tts-controls select,
        .ms-tts-controls input { width: 100%; max-width: none !important; }
        .ms-voice-picker {
          min-width: 0;
          padding-top: 14px;
          border-top: 1px solid var(--border);
        }
        .ms-voice-picker-header {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          margin-bottom: 7px;
        }
        .ms-voice-picker-row {
          display: grid;
          grid-template-columns: minmax(0, 1fr) auto;
          gap: 8px;
          align-items: stretch;
        }
        .ms-voice-picker-row select { width: 100%; min-width: 0; min-height: 40px; }
        .ms-provider-label {
          display: inline-flex;
          align-items: center;
          min-height: 20px;
          padding: 1px 6px;
          border: 1px solid var(--border);
          border-radius: 4px;
          color: var(--text-muted);
          font-size: 10px;
          font-weight: 600;
        }
        .ms-voice-backdrop {
          position: fixed;
          inset: 0;
          z-index: 10010;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.78);
        }
        .ms-voice-dialog {
          width: min(720px, calc(100vw - 48px));
          max-height: min(760px, calc(100vh - 48px));
          display: flex;
          flex-direction: column;
          overflow: hidden;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
          box-shadow: 0 24px 80px rgba(0, 0, 0, 0.45);
        }
        .ms-voice-dialog-body {
          display: flex;
          flex-direction: column;
          gap: 18px;
          overflow: auto;
          padding: 20px;
        }
        .ms-voice-form-grid {
          display: grid;
          grid-template-columns: repeat(2, minmax(0, 1fr));
          gap: 14px;
          align-items: end;
        }
        .ms-voice-form-grid > div { min-width: 0; }
        .ms-voice-form-grid select,
        .ms-voice-form-grid input,
        .ms-voice-form-grid textarea { width: 100%; min-width: 0; }
        .ms-voice-mode {
          display: inline-grid;
          grid-auto-flow: column;
          grid-auto-columns: 1fr;
          padding: 3px;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-input);
        }
        .ms-voice-mode button {
          min-height: 34px;
          padding: 5px 12px;
          border-radius: 4px;
          color: var(--text-muted);
          font-size: 12px;
          font-weight: 600;
        }
        .ms-voice-mode button[data-active="true"] {
          background: var(--accent);
          color: var(--bg);
        }
        .ms-voice-dialog-footer {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          padding: 14px 20px;
          border-top: 1px solid var(--border);
          background: var(--bg-card);
        }
        .ms-composer-footer {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 16px;
          padding-top: 16px;
          border-top-width: 1px;
          border-top-style: solid;
        }
        .ms-composer-actions { margin-left: auto; }
        .ms-gallery-grid {
          display: grid;
          gap: 10px;
          padding: 10px;
          align-items: start;
          align-content: start;
        }
        .ms-gallery-video {
          grid-template-columns: repeat(auto-fill, minmax(min(360px, 100%), 1fr));
        }
        .ms-gallery-audio {
          grid-template-columns: repeat(auto-fill, minmax(min(340px, 100%), 1fr));
        }
        .ms-media-card {
          min-width: 0;
          overflow: hidden;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
          transition: border-color 140ms ease, background-color 140ms ease;
        }
        .ms-media-card:hover { border-color: color-mix(in srgb, var(--accent) 55%, var(--border)); }
        .ms-video-player {
          position: relative;
          width: 100%;
          aspect-ratio: 16 / 10;
          overflow: hidden;
          background: #050505;
        }
        .ms-video-player video {
          display: block;
          width: 100%;
          height: 100%;
          object-fit: contain;
        }
        .ms-video-player.ms-player-lightbox {
          width: min(1100px, 92vw, calc((100vh - 220px) * 1.6));
        }
        .ms-video-player:fullscreen,
        .ms-video-player:-webkit-full-screen {
          width: 100vw;
          height: 100vh;
          aspect-ratio: auto;
        }
        .ms-audio-player {
          display: grid;
          grid-template-columns: 42px minmax(0, 1fr);
          align-items: center;
          gap: 10px;
          min-height: 84px;
          padding: 12px;
          background: var(--bg-input);
        }
        .ms-audio-player.ms-player-lightbox {
          width: min(560px, calc(100vw - 32px));
          border: 1px solid var(--border);
          border-radius: 6px;
        }
        .ms-audio-mark {
          width: 42px;
          height: 42px;
          display: flex;
          align-items: center;
          justify-content: center;
          color: var(--accent);
          border: 1px solid color-mix(in srgb, var(--accent) 55%, var(--border));
          border-radius: 6px;
          background: var(--bg-card);
        }
        .ms-audio-content { min-width: 0; }
        .ms-audio-kicker {
          margin-bottom: 6px;
          color: var(--text-dim);
          font-size: 10px;
          line-height: 1;
          text-transform: uppercase;
        }
        .ms-player-controls {
          display: grid;
          grid-template-columns: 32px minmax(56px, 1fr) auto 32px;
          align-items: center;
          gap: 8px;
          min-width: 0;
        }
        .ms-video-player .ms-player-controls {
          position: absolute;
          inset: auto 0 0;
          z-index: 2;
          padding: 8px 10px;
          color: #fff;
          background: rgba(0, 0, 0, 0.78);
          grid-template-columns: 32px minmax(56px, 1fr) auto 32px 32px;
        }
        .ms-player-button {
          width: 32px;
          height: 32px;
          display: inline-flex;
          align-items: center;
          justify-content: center;
          flex: 0 0 auto;
          border: 0;
          border-radius: 50%;
          color: inherit;
          background: transparent;
          cursor: pointer;
        }
        .ms-player-button:hover { color: var(--accent); background: rgba(255, 255, 255, 0.08); }
        .ms-player-button:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
        .ms-player-range {
          width: 100%;
          min-width: 0;
          margin: 0;
          accent-color: var(--accent);
          cursor: pointer;
        }
        .ms-player-time {
          min-width: 68px;
          color: var(--text-muted);
          font-size: 10px;
          font-variant-numeric: tabular-nums;
          text-align: right;
          white-space: nowrap;
        }
        .ms-video-player .ms-player-time { color: rgba(255, 255, 255, 0.82); }
        .ms-video-play-overlay {
          position: absolute;
          inset: 50% auto auto 50%;
          z-index: 2;
          width: 48px;
          height: 48px;
          transform: translate(-50%, -50%);
          display: flex;
          align-items: center;
          justify-content: center;
          border: 1px solid rgba(255, 255, 255, 0.28);
          border-radius: 50%;
          color: #fff;
          background: rgba(0, 0, 0, 0.72);
          cursor: pointer;
        }
        .ms-video-play-overlay:hover { color: var(--accent); border-color: var(--accent); }
        .ms-card-meta { min-height: 54px; }
        .ms-card-facts {
          display: grid;
          grid-template-columns: minmax(0, 1fr) auto;
          align-items: center;
          gap: 8px;
        }
        @media (max-width: 1023px) {
          .ms-media-main { flex-direction: column; overflow: auto; }
          .ms-media-content { padding: 12px; }
          .ms-media-detail {
            width: 100%;
            max-height: 45vh;
            border-left-width: 0;
            border-top-width: 1px;
            border-top-style: solid;
          }
        }
        @media (max-width: 640px) {
          .ms-media-detail {
            position: fixed;
            inset: 0;
            z-index: 9990;
            max-height: none;
            border-top-width: 0;
          }
          .ms-confirm-backdrop { align-items: flex-end; padding: 0; }
          .ms-confirm-dialog { width: 100%; border-radius: 12px 12px 0 0 !important; }
          .ms-confirm-actions { flex-direction: column-reverse; }
          .ms-confirm-actions button { width: 100%; min-height: 44px; }
          .ms-gallery-grid { gap: 8px; padding: 8px; }
          .ms-gallery-video, .ms-gallery-audio { grid-template-columns: minmax(0, 1fr); }
          .ms-create-backdrop { padding: 0; align-items: stretch; }
          .ms-create-dialog { width: 100%; max-height: none; height: 100%; border-radius: 0 !important; }
          .ms-create-body { padding: 16px; }
          .ms-composer-options { grid-template-columns: 1fr; }
          .ms-tts-controls,
          .ms-voice-form-grid { grid-template-columns: 1fr; }
          .ms-voice-picker-row { grid-template-columns: 1fr; }
          .ms-voice-picker-row button { width: 100%; justify-content: center; }
          .ms-voice-backdrop { padding: 0; align-items: stretch; }
          .ms-voice-dialog {
            width: 100%;
            max-height: none;
            height: 100%;
            border-radius: 0;
          }
          .ms-voice-dialog-body { padding: 16px; }
          .ms-voice-dialog-footer {
            position: sticky;
            bottom: 0;
            flex-direction: column;
            align-items: stretch;
            padding: 12px 16px;
          }
          .ms-voice-dialog-footer > * { width: 100%; }
          .ms-composer-footer {
            position: sticky;
            bottom: -16px;
            z-index: 2;
            align-items: stretch;
            flex-direction: column;
            margin-bottom: -16px;
            padding: 16px 0;
            background: var(--bg-card);
          }
          .ms-composer-actions { display: grid; grid-template-columns: 1fr 1fr; margin-left: 0; }
          .ms-composer-actions button { width: 100%; }
        }
      `}</style>
      {/* Kind tabs */}
      <nav
        className="ms-kind-tabs flex items-center flex-shrink-0 overflow-x-auto border-b border-border px-2 sm:px-4"
        role="tablist"
        aria-label="Media type"
      >
        {(Object.keys(TAB_LABELS) as Array<"image" | "video" | "audio_tts" | "music" | "avatar">).map((k) => {
          const t: "image" | "video" | "audio" | "music" | "avatar" =
            k === "audio_tts" ? "audio" : (k as "image" | "video" | "music" | "avatar");
          const active = tab === t;
          const bindingKey: Kind = k;
          const bound = bindings ? bindings[bindingKey]?.bound : false;
          return (
            <button
              key={t}
              onClick={() => setTab(t)}
              role="tab"
              aria-selected={active}
              aria-controls="media-studio-panel"
              className={
                "flex flex-shrink-0 items-center gap-1.5 px-3 py-2.5 text-sm border-b-2 transition-colors " +
                (active
                  ? "border-accent text-text"
                  : "border-transparent text-text-muted hover:text-text")
              }
            >
              <KindIcon kind={k} />
              {TAB_LABELS[k]}
              <BoundDot bound={bound} />
            </button>
          );
        })}
      </nav>

      {/* Audio sub-tabs (TTS / SFX) */}
      {tab === "audio" && (
        <div
          className="flex items-center gap-1 px-4 py-1.5 border-b border-border bg-bg-card"
          role="tablist"
          aria-label="Audio type"
        >
          <SubTabButton
            label="TTS"
            active={audioSubKind === "audio_tts"}
            onClick={() => setAudioSubKind("audio_tts")}
            bound={!!bindings?.audio_tts.bound}
          />
          <SubTabButton
            label="SFX"
            active={audioSubKind === "audio_sfx"}
            onClick={() => setAudioSubKind("audio_sfx")}
            bound={!!bindings?.audio_sfx.bound}
          />
        </div>
      )}

      {/* Unbound banner */}
      {bindings && !isBound && (
        <div className="px-4 py-2 text-xs text-text-muted bg-bg-card border-b border-border">
          No provider bound for <strong className="text-text">{activeKind}</strong>. Open the app
          settings to pick one.
        </div>
      )}

      {/* Main area */}
      <div className="ms-media-main flex-1 flex min-h-0">
        <div
          id="media-studio-panel"
          role="tabpanel"
          className="ms-media-content flex-1 flex flex-col gap-4 min-w-0 min-h-0"
        >
          <div className="flex items-center justify-between gap-3 flex-wrap">
            <div className="min-w-0">
              <div className="text-sm font-medium text-text">
                {generationCountLabel}
              </div>
              {status && status !== generationCountLabel && (
                <div
                  role={status.startsWith("Error") || status.startsWith("Delete failed") ? "alert" : "status"}
                  className="flex items-center gap-1 text-xs text-text-dim min-w-0"
                >
                  <span className="truncate" title={status}>{status}</span>
                  {(status.startsWith("Error") || status.startsWith("Delete failed")) && (
                    <button
                      type="button"
                      onClick={() => setStatus("")}
                      className="flex-shrink-0 px-1 text-text-muted hover:text-text"
                      aria-label="Dismiss error"
                      title="Dismiss"
                    >
                      ×
                    </button>
                  )}
                </div>
              )}
            </div>
            <button
              onClick={() => {
                setStatus("");
                setCreateOpen(true);
              }}
              disabled={!isBound}
              className="flex items-center gap-2 px-3 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
              title={isBound ? `Create a new ${KIND_SINGULAR[activeKind]}` : "Bind a provider first"}
            >
              <span aria-hidden="true" className="text-base leading-none">+</span>
              New {KIND_SINGULAR[activeKind]}
            </button>
          </div>

          {createOpen && (
            <CreationDialog
              title={isEditMode ? "Edit image" : `Create ${KIND_SINGULAR[activeKind]}`}
              onClose={() => setCreateOpen(false)}
            >
          {(activeKind === "image" || showVideoRefInput) && (
            <ReferenceImageInput
              projectId={projectId}
              sources={sourceImages}
              maxSources={referenceInputMax}
              onAdd={addSourceImage}
              onRemove={removeSourceImage}
              onClear={() => setSourceImages([])}
              onError={setStatus}
              referencePurpose={videoIsReferenceModel ? videoReferencePurpose : undefined}
              onReferencePurposeChange={setVideoReferencePurpose}
              promptReferences={promptReferences}
              onInsertPromptReference={insertVideoPromptReference}
              hint={
                showVideoRefInput
                  ? referenceInputMax > 1
                    ? "Reference images for this video model"
                    : "Source image for the image-to-video model (required)"
                  : undefined
              }
            />
          )}

          <Composer
            kind={activeKind}
            prompt={prompt}
            setPrompt={setPrompt}
            promptInputRef={promptInputRef}
            promptLength={promptLength}
            promptLimit={promptLimit}
            promptTooLong={promptTooLong}
            generate={generate}
            createDraft={createDraft}
            generating={generating}
            creatingDraft={creatingDraft}
            disabled={!isBound || modelsLoading || (activeKind === "music" && !currentModel) || (isEditMode && editModelsLoading)}
            isEditMode={isEditMode}
            liveModels={liveModels}
            liveProvider={liveProvider}
            imageProvider={selectedImageProvider}
            imageModel={imageModel}
            setImageModel={setImageModel}
            imageSize={imageSize}
            setImageSize={setImageSize}
            imageResolution={imageResolution}
            setImageResolution={setImageResolution}
            imageQuality={imageQuality}
            setImageQuality={setImageQuality}
            imageFormat={imageFormat}
            setImageFormat={setImageFormat}
            editModel={editModel}
            setEditModel={setEditModel}
            editSourceLimit={editSourceLimit}
            editModels={editLiveModels || liveModels?.filter((m) => m.supports_image_edit) || []}
            videoModel={videoModel}
            setVideoModel={setVideoModel}
            audioModel={audioModel}
            setAudioModel={setAudioModel}
            sfxModel={sfxModel}
            setSfxModel={setSfxModel}
            musicModel={musicModel}
            setMusicModel={changeMusicModel}
            music={music}
            setMusic={setMusic}
            sunoUnavailable={sunoUnavailable}
            createPlan={() => submitGeneration("plan")}
            currentModel={currentModel}
            safeMode={safeMode}
            setSafeMode={setSafeMode}
            duration={duration}
            setDuration={setDuration}
            aspect={aspect}
            setAspect={setAspect}
            videoNoSound={videoNoSound}
            setVideoNoSound={setVideoNoSound}
            videoResolution={videoResolution}
            setVideoResolution={setVideoResolution}
            voice={voice}
            setVoice={setVoice}
            avatars={avatars}
            selectedAvatar={selectedAvatar}
            setSelectedAvatar={setSelectedAvatar}
            avatarCaps={avatarCaps}
            avatarCreateJobs={avatarCreateJobs}
            avatarCreateOpen={avatarCreateOpen}
            setAvatarCreateOpen={setAvatarCreateOpen}
            avatarCreateName={avatarCreateName}
            setAvatarCreateName={setAvatarCreateName}
            avatarCreateSourceType={avatarCreateSourceType}
            setAvatarCreateSourceType={setAvatarCreateSourceType}
            avatarCreateSource={avatarCreateSource}
            setAvatarCreateSource={setAvatarCreateSource}
            avatarCreatePrompt={avatarCreatePrompt}
            setAvatarCreatePrompt={setAvatarCreatePrompt}
            avatarCreating={avatarCreating}
            createAvatar={createAvatar}
            avatarProvider={currentBinding?.slug || ""}
            avatarEngine={avatarEngine}
            setAvatarEngine={(engine) => {
              setAvatarEngine(engine);
              setAvatarFast(false);
            }}
            avatarFast={avatarFast}
            setAvatarFast={setAvatarFast}
            avatarResolution={avatarResolution}
            setAvatarResolution={setAvatarResolution}
            avatarAspect={avatarAspect}
            setAvatarAspect={setAvatarAspect}
            avatarMotionPrompt={avatarMotionPrompt}
            setAvatarMotionPrompt={setAvatarMotionPrompt}
            avatarExpressiveness={avatarExpressiveness}
            setAvatarExpressiveness={setAvatarExpressiveness}
            voices={voices}
            voiceIdentities={voiceIdentities}
            voiceCreateOpen={voiceCreateOpen}
            setVoiceCreateOpen={setVoiceCreateOpen}
            voiceCreateName={voiceCreateName}
            setVoiceCreateName={setVoiceCreateName}
            voiceCreateProvider={voiceCreateProvider}
            setVoiceCreateProvider={setVoiceCreateProvider}
            voiceCreateSourceType={voiceCreateSourceType}
            setVoiceCreateSourceType={setVoiceCreateSourceType}
            voiceCreateDescription={voiceCreateDescription}
            setVoiceCreateDescription={setVoiceCreateDescription}
            voiceCreateModel={voiceCreateModel}
            setVoiceCreateModel={setVoiceCreateModel}
            voiceCreatePreviewText={voiceCreatePreviewText}
            setVoiceCreatePreviewText={setVoiceCreatePreviewText}
            voiceCreateEnhance={voiceCreateEnhance}
            setVoiceCreateEnhance={setVoiceCreateEnhance}
            voiceCreateAudio={voiceCreateAudio}
            setVoiceCreateAudio={setVoiceCreateAudio}
            voiceCreateAudioFilename={voiceCreateAudioFilename}
            setVoiceCreateAudioFilename={setVoiceCreateAudioFilename}
            voiceCreateTranscript={voiceCreateTranscript}
            setVoiceCreateTranscript={setVoiceCreateTranscript}
            voiceCreateLanguage={voiceCreateLanguage}
            setVoiceCreateLanguage={setVoiceCreateLanguage}
            voiceCreating={voiceCreating}
            createVoice={createVoice}
            onError={setStatus}
            audioProviders={audioProviders}
            audioFormat={audioFormat}
            setAudioFormat={setAudioFormat}
            audioSpeed={audioSpeed}
            setAudioSpeed={setAudioSpeed}
            storageBound={!!bindings?.storage?.bound}
            storageFolder={storageFolder}
            setStorageFolder={setStorageFolder}
            storageFolderDefault={defaultOutputFolder(activeKind)}
            folderSuggestions={folderSuggestions}
            estimate={estimate}
            estimateLoading={estimateLoading}
            sourceRequiredMissing={videoSourceMissing}
            draftBlocked={draftHasInlineSource}
          />
            </CreationDialog>
          )}

          <div className="flex-1 overflow-auto border border-border rounded">
            {items.length === 0 && !(inFlight && inFlight.kind === activeKind) && pendingVideoJobs.length === 0 ? (
              <div className="py-12 px-6 text-center text-text-muted text-sm">
                {historyLoading ? "Loading…" : status || "No generations yet for this kind."}
              </div>
            ) : (
              <>
                <Gallery
                  kind={activeKind}
                  items={items}
                  selectedId={selected?.id ?? null}
                  onSelect={setSelected}
                  onOpenLightbox={setLightbox}
                  onGenerateDraft={generateDraft}
                  generating={!!inFlight && inFlight.kind === activeKind}
                  generatingPrompt={inFlight?.prompt || ""}
                  generatingModel={inFlight?.model || ""}
                  generatingCostUSD={inFlight?.costUSD || 0}
                  pendingJobs={pendingVideoJobs}
                  generatingDraftId={generatingDraftId}
                />
                {historyHasMore && historyCursor && (
                  <div className="flex justify-center px-3 py-4 border-t border-border">
                    <button
                      onClick={() => loadGenerations(historyCursor)}
                      disabled={historyLoadingMore}
                      className="px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50"
                    >
                      {historyLoadingMore ? "Loading…" : "Load more"}
                    </button>
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        {selected && (
          <DetailAside
            onEditMusic={selected.kind === "music" && selected.provider === "gemini" ? () => {
              setMusicModel("gemini:lyria-4");
              setMusic({...initialMusic, editId: selected.id});
              setPrompt("");
              setSelected(null);
              setCreateOpen(true);
            } : undefined}
            selected={selected}
            onClose={() => setSelected(null)}
            deleting={deletingId === selected.id}
            onDelete={() => requestDelete(selected)}
            onUseAsReference={
              selected.kind === "image" && selected.storage_ids.length > 0
                ? () => {
                    const id = selected.storage_ids[0];
                    addSourceImage(`storage:${id}`, `Storage #${id}`);
                    setSelected(null);
                    setTab("image");
                    setCreateOpen(true);
                  }
                : undefined
            }
          />
        )}
      </div>

      {confirmDelete && (
        <ConfirmDeleteDialog
          generation={confirmDelete}
          busy={deletingId === confirmDelete.id}
          error={deleteError}
          onCancel={() => {
            if (deletingId) return;
            setConfirmDelete(null);
            setDeleteError("");
          }}
          onConfirm={() => deleteGeneration(confirmDelete)}
        />
      )}

      {lightbox && (
        <Lightbox
          item={lightbox}
          onClose={() => setLightbox(null)}
          onUseAsReference={
            lightbox.kind === "image" && lightbox.storage_ids.length > 0
              ? () => {
                  const id = lightbox.storage_ids[0];
                  addSourceImage(`storage:${id}`, `Storage #${id}`);
                  setLightbox(null);
                  setTab("image");
                  setCreateOpen(true);
                }
              : undefined
          }
        />
      )}
    </div>
  );
}

// ─── sub-components ────────────────────────────────────────────────

function CreationDialog({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    const previouslyFocused = document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null;
    const onKeyDown = (event: KeyboardEvent) => {
      const nestedDialog = dialogRef.current?.querySelector<HTMLElement>(
        '[role="dialog"][aria-modal="true"]',
      );
      if (nestedDialog) return;
      if (event.key === "Escape") {
        onCloseRef.current();
        return;
      }
      if (event.key !== "Tab" || !dialogRef.current) return;
      const focusable = Array.from(
        dialogRef.current.querySelectorAll<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href]',
        ),
      );
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    dialogRef.current?.querySelector("textarea")?.focus();
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      previouslyFocused?.focus();
    };
  }, []);
  return (
    <div className="ms-create-backdrop" onMouseDown={onClose}>
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="media-create-title"
        className="ms-create-dialog border border-border rounded bg-bg-card"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <header className="flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0">
          <h2 id="media-create-title" className="text-base font-semibold text-text">
            {title}
          </h2>
          <button
            onClick={onClose}
            aria-label="Close creation dialog"
            className="text-text-muted hover:text-text leading-none px-2 py-1"
            style={{ fontSize: 22 }}
          >
            ×
          </button>
        </header>
        <div className="ms-create-body">{children}</div>
      </div>
    </div>
  );
}

function KindIcon({ kind }: { kind: Kind }) {
  if (kind === "image") return <IconImage />;
  if (kind === "video") return <IconVideo />;
  if (kind === "music") return <IconMusic />;
  if (kind === "avatar") return <IconAvatar />;
  return <IconAudio />;
}

function IconAvatar() {
  return (
    <svg aria-hidden="true" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5">
      <circle cx="8" cy="5.5" r="2.5" />
      <path d="M3 13.5c0-2.8 2.2-4.5 5-4.5s5 1.7 5 4.5" />
    </svg>
  );
}

function BoundDot({ bound }: { bound: boolean }) {
  // Tiny status dot. Green when bound, dim when not.
  return (
    <span
      aria-hidden="true"
      className="rounded-full ml-1"
      style={{
        width: 6,
        height: 6,
        background: bound ? "var(--apteva-accent, #4ade80)" : "var(--apteva-text-dim, #555)",
      }}
    />
  );
}

function SubTabButton({
  label,
  active,
  bound,
  onClick,
}: {
  label: string;
  active: boolean;
  bound: boolean;
  onClick: () => void;
}) {
  return (
    <button
      onClick={onClick}
      role="tab"
      aria-selected={active}
      className={
        "flex items-center gap-1.5 px-2.5 py-1 text-xs rounded transition-colors " +
        (active
          ? "bg-bg-input text-text"
          : "text-text-muted hover:text-text")
      }
    >
      {label}
      <BoundDot bound={bound} />
    </button>
  );
}

interface ComposerProps {
  kind: Kind;
  prompt: string;
  setPrompt: (v: string) => void;
  promptInputRef: RefObject<HTMLTextAreaElement | null>;
  promptLength: number;
  promptLimit: number;
  promptTooLong: boolean;
  generate: () => void;
  createDraft: () => void;
  generating: boolean;
  creatingDraft: boolean;
  disabled: boolean;
  isEditMode: boolean;
  liveModels: LiveModel[] | null;
  liveProvider: string;
  imageProvider: string;
  imageModel: ImageModel;
  setImageModel: (v: ImageModel) => void;
  imageSize: string;
  setImageSize: (v: string) => void;
  imageResolution: string;
  setImageResolution: (v: string) => void;
  imageQuality: string;
  setImageQuality: (v: string) => void;
  imageFormat: string;
  setImageFormat: (v: string) => void;
  editModel: EditModel;
  setEditModel: (v: EditModel) => void;
  editSourceLimit: number;
  editModels: LiveModel[];
  videoModel: string;
  setVideoModel: (v: string) => void;
  audioModel: string;
  setAudioModel: (v: string) => void;
  sfxModel: string;
  setSfxModel: (v: string) => void;
  musicModel: string;
  setMusicModel: (v: string) => void;
  music: MusicSettings;
  setMusic: (music: MusicSettings) => void;
  createPlan: () => void;
  sunoUnavailable: boolean;
  currentModel?: LiveModel;
  safeMode: boolean;
  setSafeMode: (v: boolean) => void;
  duration: number;
  setDuration: (v: number) => void;
  aspect: string;
  setAspect: (v: string) => void;
  videoNoSound: boolean;
  setVideoNoSound: (v: boolean) => void;
  videoResolution: string;
  setVideoResolution: (v: string) => void;
  voice: string;
  setVoice: (v: string) => void;
  avatars: AvatarEntry[];
  selectedAvatar: string;
  setSelectedAvatar: (v: string) => void;
  avatarCaps: AvatarCapabilities | null;
  avatarCreateJobs: AvatarCreateJob[];
  avatarCreateOpen: boolean;
  setAvatarCreateOpen: (v: boolean) => void;
  avatarCreateName: string;
  setAvatarCreateName: (v: string) => void;
  avatarCreateSourceType: "photo" | "prompt" | "video";
  setAvatarCreateSourceType: (v: "photo" | "prompt" | "video") => void;
  avatarCreateSource: string;
  setAvatarCreateSource: (v: string) => void;
  avatarCreatePrompt: string;
  setAvatarCreatePrompt: (v: string) => void;
  avatarCreating: boolean;
  createAvatar: () => void;
  onError: (message: string) => void;
  avatarProvider: string;
  avatarEngine: string;
  setAvatarEngine: (v: string) => void;
  avatarFast: boolean;
  setAvatarFast: (v: boolean) => void;
  avatarResolution: string;
  setAvatarResolution: (v: string) => void;
  avatarAspect: string;
  setAvatarAspect: (v: string) => void;
  avatarMotionPrompt: string;
  setAvatarMotionPrompt: (v: string) => void;
  avatarExpressiveness: string;
  setAvatarExpressiveness: (v: string) => void;
  voices: VoiceEntry[];
  voiceIdentities: MediaIdentity[];
  voiceCreateOpen: boolean;
  setVoiceCreateOpen: (v: boolean) => void;
  voiceCreateName: string;
  setVoiceCreateName: (v: string) => void;
  voiceCreateProvider: string;
  setVoiceCreateProvider: (v: string) => void;
  voiceCreateSourceType: "prompt" | "audio";
  setVoiceCreateSourceType: (v: "prompt" | "audio") => void;
  voiceCreateDescription: string;
  setVoiceCreateDescription: (v: string) => void;
  voiceCreateModel: string;
  setVoiceCreateModel: (v: string) => void;
  voiceCreatePreviewText: string;
  setVoiceCreatePreviewText: (v: string) => void;
  voiceCreateEnhance: boolean;
  setVoiceCreateEnhance: (v: boolean) => void;
  voiceCreateAudio: string;
  setVoiceCreateAudio: (v: string) => void;
  voiceCreateAudioFilename: string;
  setVoiceCreateAudioFilename: (v: string) => void;
  voiceCreateTranscript: string;
  setVoiceCreateTranscript: (v: string) => void;
  voiceCreateLanguage: string;
  setVoiceCreateLanguage: (v: string) => void;
  voiceCreating: boolean;
  createVoice: () => void;
  audioProviders: ProviderBinding[];
  audioFormat: string;
  setAudioFormat: (v: string) => void;
  audioSpeed: number;
  setAudioSpeed: (v: number) => void;
  storageBound: boolean;
  storageFolder: string;
  setStorageFolder: (v: string) => void;
  storageFolderDefault: string;
  folderSuggestions: string[];
  estimate: GenerationEstimate | null;
  estimateLoading: boolean;
  sourceRequiredMissing: boolean;
  draftBlocked: boolean;
}

function MusicControls({p}: {p: ComposerProps}) {
  const provider = providerFromQualifiedId(p.musicModel);
  const limits = musicLimits(p.musicModel);
  const m = p.music;
  const set = (next: Partial<MusicSettings>) => p.setMusic({...m, ...next});
  const field = "block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text";
  return <>
    {p.sunoUnavailable && <p className="w-full text-xs text-text-muted">Suno tools unavailable. Check the OAuth connection and server version.</p>}
    {m.editId > 0 ? <div className="text-sm">Editing track #{m.editId} · Each edit is billed separately.
      <button type="button" className="ml-2 text-accent" onClick={() => set({editId: 0})}>Cancel edit</button>
    </div> : provider && <>
      {!m.plan && <>
        <label className="text-xs text-text-muted">Arrangement
          <select className={field} value={m.instrumental ? "instrumental" : "vocals"} onChange={e => set({instrumental: e.target.value === "instrumental"})}>
            <option value="instrumental">Instrumental</option><option value="vocals">Vocals</option>
          </select>
        </label>
        {limits.max > 0 && <NumberField label={provider === "gemini" ? "Target length (s)" : "Duration (s)"} value={Math.min(limits.max, Math.max(limits.min, p.duration))} onChange={p.setDuration} min={limits.min} max={limits.max} />}
        {provider === "suno" && <label className="text-xs text-text-muted">Title<input className={field} value={m.title} onChange={e => set({title:e.target.value})}/></label>}
        <label className="text-xs text-text-muted grow">Style<input className={field} placeholder="Genre, tempo, instruments" value={m.style} onChange={e => set({style:e.target.value})}/></label>
        {!m.instrumental && <label className="w-full text-xs text-text-muted">{provider === "mureka" ? "Lyrics (required)" : "Lyrics (optional)"}
          <textarea className={field} rows={4} maxLength={5000} value={m.lyrics} onChange={e => set({lyrics:e.target.value})}/>
        </label>}
      </>}
      {provider === "elevenlabs" && <>
        <button type="button" className="text-sm text-accent disabled:opacity-50" disabled={p.disabled || !p.prompt.trim() || p.generating || p.creatingDraft} onClick={p.createPlan}>{m.plan ? "Revise plan" : "Create plan"}</button>
        {m.plan && <>
          <button type="button" className="text-sm" onClick={() => set({plan:"",seed:""})}>Discard plan</button>
          <label className="w-full text-xs text-text-muted">Composition plan · Generate uses this plan. To change it with the prompt, choose Revise plan.
            <textarea rows={7} className={field+" font-mono"} value={m.plan} onChange={e => set({plan:e.target.value})}/>
          </label>
          <label className="text-xs text-text-muted">Seed (optional)<input type="number" min={0} max={2147483647} className={field} value={m.seed} onChange={e => set({seed:e.target.value})}/></label>
        </>}
      </>}
    </>}
    {provider === "gemini" && !m.editId && <label className="text-xs text-text-muted">Instrumental reference (optional)
      <input type="number" min={1} placeholder="Storage file ID" className={field} value={m.audioRef} onChange={e => set({audioRef:e.target.value})}/>
    </label>}
    {provider === "gemini" && <label className="text-sm"><input type="checkbox" checked={m.wav} onChange={e => set({wav:e.target.checked})}/> WAV</label>}
  </>;
}

function Composer(p: ComposerProps) {
  const promptPlaceholder = p.isEditMode
    ? "Edit instruction — 'remove the tree', 'change sky to sunset'"
    : p.kind === "avatar"
      ? "Script the avatar will speak…"
      : p.kind === "audio_tts"
      ? "Text to speak"
      : p.kind === "music"
        ? p.music.editId ? "Describe the changes to this track" : "A jazzy lo-fi loop with piano"
        : p.kind === "video"
          ? "A cat walking through a sunlit garden"
          : p.kind === "audio_sfx"
            ? "A door creaking open"
            : "a cat in a hat";
  const selectedAvatar = p.avatars.find((av) => av.id === p.selectedAvatar);
  const ttsProvider = p.currentModel?.provider || providerFromQualifiedId(p.audioModel) || p.audioProviders[0]?.slug || "";
  const voiceCreationProviders = p.audioProviders.filter(
    (item) =>
      item.slug === "elevenlabs" || item.slug === "fish-audio" ||
      item.slug === "cartesia" || item.slug === "minimax-audio",
  );
  const voiceCreationProvider = voiceCreationProviders.some((item) => item.slug === p.voiceCreateProvider)
    ? p.voiceCreateProvider
    : voiceCreationProviders.some((item) => item.slug === ttsProvider)
      ? ttsProvider
      : voiceCreationProviders[0]?.slug || "";
  const namespaceVoices = voiceCreationProviders.length > 1;
  const trackedVoiceChoices: VoiceEntry[] = p.voiceIdentities
    .filter((identity) => identity.status === "ready" && identity.provider_identity_id)
    .map((identity) => ({
      id: namespaceVoices
        ? `${identity.provider}:${identity.provider_identity_id}`
        : identity.provider_identity_id,
      name: identity.name || identity.provider_identity_id,
      provider: identity.provider,
      preview: identity.preview_url,
    }));
  const knownVoiceIDs = new Set(p.voices.map((item) => item.id));
  const voiceChoices = [
    ...p.voices,
    ...trackedVoiceChoices.filter((item) => !knownVoiceIDs.has(item.id)),
  ];
  const providerVoiceChoices = voicesForProvider(ttsProvider, voiceChoices);
  const selectVoice = (voiceID: string) => {
    p.setVoice(voiceID);
  };
  const openVoiceCreator = () => {
    const provider = voiceProviderSupportsCreation(ttsProvider)
      ? ttsProvider
      : voiceCreationProvider;
    p.setVoiceCreateProvider(provider);
    if (!voiceProviderSupportsPrompt(provider)) p.setVoiceCreateSourceType("audio");
    p.setVoiceCreateOpen(true);
  };
  const avatarEngineBlocked =
    p.kind === "avatar" &&
    p.avatarProvider === "heygen" &&
    heygenEngineBlocked(p.avatarEngine, selectedAvatar);
  const avatarMotionMax = heygenEngineMotion(p.avatarEngine).maxChars;
  const avatarMotionTooLong =
    p.kind === "avatar" &&
    p.avatarProvider === "heygen" &&
    !!avatarMotionMax &&
    p.avatarMotionPrompt.length > avatarMotionMax;
  const voiceRequiredMissing =
    p.kind === "audio_tts" &&
    ttsProviderUsesSeparateVoice(ttsProvider) &&
    !p.voice;
  return (
    <div className="ms-composer">
      <div>
        <label className="text-text-muted text-xs flex items-center justify-between gap-2">
          <span>Prompt</span>
          {p.promptLimit > 0 && (
            <span className={p.promptTooLong ? "text-red" : "text-text-dim"}>
              {p.promptLength}/{p.promptLimit}
            </span>
          )}
        </label>
        <textarea
          ref={p.promptInputRef}
          rows={7}
          value={p.prompt}
          onChange={(e) => p.setPrompt(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) p.generate();
          }}
          placeholder={promptPlaceholder}
          autoFocus
          className={`ms-prompt-input w-full bg-bg-input border rounded px-3 py-2.5 text-sm resize-y ${p.promptTooLong ? "border-red" : "border-border"}`}
        />
      </div>
      <div className="ms-composer-options">
      {p.kind === "image" && p.isEditMode && (
        <EditOptions
          model={p.editModel}
          setModel={p.setEditModel}
          format={p.imageFormat}
          setFormat={p.setImageFormat}
          maxSources={p.editSourceLimit}
          liveModels={p.editModels}
          liveProvider={p.liveProvider}
        />
      )}
      {p.kind === "image" && !p.isEditMode && (
        <ImageOptions
          model={p.imageModel}
          setModel={p.setImageModel}
          size={p.imageSize}
          setSize={p.setImageSize}
          imageResolution={p.imageResolution}
          setImageResolution={p.setImageResolution}
          quality={p.imageQuality}
          setQuality={p.setImageQuality}
          format={p.imageFormat}
          setFormat={p.setImageFormat}
          liveModels={p.liveModels}
          liveProvider={p.liveProvider}
          selectedProvider={p.imageProvider}
          currentModel={p.currentModel}
          aspect={p.aspect}
          setAspect={p.setAspect}
        />
      )}
      {p.kind === "video" && (
        <>
          <MediaModelPicker
            model={p.videoModel}
            setModel={p.setVideoModel}
            liveModels={p.liveModels}
            liveProvider={p.liveProvider}
          />
          <ConstrainedDuration
            durations={p.currentModel?.durations}
            value={p.duration}
            onChange={p.setDuration}
          />
          <ConstrainedAspect
            aspects={p.currentModel?.aspect_ratios}
            value={p.aspect}
            onChange={p.setAspect}
            disabledHint={
              p.currentModel && !shouldSendVideoAspect(p.currentModel.aspect_ratios, true)
                ? p.currentModel.model_type === "image-to-video"
                  ? "Inherited from source image"
                  : "Not supported by this model"
                : undefined
            }
          />
          {p.currentModel?.resolutions && p.currentModel.resolutions.length > 0 && (
            <ConstrainedResolution
              resolutions={p.currentModel.resolutions}
              value={p.videoResolution}
              onChange={p.setVideoResolution}
            />
          )}
          <VideoAudioSelect
            value={p.videoNoSound}
            onChange={p.setVideoNoSound}
            configurable={p.currentModel?.audio_configurable}
          />
        </>
      )}
      {p.kind === "audio_tts" && (
        <div className="ms-tts-settings">
          <div className="ms-tts-controls">
            <MediaModelPicker
              model={p.audioModel}
              setModel={p.setAudioModel}
              liveModels={p.liveModels}
              liveProvider={p.liveProvider}
              label={ttsProvider === "deepgram" ? "Voice model" : "Provider & model"}
            />
            {ttsOutputFormats(ttsProvider).length > 0 && (
              <div>
                <label className="text-text-muted text-xs block">Format</label>
                <select value={p.audioFormat} onChange={(e) => p.setAudioFormat(e.target.value)} className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm">
                  {ttsOutputFormats(ttsProvider).map((format) => (
                    <option key={format} value={format}>{format.toUpperCase()}</option>
                  ))}
                </select>
              </div>
            )}
            {(ttsProvider === "fish-audio" || ttsProvider === "cartesia" || ttsProvider === "minimax-audio") && (
              <NumberField label="Speed" value={p.audioSpeed} onChange={p.setAudioSpeed} min={0.5} max={2} step={0.1} />
            )}
          </div>
          {ttsProviderUsesSeparateVoice(ttsProvider) && (
            <VoicePicker
              voice={p.voice}
              provider={ttsProvider}
              voices={providerVoiceChoices}
              onChange={selectVoice}
              canCreate={voiceCreationProviders.length > 0}
              onCreate={openVoiceCreator}
            />
          )}
          {voiceCreationProviders.length > 0 && (
            <VoiceCreateDialog
              providers={voiceCreationProviders}
              provider={voiceCreationProvider}
              setProvider={p.setVoiceCreateProvider}
              sourceType={p.voiceCreateSourceType}
              setSourceType={p.setVoiceCreateSourceType}
              open={p.voiceCreateOpen}
              setOpen={p.setVoiceCreateOpen}
              name={p.voiceCreateName}
              setName={p.setVoiceCreateName}
              description={p.voiceCreateDescription}
              setDescription={p.setVoiceCreateDescription}
              model={p.voiceCreateModel}
              setModel={p.setVoiceCreateModel}
              previewText={p.voiceCreatePreviewText}
              setPreviewText={p.setVoiceCreatePreviewText}
              enhance={p.voiceCreateEnhance}
              setEnhance={p.setVoiceCreateEnhance}
              audio={p.voiceCreateAudio}
              setAudio={p.setVoiceCreateAudio}
              audioFilename={p.voiceCreateAudioFilename}
              setAudioFilename={p.setVoiceCreateAudioFilename}
              transcript={p.voiceCreateTranscript}
              setTranscript={p.setVoiceCreateTranscript}
              language={p.voiceCreateLanguage}
              setLanguage={p.setVoiceCreateLanguage}
              creating={p.voiceCreating}
              createVoice={p.createVoice}
              onError={p.onError}
            />
          )}
        </div>
      )}
      {p.kind === "audio_sfx" && (
        <>
          <MediaModelPicker
            model={p.sfxModel}
            setModel={p.setSfxModel}
            liveModels={p.liveModels}
            liveProvider={p.liveProvider}
          />
          <NumberField label="Duration (s)" value={p.duration} onChange={p.setDuration} min={1} max={30} />
        </>
      )}
      {p.kind === "music" && (
        <>
          <MediaModelPicker
            model={p.musicModel}
            setModel={p.setMusicModel}
            liveModels={p.liveModels}
            liveProvider={p.liveProvider}
          />
          <MusicControls p={p} />
        </>
      )}
      {p.kind === "avatar" && (
        <AvatarCreatePanel
          provider={p.avatarProvider}
          caps={p.avatarCaps}
          jobs={p.avatarCreateJobs}
          open={p.avatarCreateOpen}
          setOpen={p.setAvatarCreateOpen}
          name={p.avatarCreateName}
          setName={p.setAvatarCreateName}
          sourceType={p.avatarCreateSourceType}
          setSourceType={p.setAvatarCreateSourceType}
          source={p.avatarCreateSource}
          setSource={p.setAvatarCreateSource}
          prompt={p.avatarCreatePrompt}
          setPrompt={p.setAvatarCreatePrompt}
          creating={p.avatarCreating}
          createAvatar={p.createAvatar}
          onError={p.onError}
        />
      )}
      {p.kind === "avatar" && (
        <AvatarPicker
          avatars={p.avatars}
          selected={p.selectedAvatar}
          setSelected={p.setSelectedAvatar}
        />
      )}
      {p.kind === "avatar" && p.avatarProvider === "heygen" && (
        <HeyGenAvatarOptions
          prompt={p.prompt}
          selectedAvatar={selectedAvatar}
          engine={p.avatarEngine}
          setEngine={p.setAvatarEngine}
          fast={p.avatarFast}
          setFast={p.setAvatarFast}
          resolution={p.avatarResolution}
          setResolution={p.setAvatarResolution}
          aspect={p.avatarAspect}
          setAspect={p.setAvatarAspect}
          motionPrompt={p.avatarMotionPrompt}
          setMotionPrompt={p.setAvatarMotionPrompt}
          expressiveness={p.avatarExpressiveness}
          setExpressiveness={p.setAvatarExpressiveness}
        />
      )}
      {p.kind === "avatar" && p.voices.length > 0 && (
        <VoiceSelect voice={p.voice} setVoice={p.setVoice} voices={p.voices} />
      )}
      {p.kind === "image" && (
        <SafeModeToggle value={p.safeMode} onChange={p.setSafeMode} />
      )}
      {p.storageBound && (
        <StorageFolderField
          value={p.storageFolder}
          onChange={p.setStorageFolder}
          placeholder={p.storageFolderDefault}
          suggestions={p.folderSuggestions}
        />
      )}
      </div>
      <div className="ms-composer-footer border-border">
        <EstimateBadge estimate={p.estimate} loading={p.estimateLoading} />
        <div className="ms-composer-actions flex items-center gap-2">
          <button
            onClick={p.createDraft}
            disabled={!p.prompt.trim() || p.promptTooLong || p.generating || p.creatingDraft || p.disabled || p.sourceRequiredMissing || p.draftBlocked}
            title={
              p.sourceRequiredMissing
                ? "The selected video model requires a source image"
                : p.draftBlocked
                  ? "Drafts require Storage references or HTTP(S) source URLs"
                  : undefined
            }
            className="px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text hover:border-accent disabled:opacity-50"
          >
            {p.creatingDraft ? "Saving…" : "Save draft"}
          </button>
          <button
            onClick={p.generate}
            disabled={!p.prompt.trim() || p.promptTooLong || p.generating || p.creatingDraft || p.disabled || avatarEngineBlocked || avatarMotionTooLong || p.sourceRequiredMissing || voiceRequiredMissing}
            className="px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
            title={
              avatarEngineBlocked
                ? `Selected avatar does not support ${heygenEngineLabel(p.avatarEngine)}`
                : avatarMotionTooLong
                ? `Motion prompt is limited to ${avatarMotionMax} characters`
                : p.sourceRequiredMissing
                  ? "The selected video model requires a source image"
                  : voiceRequiredMissing
                    ? "Select a voice"
                  : undefined
            }
          >
            {p.generating ? "Generating…" : p.isEditMode ? "Generate edit" : p.kind === "avatar" ? "Generate video" : "Generate"}
          </button>
        </div>
      </div>
    </div>
  );
}

function EstimateBadge({
  estimate,
  loading,
}: {
  estimate: GenerationEstimate | null;
  loading: boolean;
}) {
  const cost = formatCost(estimate?.cost_usd || 0);
  const label = loading
    ? "estimating"
    : cost
      ? `est. ${cost}`
      : estimate && !estimate.available
        ? "cost unavailable"
        : "";
  if (!label) return null;
  return (
    <div
      className="px-2 py-1 rounded border border-border bg-bg-card text-xs text-text-muted"
      title={estimate?.source || "estimate"}
    >
      {label}
    </div>
  );
}

function VoiceCreateDialog({
  providers,
  provider,
  setProvider,
  sourceType,
  setSourceType,
  open,
  setOpen,
  name,
  setName,
  description,
  setDescription,
  model,
  setModel,
  previewText,
  setPreviewText,
  enhance,
  setEnhance,
  audio,
  setAudio,
  audioFilename,
  setAudioFilename,
  transcript,
  setTranscript,
  language,
  setLanguage,
  creating,
  createVoice,
  onError,
}: {
  providers: ProviderBinding[];
  provider: string;
  setProvider: (v: string) => void;
  sourceType: "prompt" | "audio";
  setSourceType: (v: "prompt" | "audio") => void;
  open: boolean;
  setOpen: (v: boolean) => void;
  name: string;
  setName: (v: string) => void;
  description: string;
  setDescription: (v: string) => void;
  model: string;
  setModel: (v: string) => void;
  previewText: string;
  setPreviewText: (v: string) => void;
  enhance: boolean;
  setEnhance: (v: boolean) => void;
  audio: string;
  setAudio: (v: string) => void;
  audioFilename: string;
  setAudioFilename: (v: string) => void;
  transcript: string;
  setTranscript: (v: string) => void;
  language: string;
  setLanguage: (v: string) => void;
  creating: boolean;
  createVoice: () => void;
  onError: (message: string) => void;
}) {
  const activeProvider = provider || providers[0]?.slug || "";
  const activeSourceType =
    voiceProviderSupportsPrompt(activeProvider) ? sourceType : "audio";
  const dialogRef = useRef<HTMLDivElement>(null);
  const titleID = useId();
  useEffect(() => {
    if (!open) return;
    const previouslyFocused = document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !creating) {
        setOpen(false);
        return;
      }
      if (event.key !== "Tab" || !dialogRef.current) return;
      const focusable = Array.from(
        dialogRef.current.querySelectorAll<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled])',
        ),
      );
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.setTimeout(() => {
      dialogRef.current?.querySelector<HTMLInputElement>('input[type="text"]')?.focus();
    }, 0);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      previouslyFocused?.focus();
    };
  }, [open, creating, setOpen]);
  const cloneReady = !!audio.trim();
  const designReady = description.trim().length >= 20;
  const onAudioFile = (file?: File) => {
    if (!file) return;
    const validationError = uploadValidationError(file, "audio");
    if (validationError) {
      onError(validationError);
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      setAudio(String(reader.result || ""));
      setAudioFilename(file.name);
    };
    reader.onerror = () => onError(`Could not read ${file.name}.`);
    reader.readAsDataURL(file);
  };
  if (!open) return null;
  return (
    <div className="ms-voice-backdrop" onMouseDown={() => !creating && setOpen(false)}>
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleID}
        className="ms-voice-dialog"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <header className="flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0">
          <div className="min-w-0">
            <h3 id={titleID} className="text-base font-semibold text-text">New custom voice</h3>
            <span className="text-text-dim text-xs">{providerLabel(activeProvider)}</span>
          </div>
          <button
            type="button"
            onClick={() => setOpen(false)}
            disabled={creating}
            aria-label="Close custom voice dialog"
            title="Close"
            className="p-2 text-text-muted hover:text-text disabled:opacity-50"
          >
            <X size={18} />
          </button>
        </header>
        <div className="ms-voice-dialog-body">
          <div className="ms-voice-form-grid">
            <div>
              <label className="text-text-muted text-xs block">Provider</label>
              <select
                value={activeProvider}
                onChange={(e) => {
                  setProvider(e.target.value);
                  if (!voiceProviderSupportsPrompt(e.target.value)) setSourceType("audio");
                }}
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              >
                {providers.map((item) => (
                  <option key={item.slug} value={item.slug}>
                    {providerLabel(item.slug)}
                  </option>
                ))}
              </select>
            </div>
            <TextField
              label="Voice name"
              value={name}
              onChange={setName}
              placeholder="Narrator"
            />
          </div>
          {voiceProviderSupportsPrompt(activeProvider) && (
            <div>
              <label className="text-text-muted text-xs block mb-1">Method</label>
              <div className="ms-voice-mode" role="group" aria-label="Voice creation method">
                <button
                  type="button"
                  data-active={activeSourceType === "audio"}
                  onClick={() => setSourceType("audio")}
                >
                  Clone audio
                </button>
                <button
                  type="button"
                  data-active={activeSourceType === "prompt"}
                  onClick={() => setSourceType("prompt")}
                >
                  Design voice
                </button>
              </div>
            </div>
          )}
          {activeSourceType === "prompt" && activeProvider === "elevenlabs" && (
            <div className="ms-voice-form-grid">
              <div>
                <label className="text-text-muted text-xs block">Design model</label>
                <select
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
                >
                  <option value="eleven_ttv_v3">Eleven v3</option>
                  <option value="eleven_multilingual_ttv_v2">Multilingual v2</option>
                </select>
              </div>
            </div>
          )}
          {activeSourceType === "audio" && (
            <div className="ms-voice-form-grid">
              <div style={{ gridColumn: "1 / -1" }}>
                <label className="text-text-muted text-xs block">Audio sample</label>
                <div className="flex items-stretch gap-2">
                  <label className="inline-flex items-center justify-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs cursor-pointer hover:border-accent flex-shrink-0">
                    <Upload size={14} />
                    {audioFilename || "Choose audio"}
                    <input
                      type="file"
                      accept="audio/*"
                      className="hidden"
                      onChange={(e) => onAudioFile(e.target.files?.[0])}
                    />
                  </label>
                  <input
                    type="text"
                    value={audio.startsWith("data:") ? "" : audio}
                    onChange={(event) => {
                      setAudio(event.target.value);
                      setAudioFilename("");
                    }}
                    placeholder="storage:123 or https://..."
                    className="flex-1 bg-bg-input border border-border rounded px-3 py-2 text-sm min-w-0"
                  />
                </div>
              </div>
              {activeProvider === "cartesia" && (
                <TextField
                  label="Language"
                  value={language}
                  onChange={setLanguage}
                  placeholder="en"
                />
              )}
              <div>
                <label className="text-text-muted text-xs block">Transcript</label>
                <textarea
                  value={transcript}
                  onChange={(e) => setTranscript(e.target.value)}
                  rows={2}
                  className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
                />
              </div>
            </div>
          )}
          {activeSourceType === "prompt" && (
            <div>
              <label className="text-text-muted text-xs block">Voice description</label>
              <textarea
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Warm, composed narrator with clear pacing and a polished studio tone."
                rows={4}
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
            </div>
          )}
          {activeSourceType === "prompt" && (
            <div>
              <label className="text-text-muted text-xs block">Preview text</label>
              <textarea
                value={previewText}
                onChange={(e) => setPreviewText(e.target.value)}
                placeholder={
                  activeProvider === "minimax-audio"
                    ? "Text for the MiniMax voice preview."
                    : "Optional. Leave empty to let ElevenLabs generate preview text."
                }
                rows={2}
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
            </div>
          )}
        </div>
        <footer className="ms-voice-dialog-footer">
          {activeProvider !== "cartesia" ? (
            <label className="inline-flex items-center gap-2 text-xs text-text-muted cursor-pointer select-none">
              <input
                type="checkbox"
                checked={enhance}
                onChange={(e) => setEnhance(e.target.checked)}
                style={{ accentColor: "var(--accent)" }}
              />
              {activeSourceType === "audio"
                ? activeProvider === "elevenlabs"
                  ? "Clean audio"
                  : activeProvider === "minimax-audio"
                    ? "Clean and normalize"
                    : "Enhance audio"
                : "Enhance description"}
            </label>
          ) : (
            <span className="text-text-dim text-xs">Audio clone · Cartesia</span>
          )}
          <div className="flex items-center justify-end gap-2">
            <button
              type="button"
              onClick={() => setOpen(false)}
              disabled={creating}
              className="px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text disabled:opacity-50"
            >
              Cancel
            </button>
            <button
              type="button"
              onClick={createVoice}
              disabled={
                creating ||
                !name.trim() ||
                !activeProvider ||
                (activeSourceType === "audio" ? !cloneReady : !designReady)
              }
              className="px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
            >
              {creating
                ? "Creating..."
                : activeSourceType === "audio"
                  ? "Clone voice"
                  : "Create voice"}
            </button>
          </div>
        </footer>
      </div>
    </div>
  );
}

function AvatarCreatePanel({
  provider,
  caps,
  jobs,
  open,
  setOpen,
  name,
  setName,
  sourceType,
  setSourceType,
  source,
  setSource,
  prompt,
  setPrompt,
  creating,
  createAvatar,
  onError,
}: {
  provider: string;
  caps: AvatarCapabilities | null;
  jobs: AvatarCreateJob[];
  open: boolean;
  setOpen: (v: boolean) => void;
  name: string;
  setName: (v: string) => void;
  sourceType: "photo" | "prompt" | "video";
  setSourceType: (v: "photo" | "prompt" | "video") => void;
  source: string;
  setSource: (v: string) => void;
  prompt: string;
  setPrompt: (v: string) => void;
  creating: boolean;
  createAvatar: () => void;
  onError: (message: string) => void;
}) {
  const sourceTypes = (caps?.source_types || ["photo"]).filter(
    (x) => x === "photo" || x === "prompt" || x === "video",
  ) as Array<"photo" | "prompt" | "video">;
  const shownTypes = sourceTypes.length > 0 ? sourceTypes : ["photo"];
  const activeJobs = jobs.filter(
    (j) => j.status === "queued" || j.status === "training",
  );
  const failedJobs = jobs.filter((j) => j.status === "failed");
  const readFile = (file: File) => {
    const validationError = uploadValidationError(file, "image");
    if (validationError) {
      onError(validationError);
      return;
    }
    const reader = new FileReader();
    reader.onload = () => setSource(String(reader.result || ""));
    reader.onerror = () => onError(`Could not read ${file.name}.`);
    reader.readAsDataURL(file);
  };
  return (
    <div
      style={{ flexBasis: "100%" }}
      className="ms-option-wide border border-border rounded p-2 bg-bg-card"
    >
      <div className="flex items-center gap-2">
        <button
          onClick={() => setOpen(!open)}
          className="text-xs px-2 py-1 border border-border rounded text-accent hover:border-accent"
          disabled={!provider}
        >
          {open ? "Close avatar creator" : "Create avatar"}
        </button>
        {activeJobs.length > 0 && (
          <span className="text-text-dim" style={{ fontSize: 10 }}>
            {activeJobs.length} creating
          </span>
        )}
        {failedJobs.length > 0 && (
          <span
            style={{ fontSize: 10, color: "var(--apteva-danger, #ef4444)" }}
          >
            {failedJobs.length} failed
          </span>
        )}
      </div>
      {open && (
        <div className="flex items-end gap-2 flex-wrap mt-2">
          <TextField
            label="Name"
            value={name}
            onChange={setName}
            placeholder="Avatar name"
          />
          <div>
            <label className="text-text-muted text-xs block">Source</label>
            <select
              value={sourceType}
              onChange={(e) =>
                setSourceType(e.target.value as "photo" | "prompt" | "video")
              }
              className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
            >
              {shownTypes.map((t) => (
                <option key={t} value={t}>
                  {t === "photo"
                    ? "Photo"
                    : t === "prompt"
                      ? "Prompt"
                      : "Video"}
                </option>
              ))}
            </select>
          </div>
          {sourceType === "photo" && (
            <>
              <div className="flex-1" style={{ minWidth: 220 }}>
                <label className="text-text-muted text-xs block">Photo</label>
                <input
                  type="text"
                  value={source}
                  onChange={(e) => setSource(e.target.value)}
                  placeholder="storage:123 or https://..."
                  className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
                />
              </div>
              <label className="text-xs px-2 py-1.5 border border-border rounded text-text hover:border-accent cursor-pointer">
                Upload
                <input
                  type="file"
                  accept="image/*"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    if (file) readFile(file);
                    e.currentTarget.value = "";
                  }}
                  style={{ display: "none" }}
                />
              </label>
            </>
          )}
          {sourceType === "prompt" && (
            <div className="flex-1" style={{ minWidth: 260 }}>
              <label className="text-text-muted text-xs block">Prompt</label>
              <input
                type="text"
                value={prompt}
                onChange={(e) => setPrompt(e.target.value)}
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
            </div>
          )}
          {sourceType === "video" && (
            <div className="flex-1" style={{ minWidth: 260 }}>
              <label className="text-text-muted text-xs block">Video URL</label>
              <input
                type="text"
                value={source}
                onChange={(e) => setSource(e.target.value)}
                placeholder="https://..."
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
            </div>
          )}
          <button
            onClick={createAvatar}
            disabled={
              creating ||
              !name.trim() ||
              ((sourceType === "photo" || sourceType === "video") &&
                !source.trim()) ||
              (sourceType === "prompt" && !prompt.trim())
            }
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >
            {creating ? "…" : "Create"}
          </button>
        </div>
      )}
      {jobs.length > 0 && (
        <div className="flex gap-2 flex-wrap mt-2">
          {jobs.slice(0, 6).map((job) => (
            <AvatarCreateJobPill key={job.id} job={job} />
          ))}
        </div>
      )}
    </div>
  );
}

function AvatarCreateJobPill({ job }: { job: AvatarCreateJob }) {
  const isFailed = job.status === "failed";
  const isDone = job.status === "completed";
  return (
    <div
      className="border rounded px-2 py-1 bg-bg-input"
      style={{
        borderColor: isFailed
          ? "var(--apteva-danger, #ef4444)"
          : isDone
            ? "var(--apteva-accent, #4ade80)"
            : "var(--apteva-border, #333)",
        fontSize: 10,
        maxWidth: 180,
      }}
      title={job.error || job.provider_avatar_id || job.name}
    >
      <span className="text-text truncate block">{job.name || `#${job.id}`}</span>
      <span className="text-text-dim truncate block">
        #{job.id} · {job.provider} · {job.status}
      </span>
    </div>
  );
}

// AvatarPicker — replica/avatar grid for the Avatar tab. Private
// HeyGen looks are grouped first so custom avatars do not get buried
// under the public library catalog.
function AvatarPicker({
  avatars,
  selected,
  setSelected,
}: {
  avatars: AvatarEntry[];
  selected: string;
  setSelected: (v: string) => void;
}) {
  if (avatars.length === 0) {
    return (
      <div>
        <label className="text-text-muted text-xs block">Avatar</label>
        <div className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim" style={{ minWidth: 200 }}>
          no replicas — train one in your provider
        </div>
      </div>
    );
  }
  const sections = avatarSections(avatars);
  return (
    <div className="ms-option-wide" style={{ flexBasis: "100%" }}>
      <label className="text-text-muted text-xs block mb-1">Avatar / replica ({avatars.length})</label>
      <div className="flex flex-col gap-2" style={{ maxHeight: 324, overflow: "auto", paddingRight: 4 }}>
        {sections.map((section) => (
          <div key={section.key}>
            <div className="text-text-dim mb-1" style={{ fontSize: 10 }}>
              {section.label} ({section.items.length})
            </div>
            <div className="flex gap-2 flex-wrap">
              {section.items.map((av) => (
                <AvatarTile key={av.id} avatar={av} selected={av.id === selected} onSelect={() => setSelected(av.id)} />
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function AvatarTile({ avatar, selected, onSelect }: { avatar: AvatarEntry; selected: boolean; onSelect: () => void }) {
  const titleParts = [
    avatar.name || avatar.id,
    avatar.status ? `(${avatar.status})` : "",
    avatar.avatar_type ? avatar.avatar_type.replace(/_/g, " ") : "",
  ].filter(Boolean);
  return (
    <button
      onClick={onSelect}
      title={titleParts.join(" ")}
      className={
        "border rounded overflow-hidden text-left bg-bg-card " +
        (selected ? "border-accent" : "border-border hover:border-accent")
      }
      style={{ width: 96 }}
    >
      <AvatarThumb avatar={avatar} />
      <div className="text-text truncate px-1 pt-0.5" style={{ fontSize: 10 }}>
        {avatar.name || avatar.id}
      </div>
      <div className="text-text-dim truncate px-1 pb-0.5" style={{ fontSize: 9 }}>
        {avatarTypeLabel(avatar)}
      </div>
    </button>
  );
}

function AvatarThumb({ avatar }: { avatar: AvatarEntry }) {
  if (!avatar.thumbnail) {
    return (
      <div
        className="flex items-center justify-center text-text-dim"
        style={{ width: 96, height: 96, background: "var(--apteva-bg-input, #222)", fontSize: 10 }}
      >
        {avatar.name || avatar.id}
      </div>
    );
  }
  if (avatar.thumbnail_type === "image" || looksLikeImageURL(avatar.thumbnail)) {
    return (
      <img
        src={avatar.thumbnail}
        alt=""
        loading="lazy"
        style={{ width: 96, height: 96, objectFit: "cover", display: "block" }}
      />
    );
  }
  return (
    <video
      src={avatar.thumbnail}
      muted
      loop
      playsInline
      onMouseEnter={(e) => (e.currentTarget as HTMLVideoElement).play()}
      onMouseLeave={(e) => (e.currentTarget as HTMLVideoElement).pause()}
      style={{ width: 96, height: 96, objectFit: "cover", display: "block" }}
    />
  );
}

function avatarSections(avatars: AvatarEntry[]) {
  const isPrivate = (av: AvatarEntry) => av.ownership === "private";
  const isPublic = (av: AvatarEntry) => av.ownership !== "private";
  const sections = [
    { key: "mine", label: "My avatars", items: avatars.filter(isPrivate) },
    {
      key: "photo",
      label: "Photo avatars",
      items: avatars.filter((av) => isPublic(av) && av.avatar_type === "photo_avatar"),
    },
    {
      key: "studio",
      label: "Studio avatars",
      items: avatars.filter((av) => isPublic(av) && (av.avatar_type === "studio_avatar" || av.avatar_type === "digital_twin")),
    },
    {
      key: "library",
      label: "Library",
      items: avatars.filter((av) => isPublic(av) && av.avatar_type !== "photo_avatar" && av.avatar_type !== "studio_avatar" && av.avatar_type !== "digital_twin"),
    },
  ];
  return sections.filter((section) => section.items.length > 0);
}

function avatarTypeLabel(av: AvatarEntry) {
  if (av.ownership === "private") return "mine";
  if (!av.avatar_type) return av.ownership === "public" ? "library" : "";
  return av.avatar_type.replace(/_/g, " ");
}

function looksLikeImageURL(url: string) {
  const clean = url.split("?", 1)[0].toLowerCase();
  return clean.endsWith(".png") || clean.endsWith(".jpg") || clean.endsWith(".jpeg") || clean.endsWith(".webp");
}

function HeyGenAvatarOptions({
  prompt,
  selectedAvatar,
  engine,
  setEngine,
  fast,
  setFast,
  resolution,
  setResolution,
  aspect,
  setAspect,
  motionPrompt,
  setMotionPrompt,
  expressiveness,
  setExpressiveness,
}: {
  prompt: string;
  selectedAvatar?: AvatarEntry;
  engine: string;
  setEngine: (v: string) => void;
  fast: boolean;
  setFast: (v: boolean) => void;
  resolution: string;
  setResolution: (v: string) => void;
  aspect: string;
  setAspect: (v: string) => void;
  motionPrompt: string;
  setMotionPrompt: (v: string) => void;
  expressiveness: string;
  setExpressiveness: (v: string) => void;
}) {
  const engines = heygenEngineChoices(selectedAvatar);
  const resolutions = heygenEngineResolutions(engine);
  const motion = heygenEngineMotion(engine);
  const levels = heygenExpressivenessLevels(motion.expressiveness);
  const blocked = heygenEngineBlocked(engine, selectedAvatar);

  // Keep selections valid as the look / engine change: an engine the
  // look doesn't offer falls back to Auto, a resolution the engine
  // can't render falls back to its first supported one.
  useEffect(() => {
    if (!engines.includes(engine)) setEngine("auto");
  }, [engines.join("|"), engine]);
  useEffect(() => {
    if (!resolutions.includes(resolution)) setResolution(resolutions[0]);
  }, [resolutions.join("|"), resolution]);
  useEffect(() => {
    if (expressiveness && !levels.includes(expressiveness)) setExpressiveness("");
  }, [levels.join("|"), expressiveness]);

  const cost = estimateHeyGenAvatarCostUSD(
    estimateSpeechSeconds(prompt),
    engine,
    selectedAvatar?.avatar_type,
    resolution,
    fast,
  );
  const tooLong = !!motion.maxChars && motionPrompt.length > motion.maxChars;
  return (
    <>
      <div>
        <label className="text-text-muted text-xs block">Engine</label>
        <select
          value={engines.includes(engine) ? engine : "auto"}
          onChange={(e) => setEngine(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        >
          {engines.map((id) => (
            <option key={id} value={id}>{heygenEngineLabel(id)}</option>
          ))}
        </select>
      </div>
      <div>
        <label className="text-text-muted text-xs block">Resolution</label>
        <select
          value={resolutions.includes(resolution) ? resolution : resolutions[0]}
          onChange={(e) => setResolution(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        >
          {resolutions.map((r) => (
            <option key={r} value={r}>{heygenResolutionLabel(r)}</option>
          ))}
        </select>
      </div>
      <div>
        <label className="text-text-muted text-xs block">Aspect</label>
        <select
          value={aspect}
          onChange={(e) => setAspect(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        >
          <option value="16:9">16:9</option>
          <option value="9:16">9:16</option>
        </select>
      </div>
      {levels.length > 0 && (
        <div>
          <label className="text-text-muted text-xs block">Expressiveness</label>
          <select
            value={expressiveness}
            onChange={(e) => setExpressiveness(e.target.value)}
            className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          >
            <option value="">Engine default</option>
            {levels.map((l) => (
              <option key={l} value={l}>{l.charAt(0).toUpperCase() + l.slice(1)}</option>
            ))}
          </select>
        </div>
      )}
      {heygenSupportsFast(engine) && (
        <label className="text-text-muted text-xs flex items-center gap-2 pb-1">
          <input type="checkbox" checked={fast} onChange={(e) => setFast(e.target.checked)} />
          Fast (2× cost)
        </label>
      )}
      <div className="text-text-dim text-xs pb-1">
        {blocked
          ? `${heygenEngineLabel(engine)} unavailable for this avatar`
          : cost
            ? `est. ${formatCost(cost)} API`
            : prompt.trim()
              ? "no published rate"
              : "est. after script"}
      </div>
      {motion.prompt && (
        <div className="ms-option-wide">
          <label className="text-text-muted text-xs flex items-center justify-between gap-2">
            <span>Motion prompt (optional)</span>
            {motion.maxChars ? (
              <span className={tooLong ? "text-red" : "text-text-dim"}>
                {motionPrompt.length}/{motion.maxChars}
              </span>
            ) : null}
          </label>
          <textarea
            value={motionPrompt}
            onChange={(e) => setMotionPrompt(e.target.value)}
            rows={2}
            placeholder="Gestures, expression and posture, e.g. calm, open hand gestures, nods while listening"
            className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          />
        </div>
      )}
    </>
  );
}

function estimateSpeechSeconds(script: string) {
  const words = script.trim().split(/\s+/).filter(Boolean).length;
  if (words === 0) return 0;
  return Math.max(5, words / 2.5);
}

function SafeModeToggle({
  value,
  onChange,
}: {
  value: boolean;
  onChange: (v: boolean) => void;
}) {
  return (
    <label
      className="ms-option-check flex items-center gap-1.5 text-xs text-text-muted cursor-pointer select-none"
      title="When on, Venice blurs adult-classified output. Off = pass-through (default)."
    >
      <input
        type="checkbox"
        checked={value}
        onChange={(e) => onChange(e.target.checked)}
        style={{ accentColor: "var(--apteva-accent, #4ade80)" }}
      />
      Safe mode
    </label>
  );
}

function VideoAudioSelect({
  value,
  onChange,
  configurable,
}: {
  value: boolean;
  onChange: (v: boolean) => void;
  configurable?: boolean;
}) {
  return (
    <div>
      <label className="text-text-muted text-xs block">Audio</label>
      <select
        value={value ? "silent" : "default"}
        onChange={(e) => onChange(e.target.value === "silent")}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        title={
          configurable === false
            ? "This model does not advertise configurable audio; silent output may already be its default."
            : "No sound sends audio=false to Venice video models that support generated audio."
        }
      >
        <option value="default">Default</option>
        <option value="silent">No sound</option>
      </select>
    </div>
  );
}

function EditOptions({
  model,
  setModel,
  format,
  setFormat,
  maxSources,
  liveModels,
  liveProvider,
}: {
  model: EditModel;
  setModel: (v: EditModel) => void;
  format: string;
  setFormat: (v: string) => void;
  maxSources: number;
  liveModels: LiveModel[];
  liveProvider: string;
}) {
  const modelOptions = liveModels.length > 0 ? liveModels : EDIT_MODELS.map((id) => ({ id, label: id }));
  return (
    <>
      <div>
        <label className="text-text-muted text-xs block">
          Edit model
          <span className="text-text-dim ml-1" style={{ fontSize: 10 }}>
            · max {maxSources} ref{maxSources === 1 ? "" : "s"}
          </span>
        </label>
        <select
          value={model}
          onChange={(e) => setModel(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          title={liveModels.length > 0 ? `${liveModels.length} models from ${liveProvider}` : undefined}
        >
          {modelOptions.map((m) => (
            <option key={m.id} value={m.id}>
              {m.label}
            </option>
          ))}
        </select>
      </div>
      <div>
        <label className="text-text-muted text-xs block">Format</label>
        <select
          value={format}
          onChange={(e) => setFormat(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        >
          <option value="png">PNG</option>
          <option value="jpeg">JPEG</option>
          <option value="webp">WebP</option>
        </select>
      </div>
    </>
  );
}

// ReferenceImageInput — accepts uploads (file → base64), URL paste, or
// "storage:N" handles (set from DetailAside's "Use as reference"). When
// non-empty, image generation flips to edit mode (image.edit capability).
function ReferenceImageInput({
  projectId,
  sources,
  maxSources,
  onAdd,
  onRemove,
  onClear,
  onError,
  hint,
  referencePurpose,
  onReferencePurposeChange,
  promptReferences,
  onInsertPromptReference,
}: {
  projectId: string;
  sources: SourceImageRef[];
  maxSources: number;
  onAdd: (value: string, label: string) => void;
  onRemove: (index: number) => void;
  onClear: () => void;
  onError: (message: string) => void;
  hint?: string;
  referencePurpose?: VideoReferencePurpose;
  onReferencePurposeChange?: (purpose: VideoReferencePurpose) => void;
  promptReferences?: Array<{ token: string; label: string }>;
  onInsertPromptReference?: (token: string) => void;
}) {
  const [urlInput, setUrlInput] = useState("");
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const atLimit = sources.length >= maxSources;

  const handleFile = (file: File) => {
    const validationError = uploadValidationError(file, "image");
    if (validationError) {
      onError(validationError);
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const result = String(reader.result || "");
      onAdd(result, `Upload (${file.name})`);
    };
    reader.onerror = () => onError(`Could not read ${file.name}.`);
    reader.readAsDataURL(file);
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    const files = Array.from(e.dataTransfer.files || [])
      .slice(0, Math.max(0, maxSources - sources.length));
    files.forEach(handleFile);
  };
  const addURL = () => {
    const trimmed = urlInput.trim();
    if (!trimmed || atLimit) return;
    onAdd(trimmed, trimmed.length > 40 ? trimmed.slice(0, 37) + "..." : trimmed);
    setUrlInput("");
  };

  return (
    <div
      onDrop={handleDrop}
      onDragOver={(e) => e.preventDefault()}
      className={
        "flex flex-col gap-2 p-2 rounded bg-bg-card " +
        (sources.length > 0 ? "border border-accent" : "border border-dashed border-border")
      }
    >
      {referencePurpose && onReferencePurposeChange && (
        <div className="flex items-center justify-between gap-3 flex-wrap">
          <span className="text-text-muted text-xs font-medium">Reference use</span>
          <div
            role="group"
            aria-label="Reference use"
            className="inline-flex border border-border rounded overflow-hidden"
          >
            {([
              ["identity", "Subject identity"],
              ["reference", "General reference"],
            ] as const).map(([value, label]) => (
              <button
                key={value}
                type="button"
                aria-pressed={referencePurpose === value}
                onClick={() => onReferencePurposeChange(value)}
                className={
                  "px-2.5 py-1.5 text-xs border-0 " +
                  (referencePurpose === value
                    ? "bg-accent text-bg font-bold"
                    : "bg-bg-input text-text-muted hover:text-text")
                }
              >
                {label}
              </button>
            ))}
          </div>
        </div>
      )}
      {promptReferences && promptReferences.length > 0 && onInsertPromptReference && (
        <div className="flex items-start gap-2 flex-wrap">
          <span className="text-text-muted text-xs font-medium py-1">Prompt references</span>
          <div className="flex items-center gap-1.5 flex-wrap min-w-0">
            {promptReferences.map((reference) => (
              <button
                key={reference.token}
                type="button"
                onClick={() => onInsertPromptReference(reference.token)}
                className="flex items-center gap-1.5 max-w-full px-2 py-1 text-xs border border-border rounded bg-bg-input text-text hover:border-accent"
                title={`Insert ${reference.token} at the prompt cursor`}
              >
                <span className="text-text-dim truncate">{reference.label}</span>
                <code className="text-accent flex-shrink-0">{reference.token}</code>
              </button>
            ))}
          </div>
        </div>
      )}
      {sources.length > 0 && (
        <div className="flex gap-2 overflow-x-auto pb-1">
          {sources.map((src, index) => {
            const previewSrc = sourceImagePreviewSrc(src.value, projectId);
            const roleLabel = referencePurpose === "identity"
              ? index === 0 ? "Primary identity" : `Identity angle ${index + 1}`
              : `Reference ${index + 1}`;
            return (
              <div
                key={`${src.value}-${index}`}
                className="flex items-center gap-2 border border-border rounded p-1.5 bg-bg"
                style={{ minWidth: 180, maxWidth: 240 }}
              >
                {previewSrc ? (
                  <img
                    src={previewSrc}
                    alt=""
                    style={{ width: 44, height: 44, objectFit: "cover", borderRadius: 4, flexShrink: 0 }}
                  />
                ) : (
                  <div
                    style={{ width: 44, height: 44, borderRadius: 4, background: "var(--apteva-bg-input, #222)", flexShrink: 0 }}
                    className="flex items-center justify-center text-text-dim text-xs"
                  >
                    ref
                  </div>
                )}
                <div className="min-w-0 flex-1">
                  <div className="text-text-dim" style={{ fontSize: 10 }}>
                    {roleLabel}
                  </div>
                  <div className="text-xs text-text truncate" title={src.label}>
                    {src.label || "(set)"}
                  </div>
                </div>
                <button
                  onClick={() => onRemove(index)}
                  aria-label={`Remove ${roleLabel.toLowerCase()}`}
                  className="text-text-muted hover:text-text text-xs px-1.5 py-0.5 border border-border rounded"
                  title="Remove reference"
                >
                  x
                </button>
              </div>
            );
          })}
        </div>
      )}
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <span className="text-text-muted text-xs font-medium">
          {hint || "Reference images"}
          <span className="text-text-dim"> · {sources.length}/{maxSources}</span>
        </span>
        <div className="flex items-center gap-2">
          {sources.length > 0 && (
            <button
              onClick={onClear}
              className="text-text-muted hover:text-text text-xs px-2 py-1 border border-border rounded"
            >
              Clear
            </button>
          )}
          <button
            disabled={atLimit}
            onClick={() => fileInputRef.current?.click()}
            className="text-xs px-2 py-1 border border-border rounded text-text hover:border-accent disabled:opacity-50"
          >
            Upload
          </button>
        </div>
        <input
          ref={fileInputRef}
          type="file"
          accept="image/*"
          multiple
          onChange={(e) => {
            const files = Array.from(e.target.files || []).slice(0, Math.max(0, maxSources - sources.length));
            files.forEach(handleFile);
            e.target.value = "";
          }}
          style={{ display: "none" }}
        />
      </div>
      <div className="flex items-end gap-2">
        <label className="flex-1 min-w-0 text-text-muted text-xs">
          Image URL
        <input
          type="text"
          value={urlInput}
          disabled={atLimit}
          onChange={(e) => setUrlInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") addURL();
          }}
          placeholder={atLimit ? "reference limit reached" : "https://..."}
          className="block w-full mt-1 bg-bg-input border border-border rounded px-2 py-1.5 text-sm disabled:opacity-50"
        />
        </label>
        <button
          onClick={addURL}
          disabled={atLimit || !urlInput.trim()}
          className="px-3 py-1.5 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50"
        >
          Add
        </button>
      </div>
    </div>
  );
}

function ImageOptions({
  model,
  setModel,
  size,
  setSize,
  imageResolution,
  setImageResolution,
  quality,
  setQuality,
  format,
  setFormat,
  liveModels,
  liveProvider,
  selectedProvider,
  currentModel,
  aspect,
  setAspect,
}: {
  model: ImageModel;
  setModel: (v: ImageModel) => void;
  size: string;
  setSize: (v: string) => void;
  imageResolution: string;
  setImageResolution: (v: string) => void;
  quality: string;
  setQuality: (v: string) => void;
  format: string;
  setFormat: (v: string) => void;
  liveModels: LiveModel[] | null;
  liveProvider: string;
  selectedProvider: string;
  currentModel?: LiveModel;
  aspect: string;
  setAspect: (v: string) => void;
}) {
  // Live list wins when present. Otherwise fall back to the
  // OpenAI-flavour hardcoded matrix (so dropdown is never empty).
  const usingLive = liveModels && liveModels.length > 0;
  const pixelSizes = currentModel?.pixel_sizes && currentModel.pixel_sizes.length > 0
    ? currentModel.pixel_sizes
    : usingLive
      ? []
      : IMAGE_SIZES[model] || ["1024x1024"];
  const showPixelSize = !usingLive || !currentModel?.aspect_ratios?.length || !!currentModel?.pixel_sizes?.length;
  const showAspect = !!currentModel?.aspect_ratios?.length;
  const showResolution = !!currentModel?.resolutions?.length;
  const showOpenAIQuality = !usingLive || selectedProvider === "openai-api" || selectedProvider === "openai-codex";
  const showFormat = !usingLive ||
    selectedProvider === "openai-api" ||
    selectedProvider === "openai-codex" ||
    selectedProvider === "venice-ai";
  return (
    <>
      <div>
        <label className="text-text-muted text-xs block">
          Model
          {usingLive && (
            <span className="text-text-dim ml-1" style={{ fontSize: 10 }}>
              · {liveProvider} ({liveModels!.length})
            </span>
          )}
        </label>
        <select
          value={model}
          onChange={(e) => setModel(e.target.value as ImageModel)}
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        >
          {usingLive
            ? liveModels!.map((m) => (
                <option key={m.id} value={m.id}>
                  {modelLabel(m)}
                </option>
              ))
            : IMAGE_MODELS.map((m) => (
                <option key={m} value={m}>
                  {IMAGE_MODEL_LABELS[m]}
                </option>
              ))}
        </select>
      </div>
      {showPixelSize && (
        pixelSizes.length > 0 ? (
          <div>
            <label className="text-text-muted text-xs block">Size</label>
            <select
              value={size}
              onChange={(e) => setSize(e.target.value)}
              className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
            >
              {pixelSizes.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          </div>
        ) : (
          <TextField label="Size" value={size} onChange={setSize} placeholder="720x1280" />
        )
      )}
      {showAspect && (
        <ConstrainedAspect
          aspects={currentModel?.aspect_ratios}
          value={aspect}
          onChange={setAspect}
        />
      )}
      {showResolution && (
        <ConstrainedResolution
          resolutions={currentModel?.resolutions}
          value={imageResolution}
          onChange={setImageResolution}
        />
      )}
      {showOpenAIQuality && model !== "dall-e-2" && (
        <div>
          <label className="text-text-muted text-xs block">Quality</label>
          <select
            value={quality}
            onChange={(e) => setQuality(e.target.value)}
            className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          >
            {(isGptImage(model) ? GPT_IMAGE_QUALITIES : DALLE3_QUALITIES).map((q) => (
              <option key={q} value={q}>
                {q}
              </option>
            ))}
          </select>
        </div>
      )}
      {showFormat && (
        <div>
          <label className="text-text-muted text-xs block">Format</label>
          <select
            value={format}
            onChange={(e) => setFormat(e.target.value)}
            className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          >
            <option value="png">PNG</option>
            <option value="jpeg">JPEG</option>
            <option value="webp">WebP</option>
          </select>
        </div>
      )}
    </>
  );
}

function MediaModelPicker({
  model,
  setModel,
  liveModels,
  liveProvider,
  label = "Model",
}: {
  model: string;
  setModel: (v: string) => void;
  liveModels: LiveModel[] | null;
  liveProvider: string;
  label?: string;
}) {
  const models = liveModels || [];
  if (models.length === 0) {
    return (
      <div>
        <label className="text-text-muted text-xs block">{label}</label>
        <div className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim" style={{ minWidth: 200 }}>
          {liveProvider ? `loading ${liveProvider}…` : "no provider bound"}
        </div>
      </div>
    );
  }
  return (
    <div>
      <label className="text-text-muted text-xs block">
        {label}
        <span className="text-text-dim ml-1" style={{ fontSize: 10 }}>
          · {liveProvider} ({models.length})
        </span>
      </label>
      <select
        value={model}
        onChange={(e) => setModel(e.target.value)}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        style={{ maxWidth: 280 }}
      >
        {models.map((m) => {
          const tag = m.model_type === "image-to-video" ? " · img→vid" : "";
          const price = formatCost(m.price_usd || 0);
          const suffix = [tag, price ? ` ${price}` : ""].filter(Boolean).join("");
          return (
            <option key={m.id} value={m.id}>
              {m.label || m.id}
              {suffix}
            </option>
          );
        })}
      </select>
    </div>
  );
}

function VoicePicker({
  voice,
  provider,
  voices,
  onChange,
  canCreate,
  onCreate,
}: {
  voice: string;
  provider: string;
  voices: VoiceEntry[];
  onChange: (voiceID: string) => void;
  canCreate: boolean;
  onCreate: () => void;
}) {
  const selectID = useId();
  const groups = new Map<string, VoiceEntry[]>();
  for (const item of voices) {
    const itemProvider = item.provider || providerFromQualifiedId(item.id) || provider;
    const group = groups.get(itemProvider) || [];
    group.push(item);
    groups.set(itemProvider, group);
  }
  return (
    <div className="ms-voice-picker">
      <div className="ms-voice-picker-header">
        <div className="flex items-center gap-2 min-w-0">
          <label className="text-text-muted text-xs font-semibold" htmlFor={selectID}>
            Voice
          </label>
          {provider && <span className="ms-provider-label">{providerLabel(provider)}</span>}
        </div>
      </div>
      <div className="ms-voice-picker-row">
        <select
          id={selectID}
          value={voices.some((item) => item.id === voice) ? voice : ""}
          onChange={(event) => onChange(event.target.value)}
          className="bg-bg-input border border-border rounded px-3 py-2 text-sm"
        >
          <option value="">
            {voices.length > 0
              ? "Select a voice"
              : `No ${providerLabel(provider)} voices available`}
          </option>
          {Array.from(groups.entries()).map(([groupProvider, items]) => (
            <optgroup key={groupProvider} label={providerLabel(groupProvider)}>
              {items.map((item) => {
                const details = [item.language, item.gender].filter(Boolean).join(" · ");
                return (
                  <option key={item.id} value={item.id}>
                    {item.name || item.id}{details ? ` · ${details}` : ""}
                  </option>
                );
              })}
            </optgroup>
          ))}
        </select>
        {canCreate && (
          <button
            type="button"
            onClick={onCreate}
            className="inline-flex items-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs font-semibold hover:border-accent"
          >
            <Plus size={14} />
            New custom voice
          </button>
        )}
      </div>
    </div>
  );
}

function VoiceSelect({
  voice,
  setVoice,
  voices,
}: {
  voice: string;
  setVoice: (v: string) => void;
  voices: VoiceEntry[];
}) {
  return (
    <div>
      <label className="text-text-muted text-xs block">Voice</label>
      <select
        value={voice}
        onChange={(e) => setVoice(e.target.value)}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        style={{ maxWidth: 260 }}
      >
        {voices.map((v) => (
          <option key={v.id} value={v.id}>
            {v.name || v.id}
            {v.language ? ` · ${v.language}` : ""}
            {v.gender ? ` · ${v.gender}` : ""}
          </option>
        ))}
      </select>
    </div>
  );
}

function ConstrainedDuration({
  durations,
  value,
  onChange,
}: {
  durations: string[] | undefined;
  value: number;
  onChange: (v: number) => void;
}) {
  if (!durations || durations.length === 0) {
    return (
      <NumberField label="Duration (s)" value={value} onChange={onChange} min={1} max={60} />
    );
  }
  return (
    <div>
      <label className="text-text-muted text-xs block">Duration</label>
      <select
        value={`${value}s`}
        onChange={(e) => {
          const n = parseInt(e.target.value.replace(/[^\d]/g, ""), 10);
          if (!isNaN(n)) onChange(n);
        }}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
      >
        {durations.map((d) => (
          <option key={d} value={d}>
            {d}
          </option>
        ))}
      </select>
    </div>
  );
}

function ConstrainedAspect({
  aspects,
  value,
  onChange,
  disabledHint,
}: {
  aspects: string[] | undefined;
  value: string;
  onChange: (v: string) => void;
  disabledHint?: string;
}) {
  if (disabledHint) {
    return (
      <div>
        <label className="text-text-muted text-xs block">Aspect</label>
        <div
          className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim"
          style={{ minWidth: 160 }}
          title={disabledHint}
        >
          {disabledHint}
        </div>
      </div>
    );
  }
  if (!aspects || aspects.length === 0) {
    return <TextField label="Aspect" value={value} onChange={onChange} />;
  }
  return (
    <div>
      <label className="text-text-muted text-xs block">Aspect</label>
      <select
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
      >
        {aspects.map((a) => (
          <option key={a} value={a}>
            {a}
          </option>
        ))}
      </select>
    </div>
  );
}

function ConstrainedResolution({
  resolutions,
  value,
  onChange,
}: {
  resolutions: string[] | undefined;
  value: string;
  onChange: (v: string) => void;
}) {
  if (!resolutions || resolutions.length === 0) {
    return <TextField label="Resolution" value={value} onChange={onChange} />;
  }
  return (
    <div>
      <label className="text-text-muted text-xs block">Resolution</label>
      <select
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
      >
        {resolutions.map((r) => (
          <option key={r} value={r}>
            {r}
          </option>
        ))}
      </select>
    </div>
  );
}

function NumberField({
  label,
  value,
  onChange,
  min,
  max,
  step,
}: {
  label: string;
  value: number;
  onChange: (v: number) => void;
  min?: number;
  max?: number;
  step?: number;
}) {
  return (
    <div>
      <label className="text-text-muted text-xs block">{label}</label>
      <input
        type="number"
        value={value}
        min={min}
        max={max}
        step={step}
        onChange={(e) => onChange(Number(e.target.value) || 0)}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        style={{ width: 96 }}
      />
    </div>
  );
}

function TextField({
  label,
  value,
  onChange,
  placeholder,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
}) {
  return (
    <div>
      <label className="text-text-muted text-xs block">{label}</label>
      <input
        type="text"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        style={{ width: 140 }}
      />
    </div>
  );
}

function StorageFolderField({
  value,
  onChange,
  placeholder,
  suggestions,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
  suggestions: string[];
}) {
  return (
    <div>
      <label className="text-text-muted text-xs block">Output folder</label>
      <input
        type="text"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        list="media-storage-folder-suggestions"
        className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
        title="Storage folder for generated output. Leave empty for the default."
      />
      <datalist id="media-storage-folder-suggestions">
        {suggestions.map((folder) => (
          <option key={folder} value={folder} />
        ))}
      </datalist>
    </div>
  );
}

function defaultOutputFolder(kind: Kind): string {
  if (kind === "image") return "/.generated/images/";
  if (kind === "video") return "/.generated/videos/";
  if (kind === "music") return "/.generated/music/";
  if (kind === "avatar") return "/.generated/avatars/";
  return "/.generated/audio/";
}

function mediaPlayerLabel(kind: Kind): string {
  if (kind === "music") return "Music";
  if (kind === "audio_sfx") return "Sound effect";
  if (kind === "audio_tts") return "Voiceover";
  if (kind === "avatar") return "Avatar video";
  return "Video";
}

function generationPoster(generation: Generation): string | undefined {
  return generation.thumbnail_b64
    ? `data:image/jpeg;base64,${generation.thumbnail_b64}`
    : undefined;
}

function storageFoldersFromFiles(files: { folder?: string }[]): string[] {
  const set = new Set<string>();
  for (const file of files || []) {
    const folder = normalizeFolderInput(file.folder || "");
    if (folder && !folderHasDotSegment(folder)) set.add(folder);
  }
  return Array.from(set).sort().slice(0, 40);
}

function normalizeFolderInput(raw: string): string {
  const s = String(raw || "").trim();
  if (!s) return "";
  const prefixed = s.startsWith("/") ? s : `/${s}`;
  return prefixed.endsWith("/") ? prefixed : `${prefixed}/`;
}

function folderHasDotSegment(folder: string): boolean {
  return folder.split("/").some((part) => part.startsWith("."));
}

const MEDIA_PLAYER_PLAY_EVENT = "media-studio:player-play";

function StudioMediaPlayer({
  src,
  mediaType,
  label,
  durationSeconds = 0,
  poster,
  variant = "card",
}: {
  src: string;
  mediaType: "audio" | "video";
  label: string;
  durationSeconds?: number;
  poster?: string;
  variant?: "card" | "detail" | "lightbox";
}) {
  const playerId = useId();
  const mediaRef = useRef<HTMLMediaElement | null>(null);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [playing, setPlaying] = useState(false);
  const [muted, setMuted] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(durationSeconds > 0 ? durationSeconds : 0);

  useEffect(() => {
    const pauseForOtherPlayer = (event: Event) => {
      if ((event as CustomEvent<string>).detail !== playerId) mediaRef.current?.pause();
    };
    window.addEventListener(MEDIA_PLAYER_PLAY_EVENT, pauseForOtherPlayer);
    return () => window.removeEventListener(MEDIA_PLAYER_PLAY_EVENT, pauseForOtherPlayer);
  }, [playerId]);

  useEffect(() => {
    setPlaying(false);
    setCurrentTime(0);
    setDuration(durationSeconds > 0 ? durationSeconds : 0);
  }, [src, durationSeconds]);

  const announcePlay = () => {
    window.dispatchEvent(new CustomEvent(MEDIA_PLAYER_PLAY_EVENT, { detail: playerId }));
  };
  const togglePlayback = () => {
    const media = mediaRef.current;
    if (!media) return;
    if (media.paused) {
      announcePlay();
      void media.play().catch(() => setPlaying(false));
    } else {
      media.pause();
    }
  };
  const toggleMuted = () => {
    const media = mediaRef.current;
    if (!media) return;
    media.muted = !media.muted;
    setMuted(media.muted);
  };
  const openFullscreen = () => {
    const stage = stageRef.current;
    if (stage?.requestFullscreen) {
      void stage.requestFullscreen();
      return;
    }
    const video = mediaRef.current as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null;
    video?.webkitEnterFullscreen?.();
  };
  const syncDuration = () => {
    const value = mediaRef.current?.duration || 0;
    if (Number.isFinite(value) && value > 0) setDuration(value);
  };
  const controls = (
    <div className="ms-player-controls">
      <button
        type="button"
        className="ms-player-button"
        onClick={togglePlayback}
        aria-label={playing ? `Pause ${label}` : `Play ${label}`}
        title={playing ? "Pause" : "Play"}
      >
        {playing ? <Pause size={16} strokeWidth={1.8} /> : <Play size={16} strokeWidth={1.8} fill="currentColor" />}
      </button>
      <input
        type="range"
        className="ms-player-range"
        min={0}
        max={Math.max(duration, 0.01)}
        step={0.01}
        value={Math.min(currentTime, Math.max(duration, 0.01))}
        onChange={(event) => {
          const value = Number(event.currentTarget.value);
          if (mediaRef.current) mediaRef.current.currentTime = value;
          setCurrentTime(value);
        }}
        aria-label={`Seek ${label}`}
      />
      <span className="ms-player-time">
        {formatMediaTime(currentTime)} / {formatMediaTime(duration)}
      </span>
      <button
        type="button"
        className="ms-player-button"
        onClick={toggleMuted}
        aria-label={muted ? `Unmute ${label}` : `Mute ${label}`}
        title={muted ? "Unmute" : "Mute"}
      >
        {muted ? <VolumeX size={16} strokeWidth={1.8} /> : <Volume2 size={16} strokeWidth={1.8} />}
      </button>
      {mediaType === "video" && (
        <button
          type="button"
          className="ms-player-button"
          onClick={openFullscreen}
          aria-label={`View ${label} fullscreen`}
          title="Fullscreen"
        >
          <Maximize2 size={16} strokeWidth={1.8} />
        </button>
      )}
    </div>
  );

  if (mediaType === "audio") {
    return (
      <div className={`ms-audio-player ms-player-${variant}`}>
        <div className="ms-audio-mark" aria-hidden="true">
          <AudioLines size={22} strokeWidth={1.7} />
        </div>
        <div className="ms-audio-content">
          <div className="ms-audio-kicker">{label}</div>
          <audio
            ref={(node) => { mediaRef.current = node; }}
            src={src}
            preload="metadata"
            onLoadedMetadata={syncDuration}
            onDurationChange={syncDuration}
            onTimeUpdate={() => setCurrentTime(mediaRef.current?.currentTime || 0)}
            onPlay={() => { announcePlay(); setPlaying(true); }}
            onPause={() => setPlaying(false)}
            onEnded={() => setPlaying(false)}
            onVolumeChange={() => setMuted(Boolean(mediaRef.current?.muted))}
          />
          {controls}
        </div>
      </div>
    );
  }

  return (
    <div ref={stageRef} className={`ms-video-player ms-player-${variant}`}>
      <video
        ref={(node) => { mediaRef.current = node; }}
        src={src}
        poster={poster}
        preload="metadata"
        playsInline
        onClick={togglePlayback}
        onLoadedMetadata={syncDuration}
        onDurationChange={syncDuration}
        onTimeUpdate={() => setCurrentTime(mediaRef.current?.currentTime || 0)}
        onPlay={() => { announcePlay(); setPlaying(true); }}
        onPause={() => setPlaying(false)}
        onEnded={() => setPlaying(false)}
        onVolumeChange={() => setMuted(Boolean(mediaRef.current?.muted))}
      />
      {!playing && (
        <button
          type="button"
          className="ms-video-play-overlay"
          onClick={togglePlayback}
          aria-label={`Play ${label}`}
          title="Play"
        >
          <Play size={20} strokeWidth={1.8} fill="currentColor" />
        </button>
      )}
      {controls}
    </div>
  );
}

function Gallery({
  kind,
  items,
  onSelect,
  onOpenLightbox,
  onGenerateDraft,
  generating,
  generatingPrompt,
  generatingModel,
  generatingCostUSD,
  pendingJobs,
  generatingDraftId,
  selectedId,
}: {
  kind: Kind;
  items: Generation[];
  selectedId: number | null;
  onSelect: (g: Generation) => void;
  onOpenLightbox: (g: Generation) => void;
  onGenerateDraft: (g: Generation) => void;
  generating: boolean;
  generatingPrompt: string;
  generatingModel: string;
  generatingCostUSD: number;
  pendingJobs: VideoJob[];
  generatingDraftId: number | null;
}) {
  if (kind === "image") {
    return (
      <div
        style={{
          display: "grid",
          gridTemplateColumns: "repeat(auto-fill, minmax(min(280px, 100%), 1fr))",
          gap: 8,
          padding: 8,
          alignItems: "start",
          alignContent: "start",
        }}
      >
        {generating && (
          <GeneratingCard prompt={generatingPrompt} model={generatingModel} costUSD={generatingCostUSD} kind="image" />
        )}
        {items.map((g) => {
          const src = imageSrc(g);
          const draft = g.status === "draft";
          return (
            <div
              key={g.id}
              className={
                "ms-image-card border rounded overflow-hidden hover:border-accent transition-colors " +
                (selectedId === g.id ? "border-accent ms-card-selected" : "border-border")
              }
            >
              {draft ? (
                <DraftPreview generation={g} busy={generatingDraftId === g.id} onGenerate={onGenerateDraft} />
              ) : src ? (
                <button
                  onClick={() => onOpenLightbox(g)}
                  className="ms-tile-media bg-bg-input"
                  title="Open full size"
                  aria-label={`Open ${g.prompt || "image"} full size`}
                >
                  <img src={src} alt="" loading="lazy" />
                </button>
              ) : (
                <div className={`ms-tile-media ms-tile-empty bg-bg-input ${g.status === "failed" ? "ms-tile-failed" : "text-text-muted"}`}>
                  <TileEmptyIcon failed={g.status === "failed"} />
                  <span>{g.status === "failed" ? "Generation failed" : "No preview"}</span>
                </div>
              )}
              <button
                onClick={() => onSelect(g)}
                className="block w-full text-left"
                title="Show details"
                aria-pressed={selectedId === g.id}
              >
                <CardMeta g={g} />
              </button>
            </div>
          );
        })}
      </div>
    );
  }
  // Video, audio, music: responsive grid of media-card players.
  const videoKind = kind === "video" || kind === "avatar";
  const playerLabel = mediaPlayerLabel(kind);
  return (
    <div className={`ms-gallery-grid ${videoKind ? "ms-gallery-video" : "ms-gallery-audio"}`}>
      {generating && (
        <GeneratingCard prompt={generatingPrompt} model={generatingModel} costUSD={generatingCostUSD} kind={kind} />
      )}
      {(kind === "video" || kind === "avatar" || kind === "music") &&
        pendingJobs.map((job) => (
          <GeneratingCard
            key={`job-${job.id}`}
            prompt={job.prompt}
            model={job.model ? `#${job.id} · ${job.model}` : `#${job.id}`}
            costUSD={job.cost_usd || 0}
            kind={kind}
            status={job.status}
            estimatedSeconds={job.estimated_duration_seconds || 0}
            startedAt={parseServerTimestamp(job.created_at)}
          />
        ))}
      {(() => {
        const pendingGenerationIds = new Set(
          pendingJobs
            .map((job) => job.generation_id || 0)
            .filter((id) => id > 0),
        );
        return items.map((g) => {
          const url = g.storage_urls?.[0] || g.local_cache_url || g.upstream_urls?.[0] || "";
          const asyncPending =
            (kind === "video" || kind === "avatar" || kind === "music") &&
            (g.status === "queued" || g.status === "generating") &&
            !url;
          if (asyncPending && pendingGenerationIds.has(g.id)) return null;
          if (asyncPending) {
            return (
              <GeneratingCard
                key={g.id}
                prompt={g.prompt}
                model={g.model ? `#${g.id} · ${g.model}` : `#${g.id}`}
                costUSD={g.cost_usd || 0}
                kind={kind}
                status={g.status}
                startedAt={parseServerTimestamp(g.created_at)}
              />
            );
          }
          const draft = g.status === "draft";
          return (
            <div
              key={g.id}
              className={selectedId === g.id ? "ms-media-card ms-card-selected" : "ms-media-card"}
            >
              {draft ? (
                <DraftPreview generation={g} busy={generatingDraftId === g.id} onGenerate={onGenerateDraft} />
              ) : url ? (
                <StudioMediaPlayer
                  src={url}
                  mediaType={videoKind ? "video" : "audio"}
                  label={playerLabel}
                  durationSeconds={g.duration_ms > 0 ? g.duration_ms / 1000 : 0}
                  poster={generationPoster(g)}
                />
              ) : (
                <div className="bg-bg-input py-6 text-center text-text-muted text-xs">no source</div>
              )}
              <button
                onClick={() => onSelect(g)}
                className="block w-full text-left"
                title="Show details"
                aria-pressed={selectedId === g.id}
              >
                <CardMeta g={g} />
              </button>
            </div>
          );
        });
      })()}
    </div>
  );
}

function DraftPreview({
  generation,
  busy,
  onGenerate,
}: {
  generation: Generation;
  busy: boolean;
  onGenerate: (g: Generation) => void;
}) {
  const cost = formatCost(generation.cost_usd);
  return (
    <div className="bg-bg-input flex flex-col items-center justify-center text-center px-4 py-8" style={{ minHeight: 160 }}>
      <div className="text-xs uppercase text-text-dim">Draft</div>
      <div className="mt-2 text-sm text-text" style={{ maxWidth: 280 }}>
        {generation.prompt.length > 90 ? generation.prompt.slice(0, 87) + "…" : generation.prompt}
      </div>
      {cost && <div className="mt-2 text-accent" style={{ fontSize: 10 }}>est. {cost}</div>}
      <button
        type="button"
        disabled={busy}
        onClick={(e) => {
          e.stopPropagation();
          onGenerate(generation);
        }}
        className="mt-4 px-3 py-1.5 text-xs bg-accent text-bg rounded font-bold disabled:opacity-50"
      >
        {busy ? "Generating…" : "Generate"}
      </button>
    </div>
  );
}

function GeneratingCard({
  prompt,
  model,
  costUSD = 0,
  kind = "image",
  status = "",
  estimatedSeconds = 0,
  startedAt: startedAtProp = 0,
}: {
  prompt: string;
  model: string;
  costUSD?: number;
  kind?: string;
  status?: string;
  estimatedSeconds?: number;
  startedAt?: number;
}) {
  const cost = formatCost(costUSD);
  const [mountedAt] = useState(() => Date.now());
  // Trust a server start time only when it is sane (not in the future and
  // not older than a day), otherwise count from when the card appeared.
  const startedAt =
    startedAtProp > 0 && startedAtProp <= mountedAt + 5000 && mountedAt - startedAtProp < 86_400_000
      ? Math.min(startedAtProp, mountedAt)
      : mountedAt;
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  const elapsed = Math.max(0, Math.floor((now - startedAt) / 1000));
  const queued = status === "queued" || status === "pending";
  const label = queued ? "Queued" : kind === "image" ? "Generating" : "Rendering";
  const progress =
    estimatedSeconds > 0 && !queued ? Math.min(0.95, elapsed / estimatedSeconds) : 0;
  const stageClass =
    kind === "image" ? "ms-gen-stage-square" : kind === "video" || kind === "avatar" ? "ms-gen-stage-wide" : "ms-gen-stage-short";
  return (
    <div className="ms-gen-card rounded overflow-hidden" role="status" aria-live="polite" aria-label={`${label}: ${prompt}`}>
      <div className={`ms-gen-stage ${stageClass}`}>
        <div className="ms-gen-center">
          <div className="ms-gen-dots" aria-hidden="true">
            <span />
            <span />
            <span />
          </div>
          <div className="ms-gen-label">
            {label}
            <span className="ms-gen-time">{formatElapsed(elapsed)}</span>
          </div>
        </div>
        {progress > 0 && (
          <div className="ms-gen-progress" aria-hidden="true">
            <div className="ms-gen-progress-fill" style={{ width: `${Math.round(progress * 100)}%` }} />
          </div>
        )}
      </div>
      <div className="ms-gen-meta">
        {prompt && (
          <div className="ms-gen-prompt" title={prompt}>
            {prompt}
          </div>
        )}
        <div className="ms-gen-facts">
          {model && <span className="truncate">{model}</span>}
          {cost && <span className="ms-gen-cost">est. {cost}</span>}
        </div>
      </div>
    </div>
  );
}

function formatElapsed(seconds: number) {
  if (seconds < 60) return `${seconds}s`;
  const m = Math.floor(seconds / 60);
  const s = seconds % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

function CardMeta({ g }: { g: Generation }) {
  const cost = formatCost(g.cost_usd);
  const status = g.status && g.status !== "ready" ? g.status : "";
  return (
    <div className="ms-card-meta p-2">
      <div className="text-text text-xs truncate flex items-center gap-1.5">
        {status && <span className="text-[10px] px-1.5 py-0.5 rounded bg-border text-text-muted uppercase">{status}</span>}
        <span className="truncate">{g.prompt}</span>
      </div>
      <div className="ms-card-facts text-text-dim mt-1" style={{ fontSize: 10 }}>
        <span className="truncate" title={`${g.provider} · ${g.model || g.size || "—"}`}>
          {g.provider} · {g.model || g.size || "—"}
        </span>
        <span className="flex items-center gap-1.5 whitespace-nowrap">
          <span>{new Date(g.created_at).toLocaleString()}</span>
          {cost && <span className="text-accent">· {cost}</span>}
        </span>
      </div>
    </div>
  );
}

function DetailAside({
  onEditMusic, selected,
  onClose,
  deleting,
  onDelete,
  onUseAsReference,
}: {
  selected: Generation;
  onEditMusic?: () => void;
  onClose: () => void;
  deleting: boolean;
  onDelete: () => void;
  onUseAsReference?: () => void;
}) {
  const url = selected.storage_urls?.[0] || selected.local_cache_url || selected.upstream_urls?.[0] || "";
  const playerLabel = mediaPlayerLabel(selected.kind);
  return (
    <aside
      className="ms-media-detail flex-shrink-0 border-border bg-bg-card flex flex-col"
    >
      <header className="ms-detail-header border-b border-border">
        <div className="flex items-start gap-3">
          <h3 className="ms-detail-title text-text font-medium" title={selected.prompt}>
            {selected.prompt || "Untitled generation"}
          </h3>
          <button
            onClick={onClose}
            aria-label="Close details"
            title="Close details"
            className="ms-detail-close text-text-muted hover:text-text"
          >
            <CloseIcon />
          </button>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {onEditMusic && <button type="button" className="text-sm text-accent" onClick={onEditMusic}>Edit track</button>}
          {onUseAsReference && (
            <button
              onClick={onUseAsReference}
              className="text-xs px-2.5 py-1.5 border border-border rounded text-accent hover:border-accent"
              title="Use this image as the reference for an edit"
            >
              Use as reference
            </button>
          )}
          <button
            onClick={onDelete}
            disabled={deleting}
            className="ms-btn-danger ms-btn-icon text-xs px-2.5 py-1.5 rounded"
            title="Delete this generation and its linked Storage files"
          >
            <TrashIcon size={13} />
            {deleting ? "Deleting…" : "Delete"}
          </button>
        </div>
      </header>
      <div className="flex-1 overflow-auto">
        {url && selected.kind === "image" && <img src={url} alt="" className="w-full" />}
        {url && (selected.kind === "video" || selected.kind === "avatar") && (
          <StudioMediaPlayer
            src={url}
            mediaType="video"
            label={playerLabel}
            durationSeconds={selected.duration_ms > 0 ? selected.duration_ms / 1000 : 0}
            poster={generationPoster(selected)}
            variant="detail"
          />
        )}
        {url && (selected.kind === "audio_tts" || selected.kind === "audio_sfx" || selected.kind === "music") && (
          <StudioMediaPlayer
            src={url}
            mediaType="audio"
            label={playerLabel}
            durationSeconds={selected.duration_ms > 0 ? selected.duration_ms / 1000 : 0}
            variant="detail"
          />
        )}
        <dl className="px-4 py-3 text-xs flex flex-col gap-2">
          {selected.prompt && <Row label="Prompt" value={selected.prompt} wrap />}
          <Row label="Kind" value={selected.kind} />
          {selected.status && <Row label="Status" value={selected.status} />}
          <Row label="Provider" value={selected.provider} />
          <Row label="Model" value={selected.model || "—"} />
          {selected.size && <Row label="Size" value={selected.size} />}
          {selected.duration_ms > 0 && (
            <Row label="Duration" value={`${(selected.duration_ms / 1000).toFixed(1)}s`} />
          )}
          <Row label="Count" value={String(selected.count)} />
          {formatCost(selected.cost_usd) && (
            <Row label="Cost" value={formatCost(selected.cost_usd)} />
          )}
          <Row label="Created" value={new Date(selected.created_at).toLocaleString()} />
          {selected.revised_prompt && <Row label="Revised" value={selected.revised_prompt} wrap />}
          {selected.storage_ids.length > 0 && (
            <Row
              label="Storage IDs"
              value={selected.storage_ids.map((id) => `#${id}`).join(", ")}
            />
          )}
        </dl>
        {selected.request_json && (
          <details className="ms-detail-request mx-4 mb-3 border border-border rounded">
            <summary className="text-xs text-text-muted">Request details</summary>
            <pre className="text-text">{prettyJSON(selected.request_json)}</pre>
          </details>
        )}
        {selected.storage_urls && selected.storage_urls.length > 0 && (
          <div className="px-4 pb-3 flex flex-col gap-1">
            {selected.storage_urls.map((u, i) => (
              <a
                key={i}
                href={u}
                target="_blank"
                rel="noopener"
                className="text-accent text-xs hover:underline"
              >
                Open #{selected.storage_ids[i]} →
              </a>
            ))}
          </div>
        )}
      </div>
    </aside>
  );
}

// sourceImagePreviewSrc renders a tiny <img> for the reference state.
// Handles three shapes: storage handle ("storage:N" → platform-proxy
// URL), http(s) URL (pass-through), or base64 (assume PNG, wrap in
// data: URL). Returns "" when none match (caller renders placeholder).
function sourceImagePreviewSrc(value: string, projectId: string): string {
  const v = value.trim();
  if (!v) return "";
  if (v.startsWith("storage:")) {
    const id = v.slice("storage:".length);
    // Same routing the gallery uses for storage_urls.
    return projectScopedStorageContentURL(id, projectId);
  }
  if (v.startsWith("http://") || v.startsWith("https://") || v.startsWith("data:")) {
    return v;
  }
  // Bare base64 — try as PNG; browser will figure out if it's something else.
  return `data:image/png;base64,${v}`;
}

function Lightbox({
  item,
  onClose,
  onUseAsReference,
}: {
  item: Generation;
  onClose: () => void;
  onUseAsReference?: () => void;
}) {
  const url = item.storage_urls?.[0] || item.local_cache_url || item.upstream_urls?.[0] || imageSrc(item);
  const playerLabel = mediaPlayerLabel(item.kind);
  const dialogRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const previouslyFocused = document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    dialogRef.current?.focus();
    return () => {
      window.removeEventListener("keydown", onKey);
      previouslyFocused?.focus();
    };
  }, [onClose]);
  const prompt = item.prompt || "";
  const longPrompt = prompt.length > 220 || prompt.includes("\n");
  const [promptOpen, setPromptOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyPrompt = async () => {
    try {
      await navigator.clipboard.writeText(prompt);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* clipboard unavailable; ignore */
    }
  };
  const cost = formatCost(item.cost_usd);
  return (
    <div
      ref={dialogRef}
      role="dialog"
      aria-modal="true"
      aria-label={`${item.kind} preview`}
      tabIndex={-1}
      onClick={onClose}
      className="ms-lightbox"
    >
      <button type="button" className="ms-lightbox-close" onClick={onClose} aria-label="Close preview" title="Close (Esc)">
        <CloseIcon />
      </button>
      <div className="ms-lightbox-media">
        {url && item.kind === "image" && (
          <img src={url} alt="" onClick={(e) => e.stopPropagation()} />
        )}
        {url && (item.kind === "video" || item.kind === "avatar") && (
          <div onClick={(e) => e.stopPropagation()}>
            <StudioMediaPlayer
              src={url}
              mediaType="video"
              label={playerLabel}
              durationSeconds={item.duration_ms > 0 ? item.duration_ms / 1000 : 0}
              poster={generationPoster(item)}
              variant="lightbox"
            />
          </div>
        )}
        {url && (item.kind === "audio_tts" || item.kind === "audio_sfx" || item.kind === "music") && (
          <div onClick={(e) => e.stopPropagation()}>
            <StudioMediaPlayer
              src={url}
              mediaType="audio"
              label={playerLabel}
              durationSeconds={item.duration_ms > 0 ? item.duration_ms / 1000 : 0}
              variant="lightbox"
            />
          </div>
        )}
      </div>
      <div className="ms-lightbox-info" onClick={(e) => e.stopPropagation()}>
        {prompt && (
          <div className={`ms-lightbox-prompt ${promptOpen ? "is-open" : ""}`} title={promptOpen ? undefined : prompt}>
            {prompt}
          </div>
        )}
        <div className="ms-lightbox-bar">
          <div className="ms-lightbox-meta">
            <span className="truncate">{item.provider} · {item.model || item.size || "—"}</span>
            <span>{new Date(item.created_at).toLocaleString()}</span>
            {cost && <span className="text-accent">{cost}</span>}
          </div>
          <div className="ms-lightbox-actions">
            {longPrompt && (
              <button type="button" onClick={() => setPromptOpen((v) => !v)} aria-expanded={promptOpen}>
                {promptOpen ? "Show less" : "Show full prompt"}
              </button>
            )}
            {prompt && (
              <button type="button" onClick={copyPrompt}>
                {copied ? "Copied" : "Copy prompt"}
              </button>
            )}
            {onUseAsReference && (
              <button type="button" onClick={onUseAsReference}>
                Use as reference
              </button>
            )}
            {url && (
              <a href={url} target="_blank" rel="noopener">
                Open original
              </a>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

function Row({ label, value, wrap }: { label: string; value: string; wrap?: boolean }) {
  return (
    <div className="flex gap-2">
      <span className="text-text-dim flex-shrink-0" style={{ width: 80 }}>
        {label}
      </span>
      <span
        className={"flex-1 min-w-0 text-text " + (wrap ? "break-words" : "break-all")}
        style={wrap ? { whiteSpace: "pre-wrap", lineHeight: 1.5 } : undefined}
        title={wrap ? undefined : value}
      >
        {value}
      </span>
    </div>
  );
}

function prettyJSON(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function TrashIcon({ size = 14 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M3 6h18" />
      <path d="M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
      <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
      <path d="M10 11v6M14 11v6" />
    </svg>
  );
}

function CloseIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
      <path d="M18 6 6 18M6 6l12 12" />
    </svg>
  );
}

function TileEmptyIcon({ failed }: { failed: boolean }) {
  return failed ? (
    <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7.5v5.5M12 16.5h.01" />
    </svg>
  ) : (
    <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <circle cx="9" cy="9" r="2" />
      <path d="m21 15-3.1-3.1a2 2 0 0 0-2.8 0L6 21" />
    </svg>
  );
}

const DELETE_KIND_NOUN: Record<string, string> = {
  image: "image",
  video: "video",
  audio_tts: "voiceover",
  audio_sfx: "sound effect",
  music: "track",
  avatar: "avatar video",
};

// ConfirmDeleteDialog replaces window.confirm for deletions: it shows
// what is being removed (preview, prompt, linked Storage files), keeps
// focus inside, starts on Cancel, and stays open with a busy state and
// any error until the delete finishes.
function ConfirmDeleteDialog({
  generation,
  busy,
  error,
  onCancel,
  onConfirm,
}: {
  generation: Generation;
  busy: boolean;
  error: string;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const onCancelRef = useRef(onCancel);
  onCancelRef.current = onCancel;
  useEffect(() => {
    const previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    cancelRef.current?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopImmediatePropagation();
        onCancelRef.current();
        return;
      }
      if (event.key !== "Tab" || !dialogRef.current) return;
      const focusable = Array.from(dialogRef.current.querySelectorAll<HTMLElement>("button:not([disabled])"));
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => {
      window.removeEventListener("keydown", onKeyDown, true);
      previouslyFocused?.focus();
    };
  }, []);

  const noun = DELETE_KIND_NOUN[generation.kind] || "generation";
  const storageIds = generation.storage_ids || [];
  const preview = generation.kind === "image" ? imageSrc(generation) : generationPoster(generation) || "";
  const when = generation.created_at ? new Date(generation.created_at).toLocaleString() : "";
  return (
    <div className="ms-confirm-backdrop" onMouseDown={() => onCancelRef.current()}>
      <div
        ref={dialogRef}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="ms-confirm-title"
        aria-describedby="ms-confirm-desc"
        className="ms-confirm-dialog rounded"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="ms-confirm-body">
          <div className="ms-confirm-icon" aria-hidden="true">
            <TrashIcon size={18} />
          </div>
          <div className="min-w-0 flex-1">
            <h2 id="ms-confirm-title" className="text-base font-semibold text-text">
              Delete this {noun}?
            </h2>
            <div className="ms-confirm-item border border-border rounded bg-bg-input">
              {preview ? (
                <img src={preview} alt="" className="ms-confirm-thumb" />
              ) : (
                <span className="ms-confirm-thumb ms-confirm-thumb-icon text-text-muted">
                  <KindIcon kind={generation.kind} />
                </span>
              )}
              <div className="min-w-0">
                <p className="ms-confirm-prompt text-sm text-text">{generation.prompt || "Untitled generation"}</p>
                <p className="text-xs text-text-dim truncate">
                  {[generation.model, when].filter(Boolean).join(" · ")}
                </p>
              </div>
            </div>
            <p id="ms-confirm-desc" className="text-sm text-text-muted" style={{ lineHeight: 1.5 }}>
              {storageIds.length > 0 ? (
                <>
                  The generation and its {storageIds.length === 1 ? "Storage file" : `${storageIds.length} Storage files`}{" "}
                  <span className="text-text">{storageIds.map((id) => `#${id}`).join(", ")}</span> will be
                  permanently deleted.
                </>
              ) : (
                <>The generation record will be permanently deleted.</>
              )}{" "}
              This can't be undone.
            </p>
            {error && (
              <p className="ms-confirm-error text-sm rounded" role="alert">
                Couldn't delete: {error}
              </p>
            )}
          </div>
        </div>
        <div className="ms-confirm-actions border-t border-border">
          <button
            ref={cancelRef}
            onClick={onCancel}
            disabled={busy}
            className="px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            onClick={onConfirm}
            disabled={busy}
            className="ms-btn-danger-solid ms-btn-icon px-4 py-2 text-sm rounded font-semibold"
          >
            {busy ? <span className="ms-confirm-spinner" aria-hidden="true" /> : <TrashIcon size={14} />}
            {busy ? "Deleting…" : error ? "Try again" : "Delete"}
          </button>
        </div>
      </div>
    </div>
  );
}
