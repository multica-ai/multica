import "./env";
import { expect, test, type Page } from "@playwright/test";
import { createTestApi, signIn } from "./helpers";

async function captureLinkEvidence(page: Page, filename: string) {
  const directory = process.env.LINKS_SCREENSHOT_DIR;
  if (directory) {
    await page.screenshot({
      path: `${directory}/${filename}.png`,
      style: "nextjs-portal { display: none !important; }",
    });
  }
}

test("configures workspace and project quick links and opens the embedded page", async ({ page }) => {
  test.setTimeout(240_000);
  const api = await createTestApi("links-settings");
  const workspace = (await api.getWorkspaces())[0]!;
  api.setWorkspaceId(workspace.id);
  api.setWorkspaceSlug(workspace.slug);
  const project = await api.createProject("Quick links project");
  let workspaceLinkId: string | undefined;

  try {
    await signIn(page, api.getToken());
    // A deterministic external document keeps review screenshots independent
    // of example.com's availability and framing policy. The API remains real.
    await page.route("https://example.com/**", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "text/html; charset=utf-8",
        body: `<!doctype html>
          <html lang="en">
            <head>
              <meta charset="utf-8">
              <title>Team documentation</title>
              <style>
                body { margin: 0; padding: 48px; font: 16px/1.6 system-ui; color: #243047; background: #f5f7fb; }
                main { max-width: 760px; margin: auto; padding: 40px; background: white; border-radius: 12px; }
                h1 { margin-top: 0; color: #18223a; }
                h2 { margin-top: 28px; font-size: 20px; }
                small { color: #64748b; }
              </style>
            </head>
            <body>
              <main>
                <small>QUICK LINKS REVIEW FIXTURE</small>
                <h1>Team documentation</h1>
                <p>Shared guides for the tools and workflows our team uses every day.</p>
                <h2>Getting started</h2>
                <ul>
                  <li>Read the project overview and onboarding checklist.</li>
                  <li>Find dashboards, release notes, and deployment guides.</li>
                  <li>Contact the team when you need help.</li>
                </ul>
              </main>
            </body>
          </html>`,
      });
    });
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(`/${workspace.slug}/settings?tab=links`);
    await page.getByRole("button", { name: "Add link" }).click();
    await page.getByRole("textbox", { name: "Name", exact: true }).fill("Team documentation");
    await page.getByLabel("Show in header").selectOption("icon");
    await page.getByRole("textbox", { name: "URL", exact: true }).fill(
      "https://example.com/{workspace_slug}?workspace={workspace_id}",
    );
    await expect(
      page.getByText(`https://example.com/${workspace.slug}?workspace=${workspace.id}`, { exact: true }),
    ).toBeVisible();
    await captureLinkEvidence(page, "link-editor");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page.getByText("Team documentation", { exact: true })).toBeVisible();
    workspaceLinkId = (await api.getLinks()).find((link) => link.name === "Team documentation")?.id;
    expect(workspaceLinkId).toBeTruthy();
    await page.goto(`/${workspace.slug}/issues`);
    const iconOnly = page
      .getByRole("navigation", { name: "Quick links" })
      .getByRole("link", { name: "Team documentation" });
    await expect(iconOnly).toHaveAccessibleName("Team documentation", { timeout: 25_000 });
    await expect(iconOnly).toHaveText("");
    await captureLinkEvidence(page, "header-icon-only");
    await iconOnly.click();
    await expect(page.locator("iframe")).toHaveAttribute(
      "src",
      `https://example.com/${workspace.slug}?workspace=${workspace.id}`,
      { timeout: 25_000 },
    );
    await expect(page.locator("iframe")).toHaveAttribute("sandbox", /(?:^| )allow-scripts(?: |$)/);
    await expect(page.locator("iframe")).not.toHaveAttribute("sandbox", /allow-same-origin/);
    await expect(page.locator("iframe")).toHaveAttribute("referrerpolicy", "no-referrer");
    await expect(page.getByRole("button", { name: "Open in new tab" }).last()).toBeVisible();
    await expect(
      page.frameLocator("iframe").getByRole("heading", { name: "Team documentation", exact: true }),
    ).toBeVisible();
    await captureLinkEvidence(page, "embedded-link");
    await page.goto(`/${workspace.slug}/projects/${project.id}?tab=overview`);
    const overview = page.getByTestId("project-workbench-overview");
    await overview.getByRole("button", { name: "Add link", exact: true }).click();
    await page.getByRole("textbox", { name: "Name", exact: true }).fill("Project dashboard");
    await page.getByRole("textbox", { name: "URL", exact: true }).fill("https://example.com/projects/{project_id}");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(overview.getByText("Project dashboard", { exact: true })).toBeVisible();
    await overview.getByRole("button", { name: "Project dashboard", exact: true }).click();
    await expect(page.getByTestId("project-workbench-right").locator("iframe")).toHaveAttribute(
      "src", `https://example.com/projects/${project.id}`,
    );
    await page.goto(`/${workspace.slug}/issues`);
    await page.setViewportSize({ width: 480, height: 900 });
    await page.getByRole("button", { name: "Quick links", exact: true }).click();
    await expect(page.getByRole("menuitem", { name: "Team documentation" })).toBeVisible();
    await captureLinkEvidence(page, "narrow-links");

    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(`/${workspace.slug}/settings?tab=preferences`);
    await page.getByRole("combobox", { name: "Language", exact: true }).click();
    await page.getByRole("option", { name: "简体中文", exact: true }).click();
    await expect(page.getByRole("combobox", { name: "语言", exact: true })).toBeVisible();
    await page.goto(`/${workspace.slug}/settings?tab=links`);
    await expect(page.getByRole("button", { name: "添加链接", exact: true })).toBeVisible();
    await expect(page.getByText("Team documentation", { exact: true })).toBeVisible();
    expect(
      (await page.context().cookies()).find((cookie) => cookie.name === "multica-locale")?.value,
    ).toBe("zh-Hans");
    await captureLinkEvidence(page, "settings-links-zh");
  } finally {
    if (workspaceLinkId) await api.deleteLink(workspaceLinkId);
    await api.cleanup();
  }
});

