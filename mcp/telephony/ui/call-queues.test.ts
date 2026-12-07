import { expect, test } from "bun:test";
import { formatPercent, formatWait, queueFormFrom, queueSettingsFrom, queueStepDefaults, type CallQueue } from "./CallQueues";

const queue = (settings: Partial<CallQueue["settings"]>): CallQueue => ({
  id: "support", name: "Support", enabled: true,
  settings: { entry_message: {}, music: {}, periodic_message: {}, max_wait_seconds: 300, max_callers: 50, ...settings },
});

test("queue settings survive the form unchanged", () => {
  for (const settings of [
    { entry_message: { text: "Please hold." }, music: { url: "https://example.com/m.mp3" }, periodic_message: { every_seconds: 30, text: "Still there.", announce_position: true, position_text: "Number {position}." }, max_wait_seconds: 120, max_callers: 5, voice: "Polly.Celine", language: "fr-FR" },
    { entry_message: { storage_file_id: 7 }, music: { storage_file_id: 9 }, periodic_message: { every_seconds: 60, storage_file_id: 8 }, max_wait_seconds: 600, max_callers: 10 },
    { entry_message: {}, music: { off: true }, periodic_message: {}, max_wait_seconds: 60, max_callers: 1 },
    { entry_message: {}, music: {}, periodic_message: { every_seconds: 45, announce_position: true, position_text: "You are number {position} in line." }, max_wait_seconds: 300, max_callers: 50 },
  ]) {
    expect(queueSettingsFrom(queueFormFrom(queue(settings)))).toEqual(settings);
  }
});

test("blank voice, language and messages are left out", () => {
  const form = { ...queueFormFrom(queue({ entry_message: { text: "Hi" } })), entryKind: "none" as const, voice: "  ", language: "" };
  const settings = queueSettingsFrom(form);
  expect(settings.entry_message).toEqual({});
  expect("voice" in settings).toBe(false);
  expect("language" in settings).toBe(false);
});

test("waits and percentages read naturally", () => {
  expect(formatWait(0)).toBe("0s");
  expect(formatWait(59.4)).toBe("59s");
  expect(formatWait(61)).toBe("1m 01s");
  expect(formatWait(-3)).toBe("0s");
  // The server sends percentages already multiplied by 100.
  expect(formatPercent(14.3)).toBe("14%");
  expect(formatPercent(100)).toBe("100%");
});

test("a new queue step points at the first queue and has no branches yet", () => {
  const step = queueStepDefaults([queue({}), { ...queue({}), id: "sales" }]);
  expect(step.config.queue_id).toBe("support");
  expect(step.config.selection).toBe("decision");
  expect(step.branches).toEqual({ timeout: "", full: "" });
  expect(queueStepDefaults([]).config.queue_id).toBe("");
});
