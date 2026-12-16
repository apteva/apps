import {validateNetworkPolicy} from "./network-policy";
import { RTCICEController, rtcICEConfiguration, applyRTCICEOptions, type RTCICEOptions } from "./rtc-ice";
import { SOFTPHONE_CLIENT_VERSION } from "../../ui/client-version";
import { microphoneConstraints, playbackBufferOptions, PreviewResampler, type AudioDropEvent, type SoftphoneAudioOptions, type SoftphoneCallbacks, type SoftphoneDiagnostics } from "../../ui/softphone-audio";
import { TransportTelemetry, TransportTelemetrySender, transportMetrics, transportStates } from "../../ui/transport-telemetry";
import { AudioRuntimeTelemetry } from "../../ui/audio-runtime-telemetry";
import type { PreparedAudioDevices } from "../../ui/audio-preparation";
import { measureAudioSetup } from "../../ui/audio-setup";
import { playRingback, ringbackPattern } from "../../ui/ringback";
import { mediaFailure, mediaDiagnosticID, mediaRecoveryContext, safeMediaSessionEvent, type MediaRecoveryContext, type MediaSessionEvent } from "./media-lease";
import type { AudioConnection } from "./audio";
import { rtcQualityPolicy, RTCQualityPolicy, RTCControlBudget, RTCPathHealth } from "./webrtc-quality";
import { RecoveryRecorder, runRecoveryChecks, type RecoveryEvidence, type RecoveryOutcome } from "./media-recovery-record";

export type MediaTransport = "websocket" | "webrtc" | "auto";
export function mediaTransport(value?: MediaTransport): MediaTransport {
  if (value === undefined) return "websocket";
  if (!["websocket", "webrtc", "auto"].includes(value)) throw new RangeError("Unsupported softphone media transport");
  return value;
}
export function rtcMediaURL(url: string, fec?: boolean, options:RTCICEOptions = {}): string {
  if(fec!==undefined&&typeof fec!=="boolean")throw new RangeError("webrtcFec must be boolean");
  const parsed = new URL(url); applyRTCICEOptions(parsed,options); parsed.searchParams.set("transport", "webrtc");
  parsed.searchParams.delete("webrtc_fec");
  if(fec!==undefined)parsed.searchParams.set("webrtc_fec",String(fec));
  return parsed.toString();
}

/** Limits for automatic reconnection only; the first connection keeps 18 s.
 * Healthy setups finish within 1.7 s, and on 2026-11-04 attempts that had not
 * finished in that time mostly hung until 18 s while the next connected in 1 s.
 * Later attempts keep the full limit, but the 30 s window usually ends the third.
 * A path that needs over about 14 s then connects through the slower recovery loop. */
export interface RTCSetupLimits { socketOpenMs:number; mediaConnectMs:number }
export function rtcRecoveryLimits(attempt:number):RTCSetupLimits|undefined {
  if(attempt===1)return {socketOpenMs:4000,mediaConnectMs:5000};
  if(attempt===2)return {socketOpenMs:6000,mediaConnectMs:8000};
  return undefined;
}

const safe = (callback: (() => void) | undefined) => { try { callback?.(); } catch { /* observers never gate media */ } };
const finite = (value: unknown, limit = 1e12) => typeof value === "number" && Number.isFinite(value) ? Math.max(0, Math.min(value, limit)) : 0;
export function rtcRelayEvidence(value: unknown): string {
  return value===true ? "relay_configured" : value===false ? "no_relay" : "unreported";
}
export function permanentRTCFailure(error: unknown): boolean {
  const failure=mediaFailure(error);
  return ["turn_relay_unavailable","turn_client_update_required","turn_relay_required"].includes((error as any)?.code ?? failure.code) || failure.denied || failure.code==="media_session_changed" || failure.code==="call_ended" || failure.code==="call_not_attachable" || failure.expired || ["NotAllowedError","NotFoundError","SecurityError","OverconstrainedError"].includes((error as Error)?.name);
}

type RTCPrevious = { at:number;sent:number;received:number; counters?:Record<string,Record<string,number>>; pairID?:string;pathRevision?:number };
/** RTP counters are directional. Missing native fields stay absent. Delta
 * calculations require the same stats identity and a nondecreasing counter. */
