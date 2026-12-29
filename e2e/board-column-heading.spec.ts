import { expect, test, type Locator } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

// Check rendered text, not just the button box: a fixed-height header can
// still hide a second line or silently ellipsize the default labels.
async function expectFullLine(label: Locator) {
  const fits = await label.evaluate((el) => {
    const text = document.createRange();
    text.selectNodeContents(el);
    return text.getClientRects().length === 1 && el.scrollWidth <= el.clientWidth;
  });
  expect(fits).toBe(true);
}

test("project board fits status and handoff on one line without moving the first card", async ({ page }) => {
  const api = await createTestApi();
  try {
    const slug = await loginAsDefault(page);
    const project = await api.createProject("Launch checklist");
    await api.createIssue("Review release notes", { project_id: project.id, status: "todo" });
    await api.createIssue("Verify keyboard navigation", { project_id: project.id, status: "in_progress" });
    await page.goto(`/${slug}/projects/${project.id}?tab=issues`, { waitUntil: "domcontentloaded" });

    const columns = page.locator('[data-mc="board-column"]');
    const column = columns.filter({ hasText: "Verify keyboard navigation" });
    const handoff = column.getByRole("button", { name: "Hand to...", exact: true });
    const card = column.locator('[data-mc="board-card"]');
    const neighbor = columns.filter({ hasText: "Review release notes" }).locator('[data-mc="board-card"]');
    await expect(handoff).toBeAttached();
    await expect(neighbor).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    const top = await neighbor.evaluate((el) => el.getBoundingClientRect().top);
    const cardTop = () => card.evaluate((el) => el.getBoundingClientRect().top);
    expect(await column.evaluate((el) => el.offsetWidth)).toBe(280);
    expect(await cardTop()).toBe(top);

    await column.hover();
    await expect(handoff).toHaveCSS("opacity", "1");
    await expectFullLine(column.getByText("In Progress", { exact: true }));
    await expectFullLine(handoff.getByText("Hand to...", { exact: true }));
    expect(await cardTop()).toBe(top);

    await page.mouse.move(0, 0);
    await column.getByRole("button", { name: "More actions" }).focus();
    await page.keyboard.press("Shift+Tab");
    await expect(handoff).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(handoff).toHaveAttribute("aria-expanded", "true");
    expect(await cardTop()).toBe(top);
  } finally {
    await api.cleanup();
  }
});
