// Scenario for scripts/motion/capture.mjs: PanelDisclosure first-expand settle
// + sticky "Show less" bar under pagination and reverse scroll at 1280×650.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/sidebar-sticky-collapse.mjs --out ../motion"

const VIEWPORT = { width: 1280, height: 650 };
const PROJECT_TITLE = "Core Platform";

function listOf(res, key) {
  if (Array.isArray(res)) return res;
  return res?.[key] ?? res?.items ?? [];
}

async function seed(api, log) {
  const projects = listOf(await api("GET", "/api/projects"), "projects");
  let project = projects.find((p) => p.title === PROJECT_TITLE && !p.archived_at);
  if (!project) {
    project = await api("POST", "/api/projects", { title: PROJECT_TITLE });
  }

  const existing = listOf(await api("GET", "/api/issues?limit=100"), "issues");
  const existingProjectIssues = existing.filter((i) => i.project_id === project.id);
  for (let n = existingProjectIssues.length + 1; n <= 24; n++) {
    await api("POST", "/api/issues", {
      title: `Platform task ${String(n).padStart(2, "0")}`,
      project_id: project.id,
    });
  }

  const existingNoProject = existing.filter((i) => !i.project_id);
  for (let n = existingNoProject.length + 1; n <= 24; n++) {
    await api("POST", "/api/issues", {
      title: `Backlog task ${String(n).padStart(2, "0")}`,
    });
  }

  log(`seeded: project "${project.title}" (24+ issues) and 24+ no-project issues`);
  return project;
}

async function openFreshWorkPanel(open, slug, { theme = "light", reducedMotion = false, storage = {} } = {}) {
  const page = await open("/issues", {
    viewport: VIEWPORT,
    theme,
    reducedMotion,
    storage: {
      [`multica_sidebar_tree:${slug}`]: JSON.stringify({ state: { expanded: [] }, version: 3 }),
      ...storage,
    },
  });
  await page.waitForSelector('button[aria-label="Issues in Core Platform"]', { timeout: 60000 });
  await page.waitForTimeout(1000);
  return page;
}

async function loadAllPages(page, listSelector) {
  const list = page.locator(listSelector);
  const showLess = list.locator('[data-slot="panel-sticky-collapse"] button');
  const loadMore = list.getByRole("button", { name: /^Load more\b/ });
  await loadMore.waitFor({ timeout: 15000 });
  for (let i = 0; i < 10; i++) {
    if ((await showLess.count()) > 0) break;
    await loadMore.click();
    await page.waitForFunction(
      (sel) => {
        const ul = document.querySelector(sel);
        return ul && !ul.querySelector("button:disabled");
      },
      listSelector,
    );
  }
  await showLess.waitFor({ timeout: 10000 });
  await page.waitForTimeout(250);
  return { list, showLess };
}

async function measureListSticky(page, listSelector) {
  return page.evaluate((sel) => {
    const ul = document.querySelector(sel);
    if (!ul) return null;
    const isScrollable = (el) => {
      const s = getComputedStyle(el);
      return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
    };
    let scroller = ul.parentElement;
    const clipped = [];
    while (scroller && !isScrollable(scroller)) {
      const s = getComputedStyle(scroller);
      if (s.overflowX !== "visible" || s.overflowY !== "visible") {
        clipped.push({ overflowX: s.overflowX, overflowY: s.overflowY });
      }
      scroller = scroller.parentElement;
    }
    const footer = ul.querySelector('[data-slot="panel-sticky-collapse"]');
    const button = footer?.querySelector("button") ?? footer;
    if (!scroller || !footer || !button) return null;
    const pRect = scroller.getBoundingClientRect();
    const fRect = footer.getBoundingClientRect();
    const bRect = button.getBoundingClientRect();
    const cx = bRect.left + bRect.width / 2;
    const cy = Math.min(bRect.top + bRect.height / 2, pRect.bottom - 2);
    const hitEl = document.elementFromPoint(cx, cy);
    return {
      stuck: footer.getAttribute("data-stuck"),
      gap: Math.round((pRect.bottom - fRect.bottom) * 10) / 10,
      overflow: Math.round((fRect.bottom - pRect.bottom) * 10) / 10,
      hit: !!hitEl && (hitEl === button || button.contains(hitEl) || hitEl === footer || footer.contains(hitEl)),
      clippedCount: clipped.length,
      scrollTop: Math.round(scroller.scrollTop),
    };
  }, listSelector);
}

async function getScrollTargets(page, listSelector, { extraBottom = 0 } = {}) {
  return page.evaluate(
    ({ sel, extra }) => {
      const ul = document.querySelector(sel);
      if (!ul) throw new Error(`Missing list: ${sel}`);
      const isScrollable = (el) => {
        const s = getComputedStyle(el);
        return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
      };
      let el = ul.parentElement;
      while (el && !isScrollable(el)) el = el.parentElement;
      if (!el) throw new Error(`Missing scrollable PanelBody for: ${sel}`);
      const ulRect = ul.getBoundingClientRect();
      const pRect = el.getBoundingClientRect();
      const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
      const endTop = Math.max(0, Math.min(maxTop, Math.round(el.scrollTop + (ulRect.bottom - pRect.bottom) + 24 + extra)));
      const stickyTop = Math.max(0, endTop - 340);
      return { scrollTop: Math.round(el.scrollTop), endTop, stickyTop };
    },
    { sel: listSelector, extra: extraBottom },
  );
}

