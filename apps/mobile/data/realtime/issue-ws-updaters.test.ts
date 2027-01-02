import { QueryClient } from "@tanstack/react-query";
import type { Issue, IssueReaction, TimelineEntry } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { issueKeys } from "@/data/queries/issue-keys";
import { useFailedCommentsStore } from "@/data/stores/failed-comments-store";
import {
  addCommentReaction,
  addIssueReaction,
  appendCreatedComment,
  appendTimelineEntry,
  commentToTimelineEntry,
  onIssueAuxiliaryRevision,
  invalidateIssueAfterReconnect,
  invalidateIssueOwnerProjections,
  patchIssueDetail,
  patchIssueLabels,
  removeIssueReaction,
  replaceCommentTimelineEntry,
} from "./issue-ws-updaters";

describe("invalidateIssueAfterReconnect", () => {
  it("invalidates attachments together with the issue and task caches", () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const wsId = "workspace-1";
    const issueId = "issue-1";

    invalidateIssueAfterReconnect(qc, wsId, issueId);

    expect(invalidate.mock.calls.map(([filters]) => filters?.queryKey)).toEqual([
      issueKeys.detail(wsId, issueId),
      issueKeys.timeline(wsId, issueId),
      issueKeys.attachments(wsId, issueId),
      issueKeys.activeTasks(wsId, issueId),
      issueKeys.tasks(wsId, issueId),
    ]);
  });
});

describe("invalidateIssueOwnerProjections", () => {
  it("refetches every loaded projection holding the issue, whatever its revision", () => {
    const qc = new QueryClient();
    const wsId = "workspace-1";
    const issueId = "issue-1";
    const owner = { id: issueId, revision: 9 } as Issue;
    const other = { id: "issue-2", revision: 1 } as Issue;
    const withOwner = issueKeys.myList(wsId, "assigned", { assignee_id: "user-1" });
    const withoutOwner = issueKeys.myList(wsId, "created", { creator_id: "user-1" });
    qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), owner);
    qc.setQueryData<Issue[]>(withOwner, [owner]);
    qc.setQueryData<Issue[]>(withoutOwner, [other]);
    qc.setQueryData<Issue[]>(issueKeys.list(wsId), [other, owner]);

    invalidateIssueOwnerProjections(qc, wsId, issueId);

    const isInvalidated = (key: readonly unknown[]) =>
      qc.getQueryState(key)?.isInvalidated;
    expect(isInvalidated(issueKeys.detail(wsId, issueId))).toBe(true);
    expect(isInvalidated(withOwner)).toBe(true);
    expect(isInvalidated(issueKeys.list(wsId))).toBe(true);
    expect(isInvalidated(withoutOwner)).toBe(false);
  });
});

