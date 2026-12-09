import { expect, test } from "bun:test";
import { createConversationLocalization } from "../frontend/src/i18n";
import { mergeMessageReceipts, messageStatusLine, receiptTime } from "../frontend/src/messageStatus";
import type { MessageReceipt } from "../frontend/src/types";

const en = createConversationLocalization({ locale: "en-US", timeZone: "UTC" });
const fr = createConversationLocalization({ locale: "fr-FR", timeZone: "UTC" });
const now = Date.parse("2026-12-09T08:00:00Z");
const names: Record<number, string> = { 41: "Ada", 42: "Max", 43: "Lin" };
const name = (id: number) => names[id];
const receipt = (agent_id: number, state: MessageReceipt["state"], extra: Partial<MessageReceipt> = {}): MessageReceipt => ({
  message_id: 7, agent_id, state, sent_at: "2026-12-09T07:50:58Z", ...extra,
});
const delivered = { delivered_at: "2026-12-09T07:50:59Z" };
const read = { ...delivered, read_at: "2026-12-09T07:51:02Z" };

test("one agent: Sent, Delivered, then Read with its time and the full timeline in the title", () => {
  expect(messageStatusLine([receipt(41, "sent")], name, en, now)).toMatchObject({ text: "Sent", state: "sent", title: "Sent 7:50:58 AM" });
  expect(messageStatusLine([receipt(41, "delivered", delivered)], name, en, now)?.text).toBe("Delivered");
  const line = messageStatusLine([receipt(41, "read", read)], name, en, now)!;
  expect(line).toMatchObject({ text: "Read 7:51 AM", state: "read" });
  expect(line.title).toBe("Sent 7:50:58 AM · Delivered 7:50:59 AM · Read 7:51:02 AM");
  expect(messageStatusLine([receipt(41, "read", read)], name, fr, now)?.text).toBe("Lu 07:51");
});

test("two agents are named; three or more are counted", () => {
  const two = messageStatusLine([receipt(42, "delivered", delivered), receipt(41, "read", read)], name, en, now)!;
  expect(two.text).toBe("Read by Ada 7:51 AM · Delivered to Max");
  expect(two.title).toBe("Ada: Sent 7:50:58 AM · Delivered 7:50:59 AM · Read 7:51:02 AM\nMax: Sent 7:50:58 AM · Delivered 7:50:59 AM");
  expect(messageStatusLine([receipt(41, "read", read), receipt(42, "read", read), receipt(43, "sent")], name, en, now)?.text).toBe("Read by 2 of 3");
  expect(messageStatusLine([receipt(41, "delivered", delivered), receipt(42, "sent"), receipt(43, "sent")], name, en, now)?.text).toBe("Delivered to 1 of 3");
});

test("failed or unconfirmed deliveries keep their own error instead of a status", () => {
  expect(messageStatusLine([receipt(41, "failed")], name, en, now)).toBeNull();
  expect(messageStatusLine([receipt(41, "read", read), receipt(42, "unconfirmed")], name, en, now)).toBeNull();
  expect(messageStatusLine([], name, en, now)).toBeNull();
});

test("read times older than today carry their day", () => {
  expect(receiptTime("2026-12-08T21:05:00Z", en, now)).toBe("yesterday 9:05 PM");
  expect(receiptTime("2026-12-05T21:05:00Z", en, now)).toBe("Sat 9:05 PM");
  expect(receiptTime("2026-11-20T21:05:00Z", en, now)).toMatch(/^Nov 20, 2026.*9:05 PM$/);
});

test("a late fetch never steps a receipt back", () => {
  const current = [receipt(41, "read", read)];
  expect(mergeMessageReceipts(current, [receipt(41, "delivered", delivered)])).toBe(current);
  const failed = mergeMessageReceipts([receipt(41, "delivered", delivered)], [receipt(41, "failed")]);
  expect(failed[0]!.state).toBe("failed");
  const retried = mergeMessageReceipts(failed, [receipt(41, "sent")]);
  expect(retried[0]!.state).toBe("sent");
  expect(mergeMessageReceipts(retried, [receipt(41, "sent")])).toBe(retried);
});
