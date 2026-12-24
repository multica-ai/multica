import { expect, test } from "@playwright/test";
import { appRail, createTestApi, loginAsDefault } from "./helpers";

// Needs a real browser: which `popstate` listener runs first, the router's or
// the field's, differs between browsers, and jsdom only knows one order.
test("a name being edited is saved when the browser's back button leaves the page", async ({ page }) => {
  const api = await createTestApi();
  try {
    const name = `Specs ${Date.now()}`;
    const folder = await api.createDocFolder(name);
    await loginAsDefault(page);
    await appRail(page).getByRole("link", { name: "Docs", exact: true }).click();

    // The row's actions are not there until it is hovered.
    await page.getByText(name, { exact: true }).first().hover();
    await page.getByRole("button", { name: `More actions for ${name}` }).click();
    await page.getByRole("menuitem", { name: "Rename" }).click();
    const input = page.getByRole("textbox", { name: "Rename" });
    await input.fill(`${name} renamed`);

    const saved = page.waitForResponse(
      (response) => response.request().method() !== "GET" && response.url().includes(folder.id),
      { timeout: 15000 },
    );
    await page.goBack();
    expect((await saved).ok()).toBe(true);
    await expect(page).toHaveURL(/\/issues/);
    await expect(input).toBeHidden();

    await page.goForward();
    await expect(page.getByText(`${name} renamed`, { exact: true }).first()).toBeVisible();
  } finally {
    await api.cleanup();
  }
});