describe("mobile issue revision gates", () => {
  const wsId = "workspace-1";
  const issueId = "issue-1";

  it("rejects stale issue snapshots and accepts a newer one", () => {
    const qc = new QueryClient();
    qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), {
      id: issueId,
      title: "revision 5",
      revision: 5,
    } as Issue);

    patchIssueDetail(qc, wsId, { id: issueId, title: "stale", revision: 4 });
    expect(qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))?.title).toBe("revision 5");

    patchIssueDetail(qc, wsId, { id: issueId, title: "revision 6", revision: 6 });
    expect(qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))).toMatchObject({
      title: "revision 6",
      revision: 6,
    });
  });

  it("invalidates instead of blind-merging an unversioned event over versioned state", () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), {
      id: issueId,
      title: "known",
      revision: 5,
    } as Issue);

    patchIssueDetail(qc, wsId, { id: issueId, title: "unknown order" });

    expect(qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))?.title).toBe("known");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.detail(wsId, issueId) });
  });

  it("keeps comment content and reactions monotonic", () => {
    const qc = new QueryClient();
    const key = issueKeys.timeline(wsId, issueId);
    const current = {
      type: "comment",
      id: "comment-1",
      actor_type: "member",
      actor_id: "member-1",
      created_at: "2026-01-01T00:00:00Z",
      content: "revision 5",
      revision: 5,
      reactions: [],
    } as TimelineEntry;
    qc.setQueryData<TimelineEntry[]>(key, [current]);

    replaceCommentTimelineEntry(qc, wsId, issueId, {
      ...current,
      content: "stale",
      revision: 4,
    });
    addCommentReaction(qc, wsId, issueId, "comment-1", {
      id: "reaction-1",
      comment_id: "comment-1",
      actor_type: "member",
      actor_id: "member-1",
      emoji: "👍",
      created_at: "2026-01-01T00:00:00Z",
    }, 4);
    expect(qc.getQueryData<TimelineEntry[]>(key)?.[0]).toMatchObject({
      content: "revision 5",
      revision: 5,
      reactions: [],
    });

    replaceCommentTimelineEntry(qc, wsId, issueId, {
      ...current,
      content: "revision 6",
      revision: 6,
    });
    expect(qc.getQueryData<TimelineEntry[]>(key)?.[0]).toMatchObject({
      content: "revision 6",
      revision: 6,
    });
  });

  it("preserves hydrated actor identity when replacing a comment snapshot", () => {
    const qc = new QueryClient();
    const key = issueKeys.timeline(wsId, issueId);
    qc.setQueryData<TimelineEntry[]>(key, [
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "departed-user",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
        created_at: "2026-01-01T00:00:00Z",
        content: "before",
        revision: 1,
      },
    ]);

    replaceCommentTimelineEntry(qc, wsId, issueId, {
      type: "comment",
      id: "comment-1",
      actor_type: "member",
      actor_id: "departed-user",
      created_at: "2026-01-01T00:00:00Z",
      content: "after",
      revision: 2,
    });

    expect(qc.getQueryData<TimelineEntry[]>(key)?.[0]).toMatchObject({
      content: "after",
      actor_name: "Former Member",
      actor_avatar_url: "https://profiles.example.com/former.png",
    });
  });

  it("invalidates after a partial owner event without replacing the full snapshot revision", () => {
    const qc = new QueryClient();
    qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), {
      id: issueId,
      revision: 2,
    } as Issue);
    onIssueAuxiliaryRevision(qc, wsId, issueId, 7);
    expect(qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))?.revision).toBe(2);
    expect(qc.getQueryState(issueKeys.detail(wsId, issueId))?.isInvalidated).toBe(true);
  });

  it("accepts a full r2 snapshot after a revision-only r3 event", () => {
    const qc = new QueryClient();
    const key = issueKeys.detail(wsId, issueId);
    qc.setQueryData<Issue>(key, {
      id: issueId,
      title: "A",
      revision: 1,
    } as Issue);

    onIssueAuxiliaryRevision(qc, wsId, issueId, 3);
    patchIssueDetail(qc, wsId, { id: issueId, title: "B", revision: 2 });

    expect(qc.getQueryData<Issue>(key)).toMatchObject({
      title: "B",
      revision: 2,
    });
    expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
  });

  it("applies auxiliary labels without claiming they are a full issue snapshot", () => {
    const qc = new QueryClient();
    const key = issueKeys.detail(wsId, issueId);
    qc.setQueryData<Issue>(key, {
      id: issueId,
      labels: [],
      revision: 1,
    } as unknown as Issue);

    patchIssueLabels(qc, wsId, issueId, [{
      id: "label-1",
      workspace_id: wsId,
      name: "Latest",
      color: "#000000",
      created_at: "2026-08-17T00:00:00Z",
      updated_at: "2026-08-17T00:00:00Z",
    }], 3);

    expect(qc.getQueryData<Issue>(key)).toMatchObject({
      revision: 1,
      labels: [{ id: "label-1" }],
    });
    expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
  });

  it("rejects a delayed labels event after a newer labels projection", () => {
    const qc = new QueryClient();
    const key = issueKeys.detail(wsId, issueId);
    qc.setQueryData<Issue>(key, {
      id: issueId,
      labels: [],
      revision: 1,
    } as unknown as Issue);

    patchIssueLabels(qc, wsId, issueId, [{
      id: "label-latest",
      workspace_id: wsId,
      name: "Latest",
      color: "#000000",
      created_at: "2026-08-18T00:00:00Z",
      updated_at: "2026-08-18T00:00:00Z",
    }], 3);
    patchIssueLabels(qc, wsId, issueId, [{
      id: "label-stale",
      workspace_id: wsId,
      name: "Stale",
      color: "#000000",
      created_at: "2026-08-17T00:00:00Z",
      updated_at: "2026-08-17T00:00:00Z",
    }], 2);

    expect(qc.getQueryData<Issue>(key)?.labels).toMatchObject([
      { id: "label-latest" },
    ]);
  });

  it("does not let a newer generic event block the first labels projection", () => {
    const qc = new QueryClient();
    const key = issueKeys.detail(wsId, issueId);
    qc.setQueryData<Issue>(key, {
      id: issueId,
      labels: [],
      revision: 1,
    } as unknown as Issue);

    onIssueAuxiliaryRevision(qc, wsId, issueId, 4);
    patchIssueLabels(
      qc,
      wsId,
      issueId,
      [
        {
          id: "label-3",
          workspace_id: wsId,
          name: "Independent",
          color: "#000000",
          created_at: "2026-08-18T00:00:00Z",
          updated_at: "2026-08-18T00:00:00Z",
        },
      ],
      3,
    );

    expect(qc.getQueryData<Issue>(key)?.labels).toMatchObject([
      { id: "label-3" },
    ]);
  });

  it("rejects a delayed issue-reaction add after a newer removal", () => {
    const qc = new QueryClient();
    const key = issueKeys.detail(wsId, issueId);
    const reaction: IssueReaction = {
      id: "reaction-1",
      issue_id: issueId,
      actor_type: "member",
      actor_id: "member-1",
      emoji: "👍",
      created_at: "2026-08-17T00:00:00Z",
    };
    qc.setQueryData<Issue>(key, {
      id: issueId,
      reactions: [reaction],
      revision: 1,
    } as unknown as Issue);

    removeIssueReaction(qc, wsId, issueId, reaction.emoji, reaction.actor_id, 3);
    addIssueReaction(qc, wsId, issueId, reaction, 2);

    expect(qc.getQueryData<Issue>(key)?.reactions).toEqual([]);
  });
});

