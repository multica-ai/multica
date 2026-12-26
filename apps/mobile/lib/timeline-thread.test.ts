import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { partitionThreadHandoffRows } from "@multica/core/issues/agent-handoff-fold";
import { buildTimelineRows } from "./timeline-thread";

const HUMAN_ID = "11111111-1111-4111-8111-111111111111";
const LEADER_ID = "22222222-2222-4222-8222-222222222222";
const BUILDER_ID = "33333333-3333-4333-8333-333333333333";

function makeComment(overrides: Partial<TimelineEntry> & { id: string }): TimelineEntry {
  return {
    type: "comment",
    actor_type: "agent",
    actor_id: BUILDER_ID,
    created_at: "2026-12-18T10:00:00Z",
    content: "text",
    ...overrides,
  };
}

describe("buildTimelineRows chronological reply ordering", () => {
  it("orders nested replies by (created_at, id) so a final summary replying to root stays last and is never folded", () => {
    const root = makeComment({
      id: "c1-root",
      actor_type: "member",
      actor_id: HUMAN_ID,
      parent_id: null,
      created_at: "2026-12-18T10:00:00Z",
      content: "Ship feature",
    });
    const dispatch = makeComment({
      id: "c2-dispatch",
      actor_id: LEADER_ID,
      parent_id: root.id,
      handoff_foldable: true,
      created_at: "2026-12-18T10:01:00Z",
      content: `[@Builder](mention://agent/${BUILDER_ID}) start`,
    });
    const memberReport = makeComment({
      id: "c3-report",
      actor_id: BUILDER_ID,
      parent_id: dispatch.id, // nested reply to dispatch!
      handoff_foldable: true,
      created_at: "2026-12-18T10:02:00Z",
      content: `Done [@Leader](mention://agent/${LEADER_ID})`,
    });
    const finalSummary = makeComment({
      id: "c4-final",
      actor_id: LEADER_ID,
      parent_id: root.id, // direct reply to root!
      handoff_foldable: false,
      created_at: "2026-12-18T10:03:00Z",
      content: "All shipped.",
    });

    const rows = buildTimelineRows([root, dispatch, memberReport, finalSummary]);
    expect(rows).toHaveLength(1);
    expect(rows[0]!.replies.map((r) => r.id)).toEqual([
      "c2-dispatch",
      "c3-report",
      "c4-final",
    ]);

    const units = partitionThreadHandoffRows(
      rows[0]!.replies,
      (reply) => ({ entry: reply }),
      { enabled: true },
    );
    expect(units.map((u) => u.kind)).toEqual(["handoff-fold", "row"]);
    if (units[0]?.kind === "handoff-fold") {
      expect(units[0].commentIds).toEqual(["c2-dispatch", "c3-report"]);
    }
    expect(units[1]).toEqual({ kind: "row", row: finalSummary });
  });
});
