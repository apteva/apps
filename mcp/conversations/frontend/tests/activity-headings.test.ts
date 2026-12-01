import { expect, test } from "bun:test";
import { buildChatTimeline, groupToolsByReason, headingForTool, isVisibleChatTool, type TimelineHeading, type ToolActivity } from "../src/toolActivityModel";
import { toChatToolActivity, toTimelineHeading } from "../src/toolActivityAdapter";
import { responseWaitingToolGroup } from "../src/responseActivity";

const call = (id: string, startedAt: number, extra: Partial<ToolActivity> = {}): ToolActivity => ({
  id, callId: id, agentId: 41, threadId: "chat-1", name: "todo_update", reason: "Moving to today", state: "done", startedAt, finishedAt: startedAt + 50, ...extra,
});
const heading = (extra: Partial<TimelineHeading> = {}): TimelineHeading => ({
  id: "heading-1", agentId: 41, threadId: "chat-1", requestId: "req-1", title: "Rescheduling 3 todos", status: "running", startedAt: 1000, ...extra,
});
const groups = (items: ReturnType<typeof buildChatTimeline>) => items.flatMap(item => item.kind === "toolGroup" ? [item] : []);

test("one round of calls is one row under its heading, calls outside the heading included", () => {
  const tools = [call("a", 990, {requestId: "req-1"}), call("b", 1000, {requestId: "req-1"}), call("c", 1010, {requestId: "req-1"}), call("d", 9000, {requestId: "req-2"})];
  const out = groups(buildChatTimeline([], tools, 10_000, [], [heading({finishedAt: 5000, status: "done", result: "Rescheduled 3 todos"})]));
  expect(out.map(group => group.tools.map(tool => tool.id))).toEqual([["a", "b", "c", "d"]]);
  expect(out[0]!.heading?.result).toBe("Rescheduled 3 todos");
});

// Local 0.40.3: "Creating Reason check list" stood as its own row above
// "Created 5 todos in the Reason check list", the heading over the todos.
test("a call before the heading joins the heading's row", () => {
  const tools = [call("list", 500, {requestId: "req-0", name: "todo_lists_create", reason: "Creating Reason check list"}),
    ...["a", "b", "c", "d", "e"].map((id, i) => call(id, 1000 + i, {requestId: "req-1", name: "todo_todos_create"}))];
  const out = groups(buildChatTimeline([], tools, 10_000, [], [heading({finishedAt: 5000, status: "done", result: "Created 5 todos in the Reason check list"})]));
  expect(out).toHaveLength(1);
  expect(out[0]!.tools.map(tool => tool.id)).toEqual(["list", "a", "b", "c", "d", "e"]);
  expect(out[0]!.heading?.result).toBe("Created 5 todos in the Reason check list");
});

test("a message still ends the round", () => {
  const message = {id: 1, role: "assistant", content: "Done.", created_at: new Date(2000).toISOString()} as any;
  const tools = [call("a", 1000, {requestId: "req-1"}), call("b", 3000, {requestId: "req-2"})];
  const out = groups(buildChatTimeline([message], tools, 10_000, [], [heading({finishedAt: 1500, status: "done", result: "Rescheduled 1 todo"})]));
  expect(out.map(group => [group.tools.map(tool => tool.id), group.heading?.id])).toEqual([[["a"], "heading-1"], [["b"], undefined]]);
});

test("calls in later responses join a heading that is still open", () => {
  const tools = [call("a", 1000, {requestId: "req-1"}), call("b", 3000, {requestId: "req-2"}), call("c", 4000, {requestId: "req-3"})];
  const open = heading();
  expect(headingForTool(tools[2]!, [open])?.id).toBe("heading-1");
  const out = groups(buildChatTimeline([], tools, 10_000, [], [open]));
  expect(out).toHaveLength(1);
  expect(out[0]!.tools).toHaveLength(3);
});

test("a heading only claims calls of its own agent and thread", () => {
  const open = heading();
  expect(headingForTool(call("x", 2000, {agentId: 42}), [open])).toBeUndefined();
  expect(headingForTool(call("y", 2000, {threadId: "chat-1:helper"}), [open])).toBeUndefined();
  // Before the heading started, outside its response: not under it.
  expect(headingForTool(call("z", 500), [open])).toBeUndefined();
});