// #8296: a delete tombstones a comment that has replies and announces it as
// comment:updated. The snapshot must keep deleted_at, or the card would render
// an empty comment instead of the placeholder.
describe("commentToTimelineEntry", () => {
  it("carries the tombstone marker through a comment snapshot", () => {
    const entry = commentToTimelineEntry({
      id: "comment-1",
      issue_id: "issue-1",
      author_type: "member",
      author_id: "user-1",
      content: "",
      type: "comment",
      parent_id: null,
      reactions: [],
      attachments: [],
      created_at: "2026-09-11T07:00:00Z",
      updated_at: "2026-09-11T08:00:00Z",
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
      deleted_at: "2026-09-11T08:00:00Z",
    });

    expect(entry.deleted_at).toBe("2026-09-11T08:00:00Z");
  });

  it("preserves structured agent question and answer metadata on WS comment snapshots", () => {
    const question = {
      text: "Need decision",
      questions: [
        {
          id: "q1",
          title: "Mode",
          description: "Which mode?",
          type: "single" as const,
          allow_other: false,
          options: [{ id: "a", label: "A" }],
        },
      ],
    };
    const questionAnswer = {
      question_comment_id: "comment-q1",
      answers: [{ question_id: "q1", option_ids: ["a"] }],
    };
    const source = {
      id: "comment-q1",
      issue_id: "issue-1",
      author_type: "agent" as const,
      author_id: "agent-1",
      content: "Need decision",
      type: "comment" as const,
      parent_id: null,
      reactions: [],
      attachments: [],
      created_at: "2026-12-25T10:00:00Z",
      updated_at: "2026-12-25T10:02:00Z",
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
      question,
      question_answer: questionAnswer,
      question_answered_at: "2026-12-25T10:02:00Z",
      question_answer_comment_id: "comment-a1",
    };
    const entry = commentToTimelineEntry(source);

    const dismissed = commentToTimelineEntry({
      ...source,
      question_answer: null,
      question_answer_comment_id: null,
      question_dismissed: true,
    });
    expect(dismissed.question_dismissed).toBe(true);
    expect(entry.question).toEqual(question);
    expect(entry.question_answer).toEqual(questionAnswer);
    expect(entry.question_answered_at).toBe("2026-12-25T10:02:00Z");
    expect(entry.question_answer_comment_id).toBe("comment-a1");
  });
});

// Timeline fixtures for the append helpers: a comment from earlier, the one
// the server just confirmed, and the `optimistic-*` row `useCreateComment`
// holds while that send's POST is in flight.
function timelineComment(
  id: string,
  content: string,
  fields: Partial<TimelineEntry> = {},
): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "member-1",
    created_at: "2026-09-11T09:00:00Z",
    content,
    parent_id: null,
    ...fields,
  };
}
const earlier = timelineComment("comment-earlier", "earlier comment", {
  created_at: "2026-09-11T07:00:00Z",
});
const sent = "sent just now";
const confirmed = timelineComment("comment-confirmed", sent);
const inFlight = (id: string, fields: Partial<TimelineEntry> = {}) =>
  timelineComment(id, sent, { created_at: "2026-09-11T08:00:00Z", ...fields });

