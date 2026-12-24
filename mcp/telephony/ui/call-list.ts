import { isEnded } from "./call-panel-state";

/** Who has, or had, the call: a colleague, the AI or a phone outside the project. */
export interface CallHandler { id?: string; name?: string; kind?: "person" | "ai" | "outside_number" }

export interface ListedCall {
  id: string;
  status: string;
  direction: string;
  fromNumber: string;
  toNumber: string;
  placedAt: string;
  answeredAt: string;
  mediaConnectedAt?: string;
  handledBy?: CallHandler;
  forwardedTo?: { name?: string; destination_id?: string };
}

export type CallOutcome = "live" | "answered" | "missed" | "failed";
export interface CallFilters { q: string; direction: "" | "inbound" | "outbound"; outcome: "" | CallOutcome }
export const NO_FILTERS: CallFilters = { q: "", direction: "", outcome: "" };
export const CALL_PAGE = 100;

export function isFiltered(filters: CallFilters): boolean {
  return Boolean(filters.q.trim() || filters.direction || filters.outcome);
}

export function callPagePath(filters: CallFilters, cursor = ""): string {
  const query = new URLSearchParams({ limit: String(CALL_PAGE) });
  if (filters.q.trim()) query.set("q", filters.q.trim());
  if (filters.direction) query.set("direction", filters.direction);
  if (filters.outcome) query.set("outcome", filters.outcome);
  if (cursor) query.set("cursor", cursor);
  return `/calls?${query}`;
}

export function handlerName(call: Pick<ListedCall, "handledBy" | "forwardedTo">): string {
  const handler = call.handledBy;
  if (!handler) return call.forwardedTo ? call.forwardedTo.name || call.forwardedTo.destination_id || "" : "";
  return handler.name || (handler.kind === "ai" ? "AI" : handler.id || "");
}

/** What the name alone does not say. A person needs no label. */
export function handlerKind(call: Pick<ListedCall, "handledBy" | "forwardedTo">): string {
  const kind = call.handledBy?.kind ?? (call.forwardedTo ? "outside_number" : undefined);
  return kind === "ai" ? "AI" : kind === "outside_number" ? "Outside number" : "";
}

/** As the server decides it (docs/call-list.md). A line is also answered to play
 * a queue or a menu, so an inbound call needs a connected audio path as well. */
function outcomeOf(call: ListedCall): CallOutcome {
  if (!isEnded(call.status)) return "live";
  if (call.answeredAt && (call.direction !== "inbound" || call.mediaConnectedAt)) return "answered";
  return call.status === "failed" ? "failed" : "missed";
}

/** Decides whether a call the live watcher reports joins the list on screen.
 * The server decides for everything it returns itself. */
export function matchesFilters(call: ListedCall, filters: CallFilters): boolean {
  if (filters.direction && call.direction !== filters.direction) return false;
  if (filters.outcome && outcomeOf(call) !== filters.outcome) return false;
  const q = filters.q.trim().toLowerCase();
  if (!q) return true;
  // Numbers are stored as +33612345678 and also typed as 06 12 or 0033 6 12.
  let digits = q.replace(/[\s().\-/]/g, "");
  if (/^\+?\d+$/.test(digits)) {
    if (digits[0] !== "+") digits = digits.replace(/^0+(?=\d)/, "");
    if ([call.fromNumber, call.toNumber].some(number => number.includes(digits))) return true;
  }
  return call.id.toLowerCase() === q || handlerName(call).toLowerCase().includes(q);
}
