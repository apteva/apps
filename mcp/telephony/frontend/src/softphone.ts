import {diagnosticID, requestDiagnostic} from "./telemetry";
import {AutomaticAnswer,type AutoAnswerSnapshot} from "./auto-answer";
import {validateNetworkPolicy,type NetworkPolicy} from "./network-policy";
import {withNetworkAbort,type NetworkCheckResult,type NetworkCheckOptions} from "./network-check";
import { AudioRecoveryLoop } from "./audio-recovery";
import { mediaFailure, mediaDiagnosticID, boundedMediaRequest, mediaCurrentGeneration } from "./media-lease";
import type { CallListenerOptions } from "./listener";
import { MediaLease, mediaRecoveryContext, safeMediaSessionEvent, type MediaInitiatingAction, type MediaRecoveryContext, type MediaSessionEvent } from "./media-lease";
import { DEFAULT_SOFTPHONE_AUDIO_OPTIONS, playbackBufferOptions, type SoftphoneCallbacks, type SoftphoneMediaReadiness, type SoftphoneAudioHealth, type SoftphoneAudioOptions, type SoftphoneCallStatus, type SoftphoneDiagnostics, type SoftphoneState } from "../../ui/softphone-audio";
import { createBrowserAudio, type AudioConnection, type AudioRuntime } from "./audio";
import { RecoveryRecorder, runRecoveryChecks, type MediaRecoveryRecord, type RecoveryEvidence } from "./media-recovery-record";
import { rtcRecoveryLimits } from "./webrtc-audio";
import { measureAudioSetup } from "../../ui/audio-setup";
import { isIncomingBrowserCall, isTerminalCall, isDialRefusal, TelephonyPhoneBusyError, type AnswerRequest, type Call, type CallControlResult, type CallSession, type CallTermination, type CallTransfer, type DialRequest, type TelephonyClient } from "./client";

/** Carrier progress; connected is exposed only after browser media is live. */
export type SoftphonePhase = "idle" | "placing" | "ringing" | "connected" | "ended";
export interface RingbackOptions { country?: string }

export function phaseForStatus(status?: string): SoftphonePhase {
  if (!status) return "placing";
  if (isTerminalCall(status)) return "ended";
  if (status === "ringing") return "ringing";
  if (status === "answered" || status === "in-progress") return "connected";
  return "placing";
}

export interface SoftphoneSnapshot {
  readonly autoAnswer?:AutoAnswerSnapshot;
  readonly callId?: string;
 readonly networkCheck?: NetworkCheckResult;
 readonly networkChecking?:boolean;
  readonly carrierStatus?: string;
  readonly audioState: SoftphoneState | "idle";
  readonly busy: boolean;
  readonly muted: boolean;
  readonly detail?: string;
  readonly phase: SoftphonePhase;
  /** Retained after the call ends until the next dial or answer. */
  readonly termination?: CallTermination;
  readonly answeredBy?: string;
  readonly endedAt?: string;
  readonly holdState?: Call["hold_state"];
  readonly recordingState?: Call["recording_state"];
  readonly controlError?: string;
  readonly capabilities?: Call["capabilities"];
  /** The transfer of this call that is ringing, if any. */
  readonly transfer?: CallTransfer;
  /** Set when this browser's call was answered by the colleague it was transferred to. */
  readonly transferred?: boolean;
}
export interface SoftphoneOptions {
  /** Opt-in inbound pickup only. Keeps up to three seconds after Answer. */
  pickupSpeechBuffer?: boolean;
  onPickupSpeech?: (callId: string, stats: import("../../ui/pickup-speech").PickupSpeechStats) => void;
 /** Idle-only network readiness checks. Enabled by the bundled panel, opt-in for existing hosts. */
 networkCheck?: boolean;
 /** Optional visibility gate for scheduled probes. Manual checks remain available. */
 allowScheduledNetworkCheck?: () => boolean;
 onNetworkCheck?: (result:NetworkCheckResult)=>void;
  onAutoAnswer?: (value:AutoAnswerSnapshot)=>void;
  onMediaReadiness?: (event: SoftphoneMediaReadiness) => void;
	/** Applied to the shared browser runtime; defaults to websocket. */
	mediaTransport?: "websocket" | "webrtc" | "auto";
  audio?: Partial<SoftphoneAudioOptions>;
  /** 0 disables automatic status reconciliation; the host then calls observeCall. */
  pollIntervalMs?: number;
  onLevels?: (microphone: number, speaker: number) => void;
  onAudioHealth?: (health: SoftphoneAudioHealth) => void;
  onDiagnostics?: (value: SoftphoneDiagnostics) => void;
  onNotice?: (detail: string) => void;
  onSessionEvent?: (event: MediaSessionEvent) => void;
  /** Alternate device implementation for non-browser hosts or controlled tests. */
  audioRuntime?: AudioRuntime;
  /** Play a locally synthesized ringback while an outbound call rings. Off by default; pass a country code for its cadence (France otherwise). */
  ringback?: boolean | RingbackOptions;
  /** Open the WebRTC audio connection while an offered call rings, so
   * answering does not wait for it. Needs observeCalls; WebRTC and automatic
   * transport only. On by default. */
  ringStandby?: boolean;
  /** How long an automatic answer waits for a ring-time connection that is
   * still opening before it connects anew. 3000 ms by default. */
  ringStandbyWaitMs?: number;
}

const message = (error: unknown) => error instanceof Error ? error.message : String(error);

/** Which session and connection a set of audio callbacks belongs to. */
interface AudioRef { session: CallSession; audio?: AudioConnection; state?: [SoftphoneState, string | undefined]; settled?: () => void }
// A candidate's ready, peer and call status arrive together just after its setup
// resolves, so this only runs out when something is wrong with the candidate.
const HANDOVER_LIVE_WAIT_MS=1000;

/** One human operator's call. UI frameworks subscribe to immutable snapshots. */
export class HeadlessSoftphone {
  private snapshot: SoftphoneSnapshot = Object.freeze({ audioState: "idle", busy: false, muted: false, phase: "idle" });
  private listeners = new Set<(state: SoftphoneSnapshot) => void>();
  private audio?: AudioConnection;
  private session?: CallSession;
  private disposed = false;
  private generation = 0;
  private cancellation = new AbortController();
  private hangingUp?: Promise<void>;
  private controlPending?: Promise<CallControlResult>;
  private intent?: { value: string; request: DialRequest };
  private lease?: MediaLease;
  private timer?: ReturnType<typeof setTimeout>;
  private polling?: AbortController;
  private hasStatusPush=false;
  private automaticRecovery?:AudioRecoveryLoop;
  private recoveryRecords:{callId:string;record:MediaRecoveryRecord}[]=[];
  private flushingRecoveryRecords=false;
  private handover?:{abort:AbortController;candidate?:AudioConnection};
  // Generations this tab's candidates held. A 409 naming one means a handover
  // committed but its connection died before this tab could learn of it.
  private ownGenerations=new Set<string>();
  private hasLiveAudio=false;
  private uncertainAttachment?:{diagnostics:MediaRecoveryContext&{previous_session_id?:string};expected?:string};
  private scheduleStatusPoll?: () => void;
  private outbound = false;
  private ringing = false;
  private readonly runtime: AudioRuntime;
  private audioOptions: SoftphoneAudioOptions;
  private preferredPlayback:Pick<SoftphoneAudioOptions,"playbackTargetMs"|"playbackMinMs"|"playbackMaxMs">={};
  private preferredMediaTransport: SoftphoneAudioOptions["mediaTransport"];
 private networkTimer?:ReturnType<typeof setTimeout>;
 private networkRequest?:AbortController;
 private readonly networkChanged=()=>{if(this.disposed)return;if(this.snapshot.networkCheck)this.update({networkCheck:{...this.snapshot.networkCheck,state:"inconclusive"}});this.scheduleNetworkCheck(1000);};
  private readonly interval: number;
  private readonly autoAnswer:AutomaticAnswer;
  private autoPrepared=false;
  private automaticAnswerStartedAt?:number;
  private observedOffers=new Map<string,Call>();
  /** The call an answer is under way for, before its session arrives. */
  private answeringCallId?: string;
  // One ring-time connection per idle tab, for one offered call.
  // settled resolves once it is ready or dropped.
  private standby?:{callId:string;ref:AudioRef;audio:AudioConnection;abort:AbortController;settled:Promise<void>;settle:()=>void;id?:string;ready?:boolean;claiming?:boolean};
  private standbyTried=new Set<string>();
  private standbyPausedUntil=0;

