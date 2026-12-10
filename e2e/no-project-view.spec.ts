import { expect, test } from "@playwright/test";
import { API_BASE, TestApiClient } from "./fixtures";

test.use({ locale: "en-US", colorScheme: "light", viewport: { width: 1280, height: 720 } });

test("opens finished issues from the empty No project sidebar list", async ({ page, context, baseURL }, testInfo) => {
  const api = new TestApiClient();
  const slug = `work-panel-${Date.now()}`;
  await api.login(`${slug}@localhost`, "Alex");
  const workspace = await api.ensureWorkspace("Product team", slug);
  expect(workspace.slug).toBe(slug);

  try {
    await api.markUserOnboarded();
    const project = await api.createProject("Website");
    await api.createIssue("Review release notes", { status: "done" });
    await api.createIssue("Retire draft checklist", { status: "cancelled" });
    for (const [name, category, title] of [
      ["Released", "done", "Ship the style guide"],
      ["Retired", "closed", "Archive old templates"],
    ]) {
      const response = await page.request.post(`${API_BASE}/api/issue-statuses`, {
        headers: { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-ID": workspace.id },
        data: { name, category, color: "#69849e" },
      });
      expect(response.status()).toBe(201);
      const { key } = await response.json();
      await api.createIssue(title, { status: key });
    }
    await api.createIssue("Publish the website", { project_id: project.id, status: "done" });
    await context.addCookies([{ name: "multica-locale", value: "en", url: baseURL! }]);
    await context.addInitScript((token) => {
      localStorage.setItem("multica_token", token!);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${slug}/issues`);
    const toggle = page.getByRole("button", { name: "No project", exact: true });
    await toggle.click();
    const list = page.locator('[data-sidebar-list="project:none"]');
    await expect(list.getByText("No issues", { exact: true })).toBeVisible();
    const link = list.getByRole("link", { name: "View all" });
    await expect(link).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("sidebar.png"), animations: "disabled" });

    const opened = context.waitForEvent("page");
    await link.click({ button: "middle" });
    const other = await opened;
    const destination = `/${slug}/issues?view=no_project`;
    await expect(other).toHaveURL(destination);
    await expect(other.getByRole("heading", { name: "No project" })).toBeVisible();
    await expect(other.getByText("Ship the style guide", { exact: true })).toBeVisible();
    await expect(other.getByText("Publish the website", { exact: true })).toHaveCount(0);
    await expect(page).toHaveURL(`/${slug}/issues`);
    await other.close();

    await link.click();
    await expect(page).toHaveURL(destination);
    await page.reload();
    await expect(page.getByRole("heading", { name: "No project" })).toBeVisible();
    await page.getByRole("button", { name: "Display", exact: true }).click();
    await page.getByRole("button", { name: "List", exact: true }).click();
    await page.keyboard.press("Escape");
    await expect(page.getByText("Ship the style guide", { exact: true })).toBeVisible();
    await expect(page.getByText("Archive old templates", { exact: true })).toBeVisible();
    await expect(page.getByText("Review release notes", { exact: true })).toBeVisible();
    await expect(page.getByText("Retire draft checklist", { exact: true })).toBeVisible();
    await expect(page.getByText("Publish the website", { exact: true })).toHaveCount(0);
    await page.setViewportSize({ width: 1280, height: 1080 });
    await link.focus();
    await page.getByRole("heading", { name: "Work", exact: true }).hover();
    await page.screenshot({ path: testInfo.outputPath("finished-issues.png"), animations: "disabled" });

    await page.getByRole("button", { name: "Filter", exact: true }).click();
    await expect(page.getByRole("menuitem", { name: "Priority", exact: true })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Project", exact: true })).toHaveCount(0);
    await page.getByRole("textbox", { name: "Filter by field or value..." }).fill("Website");
    await expect(page.getByText("No results", { exact: true })).toBeVisible();
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Display", exact: true }).click();
    const tableResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === "/api/issues/table/rows" &&
      response.request().postDataJSON()?.group.kind === "none",
    );
    await page.getByRole("button", { name: "Table", exact: true }).click();
    const response = await tableResponse;
    expect(response.ok()).toBe(true);
    const { query } = response.request().postDataJSON();
    expect(query.scope).toEqual({ kind: "workspace" });
    expect(query.filters.include_no_project).toBe(true);
    expect(query.filters.project_ids).toBeUndefined();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("row").filter({ hasText: "Archive old templates" })).toBeVisible();
    await expect(page.getByRole("row").filter({ hasText: "Publish the website" })).toHaveCount(0);

    await page.getByRole("button", { name: "Reset", exact: true }).click();
    await expect(page.getByText("Archive old templates", { exact: true })).toBeVisible();
    await expect(page.getByText("Publish the website", { exact: true })).toHaveCount(0);
    await page.getByRole("heading", { name: "No project" }).getByRole("button").click();
    await expect(page.getByRole("menuitem", { name: "Duplicate", exact: true })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Copy link", exact: true })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Add to sidebar" })).toHaveCount(0);
    await page.getByRole("menuitem", { name: "Back to All issues" }).click();
    await expect(page).toHaveURL(`/${slug}/issues`);
    await expect(page.getByText("Publish the website", { exact: true })).toBeVisible();
  } finally {
    await api.cleanup();
    await api.deleteWorkspace();
  }
});
