import { expect, test } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

test("archive dialog keeps long project names clear of the close button on mobile", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const api = await createTestApi();
  try {
    const slug = await loginAsDefault(page);
    for (const title of ["海外移动端产品体验优化与消息通知设置整理", "MulticaMobileInternationalReleaseDocumentation"]) {
      const project = await api.createProject(title);
      // Empty projects archive immediately. Keep one issue open to require confirmation.
      const issue = await api.createIssue("Review release notes", { project_id: project.id });
      expect(issue.id).toBeTruthy();
      await page.goto(`/${slug}/projects/${project.id}?tab=overview`, { waitUntil: "domcontentloaded" });
      await page.getByRole("button", { name: "Project actions", exact: true }).click();
      await page.getByRole("menuitem", { name: "Archive project" }).click();

      const dialog = page.getByRole("dialog");
      await expect(dialog.getByRole("heading")).toContainText(title);
      const geometry = await dialog.evaluate((popup) => {
        const close = popup.querySelector(":scope > button")!.getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(popup.querySelector('[data-slot="dialog-title"]')!);
        return {
          overflow: popup.scrollWidth - popup.clientWidth,
          overlaps: Array.from(range.getClientRects()).some(
            (line) => line.right > close.left && line.left < close.right && line.top < close.bottom && line.bottom > close.top,
          ),
        };
      });
      expect(geometry).toEqual({ overflow: 0, overlaps: false });
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
    }
  } finally {
    await api.cleanup();
  }
});

test("project archive keeps its layout while the close button is hidden", async ({ page }) => {
  const api = await createTestApi();
  try {
    const project = await api.createProject("海外移动端产品体验优化与消息通知设置整理");
    await api.createIssue("Review release notes", { project_id: project.id });
    const slug = await loginAsDefault(page);
    await page.goto(`/${slug}/projects/${project.id}?tab=overview`, { waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: "Project actions", exact: true }).click();
    await page.getByRole("menuitem", { name: "Archive project" }).click();

    const dialog = page.getByRole("dialog");
    const confirm = dialog.getByRole("button", { name: "Archive", exact: true });
    await expect(confirm).toBeVisible();
    const height = await dialog.evaluate((popup) => popup.clientHeight);
    // Leave the intercepted request pending until the page closes.
    await page.route(`**/api/projects/${project.id}/archive`, () => {});
    await confirm.click();
    await expect(confirm).toBeDisabled();
    await expect(dialog.getByRole("button", { name: "Close" })).toHaveCount(0);
    expect(await dialog.evaluate((popup) => popup.clientHeight)).toBe(height);
  } finally {
    await api.cleanup();
  }
});
