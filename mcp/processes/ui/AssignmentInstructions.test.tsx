import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act, useState } from "react";
import { AssignmentInstructions } from "./Assignments";
const browser = new Window();
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  HTMLElement: browser.HTMLElement,
  Event: browser.Event,
  IS_REACT_ACT_ENVIRONMENT: true,
});
const { createRoot } = await import("react-dom/client");
const roots: ReturnType<typeof createRoot>[] = [];
afterEach(async () => {
  for (const r of roots.splice(0)) await act(async () => r.unmount());
  document.body.innerHTML = "";
});

async function type(textarea: Element, value: string) {
  await act(async () => {
    const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value")!.set!;
    setter.call(textarea, value);
    textarea.dispatchEvent(new window.Event("input", { bubbles: true }) as any);
  });
}

test("assignment instructions edit as instructions, with the 16 KB limit shown", async () => {
  const div = document.createElement("div");
  document.body.appendChild(div);
  const root = createRoot(div as any);
  roots.push(root);
  let saved = "";
  function Host() {
    const [v, setV] = useState("");
    return <AssignmentInstructions value={v} onChange={(x) => { saved = x; setV(x); }} />;
  }
  await act(async () => root.render(<Host />));
  expect(div.querySelector("label")!.textContent).toBe("Assignment instructions");
  expect(div.textContent).toContain("Parameters are data; these are instructions.");
  const textarea = div.querySelector("textarea")!;
  await type(textarea, "TikTok account 86 only.");
  expect(saved).toBe("TikTok account 86 only.");
  expect(textarea.getAttribute("aria-invalid")).toBeNull();
  await type(textarea, "x".repeat(16 * 1024 + 1));
  expect(textarea.getAttribute("aria-invalid")).toBe("true");
  expect(div.textContent).toContain("too long to save");
});
