import type { VirtuosoHandle } from "react-virtuoso";

/** Breathing room kept inside the scroll container's top/bottom edges. */
export const POSTED_REVEAL_EDGE_GAP = 16;

/**
 * Resting height below a newly posted reply to its enclosing thread card's
 * bottom (`ReplyInput` single-line resting row ~44px + card border 1px + row
 * wrapper `pb-3` 12px). Caps bottom alignment while `ReplyInput`'s expanded
 * toolbar is still collapsing on the post-send blur frame so the scroll never
 * overshoots and clamps back.
 */
export const REPLY_RESTING_BOTTOM_CLEARANCE = 57;

/** Maximum animation frames to wait for an off-screen virtualized row to mount. */
const MAX_MOUNT_FRAMES = 45;

/**
 * Maximum animation frames to keep finishing a clamped scroll while Virtuoso
 * commits the newly measured row height into its outer viewport wrapper.
 */
const MAX_CLAMP_SETTLE_FRAMES = 8;

const USER_SCROLL_EVENTS = ["wheel", "touchstart", "pointerdown"] as const;
const SCROLL_KEYS = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "]);
const MODIFIER_KEYS = new Set(["Meta", "Control", "Alt", "Shift"]);

export interface RevealBounds {
  top: number;
  bottom: number;
}

/**
 * Compute the smallest `scrollTop` delta that brings `[target.top, target.bottom]`
 * inside the scroll container's unobstructed viewport `[safeTop, safeBottom]`.
 *
 * Returns `0` when the target is already completely visible — sending a reply
 * in a visible thread or a comment on a short page never moves the viewport.
 */
export function computeMinimalRevealDelta(
  containerRect: Pick<DOMRect, "top" | "bottom">,
  target: RevealBounds,
  stickyComposerRect: Pick<DOMRect, "top"> | null,
): number {
  const height = containerRect.bottom - containerRect.top;
  if (height <= 0) return 0;

  const safeTop = containerRect.top + POSTED_REVEAL_EDGE_GAP;
  const rawSafeBottom = stickyComposerRect
    ? Math.min(containerRect.bottom, stickyComposerRect.top - POSTED_REVEAL_EDGE_GAP)
    : containerRect.bottom - POSTED_REVEAL_EDGE_GAP;
  const safeBottom = Math.max(safeTop, rawSafeBottom);

  if (target.top >= safeTop && target.bottom <= safeBottom) {
    return 0;
  }

  if (target.bottom > safeBottom) {
    const overflowBottom = target.bottom - safeBottom;
    // Never push a tall newly posted comment's header above safeTop.
    if (target.top >= safeTop) {
      return Math.min(overflowBottom, target.top - safeTop);
    }
    return overflowBottom;
  }

  if (target.top < safeTop) {
    return target.top - safeTop;
  }

  return 0;
}

