import { test, expect } from "@playwright/test";
import { createTestApi, loginAsDefault, waitForPageText } from "./helpers";
import type { TestApiClient } from "./fixtures";

test.describe("Comments", () => {
  let api: TestApiClient;
  let issueId: string;
  let issueTitle: string;
  let workspaceSlug: string;

  test.beforeEach(async ({ page }) => {
    api = await createTestApi();
    issueTitle = "E2E Comment Test " + Date.now();
    const issue = await api.createIssue(issueTitle);
    issueId = issue.id;
    workspaceSlug = await loginAsDefault(page);
  });

  test.afterEach(async () => {
    if (api) {
      await api.cleanup();
    }
  });

  test("can add a comment on an issue", async ({ page }) => {
    await page.goto(`/${workspaceSlug}/issues/${issueId}`, { waitUntil: "domcontentloaded" });
    await waitForPageText(page, issueTitle);

    // Wait for issue detail to load
    await expect(page.locator("text=Properties")).toBeVisible();

    // The composer renders as a static shell until clicked (readonly-first);
    // clicking it mounts and focuses the real ProseMirror editor.
    const shell = page.getByTestId("comment-composer-shell");
    await expect(shell).toBeVisible();
    await shell.click();

    // Type a comment
    const commentText = "E2E comment " + Date.now();
    const editor = page.locator('[data-mc="comment-composer"] [contenteditable="true"]');
    await expect(editor).toBeVisible();
    await editor.fill(commentText);

    await page.keyboard.press("ControlOrMeta+Enter");

    // Comment should appear in the activity section
    await expect(page.locator(`text=${commentText}`)).toBeVisible({
      timeout: 5000,
    });
  });

  test("inline code keeps the paragraph rhythm and wrapped borders apart", async ({ page }) => {
    const lines = ["First line", "Second line", "Read `config.json`", "Run `pnpm test`", "Last line"];
    const path = "long_directory_name/".repeat(12) + "config.json";
    const comment = await api.createComment(issueId, `${lines.join("  \n")}\n\n\`${path}\``);
    await page.goto(`/${workspaceSlug}/issues/${issueId}`);
    const body = page.locator(`[data-comment-content="${comment.id}"]`);
    const wrapped = body.locator("code").filter({ hasText: path });
    await expect(wrapped).toBeVisible();

    const steps = await body.evaluate(async (el) => {
      await document.fonts.ready;
      // Each break uses the same prose font, so their offsets track the baselines.
      const tops = Array.from(el.querySelectorAll("br"), (br) => br.getBoundingClientRect().top);
      return tops.slice(1).map((top, i) => top - tops[i]!);
    });
    expect(steps).toHaveLength(3);
    for (const step of steps.slice(1)) expect(Math.abs(step - steps[0]!)).toBeLessThanOrEqual(1);

    // Default, smallest compact text, and a theme that adds vertical padding.
    for (const style of ["", "--content-scale: calc(12 / 14); --content-leading: 1.5", "--code-padding: 2px 6px"]) {
      const gaps = await wrapped.evaluate((code, style) => {
        code.closest<HTMLElement>(".rich-text-editor")!.style.cssText = style;
        const rects = Array.from(code.getClientRects());
        return rects.slice(1).map((rect, i) => rect.top - rects[i]!.bottom);
      }, style);
      expect(gaps.length).toBeGreaterThan(0);
      expect(Math.min(...gaps), style).toBeGreaterThan(0);
    }
  });

  test("comment submit button is disabled when empty", async ({ page }) => {
    await page.goto(`/${workspaceSlug}/issues/${issueId}`, { waitUntil: "domcontentloaded" });
    await waitForPageText(page, issueTitle);

    await expect(page.locator("text=Properties")).toBeVisible();

    // Submit button should be disabled when input is empty. The composer is a
    // static shell until clicked (readonly-first) — the disabled state must
    // hold in shell form too, no activation needed.
    const shell = page.getByTestId("comment-composer-shell");
    await expect(shell).toBeVisible();
    const composer = page.locator('[data-mc="comment-composer"]');
    await expect(composer.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
  });
});
