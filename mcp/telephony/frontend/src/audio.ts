import type { MediaSessionEvent } from "./media-lease";
import { loadAudioWorklet, SoftphoneSession, MicrophoneTestSession, DEFAULT_SOFTPHONE_AUDIO_OPTIONS, microphoneConstraints, type SoftphoneAudioOptions, type SoftphoneCallbacks } from "../../ui/softphone-audio";
import type { AppHandle } from "@apteva/web-sdk";
import { embeddedAudioModules, loadAudioModules, type AudioModules } from "./audio-assets";
import { selectableAudio, WebRTCAudioConnection } from "./webrtc-audio";
import { measureAudioSetup } from "../../ui/audio-setup";
import { AudioPreparation, type PreparedAudioDevices } from "../../ui/audio-preparation";

export interface MicrophoneDevice { deviceId: string; label: string }
export interface MicrophonePreview {
  start(options?: Partial<SoftphoneAudioOptions>): Promise<void>;
  stop(): Promise<void>;
}

/** Enumerates inputs without opening the microphone or requesting permission. */
export async function listMicrophones(): Promise<MicrophoneDevice[]> {
  const devices = await navigator.mediaDevices.enumerateDevices();
  return devices.filter(device => device.kind === "audioinput").map((device, index) => ({
    deviceId: device.deviceId, label: device.label || `Microphone ${index + 1}`,
  }));
}

/** Local meter using the call capture pipeline; no recording, carrier, or socket. */
export function createMicrophonePreview(onLevel?: (level: number) => void, app?: AppHandle): MicrophonePreview {
  const session = new MicrophoneTestSession(onLevel, false);
  let modules: AudioModules | undefined;
  let used = false;
  let stopping: Promise<void> | undefined;
  const stop = () => {
    used = true;
    return stopping ??= (async () => {
      try { await session.cancel(); }
      finally {
        modules?.dispose();
        modules = undefined;
      }
    })();
  };
  return {
    async start(options = {}) {
      if (used) throw new Error("Microphone preview is already used");
      used = true;
      try {
        modules = app ? await loadAudioModules(app, true) : embeddedAudioModules(true);
        if (stopping) { modules.dispose(); modules = undefined; throw new Error("Microphone preview was cancelled"); }
        await session.start(modules.urls[0], { ...DEFAULT_SOFTPHONE_AUDIO_OPTIONS, ...options });
      }
      catch (error) { await stop(); throw error; }
    },
    stop,
  };
}

export interface AudioConnection {
  start(url: string, options: SoftphoneAudioOptions): Promise<void>;
  /** Opens the transport while a call rings, without devices. A later start()
   * attaches the devices to it once the answer has claimed the call. */
  standby?(url: string, options: SoftphoneAudioOptions): Promise<void>;
  /** True while a ring-time connection is still open and waiting. */
  standing?(): boolean;
  stop(): void;
  recordSessionEvent?(event: MediaSessionEvent): void;
  setMuted(muted: boolean): void;
  sendDTMF(digits: string): void;
  setOutputVolume(volume: number): void;
  /** Optional locally synthesized ringback; runtimes without audio output may omit it. */
  startRingback?(country?: string): void;
  stopRingback?(): void;
}
export interface AudioRuntime {
  beginPickup?(report: import("../../ui/pickup-speech").PickupReporter): void;
  discardPickup?(): void;
  preflight(options: SoftphoneAudioOptions, emit?: (event: MediaSessionEvent) => void): Promise<void>;
  /** Releases preparation not handed to a transport. */
  cancelPreparation?(): void;
  isPrepared?():boolean;
  /** Must complete confirmed output playback and the warning window; never send to capture. */
  playAutoAnswerWarning?(options:SoftphoneAudioOptions,windowMs:number,signal:AbortSignal):Promise<void>;
  /** Prepares immutable assets without opening devices or replacing live audio. */
  prepare?(options: SoftphoneAudioOptions, emit?: (event: MediaSessionEvent) => void): Promise<void>;
  create(callbacks: SoftphoneCallbacks): AudioConnection;
}

/** Source strings are inside the integrity-checked client bundle, not fetched separately. */
function createWebSocketAudio(app: AppHandle | undefined, takePrepared: () => PreparedAudioDevices | undefined): Pick<AudioRuntime,"create"> { return {
  create(callbacks) {
    const session = new SoftphoneSession(callbacks);
    let modules: AudioModules | undefined;
    let stopped = false;
    const stop = () => {
      stopped = true;
      try { session.stop(); }
      finally { modules?.dispose(); modules = undefined; }
    };
    return {
      async start(url, options) {
        try {
          modules = await measureAudioSetup("audio_assets", event => session.recordSessionEvent(event), () => app ? loadAudioModules(app) : Promise.resolve(embeddedAudioModules()));
          if (stopped) throw new Error("Audio session was cancelled");
          await session.start(url, modules.urls[0], modules.urls[1], options, takePrepared());
        } catch (error) { stop(); throw error; }
      },
      stop,
      recordSessionEvent: event => session.recordSessionEvent(event),
      setMuted: value => session.setMuted(value),
      sendDTMF: digits => session.sendDTMF(digits),
      setOutputVolume: value => session.setOutputVolume(value),
      startRingback: country => session.startRingback(country),
      stopRingback: () => session.stopRingback(),
    };
  },
}; }

