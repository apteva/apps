import { expect, test, type Page } from "@playwright/test";

test.use({ timezoneId: "Europe/Paris", locale: "en-GB" });

const file = {
  id: 1, name: "note.txt", folder: "/", size_bytes: 5, content_type: "application/zip", sha256: "abc",
  visibility: "public", created_at: "2026-12-24 13:27:43", updated_at: "2026-12-24 13:27:43", url: "https://files.example/note.txt",
};

async function open(page: Page) {
  await page.route("**/api/apps/storage/**", (route) => new URL(route.request().url()).pathname.includes("/ui/")
    ? route.continue()
    : route.fulfill({ json: { files: [file], folders: [], offset: 0, total: 1, total_files: 1, total_folders: 0 } }));
  await page.goto("/");
  await page.getByRole("button", { name: "note.txt", exact: true }).click();
}

test("stored UTC times are shown in the viewer's timezone", async ({ page }) => {
  await open(page);
  await expect(page.locator("td.storage-date")).toContainText("14:27");
  await expect(page.getByLabel("File details")).toContainText("14:27");
});

test("the share link stays visible when the clipboard is unavailable", async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: undefined });
    document.execCommand = () => false;
  });
  await open(page);
  await page.getByRole("button", { name: "Copy link" }).click();
  const dialog = page.getByRole("dialog", { name: "Share link" });
  await expect(dialog.getByLabel("Link")).toHaveValue(file.url);
  await expect(dialog.getByRole("status")).toHaveText("Select the link and copy it manually.");
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
});

test("sharing copies the link", async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: { writeText: async (text: string) => { (window as any).copied = text; } } });
  });
  await open(page);
  await page.getByRole("button", { name: "Copy link" }).click();
  await expect(page.getByRole("dialog", { name: "Share link" }).getByRole("status")).toHaveText("Copied");
  expect(await page.evaluate(() => (window as any).copied)).toBe(file.url);
});
