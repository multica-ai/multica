import { expect, test, type Page } from "@playwright/test";
import { loginAsDefault } from "./helpers";

// MUL-12538: the scroll fade puts `contain: layout` on the description's
// scroller. A fixed formatting toolbar rendered inside it would then count
// toward its scroll height, leaving blank space to scroll through, and a
// stuck fade, once the text gets short again.
test.describe("New issue description scroller", () => {
  const LONG = Array.from({ length: 60 }, (_, i) => `Paragraph ${i + 1}`).join("\n\n");

  async function openWithLongDescription(page: Page) {
    await page.setViewportSize({ width: 1280, height: 720 });
    await loginAsDefault(page);
    await page.getByRole("button", { name: "New Issue" }).first().click();
    const editor = page.getByRole("dialog").locator(".ProseMirror").last();
    await editor.click();
    await editor.evaluate((el, text) => {
      const data = new DataTransfer();
      data.setData("text/plain", text);
      el.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
    }, LONG);
    await expect(editor).toContainText("Paragraph 60");
    await expect.poll(() => scroller(page)).toEqual({ overflows: true, faded: true });
    return editor;
  }

  function scroller(page: Page) {
    return page.locator('[data-section="description"]').last().evaluate((el) => ({
      overflows: el.scrollHeight > el.clientHeight + 1,
      faded: getComputedStyle(el).maskImage !== "none",
    }));
  }

  const toolbar = (page: Page) => page.locator('[data-mc="editor-toolbar"][data-state="open"]');

  test("does not keep scroll space for a toolbar closed before the text shrinks", async ({ page }) => {
    const editor = await openWithLongDescription(page);
    await editor.getByText("Paragraph 60", { exact: true }).dblclick({ position: { x: 20, y: 8 } });
    await expect(toolbar(page)).toBeVisible();
    await page.keyboard.press("ArrowRight");
    await expect(toolbar(page)).toHaveCount(0);
    await page.keyboard.press("ControlOrMeta+z");
    await expect(editor).not.toContainText("Paragraph 60");
    await expect.poll(() => scroller(page)).toEqual({ overflows: false, faded: false });
  });

  test("does not keep scroll space when the selected text itself is deleted", async ({ page }) => {
    const editor = await openWithLongDescription(page);
    await editor.getByText("Paragraph 60", { exact: true }).click();
    await page.keyboard.press("ControlOrMeta+a");
    await expect(toolbar(page)).toBeVisible();
    await page.keyboard.press("Delete");
    await expect(editor).not.toContainText("Paragraph 60");
    await expect.poll(() => scroller(page)).toEqual({ overflows: false, faded: false });
  });

  test("shows the whole toolbar over a selection on the first line", async ({ page }) => {
    const editor = await openWithLongDescription(page);
    await editor.getByText("Paragraph 1", { exact: true }).dblclick({ position: { x: 20, y: 8 } });
    await expect(toolbar(page)).toBeVisible();
    const inside = await toolbar(page).evaluate((el) => {
      const box = el.getBoundingClientRect();
      return [box.top + 6, box.bottom - 6].every((y) =>
        [box.left + 12, box.right - 12].every((x) => el.contains(document.elementFromPoint(x, y))));
    });
    expect(inside).toBe(true);
  });
});
