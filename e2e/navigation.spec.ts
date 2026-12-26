import { test, expect } from "@playwright/test";
import { appRail, loginAsDefault, waitForPageText } from "./helpers";

const ROUTE_CHANGE_TIMEOUT = 30000;

test.describe("Navigation", () => {
  test.beforeEach(async ({ page }) => {
    await loginAsDefault(page);
  });

  test("rail navigation works", async ({ page }) => {
    const rail = appRail(page);
    // Team lands on its first page, Agents.
    await rail.getByRole("link", { name: "Team" }).click();
    await expect(page).toHaveURL(/\/agents/, { timeout: ROUTE_CHANGE_TIMEOUT });
    await waitForPageText(page, "Agents");
    // Each destination renames the browser tab after itself (MUL-6222).
    await expect(page).toHaveTitle("Agents | Multica");

    await rail.getByRole("link", { name: "Chat" }).click();
    await expect(page).toHaveURL(/\/chat/, { timeout: ROUTE_CHANGE_TIMEOUT });
    await expect(page).toHaveTitle("Chat | Multica");

    // Work lands on its first page, Issues.
    await rail.getByRole("link", { name: "Work", exact: true }).click();
    await expect(page).toHaveURL(/\/issues/, { timeout: ROUTE_CHANGE_TIMEOUT });
    await waitForPageText(page, "All issues");
    await expect(page).toHaveTitle("Issues | Multica");
  });

  test("settings page loads via the rail", async ({ page }) => {
    await appRail(page).getByRole("link", { name: "Settings", exact: true }).click();
    await expect(page).toHaveURL(/\/settings/, { timeout: ROUTE_CHANGE_TIMEOUT });
    await waitForPageText(page, "Settings");

    await expect(page.getByRole("link", { name: "General" })).toBeVisible();
    await expect(page.getByRole("link", { name: "Members" })).toBeVisible();
  });

  test("agents page shows agent list", async ({ page }) => {
    await appRail(page).getByRole("link", { name: "Team" }).click();
    await expect(page).toHaveURL(/\/agents/, { timeout: ROUTE_CHANGE_TIMEOUT });
    await waitForPageText(page, "Agents");

    // Should show "Agents" heading
    await expect(page.locator("text=Agents").first()).toBeVisible();
  });

  // MUL-12122: the adapter moves these through the History API, so this holds
  // only while Next.js syncs that into `useSearchParams` and back/forward.
  test("changing only the query updates the page without requesting its route", async ({ page }) => {
    // Three routes to compile when it runs against a cold `next dev`.
    test.setTimeout(120000);
    const slug = new URL(page.url()).pathname.split("/")[1];
    const routeRequests: string[] = [];
    page.on("request", (request) => {
      if (request.headers().rsc) routeRequests.push(new URL(request.url()).pathname);
    });

    // Replace: a tab kept in the URL.
    await page.goto(`/${slug}/usage`, { waitUntil: "domcontentloaded" });
    const errorsTab = page.getByRole("tab", { name: "Errors" });
    await errorsTab.click({ timeout: ROUTE_CHANGE_TIMEOUT });
    await expect(page).toHaveURL(/\/usage\?tab=errors$/);
    await expect(errorsTab).toHaveAttribute("aria-selected", "true");
    await page.reload({ waitUntil: "domcontentloaded" });
    await expect(errorsTab).toHaveAttribute("aria-selected", "true", { timeout: ROUTE_CHANGE_TIMEOUT });

    // Push: each settings page is a history entry.
    await page.goto(`/${slug}/settings?tab=workspace`, { waitUntil: "domcontentloaded" });
    const general = page.getByRole("link", { name: "General", exact: true });
    const members = page.getByRole("link", { name: "Members", exact: true });
    await members.click({ timeout: ROUTE_CHANGE_TIMEOUT });
    await expect(page).toHaveURL(/\?tab=members$/);
    await expect(members).toHaveAttribute("aria-current", "page");
    await page.goBack();
    await expect(general).toHaveAttribute("aria-current", "page");
    await page.goForward();
    await expect(members).toHaveAttribute("aria-current", "page");

    expect(routeRequests.filter((path) => /\/(usage|settings)$/.test(path))).toEqual([]);
  });
});
