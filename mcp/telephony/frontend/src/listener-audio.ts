import { createListenerRTC } from "./listener-webrtc";
import { mediaTransport, permanentRTCFailure } from "./webrtc-audio";
import type { MediaTransport } from "./webrtc-audio";
import type { AppHandle } from "@apteva/web-sdk";
import { loadAudioAsset, loadAudioModules, type AudioModules } from "./audio-assets";
import { DEFAULT_SOFTPHONE_AUDIO_OPTIONS, microphoneConstraints, playbackBufferOptions, type SoftphoneAudioOptions, PreviewResampler } from "../../ui/softphone-audio";
import { openMicrophone, selectOutput } from "../../ui/audio-devices";
import { beginCoachTalk } from "./coach-talk";

export interface ListenerDiagnostics {
  session_events?: import("./media-lease").MediaSessionEvent[];
  media_transport?: "websocket" | "webrtc";
  webrtc?: ReturnType<typeof import("./webrtc-audio").rtcStatistics>["webrtc"];
  dropped_ms: number[];
  played_ms: number[];
  max_queue_ms: number;
  max_late_ms: number;
  sequence_gaps: number[];
  network_excess_ms: number;
  network_dropped_ms: number[];
}
export interface ListenerAudioCallbacks {
  onReady(transport?: "websocket" | "webrtc"): void;
  onClose(reason: string): void;
  onTalking?(talking:boolean,detail?:string):void;
  onDiagnostics?(value: ListenerDiagnostics): void;
}
export interface ListenerAudioConnection {
  start(url: string, options?:{coaching?:boolean}): Promise<void>;
  startTalking?():Promise<void>;
  stopTalking?():void;
  stop(): void;
  setOutputVolume(value: number): void;
}
export interface ListenerAudioRuntime { create(callbacks: ListenerAudioCallbacks): ListenerAudioConnection }
export interface ListenerPlaybackOptions extends Partial<SoftphoneAudioOptions> { stereo?: boolean }

/** A snapshot of the shared softphone profile, optionally overridden per listener. */
export function listenerAudioOptions(defaults:Partial<SoftphoneAudioOptions> = {}, override:ListenerPlaybackOptions = {}): ListenerPlaybackOptions {
 const keys:[keyof ListenerPlaybackOptions,...Array<keyof ListenerPlaybackOptions>]=["turnTransport","iceTransportPolicy","turnTLSPort","mediaTransport","webrtcFec","inputDeviceId","outputDeviceId","outputVolume","echoCancellation","noiseSuppression","autoGainControl","inputGainDB","highpassFilter","playbackTargetMs","playbackMinMs","playbackMaxMs","playbackAdaptive","stereo"];
 const result:ListenerPlaybackOptions={...DEFAULT_SOFTPHONE_AUDIO_OPTIONS};
 for(const source of [defaults,override])for(const key of keys){const value=(source as ListenerPlaybackOptions)[key];if(value!==undefined)(result as Record<string,unknown>)[key]=value;}
 playbackBufferOptions(result);result.mediaTransport=mediaTransport(result.mediaTransport);
 result.webrtcFec??=true;
 if(result.outputVolume!==undefined&&(!Number.isFinite(result.outputVolume)||result.outputVolume<0||result.outputVolume>1))throw new RangeError("Listener volume must be 0–1");
 return result;
}