  constructor(readonly client: TelephonyClient, private readonly options: SoftphoneOptions = {}) {
    this.runtime = options.audioRuntime ?? createBrowserAudio(client.app);
    this.audioOptions = { ...DEFAULT_SOFTPHONE_AUDIO_OPTIONS, ...options.audio, ...(options.mediaTransport ? { mediaTransport: options.mediaTransport } : {}) };
    this.preferredMediaTransport=this.audioOptions.mediaTransport;
    this.preferredPlayback={playbackTargetMs:this.audioOptions.playbackTargetMs,playbackMinMs:this.audioOptions.playbackMinMs,playbackMaxMs:this.audioOptions.playbackMaxMs};
    playbackBufferOptions(this.audioOptions);
    this.interval = options.pollIntervalMs ?? 2000;
    if (!Number.isFinite(this.interval) || (this.interval !== 0 && this.interval < 100)) throw new Error("Call poll interval must be 0 or at least 100 ms");
    this.autoAnswer=new AutomaticAnswer(client,{
      watchUpdate:calls=>this.observeCalls(calls),
      busy:()=>this.disposed||this.snapshot.busy||Boolean(this.session)||Boolean(this.hangingUp),
      prepare:async()=>{this.cancelNetworkCheck();await this.runtime.preflight(this.audioOptions);this.autoPrepared=true;},
      releasePreparation:()=>{if(this.options.pollIntervalMs!==0&&!this.standby?.claiming)this.dropStandby();this.runtime.cancelPreparation?.();this.autoPrepared=false;},
      ...(this.runtime.playAutoAnswerWarning?{warning:async(windowMs:number,signal:AbortSignal)=>{
        signal.throwIfAborted();
        const cancel=()=>{this.runtime.cancelPreparation?.();this.autoPrepared=false;};
        signal.addEventListener("abort",cancel,{once:true});
        try{
          if(!this.autoPrepared||this.runtime.isPrepared?.()===false){await this.runtime.preflight(this.audioOptions);this.autoPrepared=true;}
          signal.throwIfAborted();
          await this.runtime.playAutoAnswerWarning!(this.audioOptions,windowMs,signal);
        }finally{signal.removeEventListener("abort",cancel);if(signal.aborted)cancel();}
      }}:{}),
      answer:(id,dest,session,warningCompleted)=>this.answer(id,{destination_id:dest,auto_answer_session:session,auto_answer_warning_completed:warningCompleted}),
      changed:value=>{
        const stage=value.code==="warning_started"?"warning_attempted":value.code==="warning_completed"?"warning_completed":value.code?.startsWith("warning_")||value.code==="auto_answer_warning_unsupported"?"warning_failed":["pickup_canceled","offer_withdrawn","offer_expired","adviser_unavailable","another_call_started"].includes(value.code??"")?"auto_answer_canceled":undefined;
        const offer=value.eventCallId?this.observedOffers.get(value.eventCallId)?.ring_offers?.find(o=>o.id===value.offerId):undefined;
        if(stage&&offer&&value.eventCallId)void this.client.reportOfferEvent({call_id:value.eventCallId,offer_id:offer.id,stage,code:value.code,event_id:`auto-${offer.id}-${value.code}`}).catch(()=>{});
        this.update({autoAnswer:value});try{this.options.onAutoAnswer?.(value);}catch{/* observer isolation */}},
    },this.interval!==0);
    if(options.networkCheck){globalThis.addEventListener?.("online",this.networkChanged);this.scheduleNetworkCheck(500+Math.random()*15000);}
  }

  private scheduleNetworkCheck(delay=300000+Math.random()*60000){
    if(!this.options.networkCheck||this.disposed)return;
    clearTimeout(this.networkTimer);
    this.networkTimer=setTimeout(()=>{if(!this.session&&!this.snapshot.busy&&this.options.allowScheduledNetworkCheck?.()!==false&&(typeof document==="undefined"||document.visibilityState!=="hidden"))void this.checkNetwork().catch(()=>{});else this.scheduleNetworkCheck();},delay);
  }
  private cancelNetworkCheck(){if(this.snapshot.networkChecking)this.update({networkChecking:false});clearTimeout(this.networkTimer);this.networkRequest?.abort();this.networkRequest=undefined;this.client.cancelNetworkChecks();}
  /** Does not alter busy/call state; dial and answer synchronously cancel it. */
  async checkNetwork(options:NetworkCheckOptions={}):Promise<NetworkCheckResult>{
    this.assertOpen();if(this.session||this.snapshot.busy||!this.client.networkChecksAllowed)throw Error("Network checks pause during calls or incoming offers");
    this.cancelNetworkCheck();const controller=new AbortController();this.networkRequest=controller;const unregister=this.client.registerNetworkCheck(controller);this.update({networkChecking:true});
    const cancel=()=>controller.abort();options.signal?.addEventListener("abort",cancel,{once:true});if(options.signal?.aborted)cancel();
    let profileDeadline:ReturnType<typeof setTimeout>|undefined;
    try{
      // Policy discovery is never on the call-admission path. A slow or old
      // server cannot stall answering, microphone preparation or cancellation.
      const profileController=new AbortController(),cancelProfile=()=>profileController.abort();controller.signal.addEventListener("abort",cancelProfile,{once:true});
      profileDeadline=setTimeout(cancelProfile,3000);
      let enabled=true;
      try {const view=await withNetworkAbort(this.client.networkPolicy({},profileController.signal),profileController.signal);const profile=validateNetworkPolicy(view.effective);enabled=profile.background_check;
        if(!controller.signal.aborted&&!this.session&&!this.snapshot.busy)this.applyNetworkPolicy(view.configured===false?undefined:profile);
      }catch { /* optional policy discovery never breaks existing calls */ }
      finally {clearTimeout(profileDeadline);controller.signal.removeEventListener("abort",cancelProfile);}
      if(!enabled && !options.paths)return {state:"unavailable",checkedAt:new Date().toISOString(),paths:[]};
      const result=await this.client.checkNetwork({...options,signal:controller.signal});
      if(this.networkRequest===controller&&!controller.signal.aborted){this.update({networkCheck:result});try{this.options.onNetworkCheck?.(result);}catch{/* observer isolation */}}
      return result;
    }finally{unregister();clearTimeout(profileDeadline);options.signal?.removeEventListener("abort",cancel);if(this.networkRequest===controller){this.networkRequest=undefined;this.update({networkChecking:false});this.scheduleNetworkCheck();}}
  }

  /** Applies to the next attachment, without restarting an existing call. */
  applyNetworkPolicy(value?:NetworkPolicy):void {
    this.assertOpen();
    if(value===undefined){if(this.audioOptions.networkProfile)this.audioOptions={...this.audioOptions,...this.preferredPlayback,networkProfile:undefined,mediaTransport:this.preferredMediaTransport};return;}
    const profile=validateNetworkPolicy(value);
    this.audioOptions={...this.audioOptions,networkProfile:profile,playbackTargetMs:profile.playback_target_ms,playbackMinMs:Math.min(this.preferredPlayback.playbackMinMs??60,profile.playback_target_ms),playbackMaxMs:profile.playback_max_ms,mediaTransport:profile.media_transport==="inherit"?this.preferredMediaTransport:profile.media_transport};
  }

  /** New listener/coach sessions inherit this softphone's current audio profile. */
  createCallListener(options:CallListenerOptions = {}) { this.assertOpen(); return this.client.createCallListener({...this.audioOptions,...options.audio,...options}); }

