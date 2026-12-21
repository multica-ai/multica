import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { VirtuosoHandle } from "react-virtuoso";
import {
  POSTED_REVEAL_EDGE_GAP,
  REPLY_RESTING_BOTTOM_CLEARANCE,
  computeMinimalRevealDelta,
  revealPostedComment,
} from "./reveal-posted-comment";

let resizeCallbacks: Array<() => void> = [];
let rafCallbacks: Array<() => void> = [];

beforeEach(() => {
  resizeCallbacks = [];
  rafCallbacks = [];
  vi.stubGlobal("ResizeObserver", class {
    cb: () => void;
    constructor(cb: () => void) {
      this.cb = cb;
      resizeCallbacks.push(cb);
    }
    observe() {}
    disconnect() {
      resizeCallbacks = resizeCallbacks.filter((fn) => fn !== this.cb);
    }
  });
  let nextId = 1;
  vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
    const id = nextId++;
    rafCallbacks.push(() => cb(performance.now()));
    return id;
  });
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
});

afterEach(() => {
  vi.unstubAllGlobals();
  document.body.innerHTML = "";
});

function createScrollHarness({
  containerTop = 88,
  viewportHeight = 712,
  initialScrollTop = 0,
  maxScrollTop = 2000,
  stickyComposerHeight = 91 as number | null,
}: {
  containerTop?: number;
  viewportHeight?: number;
  initialScrollTop?: number;
  maxScrollTop?: number;
  stickyComposerHeight?: number | null;
} = {}) {
  const container = document.createElement("div");
  const list = document.createElement("div");
  list.dataset.testid = "virtuoso-item-list";
  const viewportWrap = document.createElement("div");
  viewportWrap.appendChild(list);
  container.appendChild(viewportWrap);

  const state = { scrollTop: initialScrollTop, maxScrollTop };
  Object.defineProperty(container, "scrollTop", {
    get: () => state.scrollTop,
    set: (v: number) => {
      state.scrollTop = Math.max(0, Math.min(state.maxScrollTop, v));
    },
  });
  container.getBoundingClientRect = () =>
    new DOMRect(0, containerTop, 800, viewportHeight);

  let composer: HTMLDivElement | null = null;
  if (stickyComposerHeight !== null) {
    composer = document.createElement("div");
    composer.setAttribute("data-sticky-composer", "true");
    composer.getBoundingClientRect = () =>
      new DOMRect(0, containerTop + viewportHeight - stickyComposerHeight, 800, stickyComposerHeight);
    container.appendChild(composer);
  } else {
    composer = document.createElement("div");
    composer.getBoundingClientRect = () =>
      new DOMRect(0, containerTop + viewportHeight + 20, 800, 75);
    container.appendChild(composer);
  }

  document.body.appendChild(container);
  return { container, list, composer, state, containerTop, viewportHeight };
}

describe("computeMinimalRevealDelta", () => {
  const containerRect = { top: 88, bottom: 800 };
  const stickyComposer = { top: 709 }; // 91px sticky composer; safeBottom = 709 - 16 = 693

  it("returns 0 when the target is already completely within the safe viewport", () => {
    expect(
      computeMinimalRevealDelta(containerRect, { top: 120, bottom: 420 }, stickyComposer),
    ).toBe(0);
  });

  it("scrolls down by the exact overflow when the target extends below the sticky composer", () => {
    expect(
      computeMinimalRevealDelta(containerRect, { top: 620, bottom: 760 }, stickyComposer),
    ).toBe(760 - (709 - POSTED_REVEAL_EDGE_GAP));
  });

  it("never pushes a tall newly posted comment header past the top edge", () => {
    expect(
      computeMinimalRevealDelta(containerRect, { top: 500, bottom: 1600 }, stickyComposer),
    ).toBe(500 - (88 + POSTED_REVEAL_EDGE_GAP));
  });

  it("ignores composer height when the composer is not sticky", () => {
    // Non-sticky safeBottom = 800 - 16 = 784; target ending at 740 needs 0px scroll.
    expect(
      computeMinimalRevealDelta(containerRect, { top: 580, bottom: 740 }, null),
    ).toBe(0);
    // Target ending at 820 scrolls by 820 - 784 = 36px, not +composerHeight.
    expect(
      computeMinimalRevealDelta(containerRect, { top: 680, bottom: 820 }, null),
    ).toBe(820 - (800 - POSTED_REVEAL_EDGE_GAP));
  });

  it("scrolls up minimally when the target sits above the viewport", () => {
    expect(
      computeMinimalRevealDelta(containerRect, { top: -120, bottom: -40 }, stickyComposer),
    ).toBe(-120 - (88 + POSTED_REVEAL_EDGE_GAP));
  });
});

