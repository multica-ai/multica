import { expect, test, type Locator, type Page } from "@playwright/test";
import pg from "pg";
import { API_BASE, type TestApiClient } from "./fixtures";
import { createTestApi, loginAsDefault } from "./helpers";

/** Opens the row with the mouse, then moves the pointer off the sidebar. */
async function openAndLeave(page: Page, link: Locator) {
  await link.click();
  await expect(link).toHaveAttribute("aria-current", "page", { timeout: 30000 });
  await page.mouse.move(900, 600);
  // The click leaves focus on the link: the state that used to keep the count hidden.
  await expect(link).toBeFocused();
}

const authHeaders = (api: TestApiClient, slug: string) => ({
  "Content-Type": "application/json",
  Authorization: `Bearer ${api.getToken()}`,
  "X-Workspace-Slug": slug,
});

/** Opens the app with a project of three issues, a pinned project, a notification, and counts turned on. */
async function openSeededSidebar(page: Page, run: () => Promise<void>) {
  const api = await createTestApi();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let inboxItemId: string | undefined;
  try {
    const project = await api.createProject("Sidebar counts", { status: "in_progress" });
    for (const title of ["First", "Second", "Third"]) await api.createIssue(title, { project_id: project.id });
    // Its own project: an open pinned project lights its pin, not its row under Projects.
    const pinned = await api.createProject("Pinned project", { status: "in_progress" });
    const slug = await loginAsDefault(page);
    const headers = authHeaders(api, slug);
    const prefs = await fetch(`${API_BASE}/api/issue-view-preferences`, {
      method: "PUT",
      headers,
      body: JSON.stringify({
        scope_type: "sidebar_projects",
        prefs: { hidden: [], order: [], projects: { showCount: true } },
      }),
    });
    expect(prefs.status).toBe(200);
    const pin = await fetch(`${API_BASE}/api/pins`, {
      method: "POST",
      headers,
      body: JSON.stringify({ item_type: "project", item_id: pinned.id }),
    });
    expect(pin.ok).toBe(true);
    const me = await (await fetch(`${API_BASE}/api/me`, { headers })).json();
    const inserted = await db.query(
      `INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, title)
       SELECT id, 'member', $2, 'mention', 'Sidebar notice' FROM workspace WHERE slug = $1 RETURNING id`,
      [slug, me.id],
    );
    inboxItemId = inserted.rows[0].id;
    await page.addInitScript(
      (key) => localStorage.setItem(key, JSON.stringify({ version: 3, state: { viewsShowCount: true } })),
      `multica_sidebar_tree:${slug}`,
    );
    await page.goto(`/${slug}/projects`, { waitUntil: "domcontentloaded" });
    await run();
  } finally {
    if (inboxItemId) await db.query("DELETE FROM inbox_item WHERE id = $1", [inboxItemId]);
    await db.end();
    await api.cleanup();
  }
}

const inboxRowOf = (page: Page) => page.locator("[class~='group/inbox']").filter({ hasText: "Sidebar notice" });
const pinRowOf = (page: Page) => page.locator("[class~='group/pin']").filter({ hasText: "Pinned project" });

test("sidebar rows show their count again once the pointer leaves the opened row", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openSeededSidebar(page, async () => {
    const projectRow = page
      .locator("[class~='group/row']")
      .filter({ has: page.getByRole("button", { name: "Issues in Sidebar counts" }) });
    const projectLink = projectRow.getByRole("link", { name: "Sidebar counts" });
    const projectCount = projectRow.getByText("3", { exact: true });
    const addIssue = projectRow.getByRole("button", { name: "New issue in Sidebar counts" });
    await expect(projectCount).toHaveCSS("opacity", "1", { timeout: 30000 });

    await projectRow.hover();
    await expect(projectCount).toHaveCSS("opacity", "0");
    await expect(addIssue).toHaveCSS("opacity", "1");
    await openAndLeave(page, projectLink);
    await expect.soft(projectCount).toHaveCSS("opacity", "1");
    await expect.soft(addIssue).toHaveCSS("opacity", "0");

    // Keyboard focus still swaps the count for the row's button.
    await page.keyboard.press("Tab");
    await expect(addIssue).toBeFocused();
    await expect(addIssue).toHaveCSS("opacity", "1");
    await expect(projectCount).toHaveCSS("opacity", "0");

    const viewRow = page
      .locator("[class~='group/row']")
      .filter({ has: page.getByRole("link", { name: "All issues" }) });
    const viewLink = viewRow.getByRole("link", { name: "All issues" });
    const viewCount = viewRow.getByText(/^\d+$/);
    const viewMenu = viewRow.locator("button[aria-haspopup='menu']");
    await openAndLeave(page, viewLink);
    await expect.soft(viewCount).toHaveCSS("opacity", "1");
    await expect.soft(viewMenu).toHaveCSS("opacity", "0");
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    await expect(viewLink).toBeFocused();
    await expect.soft(viewCount).toHaveCSS("opacity", "0");
    await expect.soft(viewMenu).toHaveCSS("opacity", "1");

    const pinRow = pinRowOf(page);
    const pinLink = pinRow.getByRole("link");
    const unpin = pinRow.getByRole("button", { name: "Unpin" });
    await openAndLeave(page, pinLink);
    await expect.soft(unpin).toHaveCSS("opacity", "0");
    // The pinned row itself takes keyboard focus before its link does.
    await page.keyboard.press("Shift+Tab");
    await expect(pinRow).toBeFocused();
    await expect.soft(unpin).toHaveCSS("opacity", "1");

    const inboxRow = inboxRowOf(page);
    const archive = inboxRow.getByRole("button", { name: "Archive" });
    await openAndLeave(page, inboxRow.getByRole("link"));
    await expect.soft(archive).toHaveCSS("opacity", "0");
    await page.keyboard.press("Tab");
    await expect(archive).toBeFocused();
    await expect(archive).toHaveCSS("opacity", "1");
  });
});

test.describe("on a touch screen", () => {
  // A tablet: the sidebar stays open and nothing can hover.
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 1180, height: 820 } });

  test("tapping a pinned or Inbox row brings up its button, which can then be tapped", async ({ page }) => {
    await openSeededSidebar(page, async () => {
      expect(await page.evaluate(() => matchMedia("(hover: none)").matches)).toBe(true);

      const pinRow = pinRowOf(page);
      await expect(pinRow).toBeVisible({ timeout: 30000 });
      await pinRow.getByRole("link").tap();
      await expect(pinRow.getByRole("link")).toHaveAttribute("aria-current", "page", { timeout: 30000 });
      const unpin = pinRow.getByRole("button", { name: "Unpin" });
      await expect(unpin).toHaveCSS("opacity", "1");
      await unpin.tap({ timeout: 5000 });
      await expect(pinRow).toHaveCount(0);

      const inboxRow = inboxRowOf(page);
      await inboxRow.getByRole("link").tap();
      await expect(inboxRow.getByRole("link")).toHaveAttribute("aria-current", "page", { timeout: 30000 });
      const archive = inboxRow.getByRole("button", { name: "Archive" });
      await expect(archive).toHaveCSS("opacity", "1");
      await archive.tap({ timeout: 5000 });
      await expect(inboxRow).toHaveCount(0);
    });
  });
});