function listenForUserScroll(container: HTMLElement, onUserInput: () => void): () => void {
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

export interface RevealPostedCommentOptions {
  container: HTMLElement;
  virtualizer: VirtuosoHandle | null;
  index: number;
  kind: "comment" | "reply";
  findTarget: () => HTMLElement | null;
  findRootCard: () => HTMLElement | null;
  getStickyComposer: () => HTMLElement | null;
  onComplete?: () => void;
}

/**
 * Reveal a freshly posted comment or reply with minimal viewport disruption:
 *
 * - If the target is already mounted and completely within the unobstructed
 *   viewport, does nothing (`0px` scroll).
 * - If it overflows the bottom (or lies above the viewport), applies a single
 *   measured `scrollTop` delta and uses a one-shot same-frame `ResizeObserver`
 *   (ordered after Virtuoso's `skipAnimationFrameInResizeObserver`) to finish
 *   any write that clamped before Virtuoso updated its wrapper height.
 * - Only when the target row is unmounted (off-screen in Virtuoso) does it ask
 *   Virtuoso once to materialize the row, then finishes with the same measured
 *   alignment.
 * - Immediately yields to any user scroll/input.
 */
export function revealPostedComment({
  container,
  virtualizer,
  index,
  kind,
  findTarget,
  findRootCard,
  getStickyComposer,
  onComplete,
}: RevealPostedCommentOptions): () => void {
  let cancelled = false;
  let rafId = 0;
  let settleRafId = 0;
  let mountFrames = 0;
  let observer: ResizeObserver | null = null;

  const cleanup = () => {
    if (cancelled) return;
    cancelled = true;
    if (rafId) cancelAnimationFrame(rafId);
    if (settleRafId) cancelAnimationFrame(settleRafId);
    observer?.disconnect();
    observer = null;
    detachListeners();
  };

  const finish = () => {
    if (cancelled) return;
    cleanup();
    onComplete?.();
  };

  const detachListeners = listenForUserScroll(container, finish);

  const measureDelta = (targetEl: HTMLElement): number => {
    const c = container.getBoundingClientRect();
    if (c.height <= 0) return 0;
    const t = targetEl.getBoundingClientRect();
    // Detached / hidden / unmeasured 0x0 elements must never pull the scroll container.
    if (t.height <= 0 && t.width <= 0) return 0;
    let bounds: RevealBounds;
    if (kind === "reply") {
      const cardEl = findRootCard();
      const cardBottom = cardEl ? cardEl.getBoundingClientRect().bottom : t.bottom;
      bounds = {
        top: t.top,
        bottom: Math.min(cardBottom, t.bottom + REPLY_RESTING_BOTTOM_CLEARANCE),
      };
    } else {
      bounds = { top: t.top, bottom: t.bottom };
    }
    const stickyEl = getStickyComposer();
    const stickyRect = stickyEl?.hasAttribute("data-sticky-composer")
      ? stickyEl.getBoundingClientRect()
      : null;
    return computeMinimalRevealDelta(c, bounds, stickyRect);
  };

  const applyAligned = (targetEl: HTMLElement): { moved: boolean; clamped: boolean } => {
    const delta = measureDelta(targetEl);
    if (Math.abs(delta) < 1) return { moved: false, clamped: false };
    const desired = Math.max(0, container.scrollTop + delta);
    container.scrollTop = desired;
    const clamped = delta > 0 && Math.abs(container.scrollTop - desired) >= 1;
    return { moved: true, clamped };
  };

  const settleMounted = (targetEl: HTMLElement) => {
    const { moved, clamped } = applyAligned(targetEl);
    if (!moved) {
      finish();
      return;
    }

    let clampFrames = 0;
    const tryFinish = () => {
      if (cancelled) return;
      const current = findTarget();
      if (!current || current.dataset.virtualThreadMounted === "false") {
        finish();
        return;
      }
      const res = applyAligned(current);
      if (!res.clamped || ++clampFrames >= MAX_CLAMP_SETTLE_FRAMES) {
        finish();
        return;
      }
      settleRafId = requestAnimationFrame(tryFinish);
    };

    // Observe the list and its Virtuoso viewport wrapper so any clamped write
    // finishes as soon as Virtuoso commits the newly measured row height.
    if (typeof ResizeObserver === "function" && clamped) {
      const listEl =
        container.querySelector<HTMLElement>('[data-testid="virtuoso-item-list"]') ??
        targetEl.closest<HTMLElement>("[data-item-index]") ??
        targetEl;
      const viewportEl = listEl.parentElement;
      observer = new ResizeObserver(() => {
        const current = findTarget();
        if (!current || current.dataset.virtualThreadMounted === "false") return;
        const res = applyAligned(current);
        if (!res.clamped) {
          finish();
        }
      });
      observer.observe(listEl);
      if (viewportEl && viewportEl !== container) observer.observe(viewportEl);
      settleRafId = requestAnimationFrame(tryFinish);
      return;
    }

    if (clamped) {
      settleRafId = requestAnimationFrame(tryFinish);
      return;
    }

    finish();
  };

  const initialTarget = findTarget();
  if (initialTarget && initialTarget.dataset.virtualThreadMounted !== "false") {
    settleMounted(initialTarget);
    return cleanup;
  }

  // Off-screen row: ask Virtuoso once to materialize it, using composer height
  // ONLY when the composer is actually sticky.
  const stickyEl = getStickyComposer();
  const stickyOffset = stickyEl?.hasAttribute("data-sticky-composer")
    ? stickyEl.getBoundingClientRect().height + POSTED_REVEAL_EDGE_GAP
    : POSTED_REVEAL_EDGE_GAP;
  virtualizer?.scrollToIndex({ index, align: "end", offset: stickyOffset });

  const waitForMount = () => {
    if (cancelled) return;
    const el = findTarget();
    if (el && el.dataset.virtualThreadMounted !== "false") {
      settleMounted(el);
      return;
    }
    if (++mountFrames >= MAX_MOUNT_FRAMES) {
      finish();
      return;
    }
    rafId = requestAnimationFrame(waitForMount);
  };
  rafId = requestAnimationFrame(waitForMount);

  return cleanup;
}