test("a heading recorded before its response id still claims calls dispatched with it", () => {
  const early = heading({requestId: undefined, startedAt: 2000});
  expect(headingForTool(call("a", 1200), [early])?.id).toBe("heading-1");
  expect(headingForTool(call("b", -500), [early])).toBeUndefined();
});

test("a live heading claims only the calls it is being written with", () => {
  const live = heading({id: "live-heading-r1", requestId: "live:r1", live: true, startedAt: 0});
  expect(headingForTool(call("a", 1000, {requestId: "live:r1", state: "preparing"}), [live])?.id).toBe("live-heading-r1");
  expect(headingForTool(call("b", 1000), [live])).toBeUndefined();
});

test("a round with two headings is one row under the latest", () => {
  const first = heading({finishedAt: undefined});
  const second = heading({id: "heading-2", requestId: "req-2", title: "Archiving 2 tasks", startedAt: 5000});
  const tools = [call("a", 1000, {requestId: "req-1"}), call("b", 1100, {requestId: "req-1"}), call("c", 5000, {requestId: "req-2"}), call("d", 5100, {requestId: "req-2"})];
  const out = groups(buildChatTimeline([], tools, 10_000, [], [first, second]));
  expect(out.map(group => [group.tools.length, group.heading?.id])).toEqual([[4, "heading-2"]]);
});

test("without headings, grouping is unchanged", () => {
  const tools = [call("a", 1000), call("b", 1100), call("c", 1200)];
  const out = groups(buildChatTimeline([], tools, 10_000));
  expect(out).toHaveLength(1);
  expect(out[0]!.heading).toBeUndefined();
});

test("calls of one tool with one reason group together, in first-seen order", () => {
  const tools = [call("a", 1), call("b", 2, {reason: "Moving to Dec 7"}), call("c", 3), call("d", 4, {name: "tasks_update"}), call("e", 5, {reason: " Moving to today "})];
  expect(groupToolsByReason(tools).map(group => [group.reason, group.tools.map(tool => tool.id)])).toEqual([
    ["Moving to today", ["a", "c", "e"]],
    ["Moving to Dec 7", ["b"]],
    ["Moving to today", ["d"]],
  ]);
});

test("the heading tool is never drawn as a call row", () => {
  expect(isVisibleChatTool("conversations_activity")).toBe(false);
  expect(isVisibleChatTool("conversations-ab12_conversations_activity")).toBe(false);
  expect(isVisibleChatTool("todo_update")).toBe(true);
});

test("naming the conversation is never drawn as a call row", () => {
  expect(isVisibleChatTool("conversations_update")).toBe(false);
  expect(isVisibleChatTool("conversations-ab12_conversations_update")).toBe(false);
  expect(isVisibleChatTool("todo_todos_update")).toBe(true);
});

test("stored rows map to timeline calls and headings", () => {
  const tool = toChatToolActivity({id: 9, chat_id: "chat-1", agent_id: 41, thread_id: "chat-1", call_id: "c9", request_id: "req-1", subject: "Pay rent", name: "todo_update", reason: "Moving to today", status: "completed", started_at: new Date(1000).toISOString(), ended_at: new Date(1500).toISOString(), revision: 2} as any);
  expect(tool.requestId).toBe("req-1");
  expect(tool.subject).toBe("Pay rent");
  const h = toTimelineHeading({id: 3, chat_id: "chat-1", agent_id: 41, thread_id: "chat-1", call_id: "act", request_id: "req-1", title: "Rescheduling", result: "Rescheduled", status: "done", started_at: new Date(900).toISOString(), ended_at: new Date(2000).toISOString(), revision: 2});
  expect(h).toMatchObject({id: "heading-3", requestId: "req-1", title: "Rescheduling", result: "Rescheduled", status: "done", startedAt: 900, finishedAt: 2000});
  expect(toTimelineHeading({...(h as any), id: 4, chat_id: "chat-1", agent_id: 41, thread_id: "chat-1", call_id: "x", request_id: "", title: "T", result: "", status: "running", started_at: new Date(900).toISOString(), ended_at: "", revision: 1}).finishedAt).toBeUndefined();
});

