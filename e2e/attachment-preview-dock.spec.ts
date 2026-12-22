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
    const headers = { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-Slug": slug };
    async function upload(filename: string, text: string) {
      const form = new FormData();
      form.append("file", new Blob([text], { type: "text/markdown" }), filename);
      form.append("issue_id", issue.id);
      const response = await fetch(`${apiBase}/api/upload-file`, { method: "POST", headers, body: form });
      expect(response.ok).toBe(true);
      return response.json();
    }
    const attachment = await upload("notes.md", "# Observations\n\n" + "A long paragraph of findings.\n\n".repeat(80));
    const report = await upload("report.md", "# Results from the queue");
    await api.updateIssue(issue.id, { description: `!file[notes.md](${attachment.markdown_url})` });
    await page.route("**/issue-chart.png", (route) => route.fulfill({
      contentType: "image/png",
      body: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aPmQAAAAASUVORK5CYII=", "base64"),
    }));
    const comment = await fetch(`${apiBase}/api/issues/${issue.id}/comments`, {
      method: "POST",
      headers: { ...headers, "Content-Type": "application/json" },
      body: JSON.stringify({
        content: `![Queue chart](${baseURL}/issue-chart.png)\n\n!file[report.md](${report.markdown_url})`,
        attachment_ids: [report.id],
      }),
    });
    expect(comment.ok).toBe(true);
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    const preview = page.getByRole("button", { name: "Preview", exact: true }).first();
    const toggle = page.getByRole("button", { name: "Toggle right sidebar" });
    const properties = page.locator("[data-right-sidebar-panel]");
    const viewer = page.getByRole("region", { name: "notes.md" });
    const back = viewer.getByRole("button", { name: "Back to Details & files" });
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

    // The image must leave the open document and live editor intact.
    const editor = await draft.elementHandle();
    const chart = page.getByRole("img", { name: "Queue chart" }).first();
    await chart.click();
    const image = page.getByRole("dialog", { name: "Queue chart" });
    await image.getByRole("button", { name: "Write a reply" }).click();
    await expect(image.getByText(`Comment on ${issue.identifier}`)).toBeVisible();
    await expect(image.locator("[contenteditable=true]")).toHaveText("Check sample 13");
    await draft.press("End");
    await page.keyboard.type(" today");
    await draft.press("Escape");
    await expect(image).toBeHidden();
    await expect(viewer).toBeVisible();
    await expect(draft).toHaveText("Check sample 13 today");
    expect(await draft.evaluate((node, previous) => node === previous, editor)).toBe(true);

    const divider = viewer.getByRole("separator", { name: "Resize preview" });
    await divider.press("ArrowLeft");
    await expect.poll(() => width(properties)).toBe(536);
    await expect(back).toBeVisible();
    await expect(viewer.getByRole("tab")).toHaveCount(0);
    await expect(page.getByText("Properties", { exact: true })).toBeHidden();
    await toggle.click();
    await expect.poll(() => width(properties)).toBe(0);
    await toggle.press("ControlOrMeta+/");
    await expect(back).toBeVisible();
    await expect.poll(() => width(properties)).toBe(536);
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
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(dialog).toBeVisible();
    await page.setViewportSize({ width: 1480, height: 900 });
    await expect(viewer).toBeVisible();
    await expect.poll(topAtChat).toBe("chat");
    await page.keyboard.press("ControlOrMeta+j");
    await expect(chat).toBeHidden();
    await page.evaluate(() => document.documentElement.removeAttribute("data-backdrop"));
    await back.click();
    await expect(page.getByText("Properties", { exact: true })).toBeVisible();
    await expect.poll(() => width(properties)).toBe(original);
    await expect(draft).toHaveText("Check sample 13 today");

    // A short viewport makes the actual properties list scrollable. Borrow
    // its space without resetting where the reader left that list.
    await page.setViewportSize({ width: 1480, height: 320 });
    const deliverable = properties.getByRole("button", { name: "report.md", exact: true });
    await expect(deliverable).toBeVisible();
    const scroller = properties.locator(".overflow-y-auto").filter({ has: page.getByText("Properties", { exact: true }) }).first();
    await expect.poll(() => scroller.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeGreaterThan(0);
    const top = await scroller.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      return el.scrollTop;
    });
    await deliverable.click();
    const reportViewer = page.getByRole("region", { name: "report.md" });
    await expect(reportViewer.getByText("Results from the queue")).toBeVisible();
    await expect.poll(() => width(properties)).toBe(520);
    await reportViewer.getByRole("button", { name: "Back to Details & files" }).click();
    await expect.poll(() => width(properties)).toBe(original);
    await expect.poll(() => scroller.evaluate((el) => el.scrollTop)).toBe(top);
    await page.setViewportSize({ width: 1480, height: 900 });

    // Sending uses the current issue's regular comment endpoint without
    // attaching the image being read or leaving a duplicate draft.
    await chart.click();
    await image.getByRole("button", { name: "Write a reply" }).click();
    const sent = page.waitForResponse((response) =>
      response.url().endsWith(`/api/issues/${issue.id}/comments`) && response.request().method() === "POST",
    );
    await image.getByRole("button", { name: "Send", exact: true }).click();
    const response = await sent;
    expect(response.ok()).toBe(true);
    const body = response.request().postDataJSON();
    expect(body.content).toBe("Check sample 13 today");
    expect(body.attachment_ids ?? []).toEqual([]);
    await expect(image).toBeHidden();
    await expect(page.getByText("Check sample 13 today", { exact: true })).toBeVisible();

    // A previously closed sidebar is not silently reopened by a preview.
    await toggle.click();
    await expect.poll(() => width(properties)).toBe(0);
    await preview.click();
    await expect(viewer).toBeVisible();
    await expect(viewer.getByRole("tab")).toHaveCount(0);
    await expect(back).toBeHidden();
    await viewer.getByRole("button", { name: "Close", exact: true }).click();
    await expect(viewer).toBeHidden();
    await expect.poll(() => width(properties)).toBe(0);
    await page.setViewportSize({ width: 390, height: 844 });
    await preview.click();
    await expect(page.getByRole("dialog", { name: "notes.md" })).toBeVisible();
  } finally {
    await api.cleanup();
  }
});
