// Scenario for scripts/motion/capture.mjs: Base UI interruptible overlay
// transitions (Display Popover enter, rapid mid-enter Escape interrupt, and
// immediate re-open).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/overlay-interrupt.mjs --out ../motion/overlay-interrupt"
//
// Verifies that:
//   - Enter eases opacity smoothly over multiple frames (`animated`, `monotonic`);
//   - Interrupting mid-enter (~50ms) reverses cleanly without getting stuck open;
//   - Immediate re-open reaches full opacity again;
//   - Under system reduced motion, enter and exit land in a single frame (`instant`).

const POPOVER = '[data-slot="popover-content"]';

function watchOpacity(page, selector) {
  return page.evaluate((sel) => {
    const state = { values: [], stopped: false };
    window.__overlayOpacity = state;
    const frame = () => {
      if (state.stopped) return;
      const el = document.querySelector(sel);
      state.values.push(el ? Math.round(Number(getComputedStyle(el).opacity) * 1000) / 10 : 0);
      requestAnimationFrame(frame);
    };
    requestAnimationFrame(frame);
  }, selector);
}

const stopOpacity = (page) =>
  page.evaluate(() => {
    window.__overlayOpacity.stopped = true;
    return window.__overlayOpacity.values;
  });

async function openIssues(open, options) {
  const page = await open("/issues", options);
  const trigger = page.getByRole("button", { name: /^Display$/ }).first();
  await trigger.waitFor({ timeout: 60000 });
  await page.waitForTimeout(1200);
  return { page, trigger };
}

export default async function overlayInterrupt({ open, sample, record, check, checks, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  for (const reducedMotion of [false, true]) {
    const pass = reducedMotion ? "reduced motion" : "motion";
    const { page, trigger } = await openIssues(open, { reducedMotion, locale });

    // 1. Clean enter
    await watchOpacity(page, POPOVER);
    const enterFrames = await sample(
      page,
      `${pass}, popover enter`,
      { popover: POPOVER },
      () => trigger.click(),
      { quietMs: 350 },
    );
    const enterOpacity = await stopOpacity(page);
    const enterY = track(enterFrames, "popover", "y");

    check(`${pass}, enter: popover mounted and opaque`, {
      ok: enterOpacity.at(-1) >= 99 && enterY.length > 0,
      detail: `final opacity ${enterOpacity.at(-1) ?? 0}%`,
    });
    if (reducedMotion) {
      check(`${pass}, enter: opacity lands instantly`, instant(enterOpacity));
      check(`${pass}, enter: position lands instantly`, instant(enterY));
    } else {
      check(`${pass}, enter: opacity fades in smoothly`, animated(enterOpacity));
      check(`${pass}, enter: opacity is monotonic`, monotonic(enterOpacity));
      check(`${pass}, enter: position is monotonic`, monotonic(enterY));
    }

    // Close cleanly before interrupt check
    await page.keyboard.press("Escape");
    await page.waitForSelector(POPOVER, { state: "detached", timeout: 5000 });
    await page.waitForTimeout(200);

    // 2. Rapid mid-enter interrupt (press Escape 50ms after opening)
    await watchOpacity(page, POPOVER);
    const interruptFrames = await sample(
      page,
      `${pass}, popover mid-enter interrupt`,
      { popover: POPOVER },
      async () => {
        await trigger.click();
        await page.waitForTimeout(50);
        await page.keyboard.press("Escape");
      },
      { quietMs: 400 },
    );
    const interruptOpacity = await stopOpacity(page);
    const detachedAfterInterrupt = (await page.locator(POPOVER).count()) === 0;
    const peakIndex = interruptOpacity.reduce(
      (best, value, idx, arr) => (value > arr[best] ? idx : best),
      0,
    );
    const exitSegment = interruptOpacity.slice(peakIndex);

    check(`${pass}, mid-enter interrupt: unmounts cleanly`, {
      ok: detachedAfterInterrupt && interruptFrames.at(-1)?.rects.popover === null,
      detail: detachedAfterInterrupt ? "detached" : "still mounted",
    });
    if (reducedMotion) {
      check(`${pass}, mid-enter interrupt: exit lands instantly`, instant(exitSegment));
    } else {
      check(`${pass}, mid-enter interrupt: exit opacity reverses monotonically to 0`, monotonic(exitSegment));
    }

    // 3. Immediate re-open after interrupt
    await trigger.click();
    await page.waitForSelector(POPOVER, { state: "visible", timeout: 5000 });
    await page.waitForTimeout(250);
    const reopenedOpacity = await page.evaluate((sel) => {
      const el = document.querySelector(sel);
      return el ? Math.round(Number(getComputedStyle(el).opacity) * 100) : 0;
    }, POPOVER);
    check(`${pass}, immediate re-open: popover recovers to full opacity`, {
      ok: reopenedOpacity >= 99,
      detail: `opacity ${reopenedOpacity}%`,
    });
  }

  // Record 2x GIF of enter → close → rapid mid-enter interrupt → re-open
  const { page, trigger } = await openIssues(open, { locale });
  const triggerBox = await trigger.boundingBox();
  const clip = {
    x: Math.max(0, triggerBox.x - 360),
    y: Math.max(0, triggerBox.y - 16),
    width: 460,
    height: 460,
  };
  await record(page, "overlay-interrupt", clip, async () => {
    await trigger.click();
    await page.waitForTimeout(450);
    await page.keyboard.press("Escape");
    await page.waitForTimeout(300);
    await trigger.click();
    await page.waitForTimeout(55);
    await page.keyboard.press("Escape");
    await page.waitForTimeout(350);
    await trigger.click();
    await page.waitForTimeout(450);
  });
}