async function smoothScrollTo(page, listSelector, targetTop, durationMs = 280) {
  await page.evaluate(
    ({ sel, to, ms }) =>
      new Promise((resolve) => {
        const ul = document.querySelector(sel);
        const isScrollable = (el) => {
          const s = getComputedStyle(el);
          return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
        };
        let scroller = ul?.parentElement ?? null;
        while (scroller && !isScrollable(scroller)) scroller = scroller.parentElement;
        if (!scroller) {
          resolve();
          return;
        }
        const from = scroller.scrollTop;
        if (ms <= 0 || Math.abs(to - from) < 1) {
          scroller.scrollTop = to;
          resolve();
          return;
        }
        const t0 = performance.now();
        const tick = (now) => {
          const p = Math.min(1, (now - t0) / ms);
          const eased = 1 - (1 - p) ** 3;
          scroller.scrollTop = from + (to - from) * eased;
          if (p < 1) requestAnimationFrame(tick);
          else resolve();
        };
        requestAnimationFrame(tick);
      }),
    { sel: listSelector, to: targetTop, ms: durationMs },
  );
}

async function waitForStuckState(page, listSelector, stuck) {
  await page.waitForFunction(
    ({ sel, expected }) =>
      document.querySelector(`${sel} [data-slot="panel-sticky-collapse"]`)?.getAttribute("data-stuck") === expected,
    { sel: listSelector, expected: stuck },
    { timeout: 3000 },
  );
}

async function recordStickyCycle(page, toggleSel, listSel, { extraBottom = 0 } = {}) {
  await page.click(toggleSel);
  const { showLess } = await loadAllPages(page, listSel);
  const { endTop, stickyTop } = await getScrollTargets(page, listSel, { extraBottom });
  await smoothScrollTo(page, listSel, stickyTop, 280);
  await waitForStuckState(page, listSel, "true");
  await page.waitForTimeout(450);
  await smoothScrollTo(page, listSel, endTop, 320);
  await waitForStuckState(page, listSel, "false");
  await page.waitForTimeout(450);
  await smoothScrollTo(page, listSel, stickyTop, 280);
  await waitForStuckState(page, listSel, "true");
  await page.waitForTimeout(350);
  await showLess.click();
  await page.waitForTimeout(300);
}

const DISCLOSURE_PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

