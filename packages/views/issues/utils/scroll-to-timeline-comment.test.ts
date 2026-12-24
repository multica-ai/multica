import { afterEach, describe, expect, it, vi } from "vitest";
import { revealTimelineList, scrollToTimelineComment } from "./scroll-to-timeline-comment";

const frame = () => new Promise((resolve) => requestAnimationFrame(resolve));

function anchor(container: HTMLElement, top: number) {
  const el = document.createElement("div");
  el.id = "comment-target";
  // Positioned like a real row: its viewport top moves with the scroll.
  el.getBoundingClientRect = () => el.isConnected
    ? new DOMRect(0, top - container.scrollTop, 400, 100)
    : new DOMRect(0, 0, 0, 0);
  return el;
}

describe("scrollToTimelineComment", () => {
  afterEach(() => { document.body.innerHTML = ""; });

  it.each([
    [undefined, "center", "center"],
    [undefined, "start", "start"],
    [135, "center", "start"],
  ] as const)("uses the intended alignment on the first range request (offset %s, align %s)", async (offset, align, expected) => {
    const container = document.createElement("div");
    const virtualizer = { scrollIntoView: vi.fn(), scrollToIndex: vi.fn() };
    const stop = scrollToTimelineComment({
      container, virtualizer: virtualizer as never, index: 42, commentId: "target", offset, align,
    });
    expect(virtualizer.scrollIntoView).not.toHaveBeenCalled();
    await frame();
    stop();
    expect(virtualizer.scrollIntoView).toHaveBeenCalledWith(
      expect.objectContaining({ index: 42, align: expected }),
    );
  });

  it("applies the saved reading offset on the first frame containing the target", async () => {
    const container = document.createElement("div");
    document.body.append(container);
    container.append(anchor(container, 5000));
    const stop = scrollToTimelineComment({
      container, virtualizer: null, index: 0, commentId: "target", offset: 135,
    });
    await frame();
    expect(container.scrollTop).toBe(4865);
    stop();
  });

  it("follows an anchor that a commit replaces between frames instead of scrolling to the top", async () => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    Object.defineProperty(container, "clientHeight", { value: 600 });
    document.body.append(container);
    container.append(anchor(container, 5000));
    const onComplete = vi.fn();
    const onMounted = vi.fn(() => {
      // The same commit that mounted the row re-renders it before the
      // alignment frame: the node the landing found is gone.
      container.replaceChildren(anchor(container, 5000));
    });

    scrollToTimelineComment({ container, virtualizer: null, index: 0, commentId: "target", onMounted, onComplete });
    for (let i = 0; i < 10 && !onComplete.mock.calls.length; i++) await frame();

    expect(onMounted).toHaveBeenCalledTimes(1);
    expect(onComplete).toHaveBeenCalled();
    // 5000 - (600 - 100) / 2: the replacement row, centred.
    expect(container.scrollTop).toBe(4750);
  });

  it("keeps a root landing aligned across a late image measurement", async () => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    Object.defineProperty(container, "clientHeight", { value: 600 });
    Object.defineProperty(container, "scrollHeight", { value: 10000 });
    document.body.append(container);
    let top = 5000;
    const el = anchor(container, top);
    el.getBoundingClientRect = () => new DOMRect(0, top - container.scrollTop, 400, 100);
    const image = document.createElement("img");
    Object.defineProperty(image, "complete", { get: () => top !== 5000 });
    el.append(image);
    container.append(el);
    const onComplete = vi.fn();
    const stop = scrollToTimelineComment({
      container, virtualizer: null, index: 0, commentId: "target", settleRoot: true, onComplete,
    });
    try {
      for (let i = 0; i < 12; i++) await frame();
      expect(onComplete).not.toHaveBeenCalled();
      top = 5200;
      for (let i = 0; i < 30 && !onComplete.mock.calls.length; i++) await frame();
      expect(container.scrollTop).toBe(4950);
      expect(onComplete).toHaveBeenCalledTimes(1);
    } finally { stop(); }
  });

  it("does not hold a root landing for an offscreen lazy image", async () => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    Object.defineProperty(container, "clientHeight", { value: 600 });
    Object.defineProperty(container, "scrollHeight", { value: 10000 });
    document.body.append(container);
    const el = anchor(container, 5000);
    const image = document.createElement("img");
    Object.defineProperty(image, "complete", { value: false });
    Object.defineProperty(image, "loading", { value: "lazy" });
    image.getBoundingClientRect = () => new DOMRect(0, 2000, 400, 100);
    el.append(image);
    container.append(el);
    const onComplete = vi.fn();
    const stop = scrollToTimelineComment({ container, virtualizer: null, index: 0, commentId: "target", settleRoot: true, onComplete });
    try {
      for (let i = 0; i < 30 && !onComplete.mock.calls.length; i++) await frame();
      expect(onComplete).toHaveBeenCalledTimes(1);
      expect(container.scrollTop).toBe(4750);
    } finally { stop(); }
  });

  it.each([false, true])("yields immediately when the user scrolls during alignment (root settle %s)", async (settleRoot) => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    Object.defineProperty(container, "clientHeight", { value: 600 });
    document.body.append(container);
    Object.defineProperty(container, "scrollHeight", { value: 10000 });
    let driftingTop = 5000;
    const el = document.createElement("div");
    el.id = "comment-target";
    el.getBoundingClientRect = () => new DOMRect(0, (driftingTop += 50) - container.scrollTop, 400, 100);
    container.append(el);

    const onComplete = vi.fn();
    const onUserCancel = vi.fn();
    scrollToTimelineComment({ container, virtualizer: null, index: 0, commentId: "target", settleRoot, onComplete, onUserCancel });
    await frame();
    await frame();

    // User scrolls elsewhere mid-alignment.
    container.scrollTop = 120;
    container.dispatchEvent(new Event("wheel"));
    await frame();
    await frame();

    expect(onUserCancel).toHaveBeenCalledTimes(1);
    expect(onComplete).toHaveBeenCalledTimes(1);
    expect(container.scrollTop).toBe(120);
  });

  it("syncs intra-row offset for selector targets so Virtuoso post-mount re-measures stay on the question card", async () => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 56, 1280, 712);
    Object.defineProperty(container, "clientHeight", { value: 712 });

    const rowTop = 450;
    const cardOffsetInRow = 1175;
    const row = document.createElement("div");
    row.setAttribute("data-item-index", "1");
    row.getBoundingClientRect = () => new DOMRect(0, 56 + rowTop - container.scrollTop, 760, 1500);

    const block = document.createElement("div");
    block.setAttribute("data-comment-block", "");

    const stickyHeader = document.createElement("div");
    stickyHeader.setAttribute("data-comment-sticky-header", "");
    stickyHeader.getBoundingClientRect = () => new DOMRect(0, 56, 760, 44);

    const card = document.createElement("div");
    card.setAttribute("data-open-question-id", "q-1");
    card.getBoundingClientRect = () =>
      new DOMRect(0, 56 + rowTop + cardOffsetInRow - container.scrollTop, 760, 207);

    block.append(stickyHeader, card);
    row.append(block);
    container.append(row);
    document.body.append(container);

    const lastVirtuosoTarget: { current: { index: number; align?: string; offset?: number } | null } = {
      current: null,
    };
    const virtualizer = {
      scrollIntoView: vi.fn((loc: { index: number; align?: string; done?: () => void }) => {
        lastVirtuosoTarget.current = { index: loc.index, align: loc.align, offset: 0 };
        loc.done?.();
      }),
      scrollToIndex: vi.fn((loc: { index: number; align?: string; offset?: number }) => {
        lastVirtuosoTarget.current = loc;
      }),
    };

    const onComplete = vi.fn();
    scrollToTimelineComment({
      container,
      virtualizer: virtualizer as never,
      index: 1,
      commentId: "q-1",
      selector: '[data-open-question-id="q-1"]',
      align: "start",
      onComplete,
    });
    for (let i = 0; i < 10 && !onComplete.mock.calls.length; i++) await frame();

    expect(onComplete).toHaveBeenCalledTimes(1);
    // Card is already mounted, so it never flashes to the row start via scrollIntoView.
    expect(virtualizer.scrollIntoView).not.toHaveBeenCalled();
    // 1175px intra-row card top - (16px padding + 44px sticky header) = 1115px.
    expect(lastVirtuosoTarget.current).toEqual({ index: 1, align: "start", offset: 1115 });
    expect(container.scrollTop).toBe(rowTop + 1115);

    // Simulate Virtuoso re-measuring trailing rows after landing and replaying its saved target.
    container.scrollTop = rowTop + (lastVirtuosoTarget.current?.offset ?? 0);
    expect(card.getBoundingClientRect().top).toBe(56 + 16 + 44);
  });

  it("scrolls to the comment's placeholder first when a selector target is not mounted yet (MUL-12051)", async () => {
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    Object.defineProperty(container, "clientHeight", { value: 600 });
    const placeholder = anchor(container, 14_000);
    placeholder.dataset.virtualThreadMounted = "false";
    container.append(placeholder);
    document.body.append(container);
    // Like VirtualThreadRow: the reply renders its card only near the viewport.
    const mountNearViewport = () => {
      if (placeholder.dataset.virtualThreadMounted === "true") return;
      if (Math.abs(placeholder.getBoundingClientRect().top) > 1400) return;
      placeholder.dataset.virtualThreadMounted = "true";
      const card = document.createElement("div");
      card.setAttribute("data-open-question-id", "target");
      card.getBoundingClientRect = () => new DOMRect(0, 14_900 - container.scrollTop, 400, 200);
      placeholder.append(card);
    };

    const virtualizer = { scrollIntoView: vi.fn(), scrollToIndex: vi.fn() };
    const onMounted = vi.fn();
    const onComplete = vi.fn();
    scrollToTimelineComment({
      container,
      virtualizer: virtualizer as never,
      index: 1,
      commentId: "target",
      selector: '[data-open-question-id="target"]',
      align: "start",
      onMounted,
      onComplete,
    });
    for (let i = 0; i < 20 && !onComplete.mock.calls.length; i++) {
      await frame();
      mountNearViewport();
    }

    expect(onMounted).toHaveBeenCalledTimes(1);
    expect(onComplete).toHaveBeenCalledTimes(1);
    // The thread is rendered already, so the jump never passes through its start.
    expect(virtualizer.scrollIntoView).not.toHaveBeenCalled();
    expect(container.scrollTop).toBe(14_900 - 16);
  });
});

