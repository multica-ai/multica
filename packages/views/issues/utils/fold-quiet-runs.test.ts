// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { isQuietRun, type CommentRun } from "../components/comment-runs";
import { foldQuietRuns } from "./fold-quiet-runs";

function run(id: string, overrides: Partial<AgentTask> = {}, placement: Partial<CommentRun> = {}): CommentRun {
  const task: AgentTask = { id, agent_id: "babysitter", runtime_id: "runtime", issue_id: "issue", status: "completed", priority: 0,
    created_at: "2026-12-02T00:00:00Z", started_at: null, dispatched_at: null, completed_at: "2026-12-02T00:01:00Z",
    result: null, error: null, ...overrides };
  return { task, hasReply: false, ...placement };
}
function activity(id: string, actorType = "agent"): TimelineEntry {
  return { id, type: "activity", action: "wakeup_checkin", actor_type: actorType, actor_id: "a", created_at: "2026-12-02T00:00:00Z" };
}

type Group = { type: "comment" | "activities"; entries: TimelineEntry[] } | { type: "run"; run: CommentRun };
const runGroup = (r: CommentRun): Group => ({ type: "run", run: r });
const acts = (...entries: TimelineEntry[]): Group => ({ type: "activities", entries });
const commentGroup = (id: string): Group => ({ type: "comment", entries: [{ id, type: "comment", actor_type: "member", actor_id: "u", created_at: "2026-12-02T00:00:00Z" }] });

const shape = (groups: ReturnType<typeof foldQuietRuns<Group>>) => groups.map((group) =>
  group.type === "run-fold" ? `fold(${group.runs.map((r) => r.task.id).join(",")}|${group.groups.length})`
  : group.type === "run" ? `run(${group.run.task.id})` : group.type);

describe("isQuietRun", () => {
  it("is a completed top-level run with nothing to read", () => {
    expect(isQuietRun(run("a"))).toBe(true);
  });

  it.each([
    ["failed", run("a", { status: "failed" })],
    ["cancelled", run("a", { status: "cancelled" })],
    ["running", run("a", { status: "running" })],
    ["replied", run("a", {}, { hasReply: true, commentId: "c" })],
    ["answering a comment", run("a", {}, { anchorCommentId: "c" })],
    ["returned output", run("a", { result: { comment: "QA passed" } })],
  ])("is not quiet when %s", (_, candidate) => {
    expect(isQuietRun(candidate)).toBe(false);
  });
});

describe("foldQuietRuns", () => {
  it("folds two or more quiet runs with the activity between them, leaving the trailing activity out", () => {
    const groups = [acts(activity("w1")), runGroup(run("r1")), acts(activity("w2")), runGroup(run("r2")),
      acts(activity("w3")), runGroup(run("r3")), acts(activity("w4"))];
    expect(shape(foldQuietRuns(groups))).toEqual(["activities", "fold(r1,r2,r3|5)", "activities"]);
  });

  it("keys the fold on its first run so it keeps its id as runs join", () => {
    const two = foldQuietRuns([runGroup(run("r1")), runGroup(run("r2"))]);
    const three = foldQuietRuns([runGroup(run("r1")), runGroup(run("r2")), runGroup(run("r3"))]);
    expect(two[0]).toMatchObject({ type: "run-fold", id: "run-fold:r1" });
    expect(three[0]).toMatchObject({ type: "run-fold", id: "run-fold:r1" });
  });

  it("leaves a single quiet run as it is", () => {
    const groups = [runGroup(run("r1")), acts(activity("w1"))];
    expect(foldQuietRuns(groups)).toEqual(groups);
  });

  it("ends a stretch at a comment, another run, or a person's activity", () => {
    const groups = [
      runGroup(run("r1")), runGroup(run("r2")), commentGroup("c1"),
      runGroup(run("r3")), runGroup(run("failed", { status: "failed" })), runGroup(run("r4")),
      runGroup(run("r5")), acts(activity("status", "member")), runGroup(run("r6")),
    ];
    expect(shape(foldQuietRuns(groups))).toEqual([
      "fold(r1,r2|2)", "comment", "run(r3)", "run(failed)", "fold(r4,r5|2)", "activities", "run(r6)",
    ]);
  });

  it("folds quiet runs from different agents together", () => {
    const groups = [runGroup(run("r1")), runGroup(run("r2", { agent_id: "qa" }))];
    expect(shape(foldQuietRuns(groups))).toEqual(["fold(r1,r2|2)"]);
  });
});
