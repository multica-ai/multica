import { expect, test, type Locator } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";

const apiBase = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;

async function width(locator: Locator) {
  return Math.round((await locator.boundingBox())?.width ?? 0);
}

test("an issue keeps its draft, preview and saved sidebar layout independent", async ({ page, baseURL }) => {
  const local = (url: string) => ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
  test.skip(!local(baseURL!) || !local(apiBase), "Isolated local fixtures only");
  test.setTimeout(120000);
  await page.setViewportSize({ width: 1480, height: 900 });
  const api = await createTestApi();
  try {
    const slug = await loginAsDefault(page);
    const issue = await api.createIssue("Read the attached notes while replying");
    const form = new FormData();
    form.append("file", new Blob(["# Observations\n\n", "A long paragraph of findings.\n\n".repeat(80)], {
      type: "text/markdown",
    }), "notes.md");
    form.append("issue_id", issue.id);
    const uploaded = await fetch(`${apiBase}/api/upload-file`, {
      method: "POST",
      headers: { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-Slug": slug },
      body: form,
    });
    expect(uploaded.ok).toBeTruthy();
    const attachment = await uploaded.json();
    await api.updateIssue(issue.id, { description: `!file[notes.md](${attachment.markdown_url})` });
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    const preview = page.getByRole("button", { name: "Preview", exact: true }).first();
    const toggle = page.getByRole("button", { name: "Toggle right sidebar" });
    const properties = page.locator("[data-right-sidebar-panel]");
    const viewer = page.getByRole("region", { name: "notes.md" });
    const close = viewer.getByRole("button", { name: "Close", exact: true });
    await expect(preview).toBeVisible();
    await expect(properties).toBeVisible();
    const original = await width(properties);
    await preview.click();
    await expect(viewer.getByText("Observations", { exact: true })).toBeVisible();
    await expect.poll(() => width(properties)).toBe(520);
    await page.getByTestId("comment-composer-shell").click();
    const draft = page.locator("[data-mc=comment-composer] .ProseMirror[contenteditable=true]").first();
    await draft.click({ timeout: 6000 });
    await page.keyboard.type("Check sample 3");
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.type("1");
    await expect(draft).toHaveText("Check sample 13");

    const divider = viewer.getByRole("separator", { name: "Resize preview" });
    await divider.press("ArrowLeft");
    await expect.poll(() => width(properties)).toBe(536);
    await viewer.getByRole("tab", { name: "Issue details" }).click();
    await expect(page.getByText("Properties", { exact: true })).toBeVisible();
    await toggle.click();
    await expect.poll(() => width(properties)).toBe(0);
    await toggle.press("ControlOrMeta+/");
    await expect(viewer.getByRole("tab", { name: "Issue details" })).toHaveAttribute("aria-selected", "true");
    await expect.poll(() => width(properties)).toBe(536);
    await viewer.getByRole("tab", { name: "notes.md" }).click();
    // A floating window is a later sibling of the page content. The expanded
    // viewer must cover it even on a theme that isolates the page.
    await page.keyboard.press("ControlOrMeta+j");
    const chat = page.locator('[data-mc="chat-window"][aria-hidden="false"]');
    await expect(chat).toBeVisible();
    await page.evaluate(() => document.documentElement.setAttribute("data-backdrop", ""));
    const dialog = page.getByRole("dialog", { name: "notes.md" });
    const topAtChat = () => chat.evaluate((el) => {
      const box = el.getBoundingClientRect();
      const top = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
      return el.contains(top) ? "chat" : top?.closest('[role="dialog"]')?.getAttribute("aria-label");
    });
    await expect.poll(topAtChat).toBe("chat");
    await viewer.getByRole("button", { name: "Fullscreen" }).click();
    await expect(dialog).toBeVisible();
    await expect.poll(topAtChat).toBe("notes.md");
    await page.keyboard.press("Escape");
    await expect(viewer).toBeVisible();
    // Even with the navigation collapsed, the host has less than 740 px.
    await page.setViewportSize({ width: 780, height: 900 });
    await expect(dialog).toBeVisible();
    await expect.poll(topAtChat).toBe("notes.md");
    await page.setViewportSize({ width: 1480, height: 900 });
    await expect(viewer).toBeVisible();
    await expect.poll(topAtChat).toBe("chat");
    await page.keyboard.press("ControlOrMeta+j");
    await expect(chat).toBeHidden();
    await page.evaluate(() => document.documentElement.removeAttribute("data-backdrop"));
    await close.click();
    await expect.poll(() => width(properties)).toBe(original);
    await expect(draft).toHaveText("Check sample 13");

    // A previously closed sidebar is not silently reopened by a preview.
    await toggle.click();
    await expect.poll(() => width(properties)).toBe(0);
    await preview.click();
    await expect(viewer).toBeVisible();
    await expect(viewer.getByRole("tab")).toHaveCount(0);
    await close.click();
    await expect(viewer).toBeHidden();
    await expect.poll(() => width(properties)).toBe(0);
    await page.setViewportSize({ width: 390, height: 844 });
    await preview.click();
    await expect(page.getByRole("dialog", { name: "notes.md" })).toBeVisible();
  } finally {
    await api.cleanup();
  }
});
