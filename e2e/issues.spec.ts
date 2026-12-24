import { test, expect } from "@playwright/test";
import pg from "pg";
import { loginAsDefault, createTestApi, reloadAppPage } from "./helpers";
import type { TestApiClient } from "./fixtures";

const DATABASE_URL =
  process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:5432/multica?sslmode=disable";

async function setIssueTimestamps(
  issueId: string,
  timestamps: { createdAt: Date; updatedAt?: Date },
) {
  const client = new pg.Client(DATABASE_URL);
  await client.connect();
  try {
    await client.query(
      `
        UPDATE issue
        SET created_at = $2, updated_at = $3
        WHERE id = $1
      `,
      [
        issueId,
        timestamps.createdAt.toISOString(),
        (timestamps.updatedAt ?? timestamps.createdAt).toISOString(),
      ],
    );
  } finally {
    await client.end();
  }
}

test.describe("Issues", () => {
  let api: TestApiClient;

  test.beforeEach(async ({ page }) => {
    api = await createTestApi();
    await loginAsDefault(page);
  });

  test.afterEach(async () => {
    if (api) {
      await api.cleanup();
    }
  });

  test("issues page loads with board view", async ({ page }) => {
    await api.createIssue("E2E Board View " + Date.now());
    await reloadAppPage(page);

    // Board columns should be visible
    await expect(page.locator("text=Backlog")).toBeVisible();
    await expect(page.locator("text=Todo")).toBeVisible();
    await expect(page.locator("text=In Progress")).toBeVisible();
  });

  test("can switch from board to list view", async ({ page }) => {
    const title = "E2E List Switch " + Date.now();
    await api.createIssue(title);
    await reloadAppPage(page);
    await expect(page.locator("text=Backlog")).toBeVisible();

    // Switch to list view
    await page.click("text=List");
    await expect(page.getByText(title)).toBeVisible();
  });

  test("can filter issues by created and updated dates", async ({ page }) => {
    const suffix = Date.now();
    const todayTitle = `E2E Date Today ${suffix}`;
    const oldTitle = `E2E Date Old ${suffix}`;
    const updatedTodayTitle = `E2E Date Updated Today ${suffix}`;
    await api.createIssue(todayTitle);
    const oldIssue = await api.createIssue(oldTitle);
    const updatedTodayIssue = await api.createIssue(updatedTodayTitle);
    const oldDate = new Date();
    oldDate.setDate(oldDate.getDate() - 8);
    await setIssueTimestamps(oldIssue.id, { createdAt: oldDate });
    await setIssueTimestamps(updatedTodayIssue.id, {
      createdAt: oldDate,
      updatedAt: new Date(),
    });

    await reloadAppPage(page);
    await expect(page.getByText(todayTitle)).toBeVisible();
    await expect(page.getByText(oldTitle)).toBeVisible();
    await expect(page.getByText(updatedTodayTitle)).toBeVisible();

    await page.getByRole("button", { name: "Filter", exact: true }).click();
    await page.getByRole("menuitem", { name: /^Date\b/ }).hover();
    await page.getByRole("menuitem", { name: "Today" }).click();

    await expect(page.getByRole("button", { name: /1 filter/i })).toBeVisible();
    await expect(page.getByText(todayTitle)).toBeVisible();
    await expect(page.getByText(oldTitle)).toBeHidden({ timeout: 10000 });
    await expect(page.getByText(updatedTodayTitle)).toBeHidden({ timeout: 10000 });

    await page.getByRole("button", { name: /1 filter/i }).click();
    const dateFilterItem = page.getByRole("menuitem", { name: /^Date\b/ });
    await dateFilterItem.focus();
    await page.keyboard.press("ArrowRight");
    const updatedDateField = page.getByRole("menuitemradio", { name: "Updated" });
    await expect(updatedDateField).toBeVisible();
    await updatedDateField.press("Enter");
    await expect(page.getByText(todayTitle)).toBeVisible();
    await expect(page.getByText(updatedTodayTitle)).toBeVisible();
    await expect(page.getByText(oldTitle)).toBeHidden({ timeout: 10000 });
  });

  test("can filter issues by custom created date", async ({ page }) => {
    const suffix = Date.now();
    const todayTitle = `E2E Date Custom Today ${suffix}`;
    const oldTitle = `E2E Date Custom Old ${suffix}`;
    await api.createIssue(todayTitle);
    const oldIssue = await api.createIssue(oldTitle);
    const oldDate = new Date();
    oldDate.setDate(oldDate.getDate() - 8);
    await setIssueTimestamps(oldIssue.id, { createdAt: oldDate });

    await reloadAppPage(page);
    await expect(page.getByText(todayTitle)).toBeVisible();
    await expect(page.getByText(oldTitle)).toBeVisible();

    await page.getByRole("button", { name: "Filter", exact: true }).click();
    await page.getByRole("menuitem", { name: /^Date\b/ }).hover();
    const customDateButton = page.getByRole("button", { name: "Custom date or range" });
    await expect(customDateButton).toBeVisible();
    await customDateButton.click();
    const todayDataDay = await page.evaluate(() => new Date().toLocaleDateString());
    await page.locator(`[data-day="${todayDataDay}"]`).click();
    await page.getByRole("button", { name: "Apply" }).click();
    await expect(page.getByText(todayTitle)).toBeVisible();
    await expect(page.getByText(oldTitle)).toBeHidden({ timeout: 10000 });
  });

  test("can create a new issue", async ({ page }) => {
    const newIssueButton = page.getByRole("button", { name: "New Issue" }).first();
    await expect(newIssueButton).toBeVisible();
    await newIssueButton.click();

    const title = "E2E Created " + Date.now();
    const titleInput = page.getByRole("textbox", { name: /^Title\b|Issue title/i });
    await expect(titleInput).toBeVisible();
    await titleInput.fill(title);
    await page.getByRole("button", { name: "Create issue" }).click();

    await expect(page.getByText("Issue created", { exact: true })).toBeVisible({ timeout: 10000 });
    await expect(
      page.getByRole("region", { name: /Notifications/ }).getByRole("listitem").filter({ hasText: title }),
    ).toBeVisible();

    await page.getByRole("button", { name: "View issue" }).click();
    await page.waitForURL(/\/issues\/[\w-]+/);
    await expect(page.locator("text=Properties")).toBeVisible();
  });

  test("narrow issue creation keeps writing space and the footer above the keyboard", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.keyboard.press("c");
    const dialog = page.getByRole("dialog");
    const editor = dialog.locator('[contenteditable="true"]').nth(1);
    const create = dialog.getByRole("button", { name: "Create issue" });
    await expect(editor).toBeFocused();
    await expect.poll(() => editor.evaluate((el) => el.clientHeight)).toBeGreaterThan(400);

    // Emulate the visual viewport shrinking without resizing the layout viewport.
    await page.evaluate(() => {
      const viewport = window.visualViewport!;
      Object.defineProperty(viewport, "height", { value: 432, configurable: true });
      viewport.dispatchEvent(new Event("resize"));
    });
    await expect.poll(() => create.evaluate((el) => el.getBoundingClientRect().bottom)).toBeLessThan(432);
    await expect(editor).toBeInViewport();
    await expect(create).toBeInViewport();
  });

  test("narrow assignee row reveals a fourth pick without squeezing the quick picks", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const names = ["Lambda", "Emacs", "Deploy-Boy", "Reviewer"];
    await page.route((url) => url.pathname === "/api/agents", (route) =>
      route.fulfill({
        json: names.map((name, index) => ({
          id: `agent-${index}`,
          name,
          runtime_id: "runtime",
          visibility: "workspace",
          status: "idle",
          permission_mode: "public_to",
          invocation_targets: [{ target_type: "workspace" }],
        })),
      }),
    );
    await reloadAppPage(page);
    await page.keyboard.press("c");
    const dialog = page.getByRole("dialog");
    const group = dialog.getByRole("group", { name: "Frequently assigned" });
    const picker = dialog.getByRole("button", { name: "All members, agents, and squads" });
    await expect(group.getByText("Deploy-Boy")).toBeVisible();
    await picker.click();
    await page.locator("button[data-picker-item]").getByText("Reviewer").click();

    const selected = group.getByRole("button", { pressed: true });
    await expect(selected).toContainText("Reviewer");
    await expect(selected).toBeInViewport({ ratio: 1 });
    for (const name of names) {
      const label = group.getByText(name, { exact: true });
      expect(await label.evaluate((el) => el.scrollWidth - el.clientWidth), name).toBe(0);
    }
    await expect(picker).toBeInViewport({ ratio: 1 });
    const arrow = await picker.boundingBox();
    const row = await group.boundingBox();
    expect(arrow!.y).toBeCloseTo(row!.y, 0);

    await page.keyboard.press("Alt+1");
    await expect(selected).toContainText("Lambda");
    await expect(selected).toBeInViewport({ ratio: 1 });
    // Switching between two visible chips should leave the third chip in place.
    const neighbor = group.getByText("Deploy-Boy");
    const before = await neighbor.boundingBox();
    await group.getByText("Emacs").click();
    await expect(selected).toContainText("Emacs");
    expect(await neighbor.boundingBox()).toEqual(before);
    expect(await picker.boundingBox()).toEqual(arrow);
  });

  test("can create a new issue from description alone with auto-title", async ({ page }) => {
    const newIssueButton = page.getByRole("button", { name: "New Issue" }).first();
    await expect(newIssueButton).toBeVisible();
    await newIssueButton.click();

    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    // Description editor is focused by default when auto-title is supported.
    const unique = Date.now();
    const firstSentence = `Auto-title E2E ${unique} checks blank-title submission`;
    const body = `${firstSentence}. Second sentence must stay verbatim in the saved description.`;
    const descEditor = dialog.locator('[contenteditable="true"]').nth(1);
    await descEditor.click();
    await page.keyboard.type(body);

    await dialog.getByRole("button", { name: "Create issue" }).click();

    await expect(page.getByText("Issue created", { exact: true })).toBeVisible({ timeout: 10000 });
    await page.getByRole("button", { name: "View issue" }).click();
    await page.waitForURL(/\/issues\/[\w-]+/);
    await expect(page.getByText(firstSentence).first()).toBeVisible({ timeout: 10000 });
    await expect(
      page.getByText("Second sentence must stay verbatim in the saved description."),
    ).toBeVisible({ timeout: 10000 });
  });

  test("can navigate to issue detail page", async ({ page }) => {
    // Create a known issue via API so the test controls its own fixture
    const issue = await api.createIssue("E2E Detail Test " + Date.now());

    // Reload to see the new issue
    await reloadAppPage(page);

    // Navigate to the issue detail using its canonical identifier link.
    const issueLink = page.locator(`a[href$="/issues/${issue.identifier}"]`);
    await expect(issueLink).toBeVisible({ timeout: 5000 });
    await issueLink.click();

    await page.waitForURL(/\/issues\/[\w-]+/);

    // Should show Properties panel
    await expect(page.locator("text=Properties")).toBeVisible();
    // Should show breadcrumb link back to Issues
    await expect(
      page.locator("a", { hasText: "Issues" }).first(),
    ).toBeVisible();
    // The browser tab must name the issue, so several open at once stay
    // distinguishable without clicking into each (MUL-6222).
    await expect(page).toHaveTitle(
      `${issue.identifier}: ${issue.title} | Multica`,
    );
  });

  test("can dismiss issue creation", async ({ page }) => {
    await page.getByRole("button", { name: "New Issue" }).first().click();

    const titleInput = page.getByRole("textbox", { name: /^Title\b|Issue title/i });
    await expect(titleInput).toBeVisible();

    await page.keyboard.press("Escape");

    await expect(titleInput).not.toBeVisible();
    await expect(page.getByRole("button", { name: "New Issue" }).first()).toBeVisible();
  });
});
