import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { captureCommentViewportAnchor, restoreCommentViewportAnchor } from "./comment-viewport-anchor";

let observers: { callback: ResizeObserverCallback; disconnected: boolean }[] = [];
beforeEach(() => {
  observers = [];
  vi.stubGlobal("ResizeObserver", class {
    entry: { callback: ResizeObserverCallback; disconnected: boolean };
    constructor(callback: ResizeObserverCallback) { this.entry = { callback, disconnected: false }; observers.push(this.entry); }
    observe() {}
    disconnect() { this.entry.disconnected = true; }
  });
});
afterEach(() => { vi.unstubAllGlobals(); document.body.innerHTML = ""; });

// A viewport 800px tall; the comment sits at `contentTop` in content coordinates.
function setup(contentTop: number, scrollTop: number) {
  const container = document.createElement("div");
  const row = document.createElement("div");
  row.setAttribute("data-item-index", "0");
  const comment = document.createElement("div");
  comment.id = "comment-c1";
  row.append(comment);
  container.append(row);
  document.body.append(container);
  const state = { contentTop, scrollTop };
  Object.defineProperty(container, "scrollTop", { get: () => state.scrollTop, set: (v: number) => { state.scrollTop = v; } });
  container.getBoundingClientRect = () => new DOMRect(0, 100, 400, 800);
  comment.getBoundingClientRect = () => new DOMRect(0, 100 + state.contentTop - state.scrollTop, 400, 200);
  return { container, state };
}

function flushObservers() {
  for (const o of observers.filter((o) => !o.disconnected)) o.callback([], {} as ResizeObserver);
}

describe("comment viewport anchor", () => {
  it("keeps a resolved reply where it was when the replies above it fold", () => {
    const { container, state } = setup(5190, 5023); // 167px below the viewport top
    const anchor = captureCommentViewportAnchor(container, "c1")!;
    expect(anchor.top).toBe(167);
    state.contentTop -= 1343; // earlier replies folded behind a bar
    restoreCommentViewportAnchor(container, anchor);
    expect(state.scrollTop).toBe(5023 - 1343);
  });

  it("pulls a thread resolved from its sticky header back to the top edge", () => {
    const { container, state } = setup(3165, 5023); // thread top 1858px above the viewport
    const anchor = captureCommentViewportAnchor(container, "c1")!;
    restoreCommentViewportAnchor(container, anchor); // the thread became a short bar in place
    expect(state.scrollTop).toBe(3165 - 16);
  });

  it("removes the residual the list leaves after re-measuring the row", () => {
    const { container, state } = setup(5190, 5023);
    const anchor = captureCommentViewportAnchor(container, "c1")!;
    state.contentTop -= 1343;
    restoreCommentViewportAnchor(container, anchor);
    state.scrollTop -= 1343; // the list compensates the whole item's shrink on top
    flushObservers();
    expect(state.scrollTop).toBe(5023 - 1343);
    expect(observers.every((o) => o.disconnected)).toBe(true);
  });

  it("does nothing when the comment is not mounted", () => {
    const { container, state } = setup(5190, 5023);
    expect(captureCommentViewportAnchor(container, "missing")).toBeNull();
    restoreCommentViewportAnchor(container, { commentId: "missing", top: 10 });
    expect(state.scrollTop).toBe(5023);
    expect(observers).toHaveLength(0);
  });
});
