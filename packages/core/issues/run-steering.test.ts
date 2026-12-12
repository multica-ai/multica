// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "../types";
import { agentRunState, commentSupplementReceipts, deliveredSteersForTask, isTopLevelLaneTask, matchesThreadLaneTask, recipientActions, recipientRouting, resolveRecipientAction, TASK_SUPPLEMENT_CAPABILITY } from "./run-steering";

function task(over: Partial<AgentTask>): AgentTask {
  return {
    id: "task", agent_id: "agent", issue_id: "issue", status: "running", priority: 0,
    dispatched_at: null, started_at: null, completed_at: null, result: null, error: null,
    created_at: "2026-09-23T00:00:00Z", ...over,
  } as AgentTask;
}

describe("agentRunState", () => {
  it("reports a steerable running turn only with the negotiated capability and permission", () => {
    const steerable = task({ supplement_capability: TASK_SUPPLEMENT_CAPABILITY, can_supplement: true });
    expect(agentRunState([steerable], "agent")).toEqual({ kind: "running", task: steerable, steerable: true });
    const unsupported = task({ can_supplement: true });
    expect(agentRunState([unsupported], "agent")).toMatchObject({ kind: "running", steerable: false });
    const forbidden = task({ supplement_capability: TASK_SUPPLEMENT_CAPABILITY, can_supplement: false });
    expect(agentRunState([forbidden], "agent")).toMatchObject({ kind: "running", steerable: false });
  });

  it("prefers the running turn over a queued follow-up for the same agent", () => {
    const queued = task({ id: "next", status: "queued" });
    const running = task({ id: "now" });
    expect(agentRunState([queued, running], "agent")).toMatchObject({ kind: "running", task: { id: "now" } });
  });

  it("separates a starting turn from a queued one and ignores other agents", () => {
    expect(agentRunState([task({ status: "dispatched" })], "agent").kind).toBe("starting");
    expect(agentRunState([task({ status: "waiting_local_directory" })], "agent").kind).toBe("starting");
    expect(agentRunState([task({ status: "deferred" })], "agent").kind).toBe("queued");
    expect(agentRunState([task({ status: "completed" }), task({ agent_id: "other" })], "agent").kind).toBe("idle");
  });

  it("scopes running state by thread lane when taskFilter is provided", () => {
    const threadA = task({ id: "run-a", comment_thread_id: "thread-a", supplement_capability: TASK_SUPPLEMENT_CAPABILITY, can_supplement: true });
    const threadB = task({ id: "run-b", comment_thread_id: "thread-b", supplement_capability: TASK_SUPPLEMENT_CAPABILITY, can_supplement: true });
    expect(agentRunState([threadA, threadB], "agent", (t) => matchesThreadLaneTask(t, "thread-b")))
      .toEqual({ kind: "running", task: threadB, steerable: true });
    expect(agentRunState([threadA, threadB], "agent", (t) => matchesThreadLaneTask(t, "thread-c")))
      .toEqual({ kind: "idle" });
    expect(agentRunState([threadA, threadB], "agent", isTopLevelLaneTask))
      .toEqual({ kind: "idle" });
  });

  it("matches wakeup runs in their projected thread and top-level wakeups in the assignment lane", () => {
    // Migration 516 stores wakeup_id in comment_thread_id for wakeup runs.
    const threadWakeup = task({
      id: "wakeup-run-a",
      wakeup_id: "wakeup-1",
      trigger_comment_id: "comment-in-thread-a",
      comment_thread_id: "wakeup-1",
      supplement_capability: TASK_SUPPLEMENT_CAPABILITY,
      can_supplement: true,
    });
    const topLevelWakeup = task({
      id: "wakeup-run-top",
      wakeup_id: "wakeup-2",
      comment_thread_id: "wakeup-2",
      supplement_capability: TASK_SUPPLEMENT_CAPABILITY,
      can_supplement: true,
    });
    expect(agentRunState([threadWakeup], "agent", (t) => matchesThreadLaneTask(t, "thread-a", ["wakeup-run-a"])))
      .toEqual({ kind: "running", task: threadWakeup, steerable: true });
    expect(agentRunState([threadWakeup], "agent", (t) => matchesThreadLaneTask(t, "thread-b", [])))
      .toEqual({ kind: "idle" });
    expect(agentRunState([threadWakeup], "agent", (t) => matchesThreadLaneTask(t, "wakeup-1", [])))
      .toEqual({ kind: "idle" });
    expect(agentRunState([threadWakeup, topLevelWakeup], "agent", isTopLevelLaneTask))
      .toEqual({ kind: "running", task: topLevelWakeup, steerable: true });
  });
});

