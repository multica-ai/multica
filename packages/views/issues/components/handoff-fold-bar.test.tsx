import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useAppearanceStore } from "@multica/core/appearance";
import type { TimelineEntry } from "@multica/core/types";
import { indexSquadHandoffs } from "@multica/core/issues/agent-handoff-fold";
import { timelineRowContent } from "../utils/timeline-row-content";
import { buildTimelineFindUnits } from "../utils/timeline-find-units";
import {
  HandoffCollapseBar,
  HandoffFoldBar,
  HandoffFoldGroup,
  TopLevelHandoffFoldBar,
} from "./handoff-fold-bar";

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) =>
      ({
        "agent-planner": "Planner",
        "agent-builder": "Builder",
        "agent-reviewer": "Reviewer",
      })[id] ?? id,
    getActorInitials: () => "AG",
    getActorAvatarUrl: () => null,
  }),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ name, actorId }: { name?: string; actorId: string }) => (
    <span data-testid={`avatar-${actorId}`}>{name ?? actorId}</span>
  ),
}));

vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (selector: (s: Record<string, unknown>) => unknown, params?: Record<string, unknown>) => {
      const text = String(selector({
        comment: {
          handoff_fold: {
            single_dispatch: "1 internal handoff · {{from}} dispatched to {{to}}",
            single_leader: "1 internal handoff · {{from}} handed back to {{to}}",
            single_to: "1 internal handoff · {{from}} handed off to {{to}}",
            single_generic: "1 internal handoff · {{from}}",
            group_rounds: "{{count}} internal handoffs · {{first}} ⇄ {{second}} ({{rounds}} rounds)",
            group_pair: "{{count}} internal handoffs · {{first}}, {{second}}",
            group_generic: "{{count}} internal handoffs",
            collapse_bar: "Collapse · {{summary}}",
          },
        },
      }));
      if (!params) return text;
      return text.replace(/\{\{(\w+)\}\}/g, (_, key: string) => String(params[key] ?? ""));
    },
  }),
  useTimeAgo: () => () => "5m ago",
}));

describe("HandoffFoldBar & HandoffCollapseBar", () => {
  const multiRoundSummary = {
    count: 3,
    actors: [
      { type: "agent", id: "agent-builder", name: "Builder" },
      { type: "agent", id: "agent-reviewer", name: "Reviewer" },
    ],
    maxRound: 2,
    firstAt: "2026-12-18T10:04:00Z",
    lastAt: "2026-12-18T10:06:00Z",
  };

  it("renders A1 inset fold bar with participant avatars and round summary, and expands on click", () => {
    const onExpand = vi.fn();
    render(<HandoffFoldBar summary={multiRoundSummary} onExpand={onExpand} />);

    const btn = screen.getByRole("button", { expanded: false });
    expect(btn.textContent).toContain("3 internal handoffs · Builder ⇄ Reviewer (2 rounds)");
    expect(screen.getByTestId("avatar-agent-builder")).toBeTruthy();
    expect(screen.getByTestId("avatar-agent-reviewer")).toBeTruthy();

    fireEvent.click(btn);
    expect(onExpand).toHaveBeenCalledTimes(1);
  });

  it("renders minimal flush collapse bar when expanded and collapses on click", () => {
    const onCollapse = vi.fn();
    render(<HandoffCollapseBar summary={multiRoundSummary} onCollapse={onCollapse} />);

    const btn = screen.getByRole("button", { expanded: true });
    expect(btn.textContent).toContain("Collapse · 3 internal handoffs · Builder ⇄ Reviewer (2 rounds)");

    fireEvent.click(btn);
    expect(onCollapse).toHaveBeenCalledTimes(1);
  });

  it("renders top-level standalone handoff fold card and expands on click", () => {
    const onExpand = vi.fn();
    render(
      <TopLevelHandoffFoldBar
        summary={{
          count: 1,
          actors: [{ type: "agent", id: "agent-planner", name: "Planner" }],
          singleKind: "dispatch",
          singleTarget: { type: "agent", id: "agent-builder" },
          maxRound: 0,
          firstAt: "2026-12-18T10:00:00Z",
          lastAt: "2026-12-18T10:00:00Z",
        }}
        onExpand={onExpand}
      />,
    );

    const btn = screen.getByRole("button", { expanded: false });
    expect(btn.textContent).toContain("1 internal handoff · Planner dispatched to Builder");
    fireEvent.click(btn);
    expect(onExpand).toHaveBeenCalledTimes(1);
  });
});