/** Only auto may fall back, only before ready. Access/device denials do not downgrade. */
export function selectableListenerAudio(callbacks:ListenerAudioCallbacks, choice:MediaTransport, websocket:(callbacks:ListenerAudioCallbacks)=>ListenerAudioConnection, rtc:(callbacks:ListenerAudioCallbacks)=>ListenerAudioConnection,relayRequired=false):ListenerAudioConnection {
 let active:ListenerAudioConnection|undefined, stopped=false, activated=false, volume:number|undefined;
 const observed={...callbacks,onReady(transport?:"websocket"|"webrtc"){activated=true;callbacks.onReady(transport);}};
 return {
  async start(url,options){
   if(stopped)throw new Error("Listening cancelled");
   active=choice==="websocket"?websocket(observed):rtc(observed);
   try{await active.start(url,options);}catch(error){
    active.stop();
    if(stopped||activated||choice!=="auto"||permanentRTCFailure(error)||relayRequired)throw error;
    active=websocket(observed);await active.start(url,options);
   }
   if(stopped)active.stop();else if(volume!==undefined)active.setOutputVolume(volume);
  },
  async startTalking(){if(stopped||!active?.startTalking)throw new Error("Coaching session not ready");await active.startTalking();},
  stopTalking(){active?.stopTalking?.();},stop(){stopped=true;active?.stop();},
  setOutputVolume(value){if(!Number.isFinite(value)||value<0||value>1)throw new RangeError("Listener volume must be 0–1");volume=value;active?.setOutputVolume(value);}
 };
}

export function createListenerAudio(app:AppHandle,options:ListenerPlaybackOptions = {}):ListenerAudioRuntime {
 const resolved=listenerAudioOptions({},options), choice=mediaTransport(resolved.mediaTransport);
 const websocket=createListenerWebSocketAudio(app,resolved), rtc=createListenerRTC(app,resolved);
 return {create(callbacks){return selectableListenerAudio(callbacks,choice,observed=>websocket.create(observed),observed=>rtc.create(observed),resolved.iceTransportPolicy==="relay");}};
}

/** Validate the directional protocol before passing any samples to the renderer. */
export function decodeListenerFrame(buffer: ArrayBuffer) {
  if (buffer.byteLength < 26 || buffer.byteLength > 984 || buffer.byteLength % 2) throw new Error("Invalid listener audio frame");
  const view = new DataView(buffer);
  const direction = view.getUint32(4, true);
  if (view.getUint32(0, true) !== 0x314c5441 || direction > 1) throw new Error("Invalid listener audio protocol");
  const sequence = Number(view.getBigUint64(8, true));
  const timestampMS = Number(view.getBigUint64(16, true));
  if (!Number.isSafeInteger(sequence) || !Number.isSafeInteger(timestampMS)) throw new Error("Invalid listener audio timing");
  const frame = new Float32Array((buffer.byteLength - 24) / 2);
  for (let i = 0; i < frame.length; i++) frame[i] = view.getInt16(24 + i * 2, true) / 32768;
  return { direction, sequence, timestampMS, frame };
}

/** Maps server timestamps to the playback clock with one fixed offset. The
 * network path or the clocks can move for good, and every frame would then be
 * rejected as late, so when frames have arrived out of step at a steady
 * distance for half a second the offset is taken again. A single stale frame,
 * or a backlog that is still draining, never moves it. */
export class ListenerClock {
  excessMS = 0;
  private offset?: number;
  private base?: number;
  private windows: { from: number; frames: number; late: number; early: number; lead: number; transit: number }[] = [];
  constructor(private readonly targetMS = 60) {}

  /** When to play this frame, or undefined for network backlog. */
  schedule(timestampMS: number, nowMS: number, contextMS: number): number | undefined {
    const transit = nowMS - timestampMS;
    this.offset ??= contextMS + this.targetMS - timestampMS;
    this.observe(transit, timestampMS + this.offset - contextMS, nowMS);
    this.base = Math.min(this.base ?? transit, transit);
    this.excessMS = transit - this.base;
    return this.excessMS > 200 ? undefined : timestampMS + this.offset;
  }
  private observe(transit: number, lead: number, now: number) {
    let current = this.windows.at(-1);
    if (current && now - current.from >= 250) {
      if (now - current.from >= 500) this.windows = [];
      else this.realign();
      current = undefined;
    }
    if (!current) this.windows = [...this.windows.slice(-1), current = { from: now, frames: 0, late: 0, early: 0, lead, transit }];
    current.frames++;
    if (lead < 0 || transit - (this.base ?? transit) > 200) current.late++;
    if (lead > this.targetMS + 60) current.early++;
    current.lead = Math.max(current.lead, lead);
    current.transit = Math.min(current.transit, transit);
  }
  private realign() {
    const [before, after] = this.windows;
    if (!after || Math.abs(before.lead - after.lead) > 40) return;
    const steady = (test: (w: typeof after) => boolean) => test(before) && test(after);
    if (!steady(w => w.frames > 2 && w.late * 2 > w.frames) && !steady(w => w.frames > 2 && w.early === w.frames)) return;
    this.offset! += this.targetMS - after.lead;
    this.base = after.transit;
    this.windows = [];
  }
}

