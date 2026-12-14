// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { issueTimelineIndex } from "./issue-timeline-index";

function comment(id: string, parent_id?: string): TimelineEntry {
  return { id, type: "comment", actor_type: "member", actor_id: "user", created_at: "2026-09-07T00:00:00Z", parent_id };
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
});