describe("appendTimelineEntry", () => {
  const wsId = "workspace-1";
  const issueId = "issue-1";
  const key = issueKeys.timeline(wsId, issueId);

  it("appends in timeline order and ignores an entry that is already cached", () => {
    const qc = new QueryClient();
    qc.setQueryData<TimelineEntry[]>(key, [earlier]);

    appendTimelineEntry(qc, wsId, issueId, confirmed);
    const once = qc.getQueryData<TimelineEntry[]>(key);
    appendTimelineEntry(qc, wsId, issueId, confirmed);

    expect(once?.map((e) => e.id)).toEqual(["comment-earlier", "comment-confirmed"]);
    expect(qc.getQueryData<TimelineEntry[]>(key)).toBe(once);
  });
});

// The server broadcasts `comment:created` before it answers the POST, so the
// author's own event finds that send still cached as an `optimistic-*` row.
describe("appendCreatedComment", () => {
  const wsId = "workspace-1";
  const issueId = "issue-1";
  const key = issueKeys.timeline(wsId, issueId);
  let qc: QueryClient;
  const ids = () =>
    qc.getQueryData<TimelineEntry[]>(key)?.map((e) => e.id);

  beforeEach(() => {
    qc = new QueryClient();
    useFailedCommentsStore.setState({ failed: {} });
  });

  it("replaces the in-flight row for the same send with the server comment", () => {
    qc.setQueryData<TimelineEntry[]>(key, [earlier, inFlight("optimistic-1")]);

    appendCreatedComment(qc, wsId, issueId, confirmed);

    expect(ids()).toEqual(["comment-earlier", "comment-confirmed"]);
  });

  it("replaces the in-flight reply under the same parent", () => {
    const reply = { ...confirmed, id: "comment-reply", parent_id: "comment-earlier" };
    qc.setQueryData<TimelineEntry[]>(key, [
      earlier,
      inFlight("optimistic-1", { parent_id: "comment-earlier" }),
    ]);

    appendCreatedComment(qc, wsId, issueId, reply);

    expect(ids()).toEqual(["comment-earlier", "comment-reply"]);
  });

  it.each([
    ["carrying other content", { content: "still typing" }],
    ["replying to another comment", { parent_id: "comment-other" }],
    ["by another member", { actor_id: "member-2" }],
    ["by an agent", { actor_type: "agent" }],
  ] as const)("keeps an in-flight row %s and appends the server comment", (_case, fields) => {
    qc.setQueryData<TimelineEntry[]>(key, [earlier, inFlight("optimistic-1", fields)]);

    appendCreatedComment(qc, wsId, issueId, confirmed);

    expect(ids()).toEqual(["comment-earlier", "optimistic-1", "comment-confirmed"]);
  });

  it("keeps a matching row that failed, for Retry and Discard", () => {
    qc.setQueryData<TimelineEntry[]>(key, [earlier, inFlight("optimistic-1")]);
    useFailedCommentsStore
      .getState()
      .markFailed("optimistic-1", { content: sent, idempotencyKey: "key-1", error: "Send failed" });

    appendCreatedComment(qc, wsId, issueId, confirmed);

    expect(ids()).toEqual(["comment-earlier", "optimistic-1", "comment-confirmed"]);
  });

  it("replaces the oldest matching row first when the same text is sent twice", () => {
    const again = { ...confirmed, id: "comment-again", created_at: "2026-09-11T09:01:00Z" };
    qc.setQueryData<TimelineEntry[]>(key, [
      earlier,
      inFlight("optimistic-1"),
      inFlight("optimistic-2"),
    ]);

    appendCreatedComment(qc, wsId, issueId, confirmed);
    expect(ids()).toEqual(["comment-earlier", "optimistic-2", "comment-confirmed"]);

    appendCreatedComment(qc, wsId, issueId, again);
    expect(ids()).toEqual(["comment-earlier", "comment-confirmed", "comment-again"]);
  });

  it("leaves an in-flight row alone when the event re-emits a cached comment", () => {
    // A reconnect re-delivers the first "sent just now" while an identical
    // send is in flight.
    const cached = [earlier, confirmed, inFlight("optimistic-1")];
    qc.setQueryData<TimelineEntry[]>(key, cached);

    appendCreatedComment(qc, wsId, issueId, confirmed);

    expect(qc.getQueryData(key)).toBe(cached);
  });

  it("does not seed the cache before the timeline has loaded", () => {
    appendCreatedComment(qc, wsId, issueId, confirmed);

    expect(qc.getQueryData(key)).toBeUndefined();
  });
});
