import { expect, test } from "bun:test";
import { initialRestoreTarget, isEligibleTarget, parseRetention, restoreConnectionDropped, runsPollInterval } from "./backupForm";

test("retention rejects an empty field instead of keeping every backup", () => {
  expect(parseRetention("")).toBeNull();
  expect(parseRetention("  ")).toBeNull();
  expect(parseRetention("-1")).toBeNull();
  expect(parseRetention("2.5")).toBeNull();
  expect(parseRetention("0")).toBe(0);
  expect(parseRetention(" 30 ")).toBe(30);
});

test("dropped restore connections are told apart from restore errors", () => {
  expect(restoreConnectionDropped(new TypeError("Failed to fetch"))).toBe(true);
  expect(restoreConnectionDropped(new Error("504: Gateway Timeout"))).toBe(true);
  expect(restoreConnectionDropped(new Error("502"))).toBe(true);
  expect(restoreConnectionDropped(new Error("400: restore target already exists"))).toBe(false);
  expect(restoreConnectionDropped(new Error("500: backup integrity check failed"))).toBe(false);
});

test("restore target preselects only a host the dropdown shows", () => {
  const instances = [{ id: 41, eligible: false }, { id: 42, eligible: true }];
  expect(initialRestoreTarget("41", instances)).toBe("");
  expect(initialRestoreTarget("42", instances)).toBe("42");
  expect(initialRestoreTarget(undefined, instances)).toBe("");
  expect(isEligibleTarget("41", instances)).toBe(false);
  expect(isEligibleTarget("42", instances)).toBe(true);
  expect(isEligibleTarget("", instances)).toBe(false);
});

test("history polls fast only while a run is active", () => {
  expect(runsPollInterval(["success", "failed"])).toBe(60_000);
  expect(runsPollInterval(["success", "running"])).toBe(15_000);
  expect(runsPollInterval(["queued"])).toBe(15_000);
});