export default async function sidebarStickyCollapse({ open, sample, record, check, checks, api, slug, log }) {
  const { track, monotonic, animated, instant, landsOn } = checks;
  const project = await seed(api, log);
  const projectListSel = `[data-sidebar-list="project:${project.id}"]`;

  // 1. Sample fresh first-expand PanelDisclosure animation and post-settle overflow across motion modes.
  for (const pass of DISCLOSURE_PASSES) {
    const page = await openFreshWorkPanel(open, slug, { theme: "light", ...pass.options });
    const toggle = page.locator('button[aria-label="Issues in Core Platform"]');
    // Hover first to warm prefetch so disclosure height animates smoothly without mid-flight skeleton swap.
    await toggle.hover();
    await page.waitForTimeout(200);

    const disclosureSelector = `div:has(> ${projectListSel})`;
    const frames = await sample(
      page,
      `${pass.name}, project first expand`,
      { disclosure: disclosureSelector },
      () => toggle.click(),
      { quietMs: 400 },
    );

    await page.waitForSelector(`${projectListSel} button`, { timeout: 15000 });
    await page.waitForTimeout(250);

    const overflowAfter = await page.evaluate((sel) => {
      const el = document.querySelector(sel);
      if (!el) return "missing";
      const s = getComputedStyle(el);
      return `${s.overflowX}/${s.overflowY}`;
    }, disclosureSelector);

    check(`${pass.name}, expand: disclosure clipping cleared (overflow=${overflowAfter})`, {
      ok: overflowAfter === "visible/visible",
      detail: overflowAfter,
    });

    const disclosureHeight = track(frames, "disclosure", "h");
    check(`${pass.name}, expand: disclosure height grows monotonically`, monotonic(disclosureHeight));
    if (pass.reduced) {
      check(`${pass.name}, expand: reduced motion snaps immediately`, instant(disclosureHeight));
    } else {
      check(`${pass.name}, expand: animates smoothly across frames`, animated(disclosureHeight));
    }
  }

  // 2. QA regression cases: fresh session -> first expand -> paginate -> wheel UP 320px -> verify 0px bottom gap & hit test.
  const REVERSE_CASES = [
    {
      label: "project-light",
      theme: "light",
      toggleSel: 'button[aria-label="Issues in Core Platform"]',
      listSel: projectListSel,
    },
    {
      label: "view-dark",
      theme: "dark",
      toggleSel: 'button[aria-label="Issues in All issues"]',
      listSel: '[data-sidebar-list="builtin:all_issues"]',
    },
    {
      label: "none-light",
      theme: "light",
      toggleSel: 'button:text-is("No project")',
      listSel: '[data-sidebar-list="project:none"]',
    },
  ];

  for (const rc of REVERSE_CASES) {
    const page = await openFreshWorkPanel(open, slug, { theme: rc.theme });
    await page.locator(rc.toggleSel).first().click();
    await loadAllPages(page, rc.listSel);

    // Mark the enclosing PanelBody scroller uniquely on the DOM element for frame sampling.
    await page.evaluate((sel) => {
      const ul = document.querySelector(sel);
      const isScrollable = (el) => {
        const s = getComputedStyle(el);
        return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
      };
      let el = ul?.parentElement ?? null;
      while (el && !isScrollable(el)) el = el.parentElement;
      el?.setAttribute("data-motion-panel-body", "true");
    }, rc.listSel);

    const panelBox = await page.locator('[data-motion-panel-body="true"]').boundingBox();
    if (!panelBox) throw new Error(`Missing PanelBody bounding box for ${rc.label}`);
    const beforeMetrics = await measureListSticky(page, rc.listSel);

    const frames = await sample(
      page,
      `${rc.label} reverse-scroll`,
      {
        panel: '[data-motion-panel-body="true"]',
        button: `${rc.listSel} [data-slot="panel-sticky-collapse"]`,
      },
      async () => {
        await page.mouse.move(panelBox.x + panelBox.width / 2, panelBox.y + panelBox.height / 2);
        await page.mouse.wheel(0, -320);
      },
      { quietMs: 450 },
    );

    const metrics = await measureListSticky(page, rc.listSel);
    check(`${rc.label} reverse wheel scrolled panel upward`, {
      ok:
        (beforeMetrics?.scrollTop ?? 0) > 0
          ? (metrics?.scrollTop ?? Infinity) < beforeMetrics.scrollTop
          : (metrics?.scrollTop ?? -1) === 0,
      detail: `${beforeMetrics?.scrollTop} → ${metrics?.scrollTop}`,
    });
    check(`${rc.label} disclosure overflow cleared`, {
      ok: metrics?.clippedCount === 0,
      detail: `clippedCount=${metrics?.clippedCount}`,
    });
    check(`${rc.label} footer pins to panel bottom on reverse scroll`, landsOn(frames, "button", "panel", { props: ["bottom"], tolerance: 1 }));
    check(`${rc.label} footer stays still vertically during wheel scroll`, monotonic(track(frames, "button", "y"), { tolerance: 1 }));
    const maxFrameOverflow = frames.reduce((worst, frame) => {
      const b = frame.rects.button;
      const p = frame.rects.panel;
      if (!b || !p) return worst;
      return Math.max(worst, b.y + b.h - (p.y + p.h));
    }, -Infinity);
    check(`${rc.label} footer never escapes below panel across frames`, {
      ok: Number.isFinite(maxFrameOverflow) && maxFrameOverflow <= 1,
      detail: `maxOverflow=${Math.round(maxFrameOverflow * 10) / 10}px`,
    });
    check(`${rc.label} sticky state + click hit test`, {
      ok: metrics?.stuck === "true" && Math.abs(metrics?.gap ?? 99) <= 1 && metrics?.hit === true,
      detail: JSON.stringify(metrics),
    });

    // Scroll back to natural list end and verify seamless in-flow transition.
    await page.evaluate((sel) => {
      const ul = document.querySelector(sel);
      let el = ul?.parentElement ?? null;
      while (el && getComputedStyle(el).overflowY !== "auto") el = el.parentElement;
      if (el) {
        const r = ul.getBoundingClientRect();
        const p = el.getBoundingClientRect();
        el.scrollTop += r.bottom - p.bottom + 16;
      }
    }, rc.listSel);
    await page.waitForTimeout(150);
    const endMetrics = await measureListSticky(page, rc.listSel);
    check(`${rc.label} returns to normal flow at list end`, {
      ok: endMetrics?.stuck === "false" && endMetrics?.hit === true,
      detail: JSON.stringify(endMetrics),
    });
  }

  // 3. Record separate 2x GIFs of fixed fresh-expand -> paginate -> reverse-scroll -> in-flow -> collapse.
  const lightPage = await openFreshWorkPanel(open, slug, { theme: "light" });
  const sidebarClip = await lightPage.locator("aside").first().boundingBox();
  await record(
    lightPage,
    "sidebar-sticky-project-light",
    sidebarClip ?? { x: 56, y: 0, width: 280, height: VIEWPORT.height },
    () => recordStickyCycle(lightPage, 'button[aria-label="Issues in Core Platform"]', projectListSel),
  );

  const darkPage = await openFreshWorkPanel(open, slug, { theme: "dark" });
  const darkClip = await darkPage.locator("aside").first().boundingBox();
  await record(
    darkPage,
    "sidebar-sticky-view-dark",
    darkClip ?? { x: 56, y: 0, width: 280, height: VIEWPORT.height },
    () => recordStickyCycle(darkPage, 'button[aria-label="Issues in All issues"]', '[data-sidebar-list="builtin:all_issues"]', { extraBottom: 80 }),
  );
}