export function createBrowserAudio(app?: AppHandle): AudioRuntime {
  let preparation: AudioPreparation | undefined;
  const cancelPreparation = () => { preparation?.cancel(); preparation = undefined; };
  const takeDevices = () => {
    if (!preparation) return undefined;
    const devices = preparation.take(); preparation = undefined; return devices;
  };

  return {
    async preflight(options, emit) {
      cancelPreparation();
      const pending = new AudioPreparation(microphoneConstraints(options),
        options.mediaTransport === "webrtc" || options.mediaTransport === "auto"
          ? {latencyHint:"interactive"} : {sampleRate:24000,latencyHint:"interactive"}, emit, async context => {
          // Register the verified worklet while the microphone opens. The
          // context transfers once, whether the transport is fresh or parked.
          const rtc = options.mediaTransport === "webrtc" || options.mediaTransport === "auto";
          const modules = await measureAudioSetup("audio_assets_prepare", emit, () =>
            app ? loadAudioModules(app, rtc) : Promise.resolve(embeddedAudioModules(rtc)));
          try {
            await measureAudioSetup("audio_worklet", emit, () => loadAudioWorklet(context, modules.urls[0]));
          } finally { modules.dispose(); }
        });
      preparation = pending;
      try { await pending.ready; }
      catch (error) { pending.cancel(); if (preparation === pending) preparation = undefined; throw error; }
    },
    cancelPreparation,
    beginPickup: report => preparation?.beginPickup(report),
    discardPickup: () => preparation?.discardPickup(),
    isPrepared:()=>preparation?.isReady()??false,
    async playAutoAnswerWarning(options,windowMs,signal){
      if(!preparation)throw Error("Audio preparation is unavailable");
      await preparation.playWarning(options,windowMs,signal);
    },
    prepare: (options, emit) => prepareAudioAssets(app, options, emit),
    create(callbacks) {
      // Until selection succeeds, a failed RTC attempt may hand the same
      // microphone to PCM. Never share it across connections or recovery.
      let pending: PreparedAudioDevices | undefined;
      const takePrepared = () => {
        if (pending) return pending;
        const devices = takeDevices();
        if (devices?.pickup) pending = devices;
        return devices;
      };
      const websocket = createWebSocketAudio(app, takePrepared);
      const selected = selectableAudio(callbacks, () => websocket.create(callbacks), () => {
        const connection = new WebRTCAudioConnection(callbacks);
        let modules: AudioModules | undefined, stopped = false;
        return {
          async start(url, options) {
            try {
              modules = await measureAudioSetup("audio_assets", event => connection.recordSessionEvent(event), () => app ? loadAudioModules(app, true) : Promise.resolve(embeddedAudioModules(true)));
              if (stopped) throw new Error("Audio session cancelled");
              await connection.start(url, options, modules.urls[0], takePrepared());
            } catch (error) { connection.stop(); modules?.dispose(); modules=undefined; throw error; }
          },
          async standby(url, options) {
            if (stopped) throw new Error("Audio session cancelled");
            await connection.standby(url, options);
          },
          standing: () => connection.standing(),
          stop() { stopped=true; connection.stop(); modules?.dispose(); modules=undefined; },
          setMuted:value=>connection.setMuted(value), sendDTMF:digits=>connection.sendDTMF(digits),
          setOutputVolume:value=>connection.setOutputVolume(value), recordSessionEvent:event=>connection.recordSessionEvent(event),
          startRingback:country=>connection.startRingback(country), stopRingback:()=>connection.stopRingback(),
        };
      });
      const release = () => {
        const devices = pending;
        pending = undefined;
        devices?.pickup?.close();
        devices?.stream.getTracks().forEach(track => track.stop());
        if (devices) void devices.context.close().catch(() => {});
      };
      return {
        ...selected,
        async start(url, options) {
          try {
            await selected.start(url, options);
            if (pending?.pickup) pending.pickup.committed = true;
            pending = undefined;
          } finally { release(); }
        },
        stop() { selected.stop(); release(); },
        setMuted(value) {
          if (value) pending?.pickup?.discard();
          selected.setMuted(value);
        },
      };
    },
  };
}

async function prepareAudioAssets(app: AppHandle | undefined, options: SoftphoneAudioOptions, emit?: (event: MediaSessionEvent) => void): Promise<void> {
  // External hosts already have the verified source in the loaded client.
  // Preparing blobs here would create/revoke URLs without warming a network.
  if (!app || typeof location === "undefined" || new URL(app.mcpURL(), location.href).origin !== location.origin) return;
  await measureAudioSetup("audio_assets_prepare", emit, async () => {
    const modules = await loadAudioModules(app, options.mediaTransport === "webrtc" || options.mediaTransport === "auto");
    modules.dispose();
  });
}
