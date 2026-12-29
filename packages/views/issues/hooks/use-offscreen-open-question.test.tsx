import { memo, useCallback, useLayoutEffect, useRef } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import {
  OpenQuestionVisibilityProvider,
  useOffscreenOpenQuestion,
  useOpenQuestionCardRegistry,
  useRegisterOpenQuestionCard,
  useTimelineRangeChannel,
  type OpenQuestionCardRegistry,
  type TimelineRangeSubscription,
  type TimelineVisibleRange,
} from "./use-offscreen-open-question";

type ObserverCallback = IntersectionObserverCallback;

class FakeIntersectionObserver implements IntersectionObserver {
  readonly root: Element | Document | null;
  readonly rootMargin: string = "0px";
  readonly scrollMargin = "0px";
  readonly thresholds: readonly number[];
  readonly observed = new Set<Element>();
  private readonly callback: ObserverCallback;

  constructor(callback: ObserverCallback, options?: IntersectionObserverInit) {
    this.callback = callback;
    this.root = options?.root ?? null;
    this.rootMargin = options?.rootMargin ?? "0px";
    this.thresholds = Array.isArray(options?.threshold)
      ? options.threshold
      : options?.threshold !== undefined
        ? [options.threshold]
        : [0];
    FakeIntersectionObserver.instances.push(this);
  }

  observe(target: Element) {
    this.observed.add(target);
  }

  unobserve(target: Element) {
    this.observed.delete(target);
  }

  disconnect() {
    this.observed.clear();
  }

  takeRecords(): IntersectionObserverEntry[] {
    return [];
  }

  emit(target: Element, isIntersecting: boolean, rect: { top: number; bottom: number }, rootRect = { top: 0, bottom: 600 }) {
    const overlap = Math.max(0, Math.min(rect.bottom, rootRect.bottom) - Math.max(rect.top, rootRect.top));
    const entry = {
      target,
      isIntersecting,
      intersectionRatio: isIntersecting ? 1 : 0,
      boundingClientRect: { top: rect.top, bottom: rect.bottom, height: rect.bottom - rect.top } as DOMRectReadOnly,
      rootBounds: { top: rootRect.top, bottom: rootRect.bottom, height: rootRect.bottom - rootRect.top } as DOMRectReadOnly,
      intersectionRect: { height: isIntersecting ? overlap : 0 } as DOMRectReadOnly,
      time: 0,
    } as IntersectionObserverEntry;
    this.callback([entry], this);
  }

  static instances: FakeIntersectionObserver[] = [];
}

function makeQuestion(id: string): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "agent",
    actor_id: "agent-1",
    actor_name: "Lambda",
    content: "question",
    created_at: "2026-12-21T16:00:00Z",
    question: {
      questions: [{ id: "q", type: "single", title: "Pick one", allow_other: true, options: [{ id: "a", label: "A" }, { id: "b", label: "B" }] }],
    },
  };
}

function setRect(el: HTMLElement, top: number, bottom: number) {
  Object.defineProperty(el, "getBoundingClientRect", {
    configurable: true,
    value: () => ({
      top,
      bottom,
      left: 0,
      right: 400,
      width: 400,
      height: bottom - top,
      x: 0,
      y: top,
      toJSON: () => ({}),
    }),
  });
}

function MockCard({ id, top, bottom }: { id: string; top: number; bottom: number }) {
  const register = useRegisterOpenQuestionCard(id);
  const nodeRef = useRef<HTMLDivElement | null>(null);
  const rectRef = useRef({ top, bottom });
  useLayoutEffect(() => {
    rectRef.current = { top, bottom };
    if (nodeRef.current) setRect(nodeRef.current, top, bottom);
  }, [top, bottom]);
  const handleRef = useCallback(
    (node: HTMLDivElement | null) => {
      nodeRef.current = node;
      if (node) setRect(node, rectRef.current.top, rectRef.current.bottom);
      register(node);
    },
    [register],
  );
  return <div data-testid={`card-${id}`} ref={handleRef} />;
}