export function rtcStatistics(report: RTCStatsReport, previous?: RTCPrevious) {
  let sent=0, received=0, lost=0, jitter=0, concealed=0, discarded=0, delay=0, emitted=0, at=0;
  let rtt:number|null=null, pairID:string|undefined, protocol:string|undefined, candidateType:string|undefined;
  const counters:Record<string,Record<string,number>>={}, metrics:Record<string,number>={}, states:Record<string,string>={};
  const numeric=(s:any,k:string)=>typeof s?.[k]==="number" && Number.isFinite(s[k]) ? Math.max(0,s[k]) : undefined;
  const copy=(s:any,prefix:string,keys:string[])=>{for(const k of keys){const n=numeric(s,k);if(n!==undefined)metrics[prefix+k]=n;}};
  const interval=(s:any,id:string,numerator:string,denominator:string,key:string)=>{
    const n=numeric(s,numerator), d=numeric(s,denominator), old=previous?.counters?.[id];
    if(n!==undefined && d!==undefined){counters[id]??={};counters[id][numerator]=n;counters[id][denominator]=d;if(numeric(s,"ssrc")!==undefined)counters[id].ssrc=s.ssrc;
      if(old && old.ssrc===numeric(s,"ssrc") && n>=old[numerator] && d>old[denominator]) metrics[key]=(n-old[numerator])/(d-old[denominator])*1000;}
  };
  // Loss is an interval observation, not a list of missing RTP sequences.
  const loss=(s:any,id:string,prefix:string)=>{
    const count=numeric(s,"packetsLost"),ssrc=numeric(s,"ssrc"),time=numeric(s,"timestamp"),old=previous?.counters?.[id];
    if(ssrc!==undefined)metrics[prefix+"ssrc"]=ssrc;
    if(count===undefined || time===undefined)return;
    counters[id]??={};counters[id].packetsLost=count;counters[id].at=time;
    if(ssrc!==undefined)counters[id].ssrc=ssrc;
    if(old && old.ssrc===ssrc && count>=old.packetsLost && time>old.at){
      metrics[prefix+"loss_delta"]=(metrics[prefix+"loss_delta"]??0)+(count-old.packetsLost);
      metrics[prefix+"loss_window_ms"]=time-old.at;
    }
  };
  const concealment=(s:any,id:string,rate:number)=>{
    const count=numeric(s,"concealedSamples"),silent=numeric(s,"silentConcealedSamples"),time=numeric(s,"timestamp"),ssrc=numeric(s,"ssrc"),old=previous?.counters?.[id];
    if(count===undefined||time===undefined)return;
    counters[id]??={};Object.assign(counters[id],{concealedSamples:count,at:time});
    if(ssrc!==undefined)counters[id].ssrc=ssrc;
    if(silent!==undefined)counters[id].silentConcealedSamples=silent;
    if(old&&old.ssrc===ssrc&&count>=old.concealedSamples&&time>old.at){
      metrics.receiver_concealed_delta_ms=(metrics.receiver_concealed_delta_ms??0)+(count-old.concealedSamples)*1000/rate;
      metrics.receiver_concealed_window_ms=time-old.at;
      if(silent!==undefined&&silent>=old.silentConcealedSamples)metrics.receiver_silent_concealed_delta_ms=(metrics.receiver_silent_concealed_delta_ms??0)+(silent-old.silentConcealedSamples)*1000/rate;
    }
  };
  let feedbackTime:number|undefined, feedbackFresh=false;
  let concealmentSupported=false, identities=0;
  report.forEach((s:any,id:string)=>{
    at=Math.max(at,finite(s.timestamp,1e15));
    if((s.kind??s.mediaType??report.get(s.localId)?.kind)==="audio" && identities++<32){
      if(s.type==="outbound-rtp"){
        sent+=finite(s.bytesSent);copy(s,"sender_",["bytesSent","packetsSent","headerBytesSent","retransmittedPacketsSent","retransmittedBytesSent","nackCount","targetBitrate"]);
        interval(s,id,"totalPacketSendDelay","packetsSent","sender_send_delay_interval_ms");
        const count=numeric(s,"packetsSent"), old=previous?.counters?.[id];
        counters[id]??={};if(count!==undefined)counters[id].packetsSent=count;
        if(old && count!==undefined && count>=old.packetsSent && s.timestamp>old.at){metrics.sender_packets_delta=count-old.packetsSent;metrics.sender_window_ms=s.timestamp-old.at;}
      }
      if(s.type==="inbound-rtp"){
        loss(s,id,"receiver_");
        received+=finite(s.bytesReceived);lost+=finite(s.packetsLost);jitter=Math.max(jitter,finite(s.jitter)*1000);
        const codec=report.get(s.codecId);const rate=numeric(codec,"clockRate")??48000;
        concealment(s,id,rate);concealmentSupported ||= numeric(s,"concealedSamples")!==undefined;
        concealed+=finite(s.concealedSamples)*1000/rate;discarded+=finite(s.packetsDiscarded);delay+=finite(s.jitterBufferDelay);emitted+=finite(s.jitterBufferEmittedCount);
        copy(s,"receiver_",["bytesReceived","packetsReceived","packetsLost","jitter","packetsDiscarded","concealedSamples","silentConcealedSamples","concealmentEvents","insertedSamplesForDeceleration","removedSamplesForAcceleration","totalSamplesReceived","audioLevel","totalAudioEnergy","totalSamplesDuration","nackCount","fecPacketsReceived","fecPacketsDiscarded"]);
        interval(s,id,"jitterBufferDelay","jitterBufferEmittedCount","receiver_jitter_buffer_interval_ms");
        interval(s,id,"jitterBufferTargetDelay","jitterBufferEmittedCount","receiver_jitter_target_interval_ms");
        interval(s,id,"jitterBufferMinimumDelay","jitterBufferEmittedCount","receiver_jitter_minimum_interval_ms");
        // Audio delay accumulates per decoded sample, not RTP packet.
        copy(s,"receiver_",["totalProcessingDelay","totalSamplesDecoded"]);
        states.receiver_processing = numeric(s,"totalSamplesDecoded")===undefined ? "unavailable" : "per_decoded_sample";
        interval(s,id,"totalProcessingDelay","totalSamplesDecoded","receiver_processing_interval_ms");
        if(numeric(s,"lastPacketReceivedTimestamp")!==undefined)metrics.receiver_last_packet_age_ms=Math.max(0,s.timestamp-s.lastPacketReceivedTimestamp);
        if(codec){states.codec=codec.mimeType;metrics.codec_clock_rate=rate;if(numeric(codec,"channels")!==undefined)metrics.codec_channels=codec.channels;}
      }
      if(s.type==="remote-inbound-rtp"){
        const stamp=numeric(s,"timestamp"), old=previous?.counters?.[id];
        feedbackTime=stamp;
        feedbackFresh=stamp!==undefined && (!old || old.ssrc!==numeric(s,"ssrc") || stamp>old.feedbackAt);
        counters[id]??={};
        if(stamp!==undefined)counters[id].feedbackAt=stamp;
        copy(s,"remote_receiver_",["packetsLost","fractionLost","jitter","roundTripTime","totalRoundTripTime","roundTripTimeMeasurements"]);loss(s,id,"remote_receiver_");}
      if(s.type==="remote-outbound-rtp")copy(s,"remote_sender_",["packetsSent","bytesSent"]);
      const bytesKey=s.type==="outbound-rtp"?"bytesSent":s.type==="inbound-rtp"?"bytesReceived":undefined;
      if(bytesKey && numeric(s,bytesKey)!==undefined){counters[id]??={};counters[id][bytesKey]=s[bytesKey];counters[id].at=s.timestamp;}
    }
    if(s.type==="transport" && s.selectedCandidatePairId){
      pairID=s.selectedCandidatePairId;states.dtls=s.dtlsState;
      const pair=report.get(pairID!);if(pair){
        rtt=numeric(pair,"currentRoundTripTime")!==undefined?pair.currentRoundTripTime*1000:null;
        copy(pair,"pair_",["availableOutgoingBitrate","availableIncomingBitrate","currentRoundTripTime","totalRoundTripTime","bytesSent","bytesReceived","requestsSent","requestsReceived","responsesSent","responsesReceived","consentRequestsSent"]);states.pair=pair.state;
        const local=report.get(pair.localCandidateId),remote=report.get(pair.remoteCandidateId);
        if(local){protocol=local.protocol;candidateType=local.candidateType;states.protocol=protocol!;states.local_candidate=candidateType!;states.relay_protocol=local.relayProtocol;}
        if(remote)states.remote_candidate=remote.candidateType;
      }
    }
  });
  const bitrate=(key:string,fallback:number)=>{
    if(previous?.counters){let total=0;for(const [id,c] of Object.entries(counters)){const old=previous.counters[id];if(old && c[key]>=old[key] && c.at>old.at)total+=(c[key]-old[key])*8000/(c.at-old.at);}return total;}
    const seconds=previous && at>previous.at?(at-previous.at)/1000:0;return seconds?Math.max(0,fallback-(key==="bytesSent"?previous!.sent:previous!.received))*8/seconds:0;
  };
  if(feedbackTime!==undefined){metrics.remote_receiver_report_age_ms=Math.max(0,at-feedbackTime);metrics.remote_receiver_report_updated=feedbackFresh?1:0;}
  const pathRevision=(previous?.pathRevision??0)+(pairID && pairID!==previous?.pairID?1:0);
  metrics.path_revision=pathRevision;
  const sendBitrateBps=bitrate("bytesSent",sent),receiveBitrateBps=bitrate("bytesReceived",received);
  return {previous:{at,sent,received,counters,pairID,pathRevision},rtt:rtt as number|null,queueMs:metrics.receiver_jitter_buffer_interval_ms??0,
    metrics:transportMetrics({...metrics,send_bitrate_bps:sendBitrateBps,receive_bitrate_bps:receiveBitrateBps}),states:transportStates(states),
    webrtc:{relayProtocol:states.relay_protocol,protocol,candidateType,sendBitrateBps,receiveBitrateBps,packetsLost:lost,jitterMs:jitter,concealedMs:concealmentSupported?concealed:undefined,packetsDiscarded:discarded,jitterBufferMs:emitted>0?delay/emitted*1000:0,jitterBufferIntervalMs:metrics.receiver_jitter_buffer_interval_ms}};
}

export function rtcLossEvents(metrics:Record<string,number>,timestamp=new Date().toISOString()):AudioDropEvent[] {
  const out:AudioDropEvent[]=[];
  for(const [prefix,direction] of [["receiver_","carrier_to_operator"],["remote_receiver_","operator_to_carrier"]]){
    const count=metrics[prefix+"loss_delta"];
    if(count>0)out.push({timestamp,direction,reason:"webrtc_packet_loss",duration_ms:0,packet_count:count,ssrc:metrics[prefix+"ssrc"],window_ms:metrics[prefix+"loss_window_ms"]});
  }
  if(metrics.receiver_concealed_delta_ms>0)out.push({timestamp,direction:"carrier_to_operator",reason:"webrtc_concealment",duration_ms:Math.round(metrics.receiver_concealed_delta_ms),ssrc:metrics.receiver_ssrc,window_ms:metrics.receiver_concealed_window_ms});
  return out;
}

