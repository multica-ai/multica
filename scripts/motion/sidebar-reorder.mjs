// Scenario for scripts/motion/capture.mjs: dropping a dragged row in the 1.0
// sidebar (pins, projects, saved views) and its Customize popover.
//
//   echo FF_MULTICA_V1=true >> .env.worktree
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/dev-fixtures.mjs sidebar"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/sidebar-reorder.mjs --out ../motion/sidebar-reorder"
//
// Releases the first row a little past the third slot, then checks that it
// glides straight there without revisiting its old place, and that the rows
// that made room stay still.

const viewport = { width: 1240, height: 900 };
const SIDEBAR = '[data-slot="v1-sidebar-content"]';
const SORTABLE = '[aria-roledescription="sortable"]';
const LISTS = {
  pins: { rows: `${SIDEBAR} [data-pinned-section] li${SORTABLE}` },
  projects: { rows: `${SIDEBAR} li${SORTABLE}:has(a[href*="/projects/"])`, outside: "[data-pinned-section]" },
  views: { rows: `${SIDEBAR} li${SORTABLE}:has(a[href*="view="])`, outside: "[data-pinned-section]" },
  customize: { rows: '[data-slot="v1-customize-section-row"]', handle: SORTABLE },
};
const PAST_SLOT = 9;

async function openSidebar(open, list, options) {
  const page = await open("/issues", { viewport, ...options });
  await page.waitForSelector(LISTS.projects.rows, { timeout: 20000 });
  await page.waitForTimeout(1000); // fonts and row data
  if (list === "customize") {
    await page.locator(SIDEBAR).getByText("Projects", { exact: true }).first().click({ button: "right" });
    await page.getByRole("menuitem", { name: /customize sidebar/i }).click();
    await page.waitForSelector(LISTS.customize.rows);
    await page.waitForTimeout(300); // popover entry
  }
  // Rows keep their node when they move, so a mark set now follows each one.
  const count = await page.evaluate(({ rows, outside }) => {
    const found = [...document.querySelectorAll(rows)].filter((row) => !outside || !row.closest(outside));
    found.forEach((row, i) => row.setAttribute("data-probe", String(i)));
    return found.length;
  }, LISTS[list]);
  if (count < 3) throw new Error(`${list}: needs 3 rows, found ${count}`);
  return page;
}

async function dragPastThirdSlot(page, list) {
  const handle = LISTS[list].handle ? ` ${LISTS[list].handle}` : "";
  const from = await page.locator(`[data-probe="0"]${handle}`).first().boundingBox();
  const first = await page.locator('[data-probe="0"]').boundingBox();
  const third = await page.locator('[data-probe="2"]').boundingBox();
  const x = from.x + Math.min(from.width / 2, 60);
  const y = from.y + from.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x, y + 8, { steps: 3 });
  await page.mouse.move(x + 6, y + third.y - first.y + PAST_SLOT, { steps: 14 });
  await page.waitForTimeout(350); // the rows that make room finish moving
}

export default async function sidebarReorder({ open, sample, record, check, checks, api }) {
  const { track, monotonic, animated, instant } = checks;
  const { views = [] } = await api("GET", "/api/issue-views?scope_type=all");
  for (let i = views.length; i < 3; i++) {
    await api("POST", "/api/issue-views", { name: `Motion view ${i + 1}`, scope_type: "workspace", query: {}, display: {} });
  }

  // One at a time: the lists save to a shared preference, which syncs to every open page.
  for (const list of Object.keys(LISTS)) {
    for (const reducedMotion of [false, true]) {
      const label = `${list}${reducedMotion ? ", reduced motion" : ""}`;
      const page = await openSidebar(open, list, { reducedMotion });
      await dragPastThirdSlot(page, list);
      const frames = await sample(
        page,
        label,
        { dragged: '[data-probe="0"]', second: '[data-probe="1"]', third: '[data-probe="2"]' },
        () => page.mouse.up(),
      );
      const y = track(frames, "dragged", "y");
      check(`${label}: dragged row goes straight to its slot`, monotonic(y));
      check(`${label}: ${reducedMotion ? "lands at once" : "glides"}`, reducedMotion ? instant(y) : animated(y));
      for (const row of ["second", "third"]) check(`${label}: ${row} row stays still`, monotonic(track(frames, row, "y")));
      await page.close();
    }
  }

  const page = await openSidebar(open, "projects");
  const top = await page.locator('[data-probe="0"]').boundingBox();
  await record(page, "sidebar-reorder", { x: 0, y: top.y - 40, width: 280, height: 170 }, async () => {
    await dragPastThirdSlot(page, "projects");
    await page.mouse.up();
    await page.waitForTimeout(500);
  });
}
