// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, Attachment, TimelineEntry } from "@multica/core/types";
import { workflowHistory, type HistoryInput } from "./workflow-history";

const minute = 60_000;
const at = (n: number) => new Date(Date.UTC(2026, 4, 1, 8, n)).toISOString();
const now = Date.parse(at(90));
const issue: HistoryInput["issue"] = {
  id: "issue", workspace_id: "ws", created_at: at(0), status: "done",
  assignee_type: "member", assignee_id: "new-owner",
};

function activity(n: number, action: string, details = {}): TimelineEntry {
  return { type: "activity", id: "a" + n, actor_type: "member", actor_id: "Sam", action, details, created_at: at(n) };
}
function move(n: number, from: string, to: string, details = {}) {
  return activity(n, "status_changed", { from, to, ...details });
}
function comment(n: number, extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return { type: "comment", id: "c" + n, actor_type: "agent", actor_id: "Ada", created_at: at(n), ...extra };
}
function upload(n: number): Attachment {
  return {
    id: "file" + n, workspace_id: "ws", issue_id: "issue", comment_id: "c" + n,
    chat_session_id: null, chat_message_id: null, uploader_type: "agent", uploader_id: "Ada",
    filename: "plan.md", url: "", download_url: "", markdown_url: "",
    content_type: "text/markdown", size_bytes: 10, created_at: at(n),
  };
}
function run(id: string, start: number, end: number, extra: Partial<AgentTask> = {}): AgentTask {
  return {
    id, issue_id: "issue", runtime_id: "runtime", agent_id: "Ada", priority: 0,
    status: "completed", result: null, error: null, created_at: at(start),
    dispatched_at: null, started_at: at(start), completed_at: at(end), ...extra,
  };
}
const created = activity(0, "created");
const handoff = { handoff_to_type: "agent", handoff_to_id: "Ada", handoff_workflow: "Release", handoff_note: "Build" };

