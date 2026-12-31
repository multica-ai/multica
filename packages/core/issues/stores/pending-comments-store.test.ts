// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import type { TimelineEntry } from "../../types";
import {
  isLocallyCommittedComment,
  mergeTimelineWithPendingComments,
  recordCommittedCommentId,
  resolvedServerCommentId,
  selectPendingComments,
  stableCommentKey,
  usePendingCommentsStore,
} from "./pending-comments-store";

describe("pending-comments-store", () => {
  beforeEach(() => {
    usePendingCommentsStore.getState().reset();
  });

  it("transitions pending -> failed -> pending (retry) -> removed cleanly", () => {
    const store = usePendingCommentsStore.getState();
    const pending = store.enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "Looks good",
      createdAt: "2026-06-01T10:00:00Z",
    });

    expect(pending.idempotencyKey).toEqual(expect.any(String));
    expect(pending.idempotencyKey.length).toBeGreaterThan(0);
    const withKey = store.enqueue({
      issueId: "issue-2",
      authorId: "user-1",
      content: "Pinned key",
      idempotencyKey: "fixed-idem-key",
    });
    expect(withKey.idempotencyKey).toBe("fixed-idem-key");
    expect(selectPendingComments("issue-1")(usePendingCommentsStore.getState())).toHaveLength(1);
    expect(store.getById("issue-1", pending.clientId)?.status).toBe("pending");

    store.markFailed("issue-1", pending.clientId, "Network error");
    const failed = usePendingCommentsStore.getState().getById("issue-1", pending.clientId);
    expect(failed?.status).toBe("failed");
    expect(failed?.errorMessage).toBe("Network error");
    expect(failed?.content).toBe("Looks good");

    store.markPending("issue-1", pending.clientId);
    const retrying = usePendingCommentsStore.getState().getById("issue-1", pending.clientId);
    expect(retrying?.status).toBe("pending");
    expect(retrying?.errorMessage).toBeUndefined();

    store.remove("issue-1", pending.clientId);
    expect(selectPendingComments("issue-1")(usePendingCommentsStore.getState())).toHaveLength(0);
  });

  it("deduplicates WS comment:created arriving before HTTP onSuccess (including identical rapid sends FIFO)", () => {
    const store = usePendingCommentsStore.getState();
    const first = store.enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "ok",
      createdAt: "2026-06-01T10:00:01Z",
    });
    const second = store.enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "ok",
      createdAt: "2026-06-01T10:00:02Z",
    });

    // First WS broadcast matches the oldest pending entry
    const matched1 = store.matchIncomingComment("issue-1", {
      id: "server-1",
      author_type: "member",
      author_id: "user-1",
      parent_id: null,
      content: "ok",
    });
    expect(matched1).toBe(first.clientId);

    const serverEntry1: TimelineEntry = {
      type: "comment",
      id: "server-1",
      actor_type: "member",
      actor_id: "user-1",
      content: "ok",
      parent_id: null,
      created_at: "2026-06-01T10:00:01Z",
    };
    const mergedAfterFirst = mergeTimelineWithPendingComments(
      [serverEntry1],
      selectPendingComments("issue-1")(usePendingCommentsStore.getState()),
    );
    // Exactly 1 confirmed + 1 still-pending (never 3!)
    expect(mergedAfterFirst.map((e) => e.id)).toEqual(["server-1", second.clientId]);

    // Second WS broadcast matches the second pending entry
    const matched2 = store.matchIncomingComment("issue-1", {
      id: "server-2",
      author_type: "member",
      author_id: "user-1",
      parent_id: null,
      content: "ok",
    });
    expect(matched2).toBe(second.clientId);

    const serverEntry2: TimelineEntry = {
      ...serverEntry1,
      id: "server-2",
      created_at: "2026-06-01T10:00:02Z",
    };
    const serverTimeline = [serverEntry1, serverEntry2];
    const mergedAfterSecond = mergeTimelineWithPendingComments(
      serverTimeline,
      selectPendingComments("issue-1")(usePendingCommentsStore.getState()),
    );
    // Returns original timeline reference when no pending entries remain visible
    expect(mergedAfterSecond).toBe(serverTimeline);
  });

  it("ignores agent comments and other authors when reconciling WS comment:created", () => {
    const store = usePendingCommentsStore.getState();
    store.enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "ping",
      createdAt: "2026-06-01T10:00:00Z",
    });

    expect(
      store.matchIncomingComment("issue-1", {
        id: "agent-c1",
        author_type: "agent",
        author_id: "user-1",
        parent_id: null,
        content: "ping",
      }),
    ).toBeNull();

    expect(
      store.matchIncomingComment("issue-1", {
        id: "other-user-c1",
        author_type: "member",
        author_id: "user-2",
        parent_id: null,
        content: "ping",
      }),
    ).toBeNull();
  });

  it("preserves a stable key across pending -> committed reconciliation on WS and HTTP paths", () => {
    const store = usePendingCommentsStore.getState();
    const pendingWs = store.enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "ws-first",
      createdAt: "2026-06-01T10:00:00Z",
    });
    expect(stableCommentKey(pendingWs.clientId)).toBe(pendingWs.clientId);
    expect(isLocallyCommittedComment("server-ws-1")).toBe(false);

    store.matchIncomingComment("issue-1", {
      id: "server-ws-1",
      author_type: "member",
      author_id: "user-1",
      parent_id: null,
      content: "ws-first",
    });
    expect(stableCommentKey("server-ws-1")).toBe(pendingWs.clientId);
    expect(resolvedServerCommentId(pendingWs.clientId)).toBe("server-ws-1");
    expect(isLocallyCommittedComment("server-ws-1")).toBe(true);

    // Direct HTTP-first commit registration also keeps the key stable.
    recordCommittedCommentId("pending-comment-http", "server-http-1");
    expect(stableCommentKey("server-http-1")).toBe("pending-comment-http");
    expect(resolvedServerCommentId("pending-comment-http")).toBe("server-http-1");

    store.reset();
    expect(stableCommentKey("server-ws-1")).toBe("server-ws-1");
    expect(resolvedServerCommentId(pendingWs.clientId)).toBeUndefined();
    expect(isLocallyCommittedComment("server-ws-1")).toBe(false);
  });
});
