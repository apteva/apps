import { expect, test, type Page } from "@playwright/test";

const stamp = "2026-12-24 13:27:43";
const file = (id: number, name: string, folder = "/", visibility = "private") => ({
  id, name, folder, visibility, size_bytes: 5, content_type: "application/zip", sha256: "abc", created_at: stamp, updated_at: stamp, url: "",
});
const docs = { name: "Docs", path: "/Docs/", file_count: 12, updated_at: stamp };

interface Call { method: string; path: string; query: Record<string, string>; body: any }

/** A small Storage: /Docs/ with one file, note.zip at the top. */
async function storage(page: Page, options: { fail?: (call: Call) => string | undefined; at?: string } = {}) {
  const calls: Call[] = [];
  // Native dialogs block the page and look foreign; the panel must not use any.
  page.on("dialog", (dialog) => { throw new Error(`native dialog: ${dialog.message()}`); });
  await page.route("**/apps/storage/page**", async (route) =>
    route.fulfill({ contentType: "text/html", body: await (await page.request.get("/")).text() }));
  await page.route("**/api/apps/storage/**", async (route) => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname.includes("/ui/")) return route.continue();
    const call = {
      method: request.method(), path: url.pathname.replace("/api/apps/storage", ""), query: Object.fromEntries(url.searchParams),
      body: request.headers()["content-type"]?.includes("json") ? request.postDataJSON() : undefined,
    };
    calls.push(call);
    const error = options.fail?.(call);
    if (error) return route.fulfill({ status: 409, json: { error } });
    if (call.path === "/browse") {
      const { q, folder } = call.query;
      const files = q ? [file(2, "report.zip", "/Docs/Deep/")] : folder === "/" ? [file(1, "note.zip")] : [file(2, "report.zip", folder)];
      const folders = folder === "/" && !q ? [docs] : [];
      return route.fulfill({ json: { files, folders, offset: 0, total: files.length + folders.length, total_files: files.length, total_folders: folders.length } });
    }
    if (call.path.endsWith("/url")) return route.fulfill({ json: { url: "https://files.example/signed" } });
    if (call.method === "PATCH") return route.fulfill({ json: { file: { ...file(1, "note.zip"), ...call.body } } });
    return route.fulfill({ json: { ok: true } });
  });
  await page.goto(options.at ?? "/");
  return { calls, last: (method: string) => calls.filter((call) => call.method === method).at(-1) };
}

const row = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const crumbs = (page: Page) => page.getByRole("navigation", { name: "Current folder" });

test("search looks below the open folder and leads to the file's folder", async ({ page }) => {
  const { last } = await storage(page);
  await row(page, "Docs").click();
  await expect(crumbs(page)).toContainText("Docs");
  await page.getByRole("searchbox", { name: "Search files" }).fill(" report ");
  await expect.poll(() => last("GET")?.query.q).toBe("report");
  expect(last("GET")?.query).toMatchObject({ folder: "/Docs/", offset: "0" });
  await expect(page.getByText("/Docs/Deep/", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: /^report\.zip/ }).click();
  await page.getByRole("button", { name: "Open folder" }).click();
  await expect(crumbs(page)).toContainText("Deep");
  await expect(page.getByRole("searchbox", { name: "Search files" })).toHaveValue("");
  expect(last("GET")?.query.q).toBeUndefined();
});

test("columns sort largest and newest first, then reverse", async ({ page }) => {
  const { last } = await storage(page);
  for (const [name, sort] of [["Size", "size_desc"], ["Size", "size_asc"], ["Modified", "modified_desc"], ["Name", "name_asc"], ["Name", "name_desc"]]) {
    await page.getByRole("columnheader", { name }).getByRole("button").click();
    await expect.poll(() => last("GET")?.query.sort).toBe(sort);
  }
  await expect(page.getByRole("columnheader", { name: "Name" })).toHaveAttribute("aria-sort", "descending");
});

test("Back, Forward and reload follow folders on Storage's own page", async ({ page }) => {
  await storage(page, { at: "/apps/storage/page?project_id=p1" });
  await row(page, "Docs").click();
  await expect(page).toHaveURL(/project_id=p1&folder=%2FDocs%2F$/);
  await page.goBack();
  await expect(row(page, "note.zip")).toBeVisible();
  await expect(page).toHaveURL(/project_id=p1$/);
  await page.goForward();
  await expect(row(page, "report.zip")).toBeVisible();
  await page.reload();
  await expect(crumbs(page)).toContainText("Docs");
});