  getSnapshot = (): SoftphoneSnapshot => this.snapshot;
  subscribe = (listener: (state: SoftphoneSnapshot) => void): (() => void) => {
    this.assertOpen();
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  private update(patch: Partial<SoftphoneSnapshot>) {
    const next={...this.snapshot,...patch};
    if(next.callId && phaseForStatus(next.carrierStatus)==="connected") next.phase=next.audioState==="live"?"connected":"placing";
    this.snapshot = Object.freeze(next);
    for (const listener of this.listeners) {
      // Host rendering must not interrupt call cleanup or start another dial.
      try { listener(this.snapshot); } catch { /* isolate observer failures */ }
    }
  }
  private assertOpen() { if (this.disposed) throw new Error("Softphone has been disposed"); }
  private assertCurrent(generation: number) {
    if (this.disposed || generation !== this.generation || this.cancellation.signal.aborted) throw new Error("Softphone operation cancelled");
  }
  private invalidate(keepPreparation=false): number {
    if(!keepPreparation){this.runtime.cancelPreparation?.();this.autoPrepared=false;}
    this.automaticRecovery?.stop();this.automaticRecovery=undefined;this.uncertainAttachment=undefined;
    this.cancelHandover();
    this.cancellation.abort();
    this.cancellation = new AbortController();
    return ++this.generation;
  }
  // Audio recovery swaps in a new session for the same call at any moment, so
  // a call operation recognises its call by ID and generation.
  private sameCall(session: CallSession, generation: number) { return this.current(generation) && this.session?.call_id === session.call_id; }
  private current(generation: number) { return !this.disposed && generation === this.generation; }
  private finish(generation: number) {
    if (this.current(generation)) { this.runtime.cancelPreparation?.(); this.update({ busy: false }); }
  }
  // Device permission and audio startup may never settle. Cancellation must
  // free controls immediately; the runtime still owns cleanup of late devices.
  private cancellable<T>(pending: Promise<T>, generation: number): Promise<T> {
    const signal = this.cancellation.signal;
    return new Promise<T>((resolve, reject) => {
      const cancel = () => { signal.removeEventListener("abort", cancel); reject(new Error("Softphone operation cancelled")); };
      signal.addEventListener("abort", cancel, { once: true });
      pending.then(resolve, reject).finally(() => signal.removeEventListener("abort", cancel));
      if (!this.current(generation) || signal.aborted) cancel();
    });
  }
  private assertIdle(requireIdle: boolean) {
    this.assertOpen();
    if (this.snapshot.busy || this.hangingUp || (requireIdle && this.session)) throw new Error("Softphone already has an active operation or call");
  }
  private begin(requireIdle: boolean,keepPreparation=false): number {
 this.cancelNetworkCheck();
    this.assertIdle(requireIdle);
    const generation = this.invalidate(keepPreparation);
    this.update({ busy: true, detail: undefined });
    return generation;
  }

  private async prepareAudio(generation: number, microphone: boolean): Promise<MediaSessionEvent[]> {
    const events: MediaSessionEvent[] = [];
    const emit = (event: MediaSessionEvent) => { if (this.current(generation) && !this.cancellation.signal.aborted) events.push(safeMediaSessionEvent(event)); };
    try {
      await this.cancellable(measureAudioSetup(microphone ? "audio_preflight" : "audio_prepare", emit, () => microphone
        ? this.runtime.preflight(this.audioOptions, emit)
        : this.runtime.prepare?.(this.audioOptions, emit) ?? Promise.resolve()), generation);
      this.assertCurrent(generation);
      return events;
    } catch (error) {
      if (this.current(generation)) for (const event of events) this.reportSessionEvent(event);
      throw error;
    }
  }

  async dial(input: Omit<DialRequest, "idempotency_key"> & { idempotency_key?: string }): Promise<string> {
    this.autoAnswer.cancel(undefined,"another_call_started");
    this.dropStandby();
    const generation = this.begin(true);
    let placed: CallSession | undefined;
    let attached = false;
    try {
      this.assertCurrent(generation);
      const normalized = { to: input.to.trim(), from: input.from?.trim(), timeout_sec: input.timeout_sec, recording: input.recording };
      const value = JSON.stringify(normalized);
      if (!this.intent || this.intent.value !== value || (input.idempotency_key && input.idempotency_key !== this.intent.request.idempotency_key)) {
        this.intent = { value, request: { ...normalized, idempotency_key: input.idempotency_key || crypto.randomUUID() } };
      }
      const setupEvents = await this.prepareAudio(generation, true);
      this.assertCurrent(generation);
      // Do not abort a write whose carrier outcome would then be unknown.
      placed = await this.client.place(this.intent.request);
      this.intent = undefined;
      this.assertCurrent(generation);
      attached = true;
      this.outbound = true;
      await this.attachAudio(placed, generation, setupEvents);
      return placed.call_id;
    } catch (error) {
      if (placed && (this.current(generation) || !attached || this.disposed)) {
        await this.recoverStartup(placed, generation, async () => { await this.client.hangup(placed!.call_id); });
      }
      // A busy line or a refusal placed nothing: the next dial is a new request.
      if (error instanceof TelephonyPhoneBusyError || !placed && isDialRefusal(error)) this.intent = undefined;
      if (this.current(generation)) this.update({ detail: message(error) });
      throw error;
    } finally { this.finish(generation); }
  }

  /** Explicit session opt-in; invoke from a user gesture to prepare browser audio. */
  setAutoAnswerAvailable(available:boolean,options:{takeover?:boolean}={}):Promise<void>{return this.autoAnswer.setAvailable(available,options.takeover);}
  answerAutoAnswerNow():void{this.autoAnswer.answerNow();}
  cancelAutoAnswer(callId?:string):void{this.autoAnswer.cancel(callId);}
  /** Hosts that disable polling feed the same complete permission-scoped call list. */
  observeCalls(calls:Call[]):void{this.observedOffers=new Map(calls.map(c=>[c.id,c]));for(const call of calls)this.observeCall(call);this.autoAnswer.observe(calls);this.syncStandby();}

  private syncStandby(){
    const entry=this.standby,offered=(id:string)=>{const call=this.observedOffers.get(id);return call!==undefined&&isIncomingBrowserCall(call);};
    // While an answer is claiming it, the call stops being an offer: keep it.
    if(entry&&!entry.claiming&&(!offered(entry.callId)||!this.idleForStandby()||entry.ready&&!entry.audio.standing?.()))this.dropStandby();
    for(const id of this.standbyTried)if(!this.observedOffers.has(id))this.standbyTried.delete(id);
    if(this.standby||!this.idleForStandby()||Date.now()<this.standbyPausedUntil)return;
    const transport=this.audioOptions.mediaTransport;
    if(this.options.ringStandby===false||(transport!=="webrtc"&&transport!=="auto")||typeof RTCPeerConnection!=="function")return;
    // A transfer offers a connected call; ring-time connections are for pending calls only.
    for(const call of this.observedOffers.values())if(isIncomingBrowserCall(call)&&!call.transfer&&!this.standbyTried.has(call.id)){this.openStandby(call);return;}
  }
  private idleForStandby(){return !this.disposed&&!this.session&&!this.snapshot.busy&&!this.hangingUp;}
  private openStandby(call:Call){
    this.standbyTried.add(call.id);
    const ref:AudioRef={session:{call_id:call.id,media_url:""}};
    let audio:AudioConnection;
    try{audio=this.runtime.create(this.audioCallbacks(ref));}catch{return;}
    if(!audio.standby){try{audio.stop();}catch{/* adapters must not block */}return;}
    // Its callbacks stay inert until an answer adopts it as this.audio.
    ref.audio=audio;
    let settle=()=>{};
    const settled=new Promise<void>(resolve=>{settle=resolve;});
    const entry:NonNullable<HeadlessSoftphone["standby"]>={callId:call.id,ref,audio,abort:new AbortController(),settled,settle};
    this.standby=entry;
    const destination=call.ring_offers?.find(offer=>offer.kind==="browser")?.destination_id;
    void (async()=>{
      try{
        const grant=await this.client.standby(call.id,{destination_id:destination},entry.abort.signal);
        if(this.standby!==entry)return;
        entry.id=grant.standby_id;
        await audio.standby!(grant.url,{...this.audioOptions});
        if(this.standby===entry){entry.ready=true;entry.settle();}
      }catch(error){
        // An install without ring-time connections is not asked again for a while.
        const status=(error as {status?:number})?.status,body=String((error as {body?:unknown})?.body??"");
        if(status===404||/standby_disabled|webrtc_unavailable/.test(body))this.standbyPausedUntil=Date.now()+600000;
        if(this.standby===entry)this.dropStandby();
      }
    })();
  }
  // Resolves with the milliseconds waited once the ring-time connection is
  // ready or gone, or when the wait runs out.
  private waitForStandby(entry:NonNullable<HeadlessSoftphone["standby"]>):Promise<number>{
    const started=Date.now();
    let timer:ReturnType<typeof setTimeout>|undefined;
    const limit=new Promise<void>(resolve=>{timer=setTimeout(resolve,Math.max(0,this.options.ringStandbyWaitMs??3000));});
    return Promise.race([entry.settled,limit]).then(()=>Date.now()-started).finally(()=>clearTimeout(timer));
  }
  private dropStandby(){
    const entry=this.standby;if(!entry)return;
    this.standby=undefined;entry.abort.abort();entry.settle();
    try{entry.audio.stop();}catch{/* adapters must not block */}
  }
  async answer(id: string, request: AnswerRequest = {}): Promise<void> {
    const clickedAt = new Date().toISOString();
    // A second click must not take over the first one's bookkeeping: cancel()
    // finds the answer under way by it.
    this.assertIdle(true);
    this.answeringCallId = id;
    try { return await this.answerCall(id, request, clickedAt); }
    finally { if (this.answeringCallId === id) this.answeringCallId = undefined; }
  }
  private async answerCall(id: string, request: AnswerRequest, clickedAt: string): Promise<void> {
    if(!request.auto_answer_session)this.autoAnswer.cancel(id);
    // A ready ring-time connection for this call lets the answer skip setup.
    // An automatic answer can come while it is still opening: the rest of its
    // setup is shorter than a new one. A manual pick-up claims at once instead.
    const standby=this.standby?.callId===id&&!request.rejoin?this.standby:undefined;
    const opening=standby&&request.auto_answer_session&&!standby.ready?standby:undefined;
    if(standby?.ready&&standby.id&&standby.audio.standing?.())request={...request,standby_id:standby.id};
    else if(!opening)this.dropStandby();
    const prepared=Boolean(request.auto_answer_session&&this.autoPrepared&&this.runtime.isPrepared?.()!==false);
    const generation = this.begin(true,prepared);
    // Only once this answer runs: a refused one must not pin the standby.
    if((request.standby_id||opening)&&this.standby?.callId===id)this.standby.claiming=true;
    const standbyWait=opening&&this.standby===opening?this.waitForStandby(opening):undefined;
    const signal = this.cancellation.signal;
    const manualPickup = !request.auto_answer_session && !request.rejoin;
    const requestID = manualPickup ? `tel-${diagnosticID()}` : undefined;
    const offer=this.observedOffers.get(id)?.ring_offers?.find(o=>o.kind==="browser"&&(!request.destination_id||o.destination_id===request.destination_id));
    const offerEvidence = offer && { call_id: id, offer_id: offer.id, request_id: requestID };
    let claim: Promise<CallSession> | undefined;
    let claimed: CallSession | undefined;
    let attached = false;
    let preparationFailed = false;
    const prepare = async () => {
      const startedAt = new Date().toISOString();
      let outcome = "completed";
      try {
        return await this.prepareAudio(generation, true);
      } catch (error) {
        preparationFailed = true;
        outcome = signal.aborted ? "cancelled" : "failed";
        throw error;
      } finally {
        if (manualPickup && offerEvidence) void this.client.reportOfferEvents([
          { ...offerEvidence, stage: "answer_audio_started", occurred_at: startedAt },
          { ...offerEvidence, stage: "answer_audio_finished", code: outcome },
        ]).catch(() => {});
      }
    };
    const requestClaim = async () => {
      this.assertCurrent(generation);
      claimed = await this.client.answer(id, request, requestID);
      return claimed;
    };
    try {
      this.assertCurrent(generation);
      // Start device preparation in the click's activation window. A manual
      // claim reserves the offer while the operator grants access to audio.
      const preparation = prepared ? Promise.resolve([]) : prepare();
      const incoming = this.observedOffers.get(id);
      if (this.options.pickupSpeechBuffer === true && !request.rejoin && !this.snapshot.muted &&
          incoming?.direction !== "outbound" && !incoming?.transfer) {
        this.runtime.beginPickup?.(stats => {
          if (this.current(generation)) {
            for (const [outcome, duration_ms] of Object.entries(stats)) {
              this.reportSessionEvent({timestamp:new Date().toISOString(), action:"pickup_speech", outcome, duration_ms});
            }
          }
          try { this.options.onPickupSpeech?.(id, stats); } catch { /* observer isolation */ }
        });
      }
      if (manualPickup) claim = requestClaim();
      if (offerEvidence) void this.client.reportOfferEvent({
        ...offerEvidence, stage: "answer_attempted", occurred_at: clickedAt,
      }).catch(() => {});
      const setupEvents = claim
        ? (await this.cancellable(Promise.all([preparation, claim]), generation))[0]
        : await preparation;
      if(standbyWait&&opening){
        const waited=await this.cancellable(standbyWait,generation);
        const ready=this.standby===opening&&opening.ready&&opening.id&&opening.audio.standing?.();
        if(ready)request={...request,standby_id:opening.id};
        else if(this.standby===opening)this.dropStandby();
        setupEvents.push({timestamp:new Date().toISOString(),action:"audio_transport",outcome:ready?"standby_awaited":"standby_not_ready",duration_ms:waited});
      }
      this.autoPrepared=false;
      this.automaticAnswerStartedAt=request.auto_answer_session?Date.parse(clickedAt):undefined;
      if(this.automaticAnswerStartedAt){
        const offered=this.snapshot.autoAnswer?.offerReceivedAt;
        if(offered)setupEvents.push({timestamp:new Date(offered).toISOString(),action:"automatic_answer",outcome:"offer_received"});
        setupEvents.push({timestamp:new Date(this.automaticAnswerStartedAt).toISOString(),action:"automatic_answer",outcome:"answer_started",code:this.snapshot.autoAnswer?.source,duration_ms:offered?this.automaticAnswerStartedAt-offered:undefined});
      }
      const session = claimed ?? await requestClaim();
      this.assertCurrent(generation);
      attached = true;
      this.outbound = false;
      await this.attachAudio(session, generation, setupEvents);
    } catch (error) {
      if (offerEvidence) {
        const diagnostic = requestDiagnostic(error);
        const code = signal.aborted ? "answer_cancelled" : preparationFailed ? "audio_preflight_failed"
          : diagnostic.code ?? (attached ? "audio_attach_failed" : "answer_request_failed");
        void this.client.reportOfferEvent({
          ...offerEvidence, stage: "answer_failed", code, request_id: requestID ?? diagnostic.requestId,
          session_generation: claimed?.session_generation,
        }).catch(() => {});
      }
      if (!attached && this.current(generation)) {
        this.cancellation.abort();
        this.runtime.cancelPreparation?.();
      }
      // The server may have accepted a claim even after local preparation
      // failed or was cancelled. Wait for its token and release only that claim.
      if (claim && !claimed) await claim.catch(() => {});
      if (this.standby?.callId === id) this.dropStandby();
      if (claimed && (this.current(generation) || !attached || this.disposed)) {
        const session = claimed;
        await this.recoverStartup(session, generation, () => this.client.release(session));
      }
      if (this.current(generation)) this.update({ detail: message(error) });
      throw error;
    } finally { this.finish(generation); }
  }

  private async recoverStartup(session: CallSession, generation: number, cleanup: () => Promise<void>) {
    try {
      await cleanup();
      if (this.current(generation)) this.clearCall();
    } catch {
      if (this.current(generation)) {
        this.session = session;
        this.update({ callId: session.call_id, audioState: "error" });
        this.startPolling();
      }
    }
  }

  /** Explicitly rejoin a known call after a reload; server permissions still apply. */
  async join(id: string): Promise<void> { await this.answer(id, { rejoin: true }); }

  /** Resume a backend-assigned call without placing a new carrier leg. */
  async attach(id: string, action: MediaInitiatingAction = "attach"): Promise<void> { await this.acquireSession(id, false, action); }

  /** Explicit supervisor action; normal attach/join cannot displace another user. */
  async takeover(id: string): Promise<void> { await this.acquireSession(id, true); }

  private async acquireSession(id: string, takeover: boolean, action: MediaInitiatingAction = "takeover"): Promise<void> {
    const generation = this.begin(true);
    this.dropStandby();
    try {
      const setupEvents = await this.prepareAudio(generation, true);
      this.assertCurrent(generation);
      const recovery=mediaRecoveryContext(takeover ? "takeover" : action);
      const session = await (takeover ? this.client.takeover(id,recovery) : this.client.attach(id,recovery));
      this.assertCurrent(generation);
      await this.attachAudio(session, generation, setupEvents);
      // The call was placed elsewhere, so its direction and current status are
      // unknown here. One read settles both instead of waiting for polling.
      await this.reconcileAttachedCall(session, generation);
    } catch (error) {
      if (this.current(generation)) this.update({ detail: message(error) });
      throw error;
    } finally { this.finish(generation); }
  }

  async reconnect(audio?: Partial<SoftphoneAudioOptions>, action: MediaInitiatingAction = "manual_reconnect"): Promise<void> {
    if (!this.session) throw new Error("No call to reconnect");
    const nextOptions = { ...this.audioOptions, ...audio };
    playbackBufferOptions(nextOptions);
    const generation = this.begin(false);
    this.configureAudio(audio??{});
    const id = this.session.call_id;
    const recovery=mediaRecoveryContext(action),previous_session_id=this.session.session_generation;
    const report=(outcome:string,extra:Partial<MediaSessionEvent>={})=>this.reportSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome,...recovery,previous_session_id,...extra});
    report("started");
    try {
      // Keep the current audio running while scripts prepare. Acquire a new
      // server generation only after preparation, preserving token ownership.
      const setupEvents = await this.prepareAudio(generation, false);
      let session:CallSession;
      try{session=await this.acquireRecoverySession(this.session!,{...recovery,previous_session_id},this.cancellation.signal);}
      catch(error){
        const f=mediaFailure(error),current=mediaCurrentGeneration(error);
        if(action==="automatic_retry" || f.code!=="media_session_changed" || !current)throw error;
        // An explicit user action may conditionally replace the observed current
        // generation. Automatic retry never displaces a newer attachment.
        this.assertCurrent(generation);
        session=await this.client.attach(id,{...mediaRecoveryContext(action),previous_session_id:current},{signal:this.cancellation.signal},current);
      }
      this.assertCurrent(generation);
      await this.attachAudio(session, generation, setupEvents);
      await this.reconcileAttachedCall(session, generation);
      report("connected",{session_id:session.session_generation});
    }
    catch (error) { report(this.current(generation)?"failed":"cancelled"); if (this.current(generation)) this.update({ detail: message(error) }); throw error; }
    finally { this.finish(generation); }
  }

  async hangup(): Promise<void> {
    this.assertOpen();
    if (this.hangingUp) return this.hangingUp;
    const session = this.session;
    if (!session) {
      // With a write in flight, retain the busy lock until its outcome is
      // known and the cancelled operation cleans up any accepted call.
      this.cancellation.abort();
      this.runtime.cancelPreparation?.();
      return;
    }
    // An inbound pick-up whose audio is not live yet gives the call back to
    // routing instead of ending it for the caller.
    const pickingUp = !this.outbound && !this.hasLiveAudio && Boolean(session.session_token);
    const generation = this.invalidate();
    this.stopAudio();
    this.update({ busy: true, audioState: "ended" });
    const pending = (async () => {
      try {
        let released = false;
        if (pickingUp) {
          try { await this.client.release(session); released = true; }
          catch (error) {
            // 409: the call connected meanwhile, so it is hung up instead.
            if ((error as { status?: number })?.status !== 409) throw error;
          }
        }
        if (!released) await this.client.hangup(session.call_id, session.session_token);
        if (this.current(generation)) this.clearCall();
      } catch (error) {
        if (this.current(generation)) {
          this.update({ audioState: "error", detail: message(error) });
          this.startPolling();
        }
        throw error;
      } finally { this.finish(generation); }
    })();
    this.hangingUp = pending;
    try { await pending; }
    finally { if (this.hangingUp === pending) this.hangingUp = undefined; }
  }

  /** One safe cancel for host apps, whatever the call's state. It declines
   * this browser's ringing offers for the call, gives back a pick-up that is
   * still connecting, and hangs up a connected call. It never ends a call that
   * another tab or device is answering. */
  async cancel(id?: string): Promise<void> {
    this.assertOpen();
    const session = this.session;
    if (session && (!id || session.call_id === id)) return this.hangup();
    if (!session && this.answeringCallId && (!id || this.answeringCallId === id)) return this.hangup();
    if (!id) return;
    this.autoAnswer.cancel(id);
    const offers = this.observedOffers.get(id)?.ring_offers?.filter(offer => offer.kind === "browser") ?? [];
    // An offer may have expired or moved on meanwhile; the call is unaffected.
    await Promise.all(offers.map(offer => this.client.declineOffer(id, offer.id).catch(() => {})));
  }

  /** Call controls act on this controller's current call, never dial a new leg. */
  hold(): Promise<CallControlResult> { return this.runCallControl("hold"); }
  resume(): Promise<CallControlResult> { return this.runCallControl("resume"); }
  pauseRecording(): Promise<CallControlResult> { return this.runCallControl("pauseRecording"); }
  resumeRecording(): Promise<CallControlResult> { return this.runCallControl("resumeRecording"); }

  /** Rings a colleague's destination or ring group while the caller is on hold.
   * The call stays here until they answer; if nobody does, it comes back. */
  async transfer(targetId: string, options: { note?: string; timeout_seconds?: number } = {}): Promise<CallTransfer> {
    this.assertOpen();
    const session = this.session;
    if (!session) throw new Error("No active call to transfer");
    const transfer = await this.client.transfer(session.call_id, { target_id: targetId, ...options });
    if (this.session?.call_id === session.call_id) this.update({ transfer, holdState: "held", detail: undefined });
    return transfer;
  }

  /** Stops this call's ringing transfer; the caller comes back to this browser. */
  async cancelTransfer(): Promise<void> {
    this.assertOpen();
    const session = this.session;
    if (!session) throw new Error("No active call");
    await this.client.cancelTransfer(session.call_id);
    if (this.session?.call_id === session.call_id) this.update({ transfer: undefined });
  }

  private async runCallControl(action: "hold" | "resume" | "pauseRecording" | "resumeRecording"): Promise<CallControlResult> {
    this.assertOpen();
    const session = this.session;
    if (!session) throw new Error("No active call to control");
    if (this.snapshot.busy || this.hangingUp || this.controlPending) throw new Error("Softphone already has an active operation");
    const generation = this.generation;
    this.update({ busy: true, detail: undefined });
    let pending: Promise<CallControlResult>;
    try { pending = this.client[action](session.call_id); }
    catch (error) {
      if (this.sameCall(session, generation)) this.update({ busy: false, detail: message(error) });
      throw error;
    }
    this.controlPending = pending;
    try {
      const result = await pending;
      if (this.sameCall(session, generation)) {
        this.update({ holdState: result.hold_state, recordingState: result.recording_state,
          controlError: result.control_error, capabilities: result.capabilities });
      }
      return result;
    } catch (error) {
      if (this.sameCall(session, generation)) this.update({ detail: message(error) });
      throw error;
    } finally {
      if (this.controlPending === pending) this.controlPending = undefined;
      if (this.sameCall(session, generation)) this.update({ busy: false });
    }
  }

  /** Device/processing changes apply on the next dial, answer, or reconnect. */
  configureAudio(options: Partial<SoftphoneAudioOptions>): void {
    this.assertOpen();
    const nextOptions = { ...this.audioOptions, ...options };
    playbackBufferOptions(nextOptions);
    if(options.mediaTransport!==undefined)this.preferredMediaTransport=options.mediaTransport;
    for(const key of ["playbackTargetMs","playbackMinMs","playbackMaxMs"] as const)if(key in options)this.preferredPlayback[key]=options[key];
    this.audioOptions = nextOptions;
    if(nextOptions.networkProfile)this.applyNetworkPolicy(nextOptions.networkProfile);
  }

  setMuted(muted: boolean): void {
    this.assertOpen();
    if (muted) this.runtime.discardPickup?.();
    this.audio?.setMuted(muted);
    this.handover?.candidate?.setMuted(muted);
    this.update({ muted });
  }
  setOutputVolume(volume: number): void {
    this.assertOpen();
    if (!Number.isFinite(volume) || volume < 0 || volume > 1) throw new Error("Volume must be between 0 and 1");
    this.audioOptions.outputVolume = volume;
    this.audio?.setOutputVolume(volume);
    this.handover?.candidate?.setOutputVolume(volume);
  }
  sendDTMF(digits: string): void {
    this.assertOpen();
    if (!/^[0-9*#]+$/.test(digits)) throw new Error("Invalid DTMF digits");
    if (this.snapshot.audioState !== "live") throw new Error("Audio is not connected");
    this.audio?.sendDTMF(digits);
  }

  /** Call completion is authoritative; transient media errors keep the call controls. */
  observeCall(call: Pick<Call, "id" | "status"> & Partial<Pick<Call, "direction" | "answered_at" | "ended_at" | "answered_by" | "termination" | "hold_state" | "recording_state" | "control_error" | "capabilities">> & { transfer?: CallTransfer | null }): void {
    if (call.id === this.answeringCallId && isTerminalCall(call.status)) this.runtime.discardPickup?.();
    if (this.disposed || call.id !== this.session?.call_id) return;
    // Ringback depends on the call's direction, not on which method opened
    // it: a call placed by a backend and attached here is still outbound.
    if (call.direction) this.outbound = call.direction === "outbound";
    if (isTerminalCall(call.status)) {
      this.invalidate();
      this.clearCall(call.status);
      this.update({ busy: false, phase: "ended", termination: call.termination, answeredBy: call.answered_by ?? this.snapshot.answeredBy, endedAt: call.ended_at });
      return;
    }
    this.update({ carrierStatus: call.status, phase: phaseForStatus(call.status), answeredBy: call.answered_by ?? this.snapshot.answeredBy,
      holdState: call.hold_state ?? this.snapshot.holdState, recordingState: call.recording_state ?? this.snapshot.recordingState,
      controlError: call.control_error ?? this.snapshot.controlError, capabilities: call.capabilities ?? this.snapshot.capabilities,
      transfer: call.transfer?.status === "ringing" ? call.transfer : undefined });
    this.syncRingback();
  }

  private ringbackCountry(): string | undefined {
    const value = this.options.ringback;
    return typeof value === "object" && value ? value.country : undefined;
  }
  // Ringback is a local courtesy tone for outbound dials only; it starts when
  // the carrier reports ringing and stops on answer, hangup, or media loss.
  private syncRingback() {
    const wanted = this.outbound && Boolean(this.options.ringback) && this.snapshot.phase === "ringing" && this.audio !== undefined;
    if (wanted && !this.ringing) {
      this.ringing = true;
      try { this.audio?.startRingback?.(this.ringbackCountry()); } catch { this.ringing = false; }
    } else if (!wanted && this.ringing) {
      this.ringing = false;
      try { this.audio?.stopRingback?.(); } catch { /* audio may already be gone */ }
    }
  }

  private async attachAudio(session: CallSession, generation: number, setupEvents: MediaSessionEvent[] = []) {
    this.hasStatusPush=false;
    this.assertCurrent(generation);
    this.stopAudio();
    this.session = session;
    this.update({ callId: session.call_id, carrierStatus: undefined, audioState: "connecting", phase: "placing", termination: undefined, answeredBy: undefined, endedAt: undefined,
      holdState: undefined, recordingState: undefined, controlError: undefined, capabilities: undefined, transfer: undefined, transferred: undefined });
    // The server moved this call onto the ring-time connection; anything else
    // about that connection is no longer needed.
    const standby=this.standby;this.standby=undefined;
    const adopt=standby?.callId===session.call_id&&session.standby==="promoted"?standby:undefined;
    if(standby&&!adopt){standby.abort.abort();try{standby.audio.stop();}catch{/* adapters must not block */}}
    const ref:AudioRef=adopt?.ref??{session};
    ref.session=session;
    const current = () => !this.disposed && ref.audio !== undefined && this.audio === ref.audio;
    let audio: AudioConnection | undefined;
    try {
      this.assertCurrent(generation);
      audio = adopt?.audio ?? this.runtime.create(this.audioCallbacks(ref));
      ref.audio = audio;
      this.audio = audio;
      this.assertCurrent(generation);
      // These stages preceded session acquisition. Queue them in the chosen
      // runtime before startup so startup failures retain their evidence too.
      for (const event of setupEvents) this.reportSessionEvent(event);
      this.assertCurrent(generation);
      this.startPolling();
      this.startLease(session);
      audio.setMuted(this.snapshot.muted);
      // The transport's socket timeout starts after device/worklet setup.
      // Bound the complete operation too: those browser promises can stall.
      let startupTimer: ReturnType<typeof setTimeout> | undefined;
      try {
        await this.cancellable(Promise.race([
          audio.start(this.client.mediaURL(session, this.audioOptions.mediaTransport), this.audioOptions),
          new Promise<never>((_, reject) => {
            startupTimer = setTimeout(() => reject(new Error("Audio setup timed out. Check browser permissions and the network, then try again.")), this.audioOptions.mediaTransport === "auto" ? 40000 : 20000);
          }),
        ]), generation);
      } finally { clearTimeout(startupTimer); }
      this.assertCurrent(generation);
      if (!current()) throw new Error(this.snapshot.detail || "Audio connection ended during setup");
      audio.setMuted(this.snapshot.muted);
      this.syncRingback();
    } catch (error) {
      // An older permission/startup result must never stop a replacement call.
      if (current()) this.stopAudio();
      if (this.current(generation)) this.update({ audioState: "error", detail: message(error) });
      throw error;
    }
  }

  // Every callback is inert until this connection is the current one, so a
  // handover candidate cannot change call state before it replaces the old one.
  private audioCallbacks(ref:AudioRef):SoftphoneCallbacks {
    const current = () => !this.disposed && ref.audio !== undefined && this.audio === ref.audio;
    const notify = (callback: () => void) => { if (current()) { try { callback(); } catch { /* isolate host callbacks */ } } };
    let refreshing: Promise<string> | undefined;
    let refreshingContext: MediaRecoveryContext | undefined;
    return {
        refreshMediaURL: (requested,signal) => {
          const recovery=requested ?? mediaRecoveryContext("automatic_retry");
          if (refreshing) {
            this.reportSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"coalesced",...recovery,shared_attempt_id:refreshingContext?.attempt_id});
            return refreshing;
          }
          if (!current() || this.snapshot.busy) return Promise.reject(new Error("Audio recovery is not currently available"));
          const refreshGeneration = this.generation;
          const pending = (async () => {
            const previous_session_id=ref.session.session_generation;
            const fresh = await this.acquireRecoverySession(ref.session,{...recovery,previous_session_id},signal);
            this.assertCurrent(refreshGeneration);
            if (!current()) throw new Error("Audio connection no longer active");
            ref.session = fresh; this.session = fresh; this.startLease(fresh);
            this.reportSessionEvent({timestamp:new Date().toISOString(),action:"media_session",outcome:"replaced",...recovery,previous_session_id,session_id:fresh.session_generation});
            return this.client.mediaURL(fresh, this.audioOptions.mediaTransport);
          })();
          refreshing = pending; refreshingContext=recovery;
          const reset = () => { if (refreshing === pending) {refreshing = undefined;refreshingContext=undefined;} };
          void pending.then(reset, reset);
          return pending;
        },
        sessionDiagnostics: () => ({session_id:ref.session.session_generation}),
        onSessionEvent: event => notify(() => {
          const steps: Record<string,string> = {
            audio_assets: "Loading audio resources…", microphone_device: "Opening microphone…",
            audio_context: "Enabling browser playback…", audio_worklet: "Loading audio processor…",
            audio_transport: "Connecting audio transport…",
          };
          if (this.snapshot.busy && event.outcome === "started" && steps[event.action]) this.update({detail:steps[event.action]});
          this.options.onSessionEvent?.(safeMediaSessionEvent({...event,session_id:event.session_id??ref.session.session_generation}));
        }),
        onState: (audioState, detail,failure) => {
          ref.state=[audioState,detail];
          if (audioState !== "reconnecting" && audioState !== "connecting") ref.settled?.();
          if (!current()) return;
          if (audioState === "ended" && detail === "call.ended") {
            this.observeCall({ id: ref.session.call_id, status: "completed" });
            return;
          }
          if (audioState === "ended" && detail === "call.transferred") {
            // The colleague answered: the call continues in their browser.
            this.invalidate();
            this.clearCall();
            this.update({ busy: false, transferred: true, detail: "Call transferred" });
            return;
          }
          if(audioState==="live"){
            this.hasLiveAudio=true;
            void this.flushRecoveryRecords();
            if(this.automaticAnswerStartedAt){this.reportSessionEvent({timestamp:new Date().toISOString(),action:"automatic_answer",outcome:"audio_connected",duration_ms:Date.now()-this.automaticAnswerStartedAt});this.automaticAnswerStartedAt=undefined;}
          }
          this.update({ audioState, detail });
          this.scheduleStatusPoll?.();
          if (current() && (audioState === "error" || audioState === "ended")) {
            this.stopAudio();
            if (audioState === "error") {void this.reconcileFailedAudio(ref.session, this.generation);if(failure?.recoverable)this.scheduleAudioRecovery();}
          }
        },
        onRecoveryRecord: record => this.queueRecoveryRecord(ref.session.call_id,record),
        startHandover: (cause,evidence) => current() ? this.startHandover(ref,cause,evidence) : null,
        onMediaReadiness: event => notify(() => this.options.onMediaReadiness?.(event)),
        onLevels: (mic, speaker) => notify(() => this.options.onLevels?.(mic, speaker)),
        onAudioHealth: health => notify(() => this.options.onAudioHealth?.(health)),
        onDiagnostics: diagnostics => notify(() => this.options.onDiagnostics?.(diagnostics)),
        onNotice: detail => notify(() => this.options.onNotice?.(detail)),
        onCallStatus: status => notify(() => {this.hasStatusPush=true;this.observeCall({
          id: status.call_id, status: status.status, direction: status.direction, answered_at: status.answered_at, ended_at: status.ended_at,
          answered_by: status.answered_by, termination: status.termination, hold_state: status.hold_state,
          recording_state: status.recording_state, control_error: status.control_error, transfer: status.transfer,
        });this.scheduleStatusPoll?.();}),
    };
  }

  private cancelHandover(){
    const handover=this.handover;if(!handover)return;
    this.handover=undefined;handover.abort.abort();
    try{handover.candidate?.stop();}catch{/* adapters must not block cleanup */}
  }
  private startHandover(ref:AudioRef,cause:string,evidence:RecoveryEvidence):Promise<boolean>|null{
    if(this.handover||this.snapshot.busy||this.hangingUp||this.automaticRecovery||this.snapshot.audioState!=="live"||this.session!==ref.session||ref.session.attachment_guard_version!==1||!ref.session.session_generation)return null;
    const state={abort:new AbortController()} as NonNullable<HeadlessSoftphone["handover"]>;
    this.handover=state;
    return this.runHandover(ref,state,cause,evidence).catch(()=>false).finally(()=>{if(this.handover===state)this.handover=undefined;});
  }
  private async runHandover(ref:AudioRef,state:NonNullable<HeadlessSoftphone["handover"]>,cause:string,evidence:RecoveryEvidence):Promise<boolean>{
    const generation=this.generation,id=ref.session.call_id,signal=state.abort.signal;
    const live=()=>this.current(generation)&&!signal.aborted&&this.session===ref.session;
    const recovery=mediaRecoveryContext("automatic_retry");
    const recorder=new RecoveryRecorder(recovery.recovery_id,cause,evidence);
    const event=(outcome:string,extra:Partial<MediaSessionEvent>={})=>this.reportSessionEvent({timestamp:new Date().toISOString(),action:"handover",outcome,...recovery,...extra});
    let checks:Promise<void>|undefined;
    if(typeof location!=="undefined"&&typeof fetch==="function")try{checks=runRecoveryChecks(recorder,this.client.mediaURL(ref.session,"webrtc"),location.origin);}catch{/* evidence only */}
    const finish=(outcome:"handed_over"|"handover_failed"|"cancelled")=>{recorder.finish(outcome);const deliver=()=>this.queueRecoveryRecord(id,recorder.record);if(checks)void checks.then(deliver,deliver);else deliver();};
    let expected=ref.session.session_generation!;
    event("started",{code:cause,previous_session_id:expected});
    for(let attempt=1;attempt<=2&&live();attempt++){
      const context={...recovery,attempt_id:mediaDiagnosticID("attempt")};
      recorder.attempt(context.attempt_id);
      let candidate:AudioConnection|undefined;
      try{
        const fresh=await this.client.attach(id,{...context,previous_session_id:expected},{signal},expected,true);
        if(!live())break;
        if(fresh.handover_pending!==true)throw new Error("The server did not issue a candidate session");
        recorder.stage("session");
        if(fresh.session_generation)this.ownGenerations.add(fresh.session_generation);
        const candidateRef:AudioRef={session:fresh};
        candidate=this.runtime.create(this.audioCallbacks(candidateRef));
        candidateRef.audio=candidate;state.candidate=candidate;
        candidate.setMuted(this.snapshot.muted);
        await new Promise<void>((resolve,reject)=>{
          const aborted=()=>reject(new Error("Handover cancelled"));
          if(signal.aborted){aborted();return;}
          signal.addEventListener("abort",aborted,{once:true});
          candidate!.start(this.client.mediaURL(fresh,"webrtc"),{...this.audioOptions,mediaTransport:"webrtc",setupLimits:rtcRecoveryLimits(attempt)}).then(resolve,reject).finally(()=>signal.removeEventListener("abort",aborted));
        });
        // Swapping before these arrive would show a reconnect for audio that never stopped.
        if(candidateRef.state?.[0]!=="live")await new Promise<void>(resolve=>{
          const done=()=>{clearTimeout(timer);signal.removeEventListener("abort",done);candidateRef.settled=undefined;resolve();};
          const timer=setTimeout(done,HANDOVER_LIVE_WAIT_MS);
          candidateRef.settled=done;signal.addEventListener("abort",done,{once:true});
        });
        if(!live())throw new Error("Handover cancelled");
        if(candidateRef.state?.[0]==="error"||candidateRef.state?.[0]==="ended")throw new Error("The replacement connection ended");
        // The server has already moved the call to the candidate. Swap with no await.
        const previous=this.audio;
        this.lease?.stop();this.lease=undefined;
        this.audio=candidate;this.session=fresh;state.candidate=undefined;
        this.startLease(fresh);
        candidate.setMuted(this.snapshot.muted);
        if(this.audioOptions.outputVolume!==undefined)candidate.setOutputVolume(this.audioOptions.outputVolume);
        try{previous?.stop();}catch{/* adapters must not block the swap */}
        if(candidateRef.state)this.update({audioState:candidateRef.state[0],detail:candidateRef.state[1]});
        event("committed",{...context,previous_session_id:expected,session_id:fresh.session_generation});
        finish("handed_over");
        return true;
      }catch(error){
        try{candidate?.stop();}catch{/* adapters must not block cleanup */}
        state.candidate=undefined;
        if(signal.aborted)break;
        const failure=mediaFailure(error),code=failure.code??(typeof (error as {code?:unknown})?.code==="string"?(error as {code:string}).code:undefined);
        recorder.attemptFailed(code);
        event("attempt_failed",{...context,status:failure.status,code});
        const current=mediaCurrentGeneration(error);
        if(failure.code==="media_session_changed"&&current&&this.ownGenerations.has(current)){expected=current;continue;}
        if(failure.denied||["media_session_changed","handover_unavailable","call_ended","call_not_attachable"].includes(failure.code??""))break;
      }
    }
    const cancelled=signal.aborted||!this.current(generation);
    if(!cancelled)event("failed");
    finish(cancelled?"cancelled":"handover_failed");
    return false;
  }

  private async acquireRecoverySession(session:CallSession,diagnostics:MediaRecoveryContext&{previous_session_id?:string},signal?:AbortSignal):Promise<CallSession>{
    // An unknown POST outcome retries the same guarded mutation. A manual action
    // invalidates the loop and still uses a generation precondition, so a late
    // response cannot rotate a newer session behind it.
    const chosen=this.uncertainAttachment??{diagnostics,expected:session.attachment_guard_version===1?(session.session_generation??""):undefined};
    if(signal?.aborted)throw new DOMException("Cancelled","AbortError");
    this.uncertainAttachment=chosen;
    if(chosen.diagnostics.attempt_id!==diagnostics.attempt_id)this.reportSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"idempotent_retry",...diagnostics,shared_attempt_id:chosen.diagnostics.attempt_id});
    try{
      const value=await this.client.attach(session.call_id,chosen.diagnostics,{signal},chosen.expected);
      if(signal?.aborted)throw new DOMException("Cancelled","AbortError");
      this.uncertainAttachment=undefined;return value;
    }catch(error){
      const failure=mediaFailure(error),current=mediaCurrentGeneration(error);
      // Not another tab: this tab's own handover committed without it learning so.
      if(failure.code==="media_session_changed"&&current&&this.ownGenerations.delete(current)){
        this.uncertainAttachment={diagnostics:chosen.diagnostics,expected:current};
        return this.acquireRecoverySession(session,diagnostics,signal);
      }
      if(failure.status!==undefined&&failure.status>=400&&failure.status<500)this.uncertainAttachment=undefined;
      throw error;
    }
  }
  private scheduleAudioRecovery(){
    if(this.disposed||!this.session||!this.hasLiveAudio||this.automaticRecovery)return;
    const id=this.session.call_id,generation=this.generation;
    this.update({audioState:"reconnecting",detail:"Network unavailable; waiting to restore audio."});
    const permanent=(error:unknown)=>{const f=mediaFailure(error);return f.denied||f.code==="media_session_changed"||f.code==="call_ended"||f.code==="call_not_attachable"||["NotAllowedError","NotFoundError"].includes((error as Error)?.name);};
    const episode=this.uncertainAttachment?.diagnostics??mediaRecoveryContext("automatic_retry");
    let attempt:MediaRecoveryContext=episode;
    this.automaticRecovery=new AudioRecoveryLoop(async signal=>{
      this.assertCurrent(generation);
      const call=await boundedMediaRequest(s=>this.client.getCall(id,s),signal);
      if(!call)throw Object.assign(new Error("Call unavailable"),{status:404});
      if(isTerminalCall(call.status)){this.observeCall(call);return;}
      this.assertCurrent(generation);
      const events=await this.prepareAudio(generation,false);if(signal.aborted)throw new DOMException("Cancelled","AbortError");
      const session=await this.acquireRecoverySession(this.session!,attempt,signal);
      this.assertCurrent(generation);if(signal.aborted)throw new DOMException("Cancelled","AbortError");
      const cancel=()=>{if(this.current(generation)&&this.session===session)this.stopAudio();};
      signal.addEventListener("abort",cancel,{once:true});
      try{await this.attachAudio(session,generation,events);if(signal.aborted)throw new DOMException("Cancelled","AbortError");}
      finally{signal.removeEventListener("abort",cancel);}
      this.reportSessionEvent({timestamp:new Date().toISOString(),action:"network_recovery",outcome:"connected",...attempt});
      this.automaticRecovery?.stop();this.automaticRecovery=undefined;
    },permanent,error=>{if(this.current(generation)){this.automaticRecovery=undefined;this.update({audioState:"error",detail:message(error)});}},outcome=>{if(outcome==="attempt_started")attempt={...episode,attempt_id:mediaDiagnosticID("attempt")};this.reportSessionEvent({timestamp:new Date().toISOString(),action:"network_recovery",outcome,...attempt});});
  }

  private async reconcileAttachedCall(session: CallSession, generation: number) {
    try {
      const call = await this.client.getCall(session.call_id);
      if (this.current(generation) && this.session === session && call) this.observeCall(call);
    } catch { /* pushed call.status frames or polling catch up */ }
  }

  private async reconcileFailedAudio(session: CallSession, generation: number) {
    // Carrier answer failure can roll the server claim back to pending. A
    // fresh read is essential: host list polls may predate the answer request.
    try {
      const call = await this.client.getCall(session.call_id);
      if (!this.current(generation) || this.session !== session || !call) return;
      if (call.status === "pending") {
        this.invalidate();
        this.clearCall("pending");
        this.update({ busy: false, detail: "The call was not connected. Answer again to retry." });
      } else this.observeCall(call);
    } catch { /* normal monitoring or explicit recovery can retry */ }
  }

  private startLease(session: CallSession) {
    this.lease?.stop();
    if (!session.lease_seconds) return;
    this.lease = new MediaLease(session.lease_seconds, () => this.client.renew(session), (reason, error) => {
      if (this.disposed || this.session !== session) return;
      // During a handover the old grant ends by design once the candidate commits.
      // If the handover then fails, ordinary recovery rechecks authorization.
      if (this.handover) return;
      this.stopAudio();
      this.update({ audioState: "error", detail: reason === "expired" ? "Audio session expired. Reconnecting audio." : `Audio authorization ended: ${message(error ?? reason)}` });
      if(reason==="expired")this.scheduleAudioRecovery();else{this.automaticRecovery?.stop();this.automaticRecovery=undefined;}
    }, event => {
      if (this.audio?.recordSessionEvent) this.audio.recordSessionEvent(event);
      else { try { this.options.onSessionEvent?.(event); } catch { /* host isolation */ } }
    }, session.lease_started_ms);
  }

  // A record may finish while the network is still down, so keep a few and send
  // them when audio is back. Never blocks audio, and a rejected record is dropped.
  private queueRecoveryRecord(callId:string,record:MediaRecoveryRecord){
    this.recoveryRecords.push({callId,record});
    if(this.recoveryRecords.length>3)this.recoveryRecords.shift();
    void this.flushRecoveryRecords();
  }
  private async flushRecoveryRecords(){
    if(this.flushingRecoveryRecords)return;
    this.flushingRecoveryRecords=true;
    try{
      while(this.recoveryRecords.length){
        const next=this.recoveryRecords[0];
        try{await this.client.reportMediaRecovery(next.callId,next.record);}
        catch(error){const status=mediaFailure(error).status;if(status===undefined||status>=500||status===429)return;}
        if(this.recoveryRecords[0]===next)this.recoveryRecords.shift();
      }
    }finally{this.flushingRecoveryRecords=false;}
  }
  private reportSessionEvent(event:MediaSessionEvent) {
    event=safeMediaSessionEvent(event);
    if(this.audio?.recordSessionEvent) {try{this.audio.recordSessionEvent(event);}catch{/* observer isolation */}}
    else {try{this.options.onSessionEvent?.(event);}catch{/* observer isolation */}}
  }
  private stopAudio() {
    this.cancelHandover();
    this.lease?.stop(); this.lease = undefined;
    const audio = this.audio;
    this.audio = undefined;
    if (this.ringing) {
      this.ringing = false;
      try { audio?.stopRingback?.(); } catch { /* adapters must not block call cleanup */ }
    }
    try { audio?.stop(); } catch { /* adapters must not block call cleanup */ }
    if (audio) { try { this.options.onLevels?.(0, 0); } catch { /* host meters cannot interrupt cleanup */ } }
  }
  private stopPolling() {
    this.scheduleStatusPoll=undefined;
    clearTimeout(this.timer);
    this.timer = undefined;
    this.polling?.abort();
    this.polling = undefined;
  }
  private startPolling() {
    this.stopPolling();
    if (!this.interval) return;
    const controller = new AbortController();
    this.polling = controller;
    let running=false;
    let lastRead=performance.now();
    let unavailable: string | undefined;
    const delay=()=>this.hasStatusPush && this.snapshot.audioState==="live" ? Math.max(1,Math.max(this.interval,30000)-(performance.now()-lastRead)) : this.interval;
    const poll = async () => {
      if(running) return;
      const id = this.session?.call_id;
      if (!id || controller.signal.aborted) return;
      running=true;
      try {
        const call = await this.client.getCall(id, controller.signal);
        lastRead=performance.now();
        if (!controller.signal.aborted && call) {
          if (unavailable && this.snapshot.detail === unavailable) this.update({ detail: undefined });
          unavailable = undefined;
          this.observeCall(call);
        }
      } catch (error) {
        if (!controller.signal.aborted) {
          this.hasStatusPush=false;
          unavailable = `Call status unavailable: ${message(error)}`;
          this.update({ detail: unavailable });
        }
      } finally {
        running=false;
        this.scheduleStatusPoll?.();
      }
    };
    this.scheduleStatusPoll=()=>{
      if(running||controller.signal.aborted||!this.session||this.disposed)return;
      clearTimeout(this.timer);this.timer=setTimeout(poll,delay());
    };
    this.scheduleStatusPoll();
  }
  private clearCall(carrierStatus?: string) {
    this.hasStatusPush=false;
    this.stopAudio();
    this.stopPolling();
    this.session = undefined;this.hasLiveAudio=false;this.ownGenerations.clear();this.scheduleNetworkCheck();
    this.outbound = false;
    this.update({ callId: undefined, carrierStatus, audioState: "idle", muted: false, detail: undefined, phase: carrierStatus ? "ended" : "idle",
      holdState: undefined, recordingState: undefined, controlError: undefined, capabilities: undefined, transfer: undefined });
  }

  /** Releases local devices and monitoring. An established carrier call stays up. */
  dispose(): void {
 this.cancelNetworkCheck();globalThis.removeEventListener?.("online",this.networkChanged);
    if (this.disposed) return;
    this.autoAnswer.dispose();
    this.disposed = true;
    this.dropStandby();
    this.invalidate();
    this.listeners.clear();
    this.clearCall();
    this.update({ busy: false });
  }
}
