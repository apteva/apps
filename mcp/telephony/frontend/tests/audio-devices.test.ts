import { expect, test } from "bun:test";
import { DEFAULT_SOFTPHONE_AUDIO_OPTIONS, SoftphoneSession } from "../../ui/softphone-audio";
import { openMicrophone, selectOutput } from "../../ui/audio-devices";
import { createListenerRTC } from "../src/listener-webrtc";
import { WebRTCAudioConnection } from "../src/webrtc-audio";
import { completeSetup, FakePeer, FakeSocket, installFakeBrowser, settle } from "./rtc-fake-browser";

const named = (name: string) => Object.assign(new Error(name), { name });
/** Devices by ID; "" is the system default. A missing chosen device is refused as browsers do. */
function devices(connected: Set<string>) {
  const asked: string[] = [], tracks: any[] = [];
  (navigator.mediaDevices as any).getUserMedia = async ({ audio }: any) => {
    const id = audio.deviceId?.exact ?? "";
    asked.push(id);
    if (!connected.has(id)) throw named(id ? "OverconstrainedError" : "NotFoundError");
    const track: any = { readyState: "live", muted: false, enabled: true, stop() {}, getSettings: () => ({ deviceId: id || "default" }) };
    tracks.push(track);
    return { getTracks: () => [track], getAudioTracks: () => [track] };
  };
  return { asked, unplug(id: string) { connected.delete(id); const track = tracks.at(-1); track.readyState = "ended"; track.onended(); } };
}
const options = { ...DEFAULT_SOFTPHONE_AUDIO_OPTIONS, mediaTransport: "webrtc" as const, inputDeviceId: "headset", outputDeviceId: "headset-out" };

test("a headset unplugged during a WebRTC call continues on the default microphone", async () => {
  const restore = installFakeBrowser();
  try {
    const mics = devices(new Set(["", "headset"])), states: string[] = [], notices: string[] = [];
    const audio = new WebRTCAudioConnection({ onState: state => states.push(state), onNotice: detail => notices.push(detail), refreshMediaURL: async () => "wss://example.test/softphone/media/id/b" });
    const started = audio.start("wss://example.test/softphone/media/id/a", options, "worklet.js");
    await settle(); await completeSetup(FakeSocket.instances[0], 0); await started;
    expect(notices).toEqual([]);
    mics.unplug("headset");
    await settle(); await completeSetup(FakeSocket.instances[1], 1); await settle();
    expect(mics.asked).toEqual(["headset", "headset", ""]);
    expect(states.at(-1)).toBe("live"); expect(states).not.toContain("error");
    expect(notices).toEqual(["The selected microphone is not connected. Using the default microphone."]);
    audio.stop();
  } finally { restore(); }
});

test("a headset unplugged during a WebSocket call asks the controller to recover", async () => {
  const restore = installFakeBrowser();
  try {
    const mics = devices(new Set(["", "headset"])), failures: any[] = [];
    const session = new SoftphoneSession({ onState: (state, _detail, failure) => { if (state === "error") failures.push(failure); } });
    void session.start("wss://example.test/media", "worklet.js", "worker.js", options).catch(() => {});
    await settle(2);
    mics.unplug("headset");
    expect(failures).toEqual([{ recoverable: true }]);
  } finally { restore(); }
});

test("no microphone at all, or a refused permission, is still an error", async () => {
  const restore = installFakeBrowser();
  try {
    devices(new Set());
    await expect(openMicrophone({ deviceId: { exact: "headset" } })).rejects.toMatchObject({ name: "NotFoundError" });
    let asked = 0;
    (navigator.mediaDevices as any).getUserMedia = async () => { asked++; throw named("NotAllowedError"); };
    await expect(openMicrophone({ deviceId: { exact: "headset" } })).rejects.toMatchObject({ name: "NotAllowedError" });
    expect(asked).toBe(1);
  } finally { restore(); }
});

test("a missing speaker keeps the call and the listener on the default speaker", async () => {
  const restore = installFakeBrowser();
  try {
    const Base = globalThis.AudioContext as any;
    (globalThis as any).AudioContext = class extends Base { async setSinkId() { throw named("NotFoundError"); } };
    devices(new Set(["", "headset"]));
    const notices: string[] = [];
    const audio = new WebRTCAudioConnection({ onNotice: detail => notices.push(detail) });
    const started = audio.start("wss://example.test/softphone/media/id/a", options, "worklet.js");
    await settle(); await completeSetup(FakeSocket.instances[0], 0); await started;
    expect(notices).toEqual(["The selected speaker is not available. Using the default speaker."]);
    audio.stop();
    const listener = createListenerRTC({} as any, { outputDeviceId: "headset-out" }).create({ onReady() {}, onClose() {} });
    void listener.start("wss://example.test/listen").catch(() => {});
    await settle();
    expect(FakeSocket.instances).toHaveLength(2);
    expect(await selectOutput(new AudioContext(), undefined)).toBeUndefined();
    expect(FakePeer.instances).toHaveLength(1);
  } finally { restore(); }
});
