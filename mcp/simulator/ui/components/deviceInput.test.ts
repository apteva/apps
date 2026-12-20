import { afterEach, expect, mock, test } from "bun:test";
import { sendDeviceInput, type DeviceInput } from "./deviceInput";

const inputUrl = "/api/sims/phone/input?project_id=gaming";
const tap = { kind: "tap", x: 0.25, y: 0.75 } as const;
const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function mockHTTP(response = new Response("{}")) {
  const post = mock(async (_url: string, _init: RequestInit) => response);
  globalThis.fetch = post as unknown as typeof fetch;
  return post;
}

test("all live inputs share the open socket even with an HTTP endpoint", async () => {
  const post = mockHTTP();
  const messages: string[] = [];
  const socket = { readyState: WebSocket.OPEN, send: (data: unknown) => messages.push(String(data)) };
  const events: DeviceInput[] = [
    tap,
    { kind: "swipe", x: 0, y: 0, x2: 1, y2: 1, ms: 175 },
    { kind: "key", key: "HOME" },
    { kind: "text", text: "Odd Bloom" },
  ];
  for (const payload of events) await sendDeviceInput(socket, inputUrl, payload);
  expect(messages.map((data) => JSON.parse(data))).toEqual(events.map((event) => ({ type: "input", ...event })));
  expect(post).not.toHaveBeenCalled();
});

test("HTTP preserves the project URL and input shape before readiness or during reconnect", async () => {
  const post = mockHTTP();
  const send = mock(() => {});
  for (const state of [null, WebSocket.CONNECTING, WebSocket.CLOSING, WebSocket.CLOSED]) {
    await sendDeviceInput(state === null ? null : { readyState: state, send }, inputUrl, tap);
  }
  expect(send).not.toHaveBeenCalled();
  expect(post).toHaveBeenCalledTimes(4);
  expect(post).toHaveBeenCalledWith(inputUrl, {
    method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" },
    body: JSON.stringify(tap),
  });
});

test("only a synchronous failure to queue can fall back to HTTP", async () => {
  const post = mockHTTP();
  const socket = { readyState: WebSocket.OPEN, send() { throw new Error("not queued"); } };
  await sendDeviceInput(socket, inputUrl, tap);
  await expect(sendDeviceInput(socket, undefined, tap)).rejects.toThrow("not queued");
  expect(post).toHaveBeenCalledTimes(1);
});

test("surface HTTP and disconnected errors without replaying input", async () => {
  const post = mockHTTP(Response.json({ error: "device stopped" }, { status: 409 }));
  await expect(sendDeviceInput(null, inputUrl, tap)).rejects.toThrow("device stopped");
  await expect(sendDeviceInput(null, undefined, tap)).rejects.toThrow("unavailable");
  expect(post).toHaveBeenCalledTimes(1);
});
