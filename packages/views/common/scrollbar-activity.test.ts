import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  SCROLL_IDLE_MS,
  SCROLLBAR_FADE_OUT_MS,
  installScrollbarActivityTracker,
} from "./scrollbar-activity";

function mockScrollBox(
  el: HTMLElement,
  opts: {
    rect: { top: number; left: number; width: number; height: number };
    clientWidth?: number;
    clientHeight?: number;
    scrollWidth?: number;
    scrollHeight?: number;
    overflowX?: string;
    overflowY?: string;
    scrollbarWidth?: string;
    direction?: string;
  },
) {
  const {
    rect,
    clientWidth = rect.width,
    clientHeight = rect.height,
    scrollWidth = clientWidth,
    scrollHeight = clientHeight,
    overflowX = "hidden",
    overflowY = "auto",
    scrollbarWidth = "auto",
    direction = "ltr",
  } = opts;

  el.style.overflowX = overflowX;
  el.style.overflowY = overflowY;
  el.style.scrollbarWidth = scrollbarWidth;
  el.style.direction = direction;

  Object.defineProperties(el, {
    clientWidth: { value: clientWidth, configurable: true },
    clientHeight: { value: clientHeight, configurable: true },
    scrollWidth: { value: scrollWidth, configurable: true },
    scrollHeight: { value: scrollHeight, configurable: true },
  });

  vi.spyOn(el, "getBoundingClientRect").mockReturnValue({
    top: rect.top,
    left: rect.left,
    width: rect.width,
    height: rect.height,
    right: rect.left + rect.width,
    bottom: rect.top + rect.height,
    x: rect.left,
    y: rect.top,
    toJSON: () => ({}),
  });
}

function dispatchPointerMove(
  target: EventTarget,
  clientX: number,
  clientY: number,
  pointerType = "mouse",
) {
  const event = new Event("pointermove", { bubbles: true }) as PointerEvent;
  Object.defineProperties(event, {
    clientX: { value: clientX },
    clientY: { value: clientY },
    pointerType: { value: pointerType },
  });
  target.dispatchEvent(event);
}

