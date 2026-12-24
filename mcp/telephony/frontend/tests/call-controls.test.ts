import { expect, test } from "bun:test";
import { AptevaClient } from "@apteva/web-sdk";
import { telephonyExtension } from "../src/client";
import type { SoftphoneCallbacks } from "../../ui/softphone-audio";

function deferred() { let resolve!: () => void; const promise = new Promise<void>(r => { resolve = r; }); return { promise, resolve }; }

/** An answered call whose hold, transfer and media renewal wait for the test. */
async function fixture(options: { pollIntervalMs?: number; status?: () => Response | undefined } = {}) {
  let sessions = 0, callbacks!: SoftphoneCallbacks;
  const control = deferred(), attach = deferred();
  const session = () => ({ call_id: "call-1", media_url: `/api/apps/telephony/_install/42/softphone/media/call-1/s${++sessions}`, session_token: `s${sessions}`, session_generation: `session-${sessions}` });
  const call = { id: "call-1", direction: "inbound", status: "in-progress", peer_kind: "human" };
  const sdk = new AptevaClient({ baseURL: "https://gateway.example", accessToken: "token", fetch: (async (url: any) => {
    const path = new URL(String(url)).pathname;
    if (path.includes("/hold")) { await control.promise; return Response.json({ call_id: "call-1", hold_state: "held", recording_state: "off" }); }
    if (path.includes("/resume")) return Response.json({ call_id: "call-1", hold_state: "active", recording_state: "off" });
    if (path.includes("/transfer")) { await control.promise; return Response.json({ transfer: { id: "transfer-1", status: "ringing" } }); }
    if (path.includes("/softphone/answer/")) return Response.json(session());
    if (path.includes("/softphone/attach/")) { await attach.promise; return Response.json(session()); }
    if (path.endsWith("/calls")) return options.status?.() ?? Response.json({ calls: [call] });
    return Response.json({});
  }) as any });
  const phone = sdk.use(telephonyExtension, { projectId: "p1", installId: 42 }).createSoftphone({
    pollIntervalMs: options.pollIntervalMs ?? 0,
    audioRuntime: { async preflight() {}, create(value) {
      callbacks = value;
      return { async start() { value.onState?.("live"); }, stop() {}, setMuted() {}, sendDTMF() {}, setOutputVolume() {} };
    } },
  });
  phone.observeCalls([{ ...call, status: "pending", answerable: true } as any]);
  await phone.answer("call-1");
  const renewMedia = async () => { const renewed = callbacks.refreshMediaURL!(); await Bun.sleep(5); return { renewed, finish: async () => { attach.resolve(); await renewed; } }; };
  return { phone, renewMedia, finishControl: control.resolve };
}

test("holding a call while its audio session is replaced leaves the controls usable", async () => {
  const f = await fixture();
  const renewal = await f.renewMedia();
  const hold = f.phone.hold();
  await renewal.finish();
  f.finishControl();
  await hold;
  expect(f.phone.getSnapshot()).toMatchObject({ busy: false, holdState: "held" });
  await f.phone.resume();
  expect(f.phone.getSnapshot()).toMatchObject({ busy: false, holdState: "active" });
  f.phone.dispose();
});

test("a transfer started while the audio session is replaced is shown", async () => {
  const f = await fixture();
  const renewal = await f.renewMedia();
  const transfer = f.phone.transfer("target-1");
  await renewal.finish();
  f.finishControl();
  await transfer;
  expect(f.phone.getSnapshot().transfer).toMatchObject({ id: "transfer-1" });
  f.phone.dispose();
});

test("a failed status read stops being shown after the next good one", async () => {
  let reads = 0;
  const f = await fixture({ pollIntervalMs: 100, status: () => ++reads === 1 ? new Response("bad gateway", { status: 502 }) : undefined });
  const seen: Array<string | undefined> = [];
  f.phone.subscribe(value => { if (seen.at(-1) !== value.detail) seen.push(value.detail); });
  for (let i = 0; i < 200 && reads < 3; i++) await Bun.sleep(10);
  expect(seen.some(detail => detail?.startsWith("Call status unavailable"))).toBe(true);
  expect(f.phone.getSnapshot().detail).toBeUndefined();
  f.phone.dispose();
});
