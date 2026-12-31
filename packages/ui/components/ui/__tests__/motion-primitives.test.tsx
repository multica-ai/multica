import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import { AnimatedHeight } from "../animated-height";
import { buttonVariants } from "../button";
import { Checkbox } from "../checkbox";
import { Progress } from "../progress";
import { ProgressRing } from "../progress-ring";
import { Sheet, SheetContent, SheetTitle } from "../sheet";
import { Slider } from "../slider";
import { Switch } from "../switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "../tabs";
import { toggleVariants } from "../toggle";

afterEach(cleanup);

function slotClasses(slot: string): string[] {
  const el = document.querySelector(`[data-slot='${slot}']`);
  expect(el, `missing [data-slot='${slot}']`).not.toBeNull();
  return (el?.getAttribute("class") ?? "").split(/\s+/);
}

describe("P0 motion & tactile UI primitives", () => {
  it("gives SheetContent and SheetOverlay shorter exit transitions with UI_EASE_IN", () => {
    render(
      <Sheet open>
        <SheetContent>
          <SheetTitle>Details</SheetTitle>
        </SheetContent>
      </Sheet>,
    );

    const overlay = slotClasses("sheet-overlay");
    expect(overlay).toContain("duration-150");
    expect(overlay).toContain("data-ending-style:duration-100");
    expect(overlay).toContain("data-ending-style:ease-ui-in");

    const content = slotClasses("sheet-content");
    expect(content).toContain("duration-200");
    expect(content).toContain("ease-ui-out");
    expect(content).toContain("data-ending-style:duration-150");
    expect(content).toContain("data-ending-style:ease-ui-in");
  });

  it("pairs Switch, Checkbox, Button, Toggle, Slider, Progress, and TabsContent with explicit curves and motion-reduce guards", () => {
    render(
      <>
        <Switch aria-label="Enable" />
        <Checkbox aria-label="Select" />
        <Slider aria-label="Volume" defaultValue={[40]} />
        <Progress value={60} />
        <Tabs defaultValue="a">
          <TabsList>
            <TabsTrigger value="a">A</TabsTrigger>
          </TabsList>
          <TabsContent value="a">Panel A</TabsContent>
        </Tabs>
      </>,
    );

    const sw = slotClasses("switch");
    expect(sw).not.toContain("transition-all");
    expect(sw).toContain("motion-reduce:transition-none");

    const swThumb = slotClasses("switch-thumb");
    expect(swThumb).toContain("transition-[translate,scale,background-color]");
    expect(swThumb).toContain("group-data-disabled/switch:scale-100");
    expect(swThumb).toContain("motion-reduce:transition-none");

    const checkbox = slotClasses("checkbox");
    expect(checkbox).toContain("active:not-data-disabled:scale-90");
    expect(checkbox).toContain("motion-reduce:transition-none");

    const btn = buttonVariants().split(/\s+/);
    expect(btn).toContain("active:not-aria-[haspopup]:not-aria-disabled:scale-[0.98]");
    expect(btn).toContain("motion-reduce:transition-none");

    const toggle = toggleVariants().split(/\s+/);
    expect(toggle).not.toContain("transition-all");
    expect(toggle).toContain("active:scale-[0.97]");
    expect(toggle).toContain("motion-reduce:transition-none");

    const sliderThumb = slotClasses("slider-thumb");
    expect(sliderThumb).toContain("hover:scale-110");
    expect(sliderThumb).toContain("motion-reduce:transition-none");

    const progressIndicator = slotClasses("progress-indicator");
    expect(progressIndicator).toContain("transition-[width]");
    expect(progressIndicator).toContain("motion-reduce:transition-none");

    const tabsContent = slotClasses("tabs-content");
    expect(tabsContent).toContain("animate-in");
    expect(tabsContent).toContain("fade-in-0");
    expect(tabsContent).toContain("motion-reduce:animate-none");
  });

  it("renders ProgressRing with smooth stroke-dashoffset transition and completion tint", () => {
    const { rerender } = render(<ProgressRing done={1} total={4} />);
    const svg = document.querySelector("[data-slot='progress-ring']");
    expect(svg).not.toBeNull();
    expect(svg?.getAttribute("class")).toContain("text-primary");
    const arc = svg?.querySelectorAll("circle")[1];
    expect(arc?.getAttribute("class")).toContain("transition-[stroke-dashoffset]");
    expect(arc?.getAttribute("class")).toContain("motion-reduce:transition-none");

    rerender(<ProgressRing done={4} total={4} />);
    expect(svg?.getAttribute("class")).toContain("text-info");

    rerender(<ProgressRing done={2} total={4} animated={false} />);
    expect(svg?.getAttribute("class")).not.toContain("transition-colors");
    expect(arc?.getAttribute("class")).toBeNull();
  });

  it("renders AnimatedHeight synchronously without animation under ReducedMotionProvider", () => {
    render(
      <ReducedMotionProvider value>
        <AnimatedHeight data-testid="ah">
          <p>Step body</p>
        </AnimatedHeight>
      </ReducedMotionProvider>,
    );
    const el = screen.getByTestId("ah");
    expect(el).toHaveAttribute("data-slot", "animated-height");
    expect(el).toHaveTextContent("Step body");
  });

  it("keeps AnimatedHeight at auto on initial mount and restores auto after resize so popovers never jitter", async () => {
    let observerCb: ResizeObserverCallback | null = null;
    const OriginalRO = globalThis.ResizeObserver;
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        observerCb = cb;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal("ResizeObserver", MockResizeObserver);

    try {
      render(
        <AnimatedHeight data-testid="ah-mount" duration={0.01}>
          <p>Content</p>
        </AnimatedHeight>,
      );
      const el = screen.getByTestId("ah-mount");
      const inner = el.firstElementChild as HTMLElement;

      // Initial mount observation must NOT pin height or toggle overflow.
      act(() => {
        observerCb?.(
          [{ target: inner, borderBoxSize: [{ blockSize: 292.4, inlineSize: 370 }] } as unknown as ResizeObserverEntry],
          {} as ResizeObserver,
        );
      });
      expect(el.style.height).toBe("");
      expect(el.style.overflow).toBe("");

      // Actual resize animates with overflow clipped, then returns to auto at rest.
      act(() => {
        observerCb?.(
          [{ target: inner, borderBoxSize: [{ blockSize: 340.6, inlineSize: 370 }] } as unknown as ResizeObserverEntry],
          {} as ResizeObserver,
        );
      });
      expect(el.style.overflow).toBe("hidden");

      await act(async () => {
        globalThis.flushRaf();
        await new Promise((r) => setTimeout(r, 30));
        globalThis.flushRaf();
        await new Promise((r) => setTimeout(r, 30));
        globalThis.flushRaf();
      });
      expect(el.style.height).toBe("");
      expect(el.style.overflow).toBe("");
    } finally {
      vi.stubGlobal("ResizeObserver", OriginalRO);
    }
  });
});
