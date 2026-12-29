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

  // #14180: the root metadata's site title must not show between two pages. It
  // lasts a few milliseconds, so record every change instead of polling.
  test("the tab title goes straight from one page to the next", async ({ page }) => {
    test.setTimeout(120000);
    await expect(page).toHaveTitle("Issues | Multica");
    const titles = await page.evaluateHandle(() => {
      const native = Object.getOwnPropertyDescriptor(Document.prototype, "title")!;
      const seen = [document.title];
      const record = () => {
        const title = native.get!.call(document) as string;
        if (title !== seen.at(-1)) seen.push(title);
      };
      Object.defineProperty(document, "title", {
        configurable: true,
        get: () => native.get!.call(document),
        set: (value: string) => {
          native.set!.call(document, value);
          record();
        },
      });
      for (const method of ["appendChild", "insertBefore", "removeChild"] as const) {
        const original = Node.prototype[method] as (...args: Node[]) => Node;
        Node.prototype[method] = function (this: Node, ...args: Node[]) {
          const result = original.apply(this, args);
          if (args[0]?.nodeName === "TITLE") record();
          return result;
        } as never;
      }
      return seen;
    });

    const visited = ["Issues | Multica"];
    const visit = async (link: string, title: string, settle: number) => {
      await appRail(page).getByRole("link", { name: link, exact: true }).click();
      await expect(page).toHaveTitle(title, { timeout: ROUTE_CHANGE_TIMEOUT });
      // Route metadata can land after the page has already named the tab.
      await page.waitForTimeout(settle);
      visited.push(title);
    };

    await visit("Team", "Agents | Multica", 500);
    await visit("Chat", "Chat | Multica", 500);
    await visit("Work", "Issues | Multica", 500);

    await page.route("**/*", async (route) => {
      if (route.request().headers().rsc) {
        await new Promise((resolve) => setTimeout(resolve, 300));
      }
      await route.continue();
    });
    await visit("Settings", "Settings | Multica", 1000);
    await visit("Team", "Agents | Multica", 1000);

    expect(await titles.jsonValue()).toEqual(visited);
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
