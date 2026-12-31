import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { expect, test, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { skipProjectsIntro } from "./helpers";

/**
 * Body images were capped by width only, so a portrait phone screenshot grew
 * many screens tall while an equally sized landscape one stayed compact. Both
 * orientations must fit the same 640×400 box and keep their aspect ratio.
 */

const apiBase = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;

const WIDE = {
  file: fileURLToPath(new URL("./fixtures/image-sizing-wide.png", import.meta.url)),
  filename: "image-sizing-wide.png",
};
const TALL = {
  file: fileURLToPath(new URL("./fixtures/image-sizing-tall.png", import.meta.url)),
  filename: "image-sizing-tall.png",
};
const MAX_WIDTH = 640;
const MAX_HEIGHT = 400;

let api: TestApiClient;
let slug: string;

test.beforeEach(async ({ page }) => {
  api = new TestApiClient();
  const suffix = `${Date.now()}-${test.info().workerIndex}`;
  await api.login(`image-sizing-${suffix}@multica.ai`, "Image Sizing");
  const workspace = await api.ensureWorkspace("Image sizing", `image-sizing-${suffix}`);
  slug = workspace.slug;
  await api.markUserOnboarded();
  await page.addInitScript((token) => {
    localStorage.setItem("multica_token", token!);
  }, api.getToken());
  await skipProjectsIntro(page, api.getToken());
  await page.setViewportSize({ width: 1280, height: 900 });
});

test.afterEach(async () => {
  await api?.cleanup();
  await api?.deleteWorkspace();
});

async function uploadImage(image: { file: string; filename: string }, issueId?: string) {
  const form = new FormData();
  form.append("file", new Blob([readFileSync(image.file)], { type: "image/png" }), image.filename);
  if (issueId) form.append("issue_id", issueId);
  const response = await fetch(`${apiBase}/api/upload-file`, {
    method: "POST",
    headers: { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-Slug": slug },
    body: form,
  });
  expect(response.status).toBe(200);
  const uploaded = await response.json() as { markdown_url: string };
  return uploaded.markdown_url;
}

async function renderedImage(page: Page, alt: string) {
  const image = page.locator(`.ProseMirror img[alt="${alt}"]`).first();
  await expect(image).toBeVisible();
  await expect.poll(() => image.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBeGreaterThan(0);
  const natural = await image.evaluate((img: HTMLImageElement) => ({
    width: img.naturalWidth,
    height: img.naturalHeight,
  }));
  const box = (await image.boundingBox())!;
  return { natural, box };
}

test("a doc caps landscape and portrait images to the same box", async ({ page }) => {
  const wide = await uploadImage(WIDE);
  const tall = await uploadImage(TALL);
  const doc = await api.createDoc("Images test", `![wide](${wide})\n\n![tall](${tall})`);
  await page.goto(`/${slug}/docs/${doc.id}`);

  const wideImage = await renderedImage(page, "wide");
  const tallImage = await renderedImage(page, "tall");

  expect(wideImage.natural).toEqual({ width: 900, height: 300 });
  expect(tallImage.natural).toEqual({ width: 300, height: 900 });

  // The landscape image fills the width cap; the portrait image is capped by
  // the same box on the height axis and keeps its 1:3 aspect ratio.
  expect(wideImage.box.width).toBeCloseTo(MAX_WIDTH, 0);
  expect(wideImage.box.height).toBeCloseTo(MAX_WIDTH / 3, 0);
  expect(tallImage.box.height).toBeCloseTo(MAX_HEIGHT, 0);
  expect(tallImage.box.width).toBeCloseTo(MAX_HEIGHT / 3, 0);
});

test("an issue description caps uploaded landscape and portrait images to the same box", async ({ page }) => {
  const issue = await api.createIssue("Image sizing");
  const wide = await uploadImage(WIDE, issue.id);
  const tall = await uploadImage(TALL, issue.id);
  await api.updateIssue(issue.id, { description: `![wide](${wide})\n\n![tall](${tall})` });
  await page.goto(`/${slug}/issues/${issue.identifier}`);

  const wideImage = await renderedImage(page, "wide");
  const tallImage = await renderedImage(page, "tall");

  expect(wideImage.natural).toEqual({ width: 900, height: 300 });
  expect(tallImage.natural).toEqual({ width: 300, height: 900 });

  // The issue column is narrower than the 640px box, so the landscape image
  // follows the column; the portrait one is still capped at 400px tall.
  expect(wideImage.box.width).toBeLessThanOrEqual(MAX_WIDTH + 0.5);
  expect(wideImage.box.height).toBeCloseTo(wideImage.box.width / 3, 0);
  expect(tallImage.box.height).toBeCloseTo(MAX_HEIGHT, 0);
  expect(tallImage.box.width).toBeCloseTo(MAX_HEIGHT / 3, 0);
});

test("a user-resized image keeps its chosen width past the height cap", async ({ page }) => {
  const tall = await uploadImage(TALL);
  const doc = await api.createDoc("Resized image", `<img src="${tall}" alt="resized" width="300" />`);
  await page.goto(`/${slug}/docs/${doc.id}`);

  const resized = await renderedImage(page, "resized");

  expect(resized.box.width).toBeCloseTo(300, 0);
  expect(resized.box.height).toBeCloseTo(900, 0);
});

test.describe("in Chinese", () => {
  // Chinese can break between any two characters; "Uploading..." cannot.
  test.use({ locale: "zh-CN" });

  test("an uploading image smaller than its label keeps the label on one line", async ({ page }) => {
    const issue = await api.createIssue("Small image upload");
    // Never answered, so the image stays in its uploading state.
    await page.route("**/api/upload-file*", () => {});
    await page.goto(`/${slug}/issues/${issue.identifier}`);

    const editor = page.locator(".ProseMirror[contenteditable=true]").first();
    await editor.click();
    await editor.evaluate((element) => {
      const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><rect width="24" height="24" fill="teal"/></svg>';
      const clipboardData = new DataTransfer();
      clipboardData.items.add(new File([svg], "icon.svg", { type: "image/svg+xml" }));
      element.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
    });

    const image = await renderedImage(page, "icon.svg");
    expect(image.box.width).toBeCloseTo(24, 0);
    const label = page.locator(".image-upload-pill > span").last();
    const lines = await label.evaluate((element) => {
      const range = document.createRange();
      range.selectNodeContents(element);
      return new Set([...range.getClientRects()].map((rect) => Math.round(rect.top))).size;
    });
    expect(lines).toBe(1);
  });
});
