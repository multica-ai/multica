// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import {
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
  it("identifies only system progress_update comments backed by a source task", () => {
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
    expect(isDelegatedFailureRecoveryComment(exhaustion)).toBe(false);
    expect(isDelegatedFailureRecoveryComment(genericSystem)).toBe(false);
    expect(isDelegatedFailureRecoveryComment(agentFailure)).toBe(false);
  });

  it("hides childless same-issue recovery comments and redirects anchors to their parent thread", () => {
    const root = makeEntry({ id: "root-1", actor_type: "agent", actor_id: "xeon" });
    const recovery = makeEntry({
      id: "rec-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      parent_id: "root-1",
      source_task_id: "failed-1",
    });

    const normalized = normalizeDelegatedFailureTimeline([root, recovery]);
    expect(normalized.entries.map((e) => e.id)).toEqual(["root-1"]);
    expect(normalized.anchorRedirects.get("rec-1")).toBe("root-1");
    expect(resolveRedirectedAnchorId("rec-1", normalized.anchorRedirects)).toBe("root-1");
  });

  it("hides childless top-level recovery comments and redirects anchors to undefined", () => {
    const recovery = makeEntry({
      id: "rec-cross",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      parent_id: null,
      source_task_id: "failed-cross",
    });

    const normalized = normalizeDelegatedFailureTimeline([recovery]);
    expect(normalized.entries).toHaveLength(0);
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
    expect(normalized.entries.map((e) => e.id)).toEqual(["rec-legacy", "reply-1"]);
    expect(normalized.anchorRedirects.size).toBe(0);
  });
});
