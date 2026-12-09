import type { MessageReceipt } from "./types";

/** The parts of the conversation localization the status line uses. */
export interface StatusLocalization {
  t: (key: StatusKey, params?: Record<string, string | number>) => string;
  dateTime: (value: string | number | Date, format?: Intl.DateTimeFormatOptions) => string;
}
export type StatusKey = "status.sent" | "status.delivered" | "status.readAt" | "status.sentTo" | "status.deliveredTo" | "status.readBy"
  | "status.deliveredToCount" | "status.readByCount" | "status.timelineSent" | "status.timelineDelivered" | "status.yesterday";

const rank: Record<string, number> = { sent: 0, delivered: 1, read: 2 };
const receiptKey = (r: MessageReceipt) => `${r.message_id}:${r.agent_id}`;

/** Merges receipts from frames and fetches. A receipt never steps back from
 * read to delivered to sent: a fetch can answer after a newer frame. Failed
 * and unconfirmed deliveries follow the server, which a retry resets. */
export function mergeMessageReceipts(current: MessageReceipt[], incoming: MessageReceipt[]): MessageReceipt[] {
  const map = new Map(current.map(r => [receiptKey(r), r]));
  let changed = false;
  for (const r of incoming) {
    if (!r || typeof r.message_id !== "number" || typeof r.agent_id !== "number") continue;
    const old = map.get(receiptKey(r));
    if (old && old.state === r.state && old.delivered_at === r.delivered_at && old.read_at === r.read_at) continue;
    if (old && old.state in rank && r.state in rank && rank[r.state]! < rank[old.state]!) continue;
    map.set(receiptKey(r), r);
    changed = true;
  }
  return changed ? [...map.values()] : current;
}

/** A past time: "7:51", "yesterday 7:51", "Mon 7:51", or the date. */
export function receiptTime(value: string, loc: StatusLocalization, now = Date.now()): string {
  const at = Date.parse(value);
  if (!Number.isFinite(at)) return "";
  const day = (ms: number) => loc.dateTime(ms, { year: "numeric", month: "2-digit", day: "2-digit" });
  const time = loc.dateTime(at, { timeStyle: "short" });
  if (day(at) === day(now)) return time;
  if (day(at) === day(now - 86_400_000)) return loc.t("status.yesterday", { time });
  if (now - at < 6 * 86_400_000) return loc.dateTime(at, { weekday: "short", hour: "numeric", minute: "2-digit" });
  return loc.dateTime(at, { dateStyle: "medium", timeStyle: "short" });
}

export interface MessageStatusLine { text: string; title: string; state: "sent" | "delivered" | "read" }

/** The line under a person's message: how far it got with each agent it went
 * to. Nothing when a delivery failed or is unconfirmed: that message keeps its
 * own error and retry. */
export function messageStatusLine(receipts: MessageReceipt[], agentName: (id: number) => string | undefined, loc: StatusLocalization, now = Date.now()): MessageStatusLine | null {
  if (!receipts.length || receipts.some(r => !(r.state in rank))) return null;
  const sorted = [...receipts].sort((a, b) => a.agent_id - b.agent_id);
  const name = (r: MessageReceipt) => agentName(r.agent_id) || `#${r.agent_id}`;
  const clock = (value?: string) => value ? loc.dateTime(value, { timeStyle: "medium" }) : "";
  const timeline = (r: MessageReceipt) => [
    loc.t("status.timelineSent", { time: clock(r.sent_at) }),
    r.delivered_at ? loc.t("status.timelineDelivered", { time: clock(r.delivered_at) }) : "",
    r.read_at ? loc.t("status.readAt", { time: clock(r.read_at) }) : "",
  ].filter(Boolean).join(" · ");
  const title = sorted.length === 1 ? timeline(sorted[0]!) : sorted.map(r => `${name(r)}: ${timeline(r)}`).join("\n");
  const best = sorted.reduce((top, r) => rank[r.state]! > rank[top]! ? r.state as MessageStatusLine["state"] : top, "sent" as MessageStatusLine["state"]);
  let text: string;
  if (sorted.length === 1) {
    const r = sorted[0]!;
    text = r.state === "read" && r.read_at ? loc.t("status.readAt", { time: receiptTime(r.read_at, loc, now) })
      : r.state === "delivered" ? loc.t("status.delivered") : loc.t("status.sent");
  } else if (sorted.length === 2) {
    text = sorted.map(r => r.state === "read" && r.read_at ? loc.t("status.readBy", { name: name(r), time: receiptTime(r.read_at, loc, now) })
      : r.state === "delivered" ? loc.t("status.deliveredTo", { name: name(r) }) : loc.t("status.sentTo", { name: name(r) })).join(" · ");
  } else {
    const read = sorted.filter(r => r.state === "read").length;
    const delivered = sorted.filter(r => r.state !== "sent").length;
    text = read ? loc.t("status.readByCount", { count: read, total: sorted.length })
      : delivered ? loc.t("status.deliveredToCount", { count: delivered, total: sorted.length }) : loc.t("status.sent");
  }
  return { text, title, state: best };
}
