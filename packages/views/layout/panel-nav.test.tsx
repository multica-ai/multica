import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import {
  PanelBody,
  PanelDisclosure,
  PanelHeader,
  PanelScrollFadeContext,
  PanelStickyCollapse,
  keepCollapsedTargetInView,
  usePanelDisclosureSettled,
} from "./panel-nav";
import { PANEL_SURFACE_CLASS } from "./rail-styles";

// jsdom drops `mask-image`, so the fade stands in as a style it keeps.
const useScrollFadeMock = vi.hoisted(() =>
  vi.fn((..._args: unknown[]) => ({ opacity: 0.5 })),
);
vi.mock("@multica/ui/hooks/use-scroll-fade", () => ({
  useScrollFade: useScrollFadeMock,
}));

function scroller() {
  return screen.getByText("rows").parentElement!;
}

describe("PanelBody scroll fade", () => {
  it("applies the scroll fade by default", () => {
    render(
      <PanelBody>
        <span>rows</span>
      </PanelBody>,
    );
    expect(scroller()).toHaveStyle({ opacity: "0.5" });
  });

  it("drops the scroll fade when the context turns it off", () => {
    render(
      <PanelScrollFadeContext.Provider value={false}>
        <PanelBody>
          <span>rows</span>
        </PanelBody>
      </PanelScrollFadeContext.Provider>,
    );
    expect(scroller()).not.toHaveAttribute("style");
  });

  it("reserves a stable vertical scrollbar gutter and aligns PanelHeader trailing padding", () => {
    render(
      <>
        <PanelHeader title="Work">
          <button type="button">Add</button>
        </PanelHeader>
        <PanelBody>
          <span>rows</span>
        </PanelBody>
      </>,
    );
    expect(scroller()).toHaveClass("overflow-x-hidden", "overflow-y-auto", "scrollbar-gutter-panel", "after:h-4");
    expect(scroller()).not.toHaveClass("px-2");
    const header = screen.getByRole("heading", { name: "Work" }).closest("div")!.parentElement!;
    expect(header).toHaveClass("pe-panel-header");
  });
});