function Harness({
  issueId = "issue-1",
  openQuestions,
  scrollContainerEl,
  occludingBottomEl = null,
  targetRowIndex,
  visibleRange,
  timelineItemCount = 5,
  enabled = true,
  mountedCards = [],
}: {
  issueId?: string;
  openQuestions: TimelineEntry[];
  scrollContainerEl: HTMLElement | null;
  occludingBottomEl?: HTMLElement | null;
  targetRowIndex: number;
  visibleRange: { startIndex: number; endIndex: number } | null;
  timelineItemCount?: number;
  enabled?: boolean;
  mountedCards?: { id: string; top: number; bottom: number }[];
}) {
  const state = useOffscreenOpenQuestion({
    issueId,
    openQuestions,
    scrollContainerEl,
    occludingBottomEl,
    targetRowIndex,
    visibleRange,
    timelineItemCount,
    enabled,
  });

  return (
    <OpenQuestionVisibilityProvider value={state.registerCard}>
      <div
        data-testid="state"
        data-visible={String(state.visible)}
        data-direction={state.direction}
        data-count={String(state.count)}
        data-target={state.target?.id ?? ""}
        data-animate-enter={String(state.animateEnter)}
      />
      {mountedCards.map((c) => (
        <MockCard key={c.id} id={c.id} top={c.top} bottom={c.bottom} />
      ))}
    </OpenQuestionVisibilityProvider>
  );
}

