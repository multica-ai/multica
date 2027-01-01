// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { commentRunOutput, buildCommentRunView, isActiveCommentRun, isRunFailureNotice, orderThreadWithRuns, orderTimelineWithRuns, supplementsAfterReply, supplementsBeforeReply, type CommentRun } from "./comment-runs";
import { collectThreadReplies } from "./thread-utils";

const groupCommentRuns = (...args: Parameters<typeof buildCommentRunView>) => buildCommentRunView(...args).runs;

function task(id: string, overrides: Partial<AgentTask> = {}): AgentTask {
  return { id, agent_id: "agent", runtime_id: "runtime", issue_id: "issue", status: "running", priority: 0,
    created_at: "2026-09-07T00:00:00Z", started_at: null, dispatched_at: null, completed_at: null, result: null, error: null, ...overrides };
}
function comment(id: string, overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return { id, type: "comment", actor_type: "member", actor_id: "user", created_at: "2026-09-07T00:00:00Z", ...overrides };
}

describe("groupCommentRuns", () => {
  it("shows a run waiting for verification under the comment that started it", () => {
    const held = task("held", { trigger_comment_id: "input", status: "deferred", needs_verification_from: "user" });
    const scheduled = task("scheduled", { trigger_comment_id: "input", status: "deferred" });
    expect(isActiveCommentRun(held)).toBe(true);
    expect(isActiveCommentRun(scheduled)).toBe(false);
    expect(groupCommentRuns([held], [comment("input")]).get("input")?.map((run) => run.task.id)).toEqual(["held"]);
  });

  it("links earlier agent comments to their transcript under the projected thread", () => {
    const run = task("run", { trigger_comment_id: "input", status: "failed" });
    const output = { actor_type: "agent", source_task_id: run.id } as const;
    const view = buildCommentRunView([run], [
      comment("input"),
      comment("early", output),
      comment("nested", { ...output, parent_id: "early" }),
      comment("deleted", { ...output, deleted_at: "2026-09-07T00:02:00Z" }),
      comment("notice", { ...output, comment_type: "system" }),
      comment("member", { source_task_id: run.id }),
      comment("last", { ...output, created_at: "2026-09-07T01:00:00Z" }),
    ]);
    expect([...view.earlierLogs.get("input")!.entries()]).toEqual([["early", { task: run }], ["nested", { task: run }]]);
    expect(view.runs.get("input")?.map((row) => row.commentId)).toEqual(["last"]);
    expect(view.standaloneRuns).toHaveLength(0);
  });

  it("keeps an unchanged thread's earlier-log map when another thread changes", () => {
    const run = task("run", { trigger_comment_id: "input", status: "completed" });
    const output = { actor_type: "agent", source_task_id: run.id } as const;
    const timeline = [comment("input"), comment("early", output), comment("last", { ...output, created_at: "2026-09-07T01:00:00Z" })];
    const before = buildCommentRunView([run], timeline);
    const after = buildCommentRunView([run], [...timeline, comment("other")], before.runs, undefined, before.earlierLogs);
    expect(after.earlierLogs.get("input")).toBe(before.earlierLogs.get("input"));
    const changed = { ...run, status: "failed" as const };
    expect(buildCommentRunView([changed], timeline, before.runs, undefined, before.earlierLogs).earlierLogs.get("input"))
      .not.toBe(before.earlierLogs.get("input"));
  });

  it("moves one run after each accepted supplement and keeps the final answer in that block", () => {
    const root = comment("root");
    const supplement = comment("supplement", {
      parent_id: root.id,
      created_at: "2026-09-07T00:01:00Z",
      supplement_task_id: "run",
      supplement_status: "delivered",
    });
    const answer = comment("answer", {
      actor_type: "agent",
      source_task_id: "run",
      created_at: "2026-09-07T00:02:00Z",
    });
    const run = task("run", { trigger_comment_id: root.id, delivered_comment_ids: [root.id] });
    const view = buildCommentRunView([run], [root, supplement, answer]);
    expect(view.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: supplement.id,
      commentId: answer.id,
      hasReply: true,
    });
    expect(view.timeline.find((entry) => entry.id === answer.id)?.parent_id).toBe(supplement.id);
  });

  it.each(["queued", "dispatched", "running", "completed"] as const)("waits for a missing trigger before placing a %s run and its reply", (status) => {
    const run = task("run", { status, trigger_comment_id: "trigger",
      delivered_comment_ids: status === "queued" || status === "dispatched" ? [] : ["trigger"] });
    const root = comment("root");
    const trigger = comment("trigger", { parent_id: root.id });
    const before = buildCommentRunView([run], [root]);
    expect(before.standaloneRuns).toEqual([]);
    expect(before.runs.size).toBe(0);
    const reply = comment("answer", { actor_type: "agent", source_task_id: run.id });
    const earlyReply = buildCommentRunView([run], [root, reply]);
    expect(earlyReply.standaloneRuns).toEqual([]);
    expect(earlyReply.timeline.find((entry) => entry.id === reply.id)?.parent_id).toBe(trigger.id);
    const after = buildCommentRunView([run], [root, trigger, reply]);
    expect(after.standaloneRuns).toEqual([]);
    expect(after.runs.get(root.id)).toEqual([{ task: run, anchorCommentId: trigger.id, commentId: reply.id, hasReply: true }]);
  });

  it("waits for the intended merged trigger and preserves retry ancestry", () => {
    const original = task("original", { status: "queued", trigger_comment_id: "new", coalesced_comment_ids: ["old"], delivered_comment_ids: [] });
    const retry = task("retry", { status: "queued", parent_task_id: original.id, delivered_comment_ids: [] });
    const old = comment("old");
    const next = comment("new", { parent_id: old.id });
    const before = buildCommentRunView([original, retry], [old]);
    expect(before.standaloneRuns).toEqual([]);
    expect(before.runs.size).toBe(0);
    const after = buildCommentRunView([original, retry], [old, next]);
    expect(after.runs.get(old.id)?.map((run) => run.anchorCommentId)).toEqual([next.id, next.id]);
    expect(after.standaloneRuns).toEqual([]);
  });

  it("moves a queued run after the latest instruction and keeps the answer there", () => {
    const root = comment("root");
    const first = comment("first", { parent_id: root.id });
    const other = comment("other-thread");
    const second = comment("second", { parent_id: root.id, created_at: "2026-09-07T00:01:00Z" });
    const run = task("run", { status: "queued", trigger_comment_id: first.id });
    const before = buildCommentRunView([run], [root, first, other]);
    const merged = { ...run, trigger_comment_id: second.id, coalesced_comment_ids: [first.id] };
    const awaitingComment = buildCommentRunView([merged], [root, first, other], before.runs);
    expect(awaitingComment.runs.get(root.id)?.[0]?.anchorCommentId).toBe(first.id);
    const after = buildCommentRunView([merged], [root, first, other, second], before.runs);
    expect(after.runs.get(root.id)?.[0]?.anchorCommentId).toBe(second.id);
    expect(after.runs.has(other.id)).toBe(false);
    const answer = comment("answer", { actor_type: "agent", source_task_id: run.id });
    const complete = buildCommentRunView([{ ...merged, status: "completed", delivered_comment_ids: [first.id, second.id] }], [root, first, other, second, answer]);
    expect(complete.runs.get(root.id)?.[0]).toMatchObject({ anchorCommentId: second.id, commentId: answer.id, hasReply: true });
  });

  it.each([
    { status: "queued" as const, deliveredCommentIds: [] },
    { status: "running" as const, deliveredCommentIds: ["first", "latest"] },
  ])("falls back to the latest remaining input when a $status batch anchor is deleted", ({ status, deliveredCommentIds }) => {
    const first = comment("first");
    const latest = comment("latest", { parent_id: first.id, created_at: "2026-09-07T00:01:00Z" });
    const run = task("run", {
      status,
      trigger_comment_id: latest.id,
      coalesced_comment_ids: [first.id],
      delivered_comment_ids: deliveredCommentIds,
    });
    const beforeDelete = buildCommentRunView([run], [first, latest]);
    expect(beforeDelete.runs.get(first.id)?.[0]?.anchorCommentId).toBe(latest.id);

    const afterDelete = buildCommentRunView([run], [first], beforeDelete.runs);
    expect(afterDelete.runs.get(first.id)?.[0])
      .toMatchObject({ anchorCommentId: first.id, commentId: first.id });
    expect(afterDelete.standaloneRuns).toEqual([]);
  });

  it("projects a run reply onto the latest remaining input when its deleted anchor disappears", () => {
    const first = comment("first");
    const latest = comment("latest", { parent_id: first.id, created_at: "2026-09-07T00:01:00Z" });
    const run = task("run", {
      trigger_comment_id: latest.id,
      coalesced_comment_ids: [first.id],
      delivered_comment_ids: [first.id, latest.id],
    });
    const beforeDelete = buildCommentRunView([run], [first, latest]);
    const answer = comment("answer", { actor_type: "agent", source_task_id: run.id });

    const afterDelete = buildCommentRunView([run], [first, answer], beforeDelete.runs);
    expect(afterDelete.runs.get(first.id)?.[0])
      .toMatchObject({ anchorCommentId: first.id, commentId: answer.id, hasReply: true });
    expect(afterDelete.timeline.find((entry) => entry.id === answer.id)?.parent_id).toBe(first.id);
  });

  it("uses timeline order to break ties between same-time inputs", () => {
    const root = comment("root");
    const first = comment("first", { parent_id: root.id });
    const latest = comment("latest", { parent_id: root.id });
    const run = task("run", {
      status: "queued",
      trigger_comment_id: latest.id,
      coalesced_comment_ids: [first.id],
      delivered_comment_ids: [],
    });

    expect(buildCommentRunView([run], [root, first, latest]).runs.get(root.id)?.[0]?.anchorCommentId)
      .toBe(latest.id);
  });

  it("projects chained answers while preserving an assignment reply's thread", () => {
    const first = task("first", { trigger_comment_id: "root" });
    const second = task("second", { trigger_comment_id: "answer-a" });
    const assigned = task("assigned");
    const followup = task("followup", { trigger_comment_id: "nested" });
    const timeline = [comment("root"),
      comment("answer-a", { actor_type: "agent", source_task_id: first.id }),
      comment("answer-b", { actor_type: "agent", source_task_id: second.id }),
      comment("assigned-answer", { parent_id: "root", actor_type: "agent", source_task_id: assigned.id }),
      comment("nested", { parent_id: "assigned-answer" })];
    const view = buildCommentRunView([followup, second, assigned, first], timeline);
    expect(view.runs.get("root")?.map((run) => run.task.id)).toEqual(["assigned", "first", "followup", "second"]);
    expect(view.runs.has("assigned-answer")).toBe(false);
    expect(view.standaloneRuns).toEqual([]);
    expect(view.timeline.find((entry) => entry.id === "answer-a")?.parent_id).toBe("root");
    expect(view.timeline.find((entry) => entry.id === "answer-b")?.parent_id).toBe("answer-a");
    expect(view.timeline.find((entry) => entry.id === "assigned-answer")?.parent_id).toBe("root");
    expect(timeline.find((entry) => entry.id === "assigned-answer")?.parent_id).toBe("root");
  });

  it("keeps an assignment's outputs in their explicit threads and its log with the latest reply", () => {
    const run = task("assigned", { kind: "direct", delivered_comment_ids: [] });
    const root = comment("root");
    const nested = comment("nested", { parent_id: root.id });
    const timeline = [root, nested, comment("other-thread"),
      comment("progress", { actor_type: "agent", source_task_id: run.id }),
      comment("other-reply", { parent_id: "other-thread", actor_type: "agent", source_task_id: run.id }),
      comment("answer", { parent_id: nested.id, actor_type: "agent", source_task_id: run.id,
        created_at: "2026-09-07T00:01:00Z" })];

    const view = buildCommentRunView([run], timeline);
    expect(view.timeline).toEqual(timeline);
    const placement = { task: run, commentId: "answer", anchorCommentId: nested.id, hasReply: true };
    expect(view.runs.get(root.id)).toEqual([placement]);
    expect(view.standaloneRuns).toEqual([]);
    expect(orderThreadWithRuns(root, [nested, timeline[5]!], view.runs.get(root.id)!))
      .toEqual([nested, { run: placement, reply: timeline[5]!, replyTo: undefined }]);
  });

  it("waits for a missing assignment reply parent without promoting the reply", () => {
    const run = task("assigned", { kind: "direct", delivered_comment_ids: [] });
    const answer = comment("answer", { parent_id: "pending-parent", actor_type: "agent", source_task_id: run.id });
    const pending = buildCommentRunView([run], [answer]);
    expect(pending.timeline).toEqual([answer]);
    expect(pending.runs.size).toBe(0);
    expect(pending.standaloneRuns).toEqual([]);

    const loaded = buildCommentRunView([run], [comment("pending-parent"), answer], pending.runs);
    expect(loaded.runs.get("pending-parent")?.[0]?.anchorCommentId).toBe("pending-parent");
    expect(loaded.standaloneRuns).toEqual([]);
  });

  it("moves a run's earlier top-level comments into the thread with its reply", () => {
    // MUL-7548: only the latest comment used to move under the trigger, so it
    // rendered above the run's earlier top-level comments.
    const run = task("run", { trigger_comment_id: "confirm", delivered_comment_ids: ["confirm"] });
    const timeline = [comment("confirm"),
      comment("other-thread"),
      comment("step2", { actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T00:01:00Z" }),
      comment("fan-out", { parent_id: "other-thread", actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T00:02:00Z" }),
      comment("step3", { actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T00:03:00Z" })];
    const view = buildCommentRunView([run], timeline);
    const parentOf = (id: string) => view.timeline.find((entry) => entry.id === id)?.parent_id;
    expect(parentOf("step2")).toBe("confirm");
    expect(parentOf("step3")).toBe("confirm");
    expect(parentOf("fan-out")).toBe("other-thread");
    expect(view.runs.get("confirm")).toEqual([{ task: run, commentId: "step3", anchorCommentId: "confirm", hasReply: true }]);
  });

  it("does not project reply relationships that would create a comment cycle", () => {
    const first = task("first", { trigger_comment_id: "b" });
    const second = task("second", { trigger_comment_id: "a" });
    const timeline = [comment("a", { actor_type: "agent", source_task_id: first.id }),
      comment("b", { actor_type: "agent", source_task_id: second.id })];
    expect(buildCommentRunView([first, second], timeline).timeline).toEqual(timeline);
  });
  it("replaces invalidated queued runs without adding cancelled comment blocks", () => {
    const old = task("old", { status: "cancelled", trigger_comment_id: "root", cancelled_by_comment_change: true });
    const next = task("new", { status: "queued", trigger_comment_id: "root" });
    const later = task("later", { status: "queued", trigger_comment_id: "followup" });
    const tasks = [old, { ...old, id: "second-edit" }, next, later];
    const timeline = [comment("root"), comment("followup", { parent_id: "root" })];
    const grouped = groupCommentRuns(tasks, timeline);
    expect(grouped.get("root")?.map((run) => run.task.id)).toEqual(["later", "new"]);
    expect(buildCommentRunView(tasks, timeline).standaloneRuns).toEqual([]);
    expect(tasks).toHaveLength(4); // Full execution history remains intact.
    const reply = comment("answer", { actor_type: "agent", source_task_id: next.id });
    expect(groupCommentRuns(tasks, [...timeline, reply]).get("root")?.find((run) => run.task.id === next.id))
      .toMatchObject({ anchorCommentId: "root", commentId: "answer", hasReply: true });
  });

  it.each([
    { cancelled_by_comment_change: undefined },
    { cancelled_by_comment_change: false },
    { dispatched_at: "2026-09-07T00:00:01Z" },
    { started_at: "2026-09-07T00:00:01Z" },
    { delivered_comment_ids: ["root"] },
    { status: "failed" as const },
  ])("retains manual cancellation and actual execution: %j", (overrides) => {
    const run = task("old", { status: "cancelled", trigger_comment_id: "root", cancelled_by_comment_change: true, ...overrides });
    expect(groupCommentRuns([run], [comment("root")]).get("root")?.[0]?.task.id).toBe(run.id);
  });

  it("keeps actual replies even when cancellation metadata says the input changed", () => {
    const run = task("old", { status: "cancelled", cancelled_by_comment_change: true });
    const reply = comment("answer", { actor_type: "agent", source_task_id: run.id });
    expect(buildCommentRunView([run], [reply]).standaloneRuns).toHaveLength(1);
    expect(buildCommentRunView([run], []).standaloneRuns).toEqual([]);
  });

  it("hides an unstarted queued run that was switched to another agent", () => {
    const cancelled = task("old", {
      status: "cancelled",
      trigger_comment_id: "root",
      reassigned_to_task_id: "new",
      reassigned_to_agent_id: "codex",
    });
    const replacement = task("new", {
      agent_id: "codex",
      status: "queued",
      trigger_comment_id: "root",
    });
    const view = buildCommentRunView([cancelled, replacement], [comment("root")]);
    expect(view.runs.get("root")?.map((run) => run.task.id)).toEqual(["new"]);
  });
  it("keeps merged runs after their latest delivered input, including nested replies", () => {
    const timeline = [comment("root"), comment("reply", { parent_id: "root" }), comment("nested", { parent_id: "reply" })];
    const run = task("run", { trigger_comment_id: "nested", coalesced_comment_ids: ["root", "reply"], delivered_comment_ids: ["root", "reply", "nested"] });
    expect([...groupCommentRuns([run], timeline)]).toEqual([["root", [{ task: run, commentId: "nested", anchorCommentId: "nested", hasReply: false }]]]);
  });

  it("freezes a claimed run after the latest comment in its delivery receipt", () => {
    const timeline = [
      comment("root"),
      comment("first", { parent_id: "root", created_at: "2026-09-07T00:01:00Z" }),
      comment("second", { parent_id: "root", created_at: "2026-09-07T00:02:00Z" }),
      comment("next-run", { parent_id: "root", created_at: "2026-09-07T00:03:00Z" }),
    ];
    const run = task("run", {
      status: "running",
      trigger_comment_id: "next-run",
      coalesced_comment_ids: ["first", "second"],
      delivered_comment_ids: ["first", "second"],
    });
    expect(groupCommentRuns([run], timeline).get("root")?.[0])
      .toMatchObject({ anchorCommentId: "second", commentId: "second" });
  });

  it.each([{ receipt: [] }, { receipt: ["old"] }])("uses planned comment coverage while queued, even with a delivery receipt of $receipt", ({ receipt }) => {
    const run = task("queued", {
      status: "queued", trigger_comment_id: "new", coalesced_comment_ids: ["old"],
      delivered_comment_ids: receipt,
    });
    const timeline = [comment("old"), comment("new")];
    expect(groupCommentRuns([run], timeline).get("new")).toEqual([
      { task: run, commentId: "new", anchorCommentId: "new", hasReply: false },
    ]);
  });

  it("keeps the trigger position while binding the latest persisted reply", () => {
    const run = task("run", { status: "completed", trigger_comment_id: "root" });
    const timeline = [comment("root"),
      comment("progress", { parent_id: "root", actor_type: "agent", source_task_id: run.id }),
      comment("final", { parent_id: "root", actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T00:01:00Z" }),
      comment("unrelated", { actor_type: "agent", source_task_id: "other" })];
    const map = groupCommentRuns([run], timeline);
    expect(map.get("root")).toEqual([{ task: run, commentId: "final", anchorCommentId: "root", hasReply: true }]);
    expect(map.size).toBe(1);
  });

  it.each(["cancelled", "failed"] as const)("preserves the planned anchor after a queued run is %s before dispatch", (status) => {
    const run = task("stopped", {
      status, trigger_comment_id: "new", coalesced_comment_ids: ["old"],
      delivered_comment_ids: [], completed_at: "2026-09-07T00:01:00Z",
    });
    const retry = task("retry", { status: "queued", parent_task_id: run.id, delivered_comment_ids: [] });
    expect(groupCommentRuns([run, retry], [comment("old"), comment("new")]).get("new")?.map((row) => row.task.id))
      .toEqual(["retry", "stopped"]);
    expect(groupCommentRuns([{ ...run, dispatched_at: "2026-09-07T00:00:30Z" }], [comment("new")]).size).toBe(0);
  });

  it("uses authoritative delivered comments when the newest trigger was not delivered", () => {
    const run = task("run", { trigger_comment_id: "new", coalesced_comment_ids: ["old"], delivered_comment_ids: ["old"] });
    expect(groupCommentRuns([run], [comment("old"), comment("new")]).get("old")?.[0]?.commentId).toBe("old");
    expect(groupCommentRuns([{ ...run, delivered_comment_ids: [] }], [comment("old"), comment("new")]).size).toBe(0);
  });

  it("keeps retries on their original trigger and ignores missing or cyclic ancestry", () => {
    const original = task("original", { trigger_comment_id: "root" });
    const retry = task("retry", { parent_task_id: original.id });
    expect(groupCommentRuns([retry, original], [comment("root")]).get("root")?.map((row) => row.task.id)).toEqual(["original", "retry"]);
    expect(groupCommentRuns([task("a", { parent_task_id: "b" }), task("b", { parent_task_id: "a" })], []).size).toBe(0);
    expect(groupCommentRuns([task("deleted", { trigger_comment_id: "missing" })], []).size).toBe(0);
  });

  it("associates assignment runs with their own replies and preserves unrelated thread references", () => {
    const run = task("assigned");
    const timeline = [comment("delivery", { actor_type: "agent", source_task_id: run.id })];
    const before = groupCommentRuns([run], timeline);
    const after = groupCommentRuns([run, task("other", { trigger_comment_id: "other" })], [...timeline, comment("other")], before);
    expect(after.get("delivery")).toBe(before.get("delivery"));
  });
});

describe("run steers", () => {
  const root = comment("root");
  const run = task("run", { trigger_comment_id: root.id, delivered_comment_ids: [root.id] });
  const steer = (id: string, overrides: Partial<TimelineEntry> = {}) => comment(id, {
    parent_id: root.id,
    content: `steer ${id}`,
    supplements: [{ task_id: run.id, agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T00:01:00Z" }],
    ...overrides,
  });

  it("collects only delivered messages for each run, in timeline order", () => {
    const first = steer("first");
    const pending = steer("pending", { supplements: [{ task_id: run.id, agent_id: "agent", status: "pending" }] });
    const other = steer("other", { supplements: [{ task_id: "other-run", agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T00:01:00Z" }] });
    const second = steer("second", { actor_type: "agent", actor_id: "lead" });
    const [placed] = groupCommentRuns([run], [root, first, pending, other, second]).get(root.id)!;
    expect(placed!.steers).toEqual([
      { id: "first", actorType: "member", actorId: "user", content: "steer first", deliveredAt: "2026-09-07T00:01:00Z" },
      { id: "second", actorType: "agent", actorId: "lead", content: "steer second", deliveredAt: "2026-09-07T00:01:00Z" },
    ]);
  });

  it("gives an earlier comment's log the same delivered messages as the run's latest comment", () => {
    const output = { actor_type: "agent", source_task_id: run.id, parent_id: root.id } as const;
    const view = buildCommentRunView([run], [root, steer("first"), comment("early", output),
      comment("last", { ...output, created_at: "2026-09-07T01:00:00Z" })]);
    expect(view.earlierLogs.get(root.id)?.get("early")?.steers).toEqual(view.runs.get(root.id)?.[0]?.steers);
    expect(view.earlierLogs.get(root.id)?.get("early")?.steers).toHaveLength(1);
  });

  it("keeps a thread's runs when its steers are unchanged and replaces them when one is edited", () => {
    const first = steer("first");
    const previous = groupCommentRuns([run], [root, first]);
    const unrelated = comment("unrelated", { created_at: "2026-09-07T00:05:00Z" });
    expect(groupCommentRuns([run], [root, first, unrelated], previous).get(root.id)).toBe(previous.get(root.id));
    const edited = groupCommentRuns([run], [root, { ...first, content: "edited" }], previous).get(root.id);
    expect(edited).not.toBe(previous.get(root.id));
    expect(edited?.[0]?.steers?.[0]?.content).toBe("edited");
  });

  it("removes a delivered message when its comment is deleted", () => {
    const first = steer("first");
    const previous = groupCommentRuns([run], [root, first]);
    const deleted = { ...first, deleted_at: "2026-09-07T00:02:00Z" };
    const next = groupCommentRuns([run], [root, deleted], previous).get(root.id);
    expect(next).not.toBe(previous.get(root.id));
    expect(next?.[0]?.steers).toBeUndefined();
  });
});

describe("commentRunOutput", () => {
  it("only exposes the completed daemon deliverable and tolerates response drift", () => {
    expect(commentRunOutput(task("r", { status: "completed", result: { comment: "Done" } }))).toBe("Done");
    for (const result of [null, "Done", {}, { comment: 1 }, { comment: " " }]) {
      expect(commentRunOutput(task("r", { status: "completed", result }))).toBeNull();
    }
    expect(commentRunOutput(task("r", { result: { comment: "Still working" } }))).toBeNull();
  });
});

describe("isRunFailureNotice", () => {
  const notice = comment("notice", { actor_type: "agent", comment_type: "system", source_task_id: "run", content: "task cancelled by server" });
  it("matches the platform's failure comment for its own ended run", () => {
    expect(isRunFailureNotice(notice, task("run", { status: "failed" }))).toBe(true);
    expect(isRunFailureNotice(notice, task("run", { status: "cancelled" }))).toBe(true);
  });
  it("leaves authored replies, other runs, and live runs alone", () => {
    expect(isRunFailureNotice({ ...notice, comment_type: "comment" }, task("run", { status: "failed" }))).toBe(false);
    expect(isRunFailureNotice({ ...notice, actor_type: "system" }, task("run", { status: "failed" }))).toBe(false);
    expect(isRunFailureNotice(notice, task("other", { status: "failed" }))).toBe(false);
    expect(isRunFailureNotice(notice, task("run", { status: "running" }))).toBe(false);
  });
});

describe("standaloneCommentRuns", () => {
  it.each(["queued", "dispatched", "running", "failed", "cancelled", "completed"] as const)("keeps an unanchored %s run visible", (status) => {
    const run = task("assignment", { status, delivered_comment_ids: [] });
    expect(buildCommentRunView([run], []).standaloneRuns)
      .toEqual([{ task: run, hasReply: false }]);
  });

  it("omits the issue-producing quick-create run from Activity", () => {
    const quickCreate = task("quick-create", { kind: "quick_create", status: "completed" });
    const assignment = task("assignment", { kind: "direct", status: "completed" });
    expect(buildCommentRunView([quickCreate, assignment], []).standaloneRuns)
      .toEqual([{ task: assignment, hasReply: false }]);
  });

  it("keeps assignment slots after replies arrive and excludes comment-triggered slots", () => {
    const assigned = task("assignment");
    const triggered = task("comment-run", { trigger_comment_id: "trigger" });
    const tasks = [assigned, triggered];
    const timeline = [comment("trigger")];
    expect(buildCommentRunView(tasks, timeline).standaloneRuns.map((run) => run.task.id)).toEqual([assigned.id]);
    const reply = comment("answer", { actor_type: "agent", source_task_id: assigned.id });
    expect(buildCommentRunView(tasks, [...timeline, reply]).standaloneRuns)
      .toEqual([{ task: assigned, commentId: reply.id, anchorCommentId: undefined, hasReply: true }]);
  });
});

describe("orderTimelineWithRuns", () => {
  const order = (topLevel: TimelineEntry[], runs: CommentRun[]) =>
    orderTimelineWithRuns(topLevel, runs, new Map(topLevel.map((entry) => [entry.id, entry])))
      .map((item) => ("task" in item ? item.task.id : item.id));

  // MUL-7211: the reply, not the enqueue, owns the slot. A run enqueued at
  // 10:00 that replies at 10:40 must not sit above a comment written at 10:20.
  it("places a published reply at its own time, not the run's", () => {
    const run = task("run", { status: "completed", created_at: "2026-09-07T10:00:00Z", completed_at: "2026-09-07T10:40:00Z" });
    const midway = comment("midway", { created_at: "2026-09-07T10:20:00Z" });
    const reply = comment("reply", { actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T10:40:00Z" });
    expect(order([midway, reply], [{ task: run, commentId: reply.id, hasReply: true }]))
      .toEqual(["midway", "run"]);
  });

  it("keeps a queue wait from dragging the reply above earlier comments", () => {
    // Enqueued at 10:00, but the agent's previous run held the slot until
    // 11:00 — every comment in between still reads before this reply.
    const run = task("run", { status: "completed", created_at: "2026-09-07T10:00:00Z",
      started_at: "2026-09-07T11:00:00Z", completed_at: "2026-09-07T11:05:00Z" });
    const first = comment("first", { created_at: "2026-09-07T10:30:00Z" });
    const second = comment("second", { created_at: "2026-09-07T10:45:00Z" });
    const reply = comment("reply", { actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T11:05:00Z" });
    expect(order([first, second, reply], [{ task: run, commentId: reply.id, hasReply: true }]))
      .toEqual(["first", "second", "run"]);
  });

  it.each(["queued", "dispatched", "waiting_local_directory", "running"] as const)("keeps a %s run before later comments in enqueue order", (status) => {
    const earlier = task("earlier", { status, created_at: "2026-09-07T10:00:00Z" });
    const later = task("later", { status: "queued", created_at: "2026-09-07T10:30:00Z" });
    const before = comment("before", { created_at: "2026-09-07T09:45:00Z" });
    const between = comment("between", { created_at: "2026-09-07T10:15:00Z" });
    const posted = comment("posted", { created_at: "2026-09-07T10:45:00Z" });
    expect(order([before, between, posted], [{ task: later, hasReply: false }, { task: earlier, hasReply: false }]))
      .toEqual(["before", "earlier", "between", "later", "posted"]);
  });

  it("settles a run that ended without a reply at the time it ended", () => {
    const failed = task("failed", { status: "failed", created_at: "2026-09-07T10:00:00Z", completed_at: "2026-09-07T10:10:00Z" });
    const before = comment("before", { created_at: "2026-09-07T10:05:00Z" });
    const after = comment("after", { created_at: "2026-09-07T10:20:00Z" });
    expect(order([before, after], [{ task: failed, hasReply: false }])).toEqual(["before", "failed", "after"]);
  });

  it("keeps a cancelled run without a reply at its enqueue slot instead of drifting to completed_at", () => {
    const cancelled = task("cancelled", { status: "cancelled", created_at: "2026-09-07T10:00:00Z", completed_at: "2026-09-07T10:30:00Z" });
    const before = comment("before", { created_at: "2026-09-07T09:55:00Z" });
    const later = comment("later", { created_at: "2026-09-07T10:15:00Z" });
    expect(order([before, later], [{ task: cancelled, hasReply: false }])).toEqual(["before", "cancelled", "later"]);
  });

  it("still places a cancelled run that already published a reply at the reply's time", () => {
    const cancelled = task("cancelled", { status: "cancelled", created_at: "2026-09-07T10:00:00Z", completed_at: "2026-09-07T10:30:00Z" });
    const midway = comment("midway", { created_at: "2026-09-07T10:10:00Z" });
    const reply = comment("reply", { actor_type: "agent", source_task_id: cancelled.id, created_at: "2026-09-07T10:20:00Z" });
    expect(order([midway, reply], [{ task: cancelled, commentId: reply.id, hasReply: true }])).toEqual(["midway", "cancelled"]);
  });

  it("keeps an un-replied run after a comment sharing the same whole-second timestamp regardless of id order", () => {
    const same = "2026-09-07T10:00:00Z";
    const ask = comment("zzz-ask", { created_at: same });
    const cancelled = task("aaa-run", { status: "cancelled", created_at: same, completed_at: "2026-09-07T10:10:00Z" });
    expect(order([ask], [{ task: cancelled, anchorCommentId: ask.id, hasReply: false }])).toEqual(["zzz-ask", "aaa-run"]);
  });

  it("replaces the reply's own slot so the comment is not rendered twice", () => {
    const run = task("run", { status: "completed", created_at: "2026-09-07T10:00:00Z", completed_at: "2026-09-07T10:40:00Z" });
    const reply = comment("reply", { actor_type: "agent", source_task_id: run.id, created_at: "2026-09-07T10:40:00Z" });
    expect(order([reply], [{ task: run, commentId: reply.id, hasReply: true }])).toEqual(["run"]);
  });

  it("breaks equal timestamps with the server's created_at then id order", () => {
    const same = "2026-09-07T10:00:00Z";
    expect(order([comment("b", { created_at: same }), comment("a", { created_at: same })], []))
      .toEqual(["a", "b"]);
  });

  // The API serializes timestamps to whole seconds, so a reply sharing one
  // with a neighbouring comment is routine. The run block must tie-break on
  // its reply's id — the row that owns the slot — not on the task behind it,
  // which carries an unrelated enqueue time and id.
  it("breaks a tie between a reply and a comment on the reply's own row", () => {
    const same = "2026-09-07T10:40:00Z";
    const run = task("zzz-task", { status: "completed", created_at: "2026-09-07T10:00:00Z", completed_at: same });
    const reply = comment("bbb-reply", { actor_type: "agent", source_task_id: run.id, created_at: same });
    const neighbour = comment("aaa-comment", { created_at: same });
    const placed: CommentRun = { task: run, commentId: reply.id, hasReply: true };
    expect(order([neighbour, reply], [placed])).toEqual(["aaa-comment", "zzz-task"]);
    expect(order([comment("ccc-comment", { created_at: same }), reply], [placed]))
      .toEqual(["zzz-task", "ccc-comment"]);
  });
});

describe("orderThreadWithRuns", () => {
  const at = (time: string) => `2026-09-23T${time}Z`;
  // Build the thread the way IssueDetail does, then label each row: a reply
  // by id, a run slot by what it renders (its latest comment or its
  // activity), followed by the input it quotes.
  const thread = (tasks: AgentTask[], timeline: TimelineEntry[]) => {
    const view = buildCommentRunView(tasks, timeline);
    const byParent = new Map<string, TimelineEntry[]>();
    for (const entry of view.timeline) {
      if (entry.parent_id) byParent.set(entry.parent_id, [...(byParent.get(entry.parent_id) ?? []), entry]);
    }
    const root = view.timeline.find((entry) => !entry.parent_id)!;
    return orderThreadWithRuns(root, collectThreadReplies(root.id, byParent), view.runs.get(root.id) ?? [])
      .map((row) => !("run" in row) ? row.id
        : (row.reply?.id ?? `run:${row.run.task.id}`) + (row.replyTo ? ` ↩ ${row.replyTo.id}` : ""));
  };
  const answer = (id: string, run: AgentTask, created_at: string, parent_id?: string) =>
    comment(id, { actor_type: "agent", source_task_id: run.id, created_at, parent_id });
  const asked = (id: string, trigger: TimelineEntry, overrides: Partial<AgentTask> = {}) =>
    task(id, { status: "completed", created_at: trigger.created_at, trigger_comment_id: trigger.id,
      delivered_comment_ids: [trigger.id], ...overrides });

  // The MUL-7349 thread: Elon was asked first but replied last, and his
  // review used to render right under the request, above everything after it.
  it("orders agent replies by when they were sent and quotes an input that is not directly above", () => {
    const root = comment("design", { created_at: at("08:00:00") });
    const askElon = comment("ask-elon", { parent_id: root.id, created_at: at("08:15:32") });
    const askSteve = comment("ask-steve", { parent_id: root.id, created_at: at("08:15:41") });
    const elon = asked("elon", askElon);
    const steve = asked("steve", askSteve);
    const timeline = [root, askElon, askSteve, answer("fixed", steve, at("08:23:41"), root.id),
      answer("review", elon, at("08:32:29"), root.id), comment("follow-up", { parent_id: root.id, created_at: at("08:35:05") })];
    expect(thread([elon, steve], timeline))
      .toEqual(["ask-elon", "ask-steve", "fixed", "review ↩ ask-elon", "follow-up"]);
  });

  it("reads as before when one agent answers the comment directly above", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const run = asked("run", ask);
    expect(thread([run], [root, ask, answer("answer", run, at("10:05:00"))])).toEqual(["ask", "answer"]);
    const rootRun = asked("root-run", root);
    expect(thread([rootRun], [root, answer("root-answer", rootRun, at("10:05:00"))])).toEqual(["root-answer"]);
  });

  it("keeps a working run after its input until it replies", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const later = comment("later", { parent_id: root.id, created_at: at("10:02:00") });
    const run = asked("run", root, { status: "running", started_at: at("10:00:05") });
    expect(thread([run], [root, later])).toEqual(["run:run", "later"]);
    expect(thread([run], [root, later, answer("answer", run, at("10:04:00"))])).toEqual(["later", "answer ↩ root"]);
  });

  it("keeps parallel working runs with their inputs until each replies", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const askA = comment("ask-a", { parent_id: root.id, created_at: at("10:01:00") });
    const askB = comment("ask-b", { parent_id: root.id, created_at: at("10:02:00") });
    const a = asked("a", askA, { status: "running" });
    const b = asked("b", askB, { status: "running" });
    expect(thread([a, b], [root, askA, askB])).toEqual(["ask-a", "run:a", "ask-b", "run:b"]);
    const answerB = answer("answer-b", b, at("10:05:00"));
    expect(thread([a, b], [root, askA, askB, answerB])).toEqual(["ask-a", "run:a", "ask-b", "answer-b"]);
    expect(thread([a, b], [root, askA, askB, answerB, answer("answer-a", a, at("10:06:00"))]))
      .toEqual(["ask-a", "ask-b", "answer-b", "answer-a ↩ ask-a"]);
  });

  it("keeps working runs on one input in enqueue order, after that input's other runs", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const first = asked("first", ask, { status: "running" });
    const second = asked("second", ask, { status: "queued", delivered_comment_ids: [] });
    expect(thread([first, second], [root, ask, comment("later", { parent_id: root.id, created_at: at("10:02:00") })]))
      .toEqual(["ask", "run:first", "run:second ↩ ask", "later"]);
  });

  // MUL-7548 kept one run's comments together at its latest one; each now
  // reads at its own time, so a comment written in between stays between.
  it("places each comment a run posts at its own time", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const run = asked("run", root);
    const progress = answer("progress", run, at("10:01:00"));
    const final = answer("final", run, at("10:03:00"));
    expect(thread([run], [root, progress, final])).toEqual(["progress", "final"]);
    const aside = comment("aside", { parent_id: root.id, created_at: at("10:02:00") });
    expect(thread([run], [root, progress, aside, final])).toEqual(["progress", "aside", "final ↩ root"]);
  });

  // A retry answers the same input as the attempt it retries, but it starts
  // after that attempt ended; it reads below it, not above (MUL-7692).
  it("keeps a retry below the attempt it retries", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const failed = asked("failed", ask, { status: "failed", started_at: at("10:01:05"), completed_at: at("10:14:00") });
    const notice = comment("notice", { actor_type: "agent", comment_type: "system", source_task_id: failed.id,
      parent_id: ask.id, created_at: at("10:14:00") });
    const retry = asked("retry", ask, { status: "running", created_at: at("10:20:00"), parent_task_id: failed.id });
    const later = comment("later", { parent_id: root.id, created_at: at("10:25:00") });
    expect(thread([failed, retry], [root, ask, notice])).toEqual(["ask", "notice", "run:retry ↩ ask"]);
    expect(thread([failed, retry], [root, ask, notice, later])).toEqual(["ask", "notice", "run:retry ↩ ask", "later"]);
    const unanswered = asked("unanswered", ask, { status: "failed", completed_at: at("10:14:00") });
    const again = asked("again", ask, { status: "queued", delivered_comment_ids: [], created_at: at("10:20:00"),
      parent_task_id: unanswered.id });
    expect(thread([unanswered, again], [root, ask])).toEqual(["ask", "run:unanswered", "run:again ↩ ask"]);
  });

  it("settles a run that ended without replying at the time it ended", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const failed = asked("failed", root, { status: "failed", started_at: at("10:00:10"), completed_at: at("10:05:00") });
    const timeline = [root, comment("before", { parent_id: root.id, created_at: at("10:01:00") }),
      comment("after", { parent_id: root.id, created_at: at("10:10:00") })];
    expect(thread([failed], timeline)).toEqual(["before", "run:failed ↩ root", "after"]);
  });

  it("keeps a cancelled earlier run anchored instead of drifting below later comments and active runs", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const askFirst = comment("ask-first", { parent_id: root.id, created_at: at("10:05:00") });
    const askSecond = comment("ask-second", { parent_id: root.id, created_at: at("10:15:00") });
    const cancelled = asked("cancelled", askFirst, {
      status: "cancelled",
      started_at: at("10:05:05"),
      completed_at: at("10:20:00"),
    });
    const next = asked("next", askSecond, {
      status: "running",
      dispatched_at: at("10:20:00"),
      started_at: at("10:21:00"),
    });
    expect(thread([cancelled, next], [root, askFirst, askSecond]))
      .toEqual(["ask-first", "run:cancelled", "ask-second", "run:next"]);
  });

  it("keeps a cancelled queued run under its input instead of drifting past later comments", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const askFirst = comment("ask-first", { parent_id: root.id, created_at: at("10:01:00") });
    const askSecond = comment("ask-second", { parent_id: root.id, created_at: at("10:05:00") });
    const later = comment("later", { parent_id: root.id, created_at: at("10:08:00") });
    const running = asked("running", askFirst, { status: "running", started_at: at("10:01:05") });
    const cancelledQueued = asked("cancelled-queued", askSecond, {
      status: "cancelled",
      delivered_comment_ids: [],
      completed_at: at("10:12:00"),
    });
    expect(thread([running, cancelledQueued], [root, askFirst, askSecond, later]))
      .toEqual(["ask-first", "run:running", "ask-second", "run:cancelled-queued", "later"]);
  });

  it("keeps a retry below a cancelled attempt on the same input", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const cancelled = asked("cancelled", ask, { status: "cancelled", started_at: at("10:01:05"), completed_at: at("10:14:00") });
    const retry = asked("retry", ask, { status: "running", created_at: at("10:20:00"), parent_task_id: cancelled.id });
    expect(thread([cancelled, retry], [root, ask])).toEqual(["ask", "run:cancelled", "run:retry ↩ ask"]);
  });

  it("keeps a cancelled run below a later comment merged into it", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const merged = comment("merged", { parent_id: root.id, created_at: at("10:03:00") });
    const later = comment("later", { parent_id: root.id, created_at: at("10:05:00") });
    const queued = asked("run", ask, { status: "queued", trigger_comment_id: merged.id,
      coalesced_comment_ids: [ask.id], delivered_comment_ids: [] });
    const expected = ["ask", "merged", "run:run", "later"];
    expect(thread([queued], [root, ask, merged, later])).toEqual(expected);
    expect(thread([{ ...queued, status: "cancelled", completed_at: at("10:10:00") }], [root, ask, merged, later]))
      .toEqual(expected);
  });

  it("keeps a cancelled run below a message delivered while it ran", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const steer = comment("steer", { parent_id: root.id, created_at: at("10:03:00"),
      supplements: [{ task_id: "run", agent_id: "agent", status: "delivered", delivered_at: at("10:03:01") }] });
    const later = comment("later", { parent_id: root.id, created_at: at("10:05:00") });
    const running = asked("run", ask, { status: "running", started_at: at("10:01:05") });
    const expected = ["ask", "steer", "run:run", "later"];
    expect(thread([running], [root, ask, steer, later])).toEqual(expected);
    expect(thread([{ ...running, status: "cancelled", completed_at: at("10:10:00") }], [root, ask, steer, later]))
      .toEqual(expected);
  });

  it("keeps two runs on one input in enqueue order when the later one is cancelled", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00") });
    const first = asked("first", ask, { status: "running", started_at: at("10:03:00") });
    const second = asked("second", ask, { status: "queued", created_at: at("10:02:00"), delivered_comment_ids: [] });
    const expected = ["ask", "run:first", "run:second ↩ ask"];
    expect(thread([first, second], [root, ask])).toEqual(expected);
    expect(thread([first, { ...second, status: "cancelled", completed_at: at("10:04:00") }], [root, ask])).toEqual(expected);
  });

  it("places a retry below other cancelled runs enqueued before it", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const askFirst = comment("ask-first", { parent_id: root.id, created_at: at("10:01:00") });
    const askSecond = comment("ask-second", { parent_id: root.id, created_at: at("10:02:00") });
    const first = asked("first", askFirst, { status: "cancelled", completed_at: at("10:03:00") });
    const second = asked("second", askSecond, { status: "cancelled", completed_at: at("10:04:00") });
    const retry = asked("retry", askFirst, { status: "running", created_at: at("10:05:00"), parent_task_id: first.id });
    expect(thread([first, second, retry], [root, askFirst, askSecond]))
      .toEqual(["ask-first", "run:first", "ask-second", "run:second", "run:retry ↩ ask-first"]);
  });

  it("does not quote a deleted input", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const ask = comment("ask", { parent_id: root.id, created_at: at("10:01:00"), content: "", deleted_at: at("10:03:00") });
    const run = asked("run", ask);
    const timeline = [root, ask, comment("kept", { parent_id: ask.id, created_at: at("10:02:00") }), answer("answer", run, at("10:05:00"))];
    expect(thread([run], timeline)).toEqual(["ask", "kept", "answer"]);
  });

  it("redirects recovery runs anchored on hidden delegated-failure signals", () => {
    const root = comment("root", { created_at: at("10:00:00") });
    const sameIssueRecovery = task("rec-same", {
      status: "running",
      created_at: at("10:02:00"),
      trigger_comment_id: "signal-same",
      delivered_comment_ids: ["signal-same"],
    });
    const crossIssueRecovery = task("rec-cross", {
      status: "running",
      created_at: at("10:03:00"),
      trigger_comment_id: "signal-cross",
      delivered_comment_ids: ["signal-cross"],
    });
    const redirects = new Map<string, string | null>([
      ["signal-same", root.id],
      ["signal-cross", null],
    ]);
    const view = buildCommentRunView(
      [sameIssueRecovery, crossIssueRecovery],
      [root],
      new Map(),
      redirects,
    );
    expect(view.runs.get(root.id)?.map((r) => r.task.id)).toEqual(["rec-same"]);
    expect(view.standaloneRuns.map((r) => r.task.id)).toEqual(["rec-cross"]);
  });
});

describe("supplementsBeforeReply and late guidance anchoring", () => {
  const root = comment("root", { created_at: "2026-09-07T10:24:15Z" });
  const reply = comment("reply", {
    actor_type: "agent",
    actor_id: "agent",
    source_task_id: "run",
    parent_id: "root",
    created_at: "2026-09-07T10:42:16Z",
  });
  const late = comment("late", {
    parent_id: "root",
    created_at: "2026-09-07T10:43:17Z",
    supplements: [{ task_id: "run", agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T10:43:17.513Z" }],
  });
  const run = task("run", {
    status: "completed",
    created_at: "2026-09-07T10:24:15Z",
    trigger_comment_id: "root",
    delivered_comment_ids: ["root"],
    supplement_comment_ids: ["late"],
  });
  const comments = new Map([root, reply, late].map((entry) => [entry.id, entry]));
  const receipt = (status: "delivered" | "pending" | "failed", delivered_at?: string) =>
    ({ supplements: [{ task_id: "run", agent_id: "agent", status, delivered_at }] });

  it("drops guidance that arrived after the run's reply", () => {
    expect(supplementsBeforeReply(["late"], comments, reply, "run")).toEqual([]);
  });

  it("judges by when the guidance reached this run, not when it was written", () => {
    const writtenEarly = comment("writtenEarly", {
      created_at: "2026-09-07T10:42:00Z",
      ...receipt("delivered", "2026-09-07T10:42:30.250Z"),
    });
    const sameSecond = comment("sameSecond", {
      created_at: "2026-09-07T10:41:00Z",
      ...receipt("delivered", "2026-09-07T10:42:16.800Z"),
    });
    const inFlight = comment("inFlight", { created_at: "2026-09-07T10:40:00Z", ...receipt("pending") });
    const failedOld = comment("failedOld", { created_at: "2026-09-07T10:40:00Z", ...receipt("failed") });
    const deliveredUntimed = comment("deliveredUntimed", { created_at: "2026-09-07T10:40:00Z", ...receipt("delivered") });
    const all = new Map([...comments, ...[writtenEarly, sameSecond, inFlight, failedOld, deliveredUntimed].map((e) => [e.id, e] as const)]);
    expect(supplementsBeforeReply(["writtenEarly", "sameSecond", "inFlight", "failedOld", "deliveredUntimed"], all, reply, "run"))
      .toEqual(["sameSecond", "deliveredUntimed"]);
  });

  it("keeps guidance before the reply, guidance not loaded yet, and everything while there is no reply", () => {
    const early = comment("early", { created_at: "2026-09-07T10:30:00Z" });
    const withEarly = new Map(comments).set(early.id, early);
    expect(supplementsBeforeReply(["early", "missing", "late"], withEarly, reply, "run")).toEqual(["early", "missing"]);
    expect(supplementsBeforeReply(["late"], comments, undefined, "run")).toEqual(["late"]);
  });

  it("anchors the run to the input it answered, not the late guidance", () => {
    const view = buildCommentRunView([run], [root, reply, late]);
    expect(view.runs.get(root.id)?.[0]).toMatchObject({ anchorCommentId: root.id, commentId: reply.id, hasReply: true });
    expect(view.timeline.find((entry) => entry.id === reply.id)?.parent_id).toBe(root.id);

    const replies = view.timeline.filter((entry) => entry.parent_id === root.id);
    const rows = orderThreadWithRuns(root, replies, view.runs.get(root.id) ?? []);
    const slot = rows.find((row) => "run" in row);
    expect(slot && "run" in slot ? slot.replyTo : undefined).toBeUndefined();
    const order = rows.map((row) => ("run" in row ? `run:${row.reply?.id}` : row.id));
    expect(order).toEqual(["run:reply", "late"]);
  });

  it("shows live run block below the latest post-reply steer while active, then collapses into the next reply", () => {
    const activeRun = task("run", {
      status: "running",
      created_at: "2026-09-07T10:24:15Z",
      trigger_comment_id: "root",
      delivered_comment_ids: ["root"],
      supplement_comment_ids: ["late"],
    });
    const steer2 = comment("steer2", {
      parent_id: "root",
      created_at: "2026-09-07T10:44:00Z",
      supplements: [{ task_id: "run", agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T10:44:01Z" }],
    });

    // 1. Single post-reply steer while running: live run moves below `late`, earlier `reply` stays in place with earlierLogs.
    const steeredView = buildCommentRunView([activeRun], [root, reply, late]);
    expect(steeredView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: late.id,
      commentId: late.id,
      hasReply: false,
    });
    expect(steeredView.timeline.find((e) => e.id === reply.id)?.parent_id).toBe(root.id);
    expect(steeredView.earlierLogs.get(root.id)?.get(reply.id)?.task.id).toBe("run");
    const steeredRows = orderThreadWithRuns(
      root,
      steeredView.timeline.filter((e) => e.parent_id === root.id),
      steeredView.runs.get(root.id) ?? [],
    );
    expect(steeredRows.map((row) => ("run" in row ? `live:${row.run.anchorCommentId}` : row.id))).toEqual([
      "reply",
      "late",
      "live:late",
    ]);

    // 2. Second steer arrives while still running: live run moves below `steer2`.
    const multiRun = { ...activeRun, supplement_comment_ids: ["late", "steer2"] };
    const multiView = buildCommentRunView([multiRun], [root, reply, late, steer2], steeredView.runs, undefined, steeredView.earlierLogs);
    expect(multiView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: steer2.id,
      commentId: steer2.id,
      hasReply: false,
    });
    const multiRows = orderThreadWithRuns(
      root,
      multiView.timeline.filter((e) => e.parent_id === root.id),
      multiView.runs.get(root.id) ?? [],
    );
    expect(multiRows.map((row) => ("run" in row ? `live:${row.run.anchorCommentId}` : row.id))).toEqual([
      "reply",
      "late",
      "steer2",
      "live:steer2",
    ]);

    // 3. Agent posts a new reply after steer2: run collapses back into the new reply's header; earlier reply remains in earlierLogs.
    const reply2 = comment("reply2", {
      actor_type: "agent",
      actor_id: "agent",
      source_task_id: "run",
      parent_id: "root",
      created_at: "2026-09-07T10:50:00Z",
    });
    const repliedView = buildCommentRunView([multiRun], [root, reply, late, steer2, reply2], multiView.runs, undefined, multiView.earlierLogs);
    expect(repliedView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: steer2.id,
      commentId: reply2.id,
      hasReply: true,
    });
    expect(repliedView.earlierLogs.get(root.id)?.has(reply.id)).toBe(true);
    expect(repliedView.earlierLogs.get(root.id)?.has(reply2.id)).toBe(false);
    const repliedRows = orderThreadWithRuns(
      root,
      repliedView.timeline.filter((e) => e.id !== root.id),
      repliedView.runs.get(root.id) ?? [],
    );
    expect(repliedRows.map((row) => ("run" in row ? `run:${row.reply?.id}` : row.id))).toEqual([
      "reply",
      "late",
      "steer2",
      "run:reply2",
    ]);
  });

  it("handles pending/failed/deleted post-reply steers and top-level assignment steer without cycles", () => {
    // 1. Failed post-reply steer must NOT detach the run from reply; pending post-reply steer DOES show live run immediately.
    const failedSteer = comment("failedSteer", {
      parent_id: "root",
      created_at: "2026-09-07T10:43:00Z",
      ...receipt("failed"),
    });
    const pendingSteer = comment("pendingSteer", {
      parent_id: "root",
      created_at: "2026-09-07T10:43:05Z",
      ...receipt("pending"),
    });
    const deletedSteer = comment("deletedSteer", {
      parent_id: "root",
      created_at: "2026-09-07T10:43:10Z",
      deleted_at: "2026-09-07T10:43:12Z",
      ...receipt("delivered", "2026-09-07T10:43:11Z"),
    });
    const map = new Map([root, reply, failedSteer, pendingSteer, deletedSteer].map((e) => [e.id, e]));
    expect(supplementsAfterReply(["failedSteer", "deletedSteer"], map, reply, "run")).toEqual([]);
    expect(supplementsAfterReply(["failedSteer", "pendingSteer", "deletedSteer"], map, reply, "run")).toEqual(["pendingSteer"]);

    // 2. Assignment run whose reply IS the thread root, steered by a reply directly under that root: no cycle, earlierLogs on root, live run under steer.
    const assigned = task("assigned", { status: "running", kind: "direct", delivered_comment_ids: [] });
    const rootReply = comment("rootReply", {
      actor_type: "agent",
      actor_id: "agent",
      source_task_id: assigned.id,
      created_at: "2026-09-07T10:25:00Z",
    });
    const followSteer = comment("followSteer", {
      parent_id: rootReply.id,
      created_at: "2026-09-07T10:26:00Z",
      supplements: [{ task_id: assigned.id, agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T10:26:01Z" }],
    });
    const view = buildCommentRunView([assigned], [rootReply, followSteer]);
    expect(view.standaloneRuns).toEqual([]);
    expect(view.runs.get(rootReply.id)?.[0]).toMatchObject({
      anchorCommentId: followSteer.id,
      commentId: followSteer.id,
      hasReply: false,
    });
    expect(view.earlierLogs.get(rootReply.id)?.get(rootReply.id)?.task.id).toBe(assigned.id);
    expect(view.timeline.find((e) => e.id === rootReply.id)?.parent_id).toBeUndefined();
    const rows = orderThreadWithRuns(
      rootReply,
      view.timeline.filter((e) => e.parent_id === rootReply.id),
      view.runs.get(rootReply.id) ?? [],
    );
    expect(rows.map((row) => ("run" in row ? `live:${row.run.anchorCommentId}` : row.id))).toEqual([
      "followSteer",
      "live:followSteer",
    ]);

    // 3. Top-level steer comment on an active already-replied run shows live run under that top-level comment without breaking the earlier thread.
    const topSteer = comment("topSteer", {
      created_at: "2026-09-07T10:45:00Z",
      supplements: [{ task_id: "run", agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T10:45:01Z" }],
    });
    const activeRun = task("run", {
      status: "running",
      created_at: "2026-09-07T10:24:15Z",
      trigger_comment_id: "root",
      delivered_comment_ids: ["root"],
      supplement_comment_ids: ["topSteer"],
    });
    const crossThreadView = buildCommentRunView([activeRun], [root, reply, topSteer]);
    expect(crossThreadView.runs.get(root.id)).toBeUndefined();
    expect(crossThreadView.earlierLogs.get(root.id)?.get(reply.id)?.task.id).toBe("run");
    expect(crossThreadView.runs.get(topSteer.id)?.[0]).toMatchObject({
      anchorCommentId: topSteer.id,
      commentId: topSteer.id,
      hasReply: false,
    });
    const topSteerRows = orderThreadWithRuns(topSteer, [], crossThreadView.runs.get(topSteer.id) ?? []);
    expect(topSteerRows.map((row) => ("run" in row ? `live:${row.run.anchorCommentId}` : row.id))).toEqual([
      "live:topSteer",
    ]);
  });

  it("keeps live run under a same-second post-reply steer across pending -> delivered -> reload, preserves earlier-written same-second delivery, and collapses on same-second R2", () => {
    const activeRun = task("run", {
      status: "running",
      created_at: "2026-09-07T10:24:15Z",
      trigger_comment_id: "root",
      delivered_comment_ids: ["root"],
      supplement_comment_ids: ["c2-later"],
    });
    const r1 = comment("c1-r1", {
      actor_type: "agent",
      actor_id: "agent",
      source_task_id: "run",
      parent_id: "root",
      created_at: "2026-09-07T10:42:00Z",
    });
    const laterPending = comment("c2-later", {
      parent_id: "root",
      created_at: "2026-09-07T10:42:00Z",
      ...receipt("pending"),
    });
    const laterDeliveredWhole = { ...laterPending, ...receipt("delivered", "2026-09-07T10:42:00Z") };
    const laterDeliveredMs = { ...laterPending, ...receipt("delivered", "2026-09-07T10:42:00.500Z") };

    // 1. Pending -> delivered (whole second and ms) -> cold reload all keep live run under c2-later and keep c1-r1 under root.
    const v1 = buildCommentRunView([activeRun], [root, r1, laterPending]);
    const v2Whole = buildCommentRunView([activeRun], [root, r1, laterDeliveredWhole], v1.runs, undefined, v1.earlierLogs);
    const v2Ms = buildCommentRunView([activeRun], [root, r1, laterDeliveredMs], v1.runs, undefined, v1.earlierLogs);
    const coldWhole = buildCommentRunView([activeRun], [root, r1, laterDeliveredWhole]);
    const coldMs = buildCommentRunView([activeRun], [root, r1, laterDeliveredMs]);
    for (const view of [v1, v2Whole, v2Ms, coldWhole, coldMs]) {
      expect(view.runs.get(root.id)?.[0]).toMatchObject({
        anchorCommentId: "c2-later",
        commentId: "c2-later",
        hasReply: false,
      });
      expect(view.timeline.find((entry) => entry.id === "c1-r1")?.parent_id).toBe(root.id);
      expect(view.earlierLogs.get(root.id)?.get("c1-r1")?.task.id).toBe("run");
    }

    // 2. Earlier-written steer delivered in the same second as r1 still belongs before r1 (not post-reply).
    const writtenEarlierSameSec = comment("c0-early", {
      parent_id: "root",
      created_at: "2026-09-07T10:41:00Z",
      ...receipt("delivered", "2026-09-07T10:42:00.800Z"),
    });
    const earlyRun = { ...activeRun, supplement_comment_ids: ["c0-early"] };
    const earlyView = buildCommentRunView([earlyRun], [root, writtenEarlierSameSec, r1]);
    expect(earlyView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: "c0-early",
      commentId: "c1-r1",
      hasReply: true,
    });
    expect(earlyView.earlierLogs.get(root.id)).toBeUndefined();

    // 3. Same-second R2 published after c2-later collapses cleanly back into R2's header.
    const r2 = comment("c3-r2", {
      actor_type: "agent",
      actor_id: "agent",
      source_task_id: "run",
      parent_id: "root",
      created_at: "2026-09-07T10:42:00Z",
    });
    const collapsedView = buildCommentRunView(
      [activeRun],
      [root, r1, laterDeliveredMs, r2],
      v2Ms.runs,
      undefined,
      v2Ms.earlierLogs,
    );
    expect(collapsedView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: "c2-later",
      commentId: "c3-r2",
      hasReply: true,
    });
    expect(collapsedView.earlierLogs.get(root.id)?.has("c1-r1")).toBe(true);
    expect(collapsedView.earlierLogs.get(root.id)?.has("c3-r2")).toBe(false);
    const collapsedRows = orderThreadWithRuns(
      root,
      collapsedView.timeline.filter((e) => e.id !== root.id),
      collapsedView.runs.get(root.id) ?? [],
    );
    expect(collapsedRows.map((row) => ("run" in row ? `run:${row.reply?.id}` : row.id))).toEqual([
      "c1-r1",
      "c2-later",
      "run:c3-r2",
    ]);
  });

  it("keeps the row below post-reply guidance when stopped or failed, and folds back on silent completion", () => {
    const activeRun = task("run", {
      status: "running",
      created_at: "2026-09-07T10:24:15Z",
      trigger_comment_id: "root",
      delivered_comment_ids: ["root"],
      supplement_comment_ids: ["late"],
    });
    const laterComment = comment("laterComment", {
      parent_id: "root",
      created_at: "2026-09-07T10:44:00Z",
    });

    const activeView = buildCommentRunView([activeRun], [root, reply, late, laterComment]);
    const activeOrder = orderThreadWithRuns(
      root,
      activeView.timeline.filter((e) => e.id !== root.id),
      activeView.runs.get(root.id) ?? [],
    ).map((row) => ("run" in row ? `run:${row.run.anchorCommentId}:${row.run.hasReply}` : row.id));
    expect(activeOrder).toEqual(["reply", "late", "run:late:false", "laterComment"]);

    // 1. Stopping (cancelling) the steered run keeps its card in the exact same
    // slot below `late` instead of jumping back up onto `reply` (#13545).
    const cancelledRun = {
      ...activeRun,
      status: "cancelled" as const,
      completed_at: "2026-09-07T10:45:00Z",
    };
    const cancelledView = buildCommentRunView(
      [cancelledRun],
      [root, reply, late, laterComment],
      activeView.runs,
      undefined,
      activeView.earlierLogs,
    );
    expect(cancelledView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: late.id,
      commentId: late.id,
      hasReply: false,
    });
    expect(cancelledView.earlierLogs.get(root.id)?.get(reply.id)?.task.id).toBe("run");
    const cancelledOrder = orderThreadWithRuns(
      root,
      cancelledView.timeline.filter((e) => e.id !== root.id),
      cancelledView.runs.get(root.id) ?? [],
    ).map((row) => ("run" in row ? `run:${row.run.anchorCommentId}:${row.run.hasReply}` : row.id));
    expect(cancelledOrder).toEqual(activeOrder);

    // 2. Failing without a system failure notice keeps the failed card below
    // `late` (sorted by completed_at) instead of attaching it to `reply`, and
    // preserves earlierLogs on `reply`.
    const failedRun = {
      ...activeRun,
      status: "failed" as const,
      completed_at: "2026-09-07T10:45:00Z",
      error: "process exited with code 1",
    };
    const failedView = buildCommentRunView([failedRun], [root, reply, late]);
    expect(failedView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: late.id,
      commentId: late.id,
      hasReply: false,
    });
    expect(failedView.earlierLogs.get(root.id)?.get(reply.id)?.task.id).toBe("run");
    const failedRows = orderThreadWithRuns(
      root,
      failedView.timeline.filter((e) => e.id !== root.id),
      failedView.runs.get(root.id) ?? [],
    );
    expect(failedRows.map((row) => ("run" in row ? `failed:${row.run.anchorCommentId}` : row.id))).toEqual([
      "reply",
      "late",
      "failed:late",
    ]);

    // 3. Failing WITH a platform failure notice comment anchors at the notice
    // below `late` and keeps earlierLogs on the earlier `reply`.
    const failureNotice = comment("failureNotice", {
      actor_type: "agent",
      actor_id: "agent",
      comment_type: "system",
      source_task_id: "run",
      parent_id: "root",
      created_at: "2026-09-07T10:45:00Z",
    });
    const failedWithNoticeView = buildCommentRunView([failedRun], [root, reply, late, failureNotice]);
    expect(failedWithNoticeView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: late.id,
      commentId: failureNotice.id,
      hasReply: true,
    });
    expect(failedWithNoticeView.earlierLogs.get(root.id)?.get(reply.id)?.task.id).toBe("run");
    const failedWithNoticeRows = orderThreadWithRuns(
      root,
      failedWithNoticeView.timeline.filter((e) => e.id !== root.id),
      failedWithNoticeView.runs.get(root.id) ?? [],
    );
    expect(failedWithNoticeRows.map((row) => ("run" in row ? `notice:${row.reply?.id}` : row.id))).toEqual([
      "reply",
      "late",
      "notice:failureNotice",
    ]);

    // 4. Completing without another reply folds cleanly back into `reply`'s header.
    const completedRun = {
      ...activeRun,
      status: "completed" as const,
      completed_at: "2026-09-07T10:45:00Z",
    };
    const completedView = buildCommentRunView([completedRun], [root, reply, late]);
    expect(completedView.runs.get(root.id)?.[0]).toMatchObject({
      anchorCommentId: root.id,
      commentId: reply.id,
      hasReply: true,
    });
    expect(completedView.earlierLogs.get(root.id)).toBeUndefined();
    const completedRows = orderThreadWithRuns(
      root,
      completedView.timeline.filter((e) => e.id !== root.id),
      completedView.runs.get(root.id) ?? [],
    );
    expect(completedRows.map((row) => ("run" in row ? `run:${row.reply?.id}` : row.id))).toEqual([
      "run:reply",
      "late",
    ]);
  });
});
