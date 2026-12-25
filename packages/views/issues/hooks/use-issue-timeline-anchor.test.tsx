import type { ReactNode } from "react";
import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ScrollRestorationProvider } from "../../platform/scroll-restoration";
import { useIssueTimelineAnchor } from "./use-issue-timeline-anchor";

const saved = { commentId: "comment-1", offset: 40 };

function wrapper({ children }: { children: ReactNode }) {
  return (
    <ScrollRestorationProvider
      adapter={{
        get: () => undefined,
        getViewState: (key) => (key === "timeline-anchor:issue-1" ? JSON.stringify(saved) : undefined),
        setViewState: () => {},
      }}
    >
      {children}
    </ScrollRestorationProvider>
  );
}

function render(initial: { ready: boolean; skipRestore: boolean }) {
  return renderHook(
    (props: { ready: boolean; skipRestore: boolean }) =>
      useIssueTimelineAnchor({ containerKey: "issue-1", container: null, ...props }),
    { initialProps: initial, wrapper },
  );
}

describe("useIssueTimelineAnchor", () => {
  it("restores the reading position when a landing turns out to have no target", () => {
    const { result, rerender } = render({ ready: false, skipRestore: true });
    expect(result.current.pending).toBeNull();

    rerender({ ready: true, skipRestore: false });
    expect(result.current.pending).toEqual(saved);
  });

  it("drops the reading position for a landing that had a target, even once it is consumed", () => {
    const { result, rerender } = render({ ready: false, skipRestore: true });
    rerender({ ready: true, skipRestore: true });
    expect(result.current.pending).toBeNull();

    rerender({ ready: true, skipRestore: false });
    expect(result.current.pending).toBeNull();
  });

  it("restores the reading position when nothing lands", () => {
    const { result } = render({ ready: true, skipRestore: false });
    expect(result.current.pending).toEqual(saved);
  });

  it("keeps the reading row still across sidebar reflow without fighting a scroll", () => {
    const container = document.createElement("div");
    const row = document.createElement("div");
    row.id = "comment-reading";
    container.append(row);
    container.scrollTop = 400;
    let width = 800;
    let top = -40;
    container.getBoundingClientRect = () => new DOMRect(0, 0, width, 600);
    row.getBoundingClientRect = () => new DOMRect(0, top, width, 450);
    const hitTest = Object.getOwnPropertyDescriptor(document, "elementFromPoint");
    Object.defineProperty(document, "elementFromPoint", { configurable: true, value: () => row });
    let resize!: () => void;
    vi.stubGlobal("ResizeObserver", class {
      constructor(callback: () => void) { resize = callback; }
      observe() {}
      disconnect() {}
    });
    try {
      const { unmount } = renderHook(
        () => useIssueTimelineAnchor({ containerKey: "other", container, ready: true, skipRestore: false }),
        { wrapper },
      );
      document.dispatchEvent(new KeyboardEvent("keydown", { key: "b", metaKey: true }));
      top = -100;
      resize(); // Height alone does not consume the anchor.
      expect(container.scrollTop).toBe(400);
      width = 1100;
      container.dispatchEvent(new Event("scroll")); // Browser compensation before resize.
      resize();
      expect(container.scrollTop).toBe(340);

      document.dispatchEvent(new Event("pointerdown"));
      container.scrollTop = 500;
      container.dispatchEvent(new Event("scroll"));
      width = 800;
      top = -40;
      resize();
      expect(container.scrollTop).toBe(500);
      unmount();
    } finally {
      vi.unstubAllGlobals();
      if (hitTest) Object.defineProperty(document, "elementFromPoint", hitTest);
      else Reflect.deleteProperty(document, "elementFromPoint");
    }
  });
});
