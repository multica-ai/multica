// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { summarizeProcessGroup } from "../utils/process-timeline";
import { issueTimelineIndex } from "./issue-timeline-index";

function comment(id: string, parent_id?: string): TimelineEntry {
  return { id, type: "comment", actor_type: "member", actor_id: "user", created_at: "2026-09-07T00:00:00Z", parent_id };
}

function activity(
  id: string,
  action: string,
  created_at: string,
  details: Record<string, unknown> = {},
  actor_id = "agent-1",
): TimelineEntry {
  return { id, type: "activity", actor_type: "agent", actor_id, action, details, created_at };
}

function completedTask(id: string, completed_at: string, overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id,
    agent_id: "agent-1",
    runtime_id: "runtime",
    issue_id: "issue",
    status: "completed",
    priority: 0,
    created_at: completed_at,
    started_at: completed_at,
    dispatched_at: completed_at,
    completed_at,
    result: null,
    error: null,
    ...overrides,
  };
}

describe("issueTimelineIndex", () => {
  it("reuses a query snapshot on remount, preserving only unchanged threads on updates", () => {
    const timeline = [comment("a"), comment("b"), comment("c", "a")];
    const tasks: AgentTask[] = [];
    const first = issueTimelineIndex(timeline, tasks, null);
    expect(issueTimelineIndex(timeline, tasks, null)).toBe(first);
    const next = issueTimelineIndex([...timeline, comment("d", "b")], tasks, first);
    expect(next.timelineView.threadReplies.get("a")).toBe(first.timelineView.threadReplies.get("a"));
    expect(next.timelineView.threadReplies.get("b")?.map((item) => item.id)).toEqual(["d"]);
    expect(first.timelineView.threadReplies.get("b")).toEqual([]);
  });

  it("never returns a cached run to a reader without the matching tasks snapshot", () => {
    const timeline = [comment("a")];
    const tasks: AgentTask[] = [{
      id: "run", agent_id: "agent", runtime_id: "runtime", issue_id: "issue", status: "running",
      trigger_comment_id: "a", delivered_comment_ids: ["a"], priority: 0,
      created_at: "2026-09-07T00:00:01Z", started_at: null, dispatched_at: null,
      completed_at: null, result: null, error: null,
    }];
    const member = issueTimelineIndex(timeline, tasks, null);
    expect(member.commentRuns.get("a")?.[0]?.task.id).toBe("run");
    // A live reader has a previous placement while another mount of the same
    // snapshots has no history to consult. Neither should seed the other.
    const updating = [{ ...tasks[0]!, trigger_comment_id: "pending", delivered_comment_ids: ["a", "pending"] }];
    const live = issueTimelineIndex(timeline, updating, member);
    const cold = issueTimelineIndex(timeline, updating, null);
    expect(live.commentRuns.get("a")?.[0]?.task.id).toBe("run");
    expect(cold.commentRuns.size).toBe(0);
    expect(issueTimelineIndex(timeline, updating, member).commentRuns.get("a")).toHaveLength(1);
    expect(issueTimelineIndex(timeline, [], member).commentRuns.size).toBe(0);
    expect(issueTimelineIndex(timeline, undefined, member).commentRuns.size).toBe(0);
  });

  it("drops legacy task_completed and task_failed activities so consecutive quiet runs fold cleanly", () => {
    const timeline = [
      activity("act-1", "task_completed", "2026-09-07T00:01:00Z"),
      activity("act-2", "task_failed", "2026-09-07T00:02:00Z"),
      activity("act-3", "task_completed", "2026-09-07T00:03:00Z"),
    ];
    const tasks = [
      completedTask("quiet-1", "2026-09-07T00:01:00Z"),
      completedTask("quiet-2", "2026-09-07T00:03:00Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events.map((e) => (e.kind === "quiet-run" ? e.run.task.id : e.entry.id))).toEqual([
        "quiet-1",
        "quiet-2",
      ]);
      expect(summarizeProcessGroup(group.events).allQuietRuns).toBe(true);
    }
  });

  it("deduplicates quiet runs covered by wakeup_checkin so consecutive check-ins for the same rule coalesce", () => {
    const timeline = [
      activity("chk-1", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        task_id: "t1",
        note: "CI running",
        wakeup: { id: "rule-ci" },
      }),
      activity("chk-2", "wakeup_checkin", "2026-09-07T00:16:00Z", {
        task_id: "t2",
        note: "Still running",
        wakeup: { id: "rule-ci" },
      }),
    ];
    const tasks = [
      completedTask("t1", "2026-09-07T00:01:05Z"),
      completedTask("t2", "2026-09-07T00:16:05Z"),
      // Unrelated quiet run without a check-in still appears.
      completedTask("t3", "2026-09-07T00:30:00Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events).toHaveLength(2);
      expect(group.events[0]!.kind).toBe("activity");
      if (group.events[0]!.kind === "activity") {
        expect(group.events[0]!.entry.id).toBe("chk-2");
        expect(group.events[0]!.entry.coalesced_count).toBe(2);
      }
      expect(group.events[1]!.kind).toBe("quiet-run");
      if (group.events[1]!.kind === "quiet-run") {
        expect(group.events[1]!.run.task.id).toBe("t3");
      }
    }
  });

  it("does not coalesce wakeup_checkin activities from different wakeup rules within or outside 2 minutes", () => {
    const timeline = [
      activity("chk-a1", "wakeup_checkin", "2026-09-07T00:00:00Z", {
        task_id: "ta1",
        note: "CI green",
        wakeup: { id: "rule-ci" },
      }),
      activity("chk-b1", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        task_id: "tb1",
        note: "Inbox clear",
        wakeup: { id: "rule-inbox" },
      }),
      activity("chk-a2", "wakeup_checkin", "2026-09-07T00:06:00Z", {
        task_id: "ta2",
        note: "CI still green",
        wakeup: { id: "rule-ci" },
      }),
    ];
    const tasks = [
      completedTask("ta1", "2026-09-07T00:00:05Z"),
      completedTask("tb1", "2026-09-07T00:01:05Z"),
      completedTask("ta2", "2026-09-07T00:06:05Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events.map((e) => (e.kind === "activity" ? e.entry.id : e.run.task.id))).toEqual([
        "chk-a1",
        "chk-b1",
        "chk-a2",
      ]);
      for (const e of group.events) {
        if (e.kind === "activity") {
          expect(e.entry.coalesced_count).toBeUndefined();
        }
      }
    }
  });

  it("keeps non-quiet runs (e.g. failed runs) even when a wakeup_checkin references the same task", () => {
    const timeline = [
      activity("chk-1", "wakeup_checkin", "2026-09-07T00:01:00Z", { task_id: "t-fail", note: "Checking" }),
    ];
    const tasks = [
      completedTask("t-fail", "2026-09-07T00:01:05Z", { status: "failed", error: "timeout" }),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups.map((g) => g.type)).toEqual(["activities", "run"]);
  });

  it("omits wakeup_triggered for tasks that ended with wakeup_checkin so silent event wakeups leave one row and coalesce cleanly", () => {
    const timeline = [
      activity("trig-1", "wakeup_triggered", "2026-09-07T00:00:50Z", {
        task_id: "t1",
        events: ["issue.status_changed"],
        wakeup: { id: "rule-status" },
      }),
      activity("chk-1", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        task_id: "t1",
        note: "Moved to backlog; no criteria",
        wakeup: { id: "rule-status" },
      }),
      activity("trig-2", "wakeup_triggered", "2026-09-07T00:10:50Z", {
        task_id: "t2",
        events: ["issue.status_changed"],
        wakeup: { id: "rule-status" },
      }),
      activity("chk-2", "wakeup_checkin", "2026-09-07T00:11:00Z", {
        task_id: "t2",
        note: "Moved to todo; no criteria",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      completedTask("t1", "2026-09-07T00:01:05Z"),
      completedTask("t2", "2026-09-07T00:11:05Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events).toHaveLength(1);
      expect(group.events[0]!.kind).toBe("activity");
      if (group.events[0]!.kind === "activity") {
        expect(group.events[0]!.entry.id).toBe("chk-2");
        expect(group.events[0]!.entry.action).toBe("wakeup_checkin");
        expect(group.events[0]!.entry.coalesced_count).toBe(2);
      }
    }
  });

  it("keeps wakeup_triggered when the run has not checked in, merged another rule, or belongs to a different rule", () => {
    const timeline = [
      // Active/commented run without a check-in keeps its trigger row.
      activity("trig-open", "wakeup_triggered", "2026-09-07T00:00:00Z", {
        task_id: "t-open",
        events: ["comment.created"],
        wakeup: { id: "rule-comment" },
      }),
      // Merged trigger outcome is never suppressed even if task_id matches.
      activity("trig-merged", "wakeup_triggered", "2026-09-07T00:01:00Z", {
        task_id: "t-checked",
        outcome: "merged",
        wakeup: { id: "rule-other" },
      }),
      // Matching primary trigger is suppressed.
      activity("trig-checked", "wakeup_triggered", "2026-09-07T00:01:05Z", {
        task_id: "t-checked",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-1", "wakeup_checkin", "2026-09-07T00:01:20Z", {
        task_id: "t-checked",
        note: "Nothing to report",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      completedTask("t-checked", "2026-09-07T00:01:25Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events.map((e) => (e.kind === "activity" ? e.entry.id : e.run.task.id))).toEqual([
        "trig-open",
        "trig-merged",
        "chk-1",
      ]);
    }
  });

  it("keeps wakeup_triggered visible until the checked-in run completes quietly (running, failed, or commented runs keep it)", () => {
    const timeline: TimelineEntry[] = [
      // Still running after calling check-in -> keep wakeup_triggered!
      activity("trig-running", "wakeup_triggered", "2026-09-07T00:00:00Z", {
        task_id: "t-running",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-running", "wakeup_checkin", "2026-09-07T00:00:10Z", {
        task_id: "t-running",
        note: "Checked early",
        wakeup: { id: "rule-status" },
      }),
      // Failed after calling check-in -> keep wakeup_triggered!
      activity("trig-failed", "wakeup_triggered", "2026-09-07T00:02:00Z", {
        task_id: "t-failed",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-failed", "wakeup_checkin", "2026-09-07T00:02:10Z", {
        task_id: "t-failed",
        note: "Checked before crash",
        wakeup: { id: "rule-status" },
      }),
      // Checked in then posted a comment (e.g. after supplement) -> keep wakeup_triggered!
      activity("trig-commented", "wakeup_triggered", "2026-09-07T00:04:00Z", {
        task_id: "t-commented",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-commented", "wakeup_checkin", "2026-09-07T00:04:10Z", {
        task_id: "t-commented",
        note: "Initially nothing",
        wakeup: { id: "rule-status" },
      }),
      {
        id: "c-reply",
        type: "comment",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "Here is the answer to your follow-up.",
        source_task_id: "t-commented",
        created_at: "2026-09-07T00:04:20Z",
      },
    ];
    const tasks = [
      completedTask("t-running", "2026-09-07T00:00:05Z", { status: "running", completed_at: null }),
      completedTask("t-failed", "2026-09-07T00:02:20Z", { status: "failed", error: "timeout" }),
      completedTask("t-commented", "2026-09-07T00:04:25Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    const activityIds = index.timelineView.groups.flatMap((g) =>
      g.type === "activities"
        ? g.events.filter((e) => e.kind === "activity").map((e) => e.entry.id)
        : [],
    );
    expect(activityIds).toContain("trig-running");
    expect(activityIds).toContain("trig-failed");
    expect(activityIds).toContain("trig-commented");
  });

  it("preserves manual Wake now operator on the check-in row and does not coalesce manual with automatic check-ins", () => {
    const timeline = [
      activity("trig-manual", "wakeup_triggered", "2026-09-07T00:00:50Z", {
        task_id: "t-manual",
        events: ["wakeup.manual"],
        actor_type: "member",
        actor_id: "member-jiayuan",
        wakeup: { id: "rule-status" },
      }),
      activity("chk-manual", "wakeup_checkin", "2026-09-07T00:01:00Z", {
        task_id: "t-manual",
        note: "Manual check clear",
        wakeup: { id: "rule-status" },
      }),
      activity("trig-auto", "wakeup_triggered", "2026-09-07T00:10:50Z", {
        task_id: "t-auto",
        events: ["issue.status_changed"],
        wakeup: { id: "rule-status" },
      }),
      activity("chk-auto", "wakeup_checkin", "2026-09-07T00:11:00Z", {
        task_id: "t-auto",
        note: "Auto check clear",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      completedTask("t-manual", "2026-09-07T00:01:05Z"),
      completedTask("t-auto", "2026-09-07T00:11:05Z"),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events).toHaveLength(2);
      const first = group.events[0]!;
      const second = group.events[1]!;
      expect(first.kind === "activity" && first.entry.id).toBe("chk-manual");
      expect(first.kind === "activity" && first.entry.details?.triggered_by_id).toBe("member-jiayuan");
      expect(second.kind === "activity" && second.entry.id).toBe("chk-auto");
      expect(second.kind === "activity" && second.entry.coalesced_count).toBeUndefined();
    }
  });

  it("deduplicates --parent thread-bound continuous wakeup runs once checked in quietly while keeping the parent comment", () => {
    const timeline: TimelineEntry[] = [
      {
        id: "c-parent",
        type: "comment",
        actor_type: "member",
        actor_id: "member-1",
        content: "Track column changes in this thread",
        created_at: "2026-09-07T00:00:00Z",
      },
      activity("trig-thread", "wakeup_triggered", "2026-09-07T00:01:00Z", {
        task_id: "t-thread-quiet",
        events: ["issue.status_changed"],
        wakeup: { id: "rule-status" },
      }),
      activity("chk-thread", "wakeup_checkin", "2026-09-07T00:01:10Z", {
        task_id: "t-thread-quiet",
        note: "No criteria on this column",
        wakeup: { id: "rule-status" },
      }),
      // A second --parent run that is still running must stay visible in the thread and keep wakeup_triggered.
      activity("trig-thread-active", "wakeup_triggered", "2026-09-07T00:05:00Z", {
        task_id: "t-thread-running",
        events: ["issue.status_changed"],
        wakeup: { id: "rule-status" },
      }),
      activity("chk-thread-active", "wakeup_checkin", "2026-09-07T00:05:05Z", {
        task_id: "t-thread-running",
        note: "Still finishing",
        wakeup: { id: "rule-status" },
      }),
    ];
    const tasks = [
      completedTask("t-thread-quiet", "2026-09-07T00:01:15Z", {
        trigger_comment_id: "c-parent",
        delivered_comment_ids: ["c-parent"],
      }),
      completedTask("t-thread-running", "2026-09-07T00:05:05Z", {
        status: "running",
        completed_at: null,
        trigger_comment_id: "c-parent",
        delivered_comment_ids: ["c-parent"],
      }),
    ];

    const index = issueTimelineIndex(timeline, tasks, null);
    // Parent comment remains in the timeline; only the still-running thread run remains attached to it.
    const parentRuns = index.commentRuns.get("c-parent") ?? [];
    expect(parentRuns.map((r) => r.task.id)).toEqual(["t-thread-running"]);

    const activityIds = index.timelineView.groups.flatMap((g) =>
      g.type === "activities"
        ? g.events.filter((e) => e.kind === "activity").map((e) => e.entry.id)
        : [],
    );
    expect(activityIds).not.toContain("trig-thread");
    expect(activityIds).toContain("chk-thread");
    expect(activityIds).toContain("trig-thread-active");
    expect(activityIds).toContain("chk-thread-active");
  });

  it("never coalesces consecutive runtime_owner_changed activities by the same actor", () => {
    const timeline: TimelineEntry[] = [
      activity("ro-1", "runtime_owner_changed", "2026-09-07T00:01:00Z", {
        prev_runtime_owner_user_id: null,
        runtime_owner_user_id: "member-bob",
      }),
      activity("ro-2", "runtime_owner_changed", "2026-09-07T00:01:30Z", {
        prev_runtime_owner_user_id: "member-bob",
        runtime_owner_user_id: null,
      }),
    ];

    const index = issueTimelineIndex(timeline, [], null);
    expect(index.timelineView.groups).toHaveLength(1);
    const group = index.timelineView.groups[0]!;
    expect(group.type).toBe("activities");
    if (group.type === "activities") {
      expect(group.events).toHaveLength(2);
      expect(group.events[0]?.kind === "activity" && group.events[0].entry.id).toBe("ro-1");
      expect(group.events[0]?.kind === "activity" && group.events[0].entry.coalesced_count).toBeUndefined();
      expect(group.events[1]?.kind === "activity" && group.events[1].entry.id).toBe("ro-2");
      expect(group.events[1]?.kind === "activity" && group.events[1].entry.coalesced_count).toBeUndefined();
    }
  });
});