describe("commentSupplementReceipts", () => {
  it("returns the receipt list, or the single receipt an older server sent", () => {
    const receipts = [{ task_id: "a", agent_id: "x", status: "pending" as const }, { task_id: "b", status: "delivered" as const }];
    expect(commentSupplementReceipts({ supplements: receipts, supplement_task_id: "a", supplement_status: "pending" })).toBe(receipts);
    expect(commentSupplementReceipts({ supplement_task_id: "a", supplement_status: "failed", supplement_failure_reason: "turn_ended" }))
      .toEqual([{ task_id: "a", status: "failed", failure_reason: "turn_ended", delivered_at: undefined }]);
    expect(commentSupplementReceipts({})).toEqual([]);
  });
});

describe("recipient actions", () => {
  const steerable = { kind: "running", task: task({}), steerable: true } as const;
  const busy = { kind: "running", task: task({}), steerable: false } as const;
  const inThread = { canSteer: true, canRestart: true, steerByDefault: true };

  it("offers steering only to a steerable running turn", () => {
    expect(recipientActions(steerable, inThread)).toEqual(["steer", "after_run", "restart", "skip"]);
    expect(recipientActions(busy, inThread)).toEqual(["after_run", "restart", "skip"]);
    expect(recipientActions({ kind: "starting", task: task({ status: "dispatched" }) }, inThread)).toEqual(["after_run", "restart", "skip"]);
    expect(recipientActions({ kind: "idle" }, inThread)).toEqual(["start", "skip"]);
    expect(recipientActions({ kind: "queued", task: task({ status: "queued" }) }, inThread)).toEqual(["start", "skip"]);
  });

  it("defaults to steering only in the running turn's own thread", () => {
    expect(resolveRecipientAction(steerable, undefined, inThread)).toBe("steer");
    expect(resolveRecipientAction(steerable, undefined, { ...inThread, steerByDefault: false })).toBe("after_run");
    expect(resolveRecipientAction(steerable, "steer", { ...inThread, steerByDefault: false })).toBe("steer");
  });

  it("drops a choice that is no longer available", () => {
    // An editing composer cannot steer.
    expect(resolveRecipientAction(steerable, "steer", { ...inThread, canSteer: false })).toBe("after_run");
    // The turn ended while the message was being written.
    expect(resolveRecipientAction({ kind: "idle" }, "steer", inThread)).toBe("start");
    expect(resolveRecipientAction({ kind: "idle" }, "skip", inThread)).toBe("skip");
    // Editing never stops a run.
    expect(recipientActions(steerable, { canSteer: false, canRestart: false, steerByDefault: false })).toEqual(["after_run", "skip"]);
  });

  it("maps actions to request routing", () => {
    const routing = recipientRouting([
      { agentId: "a", action: "steer", state: steerable },
      { agentId: "b", action: "skip", state: { kind: "idle" } },
      { agentId: "c", action: "restart", state: { kind: "running", task: task({ id: "turn-c" }), steerable: false } },
      { agentId: "d", action: "after_run", state: busy },
    ]);
    expect(routing).toEqual({ steerTaskIds: [steerable.task.id], suppressAgentIds: ["b"], restartTaskIds: ["turn-c"] });
  });
});


describe("deliveredSteersForTask", () => {
  const entry: TimelineEntry = {
    type: "comment", id: "reply", actor_type: "user", actor_id: "author",
    created_at: "2026-09-23T00:00:01Z", content: "Check the boundary case.",
    supplements: [{ task_id: "task", status: "delivered", delivered_at: "2026-09-23T00:00:05Z" }],
  };

  it("requires confirmed delivery to this exact task and excludes deleted comments", () => {
    const excluded: TimelineEntry[] = [
      { ...entry, type: "activity" },
      { ...entry, deleted_at: "2026-09-23T00:00:06Z" },
      { ...entry, supplements: [{ task_id: "other-task", status: "delivered", delivered_at: "2026-09-23T00:00:05Z" }] },
      { ...entry, supplements: [{ task_id: "task", status: "pending" }] },
      { ...entry, supplements: [{ task_id: "task", status: "failed" }] },
      { ...entry, supplements: [{ task_id: "task", status: "delivered" }] },
    ];
    expect(deliveredSteersForTask(excluded, "task")).toEqual([]);
    expect(deliveredSteersForTask([...excluded, entry], "task")).toEqual([{
      id: "reply", actorType: "user", actorId: "author", content: entry.content,
      deliveredAt: "2026-09-23T00:00:05Z",
    }]);
  });

  it("supports old single-run receipts and multi-run receipts", () => {
    const legacy = { ...entry, supplements: undefined, supplement_task_id: "task",
      supplement_status: "delivered" as const, supplement_delivered_at: "2026-09-23T00:00:07Z" };
    expect(deliveredSteersForTask([legacy], "task")[0]?.deliveredAt).toBe("2026-09-23T00:00:07Z");
    const multiple = { ...entry, supplements: [
      { task_id: "other-task", status: "pending" as const },
      ...entry.supplements!,
    ] };
    expect(deliveredSteersForTask([multiple], "task")).toHaveLength(1);
  });
});