describe("PanelDisclosure", () => {
  afterEach(() => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
  });

  it("collapses and unmounts content after exit animation", async () => {
    const { rerender } = render(
      <PanelDisclosure open id="sec-1">
        <span>section body</span>
      </PanelDisclosure>,
    );
    expect(screen.getByText("section body")).toBeInTheDocument();

    rerender(
      <PanelDisclosure open={false} id="sec-1">
        <span>section body</span>
      </PanelDisclosure>,
    );
    await waitFor(() => expect(screen.queryByText("section body")).toBeNull());
  });

  it("clips only while animating, so a resting section keeps its rows' focus outlines", async () => {
    const { rerender } = render(
      <PanelDisclosure open id="sec-3">
        <span>clip body</span>
      </PanelDisclosure>,
    );
    const body = () => document.getElementById("sec-3")!;
    expect(body()).not.toHaveClass("overflow-hidden");
    expect(body().style.overflow).toBe("");

    rerender(
      <PanelDisclosure open={false} id="sec-3">
        <span>clip body</span>
      </PanelDisclosure>,
    );
    expect(body()).toHaveClass("overflow-hidden");
    await waitFor(() => expect(document.getElementById("sec-3")).toBeNull());

    rerender(
      <PanelDisclosure open id="sec-3">
        <span>clip body</span>
      </PanelDisclosure>,
    );
    expect(body()).toHaveClass("overflow-hidden");
    await waitFor(() => expect(body()).not.toHaveClass("overflow-hidden"));
    expect(body().style.overflow).toBe("");
  });

  it("drops overflow-hidden once settled when reopened mid-exit", async () => {
    const { rerender } = render(
      <PanelDisclosure open id="sec-4">
        <span>reopen body</span>
      </PanelDisclosure>,
    );
    const body = () => document.getElementById("sec-4")!;
    expect(body()).not.toHaveClass("overflow-hidden");

    rerender(
      <PanelDisclosure open={false} id="sec-4">
        <span>reopen body</span>
      </PanelDisclosure>,
    );
    expect(body()).toHaveClass("overflow-hidden");

    rerender(
      <PanelDisclosure open id="sec-4">
        <span>reopen body</span>
      </PanelDisclosure>,
    );
    expect(body()).toHaveClass("overflow-hidden");
    await waitFor(() => expect(body()).not.toHaveClass("overflow-hidden"));
    expect(body().style.overflow).toBe("");
  });

  it("unmounts immediately in the same frame when reduced motion is enabled", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    const { rerender } = render(
      <PanelDisclosure open id="sec-2">
        <span>reduced body</span>
      </PanelDisclosure>,
    );
    expect(screen.getByText("reduced body")).toBeInTheDocument();

    rerender(
      <PanelDisclosure open={false} id="sec-2">
        <span>reduced body</span>
      </PanelDisclosure>,
    );
    expect(screen.queryByText("reduced body")).toBeNull();
  });

  describe("usePanelDisclosureSettled", () => {
    function Probe() {
      return <span>{usePanelDisclosureSettled() ? "settled" : "opening"}</span>;
    }
    function Nested({ outer, inner }: { outer: boolean; inner: boolean }) {
      return (
        <PanelDisclosure open={outer}>
          <PanelDisclosure open={inner}>
            <Probe />
          </PanelDisclosure>
        </PanelDisclosure>
      );
    }

    it("is settled from the start in a section that mounts open", () => {
      render(<Nested outer inner />);
      expect(screen.getByText("settled")).toBeInTheDocument();
    });

    it.each([
      { name: "its own section", from: { outer: true, inner: false } },
      { name: "the section around it", from: { outer: false, inner: true } },
      { name: "both", from: { outer: false, inner: false } },
    ])("waits for $name to finish opening", async ({ from }) => {
      const { rerender } = render(<Nested {...from} />);
      rerender(<Nested outer inner />);
      expect(screen.getByText("opening")).toBeInTheDocument();
      expect(await screen.findByText("settled")).toBeInTheDocument();
    });

    it("waits again when reopened before the close finishes", async () => {
      const { rerender } = render(<Nested outer inner />);
      rerender(<Nested outer inner={false} />);
      rerender(<Nested outer inner />);
      expect(screen.getByText("opening")).toBeInTheDocument();
      expect(await screen.findByText("settled")).toBeInTheDocument();
    });

    it("is settled in the same frame under reduced motion, and stays so when motion returns", () => {
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
      const { rerender } = render(<Nested outer={false} inner={false} />);
      rerender(<Nested outer inner />);
      expect(screen.getByText("settled")).toBeInTheDocument();

      act(() => useAppearanceStore.setState({ ...DEFAULT_APPEARANCE }));
      expect(screen.getByText("settled")).toBeInTheDocument();
    });
  });
});

function mockRect(el: HTMLElement, rect: { top: number; bottom: number; height?: number }) {
  const height = rect.height ?? rect.bottom - rect.top;
  Object.defineProperty(el, "getBoundingClientRect", {
    configurable: true,
    value: () =>
      ({
        top: rect.top,
        bottom: rect.bottom,
        height,
        left: 0,
        right: 240,
        width: 240,
        x: 0,
        y: rect.top,
        toJSON: () => ({}),
      }) as DOMRect,
  });
}

