import { useEffect } from "react";

/**
 * Hover events the browser synthesizes when scrolling moves content under a
 * stationary pointer. They are dispatched to React's root listeners, which
 * walk the fiber tree and run hover handlers (tooltips, hover cards) for
 * elements that merely slid under the cursor.
 */
const HOVER_EVENTS = ["pointerover", "pointerout", "mouseover", "mouseout"] as const;

/**
 * A scroll gesture keeps synthesizing hover events while it settles, so
 * suppress them for a short idle window after the last scroll event.
 */
const SCROLL_IDLE_MS = 150;

/**
 * Keeps scroll-generated pointer hover events inside `scroller` from reaching
 * React while the reader is scrolling it. Native `:hover` styles still update,
 * and clicks/pointerdown/pointermove are untouched; only the transient
 * hover changes caused by content sliding under the cursor are dropped.
 *
 * Keep this at the window capture phase: React delegates events from the root
 * container (below the window), so stopping them here prevents a synthetic
 * pointerover/mouseover dispatch for every row crossing the pointer.
 */
export function useScrollHoverGuard(scroller: HTMLElement | null): void {
  useEffect(() => {
    if (!scroller) return;
    const view = scroller.ownerDocument.defaultView;
    if (!view) return;

    let scrolling = false;
    let timer: number | undefined;
    const markScrolling = () => {
      scrolling = true;
      view.clearTimeout(timer);
      timer = view.setTimeout(() => {
        scrolling = false;
        timer = undefined;
      }, SCROLL_IDLE_MS);
    };
    const guardHover = (event: Event) => {
      if (!scrolling) return;
      const target = event.target;
      if (target instanceof Node && scroller.contains(target)) {
        event.stopPropagation();
      }
    };

    // `wheel` and `touchmove` arm before the first scroll event, so the first
    // frame's synthetic hover events are already suppressed. `scroll` covers
    // keyboard scrolling, scrollbar drags and programmatic scrolls.
    scroller.addEventListener("wheel", markScrolling, { capture: true, passive: true });
    scroller.addEventListener("touchmove", markScrolling, { capture: true, passive: true });
    scroller.addEventListener("scroll", markScrolling, { passive: true });
    for (const type of HOVER_EVENTS) view.addEventListener(type, guardHover, true);

    return () => {
      view.clearTimeout(timer);
      scroller.removeEventListener("wheel", markScrolling, true);
      scroller.removeEventListener("touchmove", markScrolling, true);
      scroller.removeEventListener("scroll", markScrolling);
      for (const type of HOVER_EVENTS) view.removeEventListener(type, guardHover, true);
    };
  }, [scroller]);
}
