import { useRef } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { useChatResize, type DragDir } from "./use-chat-resize";

const memory = new Map<string, string>();
registerChatStore(
  createChatStore({
    storage: {
      getItem: (k) => memory.get(k) ?? null,
      setItem: (k, v) => void memory.set(k, v),
      removeItem: (k) => void memory.delete(k),
    },
  }),
);

const observers: Array<() => void> = [];
const parentSize = { width: 1200, height: 900 };
let renders = 0;

function Harness() {
  const ref = useRef<HTMLDivElement>(null);
  const { renderWidth } = useChatResize(ref);
  renders += 1;
  return (
    <div data-testid="parent">
      <div ref={ref} data-testid="window" data-width={renderWidth} />
    </div>
  );
}

function resizeParent(width: number) {
  parentSize.width = width;
  act(() => {
    for (const fire of observers) fire();
  });
}

beforeEach(() => {
  observers.length = 0;
  parentSize.width = 1200;
  parentSize.height = 900;
  renders = 0;
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(callback: () => void) {
        observers.push(callback);
      }
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => parentSize.width);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => parentSize.height);
  useChatStore.setState({ chatWidth: 380, chatHeight: 600, isExpanded: false });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("useChatResize", () => {
  it("does not re-render while the container resizes around a window that fits", () => {
    render(<Harness />);
    const settled = renders;

    resizeParent(1000);
    resizeParent(800);

    expect(renders).toBe(settled);
    expect(screen.getByTestId("window")).toHaveAttribute("data-width", "380");
  });

  it("re-renders once the container clamps the window", () => {
    render(<Harness />);

    resizeParent(400);

    expect(screen.getByTestId("window")).toHaveAttribute("data-width", "360");
  });

  it("follows the container while expanded", () => {
    useChatStore.setState({ isExpanded: true });
    render(<Harness />);
    expect(screen.getByTestId("window")).toHaveAttribute("data-width", "1080");

    resizeParent(1000);

    expect(screen.getByTestId("window")).toHaveAttribute("data-width", "900");
  });

  it("resizes from the right edge and clamps at the container right margin", () => {
    function DragHarness({ rightInset }: { rightInset: number }) {
      const ref = useRef<HTMLDivElement>(null);
      const { renderWidth, renderHeight, dragDir, startDrag } = useChatResize(ref);
      const handle = (dir: DragDir) => (e: React.PointerEvent) => startDrag(e, dir, rightInset);
      return (
        <div data-testid="parent">
          <div
            ref={ref}
            data-testid="window"
            data-width={renderWidth}
            data-height={renderHeight}
            data-drag-dir={dragDir ?? ""}
          >
            <div data-testid="handle-right" onPointerDown={handle("right")} />
            <div data-testid="handle-top-right" onPointerDown={handle("top-right")} />
          </div>
        </div>
      );
    }

    const originalSetPointerCapture = HTMLElement.prototype.setPointerCapture;
    HTMLElement.prototype.setPointerCapture = vi.fn();
    try {
      useChatStore.setState({ chatWidth: 420, chatHeight: 500, isExpanded: false });
      render(<DragHarness rightInset={208} />);

      // Right-edge drag: room to right margin = 208 - 8 = 200 -> max width = 620.
      fireEvent.pointerDown(screen.getByTestId("handle-right"), {
        pointerId: 1,
        clientX: 500,
        clientY: 300,
      });
      expect(screen.getByTestId("window")).toHaveAttribute("data-drag-dir", "right");
      expect(document.body.style.cursor).toBe("col-resize");

      fireEvent.pointerMove(document, { clientX: 600, clientY: 300 });
      expect(screen.getByTestId("window")).toHaveAttribute("data-width", "520");
      expect(screen.getByTestId("window")).toHaveAttribute("data-height", "500");

      // Dragging past the right margin clamps at 420 + 200 = 620.
      fireEvent.pointerMove(document, { clientX: 900, clientY: 300 });
      expect(screen.getByTestId("window")).toHaveAttribute("data-width", "620");

      fireEvent.pointerUp(document);
      expect(screen.getByTestId("window")).toHaveAttribute("data-drag-dir", "");
      expect(document.body.style.cursor).toBe("");

      // Top-right corner drag expands both width (rightward) and height (upward).
      act(() => {
        useChatStore.setState({ chatWidth: 420, chatHeight: 500, isExpanded: false });
      });
      fireEvent.pointerDown(screen.getByTestId("handle-top-right"), {
        pointerId: 2,
        clientX: 500,
        clientY: 400,
      });
      expect(screen.getByTestId("window")).toHaveAttribute("data-drag-dir", "top-right");
      expect(document.body.style.cursor).toBe("ne-resize");

      fireEvent.pointerMove(document, { clientX: 580, clientY: 310 });
      expect(screen.getByTestId("window")).toHaveAttribute("data-width", "500");
      expect(screen.getByTestId("window")).toHaveAttribute("data-height", "590");

      fireEvent.pointerUp(document);
      expect(document.body.style.cursor).toBe("");
    } finally {
      HTMLElement.prototype.setPointerCapture = originalSetPointerCapture;
    }
  });
});
