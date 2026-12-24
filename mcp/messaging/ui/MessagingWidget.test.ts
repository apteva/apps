import { expect, test } from "bun:test";
import {
  conversationSender,
  groupPhoneConversations,
  messagingWidgetPreferences,
  normalisePhoneRecipient,
  phoneMessagePeer,
  sendAttemptFor,
  templateVariableKeys,
  validPhoneRecipient,
  type PhoneMessage,
} from "./MessagingWidget";

function message(overrides: Partial<PhoneMessage>): PhoneMessage {
  return {
    id: 1,
    channel: "sms",
    direction: "in",
    from: "+15550000001",
    to: ["+15550000002"],
    body_text: "Hello",
    status: "received",
    created_at: "2026-09-20T10:00:00Z",
    ...overrides,
  };
}

test("finds the remote peer in inbound and outbound phone messages", () => {
  expect(phoneMessagePeer(message({ from: "whatsapp:+15551110000" }))).toBe("+15551110000");
  expect(phoneMessagePeer(message({ direction: "out", from: "+15550000002", to: ["tel:+15552220000"] }))).toBe("+15552220000");
});

test("groups SMS and WhatsApp independently and sorts newest first", () => {
  const conversations = groupPhoneConversations([
    message({ id: 1, channel: "sms", from: "+15551110000", created_at: "2026-09-20T10:00:00Z" }),
    message({ id: 2, channel: "sms", direction: "out", to: ["+15551110000"], created_at: "2026-09-20T10:01:00Z" }),
    message({ id: 3, channel: "whatsapp", from: "+15552220000", created_at: "2026-09-20T11:00:00Z" }),
    message({ id: 4, channel: "email", from: "person@example.com" }),
  ]);
  expect(conversations.map((conversation) => conversation.key)).toEqual([
    "whatsapp:+15552220000",
    "sms:+15551110000",
  ]);
  expect(conversations[1].messages.map((item) => item.id)).toEqual([1, 2]);
});

test("normalizes widget settings", () => {
  expect(messagingWidgetPreferences({ default_channel: "whatsapp", max_conversations: 100 })).toEqual({
    defaultChannel: "whatsapp",
    maxConversations: 20,
  });
  expect(messagingWidgetPreferences({ default_channel: "email", max_conversations: "nope" })).toEqual({
    defaultChannel: "all",
    maxConversations: 10,
  });
});

test("normalizes and validates international phone recipients", () => {
  expect(normalisePhoneRecipient("whatsapp:+1 (555) 222-0000")).toBe("+15552220000");
  expect(validPhoneRecipient("+34 612 345 678")).toBe(true);
  expect(validPhoneRecipient("555-222-0000")).toBe(false);
});

test("discovers ordered WhatsApp template variables", () => {
  expect(templateVariableKeys({
    id: 1,
    channel: "whatsapp",
    name: "welcome",
    body_text: "Hello {{2}}, your code is {{1}}.",
    vars_schema: { "3": "Optional note" },
  })).toEqual(["1", "2", "3"]);
});

test("a reply goes out from the number the customer wrote to", () => {
  const [conversation] = groupPhoneConversations([
    message({ id: 1, from: "+15551110000", to: ["+15550000002"], created_at: "2026-09-20T10:00:00Z" }),
    message({ id: 2, direction: "out", from: "+15559999999", to: ["+15551110000"], created_at: "2026-09-20T10:05:00Z" }),
    message({ id: 3, from: "+15551110000", to: ["whatsapp:+15550000003"], created_at: "2026-09-20T10:10:00Z" }),
    message({ id: 4, direction: "out", from: "+15559999999", to: ["+15551110000"], created_at: "2026-09-20T10:15:00Z" }),
  ]);
  expect(conversationSender(conversation)).toBe("+15550000003");
  const [outboundOnly] = groupPhoneConversations([message({ direction: "out", from: "+15559999999", to: ["+15551110000"] })]);
  expect(conversationSender(outboundOnly)).toBe("+15559999999");
});

test("a retry keeps its key until the text changes or the send fails", () => {
  const first = sendAttemptFor(undefined, "hello");
  expect(sendAttemptFor(first, "hello").key).toBe(first.key);
  expect(sendAttemptFor(first, "hello again").key).not.toBe(first.key);
  expect(sendAttemptFor(undefined, "hello").key).not.toBe(first.key);
});
