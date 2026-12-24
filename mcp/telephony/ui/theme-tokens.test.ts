import { describe, expect, test } from "bun:test";
import { join } from "node:path";

// Colour names the dashboard theme defines (`--color-*`). A class built on any
// other name has no rule in the dashboard stylesheet and simply does nothing.
const COLOURS = new Set([
  "bg", "bg-card", "bg-subtle", "bg-hover", "bg-input", "bg-overlay",
  "text", "text-muted", "text-dim",
  "border", "border-subtle", "border-strong",
  "accent", "accent-hover", "accent-muted",
  "success", "warn", "error", "info", "recurring", "transparent", "current", "inherit",
]);
// Utilities that share a prefix with colours but say something else.
const OTHER: Record<string, RegExp> = {
  bg: /^(none|cover|contain|center|fixed)$/,
  text: /^(xs|sm|base|lg|xl|\dxl|left|right|center|wrap|nowrap|balance|pretty|ellipsis)$/,
  border: /^([trblxy]|[trblxy]-\d|\d|collapse|separate|dashed|dotted|solid|none)$/,
  outline: /^(none|\d|offset-\d|hidden)$/,
  divide: /^[xy](-\d)?$/,
  ring: /^(\d|inset|offset-\d)$/,
};

function unknownClasses(source: string): string[] {
  const found = new Set<string>();
  // Arbitrary values (text-[13px], max-h-[90vh]) only exist when the host build saw them.
  for (const [value] of source.matchAll(/(?<![\w$.])[a-z][a-z-]*-\[[^\]\s]+\]/g)) found.add(value);
  for (const [, prefix, rest] of source.matchAll(/(?<=["'`\s:])(bg|text|border|outline|divide|ring)-([a-z0-9][a-z0-9-]*)(?:\/\d+)?(?=["'`\s])/g)) {
    // border-l-warn and friends carry a side before the colour.
    const name = prefix === "border" ? rest.replace(/^[trblxy]-(?=[a-z])/, "") : rest;
    if (!COLOURS.has(name) && !OTHER[prefix].test(rest)) found.add(`${prefix}-${rest}`);
  }
  return [...found].sort();
}

describe("panel theme classes", () => {
  test("the check recognises what the dashboard cannot style", () => {
    expect(unknownClasses(`"rounded bg-bg-muted text-[13px]" "hover:bg-red-500 text-warning border-danger/30"`))
      .toEqual(["bg-bg-muted", "bg-red-500", "border-danger", "text-[13px]", "text-warning"]);
    expect(unknownClasses(`"border-b border-l-warn text-xs text-text-muted bg-bg-subtle/40 focus:border-text-dim outline-none"`)).toEqual([]);
  });

  test("every panel and widget uses only classes the dashboard stylesheet has", async () => {
    const problems: Record<string, string[]> = {};
    for await (const file of new Bun.Glob("*.tsx").scan(import.meta.dir)) {
      const unknown = unknownClasses(await Bun.file(join(import.meta.dir, file)).text());
      if (unknown.length) problems[file] = unknown;
    }
    expect(problems).toEqual({});
  });
});
