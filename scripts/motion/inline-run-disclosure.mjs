// Scenario for scripts/motion/capture.mjs: Inline Run expand and collapse
// (`useRunDisclosureMotion` chevron rotation + WAAPI reveal on `InlineCommentRun`).
//
//   make env-exec ARGS="-- node scripts/dev-fixtures.mjs task"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/inline-run-disclosure.mjs --out ../motion/inline-run-disclosure"
//
// Covers normal motion, OS `prefers-reduced-motion: reduce`, and the Appearance
// page's Reduce motion switch.

const RUN_SECTION = "section[data-run-id]";
const RUN_TRIGGER = `${RUN_SECTION} [data-run-summary-row] button[aria-expanded]`;
const RUN_CHEVRON = `${RUN_TRIGGER} svg.icon-chevron-right`;

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

async function findIssueWithRun(api) {
  const res = await api("GET", "/api/issues?limit=50");
  const issues = Array.isArray(res) ? res : (res?.issues ?? res?.items ?? []);
  for (const issue of issues) {
    const tasks = await api("GET", `/api/issues/${issue.id}/task-runs`).catch(() => []);
    const list = Array.isArray(tasks) ? tasks : (tasks?.tasks ?? tasks?.items ?? []);
    if (list.length > 0) return issue;
  }
  throw new Error('no issue with an inline run found; run `make env-exec ARGS="-- node scripts/dev-fixtures.mjs task"` first');
}

function watchDisclosure(page) {
  return page.evaluate(({ triggerSel, chevronSel }) => {
    const state = { angles: [], opacities: [], stopped: false };
    window.__runDisclosure = state;
    const parseAngle = (el) => {
      if (!el) return null;
      const rot = getComputedStyle(el).rotate;
      if (rot && rot !== "none") {
        const match = rot.match(/(-?[\d.]+)deg/);
        if (match) return Math.round(Number(match[1]) * 10) / 10;
      }
      const tf = getComputedStyle(el).transform;
      if (!tf || tf === "none") return 0;
      const m = tf.match(/matrix\(([^)]+)\)/);
      if (!m) return 0;
      const [a, b] = m[1].split(",").map(Number);
      return Math.round(((Math.atan2(b, a) * 180) / Math.PI) * 10) / 10;
    };
    const frame = () => {
      if (state.stopped) return;
      const trigger = document.querySelector(triggerSel);
      const chevron = document.querySelector(chevronSel);
      const angle = parseAngle(chevron);
      if (angle !== null) state.angles.push(angle);
      const regionId = trigger?.getAttribute("aria-controls");
      const content = regionId ? document.getElementById(regionId) : null;
      if (content) {
        state.opacities.push(Math.round(Number(getComputedStyle(content).opacity) * 1000) / 10);
      }
      requestAnimationFrame(frame);
    };
    requestAnimationFrame(frame);
  }, { triggerSel: RUN_TRIGGER, chevronSel: RUN_CHEVRON });
}

const stopDisclosure = (page) =>
  page.evaluate(() => {
    window.__runDisclosure.stopped = true;
    return { angles: window.__runDisclosure.angles, opacities: window.__runDisclosure.opacities };
  });

async function openIssueWithRun(open, identifier, options) {
  const page = await open(`/issues/${identifier}`, options);
  const trigger = page.locator(RUN_TRIGGER).first();
  await trigger.waitFor({ timeout: 60000 });
  await trigger.scrollIntoViewIfNeeded();
  await page.waitForTimeout(1200);
  return { page, trigger };
}

export default async function inlineRunDisclosure({ open, sample, record, check, checks, api, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  const issue = await findIssueWithRun(api);

  for (const pass of PASSES) {
    const { page, trigger } = await openIssueWithRun(open, issue.identifier, { ...pass.options, locale });

    // 1. Expand
    await watchDisclosure(page);
    const expandFrames = await sample(
      page,
      `${pass.name}, expand inline run`,
      { section: RUN_SECTION },
      () => trigger.click(),
      { quietMs: 450 },
    );
    const expandWatch = await stopDisclosure(page);
    const expandHeight = track(expandFrames, "section", "h");

    check(`${pass.name}, expand: section grows monotonically`, monotonic(expandHeight));
    if (pass.reduced) {
      check(`${pass.name}, expand: chevron snaps instantly`, instant(expandWatch.angles));
      check(`${pass.name}, expand: content appears without fade`, instant(expandWatch.opacities));
    } else {
      check(`${pass.name}, expand: chevron rotates smoothly`, animated(expandWatch.angles));
      check(`${pass.name}, expand: chevron rotation is monotonic`, monotonic(expandWatch.angles));
      check(`${pass.name}, expand: content fades in smoothly`, animated(expandWatch.opacities));
      check(`${pass.name}, expand: content opacity is monotonic`, monotonic(expandWatch.opacities));
    }

    // 2. Collapse
    await watchDisclosure(page);
    const collapseFrames = await sample(
      page,
      `${pass.name}, collapse inline run`,
      { section: RUN_SECTION },
      () => trigger.click(),
      { quietMs: 450 },
    );
    const collapseWatch = await stopDisclosure(page);
    const collapseHeight = track(collapseFrames, "section", "h");

    check(`${pass.name}, collapse: section shrinks monotonically`, monotonic(collapseHeight));
    if (pass.reduced) {
      check(`${pass.name}, collapse: chevron snaps instantly`, instant(collapseWatch.angles));
    } else {
      check(`${pass.name}, collapse: chevron rotates back smoothly`, animated(collapseWatch.angles));
      check(`${pass.name}, collapse: chevron rotation is monotonic`, monotonic(collapseWatch.angles));
    }
  }

  // Record 2x GIF of expand → collapse
  const { page, trigger } = await openIssueWithRun(open, issue.identifier, { locale });
  const box = await page.locator(RUN_SECTION).first().boundingBox();
  const clip = {
    x: Math.max(0, box.x - 16),
    y: Math.max(0, box.y - 16),
    width: Math.min(820, box.width + 32),
    height: Math.min(420, box.height + 260),
  };
  await record(page, "inline-run-disclosure", clip, async () => {
    await trigger.click();
    await page.waitForTimeout(700);
    await trigger.click();
    await page.waitForTimeout(450);
  });
}
