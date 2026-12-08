// Scenario for scripts/motion/capture.mjs: Board card drag-and-drop settle
// (`ISSUE_DRAG_OVERLAY_CLASS` + `createIssueDropAnimation`, 170ms UI_EASE_OUT).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/issue-dnd.mjs --out ../motion/issue-dnd"
//
// Drags a seeded Todo card into the In Progress column, verifies the drop
// overlay glides monotonically into the target slot over multiple frames
// without overshoot, and verifies reduced motion skips the glide in 1 frame.

const OVERLAY = '[data-slot="issue-drag-overlay"]';
const BOARD_CARD = "[data-board-card]";

async function openBoard(open, options) {
  const page = await open("/issues", options);
  const display = page.getByRole("button", { name: /^Display$/ }).first();
  await display.waitFor({ timeout: 60000 });
  await page.waitForTimeout(800);
  if ((await page.locator("[data-board-scroller]").count()) === 0) {
    await display.click();
    const boardToggle = page.locator('[data-slot="popover-content"] button[title="Board"]').first();
    await boardToggle.waitFor({ timeout: 10000 });
    await boardToggle.click();
    await page.keyboard.press("Escape");
  }
  await page.waitForSelector("[data-board-scroller]", { timeout: 30000 });
  await page.waitForSelector(BOARD_CARD, { timeout: 30000 });
  await page.waitForTimeout(1000);
  return page;
}

async function ensureTodoIssue(api) {
  const res = await api("GET", "/api/issues?limit=50");
  const issues = Array.isArray(res) ? res : (res?.issues ?? res?.items ?? []);
  const existing = issues.find((issue) => issue.status === "todo");
  if (existing) return existing;
  return api("POST", "/api/issues", { title: "Motion DnD fixture", status: "todo" });
}

async function dragCardToColumn(page, cardLocator, targetColumnLocator) {
  const cardBox = await cardLocator.boundingBox();
  const targetBox = await targetColumnLocator.boundingBox();
  if (!cardBox || !targetBox) throw new Error("board card or target column missing");

  const startX = cardBox.x + cardBox.width / 2;
  const startY = cardBox.y + cardBox.height / 2;
  // Release deliberately offset inside the target column so the drop glide
  // travels visibly into the settled slot.
  const dropX = targetBox.x + targetBox.width * 0.65;
  const dropY = targetBox.y + Math.min(targetBox.height * 0.55, 220);

  await page.mouse.move(startX, startY);
  await page.mouse.down();
  // Cross PointerSensor's 8px activation distance, then move into the target column.
  await page.mouse.move(startX + 12, startY + 6, { steps: 3 });
  await page.mouse.move(dropX, dropY, { steps: 12 });
  await page.waitForSelector(OVERLAY, { timeout: 5000 });
  await page.waitForTimeout(80);
  return { startX, startY, dropX, dropY };
}

export default async function issueDnd({ open, sample, record, check, checks, api, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  const issue = await ensureTodoIssue(api);

  for (const reducedMotion of [false, true]) {
    const pass = reducedMotion ? "reduced motion" : "motion";
    await api("PUT", `/api/issues/${issue.id}`, { status: "todo" });

    const page = await openBoard(open, { reducedMotion, locale });
    const todoCol = page.locator('[data-tab-scroll-root^="board:"][data-tab-scroll-root$=":todo"]').first();
    const inProgressCol = page.locator('[data-tab-scroll-root^="board:"][data-tab-scroll-root$=":in_progress"]').first();
    const card = todoCol.locator(BOARD_CARD).filter({ hasText: issue.identifier }).first();
    await card.waitFor({ timeout: 15000 });

    await dragCardToColumn(page, card, inProgressCol);

    const frames = await sample(
      page,
      `${pass}, board drop settle`,
      { overlay: OVERLAY },
      () => page.mouse.up(),
      { quietMs: 450 },
    );

    const landed = (await inProgressCol.locator(BOARD_CARD).filter({ hasText: issue.identifier }).count()) > 0;
    const overlayDetached = frames.at(-1)?.rects.overlay === null;
    const x = track(frames, "overlay", "x");
    const y = track(frames, "overlay", "y");

    check(`${pass}, drop: card landed in target column`, {
      ok: landed,
      detail: landed ? `${issue.identifier} moved to in_progress` : `${issue.identifier} not found in in_progress`,
    });
    check(`${pass}, drop: drag overlay unmounts after landing`, {
      ok: overlayDetached,
      detail: overlayDetached ? "unmounted" : "still mounted",
    });

    if (reducedMotion) {
      check(`${pass}, drop: skips glide (instant x)`, instant(x));
      check(`${pass}, drop: skips glide (instant y)`, instant(y));
    } else {
      const movedAxis = Math.abs((y.at(-1) ?? 0) - (y[0] ?? 0)) >= Math.abs((x.at(-1) ?? 0) - (x[0] ?? 0)) ? y : x;
      check(`${pass}, drop: overlay glides smoothly over multiple frames`, animated(movedAxis));
      check(`${pass}, drop: overlay x is monotonic (no overshoot)`, monotonic(x));
      check(`${pass}, drop: overlay y is monotonic (no overshoot)`, monotonic(y));
    }
  }

  // Record 2x GIF of the drag lift and drop glide
  await api("PUT", `/api/issues/${issue.id}`, { status: "todo" });
  const page = await openBoard(open, { locale });
  const todoCol = page.locator('[data-tab-scroll-root^="board:"][data-tab-scroll-root$=":todo"]').first();
  const inProgressCol = page.locator('[data-tab-scroll-root^="board:"][data-tab-scroll-root$=":in_progress"]').first();
  const todoBox = await todoCol.boundingBox();
  const inProgressBox = await inProgressCol.boundingBox();
  const clipX = Math.max(0, Math.min(todoBox.x, inProgressBox.x) - 16);
  const clip = {
    x: clipX,
    y: Math.max(0, Math.min(todoBox.y, inProgressBox.y) - 48),
    width: Math.min(1440 - clipX, Math.max(todoBox.x + todoBox.width, inProgressBox.x + inProgressBox.width) - clipX + 140),
    height: 440,
  };
  const card = todoCol.locator(BOARD_CARD).filter({ hasText: issue.identifier }).first();
  await card.waitFor({ timeout: 15000 });
  await record(page, "issue-dnd", clip, async () => {
    await dragCardToColumn(page, card, inProgressCol);
    await page.waitForTimeout(180);
    await page.mouse.up();
    await page.waitForTimeout(450);
  });

  // Restore original status
  await api("PUT", `/api/issues/${issue.id}`, { status: "todo" });
}