describe("HandoffFoldGroup", () => {
  const summary = {
    count: 1,
    actors: [{ type: "agent", id: "agent-planner", name: "Planner" }],
    singleKind: "dispatch" as const,
    singleTarget: { type: "agent", id: "agent-builder" },
    maxRound: 1,
    firstAt: "2026-12-18T10:00:00Z",
    lastAt: "2026-12-18T10:00:00Z",
  };

  function mockHeights(bodyHeight = 160, foldBarHeight = 55, collapseBarHeight = 33) {
    const expandedHeight = collapseBarHeight + bodyHeight;
    return vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
      this: HTMLElement,
    ) {
      let height = 0;
      if (this.hasAttribute("data-handoff-fold-group")) {
        const inlineH = Number.parseFloat(this.style.height);
        if (Number.isFinite(inlineH)) {
          height = inlineH;
        } else {
          const phase = this.getAttribute("data-handoff-phase");
          height = phase === "folded" ? foldBarHeight : expandedHeight;
        }
      } else if (
        this.hasAttribute("data-handoff-fold-layer") ||
        this.hasAttribute("data-handoff-fold-bar")
      ) {
        height = foldBarHeight;
      } else if (this.hasAttribute("data-handoff-expanded-layer")) {
        height = expandedHeight;
      } else if (this.hasAttribute("data-handoff-collapse-bar")) {
        height = collapseBarHeight;
      } else if (this.hasAttribute("data-handoff-fold-body")) {
        height = bodyHeight;
      }
      return {
        x: 0,
        y: 0,
        top: 0,
        left: 0,
        right: 600,
        bottom: height,
        width: 600,
        height,
        toJSON: () => ({}),
      } as DOMRect;
    });
  }

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.useRealTimers();
    useAppearanceStore.setState({ reduceMotion: false });
  });

  it("mounts children lazily while folded and crossfades expanding -> expanded on group height transitionend", () => {
    mockHeights(180, 55, 33);
    const renderChildren = vi.fn(({ forceVisible }: { forceVisible: boolean }) => (
      <div data-testid="handoff-reply" data-force-visible={String(forceVisible)}>
        Reply body
      </div>
    ));

    const { container, rerender } = render(
      <HandoffFoldGroup
        expanded={false}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {renderChildren}
      </HandoffFoldGroup>,
    );

    expect(renderChildren).not.toHaveBeenCalled();
    expect(container.querySelector("[data-handoff-fold-group]")?.getAttribute("data-handoff-phase")).toBe("folded");

    // Simulate user clicking expand bar, then parent setting expanded=true
    fireEvent.click(screen.getByRole("button", { expanded: false }));
    rerender(
      <HandoffFoldGroup
        expanded={true}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {renderChildren}
      </HandoffFoldGroup>,
    );

    const group = container.querySelector("[data-handoff-fold-group]") as HTMLElement;
    const foldLayer = container.querySelector("[data-handoff-fold-layer]") as HTMLElement;
    const expandedLayer = container.querySelector("[data-handoff-expanded-layer]") as HTMLElement;
    expect(group.getAttribute("data-handoff-phase")).toBe("expanding");
    expect(group.style.height).toBe("213px");
    expect(foldLayer.hasAttribute("inert")).toBe(true);
    expect(foldLayer.style.opacity).toBe("0");
    expect(expandedLayer.style.opacity).toBe("1");
    expect(screen.getByTestId("handoff-reply").getAttribute("data-force-visible")).toBe("true");

    // Unrelated parent re-render mid-expand must NOT restart or lose target height
    rerender(
      <HandoffFoldGroup
        expanded={true}
        summary={{ ...summary }}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {renderChildren}
      </HandoffFoldGroup>,
    );
    expect(group.getAttribute("data-handoff-phase")).toBe("expanding");
    expect(group.style.height).toBe("213px");

    // Bubbled opacity transitionend from child layers must NOT prematurely settle
    const childTe = new Event("transitionend", { bubbles: true });
    Object.defineProperty(childTe, "propertyName", { value: "opacity" });
    fireEvent(foldLayer, childTe);
    expect(group.getAttribute("data-handoff-phase")).toBe("expanding");

    // Settle on outer group's height transitionend
    const te = new Event("transitionend", { bubbles: true });
    Object.defineProperty(te, "propertyName", { value: "height" });
    fireEvent(group, te);
    expect(group.getAttribute("data-handoff-phase")).toBe("expanded");
    expect(group.style.height).toBe("");
    expect(container.querySelector("[data-handoff-fold-layer]")).toBeNull();
  });

  it("crossfades directly into the live-measured folded bar during collapsing (no post-collapse pop)", () => {
    // Use a non-default foldBarHeight (62px) and start mounted expanded so
    // collapse must measure the live HandoffFoldBar instead of a hardcoded constant.
    mockHeights(180, 62, 33);
    const { container, rerender } = render(
      <HandoffFoldGroup
        expanded={true}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {({ forceVisible }) => (
          <div data-testid="handoff-reply" data-force-visible={String(forceVisible)}>
            Reply body
          </div>
        )}
      </HandoffFoldGroup>,
    );

    // Initial expanded mount must NOT force eager visibility or animate
    expect(container.querySelector("[data-handoff-fold-group]")?.getAttribute("data-handoff-phase")).toBe("expanded");
    expect(screen.getByTestId("handoff-reply").getAttribute("data-force-visible")).toBe("false");

    // Collapse: both layers crossfade simultaneously while group height shrinks
    // directly to the live-measured fold bar height (62px), keeping replies mounted & inert.
    rerender(
      <HandoffFoldGroup
        expanded={false}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {() => <div data-testid="handoff-reply">Reply body</div>}
      </HandoffFoldGroup>,
    );

    const group = container.querySelector("[data-handoff-fold-group]") as HTMLElement;
    const foldLayer = container.querySelector("[data-handoff-fold-layer]") as HTMLElement;
    const expandedLayer = container.querySelector("[data-handoff-expanded-layer]") as HTMLElement;
    expect(group.getAttribute("data-handoff-phase")).toBe("collapsing");
    expect(screen.getByTestId("handoff-reply")).toBeTruthy();
    expect(expandedLayer.hasAttribute("inert")).toBe(true);
    expect(expandedLayer.style.opacity).toBe("0");
    expect(foldLayer.hasAttribute("inert")).toBe(false);
    expect(foldLayer.style.opacity).toBe("1");
    expect(group.style.height).toBe("62px");

    // Clicking the live fold bar mid-collapse interrupts and requests re-expand
    const onExpand = vi.fn();
    rerender(
      <HandoffFoldGroup
        expanded={false}
        summary={summary}
        onExpand={onExpand}
        onCollapse={vi.fn()}
      >
        {() => <div data-testid="handoff-reply">Reply body</div>}
      </HandoffFoldGroup>,
    );
    fireEvent.click(container.querySelector("[data-handoff-fold-bar] button") as HTMLElement);
    expect(onExpand).toHaveBeenCalledTimes(1);

    // Settle collapse on group height transitionend -> unmounts expanded layer and clears inline styles
    const te = new Event("transitionend", { bubbles: true });
    Object.defineProperty(te, "propertyName", { value: "height" });
    fireEvent(group, te);
    expect(group.getAttribute("data-handoff-phase")).toBe("folded");
    expect(group.style.height).toBe("");
    expect(screen.queryByTestId("handoff-reply")).toBeNull();
    expect(container.querySelector("[data-handoff-fold-bar]")).toBeTruthy();
  });

  it("lands immediately with zero transition phases when reduced motion is enabled", () => {
    vi.useFakeTimers();
    useAppearanceStore.setState({ reduceMotion: true });
    mockHeights(180);

    const { container, rerender } = render(
      <HandoffFoldGroup
        expanded={false}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {() => <div data-testid="handoff-reply">Reply body</div>}
      </HandoffFoldGroup>,
    );

    rerender(
      <HandoffFoldGroup
        expanded={true}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {() => <div data-testid="handoff-reply">Reply body</div>}
      </HandoffFoldGroup>,
    );
    expect(container.querySelector("[data-handoff-fold-group]")?.getAttribute("data-handoff-phase")).toBe("expanded");

    rerender(
      <HandoffFoldGroup
        expanded={false}
        summary={summary}
        onExpand={vi.fn()}
        onCollapse={vi.fn()}
      >
        {() => <div data-testid="handoff-reply">Reply body</div>}
      </HandoffFoldGroup>,
    );
    expect(container.querySelector("[data-handoff-fold-group]")?.getAttribute("data-handoff-phase")).toBe("folded");
    expect(screen.queryByTestId("handoff-reply")).toBeNull();

    // Ensure no stray timers remain
    act(() => {
      vi.runAllTimers();
    });
  });
});

