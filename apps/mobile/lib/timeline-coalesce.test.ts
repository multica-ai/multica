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

  it("omits wakeup_triggered only once its checked-in run completes quietly, and preserves running, failed, commented, merged, or manual-operator metadata", () => {
    const entries: TimelineEntry[] = [
      // Running after check-in -> keep wakeup_triggered
      activity("trig-running", "wakeup_triggered", "2026-09-07T00:00:00Z", {
        task_id: "t-running",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-running", "wakeup_checkin", "2026-09-07T00:00:05Z", {
        task_id: "t-running",
        note: "Still working",
        wakeup: { id: "rule-status" },
      }),
      // Failed after check-in -> keep wakeup_triggered
      activity("trig-failed", "wakeup_triggered", "2026-09-07T00:00:10Z", {
        task_id: "t-failed",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-failed", "wakeup_checkin", "2026-09-07T00:00:15Z", {
        task_id: "t-failed",
        note: "Checked before failure",
        wakeup: { id: "rule-status" },
      }),
      // Checked in then commented -> keep wakeup_triggered
      activity("trig-commented", "wakeup_triggered", "2026-09-07T00:00:20Z", {
        task_id: "t-commented",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-commented", "wakeup_checkin", "2026-09-07T00:00:25Z", {
        task_id: "t-commented",
        note: "Before follow-up",
        wakeup: { id: "rule-status" },
      }),
      {
        id: "c-reply",
        type: "comment",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "Replied to follow-up",
        source_task_id: "t-commented",
        created_at: "2026-09-07T00:00:28Z",
      },
      // Merged trigger is never suppressed
      activity("trig-merged", "wakeup_triggered", "2026-09-07T00:00:30Z", {
        task_id: "t1",
        outcome: "merged",
        wakeup: { id: "rule-other" },
      }),
      // Two quiet completed runs -> hide both triggers and coalesce check-ins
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
      // Manual Wake now -> hide trigger, carry operator onto check-in, do not coalesce with chk-2
      activity("trig-manual", "wakeup_triggered", "2026-09-07T00:20:50Z", {
        task_id: "t-manual",
        events: ["wakeup.manual"],
        actor_type: "member",
        actor_id: "member-1",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-manual", "wakeup_checkin", "2026-09-07T00:21:00Z", {
        task_id: "t-manual",
        note: "Manual check clear",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      { id: "t-running", status: "running" as const, result: null },
      { id: "t-failed", status: "failed" as const, result: null },
      { id: "t-commented", status: "completed" as const, result: null },
      { id: "t1", status: "completed" as const, result: null },
      { id: "t2", status: "completed" as const, result: null },
      { id: "t-manual", status: "completed" as const, result: null },
    ];

    const result = coalesceTimeline(entries, tasks);
    expect(result.map((e) => e.id)).toEqual([
      "trig-running",
      "chk-running",
      "trig-failed",
      "chk-failed",
      "trig-commented",
      "chk-commented",
      "c-reply",
      "trig-merged",
      "chk-2",
      "chk-manual",
    ]);
    const coalesced = result.find((e) => e.id === "chk-2")!;
    expect(coalesced.coalesced_count).toBe(2);
    const manual = result.find((e) => e.id === "chk-manual")!;
    expect(manual.details?.triggered_by_id).toBe("member-1");
    expect(manual.coalesced_count).toBeUndefined();
  });

  it("keeps wakeup_triggered when a checked-in run's only reply is result.comment", () => {
    const entries = [
      activity("trig-result", "wakeup_triggered", "2026-09-07T00:00:00Z", {
        task_id: "t-result",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-result", "wakeup_checkin", "2026-09-07T00:00:05Z", {
        task_id: "t-result",
        note: "Checked before finishing",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      { id: "t-result", status: "completed" as const, result: { comment: "Answered the wakeup." } },
    ];

    const result = coalesceTimeline(entries, tasks);
    expect(result.map((e) => e.id)).toEqual(["trig-result", "chk-result"]);
  });
});
