import { describe, expect, test } from "bun:test";
import { guidedDefinition, guidedDescription, guidedName, isGuidedFlow, sameDraft, type FlowDraft, type GuidedRouteKind } from "./routing-drafts";

const choices = { destination: "d1", group: "g1", prompt: "Press 1", one: "d1", two: "d2", timezone: "Europe/Paris", start: "09:00", end: "18:00" };
const made = (kind: GuidedRouteKind, change: (draft: FlowDraft) => void = () => {}) => {
  const draft = JSON.parse(JSON.stringify({ ...guidedDefinition(kind, choices), destinations: null })) as FlowDraft;
  change(draft);
  return { name: guidedName("+33100000000", kind), description: guidedDescription("+33100000000"), draft };
};

describe("flows the guided page may update in place", () => {
  test("every flow it makes is recognised as it comes back from the server", () => {
    for (const kind of ["browser", "team", "ai", "menu", "hours"] as const) expect(isGuidedFlow(made(kind))).toBe(true);
  });

  test("a flow changed in the advanced editor is not", () => {
    expect(isGuidedFlow(made("hours", (draft) => { draft.nodes[0].config!.days = ["mon", "sat"]; }))).toBe(false);
    expect(isGuidedFlow(made("menu", (draft) => { draft.nodes.push({ id: "extra", type: "announcement" }); }))).toBe(false);
    expect(isGuidedFlow(made("browser", (draft) => { draft.transfer_policy = { default: "deny" }; }))).toBe(false);
    expect(isGuidedFlow(made("team", (draft) => { draft.nodes[0].branches = { no_answer: "end" }; }))).toBe(false);
    expect(isGuidedFlow({ ...made("browser"), name: "Main line" })).toBe(false);
    expect(isGuidedFlow({ ...made("browser"), description: "Evenings" })).toBe(false);
  });
});

test("a draft counts as changed only when its meaning does", () => {
  const draft = guidedDefinition("menu", choices);
  expect(sameDraft(draft, { nodes: draft.nodes.map((node) => ({ next: "", ...node })), entry: "menu" })).toBe(true);
  expect(sameDraft(draft, { ...draft, entry: "end" })).toBe(false);
});
