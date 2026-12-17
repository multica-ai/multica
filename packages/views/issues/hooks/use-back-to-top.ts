import { useCallback, useEffect, useRef, useState } from "react";

/**
 * Drives the issue timeline's "Back to top" affordance — the mirror of
 * `useJumpToLatest` (MUL-8324, MUL-8951, MUL-9303) for the other end of a
 * long conversation.
 *
 * `visible` is on once the reader is more than one viewport below the top of
 * the page, and stays on until they are within half a viewport of it, so the
 * button does not flicker when the reader rests near the threshold or late
 * content nudges the page. `animateEnter` follows `useJumpToLatest`: a view
 * that opens restored deep in the timeline places the button silently, and
 * only a reader-driven scroll animates it in.
 *
 * Every platform runs it. The ThreadMinimap rail reaches the top of the
 * document only through its hover outline, and it is not rendered on mobile
 * or in the peek at all.
 *
 * `toTop` drives scrollTop to 0 directly instead of asking Virtuoso for the
 * first index: with `customScrollParent`, writing scrollTop is what makes
 * Virtuoso materialize the head rows — the rail's own description entry jumps
 * the same way. Unlike the bottom, the top never moves while late content
 * lands (a resolving image grows the content below it, never the position of
 * scrollTop 0), so there is no follow window to keep re-pinning.
 */
export function useBackToTop(scrollContainerEl: HTMLElement | null) {
  const [state, setState] = useState(HIDDEN);
  const visibleRef = useRef(false);
  const userInteractedRef = useRef(false);

  // Initial layout / Virtuoso measurement on a newly opened long issue should
  // place the button silently; only animate entrance after the reader has
  // started interacting with the page.
  useEffect(() => {
    userInteractedRef.current = false;
    if (!scrollContainerEl) return;
    const markInteracted = () => {
      userInteractedRef.current = true;
    };
    const scrollerEvents = ["wheel", "touchstart", "pointerdown"] as const;
    for (const type of scrollerEvents) {
      scrollContainerEl.addEventListener(type, markInteracted, { passive: true, once: true });
    }
    const doc = scrollContainerEl.ownerDocument;
    doc.addEventListener("keydown", markInteracted, { passive: true, once: true });
    return () => {
      for (const type of scrollerEvents) {
        scrollContainerEl.removeEventListener(type, markInteracted);
      }
      doc.removeEventListener("keydown", markInteracted);
    };
  }, [scrollContainerEl]);

  useEffect(() => {
    if (!scrollContainerEl) {
      visibleRef.current = false;
      setState(HIDDEN);
      return;
    }
    let frame = 0;
    const measure = () => {
      frame = 0;
      const visible = isBelowTop(scrollContainerEl, visibleRef.current);
      visibleRef.current = visible;
      setState((prev) => {
        if (prev.visible === visible) return prev;
        const animateEnter =
          visible && !prev.visible ? userInteractedRef.current : prev.animateEnter;
        return { visible, animateEnter };
      });
    };
    const schedule = () => {
      if (frame === 0) frame = requestAnimationFrame(measure);
    };
    measure();
    scrollContainerEl.addEventListener("scroll", schedule, { passive: true });
    // The viewport can resize without any scroll (panel drag, window resize),
    // which moves the one-viewport threshold past the reader. Content growth
    // cannot: the threshold reads scrollTop and clientHeight only, and any
    // change to scrollTop — scroll anchoring included — fires a scroll event.
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    observer?.observe(scrollContainerEl);
    return () => {
      scrollContainerEl.removeEventListener("scroll", schedule);
      observer?.disconnect();
      if (frame !== 0) cancelAnimationFrame(frame);
    };
  }, [scrollContainerEl]);

  const toTop = useCallback(() => {
    const el = scrollContainerEl;
    if (!el) return;
    el.scrollTop = 0;
  }, [scrollContainerEl]);

  return { visible: state.visible, animateEnter: state.animateEnter, toTop };
}

const HIDDEN = { visible: false, animateEnter: false };

/**
 * Below the top once more than a viewport of scroll separates the reader from
 * it; a timeline shorter than two viewports never gets that far. Once shown,
 * the reader has to come within `RETURN_WITHIN_SCREENS` of the top.
 */
function isBelowTop(el: HTMLElement, wasVisible: boolean) {
  const threshold = el.clientHeight * (wasVisible ? RETURN_WITHIN_SCREENS : 1);
  return el.scrollTop > threshold;
}

/** How close to the top, in screens, counts as back at the top. */
const RETURN_WITHIN_SCREENS = 0.5;