/** Native WebRTC media; the socket carries authenticated signaling/control only. */
export class WebRTCAudioConnection implements AudioConnection {
 private ice?:RTCICEController;
  private stopped=false;
  private generation=0;
  private socket?: WebSocket;
  private pc?: RTCPeerConnection;
  private stream?: MediaStream;
  private context?: AudioContext;
  private capture?: AudioWorkletNode;
  private whisper?: AudioWorkletNode;
  private destination?: MediaStreamAudioDestinationNode;
  private speaker?: GainNode;
  private remoteAudio?: HTMLAudioElement;
  private speakerMeter?: AnalyserNode;
  private carrierStalled=false;
  private deliveryDegraded=false;
  private ready=false;
  private answered=false;
  private pickup?: PreparedAudioDevices["pickup"];
  private mediaPathReady?:boolean;
  private mediaRevision=0;
  private reportedLive=false;
  private peer=false;
  private muted=false;
  private whisperEpoch: number | null=null;
  private whisperBase: number | null=null;
  private whisperResampler=new PreviewResampler();
  private timer?: ReturnType<typeof setInterval>;
  private retry?: ReturnType<typeof setTimeout>;
  private cancelSetup?: () => void;
  private recovering=false;
  private recoveryGeneration=0;
  private recoveryContext?:MediaRecoveryContext;
  private recoveryExpiry?: ReturnType<typeof setTimeout>;
  private recoveryRequest?:AbortController;
  private recorder?:RecoveryRecorder;
  private recoveryChecks?:Promise<void>;
  private mediaURL?:string;
  // Latest browser stat for incoming audio, and when it was read.
  private inboundAge?:number;
  private inboundAgeAt=0;
  // Set by the server only when path recovery is enabled for this install.
  private pathRecovery=false;
  private pathStall?:ReturnType<typeof setTimeout>;
  private pathAck?:ReturnType<typeof setTimeout>;
  private handoverSupported=false;
  private handingOver=false;
  private handoverDeferred?:string;
  private ringback?: () => void;
  // A ring-time connection: transport only, waiting for the claim. start()
  // then attaches the devices to it.
  private parked=false;
  private remoteTrack?: MediaStreamTrack;
  private awaitingReady?: {resolve:()=>void;reject:(error:Error)=>void};
  private options?: SoftphoneAudioOptions;
  private workletURL?: string;
  private events: MediaSessionEvent[]=[];
  private previous?: RTCPrevious;
  private sampling=new WeakSet<RTCPeerConnection>();
  private transportTelemetry=new TransportTelemetry("webrtc");
  private transportSender=new TransportTelemetrySender(sample=>{
    if(this.socket?.readyState!==WebSocket.OPEN||this.socket.bufferedAmount>1024)return false;
    return this.sendTelemetry({type:"transport.samples",diagnostics:{client_epoch:this.clientEpoch,transport_samples:[sample]}});
  },(report,queueAge=0)=>{
    if(this.socket?.readyState!==WebSocket.OPEN||this.socket.bufferedAmount>1024)return false;
    const value=report as any;
    if(value?.diagnostics?.webrtc) {const rtc=value.diagnostics.webrtc;return this.sendTelemetry({...value,diagnostics:{...value.diagnostics,webrtc:{...rtc,jitterBufferSampleAgeMs:(rtc.jitterBufferSampleAgeMs??0)+queueAge}}});}
    return this.sendTelemetry(report);
  });
  private controlBudget=new RTCControlBudget();
  private quality?:RTCQualityPolicy;
 private pathHealth=new RTCPathHealth();
  private playbackReceiver?:RTCRtpReceiver;
  private uploadSender?:RTCRtpSender;
  private applyingBitrate=false;
  private appliedBitrate?:number;
  private statsErrors=0;
  private lastStatsSend=-Infinity;
  private lastValidStatsAt=-Infinity;
  private clientEpoch=crypto.randomUUID();
  private relayConfigured?:boolean;
  private nativeCounts?: {packetsLost:number;packetsDiscarded:number;concealedMs?:number};
  private completedCounts={packetsLost:0,packetsDiscarded:0,concealedMs:0};
  private runtime=new AudioRuntimeTelemetry(e=>this.recordSessionEvent(e));
  private diagnostics: SoftphoneDiagnostics={mediaTransport:"webrtc",codec:"opus",rttMs:null,queueMs:0,targetMs:60,underruns:null,droppedMs:0,maxQueueMs:0,audioContextRate:48000,websocketBufferedBytes:0,microphoneSampleRate:0,microphoneChannelCount:0,echoCancellation:null,noiseSuppression:null,autoGainControl:null,micActiveRmsDbfs:null,micPeakDbfs:null,micPostPeakDbfs:null,micInputGainDb:0,micLimiterReductionDb:0,captureSequenceGaps:0,playbackSequenceGaps:0,dropEvents:[]};

