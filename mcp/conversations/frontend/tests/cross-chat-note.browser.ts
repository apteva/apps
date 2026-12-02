import { expect, test } from "@playwright/test";

// A note another agent left from a different chat says which chat it came from;
// an ordinary agent reply carries no such line.
for (const host of ["dashboard", "external"]) {
  test(`${host}: a note names the chat it came from`, async ({ page, request }) => {
    await request.post("/reset");
    const chat = host === "dashboard" ? "chat-operator" : "chat-visitor-a";
    const at = (second: number) => new Date(Date.UTC(2026, 11, 2, 9, 0, second)).toISOString();
    await request.post("/append-message", { data: { id: 1, conversation_id: chat, role: "agent", agent_id: 41, phase: "final", components: [], created_at: at(0),
      content: "The budget is confirmed at 4,200 EUR." } });
    await request.post("/append-message", { data: { id: 2, conversation_id: chat, role: "agent", agent_id: 43, phase: "final", components: [], created_at: at(1),
      content: "The Falcon budget is going up to **5,000 EUR**.",
      metadata: { agent_hop: 1, target_agent_ids: [41], note: { from_agent_id: 43, from_conversation_id: "chat-planning", from_conversation_title: "Launch planning" } } } });
    await page.goto(`/?host=${host}`);
    await expect(page.getByTitle("Live")).toBeVisible();
    const notes = page.locator("[data-message-note]");
    await expect(notes).toHaveCount(1);
    await expect(notes.first()).toHaveText("Note from “Launch planning”");
    await expect(page.locator(".chat-md strong", { hasText: "5,000 EUR" })).toBeVisible();
    await page.screenshot({ path: test.info().outputPath("cross-chat-note.png") });
  });
}