describe("revealPostedComment", () => {
  it("does not move scrollTop or call scrollToIndex when a reply is already visible", () => {
    const h = createScrollHarness({ initialScrollTop: 780 });
    const card = document.createElement("div");
    card.id = "comment-root-1";
    card.getBoundingClientRect = () => new DOMRect(0, h.containerTop + 30 - (h.state.scrollTop - 780), 700, 340);
    const reply = document.createElement("div");
    reply.id = "comment-reply-1";
    reply.getBoundingClientRect = () => new DOMRect(0, h.containerTop + 210 - (h.state.scrollTop - 780), 700, 80);
    card.appendChild(reply);
    h.list.appendChild(card);

    const scrollToIndex = vi.fn();
    const onComplete = vi.fn();
    revealPostedComment({
      container: h.container,
      virtualizer: { scrollToIndex } as unknown as VirtuosoHandle,
      index: 2,
      kind: "reply",
      findTarget: () => reply,
      findRootCard: () => card,
      getStickyComposer: () => h.composer,
      onComplete,
    });

    expect(h.state.scrollTop).toBe(780);
    expect(scrollToIndex).not.toHaveBeenCalled();
    expect(onComplete).toHaveBeenCalledTimes(1);
  });

  it("keeps a visible reply stationary even when its tall thread root sits above the viewport", () => {
    const h = createScrollHarness({ initialScrollTop: 2400, maxScrollTop: 4000 });
    const card = document.createElement("div");
    card.id = "comment-tall-root";
    // Root starts 2000px above the viewport, card ends cleanly above sticky composer.
    card.getBoundingClientRect = () => new DOMRect(0, h.containerTop - 2000, 700, 2480);
    const reply = document.createElement("div");
    reply.id = "comment-reply-new";
    reply.getBoundingClientRect = () => new DOMRect(0, h.containerTop + 320, 700, 80);
    card.appendChild(reply);
    h.list.appendChild(card);

    const onComplete = vi.fn();
    revealPostedComment({
      container: h.container,
      virtualizer: null,
      index: 0,
      kind: "reply",
      findTarget: () => reply,
      findRootCard: () => card,
      getStickyComposer: () => h.composer,
      onComplete,
    });

    expect(h.state.scrollTop).toBe(2400);
    expect(onComplete).toHaveBeenCalledTimes(1);
  });

  it("caps reply reveal to resting clearance so a collapsing reply toolbar never overshoots", () => {
    // Viewport safeBottom = 88 + 712 - 91 - 16 = 693.
    const h = createScrollHarness({ initialScrollTop: 1000, maxScrollTop: 1080 });
    const card = document.createElement("div");
    // While toolbar (40px) is still expanded, cardBottom is replyBottom + 97 = 773.
    card.getBoundingClientRect = () => new DOMRect(0, 100 - (h.state.scrollTop - 1000), 700, 673);
    const reply = document.createElement("div");
    // New reply spans 596..676 -> resting bottom = 676 + 57 = 733 -> delta = 733 - 693 = 40.
    reply.getBoundingClientRect = () => new DOMRect(0, 596 - (h.state.scrollTop - 1000), 700, 80);
    card.appendChild(reply);
    h.list.appendChild(card);

    revealPostedComment({
      container: h.container,
      virtualizer: null,
      index: 0,
      kind: "reply",
      findTarget: () => reply,
      findRootCard: () => card,
      getStickyComposer: () => h.composer,
    });

    expect(h.state.scrollTop).toBe(1000 + (676 + REPLY_RESTING_BOTTOM_CLEARANCE - 693));
  });

  it("finishes a clamped bottom scroll in the same frame once Virtuoso updates wrapper height", () => {
    // Before Virtuoso's ResizeObserver runs, maxScrollTop only grew by +58 (1520 -> 1578),
    // while the real card is 141px tall (needs scrollTop = 1661).
    const h = createScrollHarness({ initialScrollTop: 1520, maxScrollTop: 1578 });
    const comment = document.createElement("div");
    comment.id = "comment-pending-1";
    comment.getBoundingClientRect = () =>
      new DOMRect(0, 693 - (h.state.scrollTop - 1520), 700, 141);
    h.list.appendChild(comment);

    const onComplete = vi.fn();
    revealPostedComment({
      container: h.container,
      virtualizer: null,
      index: 5,
      kind: "comment",
      findTarget: () => comment,
      findRootCard: () => comment,
      getStickyComposer: () => h.composer,
      onComplete,
    });

    // Initial write clamped at Virtuoso's pre-measure height.
    expect(h.state.scrollTop).toBe(1578);
    expect(onComplete).not.toHaveBeenCalled();

    // First ResizeObserver notification runs right after Virtuoso updates wrapper height.
    h.state.maxScrollTop = 1661;
    resizeCallbacks.forEach((cb) => cb());

    expect(h.state.scrollTop).toBe(1661);
    expect(onComplete).toHaveBeenCalledTimes(1);
  });

  it("materializes an off-screen comment via one scrollToIndex and yields on user input", () => {
    const h = createScrollHarness({ initialScrollTop: 0, maxScrollTop: 4000 });
    const scrollToIndex = vi.fn();
    const onComplete = vi.fn();

    revealPostedComment({
      container: h.container,
      virtualizer: { scrollToIndex } as unknown as VirtuosoHandle,
      index: 12,
      kind: "comment",
      findTarget: () => null,
      findRootCard: () => null,
      getStickyComposer: () => h.composer,
      onComplete,
    });

    expect(scrollToIndex).toHaveBeenCalledTimes(1);
    expect(scrollToIndex).toHaveBeenCalledWith({
      index: 12,
      align: "end",
      offset: 91 + POSTED_REVEAL_EDGE_GAP,
    });

    // User wheel input cancels immediately before the row mounts.
    h.container.dispatchEvent(new Event("wheel"));
    expect(onComplete).toHaveBeenCalledTimes(1);
  });

  it("ignores detached/unmeasured 0x0 target elements instead of pulling scrollTop upward", () => {
    const h = createScrollHarness({ initialScrollTop: 500 });
    const unmeasured = document.createElement("div");
    unmeasured.getBoundingClientRect = () => new DOMRect(0, 0, 0, 0);
    h.list.appendChild(unmeasured);

    const onComplete = vi.fn();
    revealPostedComment({
      container: h.container,
      virtualizer: null,
      index: 0,
      kind: "reply",
      findTarget: () => unmeasured,
      findRootCard: () => unmeasured,
      getStickyComposer: () => h.composer,
      onComplete,
    });

    expect(h.state.scrollTop).toBe(500);
    expect(onComplete).toHaveBeenCalledTimes(1);
  });
});
