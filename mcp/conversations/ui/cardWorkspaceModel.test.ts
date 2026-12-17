import { expect, test } from "bun:test";
import { TAB_LIMIT, agentViewsEnabled, applyRequest, closeTab, emptyWorkspace, mergeLoaded, normalizeWorkspace, openByUser, selectTab, setPinned, type WorkspaceState } from "../frontend/src/cardWorkspaceModel";

const key = (seed: string) => seed.repeat(64).slice(0, 64);
const request = (seed: string, message: number, focus = true) => ({ key: key(seed), message_id: message, index: 0, focus });
const agent = (state: WorkspaceState, seed: string, message: number, focus = true, allowed = true) => applyRequest(state, request(seed, message, focus), allowed);

test("an agent's first request opens the view and brings it to the front", () => {
  const { state, outcome } = agent(emptyWorkspace(), "a", 10, false);
  expect(outcome).toBe("focused");
  expect(state.tabs).toEqual([{ key: key("a"), message_id: 10, index: 0, by: "agent" }]);
  expect(state.active).toBe(key("a"));
});

test("a second view takes the front only when the agent asks and the reader has not chosen a tab", () => {
  const first = agent(emptyWorkspace(), "a", 10).state;
  expect(agent(first, "b", 11, true).state.active).toBe(key("b"));
  const quiet = agent(first, "b", 11, false);
  expect(quiet.outcome).toBe("background");
  expect(quiet.state.active).toBe(key("a"));
  // The reader picked a tab since their last message: the new view waits behind it.
  const held = agent(first, "b", 11, true, false);
  expect(held.outcome).toBe("background");
  expect(held.state.active).toBe(key("a"));
  expect(held.state.tabs.map(tab => tab.key)).toEqual([key("a"), key("b")]);
});

test("the same resource never gets a second tab, and each request is handled once", () => {
  let state = agent(emptyWorkspace(), "a", 10).state;
  state = agent(state, "b", 11).state;
  const again = agent(state, "a", 12);
  expect(again.outcome).toBe("focused");
  expect(again.state.tabs).toHaveLength(2);
  expect(again.state.active).toBe(key("a"));
  // Seeing message 12 again (a reload, another device) changes nothing.
  const replay = agent(selectTab(again.state, key("b")), "a", 12);
  expect(replay.outcome).toBe("ignored");
  expect(replay.state.active).toBe(key("b"));
});

test("a tab the reader closed stays closed to the agent and opens again by hand", () => {
  let state = agent(emptyWorkspace(), "a", 10).state;
  state = agent(state, "b", 11).state;
  state = closeTab(state, key("b"));
  expect(state.active).toBe(key("a"));
  expect(state.closed).toEqual([key("b")]);
  const retry = agent(state, "b", 12);
  expect(retry.outcome).toBe("ignored");
  expect(retry.state.tabs.map(tab => tab.key)).toEqual([key("a")]);
  const byHand = openByUser(retry.state, { key: key("b"), message_id: 12, index: 0 });
  expect(byHand.active).toBe(key("b"));
  expect(byHand.closed).toEqual([]);
  expect(byHand.tabs[1].by).toBe("user");
  // Once the reader reopened it, a later request may bring it forward again.
  expect(agent(selectTab(byHand, key("a")), "b", 13).state.active).toBe(key("b"));
});

test("closing the front tab moves to its neighbour, and the last close empties the workspace", () => {
  let state = emptyWorkspace();
  for (const [seed, id] of [["a", 1], ["b", 2], ["c", 3]] as const) state = agent(state, seed, id).state;
  state = closeTab(selectTab(state, key("b")), key("b"));
  expect(state.active).toBe(key("c"));
  state = closeTab(state, key("c"));
  expect(state.active).toBe(key("a"));
  state = closeTab(state, key("a"));
  expect(state.active).toBe("");
  expect(state.tabs).toEqual([]);
});