test("keeps project links in the workbench without remounting the conversation", async ({ page }) => {
  test.setTimeout(240_000);
  const api = await createTestApi("links-workbench");
  const workspace = (await api.getWorkspaces())[0]!;
  const project = await api.createProject("Website launch");
  const lead = await api.createAgent("Launch coordinator");
  await api.updateProject(project.id, { lead_agent_id: lead.id });
  await api.createIssue("Review navigation", { project_id: project.id });
  await api.createIssue("Check release notes", { project_id: project.id });
  const overviewTab = page.getByTestId("project-workbench-tab-overview");
  const tasksTab = page.getByTestId("project-workbench-tab-issues");
  const right = page.getByTestId("project-workbench-right");
  const chat = page.getByTestId("project-workbench-chat");
  const primary = right.getByRole("tab", { name: "Launch dashboard", exact: true });
  const linkMenu = right.getByRole("button", { name: "Quick links", exact: true });
  const projectPath = `/${workspace.slug}/projects/${project.id}`;
  let workspaceLinkId: string | undefined;
  try {
    await signIn(page, api.getToken());
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.route("https://example.com/launch/**", async (route) => {
      const title = new URL(route.request().url()).pathname.endsWith("/notes") ? "Release notes" : "Launch dashboard";
      await route.fulfill({ contentType: "text/html; charset=utf-8", body: `<!doctype html>
        <html lang="en"><meta charset="utf-8"><title>${title}</title>
        <body style="margin:0;padding:2rem;background:#f4f7fc;color:#172543;font:16px system-ui">
          <main><p>WEBSITE LAUNCH · DEMO DATA</p><h1>${title}</h1>
          <p>Release readiness</p><progress value="72" max="100" aria-label="Readiness">72%</progress>
          <p>7 checks complete; 3 more before launch.</p></main></body></html>` });
    });
    await page.goto(projectPath);
    await expect(tasksTab).toHaveAttribute("aria-selected", "true", { timeout: 45_000 });
    await expect(right.getByRole("tab")).toHaveCount(2);
    await expect(linkMenu).toHaveCount(0);
    await expect(chat).toBeVisible();

    const external = await api.createLink("Public handbook", "https://example.com/launch/handbook", {
      projectId: project.id, openMode: "new_tab", position: 0,
    });
    const first = await api.createLink("Launch dashboard", "https://example.com/launch/dashboard", {
      projectId: project.id, position: 1,
    });
    const secondary = await api.createLink("Release notes", "https://example.com/launch/notes", {
      projectId: project.id, position: 2,
    });
    workspaceLinkId = (await api.createLink("Team resources", "https://example.com/launch/resources")).id;
    await page.reload();
    await expect(tasksTab).toHaveAttribute("aria-selected", "true");
    await expect(primary).toBeVisible();
    await expect(right.getByRole("tab")).toHaveCount(3);
    const mountedChat = await chat.elementHandle();
    const composer = chat.locator('[contenteditable="true"]').last();
    await composer.fill("Keep this draft while I check the dashboard.");
    await primary.focus();
    await page.keyboard.press("Enter");
    await expect(primary).toHaveAttribute("aria-selected", "true");
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();
    expect(await mountedChat!.evaluate((node) => node === document.querySelector('[data-testid="project-workbench-chat"]'))).toBe(true);
    await expect(composer).toHaveText("Keep this draft while I check the dashboard.");
    await expect(page).toHaveURL(new RegExp(`/projects/${project.id}(?:\\?.*)?$`));
    await captureLinkEvidence(page, "split-en");

    await linkMenu.click();
    await expect(page.getByRole("menuitem", { name: "Release notes" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Public handbook" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Team resources" })).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Launch dashboard" })).toHaveCount(0);
    await page.getByRole("menuitem", { name: "Release notes" }).click();
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Release notes" })).toBeVisible();
    await page.reload();
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Release notes" })).toBeVisible();
    await api.updateLinkMode(secondary.id, "new_tab");
    await page.reload();
    await expect(tasksTab).toHaveAttribute("aria-selected", "true");
    await expect(right.locator("iframe")).toHaveCount(0);

    await overviewTab.click();
    const overview = right.getByTestId("project-workbench-overview");
    await expect(overview.getByRole("button", { name: "Launch dashboard", exact: true })).toBeVisible();
    await captureLinkEvidence(page, "overview-en");
    await overview.getByRole("button", { name: "Launch dashboard", exact: true }).click();
    await expect(right.locator("iframe")).toBeVisible();
    await page.getByTestId("project-workbench-expand-btn").click();
    const board = page.getByTestId("project-workbench-expanded");
    await expect(board).toBeVisible();
    const boardMenu = page.getByRole("button", { name: "Quick links", exact: true });
    await boardMenu.click();
    await page.getByRole("menuitem", { name: "Launch dashboard" }).click();
    const drawer = page.getByRole("complementary", { name: "Launch dashboard", exact: true });
    await expect(drawer.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();
    await expect(page).toHaveURL((url) => url.searchParams.get("tab") === `link:${first.id}`);
    const drawerUrl = page.url();
    await captureLinkEvidence(page, "board-drawer-en");
    await page.keyboard.press("Escape");
    await expect(drawer.locator("iframe")).toHaveCount(0);
    await expect(boardMenu).toBeFocused();
    await boardMenu.click();
    await page.getByRole("menuitem", { name: "Launch dashboard" }).click();
    await expect(drawer.locator("iframe")).toBeVisible();
    await page.goBack();
    await expect(drawer.locator("iframe")).toHaveCount(0);
    await page.getByTestId("project-workbench-restore-split-btn").click();

    await page.setViewportSize({ width: 480, height: 900 });
    if (!(await right.isVisible())) await page.getByTestId("project-workbench-toggle-right-btn").click();
    await primary.click();
    await expect(right.locator("iframe")).toBeVisible();
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();
    await captureLinkEvidence(page, "narrow-en");
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.context().addCookies([{ name: "multica-locale", value: "zh-Hans", url: new URL(page.url()).origin }]);
    await page.reload();
    await expect(right.getByRole("button", { name: "新标签页打开", exact: true })).toBeVisible();
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();
    await captureLinkEvidence(page, "split-zh");

    const splitUrl = page.url();
    await page.goto(drawerUrl);
    await expect(board).toBeVisible();
    await expect(drawer.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();
    await page.goto(splitUrl);
    await expect(right.frameLocator("iframe").getByRole("heading", { name: "Launch dashboard" })).toBeVisible();

    const missingAccess = (url: URL) => url.pathname === "/api/links" && url.searchParams.get("project_id") === project.id;
    await page.route(missingAccess, (route) => route.fulfill({ status: 403, json: { error: "Forbidden" } }));
    await page.reload();
    await expect(tasksTab).toHaveAttribute("aria-selected", "true");
    await expect(right.locator("iframe")).toHaveCount(0);
    await page.unroute(missingAccess);
    await page.reload();
    await primary.click();
    await expect(right.locator("iframe")).toBeVisible();
    await api.deleteLink(first.id);
    await api.deleteLink(external.id);
    await page.reload();
    await expect(tasksTab).toHaveAttribute("aria-selected", "true");
  } finally {
    if (workspaceLinkId) await api.deleteLink(workspaceLinkId);
    await api.cleanup();
  }
});
