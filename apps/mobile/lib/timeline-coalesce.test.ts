// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { coalesceTimeline } from "./timeline-coalesce";

function activity(
  id: string,
  action: string,
  created_at: string,
  details: Record<string, unknown> = {},
  actor_id = "agent-1",
): TimelineEntry {
  return {
    id,
    type: "activity",
    actor_type: "agent",
    actor_id,
    action,
    details,
    created_at,
  };
}

describe("coalesceTimeline", () => {
  it("drops legacy task_completed and task_failed activities", () => {
    const entries: TimelineEntry[] = [
      activity("a1", "status_changed", "2026-09-07T00:00:00Z", {}, "member-1"),
      activity("a2", "task_completed", "2026-09-07T00:01:00Z"),
      activity("a3", "task_failed", "2026-09-07T00:02:00Z"),
      activity("a4", "task_cancelled", "2026-09-07T00:03:00Z", {}, "member-1"),
    ];

    const result = coalesceTimeline(entries);
    expect(result.map((e) => e.id)).toEqual(["a1", "a4"]);
  });

  it("coalesces consecutive wakeup_checkin activities from the same rule without a time limit", () => {
    const entries: TimelineEntry[] = [
      activity("c1", "wakeup_checkin", "2026-09-07T00:00:00Z", {
        note: "CI running",
        wakeup: { id: "rule-ci" },
      }),
      activity("c2", "task_completed", "2026-09-07T00:00:05Z"),
      activity("c3", "wakeup_checkin", "2026-09-07T02:00:00Z", {
        note: "Still running",
        wakeup: { id: "rule-ci" },
      }),
    ];

    const result = coalesceTimeline(entries);
    expect(result).toHaveLength(1);
    expect(result[0]!.id).toBe("c3");
    expect(result[0]!.coalesced_count).toBe(2);
  });

  it("does not coalesce wakeup_checkin activities from different rules within or outside 2 minutes", () => {
    const entries: TimelineEntry[] = [
      activity("a1", "wakeup_checkin", "2026-09-07T00:00:00Z", {
        note: "CI green",
        wakeup: { id: "rule-ci" },
      }),
      activity("b1", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        note: "Inbox clear",
        wakeup: { id: "rule-inbox" },
      }),
      activity("a2", "wakeup_checkin", "2026-09-07T00:06:00Z", {
        note: "CI still green",
        wakeup: { id: "rule-ci" },
      }),
    ];

    const result = coalesceTimeline(entries);
    expect(result.map((e) => e.id)).toEqual(["a1", "b1", "a2"]);
    expect(result.every((e) => e.coalesced_count === undefined)).toBe(true);
  });

  it("omits wakeup_triggered for tasks superseded by wakeup_checkin and preserves non-checked-in or merged triggers", () => {
    const entries: TimelineEntry[] = [
      activity("trig-open", "wakeup_triggered", "2026-09-07T00:00:00Z", {
        task_id: "t-open",
        wakeup: { id: "rule-comment" },
      }),
      activity("trig-merged", "wakeup_triggered", "2026-09-07T00:00:30Z", {
        task_id: "t1",
        outcome: "merged",
        wakeup: { id: "rule-other" },
      }),
      activity("trig-1", "wakeup_triggered", "2026-09-07T00:00:50Z", {
        task_id: "t1",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-1", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        task_id: "t1",
        note: "No criteria",
        wakeup: { id: "rule-status" },
      }),
      activity("trig-2", "wakeup_triggered", "2026-09-07T00:10:50Z", {
        task_id: "t2",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-2", "wakeup_checkin", "2026-09-07T00:11:00Z", {
        task_id: "t2",
        note: "Still no criteria",
        wakeup: { id: "rule-status" },
      }),
    ];

    const result = coalesceTimeline(entries);
    expect(result.map((e) => e.id)).toEqual(["trig-open", "trig-merged", "chk-2"]);
    expect(result[2]!.coalesced_count).toBe(2);
  });
});
