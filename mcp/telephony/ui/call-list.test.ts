import { expect, test } from "bun:test";
import { callPagePath, handlerKind, handlerName, matchesFilters, NO_FILTERS, type ListedCall } from "./call-list";

const call: ListedCall = {
  id: "call_1", status: "completed", direction: "inbound", fromNumber: "+33612345678", toNumber: "+33155501000",
  placedAt: "2026-01-01T10:00:00Z", answeredAt: "2026-01-01T10:00:05Z", mediaConnectedAt: "2026-01-01T10:00:05Z", handledBy: { id: "u1", name: "Sam Durand", kind: "person" },
};

test("a page request carries only what was asked", () => {
  expect(callPagePath(NO_FILTERS)).toBe("/calls?limit=100");
  expect(callPagePath({ q: " +336 ", direction: "inbound", outcome: "missed" }, "next")).toBe("/calls?limit=100&q=%2B336&direction=inbound&outcome=missed&cursor=next");
});

test("who handled a call is named, and marked when not a colleague", () => {
  expect([handlerName(call), handlerKind(call)]).toEqual(["Sam Durand", ""]);
  expect([handlerName({ handledBy: { id: "9", kind: "ai" } }), handlerKind({ handledBy: { id: "9", kind: "ai" } })]).toEqual(["AI", "AI"]);
  // A server without handled_by still says where a forwarded call went.
  expect([handlerName({ forwardedTo: { name: "Duty mobile" } }), handlerKind({ forwardedTo: { name: "Duty mobile" } })]).toEqual(["Duty mobile", "Outside number"]);
  expect([handlerName({}), handlerKind({})]).toEqual(["", ""]);
});

test("a live call joins a search only when it fits it", () => {
  const fits = (filters: Partial<typeof NO_FILTERS>, over: Partial<ListedCall> = {}) => matchesFilters({ ...call, ...over }, { ...NO_FILTERS, ...filters });
  expect(fits({ q: "06 12 34" })).toBe(true);
  expect(fits({ q: "0033 6 12" })).toBe(true);
  expect(fits({ q: "+33 6 12" })).toBe(true);
  expect(fits({ q: "+612" })).toBe(false);
  expect(fits({ q: "6 12 34" })).toBe(true);
  expect(fits({ q: "sam" })).toBe(true);
  expect(fits({ q: "CALL_1" })).toBe(true);
  expect(fits({ direction: "outbound" })).toBe(false);
  expect(fits({ outcome: "answered" })).toBe(true);
  expect(fits({ outcome: "answered" }, { status: "in-progress" })).toBe(false);
  expect(fits({ outcome: "live" }, { status: "in-progress" })).toBe(true);
  expect(fits({ outcome: "missed" }, { status: "no-answer", answeredAt: "" })).toBe(true);
  expect(fits({ outcome: "missed" }, { status: "no-answer", answeredAt: "", direction: "outbound" })).toBe(true);
  // The caller hung up while a queue was playing: the line answered, nobody did.
  expect(fits({ outcome: "missed" }, { mediaConnectedAt: "" })).toBe(true);
});