// Prod 2026-12-01: Codex wrote "Closing 33 approved CRM email threads" and
// then 29 s of calls it sends only when the response ends. The panel showed
// a bare Thinking row until all 33 calls landed at once.
const always = {openHeadingVisible: () => true};
const openRows = (items: ReturnType<typeof buildChatTimeline>) => items.flatMap(item => item.kind === "heading" ? [item.heading.id] : []);

test("an open heading with no calls yet stands as its own row after earlier calls", () => {
  const earlier = call("log", 500, {requestId: "req-0", name: "crm_contacts_log_activity"});
  const items = buildChatTimeline([], [earlier], 10_000, [], [heading({requestId: "req-1"})], always);
  expect(items.filter(item => item.kind !== "day" && item.kind !== "time").map(item => item.kind)).toEqual(["toolGroup", "heading"]);
  expect(groups(items)[0]!.heading).toBeUndefined();
});

test("the heading row gives way to its calls once they arrive, in the earlier calls' row", () => {
  const earlier = call("log", 500, {requestId: "req-0", name: "crm_contacts_log_activity"});
  const before = buildChatTimeline([], [earlier], 10_000, [], [heading()], always);
  const tools = [earlier, call("a", 5000, {requestId: "req-1"}), call("b", 5000, {requestId: "req-1"})];
  const after = buildChatTimeline([], tools, 10_000, [], [heading()], always);
  expect(openRows(after)).toEqual([]);
  expect(groups(after).map(group => [group.key, group.tools.length, group.heading?.id])).toEqual([[groups(before)[0]!.key, 3, "heading-1"]]);
});

test("an open heading shows only while the caller says its response runs", () => {
  expect(openRows(buildChatTimeline([], [], 10_000, [], [heading()]))).toEqual([]);
  expect(openRows(buildChatTimeline([], [], 10_000, [], [heading()], {openHeadingVisible: () => false}))).toEqual([]);
  expect(openRows(buildChatTimeline([], [], 10_000, [], [heading()], always))).toEqual(["heading-1"]);
});

test("a closed heading without calls draws nothing", () => {
  const closed = heading({status: "done", result: "Nothing to do", finishedAt: 2000});
  expect(openRows(buildChatTimeline([], [], 10_000, [], [closed], always))).toEqual([]);
});

test("the title read from the stream and the stored heading make one row, the stored one", () => {
  const live = heading({id: "live-heading-r1", requestId: "live:r1", live: true, startedAt: 1200});
  expect(openRows(buildChatTimeline([], [], 10_000, [], [heading(), live], always))).toEqual(["heading-1"]);
  expect(openRows(buildChatTimeline([], [], 10_000, [], [live], always))).toEqual(["live-heading-r1"]);
});

test("each thread shows only its newest open heading without calls", () => {
  const older = heading({id: "heading-old", title: "Checking inbox", startedAt: 500});
  const other = heading({id: "heading-other", threadId: "chat-2", title: "Elsewhere"});
  expect(openRows(buildChatTimeline([], [], 10_000, [], [older, heading(), other], always)).sort()).toEqual(["heading-1", "heading-other"]);
});

test("the heading row carries the response's wait instead of a Thinking row", () => {
  const user = {id: 7, role: "user", content: "Close them", created_at: new Date(800).toISOString()} as any;
  const timeline = buildChatTimeline([user], [], 10_000, [], [heading()], always);
  const key = timeline.at(-1)!.key;
  expect(responseWaitingToolGroup({agentId: 41, threadId: "chat-1", afterMessageId: 7}, timeline, [user])).toBe(key);
  expect(responseWaitingToolGroup({agentId: 42, threadId: "chat-1", afterMessageId: 7}, timeline, [user])).toBeUndefined();
  // A heading from before this response's message is not its wait.
  const late = {...user, created_at: new Date(1500).toISOString()};
  expect(responseWaitingToolGroup({agentId: 41, threadId: "chat-1", afterMessageId: 7}, timeline, [late])).toBeUndefined();
});
