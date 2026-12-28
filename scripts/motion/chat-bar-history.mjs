// Scenario for scripts/motion/capture.mjs: the bottom bar's chat history
// closing, after a pick and on Escape.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/dev-fixtures.mjs chat"   (three times: three chats)
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/chat-bar-history.mjs --out ../motion/chat-bar-history"
//
// Verifies that, while the popover closes:
//   - its rows stay, so its layout height doesn't change before it unmounts;
//   - it fades out over several frames, in one direction (`animated`, `monotonic`);
//   - under reduced motion it goes in a single frame (`instant`).
// Records chat-bar-history-pick.gif (a pick opens the chat window) and
// chat-bar-history-escape.gif.

const POPOVER = '[data-slot="popover-content"][aria-label="Chat history"]';
const ROW = `${POPOVER} button[data-chat-anchor-trigger]`;
const VIEWPORT = { width: 1440, height: 900 };
// The bar's right end, with room for the popover above it.
const CLIP = { x: VIEWPORT.width - 460, y: VIEWPORT.height - 560, width: 460, height: 560 };

/** Opacity, layout height (unaffected by transforms) and row count, every frame. */
function watchPopover(page) {
  return page.evaluate(
    ([popover, row]) => {
      const state = { frames: [], stopped: false };
      window.__historyPopover = state;
      const frame = () => {
        if (state.stopped) return;
        const el = document.querySelector(popover);
        state.frames.push(
          el
            ? {
                opacity: Math.round(Number(getComputedStyle(el).opacity) * 1000) / 10,
                height: el.offsetHeight,
                rows: document.querySelectorAll(row).length,
              }
            : null,
        );
        requestAnimationFrame(frame);
      };
      requestAnimationFrame(frame);
    },
    [POPOVER, ROW],
  );
}

const stopWatching = (page) =>
  page.evaluate(() => {
    window.__historyPopover.stopped = true;
    return window.__historyPopover.frames;
  });

async function openBar(open, options) {
  const page = await open("/issues", { viewport: VIEWPORT, ...options });
  const trigger = page.getByRole("button", { name: "Chat history" });
  await trigger.waitFor({ timeout: 60000 });
  await page.waitForTimeout(1200);
  return { page, trigger };
}

async function openHistory(page, trigger) {
  await trigger.click();
  await page.waitForSelector(ROW, { state: "visible", timeout: 10000 });
  await page.waitForTimeout(400);
}

export default async function chatBarHistory({ open, sample, record, check, checks }) {
  const { monotonic, animated, instant } = checks;

  for (const reducedMotion of [false, true]) {
    const pass = reducedMotion ? "reduced motion" : "motion";
    const closes = [
      // A pick: the popover closes as the chat window opens on that chat.
      ["pick", (page) => page.locator(ROW).nth(1).click()],
      ["Escape", (page) => page.keyboard.press("Escape")],
    ];
    for (const [how, close] of closes) {
      const { page, trigger } = await openBar(open, { reducedMotion });
      await openHistory(page, trigger);
      const openRows = await page.locator(ROW).count();
      const openHeight = await page.locator(POPOVER).evaluate((el) => el.offsetHeight);

      await watchPopover(page);
      const frames = await sample(
        page,
        `${pass}, history closes on ${how}`,
        { popover: POPOVER, firstRow: ROW },
        () => close(page),
        { quietMs: 400 },
      );
      const watched = (await stopWatching(page)).filter(Boolean);
      const detached = (await page.locator(POPOVER).count()) === 0;

      check(`${pass}, ${how}: the popover unmounts`, {
        ok: detached && frames.at(-1)?.rects.popover === null,
        detail: detached ? "detached" : "still mounted",
      });
      const rowCounts = watched.map((f) => f.rows);
      check(`${pass}, ${how}: rows stay until it has closed`, {
        ok: openRows > 1 && rowCounts.every((n) => n === openRows),
        detail: `${openRows} rows open; while closing: ${[...new Set(rowCounts)].join(", ") || "none"}`,
      });
      const heights = watched.map((f) => f.height);
      check(`${pass}, ${how}: height holds while it fades`, {
        ok: heights.every((h) => h === openHeight),
        detail: `${openHeight}px open; while closing: ${[...new Set(heights)].join(", ") || "none"}`,
      });
      const opacity = watched.map((f) => f.opacity);
      if (reducedMotion) {
        check(`${pass}, ${how}: exit lands instantly`, instant(opacity));
      } else {
        check(`${pass}, ${how}: fades out over several frames`, animated(opacity));
        check(`${pass}, ${how}: fade is monotonic`, monotonic(opacity));
      }

      if (!reducedMotion) {
        const shot = await openBar(open, { reducedMotion });
        await openHistory(shot.page, shot.trigger);
        await record(shot.page, `chat-bar-history-${how === "pick" ? "pick" : "escape"}`, CLIP, async () => {
          await close(shot.page);
          await shot.page.waitForTimeout(600);
        });
      }
    }
  }
}
