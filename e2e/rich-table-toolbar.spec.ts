import { expect, test, type Locator, type Page } from "@playwright/test";
import type { TestApiClient } from "./fixtures";
import { createTestApi, loginAsDefault } from "./helpers";

const TABLE = [
  "| Name | Owner | Status | Notes |",
  "| --- | --- | --- | --- |",
  "| Alpha | Ada | Ready | First row |",
  "| Beta | Grace | Running | Second row |",
  "| Gamma | Linus | Done | Third row |",
].join("\n");

async function clickCenter(page: Page, target: Locator) {
  const box = await target.boundingBox();
  if (!box) throw new Error("target has no bounding box");
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
}

async function effectiveOpacity(target: Locator) {
  return target.evaluate((el) => {
    let opacity = 1;
    for (let node: Element | null = el; node; node = node.parentElement) {
      opacity *= Number(getComputedStyle(node).opacity);
      if (node.classList.contains("rich-table")) break;
    }
    return opacity;
  });
}

test.describe("rich table controls", () => {
  let api: TestApiClient;
  let workspaceSlug: string;

  test.beforeEach(async ({ page, baseURL }) => {
    const local = (url: string) => ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
    const apiBase = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
    test.skip(!baseURL || !local(baseURL) || !local(apiBase), "Local fixtures only");
    api = await createTestApi();
    workspaceSlug = await loginAsDefault(page);
  });

  test.afterEach(async () => {
    await api?.cleanup();
  });

  test("a toggle whose body starts with a table collapses when its title is clicked", async ({ page }) => {
    const issue = await api.createIssue("Toggle table title");
    const comment = await api.createComment(
      issue.id,
      ["<details open>", "<summary>Toggle title</summary>", "", TABLE, "", "</details>"].join("\n"),
    );
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const body = page.locator(`[data-comment-content="${comment.id}"]`);
    const details = body.locator("details.toggle-readonly");
    const summary = details.locator("summary.toggle-readonly-summary");
    await expect(details).toHaveAttribute("open", "");
    await expect(details.locator("table")).toBeVisible();

    const box = await summary.boundingBox();
    if (!box) throw new Error("summary has no bounding box");
    // Click the title text on the left, as a reader would. On the buggy
    // layout the table's top-margin strip covers this point and takes the click.
    await page.mouse.click(box.x + 44, box.y + box.height / 2);

    await expect(details).not.toHaveAttribute("open", "");
    await expect(details.locator("table")).toBeHidden();
  });

  test("a sticky comment header stays clickable when a table scrolls under it", async ({ page }) => {
    const issue = await api.createIssue("Sticky comment table header");
    const body = [
      TABLE,
      ...Array.from(
        { length: 18 },
        (_, index) =>
          `Paragraph ${index}: enough text keeps the comment body tall so its header stays pinned above the table while the timeline scrolls.`,
      ),
    ].join("\n\n");
    const comment = await api.createComment(issue.id, body);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const card = page.locator(`#comment-${comment.id}`);
    const header = card.locator("[data-comment-sticky-header]");
    const table = card.locator(".rich-table");
    const moreActions = header.getByRole("button", { name: "Comment actions" });
    await expect(card).toBeVisible();
    await expect(table).toBeVisible();
    await expect(moreActions).toBeVisible();

    await page.evaluate((commentId) => {
      const scroller = document.querySelector<HTMLElement>('[data-tab-scroll-root^="main:"]')!;
      const card = document.getElementById(`comment-${commentId}`)!;
      scroller.scrollTop += card.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    }, comment.id);
    await table.locator("tbody tr").nth(1).locator("td").first().hover();
    const buttonBox = (await moreActions.boundingBox())!;
    const targetTableTop = buttonBox.y + buttonBox.height / 2 + 12;
    await page.evaluate(
      ({ commentId, targetTableTop }) => {
        const scroller = document.querySelector<HTMLElement>('[data-tab-scroll-root^="main:"]')!;
        const table = document.querySelector<HTMLElement>(`#comment-${commentId} .rich-table`)!;
        scroller.scrollTop += table.getBoundingClientRect().top - targetTableTop;
      },
      { commentId: comment.id, targetTableTop },
    );

    const toolbar = table.locator(".rich-table-toolbar");
    await expect.poll(() => toolbar.evaluate((el) => getComputedStyle(el.firstElementChild!).pointerEvents)).toBe("auto");
    const toolbarBox = (await toolbar.boundingBox())!;
    expect(toolbarBox.y).toBeLessThan(buttonBox.y + buttonBox.height);
    expect(toolbarBox.y + toolbarBox.height).toBeGreaterThan(buttonBox.y);
    expect(toolbarBox.x).toBeLessThan(buttonBox.x + buttonBox.width);
    expect(toolbarBox.x + toolbarBox.width).toBeGreaterThan(buttonBox.x);

    // Click the header's action button through the overlapping toolbar area.
    await clickCenter(page, moreActions);
    await expect(page.getByRole("menu")).toBeVisible();
  });

  test("moving from a table into its toolbar area reveals and clicks a button", async ({ page }) => {
    const issue = await api.createIssue("Table toolbar path");
    const comment = await api.createComment(issue.id, TABLE);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const table = page.locator(`[data-comment-content="${comment.id}"] .rich-table`);
    const toolbar = table.locator(".rich-table-toolbar");
    const expand = toolbar.getByRole("button", { name: "Expand table" });
    await expect(table).toBeVisible();
    await expect(expand).toHaveCSS("pointer-events", "none");
    await expect.poll(() => effectiveOpacity(expand)).toBe(0);

    const firstCell = table.locator("tbody td").first();
    await firstCell.hover();
    const box = (await toolbar.boundingBox())!;
    // Approach the toolbar from the side without landing on a button first:
    // the outer toolbar element is hoverable even while its buttons are inert.
    await page.mouse.move(box.x + 2, box.y + box.height / 2);
    await expect(expand).toHaveCSS("pointer-events", "auto");
    await expect.poll(() => effectiveOpacity(expand)).toBe(1);

    await expand.click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toBeHidden();

    // Keyboard focus reveals the same inner wrapper through focus-within.
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    await page.mouse.move(0, 0);
    await expect(expand).toHaveCSS("pointer-events", "none");
    await expand.focus();
    await expect(expand).toHaveCSS("pointer-events", "auto");
    await expect.poll(() => effectiveOpacity(expand)).toBe(1);
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
  });

  test.describe("on touch", () => {
    test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });

    test("the toolbar is revealed and actionable without hover", async ({ page }) => {
      const issue = await api.createIssue("Touch table toolbar");
      const comment = await api.createComment(issue.id, TABLE);
      await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

      const expand = page
        .locator(`[data-comment-content="${comment.id}"] .rich-table-toolbar`)
        .getByRole("button", { name: "Expand table" });
      await expect(expand).toBeVisible();
      await expect(expand).toHaveCSS("pointer-events", "auto");
      await expect.poll(() => effectiveOpacity(expand)).toBe(1);

      await expand.tap();
      await expect(page.getByRole("dialog")).toBeVisible();
    });
  });
});
