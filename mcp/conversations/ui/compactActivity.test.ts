import { expect, test } from "bun:test";
import { compactFocusTool, compactWorkRuns, resolveActivityDisplay, resolveCompactOptions, activityDisplayChoice, DEFAULT_COMPACT_ACTIVITY } from "../frontend/src/compactActivityModel";
import { activityDisplay, compactActivity, activityWidgetSettings } from "../frontend/src/agentConversations";
import type { ChatTimelineItem, ToolActivity } from "../frontend/src/toolActivityModel";

const tool = (id: string, agentId = 41, state: ToolActivity["state"] = "done", startedAt = 1): ToolActivity =>
  ({ id, agentId, threadId: "main", name: "web_search", reason: id, state, startedAt }) as ToolActivity;
const msg = (key: string, role: "user" | "agent", agent_id = 41): ChatTimelineItem =>
  ({ kind: "message", key, ts: 0, endTs: 0, compactBefore: false, message: { id: 1, conversation_id: "a", role, agent_id, content: key, components: [], created_at: "" } }) as unknown as ChatTimelineItem;
const group = (key: string, tools: ToolActivity[], title?: string): ChatTimelineItem =>
  ({ kind: "toolGroup", key, ts: 0, endTs: 0, tools, parallel: false, heading: title ? { id: key, agentId: tools[0]!.agentId, threadId: "main", title, status: "open", startedAt: 0 } : undefined }) as ChatTimelineItem;

test("the first level that chooses wins, and auto is compact for public chats", () => {
  expect(resolveActivityDisplay({})).toBe("detailed");
  expect(resolveActivityDisplay({ install: "compact" })).toBe("compact");
  expect(resolveActivityDisplay({ install: "auto", audience: "public" })).toBe("compact");
  expect(resolveActivityDisplay({ install: "auto", audience: "operator" })).toBe("detailed");
  expect(resolveActivityDisplay({ install: "compact", conversation: "detailed" })).toBe("detailed");
  expect(resolveActivityDisplay({ install: "detailed", conversation: "compact" })).toBe("compact");
  expect(resolveActivityDisplay({ choice: "detailed", conversation: "compact", install: "compact" })).toBe("detailed");
  expect(resolveActivityDisplay({ choice: "default", conversation: "", install: "auto", audience: "public" })).toBe("compact");
  expect(activityDisplayChoice("compact")).toBe("compact");
  expect(activityDisplayChoice("bogus")).toBe("default");
});

test("compact options take the install's, then the embed's fields", () => {
  expect(resolveCompactOptions()).toEqual(DEFAULT_COMPACT_ACTIVITY);
  const install = { display: "compact" as const, icon: "agent" as const, label: "title" as const, after_reply: "steps" as const, expandable: false };
  expect(resolveCompactOptions(install)).toEqual({ icon: "agent", label: "title", afterReply: "steps", expandable: false });
  expect(resolveCompactOptions(install, { icon: "none", expandable: true })).toEqual({ icon: "none", label: "title", afterReply: "steps", expandable: true });
  expect(resolveCompactOptions(install, { icon: "bogus" as never })).toMatchObject({ icon: "agent" });
});

test("widget settings and React props map to the same fields", () => {
  expect(activityDisplay({ activity_display: "compact" })).toBe("compact");
  expect(activityDisplay({})).toBe("default");
  expect(compactActivity({ compact_icon: "none", compact_after_reply: "work" })).toEqual({ icon: "none", afterReply: "work" });
  expect(compactActivity(activityWidgetSettings("compact", { label: "title", expandable: false }))).toEqual({ label: "title", expandable: false });
});

test("work folds into one run per stretch, with the reply that follows it", () => {
  const timeline = [
    msg("u1", "user"),
    msg("ack", "agent"),
    group("g1", [tool("a")], "Checking today's news"),
    group("g2", [tool("b"), tool("c")]),
    msg("reply", "agent"),
    group("g3", [tool("d")]),
    msg("u2", "user"),
  ];
  const { runs, runByItem, runsByReply } = compactWorkRuns(timeline);
  expect(runs).toHaveLength(2);
  expect(runs[0]!.tools.map(t => t.id)).toEqual(["a", "b", "c"]);
  expect(runs[0]!.title).toBe("Checking today's news");
  expect(runs[0]!.replyKey).toBe("reply");
  expect(runByItem.get("g2")).toBe(runs[0]);
  expect(runsByReply.get("reply")).toEqual([runs[0]!]);
  // A person wrote before the agent replied: the run keeps its line in place.
  expect(runs[1]!.replyKey).toBeUndefined();
});

test("each agent in a room gets its own run and reply", () => {
  const timeline = [
    group("a1", [tool("a", 41)]),
    group("b1", [tool("b", 42)]),
    msg("b-reply", "agent", 42),
    msg("a-reply", "agent", 41),
  ];
  const { runs } = compactWorkRuns(timeline);
  expect(runs.map(run => [run.agentId, run.replyKey])).toEqual([[41, "a-reply"], [42, "b-reply"]]);
});

test("the bubble shows the newest running call, else the newest call", () => {
  expect(compactFocusTool([])).toBeUndefined();
  expect(compactFocusTool([tool("a", 41, "done", 1), tool("b", 41, "done", 2)])!.id).toBe("b");
  expect(compactFocusTool([tool("a", 41, "running", 1), tool("b", 41, "done", 2)])!.id).toBe("a");
  expect(compactFocusTool([tool("a", 41, "running", 1), tool("b", 41, "preparing", 3)])!.id).toBe("b");
});
