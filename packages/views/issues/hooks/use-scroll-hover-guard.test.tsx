import { useState } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useScrollHoverGuard } from "./use-scroll-hover-guard";

function Harness() {
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null);
  useScrollHoverGuard(scroller);
  return (
    <div>
      <div data-testid="scroller" ref={setScroller}>
        <button type="button">inside</button>
      </div>
      <button type="button">outside</button>
    </div>
  );
}

const hover = (el: Element, type = "pointerover") => fireEvent(el, new Event(type, { bubbles: true }));

describe("useScrollHoverGuard", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("drops scroll-generated hover events inside the scroller while scrolling", () => {
    vi.useFakeTimers();
    render(<Harness />);
    const scroller = screen.getByTestId("scroller");
    const inside = screen.getByText("inside");
    const outside = screen.getByText("outside");
    const onHover = vi.fn();
    const onClick = vi.fn();
    document.addEventListener("pointerover", onHover);
    document.addEventListener("mouseover", onHover);
    document.addEventListener("click", onClick);

    try {
      // Not scrolling: hover events pass through.
      hover(inside);
      expect(onHover).toHaveBeenCalledTimes(1);

      fireEvent.wheel(scroller);
      hover(inside, "pointerover");
      hover(inside, "mouseover");
      expect(onHover).toHaveBeenCalledTimes(1);

      // Unrelated elements and clicks keep propagating while scrolling.
      hover(outside);
      expect(onHover).toHaveBeenCalledTimes(2);
      fireEvent.click(inside);
      expect(onClick).toHaveBeenCalledTimes(1);

      // The idle window expires and hover events pass again.
      act(() => {
        vi.advanceTimersByTime(150);
      });
      hover(inside);
      expect(onHover).toHaveBeenCalledTimes(3);
    } finally {
      document.removeEventListener("pointerover", onHover);
      document.removeEventListener("mouseover", onHover);
      document.removeEventListener("click", onClick);
    }
  });

  it("arms on touch and scroll events and keeps the window alive across a burst", () => {
    vi.useFakeTimers();
    render(<Harness />);
    const scroller = screen.getByTestId("scroller");
    const inside = screen.getByText("inside");
    const onHover = vi.fn();
    document.addEventListener("pointerover", onHover);

    try {
      fireEvent.touchMove(scroller);
      hover(inside);
      expect(onHover).not.toHaveBeenCalled();

      act(() => {
        vi.advanceTimersByTime(100);
      });
      fireEvent.scroll(scroller);
      act(() => {
        vi.advanceTimersByTime(100);
      });
      hover(inside);
      expect(onHover).not.toHaveBeenCalled();

      act(() => {
        vi.advanceTimersByTime(50);
      });
      hover(inside);
      expect(onHover).toHaveBeenCalledTimes(1);
    } finally {
      document.removeEventListener("pointerover", onHover);
    }
  });

  it("removes its listeners on unmount", () => {
    vi.useFakeTimers();
    const host = document.createElement("div");
    const scroller = document.createElement("div");
    const inside = document.createElement("button");
    scroller.appendChild(inside);
    host.appendChild(scroller);
    document.body.appendChild(host);
    const onHover = vi.fn();
    document.addEventListener("pointerover", onHover);

    function GuardOnly({ el }: { el: HTMLElement }) {
      useScrollHoverGuard(el);
      return null;
    }

    try {
      const { unmount } = render(<GuardOnly el={scroller} />);
      fireEvent.wheel(scroller);
      hover(inside);
      expect(onHover).not.toHaveBeenCalled();

      unmount();
      hover(inside);
      expect(onHover).toHaveBeenCalledTimes(1);
    } finally {
      document.removeEventListener("pointerover", onHover);
      host.remove();
    }
  });
});
