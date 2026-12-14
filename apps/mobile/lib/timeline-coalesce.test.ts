import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { coalesceTimeline } from "./timeline-coalesce";

function activity(
  id: string,
  action: string,
  created_at: string,
  actor_id = "agent-1",
): TimelineEntry {
  return {
    id,
    type: "activity",
    actor_type: "agent",
    actor_id,
    action,
    details: {},
    created_at,
  };
}

describe("coalesceTimeline", () => {
  it("drops legacy task_completed and task_failed activities", () => {
    const entries: TimelineEntry[] = [
      activity("a1", "status_changed", "2026-09-07T00:00:00Z", "member-1"),
      activity("a2", "task_completed", "2026-09-07T00:01:00Z"),
      activity("a3", "task_failed", "2026-09-07T00:02:00Z"),
      activity("a4", "task_cancelled", "2026-09-07T00:03:00Z", "member-1"),
    ];

    const result = coalesceTimeline(entries);
    expect(result.map((e) => e.id)).toEqual(["a1", "a4"]);
  });

  it("coalesces consecutive wakeup_checkin activities without a time limit", () => {
    const entries: TimelineEntry[] = [
      activity("c1", "wakeup_checkin", "2026-09-07T00:00:00Z"),
      activity("c2", "task_completed", "2026-09-07T00:00:05Z"),
      activity("c3", "wakeup_checkin", "2026-09-07T02:00:00Z"),
    ];

    const result = coalesceTimeline(entries);
    expect(result).toHaveLength(1);
    expect(result[0]!.id).toBe("c3");
    expect(result[0]!.coalesced_count).toBe(2);
  });
});
