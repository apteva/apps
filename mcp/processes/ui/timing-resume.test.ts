import { expect, test } from "bun:test";
import { resumeAt, timingLabel } from "./Timing";

const now = Date.parse("2026-11-30T09:00:00Z");

test("a step waiting on a Processes timer shows when it resumes", () => {
  const step = { state: "waiting", wait: { kind: "timer", wake_at: "2026-11-30T09:20:00Z" } };
  expect(resumeAt(step)).toBe("2026-11-30T09:20:00Z");
  expect(timingLabel(step, now)).toBe("Resumes in 20 min");
  expect(timingLabel({ state: "waiting", wake_at: "2026-11-30T11:30:00Z" }, now)).toBe("Resumes in 3 hr");
  expect(timingLabel({ state: "waiting", wake_at: "2026-11-30T08:59:00Z" }, now)).toBe("Resuming");
});

test("other waits and running steps keep their existing labels", () => {
  expect(resumeAt({ state: "waiting", wait: { kind: "approval" } })).toBe("");
  expect(resumeAt({ state: "running", wait: { kind: "timer", wake_at: "2026-11-30T09:20:00Z" } })).toBe("");
  expect(timingLabel({ state: "running", due_at: "2026-11-30T09:30:00Z" }, now)).toBe("Due in 30 min");
});
