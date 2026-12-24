export interface DraftNode { id: string; type: string; label?: string; next?: string; branches?: Record<string, string>; config?: Record<string, unknown> }
export interface FlowDraft { entry: string; nodes: DraftNode[]; transfer_policy?: Record<string, unknown> }

export type GuidedRouteKind = "browser" | "team" | "ai" | "menu" | "hours";
export const GUIDED_TITLES: Record<GuidedRouteKind, string> = {
  browser: "Ring in browsers", team: "Ring a team", ai: "Connect to AI", menu: "Phone menu", hours: "Business hours",
};
export const guidedDescription = (label: string) => `Shared routing for ${label}`;
export const guidedName = (label: string, kind: GuidedRouteKind) => `${label} · ${GUIDED_TITLES[kind]}`;

/** What the guided page lets someone choose. Everything else in a guided flow is fixed. */
export interface GuidedChoices { destination?: unknown; group?: unknown; prompt?: unknown; one?: unknown; two?: unknown; timezone?: unknown; start?: unknown; end?: unknown }

export function guidedDefinition(kind: GuidedRouteKind, choices: GuidedChoices): FlowDraft {
  const destination = (id: string, label: string, destination_id: unknown): DraftNode => ({ id, type: "destination", label, config: { destination_id } });
  const end: DraftNode = { id: "end", type: "hangup", label: "End call" };
  switch (kind) {
    case "browser": return { entry: "answer", nodes: [destination("answer", "Ring browser operators", choices.destination)] };
    case "ai": return { entry: "answer", nodes: [destination("answer", "AI answers", choices.destination)] };
    case "team": return { entry: "team", nodes: [{ id: "team", type: "ring_group", label: "Ring the team", config: { ring_group_id: choices.group } }] };
    case "menu": return { entry: "menu", nodes: [
      { id: "menu", type: "dtmf_menu", label: "Choose a department", config: { prompt: choices.prompt }, branches: { "1": "option_1", "2": "option_2", default: "end" } },
      destination("option_1", "Key 1", choices.one),
      destination("option_2", "Key 2", choices.two),
      end,
    ] };
    case "hours": return { entry: "hours", nodes: [
      { id: "hours", type: "schedule", label: "Business hours", config: { timezone: choices.timezone, days: ["mon", "tue", "wed", "thu", "fri"], start: choices.start, end: choices.end }, branches: { open: "answer", closed: "closed" } },
      destination("answer", "Open: answer", choices.destination),
      { id: "closed", type: "announcement", label: "Closed message", config: { text: "We are currently closed. Please call again during business hours." }, next: "end" },
      end,
    ] };
  }
}

// Key order and empty fields carry no meaning, and the server drops them.
function canonical(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(canonical);
  if (!value || typeof value !== "object") return value;
  const fields = Object.entries(value).map(([key, item]) => [key, canonical(item)] as const)
    .filter(([, item]) => item !== undefined && item !== null && item !== "" && !(typeof item === "object" && !Array.isArray(item) && !Object.keys(item as object).length));
  return Object.fromEntries(fields.sort(([a], [b]) => (a < b ? -1 : 1)));
}

export function sameDraft(a: unknown, b: unknown): boolean {
  return JSON.stringify(canonical(a)) === JSON.stringify(canonical(b));
}

/** Whether the guided page made this flow and nobody changed it since. Only
 * such a flow may be updated in place; anything else is someone's own work. */
export function isGuidedFlow(flow: { name: string; description?: string; draft?: FlowDraft }): boolean {
  if (!flow.draft?.nodes || !flow.description?.startsWith(guidedDescription(""))) return false;
  const config = (id: string) => flow.draft!.nodes.find((node) => node.id === id)?.config ?? {};
  const choices: GuidedChoices = {
    destination: config("answer").destination_id, group: config("team").ring_group_id, prompt: config("menu").prompt,
    one: config("option_1").destination_id, two: config("option_2").destination_id,
    timezone: config("hours").timezone, start: config("hours").start, end: config("hours").end,
  };
  return (Object.keys(GUIDED_TITLES) as GuidedRouteKind[]).some((kind) =>
    flow.name.endsWith(guidedName("", kind)) && sameDraft(flow.draft, guidedDefinition(kind, choices)));
}
