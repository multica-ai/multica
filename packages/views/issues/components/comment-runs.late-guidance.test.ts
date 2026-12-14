// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { buildCommentRunView, orderThreadWithRuns, supplementsBeforeReply } from "./comment-runs";

function task(id: string, overrides: Partial<AgentTask> = {}): AgentTask {
  return { id, agent_id: "agent", runtime_id: "runtime", issue_id: "issue", status: "completed", priority: 0,
    created_at: "2026-09-07T10:24:15Z", started_at: null, dispatched_at: null, completed_at: null, result: null, error: null, ...overrides };
}
function comment(id: string, overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return { id, type: "comment", actor_type: "member", actor_id: "user", created_at: "2026-09-07T10:24:15Z", ...overrides };
}

// The run replied at 10:42:16; guidance reached it at 10:43:17.
const root = comment("root");
const reply = comment("reply", {
  actor_type: "agent", actor_id: "agent", source_task_id: "run", parent_id: "root", created_at: "2026-09-07T10:42:16Z",
});
const late = comment("late", {
  parent_id: "root", created_at: "2026-09-07T10:43:17Z",
  supplements: [{ task_id: "run", agent_id: "agent", status: "delivered", delivered_at: "2026-09-07T10:43:17.513Z" }],
});
const run = task("run", { trigger_comment_id: "root", delivered_comment_ids: ["root"], supplement_comment_ids: ["late"] });

describe("supplementsBeforeReply", () => {
  const comments = new Map([root, reply, late].map((entry) => [entry.id, entry]));
  const receipt = (status: "delivered" | "pending" | "failed", delivered_at?: string) =>
    ({ supplements: [{ task_id: "run", agent_id: "agent", status, delivered_at }] });

  it("drops guidance that arrived after the run's reply", () => {
    expect(supplementsBeforeReply(["late"], comments, reply, "run")).toEqual([]);
  });

  it("judges by when the guidance reached this run, not when it was written", () => {
    // Written before the reply, delivered after it: not the reply's input.
    const writtenEarly = comment("writtenEarly", { created_at: "2026-09-07T10:42:00Z",
      ...receipt("delivered", "2026-09-07T10:42:30.250Z") });
    // Delivered within the reply's second: counts.
    const sameSecond = comment("sameSecond", { created_at: "2026-09-07T10:41:00Z",
      ...receipt("delivered", "2026-09-07T10:42:16.800Z") });
    const inFlight = comment("inFlight", { created_at: "2026-09-07T10:40:00Z", ...receipt("pending") });
    // Delivery failed (rejected, or settled as failed when the turn ended): never reached the run.
    const failedOld = comment("failedOld", { created_at: "2026-09-07T10:40:00Z", ...receipt("failed") });
    // Older servers record delivery without a time: fall back to when it was written.
    const deliveredUntimed = comment("deliveredUntimed", { created_at: "2026-09-07T10:40:00Z", ...receipt("delivered") });
    const all = new Map([...comments, ...[writtenEarly, sameSecond, inFlight, failedOld, deliveredUntimed]
      .map((e) => [e.id, e] as const)]);
    expect(supplementsBeforeReply(["writtenEarly", "sameSecond", "inFlight", "failedOld", "deliveredUntimed"], all, reply, "run"))
      .toEqual(["sameSecond", "deliveredUntimed"]);
  });

  it("keeps guidance before the reply, guidance not loaded yet, and everything while there is no reply", () => {
    const early = comment("early", { created_at: "2026-09-07T10:30:00Z" });
    const withEarly = new Map(comments).set(early.id, early);
    expect(supplementsBeforeReply(["early", "missing", "late"], withEarly, reply, "run")).toEqual(["early", "missing"]);
    expect(supplementsBeforeReply(["late"], comments, undefined, "run")).toEqual(["late"]);
  });
});

describe("a run's reply is not quoted as answering later guidance", () => {
  it("anchors the run to the input it answered, not the late guidance", () => {
    const view = buildCommentRunView([run], [root, reply, late]);
    expect(view.runs.get(root.id)?.[0]).toMatchObject({ anchorCommentId: root.id, commentId: reply.id, hasReply: true });
    expect(view.timeline.find((entry) => entry.id === reply.id)?.parent_id).toBe(root.id);

    const replies = view.timeline.filter((entry) => entry.parent_id === root.id);
    const rows = orderThreadWithRuns(root, replies, view.runs.get(root.id) ?? []);
    const slot = rows.find((row) => "run" in row);
    expect(slot && "run" in slot ? slot.replyTo : undefined).toBeUndefined();
    // The late guidance still shows as its own row after the reply.
    const order = rows.map((row) => ("run" in row ? `run:${row.reply?.id}` : row.id));
    expect(order).toEqual(["run:reply", "late"]);
  });
});
