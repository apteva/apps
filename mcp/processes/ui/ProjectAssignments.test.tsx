import { expect, test } from "bun:test";
import { eventTitle, scheduleTitle } from "./ProjectAssignments";

test("eventTitle turns topics into readable names", () => {
  expect(eventTitle("conversation.message.received")).toBe("Conversation message received");
  expect(eventTitle("contact.channel.deliverability_changed")).toBe("Contact channel deliverability changed");
  expect(eventTitle("opportunity.*")).toBe("Any opportunity event");
});

test("scheduleTitle describes common cron and interval schedules", () => {
  const cron = (c: string) => scheduleTitle({ kind: "cron", cron: c, timezone: "Europe/Madrid" });
  expect(cron("0 9 * * 1")).toBe("Every Monday at 09:00");
  expect(cron("30 9 * * *")).toBe("Every day at 09:30");
  expect(cron("0 18 * * 1-5")).toBe("Every weekday at 18:00");
  expect(cron("15 9-23 * * *")).toBe("Hourly at :15, 09:15–23:15");
  expect(cron("0 8 1 * *")).toBe("Monthly on day 1 at 08:00");
  expect(cron("*/5 * * * *")).toBe("*/5 * * * *");
  expect(scheduleTitle({ kind: "interval", every: "2h" })).toBe("Every 2 hours");
  expect(scheduleTitle({ kind: "interval", every: "1d" })).toBe("Every day");
});

import { groupBySop, groupSummary, type ProjectAssignment } from "./ProjectAssignments";

const pa = (id: string, process: string, extra: Partial<ProjectAssignment> = {}) =>
  ({ id, process_id: process, process_name: process.toUpperCase(), name: id, status: "active", owner_agent_id: 1, run_count: 1, ongoing_count: 0, follow_latest: true, procedure_version: 1, process_version: 1, process_status: "active", parameters: {}, revision: 1, sync_pending: false, sync_error: "", ...extra }) as ProjectAssignment;

test("groupBySop keeps first-appearance order and collects each SOP's assignments", () => {
  const g = groupBySop([pa("a", "p1"), pa("b", "p2"), pa("c", "p1")]);
  expect(g.map((x) => [x.processID, x.items.map((i) => i.id)])).toEqual([["p1", ["a", "c"]], ["p2", ["b"]]]);
});

test("groupSummary totals runs and picks the soonest next and latest last run", () => {
  const s = groupSummary({ processID: "p", name: "P", items: [
    pa("a", "p", { run_count: 4, blocked_count: 2, next_run_at: "2026-12-14T08:00:00Z", schedule: { kind: "cron", cron: "0 9 * * 1" } as any, last_run_id: "r1", last_run_at: "2026-11-09T08:00:00Z", owner_agent_id: 2 }),
    pa("b", "p", { run_count: 1, ongoing_count: 1, next_run_at: "2026-12-09T04:00:00Z", schedule: { kind: "cron", cron: "0 5 * * *" } as any, last_run_id: "r2", last_run_at: "2026-12-08T08:00:00Z" }),
    pa("c", "p", { status: "paused", next_run_at: "2026-12-08T00:00:00Z" }),
  ] });
  expect([s.active, s.runs, s.ongoing, s.blocked, s.scheduled, s.next, s.last?.last_run_id, s.owners]).toEqual([2, 6, 1, 2, 2, "2026-12-09T04:00:00Z", "r2", [2, 1]]);
});