describe("revealTimelineList", () => {
  afterEach(() => { vi.unstubAllGlobals(); });

  it("stops revealing as soon as the user scrolls", () => {
    const pending = new Map<number, FrameRequestCallback>();
    let nextId = 0;
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => { pending.set(++nextId, cb); return nextId; });
    vi.stubGlobal("cancelAnimationFrame", (id: number) => { pending.delete(id); });
    const container = document.createElement("div");
    container.getBoundingClientRect = () => new DOMRect(0, 0, 400, 600);
    const list = document.createElement("div");
    list.getBoundingClientRect = () => new DOMRect(0, 2000, 400, 100);
    const onUserCancel = vi.fn();

    revealTimelineList(container, list, onUserCancel);
    expect(pending.size).toBe(1);

    container.dispatchEvent(new Event("wheel"));
    expect(onUserCancel).toHaveBeenCalledTimes(1);
    expect(pending.size).toBe(0);
  });

  it("keeps one frame budget per list across the effect re-runs that restart it", () => {
    const pending = new Map<number, FrameRequestCallback>();
    let nextId = 0;
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => { pending.set(++nextId, cb); return nextId; });
    vi.stubGlobal("cancelAnimationFrame", (id: number) => { pending.delete(id); });
    const runFrames = (count: number) => {
      for (let i = 0; i < count && pending.size; i++) {
        const [id, cb] = pending.entries().next().value!;
        pending.delete(id);
        cb(0);
      }
    };
    let writes = 0;
    const container = { getBoundingClientRect: () => new DOMRect(0, 0, 400, 600) } as HTMLElement;
    Object.defineProperty(container, "scrollTop", { get: () => 0, set: () => { writes++; } });
    // Content above keeps the list below the viewport, so the reveal never ends on its own.
    const list = { getBoundingClientRect: () => new DOMRect(0, 2000, 400, 100) } as HTMLElement;

    let cancel = revealTimelineList(container, list);
    runFrames(50);
    for (let restart = 0; restart < 20; restart++) {
      cancel();
      cancel = revealTimelineList(container, list);
      runFrames(10);
    }
    runFrames(500);
    cancel();

    expect(writes).toBe(120);
    expect(pending.size).toBe(0);
  });
});
