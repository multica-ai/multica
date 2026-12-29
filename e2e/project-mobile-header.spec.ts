import { expect, test } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

for (const width of [360, 390, 1440]) {
  test(`the project header keeps its view switch and side panel reachable at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const api = await createTestApi();
    try {
      const project = await api.createProject("Project with a long title for header navigation");
      const slug = await loginAsDefault(page);
      await page.goto(`/${slug}/projects/${project.id}`, { waitUntil: "domcontentloaded" });
      const issuesTab = page.getByRole("tab", { name: /^Issues/ });
      const toggle = page.getByRole("button", { name: "Toggle right sidebar", exact: true });

      // The side panel starts closed on a phone and open on a wide screen.
      const wide = width >= 768;
      await expect(toggle).toHaveAttribute("aria-pressed", String(wide));
      for (const open of [!wide, wide]) {
        await toggle.click({ timeout: 5000 });
        await expect(toggle).toHaveAttribute("aria-pressed", String(open));
        await expect(issuesTab).toHaveCount(open ? 1 : 0);
      }

      for (const view of ["Issue board", "Chat"]) {
        await page.getByRole("button", { name: view, exact: true }).click({ timeout: 5000 });
        await expect(page.getByRole("button", { name: view, exact: true, pressed: true })).toBeVisible();
      }
      await page.getByRole("button", { name: "Project actions", exact: true }).click({ timeout: 5000 });
      await expect(page.getByRole("menuitem", { name: "Archive project", exact: true })).toBeVisible();
    } finally {
      await api.cleanup();
    }
  });
}

test("opening a project on Activity shows it in view on mobile and closes back to the chat", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const api = await createTestApi();
  try {
    const project = await api.createProject("Project with a long title for header navigation");
    const slug = await loginAsDefault(page);
    await page.goto(`/${slug}/projects/${project.id}?tab=activity`, { waitUntil: "domcontentloaded" });

    const activity = page.getByText("Activity", { exact: true });
    await expect(activity).toBeInViewport({ ratio: 0.99 });
    await page.getByRole("button", { name: "Close", exact: true }).click({ timeout: 5000 });
    await expect(activity).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Chat", exact: true, pressed: true })).toBeVisible();
  } finally {
    await api.cleanup();
  }
});
