// Scenario for scripts/motion/capture.mjs: the project check-in card, where
// turning check-ins on reveals the frequency, picking Daily reveals a time, the
// rarer settings open on a second page, and the instructions open on a third.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/checkin-settings.mjs --out ../motion/checkin <project-id>"
//
// The project needs a Lead Agent, and its chat must belong to the signed-in user.
// Covers normal motion, OS `prefers-reduced-motion: reduce`, and the
// Appearance Reduce motion setting.

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

const TRIGGER = '[data-testid="project-wakeup-trigger"]';
const PANEL = '[data-testid="project-wakeup-panel"]';
const HOURS_4 = '[data-testid="project-checkin-interval-14400"]';
const DAILY = '[data-testid="project-checkin-interval-86400"]';
const SETTINGS = `${PANEL} [data-panel-page="settings"]`;
const SWITCH = '[data-testid="project-checkin-popover-switch"]';
const RUN = '[data-testid="project-checkin-run"]';
const ROW = `${PANEL} [data-panel-page="instructions"]`;
const BACK = `${PANEL} button >> nth=0`;

async function openPanel(page) {
  await page.waitForSelector(TRIGGER, { timeout: 60000 });
  await page.waitForTimeout(800);
  // The one-time Projects introduction would cover the card.
  await page.keyboard.press("Escape");
  await page.waitForTimeout(300);
  await page.click(TRIGGER);
  await page.waitForSelector(SETTINGS, { timeout: 15000 });
  await page.waitForTimeout(600);
}

export default async function checkinSettings({ open, api, sample, record, check, checks, args }) {
  const projectId = args[0];
  const { track, monotonic, animated, instant } = checks;
  const reset = () => api("PUT", `/api/projects/${projectId}`, { checkin_enabled: true, checkin_interval_seconds: 14400 });

  for (const pass of PASSES) {
    await reset();
    const page = await open(`/projects/${projectId}`, pass.options);
    await openPanel(page);
    const targets = { panel: PANEL, row: RUN };
    const steps = [
      ["turn off", targets, () => page.click(SWITCH), "row"],
      ["turn on", targets, () => page.click(SWITCH), "row"],
      ["pick Daily", targets, () => page.click(DAILY), "row"],
      ["back to 4 hours", targets, () => page.click(HOURS_4), "row"],
      ["open settings", { panel: PANEL }, () => page.click(SETTINGS)],
      ["open instructions", { panel: PANEL }, () => page.click(ROW)],
      ["back to settings", { panel: PANEL }, () => page.click(BACK)],
      ["back to the card", { panel: PANEL }, () => page.click(BACK)],
    ];
    for (const [label, boxes, action, follower] of steps) {
      const frames = await sample(page, `${pass.name}: ${label}`, boxes, action);
      const height = track(frames, "panel", "h");
      check(`${pass.name}: ${label} resizes the panel in one direction`, monotonic(height));
      check(`${pass.name}: ${label} ${pass.reduced ? "resizes at once" : "eases"}`, pass.reduced ? instant(height) : animated(height));
      if (follower) check(`${pass.name}: ${label} moves the rows below once`, monotonic(track(frames, follower, "y")));
    }
    await page.context().close();
  }

  await reset();
  const page = await open(`/projects/${projectId}`, {});
  await openPanel(page);
  const box = await page.locator(PANEL).boundingBox();
  await record(page, "checkin-settings", { x: box.x - 12, y: box.y - 12, width: box.width + 24, height: box.height + 200 }, async () => {
    await page.click(SWITCH);
    await page.waitForTimeout(900);
    await page.click(SWITCH);
    await page.waitForTimeout(900);
    await page.click(DAILY);
    await page.waitForTimeout(900);
    await page.click(SETTINGS);
    await page.waitForTimeout(900);
    await page.click(ROW);
    await page.waitForTimeout(1100);
    await page.click(BACK);
    await page.waitForTimeout(700);
    await page.click(BACK);
    await page.waitForTimeout(700);
  });
  await page.context().close();
}
