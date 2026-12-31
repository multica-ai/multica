// Scenario for scripts/motion/capture.mjs: Settings sub-page switch transition
// and Runtimes Connect Remote Dialog (`AnimatedHeight` + `Collapsible`
// troubleshooting disclosure).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/settings-subpage.mjs --out ../motion/settings-subpage"
//
// Works against any default `make up` workspace without extra fixtures.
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

const DIALOG = '[role="dialog"]';
const TROUBLE_TRIGGER = `${DIALOG} [data-slot="collapsible-trigger"]`;
const TROUBLE_PANEL = `${DIALOG} [data-slot="collapsible-content"]`;

async function openConnectDialog(open, options) {
  const page = await open("/runtimes", options);
  const viewCommands = page.getByRole("button", { name: /View commands/i }).first();
  const addTrigger = page.getByRole("button", { name: /^Add\b/i }).first();
  await page.waitForTimeout(1000);
  if (await viewCommands.isVisible().catch(() => false)) {
    await viewCommands.click();
  } else {
    await addTrigger.waitFor({ timeout: 30000 });
    await addTrigger.click();
    await page.getByRole("menuitem", { name: /Other machine/i }).click();
  }
  await page.waitForSelector(TROUBLE_TRIGGER, { timeout: 15000 });
  await page.waitForTimeout(500);
  return page;
}

export default async function settingsSubpage({ open, sample, record, check, checks, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  for (const pass of PASSES) {
    // 1. Settings sub-page switch (content fade+rise under motion, instant under reduced motion)
    const settingsPage = await open("/settings?tab=profile", { ...pass.options, locale });
    await settingsPage.waitForSelector('[data-tab-scroll-root="settings:profile:"]', { timeout: 60000 });
    await settingsPage.waitForTimeout(800);

    await settingsPage.evaluate(() => {
      const state = { opacities: [], stopped: false };
      window.__settingsSwitch = state;
      const frame = () => {
        if (state.stopped) return;
        const pane = document.querySelector('[data-tab-scroll-root^="settings:appearance"] > div');
        if (pane) {
          state.opacities.push(Math.round(Number(getComputedStyle(pane).opacity) * 1000) / 10);
        }
        requestAnimationFrame(frame);
      };
      requestAnimationFrame(frame);
    });
    await settingsPage.click('nav a[href*="tab=appearance"]');
    await settingsPage.waitForSelector('[data-tab-scroll-root^="settings:appearance"]', { timeout: 15000 });
    await settingsPage.waitForTimeout(350);
    const opacities = await settingsPage.evaluate(() => {
      window.__settingsSwitch.stopped = true;
      return window.__settingsSwitch.opacities;
    });

    if (pass.reduced) {
      check(`${pass.name}, settings switch: content appears without fade`, instant(opacities));
    } else {
      check(`${pass.name}, settings switch: content fades in smoothly`, animated(opacities));
      check(`${pass.name}, settings switch: opacity increases monotonically`, monotonic(opacities));
    }

    // 2. ConnectRemoteDialog Troubleshooting Collapsible + AnimatedHeight dialog morph
    const dialogPage = await openConnectDialog(open, { ...pass.options, locale });
    const trigger = dialogPage.locator(TROUBLE_TRIGGER).first();

    const expandFrames = await sample(
      dialogPage,
      `${pass.name}, expand connect dialog troubleshooting`,
      { dialog: DIALOG, panel: TROUBLE_PANEL },
      () => trigger.click(),
      { quietMs: 500 },
    );
    const dialogHeightOpen = track(expandFrames, "dialog", "h");
    check(`${pass.name}, troubleshooting open: dialog grows monotonically`, monotonic(dialogHeightOpen));
    if (pass.reduced) {
      check(`${pass.name}, troubleshooting open: dialog height snaps instantly`, instant(dialogHeightOpen));
    } else {
      check(`${pass.name}, troubleshooting open: dialog height eases smoothly`, animated(dialogHeightOpen));
    }

    const collapseFrames = await sample(
      dialogPage,
      `${pass.name}, collapse connect dialog troubleshooting`,
      { dialog: DIALOG, panel: TROUBLE_PANEL },
      () => trigger.click(),
      { quietMs: 500 },
    );
    const dialogHeightClose = track(collapseFrames, "dialog", "h");
    check(`${pass.name}, troubleshooting close: dialog shrinks monotonically`, monotonic(dialogHeightClose));
    if (pass.reduced) {
      check(`${pass.name}, troubleshooting close: dialog height snaps instantly`, instant(dialogHeightClose));
    } else {
      check(`${pass.name}, troubleshooting close: dialog height eases smoothly`, animated(dialogHeightClose));
    }
  }

  // Record 2x GIF of ConnectRemoteDialog Troubleshooting Collapsible + AnimatedHeight
  const dialogPage = await openConnectDialog(open, { locale });
  const box = await dialogPage.locator(DIALOG).boundingBox();
  const viewport = dialogPage.viewportSize();
  const clip = {
    x: Math.max(0, box.x - 24),
    y: Math.max(0, Math.min(box.y - 40, (viewport?.height ?? 800) - 680)),
    width: Math.min((viewport?.width ?? 1280) - Math.max(0, box.x - 24), box.width + 48),
    height: Math.min((viewport?.height ?? 800) - 16, 680),
  };
  await record(dialogPage, "connect-dialog-troubleshooting", clip, async () => {
    const trigger = dialogPage.locator(TROUBLE_TRIGGER).first();
    await trigger.click();
    await dialogPage.waitForTimeout(700);
    await trigger.click();
    await dialogPage.waitForTimeout(550);
  });
}