/** A coaching credential's only accepted capture protocol. */
export function encodeCoachingFrame(frame:Float32Array,generation:number,sequence:number,clock:number):ArrayBuffer {
  if(frame.length<1 || frame.length>480 || !Number.isFinite(clock) || clock<0 || !Number.isInteger(generation) || generation<1 || generation>0xffffffff) throw new Error("Invalid coaching capture");
  const buffer=new ArrayBuffer(24+frame.length*2),v=new DataView(buffer);
  v.setUint32(0,0x31435741,true);v.setUint32(4,generation,true);v.setUint32(8,sequence>>>0,true);v.setFloat64(16,clock,true);
  for(let i=0;i<frame.length;i++){ const n=Math.max(-1,Math.min(1,frame[i]));v.setInt16(24+i*2,n<0?n*32768:n*32767,true); }
  return buffer;
}

export function createListenerWebSocketAudio(app: AppHandle, options: ListenerPlaybackOptions = {}): ListenerAudioRuntime {
  return { create(callbacks) {
    let context: AudioContext | undefined, node: AudioWorkletNode | undefined, gain: GainNode | undefined;
    let socket: WebSocket | undefined, closed = false;
    const audioModules: AudioModules[] = [];
    let coaching=false, talkGeneration=0, talkWanted=false, talking=false;
    let mic:MediaStream|undefined, capture:AudioWorkletNode|undefined, micSource:MediaStreamAudioSourceNode|undefined, silent:GainNode|undefined, captureChannel:MessageChannel|undefined;
    let keepalive:ReturnType<typeof setInterval>|undefined;
    let talkAck:((generation:number,error?:Error)=>void)|undefined;
    let captureLoaded=false;
    const clock = new ListenerClock(options.playbackTargetMs);
    let ready = false;
    const networkDroppedMS = [0, 0];
    const receivedMS=[0,0],scheduledMS=[0,0];
    const sequenceGaps = [0, 0], expected: Array<number | undefined> = [undefined, undefined];
    const resamplers = [new PreviewResampler(), new PreviewResampler()];
    let volume = options.outputVolume ?? 1;
    let cancelStart: (() => void) | undefined;
    const stopTalking = () => {
      const generation=++talkGeneration;
      talkWanted=false;talking=false;talkAck?.(generation,new Error("Coaching cancelled"));
      if(keepalive)clearInterval(keepalive);keepalive=undefined;
      captureChannel?.port1.close();captureChannel?.port2.close();captureChannel=undefined;
      capture?.disconnect();capture=undefined;micSource?.disconnect();micSource=undefined;silent?.disconnect();silent=undefined;
      mic?.getTracks().forEach(t=>{t.onended=null;t.stop();});mic=undefined;
      if(coaching && ready && socket?.readyState===WebSocket.OPEN) socket.send(JSON.stringify({type:"coach.stop",generation}));
      callbacks.onTalking?.(false);
    };
    const onBlur=()=>stopTalking();
    const onVisibility=()=>{if(document.visibilityState!=="visible")stopTalking();};
    const stop = () => {
      if (closed) return;
      stopTalking();closed = true; cancelStart?.();
      window.removeEventListener("blur",onBlur);document.removeEventListener("visibilitychange",onVisibility);
      if (socket) { socket.onmessage = socket.onclose = socket.onerror = null; socket.close(1000,"listener_shutdown"); }
      node?.disconnect(); gain?.disconnect();
      if (context) { context.onstatechange = null; void context.close().catch(() => {}); }
      for(const modules of audioModules.splice(0)) modules.dispose();
    };
    const fail = (reason: string) => { if (!closed) { stop(); callbacks.onClose(reason); } };
    const ensureOpen = () => { if (closed) throw new Error("Listening cancelled"); };
    return {
      async start(url,settings) {
        coaching=settings?.coaching===true;
        ensureOpen();
        try {
          context = new AudioContext({ latencyHint: "interactive" });
          if (context.state === "suspended") await context.resume();
          ensureOpen();
          await selectOutput(context, options.outputDeviceId);
          ensureOpen();
          const loaded = await loadAudioAsset(app, "listener");
          if (closed) { loaded.dispose(); ensureOpen(); }
          audioModules.push(loaded);
          await context.audioWorklet.addModule(loaded.urls[0]); ensureOpen();
          node = new AudioWorkletNode(context, "telephony-listener", { numberOfInputs: 0, outputChannelCount: [options.stereo ? 2 : 1], processorOptions: { stereo: options.stereo, ...playbackBufferOptions(options) } });
          gain = context.createGain(); gain.gain.value = volume;
          node.connect(gain).connect(context.destination);
          node.onprocessorerror = () => fail("listener_audio_error");
          node.port.onmessage = ({ data }) => { if (data?.type === "listener.diagnostics" && !closed) { try { callbacks.onDiagnostics?.({ ...data, media_transport:"websocket", context_state:context?.state, context_rate:context?.sampleRate, context_time_ms:(context?.currentTime??0)*1000, received_ms:[...receivedMS],scheduled_ms:[...scheduledMS], sequence_gaps: [...sequenceGaps], network_excess_ms: clock.excessMS, network_dropped_ms: [...networkDroppedMS] }); } catch { /* host isolation */ } } };
          context.onstatechange = () => { if (context?.state === "suspended" || (context?.state as string) === "interrupted") fail("listener_audio_paused"); };
          await new Promise<void>((resolve, reject) => {
            let settled = false;
            const timeout = setTimeout(() => { finish(new Error("Listener connection timed out")); fail("listener_network_error"); }, 10_000);
            const finish = (error?: Error) => { if (settled) return; settled = true; clearTimeout(timeout); cancelStart = undefined; error ? reject(error) : resolve(); };
            cancelStart = () => finish(new Error("Listening cancelled"));
            socket = new WebSocket(url); socket.binaryType = "arraybuffer";
            socket.onmessage = ({ data }) => {
              if (closed || !context || !node) return;
              try {
                if (typeof data === "string") { const event=JSON.parse(data); if(event.type==="listener.ready") { if(coaching && event.coaching!==true)throw new Error("Coaching not authorized");ready=true;finish();callbacks.onReady("websocket"); } else if(event.type==="coach.started") { talkAck?.(event.generation); } else if(event.type==="coach.rejected") { talkAck?.(talkGeneration,new Error(event.detail||"Coaching unavailable")); } else if(event.type==="coach.stopped" && (event.generation===undefined || event.generation===talkGeneration)) { stopTalking(); } return; }
                if (!ready || !(data instanceof ArrayBuffer)) return;
                const decoded = decodeListenerFrame(data);
                const d = decoded.direction;receivedMS[d]+=decoded.frame.length*1000/24000;
                if (expected[d] !== undefined && decoded.sequence < expected[d]!) return;
                if (expected[d] !== undefined && decoded.sequence > expected[d]!) sequenceGaps[d] += decoded.sequence - expected[d]!;
                expected[d] = decoded.sequence + 1;
                const playAtMS = clock.schedule(decoded.timestampMS, performance.now(), context.currentTime * 1000);
                if (playAtMS === undefined) { networkDroppedMS[d] += decoded.frame.length * 1000 / 24_000; return; } // Never play accumulated network backlog.
                const frame = resamplers[d].process(decoded.frame, 24_000, context.sampleRate);
                scheduledMS[d]+=decoded.frame.length*1000/24000;
                node.port.postMessage({ direction: d, frame, playAtMS }, [frame.buffer]);
              } catch { finish(new Error("Invalid listener media")); fail("listener_protocol_error"); }
            };
            socket.onerror = () => { finish(new Error("Listener connection failed")); fail("listener_network_error"); };
            socket.onclose = event => { finish(new Error(event.reason || "Listener disconnected")); fail(event.reason || "listener_disconnected"); };
          });
          ensureOpen();
          if(coaching){window.addEventListener("blur",onBlur);document.addEventListener("visibilitychange",onVisibility);}
        } catch (error) { stop(); throw error; }
      },
      async startTalking() {
        ensureOpen();
        if(!coaching || !ready || !context || !socket || socket.readyState!==WebSocket.OPEN) throw new Error("Coaching session not ready");
        if(talkWanted)return;
        talkWanted=true;const generation=++talkGeneration;
        const current=()=>!closed && talkWanted && generation===talkGeneration;
        try {
          if(!captureLoaded) {
            const loaded = await loadAudioModules(app, true);
            if(!current()){loaded.dispose();return;}audioModules.push(loaded);
            await context.audioWorklet.addModule(loaded.urls[0]);captureLoaded=true;
          }
          if(!current())return;
          const stream=await beginCoachTalk({
            openMic:()=>openMicrophone(microphoneConstraints({...DEFAULT_SOFTPHONE_AUDIO_OPTIONS,...options})),
            requestStart:()=>new Promise<void>((resolve,reject)=>{
              const timeout=setTimeout(()=>{talkAck=undefined;reject(new Error("Coaching activation timed out"));},3000);
              talkAck=(ack,error)=>{if(error || ack===generation){clearTimeout(timeout);talkAck=undefined;error?reject(error):resolve();}};
              if(socket?.readyState!==WebSocket.OPEN){clearTimeout(timeout);talkAck=undefined;reject(new Error("Listener connection unavailable"));return;}
              socket.send(JSON.stringify({type:"coach.start",generation}));
            }),
            current,adopt:value=>{mic=value;value.getAudioTracks().forEach(t=>{t.onended=()=>stopTalking();});},
          });
          if(!stream||!current())return;
          capture=new AudioWorkletNode(context,"softphone-capture",{numberOfInputs:1,outputChannelCount:[1],processorOptions:{speechLeveling:false,inputGainDB:options.inputGainDB??0,highpassFilter:options.highpassFilter!==false}});
          micSource=context.createMediaStreamSource(stream);silent=context.createGain();silent.gain.value=0;micSource.connect(capture).connect(silent).connect(context.destination);
          captureChannel=new MessageChannel();let sequence=0;const resampler=new PreviewResampler();
          captureChannel.port1.onmessage=({data})=>{
            if(!current() || !talking || data?.type!=="capture" || !(data.frame instanceof Float32Array) || !context || !socket)return;
            if(!Number.isFinite(data.timestamp_ms)||context.currentTime*1000-data.timestamp_ms>150 || socket.bufferedAmount>2880 || socket.readyState!==WebSocket.OPEN)return;
            const frame=resampler.process(data.frame,data.sample_rate,24000);
            if(frame.length>0 && frame.length<=480)socket.send(encodeCoachingFrame(frame,generation,sequence++,data.timestamp_ms));
          };
          captureChannel.port1.start();capture.port.postMessage({type:"transport",port:captureChannel.port2},[captureChannel.port2]);
          talking=true;callbacks.onTalking?.(true);
          keepalive=setInterval(()=>{ if(current() && socket?.readyState===WebSocket.OPEN)socket.send(JSON.stringify({type:"coach.keepalive",generation})); },1000);
        } catch(error) { if(current()){stopTalking();throw error;} }
      },
      stopTalking,
      stop,
      setOutputVolume(value) { if (!Number.isFinite(value) || value < 0 || value > 1) throw new RangeError("Listener volume must be 0–1"); volume = value; if (gain) gain.gain.value = value; },
    };
  } };
}
