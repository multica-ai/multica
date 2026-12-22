import { expect, test, type Locator, type Page } from "@playwright/test";
import pg from "pg";
import { API_BASE } from "./fixtures";
import { createTestApi, loginAsDefault } from "./helpers";

/** Opens the row with the mouse, then moves the pointer off the sidebar. */
async function openAndLeave(page: Page, link: Locator) {
  await link.click();
  await expect(link).toHaveAttribute("aria-current", "page", { timeout: 30000 });
  await page.mouse.move(900, 600);
  // The click leaves focus on the link: the state that used to keep the count hidden.
  await expect(link).toBeFocused();
}

test("sidebar rows show their count again once the pointer leaves the opened row", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  const api = await createTestApi();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let inboxItemId: string | undefined;
  try {
    const project = await api.createProject("Sidebar counts", { status: "in_progress" });
    for (const title of ["First", "Second", "Third"]) await api.createIssue(title, { project_id: project.id });
    const slug = await loginAsDefault(page);
    const prefs = await fetch(`${API_BASE}/api/issue-view-preferences`, {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${api.getToken()}`,
        "X-Workspace-Slug": slug,
      },
      body: JSON.stringify({
        scope_type: "sidebar_projects",
        prefs: { hidden: [], order: [], projects: { showCount: true } },
      }),
    });
    expect(prefs.status).toBe(200);
    const inserted = await db.query(
      `INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, title)
       SELECT w.id, 'member', m.user_id, 'mention', 'Sidebar notice'
       FROM workspace w JOIN member m ON m.workspace_id = w.id WHERE w.slug = $1 RETURNING id`,
      [slug],
    );
    inboxItemId = inserted.rows[0].id;
    await page.addInitScript(
      (key) => localStorage.setItem(key, JSON.stringify({ version: 3, state: { viewsShowCount: true } })),
      `multica_sidebar_tree:${slug}`,
    );
    await page.goto(`/${slug}/projects`, { waitUntil: "domcontentloaded" });

    const projectRow = page.locator("[class~='group/row']").filter({ has: page.getByRole("button", { name: "Issues in Sidebar counts" }) });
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

    const viewRow = page.locator("[class~='group/row']").filter({ has: page.getByRole("link", { name: "All issues" }) });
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

    const inboxRow = page.locator("[class~='group/inbox']").filter({ hasText: "Sidebar notice" });
    const archive = inboxRow.getByRole("button", { name: "Archive" });
    await openAndLeave(page, inboxRow.getByRole("link"));
    await expect.soft(archive).toHaveCSS("opacity", "0");
    await page.keyboard.press("Tab");
    await expect(archive).toBeFocused();
    await expect(archive).toHaveCSS("opacity", "1");
  } finally {
    if (inboxItemId) await db.query("DELETE FROM inbox_item WHERE id = $1", [inboxItemId]);
    await db.end();
    await api.cleanup();
  }
});
