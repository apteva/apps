import { expect, test } from "bun:test";
import { createConversationLocalization } from "../src/i18n";
import { catalog } from "../src/locales";

test("regional locales select app dictionaries, preserve regional formatting, and safely fall back", () => {
  const fr = createConversationLocalization({ locale: "fr-CA" });
  expect(fr.locale).toBe("fr-CA");
  expect(fr.t("chat.history")).toBe("Historique");
  expect(createConversationLocalization({ locale: "es-MX" }).t("chat.new")).toBe("Nueva conversación");
  expect(createConversationLocalization({ locale: "de-DE" }).t("chat.empty")).toBe("No messages yet — say something.");
  expect(createConversationLocalization({ locale: "invalid_!", timeZone: "invalid" }).locale).toBe("en");
  expect(createConversationLocalization({ timeZone: "invalid" }).timeZone).toBeUndefined();
});

test("host copy overrides selected keys, supports empty strings, and follows locale plural rules", () => {
  const fr = createConversationLocalization({ locale: "fr-FR", messages: {
    "chat.empty": "Bonjour {name}", "chat.placeholder": "",
    "inbox.count": { one: "{count} demande", other: "{count} demandes" },
  } });
  expect(fr.t("chat.empty", { name: "<b>Camille</b>" })).toBe("Bonjour <b>Camille</b>");
  expect(fr.t("chat.placeholder")).toBe("");
  expect(fr.t("chat.history")).toBe("Historique");
  expect(fr.t("inbox.count", { count: 0 })).toBe("0 demande");
  expect(fr.t("inbox.count", { count: 2 })).toBe("2 demandes");
  expect(createConversationLocalization().t("inbox.count", { count: 0 })).toBe("0 items");
  expect(createConversationLocalization({ locale: "es" }).t("inbox.count", { count: 1 })).toBe("1 elemento");
});

test("absolute times use the supplied timezone and relative times use the supplied locale", () => {
  const fr = createConversationLocalization({ locale: "fr-FR", timeZone: "Europe/Paris" });
  const format = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" } as const;
  expect(fr.dateTime("2026-01-01 12:00:00", format)).toBe("13:00");
  expect(fr.dateTime("2026-07-01T12:00:00Z", format)).toBe("14:00");
  expect(fr.relativeTime("2026-01-01T12:00:00Z", Date.parse("2026-01-01T12:02:00Z"))).toBe("il y a 2 minutes");
  expect(fr.relativeTime("2026-01-01T12:03:00Z", Date.parse("2026-01-01T12:02:00Z"))).toBe("dans 1 minute");
  expect(fr.relativeTime("invalid")).toBe("");
  expect(fr.dateTime("invalid")).toBe("");
});

test("wake times name their day when it is not today, in the supplied timezone", () => {
  const en = createConversationLocalization({ locale: "en", timeZone: "Europe/Paris" });
  const fr = createConversationLocalization({ locale: "fr-FR", timeZone: "Europe/Paris" });
  const now = Date.parse("2026-11-28T14:04:00Z"); // Saturday 15:04 in Paris
  expect(en.wakeTime("2026-11-28T20:00:00Z", now)).toMatch(/^9:00\sPM$/);
  // Prod H Sites main: "Next wake 10:18 AM" was tomorrow's.
  expect(en.wakeTime("2026-11-29T09:18:49.528Z", now)).toMatch(/^tomorrow 10:18\sAM$/);
  expect(fr.wakeTime("2026-11-29T09:18:49.528Z", now)).toBe("demain 10:18");
  expect(en.wakeTime("2026-12-01T09:00:00Z", now)).toMatch(/^Tue 10:00\sAM$/);
  expect(en.wakeTime("2026-12-20T09:00:00Z", now)).toMatch(/^Dec 20, 2026(,| at) 10:00\sAM$/);
  // Calendar days follow the timezone, not UTC: 00:30 in Paris is tomorrow.
  expect(en.wakeTime("2026-11-28T23:30:00Z", Date.parse("2026-11-28T22:30:00Z"))).toMatch(/^tomorrow 12:30\sAM$/);
  expect(en.wakeTime("invalid", now)).toBe("");
});

test("all bundled translations preserve interpolation parameters", () => {
  const parameters = (message: string | object) => [...new Set((typeof message === "string" ? message : Object.values(message).join(" ")).match(/\{\w+\}/g) ?? [])].sort();
  for (const [key, translations] of Object.entries(catalog)) {
    expect(translations.length, key).toBe(3);
    for (const translation of translations.slice(1)) expect(parameters(translation), key).toEqual(parameters(translations[0]));
  }
});
