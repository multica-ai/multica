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

/** Two projects and their issues, created for this run. `cleanup` deletes
 *  only these, so projects that already use the same names are left alone. */
async function createFixtures(api) {
  const projects = [];
  const issues = new Set();
  const remove = async (issue) => {
    await api("DELETE", `/api/issues/${issue.id}`);
    issues.delete(issue);
  };
  const cleanup = async () => {
    for (const issue of [...issues]) await remove(issue);
    for (const project of projects) await api("DELETE", `/api/projects/${project.id}`);
  };
  const makeProject = async (title) => {
    const project = await api("POST", "/api/projects", { title });
    projects.push(project);
    return project;
  };
  const make = async (title, project) => {
    const issue = await api("POST", "/api/issues", { title, project_id: project.id });
    issues.add(issue);
    return issue;
  };
  try {
    const aurora = await makeProject("Aurora");
    const bluewood = await makeProject("Bluewood");
    return {
      aurora,
      bluewood,
      remove,
      cleanup,
      toRow: await make("Draft the launch brief", aurora), // path A: dropped on the project's row
      toTaskRow: await make("Review the press kit", aurora), // path B: dropped on a task row
      reduced: await make("Schedule the social posts", aurora), // reduced-motion pass
      keep: await make("Set up the staging site", bluewood), // the row probe stays put
      own: await make("Write the onboarding guide", bluewood), // the no-op drop
      // The GIF passes run after the sample pass moved their sample twins, so
      // they drag their own issues to film a real cross-project filing.
      gifRow: await make("Book the launch venue", aurora), // filmed on the project's row
      gifTaskRow: await make("Print the badges", aurora), // filmed on a task row
    };
  } catch (error) {
    await cleanup();
    throw error;
  }
}

/** The drag moves at a few px per frame, and sampling can read the previous
 *  frame's transform, which shows up as an alternating ±2px jitter no one
 *  sees. A 5-point moving average absorbs it while a real reversal — many
 *  frames of one-directional travel backwards — still shows through. */
function smoothJitter(values) {
  return values.map((_, i) => {
    const window = values.slice(Math.max(0, i - 2), i + 3);
    return window.reduce((sum, v) => sum + v, 0) / window.length;
  });
}

