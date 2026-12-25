// Run with capture.mjs scripts/motion/project-header.mjs <project-id> [locale] in a V1 workspace.
// Start in split chat with a lead assigned. Use a long lead name to exercise
// the transition from check-in text to an icon while the lead still fits.
export default async function projectHeader({ open, args, check, record }) {
  const [projectId, locale = "zh-CN"] = args;
  const page = await open(`/projects/${projectId}`, { locale });
  const workbench = page.getByTestId("project-workbench");
  const divider = workbench.locator("[data-slot=resizable-handle]").first();
  const header = workbench.locator("header").first();
  const checkin = header.getByTestId("project-wakeup-trigger");
  await checkin.waitFor();
  await page.evaluate(() => document.fonts.ready);

  // Sweep every CSS pixel independently of the frame rate of the recording.
  const result = await header.evaluate((row) => {
    const switcher = row.querySelector('[data-testid="project-switcher"]');
    const wakeup = row.querySelector('[data-testid="project-wakeup-trigger"]');
    const lead = row.querySelector('[data-testid="project-lead-agent-trigger"]');
    const original = row.style.width;
    let previous;
    try {
      for (let width = 720; width >= 360; width--) {
        row.style.width = width + "px";
        const x = switcher.getBoundingClientRect().left;
        const labels = [wakeup, lead].map((button) =>
          Array.from(button.querySelectorAll("span")).some((span) => span.clientWidth && span.textContent.trim()),
        );
        if (previous) {
          const delta = x - previous.x;
          if (delta > 0 || delta < -5) return { ok: false, detail: `${width}px: switch moved ${delta}px` };
          if (labels.some((shown, i) => shown && !previous.labels[i])) {
            return { ok: false, detail: `${width}px: label reappeared` };
          }
        }
        previous = { x, labels };
      }
      return { ok: true, detail: "361 widths" };
    } finally {
      row.style.width = original;
    }
  });
  check("One-way collapse", result);

  const { x, y, width } = await workbench.boundingBox();
  const resize = async (target, steps) => {
    const handle = await divider.boundingBox();
    await page.mouse.move(handle.x, y + 140);
    await page.mouse.down();
    await page.mouse.move(x + target, y + 140, { steps });
    await page.mouse.up();
  };
  await resize(720, 10);
  await record(page, "split", { x, y, width, height: 160 }, () => resize(360, 120));

  const controls = header.locator('[data-tour-anchor="board"] button, [data-testid="project-wakeup-trigger"], [data-tour-anchor="lead"], button[aria-haspopup="menu"]');
  const boxes = () => controls.evaluateAll((buttons) => buttons.map((button) => button.getBoundingClientRect().toJSON()));
  const before = await boxes();
  await header.locator("input").focus();
  const focused = await boxes();
  const button = await checkin.boundingBox();
  await page.mouse.click(button.x + button.width - 1, button.y + button.height / 2, { delay: 90 });
  const after = await boxes();
  check("Rename preserves click targets", {
    ok: before.length >= 4 && [focused, after].every((rects) => JSON.stringify(rects) === JSON.stringify(before))
      && await checkin.getAttribute("aria-expanded") === "true",
    detail: `${before.length} controls, right edge of check-in`,
  });
}
