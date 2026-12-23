import { BranchEditor, PolicyToggle, newBranch } from "./RoutingPolicy";
import ExternalForwarding from "./ExternalForwarding";
import RecordingQueue from "./RecordingQueue";
import { panelCalls, needsRecordingRefresh } from "./call-panel-state";
import { duration, LIVE_STATUSES, localTime, recordingStatusLabel, relative, statusClass, TERMINAL_STATUSES } from "./call-format";
import { callPagePath, handlerKind, handlerName, isFiltered, matchesFilters, NO_FILTERS, type CallFilters, type CallHandler } from "./call-list";
import CallList from "./CallList";
import { useConfirm } from "./ConfirmDialog";
import { countriesOfNumbers } from "./number-countries";
import { guidedDefinition, guidedDescription, guidedName, GUIDED_TITLES, isGuidedFlow, sameDraft, type GuidedRouteKind } from "./routing-drafts";
import AutoAnswerSettings,{AutoAnswerAvailability} from "./AutoAnswerSettings";
import type {NetworkPolicyView} from "../frontend/src/network-policy";
import NetworkSettings,{NetworkCheckControl} from "./NetworkSettings";
import TurnSettings,{type TURNPolicyView} from "./TurnSettings";
import RecordingPlayer from "./RecordingPlayer";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  MicrophoneTestSession,
  type MicrophoneAppliedSettings,
  type MicrophoneTestResult,
  type SoftphoneAudioOptions,
  type SoftphoneDiagnostics,
  type AudioObservationEvent,
} from "./softphone-audio";
import {
  DEFAULT_PANEL_AUDIO_OPTIONS,
  loadAudioOptions,
  persistAudioOptions,
} from "./audio-settings";

import AudioHealthView from "./AudioHealthView";
import CallDiagnostics from "./CallDiagnostics";
import CallStatistics from "./CallStatistics";
import SIPMediaDialog from "./SIPMediaDialog";
import OutboundTransportDialog from "./OutboundTransportDialog";
import { usePanelSoftphone } from "./use-panel-softphone";
import { callTerminationLabel, isIncomingBrowserCall, type Call as TelephonyCall, type CallForward, type CallTransfer, type TransferTarget } from "../frontend/src/client";

import type { HeadlessCallListener, ListenerSnapshot } from "../frontend/src/listener";

import { QueuesSection, QueueStepConfiguration, queueStepDefaults, type CallQueue } from "./CallQueues";
import { OutsideNumbersSection } from "./OutsideNumbers";

const API = "/api/apps/telephony";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

interface RawCall {
  coachable?: boolean;
  listenable?: boolean;
  listen_supported?: boolean;
  ID?: string;
  id?: string;
  ThreadID?: string;
  thread_id?: string;
  CarrierSID?: string;
  carrier_sid?: string;
  ToNumber?: string;
  to_number?: string;
  FromNumber?: string;
  from_number?: string;
  Directive?: string;
  directive?: string;
  Voice?: string;
  voice?: string;
  Status?: string;
  status?: string;
  CarrierStatus?: string;
  carrier_status?: string;
  MediaStatus?: string;
  media_status?: string;
  MediaErrorMessage?: string;
  media_error_message?: string;
  MediaConnectedAt?: string;
  media_connected_at?: string;
  MediaDisconnectedAt?: string;
  media_disconnected_at?: string;
  MediaCloseCode?: number;
  media_close_code?: number;
  MediaCloseReason?: string;
  media_close_reason?: string;
  MediaCloseLeg?: string;
  media_close_leg?: string;
  PlacedAt?: string;
  placed_at?: string;
  AnsweredAt?: string;
  answered_at?: string;
  EndedAt?: string;
  ended_at?: string;
  answered_by?: string;
  termination_reason?: string;
  ProjectID?: string;
  project_id?: string;
  ErrorMessage?: string;
  error_message?: string;
  RecordingMode?: string;
  recording_mode?: string;
  RecordingCount?: number;
  recording_count?: number;
  RecordingStatus?: string;
  recording_status?: string;
  Direction?: string;
  direction?: string;
  PeerKind?: string;
  peer_kind?: string;
  TerminationCause?: string;
  termination_cause?: string;
  TerminationCode?: string;
  termination_code?: string;
  TerminationInitiator?: string;
  termination_initiator?: string;
  BrowserAudioDiagnostics?: BrowserAudioDiagnostics;
  browser_audio_diagnostics?: BrowserAudioDiagnostics;
  CarrierAudioDiagnostics?: CarrierAudioDiagnostics;
  carrier_audio_diagnostics?: CarrierAudioDiagnostics;
}

interface BrowserAudioDiagnostics {
  playback_events?: AudioObservationEvent[];
  capture_queue_events?: AudioObservationEvent[];
  received_at?: string;
  rtt_ms?: number;
  playback_queue_ms?: number;
  playback_target_ms?: number;
  playback_max_queue_ms?: number;
  playback_underruns?: number;
  playback_underrun_ms?: number;
  playback_underrun_events?: Array<{id:string;connection_id?:string;started_at:string;ended_at?:string;observed_until?:string;duration_ms:number;end_reason:string;complete:boolean}>;
  playback_dropped_ms?: number;
  websocket_buffered_bytes?: number;
  audio_context_rate?: number;
  microphone_sample_rate?: number;
  microphone_channel_count?: number;
  echo_cancellation?: boolean;
  noise_suppression?: boolean;
  auto_gain_control?: boolean;
  mic_active_rms_dbfs?: number;
  mic_peak_dbfs?: number;
  mic_post_peak_dbfs?: number;
  mic_input_gain_db?: number;
  mic_limiter_reduction_db?: number;
  capture_sequence_gaps?: number;
  playback_sequence_gaps?: number;
  drop_events?: PersistedDropEvent[];
}

interface PersistedDropEvent {
  timestamp?: string;
  direction?: string;
  reason?: string;
  duration_ms?: number;
  queue_before_ms?: number;
  queue_after_ms?: number;
  sequence?: number;
}

interface CarrierAudioDiagnostics {
  updated_at?: string;
  provider?: string;
  codec?: string;
  sample_rate?: number;
  pacer_mode?: string;
  max_queued_ms?: number;
  dropped_stale_ms?: number;
  pre_answer_microphone_dropped_ms?: number;
  sequence_gaps?: number;
  drop_events?: PersistedDropEvent[];
}

interface RingOffer {id:string;destination_id:string;name:string;kind:string;agent_id?:number;expires_at:string}

interface Call {
  coachable: boolean;
  listenable: boolean;
  ringOffers: RingOffer[];
  /** Set while a transfer of this connected call rings. */
  transfer?: CallTransfer;
  forwardedTo?: CallForward;
  handledBy?: CallHandler;
  answerable?: boolean;
  id: string;
  threadId: string;
  carrierSid: string;
  toNumber: string;
  fromNumber: string;
  directive: string;
  voice: string;
  status: string;
  carrierStatus: string;
  mediaStatus: string;
  mediaErrorMessage: string;
  mediaConnectedAt: string;
  mediaDisconnectedAt: string;
  mediaCloseCode: number;
  mediaCloseReason: string;
  mediaCloseLeg: string;
  placedAt: string;
  answeredAt: string;
  endedAt: string;
  projectId: string;
  errorMessage: string;
  recordingMode: string;
  recordingCount: number;
  recordingStatus: string;
  direction: string;
  peerKind: string;
  routingWaiting: boolean;
  terminationCause: string;
  terminationCode: string;
  terminationInitiator: string;
  terminationReason: string;
  answeredBy: string;
  browserAudioDiagnostics: BrowserAudioDiagnostics;
  carrierAudioDiagnostics: CarrierAudioDiagnostics;
}

interface RecordingSettings {
  default_mode: "off" | "always";
  channels: "mono" | "dual";
  storage_mode: "copy_to_storage" | "copy_then_delete_provider";
  storage_format: "mp3" | "wav";
  retention_days: number;
  carrier: string;
  recording_supported: boolean;
}

interface Recording {
  id: string;
  call_id: string;
  provider: string;
  provider_recording_id: string;
  provider_status: string;
  channels: number;
  format: string;
  duration_ms: number;
  size_bytes: number;
  storage_file_id: number;
  storage_status: string;
  import_attempts: number;
  last_error: string;
  incomplete_reason?: string;
  provider_deleted: boolean;
  retention_expires_at: string;
  created_at: string;
  stored_at: string;
  playback_url?: string;
  playback_source?: "storage" | "provider" | "local";
  storage_state_label?: string;
  recorded_locally?: boolean;
  retry_blocked?: boolean;
  playback_urls?: Partial<Record<"mix" | "caller" | "agent" | "original", string>>;
}

const CONNECTED_NUMBER_COLUMNS = "minmax(12rem,1.3fr) 7rem minmax(8rem,0.8fr) minmax(10rem,1fr) minmax(11rem,1fr) minmax(12rem,1fr) minmax(9rem,0.8fr) minmax(11rem,0.9fr)";
const NUMBER_COLUMNS = "10rem 7rem minmax(0,1fr) 9rem 9rem 9rem 9rem 7rem";
const ADDRESS_COLUMNS = "10rem minmax(0,1fr) 8rem 9rem 12rem";
const DETAILS_COLUMNS = "7.5rem minmax(0,1fr)";

function usePanelWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);

  useEffect(() => {
    const element = ref.current;
    if (!element) return;

    const update = () => setWidth(element.getBoundingClientRect().width);
    update();

    if (typeof ResizeObserver === "undefined") {
      window.addEventListener("resize", update);
      return () => window.removeEventListener("resize", update);
    }

    const observer = new ResizeObserver((entries) => {
      setWidth(entries[0]?.contentRect.width ?? element.getBoundingClientRect().width);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  return { ref, width };
}

function normalizeCall(row: RawCall): Call {
  return {
    listenable: row.listenable === true,
    coachable: row.coachable === true,
    id: row.id ?? row.ID ?? "",
    threadId: row.thread_id ?? row.ThreadID ?? "",
    carrierSid: row.carrier_sid ?? row.CarrierSID ?? "",
    toNumber: row.to_number ?? row.ToNumber ?? "",
    fromNumber: row.from_number ?? row.FromNumber ?? "",
    directive: row.directive ?? row.Directive ?? "",
    voice: row.voice ?? row.Voice ?? "",
    status: row.status ?? row.Status ?? "",
    carrierStatus: row.carrier_status ?? row.CarrierStatus ?? row.status ?? row.Status ?? "",
    mediaStatus: row.media_status ?? row.MediaStatus ?? "idle",
    mediaErrorMessage: row.media_error_message ?? row.MediaErrorMessage ?? "",
    mediaConnectedAt: row.media_connected_at ?? row.MediaConnectedAt ?? "",
    mediaDisconnectedAt: row.media_disconnected_at ?? row.MediaDisconnectedAt ?? "",
    mediaCloseCode: row.media_close_code ?? row.MediaCloseCode ?? 0,
    mediaCloseReason: row.media_close_reason ?? row.MediaCloseReason ?? "",
    mediaCloseLeg: row.media_close_leg ?? row.MediaCloseLeg ?? "",
    placedAt: row.placed_at ?? row.PlacedAt ?? "",
    answeredAt: row.answered_at ?? row.AnsweredAt ?? "",
    endedAt: row.ended_at ?? row.EndedAt ?? "",
    terminationReason: row.termination_reason ?? "",
    answeredBy: row.answered_by ?? "",
    projectId: row.project_id ?? row.ProjectID ?? "",
    errorMessage: row.error_message ?? row.ErrorMessage ?? "",
    recordingMode: row.recording_mode ?? row.RecordingMode ?? "off",
    recordingCount: row.recording_count ?? row.RecordingCount ?? 0,
    recordingStatus: row.recording_status ?? row.RecordingStatus ?? "",
    direction: row.direction ?? row.Direction ?? "outbound",
    routingWaiting: Boolean((row as RawCall & {routing_waiting?:boolean}).routing_waiting),
    ringOffers: (row as RawCall & {ring_offers?:RingOffer[]}).ring_offers || [],
    transfer: (row as RawCall & {transfer?:CallTransfer}).transfer ?? undefined,
    forwardedTo: (row as RawCall & {forwarded_to?:CallForward}).forwarded_to ?? undefined,
    handledBy: (row as RawCall & {handled_by?:CallHandler}).handled_by ?? undefined,
    answerable: (row as RawCall & {answerable?:boolean}).answerable,
    peerKind: row.peer_kind ?? row.PeerKind ?? "realtime",
    terminationCause: row.termination_cause ?? row.TerminationCause ?? "",
    terminationCode: row.termination_code ?? row.TerminationCode ?? "",
    terminationInitiator: row.termination_initiator ?? row.TerminationInitiator ?? "",
    browserAudioDiagnostics: row.browser_audio_diagnostics ?? row.BrowserAudioDiagnostics ?? {},
    carrierAudioDiagnostics: row.carrier_audio_diagnostics ?? row.CarrierAudioDiagnostics ?? {},
  };
}

function mediaStatusClass(status: string): string {
  if (status === "connected") return "bg-success/10 text-success border-success/30";
  if (status === "connecting" || status === "degraded") return "bg-warn/10 text-warn border-warn/30";
  if (status === "error") return "bg-error/10 text-error border-error/30";
  return "bg-bg-subtle text-text-muted border-border";
}

function compactId(value: string): string {
  if (!value) return "-";
  if (value.length <= 18) return value;
  return `${value.slice(0, 9)}...${value.slice(-6)}`;
}

function formatBytes(value: number): string {
  if (!value) return "-";
  if (value < 1024 * 1024) return `${Math.round(value / 1024)} KB`;
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
}

function formatDurationMS(value: number): string {
  const seconds = Math.max(0, Math.round((value || 0) / 1000));
  const minutes = Math.floor(seconds / 60);
  return `${minutes}:${String(seconds % 60).padStart(2, "0")}`;
}

// Icons inherit color through currentColor from the surrounding text class, so
// they follow the theme without any color utilities on the SVG itself.
function PhoneIcon({ size = 14 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M22 16.92v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.5 19.5 0 0 1-6-6 19.79 19.79 0 0 1-3.07-8.67A2 2 0 0 1 4.11 2h3a2 2 0 0 1 2 1.72c.127.96.361 1.903.7 2.81a2 2 0 0 1-.45 2.11L8.09 9.91a16 16 0 0 0 6 6l1.27-1.27a2 2 0 0 1 2.11-.45c.907.339 1.85.573 2.81.7A2 2 0 0 1 22 16.92z" />
    </svg>
  );
}

function BackspaceIcon({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M21 4H8l-7 8 7 8h13a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2z" />
      <line x1="18" y1="9" x2="12" y2="15" />
      <line x1="12" y1="9" x2="18" y2="15" />
    </svg>
  );
}

const E164_RE = /^\+[1-9]\d{7,14}$/;

// Accepts pasted numbers in any human formatting and reduces them to E.164
// characters. "00" international prefixes become "+".
function normalizeDialInput(raw: string): string {
  let value = raw.replace(/[^\d+]/g, "");
  if (value.startsWith("00")) value = "+" + value.slice(2);
  value = value[0] === "+" ? "+" + value.slice(1).replace(/\+/g, "") : value.replace(/\+/g, "");
  return value.slice(0, 16);
}

const KEYPAD_ROWS: string[][] = [
  ["1", "2", "3"],
  ["4", "5", "6"],
  ["7", "8", "9"],
  ["+", "0", "back"],
];

function Dialer({ value, from, timeoutSec, fromNumbers, fromLoading, fromError, onChange, onFromChange, onTimeoutChange, onCall, onApplyProfile, onRefreshNumbers, profileBusy, busy, disabled, recent, status }: {
  value: string;
  from: string;
  timeoutSec: number;
  fromNumbers: ConnectedNumber[];
  fromLoading: boolean;
  fromError: string;
  onChange: (next: string) => void;
  onFromChange: (next: string) => void;
  onTimeoutChange: (next: number) => void;
  onCall: () => void;
  onApplyProfile: (profileId: string) => void;
  onRefreshNumbers: () => void;
  profileBusy: boolean;
  busy: boolean;
  disabled: boolean;
  recent: { number: string; label: string }[];
  status: string;
}) {
  const valid = E164_RE.test(value);
  const selectedNumber = fromNumbers.find((number) => number.phone_number === from);
  const outbound = selectedNumber?.outbound;
  const [profileId, setProfileId] = useState("");
  const enabledProfiles = outbound?.profiles.filter((profile) => profile.enabled) ?? [];
  const outboundBlocked = Boolean(outbound?.required && outbound.status !== "ready" && outbound.status !== "auto_configurable");
  useEffect(() => {
    const recommended = outbound?.recommended_profile_id ?? "";
    setProfileId((current) => enabledProfiles.some((profile) => profile.id === current) ? current : recommended);
  }, [from, outbound?.recommended_profile_id, enabledProfiles.map((profile) => profile.id).join(",")]);
  const press = (key: string) => {
    if (key === "back") onChange(value.slice(0, -1));
    else onChange(normalizeDialInput(value + key));
  };
  return (
    <div className="p-4 space-y-4" style={{ maxWidth: "22rem", margin: "0 auto" }}>
      <label className="block">
        <span className="text-xs text-text-dim">Call from</span>
        <select
          value={from}
          disabled={fromLoading || fromNumbers.length === 0 || disabled}
          onChange={(event) => onFromChange(event.target.value)}
          className="mt-1 h-10 w-full rounded border border-border bg-bg px-3 text-sm tabular-nums disabled:opacity-50"
        >
          <option value="">{fromLoading ? "Loading connected numbers…" : "Select a caller ID"}</option>
          {fromNumbers.map((number) => (
            <option key={`${number.provider}-${number.phone_number}`} value={number.phone_number}>
              {number.phone_number}{number.friendly_name ? ` — ${number.friendly_name}` : ""}
            </option>
          ))}
        </select>
        {fromError ? <span className="mt-1 block text-xs text-error">{fromError}</span> : null}
      </label>
      <label className="block">
        <span className="text-xs text-text-dim">Ring destination for</span>
        <select
          value={timeoutSec}
          disabled={disabled}
          onChange={(event) => onTimeoutChange(Number(event.target.value))}
          className="mt-1 h-9 w-full rounded border border-border bg-bg px-3 text-sm disabled:opacity-50"
        >
          {[30, 45, 60, 90, 120].map((seconds) => <option key={seconds} value={seconds}>{seconds} seconds</option>)}
        </select>
      </label>
      {outbound?.required && outbound.status !== "ready" ? (
        <div className={`rounded border p-3 text-xs ${outbound.status === "auto_configurable" ? "border-info/30 bg-info/10" : "border-warn/30 bg-warn/10"}`}>
          <div className="font-medium">Outbound calling setup</div>
          <p className="mt-1 text-text-muted">{outbound.message || "This caller ID needs an outbound calling profile."}</p>
          {outbound.status === "selection_required" ? (
            <div className="mt-2 flex gap-2">
              <select value={profileId} onChange={(event) => setProfileId(event.target.value)} className="h-9 min-w-0 flex-1 rounded border border-border bg-bg px-2 text-xs">
                <option value="">Select a profile</option>
                {enabledProfiles.map((profile) => <option key={profile.id} value={profile.id}>{profile.name || profile.id}</option>)}
              </select>
              <button type="button" disabled={!profileId || profileBusy} onClick={() => onApplyProfile(profileId)} className="h-9 rounded bg-accent px-3 text-bg disabled:opacity-40">
                {profileBusy ? "Applying…" : "Apply"}
              </button>
            </div>
          ) : outbound.status === "setup_required" || outbound.status === "error" ? (
            <button type="button" disabled={profileBusy} onClick={onRefreshNumbers} className="mt-2 h-8 rounded border border-border bg-bg px-3 disabled:opacity-40">Refresh</button>
          ) : null}
        </div>
      ) : null}
      <div>
        <div className="text-xs text-text-dim">New call</div>
        <form onSubmit={(event) => { event.preventDefault(); if (valid && E164_RE.test(from) && !busy && !disabled && !outboundBlocked) onCall(); }}>
          <input
            type="tel"
            value={value}
            autoFocus
            onChange={(event) => onChange(normalizeDialInput(event.target.value))}
            placeholder="+1 415 555 1234"
            aria-label="Number to call"
            className="mt-1 w-full rounded border border-border bg-bg px-3 text-center font-semibold tabular-nums"
            style={{ height: "3rem", fontSize: "1.25rem", letterSpacing: "0.03em" }}
          />
        </form>
        <div className="mt-1 text-xs text-text-muted text-center" style={{ minHeight: "1rem" }}>
          {value && !valid ? "Enter a full international number starting with +" : status}
        </div>
      </div>

      <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(3, minmax(0, 1fr))" }}>
        {KEYPAD_ROWS.flat().map((key) => (
          <button
            key={key}
            type="button"
            onClick={() => press(key)}
            aria-label={key === "back" ? "Delete last digit" : `Dial ${key}`}
            className="flex items-center justify-center rounded border border-border hover:bg-bg-subtle font-medium"
            style={{ height: "2.9rem", fontSize: "1.05rem" }}
          >
            {key === "back" ? <span className="text-text-muted"><BackspaceIcon /></span> : key}
          </button>
        ))}
      </div>

      <button
        type="button"
        disabled={!valid || !E164_RE.test(from) || busy || disabled || outboundBlocked}
        onClick={onCall}
        className="w-full flex items-center justify-center gap-2 rounded bg-accent text-bg text-sm font-medium disabled:opacity-40"
        style={{ height: "2.9rem" }}
      >
        <PhoneIcon size={15} />
        {busy ? "Calling…" : "Call"}
      </button>
      {disabled ? (
        <p className="text-xs text-text-muted text-center">Finish the current call before starting another.</p>
      ) : null}

      {recent.length > 0 ? (
        <div>
          <div className="text-xs text-text-dim">Recent</div>
          <div className="mt-1 space-y-1">
            {recent.map((entry) => (
              <button
                key={entry.number}
                type="button"
                onClick={() => onChange(entry.number)}
                className="w-full flex items-center justify-between gap-2 rounded border border-border/70 px-3 py-2 text-left hover:bg-bg-subtle"
              >
                <span className="text-sm font-medium tabular-nums truncate">{entry.number}</span>
                <span className="text-xs text-text-muted shrink-0">{entry.label}</span>
              </button>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}

// Audio level bar. RMS is compressed with a square root so ordinary speech
// occupies most of the bar instead of hugging the low end.
function LiveLevels({sink}:{sink:{current:((mic:number,speaker:number)=>void)|null}}) {
 const [levels,setLevels]=useState({mic:0,speaker:0});
 useEffect(()=>{sink.current=(mic,speaker)=>setLevels({mic,speaker});return()=>{sink.current=null};},[sink]);
 return <><LevelMeter label="Mic" value={levels.mic}/><LevelMeter label="Speaker" value={levels.speaker}/></>;
}

function LevelMeter({ label, value }: { label: string; value: number }) {
  const percent = Math.min(100, Math.round(Math.sqrt(Math.max(0, value)) * 140));
  return (
    <div className="flex items-center gap-2">
      <div className="text-xs text-text-muted" style={{ width: "3rem" }}>{label}</div>
      <div className="flex-1 rounded bg-border/60 overflow-hidden" style={{ height: "0.375rem" }}>
        <div className="h-full bg-accent" style={{ width: `${percent}%` }} />
      </div>
    </div>
  );
}

function ListenerTransportSettings({transport,fec,stereo,onTransport,onFec,onStereo}:{transport:"inherit"|"websocket"|"webrtc"|"auto";fec:"inherit"|"enabled"|"disabled";stereo:boolean;onTransport:(v:"inherit"|"websocket"|"webrtc"|"auto")=>void;onFec:(v:"inherit"|"enabled"|"disabled")=>void;onStereo:(v:boolean)=>void}) {
 return <div className="rounded border border-border/70 p-3 text-xs mb-2"><div className="font-medium">Listening and private coaching</div><div className="grid gap-2 mt-2" style={{ gridTemplateColumns: "minmax(0, 1fr)" }}>
 <label>Audio transport <select value={transport} onChange={e=>onTransport(e.target.value as typeof transport)} className="max-w-full border border-border bg-bg rounded p-2"><option value="inherit">Same as softphone (default)</option><option value="websocket">WebSocket / PCM</option><option value="webrtc">WebRTC / Opus</option><option value="auto">Automatic (WebRTC, then WebSocket)</option></select></label>
 <label>WebRTC packet recovery <select value={fec} onChange={e=>onFec(e.target.value as typeof fec)} className="border border-border bg-bg rounded p-2"><option value="inherit">Same as softphone (default)</option><option value="enabled">Enabled</option><option value="disabled">Disabled</option></select></label>
 <label className="flex items-center gap-2"><input type="checkbox" checked={stereo} onChange={e=>onStereo(e.target.checked)}/>Caller left, adviser right</label>
 <p className="text-text-muted">Uses the softphone’s devices, volume and microphone processing. Changes apply when you next join listening or coaching. The microphone opens only while you hold to talk.</p>
 </div></div>;
}

function DeviceSelect({ kind, label, devices, value, disabled, onChange }: { kind: MediaDeviceKind; label: string; devices: MediaDeviceInfo[]; value: string; disabled: boolean; onChange: (deviceId: string) => void }) {
  const known = devices.filter((device) => device.kind === kind && device.deviceId);
  const missing = value && !known.some((device) => device.deviceId === value);
  return (
    <select disabled={disabled} value={value} onChange={(event) => onChange(event.target.value)} className="max-w-full border border-border bg-bg rounded p-2">
      <option value="">System default</option>
      {/* Without microphone permission the browser names no device, so absence proves nothing. */}
      {missing ? <option value={value}>{known.length ? `Saved ${label.toLowerCase()} (not connected)` : `Saved ${label.toLowerCase()}`}</option> : null}
      {known.map((device, index) => <option key={device.deviceId} value={device.deviceId}>{device.label || `${label} ${index + 1}`}</option>)}
    </select>
  );
}

function AudioProcessingSettings({
  value,
  disabled,
  onChange,
  onVolume,
}: {
  value: SoftphoneAudioOptions;
  disabled: boolean;
  onChange: (value: SoftphoneAudioOptions) => void;
  /** Volume is the one setting that changes a call in progress. */
  onVolume: (volume: number) => void;
}) {
  const [devices,setDevices] = useState<MediaDeviceInfo[]>([]);
  const [deviceError,setDeviceError] = useState("");
  const refreshDevices = async () => {try {setDevices(await navigator.mediaDevices.enumerateDevices());setDeviceError("");} catch {setDeviceError("Device list unavailable. Check microphone permission.");}};
  useEffect(()=>{void refreshDevices(); navigator.mediaDevices?.addEventListener?.("devicechange",refreshDevices); return ()=>navigator.mediaDevices?.removeEventListener?.("devicechange",refreshDevices);},[]);
  const options: { key: "echoCancellation" | "noiseSuppression" | "autoGainControl" | "speechLeveling" | "highpassFilter"; label: string }[] = [
    { key: "echoCancellation", label: "Echo cancellation" },
    { key: "noiseSuppression", label: "Noise suppression" },
    { key: "autoGainControl", label: "Browser automatic gain" },
    { key: "speechLeveling", label: "Speech leveling" },
    { key: "highpassFilter", label: "Voice high-pass filter" },
  ];
  return (
    <div className="rounded border border-border/70 p-3">
      <div className="text-xs font-medium">Audio devices and processing</div>
      <div className="grid gap-2 mt-2 text-xs" style={{ gridTemplateColumns: "minmax(0, 1fr)" }}>
        <label>Audio transport <select disabled={disabled} value={value.mediaTransport ?? DEFAULT_PANEL_AUDIO_OPTIONS.mediaTransport} onChange={e=>onChange({...value,mediaTransport:e.target.value as SoftphoneAudioOptions["mediaTransport"]})} className="max-w-full border border-border bg-bg rounded p-2"><option value="websocket">WebSocket / PCM</option><option value="webrtc">WebRTC / Opus</option><option value="auto">Automatic (WebRTC / Opus preferred, default)</option></select></label>
        {(value.mediaTransport==="webrtc"||value.mediaTransport==="auto")&&<details><summary className="cursor-pointer">Relay test override for this softphone</summary><p className="my-1 text-xs text-text-muted">Requires project permission. Omit overrides to use your adviser/project policy. Applies to new connections.</p><select aria-label="Session ICE policy" disabled={disabled} value={value.iceTransportPolicy??"inherit"} onChange={e=>onChange({...value,iceTransportPolicy:e.target.value==="inherit"?undefined:e.target.value as "all"|"relay"})} className="border border-border bg-bg p-2"><option value="inherit">Use saved ICE policy</option><option value="all">Direct or relay</option><option value="relay">Force relay</option></select><select aria-label="Session TURN transport" disabled={disabled} value={value.turnTransport??"inherit"} onChange={e=>onChange({...value,turnTransport:e.target.value==="inherit"?undefined:e.target.value as "all"|"udp"|"tcp"|"tls",turnTLSPort:undefined})} className="ml-2 border border-border bg-bg p-2"><option value="inherit">Use saved TURN transport</option>{["all","udp","tcp","tls"].map(v=><option key={v} value={v}>{v.toUpperCase()}</option>)}</select>{value.turnTransport==="tls"&&<input aria-label="Session TURN TLS port" type="number" min={1} max={65535} placeholder="Configured TLS port" value={value.turnTLSPort??""} onChange={e=>onChange({...value,turnTLSPort:e.target.value?Number(e.target.value):undefined})} className="mt-2 w-full border border-border bg-bg p-2"/>}</details>}
        {value.mediaTransport === "webrtc" || value.mediaTransport === "auto" ? <div><label className="flex items-center gap-2"><input type="checkbox" disabled={disabled} checked={value.webrtcFec !== false} onChange={event=>onChange({...value,webrtcFec:event.target.checked})}/>WebRTC packet recovery (FEC)</label><p className="mt-1 text-text-muted">Helps recover short audio losses using extra bandwidth and processing. Applies to the next call or audio reconnect.</p></div> : null}
        <label>Microphone <DeviceSelect kind="audioinput" label="Microphone" devices={devices} disabled={disabled} value={value.inputDeviceId || ""} onChange={inputDeviceId=>onChange({...value,inputDeviceId})}/></label>
        {typeof AudioContext!=="undefined" && "setSinkId" in AudioContext.prototype ? <label>Speaker <DeviceSelect kind="audiooutput" label="Speaker" devices={devices} disabled={disabled} value={value.outputDeviceId || ""} onChange={outputDeviceId=>onChange({...value,outputDeviceId})}/></label> : <span>Speaker output follows your system settings in this browser.</span>}
        <label>Speaker volume <input type="range" min="0" max="1" step="0.05" value={value.outputVolume ?? 1} onChange={e=>onVolume(Number(e.target.value))}/></label>
        <div className="flex flex-wrap gap-2">
        <button type="button" className="min-h-11 rounded border border-border px-3" onClick={()=>void refreshDevices()}>Refresh audio devices</button>
        <button type="button" disabled={disabled} className="min-h-11 rounded border border-border px-3" onClick={()=>void (async()=>{const context=new AudioContext();try {if(value.outputDeviceId && "setSinkId" in context) await (context as AudioContext & {setSinkId(id:string):Promise<void>}).setSinkId(value.outputDeviceId);await context.resume();const oscillator=context.createOscillator(),gain=context.createGain();gain.gain.value=0.05*(value.outputVolume??1);oscillator.frequency.value=440;oscillator.connect(gain).connect(context.destination);oscillator.start();oscillator.stop(context.currentTime+0.5);oscillator.onended=()=>void context.close();}catch{void context.close();setDeviceError("Speaker test failed. Check the selected output device.");}})()}>Test speaker</button>
        </div>
        {deviceError ? <span role="status">{deviceError}</span>:null}
      </div>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-2">
        {options.map((option) => (
          <label key={option.key} className="flex items-center gap-2 text-xs text-text-muted">
            <input
              type="checkbox"
              checked={option.key === "speechLeveling" ? value.speechLeveling !== false && !value.autoGainControl : value[option.key]}
              disabled={disabled || (option.key === "speechLeveling" && value.autoGainControl)}
              onChange={(event) => onChange({ ...value, [option.key]: event.target.checked })}
            />
            {option.label}
          </label>
        ))}
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-2 text-xs">
        <span className="text-text-dim">Echo cancellation preset</span>
        <button type="button" disabled={disabled} onClick={() => onChange({ ...value, echoCancellation: true })} className={`rounded border px-2 py-1 ${value.echoCancellation ? "border-accent text-accent" : "border-border text-text-muted"}`}>Speakers</button>
        <button type="button" disabled={disabled} onClick={() => onChange({ ...value, echoCancellation: false })} className={`rounded border px-2 py-1 ${!value.echoCancellation ? "border-accent text-accent" : "border-border text-text-muted"}`}>Headset</button>
        <label className="ml-2 flex items-center gap-2 text-text-muted">
          Microphone gain
          <select disabled={disabled} value={value.inputGainDB} onChange={(event) => onChange({ ...value, inputGainDB: Number(event.target.value) })} className="rounded border border-border bg-bg px-2 py-1">
            <option value={-9}>-9 dB</option>
            <option value={-6}>-6 dB</option>
            <option value={-3}>-3 dB</option>
            <option value={0}>0 dB (default)</option>
          </select>
        </label>
      </div>
      <label className="mt-2 flex items-center gap-2 text-xs text-text-muted">
        Playback buffer
        <select disabled={disabled} value={value.playbackTargetMs ?? 60} onChange={event => onChange({ ...value, playbackTargetMs: Number(event.target.value) })} className="rounded border border-border bg-bg px-2 py-1">
          {[40, 60, 80, 100, 120, 160].map(ms => <option key={ms} value={ms}>{ms} ms{ms === 60 ? " (default)" : ""}</option>)}
        </select>
      </label>
      <p className="mt-2 text-xs text-text-dim">
        Speakers enable echo cancellation; headsets disable it. The limiter protects against clipping at every gain setting. Smaller playback buffers reduce delay; larger ones tolerate more jitter. Buffering still adapts to interruptions. Volume changes at once; everything else applies to the next call.
      </p>
    </div>
  );
}

function appliedSetting(value: boolean | null): string {
  if (value === null) return "not reported";
  return value ? "on" : "off";
}

function microphoneLevelAssessment(result: MicrophoneTestResult): { label: string; className: string } {
  if (result.activeRmsDbfs === null) return { label: "No speech detected", className: "text-warn" };
  if (result.activeRmsDbfs < -35) return { label: "Very quiet — enable automatic gain or raise the input level", className: "text-error" };
  if (result.limiterReductionDb > 0.5) return { label: "Limiter active — add more microphone headroom", className: "text-warn" };
  return { label: "Input level looks healthy", className: "text-success" };
}

function MicrophoneTest({
  options,
  workletURL,
  disabled,
}: {
  options: SoftphoneAudioOptions;
  workletURL: string;
  disabled: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const [recording, setRecording] = useState(false);
  const [level, setLevel] = useState(0);
  const [elapsedMs, setElapsedMs] = useState(0);
  const [error, setError] = useState("");
  const [settings, setSettings] = useState<MicrophoneAppliedSettings | null>(null);
  const [result, setResult] = useState<MicrophoneTestResult | null>(null);
  const [audioURL, setAudioURL] = useState("");
  const sessionRef = useRef<MicrophoneTestSession | null>(null);
  const urlRef = useRef("");
  const stopTimerRef = useRef<number | null>(null);
  const elapsedTimerRef = useRef<number | null>(null);
  const startedAtRef = useRef(0);

  const clearTimers = useCallback(() => {
    if (stopTimerRef.current !== null) window.clearTimeout(stopTimerRef.current);
    if (elapsedTimerRef.current !== null) window.clearInterval(elapsedTimerRef.current);
    stopTimerRef.current = null;
    elapsedTimerRef.current = null;
  }, []);

  const replaceAudioURL = useCallback((next: string) => {
    if (urlRef.current) URL.revokeObjectURL(urlRef.current);
    urlRef.current = next;
    setAudioURL(next);
  }, []);

  const finish = useCallback(async (session: MicrophoneTestSession) => {
    if (sessionRef.current !== session) return;
    sessionRef.current = null;
    clearTimers();
    setBusy(true);
    setRecording(false);
    try {
      const next = await session.stop();
      setResult(next);
      setSettings(next.settings);
      setElapsedMs(next.durationMs);
      replaceAudioURL(URL.createObjectURL(next.audio));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "Microphone test failed.");
    } finally {
      setLevel(0);
      setBusy(false);
    }
  }, [clearTimers, replaceAudioURL]);

  const start = useCallback(async () => {
    if (disabled || sessionRef.current) return;
    setBusy(true);
    setError("");
    setResult(null);
    setSettings(null);
    setElapsedMs(0);
    replaceAudioURL("");
    const session = new MicrophoneTestSession(setLevel);
    sessionRef.current = session;
    try {
      const applied = await session.start(workletURL, options);
      if (sessionRef.current !== session) {
        await session.cancel();
        return;
      }
      setSettings(applied);
      setRecording(true);
      startedAtRef.current = Date.now();
      elapsedTimerRef.current = window.setInterval(() => setElapsedMs(Date.now() - startedAtRef.current), 100);
      stopTimerRef.current = window.setTimeout(() => void finish(session), 15_000);
    } catch (cause) {
      sessionRef.current = null;
      setError(cause instanceof Error ? cause.message : "Microphone permission was not granted.");
    } finally {
      setBusy(false);
    }
  }, [disabled, finish, options, replaceAudioURL, workletURL]);

  const discard = useCallback(() => {
    setResult(null);
    setSettings(null);
    setElapsedMs(0);
    setError("");
    replaceAudioURL("");
  }, [replaceAudioURL]);

  useEffect(() => {
    if (!disabled || !sessionRef.current) return;
    const session = sessionRef.current;
    sessionRef.current = null;
    clearTimers();
    setRecording(false);
    setBusy(false);
    setLevel(0);
    void session.cancel();
  }, [clearTimers, disabled]);

  useEffect(() => () => {
    clearTimers();
    void sessionRef.current?.cancel();
    sessionRef.current = null;
    if (urlRef.current) URL.revokeObjectURL(urlRef.current);
    urlRef.current = "";
  }, [clearTimers]);

  const assessment = result ? microphoneLevelAssessment(result) : null;
  const processingMismatch = settings ? [
    options.echoCancellation && settings.echoCancellation === false ? "echo cancellation" : "",
    options.noiseSuppression && settings.noiseSuppression === false ? "noise suppression" : "",
    options.autoGainControl && settings.autoGainControl === false ? "automatic gain" : "",
  ].filter(Boolean) : [];
  return (
    <div className="rounded border border-border/70 p-3 space-y-3">
      <div className="flex items-start justify-between gap-3">
        <div>
          <div className="text-xs font-medium">Microphone test</div>
          <p className="mt-1 text-xs text-text-dim">
            Records the exact browser-side call signal for up to 15 seconds. It stays on this device and is never uploaded.
          </p>
        </div>
        {recording ? (
          <button type="button" onClick={() => { const session = sessionRef.current; if (session) void finish(session); }} className="h-8 px-3 rounded bg-error text-bg text-xs font-medium">
            Stop
          </button>
        ) : (
          <button type="button" disabled={disabled || busy} onClick={() => void start()} className="h-8 shrink-0 whitespace-nowrap px-3 rounded border border-border text-xs font-medium hover:bg-bg-subtle disabled:opacity-40">
            {busy ? "Preparing…" : result ? "Record again" : "Test microphone"}
          </button>
        )}
      </div>

      {recording ? (
        <div className="space-y-2">
          <LevelMeter label="Mic" value={level} />
          <div className="text-xs text-error tabular-nums">Recording locally · {(elapsedMs / 1000).toFixed(1)}s / 15.0s</div>
        </div>
      ) : null}

      {settings ? (
        <div className="text-xs text-text-dim">
          <div className="truncate">{settings.deviceLabel}</div>
          <div className="mt-1 tabular-nums">
            Device {settings.sampleRate ? `${Math.round(settings.sampleRate / 1000)} kHz` : "rate unknown"}
            {settings.channelCount ? ` · ${settings.channelCount} channel${settings.channelCount === 1 ? "" : "s"}` : ""}
            {` · echo ${appliedSetting(settings.echoCancellation)}`}
            {` · noise suppression ${appliedSetting(settings.noiseSuppression)}`}
            {` · automatic gain ${appliedSetting(settings.autoGainControl)}`}
          </div>
        </div>
      ) : null}
      {processingMismatch.length > 0 ? (
        <div className="text-xs text-warn">
          The browser did not apply: {processingMismatch.join(", ")}.
        </div>
      ) : null}

      {result && audioURL ? (
        <div className="space-y-2">
          <audio className="w-full" controls preload="metadata" src={audioURL} />
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <span className={assessment?.className}>
              {assessment?.label}
              {result.activeRmsDbfs !== null ? ` · speech ${result.activeRmsDbfs.toFixed(1)} dBFS` : ""}
              {result.peakDbfs !== null ? ` · peak ${result.peakDbfs.toFixed(1)} dBFS` : ""}
              {result.postPeakDbfs !== null ? ` · sent peak ${result.postPeakDbfs.toFixed(1)} dBFS` : ""}
              {result.limiterReductionDb > 0.1 ? ` · limiter ${result.limiterReductionDb.toFixed(1)} dB` : ""}
            </span>
            <button type="button" onClick={discard} className="text-text-muted hover:text-text">Discard</button>
          </div>
        </div>
      ) : null}

      {error ? <div className="text-xs text-error">{error}</div> : null}
    </div>
  );
}

function PersistedAudioDiagnostics({ call }: { call: Call }) {
  const browser = call.browserAudioDiagnostics;
  const carrier = call.carrierAudioDiagnostics;
  if (Object.keys(browser).length === 0 && Object.keys(carrier).length === 0) return null;
  const microphoneWarning = typeof browser.mic_active_rms_dbfs === "number" && browser.mic_active_rms_dbfs < -35;
  const latencyWarning = (carrier.max_queued_ms ?? 0) > 150;
  const dropEvents = [...(browser.drop_events ?? []), ...(carrier.drop_events ?? [])].slice(-5);
  return (
    <div className="rounded border border-border/70 p-3 space-y-2 text-xs">
      <div className="font-medium">Saved audio diagnostics</div>
      {Object.keys(browser).length > 0 ? (
        <div className="text-text-dim tabular-nums">
          Browser: mic {typeof browser.mic_active_rms_dbfs === "number" ? `${browser.mic_active_rms_dbfs.toFixed(1)} dBFS` : "–"}
          {typeof browser.mic_peak_dbfs === "number" ? ` (peak ${browser.mic_peak_dbfs.toFixed(1)})` : ""}
          {typeof browser.mic_post_peak_dbfs === "number" ? ` · sent peak ${browser.mic_post_peak_dbfs.toFixed(1)}` : ""}
          {typeof browser.mic_limiter_reduction_db === "number" ? ` · limiter ${browser.mic_limiter_reduction_db.toFixed(1)} dB` : ""}
          {` · RTT ${browser.rtt_ms ?? "–"} ms`}
          {` · playback buffer ${browser.playback_queue_ms ?? 0}/${browser.playback_target_ms ?? 0} ms`}
          {` · underruns ${browser.playback_underruns ?? 0} (${(browser.playback_underrun_ms ?? 0).toFixed(1)} ms missing)`}
          {` · dropped ${browser.playback_dropped_ms ?? 0} ms`}
          {` · WS pending ${browser.websocket_buffered_bytes ?? 0} B`}
          {` · AGC ${appliedSetting(browser.auto_gain_control ?? null)}`}
        </div>
      ) : null}
      {Object.keys(carrier).length > 0 ? (
        <div className="text-text-dim tabular-nums">
          Carrier: {carrier.provider ?? "–"} {carrier.codec ?? ""}
          {carrier.sample_rate ? `/${Math.round(carrier.sample_rate / 1000)} kHz` : ""}
          {` · ${carrier.pacer_mode ?? "unknown"} pacer`}
          {` · max queue ${carrier.max_queued_ms ?? 0} ms`}
          {` · stale dropped ${carrier.dropped_stale_ms ?? 0} ms`}
          {` · pre-answer mic held ${carrier.pre_answer_microphone_dropped_ms ?? 0} ms`}
          {` · sequence gaps ${carrier.sequence_gaps ?? 0}`}
        </div>
      ) : null}
      {(browser.playback_underrun_events?.length ?? 0) > 0 ? (
        <div className="space-y-1 text-text-dim tabular-nums">
          <div className="font-medium text-text-muted">Recent playback buffer gaps</div>
          {browser.playback_underrun_events!.slice(-5).map(event => (
            <div key={`${event.connection_id ?? ""}:${event.id}`} title={`${event.started_at} → ${event.ended_at ?? event.observed_until ?? "ongoing"}`}>
              {new Date(event.started_at).toLocaleTimeString(undefined, {hour:"2-digit",minute:"2-digit",second:"2-digit",fractionalSecondDigits:3})} → {event.ended_at ? new Date(event.ended_at).toLocaleTimeString(undefined, {hour:"2-digit",minute:"2-digit",second:"2-digit",fractionalSecondDigits:3}) : "ongoing"}
              {` · ${event.duration_ms.toLocaleString(undefined, {maximumFractionDigits:3})} ms missing · ${event.end_reason}${event.complete ? "" : " (incomplete observation)"}`}
            </div>
          ))}
        </div>
      ) : null}
      {[...(browser.playback_events ?? []), ...(browser.capture_queue_events ?? [])].length > 0 ? (
        <div className="space-y-1 text-text-dim tabular-nums">
          <div className="font-medium text-text-muted">Recent buffer observations</div>
          {[...(browser.playback_events ?? []), ...(browser.capture_queue_events ?? [])].sort((a,b)=>Date.parse(a.timestamp)-Date.parse(b.timestamp)).slice(-5).map(event => (
            <div key={`${event.connection_id ?? ""}:${event.id}`} title={event.timestamp}>
              {new Date(event.timestamp).toLocaleTimeString(undefined, {hour:"2-digit",minute:"2-digit",second:"2-digit",fractionalSecondDigits:3})}
              {` · ${event.kind} · ${event.reason} · queue ${event.queue_ms.toFixed(1)} ms`}
              {event.target_ms ? ` · target ${event.target_ms} ms` : ""}
              {event.wait_ms ? ` · wait ${event.wait_ms.toFixed(1)} ms` : ""}
              {event.frame_age_ms !== undefined ? ` · frame age estimate ${event.frame_age_ms.toFixed(1)} ms` : ""}
            </div>
          ))}
        </div>
      ) : null}
      {dropEvents.length > 0 ? (
        <div className="space-y-1 text-text-dim tabular-nums">
          <div className="font-medium text-text-muted">Recent media drops</div>
          {dropEvents.map((event, index) => (
            <div key={`${event.timestamp ?? "drop"}-${index}`}>
              {event.timestamp ? new Date(event.timestamp).toLocaleTimeString() : "–"}
              {` · ${event.direction ?? "unknown"} · ${event.duration_ms ?? 0} ms · ${event.reason ?? "unknown"}`}
              {typeof event.queue_before_ms === "number" ? ` · queue ${event.queue_before_ms}→${event.queue_after_ms ?? 0} ms` : ""}
            </div>
          ))}
        </div>
      ) : null}
      {microphoneWarning ? <div className="text-error">The saved microphone level was very quiet.</div> : null}
      {latencyWarning ? <div className="text-warn">The carrier microphone queue exceeded the live-call target.</div> : null}
    </div>
  );
}

const CALL_SOUNDS_KEY="apteva.telephony.softphone.sounds.v1";
type NativeRingtoneStage="ringtone_attempted"|"ringtone_started"|"ringtone_failed"|"ringtone_stopped"|"ringtone_suppressed";
function useInboundRingtone(active:boolean,reportAttempt:()=>((stage:NativeRingtoneStage,code?:string)=>void)){
 const [enabled,setEnabled]=useState(()=>{try{return localStorage.getItem(CALL_SOUNDS_KEY)==="on"}catch{return false}});
 // Browsers keep sound off until the page is clicked, also after a reload.
 const [blocked,setBlocked]=useState(false);
 const contextRef=useRef<AudioContext|null>(null);const reportRef=useRef(reportAttempt);reportRef.current=reportAttempt;
 const choose=useCallback((on:boolean)=>{setEnabled(on);try{localStorage.setItem(CALL_SOUNDS_KEY,on?"on":"off")}catch{/* The choice lasts for this page only. */}},[]);
 useLayoutEffect(()=>{
  if(!enabled)return;
  let context:AudioContext;
  try{const Context=window.AudioContext??(window as typeof window & {webkitAudioContext?:typeof AudioContext}).webkitAudioContext;if(!Context)throw Error("audio_context_unavailable");context=new Context();}
  catch{reportRef.current()("ringtone_failed","audio_context_unavailable");setEnabled(false);return;}
  contextRef.current=context;
  const sync=()=>setBlocked(context.state!=="running"),wake=()=>{if(context.state!=="running")void context.resume().catch(()=>{})};
  context.addEventListener("statechange",sync);document.addEventListener("pointerdown",wake,true);document.addEventListener("keydown",wake,true);
  sync();wake();
  return()=>{context.removeEventListener("statechange",sync);document.removeEventListener("pointerdown",wake,true);document.removeEventListener("keydown",wake,true);contextRef.current=null;void context.close();};
 },[enabled]);
 useEffect(()=>{
  if(!active)return;
  if(!enabled||!contextRef.current){reportRef.current()("ringtone_suppressed","sounds_disabled");return;}
  const context=contextRef.current,nodes=new Set<OscillatorNode>();let lastReport:((stage:NativeRingtoneStage,code?:string)=>void)|undefined;
  const ring=()=>{
   const report=reportRef.current();lastReport=report;report("ringtone_attempted");
   try{
    if(context.state!=="running"){void context.resume().catch(()=>{});report("ringtone_failed","audio_context_suspended");return;}
    const start=context.currentTime;
    for(const offset of [0,0.32]){
     const oscillator=context.createOscillator(),gain=context.createGain();nodes.add(oscillator);oscillator.type="sine";oscillator.frequency.value=440;
     gain.gain.setValueAtTime(0,start+offset);gain.gain.linearRampToValueAtTime(0.07,start+offset+0.02);gain.gain.setValueAtTime(0.07,start+offset+0.18);gain.gain.linearRampToValueAtTime(0,start+offset+0.25);oscillator.connect(gain).connect(context.destination);
     oscillator.onended=()=>{nodes.delete(oscillator);oscillator.disconnect();gain.disconnect();if(offset===0&&context.state==="running"&&context.currentTime>=start+0.25)report("ringtone_started","webaudio_render_progress");};
     oscillator.start(start+offset);oscillator.stop(start+offset+0.26);
    }
   }catch{report("ringtone_failed","audio_schedule_failed");}
  };
  ring();const timer=window.setInterval(ring,1800);return()=>{window.clearInterval(timer);for(const node of nodes){try{node.stop()}catch{}}lastReport?.("ringtone_stopped");};
 },[active,enabled]);
 return {ringtoneEnabled:enabled,ringtoneBlocked:enabled&&blocked,enableRingtone:()=>choose(true),disableRingtone:()=>choose(false)};
}

const listOptions = (filters: CallFilters) => ({
  limit: Infinity,
  liveOnly: filters.outcome === "live",
  matches: (call: Call) => matchesFilters(call, filters),
});

function CallsView({ projectId, installId, view, openView }: NativePanelProps & {view:PanelView; openView:(view:PanelView)=>void}) {
  const visible = view === "calls";
  const layout = usePanelWidth();
  const { confirm, confirmDialog } = useConfirm();
  // The live window drives ringing and the active call. `calls` is the list on
  // screen: the pages loaded for the current search, kept up to date.
  const [liveCalls, setLiveCalls] = useState<Call[]>([]);
  const [calls, setCalls] = useState<Call[]>([]);
  const [filters, setFilters] = useState<CallFilters>(NO_FILTERS);
  const appliedFilters = useRef<CallFilters>(NO_FILTERS);
  const historyRequest = useRef<AbortController | null>(null);
  const cursor = useRef("");
  const pages = useRef(1);
  const [searching, setSearching] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const latestLive = useRef<Call[]>([]);
  const liveRevision = useRef(0);
  const [callsLoaded, setCallsLoaded] = useState(false);
  const [callsError, setCallsError] = useState<{ text: string; detail?: string } | null>(null);
  const [selectedId, setSelectedId] = useState("");
  const selectedPane = useRef<HTMLElement | null>(null);
  const [status, setStatus] = useState("");
  const [historyError, setHistoryError] = useState("");
  const [loading, setLoading] = useState(false);
  const [ending, setEnding] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const [queueOpen, setQueueOpen] = useState(false);
  const [recordingSettings, setRecordingSettings] = useState<RecordingSettings | null>(null);
  const [recordingRows, setRecordings] = useState<Recording[]>([]);
  const recordings = useMemo(() => recordingRows.filter(r => r.call_id === selectedId), [recordingRows, selectedId]);
  const selection = useRef({id:selectedId});
  useLayoutEffect(() => {
    selection.current = {id:selectedId};
    return () => { selection.current = {id:""}; };
  }, [selectedId]);
  const [recordingBusy, setRecordingBusy] = useState("");

  // ─── softphone ───────────────────────────────────────────────────
  const [dialNumber, setDialNumber] = useState("");
  const [fromNumber, setFromNumber] = useState("");
  const [dialTimeoutSec, setDialTimeoutSec] = useState(60);
  const [fromNumbers, setFromNumbers] = useState<ConnectedNumber[]>([]);
  const [fromLoading, setFromLoading] = useState(false);
  const [fromError, setFromError] = useState("");
  const [profileBusy, setProfileBusy] = useState(false);
  const [dialerOpen, setDialerOpen] = useState(false);
  const levelsSink = useRef<((mic:number,speaker:number)=>void)|null>(null);
  const [audioOptions, setAudioOptions] = useState<SoftphoneAudioOptions>(loadAudioOptions);
  const [diagnostics, setDiagnostics] = useState<SoftphoneDiagnostics | null>(null);
  const { client: telephony, phone, state: phoneState } = usePanelSoftphone(projectId, installId, {
    allowScheduledNetworkCheck: () => visible,
    audio: audioOptions,
    onLevels: (mic, speaker) => levelsSink.current?.(mic, speaker),
    onDiagnostics: setDiagnostics,
    onNotice: setStatus,
  });
  const [listenerTransport,setListenerTransport]=useState<"inherit"|"websocket"|"webrtc"|"auto">(()=>{try{const saved=localStorage.getItem("apteva.telephony.listener.transport.v1");return saved==="websocket"||saved==="webrtc"||saved==="auto"?saved:"inherit";}catch{return "inherit";}});
  const [listenerFec,setListenerFec]=useState<"inherit"|"enabled"|"disabled">(()=>{try{const saved=localStorage.getItem("apteva.telephony.listener.fec.v1");return saved==="enabled"||saved==="disabled"?saved:"inherit";}catch{return "inherit";}});
  const [listenerStereo,setListenerStereo]=useState(()=>{try{return localStorage.getItem("apteva.telephony.listener.stereo.v1")==="true";}catch{return false;}});
  const [callListener, setCallListener] = useState<HeadlessCallListener>();
  const [listenerState, setListenerState] = useState<ListenerSnapshot>({ state: "idle" });
  useEffect(() => {
    const listener = telephony.createCallListener();
    setCallListener(listener);
    setListenerState(listener.getSnapshot());
    const unsubscribe = listener.subscribe(setListenerState);
    return () => { unsubscribe(); void listener.dispose(); };
  }, [telephony]);
  useEffect(()=>{
    callListener?.setAudioOptions({...audioOptions,stereo:listenerStereo,...(listenerTransport==="inherit"?{}:{mediaTransport:listenerTransport}),...(listenerFec==="inherit"?{}:{webrtcFec:listenerFec==="enabled"})});
    try{localStorage.setItem("apteva.telephony.listener.transport.v1",listenerTransport);localStorage.setItem("apteva.telephony.listener.fec.v1",listenerFec);localStorage.setItem("apteva.telephony.listener.stereo.v1",String(listenerStereo));}catch{/* Preferences are optional. */}
  },[callListener,audioOptions,listenerTransport,listenerFec,listenerStereo]);
  useEffect(() => { if (!visible) callListener?.stopTalking(); },[visible,callListener]);
  useEffect(() => { callListener?.stopTalking(); },[selectedId,callListener]);
  const softphoneCallId = phoneState.callId ?? "";
  const softphoneState = phoneState.audioState;
  const softphoneDetail = phoneState.detail ?? "";
  const softphoneBusy = phoneState.busy;
  const muted = phoneState.muted;
  const hasAudio = ["connecting", "reconnecting", "live"].includes(softphoneState);
  const callsRequest = useRef<AbortController | null>(null);
  const recordingsRequest = useRef<AbortController | null>(null);
  const recordingsCall = useRef("");
  const [keypadOpen, setKeypadOpen] = useState(false);
  const [transferOpen, setTransferOpen] = useState(false);
  const [transferTargets, setTransferTargets] = useState<TransferTarget[] | null>(null);
  const [transferTarget, setTransferTarget] = useState("");
  const [transferNote, setTransferNote] = useState("");
  const [transferPending, setTransferPending] = useState(false);
  const ringingTransfer = phoneState.transfer;
  const [answerDestinations,setAnswerDestinations] = useState<Record<string,string>>({});
  useEffect(() => { if (!softphoneCallId) setDiagnostics(null); }, [softphoneCallId]);
  useEffect(() => { persistAudioOptions(audioOptions); }, [audioOptions]);
  useEffect(() => {
    if (!softphoneCallId) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [softphoneCallId]);

  const withProject = useCallback((path: string) => {
    if (!projectId) return `${API}${path}`;
    const sep = path.includes("?") ? "&" : "?";
    return `${API}${path}${sep}project_id=${encodeURIComponent(projectId)}`;
  }, [projectId]);

 const selfAutoAnswerRequest=useCallback((body:import("../frontend/src/auto-answer").AutoAnswerPolicyRequest)=>telephony.autoAnswerPolicy(body),[telephony]);
 const projectAutoAnswerRequest=useCallback((body:import("../frontend/src/auto-answer").AutoAnswerPolicyRequest)=>postJSON<import("../frontend/src/auto-answer").AutoAnswerPolicyView>(withProject("/softphone/auto-answer-policy"),{...body}),[withProject]);
 const projectNetworkRequest=useCallback((body:Record<string,unknown>)=>postJSON<NetworkPolicyView>(withProject("/numbers/network-policy"),body),[withProject]);
 const projectTURNRequest=useCallback((body:Record<string,unknown>)=>postJSON<TURNPolicyView>(withProject("/numbers/turn-policy"),body),[withProject]);
 const selfTURNRequest=useCallback((body:Record<string,unknown>)=>postJSON<TURNPolicyView>(withProject("/softphone/turn-policy"),body),[withProject]);
 const selfNetworkRequest=useCallback((body:Record<string,unknown>)=>postJSON<NetworkPolicyView>(withProject("/softphone/network-policy"),body).then(view=>{phone?.applyNetworkPolicy(view.configured===false?undefined:view.effective);return view}),[withProject,phone]);

  const chooseFromNumber = useCallback((value: string) => {
    setFromNumber(value);
    if (value) localStorage.setItem(`apteva.telephony.softphone.from.v1:${projectId}`, value);
  }, [projectId]);

  const loadOutboundNumbers = useCallback(async (fresh = false) => {
    setFromLoading(true);
    setFromError("");
    try {
      const data = await postJSON<ConnectedNumbersResponse>(withProject("/numbers/connected"), { fresh });
      const seen = new Set<string>();
      const available = (data.numbers ?? []).filter((number) => {
        if (number.outbound_enabled === false || !E164_RE.test(number.phone_number) || number.carrier_status === "not_found" || seen.has(number.phone_number)) return false;
        if ((number.capabilities?.length ?? 0) > 0 && !number.capabilities?.includes("voice")) return false;
        seen.add(number.phone_number);
        return true;
      });
      setFromNumbers(available);
      const saved = localStorage.getItem(`apteva.telephony.softphone.from.v1:${projectId}`) || "";
      setFromNumber((current) => {
        if (available.some((number) => number.phone_number === current)) return current;
        if (available.some((number) => number.phone_number === saved)) return saved;
        return available.length === 1 ? available[0].phone_number : "";
      });
      if (available.length === 0) setFromError(data.inventory_status === "unavailable" ? "Carrier inventory unavailable." : "No enabled voice-capable caller IDs.");
      else if (data.warnings?.length) setFromError(data.warnings.map(w => `${w.provider}: ${w.message}`).join("; "));
    } catch (error) {
      setFromNumbers([]);
      setFromNumber("");
      setFromError((error as Error).message || "Could not load connected numbers");
    } finally {
      setFromLoading(false);
    }
  }, [projectId, withProject]);

  const configureOutboundProfile = useCallback(async (profileId: string) => {
    if (!fromNumber || !profileId) return;
    setProfileBusy(true);
    setStatus("");
    try {
      await postJSON(withProject("/numbers/outbound-profile"), {
        phone_number: fromNumber,
        profile_id: profileId,
      });
      await loadOutboundNumbers();
      setStatus("Outbound calling profile applied");
    } catch (error) {
      setStatus((error as Error).message || "Could not apply outbound calling profile");
    } finally {
      setProfileBusy(false);
    }
  }, [fromNumber, loadOutboundNumbers, withProject]);

  useEffect(() => {
    if (dialerOpen) void loadOutboundNumbers();
  }, [dialerOpen, loadOutboundNumbers]);

  const receiveCalls = useCallback((raw: TelephonyCall[]) => {
    const list = raw.map(call => normalizeCall(call as RawCall));
    liveRevision.current++;
    latestLive.current = list;
    setLiveCalls(list);
    // Keep completed calls as they age out of the ten-minute live window.
    setCalls(previous => panelCalls(list, previous, listOptions(appliedFilters.current)));
    setCallsLoaded(true);
    setCallsError(null);

    setLoading(false);
  }, []);

  // "search" starts the list again, "more" adds the next page and "refresh"
  // renews the first page without dropping pages loaded since.
  const loadHistory = useCallback(async (mode: "search" | "more" | "refresh") => {
    if (mode !== "search" && historyRequest.current) return;
    historyRequest.current?.abort();
    const request = new AbortController(); historyRequest.current = request;
    const wanted = appliedFilters.current;
    const keep = mode === "more" || (mode === "refresh" && pages.current > 1);
    setLoadingMore(mode === "more");
    setSearching(mode === "search");
    let refusal = "";
    try {
      const response = await fetch(withProject(callPagePath(wanted, mode === "more" ? cursor.current : "")), {
        credentials: "same-origin", signal: AbortSignal.any([request.signal, AbortSignal.timeout(10000)]),
      });
      if (response.status === 400) refusal = (await response.text()).trim().slice(0, 200);
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const data = await response.json() as { calls?: RawCall[]; next_cursor?: string };
      if (!Array.isArray(data.calls)) throw new Error("invalid response");
      if (request.signal.aborted) return;
      let rows = data.calls.map(normalizeCall);
      // A server without search returns its latest calls whatever was asked.
      if (data.next_cursor === undefined) rows = rows.filter(call => matchesFilters(call, wanted));
      if (mode === "more" || !keep) {
        cursor.current = data.next_cursor ?? "";
        setHasMore(Boolean(cursor.current));
        pages.current = mode === "more" ? pages.current + 1 : 1;
      }
      setCalls(previous => {
        const fresh = new Set(rows.map(call => call.id));
        return panelCalls(latestLive.current, keep ? [...previous.filter(call => !fresh.has(call.id)), ...rows] : rows, listOptions(wanted));
      });
      setHistoryError("");
    } catch {
      if (request.signal.aborted) return;
      if (mode === "search") { setCalls(panelCalls(latestLive.current, [], listOptions(wanted))); cursor.current = ""; setHasMore(false); }
      setHistoryError(mode === "more" ? "More calls could not be loaded. Try again." : refusal ? `This search was refused: ${refusal}.`
        : isFiltered(wanted) ? "The search did not finish. Try again, or search for something more precise." : "Recent history unavailable. Refresh to retry.");
    } finally {
      if (historyRequest.current === request) {
        historyRequest.current = null;
        setLoadingMore(false);
        setSearching(false);
      }
    }
  }, [withProject]);

  const loadCalls = useCallback(async () => {
    if (callsRequest.current) return;
    const request = new AbortController(); callsRequest.current = request;
    setLoading(true);
    try {
      const revision = liveRevision.current;
      const signal = AbortSignal.any([request.signal, AbortSignal.timeout(10000)]);
      const history = loadHistory("refresh");
      const live = await telephony.listLiveCalls(signal);
      if (!request.signal.aborted && revision === liveRevision.current) receiveCalls(live);
      await history;
    } catch (e) {
      if (!request.signal.aborted) setCallsError({ text: "The call list could not be loaded. Refresh to retry.", detail: (e as Error).message });
    } finally {
      if (callsRequest.current === request) callsRequest.current = null;
      setLoading(false);
    }
  }, [telephony, receiveCalls, loadHistory]);

  useEffect(() => {
    if (filters === appliedFilters.current) return;
    const typing = filters.q !== appliedFilters.current.q && filters.q !== "";
    const timer = window.setTimeout(() => { appliedFilters.current = filters; void loadHistory("search"); }, typing ? 300 : 0);
    return () => window.clearTimeout(timer);
  }, [filters, loadHistory]);
  // A tab left open collects every call that ends. Start again from the first
  // page once that far exceeds a page, unless older pages were asked for.
  const overgrown = calls.length > 400;
  useEffect(() => { if (overgrown && pages.current === 1) void loadHistory("search"); }, [overgrown, loadHistory]);

  const loadRecordingSettings = useCallback(async () => {
    try {
      const res = await fetch(withProject("/recording-settings"), { credentials: "same-origin" });
      if (!res.ok) throw new Error(await res.text());
      setRecordingSettings(await res.json() as RecordingSettings);
    } catch (e) {
      setStatus((e as Error).message || "Could not load recording settings");
    }
  }, [withProject]);

  const loadRecordings = useCallback(async (callId: string) => {
    if (callId && selection.current.id !== callId) return;
    if(recordingsRequest.current && !recordingsRequest.current.signal.aborted && recordingsCall.current===callId)return;
    recordingsRequest.current?.abort(); recordingsCall.current=callId;
    const request = new AbortController(); recordingsRequest.current = request;
    if (!callId) {
      setRecordings([]);
      return;
    }
    try {
      const path = `/recordings/?call_id=${encodeURIComponent(callId)}`;
      const res = await fetch(withProject(path), { credentials: "same-origin", signal:request.signal });
      if (!res.ok) throw new Error(await res.text());
      const data = await res.json() as { recordings?: Recording[] };
      if (!request.signal.aborted && selection.current.id === callId) setRecordings(data.recordings ?? []);
    } catch (e) {
      if (request.signal.aborted) return;
      setRecordings([]);
      setStatus((e as Error).message || "Could not load recordings");
    } finally {if(recordingsRequest.current===request)recordingsRequest.current=null;}
  }, [withProject]);

  useEffect(() => {
    void loadHistory("search");
    void loadRecordingSettings();
    return () => {
      callsRequest.current?.abort(); callsRequest.current = null;
      historyRequest.current?.abort(); historyRequest.current = null;
      recordingsRequest.current?.abort();
    };
  }, [loadHistory, loadRecordingSettings]);

  const clockInterval = !visible || !calls.length ? 0
    : liveCalls.some(call => !TERMINAL_STATUSES.has(call.status)) ? 1000 : 60000;
  useEffect(() => {
    if (!clockInterval) return;
    let timer: number | undefined;
    const sync = () => {
      window.clearInterval(timer);
      if (!document.hidden) {
        setNow(Date.now());
        timer = window.setInterval(() => setNow(Date.now()), clockInterval);
      }
    };
    sync();
    document.addEventListener("visibilitychange", sync);
    return () => {
      document.removeEventListener("visibilitychange", sync);
      window.clearInterval(timer);
    };
  }, [clockInterval]);

  useEffect(() => {
    const watcher = telephony.watchCalls(receiveCalls, {
      view: "live",
      onFailure: sample => {
        setLoading(false);
        if(sample.operation==="callback"){setStatus("Call UI callback failed; server read succeeded.");return;}
        if (sample.status === 401 || sample.status === 403) {
          callsRequest.current?.abort();
          historyRequest.current?.abort();
          latestLive.current = [];
          setLiveCalls([]);
          setCalls([]);
          setCallsLoaded(false);
          setSelectedId("");
        }
        setCallsError({
          text: sample.status === 401 ? "Your session has ended. Sign in again to see calls."
            : sample.status === 403 ? "You do not have access to this project's calls."
            : sample.category === "http" ? "The call list is not updating: the server had a problem. Trying again."
            : "The call list is not updating: the server cannot be reached. Trying again.",
          detail: `${sample.category === "http" ? `HTTP ${sample.status}` : sample.category.replaceAll("_", " ")} · ${Math.round(sample.fetchMs)} ms · ${sample.trigger} · ${(sample.error as Error).message || "request failed"}`,
        });
      },
    });
    return () => watcher.close();
  }, [telephony, receiveCalls]);

  // A finished call stays open when a search no longer lists it.
  const lastSelected = useRef<Call | null>(null);
  const selected = useMemo(() => {
    const found = liveCalls.find((call) => call.id === selectedId) ?? calls.find((call) => call.id === selectedId);
    if (found) lastSelected.current = found;
    const kept = lastSelected.current;
    return found ?? (kept?.id === selectedId && TERMINAL_STATUSES.has(kept.status) ? kept : null);
  }, [liveCalls, calls, selectedId]);

  useEffect(() => { selectedPane.current?.scrollTo({ top: 0 }); }, [selected?.id]);

  const [detailCall,setDetailCall]=useState<Call|null>(null);
  useEffect(()=>{
    setDetailCall(null); if(!selected?.id)return;
    const controller=new AbortController();
    void fetch(withProject(`/calls?call_id=${encodeURIComponent(selected.id)}`),{credentials:"same-origin",signal:controller.signal}).then(r=>{if(!r.ok)throw new Error("Details unavailable");return r.json();}).then(data=>{if(!controller.signal.aborted && data.calls?.[0])setDetailCall(normalizeCall(data.calls[0]));}).catch(()=>{});
    return()=>controller.abort();
  },[selected?.id,selected?.status,withProject]);
  useEffect(() => { void loadRecordings(selected?.id ?? ""); }, [selected?.id, loadRecordings]);

  useEffect(() => {
    if (!visible || !selected?.id || !needsRecordingRefresh(selected, recordings)) return;
    const timer = window.setInterval(() => { if (!document.hidden) void loadRecordings(selected.id); }, 5000);
    return () => window.clearInterval(timer);
  }, [visible, selected?.id, selected?.recordingMode, selected?.status, selected?.answeredAt, recordings, loadRecordings]);

  const activeCount = useMemo(
    () => liveCalls.filter((call) => LIVE_STATUSES.has(call.status)).length,
    [liveCalls],
  );

  const knownCalls = useMemo(() => {
    const live = new Set(liveCalls.map((call) => call.id));
    return [...liveCalls, ...calls.filter((call) => !live.has(call.id))];
  }, [liveCalls, calls]);

  // Inbound softphone calls waiting for a person to pick up.
  const [dismissedOffers, setDismissedOffers] = useState<ReadonlySet<string>>(new Set());
  const ringing = useMemo(
    () => liveCalls.filter(call => call.id !== softphoneCallId && !(call.transfer && call.ringOffers.length && call.ringOffers.every(offer => dismissedOffers.has(offer.id))) && isIncomingBrowserCall({
      direction: call.direction, status: call.status, peer_kind: call.peerKind,
      routing_waiting: call.routingWaiting, ring_offers: call.ringOffers,
      transfer: call.transfer, answerable: call.transfer ? call.answerable : undefined,
    })),
    [liveCalls, softphoneCallId, dismissedOffers],
  );
  const incomingEvidence=useRef<Array<{call_id:string;offer_id:string}>>([]);
  incomingEvidence.current=ringing.flatMap(call=>call.ringOffers.filter(o=>o.kind==="browser").map(o=>({call_id:call.id,offer_id:o.id})));
  const reportedDelivery=useRef(new Set<string>());
  const reportDelivery=useCallback((offer:{call_id:string;offer_id:string},stage:import("../frontend/src/telemetry").OfferBrowserStage,code?:string)=>{
    const key=`${offer.offer_id}:${stage}`;if(reportedDelivery.current.has(key))return;reportedDelivery.current.add(key);
    void telephony.reportOfferEvent({...offer,stage,code,visibility:document.visibilityState==="hidden"?"hidden":"visible",focused:document.hasFocus()}).catch(()=>{});
  },[telephony]);
  const ringtoneReport=useCallback(()=>{const offers=[...incomingEvidence.current];return(stage:NativeRingtoneStage,code?:string)=>{for(const offer of offers)reportDelivery(offer,stage,code)}},[reportDelivery]);
  const { ringtoneEnabled, ringtoneBlocked, enableRingtone, disableRingtone } = useInboundRingtone(ringing.length>0,ringtoneReport);
  useEffect(()=>{
    const active=new Set(incomingEvidence.current.map(o=>o.offer_id));for(const key of reportedDelivery.current)if(!active.has(key.slice(0,key.lastIndexOf(":"))))reportedDelivery.current.delete(key);
    const observe=()=>{
      if(document.visibilityState!=="visible")return;
      for(const offer of incomingEvidence.current){const element=document.getElementById(`telephony-call-offer-${offer.call_id}`);if(!element)continue;const r=element.getBoundingClientRect();if(r.width>0&&r.height>0&&r.top<window.innerHeight&&r.bottom>0)reportDelivery(offer,"ui_displayed");}
    };
    const frame=requestAnimationFrame(observe);document.addEventListener("visibilitychange",observe);window.addEventListener("scroll",observe,true);
    return()=>{cancelAnimationFrame(frame);document.removeEventListener("visibilitychange",observe);window.removeEventListener("scroll",observe,true)};
  },[ringing,reportDelivery]);

  // Redial shortcuts: the most recent distinct outbound destinations.
  const recentNumbers = useMemo(() => {
    const seen = new Set<string>();
    const out: { number: string; label: string }[] = [];
    for (const call of knownCalls) {
      if (call.direction !== "outbound" || !call.toNumber || seen.has(call.toNumber)) continue;
      seen.add(call.toNumber);
      out.push({ number: call.toNumber, label: relative(call.placedAt, now) || "" });
      if (out.length === 4) break;
    }
    return out;
  }, [knownCalls, now]);

  const endedCount = calls.filter((call) => TERMINAL_STATUSES.has(call.status)).length;

  // The same controller consumes authoritative call state in both hosts.
  useEffect(() => { phone?.observeCalls(knownCalls.map(call=>({...call,peer_kind:call.peerKind,from_number:call.fromNumber,to_number:call.toNumber,ring_offers:call.ringOffers,routing_waiting:call.routingWaiting,answerable:call.transfer?call.answerable:undefined})) as TelephonyCall[]); }, [knownCalls, phone]);

  const hangup = async (call: Pick<Call, "id" | "status">) => {
    if (!call || (!LIVE_STATUSES.has(call.status) && call.status !== "pending")) return;
    setEnding(call.id);
    try {
      if (phone?.getSnapshot().callId === call.id) { await phone.hangup(); setStatus("call ended"); }
      else {
        const result = await telephony.hangup(call.id);
        setStatus(result?.offer_declined ? "call declined" : result?.ignored ? (result.reason === "no_active_offer" ? "call is still ringing" : "call is being picked up") : "call ended");
      }
      await loadCalls();
    } catch (e) { setStatus((e as Error).message || "Hangup failed"); }
    finally { setEnding(""); }
  };

  // A ringing transfer is a connected call: declining must never hang it up.
  // It also stops ringing here when it is no longer offered (404), and for an
  // operator, whom the server cannot tell from the others it rings (403).
  const declineTransfer = async (call: Call) => {
    setEnding(call.id);
    phone?.cancelAutoAnswer(call.id);
    try {
      await Promise.all(call.ringOffers.filter((offer) => offer.kind === "browser").map((offer) => telephony.declineOffer(call.id, offer.id).catch((error) => {
        if (![403, 404].includes((error as { status?: number }).status ?? 0)) throw error;
      })));
      setDismissedOffers((previous) => new Set([...previous, ...call.ringOffers.map((offer) => offer.id)]));
      setStatus("transfer declined");
      await loadCalls();
    } catch { setStatus("The transfer could not be declined. Try again."); }
    finally { setEnding(""); }
  };

  // Your own call ends in one click. Someone else's asks first.
  const hangupSelected = async (call: Call) => {
    if (phone?.getSnapshot().callId !== call.id) {
      const who = handlerName(call), other = (call.direction === "inbound" ? call.fromNumber : call.toNumber) || "the other party";
      if (!await confirm({
        title: "Hang up this call?",
        message: `This is not your call. ${who ? `${who} is on it with ${other}` : `It is with ${other}`}, and hanging up ends it for everyone.`,
        action: "Hang up",
      })) return;
    }
    await hangup(call);
  };

  // These handlers contain presentation updates only; recovery and audio are
  // owned by HeadlessSoftphone, also loaded by external apps through the SDK.
  const placeSoftphoneCall = async () => {
    if (!phone) return;
    setStatus("");
    try {
      const id = await phone.dial({ to: dialNumber, from: fromNumber, timeout_sec: dialTimeoutSec });
      setSelectedId(id);
      setDialNumber("");
      setDialerOpen(false);
      setStatus(`calling ${dialNumber.trim()}`);
    } catch (e) {
      const err = e as Error & { code?: string; reason?: string };
      setStatus(err.code === "phone_busy" ? `line busy: ${err.reason === "incoming_call" ? "an incoming call is being picked up" : "already on a call"}` : err.message || "Call failed");
    }
    finally { void loadCalls(); }
  };
  const answerSoftphoneCall = async (call: Call) => {
    if (!phone) return;
    setStatus("");

    try {
      await phone.answer(call.id, {
        destination_id: answerDestinations[call.id] || call.ringOffers.find(o => o.kind === "browser")?.destination_id,
        rejoin: call.status !== "pending" && !call.transfer,
      });
      setSelectedId(call.id);
      setStatus(`connected to ${call.fromNumber || call.id}`);
    } catch (e) { setStatus((e as Error).message || "Answer failed"); }
    finally { void loadCalls(); }
  };
  const reconnectAudio = async () => {
    try { await phone?.reconnect(audioOptions); }
    catch (e) { setStatus((e as Error).message || "Reconnect failed"); }
  };
  const setVolume = (outputVolume: number) => {
    setAudioOptions((options) => ({ ...options, outputVolume }));
    phone?.setOutputVolume(outputVolume);
    callListener?.setOutputVolume(outputVolume);
  };
  const toggleMute = () => { phone?.setMuted(!muted); };
  const toggleTransfer = async () => {
    if (transferOpen) { setTransferOpen(false); return; }
    setTransferOpen(true);
    setTransferTargets(null);
    try {
      const targets = await telephony.transferTargets();
      setTransferTargets(targets);
      setTransferTarget(current => targets.some(t => t.id === current) ? current : targets[0]?.id ?? "");
    } catch (e) {
      setTransferTargets([]);
      setStatus((e as Error).message || "Transfer targets unavailable");
    }
  };
  const startTransfer = async () => {
    if (!phone || !transferTarget) return;
    setTransferPending(true);
    try {
      await phone.transfer(transferTarget, { note: transferNote.trim() || undefined });
      setTransferOpen(false);
      setTransferNote("");
      setStatus("");
    } catch (e) { setStatus((e as Error).message || "Transfer failed"); }
    finally { setTransferPending(false); void loadCalls(); }
  };
  const cancelTransfer = async () => {
    if (!phone) return;
    setTransferPending(true);
    try { await phone.cancelTransfer(); setStatus("Transfer canceled"); }
    catch (e) { setStatus((e as Error).message || "Cancel failed"); }
    finally { setTransferPending(false); void loadCalls(); }
  };
  const sendDTMF = (digit: string) => {
    try { phone?.sendDTMF(digit); }
    catch (e) { setStatus((e as Error).message); }
  };
  // The standalone microphone preview has no call-control state.
  const workletURL = `/api/apps/telephony/_install/${encodeURIComponent(String(installId))}/ui/softphone-worklet.js`;

  const toggleFutureRecording = async () => {
    if (!recordingSettings || !recordingSettings.recording_supported) return;
    const next = recordingSettings.default_mode === "always" ? "off" : "always";
    if (!await confirm(next === "always"
      ? { title: "Record future calls?", message: "Every new call in this project will be recorded, for everyone. Calls in progress do not change.", action: "Record calls" }
      : { title: "Stop recording calls?", message: "New calls in this project will no longer be recorded, for everyone. Existing recordings stay.", action: "Stop recording" })) return;
    setRecordingBusy("settings");
    try {
      const res = await fetch(withProject("/recording-settings"), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ default_mode: next }),
      });
      if (!res.ok) throw new Error(await res.text());
      setRecordingSettings(await res.json() as RecordingSettings);
      setStatus(next === "always" ? "Future calls will be recorded" : "Future call recording disabled");
    } catch (e) {
      setStatus((e as Error).message || "Could not update recording settings");
    } finally {
      setRecordingBusy("");
    }
  };

  const setRecordingFormat = async (storage_format: "mp3" | "wav") => {
    setRecordingBusy("settings");
    try {
      const res = await fetch(withProject("/recording-settings"), {
        method: "POST", credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ storage_format }),
      });
      if (!res.ok) throw new Error(await res.text());
      setRecordingSettings(await res.json() as RecordingSettings);
      setStatus("Recording format updated for pending and future Storage uploads");
    } catch (e) { setStatus((e as Error).message || "Could not update recording format"); }
    finally { setRecordingBusy(""); }
  };

  const recordingAction = async (recording: Recording, action: "retry" | "delete") => {
    const target = selection.current;
    if (!selected || target.id !== recording.call_id || selected.id !== recording.call_id) return;
    if (action === "delete") {
      const location = recording.storage_file_id > 0 ? "Storage and the carrier" : "the carrier";
      if (!await confirm({
        title: "Delete this recording?",
        message: `The recording of the call from ${selected.fromNumber || "an unknown number"} to ${selected.toNumber || "an unknown number"} on ${localTime(selected.placedAt)} is deleted from ${location}. This cannot be undone.`,
        action: "Delete recording",
      })) return;
      if (selection.current !== target) return;
    }
    setRecordingBusy(recording.id);
    try {
      const res = await fetch(withProject(`/recordings/${encodeURIComponent(recording.id)}/${action}`), {
        method: "POST",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error(await res.text());
      if (selection.current !== target) return;
      recordingsRequest.current?.abort();
      await loadRecordings(recording.call_id);
      if (selection.current !== target) return;
      setStatus(action === "delete" ? "Recording deleted" : "Storage copy queued");
    } catch (e) {
      if (selection.current === target) setStatus((e as Error).message || `Recording ${action} failed`);
    } finally {
      setRecordingBusy("");
    }
  };

  const settingsOpen = view === "settings";
  const autoAnswerActing = ["countdown", "warning", "answering", "blocked"].includes(phoneState.autoAnswer?.state ?? "");
  const wide = layout.width >= 900;
  const listWidth = wide ? layout.width * 0.6 : layout.width;
  // A phone shows one thing at a time: the list, or what was opened from it.
  const paneOpen = dialerOpen || Boolean(selected);
  const closePane = () => { setDialerOpen(false); setSelectedId(""); };
  const notice = callsError?.text || historyError || status;

  return (
    <div ref={layout.ref} className={`${visible || settingsOpen ? "h-full flex-1" : "shrink-0"} min-h-0 min-w-0 flex flex-col bg-bg text-text`}>
      {confirmDialog}
      {softphoneCallId ? <div aria-label="Active call controls" className="shrink-0 sticky top-0 z-10 border-b border-border bg-bg p-3">
        <div className="flex flex-wrap items-center gap-2">
          <button className="min-h-11 min-w-0 flex-1 text-left" onClick={() => {openView("calls"); setSelectedId(softphoneCallId); setDialerOpen(false);}}>
            <strong>{(() => {const call = knownCalls.find(c=>c.id===softphoneCallId); return call ? (call.direction === "inbound" ? call.fromNumber : call.toNumber) : "Active call";})()}</strong>
            <span className="block text-xs" role="status">{softphoneState === "live" ? "Audio connected" : softphoneDetail || "Connecting audio"}{muted ? " · Microphone muted" : ""}</span>
          </button>
          <button aria-pressed={muted} disabled={!hasAudio} className="min-h-11 px-3 border border-border rounded" onClick={toggleMute}>{muted ? "Unmute" : "Mute"}</button>
          {softphoneState !== "live" ? <button className="min-h-11 px-3 border border-border rounded" onClick={() => void reconnectAudio()}>Reconnect audio</button> : null}
          <button className="min-h-11 px-3 border border-border rounded" aria-expanded={keypadOpen} onClick={()=>setKeypadOpen(v=>!v)}>Keypad</button>
          {ringingTransfer ? null : <button className="min-h-11 px-3 border border-border rounded" aria-expanded={transferOpen} disabled={softphoneState!=="live"} onClick={()=>void toggleTransfer()}>Transfer</button>}
          <button disabled={ending===softphoneCallId} className="min-h-11 px-3 bg-error text-bg rounded" onClick={()=>void hangup({id:softphoneCallId,status:"answered"})}>Hang up</button>
        </div>
        {ringingTransfer ? <div className="flex flex-wrap items-center gap-2 mt-2 rounded border border-info/30 bg-info/10 px-3 py-2" role="status">
          <span className="text-sm flex-1 min-w-0">Transferring to <strong>{ringingTransfer.target.name || ringingTransfer.target.id}</strong>. The caller is on hold until someone answers.</span>
          <button className="min-h-11 px-3 border border-border rounded" disabled={transferPending} onClick={()=>void cancelTransfer()}>Cancel transfer</button>
        </div> : transferOpen ? <div className="flex flex-wrap items-end gap-2 mt-2" aria-label="Transfer call">
          {transferTargets === null ? <span className="text-xs text-text-muted">Loading transfer targets…</span>
            : transferTargets.length === 0 ? <span className="text-xs text-text-muted">No transfer targets are available to you.</span>
            : <>
              <label className="text-xs flex flex-col gap-1">Transfer to
                <select className="min-h-11 border border-border bg-bg rounded p-2" value={transferTarget} onChange={e=>setTransferTarget(e.target.value)}>
                  {transferTargets.map(t=><option key={t.id} value={t.id}>{t.name || t.id}{t.kind === "ring_group" ? " (group)" : t.kind === "outside_number" ? " (outside number)" : ""}</option>)}
                </select>
              </label>
              <label className="text-xs flex flex-col gap-1 flex-1" style={{ minWidth: "10rem" }}>Note for your colleague
                <input className="min-h-11 border border-border bg-bg rounded p-2" maxLength={500} value={transferNote} onChange={e=>setTransferNote(e.target.value)} placeholder="Optional"/>
              </label>
              <button className="min-h-11 px-3 bg-accent text-bg rounded disabled:opacity-40" disabled={!transferTarget || transferPending} onClick={()=>void startTransfer()}>Ring</button>
            </>}
        </div> : null}
        {keypadOpen ? <div className="grid grid-cols-3 gap-1 mt-2" aria-label="In-call keypad">{"123456789*0#".split("").map(digit=><button key={digit} className="min-h-11 border border-border rounded" disabled={softphoneState!=="live"} onClick={() => sendDTMF(digit)}>{digit}</button>)}</div> : null}
        {status ? <p role="status" className="text-xs mt-2">{status}</p> : null}
      </div> : null}
      {ringing.length > 0 ? (
        <div className="shrink-0 border-b border-border px-4 py-2 space-y-2" role="region" aria-label="Incoming calls">
          {ringing.map((call) => (
            <div key={call.id} className="flex flex-wrap items-center gap-3 rounded border border-success/30 bg-success/10 px-3 py-2" id={`telephony-call-offer-${call.id}`}>
              <span className="text-success flex items-center gap-2 text-sm font-medium">
                <PhoneIcon size={15} />
                {call.transfer ? (call.transfer.source === "ai" ? "Transfer from the AI" : "Transfer from a colleague") : "Incoming call"}
              </span>
              <span className="text-sm tabular-nums font-semibold">{call.fromNumber || "unknown"}</span>
              <span className="text-xs text-text-muted min-w-0 truncate">→ {call.toNumber}</span>
              {call.transfer?.note ? <span className="text-xs min-w-0 truncate" title={call.transfer.note}>“{call.transfer.note}”</span> : null}
              <span className="flex-1" />
              {call.ringOffers.filter(o=>o.kind==="browser").length>1 ? <label className="text-xs">Answer for <select className="min-h-11 border border-border bg-bg rounded p-2" value={answerDestinations[call.id] || call.ringOffers.find(o=>o.kind==="browser")?.destination_id} onChange={e=>setAnswerDestinations(v=>({...v,[call.id]:e.target.value}))}>{call.ringOffers.filter(o=>o.kind==="browser").map(o=><option key={o.id} value={o.destination_id}>{o.name}</option>)}</select></label>:null}
              <button
                type="button"
                disabled={softphoneBusy || Boolean(softphoneCallId)}
                onClick={() => { setDialerOpen(false); void answerSoftphoneCall(call); }}
                className="h-8 px-4 rounded bg-accent text-bg text-xs font-medium disabled:opacity-40"
              >
                Answer
              </button>
              <button
                type="button"
                disabled={ending === call.id}
                onClick={() => void (call.transfer ? declineTransfer(call) : hangup(call))}
                className="h-8 px-3 rounded border border-error/40 text-error text-xs disabled:opacity-40"
              >
                Decline
              </button>
            </div>
          ))}
          {!visible && !softphoneCallId && status ? <p role="status" className="text-xs">{status}</p> : null}
        </div>
      ) : null}
      {!visible && autoAnswerActing ? <div className="shrink-0 border-b border-border px-4 py-2"><AutoAnswerAvailability phone={phone} state={phoneState.autoAnswer}/></div> : null}
      <div className={`${visible ? "flex" : "hidden"} min-h-0 flex-1 flex-col`}>
      <header className={`shrink-0 border-b border-border px-4 py-3 flex-wrap items-center gap-3 ${!wide && paneOpen ? "hidden" : "flex"}`}>
        <div className="flex-1" style={{ minWidth: "9rem" }}>
          <h1 className="text-sm font-semibold leading-5">Calls</h1>
          <p className="text-xs text-text-muted">
            {!callsLoaded ? callsError ? "Call list unavailable" : "Loading calls…"
              : `${activeCount} active / ${endedCount} ${isFiltered(filters) ? "found" : "recent"}${callsError ? " · stale" : ""}`}
          </p>
        </div>
        {notice ? <div role={callsError ? "alert" : "status"} title={callsError?.detail} className={`text-xs ${callsError ? "text-error" : "text-text-muted"}`} style={{ maxWidth: "28rem" }}>{notice}</div> : null}
        <AutoAnswerAvailability phone={phone} state={phoneState.autoAnswer}/>
        <button
          type="button"
          onClick={() => { if (ringtoneEnabled) disableRingtone(); else enableRingtone(); }}
          className={`h-8 px-3 rounded border text-xs ${ringtoneEnabled ? "border-success/30 bg-success/10 text-success" : "border-border hover:bg-bg-subtle"}`}
          title="Browsers require one click on this page before they may play an incoming-call sound"
        >
          {!ringtoneEnabled ? "Enable call sounds" : ringtoneBlocked ? "Call sounds on after a click" : "Call sounds on"}
        </button>
        <button
          type="button"
          onClick={() => setDialerOpen((open) => !open)}
          className={`h-8 px-3 rounded text-xs font-medium flex items-center gap-2 ${dialerOpen ? "border border-border hover:bg-bg-subtle" : "bg-accent text-bg"}`}
        >
          <PhoneIcon size={13} />
          {dialerOpen ? "Close dialer" : "New call"}
        </button>
        <button
          type="button"
          onClick={() => void loadCalls()}
          disabled={loading}
          className="h-8 px-3 rounded border border-border text-xs hover:bg-bg-subtle disabled:opacity-50"
        >
          Refresh
        </button>
      </header>

      <main
        className="min-h-0 flex-1 grid"
        style={{ gridTemplateColumns: wide ? "minmax(0,3fr) minmax(0,2fr)" : "minmax(0,1fr)" }}
      >
        <section
          aria-label="Call list"
          className={`min-h-0 min-w-0 overflow-auto ${wide ? "border-r border-border" : paneOpen ? "hidden" : ""}`}
        >
          <CallList
            calls={calls}
            now={now}
            width={listWidth}
            selectedId={selected?.id ?? ""}
            onSelect={(id) => { setDialerOpen(false); setSelectedId(id); }}
            filters={filters}
            onFilters={setFilters}
            searching={searching}
            empty={callsLoaded ? searching ? "Loading call history…" : "No calls yet." : callsError ? "Call history could not be loaded. Refresh to retry." : "Loading call history…"}
            error={historyError}
            onRetry={() => void loadHistory("search")}
            hasMore={hasMore}
            loadingMore={loadingMore}
            onMore={() => void loadHistory("more")}
          />
        </section>

        <aside ref={selectedPane} aria-label={dialerOpen ? "New call" : "Call details"} className={`min-h-0 min-w-0 overflow-auto ${wide || paneOpen ? "" : "hidden"}`}>
          {!wide && paneOpen ? (
            <div className="sticky top-0 z-10 flex items-center gap-3 border-b border-border bg-bg px-4 py-2">
              <button type="button" onClick={closePane} className="h-9 shrink-0 rounded border border-border px-3 text-sm hover:bg-bg-hover">Back to calls</button>
              {notice ? <span role="status" className="min-w-0 text-xs text-text-muted">{notice}</span> : null}
            </div>
          ) : null}
          {dialerOpen ? (
            <div>
              <Dialer
                value={dialNumber}
                from={fromNumber}
                timeoutSec={dialTimeoutSec}
                fromNumbers={fromNumbers}
                fromLoading={fromLoading}
                fromError={fromError}
                onChange={setDialNumber}
                onFromChange={chooseFromNumber}
                onTimeoutChange={setDialTimeoutSec}
                onCall={() => void placeSoftphoneCall()}
                onApplyProfile={(profileId) => void configureOutboundProfile(profileId)}
                onRefreshNumbers={() => void loadOutboundNumbers(true)}
                profileBusy={profileBusy}
                busy={softphoneBusy}
                disabled={Boolean(softphoneCallId)}
                recent={recentNumbers}
                status={softphoneCallId ? "" : "Calls from your browser using the bound carrier number."}
              />
              <div className="border-t border-border p-4">
                <button type="button" onClick={() => openView("settings")} className="text-xs text-text-muted underline">Microphone, speaker and connection settings</button>
              </div>
            </div>
          ) : selected ? (
            <div className="p-4 space-y-5">
              <div className="flex flex-wrap items-start gap-3">
                <div className="min-w-0 flex-1" style={{ minWidth: "9rem" }}>
                  <div className="text-xs text-text-dim">Selected call</div>
                  <div className="mt-1 text-lg font-semibold truncate">{(selected.direction === "inbound" ? selected.fromNumber : selected.toNumber) || selected.id}</div>
                </div>
                {selected.listenable && listenerState.callId !== selected.id ? (
                  <button type="button" disabled={!callListener || Boolean(softphoneCallId)} onClick={() => void callListener?.listen(selected.id).catch(error => setStatus(String(error)))} className="h-8 px-3 rounded border border-border text-xs">Listen</button>
                ) : null}
                {selected.coachable && listenerState.callId !== selected.id ? (
                  <button type="button" disabled={!callListener || Boolean(softphoneCallId)} onClick={() => void callListener?.coach(selected.id).catch(error => setStatus(String(error)))} className="h-8 px-3 rounded border border-border text-xs">Private coaching</button>
                ) : null}
                {listenerState.coaching && listenerState.state === "listening" && listenerState.callId === selected.id ? (
                  <div className="text-xs">
                    <button type="button" aria-pressed={listenerState.talking===true}
                      onPointerDown={e => { if(e.button!==0)return; e.currentTarget.setPointerCapture(e.pointerId); void callListener?.startTalking().catch(error=>setStatus(String(error))); }}
                      onPointerUp={()=>callListener?.stopTalking()} onPointerCancel={()=>callListener?.stopTalking()} onLostPointerCapture={()=>callListener?.stopTalking()}
                      onKeyDown={e=>{if((e.key===" " || e.key==="Enter") && !e.repeat){e.preventDefault();void callListener?.startTalking().catch(error=>setStatus(String(error)));}}}
                      onKeyUp={e=>{if(e.key===" " || e.key==="Enter"){e.preventDefault();callListener?.stopTalking();}}}
                      onBlur={()=>callListener?.stopTalking()}
                      className={`h-8 px-3 rounded border border-border touch-none ${listenerState.talking ? "bg-accent text-bg" : ""}`}>Hold to talk to adviser</button>
                    <span className="ml-2">Only the adviser hears you. Use a headset.</span>
                  </div>
                ) : null}
                {listenerState.callId ? (
                  <div className="text-xs"><span>{listenerState.state.replaceAll("_", " ")}{listenerState.mediaTransport ? ` · ${listenerState.mediaTransport === "webrtc" ? "WebRTC / Opus" : "WebSocket / PCM"}` : ""}</span><button type="button" onClick={() => void callListener?.stop()} className="ml-2 h-8 px-3 rounded border border-border">Stop listening</button><label className="ml-2">Volume <input aria-label="Listener volume" type="range" min="0" max="1" step="0.05" defaultValue={audioOptions.outputVolume ?? 1} onChange={e => callListener?.setOutputVolume(Number(e.target.value))} /></label></div>
                ) : null}
                {selected.peerKind === "human"
                  && !selected.routingWaiting
                  && ((selected.direction === "inbound" && selected.status === "pending") || LIVE_STATUSES.has(selected.status))
                  && softphoneCallId !== selected.id ? (
                  <button
                    type="button"
                    disabled={softphoneBusy || Boolean(softphoneCallId)}
                    onClick={() => void answerSoftphoneCall(selected)}
                    className="h-8 px-3 rounded bg-accent text-bg text-xs font-medium disabled:opacity-40"
                  >
                    {selected.status === "pending" ? "Answer" : "Join audio"}
                  </button>
                ) : null}
                {LIVE_STATUSES.has(selected.status) ? <button
                  type="button"
                  disabled={ending === selected.id}
                  onClick={() => void hangupSelected(selected)}
                  className="h-8 px-3 rounded bg-error text-bg text-xs font-medium disabled:opacity-40"
                >
                  Hang up
                </button> : null}
              </div>

              {softphoneCallId === selected.id ? (
                <div className="rounded border border-border bg-bg-subtle/40 p-3 space-y-3">
                  <div className="flex items-center justify-between gap-3">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className={softphoneState === "live" ? "text-success" : "text-text-muted"}>
                        <PhoneIcon size={15} />
                      </span>
                      <div className="min-w-0">
                        <div className="text-xs font-medium truncate">
                          {softphoneState !== "live" ? (softphoneState === "error" ? "Audio error" : softphoneState === "connecting" ? "Connecting audio" : "Audio reconnecting") : selected.status === "answered" || selected.status === "in-progress"
                            ? "Connected"
                            : selected.status === "ringing"
                              ? "Destination ringing"
                              : selected.status === "initiated"
                                ? "Dialing — waiting for answer"
                                : selected.status === "no-answer"
                                  ? "No answer"
                                  : softphoneState === "live"
                                    ? "Browser audio ready"
                                    : softphoneState === "connecting"
                                      ? "Connecting browser audio…"
                                      : softphoneState === "reconnecting"
                                        ? "Reconnecting audio…"
                                        : "Audio ended"}
                          {softphoneDetail ? <span className="text-text-muted"> — {softphoneDetail}</span> : null}
                        </div>
                        <div className="text-xs text-text-muted tabular-nums">
                          {duration(selected, now) || "just started"}
                          {selected.recordingMode === "always" && (Boolean(selected.answeredAt) || selected.status === "answered" || selected.status === "in-progress")
                            ? <span className="text-error font-medium"> · REC</span> : null}
                        </div>
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={toggleMute}
                      disabled={!hasAudio}
                      className={`h-8 px-3 rounded border text-xs disabled:opacity-40 ${muted ? "border-warn/40 bg-warn/10 text-warn" : "border-border hover:bg-bg-subtle"}`}
                    >
                      {muted ? "Unmute" : "Mute"}
                    </button>
                  </div>
                  <LiveLevels sink={levelsSink} />
                  {diagnostics ? (
                    <div className="text-xs text-text-dim tabular-nums">
                      {diagnostics.mediaTransport === "webrtc" ? `WebRTC / Opus · ${diagnostics.webrtc?.candidateType ?? "negotiating"} ${diagnostics.webrtc?.protocol ?? ""}${diagnostics.webrtc?.relayProtocol ? ` (TURN ${diagnostics.webrtc.relayProtocol.toUpperCase()})` : ""} · ` : "WebSocket / PCM · "}
                      Browser ↔ app RTT {diagnostics.rttMs === null ? "–" : `${diagnostics.rttMs} ms`}
                      {` · buffer ${diagnostics.queueMs}/${diagnostics.targetMs} ms (max ${diagnostics.maxQueueMs})`}
                      {` · underruns ${diagnostics.underruns}`}
                      {` · dropped ${diagnostics.droppedMs} ms`}
                      {` · ${Math.round(diagnostics.audioContextRate / 1000)} kHz`}
                      {diagnostics.micActiveRmsDbfs !== null ? ` · mic ${diagnostics.micActiveRmsDbfs.toFixed(1)} dBFS` : ""}
                      {diagnostics.micPostPeakDbfs !== null ? ` · sent peak ${diagnostics.micPostPeakDbfs.toFixed(1)}` : ""}
                      {diagnostics.micLimiterReductionDb > 0.1 ? ` · limiter ${diagnostics.micLimiterReductionDb.toFixed(1)} dB` : ""}
                      {diagnostics.dropEvents.length > 0 ? ` · drop events ${diagnostics.dropEvents.length}` : ""}
                      {` · AGC ${appliedSetting(diagnostics.autoGainControl)}`}
                    </div>
                  ) : null}
                  <p className="text-xs text-text-dim">
                    Use headphones — speaker audio picked up by the microphone echoes back to the caller.
                  </p>
                </div>
              ) : null}

              {selected.errorMessage ? (
                <div className="rounded border border-error/30 bg-error/10 p-3 text-sm text-error">
                  {selected.errorMessage}
                </div>
              ) : null}
              {selected.mediaErrorMessage ? (
                <div className="rounded border border-warn/30 bg-warn/10 p-3 text-sm text-warn">
                  <div className="font-medium">Media bridge issue</div>
                  <div className="mt-1 whitespace-pre-wrap">{selected.mediaErrorMessage}</div>
                  {(selected.mediaCloseLeg || selected.mediaCloseCode || selected.mediaCloseReason) ? (
                    <div className="mt-1 text-xs opacity-80">
                      {[selected.mediaCloseLeg, selected.mediaCloseCode ? `Code ${selected.mediaCloseCode}` : "", selected.mediaCloseReason].filter(Boolean).join(" / ")}
                    </div>
                  ) : null}
                </div>
              ) : null}

              <dl className="grid gap-x-3 gap-y-3 text-sm" style={{ gridTemplateColumns: DETAILS_COLUMNS }}>
                <dt className="text-text-dim">Status</dt>
                <dd className="flex flex-wrap items-center gap-2">
                  <span className={`inline-flex rounded border px-2 py-0.5 text-xs ${statusClass(selected.status)}`}>
                    {selected.status || "unknown"}
                  </span>
                  {selected.terminationReason ? <span className="text-xs text-text-muted">{callTerminationLabel({reason:selected.terminationReason},typeof navigator!=="undefined" ? navigator.language : "en")}</span> : null}
                </dd>
                <dt className="text-text-dim">Handled by</dt>
                <dd>{handlerName(selected) || "-"}{handlerKind(selected) && handlerKind(selected) !== handlerName(selected) ? <span className="text-text-muted"> · {handlerKind(selected)}</span> : null}</dd>
                <dt className="text-text-dim">Direction</dt>
                <dd>{selected.direction === "inbound" ? "Inbound" : "Outbound"}</dd>
                <dt className="text-text-dim">From</dt>
                <dd className="tabular-nums">{selected.fromNumber || "-"}</dd>
                <dt className="text-text-dim">To</dt>
                <dd className="tabular-nums">{selected.toNumber || "-"}</dd>
                <dt className="text-text-dim">Started</dt>
                <dd>{localTime(selected.placedAt) || "-"}</dd>
                <dt className="text-text-dim">Answered</dt>
                <dd>{localTime(selected.answeredAt) || "-"}</dd>
                <dt className="text-text-dim">Ended</dt>
                <dd>{localTime(selected.endedAt) || (TERMINAL_STATUSES.has(selected.status) ? "-" : "live")}</dd>
                <dt className="text-text-dim">Duration</dt>
                <dd className="tabular-nums">{duration(selected, now) || "-"}</dd>
                {selected.voice ? <><dt className="text-text-dim">Voice</dt><dd>{selected.voice}</dd></> : null}
                <dt className="text-text-dim">Call ID</dt>
                <dd className="break-all font-mono text-xs">{selected.id}</dd>
              </dl>

              <section className="border-t border-border pt-4">
                <div className="mb-3 flex items-center justify-between gap-3">
                  <div>
                    <h3 className="text-sm font-semibold">Recordings</h3>
                    <p className="text-xs text-text-muted">
                      {selected.recordingMode === "always" ? "Captured locally for SIP, or by the carrier for media streams. Storage persistence is optional." : "Recording was not enabled for this call."}
                    </p>
                  </div>
                  <button type="button" onClick={() => void loadRecordings(selected.id)} className="h-8 px-3 rounded border border-border text-xs hover:bg-bg-subtle">Refresh</button>
                </div>
                {recordings.length === 0 ? (
                  <div className="py-4 text-sm text-text-muted">
                    {selected.recordingMode === "always" && !TERMINAL_STATUSES.has(selected.status)
                      ? "Recording is in progress."
                      : selected.recordingMode === "always" && !selected.answeredAt
                        ? "Not recorded — the call was never answered."
                        : selected.recordingMode === "always"
                          ? "The carrier is still processing the recording."
                        : "No recording."}
                  </div>
                ) : recordings.map((recording) => (
                  <div key={recording.id} className="border-t border-border py-3 first:border-t-0 first:pt-0">
                    <div className="flex items-start gap-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="text-sm font-medium">{recording.storage_state_label || recordingStatusLabel(recording.storage_status)}</span>
                          {recording.recorded_locally && recording.storage_status === "failed" ? <span className="text-xs text-text-muted">Recorded locally; original retained</span> : null}
                          <span className="text-xs text-text-dim">{formatDurationMS(recording.duration_ms)}{recording.size_bytes > 0 ? ` / ${formatBytes(recording.size_bytes)}` : ""} / {recording.channels} channel{recording.channels === 1 ? "" : "s"}</span>
                        </div>
                        <div className="mt-1 truncate font-mono text-xs text-text-dim">{recording.provider_recording_id}</div>
                      </div>
                      {recording.storage_status === "failed" || recording.storage_status === "provider_only" ? (
                        <button type="button" disabled={Boolean(recordingBusy)} onClick={() => void recordingAction(recording, "retry")} className="h-8 px-3 rounded border border-border text-xs disabled:opacity-50">{recording.storage_status === "provider_only" ? "Copy to Storage" : "Retry"}</button>
                      ) : null}
                      <button type="button" disabled={Boolean(recordingBusy)} onClick={() => void recordingAction(recording, "delete")} className="h-8 px-3 rounded border border-error/40 text-error text-xs disabled:opacity-50">Delete</button>
                    </div>
                    <RecordingPlayer recording={recording} />
                    {recording.incomplete_reason ? <p className="mt-2 text-xs text-warn">{recording.incomplete_reason[0].toUpperCase() + recording.incomplete_reason.slice(1)}.</p> : null}
                    {recording.last_error ? <div className="mt-2 text-xs text-error whitespace-pre-wrap">{recording.last_error}</div> : null}
                    {recording.retry_blocked ? <p className="mt-1 text-xs text-warn">Automatic retries paused. Change the file limit or use Retry after correcting the Storage limit.</p> : null}
                  </div>
                ))}
              </section>

              {detailCall?.id === selected.id && detailCall.directive ? <div>
                <div className="mb-2 text-xs font-medium text-text-muted">Directive</div>
                <div className="max-h-48 overflow-auto rounded border border-border bg-bg-subtle/40 p-3 text-sm leading-6 whitespace-pre-wrap">{detailCall.directive}</div>
              </div> : null}

              <section className="space-y-5 border-t border-border pt-4">
                <h3 className="text-sm font-semibold">Diagnostics</h3>
                <dl className="grid gap-x-3 gap-y-2 text-xs" style={{ gridTemplateColumns: DETAILS_COLUMNS }}>
                  <dt className="text-text-dim">Media</dt>
                  <dd><span className={`inline-flex rounded border px-2 py-0.5 text-xs ${mediaStatusClass(selected.mediaStatus)}`}>{selected.mediaStatus || "idle"}</span></dd>
                  <dt className="text-text-dim">Media connected</dt>
                  <dd>{localTime(selected.mediaConnectedAt) || "-"}</dd>
                  <dt className="text-text-dim">Media ended</dt>
                  <dd>{localTime(selected.mediaDisconnectedAt) || (selected.mediaStatus === "connected" ? "live" : "-")}</dd>
                  <dt className="text-text-dim">Media ended by</dt>
                  <dd>{selected.mediaCloseLeg || "-"}</dd>
                  <dt className="text-text-dim">Termination</dt>
                  <dd className="break-words">{[selected.terminationCause, selected.terminationCode, selected.terminationInitiator].filter(Boolean).join(" / ") || "-"}</dd>
                  <dt className="text-text-dim">Carrier SID</dt>
                  <dd className="break-all font-mono">{selected.carrierSid || "-"}</dd>
                  {selected.threadId ? <><dt className="text-text-dim">Thread</dt><dd className="break-all font-mono">{selected.threadId}</dd></> : null}
                </dl>
                {visible ? <CallDiagnostics host={{appName:"telephony",projectId,installId}} callId={selected.id} /> : null}
                {selected.peerKind === "human" ? <PersistedAudioDiagnostics call={detailCall?.id===selected.id ? detailCall : selected} /> : null}
              </section>
            </div>
          ) : (
            <div className="h-full flex items-center justify-center text-sm text-text-muted" style={{ minHeight: "14rem" }}>
              Select a call.
            </div>
          )}
        </aside>
      </main>
      </div>
      {settingsOpen ? (
        <div className="min-h-0 flex-1 overflow-auto">
          <div className="mx-auto max-w-3xl space-y-6 p-4">
            <header>
              <h1 className="text-lg font-semibold">Settings</h1>
              {status ? <p role="status" className="mt-1 text-xs text-text-muted">{status}</p> : null}
            </header>
            <section aria-label="Your softphone" className="space-y-3">
              <h2 className="text-sm font-semibold">Your softphone</h2>
              <p className="text-xs text-text-muted">Sound, pickup and connection when you take calls. Devices and sound are remembered in this browser.</p>
              <AudioProcessingSettings
                value={audioOptions}
                disabled={softphoneBusy || Boolean(softphoneCallId && hasAudio)}
                onChange={setAudioOptions}
                onVolume={setVolume}
              />
              <MicrophoneTest options={audioOptions} workletURL={workletURL} disabled={Boolean(softphoneCallId)} />
              <ListenerTransportSettings transport={listenerTransport} fec={listenerFec} stereo={listenerStereo} onTransport={setListenerTransport} onFec={setListenerFec} onStereo={setListenerStereo} />
              <AutoAnswerSettings request={selfAutoAnswerRequest}/>
              <NetworkSettings request={selfNetworkRequest}/>
              <TurnSettings request={selfTURNRequest}/>
              <NetworkCheckControl phone={phone} state={phoneState}/>
            </section>
            <section aria-label="Call recording" className="space-y-3 border-t border-border pt-4">
              <h2 className="text-sm font-semibold">Call recording</h2>
              <p className="text-xs text-text-muted">For the whole project.</p>
              <div className="flex flex-wrap items-center gap-3">
            {recordingSettings ? (
              <label className={`h-8 flex items-center gap-2 px-2 border border-border rounded text-xs ${recordingSettings.recording_supported ? "cursor-pointer" : "opacity-50"}`} title={recordingSettings.recording_supported ? `Record future ${recordingSettings.carrier} calls` : `Recording is not yet available for ${recordingSettings.carrier}`}>
                <input
                  type="checkbox"
                  checked={recordingSettings.default_mode === "always"}
                  disabled={!recordingSettings.recording_supported || recordingBusy === "settings"}
                  onChange={() => void toggleFutureRecording()}
                />
                Record future calls
              </label>
            ) : null}
            {recordingSettings ? (
              <select aria-label="Recording storage format" title="Format for pending and future Storage uploads. Local capture remains WAV; existing stored recordings are unchanged."
                className="h-8 px-2 border border-border rounded text-xs bg-bg"
                value={recordingSettings.storage_format ?? "mp3"} disabled={recordingBusy === "settings"}
                onChange={e => void setRecordingFormat(e.target.value as "mp3" | "wav")}>
                <option value="mp3">Store MP3 · 128 kbps</option>
                <option value="wav">Store WAV · lossless</option>
              </select>
            ) : null}
            {recordingSettings && <button type="button" className="h-8 px-3 rounded border border-border text-xs hover:bg-bg-subtle"
              aria-expanded={queueOpen} aria-controls="recording-queue" onClick={()=>setQueueOpen(open=>!open)}>Recording queue</button>}
              </div>
              {recordingSettings && queueOpen && <RecordingQueue key={withProject("/recordings/queue")} url={withProject("/recordings/queue")} />}
            </section>
            <section aria-label="Project defaults" className="space-y-3 border-t border-border pt-4">
              <h2 className="text-sm font-semibold">Project defaults</h2>
              <p className="text-xs text-text-muted">What every adviser starts from, and exceptions for one adviser or line. For administrators.</p>
              <AutoAnswerSettings request={projectAutoAnswerRequest} admin/>
              <NetworkSettings request={projectNetworkRequest} admin/>
              <TurnSettings request={projectTURNRequest} admin/>
            </section>
          </div>
        </div>
      ) : null}
    </div>
  );
}

interface NumberOffer {
  carrier_connection_id: number;
  confirmation_token?: string;
  expires_at?: string;
  provider: string;
  phone_number: string;
  country: string;
  number_type: string;
  friendly_name?: string;
  locality?: string;
  region?: string;
  features?: string[];
  monthly_price?: string;
  upfront_price?: string;
  inbound_price?: string;
  currency?: string;
  address_requirement?: string;
  requirements_met?: boolean;
  compliance_required?: boolean;
  recommended_compliance_id?: string;
  recommended_compliance_name?: string;
  matching_compliance_profiles?: number;
  purchase_ready: boolean;
  purchase_blocker?: string;
  provider_resource_id?: string;
  provider_group_id?: string;
  provider_sku_id?: string;
  inventory_mode?: string;
}

interface NumberSearchResponse {
  carrier_connection_id: number;
  provider: string;
  supported: boolean;
  purchase_supported: boolean;
  supported_number_types?: string[];
  reason?: string;
  offers?: NumberOffer[];
  offer_count?: number;
  pricing_note?: string;
}

interface ConnectedRoute {
  external_forwarding_application?: string;
  id: string;
  agent_id: number;
  agent_name?: string;
  enabled: boolean;
  answer_mode: string;
  voice?: string;
  recording_mode: string;
  inbound_transport: "programmable_websocket" | "sip_direct";
  transport_configured: boolean;
}

interface ProjectAgent {
  id: number;
  name?: string;
  status?: string;
}

interface ConnectedNumber {
 outbound_transport?:import("../frontend/src/client").OutboundTransport;
 carrier_connection_id: number;
 outbound_enabled: boolean;
 outbound_number_enabled: boolean;
 outbound_disabled_reason?: string;
  phone_number: string;
  provider: string;
  provider_number_id?: string;
  friendly_name?: string;
  capabilities?: string[] | null;
  carrier_status?: string;
  route_status: "enabled" | "disabled" | "not_configured";
  route?: ConnectedRoute;
  voice_webhook_status: string;
  status_callback_status: string;
  routing_health: string;
  health_message?: string;
  verified_at?: string;
  outbound: OutboundReadiness;
}

interface OutboundProfileOption {
  id: string;
  name?: string;
  enabled: boolean;
  destinations?: string[];
  daily_spend_limit?: string;
  daily_spend_limit_enabled?: boolean;
}

interface OutboundReadiness {
  required: boolean;
  status: "ready" | "auto_configurable" | "selection_required" | "setup_required" | "error";
  application_id?: string;
  profile_id?: string;
  recommended_profile_id?: string;
  profiles: OutboundProfileOption[];
  message?: string;
}

interface ConnectedNumbersResponse {
 inventory_status?: string;
 warnings?: Array<{provider:string;carrier_connection_id:number;message:string}>;
 provider_statuses?: Array<{provider:string;carrier_connection_id:number;outbound_enabled:boolean;connection_outbound_enabled:boolean;binding_state:string;provider_outbound_enabled:boolean;inventory_status:string}>;
  provider: string;
  count: number;
  numbers: ConnectedNumber[];
  direct_sip?: {
    supported?: boolean;
    enabled: boolean;
    ready: boolean;
    available?: boolean;
    managed?: boolean;
    endpoint?: string;
    transport?: string;
    srtp?: string;
    reason?: string;
  };
}

interface ProviderAddress {
  sid: string;
  friendly_name?: string;
  customer_name?: string;
  street?: string;
  city?: string;
  region?: string;
  postal_code?: string;
  iso_country?: string;
  validated?: boolean;
  verified?: boolean;
}

interface RegulatoryBundle {
  sid: string;
  friendly_name?: string;
  status?: string;
  resource_kind?: "identity" | "verification";
  regulation_sid?: string;
  email?: string;
  valid_until?: string;
  date_updated?: string;
}

async function postJSON<T>(url: string, body: Record<string, unknown>): Promise<T> {
  const res = await fetch(url, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const text = await res.text();
    let message = text;
    try {
      const payload = JSON.parse(text) as { error?: string; message?: string; errors?: string[]; numbers?: Array<{ phone_number?: string; route_id?: string; errors?: string[] }> };
      const details = [
        ...(payload.errors || []),
        ...(payload.numbers || []).flatMap((number) => (number.errors || []).map((error) => `${number.phone_number || number.route_id || "Number"}: ${error}`)),
      ];
      message = details.join(" · ") || payload.error || payload.message || text;
    } catch {}
    throw new Error(message);
  }
  return await res.json() as T;
}

function money(value?: string, currency?: string, suffix = ""): string {
  if (!value) return "-";
  const amount = Number(value);
  const rendered = Number.isFinite(amount)
    ? amount.toLocaleString(undefined, { maximumFractionDigits: 4 })
    : value;
  return `${currency ? `${currency} ` : ""}${rendered}${suffix}`;
}

function healthLabel(value: string): string {
  switch (value) {
    case "configured": return "Configured";
    case "not_configured": return "Not configured";
    case "mismatch": return "Mismatch";
    case "missing": return "Missing";
    case "disabled": return "Disabled";
    case "unsupported": return "Unsupported";
    case "unknown": return "Unverified";
    case "sip_direct": return "Direct SIP";
    case "not_applicable": return "N/A";
    default: return value || "Unknown";
  }
}

function healthClass(value: string): string {
  if (value === "configured" || value === "healthy" || value === "sip_direct") return "border-success/30 bg-success/10 text-success";
  if (value === "mismatch" || value === "missing" || value === "degraded") return "border-error/30 bg-error/10 text-error";
  if (value === "unknown" || value === "unverified") return "border-warn/30 bg-warn/10 text-warn";
  return "border-border bg-bg-subtle text-text-muted";
}

interface NumberAccount {
  carrier_connection_id: number;
  provider: string;
  is_default: boolean;
}

interface AccountChoice {
  accounts: NumberAccount[];
  connection: number;
  choose: (connection: number) => void;
}

function AccountSelector({accounts, connection, choose, disabled}: AccountChoice & {disabled?: boolean}) {
  if (accounts.length < 2) return null;
  return <label>
    <span className="block text-xs text-text-muted mb-1">Carrier account</span>
    <select value={connection} disabled={disabled} onChange={event => choose(Number(event.target.value))}
      className="h-9 rounded border border-border bg-bg px-2 text-sm disabled:opacity-50">
      {accounts.map(account => <option key={account.carrier_connection_id} value={account.carrier_connection_id}>
        {account.provider || "Carrier"} · #{account.carrier_connection_id}{account.is_default ? " (default)" : ""}
      </option>)}
    </select>
  </label>;
}

type ResourceProps = NativePanelProps & {connection: number};

function NumberWorkspace({view, ...host}: NativePanelProps & {view:"numbers"|"addresses"|"bundles"}) {
  const [accounts, setAccounts] = useState<NumberAccount[]>([]);
  const [chosen, choose] = useState<number>();
  const [error, setError] = useState("");
  const [attempt, retry] = useState(0);
  useEffect(() => {
    let current = true;
    const query = host.projectId ? `?project_id=${encodeURIComponent(host.projectId)}` : "";
    setError("");
    void postJSON<{accounts:NumberAccount[]}>(`${API}/numbers/accounts${query}`, {}).then(data => {
      if (!current) return;
      if (!data.accounts?.length) throw new Error("No carrier accounts available");
      setAccounts(data.accounts);
    }).catch(e => { if (current) setError(e.message || "Could not load carrier accounts"); });
    return () => { current = false; };
  }, [host.projectId, attempt]);
  const message = error
    ? <div className="p-4 text-sm" role="alert">{error} <button className="underline" onClick={()=>retry(n=>n+1)}>Retry</button></div>
    : !accounts.length ? <p className="p-4 text-sm">Loading carrier accounts…</p> : null;
  const connection = chosen ?? (accounts.find(a => a.is_default) ?? accounts[0])?.carrier_connection_id ?? 0;
  const choice = {accounts, connection, choose};
  // Keep the connected-number and transport controls independent of account discovery.
  if (view === "numbers") return <>
    {message}
    <div className="min-h-0 flex-1"><NumbersView {...host} {...choice}/></div>
  </>;
  if (message) return message;
  const Resource = view === "addresses" ? AddressesView : BundlesView;
  return <>
    {accounts.length > 1 && <div className="shrink-0 border-b border-border px-4 py-2"><AccountSelector {...choice}/></div>}
    <div className="min-h-0 flex-1"><Resource key={connection} {...host} connection={connection}/></div>
  </>;
}

function NumbersView({ projectId, connection, accounts, choose }: NativePanelProps & AccountChoice) {
  const [features, setFeatures] = useState("voice");
  const request = useRef(0);
 const [sipSettings,setSipSettings]=useState<{route:string;label:string}|null>(null);
  const connectedRequestRef = useRef(0);
  const [connectedNumbers, setConnectedNumbers] = useState<ConnectedNumber[]>([]);
  const [connectedProvider, setConnectedProvider] = useState("");
  const [connectedLoading, setConnectedLoading] = useState(false);
  const [connectedError, setConnectedError] = useState("");
  const [inventoryWarnings, setInventoryWarnings] = useState<NonNullable<ConnectedNumbersResponse["warnings"]>>([]);
  const [providerStatuses,setProviderStatuses] = useState<NonNullable<ConnectedNumbersResponse["provider_statuses"]>>([]);
  const [outboundSaving,setOutboundSaving] = useState("");
  const [directSIP, setDirectSIP] = useState<ConnectedNumbersResponse["direct_sip"]>();
  const [transportDrafts, setTransportDrafts] = useState<Record<string, string>>({});
  const [transportSaving, setTransportSaving] = useState("");
  const [transportStatus, setTransportStatus] = useState("");
  const [answerModeSaving, setAnswerModeSaving] = useState("");
  const [agents, setAgents] = useState<ProjectAgent[]>([]);
  const [routeDrafts, setRouteDrafts] = useState<Record<string, { agent_id: string; answer_mode: string }>>({});
  const [routeSaving, setRouteSaving] = useState("");
  // What was typed; until then, the countries the project already has numbers in.
  const [typedCountries, setCountries] = useState<string>();
  const countries = typedCountries ?? countriesOfNumbers(connectedNumbers.map((number) => number.phone_number)).join(", ");
  const { confirm, confirmDialog } = useConfirm();
  const [numberType, setNumberType] = useState("local");
  const [offers, setOffers] = useState<NumberOffer[]>([]);
  const [provider, setProvider] = useState("");
  const [supportedTypes, setSupportedTypes] = useState<string[]>([]);
  const [status, setStatus] = useState("");
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<NumberOffer | null>(null);
  const [addressSid, setAddressSid] = useState("");
  const [bundleSid, setBundleSid] = useState("");
  const [addresses, setAddresses] = useState<ProviderAddress[]>([]);
  const [bundles, setBundles] = useState<RegulatoryBundle[]>([]);
  const [resourcesLoading, setResourcesLoading] = useState(false);
  const [purchasing, setPurchasing] = useState(false);
  const [purchaseResult, setPurchaseResult] = useState("");

  const endpoint = useCallback((path: string) => {
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : "";
    return `${API}${path}${query}`;
  }, [projectId]);

 const [outboundTransportDialog,setOutboundTransportDialog]=useState<{provider:string;connection:number;number?:string}>();
 const outboundTransportRequest=useCallback((body:Record<string,unknown>)=>postJSON<import("../frontend/src/client").OutboundTransportResult>(endpoint("/numbers/outbound-transport"),body),[endpoint]);
 const carrierMediaRequest=useCallback((body:Record<string,unknown>)=>postJSON<any>(endpoint("/numbers/carrier-media"),body),[endpoint]);
 const sipAudioProfileRequest=useCallback((body:Record<string,unknown>)=>postJSON<any>(endpoint("/numbers/sip-audio-profile"),body),[endpoint]);
 const mediaRequest=useCallback((body:Record<string,unknown>)=>postJSON<{config?:any}>(endpoint("/numbers/local-media"),body),[endpoint]);

  const loadConnected = useCallback(async (fresh = false) => {
    const requestId = ++connectedRequestRef.current;
    setConnectedLoading(true);
    setConnectedError("");
    try {
      const data = await postJSON<ConnectedNumbersResponse>(endpoint("/numbers/connected"), { fresh });
      if (requestId !== connectedRequestRef.current) return;
      setInventoryWarnings(data.warnings ?? []);
      setProviderStatuses(data.provider_statuses ?? []);
      setConnectedProvider(data.provider || "");
      if (data.inventory_status === "unavailable") setConnectedError("Carrier inventories are unavailable. Check the provider warnings below.");
      setConnectedNumbers(data.numbers ?? []);
      setDirectSIP(data.direct_sip);
      setTransportDrafts(Object.fromEntries(
        (data.numbers ?? [])
          .filter((number) => number.route)
          .map((number) => [number.route!.id, number.route!.inbound_transport || "programmable_websocket"]),
      ));
      try {
        const directory = await postJSON<{ agents?: ProjectAgent[] }>(endpoint("/numbers/agents"), {});
        if (requestId !== connectedRequestRef.current) return;
        setAgents(directory.agents ?? []);
      } catch {
        // The agent directory is optional; the form falls back to a manual agent id.
        setAgents([]);
      }
    } catch (e) {
      if (requestId !== connectedRequestRef.current) return;
      setProviderStatuses([]);
      setInventoryWarnings([]);
      setConnectedNumbers([]);
      setConnectedProvider("");
      setDirectSIP(undefined);
      setConnectedError((e as Error).message || "Could not load connected numbers");
    } finally {
      if (requestId === connectedRequestRef.current) setConnectedLoading(false);
    }
  }, [endpoint]);

  useEffect(() => { void loadConnected(); }, [loadConnected]);

  const resetSearch = () => {
    request.current++;
    setLoading(false);
    setResourcesLoading(false);
    setOffers([]);
    setProvider("");
    setSupportedTypes([]);
    setStatus("");
    setSelected(null);
    setAddressSid("");
    setBundleSid("");
    setAddresses([]);
    setBundles([]);
    setPurchaseResult("");
  };

  const search = async () => {
    const values = countries
      .split(",")
      .map((value) => value.trim().toUpperCase())
      .filter(Boolean);
    if (values.length === 0) {
      setStatus("Enter at least one two-letter country code, for example FR");
      return;
    }
    resetSearch();
    const id = request.current;
    setLoading(true);
    try {
      const data = await postJSON<NumberSearchResponse>(endpoint("/numbers/search"), {
        countries: values, number_type: numberType, features: features.split(","), limit: 10, carrier_connection_id: connection,
      });
      if (id !== request.current) return;
      if (data.carrier_connection_id !== connection || data.offers?.some(o => o.carrier_connection_id !== connection)) {
        throw new Error("Carrier account changed. Please search again.");
      }
      setProvider(data.provider || "");
      setSupportedTypes(data.supported_number_types ?? []);
      setOffers(data.offers ?? []);
      setStatus(data.supported
        ? `${data.offer_count ?? data.offers?.length ?? 0} offers`
        : data.reason || "Number search is not supported by this carrier");
    } catch (e) {
      if (id !== request.current) return;
      setOffers([]);
      setStatus((e as Error).message || "Search failed");
    } finally {
      if (id === request.current) setLoading(false);
    }
  };

  const review = async (offer: NumberOffer) => {
    const id = ++request.current;
    setSelected(offer);
    setPurchaseResult("");
    setAddressSid("");
    setBundleSid(offer.recommended_compliance_id ?? "");
    setAddresses([]);
    setBundles([]);
    if (offer.provider !== "twilio" && offer.provider !== "telnyx") return;
    setResourcesLoading(true);
    try {
      const [addressData, profileData] = await Promise.all([
        postJSON<{ addresses?: ProviderAddress[] }>(endpoint("/numbers/addresses/list"), { limit: 200, carrier_connection_id: offer.carrier_connection_id }),
        postJSON<{ profiles?: RegulatoryBundle[]; bundles?: RegulatoryBundle[] }>(endpoint("/numbers/regulatory/bundles/list"), {
          carrier_connection_id: offer.carrier_connection_id,
          country: offer.country,
          number_type: offer.number_type,
          status: offer.provider === "twilio" ? "twilio-approved" : "approved",
          limit: 200,
        }),
      ]);
      if (id !== request.current) return;
      setAddresses(addressData.addresses ?? []);
      setBundles(profileData.profiles ?? profileData.bundles ?? []);
    } catch (e) {
      if (id !== request.current) return;
      setPurchaseResult((e as Error).message || "Could not load provider compliance resources");
    } finally {
      if (id === request.current) setResourcesLoading(false);
    }
  };

  const purchase = async () => {
    if (!selected?.confirmation_token) return;
    setPurchasing(true);
    try {
      const data = await postJSON<{phone_number?:string; provider?:string; order_pending?:boolean}>(endpoint("/numbers/purchase"), {
        confirmation_token: selected.confirmation_token,
        ...(addressSid.trim() ? { address_id: addressSid.trim() } : {}),
        ...(bundleSid.trim() ? { compliance_id: bundleSid.trim() } : {}),
      });
      if (data.order_pending) {
        setPurchaseResult("Order pending. Check this order again using the same quote.");
        return;
      }
      setPurchaseResult(`${data.phone_number || selected.phone_number || selected.friendly_name || "DIDWW number"} purchased through ${data.provider || selected.provider} #${selected.carrier_connection_id}`);
      setSelected(null);
      setStatus("Purchase completed");
      await loadConnected();
    } catch (e) {
      setPurchaseResult((e as Error).message || "Purchase failed");
    } finally {
      setPurchasing(false);
    }
  };

  const applyTransport = async (number: ConnectedNumber) => {
    if (!number.route) return;
    const routeId = number.route.id;
    const transport = transportDrafts[routeId] || number.route.inbound_transport || "programmable_websocket";
    setTransportSaving(routeId);
    setTransportStatus("");
    try {
      await postJSON(endpoint("/numbers/transport"), {
        route_id: routeId,
        inbound_transport: transport,
        configure: true,
      });
      setTransportStatus(`${number.phone_number} routing updated for new calls · active calls retained`);
    } catch (e) {
      setTransportStatus((e as Error).message || "Could not update inbound transport");
    } finally {
      await loadConnected();
      setTransportSaving("");
    }
  };

  // Flip an inbound number between agent answering and the browser softphone.
  // Switching back restores plain `agent` mode rather than realtime_immediate,
  // because we cannot know which directive the route previously wanted.
  const toggleBrowserRinging = async (number: ConnectedNumber) => {
    if (!number.route) return;
    const routeId = number.route.id;
    const next = number.route.answer_mode === "human_browser" ? "agent" : "human_browser";
    if (!await confirm(next === "human_browser"
      ? { title: `Ring ${number.phone_number} in browsers?`, message: "New calls to this number will ring for people in their browser instead of going to the agent.", action: "Ring in browser" }
      : { title: `Send ${number.phone_number} to the agent?`, message: "New calls to this number will go to the agent and stop ringing for people in their browser.", action: "Route to agent" })) return;
    setAnswerModeSaving(routeId);
    setTransportStatus("");
    try {
      await postJSON(endpoint("/numbers/answer-mode"), { route_id: routeId, answer_mode: next });
      setTransportStatus(next === "human_browser"
        ? `${number.phone_number} now rings in the browser`
        : `${number.phone_number} now routes to the agent`);
    } catch (e) {
      setTransportStatus((e as Error).message || "Could not update answer mode");
    } finally {
      await loadConnected();
      setAnswerModeSaving("");
    }
  };

  const routeDraft = (number: ConnectedNumber) =>
    routeDrafts[number.phone_number] || { agent_id: agents[0] ? String(agents[0].id) : "", answer_mode: "agent" };

  const updateRouteDraft = (number: ConnectedNumber, patch: Partial<{ agent_id: string; answer_mode: string }>) => {
    const current = routeDraft(number);
    setRouteDrafts((drafts) => ({ ...drafts, [number.phone_number]: { ...current, ...patch } }));
  };

  // Bind an unrouted carrier number to an agent. The backend configures the
  // carrier webhook in the same request; a warning means the route exists but
  // still needs carrier configuration.
  const createRoute = async (number: ConnectedNumber) => {
    const draft = routeDraft(number);
    const agentId = draft.agent_id.trim() === "" ? 0 : Number(draft.agent_id);
    // A number that rings in the browser may have no agent at all.
    const agentless = agentId === 0 && draft.answer_mode === "human_browser";
    if (!agentless && (!Number.isInteger(agentId) || agentId <= 0)) {
      setTransportStatus("Choose the agent that should own this number, or ring it in the browser with no agent");
      return;
    }
    setRouteSaving(number.phone_number);
    setTransportStatus("");
    try {
      const result = await postJSON<{ warning?: string }>(endpoint("/numbers/routes/create"), {
        phone_number: number.phone_number,
        carrier_connection_id: number.carrier_connection_id,
        inbound_transport: number.provider === "didww" ? "sip_direct" : "programmable_websocket",
        phone_number_id: number.provider_number_id || "",
        ...(agentless ? {} : { agent_id: agentId }),
        answer_mode: draft.answer_mode,
        configure: true,
      });
      setTransportStatus(result.warning
        ? `${number.phone_number} routed, but ${result.warning}`
        : agentless ? `${number.phone_number} now rings in the browser` : `${number.phone_number} now routes to agent ${agentId}`);
    } catch (e) {
      setTransportStatus((e as Error).message || "Could not create the inbound route");
    } finally {
      await loadConnected();
      setRouteSaving("");
    }
  };

  const disableRoute = async (number: ConnectedNumber) => {
    if (!number.route) return;
    const routeId = number.route.id;
    if (!await confirm(number.route.enabled
      ? { title: `Disable inbound calls to ${number.phone_number}?`, message: "People who call this number will no longer be answered. Calls in progress continue.", action: "Disable inbound" }
      : { title: `Enable inbound calls to ${number.phone_number}?`, message: "Calls to this number will be answered again, as its route says.", action: "Enable inbound" })) return;
    setRouteSaving(routeId);
    setTransportStatus("");
    try {
      await postJSON(endpoint(number.route.enabled ? "/numbers/routes/disable" : "/numbers/routes/enable"), { route_id: routeId });
      setTransportStatus(`${number.phone_number}: inbound ${number.route.enabled ? "disabled" : "enabled"}. Existing calls continue.`);
    } catch (e) {
      setTransportStatus((e as Error).message || "Could not disable the inbound route");
    } finally {
      await loadConnected();
      setRouteSaving("");
    }
  };

  const setOutboundEnabled = async (scope: "number" | "connection" | "provider", value: string, enabled: boolean) => {
    const key = `${scope}:${value}`;
    const from = scope === "number" ? value : scope === "connection" ? `every number on connection ${value}` : `every ${value} number`;
    if (!await confirm(enabled
      ? { title: "Enable outbound calls?", message: `Everyone in the project can place calls from ${from} again, unless another rule blocks it.`, action: "Enable outbound" }
      : { title: "Disable outbound calls?", message: `Nobody in the project can place new calls from ${from}. Calls in progress and inbound calls continue.`, action: "Disable outbound" })) return;
    setOutboundSaving(key);setTransportStatus("");
    try {
      await postJSON(endpoint("/numbers/outbound-policy"),{scope,value,enabled});
      setTransportStatus(`Outbound ${enabled ? "enabled" : "disabled"} for ${value}. Existing calls and inbound routes continue.`);
    } catch(error) {setTransportStatus((error as Error).message)}
    finally {await loadConnected();setOutboundSaving("")}
  };

  return (
    <div className="h-full min-h-0 min-w-0 max-w-full flex flex-col bg-bg text-text">
      {confirmDialog}
      <main className="min-h-0 flex-1 overflow-auto">
        <section className="border-b border-border">
          <header className="px-4 py-3 flex flex-wrap items-center gap-3 border-b border-border">
            <div className="min-w-0 flex-1">
              <h2 className="text-sm font-semibold">Connected numbers</h2>
              <p className="mt-0.5 truncate text-xs text-text-muted">
                {connectedLoading
                  ? "Loading carrier numbers..."
                  : connectedError
                    ? "Carrier numbers unavailable"
                    : `${connectedNumbers.length} number${connectedNumbers.length === 1 ? "" : "s"}${connectedProvider ? ` on ${connectedProvider}` : ""}`}
              </p>
              {directSIP?.supported ? (
                <p className="mt-0.5 truncate text-xs text-text-dim">
                  {directSIP.ready
                    ? `Direct SIP ready · ${directSIP.endpoint || "-"} · ${directSIP.srtp || "RTP"}`
                    : directSIP.available
                      ? `Direct SIP managed · starts when selected · ${directSIP.endpoint || "-"}`
                      : `Direct SIP unavailable · ${directSIP.reason || "host preflight failed"}`}
                </p>
              ) : null}
              {transportStatus ? <p className="mt-0.5 truncate text-xs text-text-muted">{transportStatus}</p> : null}
            </div>
            <button
              type="button"
              onClick={() => void loadConnected(true)}
              disabled={connectedLoading}
              className="h-8 px-3 rounded border border-border text-xs hover:bg-bg-subtle disabled:opacity-50"
            >
              Refresh
            </button>
          </header>

          <div className="px-4 py-2 flex flex-wrap gap-2">
            <button type="button" onClick={() => setSipSettings({route:"",label:"Project defaults"})} className="rounded border border-border px-2 py-1 text-xs">SIP media defaults</button>
            {providerStatuses.filter((p,i,list) => list.findIndex(item => item.provider === p.provider) === i).map(p => <button key={p.provider} type="button"
              disabled={connectedLoading || outboundSaving !== ""}
              onClick={() => void setOutboundEnabled("provider",p.provider,!p.provider_outbound_enabled)}
              className="rounded border border-border px-2 py-1 text-xs hover:bg-bg-subtle disabled:opacity-40">
              All {p.provider} outbound · {p.provider_outbound_enabled ? "disable" : "enable"}
            </button>)}

            {providerStatuses.map(p => <button key={p.carrier_connection_id} type="button"
              disabled={connectedLoading || outboundSaving !== "" || p.binding_state !== "active"}
              onClick={() => void setOutboundEnabled("connection",String(p.carrier_connection_id),!p.connection_outbound_enabled)}
              className="rounded border border-border px-2 py-1 text-xs hover:bg-bg-subtle disabled:opacity-40">
              {p.provider} · connection {p.carrier_connection_id} · outbound {p.binding_state !== "active" ? p.binding_state : p.connection_outbound_enabled ? "enabled — disable" : "disabled — enable"}
            </button>)}
          </div>
          <div className="px-4 pb-2 flex flex-wrap gap-2">{providerStatuses.filter(p=>p.provider==="telnyx"||p.provider==="twilio").map(p=><button key={p.carrier_connection_id} type="button" className="rounded border border-border px-2 py-1 text-xs" onClick={()=>setOutboundTransportDialog({provider:p.provider,connection:p.carrier_connection_id})}>Outbound transport · {p.provider} account {p.carrier_connection_id}</button>)}</div>
          <p className="px-4 pb-2 text-xs text-text-muted">Inbound and outbound controls are independent. Existing calls continue. Provider and account rules also apply to individual numbers.</p>
          {inventoryWarnings.map(w => <div key={w.carrier_connection_id} role="status" className="px-4 py-2 text-xs text-warn">{w.provider}: {w.message}</div>)}


          {connectedLoading && connectedNumbers.length === 0 ? (
            <div className="flex items-center justify-center px-6 text-sm text-text-muted" style={{ minHeight: "10rem" }}>
              Loading connected numbers...
            </div>
          ) : connectedError ? (
            <div className="flex items-center justify-between gap-4 px-4 py-6">
              <div className="min-w-0 text-sm text-error whitespace-pre-wrap">{connectedError}</div>
              <button type="button" onClick={() => void loadConnected(true)} className="h-8 shrink-0 px-3 rounded border border-border text-xs hover:bg-bg-subtle">Retry</button>
            </div>
          ) : connectedNumbers.length === 0 ? (
            <div className="flex items-center justify-center px-6 text-center text-sm text-text-muted" style={{ minHeight: "10rem" }}>
              No phone numbers found on connected accounts.
            </div>
          ) : (
            <div className="overflow-x-auto">
              <div style={{ minWidth: "90rem" }}>
                <div className="grid gap-3 px-4 py-2 border-b border-border text-xs uppercase tracking-normal text-text-dim" style={{ gridTemplateColumns: CONNECTED_NUMBER_COLUMNS }}>
                  <div>Number</div>
                  <div>Provider</div>
                  <div>Capabilities</div>
                  <div>Route</div>
                  <div>Assigned agent</div>
                  <div>Transport</div>
                  <div>Mode</div>
                  <div>Routing health</div>
                </div>
                {connectedNumbers.map((number) => (
                  <div
                    key={`${number.provider}-${number.provider_number_id || number.phone_number}`}
                    className="grid gap-3 items-center px-4 py-3 border-b border-border/70 text-sm"
                    style={{ gridTemplateColumns: CONNECTED_NUMBER_COLUMNS }}
                  >
                    <div className="min-w-0">
                      <div className="truncate font-medium">{number.phone_number}</div>
                      <div className="truncate text-xs text-text-muted">{number.friendly_name || "-"}</div>
                      <button type="button" disabled={connectedLoading || outboundSaving !== ""}
                        onClick={() => void setOutboundEnabled("number",number.phone_number,!number.outbound_number_enabled)}
                        className="mt-1 rounded border border-border px-2 py-1 text-xs hover:bg-bg-subtle disabled:opacity-40">
                        {number.outbound_number_enabled ? "Disable outbound" : "Enable outbound"}
                      </button>
                      {(number.provider==="telnyx"||number.provider==="twilio")?<button type="button" className="mt-1 rounded border border-border px-2 py-1 text-xs" onClick={()=>setOutboundTransportDialog({provider:number.provider,connection:number.carrier_connection_id,number:number.phone_number})}>Outbound · {number.outbound_transport?.transport==="sip_direct"?"SIP":"Voice API"}</button>:null}
                      {number.provider === "telnyx" && number.route?.enabled && number.route.inbound_transport === "sip_direct" &&
                        <ExternalForwarding key={number.route.id} route={number.route.id}
                          configured={Boolean(number.route.external_forwarding_application)}
                          request={body => postJSON(endpoint("/numbers/external-forwarding"),body)}
                          refresh={()=>loadConnected(true)}/>}
                      {number.outbound_disabled_reason ? <div className="text-xs text-warn">Outbound disabled by policy</div> : null}

                      <div className="truncate font-mono text-xs text-text-dim" title={number.provider_number_id}>{compactId(number.provider_number_id || "")}</div>
                    </div>
                    <div className="min-w-0">
                      <div className="truncate capitalize">{number.provider}</div>
                      <div className="truncate text-xs text-text-dim">{number.carrier_status || "owned"}</div>
                    </div>
                    <div className="truncate text-xs text-text-muted">{(number.capabilities ?? []).length > 0 ? number.capabilities!.join(", ") : "-"}</div>
                    <div className="min-w-0">
                      {number.route ? (
                        <>
                          <div className="truncate font-mono text-xs" title={number.route.id}>{compactId(number.route.id)}</div>
                          <div className="mt-1 flex items-center gap-1.5">
                            <span className={`inline-flex rounded border px-2 py-0.5 text-xs ${number.route.enabled ? "border-success/30 bg-success/10 text-success" : "border-border bg-bg-subtle text-text-muted"}`}>
                              {number.route.enabled ? "Enabled" : "Disabled"}
                            </span>
                            {(
                              <button
                                type="button"
                                disabled={routeSaving === number.route.id}
                                onClick={() => void disableRoute(number)}
                                className="h-7 shrink-0 whitespace-nowrap rounded border border-border px-2 text-xs hover:bg-bg-subtle disabled:opacity-40"
                              >
                                {number.route.enabled ? "Disable inbound" : "Enable inbound"}
                              </button>
                            )}
                          </div>
                        </>
                      ) : (
                        <div className="flex min-w-0 flex-col gap-1">
                          <span className="text-xs text-text-muted">Not routed</span>
                          {agents.length > 0 ? (
                            <select
                              aria-label={`Agent for ${number.phone_number}`}
                              value={routeDraft(number).agent_id}
                              onChange={(event) => updateRouteDraft(number, { agent_id: event.target.value })}
                              disabled={routeSaving === number.phone_number}
                              className="h-8 min-w-0 rounded border border-border bg-bg px-2 text-xs"
                            >
                              {routeDraft(number).answer_mode === "human_browser" && <option value="">No agent</option>}
                              {agents.map((agent) => (
                                <option key={agent.id} value={String(agent.id)}>{agent.name || `Agent ${agent.id}`}</option>
                              ))}
                            </select>
                          ) : (
                            <input
                              aria-label={`Agent id for ${number.phone_number}`}
                              value={routeDraft(number).agent_id}
                              onChange={(event) => updateRouteDraft(number, { agent_id: event.target.value })}
                              placeholder="Agent ID"
                              inputMode="numeric"
                              disabled={routeSaving === number.phone_number}
                              className="h-8 min-w-0 rounded border border-border bg-bg px-2 text-xs"
                            />
                          )}
                          <div className="flex items-center gap-1.5">
                            <select
                              aria-label={`Answer mode for ${number.phone_number}`}
                              value={routeDraft(number).answer_mode}
                              onChange={(event) => updateRouteDraft(number, { answer_mode: event.target.value })}
                              disabled={routeSaving === number.phone_number}
                              className="h-8 min-w-0 flex-1 rounded border border-border bg-bg px-2 text-xs"
                            >
                              <option value="agent">Agent decides</option>
                              <option value="human_browser">Ring in browser</option>
                            </select>
                            <button
                              type="button"
                              disabled={routeSaving === number.phone_number}
                              onClick={() => void createRoute(number)}
                              className="h-8 shrink-0 rounded border border-border px-2 text-xs hover:bg-bg-subtle disabled:opacity-40"
                            >
                              Create route
                            </button>
                          </div>
                        </div>
                      )}
                    </div>
                    <div className="min-w-0">
                      {number.route ? (
                        <>
                          {number.route.agent_id ? (
                            <>
                              <div className="truncate">{number.route.agent_name || `Agent ${number.route.agent_id}`}</div>
                              <div className="truncate text-xs text-text-dim">ID {number.route.agent_id}</div>
                            </>
                          ) : <div className="truncate text-text-muted">No agent</div>}
                        </>
                      ) : <span className="text-xs text-text-muted">-</span>}
                    </div>
                    <div className="min-w-0">
                      {number.route ? (
                        <div className="flex min-w-0 items-center gap-1.5">
                          <select
                            aria-label={`Inbound transport for ${number.phone_number}`}
                            value={transportDrafts[number.route.id] || number.route.inbound_transport || "programmable_websocket"}
                            onChange={(event) => setTransportDrafts((current) => ({ ...current, [number.route!.id]: event.target.value }))}
                            disabled={transportSaving === number.route.id}
                            className="h-8 min-w-0 flex-1 rounded border border-border bg-bg px-2 text-xs"
                          >
                            <option value="programmable_websocket" disabled={number.provider === "didww"}>Voice API</option>
                            {(number.provider === "twilio" || number.provider === "telnyx" || number.provider === "didww") ? (
                              <option value="sip_direct" disabled={!directSIP?.available && !directSIP?.ready}>Direct SIP</option>
                            ) : null}
                          </select>
                          <button
                            type="button"
                            onClick={() => void applyTransport(number)}
                            disabled={transportSaving === number.route.id
                              || ((transportDrafts[number.route.id] || number.route.inbound_transport) === number.route.inbound_transport
                                && (number.route.inbound_transport !== "sip_direct" || number.route.transport_configured))}
                            className="h-8 shrink-0 rounded border border-border px-2 text-xs hover:bg-bg-subtle disabled:opacity-40"
                          >
                            Apply
                          </button>
                          {(number.provider === "twilio" || number.provider === "telnyx" || number.provider === "didww") ? <button type="button" aria-label={`SIP media settings for ${number.phone_number}`} onClick={() => setSipSettings({route:number.route!.id,label:number.phone_number})} className="h-8 rounded border border-border px-2 text-xs">Media</button> : null}
                        </div>
                      ) : <span className="text-xs text-text-muted">-</span>}
                    </div>
                    <div className="min-w-0">
                      {number.route ? (
                        <>
                          <div className="truncate capitalize">{number.route.answer_mode.replaceAll("_", " ")}</div>
                          <div className="truncate text-xs text-text-dim">{number.route.voice || "Default voice"}</div>
                          <button
                            type="button"
                            disabled={answerModeSaving === number.route.id}
                            onClick={() => void toggleBrowserRinging(number)}
                            className="mt-1 h-7 rounded border border-border px-2 text-xs hover:bg-bg-subtle disabled:opacity-40"
                          >
                            {number.route.answer_mode === "human_browser" ? "Route to agent" : "Ring in browser"}
                          </button>
                        </>
                      ) : <span className="text-xs text-text-muted">-</span>}
                    </div>
                    <div className="min-w-0">
                      <div className="flex items-center justify-between gap-2 text-xs">
                        <span className="text-text-dim">Voice</span>
                        <span className={`rounded border px-1.5 py-0.5 ${healthClass(number.voice_webhook_status)}`}>{healthLabel(number.voice_webhook_status)}</span>
                      </div>
                      <div className="mt-1 flex items-center justify-between gap-2 text-xs">
                        <span className="text-text-dim">Events</span>
                        <span className={`rounded border px-1.5 py-0.5 ${healthClass(number.status_callback_status)}`}>{healthLabel(number.status_callback_status)}</span>
                      </div>
                      {number.verified_at ? <div className="mt-1 text-xs text-text-dim" title={number.verified_at}>Checked {new Date(number.verified_at).toLocaleTimeString()}</div> : null}
                      {number.health_message ? (
                        <div className="mt-1 truncate text-xs text-text-muted" title={number.health_message}>{number.health_message}</div>
                      ) : null}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>

        <section>
          <header className="border-b border-border px-4 py-3">
            <h2 className="mb-3 text-sm font-semibold">Find a number</h2>
            <div className="flex flex-wrap items-end gap-3">
              <AccountSelector connection={connection} accounts={accounts} disabled={purchasing}
                choose={next => { resetSearch(); choose(next); }}/>
              <label>
                <span className="block text-xs text-text-muted mb-1">Features</span>
                <select value={features} disabled={purchasing} onChange={event => { resetSearch(); setFeatures(event.target.value); }}
                  className="h-9 rounded border border-border bg-bg px-2 text-sm">
                  <option value="voice">Voice</option>
                  <option value="voice,sms">Voice + SMS</option>
                  <option value="sms">SMS</option>
                </select>
              </label>
              <label className="flex-1" style={{ minWidth: "12rem", maxWidth: "28rem" }}>
                <span className="block text-xs text-text-muted mb-1">Countries</span>
                <input
                  value={countries}
                  onChange={(event) => setCountries(event.target.value)}
                  placeholder="Two-letter codes, e.g. FR, DE"
                  className="h-9 w-full rounded border border-border bg-bg px-3 text-sm outline-none focus:border-text-dim"
                />
              </label>
              <label className="w-40">
                <span className="block text-xs text-text-muted mb-1">Number type</span>
                <select
                  value={numberType}
                  onChange={(event) => setNumberType(event.target.value)}
                  className="h-9 w-full rounded border border-border bg-bg px-2 text-sm outline-none focus:border-text-dim"
                >
                  <option value="local">Local</option>
                  <option value="mobile">Mobile</option>
                  <option value="national">National</option>
                  <option value="toll_free">Toll-free</option>
                  <option value="any">Any</option>
                </select>
              </label>
              <button
                type="button"
                onClick={search}
                disabled={!connection || loading || purchasing}
                className="h-9 px-4 rounded bg-accent text-bg text-sm font-medium disabled:opacity-50"
              >
                {loading ? "Searching..." : "Search"}
              </button>
              <div className="text-right text-xs text-text-muted" style={{ minWidth: "10rem" }}>
                <div>{provider ? `Carrier: ${provider} · #${connection}` : ""}</div>
                <div className="truncate">{status}</div>
              </div>
            </div>
          </header>

          {supportedTypes.length > 0 && numberType !== "any" && !supportedTypes.includes(numberType) ? (
            <div className="border-b border-warn/30 bg-warn/10 px-4 py-2 text-xs text-warn">
              {provider} supports {supportedTypes.join(", ")} number searches.
            </div>
          ) : null}
          {purchaseResult ? (
            <div className="border-b border-border px-4 py-3 text-sm">{purchaseResult}</div>
          ) : null}
          {offers.length === 0 ? (
            <div className="flex items-center justify-center px-6 text-center text-sm text-text-muted" style={{ minHeight: "14rem" }}>
              {status || "Search the selected account’s live number inventory."}
            </div>
          ) : (
            <div className="overflow-x-auto">
              <div style={{ minWidth: "64rem" }}>
                <div className="grid gap-3 px-4 py-2 border-b border-border text-xs uppercase tracking-normal text-text-dim" style={{ gridTemplateColumns: NUMBER_COLUMNS }}>
                  <div>Number</div>
                  <div>Country</div>
                  <div>Location</div>
                  <div>Monthly</div>
                  <div>Inbound</div>
                  <div>Setup</div>
                  <div>Requirement</div>
                  <div />
                </div>
                {offers.map((offer) => (
                  <div
                    key={`${offer.provider}-${offer.provider_resource_id || offer.provider_group_id || offer.phone_number}`}
                    className="grid gap-3 items-center px-4 py-3 border-b border-border/70 text-sm"
                    style={{ gridTemplateColumns: NUMBER_COLUMNS }}
                  >
                    <div className="font-medium truncate">{offer.phone_number || offer.friendly_name || "Number selected after order"}</div>
                    <div>
                      <div>{offer.country}</div>
                      <div className="text-xs text-text-dim">{offer.number_type.replace("_", " ")}</div>
                    </div>
                    <div className="min-w-0">
                      <div className="truncate">{[offer.locality, offer.region].filter(Boolean).join(", ") || "-"}</div>
                      <div className="truncate text-xs text-text-dim">{(offer.features ?? []).join(", ")}</div>
                    </div>
                    <div className="tabular-nums">{money(offer.monthly_price, offer.currency, "/mo")}</div>
                    <div className="tabular-nums">{money(offer.inbound_price, offer.currency, "/min")}</div>
                    <div className="tabular-nums">{money(offer.upfront_price, offer.currency)}</div>
                    <div className="truncate text-xs text-text-muted" title={offer.purchase_blocker || offer.address_requirement}>
                      {offer.purchase_blocker || (offer.compliance_required ? "compliance profile" : offer.address_requirement) || "none stated"}
                    </div>
                    <button
                      type="button"
                      onClick={() => review(offer)}
                      disabled={!offer.purchase_ready || purchasing}
                      title={offer.purchase_blocker || "Review purchase"}
                      className="h-8 px-3 rounded border border-border text-xs hover:bg-bg-subtle disabled:opacity-40"
                    >
                      Review
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>
      </main>

      {selected ? (
        <section className="shrink-0 border-t border-border bg-bg-subtle/40 px-4 py-3 flex flex-wrap items-center gap-4">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-semibold">Confirm purchase of {selected.phone_number || selected.friendly_name || "DIDWW number"} · {selected.provider} #{selected.carrier_connection_id}</div>
            <div className="mt-1 text-xs text-text-muted">
              {money(selected.monthly_price, selected.currency, "/month")}
              {selected.upfront_price ? ` + ${money(selected.upfront_price, selected.currency)} setup` : ""}
              {selected.inbound_price ? `; ${money(selected.inbound_price, selected.currency, "/minute inbound")}` : ""}
              {selected.address_requirement ? `; address requirement: ${selected.address_requirement}` : ""}
              {selected.recommended_compliance_name ? `; approved profile: ${selected.recommended_compliance_name}` : ""}
            </div>
            {selected.provider === "didww" && selected.compliance_required ? (
              <div className="mt-3 max-w-3xl rounded border border-warn/30 bg-warn/10 p-3 text-xs text-warn">
                DIDWW completes registration after the order allocates a DID. Confirm the order first; then create or select the identity and address and submit an approved verification for the allocated number.
              </div>
            ) : null}
            {selected.provider === "twilio" || selected.provider === "telnyx" ? (
              <div className="mt-3 grid max-w-3xl gap-3 md:grid-cols-2">
                {selected.provider === "twilio" ? <label>
                  <span className="mb-1 block text-xs text-text-muted">Address</span>
                  <select
                    value={addressSid}
                    onChange={(event) => setAddressSid(event.target.value)}
                    className="h-9 w-full rounded border border-border bg-bg px-2 text-sm outline-none focus:border-text-dim"
                  >
                    <option value="">{resourcesLoading ? "Loading addresses..." : "No address selected"}</option>
                    {addresses.map((address) => (
                      <option key={address.sid} value={address.sid}>
                        {address.friendly_name || address.customer_name || address.sid} ({address.iso_country || "--"})
                      </option>
                    ))}
                  </select>
                </label> : <div />}
                <label>
                  <span className="mb-1 block text-xs text-text-muted">Compliance profile</span>
                  <select
                    value={bundleSid}
                    onChange={(event) => setBundleSid(event.target.value)}
                    className="h-9 w-full rounded border border-border bg-bg px-2 text-sm outline-none focus:border-text-dim"
                  >
                      <option value="">{resourcesLoading ? "Loading profiles..." : "No profile selected"}</option>
                    {bundles.map((bundle) => (
                      <option key={bundle.sid} value={bundle.sid}>{bundle.friendly_name || bundle.sid}</option>
                    ))}
                  </select>
                </label>
              </div>
            ) : null}
          </div>
          <button
            type="button"
            onClick={() => { request.current++; setResourcesLoading(false); setSelected(null); }}
            disabled={purchasing}
            className="h-9 px-4 rounded border border-border text-sm disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            type="button"
            onClick={purchase}
            disabled={purchasing || resourcesLoading || Boolean(
              selected.provider === "twilio" &&
              ((selected.address_requirement && selected.address_requirement !== "none" && !/^AD[0-9a-fA-F]{32}$/.test(addressSid.trim())) ||
              (bundleSid.trim() && !/^BU[0-9a-fA-F]{32}$/.test(bundleSid.trim()))) ||
              ((selected.provider === "twilio" || selected.provider === "telnyx") && selected.compliance_required && !bundleSid.trim())
            )}
            className="h-9 px-4 rounded bg-error text-bg text-sm font-medium disabled:opacity-50"
          >
            {purchasing ? "Purchasing..." : "Confirm purchase"}
          </button>
        </section>
      ) : null}
      {outboundTransportDialog?<OutboundTransportDialog {...outboundTransportDialog} request={outboundTransportRequest} carrierRequest={carrierMediaRequest} profileRequest={sipAudioProfileRequest} onClose={()=>{setOutboundTransportDialog(undefined);void loadConnected(true)}}/>:null}
      {sipSettings ? <SIPMediaDialog routeId={sipSettings.route} label={sipSettings.label} request={mediaRequest} carrierRequest={carrierMediaRequest} profileRequest={sipAudioProfileRequest} onClose={() => setSipSettings(null)}/> : null}
    </div>
  );
}

function useAccountRequest(connection: number) {
  return useCallback(<T,>(url: string, body: Record<string, unknown>) =>
    postJSON<T>(url, {...body, carrier_connection_id: connection}), [connection]);
}

function AddressesView({ projectId, connection }: ResourceProps) {
  const postAccount = useAccountRequest(connection);
  const layout = usePanelWidth();
  const [addresses, setAddresses] = useState<ProviderAddress[]>([]);
  const [status, setStatus] = useState("");
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState({
    customer_name: "", friendly_name: "", street: "", street_secondary: "",
    city: "", region: "", postal_code: "", country: "", identity_id: "",
  });
  const endpoint = useCallback((path: string) => {
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : "";
    return `${API}${path}${query}`;
  }, [projectId]);
  const load = useCallback(async () => {
    try {
      const data = await postAccount<{ addresses?: ProviderAddress[] }>(endpoint("/numbers/addresses/list"), { limit: 500 });
      setAddresses(data.addresses ?? []);
      setStatus(`${data.addresses?.length ?? 0} addresses`);
    } catch (e) {
      setStatus((e as Error).message || "Could not load addresses");
    }
  }, [endpoint, postAccount]);
  useEffect(() => { void load(); }, [load]);

  const create = async (event: React.FormEvent) => {
    event.preventDefault();
    setSaving(true);
    try {
      await postAccount(endpoint("/numbers/addresses/create"), { ...form, auto_correct: true });
      setForm({ ...form, customer_name: "", friendly_name: "", street: "", street_secondary: "", city: "", region: "", postal_code: "", identity_id: "" });
      setStatus("Address created");
      await load();
    } catch (e) {
      setStatus((e as Error).message || "Address creation failed");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div
      ref={layout.ref}
      className="h-full min-h-0 grid bg-bg text-text"
      style={{ gridTemplateColumns: layout.width >= 900 ? "minmax(0,1fr) 22rem" : "minmax(0,1fr)" }}
    >
      <section
        className="min-h-0 min-w-0 overflow-auto border-r border-b border-border"
        style={{ borderRightWidth: layout.width >= 900 ? 1 : 0, borderBottomWidth: layout.width >= 900 ? 0 : 1 }}
      >
        <header className="h-12 px-4 border-b border-border flex items-center justify-between gap-3">
          <h2 className="text-sm font-semibold">Provider addresses</h2>
          <span className="truncate text-xs text-text-muted">{status}</span>
        </header>
        <div style={{ minWidth: "48rem" }}>
          <div className="grid gap-3 px-4 py-2 border-b border-border text-xs uppercase tracking-normal text-text-dim" style={{ gridTemplateColumns: ADDRESS_COLUMNS }}>
            <div>Name</div><div>Address</div><div>Country</div><div>Validation</div><div>SID</div>
          </div>
          {addresses.map((address) => (
            <div key={address.sid} className="grid gap-3 px-4 py-3 border-b border-border/70 text-sm" style={{ gridTemplateColumns: ADDRESS_COLUMNS }}>
              <div className="truncate">{address.friendly_name || address.customer_name || "-"}</div>
              <div className="truncate text-text-muted">{[address.street, address.city, address.region, address.postal_code].filter(Boolean).join(", ")}</div>
              <div>{address.iso_country || "-"}</div>
              <div>{address.validated ? "Validated" : address.verified ? "Verified" : "Unverified"}</div>
              <div className="truncate font-mono text-xs">{address.sid}</div>
            </div>
          ))}
          {addresses.length === 0 ? <div className="p-8 text-center text-sm text-text-muted">No addresses</div> : null}
        </div>
      </section>
      <form onSubmit={create} className="min-h-0 overflow-auto p-4 space-y-3">
        <h2 className="text-sm font-semibold">New address</h2>
        <Field label="Person or business name" value={form.customer_name} onChange={(value) => setForm({ ...form, customer_name: value })} required />
        <Field label="Label" value={form.friendly_name} onChange={(value) => setForm({ ...form, friendly_name: value })} />
        <Field label="Street" value={form.street} onChange={(value) => setForm({ ...form, street: value })} required />
        <Field label="Street secondary" value={form.street_secondary} onChange={(value) => setForm({ ...form, street_secondary: value })} />
        <div className="grid grid-cols-2 gap-3">
          <Field label="City" value={form.city} onChange={(value) => setForm({ ...form, city: value })} required />
          <Field label="Region" value={form.region} onChange={(value) => setForm({ ...form, region: value })} required />
        </div>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Postal code" value={form.postal_code} onChange={(value) => setForm({ ...form, postal_code: value })} required />
          <Field label="Country" value={form.country} onChange={(value) => setForm({ ...form, country: value.toUpperCase().slice(0, 2) })} required />
        </div>
        <Field label="DIDWW identity ID (when required)" value={form.identity_id} onChange={(value) => setForm({ ...form, identity_id: value })} />
        <button type="submit" disabled={saving} className="h-9 w-full rounded bg-accent text-bg text-sm font-medium disabled:opacity-50">
          {saving ? "Creating..." : "Create address"}
        </button>
      </form>
    </div>
  );
}

interface BundleDetails {
  bundle?: RegulatoryBundle;
  regulation?: Record<string, unknown>;
  items?: Array<Record<string, unknown>>;
}

function BundlesView({ projectId, connection }: ResourceProps) {
  const postAccount = useAccountRequest(connection);
  const layout = usePanelWidth();
  const [bundles, setBundles] = useState<RegulatoryBundle[]>([]);
  const [provider, setProvider] = useState("");
  const [selected, setSelected] = useState<BundleDetails | null>(null);
  const [requirements, setRequirements] = useState<unknown>(null);
  const [result, setResult] = useState<unknown>(null);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);
  const [bundleForm, setBundleForm] = useState({
    country: "FR", number_type: "local", end_user_type: "business", friendly_name: "", email: "",
  });
  const [identityForm, setIdentityForm] = useState({ first_name: "", last_name: "", company_reg_number: "", vat_id: "", phone_number: "" });
  const [proofForm, setProofForm] = useState({ entity: "identity", entity_id: "", proof_type_id: "", file_ids: "" });
  const [verificationForm, setVerificationForm] = useState({ address_id: "", did_id: "", service_description: "French voice number" });
  const [itemForm, setItemForm] = useState({ kind: "end_user", friendly_name: "", type: "individual", attributes: "{}", requirement_id: "", field_value: "" });
  const [itemFile, setItemFile] = useState<File | null>(null);
  const endpoint = useCallback((path: string) => {
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : "";
    return `${API}${path}${query}`;
  }, [projectId]);
  const load = useCallback(async () => {
    try {
      const data = await postAccount<{ provider?: string; profiles?: RegulatoryBundle[]; bundles?: RegulatoryBundle[] }>(endpoint("/numbers/regulatory/bundles/list"), { limit: 500 });
      const profiles = data.profiles ?? data.bundles ?? [];
      setProvider(data.provider ?? "");
      setBundles(profiles);
      setStatus(`${profiles.length} profiles`);
    } catch (e) {
      setStatus((e as Error).message || "Could not load bundles");
    }
  }, [endpoint, postAccount]);
  useEffect(() => { void load(); }, [load]);

  const inspect = async (bundleSid: string, resourceKind: RegulatoryBundle["resource_kind"] = "verification", preserveResult = false) => {
    setBusy(true);
    try {
      const data = await postAccount<BundleDetails>(endpoint("/numbers/regulatory/bundles/get"), { compliance_id: bundleSid, ...(resourceKind ? { resource_kind: resourceKind } : {}) });
      setSelected(data);
      if (!preserveResult) setResult(null);
    } catch (e) {
      setStatus((e as Error).message || "Could not load bundle");
    } finally {
      setBusy(false);
    }
  };
  const discover = async () => {
    setBusy(true);
    try {
      const data = await postAccount(endpoint("/numbers/regulatory/requirements"), bundleForm);
      setRequirements(data);
      setStatus("Requirements loaded");
    } catch (e) {
      setStatus((e as Error).message || "Requirement lookup failed");
    } finally {
      setBusy(false);
    }
  };
  const createBundle = async (event: React.FormEvent) => {
    event.preventDefault();
    setBusy(true);
    try {
      const didww = provider === "didww";
      let data: { bundle?: RegulatoryBundle };
      if (didww) {
        await postAccount<{ profile?: RegulatoryBundle; identity?: Record<string, unknown> }>(endpoint("/numbers/identities/create"), {
          identity_type: bundleForm.end_user_type === "business" ? "business" : "personal",
          country: bundleForm.country,
          company_name: bundleForm.friendly_name,
          contact_email: bundleForm.email,
          description: bundleForm.friendly_name,
          ...identityForm,
        });
        data = {};
      } else {
        data = await postAccount<{ bundle?: RegulatoryBundle }>(endpoint("/numbers/regulatory/bundles/create"), bundleForm);
      }
      setStatus(didww ? "DIDWW identity created; add the required proofs and regulatory address" : "Compliance profile created");
      await load();
      if (!didww && data.bundle?.sid) await inspect(data.bundle.sid);
    } catch (e) {
      setStatus((e as Error).message || "Bundle creation failed");
    } finally {
      setBusy(false);
    }
  };
  const addItem = async (event: React.FormEvent) => {
    event.preventDefault();
    const bundleSid = selected?.bundle?.sid;
    if (selected?.bundle?.resource_kind === "identity") {
      setStatus("Select an address verification to add the allocated DID and supporting documents");
      return;
    }
    if (!bundleSid) return;
    let attributes: Record<string, unknown>;
    try {
      attributes = JSON.parse(itemForm.attributes) as Record<string, unknown>;
    } catch {
      setStatus("Attributes must be valid JSON");
      return;
    }
    setBusy(true);
    try {
      const body: Record<string, unknown> = { compliance_id: bundleSid, ...itemForm, attributes };
      if (itemFile) {
        body.file = await readAsDataURL(itemFile);
        body.file_name = itemFile.name;
      }
      const data = await postAccount(endpoint("/numbers/regulatory/bundles/items/create"), body);
      setResult(data);
      setStatus("Compliance requirement assigned");
      setItemFile(null);
      await inspect(bundleSid, selected?.bundle?.resource_kind, true);
    } catch (e) {
      setStatus((e as Error).message || "Item creation failed");
    } finally {
      setBusy(false);
    }
  };
  const uploadDIDWWProof = async (event: React.FormEvent) => {
    event.preventDefault();
    const entityID = proofForm.entity_id.trim() || (proofForm.entity === "identity" && selected?.bundle?.resource_kind === "identity" ? selected.bundle.sid : "");
    if (!entityID || !proofForm.proof_type_id.trim() || (!itemFile && !proofForm.file_ids.trim())) {
      setStatus("Select an identity or address, proof type, and document");
      return;
    }
    if (itemFile && itemFile.size > 5 * 1024 * 1024) { setStatus("Document must be at most 5 MB"); return; }
    setBusy(true);
    try {
      const data = await postAccount(endpoint("/numbers/regulatory/bundles/items/create"), {
        kind: "document", [proofForm.entity === "identity" ? "identity_id" : "address_id"]: entityID,
        proof_type_id: proofForm.proof_type_id.trim(),
        ...(itemFile ? { file: await readAsDataURL(itemFile), file_name: itemFile.name } : { file_ids: proofForm.file_ids.split(/[\s,]+/).filter(Boolean) }),
      });
      setResult(data);
      setStatus("Document encrypted and proof attached");
      setItemFile(null);
      if (selected?.bundle) await inspect(selected.bundle.sid, selected.bundle.resource_kind, true);
    } catch (e) { setStatus((e as Error).message || "Proof attachment failed"); }
    finally { setBusy(false); }
  };
  const createDIDWWVerification = async (event: React.FormEvent) => {
    event.preventDefault();
    const didIDs = verificationForm.did_id.split(/[\s,]+/).map((value) => value.trim()).filter(Boolean);
    if (!verificationForm.address_id.trim() || didIDs.length === 0) {
      setStatus("Address ID and allocated DID ID are required");
      return;
    }
    setBusy(true);
    try {
      await postAccount(endpoint("/numbers/regulatory/bundles/items/create"), {
        address_id: verificationForm.address_id.trim(),
        did_ids: didIDs,
        service_description: verificationForm.service_description.trim() || "French voice number",
      });
      setStatus("DIDWW address verification created; wait for provider approval");
      setVerificationForm({ ...verificationForm, address_id: "", did_id: "" });
      await load();
    } catch (e) {
      setStatus((e as Error).message || "DIDWW verification creation failed");
    } finally {
      setBusy(false);
    }
  };
  const bundleAction = async (action: "evaluate" | "submit") => {
    const bundleSid = selected?.bundle?.sid;
    if (!bundleSid || selected?.bundle?.resource_kind === "identity") return;
    setBusy(true);
    try {
      const data = await postAccount(endpoint(`/numbers/regulatory/bundles/${action}`), { compliance_id: bundleSid });
      setResult(data);
      setStatus(action === "submit" ? "Submission processed" : "Evaluation complete");
      await inspect(bundleSid, selected?.bundle?.resource_kind, true);
    } catch (e) {
      setStatus((e as Error).message || `${action} failed`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      ref={layout.ref}
      className="h-full min-h-0 grid bg-bg text-text"
      style={{ gridTemplateColumns: layout.width >= 1200 ? "20rem minmax(0,1fr) 22rem" : "minmax(0,1fr)" }}
    >
      <section className="min-h-0 overflow-auto border-r border-border">
        <header className="h-12 px-4 border-b border-border flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">Compliance profiles</h2>
          <span className="truncate text-xs text-text-muted">{status}</span>
        </header>
        {bundles.map((bundle) => (
          <button key={`${bundle.resource_kind ?? "verification"}:${bundle.sid}`} type="button" onClick={() => inspect(bundle.sid, bundle.resource_kind)} className={`w-full px-4 py-3 text-left border-b border-border/70 hover:bg-bg-subtle ${selected?.bundle?.sid === bundle.sid ? "bg-bg-subtle" : ""}`}>
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-sm font-medium">{bundle.friendly_name || bundle.sid}</span>
              <span className="shrink-0 text-xs text-text-muted">{bundle.status || "unknown"}</span>
            </div>
            <div className="mt-1 truncate font-mono text-xs text-text-dim">{bundle.sid}</div>
          </button>
        ))}
      </section>

      <section className="min-h-0 overflow-auto border-r border-border">
        {selected?.bundle ? (
          <div>
            <header className="px-4 py-3 border-b border-border flex flex-wrap items-center gap-3">
              <div className="min-w-0 flex-1">
                <h2 className="truncate text-sm font-semibold">{selected.bundle.friendly_name || selected.bundle.sid}</h2>
                <div className="mt-1 truncate font-mono text-xs text-text-dim">{selected.bundle.sid}</div>
              </div>
              <span className="rounded border border-border px-2 py-1 text-xs">{selected.bundle.status || "unknown"}</span>
              <button type="button" disabled={busy || selected.bundle.resource_kind === "identity"} onClick={() => bundleAction("evaluate")} className="h-8 px-3 rounded border border-border text-xs disabled:opacity-50">Evaluate</button>
              <button type="button" disabled={busy || selected.bundle.resource_kind === "identity" || selected.bundle.status !== "draft"} onClick={() => bundleAction("submit")} className="h-8 px-3 rounded bg-accent text-bg text-xs font-medium disabled:opacity-50">Submit</button>
            </header>
            <div className="grid lg:grid-cols-2">
              <section className="p-4 border-b lg:border-r border-border">
                <h3 className="mb-2 text-xs font-semibold uppercase text-text-dim">Requirements</h3>
                <pre className="max-h-80 overflow-auto whitespace-pre-wrap text-xs leading-5 text-text-muted">{JSON.stringify(selected.regulation ?? {}, null, 2)}</pre>
              </section>
              <section className="p-4 border-b border-border">
                <h3 className="mb-2 text-xs font-semibold uppercase text-text-dim">Assigned values</h3>
                <pre className="max-h-80 overflow-auto whitespace-pre-wrap text-xs leading-5 text-text-muted">{JSON.stringify(selected.items ?? [], null, 2)}</pre>
              </section>
            </div>
            {result ? (
              <section className="p-4 border-b border-border">
                <h3 className="mb-2 text-xs font-semibold uppercase text-text-dim">Latest result</h3>
                <pre className="max-h-80 overflow-auto whitespace-pre-wrap text-xs leading-5 text-text-muted">{JSON.stringify(result, null, 2)}</pre>
              </section>
            ) : null}
            {provider === "didww" ? (
              <div className="m-4 rounded border border-warn/30 bg-warn/10 p-3 text-xs text-warn">
                Attach the required proofs to the identity and address below. Once the DID is allocated, submit its address verification and wait for provider approval.
              </div>
            ) : <form onSubmit={addItem} className="p-4 space-y-3">
              <h3 className="text-sm font-semibold">Set requirement</h3>
              {provider === "telnyx" ? (
                <div className="grid md:grid-cols-2 gap-3">
                  <Field label="Requirement ID" value={itemForm.requirement_id} onChange={(value) => setItemForm({ ...itemForm, requirement_id: value })} required />
                  <Field label="Field value" value={itemForm.field_value} onChange={(value) => setItemForm({ ...itemForm, field_value: value })} />
                </div>
              ) : null}
              {provider !== "telnyx" ? <>
              <div className="grid md:grid-cols-3 gap-3">
                <label className="block">
                  <span className="mb-1 block text-xs text-text-muted">Kind</span>
                  <select value={itemForm.kind} onChange={(event) => setItemForm({ ...itemForm, kind: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm">
                    <option value="end_user">End user</option><option value="document">Document</option>
                  </select>
                </label>
                <Field label="Name" value={itemForm.friendly_name} onChange={(value) => setItemForm({ ...itemForm, friendly_name: value })} required />
                <Field label="Type" value={itemForm.type} onChange={(value) => setItemForm({ ...itemForm, type: value })} required />
              </div>
              <label className="block">
                <span className="mb-1 block text-xs text-text-muted">Attributes JSON</span>
                <textarea value={itemForm.attributes} onChange={(event) => setItemForm({ ...itemForm, attributes: event.target.value })} rows={5} className="w-full resize-y rounded border border-border bg-bg px-3 py-2 font-mono text-xs outline-none focus:border-text-dim" />
              </label>
              </> : null}
              {provider === "telnyx" || itemForm.kind === "document" ? (
                <input type="file" accept="image/jpeg,image/png,application/pdf" onChange={(event) => setItemFile(event.target.files?.[0] ?? null)} className="block w-full text-xs text-text-muted file:mr-3 file:h-8 file:rounded file:border file:border-border file:bg-bg file:px-3 file:text-xs file:text-text" />
              ) : null}
              <button type="submit" disabled={busy} className="h-9 px-4 rounded bg-accent text-bg text-sm font-medium disabled:opacity-50">Create and assign</button>
            </form>}
          </div>
        ) : <div className="h-full flex items-center justify-center text-sm text-text-muted" style={{ minHeight: "18rem" }}>Select a compliance profile</div>}
      </section>

      <form onSubmit={createBundle} className="min-h-0 overflow-auto p-4 space-y-3">
        <h2 className="text-sm font-semibold">New compliance profile</h2>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Country" value={bundleForm.country} onChange={(value) => setBundleForm({ ...bundleForm, country: value.toUpperCase().slice(0, 2) })} required />
          <label className="block">
            <span className="mb-1 block text-xs text-text-muted">Number type</span>
            <select value={bundleForm.number_type} onChange={(event) => setBundleForm({ ...bundleForm, number_type: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm">
              <option value="local">Local</option><option value="mobile">Mobile</option><option value="national">National</option><option value="toll_free">Toll-free</option>
            </select>
          </label>
        </div>
        <label className="block">
          <span className="mb-1 block text-xs text-text-muted">End user</span>
          <select value={bundleForm.end_user_type} onChange={(event) => setBundleForm({ ...bundleForm, end_user_type: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm">
            <option value="individual">Individual</option><option value="business">Business</option>
          </select>
        </label>
        <Field label="Name" value={bundleForm.friendly_name} onChange={(value) => setBundleForm({ ...bundleForm, friendly_name: value })} required />
        {provider === "didww" ? <>
          {bundleForm.end_user_type === "business" ? <>
            <Field label="Business registration number" value={identityForm.company_reg_number} onChange={(value) => setIdentityForm({ ...identityForm, company_reg_number: value })} />
            <Field label="VAT ID" value={identityForm.vat_id} onChange={(value) => setIdentityForm({ ...identityForm, vat_id: value })} />
          </> : null}
          <Field label="First name / contact" value={identityForm.first_name} onChange={(value) => setIdentityForm({ ...identityForm, first_name: value })} required={bundleForm.end_user_type === "individual"} />
          <Field label="Last name / contact" value={identityForm.last_name} onChange={(value) => setIdentityForm({ ...identityForm, last_name: value })} required={bundleForm.end_user_type === "individual"} />
          <Field label="Contact phone" value={identityForm.phone_number} onChange={(value) => setIdentityForm({ ...identityForm, phone_number: value })} />
        </> : null}
        {provider !== "telnyx" ? <Field label="Status email" value={bundleForm.email} onChange={(value) => setBundleForm({ ...bundleForm, email: value })} type="email" required /> : null}
        <div className="grid grid-cols-2 gap-2">
          <button type="button" onClick={discover} disabled={busy} className="h-9 rounded border border-border text-sm disabled:opacity-50">Requirements</button>
          <button type="submit" disabled={busy} className="h-9 rounded bg-accent text-bg text-sm font-medium disabled:opacity-50">Create profile</button>
        </div>
        {requirements ? <pre className="overflow-auto whitespace-pre-wrap border-t border-border pt-3 text-xs leading-5 text-text-muted" style={{ maxHeight: "30rem" }}>{JSON.stringify(requirements, null, 2)}</pre> : null}
      </form>
      {provider === "didww" ? <form onSubmit={uploadDIDWWProof} className="border-t border-border p-4 space-y-3">
        <h2 className="text-sm font-semibold">Attach regulatory document</h2>
        <p className="text-xs text-text-muted">Use a proof type from Requirements. Documents are encrypted with DIDWW's public keys before upload. PDF, JPEG or PNG, up to 5 MB.</p>
        <label className="block"><span className="mb-1 block text-xs text-text-muted">Attach to</span>
          <select value={proofForm.entity} onChange={(event) => setProofForm({ ...proofForm, entity: event.target.value, entity_id: "" })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm">
            <option value="identity">Identity</option><option value="address">Address</option>
          </select>
        </label>
        <Field label="Identity or address ID" value={proofForm.entity_id || (proofForm.entity === "identity" && selected?.bundle?.resource_kind === "identity" ? selected.bundle.sid : "")} onChange={(value) => setProofForm({ ...proofForm, entity_id: value })} required />
        <Field label="Proof type ID from Requirements" value={proofForm.proof_type_id} onChange={(value) => setProofForm({ ...proofForm, proof_type_id: value })} required />
        <input type="file" accept="image/jpeg,image/png,application/pdf" onChange={(event) => { setItemFile(event.target.files?.[0] ?? null); setProofForm({ ...proofForm, file_ids: "" }); }} className="block w-full text-xs" />
        <Field label="Or reuse encrypted file ID(s)" value={proofForm.file_ids} onChange={(value) => { setProofForm({ ...proofForm, file_ids: value }); setItemFile(null); }} />
        <button type="submit" disabled={busy} className="h-9 w-full rounded bg-accent text-bg text-sm font-medium disabled:opacity-50">Attach proof</button>
      </form> : null}
      {provider === "didww" ? (
        <form onSubmit={createDIDWWVerification} className="min-h-0 overflow-auto border-t border-border p-4 space-y-3">
          <h2 className="text-sm font-semibold">New DIDWW address verification</h2>
          <p className="text-xs text-text-muted">Create this after the order allocates a DID and the French address is linked to the business identity.</p>
          <Field label="Address ID" value={verificationForm.address_id} onChange={(value) => setVerificationForm({ ...verificationForm, address_id: value })} required />
          <Field label="Allocated DID ID(s)" value={verificationForm.did_id} onChange={(value) => setVerificationForm({ ...verificationForm, did_id: value })} required />
          <Field label="Service description" value={verificationForm.service_description} onChange={(value) => setVerificationForm({ ...verificationForm, service_description: value })} required />
          <button type="submit" disabled={busy} className="h-9 w-full rounded bg-accent text-bg text-sm font-medium disabled:opacity-50">{busy ? "Creating..." : "Create verification"}</button>
        </form>
      ) : null}
    </div>
  );
}

function Field({ label, value, onChange, required, type = "text" }: { label: string; value: string; onChange: (value: string) => void; required?: boolean; type?: string }) {
  return (
    <label className="block min-w-0">
      <span className="mb-1 block text-xs text-text-muted">{label}</span>
      <input type={type} value={value} required={required} onChange={(event) => onChange(event.target.value)} className="h-9 w-full rounded border border-border bg-bg px-3 text-sm outline-none focus:border-text-dim" />
    </label>
  );
}

function readAsDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result || ""));
    reader.onerror = () => reject(reader.error || new Error("Could not read file"));
    reader.readAsDataURL(file);
  });
}

interface RoutingNode {
  id: string;
  type: string;
  label?: string;
  next?: string;
  branches?: Record<string, string>;
  config?: Record<string, unknown>;
}

interface RoutingDraft { entry: string; nodes: RoutingNode[]; transfer_policy?: Record<string,unknown> }
interface RoutingFlow {
  id: string;
  name: string;
  description?: string;
  draft: RoutingDraft;
  published_version_id?: string;
  generated?: boolean;
  updated_at?: string;
}
interface RoutingDestination {
  id: string;
  name: string;
  kind: "browser" | "agent" | "ai" | "pstn" | "sip" | "voicemail";
  config: Record<string, unknown>;
  enabled: boolean;
}
interface RingMember { destination_id: string; enabled: boolean; position?: number; priority?: number; weight?: number; timeout_sec?: number }
interface RoutingGroup { id: string; name: string; strategy: string; timeout_sec: number; members: RingMember[]; enabled: boolean }
interface RoutingRoute { id: string; phone_number: string; carrier?: string; recording_mode?: string; flow_id?: string; published_flow_version_id?: string; routing_variables?: Record<string, unknown>; enabled: boolean }
interface RoutingSnapshot { flows: RoutingFlow[]; destinations: RoutingDestination[]; ring_groups: RoutingGroup[]; routes: RoutingRoute[]; node_types: string[]; queues?: CallQueue[] }
interface RoutingSimulation { valid: boolean; errors?: string[]; trace?: Array<{ node_id: string; node_type: string; label?: string; outcome: string; next?: string; policies?: Array<{ event: string; source: string; outcome: string; rule?: number; reason?: string }> }>; destination_id?: string; ring_group_id?: string; terminal_type?: string }
interface RoutingBulkValidation { valid: boolean; errors?: string[]; numbers: Array<{ route_id: string; phone_number?: string; carrier?: string; valid: boolean; errors?: string[] }> }

const NODE_LABELS: Record<string, string> = {
  branch: "Decision", decision: "Adviser selection", announcement: "Announcement", schedule: "Business hours", caller_match: "Caller rule",
  dtmf_menu: "Keypad menu", destination: "Destination", ring_group: "Ring group", queue: "Queue",
  voicemail: "Voicemail", reject: "Reject", hangup: "Hang up",
};

const GUIDED_ROUTE_OPTIONS: Array<{ id: GuidedRouteKind; title: string; description: string }> = [
  { id: "browser", title: GUIDED_TITLES.browser, description: "Notify signed-in operators and let the first person answer." },
  { id: "team", title: GUIDED_TITLES.team, description: "Ring several saved destinations together or in order." },
  { id: "ai", title: GUIDED_TITLES.ai, description: "Let an Apteva agent answer immediately with your instructions." },
  { id: "menu", title: GUIDED_TITLES.menu, description: "Ask callers to press a key and route each choice." },
  { id: "hours", title: GUIDED_TITLES.hours, description: "Route calls during opening hours and close the line afterwards." },
];

function routingFlowSummary(flow?: RoutingFlow) {
  if (!flow) return "No routing is active";
  const nodes = flow.draft?.nodes || [];
  if (nodes.some((node) => node.type === "dtmf_menu")) return "Phone menu";
  if (nodes.some((node) => node.type === "schedule")) return "Business hours";
  if (nodes.some((node) => node.type === "ring_group")) return "Team ringing";
  if (nodes.some((node) => node.type === "destination")) return "Direct routing";
  return flow.name || "Custom routing";
}

function GuidedRoutingView({ projectId, onOpenNumbers, onOpenAdvanced }: Pick<NativePanelProps,"projectId"> & { onOpenNumbers: () => void; onOpenAdvanced: () => void }) {
  const [snapshot, setSnapshot] = useState<RoutingSnapshot>({ flows: [], destinations: [], ring_groups: [], routes: [], node_types: [] });
  const [routeIds, setRouteIds] = useState<string[]>([]);
  const [kind, setKind] = useState<GuidedRouteKind>("browser");
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [status, setStatusLine] = useState<{ text: string; ok: boolean } | null>(null);
  const setStatus = useCallback((text: string, ok = false) => setStatusLine(text ? { text, ok } : null), []);
  const [browserName, setBrowserName] = useState("Browser operators");
  const [aiDestination, setAIDestination] = useState("");
  const [aiAgentID, setAIAgentID] = useState("");
  const [aiDirective, setAIDirective] = useState("Answer the call naturally, identify how you can help, and escalate when needed.");
  const [teamMembers, setTeamMembers] = useState<string[]>(["__browser__"]);
  const [teamStrategy, setTeamStrategy] = useState("simultaneous");
  const [menuPrompt, setMenuPrompt] = useState("Press 1 for sales, or 2 for support.");
  const [menuOne, setMenuOne] = useState("__browser__");
  const [menuTwo, setMenuTwo] = useState("__browser__");
  const [openAt, setOpenAt] = useState("09:00");
  const [closeAt, setCloseAt] = useState("18:00");
  const [timezone, setTimezone] = useState("Europe/Paris");
  const [hoursDestination, setHoursDestination] = useState("__browser__");
  const [managedFlowId, setManagedFlowId] = useState("");
  const [managedRouteIds, setManagedRouteIds] = useState<string[]>([]);
  const [numberVariables, setNumberVariables] = useState({ alias: "", brand: "", locale: "", timezone: "", greeting: "", tags: "", recording_mode: "inherit" });

  const api = useCallback((path: string) => `${API}${path}${projectId ? `?project_id=${encodeURIComponent(projectId)}` : ""}`, [projectId]);
  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await fetch(api("/routing/snapshot"), { credentials: "same-origin" });
      if (!response.ok) throw new Error(await response.text());
      const data = await response.json() as RoutingSnapshot;
      setSnapshot(data);
      setRouteIds((current) => {
        const retained = current.filter((id) => data.routes.some((route) => route.id === id));
        return retained.length ? retained : (data.routes[0] ? [data.routes[0].id] : []);
      });
    } catch (error) {
      setStatus((error as Error).message || "Could not load call routing");
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load]);

  const selectedRoutes = snapshot.routes.filter((route) => routeIds.includes(route.id));
  const selectedRoute = selectedRoutes[0];
  const publishedFlows = snapshot.flows.filter((flow) => flow.published_version_id);
  const selectableDestinations = snapshot.destinations.filter((destination) => destination.enabled && ["browser", "agent", "ai", "pstn", "sip"].includes(destination.kind));
  const selectedLabel = selectedRoutes.length === 1 ? selectedRoutes[0].phone_number : `${selectedRoutes.length} numbers`;

  useEffect(() => {
    if (selectedRoutes.length !== 1) {
      setNumberVariables({ alias: "", brand: "", locale: "", timezone: "", greeting: "", tags: "", recording_mode: "inherit" });
      return;
    }
    const variables = selectedRoutes[0].routing_variables || {};
    setNumberVariables({
      alias: String(variables.alias || ""), brand: String(variables.brand || ""), locale: String(variables.locale || ""),
      timezone: String(variables.timezone || ""), greeting: String(variables.greeting || ""),
      tags: Array.isArray(variables.tags) ? variables.tags.join(", ") : String(variables.tags || ""),
      recording_mode: String(variables.recording_mode || selectedRoutes[0].recording_mode || "inherit"),
    });
  }, [routeIds.join("|"), snapshot.routes]);

  const ensureBrowserDestination = async () => {
    const existing = snapshot.destinations.find((destination) => destination.enabled && destination.kind === "browser");
    if (existing) return existing.id;
    const created = await postJSON<RoutingDestination>(api("/routing/destinations/save"), { name: browserName.trim() || "Browser operators", kind: "browser", config: {}, enabled: true });
    return created.id;
  };

  const resolveDestination = async (id: string) => id === "__browser__" || !id ? ensureBrowserDestination() : id;

  const buildDefinition = async (): Promise<RoutingDraft> => {
    if (kind === "browser") return guidedDefinition(kind, { destination: await ensureBrowserDestination() });
    if (kind === "ai") {
      let destinationId = aiDestination;
      if (!destinationId) {
        if (!aiAgentID.trim()) throw new Error("Choose an existing AI destination or enter an agent ID.");
        const destination = await postJSON<RoutingDestination>(api("/routing/destinations/save"), { name: "AI receptionist", kind: "ai", config: { agent_id: Number(aiAgentID), directive: aiDirective.trim() }, enabled: true });
        destinationId = destination.id;
      }
      return guidedDefinition(kind, { destination: destinationId });
    }
    if (kind === "team") {
      if (!teamMembers.length) throw new Error("Choose at least one team member.");
      const members = [...new Set(await Promise.all(teamMembers.map(resolveDestination)))];
      // The same team chosen again keeps its ring group.
      const same = snapshot.ring_groups.find((group) => group.enabled && group.strategy === teamStrategy && group.timeout_sec === 20
        && group.members.every((member) => member.enabled && !member.timeout_sec) && group.members.map((member) => member.destination_id).join() === members.join());
      const group = same ?? await postJSON<RoutingGroup>(api("/routing/ring-groups/save"), { name: `${selectedLabel || "Numbers"} team`, strategy: teamStrategy, timeout_sec: 20, members: members.map((destination_id,index) => ({ destination_id, enabled: true, priority:teamStrategy==="priority"?index:0 })) });
      return guidedDefinition(kind, { group: group.id });
    }
    if (kind === "menu") return guidedDefinition(kind, { prompt: menuPrompt, one: await resolveDestination(menuOne), two: await resolveDestination(menuTwo) });
    return guidedDefinition(kind, { destination: await resolveDestination(hoursDestination), timezone, start: openAt, end: closeAt });
  };

  const activate = async () => {
    if (!selectedRoutes.length) return;
    setBusy(true); setStatus("");
    try {
      const definition = await buildDefinition();
      const shared = selectedRoutes.length === 1 && snapshot.routes.filter((route) => route.flow_id && route.flow_id === selectedRoute.flow_id).length > 1;
      const current = selectedRoutes.length === 1 ? snapshot.flows.find((flow) => flow.id === selectedRoute.flow_id) : undefined;
      // Only a flow this page or the system made is updated in place. One made
      // or changed in the advanced editor stays as it is, beside the new flow.
      const replaceable = current && !shared && (current.generated || isGuidedFlow(current));
      const saved = await postJSON<RoutingFlow>(api("/routing/flows/save"), { id: replaceable ? current.id : "", name: guidedName(selectedLabel, kind), description: guidedDescription(selectedLabel), draft: definition });
      const published = await postJSON<{ valid: boolean; errors?: string[] }>(api("/routing/flows/publish"), { id: saved.id });
      if (!published.valid) throw new Error((published.errors || ["This routing could not be activated."]).join(" · "));
      const variablesByRoute = selectedRoutes.length === 1 ? { [selectedRoute.id]: { ...numberVariables, tags: numberVariables.tags.split(",").map((tag) => tag.trim()).filter(Boolean) } } : {};
      await postJSON<RoutingBulkValidation>(api("/routing/flows/numbers/assign"), { route_ids: routeIds, flow_id: saved.id, variables_by_route: variablesByRoute });
      setStatus(`Routing is active for ${selectedLabel}.${current && !replaceable && !shared ? ` The flow “${current.name}” is unchanged under Advanced flows.` : ""}`, true);
      await load();
    } catch (error) {
      setStatus((error as Error).message || "Could not activate routing");
    } finally {
      setBusy(false);
    }
  };

  const usePublishedFlow = async (flow: RoutingFlow) => {
    if (!selectedRoutes.length) return;
    setBusy(true); setStatus("");
    try {
      const variablesByRoute = selectedRoutes.length === 1 ? { [selectedRoute.id]: { ...numberVariables, tags: numberVariables.tags.split(",").map((tag) => tag.trim()).filter(Boolean) } } : {};
      await postJSON(api("/routing/flows/numbers/assign"), { route_ids: routeIds, flow_id: flow.id, variables_by_route: variablesByRoute });
      setStatus(`${flow.name} is now active for ${selectedLabel}.`, true);
      await load();
    } catch (error) { setStatus((error as Error).message || "Could not activate this flow"); }
    finally { setBusy(false); }
  };

  const openNumberManager = (flow: RoutingFlow) => {
    setManagedFlowId((current) => current === flow.id ? "" : flow.id);
    setManagedRouteIds(snapshot.routes.filter((route) => route.flow_id === flow.id).map((route) => route.id));
    setStatus("");
  };

  const saveManagedNumbers = async (flow: RoutingFlow) => {
    setBusy(true); setStatus("");
    try {
      const currentlyAssigned = snapshot.routes.filter((route) => route.flow_id === flow.id).map((route) => route.id);
      const additions = managedRouteIds.filter((routeId) => !currentlyAssigned.includes(routeId));
      const removals = currentlyAssigned.filter((routeId) => !managedRouteIds.includes(routeId));
      if (additions.length) await postJSON(api("/routing/flows/numbers/assign"), { flow_id: flow.id, route_ids: additions });
      if (removals.length) await postJSON(api("/routing/flows/numbers/unassign"), { flow_id: flow.id, route_ids: removals });
      setStatus(`${flow.name} now serves ${managedRouteIds.length} ${managedRouteIds.length === 1 ? "number" : "numbers"}.`, true);
      setManagedFlowId("");
      await load();
    } catch (error) { setStatus((error as Error).message || "Could not update assigned numbers"); }
    finally { setBusy(false); }
  };

  const duplicateFlow = async (flow: RoutingFlow) => {
    setBusy(true); setStatus("");
    try {
      const copy = await postJSON<RoutingFlow>(api("/routing/flows/save"), { name: `${flow.name} copy`, description: flow.description || "", draft: flow.draft });
      const published = await postJSON<{ valid: boolean; errors?: string[] }>(api("/routing/flows/publish"), { id: copy.id });
      if (!published.valid) throw new Error((published.errors || ["Could not publish the copy."]).join(" · "));
      setStatus(`${copy.name} was created without changing live numbers.`, true);
      await load();
    } catch (error) { setStatus((error as Error).message || "Could not duplicate flow"); }
    finally { setBusy(false); }
  };

  if (loading) return <div className="flex h-full items-center justify-center text-sm text-text-muted">Loading call routing…</div>;
  if (!snapshot.routes.length) return (
    <div className="flex h-full items-center justify-center p-6">
      <div className="max-w-lg rounded-lg border border-border bg-bg-subtle/40 p-6 text-center">
        <div className="mx-auto mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-border text-lg">1</div>
        <h2 className="text-lg font-semibold">Connect an inbound number first</h2>
        <p className="mt-2 text-sm leading-6 text-text-muted">Routing is configured per number. Add or configure a number, then return here to choose where its calls should go.</p>
        <button type="button" onClick={onOpenNumbers} className="mt-4 h-9 rounded bg-accent px-4 text-sm font-medium text-bg">Open Numbers</button>
        {status ? <p className="mt-3 text-xs text-error">{status.text}</p> : null}
      </div>
    </div>
  );

  return (
    <div className="h-full min-h-0 overflow-auto bg-bg text-text">
      <div className="mx-auto max-w-5xl p-5 md:p-7">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div><h1 className="text-xl font-semibold">Incoming call routing</h1><p className="mt-1 text-sm text-text-muted">Choose a number, decide who answers, then activate it.</p></div>
          <button type="button" onClick={onOpenAdvanced} className="h-9 rounded border border-border px-3 text-sm text-text-muted hover:bg-bg-subtle">Advanced flows</button>
        </header>

        <section className="mt-6 rounded-lg border border-border p-4">
          <div className="flex flex-wrap items-center justify-between gap-3"><div className="flex items-center gap-3"><span className="flex h-7 w-7 items-center justify-center rounded-full bg-accent text-sm font-semibold text-bg">1</span><div><h2 className="text-sm font-semibold">Which numbers?</h2><p className="text-xs text-text-muted">Choose one number or apply the same routing to several.</p></div></div><div className="flex gap-2"><button type="button" onClick={() => setRouteIds(snapshot.routes.map((route) => route.id))} className="h-8 rounded border border-border px-2 text-xs">Select all</button><button type="button" onClick={() => setRouteIds([])} className="h-8 rounded border border-border px-2 text-xs">Clear</button></div></div>
          <div className="mt-3 grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
            {snapshot.routes.map((route) => {
              const flow = snapshot.flows.find((item) => item.id === route.flow_id);
              const checked = routeIds.includes(route.id);
              return <label key={route.id} className={`cursor-pointer rounded-lg border p-3 text-left transition ${checked ? "border-accent bg-accent/5" : "border-border hover:bg-bg-subtle"}`}><div className="flex items-center gap-2"><input type="checkbox" checked={checked} onChange={(event) => { setRouteIds(event.target.checked ? [...routeIds, route.id] : routeIds.filter((id) => id !== route.id)); setStatus(""); }} /><span className="font-mono text-sm font-semibold">{route.phone_number}</span>{route.carrier ? <span className="ml-auto text-xs capitalize text-text-dim">{route.carrier}</span> : null}</div><div className="mt-1 flex items-center gap-2 pl-5 text-xs"><span className={`h-2 w-2 rounded-full ${flow?.published_version_id ? "bg-success" : "bg-text-dim"}`} /><span className="truncate text-text-muted">{routingFlowSummary(flow)}</span></div></label>;
            })}
          </div>
          {selectedRoutes.length === 1 ? <details className="mt-3 rounded border border-border bg-bg-subtle/40 p-3"><summary className="cursor-pointer text-xs font-medium">Optional settings for {selectedRoute.phone_number}</summary><p className="mt-2 text-xs text-text-muted">These values belong to this number even when it shares a flow. Advanced flows can use templates such as {"{{number.brand}}"}.</p><div className="mt-3 grid gap-3 md:grid-cols-2"><Field label="Internal name" value={numberVariables.alias} onChange={(alias) => setNumberVariables({ ...numberVariables, alias })} /><Field label="Brand" value={numberVariables.brand} onChange={(brand) => setNumberVariables({ ...numberVariables, brand })} /><Field label="Locale" value={numberVariables.locale} onChange={(locale) => setNumberVariables({ ...numberVariables, locale })} /><Field label="Timezone" value={numberVariables.timezone} onChange={(timezone) => setNumberVariables({ ...numberVariables, timezone })} /><Field label="Greeting override" value={numberVariables.greeting} onChange={(greeting) => setNumberVariables({ ...numberVariables, greeting })} /><Field label="Tags (comma separated)" value={numberVariables.tags} onChange={(tags) => setNumberVariables({ ...numberVariables, tags })} /><label className="block"><span className="mb-1 block text-xs text-text-muted">Recording</span><select value={numberVariables.recording_mode} onChange={(event) => setNumberVariables({ ...numberVariables, recording_mode: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-3 text-sm"><option value="inherit">Use project default</option><option value="off">Never record</option><option value="always">Always record</option></select></label></div></details> : null}
        </section>

        <section className="mt-4 rounded-lg border border-border p-4">
          <div className="flex items-center gap-3"><span className="flex h-7 w-7 items-center justify-center rounded-full bg-accent text-sm font-semibold text-bg">2</span><div><h2 className="text-sm font-semibold">What should happen when someone calls?</h2><p className="text-xs text-text-muted">You can change this later without changing the phone number.</p></div></div>
          <div className="mt-3 grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
            {GUIDED_ROUTE_OPTIONS.map((option) => <button type="button" key={option.id} onClick={() => { setKind(option.id); setStatus(""); }} className={`rounded-lg border p-3 text-left ${kind === option.id ? "border-accent bg-accent/5" : "border-border hover:bg-bg-subtle"}`}><div className="text-sm font-semibold">{option.title}</div><p className="mt-1 text-xs leading-5 text-text-muted">{option.description}</p></button>)}
          </div>

          <div className="mt-4 rounded-lg bg-bg-subtle/30 p-4">
            {kind === "browser" ? <div className="max-w-md"><Field label="Operator group name" value={browserName} onChange={setBrowserName} /><p className="mt-2 text-xs text-text-muted">All eligible browser operators will see the incoming-call banner. The first person to answer gets the call.</p></div> : null}
            {kind === "ai" ? <div className="grid max-w-2xl gap-3 md:grid-cols-2"><label className="block"><span className="mb-1 block text-xs text-text-muted">Existing AI destination</span><select value={aiDestination} onChange={(event) => setAIDestination(event.target.value)} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm"><option value="">Create from agent ID</option>{snapshot.destinations.filter((item) => item.kind === "ai").map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>{!aiDestination ? <Field label="Apteva agent ID" value={aiAgentID} onChange={setAIAgentID} type="number" /> : null}<label className="block md:col-span-2"><span className="mb-1 block text-xs text-text-muted">Instructions</span><textarea rows={3} value={aiDirective} onChange={(event) => setAIDirective(event.target.value)} className="w-full rounded border border-border bg-bg px-3 py-2 text-sm" /></label></div> : null}
            {kind === "team" ? <div className="max-w-2xl"><label className="block max-w-xs"><span className="mb-1 block text-xs text-text-muted">Ring order</span><select value={teamStrategy} onChange={(event) => setTeamStrategy(event.target.value)} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm"><option value="simultaneous">Everyone at once</option><option value="sequential">One after another</option><option value="round_robin">Rotate starting member</option><option value="priority">By priority</option></select></label><div className="mt-3"><span className="text-xs text-text-muted">Who should ring?</span><label className="mt-1 flex items-center gap-2 rounded border border-border p-2 text-sm"><input type="checkbox" checked={teamMembers.includes("__browser__")} onChange={(event) => setTeamMembers(event.target.checked ? [...teamMembers, "__browser__"] : teamMembers.filter((id) => id !== "__browser__"))} /> Browser operators</label>{selectableDestinations.filter((item) => item.kind !== "browser").map((item) => <label key={item.id} className="mt-1 flex items-center gap-2 rounded border border-border p-2 text-sm"><input type="checkbox" checked={teamMembers.includes(item.id)} onChange={(event) => setTeamMembers(event.target.checked ? [...teamMembers, item.id] : teamMembers.filter((id) => id !== item.id))} /> {item.name}<span className="ml-auto text-xs capitalize text-text-dim">{item.kind}</span></label>)}</div></div> : null}
            {kind === "menu" ? <div className="grid max-w-2xl gap-3 md:grid-cols-2"><label className="block md:col-span-2"><span className="mb-1 block text-xs text-text-muted">What callers hear</span><textarea rows={2} value={menuPrompt} onChange={(event) => setMenuPrompt(event.target.value)} className="w-full rounded border border-border bg-bg px-3 py-2 text-sm" /></label><DestinationSelect label="Press 1 routes to" value={menuOne} onChange={setMenuOne} destinations={selectableDestinations} /><DestinationSelect label="Press 2 routes to" value={menuTwo} onChange={setMenuTwo} destinations={selectableDestinations} /></div> : null}
            {kind === "hours" ? <div className="grid max-w-2xl gap-3 md:grid-cols-2"><Field label="Timezone" value={timezone} onChange={setTimezone} /><DestinationSelect label="During opening hours" value={hoursDestination} onChange={setHoursDestination} destinations={selectableDestinations} /><Field label="Opens" value={openAt} onChange={setOpenAt} type="time" /><Field label="Closes" value={closeAt} onChange={setCloseAt} type="time" /><p className="text-xs text-text-muted md:col-span-2">Monday–Friday. Outside these hours callers hear a closed message and the call ends.</p></div> : null}
          </div>
        </section>

        <section className="mt-4 rounded-lg border border-border p-4">
          <div className="flex flex-wrap items-center justify-between gap-3"><div className="flex items-center gap-3"><span className="flex h-7 w-7 items-center justify-center rounded-full bg-accent text-sm font-semibold text-bg">3</span><div><h2 className="text-sm font-semibold">Activate for {selectedRoutes.length ? selectedLabel : "selected numbers"}</h2><p className="text-xs text-text-muted">All selected numbers are validated first. If one is incompatible, none are changed.</p></div></div><button type="button" disabled={busy || !selectedRoutes.length} onClick={activate} className="h-10 rounded bg-accent px-5 text-sm font-semibold text-bg disabled:opacity-50">{busy ? "Activating…" : `Activate for ${selectedRoutes.length || 0}`}</button></div>
          {status ? <div role={status.ok ? "status" : "alert"} className={`mt-3 rounded border px-3 py-2 text-sm ${status.ok ? "border-success/30 bg-success/5 text-success" : "border-error/30 bg-error/5 text-error"}`}>{status.text}</div> : null}
        </section>

        {publishedFlows.length ? <section className="mt-6"><div className="flex items-end justify-between gap-3"><div><h2 className="text-sm font-semibold">Reusable flows</h2><p className="mt-1 text-xs text-text-muted">One IVR can serve any number of inbound lines. Publishing it updates future calls on every assigned number.</p></div><button type="button" onClick={onOpenAdvanced} className="text-xs text-accent hover:underline">Manage all flows</button></div><div className="mt-2 space-y-2">{publishedFlows.map((flow) => {
          const assigned = snapshot.routes.filter((route) => route.flow_id === flow.id);
          const activeForEverySelected = selectedRoutes.length > 0 && selectedRoutes.every((route) => route.flow_id === flow.id);
          return <div key={flow.id} className="rounded-lg border border-border p-3"><div className="flex flex-wrap items-start justify-between gap-2"><div className="min-w-0"><div className="flex items-center gap-2"><span className="truncate text-sm font-medium">{flow.name}</span>{activeForEverySelected ? <span className="rounded bg-success/10 px-1.5 py-0.5 text-xs text-success">Selected numbers use this</span> : null}</div><p className="mt-1 text-xs text-text-muted">{routingFlowSummary(flow)} · {assigned.length} {assigned.length === 1 ? "number" : "numbers"}</p><div className="mt-2 flex flex-wrap gap-1">{assigned.length ? assigned.map((route) => <span key={route.id} className="rounded bg-bg-subtle px-1.5 py-0.5 font-mono text-xs text-text-muted">{route.phone_number}</span>) : <span className="text-xs text-text-dim">Not assigned yet</span>}</div></div><div className="flex flex-wrap gap-2"><button type="button" disabled={busy || !selectedRoutes.length || activeForEverySelected} onClick={() => void usePublishedFlow(flow)} className="h-8 rounded border border-border px-2 text-xs disabled:opacity-50">Use for selected</button><button type="button" disabled={busy} onClick={() => openNumberManager(flow)} className="h-8 rounded border border-border px-2 text-xs">Manage numbers</button><button type="button" disabled={busy} onClick={() => void duplicateFlow(flow)} className="h-8 rounded border border-border px-2 text-xs">Duplicate</button></div></div>{managedFlowId === flow.id ? <div className="mt-3 rounded border border-border bg-bg-subtle/40 p-3"><div className="flex flex-wrap gap-2">{snapshot.routes.map((route) => <label key={route.id} className="flex cursor-pointer items-center gap-2 rounded border border-border bg-bg px-2 py-1.5 text-xs"><input type="checkbox" checked={managedRouteIds.includes(route.id)} onChange={(event) => setManagedRouteIds(event.target.checked ? [...managedRouteIds, route.id] : managedRouteIds.filter((id) => id !== route.id))} /><span className="font-mono">{route.phone_number}</span>{route.flow_id && route.flow_id !== flow.id ? <span className="text-warn">moves from another flow</span> : null}</label>)}</div><div className="mt-3 flex items-center justify-between gap-3"><p className="text-xs text-text-muted">Changing these assignments does not alter the flow itself.</p><button type="button" disabled={busy} onClick={() => void saveManagedNumbers(flow)} className="h-8 rounded bg-accent px-3 text-xs font-medium text-bg">Save number assignments</button></div></div> : null}</div>;
        })}</div></section> : null}
      </div>
    </div>
  );
}

function DestinationSelect({ label, value, onChange, destinations }: { label: string; value: string; onChange: (value: string) => void; destinations: RoutingDestination[] }) {
  return <label className="block"><span className="mb-1 block text-xs text-text-muted">{label}</span><select value={value} onChange={(event) => onChange(event.target.value)} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm"><option value="__browser__">Browser operators</option>{destinations.filter((item) => item.kind !== "browser").map((item) => <option key={item.id} value={item.id}>{item.name} · {item.kind}</option>)}</select></label>;
}

/** Set while leaving the screen would lose work; answers whether to leave. */
type LeaveGuard = React.RefObject<(() => Promise<boolean>) | null>;

function RoutingView({ projectId, onOpenNumbers, leaveGuard }: NativePanelProps & { onOpenNumbers: () => void; leaveGuard: LeaveGuard }) {
  const [advanced, setAdvanced] = useState(false);
  const back = async () => { if (!leaveGuard.current || await leaveGuard.current()) setAdvanced(false); };
  if (advanced) return <div className="flex h-full min-h-0 flex-col"><div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2"><div className="min-w-0"><span className="mr-2 text-sm font-semibold">Advanced flow editor</span><span className="text-xs text-text-muted">Draft, simulate and publish IVRs and team ringing.</span></div><button type="button" onClick={() => void back()} className="h-8 rounded border border-border px-3 text-xs">Back to guided setup</button></div><div className="min-h-0 flex-1"><AdvancedRoutingEditor projectId={projectId} leaveGuard={leaveGuard} /></div></div>;
  return <GuidedRoutingView projectId={projectId} onOpenNumbers={onOpenNumbers} onOpenAdvanced={() => setAdvanced(true)} />;
}

const newLineDraft: RoutingDraft = { entry: "hangup", nodes: [{ id: "hangup", type: "hangup", label: "End call" }] };

function AdvancedRoutingEditor({ projectId, leaveGuard }: Pick<NativePanelProps,"projectId"> & { leaveGuard: LeaveGuard }) {
  const layout = usePanelWidth();
  const { confirm, confirmDialog } = useConfirm();
  const [snapshot, setSnapshot] = useState<RoutingSnapshot>({ flows: [], destinations: [], ring_groups: [], routes: [], node_types: [] });
  const [selectedId, setSelectedId] = useState("");
  const [draft, setDraft] = useState<RoutingDraft>(newLineDraft);
  const [flowName, setFlowName] = useState("Main line");
  const [description, setDescription] = useState("");
  // What is saved, to tell whether the editor holds anything more.
  const [stored, setStored] = useState<{ name: string; description: string; draft: RoutingDraft }>({ name: "Main line", description: "", draft: newLineDraft });
  const dirty = flowName !== stored.name || description !== stored.description || !sameDraft(draft, stored.draft);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);
  const [simulation, setSimulation] = useState<RoutingSimulation | null>(null);
  const [caller, setCaller] = useState("+33600000000");
  const [mockDecisions, setMockDecisions] = useState("{}");
  const [policyContext,setPolicyContext]=useState("{}");
  const [mockQueues, setMockQueues] = useState("{}");
  const [traceCallId, setTraceCallId] = useState("");
  const [decisionTrace, setDecisionTrace] = useState<unknown>(null);
  const [personal, setPersonal] = useState(false);
  const [capacityIdentity, setCapacityIdentity] = useState({issuer_app:"auth", issuer_install_id:"", subject_type:"user", subject_id:"", organization_id:""});
  const [capacityLimit, setCapacityLimit] = useState(1);
  const [routeIds, setRouteIds] = useState<string[]>([]);
  const [destinationForm, setDestinationForm] = useState({ name: "Browser operator", kind: "browser", target: "", directive: "" });
  const [groupForm, setGroupForm] = useState({ name: "Team", strategy: "simultaneous", timeout_sec: 20, members: [] as string[] });
  const [memberSettings,setMemberSettings]=useState<Record<string,{timeout_sec?:number;priority?:number}>>({});

  const api = useCallback((path: string) => `${API}${path}${projectId ? `?project_id=${encodeURIComponent(projectId)}` : ""}`, [projectId]);
  const edit = (flow: Pick<RoutingFlow, "id" | "name" | "description" | "draft">) => {
    setSelectedId(flow.id); setFlowName(flow.name); setDescription(flow.description || ""); setDraft(flow.draft);
    setStored({ name: flow.name, description: flow.description || "", draft: flow.draft });
  };
  const load = useCallback(async (preferred = "", resourcesOnly = false) => {
    try {
      const res = await fetch(api("/routing/snapshot"), { credentials: "same-origin" });
      if (!res.ok) throw new Error(await res.text());
      const data = await res.json() as RoutingSnapshot;
      setSnapshot(data);
      if (resourcesOnly) return;
      const id = preferred || selectedId || data.flows.find((flow) => !flow.generated)?.id || data.flows[0]?.id || "";
      if (id) {
        const flow = data.flows.find((item) => item.id === id);
        if (flow) edit(flow);
      }
      setRouteIds((current) => {
        const retained = current.filter((routeId) => data.routes.some((route) => route.id === routeId));
        return retained.length ? retained : (data.routes[0] ? [data.routes[0].id] : []);
      });
    } catch (error) { setStatus((error as Error).message || "Could not load routing"); }
  }, [api, selectedId]);

  useEffect(() => { void load(); }, [projectId]);

  const mayLeave = async () => !dirty || confirm({
    title: "Leave without saving?", message: `Your changes to “${flowName}” are not saved and will be lost.`, action: "Discard changes",
  });
  useEffect(() => {
    leaveGuard.current = dirty ? mayLeave : null;
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => { leaveGuard.current = null; window.removeEventListener("beforeunload", warn); };
  }, [dirty, flowName, leaveGuard]);
  const selectFlow = async (flow: RoutingFlow) => {
    if (flow.id === selectedId || !await mayLeave()) return;
    edit(flow); setSimulation(null); setStatus("");
  };
  const newFlow = async () => {
    if (!await mayLeave()) return;
    const first = snapshot.destinations.find((item) => item.enabled);
    const node: RoutingNode = first
      ? { id: "answer", type: "destination", label: first.name, config: { destination_id: first.id } }
      : { id: "hangup", type: "hangup", label: "End call" };
    edit({ id: "", name: "New call flow", description: "", draft: { entry: node.id, nodes: [node] } });
    setSimulation(null); setStatus("New draft");
  };
  // Saves what is on screen and answers the flow's ID. The editor keeps its
  // content, so anything typed meanwhile stays and still counts as unsaved.
  const save = async () => {
    const saving = { name: flowName, description, draft };
    const saved = await postJSON<RoutingFlow>(api("/routing/flows/save"), { id: selectedId, ...saving });
    setSelectedId(saved.id); setStored(saving);
    return saved.id;
  };
  const saveFlow = async () => {
    setBusy(true);
    try {
      const id = await save();
      setStatus("Draft saved"); await load(id, true);
    } catch (error) { setStatus((error as Error).message || "Could not save flow"); } finally { setBusy(false); }
  };
  const publish = async () => {
    setBusy(true);
    try {
      const id = dirty || !selectedId ? await save() : selectedId;
      const result = await postJSON<{ valid: boolean; errors?: string[]; version?: { id: string } }>(api("/routing/flows/publish"), { id });
      setStatus(result.valid ? `Published ${result.version?.id || "new version"}` : `Not published. ${(result.errors || []).join(" · ")}`);
      await load(id, true);
    } catch (error) { setStatus(`Not published. ${(error as Error).message || "Could not publish flow"}`); } finally { setBusy(false); }
  };
  const simulate = async () => {
    setBusy(true);
    try {
      const result = await postJSON<RoutingSimulation>(api("/routing/flows/simulate"), { id: selectedId, draft, context: { ...JSON.parse(policyContext), caller, decisions: JSON.parse(mockDecisions), queues: JSON.parse(mockQueues) } });
      setSimulation(result); setStatus(result.valid ? "Simulation completed" : (result.errors || []).join(" · "));
    } catch (error) { setStatus((error as Error).message || "Simulation failed"); } finally { setBusy(false); }
  };
  const assign = async () => {
    if (!routeIds.length || !selectedId) return;
    setBusy(true);
    try { await postJSON(api("/routing/flows/numbers/assign"), { route_ids: routeIds, flow_id: selectedId }); setStatus(`Published flow assigned to ${routeIds.length} ${routeIds.length === 1 ? "number" : "numbers"}`); await load(selectedId, true); }
    catch (error) { setStatus((error as Error).message || "Could not assign flow"); } finally { setBusy(false); }
  };

  const updateNode = (id: string, patch: Partial<RoutingNode>) => setDraft((current) => ({ ...current, nodes: current.nodes.map((node) => node.id === id ? { ...node, ...patch } : node) }));
  const addNode = (type: string) => {
    let index = draft.nodes.length + 1;
    let id = `${type}_${index}`;
    while (draft.nodes.some((node) => node.id === id)) { index += 1; id = `${type}_${index}`; }
    const node: RoutingNode = { id, type, label: NODE_LABELS[type] || type, config: {} };
    if (type === "destination" && snapshot.destinations[0]) node.config = { destination_id: snapshot.destinations[0].id };
    if (type === "ring_group" && snapshot.ring_groups[0]) node.config = { ring_group_id: snapshot.ring_groups[0].id };
    if (type === "branch") Object.assign(node,newBranch());
    if (type === "decision") { node.config = { function_id: 0, timeout_ms: 2000, ring_timeout_seconds: 20, max_attempts: 1, total_wait_seconds: 300, function_retry_limit: 0, retry_delay_seconds: 2, allow_repeat: false, callback_on_ai: false, destination_ids: [] }; node.branches = { fallback: "" }; }
    if (type === "queue") { const defaults = queueStepDefaults(snapshot.queues || []); node.config = defaults.config; node.branches = defaults.branches; }
    if (type === "announcement") node.config = { text: "Welcome. Please wait while we connect you." };
    if (type === "schedule") { node.config = { timezone: "Europe/Paris", days: ["mon", "tue", "wed", "thu", "fri"], start: "09:00", end: "18:00" }; node.branches = { open: "", closed: "" }; }
    if (type === "dtmf_menu") { node.config = { prompt: "Press 1 for sales, or 2 for support." }; node.branches = { "1": "", "2": "", default: "" }; }
    if (type === "caller_match") { node.config = { prefixes: ["+33"] }; node.branches = { match: "", default: "" }; }
    setDraft((current) => ({ ...current, nodes: [...current.nodes, node] }));
  };
  const removeNode = (id: string) => setDraft((current) => ({ ...current, entry: current.entry === id ? (current.nodes.find((node) => node.id !== id)?.id || "") : current.entry, nodes: current.nodes.filter((node) => node.id !== id) }));

  const saveDestination = async () => {
    const kind = destinationForm.kind;
    let config: Record<string, unknown> = {};
    if (kind === "agent" || kind === "ai") config = { agent_id: Number(destinationForm.target), directive: destinationForm.directive };
    if (kind === "browser" && personal) config = {capacity: {identity:capacityIdentity, concurrent_call_limit:capacityLimit}};
    if (kind === "pstn") config = { phone_number: destinationForm.target };
    if (kind === "sip") config = { uri: destinationForm.target };
    setBusy(true);
    try { await postJSON(api("/routing/destinations/save"), { name: destinationForm.name, kind, config, enabled: true }); setStatus("Destination created"); await load(selectedId, true); }
    catch (error) { setStatus((error as Error).message || "Could not create destination"); } finally { setBusy(false); }
  };
  const saveGroup = async () => {
    setBusy(true);
    try {
      await postJSON(api("/routing/ring-groups/save"), { name: groupForm.name, strategy: groupForm.strategy, timeout_sec: groupForm.timeout_sec, members: groupForm.members.map((destination_id) => ({ destination_id, enabled: true,...memberSettings[destination_id] })) });
      setStatus("Ring group created"); await load(selectedId, true);
    } catch (error) { setStatus((error as Error).message || "Could not create ring group"); } finally { setBusy(false); }
  };

  const selected = snapshot.flows.find((flow) => flow.id === selectedId);
  const columns = layout.width >= 1088; // 17 + 30 + 21 rem; stacked below that.
  return (
    <div ref={layout.ref} className={`h-full min-h-0 bg-bg text-text ${columns ? "grid" : "overflow-auto"}`} style={columns ? { gridTemplateColumns: "17rem minmax(30rem,1fr) 21rem" } : undefined}>
      {confirmDialog}
      <aside aria-label="Call flows" className={`min-h-0 overflow-auto border-border ${columns ? "border-r" : "border-b"}`} style={columns ? undefined : { maxHeight: "16rem" }}>
        <div className="sticky top-0 z-10 border-b border-border bg-bg p-3">
          <div className="flex items-center justify-between gap-2"><div><h2 className="text-sm font-semibold">Call flows</h2><p className="text-xs text-text-muted">Published versions route live calls.</p></div><button type="button" onClick={() => void newFlow()} className="h-8 rounded border border-border px-2 text-xs">New</button></div>
        </div>
        {snapshot.flows.map((flow) => (
          <button type="button" key={flow.id} onClick={() => void selectFlow(flow)} className={`w-full border-b border-border/70 p-3 text-left hover:bg-bg-subtle ${selectedId === flow.id ? "bg-bg-subtle" : ""}`}>
            <div className="flex items-center justify-between gap-2"><span className="truncate text-sm font-medium">{flow.name}</span><span className={`rounded border px-1.5 py-0.5 text-xs ${flow.published_version_id ? "border-success/30 bg-success/10 text-success" : "border-border text-text-muted"}`}>{flow.published_version_id ? "Live" : "Draft"}</span></div>
            <div className="mt-1 truncate text-xs text-text-dim">{flow.generated ? "Existing route" : `${flow.draft.nodes.length} ${flow.draft.nodes.length === 1 ? "step" : "steps"}`} · {((count) => `${count} ${count === 1 ? "number" : "numbers"}`)(snapshot.routes.filter((route) => route.flow_id === flow.id).length)}</div>
          </button>
        ))}
      </aside>

      <main className={columns ? "min-h-0 overflow-auto" : ""}>
        <header className="sticky top-0 z-10 border-b border-border bg-bg p-3">
          <div className="flex flex-wrap items-end gap-2">
            <div className="min-w-0 flex-1" style={{ minWidth: "12rem" }}><input value={flowName} onChange={(event) => setFlowName(event.target.value)} className="h-8 w-full bg-transparent text-base font-semibold outline-none" aria-label="Flow name" /><input value={description} onChange={(event) => setDescription(event.target.value)} aria-label="Flow description" placeholder="Describe when this flow should be used" className="h-7 w-full bg-transparent text-xs text-text-muted outline-none" /></div>
            <button type="button" disabled={busy} onClick={() => void simulate()} className="h-8 rounded border border-border px-3 text-xs disabled:opacity-50">Simulate</button>
            <button type="button" disabled={busy} onClick={saveFlow} className="h-8 rounded border border-border px-3 text-xs disabled:opacity-50">Save draft</button>
            <button type="button" disabled={busy} onClick={() => void publish()} className="h-8 rounded bg-accent px-3 text-xs font-medium text-bg disabled:opacity-50">{dirty || !selectedId ? "Save and publish" : "Publish"}</button>
          </div>
          <div className="mt-2 flex items-center gap-2 text-xs"><span role="status" className="min-w-0 text-text-muted">{status || (dirty ? "Unsaved changes." : "Build and test the path before publishing.")}</span>{selected?.published_version_id ? <span className="ml-auto shrink-0 font-mono text-text-dim">{selected.published_version_id}</span> : null}</div>
        </header>

        <section className="p-4">
          <div className="mb-3 flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold uppercase text-text-dim">Add step</span>
            {(snapshot.node_types.length ? snapshot.node_types : Object.keys(NODE_LABELS)).map((type) => <button type="button" key={type} onClick={() => addNode(type)} className="h-7 rounded border border-border px-2 text-xs hover:bg-bg-subtle">{NODE_LABELS[type] || type}</button>)}
          </div>
          <div className="space-y-3">
            {draft.nodes.map((node, index) => (
              <div key={node.id} className={`rounded border p-3 ${draft.entry === node.id ? "border-accent/60 bg-accent/5" : "border-border bg-bg-subtle/40"}`}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full border border-border text-xs">{index + 1}</span>
                  <select value={node.type} onChange={(event) => updateNode(node.id, { type: event.target.value, next:undefined, ...(event.target.value==="branch"?newBranch():{config:{},branches:{}}) })} className="h-8 rounded border border-border bg-bg px-2 text-xs">{(snapshot.node_types.length ? snapshot.node_types : Object.keys(NODE_LABELS)).map((type) => <option key={type} value={type}>{NODE_LABELS[type] || type}</option>)}</select>
                  <input value={node.label || ""} onChange={(event) => updateNode(node.id, { label: event.target.value })} className="h-8 min-w-0 flex-1 rounded border border-border bg-bg px-2 text-sm" style={{ minWidth: "10rem" }} placeholder="Step label" />
                  <button type="button" onClick={() => setDraft((current) => ({ ...current, entry: node.id }))} className="h-8 rounded border border-border px-2 text-xs">{draft.entry === node.id ? "Entry" : "Set entry"}</button>
                  <button type="button" onClick={() => removeNode(node.id)} className="h-8 rounded border border-error/30 px-2 text-xs text-error">Remove</button>
                </div>
                <NodeConfiguration node={node} nodes={draft.nodes} destinations={snapshot.destinations} groups={snapshot.ring_groups} queues={snapshot.queues || []} update={(patch) => updateNode(node.id, patch)} />
              </div>
            ))}
          </div>
          <div className="mt-3"><PolicyToggle title="Check transfers from this flow" value={draft.transfer_policy}
            choices={["allow","deny"]} update={transfer_policy=>setDraft(current=>({...current,transfer_policy}))}
            fallback="If approval fails, the current conversation continues."/></div>
          {simulation ? (
            <section className={`mt-4 rounded border p-3 ${simulation.valid ? "border-success/30 bg-success/5" : "border-error/30 bg-error/5"}`}>
              <div className="flex items-center justify-between"><h3 className="text-sm font-semibold">Simulation trace</h3><span className="text-xs">{simulation.valid ? "Valid path" : "Needs attention"}</span></div>
              {simulation.errors?.length ? <ul className="mt-2 list-disc pl-5 text-xs text-error">{simulation.errors.map((error) => <li key={error}>{error}</li>)}</ul> : null}
              <div className="mt-3 flex flex-wrap items-center gap-1">{simulation.trace?.map((step, index) => <div key={`${step.node_id}-${index}`} className="flex items-center gap-1"><span className="rounded border border-border bg-bg px-2 py-1 text-xs">{step.label || step.node_id} <span className="text-text-dim">· {step.outcome}</span></span>{index < (simulation.trace?.length || 0) - 1 ? <span className="text-text-dim">→</span> : null}</div>)}</div>
              {simulation.trace?.flatMap((step,i)=>step.policies?.map((check,j)=><div className="mt-1 text-xs text-text-muted" key={i+"-"+j}>{step.label || step.node_id} · {check.event} · {check.rule ? "Rule "+check.rule : check.source} → {check.outcome}{check.reason ? " ("+check.reason+")":""}</div>)??[])}
              {simulation.destination_id&&<div className="mt-1 text-xs">Destination · {simulation.destination_id}</div>}
            </section>
          ) : null}
        </section>
      </main>

      <aside aria-label="Test, assign and destinations" className={`space-y-4 border-border p-3 ${columns ? "min-h-0 overflow-auto border-l" : "border-t"}`}>
        <section className="rounded border border-border p-3">
          <h3 className="text-sm font-semibold">Test and assign</h3>
          <Field label="Simulated caller" value={caller} onChange={setCaller} />
          {(!!draft.transfer_policy||draft.nodes.some(n=>n.type==="branch"||n.type==="queue"))&&<label className="block mt-2 text-xs">
            Decision test inputs (JSON)
            <textarea className="mt-1 h-20 w-full rounded border border-border bg-bg p-2 font-mono" value={policyContext} onChange={event=>setPolicyContext(event.target.value)} />
            <span className="text-text-muted">Rules run locally. Mock Functions with <code>{'{"outcomes":{"branch_1":"yes"}}'}</code>. Use “round” in queue outcomes and supply queue.waiting_seconds to test forwarding. {draft.transfer_policy&&<>Test transfers separately with <code>{'{"target":{"id":"support"},"outcomes":{"before_transfer":"allow"}}'}</code>.</>}</span>
          </label>}
          {draft.nodes.some(n=>n.type==="queue") ? <label className="block mt-2"><span className="text-xs text-text-muted">Mock queue outcomes by node ID (JSON)</span><textarea aria-label="Mock queue outcomes" className="w-full rounded border border-border bg-bg p-2 text-xs font-mono" rows={3} value={mockQueues} onChange={e=>setMockQueues(e.target.value)}/><span className="text-xs text-text-dim">Use wait, round, timeout, full or callback. Without a mock the path stops at the queue.</span></label> : null}
          {draft.nodes.some(n=>n.type==="decision" || n.type==="queue" && (n.config?.selection || "decision")==="decision") ? <label className="block mt-2"><span className="text-xs text-text-muted">Mock decisions by node ID (JSON)</span><textarea aria-label="Mock decisions" className="w-full rounded border border-border bg-bg p-2 text-xs font-mono" rows={4} value={mockDecisions} onChange={e=>setMockDecisions(e.target.value)}/><span className="text-xs text-text-dim">No function runs during simulation. Use a round queue mock to test a queue offer. An omitted standalone decision follows its fallback.</span></label> : null}
          <Field label="Call ID for decision trace" value={traceCallId} onChange={setTraceCallId}/>
          <button className="h-9 border border-border rounded px-2 text-xs" disabled={!traceCallId || busy} onClick={async()=>{try{const response=await fetch(api("/routing/decisions")+(projectId?"&":"?")+"call_id="+encodeURIComponent(traceCallId),{credentials:"same-origin"});if(!response.ok)throw new Error(await response.text());setDecisionTrace(await response.json());}catch(e){setStatus((e as Error).message);}}}>Load decision trace</button>
          {decisionTrace ? <pre className="max-h-64 overflow-auto text-xs whitespace-pre-wrap">{JSON.stringify(decisionTrace,null,2)}</pre> : null}
          <div className="mt-2"><div className="mb-1 flex items-center justify-between"><span className="text-xs text-text-muted">Inbound numbers</span><button type="button" onClick={() => setRouteIds(snapshot.routes.map((route) => route.id))} className="text-xs text-accent">Select all</button></div><div className="max-h-48 space-y-1 overflow-auto rounded border border-border p-2">{snapshot.routes.map((route) => <label key={route.id} className="flex cursor-pointer items-center gap-2 text-xs"><input type="checkbox" checked={routeIds.includes(route.id)} onChange={(event) => setRouteIds(event.target.checked ? [...routeIds, route.id] : routeIds.filter((id) => id !== route.id))} /><span className="font-mono">{route.phone_number}</span>{route.flow_id === selectedId ? <span className="ml-auto text-success">assigned</span> : null}</label>)}</div></div>
          <button type="button" onClick={assign} disabled={busy || !selected?.published_version_id || !routeIds.length} className="mt-2 h-9 w-full rounded border border-border text-sm disabled:opacity-50">Assign to {routeIds.length || 0} selected</button>
        </section>

        <QueuesSection api={api} onChanged={() => void load(selectedId, true)} />

        <section className="rounded border border-border p-3 space-y-2">
          <h3 className="text-sm font-semibold">New destination</h3>
          <Field label="Name" value={destinationForm.name} onChange={(name) => setDestinationForm({ ...destinationForm, name })} />
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Type</span><select value={destinationForm.kind} onChange={(event) => setDestinationForm({ ...destinationForm, kind: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm"><option value="browser">Browser user</option><option value="ai">AI agent</option><option value="agent">Agent offer</option><option value="pstn">External number</option><option value="sip">SIP endpoint</option><option value="voicemail">Voicemail</option></select></label>
          {destinationForm.kind === "browser" ? <div className="space-y-2"><label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={personal} onChange={e=>setPersonal(e.target.checked)}/>Assign to one user with a call limit</label>{personal ? <><Field label="Identity provider app" value={capacityIdentity.issuer_app} onChange={issuer_app=>setCapacityIdentity(v=>({...v,issuer_app}))}/><Field label="Identity provider installation ID" value={capacityIdentity.issuer_install_id} onChange={issuer_install_id=>setCapacityIdentity(v=>({...v,issuer_install_id}))}/><Field label="User ID" value={capacityIdentity.subject_id} onChange={subject_id=>setCapacityIdentity(v=>({...v,subject_id}))}/><Field label="Organization ID (if applicable)" value={capacityIdentity.organization_id} onChange={organization_id=>setCapacityIdentity(v=>({...v,organization_id}))}/><Field label="Concurrent calls (1–10)" type="number" value={String(capacityLimit)} onChange={v=>setCapacityLimit(Number(v))}/><p className="text-xs text-text-muted">Grant this identity access to the destination before publishing a decision flow.</p></> : <p className="text-xs text-text-muted">Shared operator pool. Routing decisions require an individually assigned destination.</p>}</div> : null}
          {destinationForm.kind === "agent" || destinationForm.kind === "ai" ? <Field label="Agent ID" value={destinationForm.target} onChange={(target) => setDestinationForm({ ...destinationForm, target })} type="number" /> : null}
          {destinationForm.kind === "pstn" ? <Field label="Telephone (E.164)" value={destinationForm.target} onChange={(target) => setDestinationForm({ ...destinationForm, target })} /> : null}
          {destinationForm.kind === "sip" ? <Field label="SIP URI" value={destinationForm.target} onChange={(target) => setDestinationForm({ ...destinationForm, target })} /> : null}
          {destinationForm.kind === "ai" ? <label className="block"><span className="mb-1 block text-xs text-text-muted">AI directive</span><textarea rows={3} value={destinationForm.directive} onChange={(event) => setDestinationForm({ ...destinationForm, directive: event.target.value })} className="w-full rounded border border-border bg-bg px-2 py-1 text-xs" /></label> : null}
          {destinationForm.kind === "pstn" || destinationForm.kind === "sip" ? <p className="rounded border border-warn/30 bg-warn/5 p-2 text-xs text-warn">A forwarded call is two carrier calls for as long as it lasts. Set its options under Outside numbers below.</p> : null}
          <button type="button" onClick={saveDestination} disabled={busy} className="h-9 w-full rounded bg-accent text-sm font-medium text-bg disabled:opacity-50">Create destination</button>
          <div className="space-y-1 pt-1">{snapshot.destinations.map((item) => <div key={item.id} className="flex items-center justify-between gap-2 rounded bg-bg-subtle/40 px-2 py-1 text-xs"><span className="truncate">{item.name}</span><span className="shrink-0 capitalize text-text-dim">{item.kind}</span></div>)}</div>
        </section>

        <OutsideNumbersSection api={api} destinations={snapshot.destinations} onChanged={() => void load(selectedId, true)} />

        <section className="rounded border border-border p-3 space-y-2">
          <h3 className="text-sm font-semibold">New ring group</h3>
          <Field label="Name" value={groupForm.name} onChange={(name) => setGroupForm({ ...groupForm, name })} />
          <label className="block"><span className="mb-1 block text-xs text-text-muted">Strategy</span><select value={groupForm.strategy} onChange={(event) => setGroupForm({ ...groupForm, strategy: event.target.value })} className="h-9 w-full rounded border border-border bg-bg px-2 text-sm"><option value="simultaneous">Simultaneous</option><option value="sequential">Sequential</option><option value="round_robin">Round robin</option><option value="priority">Priority</option></select></label>
          <p className="text-xs text-text-muted">{groupForm.strategy==="simultaneous" ? "Ring every member; the first answer wins." : groupForm.strategy==="priority" ? "Ring one priority tier at a time, starting with the lowest number." : groupForm.strategy==="round_robin" ? "Rotate the starting member for each call, then try the others in order." : "Try members in the order below, advancing on decline or timeout."}</p>
          <Field label="Default ring time per member (seconds)" value={String(groupForm.timeout_sec)} onChange={(value) => setGroupForm({ ...groupForm, timeout_sec: Number(value) })} type="number" />
          <div><span className="mb-1 block text-xs text-text-muted">Members</span>{snapshot.destinations.filter(d=>d.enabled&&d.kind!=="voicemail").map((item) => <label key={item.id} className="flex items-center gap-2 py-1 text-xs"><input type="checkbox" checked={groupForm.members.includes(item.id)} onChange={(event) => setGroupForm({ ...groupForm, members: event.target.checked ? [...groupForm.members, item.id] : groupForm.members.filter((id) => id !== item.id) })} /> <span>{item.name}</span><span className="ml-auto text-text-dim">{item.kind}</span></label>)}</div>
          {groupForm.members.map((id,index)=><div key={id} className="rounded border border-border p-2 text-xs space-y-2"><div className="flex items-center gap-2"><span className="flex-1">{index+1}. {snapshot.destinations.find(d=>d.id===id)?.name}</span><button aria-label={`Move ${snapshot.destinations.find(d=>d.id===id)?.name} up`} disabled={index===0} className="min-h-11 px-2 border border-border rounded" onClick={()=>setGroupForm(v=>{const members=[...v.members];[members[index-1],members[index]]=[members[index],members[index-1]];return {...v,members};})}>Up</button></div><div className="grid grid-cols-2 gap-2"><label className="block"><span className="mb-1 block text-text-muted">Ring seconds</span><input type="number" min="5" max="300" className="h-9 w-full bg-bg border border-border rounded px-2" value={memberSettings[id]?.timeout_sec??groupForm.timeout_sec} onChange={e=>setMemberSettings(v=>({...v,[id]:{...v[id],timeout_sec:Number(e.target.value)}}))}/></label>{groupForm.strategy==="priority"?<label className="block"><span className="mb-1 block text-text-muted">Priority</span><input type="number" min="0" className="h-9 w-full bg-bg border border-border rounded px-2" value={memberSettings[id]?.priority??0} onChange={e=>setMemberSettings(v=>({...v,[id]:{...v[id],priority:Number(e.target.value)}}))}/></label>:null}</div></div>)}
          <button type="button" onClick={saveGroup} disabled={busy || groupForm.members.length === 0} className="h-9 w-full rounded border border-border text-sm disabled:opacity-50">Create ring group</button>
        </section>
      </aside>
    </div>
  );
}

function NodeConfiguration({ node, nodes, destinations, groups, queues, update }: { node: RoutingNode; nodes: RoutingNode[]; destinations: RoutingDestination[]; groups: RoutingGroup[]; queues: CallQueue[]; update: (patch: Partial<RoutingNode>) => void }) {
  const options = nodes.filter((item) => item.id !== node.id);
  const setConfig = (key: string, value: unknown) => update({ config: { ...(node.config || {}), [key]: value } });
  const setBranch = (key: string, value: string) => update({ branches: { ...(node.branches || {}), [key]: value } });
  const NextSelect = ({ label = "Then", value = node.next || "", onChange = (next: string) => update({ next }) }: { label?: string; value?: string; onChange?: (value: string) => void }) => <label className="block"><span className="mb-1 block text-xs text-text-muted">{label}</span><select value={value} onChange={(event) => onChange(event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs"><option value="">Select next step</option>{options.map((item) => <option key={item.id} value={item.id}>{item.label || item.id}</option>)}</select></label>;
  return (
    <div className="mt-3 grid gap-3 md:grid-cols-2">
      {node.type==="branch"&&<BranchEditor config={node.config??{}} branches={node.branches??{fallback:""}} choices={options.map(item=>({id:item.id,name:item.label||item.id}))} update={update}/>}
      {node.type === "decision" ? <><Field label="Function ID (bound Functions app, active version)" type="number" value={String(node.config?.function_id || "")} onChange={v=>setConfig("function_id",Number(v))}/><Field label="Decision deadline (100–5000 ms)" type="number" value={String(node.config?.timeout_ms ?? 2000)} onChange={v=>setConfig("timeout_ms",Number(v))}/><Field label="Maximum ring time (5–60 seconds)" type="number" value={String(node.config?.ring_timeout_seconds ?? 20)} onChange={v=>setConfig("ring_timeout_seconds",Number(v))}/><NextSelect label="Final fallback when routing ends" value={node.branches?.fallback || ""} onChange={v=>setBranch("fallback",v)}/><label className="block md:col-span-2"><span className="text-xs text-text-muted">Variables sent to the function (JSON object)</span><textarea key={node.id} defaultValue={JSON.stringify(node.config?.variables || {},null,2)} rows={3} className="w-full rounded border border-border bg-bg p-2 text-xs font-mono" onBlur={e=>{try{const value=JSON.parse(e.target.value);if(!value||Array.isArray(value)||typeof value!=="object")throw new Error("Enter a JSON object");setConfig("variables",value);e.target.setCustomValidity("");}catch{e.target.setCustomValidity("Enter a valid JSON object");e.target.reportValidity();}}}/></label><label className="block md:col-span-2"><span className="text-xs text-text-muted">Allowed destination prefixes (optional)</span><input key={node.id+"-prefixes"} className="w-full rounded border border-border bg-bg p-2 text-sm" placeholder="desk-east-, desk-west-" defaultValue={((node.config?.destination_prefixes || []) as string[]).join(", ")} onChange={e=>setConfig("destination_prefixes",e.target.value.split(/[,\s]+/).filter(Boolean))}/><span className="block text-xs text-text-muted">Include future browser lines. End each prefix with a hyphen. Exact selections keep their published owner.</span></label><div className="md:col-span-2"><span className="text-xs text-text-muted">Permitted individual destinations</span>{destinations.filter(d=>d.enabled && d.kind==="browser" && d.config.capacity).map(d=><label key={d.id} className="flex items-center gap-2 text-xs py-1"><input type="checkbox" checked={((node.config?.destination_ids || []) as string[]).includes(d.id)} onChange={e=>{const ids=(node.config?.destination_ids || []) as string[];setConfig("destination_ids",e.target.checked?[...ids,d.id]:ids.filter(id=>id!==d.id));}}/>{d.name}</label>)}</div></> : null}
      {node.type === "decision" ? <><Field label="Maximum decision attempts (1–100)" type="number" value={String(node.config?.max_attempts ?? 1)} onChange={v=>setConfig("max_attempts",Number(v))}/><Field label="Total wait ceiling (5–1800 seconds)" type="number" value={String(node.config?.total_wait_seconds ?? 300)} onChange={v=>setConfig("total_wait_seconds",Number(v))}/><Field label="Function error retries (0–5)" type="number" value={String(node.config?.function_retry_limit ?? 0)} onChange={v=>setConfig("function_retry_limit",Number(v))}/><Field label="Retry delay (1–30 seconds)" type="number" value={String(node.config?.retry_delay_seconds ?? 2)} onChange={v=>setConfig("retry_delay_seconds",Number(v))}/><label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={Boolean(node.config?.allow_repeat)} onChange={e=>setConfig("allow_repeat",e.target.checked)}/>Allow the same adviser again</label><label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={Boolean(node.config?.callback_on_ai)} onChange={e=>setConfig("callback_on_ai",e.target.checked)}/>Create callback opportunity after AI handling</label></> : null}
      {node.type === "queue" ? <QueueStepConfiguration node={node} nodes={nodes} queues={queues} destinations={destinations} groups={groups} update={update} /> : null}
      {node.type === "announcement" ? <label className="block md:col-span-2"><span className="mb-1 block text-xs text-text-muted">Message</span><textarea rows={2} value={String(node.config?.text || "")} onChange={(event) => setConfig("text", event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-1 text-sm" /></label> : null}
      {node.type === "destination" ? <label className="block"><span className="mb-1 block text-xs text-text-muted">Destination</span><select value={String(node.config?.destination_id || "")} onChange={(event) => setConfig("destination_id", event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs"><option value="">Select destination</option>{destinations.map((item) => <option value={item.id} key={item.id}>{item.name} · {item.kind}</option>)}</select></label> : null}
      {node.type === "ring_group" ? <label className="block"><span className="mb-1 block text-xs text-text-muted">Ring group</span><select value={String(node.config?.ring_group_id || "")} onChange={(event) => setConfig("ring_group_id", event.target.value)} className="h-8 w-full rounded border border-border bg-bg px-2 text-xs"><option value="">Select group</option>{groups.map((item) => <option value={item.id} key={item.id}>{item.name} · {item.strategy}</option>)}</select></label> : null}
      {node.type === "schedule" ? <><Field label="Timezone" value={String(node.config?.timezone || "Europe/Paris")} onChange={(value) => setConfig("timezone", value)} /><div className="grid grid-cols-2 gap-2"><Field label="Opens" value={String(node.config?.start || "09:00")} onChange={(value) => setConfig("start", value)} type="time" /><Field label="Closes" value={String(node.config?.end || "18:00")} onChange={(value) => setConfig("end", value)} type="time" /></div><NextSelect label="When open" value={node.branches?.open || ""} onChange={(value) => setBranch("open", value)} /><NextSelect label="When closed" value={node.branches?.closed || ""} onChange={(value) => setBranch("closed", value)} /></> : null}
      {node.type === "dtmf_menu" ? <><label className="block md:col-span-2"><span className="mb-1 block text-xs text-text-muted">Prompt</span><textarea rows={2} value={String(node.config?.prompt || "")} onChange={(event) => setConfig("prompt", event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-1 text-sm" /></label>{Object.keys(node.branches || {}).map((digit) => <NextSelect key={digit} label={digit === "default" ? "Invalid key / timeout" : `Key ${digit}`} value={node.branches?.[digit] || ""} onChange={(value) => setBranch(digit, value)} />)}</> : null}
      {node.type === "caller_match" ? <><Field label="Caller prefixes (comma separated)" value={Array.isArray(node.config?.prefixes) ? (node.config?.prefixes as string[]).join(", ") : ""} onChange={(value) => setConfig("prefixes", value.split(",").map((item) => item.trim()).filter(Boolean))} /><span /><NextSelect label="Match" value={node.branches?.match || ""} onChange={(value) => setBranch("match", value)} /><NextSelect label="Otherwise" value={node.branches?.default || ""} onChange={(value) => setBranch("default", value)} /></> : null}
      {node.type === "ring_group" || (node.type === "destination" && ["pstn","sip"].includes(destinations.find(d=>d.id===node.config?.destination_id)?.kind||"")) ? <NextSelect label="If no one answers (empty ends the call)" value={node.branches?.no_answer || node.next || ""} onChange={value=>setBranch("no_answer",value)} /> : null}
      {node.type === "announcement" ? <NextSelect /> : null}
      {!(["branch", "decision", "queue", "announcement", "schedule", "caller_match", "dtmf_menu", "destination", "ring_group", "voicemail", "reject", "hangup"].includes(node.type)) ? <NextSelect /> : null}
    </div>
  );
}

const PANEL_VIEWS = [
  ["routing", "Routing"], ["calls", "Calls"], ["audio-health", "Audio health"], ["numbers", "Numbers"],
  ["addresses", "Addresses"], ["bundles", "Compliance"], ["statistics", "Statistics"], ["settings", "Settings"],
] as const;
type PanelView = (typeof PANEL_VIEWS)[number][0];

export default function CallsPanel(props: NativePanelProps) {
  const [view, setView] = useState<PanelView>(() => {
    const tab = new URLSearchParams(window.location.search).get("tab");
    return tab === "statistics" || tab === "audio-health" || tab === "settings" ? tab : "calls";
  });
  const leaveGuard = useRef<(() => Promise<boolean>) | null>(null);
  const openView = useCallback(async (next: PanelView) => {
    if (leaveGuard.current && !await leaveGuard.current()) return;
    setView(next);
  }, []);
  const key = `${props.projectId}:${props.installId}`;
  return (
    <div className="h-full min-h-0 min-w-0 max-w-full flex flex-col bg-bg text-text">
      <nav className="shrink-0 min-h-11 max-w-full overflow-x-auto border-b border-border px-2 flex items-center gap-1" aria-label="Telephony views">
        {PANEL_VIEWS.map(([id, label]) => (
          <button key={id} type="button" aria-current={view === id ? "page" : undefined} onClick={() => { if (id !== view) void openView(id); }}
            className={`h-8 px-3 rounded text-sm whitespace-nowrap ${view === id ? "bg-bg-subtle font-medium" : "text-text-muted hover:bg-bg-subtle"}`}>{label}</button>
        ))}
      </nav>
      <div className="min-h-0 min-w-0 flex-1 flex flex-col">
        <CallsView key={key} {...props} view={view} openView={(next) => void openView(next)} />
        {view === "statistics" ? <CallStatistics key={key} {...props}/> : null}
        {view === "audio-health" ? <AudioHealthView key={key} {...props} /> : null}
        {view === "routing" ? <RoutingView {...props} leaveGuard={leaveGuard} onOpenNumbers={() => void openView("numbers")} /> : null}
        {view === "numbers" || view === "addresses" || view === "bundles"
          ? <NumberWorkspace key={key} {...props} view={view}/> : null}
      </div>
    </div>
  );
}
