// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import {
  DELEGATED_FAILURE_RECOVERY_ACTION,
  isDelegatedFailureExhaustionComment,
  isDelegatedFailureRecoveryComment,
  normalizeDelegatedFailureTimeline,
  resolveRedirectedAnchorId,
} from "./delegated-failure";

function makeEntry(overrides: Partial<TimelineEntry> & { id: string }): TimelineEntry {
  return {
    type: "comment",
    actor_type: "member",
    actor_id: "user-1",
    created_at: "2026-12-09T08:00:00Z",
    comment_type: "comment",
    content: "hello",
    ...overrides,
  };
}

describe("delegated-failure timeline helpers", () => {
  it("identifies recovery signals and exhaustion notices distinctly", () => {
    const recovery = makeEntry({
      id: "rec-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      source_task_id: "task-failed",
    });
    const exhaustion = makeEntry({
      id: "exh-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "system",
      source_task_id: "task-failed",
    });
    const genericSystem = makeEntry({
      id: "sys-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "system",
    });
    const agentFailure = makeEntry({
      id: "agent-fail",
      actor_type: "agent",
      actor_id: "agent-1",
      comment_type: "system",
      source_task_id: "task-failed",
    });

    expect(isDelegatedFailureRecoveryComment(recovery)).toBe(true);
    expect(isDelegatedFailureExhaustionComment(recovery)).toBe(false);

    expect(isDelegatedFailureRecoveryComment(exhaustion)).toBe(false);
    expect(isDelegatedFailureExhaustionComment(exhaustion)).toBe(true);

    expect(isDelegatedFailureRecoveryComment(genericSystem)).toBe(false);
    expect(isDelegatedFailureExhaustionComment(genericSystem)).toBe(false);

    expect(isDelegatedFailureRecoveryComment(agentFailure)).toBe(false);
    expect(isDelegatedFailureExhaustionComment(agentFailure)).toBe(false);
  });

  it("suppresses childless recovery comment when squad_handoff already references it", () => {
    const root = makeEntry({ id: "root-1", actor_type: "agent", actor_id: "xeon" });
    const recovery = makeEntry({
      id: "rec-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      parent_id: "root-1",
      source_task_id: "failed-1",
      delegated_failure: {
        failed_task_id: "failed-1",
        failed_agent_id: "lambda",
        failed_agent_name: "Lambda",
        coordinator_agent_id: "xeon",
        coordinator_agent_name: "Xeon",
        same_issue: true,
      },
    });
    const handoff: TimelineEntry = {
      type: "activity",
      id: "act-1",
      actor_type: "agent",
      actor_id: "lambda",
      action: "squad_handoff",
      details: {
        kind: "leader",
        to_type: "agent",
        to_id: "xeon",
        reason: "run_failed",
        comment_id: "rec-1",
      },
      created_at: "2026-12-09T08:01:00Z",
    };

    const normalized = normalizeDelegatedFailureTimeline([root, recovery, handoff]);
    expect(normalized.entries.map((e) => e.id)).toEqual(["root-1", "act-1"]);
    expect(normalized.hiddenRecoveryIds.has("rec-1")).toBe(true);
    expect(normalized.anchorRedirects.get("rec-1")).toBe("root-1");
    expect(resolveRedirectedAnchorId("rec-1", normalized.anchorRedirects)).toBe("root-1");
  });

  it("projects childless cross-issue recovery comment into a synthetic activity row", () => {
    const recovery = makeEntry({
      id: "rec-cross",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      parent_id: null,
      source_task_id: "failed-cross",
      delegated_failure: {
        failed_task_id: "failed-cross",
        failed_agent_id: "lambda",
        failed_agent_name: "Lambda",
        failed_issue_id: "issue-child",
        failed_issue_identifier: "MUL-10855",
        coordinator_agent_id: "xeon",
        coordinator_agent_name: "Xeon",
        failure_reason: "agent_error.unknown",
        error_summary: "NOT_FOUND (code 404)",
        same_issue: false,
      },
    });

    const normalized = normalizeDelegatedFailureTimeline([recovery]);
    expect(normalized.entries).toHaveLength(1);
    const projected = normalized.entries[0]!;
    expect(projected.type).toBe("activity");
    expect(projected.action).toBe(DELEGATED_FAILURE_RECOVERY_ACTION);
    expect(projected.delegated_failure?.failed_issue_identifier).toBe("MUL-10855");
    expect(normalized.anchorRedirects.get("rec-cross")).toBeNull();
    expect(resolveRedirectedAnchorId("rec-cross", normalized.anchorRedirects)).toBeUndefined();
  });

  it("keeps legacy recovery comments that already have child replies attached", () => {
    const legacyRecovery = makeEntry({
      id: "rec-legacy",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      parent_id: null,
      source_task_id: "failed-legacy",
    });
    const reply = makeEntry({
      id: "reply-1",
      actor_type: "agent",
      actor_id: "xeon",
      parent_id: "rec-legacy",
      content: "Reassigning to @Emacs",
    });

    const normalized = normalizeDelegatedFailureTimeline([legacyRecovery, reply]);
    expect(normalized.entries).toHaveLength(2);
    expect(normalized.entries[0]!.type).toBe("comment");
    expect(normalized.hiddenRecoveryIds.size).toBe(0);
    expect(normalized.anchorRedirects.size).toBe(0);
  });
});