describe("timelineRowContent & buildTimelineFindUnits with handoff folding", () => {
  const MEMBER_ID = "11111111-1111-4111-8111-111111111111";
  const BUILDER_ID = "22222222-2222-4222-8222-222222222222";
  const REVIEWER_ID = "33333333-3333-4333-8333-333333333333";

  const root: TimelineEntry = {
    type: "comment",
    id: "c1",
    actor_type: "member",
    actor_id: MEMBER_ID,
    content: "Implement feature",
    created_at: "2026-12-18T10:00:00Z",
  };
  const handoff: TimelineEntry = {
    type: "comment",
    id: "c2",
    parent_id: "c1",
    actor_type: "agent",
    actor_id: BUILDER_ID,
    content: `Hidden needle token [@Reviewer](mention://agent/${REVIEWER_ID})`,
    created_at: "2026-12-18T10:01:00Z",
  };
  const milestone: TimelineEntry = {
    type: "comment",
    id: "c3",
    parent_id: "c1",
    actor_type: "agent",
    actor_id: REVIEWER_ID,
    content: `Ready to merge [@Alice](mention://member/${MEMBER_ID})`,
    created_at: "2026-12-18T10:02:00Z",
  };

  it("omits folded handoffs from height-estimate content while keeping them searchable when includeFoldedHandoffs is true", () => {
    const replies = new Map<string, TimelineEntry[]>([["c1", [handoff, milestone]]]);
    const runs = new Map();
    const handoffsByComment = indexSquadHandoffs([]);

    const heightContent = timelineRowContent(
      { kind: "comment", id: "c1", entry: root },
      replies,
      runs,
      {
        expandedResolved: new Set(),
        collapsed: new Set(),
        expandedHandoffs: new Set(),
        autoFoldAgentHandoffs: true,
        handoffsByComment,
      },
    );
    expect(heightContent.shape).toBe("thread");
    if (heightContent.shape === "thread") {
      expect(heightContent.bodies.map((b) => b.key)).toEqual(["c1", "c3"]);
    }

    const findUnits = buildTimelineFindUnits(
      [{ kind: "comment", id: "c1", entry: root }],
      replies,
      runs,
      {
        expandedResolved: new Set(),
        collapsed: new Set(),
        expandedHandoffs: new Set(),
        autoFoldAgentHandoffs: true,
        handoffsByComment,
        includeFoldedHandoffs: true,
      },
    );
    expect(findUnits.map((u) => u.key)).toEqual(["c1", "c2", "c3"]);
    expect(findUnits[1]!.text).toContain("hidden needle token");
  });
});
