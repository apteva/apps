import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import Notes, { noteStatus, type Note } from "./Notes";
import { noteCountLabel } from "./ProjectAssignments";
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
const base: Note = { note_id: "n1", body: "Mention the launch", standing: false, state: "open", author: "operator", created_at: "2026-12-03T10:00:00Z", revision: 1 };

test("note status labels", () => {
  expect(noteStatus(base)).toBe("Next run");
  expect(noteStatus({ ...base, run_count: 1 })).toBe("Open, carried over");
  expect(noteStatus({ ...base, run_count: 3, skipped: true })).toBe("Not acted on by 3 runs");
  expect(noteStatus({ ...base, standing: true, run_count: 5 })).toBe("Every run");
  expect(noteStatus({ ...base, state: "handled", handled_by_run_id: "run-2" })).toBe("Handled by run run-2");
  expect(noteStatus({ ...base, state: "dismissed" })).toBe("Dismissed");
  expect(noteCountLabel(1)).toBe("1 note for next run");
  expect(noteCountLabel(3)).toBe("3 notes for next run");
});

test("operator adds a standing note and dismisses one", async () => {
  const calls: { path: string; method?: string; body?: any }[] = [];
  let notes: Note[] = [base];
  const api = async (path: string, method?: string, body?: any) => {
    calls.push({ path, method, body });
    if (method === "POST" && path.endsWith("/notes")) {
      notes = [...notes, { ...base, note_id: "n2", body: body.body, standing: body.standing }];
      return notes[1];
    }
    if (method === "POST" && path.startsWith("/notes/")) {
      notes = notes.filter(n => `/notes/${n.note_id}` !== path);
      return {};
    }
    return { notes };
  };
  const div = document.createElement("div");
  document.body.appendChild(div);
  const root = createRoot(div as any);
  roots.push(root);
  const assignment = { id: "a1", process_id: "p", revision: 1, name: "Weekly", owner_agent_id: 7, procedure_version: 1, follow_latest: true, parameters: {}, status: "active", sync_pending: false, sync_error: "" };
  await act(async () => root.render(<Notes assignment={assignment} api={api} />));
  const toggle = div.querySelector("button")!;
  expect(toggle.textContent).toBe("Notes for next run (1)");
  await act(async () => toggle.dispatchEvent(new window.Event("click", { bubbles: true }) as any));
  expect(div.textContent).toContain("Mention the launch");
  const textarea = div.querySelector("textarea")!;
  await act(async () => {
    const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value")!.set!;
    setter.call(textarea, "Keep it short");
    textarea.dispatchEvent(new window.Event("input", { bubbles: true }) as any);
  });
  const standing = [...div.querySelectorAll("label")].find(l => l.textContent?.includes("standing"))!.querySelector("input")!;
  await act(async () => (standing as any).click());
  const add = [...div.querySelectorAll("button")].find(b => b.textContent === "Add note")!;
  await act(async () => add.dispatchEvent(new window.Event("click", { bubbles: true }) as any));
  expect(calls.find(c => c.method === "POST" && c.path === "/assignments/a1/notes")?.body).toEqual({ body: "Keep it short", standing: true });
  expect(div.textContent).toContain("Every run");
  const dismiss = [...div.querySelectorAll("button")].find(b => b.textContent === "Dismiss")!;
  await act(async () => dismiss.dispatchEvent(new window.Event("click", { bubbles: true }) as any));
  expect(calls.find(c => c.path === "/notes/n1")?.body).toEqual({ state: "dismissed", expected_revision: 1 });
  expect(div.textContent).not.toContain("Mention the launch");
});
