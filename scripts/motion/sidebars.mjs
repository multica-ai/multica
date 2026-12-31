// Run against a signed-in dev workspace with DEV-1 (or pass --issue).
// make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/sidebars.mjs --out ../motion"

const viewport = { width: 1240, height: 780 };
const targets = {
  left: '[data-slot="v1-sidebar-content"], [data-slot="space-panel"] > div',
  right: "[data-right-sidebar-panel] [data-sidebar-scroller]",
  panel: "[data-right-sidebar-panel]",
  body: '[data-mc="issue-detail"][data-view="page"] [data-tab-scroll-root]',
};
const toggle = (page, side) => page.keyboard.press(side === "left" ? "ControlOrMeta+b" : "ControlOrMeta+/");

export default async function ({ args, open, sample, checks, check, record }) {
  const issue = args.includes("--issue") ? args[args.indexOf("--issue") + 1] : "DEV-1";
  for (const reducedMotion of [false, true]) {
    const page = await open(`/issues/${issue}`, { viewport, reducedMotion });
    await page.waitForSelector(targets.right);
    await page.waitForSelector(targets.left);
    await page.waitForTimeout(1000); // initial layout, fonts and issue data

    // Observe delivered sizes like the editor and virtualized timeline. A
    // getBoundingClientRect in rAF can force an intermediate flex calculation
    // before the resizable group restores its pixel width for the same paint.
    await page.evaluate((selector) => {
      window.sidebarWidths = [];
      new ResizeObserver(([entry]) => window.sidebarWidths.push(entry.contentRect.width))
        .observe(document.querySelector(selector));
    }, targets.body);

    const initial = await page.locator(targets.panel).boundingBox();
    for (const side of ["left", "right"]) {
      for (const action of ["close", "open"]) {
        const label = `${side} ${action}${reducedMotion ? " (reduced)" : ""}`;
        const frames = await sample(page, label, targets, async () => {
          await page.evaluate(() => { window.sidebarWidths = []; });
          await toggle(page, side);
        });
        const x = checks.track(frames, side, "x");
        check(`${label}: slide`, reducedMotion ? checks.instant(x) : checks.animated(x));
        check(`${label}: no bounce`, checks.monotonic(x));
        const widths = await page.evaluate(() => window.sidebarWidths);
        const before = frames[0].rects.body.w;
        const after = frames.at(-1).rects.body.w;
        check(`${label}: one resize`, {
          ok: widths.length === 1 && (action === "close" ? after > before : after < before),
          detail: `${before} → ${after}, ${widths.length} resize notifications`,
        });
        const width = frames.at(-1).rects.panel.w;
        const expected = side === "right" && action === "close" ? 0 : initial.width;
        check(`${label}: panel width`, { ok: Math.abs(width - expected) < 1, detail: `${width}px, expected ${expected}px` });
      }
    }
    if (!reducedMotion) {
      await record(page, "web", { x: 0, y: 0, width: viewport.width, height: 265 }, async () => {
        for (const side of ["left", "right", "left", "right"]) {
          await toggle(page, side);
          await page.waitForTimeout(520);
        }
      }, { tailMs: 150, fps: 24 });
    }
    await page.close();
  }
}
