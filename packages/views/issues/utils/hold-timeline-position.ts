/**
 * How long a landing is held: the overscan is back within a second, and rows it
 * mounted can still grow for a moment after that (images, link chips).
 */
export const LANDING_POSITION_HOLD_MS = 2000;

const ANCHORS = '[id^="comment-"], [data-item-index]';

/**
 * Keep what the reader sees in place while the timeline mounts rows above it.
 *
 * Once a deep link has landed, the overscan grows back and mounts the rows
 * above the target. Virtuoso had only estimated their heights, and the real
 * ones can differ by thousands of pixels (a thread full of screenshots). It
 * corrects for that only while the reader scrolls up, and opts its rows out of
 * native scroll anchoring, so with nobody scrolling the target was pushed off
 * screen a moment after it was shown (MUL-11965).
 *
 * Anchor the actual landing until the reader scrolls, then follow the first
 * comment in view. A press or a key may start a jump elsewhere, so it ends
 * the hold.
 *
 * The correction runs twice per frame, on either side of Virtuoso's own
 * ResizeObserver:
 *
 * - In the animation frame, after the scroll events and before Virtuoso
 *   measures. It then reads the new `scrollTop` together with the new heights.
 *   Told of either one alone, it renders the wrong range and unmounts the rows
 *   the reader is looking at.
 * - In a ResizeObserver created after Virtuoso's, for rows that grow once
 *   mounted, and to undo a correction Virtuoso made as well.
 */
export function holdTimelinePosition(container: HTMLElement, timeline: HTMLElement, commentId?: string): () => void {
  const list = timeline.querySelector<HTMLElement>('[data-testid="virtuoso-item-list"]');
  const box = list?.closest<HTMLElement>("[data-virtuoso-scroller]");
  if (!list || !box || typeof ResizeObserver !== "function") return () => {};

  let anchor: { el: HTMLElement; top: number; scrollTop: number } | null = null;
  const topOf = (el: HTMLElement) => el.getBoundingClientRect().top - container.getBoundingClientRect().top;
  // A short reply lands in the middle of the viewport. The first visible
  // reply can grow (e.g. an image loads) without moving its own top at all.
  let landed = commentId ? list.querySelector<HTMLElement>(`[id="comment-${commentId}"]`) : null;
  const remember = () => {
    if (landed?.isConnected) {
      anchor = { el: landed, top: topOf(landed), scrollTop: container.scrollTop };
      return;
    }
    anchor = null;
    // With the list's start in view the reader is at the description, and
    // nothing can mount above them. The description growing must not scroll.
    if (topOf(list) >= 0) return;
    for (const el of list.querySelectorAll<HTMLElement>(ANCHORS)) {
      const top = topOf(el);
      // The first one that starts in view; else the last one that covers it.
      if (top < container.clientHeight) anchor = { el, top, scrollTop: container.scrollTop };
      if (top >= 0) break;
    }
  };
  // Move the reference by the scroll alone. Measuring it here would also take
  // in rows that mounted since the last frame, and keep the shift they caused.
  const onScroll = () => {
    if (!anchor) return;
    // restore() already recorded its own write before the scroll event.
    if (container.scrollTop !== anchor.scrollTop) landed = null;
    anchor.top -= container.scrollTop - anchor.scrollTop;
    anchor.scrollTop = container.scrollTop;
  };
  const restore = () => {
    if (!anchor?.el.isConnected) return;
    const moved = topOf(anchor.el) - anchor.top;
    if (Math.abs(moved) < 1) return;
    const target = container.scrollTop + moved;
    container.scrollTop = target;
    if (target - container.scrollTop >= 1) {
      // Clamped at the end of the page: Virtuoso's box keeps the estimated total
      // until it has measured the rows. Give it the height it is about to get.
      box.style.minHeight = `${box.offsetHeight + moved}px`;
      container.scrollTop = target;
    }
    anchor.scrollTop = container.scrollTop;
  };

  let frame = 0;
  const tick = () => {
    restore();
    // In place again: follow the reader to whatever is in view now.
    remember();
    if (box.style.minHeight && parseFloat(box.style.height) >= parseFloat(box.style.minHeight) - 1) {
      box.style.minHeight = "";
    }
    frame = requestAnimationFrame(tick);
  };
  const resizes = new ResizeObserver(restore);
  const doc = container.ownerDocument;
  const stop = () => {
    window.clearTimeout(timer);
    cancelAnimationFrame(frame);
    resizes.disconnect();
    box.style.minHeight = "";
    container.removeEventListener("scroll", onScroll);
    doc.removeEventListener("pointerdown", stop, true);
    doc.removeEventListener("keydown", stop, true);
  };
  const timer = window.setTimeout(stop, LANDING_POSITION_HOLD_MS);
  remember();
  frame = requestAnimationFrame(tick);
  resizes.observe(list);
  container.addEventListener("scroll", onScroll, { passive: true });
  doc.addEventListener("pointerdown", stop, true);
  doc.addEventListener("keydown", stop, true);
  return stop;
}
