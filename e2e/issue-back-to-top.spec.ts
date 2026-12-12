import { test, expect, type Page } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

/**
 * Back to top (#9805): the issue timeline's second jump, beside "Jump to
 * latest" in the composer dock. It has to appear only once the reader is
 * deep in a long timeline, sit next to Jump to latest without moving it, and
 * take the reader back to the top of the document.
 */

async function scrollRoot(page: Page) {
  const root = page.locator('[data-tab-scroll-root^="main:"]').first();
  await root.waitFor();
  return root;
}

async function scrollTop(page: Page) {
  return page.evaluate(() => {
    const container = [...document.querySelectorAll<HTMLElement>('[data-tab-scroll-root^="main:"]')].find(
      (el) => el.clientHeight > 0,
    );
    return container ? container.scrollTop : -1;
  });
}

test("Back to top appears deep in a long timeline, beside Jump to latest, and returns to the top", async ({
  page,
}) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const api = await createTestApi();
  try {
    const slug = await loginAsDefault(page);
    const issue = await api.createIssue("Long timeline jump fixture", {
      description: Array.from(
        { length: 40 },
        (_, i) => `Description paragraph ${i}. A long description precedes the timeline.`,
      ).join("\n\n"),
    });
    for (let i = 0; i < 30; i++) {
      await api.createComment(issue.id, `Comment ${i}\n\n${"Timeline filler text. ".repeat(12)}`);
    }

    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await scrollRoot(page);

    const backToTop = page.getByRole("button", { name: "Back to top", exact: true });
    // At the top of the document there is nothing to go back to.
    await expect(backToTop).toBeHidden();

    // More than one viewport below the top: both timeline jumps are on screen.
    // Wait for the whole timeline to be measured first — a scroll written
    // before Virtuoso has sized the list is clamped back to the short list.
    await expect
      .poll(
        () =>
          page.evaluate(() => {
            const container = [...document.querySelectorAll<HTMLElement>('[data-tab-scroll-root^="main:"]')].find(
              (el) => el.clientHeight > 0,
            );
            if (!container) return 0;
            return (container.scrollHeight - container.clientHeight) / container.clientHeight;
          }),
        { timeout: 30_000 },
      )
      .toBeGreaterThan(2);
    await page.evaluate(() => {
      const container = [...document.querySelectorAll<HTMLElement>('[data-tab-scroll-root^="main:"]')].find(
        (el) => el.clientHeight > 0,
      )!;
      container.scrollTop = container.clientHeight * 2;
    });
    await expect
      .poll(() => scrollTop(page), { timeout: 15_000 })
      .toBeGreaterThan(0);
    await expect(backToTop).toBeVisible();

    const jumpToLatest = page.getByRole("button", { name: /Jump to latest/ });
    await expect(jumpToLatest).toBeVisible();
    const top = await backToTop.boundingBox();
    const jump = await jumpToLatest.boundingBox();
    expect(top).not.toBeNull();
    expect(jump).not.toBeNull();
    // Same row, and the new button sits in the slot to Jump to latest's left
    // without covering it.
    expect(Math.abs(top!.y - jump!.y)).toBeLessThan(4);
    expect(top!.x + top!.width).toBeLessThanOrEqual(jump!.x);

    await backToTop.click();
    await expect.poll(() => scrollTop(page), { timeout: 10_000 }).toBeLessThan(4);
    await expect(backToTop).toBeHidden();
  } finally {
    await api.cleanup();
  }
});

test("Back to top stays out of the way on a short issue", async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const api = await createTestApi();
  try {
    const slug = await loginAsDefault(page);
    const issue = await api.createIssue("Short timeline jump fixture", {
      description: "Short.",
    });
    await api.createComment(issue.id, "One comment.");

    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await scrollRoot(page);

    // Scroll to the very bottom. A timeline shorter than two viewports never
    // puts the reader more than one viewport below the top, so the button has
    // no reason to appear.
    await page.evaluate(() => {
      const container = [...document.querySelectorAll<HTMLElement>('[data-tab-scroll-root^="main:"]')].find(
        (el) => el.clientHeight > 0,
      )!;
      container.scrollTop = container.scrollHeight;
    });
    await expect
      .poll(
        () =>
          page.evaluate(() => {
            const container = [...document.querySelectorAll<HTMLElement>('[data-tab-scroll-root^="main:"]')].find(
              (el) => el.clientHeight > 0,
            )!;
            return container.scrollTop <= container.clientHeight;
          }),
        { timeout: 10_000 },
      )
      .toBe(true);
    await expect(page.getByRole("button", { name: "Back to top", exact: true })).toBeHidden();
  } finally {
    await api.cleanup();
  }
});
