import { expect, test } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

// An archived project without a chat opens on the classic page, whose tabs share
// the header with the sidebar toggle. A member's active project opens on the chat.

for (const width of [360, 390, 1440]) {
  test(`project tabs leave the sidebar toggle reachable at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const api = await createTestApi();
    try {
      const project = await api.createProject("Project with a long title for header navigation");
      await api.archiveProject(project.id);
      const slug = await loginAsDefault(page);
      await page.goto(`/${slug}/projects/${project.id}`, { waitUntil: "domcontentloaded" });
      for (const tab of ["Overview", "Activity"]) {
        await page.getByRole("tab", { name: tab, exact: true }).click();
        await expect(page.getByRole("tab", { name: tab, exact: true })).toHaveAttribute("aria-selected", "true");
        const toggle = page.getByRole("button", { name: "Toggle right sidebar", exact: true });
        await toggle.click({ timeout: 5000 });
        if (width < 768) {
          await expect(page.getByRole("dialog")).toBeVisible();
          await page.keyboard.press("Escape");
          await expect(page.getByRole("dialog")).toBeHidden();
        } else {
          await toggle.click();
        }
      }
    } finally {
      await api.cleanup();
    }
  });
}

test("opening a project on Activity keeps the selected tab in view on mobile", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const api = await createTestApi();
  try {
    const project = await api.createProject("Project with a long title for header navigation");
    await api.archiveProject(project.id);
    const slug = await loginAsDefault(page);
    await page.goto(`/${slug}/projects/${project.id}?tab=activity`, { waitUntil: "domcontentloaded" });

    const activityTab = page.getByRole("tab", { name: "Activity", exact: true });
    await expect(activityTab).toHaveAttribute("aria-selected", "true");
    await expect(activityTab).toBeInViewport({ ratio: 0.99 });
  } finally {
    await api.cleanup();
  }
});
