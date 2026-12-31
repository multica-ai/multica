// Scenario for scripts/motion/capture.mjs: the sidebar's nested sub-issue
// branches and progress. It creates an isolated project with a parent, direct
// children, and a grandchild, then samples and records both expansion levels.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/sidebar-subissues.mjs --out ../motion/sidebar-subissues"

const viewport = { width: 1240, height: 900 };

async function createFixtures(api) {
  const issues = [];
  let project;
  const make = async (title, fields = {}) => {
    const issue = await api("POST", "/api/issues", {
      title,
      project_id: project.id,
      ...fields,
    });
    issues.push(issue);
    return issue;
  };

  project = await api("POST", "/api/projects", { title: "Launch planning" });
  try {
    const parent = await make("Prepare the launch");
    const done = await make("Approve the launch brief", { parent_issue_id: parent.id });
    const active = await make("Stage the release candidate", {
      parent_issue_id: parent.id,
      status: "in_progress",
    });
    await make("Verify the production checks", {
      parent_issue_id: active.id,
      status: "blocked",
    });
    const sibling = await make("Confirm the support rotation", { status: "todo" });
    await api("PUT", `/api/issues/${done.id}`, { status: "done" });
    return {
      project,
      parent,
      active,
      sibling,
      cleanup: async () => {
        for (const issue of [...issues].reverse()) {
          await api("DELETE", `/api/issues/${issue.id}`);
        }
        await api("DELETE", `/api/projects/${project.id}`);
      },
    };
  } catch (error) {
    for (const issue of issues.reverse()) {
      await api("DELETE", `/api/issues/${issue.id}`).catch(() => {});
    }
    await api("DELETE", `/api/projects/${project.id}`).catch(() => {});
    throw error;
  }
}

async function openProject(open, fixtures, { reducedMotion = false } = {}) {
  const page = await open("/issues", { viewport, reducedMotion });
  const projectLink = page
    .locator(`[data-mc="panel-section"] a[href*="/projects/${fixtures.project.id}"]`)
    .first();
  await projectLink.waitFor({ timeout: 45000 });
  const row = projectLink.locator("xpath=ancestor::li[1]");
  const toggle = row.getByRole("button", { name: /issues in Launch planning/i }).first();
  if ((await toggle.count()) > 0 && (await toggle.getAttribute("aria-expanded")) === "false") {
    await toggle.click();
  }
  const parentLink = page.locator(
    `[data-sidebar-list] a[href*="${fixtures.parent.identifier}"]`,
  );
  await parentLink.waitFor({ timeout: 15000 });
  const progress = parentLink.locator("xpath=ancestor::div[1]").locator('[role="img"]');
  await progress.waitFor({ timeout: 15000 });
  const progressLabel = await progress.getAttribute("aria-label");
  if (!progressLabel?.includes("1/2")) {
    throw new Error(`parent progress did not include 1/2: ${progressLabel}`);
  }
  await page.waitForTimeout(400);
  return page;
}

async function markTree(page, fixtures) {
  await page.evaluate(({ parentIdentifier, siblingIdentifier }) => {
    const link = (identifier) =>
      [...document.querySelectorAll("[data-sidebar-list] a[href*='/issues/']")].find((anchor) =>
        anchor.getAttribute("href")?.includes(identifier),
      );
    const parentRow = link(parentIdentifier)?.closest("li");
    const siblingRow = link(siblingIdentifier)?.closest("li");
    if (!parentRow || !siblingRow) throw new Error("sub-issue fixture rows were not rendered");
    parentRow.setAttribute("data-motion-tree", "true");
    siblingRow.setAttribute("data-motion-below", "true");
    const toggle = parentRow.querySelector("button[aria-expanded]");
    if (!toggle) throw new Error("parent branch toggle was not rendered");
    toggle.setAttribute("data-motion-toggle", "true");
  }, {
    parentIdentifier: fixtures.parent.identifier,
    siblingIdentifier: fixtures.sibling.identifier,
  });
}

async function markChildTree(page, fixtures) {
  const activeLink = page.locator(
    `[data-sidebar-list] a[href*="${fixtures.active.identifier}"]`,
  );
  await activeLink.waitFor({ timeout: 15000 });
  await page.evaluate((identifier) => {
    const link = [...document.querySelectorAll("[data-sidebar-list] a[href*='/issues/']")].find(
      (anchor) => anchor.getAttribute("href")?.includes(identifier),
    );
    const row = link?.closest("li");
    if (!row) throw new Error("nested sub-issue row was not rendered");
    const toggle = row.querySelector(":scope > div button[aria-expanded]");
    if (!toggle) throw new Error("nested branch toggle was not rendered");
    row.setAttribute("data-motion-child-tree", "true");
    toggle.setAttribute("data-motion-child-toggle", "true");
  }, fixtures.active.identifier);
}

export default async function sidebarSubissues({ open, sample, record, check, checks, api }) {
  const { track, monotonic, animated, instant } = checks;
  const fixtures = await createFixtures(api);
  try {
    for (const reducedMotion of [false, true]) {
      const page = await openProject(open, fixtures, { reducedMotion });
      await markTree(page, fixtures);
      const frames = await sample(
        page,
        `parent branch${reducedMotion ? ", reduced motion" : ""}`,
        {
          tree: "[data-motion-tree]",
          below: "[data-motion-below]",
        },
        () => page.locator("[data-motion-toggle]").click(),
      );
      const height = track(frames, "tree", "h");
      check(
        `parent branch, ${reducedMotion ? "reduced motion" : "normal"}: reveals at once`,
        monotonic(height),
      );
      check(
        `parent branch, ${reducedMotion ? "reduced motion" : "normal"}: ${reducedMotion ? "does not animate" : "animates"}`,
        reducedMotion ? instant(height) : animated(height),
      );
      check(
        `parent branch, ${reducedMotion ? "reduced motion" : "normal"}: sibling row moves monotonically`,
        monotonic(track(frames, "below", "y")),
      );
      await markChildTree(page, fixtures);
      const childFrames = await sample(
        page,
        `nested branch${reducedMotion ? ", reduced motion" : ""}`,
        { tree: "[data-motion-child-tree]" },
        () => page.locator("[data-motion-child-toggle]").click(),
      );
      const childHeight = track(childFrames, "tree", "h");
      check(
        `nested branch, ${reducedMotion ? "reduced motion" : "normal"}: reveals at once`,
        monotonic(childHeight),
      );
      check(
        `nested branch, ${reducedMotion ? "reduced motion" : "normal"}: ${reducedMotion ? "does not animate" : "animates"}`,
        reducedMotion ? instant(childHeight) : animated(childHeight),
      );
      await page.close();
    }

    const page = await openProject(open, fixtures);
    await markTree(page, fixtures);
    const root = await page.locator("[data-motion-tree]").boundingBox();
    if (!root) throw new Error("parent branch has no bounding box");
    await record(
      page,
      "sidebar-subissues",
      { x: 0, y: Math.max(0, root.y - 120), width: 320, height: 540 },
      async () => {
        await page.locator("[data-motion-toggle]").click();
        await page.waitForTimeout(350);
        const activeLink = page.locator(
          `[data-sidebar-list] a[href*="${fixtures.active.identifier}"]`,
        );
        await activeLink.locator("xpath=ancestor::div[1]").locator("button[aria-expanded]").click();
        await page.waitForTimeout(700);
      },
    );
    await page.close();
  } finally {
    await fixtures.cleanup();
  }
}
