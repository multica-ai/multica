import { expect, test, type Page } from "@playwright/test";
import type { TestApiClient } from "./fixtures";
import { createTestApi, loginAsDefault } from "./helpers";

async function imageMarkdown(
  page: Page,
  alt: string,
  width: number,
  height: number,
  options?: { displayWidth?: number },
) {
  const url = `https://fixture-images.invalid/${width}x${height}.svg`;
  await page.route(url, (route) => route.fulfill({
    contentType: "image/svg+xml",
    body: `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}"><rect width="100%" height="100%" fill="royalblue"/></svg>`,
  }));
  if (options?.displayWidth) {
    return `<img src="${url}" alt="${alt}" width="${options.displayWidth}" />`;
  }
  return `![${alt}](${url})`;
}

test.describe("image attachment toolbar", () => {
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

  test("can open a tall editor image when neither side has room", async ({ page }) => {
    // The image is capped at 400px tall, so the viewport must be shorter than
    // that for the toolbar to have no room above or below it.
    await page.setViewportSize({ width: 1280, height: 360 });
    const description = await imageMarkdown(page, "Tall editor image", 420, 1800);
    const issue = await api.createIssue("Tall image toolbar", { description });
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const image = page.locator(".ProseMirror").getByAltText("Tall editor image");
    await expect.poll(() => image.evaluate((img: HTMLImageElement) => img.naturalHeight)).toBe(1800);
    await image.evaluate((img) => {
      img.scrollIntoView({ block: "start" });
      const scroller = img.closest<HTMLElement>("[data-tab-scroll-root]")!;
      scroller.scrollTop += img.getBoundingClientRect().top + 16;
    });
    const bounds = (await image.boundingBox())!;
    expect(bounds.y).toBeLessThan(0);
    expect(bounds.y + bounds.height).toBeGreaterThan(360);

    await image.hover({ position: { x: 24, y: 220 } });
    const view = image.locator("..").getByRole("button", { name: "View image" });
    await expect(view).toBeInViewport({ ratio: 1 });
    await view.click();
    await expect(page.getByRole("dialog")).toBeVisible();
  });

  test("keeps the table width when a small image toolbar is hidden", async ({ page }) => {
    // External read-only images without a recorded or explicit display width
    // reserve a fixed placeholder box (#13807), so pass width="24" to render a
    // true small thumbnail inside the 90px column.
    const image = await imageMarkdown(page, "Small table image", 24, 18, { displayWidth: 24 });
    const issue = await api.createIssue("Table image toolbar");
    const comment = await api.createComment(issue.id, `| Text | Image |\n| --- | --- |\n| Content | ${image} |`);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const tableWrapper = page.locator(`[data-comment-content="${comment.id}"] .tableWrapper`);
    const thumbnail = tableWrapper.getByAltText("Small table image");
    await expect.poll(() => thumbnail.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBe(24);
    await tableWrapper.evaluate((wrapper) => {
      wrapper.style.width = "340px";
      wrapper.querySelector("table")!.style.tableLayout = "fixed";
      wrapper.querySelector<HTMLElement>("th:last-child")!.style.width = "90px";
    });

    const toolbar = thumbnail.locator("..").locator(".image-toolbar");
    await expect(toolbar).toHaveCSS("opacity", "0");
    await expect.poll(() => tableWrapper.evaluate((wrapper) => wrapper.scrollWidth - wrapper.clientWidth)).toBe(0);
  });

  test("defers toolbar backdrop-filter until hovered or keyboard focused", async ({ page }) => {
    const markdown = await imageMarkdown(page, "Deferred blur image", 240, 160);
    const issue = await api.createIssue("Deferred image toolbar blur");
    const comment = await api.createComment(issue.id, `[Before](https://example.com)\n\n${markdown}`);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`);

    const commentContent = page.locator(`[data-comment-content="${comment.id}"]`);
    const image = commentContent.getByAltText("Deferred blur image");
    await expect.poll(() => image.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBe(240);
    const toolbar = image.locator("..").locator(".image-toolbar");
    const viewButton = toolbar.getByRole("button", { name: "View image" });

    // Hidden resting state: no blur layer allocated.
    await expect(toolbar).toHaveCSS("opacity", "0");
    await expect(toolbar).toHaveCSS("backdrop-filter", "none");

    // Hovered state: blur enabled while visible.
    await image.hover();
    await expect(toolbar).toHaveCSS("opacity", "1");
    await expect(toolbar).toHaveCSS("backdrop-filter", "blur(8px)");

    // Closed after pointer leaves: blur removed again.
    await page.mouse.move(0, 0);
    await expect(toolbar).toHaveCSS("opacity", "0");
    await expect(toolbar).toHaveCSS("backdrop-filter", "none");

    // Keyboard-focused state: Tab from preceding link activates :focus-visible.
    const beforeLink = commentContent.getByRole("link", { name: "Before" });
    await beforeLink.focus();
    await page.keyboard.press("Tab");
    await expect(viewButton).toBeFocused();
    await expect(toolbar).toHaveCSS("opacity", "1");
    await expect(toolbar).toHaveCSS("backdrop-filter", "blur(8px)");

    // Closed again after keyboard focus leaves.
    await page.keyboard.press("Shift+Tab");
    await expect(beforeLink).toBeFocused();
    await expect(toolbar).toHaveCSS("opacity", "0");
    await expect(toolbar).toHaveCSS("backdrop-filter", "none");
  });
});
