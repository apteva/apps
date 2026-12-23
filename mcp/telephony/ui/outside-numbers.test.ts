import { describe, expect, test } from "bun:test";
import { forwardOptionsOf, forwardSummary, numberConfigFrom, outsideNumberTarget, rulesBody, rulesFormFrom, usageLine } from "./OutsideNumbers";

const base = {
  id: "mobile", name: "Duty mobile", kind: "pstn" as const, target: " +33612345678 ", enabled: true, config: { phone_number: "+33600000000", note: "kept" },
  callerAudio: "music" as const, callerID: "company" as const, acceptKey: false, announcement: "", callLimit: "", maxMinutes: "",
};

describe("outside number settings", () => {
  test("a plain number forwards automatically: no forward options are written", () => {
    const config = numberConfigFrom(base);
    expect(config).toEqual({ phone_number: "+33612345678", note: "kept" });
    expect(forwardSummary(forwardOptionsOf(config))).toEqual([]);
  });

  test("only the options that were turned on are written", () => {
    const config = numberConfigFrom({ ...base, callerAudio: "ringing", callerID: "caller", acceptKey: true, announcement: " Call from the shop. ", callLimit: "1", maxMinutes: "30" });
    expect(config.forward).toEqual({ caller_audio: "ringing", caller_id: "caller", accept_key: true, announcement: "Call from the shop.", concurrent_call_limit: 1, max_duration_sec: 1800 });
    expect(forwardSummary(forwardOptionsOf(config))).toEqual(["press 1 to accept", "shows the caller's number", "caller hears ringing", "one call at a time", "calls end after 30 min"]);
  });

  test("turning every option off removes the forward options again", () => {
    const config = numberConfigFrom({ ...base, config: { phone_number: "+33612345678", forward: { accept_key: true } } });
    expect(config.forward).toBeUndefined();
  });

  test("usage reads in words", () => {
    expect(usageLine(undefined)).toBe("Last 24h: no call");
    expect(usageLine({ destination_id: "mobile", name: "Duty mobile", kind: "pstn", rings: 5, answered: 3, seconds: 754 })).toBe("Last 24h: 3 answered of 5 · 13 min");
  });

  test("a SIP address keeps its own field", () => {
    const config = numberConfigFrom({ ...base, kind: "sip", target: "sip:desk@example.com", config: {} });
    expect(config).toEqual({ uri: "sip:desk@example.com" });
    expect(outsideNumberTarget({ id: "desk", name: "Desk", kind: "sip", enabled: true, config })).toBe("sip:desk@example.com");
  });
});

describe("forwarding and dialling rules", () => {
  test("the countries ordinary calls can reach are read and written beside the forwarding rules", () => {
    const form = rulesFormFrom({ allowed_country_codes: ["33"], block_premium: true, effective_country_codes: ["33"], dial_country_codes: ["33", "32"] });
    expect(form.dialCodes).toBe("33, 32");
    expect(rulesBody({ ...form, dialCodes: "+33; 44 " })).toEqual({ allowed_country_codes: ["33"], block_premium: true, dial_country_codes: ["33", "44"] });
    expect(rulesBody({ ...form, dialCodes: "" }).dial_country_codes).toEqual([]);
  });

  test("a server without the dialling rule is not sent one", () => {
    const form = rulesFormFrom({ allowed_country_codes: ["*"], block_premium: false, effective_country_codes: ["*"] });
    expect(form.dialCodes).toBeUndefined();
    expect(rulesBody(form)).toEqual({ allowed_country_codes: ["*"], block_premium: false });
  });
});