test("switching project starts at the top instead of the other project's folder", async ({ page }) => {
  const { last } = await storage(page, { at: "/apps/storage/page?folder=/Docs/" });
  await row(page, "report.zip").waitFor();
  await crumbs(page).getByRole("button").first().click();
  await row(page, "Docs").click();
  await expect(crumbs(page)).toContainText("Docs");
  // The dashboard unmounts the panel while it loads the other project.
  await page.evaluate(() => (window as any).openProject(null));
  await expect(page.getByText("Another page")).toBeVisible();
  await page.evaluate(() => (window as any).openProject("p2"));
  await expect(row(page, "note.zip")).toBeVisible();
  expect(last("GET")?.query).toMatchObject({ project_id: "p2", folder: "/" });
  await expect(page).toHaveURL(/\/apps\/storage\/page$/);
});

test("inside another page the address is left alone", async ({ page }) => {
  await storage(page);
  await row(page, "Docs").click();
  await expect(crumbs(page)).toContainText("Docs");
  expect(new URL(page.url()).search).toBe("");
});

test("a file can be renamed and moved", async ({ page }) => {
  let refuse = true;
  const { last } = await storage(page, { fail: (call) => call.method === "PATCH" && refuse ? "a file with this name exists" : undefined });
  await page.getByRole("button", { name: "Rename or move note.zip" }).click();
  const dialog = page.getByRole("dialog", { name: "Rename or move" });
  await expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
  await dialog.getByLabel("Name").fill("a/b.zip");
  await expect(dialog.getByRole("alert")).toContainText("cannot contain slashes");
  await dialog.getByLabel("Name").fill("final.zip");
  await dialog.getByLabel("Folder").fill("Docs/2026");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("a file with this name exists");
  refuse = false;
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toHaveCount(0);
  expect(last("PATCH")).toMatchObject({ path: "/files/1", body: { name: "final.zip", folder: "/Docs/2026/" } });
  await expect(page.getByRole("status").filter({ hasText: "final.zip is now in /Docs/2026/" })).toBeVisible();
});

test("deleting a large folder needs its name", async ({ page }) => {
  const { last } = await storage(page);
  await page.getByRole("button", { name: "Delete Docs" }).click();
  const dialog = page.getByRole("dialog", { name: "Delete folder" });
  await expect(dialog).toContainText("the 12 files in it, including subfolders. You cannot undo it.");
  const confirm = dialog.getByRole("button", { name: "Delete folder" });
  await expect(confirm).toBeDisabled();
  await dialog.getByRole("textbox").fill("Docs");
  await confirm.click();
  await expect(page.getByText("Folder Docs deleted")).toBeVisible();
  expect(last("DELETE")).toMatchObject({ path: "/folders", query: { path: "/Docs/", project_id: "p1", install_id: "42" } });
});

test("private files share for a day, and earlier links can be revoked", async ({ page }) => {
  const { last } = await storage(page);
  await row(page, "note.zip").click();
  await page.getByRole("button", { name: "Share", exact: true }).click();
  const share = page.getByRole("dialog", { name: "Share file" });
  await share.getByRole("button", { name: "Create link" }).click();
  await expect(page.getByRole("dialog", { name: "Share link" }).getByLabel("Link")).toHaveValue("https://files.example/signed");
  expect(last("POST")?.body).toMatchObject({ ttl_seconds: 86400 });
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Share", exact: true }).click();
  await share.getByRole("button", { name: "Revoke earlier links" }).click();
  await expect(page.getByText("Shared links to note.zip no longer work")).toBeVisible();
  expect(last("PATCH")?.body).toEqual({ visibility: "private" });
});

test("making a file public asks first", async ({ page }) => {
  const { last } = await storage(page);
  await row(page, "note.zip").click();
  await page.getByRole("button", { name: "Make public" }).click();
  const dialog = page.getByRole("dialog", { name: "Make public" });
  await expect(dialog).toContainText("Anyone with the link");
  expect(last("PATCH")).toBeUndefined();
  await dialog.getByRole("button", { name: "Make public" }).click();
  await expect(page.getByText("note.zip is public")).toBeVisible();
});