  constructor(private callbacks: SoftphoneCallbacks) {}
  async start(url:string,options:SoftphoneAudioOptions,workletURL?:string,prepared?:PreparedAudioDevices):Promise<void> {
    this.options=options;this.workletURL=workletURL;
    if (!workletURL) throw new Error("WebRTC requires the shared Telephony audio processor");
    if (typeof RTCPeerConnection!=="function") throw new Error("WebRTC audio is unavailable in this browser");
    playbackBufferOptions(options);
    if(this.parked){await this.promote(prepared);return;}
    await this.connect(url,prepared,options.setupLimits);
  }
  /** Opens the audio transport while a call rings, with no microphone or
   * playback. The server holds it until this browser's answer claims the call;
   * start() then attaches the devices and the call is answered. */
  async standby(url:string,options:SoftphoneAudioOptions):Promise<void> {
    if (typeof RTCPeerConnection!=="function") throw new Error("WebRTC audio is unavailable in this browser");
    this.options=options;playbackBufferOptions(options);
    this.parked=true;
    try{await this.connect(url,undefined,undefined,true);}
    catch(error){this.parked=false;throw error;}
  }
  /** True while a ring-time connection is still open and waiting. */
  standing():boolean{return this.parked&&!this.stopped&&this.pc?.connectionState==="connected"&&this.socket?.readyState===WebSocket.OPEN;}
  private async promote(prepared?:PreparedAudioDevices):Promise<void> {
    const generation=this.generation;
    const ended=()=>Object.assign(new Error("Ring-time audio connection ended"),{code:"standby_lost"});
    let sender:RTCRtpSender|undefined,socket:WebSocket|undefined;
    try{
      // Devices first, so prepared ones are owned (and released) by this connection.
      await this.buildGraph(generation,prepared);
      sender=this.uploadSender;socket=this.socket;const track=this.destination?.stream.getAudioTracks()[0];
      if(!this.standing()||!sender||!socket||!track)throw ended();
      await sender.replaceTrack(track);this.guard(generation);
    }catch(error){
      // Lost meanwhile (not stopped): the answer connects anew.
      if(!this.stopped&&!this.parked)throw ended();
      throw error;
    }
    void this.applyUploadBitrate(sender,this.quality?.bitrate??32000,generation);
    this.playRemote();
    const ready=new Promise<void>((resolve,reject)=>{this.awaitingReady={resolve,reject};});
    this.parked=false;
    const timer=setTimeout(()=>this.failReady(new Error("WebRTC audio connection timed out")),18000);
    try{
      // The carrier is answered only once the server has this.
      try{socket.send(JSON.stringify({type:"standby.armed"}));}catch{throw ended();}
      this.recordSessionEvent({timestamp:new Date().toISOString(),action:"audio_transport",outcome:"standby_promoted"});
      await ready;
    }finally{clearTimeout(timer);this.awaitingReady=undefined;}
    this.guard(generation);
    this.timer=setInterval(()=>{this.runtime.tick();void this.statistics(generation);},1000);
    await this.statistics(generation);
  }
  private failReady(error:Error):boolean{const waiting=this.awaitingReady;if(!waiting)return false;this.awaitingReady=undefined;waiting.reject(error);return true;}
  // A ring-time connection that fails is simply gone: the answer connects anew.
  private lost(error:Error):boolean{
    if(this.failReady(error))return true;
    if(!this.parked)return false;
    this.recordSessionEvent({timestamp:new Date().toISOString(),action:"audio_transport",outcome:"standby_ended",detail:error.message});
    this.parked=false;this.cleanup();return true;
  }
  private playRemote(){
    const track=this.remoteTrack,context=this.context,speaker=this.speaker;
    if(!track||!context||!speaker)return;
    this.remoteTrack=undefined;
    context.createMediaStreamSource(new MediaStream([track])).connect(speaker);
  }
  private current(generation:number){return !this.stopped && this.generation===generation;}
  private guard(generation:number){if(!this.current(generation)) throw new Error("Audio session cancelled");}
  private async connect(url:string,prepared?:PreparedAudioDevices,limits?:RTCSetupLimits,standby=false):Promise<void> {
    this.recordSessionEvent({timestamp:new Date().toISOString(),action:"client_build",outcome:"v"+SOFTPHONE_CLIENT_VERSION.replaceAll(".","_")});
    this.runtime.observeEnvironment();
    this.mediaURL=url;this.inboundAge=undefined;this.pathRecovery=this.handoverSupported=this.handingOver=false;this.handoverDeferred=undefined;
    const generation=++this.generation,options=this.options!;
    for(const event of this.events.slice(-8))this.enqueueRTCEvents({session_events:[event]});
    for(const event of this.diagnostics.dropEvents.slice(-8))this.enqueueRTCEvents({drop_events:[event]});
    this.ready=this.peer=this.answered=this.reportedLive=false;this.mediaPathReady=undefined;this.mediaRevision=0;this.previous=undefined;this.quality=rtcQualityPolicy(options);this.pathHealth=new RTCPathHealth(options.networkProfile);this.appliedBitrate=undefined;
    if(!standby)await this.buildGraph(generation,prepared);
    this.openTransport(url,generation,limits,standby);
    await this.transportReady!;
    this.guard(generation);
    if(this.parked)return;
    this.timer=setInterval(()=>{this.runtime.tick();void this.statistics(generation);},1000);
    await this.statistics(generation);
  }
  private transportReady?:Promise<void>;
  /** Microphone, processing and playback. Prepared devices are adopted first. */
  private async buildGraph(generation:number,prepared?:PreparedAudioDevices):Promise<void> {
    const options=this.options!;
    // Adopt both resources before any await so cancellation closes both.
    if(prepared){this.pickup=prepared.pickup;this.stream=prepared.stream;this.context=prepared.context;}
    const stream=prepared?.stream ?? await measureAudioSetup("microphone_device", event=>this.recordSessionEvent(event), ()=>navigator.mediaDevices.getUserMedia({audio:microphoneConstraints(options)}));
    if(!this.current(generation)){stream.getTracks().forEach(t=>t.stop());throw new Error("Audio session cancelled");}
    this.stream=stream;
    const mic=stream.getAudioTracks()[0];if(!mic) throw new Error("No microphone audio track");
    const settings=mic.getSettings();
    this.diagnostics={...this.diagnostics,microphoneSampleRate:settings.sampleRate??0,microphoneChannelCount:settings.channelCount??1,
      echoCancellation:typeof settings.echoCancellation==="boolean"?settings.echoCancellation:null,noiseSuppression:settings.noiseSuppression??null,autoGainControl:settings.autoGainControl??null,micInputGainDb:options.inputGainDB};
    mic.onmute=()=>this.recordSessionEvent({timestamp:new Date().toISOString(),action:"microphone",outcome:"device_muted"});
    mic.onunmute=()=>this.recordSessionEvent({timestamp:new Date().toISOString(),action:"microphone",outcome:"device_unmuted"});
    mic.onended=()=>{if(this.current(generation))this.disconnected(generation,"microphone_ended");};
    this.context=prepared?.context ?? new AudioContext({latencyHint:"interactive"});const context=this.context;
    context.onstatechange=()=>{this.runtime.context(context.state);this.updateLiveState();};
    this.runtime.context(context.state);if(context.state!=="running")await measureAudioSetup("audio_context", event=>this.recordSessionEvent(event), ()=>context.resume());this.guard(generation);
    if(options.outputDeviceId && "setSinkId" in context) await (context as AudioContext & {setSinkId(id:string):Promise<void>}).setSinkId(options.outputDeviceId);
    if(!prepared?.workletReady)await measureAudioSetup("audio_worklet", event=>this.recordSessionEvent(event), ()=>context.audioWorklet.addModule(this.workletURL!));this.guard(generation);
    this.diagnostics.audioContextRate=context.sampleRate;
    this.capture=new AudioWorkletNode(context,"softphone-capture",{outputChannelCount:[1],processorOptions:{nativeOutput:true,speechLeveling:options.speechLeveling!==false&&!options.autoGainControl,inputGainDB:options.inputGainDB,highpassFilter:options.highpassFilter}});
    this.destination=context.createMediaStreamDestination();
    // Keep the processed mono signal mono. A stereo destination with a silent
    // second channel halves its level when the native encoder downmixes it.
    this.destination.channelCount=1;
    (this.pickup?.node ?? context.createMediaStreamSource(stream)).connect(this.capture).connect(this.destination);
    this.capture.port.onmessage=e=>{if(e.data?.type==="capture.stats") {
      const db=(v:number)=>v>0?20*Math.log10(v):null;
      this.diagnostics.micAutomaticGainDb=e.data.automatic_gain_db;this.diagnostics.micSpeechActive=e.data.speech_active;
      this.diagnostics.micActiveRmsDbfs=db(e.data.active_rms);this.diagnostics.micPeakDbfs=db(e.data.pre_peak);
      this.diagnostics.micPostPeakDbfs=db(e.data.post_peak);this.diagnostics.micLimiterReductionDb=e.data.limiter_reduction_db??0;
      let speaker=0;if(this.speakerMeter){const samples=new Float32Array(this.speakerMeter.fftSize);this.speakerMeter.getFloatTimeDomainData(samples);speaker=Math.sqrt(samples.reduce((n,v)=>n+v*v,0)/samples.length);}
      safe(()=>this.callbacks.onLevels?.(finite(e.data.active_rms,1),speaker));
    }};
    this.speaker=context.createGain();this.speaker.gain.value=options.outputVolume??1;this.speaker.connect(context.destination);
    this.speakerMeter=context.createAnalyser();this.speakerMeter.fftSize=256;
    const silentMeter=context.createGain();silentMeter.gain.value=0;this.speaker.connect(this.speakerMeter).connect(silentMeter).connect(context.destination);
    this.whisper=new AudioWorkletNode(context,"softphone-playback",{numberOfInputs:0,outputChannelCount:[1],processorOptions:playbackBufferOptions(options)});
    this.whisper.connect(this.speaker);
    this.gate();
  }
  private openTransport(url:string,generation:number,limits:RTCSetupLimits|undefined,standby:boolean){
    const options=this.options!;
    const socket=new WebSocket(rtcMediaURL(url,options.webrtcFec,options));socket.binaryType="arraybuffer";this.socket=socket;
    let connected=false,finished=false,relayRequired=false;
    this.transportReady=measureAudioSetup(standby?"audio_transport_standby":"audio_transport", event=>this.recordSessionEvent(event), () => new Promise<void>((resolve,reject)=>{
      let socketTimer:ReturnType<typeof setTimeout>|undefined,mediaTimer:ReturnType<typeof setTimeout>|undefined;
      const finish=(err?:Error)=>{if(finished)return;finished=true;clearTimeout(timeout);clearTimeout(socketTimer);clearTimeout(mediaTimer);this.cancelSetup=undefined;err?reject(relayRequired?Object.assign(err,{code:"turn_relay_required"}):err):resolve();};
      const timeout=setTimeout(()=>finish(new Error("WebRTC audio connection timed out")),18000);
      this.cancelSetup=()=>finish(new Error("Audio session cancelled"));
      if(limits)socketTimer=setTimeout(()=>finish(Object.assign(new Error("Audio socket did not open in time"),{code:"socket_open_timeout"})),limits.socketOpenMs);
      socket.onopen=()=>{clearTimeout(socketTimer);if(this.current(generation))this.recorder?.stage("socket_open");};
      const maybeReady=()=>{
        if(!this.current(generation)||!connected)return;
        if(this.parked){finish();return;}
        if(!this.ready)return;
        this.gate();finish();this.updateLiveState();
        const waiting=this.awaitingReady;this.awaitingReady=undefined;waiting?.resolve();
      };
      socket.onmessage=event=>{
        if(!this.current(generation))return;
        if(event.data instanceof ArrayBuffer){this.playWhisper(event.data);return;}
        if(typeof event.data!=="string")return;
        let value:any;try{value=JSON.parse(event.data);}catch{return;}
        if(value.type==="webrtc.error"){finish(Object.assign(new Error("Required TURN relay is unavailable"),{code:value.code}));return;}
        if((value.type==="webrtc.ice_config"&&value.recovery===true)||(value.type==="webrtc.ice_status"&&value.state==="recovery_busy"))this.clearPathAck();
        if(this.ice?.handle(value))return;
        if(value.type==="webrtc.config"){
 relayRequired=value.ice_transport_policy==="relay";
          this.pathRecovery=value.ice_recover_supported===true;this.handoverSupported=value.handover===true;
          this.recorder?.stage("configured");
          if(value.network_policy){try{const networkProfile=validateNetworkPolicy(value.network_policy);this.quality=rtcQualityPolicy({...options,networkProfile});this.pathHealth=new RTCPathHealth(networkProfile);}catch{finish(new Error("Invalid network policy"));return;}}
          this.relayConfigured=typeof value.relay_configured==="boolean"?value.relay_configured:undefined;
          this.recordSessionEvent({timestamp:new Date().toISOString(),action:"ice_configuration",outcome:rtcRelayEvidence(value.relay_configured)});
          if(this.pc){finish(new Error("Repeated WebRTC configuration"));return;}
          void (async()=>{
            const pc=new RTCPeerConnection(rtcICEConfiguration(value));this.pc=pc;
            this.ice?.stop();this.ice=new RTCICEController(v=>this.send(v),()=>this.current(generation),(outcome,evidence)=>this.recordSessionEvent({...evidence,timestamp:new Date().toISOString(),action:"ice_restart",outcome}),config=>{this.relayConfigured=config.iceServers?.some(s=>(typeof s.urls==="string"?[s.urls]:s.urls).some(u=>/^turns?:/.test(u)))??false;});this.ice.register("main",pc);
            if(standby){
              // No microphone yet: the claim swaps the processed track in.
              this.uploadSender=pc.addTransceiver("audio",{direction:"sendrecv"}).sender;
            }else this.destination!.stream.getAudioTracks().forEach(track=>{
              const sender=pc.addTrack(track,this.destination!.stream);
              this.uploadSender=sender;void this.applyUploadBitrate(sender,this.quality?.bitrate??32000,generation);
            });
            pc.ontrack=e=>{if(!this.current(generation))return;
              this.playbackReceiver=e.receiver;this.applyPlaybackTarget();
              const remote=new MediaStream([e.track]);
              // Chromium requires a media-element consumer to start the RTP
              // playout clock. Its output is muted: the AudioContext graph is
              // the sole audible path and follows the selected output device.
              const element=new Audio();element.muted=true;element.srcObject=remote;this.remoteAudio=element;
              void element.play().catch(()=>safe(()=>this.callbacks.onNotice?.("Browser audio playback requires a user interaction.")));
              this.remoteTrack=e.track;this.playRemote();
            };
            pc.onconnectionstatechange=()=>{
              if(!this.current(generation))return;
              this.recordSessionEvent({timestamp:new Date().toISOString(),action:"webrtc",outcome:pc.connectionState});
              if(pc.connectionState==="connected"){connected=true;clearTimeout(mediaTimer);if(!finished)this.recorder?.stage("media_connected");maybeReady();}
              if (pc.connectionState === "disconnected" || pc.connectionState === "failed") this.pickup?.discard();
              if(finished&&!this.parked)this.watchMediaPath(generation,pc);
              if(pc.connectionState==="failed"||pc.connectionState==="closed"){
                if(!finished)finish(new Error("WebRTC connection failed"));else this.disconnected(generation,"webrtc_"+pc.connectionState);
              }
            };
            const offer=await pc.createOffer();this.guard(generation);await pc.setLocalDescription(offer);
            await new Promise<void>((resolve,reject)=>{
              if(pc.iceGatheringState==="complete"){resolve();return;}
              const timer=setTimeout(()=>{pc.onicegatheringstatechange=null;reject(new Error("ICE gathering timed out"));},7000);
              pc.onicegatheringstatechange=()=>{if(pc.iceGatheringState==="complete"){clearTimeout(timer);pc.onicegatheringstatechange=null;resolve();}};
            });
            this.guard(generation);socket.send(JSON.stringify({type:"webrtc.offer",sdp:pc.localDescription!.sdp,ice_version:1}));
            this.recorder?.stage("offer_sent");
          })().catch(error=>finish(error instanceof Error?error:new Error("WebRTC setup failed")));
          return;
        }
        if(value.type==="webrtc.answer") {
          if(!finished){this.recorder?.stage("answered");
            // A required relay can take longer to allocate, so it keeps the full limit.
            if(limits&&!relayRequired&&!connected)mediaTimer=setTimeout(()=>finish(Object.assign(new Error("Audio path did not connect in time"),{code:"media_connect_timeout"})),limits.mediaConnectMs);}
          void this.pc?.setRemoteDescription({type:"answer",sdp:value.sdp}).catch(()=>finish(new Error("Invalid WebRTC answer")));return;}
        if(value.type==="media.ready"||value.type==="media.not_ready"){
          if(!Number.isSafeInteger(value.revision)||value.revision<=this.mediaRevision)return;
          this.mediaRevision=value.revision;this.mediaPathReady=value.type==="media.ready";
          safe(()=>this.callbacks.onMediaReadiness?.(value));this.updateLiveState();
        }
        if(value.type==="ready"){this.ready=true;if(!finished)this.recorder?.stage("ready");this.send({type:"media.capabilities",version:2,versions:[3],whisper:true});maybeReady();}
        if(value.type==="peer.connected"){this.peer=true;this.gate();maybeReady();}
        if(value.type==="peer.disconnected"){this.pickup?.discard();this.peer=false;this.gate();this.updateLiveState();safe(()=>this.callbacks.onNotice?.("Carrier audio interrupted; the call remains connected."));}
        if(value.type==="call.status"){if(value.hold_state&&value.hold_state!=="active")this.pickup?.discard();this.answered=["answered","in-progress"].includes(value.status);maybeReady();safe(()=>this.callbacks.onCallStatus?.(value));}
        if(value.type==="call.error"){if(!finished)finish(new Error(value.detail??"Carrier activation failed"));else if(!this.lost(new Error(value.detail??"Carrier activation failed"))){this.stop();safe(()=>this.callbacks.onState?.("error",value.detail));}}
        if(value.type==="call.ended" || value.type==="session.replaced" || value.type==="call.transferred"){
          if(!finished)finish(new Error(value.type));else if(!this.lost(new Error(value.type))){this.stop();safe(()=>this.callbacks.onState?.("ended",value.type));}
        }
        if(value.type==="audio.health"){
          this.diagnostics.audioHealth={state:value.state,reason:value.reason,stages:value.stages};
          safe(()=>this.callbacks.onAudioHealth?.(value));
          if(value.state==="audio_degraded"&&!this.deliveryDegraded){this.deliveryDegraded=true;safe(()=>this.callbacks.onNotice?.("Speech delivery is interrupted. The call remains connected."));}
          else if(this.deliveryDegraded&&value.state==="healthy"&&value.stages?.telephony_to_browser?.state==="healthy"&&this.context?.state==="running"){this.deliveryDegraded=false;safe(()=>this.callbacks.onNotice?.("Speech delivery restored."));}
        }
        if(value.type==="media.delivery"){
          if(value.state==="stalled")safe(()=>this.callbacks.onNotice?.("Caller audio delivery interrupted. Your microphone remains connected."));
          else if(value.state==="flowing"&&this.carrierStalled)safe(()=>this.callbacks.onNotice?.("Caller audio delivery restored."));
          this.carrierStalled=value.state==="stalled";
        }
        if(value.type==="call.notice")safe(()=>this.callbacks.onNotice?.(value.detail??value.reason??"Audio delivery notice"));
        if(value.type==="coach.state"){this.whisperEpoch=value.talking && Number.isInteger(value.epoch)?value.epoch:null;this.whisperBase=null;this.whisper?.port.postMessage({type:"whisper.clear"});}
      };
      socket.onerror=()=>this.recordSessionEvent({timestamp:new Date().toISOString(),action:"websocket",outcome:"error",detail:"WebRTC signaling error"});
      socket.onclose=e=>{
        if(!this.current(generation))return;
        this.recordSessionEvent({timestamp:new Date().toISOString(),action:"websocket",outcome:"closed",code:String(e.code),was_clean:e.wasClean});
        if(!finished){finish(Object.assign(new Error("WebRTC signaling unavailable"),e.code===1008?{status:403}:{}));return;}
        if(this.lost(Object.assign(new Error("Ring-time audio connection ended"),{code:"standby_lost"})))return;
        if(e.code===1008){this.stop();safe(()=>this.callbacks.onState?.("error","Media authorization ended"));return;}
        if(!this.tryHandover(generation,"signaling_closed"))this.disconnected(generation,"signaling_closed");
      };
    }));
  }
  private send(value:unknown){if(this.socket?.readyState===WebSocket.OPEN && this.socket.bufferedAmount<65536)try{this.socket.send(JSON.stringify(value));}catch{/* reconnect handles failure */}}
  private updateLiveState(){
    const live=this.ready&&this.peer&&this.answered&&(this.pickup ? this.mediaPathReady===true : this.mediaPathReady!==false)&&this.pc?.connectionState==="connected"&&this.context?.state==="running";
    if (live && !this.muted) this.pickup?.open();
    else if (this.reportedLive || this.muted) this.pickup?.discard();
    if(live===this.reportedLive)return;
    this.reportedLive=live;
    this.recordSessionEvent({timestamp:new Date().toISOString(),action:"media_path",outcome:live?"ready":"waiting"});
    safe(()=>this.callbacks.onState?.(live?"live":"reconnecting",live?undefined:"Connecting carrier audio…"));
  }
  // Warm the authorized RTP capture path before answer. The server owns the
  // answer/hold gate, so opening the microphone does not wait another RTT for
  // peer.connected. Intentional mute still disables both capture and track.
  private gate(){if(this.muted)this.pickup?.discard();const open=!this.stopped&&!this.muted;this.capture?.port.postMessage({type:"muted",value:!open});this.destination?.stream.getAudioTracks().forEach(t=>t.enabled=open);}
  private async statistics(generation:number){
    if(!this.current(generation)||!this.pc||this.sampling.has(this.pc))return;
    const pc=this.pc,started=performance.now();this.sampling.add(pc);
    try{
      const result=rtcStatistics(await pc.getStats(),this.previous);if(!this.current(generation)||this.pc!==pc)return;
      this.previous=result.previous;this.lastValidStatsAt=performance.now();
      if(result.metrics.receiver_last_packet_age_ms!==undefined){this.inboundAge=result.metrics.receiver_last_packet_age_ms;this.inboundAgeAt=this.lastValidStatsAt;}
      this.nativeCounts={packetsLost:result.webrtc.packetsLost,packetsDiscarded:result.webrtc.packetsDiscarded,concealedMs:result.webrtc.concealedMs};
      result.webrtc.packetsLost+=this.completedCounts.packetsLost;
      result.webrtc.packetsDiscarded+=this.completedCounts.packetsDiscarded;
      if(result.webrtc.concealedMs!==undefined)result.webrtc.concealedMs+=this.completedCounts.concealedMs;
      this.quality?.observe(result.metrics);this.applyPlaybackTarget();
      const eligible=this.pc.connectionState==="connected"&&this.context?.state==="running"&&this.peer&&this.answered;
      if(this.pathHealth.observe(result.metrics,performance.now(),eligible)){this.recordSessionEvent({timestamp:new Date().toISOString(),action:"network_quality",outcome:"sustained_degradation"},false);safe(()=>this.callbacks.onNotice?.("The audio connection is unstable. After this call, compare direct and relay paths in Network settings."));}
      if(this.uploadSender&&this.quality)void this.applyUploadBitrate(this.uploadSender,this.quality.bitrate,generation);
      result.states.upload_bitrate_control=this.quality?.uploadControl??"standard";
      result.states.upload_bitrate_reason=this.quality?.uploadReason??"standard";
      result.metrics.requested_playback_target_ms=this.quality?.target??60;
      if(this.appliedBitrate!==undefined)result.metrics.requested_upload_bitrate_bps=this.appliedBitrate;
      this.controlBudget.observeAvailableBitrate(result.metrics.pair_availableOutgoingBitrate);
      const lossEvents=rtcLossEvents(result.metrics);
      for(const event of lossEvents)this.enqueueRTCEvents({drop_events:[event]});
      this.diagnostics.dropEvents=[...this.diagnostics.dropEvents,...lossEvents].slice(-100);
      this.diagnostics={...this.diagnostics,rttMs:result.rtt,queueMs:result.queueMs,maxQueueMs:Math.max(this.diagnostics.maxQueueMs,result.queueMs),targetMs:this.quality?.target??this.options?.playbackTargetMs??60,webrtc:result.webrtc,playbackSequenceGaps:result.webrtc.packetsLost,sessionEvents:this.events.slice(),websocketBufferedBytes:this.socket?.bufferedAmount??0};
      const track=this.stream?.getAudioTracks()[0];
      this.transportTelemetry.observe({...result.metrics,rtt_ms:result.rtt,queue_ms:result.queueMs,target_ms:this.diagnostics.targetMs,buffered_bytes:this.socket?.bufferedAmount??0,stats_errors:this.statsErrors,stats_duration_ms:performance.now()-started,main_thread_max_pause_ms:this.runtime.counters.main_thread_max_pause_ms},
        {...result.states,ice:pc.iceConnectionState,connection:"connected",context:this.context?.state,muted:String(this.muted),device_muted:String(track?.muted),track:track?.readyState});
      this.diagnostics.transportSamples=this.transportTelemetry.recent();
      this.sendStatistics();
      safe(()=>this.callbacks.onDiagnostics?.({...this.diagnostics}));
    }catch{
      if(this.current(generation)&&this.pc===pc){
        this.statsErrors++;
        this.transportTelemetry.observe({stats_errors:this.statsErrors,stats_duration_ms:performance.now()-started},{ice:pc.iceConnectionState,context:this.context?.state,muted:String(this.muted)});
        this.diagnostics.transportSamples=this.transportTelemetry.recent();this.sendStatistics();
        safe(()=>this.callbacks.onDiagnostics?.({...this.diagnostics}));
      }
    }
    finally{this.sampling.delete(pc);}
  }
  private applyPlaybackTarget(){
    const receiver=this.playbackReceiver;if(!receiver||!this.quality)return;
    if("jitterBufferTarget" in receiver)try{(receiver as RTCRtpReceiver&{jitterBufferTarget:number}).jitterBufferTarget=this.quality.target;}catch{/* unsupported hints never gate audio */}
  }
  private async applyUploadBitrate(sender:RTCRtpSender,bitrate:number,generation:number){
    if(this.applyingBitrate||this.appliedBitrate===bitrate)return;
    this.applyingBitrate=true;
    try{const parameters=sender.getParameters();if(parameters.encodings?.length){parameters.encodings[0].maxBitrate=bitrate;await sender.setParameters(parameters);if(this.current(generation)&&this.uploadSender===sender)this.appliedBitrate=bitrate;}}
    catch{/* native congestion control continues if a hint is rejected */}
    finally{this.applyingBitrate=false;}
  }
  private sendTelemetry(value:unknown):boolean {
    if(!this.ready||this.socket?.readyState!==WebSocket.OPEN||this.socket.bufferedAmount>1024)return false;
    const text=JSON.stringify(value),bytes=new TextEncoder().encode(text).byteLength+58;
    if(!this.controlBudget.consume(bytes))return false;
    try{this.socket.send(text);return true;}catch{return false;}
  }
  private enqueueRTCEvents(diagnostics:unknown){
    try{
      const value={type:"diagnostics.events",diagnostics:{client_epoch:this.clientEpoch,...diagnostics as object}};
      if(new TextEncoder().encode(JSON.stringify(value)).byteLength+58>1100){this.transportSender.skippedAuxiliary++;return;}
      this.transportSender.enqueueAuxiliary(value);
    }catch{this.transportSender.skippedAuxiliary++;}
  }
  private sendStatistics(){
    const track=this.stream?.getAudioTracks()[0];
      if(performance.now()-this.lastStatsSend>=5000){this.lastStatsSend=performance.now();
      this.transportSender.enqueueReport({type:"diagnostics",diagnostics:{client_epoch:this.clientEpoch,client_version:SOFTPHONE_CLIENT_VERSION,relay_configured:this.relayConfigured,media_transport:"webrtc",codec:"opus",webrtc:{...Object.fromEntries(Object.entries(this.diagnostics.webrtc??{}).map(([k,v])=>[k,typeof v==="number"?Math.round(v*10)/10:v])),jitterBufferSampleAgeMs:Number.isFinite(this.lastValidStatsAt)?Math.max(0,performance.now()-this.lastValidStatsAt):undefined},connection_state:"connected",carrier_peer_connected:this.peer,audio_context_state:this.context?.state,microphone_muted:this.muted,microphone_track_state:track?.readyState,microphone_device_muted:track?.muted,rtt_ms:this.diagnostics.rttMs===null?null:Math.round(this.diagnostics.rttMs),playback_queue_ms:Math.round(this.diagnostics.queueMs),playback_target_ms:this.diagnostics.targetMs,audio_context_rate:this.context?.sampleRate,playback_sequence_gaps:this.diagnostics.webrtc?.packetsLost, }});this.transportSender.enqueue(this.transportTelemetry.drain());this.enqueueRTCEvents({timing:{runtime:this.runtime.counters}});}
  }
  private playWhisper(data:ArrayBuffer){
    if(data.byteLength<17||data.byteLength>176||this.whisperEpoch===null||!this.context)return;
    const view=new DataView(data);if(view.getUint32(0,true)!==0x31575041||view.getUint32(4,true)!==this.whisperEpoch)return;
    const source=view.getFloat64(8,true);if(!Number.isFinite(source))return;
    const delta=performance.timeOrigin+performance.now()-source;this.whisperBase=this.whisperBase===null?delta:Math.min(this.whisperBase,delta);const excess=Math.max(0,delta-this.whisperBase);if(excess>200)return;
    const pcm=new Float32Array(data.byteLength-16);for(let i=0;i<pcm.length;i++){const u=(~view.getUint8(i+16))&255;const v=(((u&15)<<3)+132)<<(u>>4&7);pcm[i]=((u&128)?132-v:v-132)/32768;}
    const frame=this.context.sampleRate===8000?pcm:this.whisperResampler.process(pcm,8000,this.context.sampleRate);
    this.whisper?.port.postMessage({type:"whisper",frame,received_audio_ms:this.context.currentTime*1000-excess},[frame.buffer]);
  }
  private inboundAgeMs(){return this.inboundAge===undefined?undefined:this.inboundAge+Math.max(0,performance.now()-this.inboundAgeAt);}
  private clearPathAck(){clearTimeout(this.pathAck);this.pathAck=undefined;}
  // Runs only on a connection state change, so a healthy call never reaches it.
  // The browser's "disconnected" can clear by itself, so wait before acting. If
  // signaling answers, the ICE controller restarts the path on the same connection
  // and the microphone and tracks stay in place. If signaling does not answer and
  // audio has also stopped, both are gone and waiting longer helps nobody.
  private watchMediaPath(generation:number,pc:RTCPeerConnection){
    clearTimeout(this.pathStall);this.pathStall=undefined;
    if(pc.connectionState!=="disconnected"){this.clearPathAck();return;}
    if(!this.pathRecovery||this.pathAck)return;
    this.pathStall=setTimeout(()=>{
      this.pathStall=undefined;
      if(!this.current(generation)||this.recovering||pc.connectionState!=="disconnected"||this.socket?.readyState!==WebSocket.OPEN)return;
      this.recordSessionEvent({timestamp:new Date().toISOString(),action:"ice_restart",outcome:"path_recovery_requested"});
      this.send({type:"webrtc.ice_recover"});
      this.pathAck=setTimeout(()=>{
        this.pathAck=undefined;
        if(!this.current(generation)||this.recovering)return;
        const age=this.inboundAgeMs();
        if(age!==undefined&&age>=3000)this.disconnected(generation,"signaling_unresponsive");
      },3000);
    },3000);
  }
  // Read before cleanup: afterwards the connection, socket and track are gone.
  private recoveryEvidence():RecoveryEvidence{
    const ready=this.socket?.readyState,age=this.inboundAgeMs();
    const evidence:RecoveryEvidence={connection_state:this.pc?.connectionState,ice_state:this.pc?.iceConnectionState,signaling_state:ready===undefined?"none":["connecting","open","closing","closed"][ready],microphone:this.stream?.getAudioTracks()[0]?.readyState};
    if(age!==undefined)evidence.last_packet_age_ms=Math.round(age);
    try{if(typeof navigator!=="undefined"&&typeof navigator.onLine==="boolean")evidence.online=navigator.onLine;}catch{/* restricted getter */}
    try{if(typeof document!=="undefined")evidence.visibility=document.visibilityState;}catch{/* restricted getter */}
    return evidence;
  }
  private startRecoveryRecord(recoveryID:string,cause:string){
    const recorder=new RecoveryRecorder(recoveryID,cause,this.recoveryEvidence());this.recorder=recorder;this.recoveryChecks=undefined;
    // A page only. Nothing here runs unless audio has already been interrupted.
    if(this.mediaURL&&typeof location!=="undefined"&&typeof fetch==="function")try{this.recoveryChecks=runRecoveryChecks(recorder,this.mediaURL,location.origin);}catch{/* evidence only */}
  }
  private finishRecoveryRecord(outcome:RecoveryOutcome){
    const recorder=this.recorder,checks=this.recoveryChecks;this.recorder=undefined;this.recoveryChecks=undefined;if(!recorder)return;
    recorder.finish(outcome);
    const deliver=()=>safe(()=>this.callbacks.onRecoveryRecord?.(recorder.record));
    if(checks)void checks.then(deliver,deliver);else deliver();
  }
  // Runs only when signaling has failed. Audio must be demonstrably flowing, or a
  // replacement started here would gain nothing over ordinary reconnection.
  private tryHandover(generation:number,cause:string):boolean{
    if(!this.handoverSupported||!this.callbacks.startHandover||this.recovering||this.handingOver||this.pc?.connectionState!=="connected")return false;
    const age=this.inboundAgeMs();
    if(age===undefined||age>=2000)return false;
    let pending:Promise<boolean>|null=null;
    try{pending=this.callbacks.startHandover(cause,this.recoveryEvidence());}catch{/* the ordinary path still works */}
    if(!pending)return false;
    this.handingOver=true;this.handoverDeferred=undefined;
    void pending.catch(()=>false).then(swapped=>{
      if(!this.current(generation))return;
      this.handingOver=false;
      if(!swapped)this.disconnected(generation,this.handoverDeferred??cause);
    });
    return true;
  }
  private disconnected(generation:number,cause:string){
    if(!this.current(generation)||this.recovering)return;
    if(this.lost(Object.assign(new Error("Ring-time audio connection ended"),{code:"standby_lost",detail:cause})))return;
    // This connection failed too. Keep waiting for the replacement, which is doing
    // what ordinary recovery would, but say that audio is interrupted.
    if(this.handingOver){this.handoverDeferred??=cause;safe(()=>this.callbacks.onState?.("reconnecting","Reconnecting WebRTC audio; the carrier call stays connected."));return;}
    this.recovering=true;
    const recovery=mediaRecoveryContext("automatic_retry");this.recoveryContext=recovery;
    this.startRecoveryRecord(recovery.recovery_id,cause);
    this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"started",code:cause,...recovery});this.cleanup();
    safe(()=>this.callbacks.onState?.("reconnecting","Reconnecting WebRTC audio; the carrier call stays connected."));
    const recoveryGeneration=++this.recoveryGeneration;
    const recovering=()=>!this.stopped&&this.recovering&&this.recoveryGeneration===recoveryGeneration;
    this.recoveryExpiry=setTimeout(()=>{
      if(!recovering())return;
      this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"timed_out",...this.recoveryContext});
      ++this.recoveryGeneration;this.recovering=false;clearTimeout(this.retry);this.cancelSetup?.();this.recoveryRequest?.abort();this.cleanup();
      this.finishRecoveryRecord("timed_out");
      safe(()=>this.callbacks.onState?.("error","Network unavailable; waiting to restore audio to the existing call.",{recoverable:true}));
    },30000);
    let attempts=0;
    const attempt=async()=>{
      if(!recovering())return;
      const context={...recovery,attempt_id:mediaDiagnosticID("attempt")};this.recoveryContext=context;
      this.recorder?.attempt(context.attempt_id);
      this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"attempt_started",code:cause,...context});
      try{
        if(!this.callbacks.refreshMediaURL)throw new Error("Fresh media authorization is required");
        this.recoveryRequest=new AbortController();
        const url=await this.callbacks.refreshMediaURL(context,this.recoveryRequest.signal);if(!recovering())return;this.recorder?.stage("session");await this.connect(url,undefined,rtcRecoveryLimits(++attempts));if(!recovering())return;
        if(this.pc?.connectionState!=="connected")throw new Error("WebRTC disconnected during recovery");
        clearTimeout(this.recoveryExpiry);
        this.recovering=false;this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"connected",...context});
        this.finishRecoveryRecord("connected");
      }catch(error){
        if(!recovering())return;this.cleanup();
        const failure=mediaFailure(error),code=(error as {code?:unknown})?.code;
        const reportedCode=failure.code??(typeof code==="string"?code:undefined);
        this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:permanentRTCFailure(error)?"revoked":"attempt_failed",...context,status:failure.status,code:reportedCode});
        this.recorder?.attemptFailed(reportedCode);
        if(permanentRTCFailure(error)){clearTimeout(this.recoveryExpiry);this.recovering=false;this.finishRecoveryRecord("revoked");safe(()=>this.callbacks.onState?.("error","Media authorization or microphone access ended"));return;}
        this.retry=setTimeout(()=>void attempt(),1000);
      }
    };void attempt();
  }
  recordSessionEvent(event:MediaSessionEvent,report=true){try{event={...this.callbacks.sessionDiagnostics?.(),...event};}catch{/* observer isolation */}event=safeMediaSessionEvent(event);this.events=[...this.events,event].slice(-100);if(report)this.enqueueRTCEvents({session_events:[event]});safe(()=>this.callbacks.onSessionEvent?.(event));}
  setMuted(value:boolean){if(this.muted!==value)this.recordSessionEvent({timestamp:new Date().toISOString(),action:"microphone",outcome:value?"muted":"unmuted"});this.muted=value;this.gate();if(value)this.send({type:"interrupt"});}
  sendDTMF(digits:string){if(!/^[0-9*#]+$/.test(digits))throw new Error("Invalid DTMF digits");this.send({type:"dtmf",digits});}
  setOutputVolume(value:number){if(!Number.isFinite(value)||value<0||value>1)throw new RangeError("Volume must be between 0 and 1");if(this.speaker)this.speaker.gain.value=value;if(this.options)this.options.outputVolume=value;}
  startRingback(country?:string){this.stopRingback();if(this.context&&this.speaker)this.ringback=playRingback(this.context,this.speaker,ringbackPattern(country));}
  stopRingback(){this.ringback?.();this.ringback=undefined;}
  private cleanup(){
    this.runtime.stopEnvironment();
    this.transportSender.stop();
    if(this.nativeCounts){for(const key of ["packetsLost","packetsDiscarded","concealedMs"] as const)this.completedCounts[key]+=this.nativeCounts[key]??0;this.nativeCounts=undefined;}
    ++this.generation;this.ready=this.peer=false;this.stopRingback();clearInterval(this.timer);this.timer=undefined;
    this.parked=false;this.remoteTrack=undefined;this.failReady(new Error("Audio session cancelled"));
    clearTimeout(this.pathStall);this.pathStall=undefined;this.clearPathAck();
    const socket=this.socket;this.socket=undefined;if(socket){
      if(socket.readyState===WebSocket.OPEN)try{socket.send(JSON.stringify({type:"media.shutdown",reason:this.stopped?"session_cleanup":"audio_error"}));}catch{/* observational only */}
      socket.onclose=socket.onmessage=socket.onerror=null;socket.close(1000,"client_shutdown");}
    this.ice?.stop();this.ice=undefined;this.playbackReceiver=undefined;this.uploadSender=undefined;const pc=this.pc;this.pc=undefined;if(pc){pc.onconnectionstatechange=pc.ontrack=null;pc.close();}
    if(this.remoteAudio){this.remoteAudio.pause();this.remoteAudio.srcObject=null;this.remoteAudio=undefined;}
    const retry = this.pickup && !this.pickup.committed && !this.pickup.opened && !this.recovering;
    if (this.pickup && this.capture) {
      try { this.pickup.node.disconnect(this.capture); } catch { /* setup ended before connect */ }
    }
    if (!retry) this.pickup?.close();
    this.pickup = undefined;
    this.stream?.getTracks().forEach(t=>{t.onended=t.onmute=t.onunmute=null;if(!retry)t.stop();});this.stream=undefined;
    this.destination?.stream.getTracks().forEach(t=>t.stop());this.destination=undefined;
    this.capture?.disconnect();this.capture=undefined;this.whisper?.disconnect();this.whisper=undefined;this.whisperEpoch=null;this.whisperBase=null;this.whisperResampler=new PreviewResampler();
    const context=this.context;this.context=undefined;if(context){context.onstatechange=null;if(!retry)void context.close().catch(()=>{});}this.speaker=undefined;this.speakerMeter=undefined;
  }
  stop(){if(this.stopped)return;if(this.recovering){this.recordSessionEvent({timestamp:new Date().toISOString(),action:"reconnect",outcome:"cancelled",...this.recoveryContext});this.finishRecoveryRecord("cancelled");}this.stopped=true;this.recoveryRequest?.abort();++this.recoveryGeneration;clearTimeout(this.recoveryExpiry);clearTimeout(this.retry);this.cancelSetup?.();this.cleanup();}
}

/** Try one transport at a time; failed setup releases all resources first. */
export function selectableAudio(callbacks:SoftphoneCallbacks, websocket:()=>AudioConnection, rtc:()=>AudioConnection):AudioConnection {
  let selected:AudioConnection|undefined,stopped=false,muted=false;
  const setupEvents: MediaSessionEvent[] = [];
  let cancelStart: (()=>void) | undefined;
  return {
    async start(url,options){
      const choice=mediaTransport(options.mediaTransport);
      const start = async (factory:()=>AudioConnection) => {
        if (stopped) throw new Error("Audio session cancelled");
        const connection = factory(); selected = connection; connection.setMuted(muted);
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          for (const event of setupEvents.splice(0)) {
            try { connection.recordSessionEvent?.(event); } catch { /* observational only */ }
          }
          if (stopped) throw new Error("Audio session cancelled");
          // Include device and worklet setup, not only the signaling socket.
          // Each attempt gets its own deadline so auto can still fall back.
          await Promise.race([
            connection.start(url,options),
            new Promise<never>((_,reject) => {
              cancelStart = () => reject(new Error("Audio session cancelled"));
              timer = setTimeout(()=>reject(new Error("Audio transport setup timed out")),18000);
              if (stopped) cancelStart();
            }),
          ]);
          if (stopped) throw new Error("Audio session cancelled");
        } catch (error) {
          connection.stop(); if (selected===connection) selected=undefined; throw error;
        } finally { clearTimeout(timer); cancelStart=undefined; }
      };
      const standing=selected;
      if(standing?.standing?.()){
        // The ring-time connection carries this call; only devices remain.
        try{await start(()=>standing);return;}
        catch(error){if(stopped||(error as {code?:unknown})?.code!=="standby_lost")throw error;}
      }else if(standing){standing.stop();selected=undefined;}
      // It ended before it could be used: connect as for any answer.
      if(choice==="websocket"){await start(websocket);return;}
      try{await start(rtc);}catch(error){if(choice!=="auto"||stopped||options.iceTransportPolicy==="relay"||permanentRTCFailure(error))throw error;safe(()=>callbacks.onSessionEvent?.({timestamp:new Date().toISOString(),action:"transport",outcome:"websocket_fallback"}));await start(websocket);}
    },
    async standby(url,options){
      const choice=mediaTransport(options.mediaTransport);
      if(stopped||selected||choice==="websocket")throw new Error("Ring-time audio needs an idle WebRTC connection");
      const connection=rtc();
      if(!connection.standby){connection.stop();throw new Error("Ring-time audio is unavailable");}
      selected=connection;connection.setMuted(muted);
      try{await connection.standby(url,options);if(stopped)throw new Error("Audio session cancelled");}
      catch(error){connection.stop();if(selected===connection)selected=undefined;throw error;}
    },
    standing(){return selected?.standing?.()??false;},
    stop(){stopped=true;cancelStart?.();setupEvents.splice(0);selected?.stop();selected=undefined;},setMuted(value){muted=value;selected?.setMuted(value);},
    setOutputVolume(value){selected?.setOutputVolume(value);},sendDTMF(digits){selected?.sendDTMF(digits);},
    recordSessionEvent(event){if(selected)selected.recordSessionEvent?.(event);else if(!stopped){setupEvents.push(safeMediaSessionEvent(event));if(setupEvents.length>20)setupEvents.shift();}},startRingback(country){selected?.startRingback?.(country);},stopRingback(){selected?.stopRingback?.();},
  };
}
