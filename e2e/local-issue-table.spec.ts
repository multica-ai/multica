import { expect, test, type Page, type Response } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { createTestApi, loginAsDefault } from "./helpers";

// Once the local search index has synced, the issue list, board and table are
// answered from it (MUL-10738): moving between surfaces sends no issue table
// request, and writes made elsewhere arrive through one catch-up.

function isSearchIndexChanges(res: Response): boolean {
  return res.url().includes("/api/search-index/changes") && res.ok();
}

/** Issue table requests the page sends from now on, minus agent-task facets, which only the server answers. */
function watchTableRequests(page: Page): string[] {
  const seen: string[] = [];
  page.on("request", (req) => {
    if (!req.url().includes("/api/issues/table/")) return;
    if (req.postData()?.includes('"working_agents"')) return;
    seen.push(req.url());
  });
  return seen;
}

test.describe("Local issue table", () => {
  let api: TestApiClient;

  test.beforeEach(async () => {
    api = await createTestApi();
  });

  test.afterEach(async () => {
    await api.cleanup();
  });

  test("answers surfaces from the local copy and follows writes made elsewhere", async ({ page }) => {
    const token = `lit${Date.now().toString(36)}`;
    const moved = await api.createIssue(`${token} moves`, {
      status: "todo",
      assignee_type: "member",
      assignee_id: await api.getUserId(),
    });

    const synced = page.waitForResponse(isSearchIndexChanges, { timeout: 45_000 });
    const slug = await loginAsDefault(page);
    await synced;
    // The worker reports readiness right after its first catch-up completes.
    await page.waitForTimeout(500);

    const tableRequests = watchTableRequests(page);
    // A surface this page has not shown yet asks new table queries.
    await page.getByRole("link", { name: "My work" }).first().click();
    await page.waitForURL(`**/${slug}/issues?view=my_work`);
    await expect(page.getByText(`${token} moves`)).toBeVisible();
    await page.getByRole("link", { name: "All issues" }).first().click();
    await page.waitForURL(`**/${slug}/issues`);
    await expect(page.getByText(`${token} moves`)).toBeVisible();
    expect(tableRequests).toEqual([]);

    const caughtUp = page.waitForResponse(isSearchIndexChanges, { timeout: 30_000 });
    await api.updateIssue(moved.id, { title: `${token} renamed elsewhere` });
    await caughtUp;
    await expect(page.getByText(`${token} renamed elsewhere`)).toBeVisible({ timeout: 15_000 });
    expect(tableRequests).toEqual([]);
  });
});