describe("installScrollbarActivityTracker", () => {
  let teardown: (() => void) | null = null;
  let rafQueue: FrameRequestCallback[] = [];

  beforeEach(() => {
    vi.useFakeTimers();
    rafQueue = [];
    vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => {
      rafQueue.push(cb);
      return rafQueue.length;
    });
    vi.spyOn(window, "cancelAnimationFrame").mockImplementation(() => {
      rafQueue = [];
    });
  });

  afterEach(() => {
    teardown?.();
    teardown = null;
    document.body.innerHTML = "";
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  const flushRaf = () => {
    const callbacks = rafQueue.splice(0);
    for (const cb of callbacks) cb(performance.now());
  };

  it("activates only the scrolled element and cleans up fade attributes after idle", () => {
    const outer = document.createElement("div");
    const inner = document.createElement("div");
    outer.appendChild(inner);
    document.body.appendChild(outer);

    teardown = installScrollbarActivityTracker(document);

    inner.dispatchEvent(new Event("scroll"));
    expect(inner.getAttribute("data-sb-active")).toBe("true");
    expect(inner.hasAttribute("data-sb-fade")).toBe(true);
    expect(outer.hasAttribute("data-sb-active")).toBe(false);
    expect(outer.hasAttribute("data-sb-fade")).toBe(false);

    // Continued scrolling extends the idle timer.
    vi.advanceTimersByTime(SCROLL_IDLE_MS - 100);
    inner.dispatchEvent(new Event("scroll"));
    vi.advanceTimersByTime(200);
    expect(inner.getAttribute("data-sb-active")).toBe("true");

    // After full idle delay, active clears while fade attribute stays for the CSS transition.
    vi.advanceTimersByTime(SCROLL_IDLE_MS - 200);
    expect(inner.hasAttribute("data-sb-active")).toBe(false);
    expect(inner.hasAttribute("data-sb-fade")).toBe(true);

    // Once fade-out finishes, fade attribute is removed so idle elements have zero transition overhead.
    vi.advanceTimersByTime(SCROLLBAR_FADE_OUT_MS);
    expect(inner.hasAttribute("data-sb-fade")).toBe(false);
  });

  it("tracks document-level scroll on scrollingElement (or documentElement fallback)", () => {
    teardown = installScrollbarActivityTracker(document);
    const root = (document.scrollingElement ?? document.documentElement) as HTMLElement;

    document.dispatchEvent(new Event("scroll"));
    expect(root.getAttribute("data-sb-active")).toBe("true");

    vi.advanceTimersByTime(SCROLL_IDLE_MS + SCROLLBAR_FADE_OUT_MS);
    expect(root.hasAttribute("data-sb-active")).toBe(false);
    expect(root.hasAttribute("data-sb-fade")).toBe(false);
  });

  it("reveals scrollbar on pointer edge hover and stays silent in container interior", () => {
    const scroller = document.createElement("div");
    const child = document.createElement("div");
    scroller.appendChild(child);
    document.body.appendChild(scroller);

    mockScrollBox(scroller, {
      rect: { top: 0, left: 0, width: 300, height: 400 },
      scrollHeight: 1200,
      overflowY: "auto",
    });

    teardown = installScrollbarActivityTracker(document);

    // Pointer in center of container: stays completely hidden.
    dispatchPointerMove(child, 150, 200);
    flushRaf();
    expect(scroller.hasAttribute("data-sb-active")).toBe(false);

    // Pointer approaches right edge (within 18px): reveals scrollbar.
    dispatchPointerMove(child, 290, 200);
    flushRaf();
    expect(scroller.getAttribute("data-sb-active")).toBe("true");
    expect(scroller.hasAttribute("data-sb-fade")).toBe(true);

    // Moving away clears active and cleans up fade after exit transition.
    dispatchPointerMove(child, 120, 200);
    flushRaf();
    expect(scroller.hasAttribute("data-sb-active")).toBe(false);
    vi.advanceTimersByTime(SCROLLBAR_FADE_OUT_MS);
    expect(scroller.hasAttribute("data-sb-fade")).toBe(false);
  });

  it("isolates nested scroll containers on edge hover (inner vertical vs outer horizontal)", () => {
    const board = document.createElement("div");
    const column = document.createElement("div");
    const card = document.createElement("div");
    column.appendChild(card);
    board.appendChild(column);
    document.body.appendChild(board);

    mockScrollBox(board, {
      rect: { top: 0, left: 0, width: 800, height: 500 },
      scrollWidth: 1600,
      overflowX: "auto",
      overflowY: "hidden",
    });
    mockScrollBox(column, {
      rect: { top: 10, left: 10, width: 260, height: 460 },
      scrollHeight: 1200,
      overflowX: "hidden",
      overflowY: "auto",
    });

    teardown = installScrollbarActivityTracker(document);

    // Near column right edge -> only column activates, not outer board.
    dispatchPointerMove(card, 264, 200);
    flushRaf();
    expect(column.getAttribute("data-sb-active")).toBe("true");
    expect(board.hasAttribute("data-sb-active")).toBe(false);

    // Near board bottom edge -> only board activates, column clears.
    dispatchPointerMove(board, 400, 492);
    flushRaf();
    expect(board.getAttribute("data-sb-active")).toBe("true");
    expect(column.hasAttribute("data-sb-active")).toBe(false);
  });

  it("clears stale edge hover when an outer scroller moves the target away from a stationary pointer", () => {
    const board = document.createElement("div");
    const column = document.createElement("div");
    const card = document.createElement("div");
    column.appendChild(card);
    board.appendChild(column);
    document.body.appendChild(board);

    mockScrollBox(board, {
      rect: { top: 0, left: 0, width: 800, height: 500 },
      scrollWidth: 1600,
      overflowX: "auto",
      overflowY: "hidden",
    });
    mockScrollBox(column, {
      rect: { top: 10, left: 10, width: 260, height: 460 },
      scrollHeight: 1200,
      overflowX: "hidden",
      overflowY: "auto",
    });

    teardown = installScrollbarActivityTracker(document);

    // Rest stationary pointer 15px inside column's right edge (270 - 15 = 255).
    dispatchPointerMove(card, 255, 200);
    flushRaf();
    expect(column.getAttribute("data-sb-active")).toBe("true");

    // Outer board scrolls horizontally by 200px without any pointermove:
    // column shifts left by 200px so its right edge is now at x=70 (185px away from pointer).
    mockScrollBox(column, {
      rect: { top: 10, left: -190, width: 260, height: 460 },
      scrollHeight: 1200,
      overflowX: "hidden",
      overflowY: "auto",
    });
    board.dispatchEvent(new Event("scroll"));

    // Column must immediately clear active and clean up fade after exit transition,
    // while outer board stays active for its scroll idle window.
    expect(column.hasAttribute("data-sb-active")).toBe(false);
    expect(board.getAttribute("data-sb-active")).toBe("true");

    vi.advanceTimersByTime(SCROLLBAR_FADE_OUT_MS);
    expect(column.hasAttribute("data-sb-fade")).toBe(false);
  });

  it("ignores touch pointers and scrollers with scrollbar-width: none", () => {
    const hidden = document.createElement("div");
    document.body.appendChild(hidden);
    mockScrollBox(hidden, {
      rect: { top: 0, left: 0, width: 200, height: 300 },
      scrollHeight: 900,
      overflowY: "auto",
      scrollbarWidth: "none",
    });

    const visible = document.createElement("div");
    document.body.appendChild(visible);
    mockScrollBox(visible, {
      rect: { top: 0, left: 220, width: 200, height: 300 },
      scrollHeight: 900,
      overflowY: "auto",
    });

    teardown = installScrollbarActivityTracker(document);

    dispatchPointerMove(hidden, 195, 100, "mouse");
    flushRaf();
    expect(hidden.hasAttribute("data-sb-active")).toBe(false);

    dispatchPointerMove(visible, 415, 100, "touch");
    flushRaf();
    expect(visible.hasAttribute("data-sb-active")).toBe(false);
  });

  it("clears edge hover on window blur and tears down all attributes on cleanup", () => {
    const scroller = document.createElement("div");
    document.body.appendChild(scroller);
    mockScrollBox(scroller, {
      rect: { top: 0, left: 0, width: 200, height: 300 },
      scrollHeight: 900,
      overflowY: "auto",
    });

    teardown = installScrollbarActivityTracker(document);

    dispatchPointerMove(scroller, 194, 150);
    flushRaf();
    expect(scroller.getAttribute("data-sb-active")).toBe("true");

    window.dispatchEvent(new Event("blur"));
    expect(scroller.hasAttribute("data-sb-active")).toBe(false);

    // Re-activate via scroll and tear down immediately.
    scroller.dispatchEvent(new Event("scroll"));
    expect(scroller.getAttribute("data-sb-active")).toBe("true");
    teardown();
    teardown = null;
    expect(scroller.hasAttribute("data-sb-active")).toBe(false);
    expect(scroller.hasAttribute("data-sb-fade")).toBe(false);
  });
});
