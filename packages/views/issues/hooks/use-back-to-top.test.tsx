import { useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useBackToTop } from "./use-back-to-top";

let rafCallbacks: FrameRequestCallback[] = [];

function flushFrame() {
  act(() => {
    const callbacks = rafCallbacks;
    rafCallbacks = [];
    callbacks.forEach((cb) => cb(0));
  });
}

// jsdom has no layout: give the scroller fixed metrics and clamp scrollTop
// like a browser would (mirrors use-jump-to-latest.test).
function defineMetrics(el: HTMLElement, metrics: { scrollHeight: number; clientHeight: number }) {
  let top = 0;
  Object.defineProperty(el, "clientHeight", { configurable: true, get: () => metrics.clientHeight });
  Object.defineProperty(el, "scrollHeight", { configurable: true, get: () => metrics.scrollHeight });
  Object.defineProperty(el, "scrollTop", {
    configurable: true,
    get: () => top,
    set: (v: number) => {
      top = Math.max(0, Math.min(v, metrics.scrollHeight - metrics.clientHeight));
    },
  });
}

function Harness({ metrics }: { metrics: { scrollHeight: number; clientHeight: number } }) {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const { visible, animateEnter, toTop } = useBackToTop(el);
  return (
    <div
      data-testid="scroller"
      data-animate-enter={animateEnter}
      ref={(node) => {
        if (node && node !== el) {
          defineMetrics(node, metrics);
          setEl(node);
        }
      }}
    >
      {visible && <button onClick={toTop}>top</button>}
    </div>
  );
}

function scrollTo(scroller: HTMLElement, top: number) {
  scroller.scrollTop = top;
  fireEvent.scroll(scroller);
  flushFrame();
}

const topButton = () => screen.queryByRole("button", { name: "top" });

beforeEach(() => {
  rafCallbacks = [];
  vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
    rafCallbacks.push(cb);
    return rafCallbacks.length;
  });
  vi.stubGlobal("cancelAnimationFrame", () => {});
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("useBackToTop", () => {
  it("shows only once the reader is more than one viewport below the top", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");
    expect(topButton()).toBeNull();

    scrollTo(scroller, 500); // exactly one viewport — still beside the top
    expect(topButton()).toBeNull();

    scrollTo(scroller, 501);
    expect(topButton()).toBeTruthy();
  });

  it("once shown, stays until the reader is within half a viewport of the top", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");

    scrollTo(scroller, 600);
    expect(topButton()).toBeTruthy();

    scrollTo(scroller, 300); // past the half-viewport threshold, under one
    expect(topButton()).toBeTruthy();

    scrollTo(scroller, 250);
    expect(topButton()).toBeNull();
  });

  it("stays visible all the way at the bottom of the page", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");

    scrollTo(scroller, 3500);
    expect(topButton()).toBeTruthy();
  });

  it("appears when the view opens restored deep in the timeline", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");

    scrollTo(scroller, 2000);
    expect(topButton()).toBeTruthy();
  });

  it("stays hidden for a timeline shorter than two viewports", () => {
    render(<Harness metrics={{ scrollHeight: 900, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");

    scrollTo(scroller, 400); // the whole scrollable extent
    expect(topButton()).toBeNull();
  });

  it("scrolls to the top on activation and stays there while late content lands", () => {
    const metrics = { scrollHeight: 4000, clientHeight: 500 };
    render(<Harness metrics={metrics} />);
    const scroller = screen.getByTestId("scroller");
    scrollTo(scroller, 2000);

    fireEvent.click(screen.getByRole("button", { name: "top" }));
    expect(scroller.scrollTop).toBe(0);

    // The jump's scrollTop write fires a scroll event in the browser;
    // jsdom needs it supplied, and the button leaves with it.
    fireEvent.scroll(scroller);
    flushFrame();

    // Head rows measured taller than estimated — the top must not move.
    metrics.scrollHeight = 4600;
    flushFrame();
    flushFrame();
    expect(scroller.scrollTop).toBe(0);
    expect(topButton()).toBeNull();
  });

  it("leaves the reader's scroll alone until they jump", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");

    scrollTo(scroller, 1200);
    expect(scroller.scrollTop).toBe(1200);
  });

  it("suppresses entrance animation on initial mount measurement and enables it after user interaction", () => {
    render(<Harness metrics={{ scrollHeight: 4000, clientHeight: 500 }} />);
    const scroller = screen.getByTestId("scroller");
    scrollTo(scroller, 2000);
    expect(topButton()).toBeTruthy();
    expect(scroller.dataset.animateEnter).toBe("false");

    // The reader scrolls back to the top, then away from it again.
    fireEvent.wheel(scroller);
    scrollTo(scroller, 0);
    expect(topButton()).toBeNull();

    scrollTo(scroller, 2000);
    expect(topButton()).toBeTruthy();
    expect(scroller.dataset.animateEnter).toBe("true");
  });
});
