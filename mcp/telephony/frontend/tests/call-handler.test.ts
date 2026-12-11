import { describe, expect, test } from "bun:test";
import { callHandler } from "../src/client";

describe("callHandler", () => {
  test("names who answered a call", () => {
    expect(callHandler({ peer_kind: "human", answered_at: "2026-12-11T10:00:00Z" })).toBe("adviser");
    expect(callHandler({ peer_kind: "realtime", answered_at: "2026-12-11T10:00:00Z" })).toBe("ai");
    expect(callHandler({ peer_kind: "external", answered_at: "2026-12-11T10:00:00Z" })).toBe("outside_number");
    expect(callHandler({ peer_kind: "human", forwarded_to: { destination_id: "mobile", name: "Duty mobile", kind: "pstn" } })).toBe("outside_number");
    expect(callHandler({ peer_kind: "realtime", call_classification: "forwarded" })).toBe("outside_number");
  });

  test("is empty while a call rings", () => {
    expect(callHandler({ peer_kind: "human" })).toBe("");
  });
});
