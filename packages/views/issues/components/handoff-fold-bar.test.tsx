import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { TimelineEntry } from "@multica/core/types";
import { indexSquadHandoffs } from "@multica/core/issues/agent-handoff-fold";
import { timelineRowContent } from "../utils/timeline-row-content";
import { buildTimelineFindUnits } from "../utils/timeline-find-units";
import { HandoffCollapseBar, HandoffFoldBar, TopLevelHandoffFoldBar } from "./handoff-fold-bar";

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
