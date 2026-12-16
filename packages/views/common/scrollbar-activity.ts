"use client";

/**
 * Global scrollbar activity tracker for Multica's quiet slim-capsule scrollbars.
 *
 * Keeps fine-pointer WebKit/Blink scrollbars invisible at rest and reveals only
 * the specific container being scrolled (wheel, trackpad, keyboard, thumb drag)
 * or whose scroll edge the pointer approaches.
 *
 * Uses two data attributes coordinated with `packages/ui/styles/base.css`:
 * - `data-sb-active="true"`: raises `--sb-thumb` to `var(--scrollbar-thumb)`.
 * - `data-sb-fade=""`: enables the `--sb-thumb` transition only while fading
 *   in/out, then clears once idle so resting elements (e.g. Base UI popups)
 *   carry no extra CSS transitions.
 */

export const SCROLL_IDLE_MS = 800;
export const SCROLLBAR_FADE_OUT_MS = 260;
export const SCROLLBAR_EDGE_ZONE_PX = 18;

interface ElementState {
  scrolling: boolean;
  edgeHovered: boolean;
  scrollTimer: ReturnType<typeof setTimeout> | null;
  fadeTimer: ReturnType<typeof setTimeout> | null;
}

function isScrollableOverflow(value: string): boolean {
  return value === "auto" || value === "scroll" || value === "overlay";
}

function isRootScrollableOverflow(value: string): boolean {
  return value !== "hidden" && value !== "clip";
}

function getScrollBoxRect(
  el: HTMLElement,
  doc: Document,
  win: Window,
): { top: number; right: number; bottom: number; left: number } {
  if (el === doc.scrollingElement || el === doc.documentElement) {
    return { top: 0, left: 0, right: win.innerWidth, bottom: win.innerHeight };
  }
  const rect = el.getBoundingClientRect();
  return { top: rect.top, right: rect.right, bottom: rect.bottom, left: rect.left };
}

function isPointerOnElementEdge(
  node: HTMLElement,
  clientX: number,
  clientY: number,
  doc: Document,
  win: Window,
): boolean {
  const scrollingRoot =
    doc.scrollingElement instanceof HTMLElement
      ? doc.scrollingElement
      : doc.documentElement instanceof HTMLElement
        ? doc.documentElement
        : null;
  const isRoot = node === scrollingRoot || node === doc.documentElement;
  const canScrollY = node.scrollHeight > node.clientHeight + 1;
  const canScrollX = node.scrollWidth > node.clientWidth + 1;
  if (!canScrollY && !canScrollX) return false;

  const rect = getScrollBoxRect(node, doc, win);
  const withinY = clientY >= rect.top && clientY <= rect.bottom;
  const withinX = clientX >= rect.left && clientX <= rect.right;

  const nearRight = canScrollY && withinY && clientX >= rect.right - SCROLLBAR_EDGE_ZONE_PX && clientX <= rect.right;
  const nearLeft = canScrollY && withinY && clientX >= rect.left && clientX <= rect.left + SCROLLBAR_EDGE_ZONE_PX;
  const nearBottom = canScrollX && withinX && clientY >= rect.bottom - SCROLLBAR_EDGE_ZONE_PX && clientY <= rect.bottom;

  if (!nearRight && !nearLeft && !nearBottom) return false;

  const style = win.getComputedStyle(node);
  if (style.scrollbarWidth === "none") return false;
  const isRtl = style.direction === "rtl";
  const nearVerticalEdge = isRtl ? nearLeft : nearRight;
  const allowsY = isRoot ? isRootScrollableOverflow(style.overflowY) : isScrollableOverflow(style.overflowY);
  const allowsX = isRoot ? isRootScrollableOverflow(style.overflowX) : isScrollableOverflow(style.overflowX);

  return (nearVerticalEdge && allowsY) || (nearBottom && allowsX);
}

function findEdgeHoveredScroller(
  target: EventTarget | null,
  clientX: number,
  clientY: number,
  doc: Document,
  win: Window,
): HTMLElement | null {
  let node: HTMLElement | null =
    target instanceof HTMLElement
      ? target
      : target instanceof Element
        ? target.parentElement
        : null;

  while (node) {
    if (isPointerOnElementEdge(node, clientX, clientY, doc, win)) {
      return node;
    }
    if (node === doc.documentElement) break;
    node = node.parentElement;
  }

  return null;
}

/**
 * Installs document-level scroll & pointer-edge listeners and returns a
 * cleanup function that removes all listeners, timers, and DOM attributes.
 */