describe("PanelStickyCollapse", () => {
  beforeEach(() => {
    useScrollFadeMock.mockClear();
  });

  it("renders plain in-flow container when collapsed (active=false)", () => {
    render(
      <PanelBody>
        <PanelStickyCollapse active={false}>
          <button type="button">Show 5 more...</button>
        </PanelStickyCollapse>
      </PanelBody>,
    );
    const btn = screen.getByRole("button", { name: "Show 5 more..." });
    const wrapper = btn.parentElement!;
    expect(wrapper).not.toHaveAttribute("data-slot", "panel-sticky-collapse");
    expect(wrapper.className).not.toContain("sticky");
    expect(wrapper.nextElementSibling).toBeNull();
  });

  it("matches PanelBody's classic-scrollbar end padding without hardcoded -mx-2/-mr-2 overflow", () => {
    const { rerender } = render(
      <PanelBody>
        <PanelStickyCollapse active>
          <button type="button">Show fewer</button>
        </PanelStickyCollapse>
      </PanelBody>,
    );
    const panelSticky = screen.getByRole("button", { name: "Show fewer" }).parentElement!;
    expect(panelSticky.className).not.toContain("-mx-2");
    expect(panelSticky.className).not.toContain("-mr-2");
    expect(panelSticky.className).toContain("--sb-gutter");

    rerender(
      <PanelBody>
        <PanelStickyCollapse active bleed="tree">
          <button type="button">Show less</button>
        </PanelStickyCollapse>
      </PanelBody>,
    );
    const treeSticky = screen.getByRole("button", { name: "Show less" }).parentElement!;
    expect(treeSticky.className).toContain("-ml-[9px]");
    expect(treeSticky.className).not.toContain("-mr-2");
    expect(treeSticky.className).toContain("--sb-gutter");
  });

  // jsdom has no IntersectionObserver; this one lets a test place the bar and
  // the list-end sentinel against a 0–400px scrollport and fire a callback
  // that carries entries for only some of them, as a real observer may.
  function stubIntersectionObserver() {
    const observers: { callback: IntersectionObserverCallback; targets: Set<Element> }[] = [];
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        private entry: { callback: IntersectionObserverCallback; targets: Set<Element> };
        constructor(callback: IntersectionObserverCallback) {
          this.entry = { callback, targets: new Set() };
          observers.push(this.entry);
        }
        observe(target: Element) {
          this.entry.targets.add(target);
        }
        unobserve(target: Element) {
          this.entry.targets.delete(target);
        }
        disconnect() {
          this.entry.targets.clear();
        }
      },
    );
    return (
      { bar, sentinel }: { bar: { el: HTMLElement; top: number }; sentinel: { el: HTMLElement; top: number } },
      notify: HTMLElement[] = [bar.el, sentinel.el],
    ) => {
      mockRect(bar.el.parentElement!, { top: 0, bottom: 400 });
      mockRect(bar.el, { top: bar.top, bottom: bar.top + 40 });
      mockRect(sentinel.el, { top: sentinel.top, bottom: sentinel.top });
      act(() => {
        for (const { callback, targets } of observers) {
          if (!targets.has(bar.el)) continue;
          callback(notify.map((target) => ({ target })) as unknown as IntersectionObserverEntry[], {} as IntersectionObserver);
        }
      });
    };
  }

  function renderActiveBar() {
    render(
      <PanelBody>
        <PanelStickyCollapse active>
          <button type="button">Show fewer</button>
        </PanelStickyCollapse>
      </PanelBody>,
    );
    const sticky = screen.getByRole("button", { name: "Show fewer" }).parentElement!;
    return { sticky, sentinel: sticky.nextElementSibling as HTMLElement };
  }

  it("stays in flow without border or scroll-fade suppression on a short list", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      report({ bar: { el: sticky, top: 180 }, sentinel: { el: sentinel, top: 220 } });

      expect(sticky).toHaveAttribute("data-stuck", "false");
      expect(sticky.className).toContain("border-transparent");
      expect(sticky.className).toContain("bg-transparent");
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: false });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("pins to bottom with opaque backdrop, hairline border, and suppresses end fade when overflowing", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      report({ bar: { el: sticky, top: 360 }, sentinel: { el: sentinel, top: 680 } });

      expect(sticky).toHaveAttribute("data-stuck", "true");
      expect(sticky.className).toContain("border-surface-border");
      expect(sticky.className).toContain(PANEL_SURFACE_CLASS);
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: true });

      // Scrolling to the list end restores natural flow and bottom scroll fade.
      report({ bar: { el: sticky, top: 360 }, sentinel: { el: sentinel, top: 400 } });
      expect(sticky).toHaveAttribute("data-stuck", "false");
      expect(sticky.className).toContain("border-transparent");
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: false });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("does not report stuck when the expanded section sits entirely below the viewport", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      report({ bar: { el: sticky, top: 450 }, sentinel: { el: sentinel, top: 490 } });
      expect(sticky).toHaveAttribute("data-stuck", "false");
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: false });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("does not report stuck once the list has scrolled past above the viewport", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      report({ bar: { el: sticky, top: -80 }, sentinel: { el: sentinel, top: -40 } });
      expect(sticky).toHaveAttribute("data-stuck", "false");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("pins after a jump that brings only the bar back into view", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      // Scrolled slowly past the whole list: bar and sentinel both above.
      report({ bar: { el: sticky, top: -80 }, sentinel: { el: sentinel, top: -40 } });
      expect(sticky).toHaveAttribute("data-stuck", "false");

      // "Show in sidebar" jumps back to an early row. The sentinel went from
      // above to below without crossing into view, so only the bar reports.
      report({ bar: { el: sticky, top: 360 }, sentinel: { el: sentinel, top: 680 } }, [sticky]);
      expect(sticky).toHaveAttribute("data-stuck", "true");
      expect(sticky.className).toContain(PANEL_SURFACE_CLASS);
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: true });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("pins when the bar's top first touches the scrollport's bottom edge", () => {
    const report = stubIntersectionObserver();
    try {
      const { sticky, sentinel } = renderActiveBar();
      report({ bar: { el: sticky, top: 450 }, sentinel: { el: sentinel, top: 720 } });
      expect(sticky).toHaveAttribute("data-stuck", "false");

      // Edge-adjacent is the observer's last word until the bar leaves again.
      report({ bar: { el: sticky, top: 400 }, sentinel: { el: sentinel, top: 680 } }, [sticky]);
      expect(sticky).toHaveAttribute("data-stuck", "true");
      expect(useScrollFadeMock).toHaveBeenLastCalledWith(expect.anything(), 24, "vertical", { suppressEnd: true });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("pulls scroll position back when collapsing while scrolled below the list head", () => {
    function Harness() {
      const [expanded, setExpanded] = useState(true);
      return (
        <PanelBody>
          <PanelStickyCollapse active={expanded}>
            <button type="button" onClick={() => setExpanded(false)}>
              {expanded ? "Show fewer" : "Show 10 more..."}
            </button>
          </PanelStickyCollapse>
        </PanelBody>
      );
    }

    render(<Harness />);
    const btn = screen.getByRole("button", { name: "Show fewer" });
    const sticky = btn.parentElement!;
    const scrollerEl = sticky.parentElement!;

    scrollerEl.scrollTop = 900;
    mockRect(scrollerEl, { top: 0, bottom: 400 });
    mockRect(sticky, { top: -500, bottom: -460 });

    fireEvent.click(btn);
    expect(screen.getByRole("button", { name: "Show 10 more..." })).toBeInTheDocument();
    // nextTop = 900 + (-460 - 400) + 16 = 56
    expect(scrollerEl.scrollTop).toBe(56);
  });

  it("keeps scroll position unchanged in keepCollapsedTargetInView when target is already visible", () => {
    const scrollerEl = document.createElement("div");
    const targetEl = document.createElement("div");
    scrollerEl.scrollTop = 120;
    mockRect(scrollerEl, { top: 0, bottom: 400 });
    mockRect(targetEl, { top: 80, bottom: 120 });

    keepCollapsedTargetInView(scrollerEl, targetEl);
    expect(scrollerEl.scrollTop).toBe(120);
  });

  it("brings a target below the scrollport back up only when asked for both edges", () => {
    const scrollerEl = document.createElement("div");
    const targetEl = document.createElement("div");
    scrollerEl.scrollTop = 100;
    mockRect(scrollerEl, { top: 0, bottom: 400 });
    mockRect(targetEl, { top: 450, bottom: 490 });

    keepCollapsedTargetInView(scrollerEl, targetEl, "above");
    expect(scrollerEl.scrollTop).toBe(100);

    keepCollapsedTargetInView(scrollerEl, targetEl);
    // nextTop = 100 + (490 - 400) + 16 = 206
    expect(scrollerEl.scrollTop).toBe(206);
  });

  function CollapseHarness() {
    const [expanded, setExpanded] = useState(true);
    return (
      <PanelBody>
        <div data-testid="list-parent">
          <PanelStickyCollapse active={expanded}>
            <button type="button" onClick={() => setExpanded(!expanded)}>
              {expanded ? "Show fewer" : "Show 10 more..."}
            </button>
          </PanelStickyCollapse>
        </div>
      </PanelBody>
    );
  }

  it("keeps the same toggle button, and its focus, across collapse and expand", () => {
    render(<CollapseHarness />);
    const btn = screen.getByRole("button", { name: "Show fewer" });
    btn.focus();

    fireEvent.click(btn);
    expect(screen.getByRole("button", { name: "Show 10 more..." })).toBe(btn);
    expect(btn.parentElement).not.toHaveAttribute("data-slot");
    expect(document.activeElement).toBe(btn);

    fireEvent.click(btn);
    expect(screen.getByRole("button", { name: "Show fewer" })).toBe(btn);
    expect(btn.parentElement).toHaveAttribute("data-slot", "panel-sticky-collapse");
    expect(document.activeElement).toBe(btn);
  });

  it("scrolls down to a collapsed target left below the scrollport once exiting rows are done", () => {
    vi.useFakeTimers();
    try {
      render(<CollapseHarness />);
      const btn = screen.getByRole("button", { name: "Show fewer" });
      const scrollerEl = screen.getByTestId("list-parent").parentElement!;
      scrollerEl.scrollTop = 100;
      mockRect(scrollerEl, { top: 0, bottom: 400 });
      // A 20-row preview collapsed from near its head still ends below the panel.
      mockRect(btn.parentElement!, { top: 450, bottom: 490 });

      fireEvent.click(btn);
      // Exiting rows may still hold the target low, so nothing moves yet.
      expect(scrollerEl.scrollTop).toBe(100);

      act(() => {
        vi.advanceTimersByTime(300);
      });
      expect(scrollerEl.scrollTop).toBe(206);
    } finally {
      vi.useRealTimers();
    }
  });

  it("leaves the scroll alone after collapse once the user scrolls with the keyboard", () => {
    vi.useFakeTimers();
    try {
      render(<CollapseHarness />);
      const btn = screen.getByRole("button", { name: "Show fewer" });
      const scrollerEl = screen.getByTestId("list-parent").parentElement!;
      scrollerEl.scrollTop = 100;
      mockRect(scrollerEl, { top: 0, bottom: 400 });
      mockRect(btn.parentElement!, { top: 450, bottom: 490 });

      fireEvent.click(btn);
      fireEvent.keyDown(btn, { key: "PageDown" });
      scrollerEl.scrollTop = 500;
      act(() => {
        vi.advanceTimersByTime(300);
      });
      expect(scrollerEl.scrollTop).toBe(500);
    } finally {
      vi.useRealTimers();
    }
  });

  it("follows animated parent shrink after collapse and stops on user wheel input", () => {
    const observers: { callback: ResizeObserverCallback; targets: Set<Element> }[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        private entry: { callback: ResizeObserverCallback; targets: Set<Element> };
        constructor(callback: ResizeObserverCallback) {
          this.entry = { callback, targets: new Set() };
          observers.push(this.entry);
        }
        observe(target: Element) {
          this.entry.targets.add(target);
        }
        unobserve(target: Element) {
          this.entry.targets.delete(target);
        }
        disconnect() {
          this.entry.targets.clear();
        }
      },
    );

    try {
      function Harness() {
        const [expanded, setExpanded] = useState(true);
        return (
          <PanelBody>
            <div data-testid="animated-parent">
              <PanelStickyCollapse active={expanded}>
                <button type="button" onClick={() => setExpanded(false)}>
                  {expanded ? "Show fewer" : "Show 10 more..."}
                </button>
              </PanelStickyCollapse>
            </div>
          </PanelBody>
        );
      }

      render(<Harness />);
      const btn = screen.getByRole("button", { name: "Show fewer" });
      const parent = screen.getByTestId("animated-parent");
      const scrollerEl = parent.parentElement!;

      scrollerEl.scrollTop = 900;
      mockRect(scrollerEl, { top: 0, bottom: 400 });
      // Exiting rows are still at full height right when collapse starts.
      mockRect(btn.parentElement!, { top: 450, bottom: 490 });

      fireEvent.click(btn);
      expect(scrollerEl.scrollTop).toBe(900);

      // Simulate exiting rows shrinking so the collapsed button rises above scrollport.
      const collapsedWrapper = screen.getByRole("button", { name: "Show 10 more..." }).parentElement!;
      mockRect(collapsedWrapper, { top: -500, bottom: -460 });
      act(() => {
        for (const { callback, targets } of observers) {
          if (targets.has(parent)) callback([], {} as ResizeObserver);
        }
      });
      expect(scrollerEl.scrollTop).toBe(56);

      // User wheel input cancels further resize tracking.
      fireEvent.wheel(scrollerEl);
      scrollerEl.scrollTop = 300;
      act(() => {
        for (const { callback, targets } of observers) {
          if (targets.has(parent)) callback([], {} as ResizeObserver);
        }
      });
      expect(scrollerEl.scrollTop).toBe(300);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