describe("workflow history", () => {
  it("keeps each visit, version, return and recovery in order across duplicate and overlapping reads", () => {
    const v1 = comment(9, { source_task_id: "first", attachments: [upload(9)] });
    const v2 = comment(49, { source_task_id: "second", attachments: [upload(49)] });
    const timeline = [
      created, move(1, "todo", "in_progress", handoff), v1,
      move(10, "in_progress", "in_review"), comment(14, { parent_id: "c9", actor_type: "member", actor_id: "Sam" }),
      move(15, "in_review", "in_progress", handoff), move(15, "in_review", "in_progress", handoff),
      move(20, "in_progress", "blocked"), comment(21, { content: "Need an export" }),
      activity(22, "assignee_changed", { to_type: "member", to_id: "Sam" }),
      comment(33, { parent_id: "c21", content: "Export restored" }),
      move(35, "blocked", "in_progress", handoff), v2,
      move(50, "in_progress", "in_review"), comment(51, { parent_id: "c49", actor_type: "member", actor_id: "Sam" }), move(60, "in_review", "done"),
    ];
    const tasks = [
      run("first", 2, 12), run("parallel", 4, 8), run("first", 2, 12),
      run("failure", 16, 17, { status: "failed" }), run("retry", 18, 20, { parent_task_id: "failure" }),
      run("second", 40, 52),
    ];
    const history = workflowHistory({ issue, timeline: timeline.reverse(), inventory: [v1, v2], tasks }, now);
    expect(history).toMatchObject({
      elapsedMs: 60 * minute, executionMs: 25 * minute, reviewMs: 11 * minute,
      blockedMs: 15 * minute, retries: 1, rework: 1, partial: false,
    });
    expect(history.visits.map((v) => v.status)).toEqual([
      "todo", "in_progress", "in_review", "in_progress", "blocked", "in_progress", "in_review", "done",
    ]);
    const [, build, review, redo, blocked, resume, approved] = history.visits;
    expect(build).toMatchObject({ workflow: "Release", brief: "Build", owner: { id: "Ada" }, duration: 9 * minute });
    expect(build!.events).toHaveLength(3);
    expect(build!.events.at(-1)).toMatchObject({ files: ["plan.md v1"], source: "first" });
    expect(review!.outcome).toBe("returned");
    expect([...review!.reviewFiles]).toEqual(["plan.md v1"]);
    expect([...approved!.reviewFiles]).toEqual(["plan.md v2"]);
    expect(approved!.outcome).toBe("done");
    expect(review!.events[0]).toMatchObject({ replyTo: { id: "c9" } });
    expect(redo!.events[1]).toMatchObject({ retryOf: "failure" });
    expect(blocked!.exit).toMatchObject({ actor_id: "Sam", created_at: at(35) });
    expect(blocked!.events).toHaveLength(3);
    expect(resume!.events[1]).toMatchObject({ files: ["plan.md v2"], source: "second" });
    expect(approved!.events[0]).toMatchObject({ replyTo: { id: "c49" } });
  });

  it("never borrows today's assignee, assumes a custom stage's role or pairs a review by proximity", () => {
    const timeline = [created, comment(1, { attachments: [upload(1)] }), move(2, "qa", "in_review"), comment(3), move(4, "in_review", "done")];
    const result = workflowHistory({ issue, timeline, inventory: [], tasks: [] }, now);
    expect(result.visits[0]).toMatchObject({ status: "qa", owner: undefined, workflow: undefined });
    expect(result.visits[1]!.events[0]).toMatchObject({ replyTo: undefined });
    expect(result.visits[1]!.reviewFiles.size).toBe(0);
    expect(result.reviewMs).toBeNull();
    expect(result.blockedMs).toBeNull();
  });

  it("does not fabricate a start, elapsed time to closure or wait totals across a missing prefix or gap", () => {
    const timeline = [move(10, "todo", "in_progress"), move(18, "blocked", "in_review")];
    const result = workflowHistory({ issue, timeline }, now);
    expect(result).toMatchObject({ partial: true, elapsedMs: null, reviewMs: null, blockedMs: null, rework: null });
    expect(result.visits.every((v) => v.duration === null)).toBe(true);
    expect(result.visits.at(-1)?.status).toBe("done");
  });

  it("excludes foreign tasks, pending comments, tombstones and mismatched files even on a cached page", () => {
    const inventory = [comment(1, { attachments: [upload(1)] })];
    const timeline = [created, comment(1, { deleted_at: at(3) }), ...inventory, comment(2, { optimistic_status: "failed" }),
      comment(4, { attachments: [{ ...upload(4), workspace_id: "other" }], source_task_id: "foreign" })];
    const tasks = [run("foreign", 2, 4, { issue_id: "sibling" })];
    const result = workflowHistory({ issue: { ...issue, status: "in_progress" }, inventory, timeline, tasks }, now);
    expect(result.visits[0]!.events).toMatchObject([{ files: [], source: undefined }]);
    expect(result.executionMs).toBe(0);
    expect(result.versions.size).toBe(0);
  });

  it("keeps denied run data and unproven retry and duration totals unknown", () => {
    const timeline = [created, move(2, "in_progress", "in_review", handoff), comment(3, { source_task_id: "secret" })];
    const input = { issue: { ...issue, status: "in_review" }, timeline, inventory: [] };
    const result = workflowHistory(input, now);
    expect(result).toMatchObject({ reviewMs: null, retries: null, executionMs: null });
    expect(result.visits[1]).toMatchObject({ brief: undefined, events: [{ source: undefined }] });
    expect(workflowHistory({ ...input, tasks: [run("attempt", 1, 2, { started_at: null, parent_task_id: "missing" })] }, now))
      .toMatchObject({ reviewMs: null, retries: null, executionMs: null });
  });

  it("keeps files outside the activity window unassigned, even with a direct review reply later", () => {
    const inventory = [comment(1, { attachments: [upload(1)] })];
    const timeline = [
      move(10, "todo", "in_review"), comment(12, { parent_id: "c1" }), move(13, "in_review", "done"),
    ];
    const history = workflowHistory({ issue, inventory, timeline, tasks: [] }, now);
    expect(history.visits[0]).toMatchObject({ status: undefined, duration: null, events: [{ files: ["plan.md v1"] }] });
    expect(history.visits[1]!.reviewFiles.size).toBe(0);
    expect(history.partial).toBe(true);
  });

  it("uses the assignee at reply time when a review changes hands", () => {
    const timeline = [
      created, comment(1, { attachments: [upload(1)] }), comment(2, { attachments: [upload(2)] }),
      move(10, "todo", "in_review", handoff),
      activity(11, "assignee_changed", { from_type: "agent", from_id: "Ada", to_type: "member", to_id: "Mina" }),
      comment(12, { parent_id: "c1" }),
      comment(13, { actor_type: "member", actor_id: "Mina", parent_id: "c2" }),
      move(14, "in_review", "done"),
    ];
    const review = workflowHistory({ issue, timeline, inventory: [], tasks: [] }, now).visits[1]!;
    expect(review.owner?.id).toBe("Ada");
    expect([...review.reviewFiles]).toEqual(["plan.md v2"]);
  });

  it("does not pick a file from a multi-file reply, a later upload or a missing inventory", () => {
    const reply = comment(15, { actor_type: "member", actor_id: "Sam", parent_id: "c1" });
    for (const attachments of [
      [upload(1), { ...upload(2), comment_id: "c1", filename: "notes.md" }],
      [{ ...upload(1), created_at: at(18) }],
    ]) {
      const timeline = [created, comment(1, { attachments }), move(10, "todo", "in_review"), reply, move(20, "in_review", "done")];
      const history = workflowHistory({ issue, inventory: [], timeline, tasks: [] }, now);
      expect(history.visits[1]!.reviewFiles.size).toBe(0);
      expect(workflowHistory({ issue, timeline, tasks: [] }, now).visits[1]!.reviewFiles.size).toBe(0);
    }
  });

  it("handles invalid dates and excludes the run that created the issue", () => {
    const bad = { ...activity(2, "blocker_added"), created_at: "bad" };
    const timeline = [created, bad, move(10, "todo", "done")];
    const tasks = [run("create", -5, 1, { kind: "quick_create" })];
    const history = workflowHistory({ issue, timeline, tasks, inventory: [] }, now);
    expect(history).toMatchObject({ partial: true, executionMs: 0, reviewMs: null, blockedMs: null });
    expect(history.visits[0]!.events).toHaveLength(0);
  });

  it("counts an ongoing block and the union of live runs, ignoring queued time", () => {
    const timeline = [created, move(20, "in_progress", "blocked")];
    const tasks = [run("live", 2, 4, { status: "running", completed_at: null }), run("queued", 1, 2, {
      started_at: null, completed_at: null, status: "queued",
    })];
    expect(workflowHistory({ issue: { ...issue, status: "blocked" }, timeline, tasks, inventory: [] }, now))
      .toMatchObject({ elapsedMs: 90 * minute, executionMs: 88 * minute, blockedMs: 70 * minute });
  });
});