test("the ninth agent view replaces the oldest unpinned agent tab, never a pinned, reader-opened or front one", () => {
  const seeds = "abcdefgh".split("");
  let state = openByUser(emptyWorkspace(), { key: key("a"), message_id: 1, index: 0 });
  seeds.slice(1).forEach((seed, i) => { state = agent(state, seed, i + 2).state; });
  expect(state.tabs).toHaveLength(TAB_LIMIT);
  state = setPinned(state, key("b"), true);
  const ninth = agent(state, "9", 20);
  expect(ninth.state.tabs).toHaveLength(TAB_LIMIT);
  const open = ninth.state.tabs.map(tab => tab.key);
  expect(open).toContain(key("a"));   // the reader's own
  expect(open).toContain(key("b"));   // pinned
  expect(open).not.toContain(key("c")); // oldest unpinned agent tab
  expect(ninth.state.closed).not.toContain(key("c")); // made room, not closed by the reader
  // Nothing an agent may replace: the request waits in the message instead.
  let full = emptyWorkspace();
  seeds.forEach((seed, i) => { full = openByUser(full, { key: key(seed), message_id: i + 1, index: 0 }); });
  const refused = agent(full, "9", 20);
  expect(refused.outcome).toBe("full");
  expect(refused.state.tabs).toHaveLength(TAB_LIMIT);
  // The reader can still open it by hand.
  expect(openByUser(refused.state, { key: key("9"), message_id: 20, index: 0 }).tabs.map(tab => tab.key)).toContain(key("9"));
});

test("stored state is cleaned before use", () => {
  const state = normalizeWorkspace({
    tabs: [{ key: key("a"), message_id: 5, index: 0, by: "agent", pinned: true }, { key: "nope", message_id: 5 }, { key: key("a"), message_id: 6 }, { key: key("b"), message_id: -1 }],
    active: key("z"), mode: "sideways", closed: [key("a"), key("c"), 7], seen: ["5:0", "x", "<script>"], extra: "dropped",
  });
  expect(state).toEqual({ tabs: [{ key: key("a"), message_id: 5, index: 0, by: "agent", pinned: true }], active: key("a"), mode: "side-panel", closed: [key("c")], seen: ["5:0"] });
  expect(normalizeWorkspace(null)).toEqual(emptyWorkspace());
});

test("agent-opened views are for operators unless the install or the host says otherwise", () => {
  expect(agentViewsEnabled({ audience: "operator" })).toBe(true);
  expect(agentViewsEnabled({ audience: "public" })).toBe(false);
  expect(agentViewsEnabled({ install: "all", audience: "public" })).toBe(true);
  expect(agentViewsEnabled({ install: "off", audience: "operator" })).toBe(false);
  expect(agentViewsEnabled({ choice: "on", install: "off", audience: "public" })).toBe(true);
  expect(agentViewsEnabled({ choice: "off", install: "all" })).toBe(false);
});

test("acting before the saved views arrive keeps both: the action wins, untouched saved tabs stay", () => {
  // Saved earlier: a and b open, c closed.
  let saved = agent(agent(emptyWorkspace(), "a", 1).state, "b", 2).state;
  saved = closeTab(agent(saved, "c", 3).state, key("c"));
  // Before that arrives, the reader opens c again and closes a.
  let local = openByUser(emptyWorkspace(), { key: key("c"), message_id: 3, index: 0 });
  local = closeTab(openByUser(local, { key: key("a"), message_id: 1, index: 0 }), key("a"));
  const merged = mergeLoaded(local, saved);
  expect(merged.tabs.map(tab => tab.key)).toEqual([key("b"), key("c")]);
  expect(merged.active).toBe(key("c"));
  expect(merged.closed).toEqual([key("a")]);
  expect(merged.seen).toEqual(["1:0", "2:0", "3:0"]);
});

test("what the reader just opened survives a merge that passes the tab limit", () => {
  const wide = (n: number) => n.toString(16).padStart(2, "0").repeat(32);
  const tab = (n: number) => ({ key: wide(n), message_id: n + 1, index: 0, by: "user" as const });
  const saved: WorkspaceState = { ...emptyWorkspace(), tabs: Array.from({ length: 32 }, (_, n) => tab(n)), active: wide(0) };
  const local: WorkspaceState = { ...emptyWorkspace(), tabs: [tab(100), tab(101)], active: wide(101) };
  const merged = mergeLoaded(local, saved);
  expect(merged.tabs).toHaveLength(32);
  expect(merged.tabs.slice(-2).map(item => item.key)).toEqual([wide(100), wide(101)]);
  expect(merged.tabs[0].key).toBe(wide(2));
  expect(merged.active).toBe(wide(101));
});
