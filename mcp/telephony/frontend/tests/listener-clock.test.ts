import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { ListenerClock } from "../src/listener-audio";

/** Seconds heard in each minute of a listened call: one direction, 20 ms frames,
 * the real worklet, `delayAt` ms of extra transit and a drifting server clock. */
function listen(minutes: number, delayAt: (second: number) => number, ppm = 0) {
  let Processor: any;
  const context: any = { sampleRate: 24_000, currentTime: 0, Float32Array, AudioWorkletProcessor: class { port = { onmessage: undefined as any, postMessage() {} }; }, registerProcessor(_name: string, ctor: any) { Processor = ctor; } };
  vm.runInNewContext(readFileSync(new URL("../../ui/listener-worklet.js", import.meta.url), "utf8"), context);
  const processor = new Processor({ processorOptions: {} }), clock = new ListenerClock(60);
  const travelling: Array<{ at: number; timestamp: number }> = [], heard: number[] = [], out = [[new Float32Array(120)]];
  for (let ms = 0, before = 0; ms < minutes * 60_000; ms += 5) {
    context.currentTime = ms / 1000;
    if (ms % 20 === 0) travelling.push({ at: Math.max(ms + 20 + delayAt(ms / 1000), travelling.at(-1)?.at ?? 0), timestamp: Math.round(ms * (1 + ppm / 1e6)) });
    while (travelling.length && travelling[0].at <= ms) {
      const playAtMS = clock.schedule(travelling.shift()!.timestamp, ms, ms);
      if (playAtMS !== undefined) processor.port.onmessage({ data: { direction: 0, frame: new Float32Array(480).fill(0.5), playAtMS } });
    }
    processor.process([], out);
    if ((ms + 5) % 60_000 === 0) { heard.push(Math.round(processor.played[0] / 24_000 - before)); before = processor.played[0] / 24_000; }
  }
  return heard;
}

for (const extra of [60, 100, 400]) test(`listening survives a lasting ${extra} ms increase in delay`, () => {
  const [before, during, after] = listen(3, second => second >= 60 ? extra : 0);
  expect(before).toBeGreaterThanOrEqual(59);
  expect(during).toBeGreaterThanOrEqual(58);
  expect(after).toBe(60);
});
test("listening returns to its usual delay after the network recovers", () => {
  const heard = listen(3, second => second >= 60 && second < 90 ? 100 : 0);
  expect(Math.min(...heard)).toBeGreaterThanOrEqual(57);
});
for (const ppm of [-100, 100]) test(`twenty minutes of listening survive a server clock ${ppm} ppm off`, () => {
  expect(Math.min(...listen(20, () => 0, ppm))).toBeGreaterThanOrEqual(58);
}, 30000);
test("network backlog that is still draining is never played late", () => {
  const clock = new ListenerClock(60);
  for (let i = 0; i < 100; i++) expect(clock.schedule(i * 20, i * 20, i * 20)).toBe(i * 20 + 60);
  // Two seconds of audio arrive in 0.8 s after a stall.
  const played: number[] = [];
  for (let i = 100; i < 200; i++) { const now = 4000 + (i - 100) * 8, at = clock.schedule(i * 20, now, now); if (at !== undefined) played.push(at - now); }
  expect(Math.min(...played)).toBeGreaterThan(-141);
  expect(clock.schedule(4800, 4800, 4800)).toBe(4860);
});