export function installScrollbarActivityTracker(doc: Document = document): () => void {
  const win = doc.defaultView;
  if (!win) return () => {};

  const states = new Map<HTMLElement, ElementState>();
  let hoveredEl: HTMLElement | null = null;
  let lastPointer: { clientX: number; clientY: number } | null = null;
  let pointerRaf = 0;
  let pendingPointer: { target: EventTarget | null; clientX: number; clientY: number } | null = null;

  const getState = (el: HTMLElement): ElementState => {
    let state = states.get(el);
    if (!state) {
      state = { scrolling: false, edgeHovered: false, scrollTimer: null, fadeTimer: null };
      states.set(el, state);
    }
    return state;
  };

  const syncElement = (el: HTMLElement, state: ElementState) => {
    const active = state.scrolling || state.edgeHovered;
    if (active) {
      if (state.fadeTimer !== null) {
        clearTimeout(state.fadeTimer);
        state.fadeTimer = null;
      }
      if (!el.hasAttribute("data-sb-fade")) el.setAttribute("data-sb-fade", "");
      if (el.getAttribute("data-sb-active") !== "true") el.setAttribute("data-sb-active", "true");
      return;
    }

    if (el.hasAttribute("data-sb-active")) el.removeAttribute("data-sb-active");
    if (state.fadeTimer === null) {
      state.fadeTimer = setTimeout(() => {
        state.fadeTimer = null;
        if (!state.scrolling && !state.edgeHovered) {
          el.removeAttribute("data-sb-fade");
          states.delete(el);
        }
      }, SCROLLBAR_FADE_OUT_MS);
    }
  };

  const setEdgeHovered = (next: HTMLElement | null) => {
    if (next === hoveredEl) return;
    if (hoveredEl) {
      const prevState = states.get(hoveredEl);
      if (prevState) {
        prevState.edgeHovered = false;
        syncElement(hoveredEl, prevState);
      }
    }
    hoveredEl = next;
    if (hoveredEl) {
      const nextState = getState(hoveredEl);
      nextState.edgeHovered = true;
      syncElement(hoveredEl, nextState);
    }
  };

  const onScroll = (event: Event) => {
    const raw = event.target;
    const el =
      raw === doc
        ? doc.scrollingElement instanceof HTMLElement
          ? doc.scrollingElement
          : doc.documentElement instanceof HTMLElement
            ? doc.documentElement
            : null
        : raw instanceof HTMLElement
          ? raw
          : null;
    if (!el) return;

    const state = getState(el);
    state.scrolling = true;
    if (state.scrollTimer !== null) clearTimeout(state.scrollTimer);
    state.scrollTimer = setTimeout(() => {
      state.scrollTimer = null;
      state.scrolling = false;
      syncElement(el, state);
    }, SCROLL_IDLE_MS);
    syncElement(el, state);

    // An outer scroller (e.g. Kanban board or Issue detail) can translate a
    // previously edge-hovered descendant away from a stationary pointer without
    // firing `pointermove`. Re-evaluate hover at the last known pointer coords.
    if (hoveredEl && hoveredEl !== el) {
      if (!lastPointer) {
        setEdgeHovered(null);
      } else {
        const hit =
          typeof doc.elementFromPoint === "function"
            ? doc.elementFromPoint(lastPointer.clientX, lastPointer.clientY)
            : null;
        if (hit) {
          setEdgeHovered(
            findEdgeHoveredScroller(hit, lastPointer.clientX, lastPointer.clientY, doc, win),
          );
        } else if (!isPointerOnElementEdge(hoveredEl, lastPointer.clientX, lastPointer.clientY, doc, win)) {
          setEdgeHovered(null);
        }
      }
    }
  };

  const flushPointer = () => {
    pointerRaf = 0;
    const pending = pendingPointer;
    pendingPointer = null;
    if (!pending) return;
    const match = findEdgeHoveredScroller(
      pending.target,
      pending.clientX,
      pending.clientY,
      doc,
      win,
    );
    setEdgeHovered(match);
  };

  const onPointerMove = (event: PointerEvent) => {
    if (event.pointerType === "touch") return;
    lastPointer = { clientX: event.clientX, clientY: event.clientY };
    pendingPointer = {
      target: event.target,
      clientX: event.clientX,
      clientY: event.clientY,
    };
    if (!pointerRaf) {
      pointerRaf = win.requestAnimationFrame(flushPointer);
    }
  };

  const clearHover = () => {
    if (pointerRaf) {
      win.cancelAnimationFrame(pointerRaf);
      pointerRaf = 0;
    }
    pendingPointer = null;
    lastPointer = null;
    setEdgeHovered(null);
  };

  doc.addEventListener("scroll", onScroll, { capture: true, passive: true });
  doc.addEventListener("pointermove", onPointerMove, { passive: true });
  doc.documentElement.addEventListener("pointerleave", clearHover);
  win.addEventListener("blur", clearHover);

  return () => {
    doc.removeEventListener("scroll", onScroll, { capture: true });
    doc.removeEventListener("pointermove", onPointerMove);
    doc.documentElement.removeEventListener("pointerleave", clearHover);
    win.removeEventListener("blur", clearHover);
    if (pointerRaf) win.cancelAnimationFrame(pointerRaf);
    for (const [el, state] of states) {
      if (state.scrollTimer !== null) clearTimeout(state.scrollTimer);
      if (state.fadeTimer !== null) clearTimeout(state.fadeTimer);
      el.removeAttribute("data-sb-active");
      el.removeAttribute("data-sb-fade");
    }
    states.clear();
    hoveredEl = null;
  };
}
