import type { VirtuosoHandle } from "react-virtuoso";

/** About two seconds of frames: content above the list settles well within it. */
const REVEAL_LIST_MAX_FRAMES = 120;

/**
 * Frames each list has left. The budget belongs to the list, not to one call:
 * every commit that re-runs the caller's effect (a realtime comment, a
 * timeline refresh) restarts the reveal, and must not restart its limit.
 */
const revealFramesLeft = new WeakMap<HTMLElement, number>();

const USER_SCROLL_EVENTS = ["wheel", "touchstart", "pointerdown"] as const;
const SCROLL_KEYS = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "]);
const MODIFIER_KEYS = new Set(["Meta", "Control", "Alt", "Shift"]);

/** Attach user-takeover listeners so programmatic scrolling yields to the reader. */
export function listenForUserScroll(container: HTMLElement, onUserInput: () => void): () => void {
  const doc = container.ownerDocument;
  const onKeyDown = (event: KeyboardEvent) => {
    if (MODIFIER_KEYS.has(event.key)) return;
    if (SCROLL_KEYS.has(event.key) || (event.target instanceof Node && container.contains(event.target))) {
      onUserInput();
    }
  };
  for (const type of USER_SCROLL_EVENTS) container.addEventListener?.(type, onUserInput, { passive: true });
  doc?.addEventListener?.("keydown", onKeyDown, { capture: true, passive: true });
  return () => {
    for (const type of USER_SCROLL_EVENTS) container.removeEventListener?.(type, onUserInput);
    doc?.removeEventListener?.("keydown", onKeyDown, true);
  };
}

/**
 * Hold the virtualized timeline's top at the top of the viewport until the
 * caller sees the list report a measured height and cancels.
 *
 * A long description can put the whole list below the viewport, where
 * Virtuoso renders nothing and never measures, and a landing waits on that
 * measurement. One write is not enough: content above the list can still
 * change height right after it (an editor filling in, a page mounting twice
 * while its address is canonicalized), which leaves the list out of range
 * again and the reader parked in the description.
 */
export function revealTimelineList(
  container: HTMLElement,
  list: HTMLElement,
  onUserCancel?: () => void,
) {
  let rafId = 0;
  let cancelled = false;
  const stop = () => {
    if (cancelled) return;
    cancelled = true;
    cancelAnimationFrame(rafId);
    detachListeners();
  };
  const detachListeners = listenForUserScroll(container, () => {
    stop();
    onUserCancel?.();
  });
  const reveal = () => {
    if (cancelled) return;
    const left = revealFramesLeft.get(list) ?? REVEAL_LIST_MAX_FRAMES;
    if (left <= 0) {
      stop();
      return;
    }
    revealFramesLeft.set(list, left - 1);
    container.scrollTop += list.getBoundingClientRect().top - container.getBoundingClientRect().top;
    rafId = requestAnimationFrame(reveal);
  };
  reveal();
  return stop;
}

