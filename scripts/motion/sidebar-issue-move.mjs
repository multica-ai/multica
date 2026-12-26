// Scenario for scripts/motion/capture.mjs: filing an issue into another
// project by dragging it in the sidebar's Projects section.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/sidebar-issue-move.mjs --out ../motion/sidebar-issue-move"
//
// An issue dropped on another project's row — or on any row of its disclosed
// issue list — files into that project; a drop back on the issue's own
// project is a no-op. The drag is direct manipulation: the dragged row must
// track the pointer without reversing, the project blocks must stay still
// while it travels, and reduced motion must not change any of that. Each
// drop is verified through the API, so a silent no-op cannot pass as a move.

const viewport = { width: 1280, height: 900 };

async function ensureFixtures(api) {
  const { projects } = await api("GET", "/api/projects?include_archived=true");
  const byTitle = (title) => projects.find((p) => p.title === title);
  const aurora = byTitle("Aurora") ?? (await api("POST", "/api/projects", { title: "Aurora" }));
  const bluewood = byTitle("Bluewood") ?? (await api("POST", "/api/projects", { title: "Bluewood" }));

  // Fresh issues for this run: the moves below change project_id, so a rerun
  // must not drag last run's leftovers.
  const { issues } = await api("GET", "/api/issues?limit=100");
  for (const issue of issues) {
    if (issue.project_id === aurora.id || issue.project_id === bluewood.id) {
      await api("DELETE", `/api/issues/${issue.id}`);
    }
  }
  const make = (title, project) => api("POST", "/api/issues", { title, project_id: project.id });
  return {
    aurora,
    bluewood,
    toRow: await make("Draft the launch brief", aurora), // path A: dropped on the project's row
    toTaskRow: await make("Review the press kit", aurora), // path B: dropped on a task row
    reduced: await make("Schedule the social posts", aurora), // reduced-motion pass
    keep: await make("Set up the staging site", bluewood), // the row probe stays put
    own: await make("Write the onboarding guide", bluewood), // the no-op drop
  };
}

async function openSidebar(open, { reducedMotion = false } = {}) {
  const page = await open("/issues", { viewport, reducedMotion });
  await page.waitForSelector('[data-mc="panel-section"] a[href*="/projects/"]', { timeout: 20000 });
  // Disclose both projects' issue lists (the toggle flips, so only closed ones).
  for (const name of ["Aurora", "Bluewood"]) {
    const toggle = page
      .locator('[data-mc="panel-section"]')
      .getByRole("button", { name: `Issues in ${name}` })
      .first();
    if ((await toggle.count()) > 0 && (await toggle.getAttribute("aria-expanded")) === "false") {
      await toggle.click();
    }
  }
  await page.waitForSelector('[data-mc="panel-section"] [data-sidebar-list] a[href*="/issues/"]', {
    timeout: 10000,
  });
  await page.waitForTimeout(1000); // fonts and row data
  return page;
}

async function markProbes(page, keepIdentifier) {
  await page.evaluate((keep) => {
    const inSidebar = (li) => li.getBoundingClientRect().x < 320;
    const blockOf = (title) =>
      [...document.querySelectorAll("li")]
        .filter((li) => inSidebar(li) && !li.closest("[data-sidebar-list]") && li.querySelector('a[href*="/projects/"]'))
        .find((li) => li.querySelector('a[href*="/projects/"]')?.textContent.includes(title));
    const rowOf = (identifier) =>
      [...document.querySelectorAll("li")]
        .filter((li) => inSidebar(li) && li.closest("[data-sidebar-list]"))
        .find((li) => li.querySelector(`a[href*="${identifier}"]`));
    const probes = {
      "aurora-block": blockOf("Aurora"),
      "bluewood-block": blockOf("Bluewood"),
      "bluewood-row": rowOf(keep),
    };
    for (const [name, el] of Object.entries(probes)) {
      if (!el) throw new Error(`fixture row not rendered: ${name}`);
      el.setAttribute("data-probe", name);
    }
  }, keepIdentifier);
}

/** The point a drag starts from: the issue row's center, kept inside the
 *  sidebar's label column like a real pointer would be. */
async function issuePoint(page, identifier) {
  const box = await page
    .locator(`[data-sidebar-list] li:has(a[href*="${identifier}"])`)
    .first()
    .boundingBox();
  if (!box) throw new Error(`issue row missing: ${identifier}`);
  return { x: box.x + Math.min(box.width / 2, 80), y: box.y + box.height / 2 };
}

/** Where the drop lands: a project row's header when `header`, else the
 *  block's middle (its disclosed list). */
async function probePoint(page, name, { header = false } = {}) {
  const box = await page.locator(`[data-probe="${name}"]`).first().boundingBox();
  if (!box) throw new Error(`probe missing: ${name}`);
  return { x: box.x + Math.min(box.width / 2, 80), y: header ? box.y + 14 : box.y + box.height / 2 };
}