describe("useOffscreenOpenQuestion", () => {
  const originalIO = globalThis.IntersectionObserver;
  let scroller: HTMLDivElement;

  beforeEach(() => {
    FakeIntersectionObserver.instances = [];
    globalThis.IntersectionObserver = FakeIntersectionObserver as unknown as typeof IntersectionObserver;
    scroller = document.createElement("div");
    setRect(scroller, 0, 600);
    document.body.appendChild(scroller);
  });

  afterEach(() => {
    cleanup();
    scroller.remove();
    globalThis.IntersectionObserver = originalIO;
  });

  it("stays hidden until Virtuoso reports its initial range, preventing a first-frame flash", () => {
    const q1 = makeQuestion("q-1");
    const { rerender } = render(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={0}
        visibleRange={null}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("false");

    // Once Virtuoso settles with the card mounted inside the viewport, stay hidden.
    rerender(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={0}
        visibleRange={{ startIndex: 0, endIndex: 2 }}
        mountedCards={[{ id: "q-1", top: 100, bottom: 320 }]}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("false");
  });

  it("shows with the right direction when the open question card scrolls out of view and hides when it returns", () => {
    const q1 = makeQuestion("q-1");
    render(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={0}
        visibleRange={{ startIndex: 0, endIndex: 2 }}
        mountedCards={[{ id: "q-1", top: 100, bottom: 320 }]}
      />,
    );
    const state = screen.getByTestId("state");
    const card = screen.getByTestId("card-q-1");
    expect(state.getAttribute("data-visible")).toBe("false");
    expect(state.getAttribute("data-animate-enter")).toBe("false");

    // User scrolls: animateEnter becomes true before the card leaves the viewport.
    fireEvent.wheel(scroller);
    expect(state.getAttribute("data-animate-enter")).toBe("true");

    const observer = FakeIntersectionObserver.instances.at(-1)!;
    act(() => {
      setRect(card, -240, -20);
      observer.emit(card, false, { top: -240, bottom: -20 });
    });
    expect(state.getAttribute("data-visible")).toBe("true");
    expect(state.getAttribute("data-direction")).toBe("above");

    act(() => {
      setRect(card, 40, 260);
      observer.emit(card, true, { top: 40, bottom: 260 });
    });
    expect(state.getAttribute("data-visible")).toBe("false");

    act(() => {
      setRect(card, 680, 900);
      observer.emit(card, false, { top: 680, bottom: 900 });
    });
    expect(state.getAttribute("data-visible")).toBe("true");
    expect(state.getAttribute("data-direction")).toBe("below");
  });

  it("uses Virtuoso row range for virtualized offscreen questions and shows when hidden by a filter", () => {
    const q1 = makeQuestion("q-1");
    const { rerender } = render(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={10}
        visibleRange={{ startIndex: 0, endIndex: 4 }}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("true");
    expect(screen.getByTestId("state").getAttribute("data-direction")).toBe("below");
    expect(screen.getByTestId("state").getAttribute("data-animate-enter")).toBe("false");

    rerender(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={1}
        visibleRange={{ startIndex: 5, endIndex: 9 }}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("true");
    expect(screen.getByTestId("state").getAttribute("data-direction")).toBe("above");

    // Activity-only filter hides all rows (timelineItemCount = 0, visibleRange = null).
    rerender(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={-1}
        visibleRange={null}
        timelineItemCount={0}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("true");
  });

  it("stays hidden while a second open question is on screen, then surfaces the remaining offscreen one once dismissed", () => {
    const q1 = makeQuestion("q-1");
    const q2 = makeQuestion("q-2");
    const { rerender } = render(
      <Harness
        openQuestions={[q1, q2]}
        scrollContainerEl={scroller}
        targetRowIndex={0}
        visibleRange={{ startIndex: 4, endIndex: 6 }}
        mountedCards={[{ id: "q-2", top: 120, bottom: 340 }]}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("false");

    // User dismisses q-2; q-1 is still open and above the viewport.
    rerender(
      <Harness
        openQuestions={[q1]}
        scrollContainerEl={scroller}
        targetRowIndex={0}
        visibleRange={{ startIndex: 4, endIndex: 6 }}
        mountedCards={[]}
      />,
    );
    expect(screen.getByTestId("state").getAttribute("data-visible")).toBe("true");
    expect(screen.getByTestId("state").getAttribute("data-target")).toBe("q-1");
    expect(screen.getByTestId("state").getAttribute("data-direction")).toBe("above");
  });

  it("deducts sticky composer occlusion from both initial measurement and IntersectionObserver rootMargin", () => {
    const originalRO = globalThis.ResizeObserver;
    const resizeCallbacks: ResizeObserverCallback[] = [];
    class FakeResizeObserver implements ResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        resizeCallbacks.push(cb);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    globalThis.ResizeObserver = FakeResizeObserver as unknown as typeof ResizeObserver;

    const composer = document.createElement("div");
    setRect(scroller, 0, 768);
    setRect(composer, 677, 768);
    document.body.appendChild(composer);

    try {
      const q1 = makeQuestion("q-1");
      // Card sits at y=707..914: inside scroller (0..768), but completely hidden behind sticky composer (677..768).
      render(
        <Harness
          openQuestions={[q1]}
          scrollContainerEl={scroller}
          occludingBottomEl={composer}
          targetRowIndex={0}
          visibleRange={{ startIndex: 0, endIndex: 1 }}
          mountedCards={[{ id: "q-1", top: 707, bottom: 914 }]}
        />,
      );

      const state = screen.getByTestId("state");
      const card = screen.getByTestId("card-q-1");
      const observer = FakeIntersectionObserver.instances.at(-1)!;
      expect(observer.rootMargin).toBe("0px 0px -91px 0px");
      expect(state.getAttribute("data-visible")).toBe("true");
      expect(state.getAttribute("data-direction")).toBe("below");

      // Only 15px peeks above the composer (below the 15% visibility threshold): pill stays visible pointing below.
      act(() => {
        setRect(card, 662, 869);
        observer.emit(card, true, { top: 662, bottom: 869 }, { top: 0, bottom: 677 });
      });
      expect(state.getAttribute("data-visible")).toBe("true");
      expect(state.getAttribute("data-direction")).toBe("below");

      // Scroll the card above the sticky composer: pill hides.
      act(() => {
        setRect(card, 400, 607);
        observer.emit(card, true, { top: 400, bottom: 607 }, { top: 0, bottom: 677 });
      });
      expect(state.getAttribute("data-visible")).toBe("false");

      // Sticky composer grows taller (500..768), occluding a card positioned at 520..727.
      act(() => {
        setRect(card, 520, 727);
        setRect(composer, 500, 768);
        for (const cb of resizeCallbacks) cb([], {} as ResizeObserver);
      });
      const updatedObserver = FakeIntersectionObserver.instances.at(-1)!;
      expect(updatedObserver.rootMargin).toBe("0px 0px -268px 0px");
      expect(state.getAttribute("data-visible")).toBe("true");
      expect(state.getAttribute("data-direction")).toBe("below");
    } finally {
      composer.remove();
      globalThis.ResizeObserver = originalRO;
    }
  });

  it("isolates Virtuoso range updates behind useTimelineRangeChannel without re-rendering the host or idle subscribers", () => {
    let hostRenders = 0;
    let slotRenders = 0;
    let latestReportRange: ((range: TimelineVisibleRange) => void) | null = null;

    const IsolatedSlot = memo(function IsolatedSlot({
      issueId,
      openQuestions,
      scrollContainerEl,
      targetRowIndex,
      timelineItemCount,
      visibleRangeSubscription,
      cardRegistry,
    }: {
      issueId: string;
      openQuestions: TimelineEntry[];
      scrollContainerEl: HTMLElement | null;
      targetRowIndex: number;
      timelineItemCount: number;
      visibleRangeSubscription: TimelineRangeSubscription;
      cardRegistry: OpenQuestionCardRegistry;
    }) {
      slotRenders += 1;
      const state = useOffscreenOpenQuestion({
        issueId,
        openQuestions,
        scrollContainerEl,
        targetRowIndex,
        visibleRangeSubscription,
        cardRegistry,
        timelineItemCount,
        enabled: true,
      });
      return (
        <div
          data-testid="isolated-state"
          data-visible={String(state.visible)}
          data-direction={state.direction}
        />
      );
    });

    function Host({
      issueId,
      openQuestions,
      targetRowIndex,
      mountedCards = [],
    }: {
      issueId: string;
      openQuestions: TimelineEntry[];
      targetRowIndex: number;
      mountedCards?: { id: string; top: number; bottom: number }[];
    }) {
      hostRenders += 1;
      const { subscription, reportRange } = useTimelineRangeChannel(issueId);
      const registry = useOpenQuestionCardRegistry();
      latestReportRange = reportRange;
      return (
        <OpenQuestionVisibilityProvider value={registry.registerCard}>
          {mountedCards.map((c) => (
            <MockCard key={c.id} id={c.id} top={c.top} bottom={c.bottom} />
          ))}
          {openQuestions.length > 0 && (
            <IsolatedSlot
              key={issueId}
              issueId={issueId}
              openQuestions={openQuestions}
              scrollContainerEl={scroller}
              targetRowIndex={targetRowIndex}
              timelineItemCount={60}
              visibleRangeSubscription={subscription}
              cardRegistry={registry}
            />
          )}
        </OpenQuestionVisibilityProvider>
      );
    }

    // 1. Long list with no open questions: 50 range updates trigger 0 host re-renders and 0 observers.
    const { rerender } = render(
      <Host issueId="issue-plain" openQuestions={[]} targetRowIndex={-1} />,
    );
    expect(hostRenders).toBe(1);
    expect(slotRenders).toBe(0);
    expect(FakeIntersectionObserver.instances).toHaveLength(0);

    act(() => {
      for (let i = 0; i < 50; i++) {
        latestReportRange!({ startIndex: i, endIndex: i + 4 });
      }
    });
    expect(hostRenders).toBe(1);
    expect(FakeIntersectionObserver.instances).toHaveLength(0);

    // 2. Switch to an issue with an open question at row 10: range resets to unsettled first.
    const q1 = makeQuestion("q-1");
    rerender(<Host issueId="issue-q" openQuestions={[q1]} targetRowIndex={10} />);
    expect(hostRenders).toBe(2);
    expect(screen.getByTestId("isolated-state").getAttribute("data-visible")).toBe("false");

    // First range settles with question below viewport -> pill shows pointing below.
    act(() => {
      latestReportRange!({ startIndex: 0, endIndex: 4 });
    });
    expect(hostRenders).toBe(2);
    expect(screen.getByTestId("isolated-state").getAttribute("data-visible")).toBe("true");
    expect(screen.getByTestId("isolated-state").getAttribute("data-direction")).toBe("below");

    // Scrolling through 4 more ranges while still above row 10 causes 0 extra renders of host OR slot.
    const slotRendersAfterBelow = slotRenders;
    act(() => {
      latestReportRange!({ startIndex: 1, endIndex: 5 });
      latestReportRange!({ startIndex: 2, endIndex: 6 });
      latestReportRange!({ startIndex: 3, endIndex: 7 });
      latestReportRange!({ startIndex: 4, endIndex: 8 });
    });
    expect(hostRenders).toBe(2);
    expect(slotRenders).toBe(slotRendersAfterBelow);

    // Crossing past row 10 flips direction to "above", still without re-rendering the host.
    act(() => {
      latestReportRange!({ startIndex: 12, endIndex: 16 });
    });
    expect(hostRenders).toBe(2);
    expect(screen.getByTestId("isolated-state").getAttribute("data-direction")).toBe("above");

    // Continuing to scroll past rows 13..55 causes 0 extra renders of host OR slot.
    const slotRendersAfterAbove = slotRenders;
    act(() => {
      for (let i = 13; i < 55; i++) {
        latestReportRange!({ startIndex: i, endIndex: i + 4 });
      }
    });
    expect(hostRenders).toBe(2);
    expect(slotRenders).toBe(slotRendersAfterAbove);

    // Switching to a third issue resets the channel synchronously so it waits for settlement again.
    const q2 = makeQuestion("q-2");
    rerender(<Host issueId="issue-q2" openQuestions={[q2]} targetRowIndex={0} />);
    expect(screen.getByTestId("isolated-state").getAttribute("data-visible")).toBe("false");
  });
});
