import {expect, test} from "bun:test";
import {pollQueueResource} from "./queue-refresh";

test("queue polling never overlaps, cancels hidden requests and resumes once", async () => {
  const page = Object.assign(new EventTarget(), {hidden:false});
  const signals: AbortSignal[] = [];
  const stop = pollQueueResource(signal => {
    signals.push(signal);
    return new Promise<void>(resolve => signal.addEventListener("abort",()=>resolve(),{once:true}));
  },1,page);
  try {
    await Bun.sleep(10);
    expect(signals).toHaveLength(1);
    page.hidden=true;
    page.dispatchEvent(new Event("visibilitychange"));
    expect(signals[0].aborted).toBe(true);
    await Bun.sleep(10);
    expect(signals).toHaveLength(1);
    page.hidden=false;
    page.dispatchEvent(new Event("visibilitychange"));
    expect(signals).toHaveLength(2);
  } finally { stop(); }
  expect(signals[1].aborted).toBe(true);
  await Bun.sleep(10);
  expect(signals).toHaveLength(2);
});
