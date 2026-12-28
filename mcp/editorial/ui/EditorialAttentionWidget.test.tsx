import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import Widget, { entryLink, whenLabel } from "./EditorialAttentionWidget";

const originalFetch = globalThis.fetch;
const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, { window, document: window.document, HTMLElement: window.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true });
let root: Root;
afterEach(async () => {
  await act(async () => root?.unmount());
  document.body.innerHTML = "";
  globalThis.fetch = originalFetch;
});

const mount = async (props: Record<string, unknown>, payload: unknown, ok = true) => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string) => {
    calls.push(String(url));
    const body = String(url).includes("/settings") ? { brands: [{ id: "h", name: "H Sites", color: "" }] } : payload;
    return { ok, status: ok ? 200 : 500, json: async () => body };
  }) as unknown as typeof fetch;
  const host = document.createElement("div");
  document.body.appendChild(host);
  await act(async () => {
    root = createRoot(host);
    root.render(<Widget appName="editorial" projectId="alpha" {...props} />);
  });
  return { host, calls };
};

test("lists entries with their label, channel and brand, and passes settings to the query", async () => {
  const { host, calls } = await mount({ widgetSettings: { brand_id: "h", gap_days: 10 } }, {
    entries: [
      { kind: "failed", label: "Failed", item_id: 1, release_id: 4, title: "Promo", brand_id: "h", channel: "TikTok", message: "Failed: token expired", at: "2026-12-05" },
      { kind: "gap", label: "Nothing planned", title: "H Sites", brand_id: "h", message: "Nothing planned in the next 10 days" },
    ],
    counts: { failed: 1, gap: 1 },
  });
  const attention = calls.find((c) => c.includes("/attention?"))!;
  expect(attention).toContain("brand_id=h");
  expect(attention).toContain("gap_days=10");
  const rows = host.querySelectorAll(".ea-row");
  expect(rows.length).toBe(2);
  expect(rows[0].textContent).toContain("Failed · TikTok · Failed: token expired · H Sites");
  expect(host.querySelector(".ea-counts")?.textContent).toContain("1 failed");
});

test("an empty result says nothing needs attention, and an error explains itself", async () => {
  let { host } = await mount({}, { entries: [], counts: {} });
  expect(host.textContent).toContain("Nothing needs attention.");
  await act(async () => root.unmount());
  document.body.innerHTML = "";
  ({ host } = await mount({}, { error: "boom" }, false));
  expect(host.textContent).toContain("boom");
});

test("dates read as today and tomorrow near now", () => {
  const now = new Date(2026, 11, 1, 9, 0);
  expect(whenLabel("2026-12-01", now)).toBe("Today");
  expect(whenLabel("2026-12-02", now)).toBe("Tomorrow");
  expect(whenLabel("", now)).toBe("");
});

test("rows link to the post they are about", () => {
  expect(entryLink({ item_id: 4 })).toBe("/apps/editorial/page?item=4");
  expect(entryLink({ item_id: 4, release_id: 9 })).toBe("/apps/editorial/page?item=4&tab=channels");
  expect(entryLink({})).toBe("/apps/editorial/page");
});