async function openSidebar(open, fixtures, { reducedMotion = false } = {}) {
  const page = await open("/issues", { viewport, reducedMotion });
  // A dev-mode first render can take seconds to compile; the upstream
  // default of 20s is not enough on a busy machine.
  await page.waitForSelector(`[data-mc="panel-section"] a[href*="/projects/${fixtures.bluewood.id}"]`, { timeout: 45000 });
  // Disclose both projects' issue lists (the toggle flips, so only closed ones).
  for (const project of [fixtures.aurora, fixtures.bluewood]) {
    const toggle = page
      .locator(`[data-mc="panel-section"] li:has(a[href*="/projects/${project.id}"])`)
      .last()
      .getByRole("button", { name: `Issues in ${project.title}` })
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

async function markProbes(page, fixtures) {
  await page.evaluate(({ keep, aurora, bluewood }) => {
    const inSidebar = (li) => li.getBoundingClientRect().x < 320;
    const blockOf = (projectId) =>
      [...document.querySelectorAll("li")]
        .filter((li) => inSidebar(li) && !li.closest("[data-sidebar-list]"))
        .findLast((li) => li.querySelector(`a[href*="/projects/${projectId}"]`));
    const rowOf = (identifier) =>
      [...document.querySelectorAll("li")]
        .filter((li) => inSidebar(li) && li.closest("[data-sidebar-list]"))
        .find((li) => li.querySelector(`a[href*="${identifier}"]`));
    const probes = {
      "aurora-block": blockOf(aurora),
      "bluewood-block": blockOf(bluewood),
      "bluewood-row": rowOf(keep),
    };
    for (const [name, el] of Object.entries(probes)) {
      if (!el) throw new Error(`fixture row not rendered: ${name}`);
      el.setAttribute("data-probe", name);
    }
  }, { keep: fixtures.keep.identifier, aurora: fixtures.aurora.id, bluewood: fixtures.bluewood.id });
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

async function walkAndHover(page, from, to, { steps = 20, stepMs = 24, holdMs = 350 } = {}) {
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  // Walk the pointer so dnd-kit's distance activation kicks in and the
  // collision detector follows the pointer through the sidebar.
  for (let i = 1; i <= steps; i++) {
    await page.mouse.move(from.x + ((to.x - from.x) * i) / steps, from.y + ((to.y - from.y) * i) / steps);
    await page.waitForTimeout(stepMs);
  }
  await page.waitForTimeout(holdMs); // the target's tint settles before the release
}

async function dragAndDrop(page, from, to, options) {
  await walkAndHover(page, from, to, options);
  await page.mouse.up();
}

export default async function sidebarIssueMove(tools) {
  const fixtures = await createFixtures(tools.api);
  try {
    await run(tools, fixtures);
  } finally {
    await fixtures.cleanup();
  }
}

async function run({ open, sample, record, check, checks, api }, fixtures) {
  const { track, monotonic, animated } = checks;
  const projectOf = async (issue) => (await api("GET", `/api/issues/${issue.id}`)).project_id;
  const filed = (issue) => async () => {
    await new Promise((resolve) => setTimeout(resolve, 900)); // the move lands and the lists settle
    const moved = (await projectOf(issue)) === fixtures.bluewood.id;
    check(`filed into Bluewood: ${issue.identifier}`, {
      ok: moved,
      detail: moved ? "project_id is Bluewood's" : "still on the old project",
    });
  };

  for (const pass of [
    { label: "onto the project's row", issue: fixtures.toRow, gifIssue: fixtures.gifRow, to: "bluewood-block", header: true, reducedMotion: false, gif: "sidebar-issue-move-row" },
    { label: "onto the target's task row", issue: fixtures.toTaskRow, gifIssue: fixtures.gifTaskRow, to: "bluewood-row", header: false, reducedMotion: false, gif: "sidebar-issue-move-task-row" },
    { label: "reduced motion", issue: fixtures.reduced, gifIssue: null, to: "bluewood-block", header: true, reducedMotion: true, gif: null },
  ]) {
    const page = await openSidebar(open, fixtures, { reducedMotion: pass.reducedMotion });
    await markProbes(page, fixtures);
    const from = await issuePoint(page, pass.issue.identifier);
    const to = await probePoint(page, pass.to, { header: pass.header });

    // The samples cover the drag up to the hover; releasing outside them
    // keeps the source row's one-frame transform reset out of the tracks —
    // that reset is the DOM un-grabbing the row, not the motion under test.
    const frames = await sample(
      page,
      pass.label,
      {
        dragged: `[data-sidebar-list] li:has(a[href*="${pass.issue.identifier}"])`,
        auroraBlock: '[data-probe="aurora-block"]',
        bluewoodBlock: '[data-probe="bluewood-block"]',
      },
      () => walkAndHover(page, from, to),
    );
    await page.mouse.up();
    await filed(pass.issue)();
    const y = smoothJitter(track(frames, "dragged", "y"));
    check(`${pass.label}: dragged row tracks the pointer`, animated(y, { minFrames: 5 }));
    check(`${pass.label}: dragged row never reverses`, monotonic(y));
    check(`${pass.label}: Aurora's block stays still`, monotonic(track(frames, "auroraBlock", "y")));
    check(`${pass.label}: Bluewood's block stays still`, monotonic(track(frames, "bluewoodBlock", "y")));

    if (pass.gif) {
      const gifPage = await openSidebar(open, fixtures);
      await markProbes(gifPage, fixtures);
      const clip = await gifPage.evaluate(() => {
        const box = (probe) =>
          document.querySelector(`[data-probe="${probe}"]`)?.getBoundingClientRect().toJSON() ?? null;
        const aurora = box("aurora-block");
        const bluewood = box("bluewood-block");
        const top = Math.min(aurora?.y ?? 0, bluewood?.y ?? 0);
        return { x: 0, y: Math.max(top - 40, 0), width: 300, height: (bluewood?.y ?? top) - top + 220 };
      });
      const gifFrom = await issuePoint(gifPage, pass.gifIssue.identifier);
      const gifTo = await probePoint(gifPage, pass.to, { header: pass.header });
      await record(gifPage, pass.gif, clip, async () => {
        // A slower walk stretches the drag over more of the GIF's frames:
        // the recorder keeps real timing, but screenshots can cost ~300ms
        // each on a busy machine, so a 1.5s drag is otherwise only a
        // handful of frames.
        await dragAndDrop(gifPage, gifFrom, gifTo, { steps: 30, stepMs: 55, holdMs: 500 });
        await gifPage.waitForTimeout(700);
      });
      await gifPage.close();
    }
    await page.close();
    // The sidebar lists the first SIDEBAR_FIRST_PAGE issues of a project;
    // removing each pass's moved issues keeps every pass starting from the
    // same two-row Bluewood instead of pushing `keep` onto the second page.
    for (const moved of [pass.issue, pass.gifIssue]) {
      if (moved) await fixtures.remove(moved);
    }
  }

  // A drop back on the issue's own project is a no-op: nothing is written.
  {
    const page = await openSidebar(open, fixtures);
    await markProbes(page, fixtures);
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
      () => walkAndHover(page, from, to),
    );
    await page.mouse.up();
    check("own-project drop: Aurora's block stays still", monotonic(track(frames, "auroraBlock", "y")));
    check("own-project drop: Bluewood's block stays still", monotonic(track(frames, "bluewoodBlock", "y")));
    await new Promise((resolve) => setTimeout(resolve, 900));
    const kept = (await projectOf(fixtures.own)) === fixtures.bluewood.id;
    check(`own-project drop: ${fixtures.own.identifier} keeps its project`, {
      ok: kept,
      detail: kept ? "project_id is unchanged" : "the drop moved the issue",
    });
    await page.close();
  }
}