/** Reveal a nested anchor before aligning it against measured reply content. */
export function scrollToTimelineComment({
  container, virtualizer, index, commentId, selector, align = "center", offset, settleMs = 0, settleRoot = false, onMounted, onComplete, onUserCancel,
}: {
  container: HTMLElement;
  virtualizer: VirtuosoHandle | null;
  index: number;
  commentId: string;
  /** Optional anchor selector inside `container` (defaults to `#comment-${commentId}`). */
  selector?: string;
  /** Vertical placement when `offset` is omitted: center fitting targets or pin below sticky headers. */
  align?: "center" | "start";
  /** Target top relative to the viewport; omitted to use `align`. */
  offset?: number;
  /** Wait for a measured quiet interval and visible image layout on root deep links. */
  settleRoot?: boolean;
  /** Minimum time the target must hold its position before the landing ends. */
  settleMs?: number;
  onMounted?: () => void;
  onComplete?: () => void;
  /** Called if the user scrolls or interacts before the landing settles. */
  onUserCancel?: () => void;
}) {
  let rafId = 0;
  let mountFrames = 0;
  let frames = 0;
  let settledFrames = 0;
  let stableSince = 0;
  let last = -1;
  let quietSince: number | null = null;
  const rootDeadline = performance.now() + 2500;
  let cancelled = false;
  let mounted = false;
  const stop = () => {
    if (cancelled) return;
    cancelled = true;
    cancelAnimationFrame(rafId);
    detachListeners();
  };
  const finish = () => {
    if (cancelled) return;
    stop();
    onComplete?.();
  };
  const detachListeners = listenForUserScroll(container, () => {
    if (cancelled) return;
    stop();
    onUserCancel?.();
    onComplete?.();
  });
  const alignTarget = (el: HTMLElement, reveal = false) => {
    const c = container.getBoundingClientRect();
    const e = el.getBoundingClientRect();
    const thread = el.closest<HTMLElement>("[data-item-index]") ?? el.parentElement?.closest<HTMLElement>('[id^="comment-"]');
    const stickyBar = thread?.querySelector<HTMLElement>("[data-thread-sticky-bar]");
    const stickyHeader = el
      .closest<HTMLElement>("[data-comment-block]")
      ?.querySelector<HTMLElement>("[data-comment-sticky-header]");
    const stickyBarHeight = stickyBar && !el.contains(stickyBar)
      ? stickyBar.offsetHeight || stickyBar.getBoundingClientRect().height
      : 0;
    const stickyHeaderHeight = stickyHeader && !el.contains(stickyHeader)
      ? stickyHeader.offsetHeight || stickyHeader.getBoundingClientRect().height
      : 0;
    const headerHeight = Math.max(stickyBarHeight, stickyHeaderHeight);
    // Keep a tall comment's beginning visible below its enclosing sticky bar.
    // Centering its full height would put its header above the viewport.
    const topOffset = 16 + headerHeight;
    const centeredOffset = Math.max(topOffset, (container.clientHeight - e.height) / 2);
    const viewportOffset = reveal || offset === undefined
      ? (align === "start" ? topOffset : centeredOffset)
      : offset;
    const target = Math.max(0, container.scrollTop + e.top - c.top - viewportOffset);
    const row = virtualizer ? el.closest<HTMLElement>("[data-item-index]") : null;
    if (row) {
      // Redirect the list's pending size corrections to the nested target.
      virtualizer?.scrollToIndex({
        index, align: "start", offset: e.top - row.getBoundingClientRect().top - viewportOffset,
      });
    }
    // Native scrollIntoView also scrolls ancestors and can move the desktop
    // shell offscreen (#3929). Only the timeline owns this scroll.
    const clampedTarget = settleRoot ? Math.min(target, Math.max(0, container.scrollHeight - container.clientHeight)) : target;
    container.scrollTop = clampedTarget;
    return clampedTarget;
  };
  const findComment = () => container.querySelector<HTMLElement>(`[id="comment-${commentId}"]`);
  const findAnchor = () => (selector ? container.querySelector<HTMLElement>(selector) : findComment());
  // The first range request is visible on a slow deep link. Ask for the
  // final alignment immediately, then refine it against the measured reply.
  // A restored reading offset is relative to the top of its row.
  const rowAlign = offset === undefined ? align : "start";
  const land = () => {
    if (cancelled) return;
    const el = findAnchor();
    if (!el || el.dataset.virtualThreadMounted === "false") {
      // A long thread keeps offscreen replies as empty placeholders, so a
      // `selector` target inside one exists only once its comment is near the
      // viewport (MUL-12051).
      const comment = el ?? findComment();
      if (comment) alignTarget(comment, true);
      if (settleRoot ? performance.now() < rootDeadline : ++mountFrames < 60) rafId = requestAnimationFrame(land);
      else finish();
      return;
    }
    if (!mounted) { mounted = true; onMounted?.(); }
    const align = () => {
      if (cancelled) return;
      // Look the anchor up again every frame. A commit between frames can
      // unmount or replace it (Virtuoso re-ranging rows while a realtime update
      // lands); a detached node measures as zero, which would scroll the
      // timeline to the top and pass for a settled landing (MUL-9068).
      const current = findAnchor();
      if (!current || current.dataset.virtualThreadMounted === "false") {
        quietSince = null;
        if (settleRoot ? performance.now() >= rootDeadline : ++frames >= 30) { finish(); return; }
        if (!current && !findComment()) virtualizer?.scrollIntoView({ index, align: rowAlign, done: queueLanding });
        queueLanding();
        return;
      }
      const target = alignTarget(current);
      if (settleRoot) {
        const now = performance.now();
        const viewport = container.getBoundingClientRect();
        const hasPendingImage = Array.from(current.querySelectorAll("img")).some((img) => {
          if (img.complete) return false;
          if (img.loading !== "lazy") return true;
          const rect = img.getBoundingClientRect();
          return rect.bottom > viewport.top && rect.top < viewport.bottom;
        });
        const aligned = Math.abs(container.scrollTop - target) <= 1;
        if (aligned && Math.abs(target - last) <= 1 && !hasPendingImage) quietSince ??= now;
        else quietSince = null;
        if (now >= rootDeadline || (quietSince !== null && now - quietSince >= 160)) { finish(); return; }
      } else {
        if (Math.abs(target - last) <= 1) {
          settledFrames++;
        } else {
          settledFrames = 0;
          stableSince = performance.now();
        }
        if (++frames >= 30 || (settledFrames >= 3 && performance.now() - stableSince >= settleMs)) { finish(); return; }
      }
      last = target;
      rafId = requestAnimationFrame(align);
    };
    // Already in the landing frame. Align before making the row visible,
    // then keep the same bounded loop for late measurements and images.
    align();
  };
  const queueLanding = () => {
    if (cancelled) return;
    cancelAnimationFrame(rafId);
    rafId = requestAnimationFrame(land);
  };
  // A newly mounted virtualizer still has no spacers during the commit.
  // Request the range in the first landing frame, once it has a viewport.
  rafId = requestAnimationFrame(() => {
    if (cancelled) return;
    if (!selector || !(findAnchor() ?? findComment())) {
      virtualizer?.scrollIntoView({ index, align: rowAlign, done: queueLanding });
    }
    // An already visible range can call done synchronously. Keep one loop.
    cancelAnimationFrame(rafId);
    land();
  });
  return stop;
}
