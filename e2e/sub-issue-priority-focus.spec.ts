import { expect, test } from "@playwright/test";
import { createTestApi } from "./helpers";

for (const reducedMotion of ["no-preference", "reduce"] as const) {
  test(`sub-issue priority survives status picker focus (${reducedMotion})`, async ({ page }) => {
    const api = await createTestApi();
    try {
      await page.emulateMedia({ reducedMotion });
      const workspace = (await api.getWorkspaces())[0]!;
      const parent = await api.createIssue("Review release checklist");
      const child = await api.createIssue("Verify keyboard navigation", {
        parent_issue_id: parent.id,
        priority: "high",
      });
      await page.addInitScript((token) => {
        localStorage.setItem("multica_token", token!);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.goto(`/${workspace.slug}/issues/${parent.identifier}`, { waitUntil: "domcontentloaded" });

      const row = page.locator('[class~="group/row"]').filter({ hasText: child.title });
      const priority = row.locator('[data-mc="priority-icon"]');
      const checkbox = row.getByRole("checkbox");
      const status = row.locator('[data-slot="popover-trigger"]').first();

      await status.click();
      await expect(page.locator('[data-slot="popover-content"][data-open]')).toBeVisible();
      await page.keyboard.press("Escape");
      await page.mouse.move(0, 0);
      await expect(status).toBeFocused();
      await expect(priority).toHaveCSS("opacity", "1");
      await expect(checkbox).toHaveCSS("opacity", "0");

      await status.click();
      await page.locator('[data-slot="popover-content"][data-open]').getByRole("button", { name: "Done", exact: true }).click();
      await page.mouse.move(0, 0);
      await expect.poll(async () => (await api.getIssue(child.id)).status).toBe("done");
      await expect(status).toBeFocused();
      await expect(checkbox).not.toBeChecked();
      await expect(priority).toHaveCSS("opacity", "1");
      await expect(checkbox).toHaveCSS("opacity", "0");

      // Keyboard selection still replaces the glyph with a visible checkbox.
      await page.keyboard.press("Shift+Tab");
      await expect(checkbox).toBeFocused();
      await expect(checkbox).toHaveCSS("opacity", "1");
      await expect(priority).toHaveCSS("opacity", "0");
      await page.keyboard.press("Tab");
      await expect(status).toBeFocused();
      await expect(priority).toHaveCSS("opacity", "1");
      await expect(checkbox).toHaveCSS("opacity", "0");

      await row.hover();
      await expect(checkbox).toHaveCSS("opacity", "1");
      await expect(priority).toHaveCSS("opacity", "0");
      await checkbox.click();
      await page.mouse.move(0, 0);
      await expect(checkbox).toBeChecked();
      await expect(page.getByRole("toolbar", { name: "1 selected" })).toBeVisible();
      await expect(checkbox).toHaveCSS("opacity", "1");
      await expect(priority).toHaveCSS("opacity", "0");
    } finally {
      await api.cleanup();
    }
  });
}