async function dragAndDrop(page, from, to) {
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  // Walk the pointer so dnd-kit's distance activation kicks in and the
  // collision detector follows the pointer through the sidebar.
  const steps = 20;
  for (let i = 1; i <= steps; i++) {
    await page.mouse.move(from.x + ((to.x - from.x) * i) / steps, from.y + ((to.y - from.y) * i) / steps);
    await page.waitForTimeout(24);
  }
  await page.waitForTimeout(350); // the target's tint settles before the release
  await page.mouse.up();
}

export default async function sidebarIssueMove({ open, sample, record, check, checks, api }) {
  const { track, monotonic, animated } = checks;
  const fixtures = await ensureFixtures(api);
  const projectOf = async (issue) => (await api("GET", `/api/issues/${issue.id}`)).project_id;
  const filed = (issue) => async () => {
    await new Promise((resolve) => setTimeout(resolve, 900)); // the move lands and the lists settle
    check(`filed into Bluewood: ${issue.identifier}`, (await projectOf(issue)) === fixtures.bluewood.id);
  };

  for (const pass of [
    { label: "onto the project's row", issue: fixtures.toRow, to: "bluewood-block", header: true, reducedMotion: false, gif: "sidebar-issue-move-row" },
    { label: "onto the target's task row", issue: fixtures.toTaskRow, to: "bluewood-row", header: false, reducedMotion: false, gif: "sidebar-issue-move-task-row" },
    { label: "reduced motion", issue: fixtures.reduced, to: "bluewood-block", header: true, reducedMotion: true, gif: null },
  ]) {
    const page = await openSidebar(open, { reducedMotion: pass.reducedMotion });
    await markProbes(page, fixtures.keep.identifier);
    const from = await issuePoint(page, pass.issue.identifier);
    const to = await probePoint(page, pass.to, { header: pass.header });

    const frames = await sample(
      page,
      pass.label,
      {
        dragged: `[data-sidebar-list] li:has(a[href*="${pass.issue.identifier}"])`,
        auroraBlock: '[data-probe="aurora-block"]',
        bluewoodBlock: '[data-probe="bluewood-block"]',
      },
      () => dragAndDrop(page, from, to).then(filed(pass.issue)),
    );
    const y = track(frames, "dragged", "y");
    check(`${pass.label}: dragged row tracks the pointer`, animated(y, { minFrames: 5 }));
    check(`${pass.label}: dragged row never reverses`, monotonic(y));
    check(
      `${pass.label}: project blocks stay still`,
      monotonic(track(frames, "auroraBlock", "y")) && monotonic(track(frames, "bluewoodBlock", "y")),
    );

    if (pass.gif) {
      const gifPage = await openSidebar(open);
      await markProbes(gifPage, fixtures.keep.identifier);
      const clip = await gifPage.evaluate(() => {
        const box = (probe) =>
          document.querySelector(`[data-probe="${probe}"]`)?.getBoundingClientRect().toJSON() ?? null;
        const aurora = box("aurora-block");
        const bluewood = box("bluewood-block");
        const top = Math.min(aurora?.y ?? 0, bluewood?.y ?? 0);
        return { x: 0, y: Math.max(top - 40, 0), width: 300, height: (bluewood?.y ?? top) - top + 220 };
      });
      const gifFrom = await issuePoint(gifPage, pass.issue.identifier);
      const gifTo = await probePoint(gifPage, pass.to, { header: pass.header });
      await record(gifPage, pass.gif, clip, async () => {
        await dragAndDrop(gifPage, gifFrom, gifTo);
        await gifPage.waitForTimeout(700);
      });
      await gifPage.close();
    }
    await page.close();
  }

  // A drop back on the issue's own project is a no-op: nothing is written.
  {
    const page = await openSidebar(open);
    await markProbes(page, fixtures.keep.identifier);
    const from = await issuePoint(page, fixtures.own.identifier);
    const to = await probePoint(page, "bluewood-block", { header: true });
    const frames = await sample(
      page,
      "back on its own project",
      {
        dragged: `[data-sidebar-list] li:has(a[href*="${fixtures.own.identifier}"])`,
        auroraBlock: '[data-probe="aurora-block"]',
        bluewoodBlock: '[data-probe="bluewood-block"]',
      },
      () => dragAndDrop(page, from, to),
    );
    check("own-project drop: project blocks stay still", monotonic(track(frames, "auroraBlock", "y")));
    await new Promise((resolve) => setTimeout(resolve, 900));
    check(
      `own-project drop: ${fixtures.own.identifier} keeps its project`,
      (await projectOf(fixtures.own)) === fixtures.bluewood.id,
    );
    await page.close();
  }
}
