import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook, act } from "@testing-library/react";

// Mock @multica/core/issues/mutations to mimic TanStack Query v5's contract:
// useMutation returns a fresh result wrapper on every render, but the
// `mutate` / `mutateAsync` functions inside it are stable across renders.
// This is exactly the shape that previously fooled the original deps lists
// in useIssueTimeline — guarding against a regression here means future code
// can't accidentally pull the whole mutation result into a useCallback dep.
const stableHandles = vi.hoisted(() => ({
  createMutateAsync: vi.fn(async () => ({})),
  updateMutateAsync: vi.fn(async () => ({})),
  deleteMutateAsync: vi.fn(async () => ({})),
  resolveMutateAsync: vi.fn(async () => ({})),
  pinMutateAsync: vi.fn(async () => ({})),
  toggleMutate: vi.fn(),
}));

// WS event registry — captured handlers per event name so tests can simulate
// server pushes by invoking them directly.
const wsHandlers = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock("@multica/core/issues/mutations", () => ({
  useCreateComment: () => ({
    mutateAsync: stableHandles.createMutateAsync,
    mutate: vi.fn(),
    isPending: false,
  }),
  useUpdateComment: () => ({
    mutateAsync: stableHandles.updateMutateAsync,
    mutate: vi.fn(),
    isPending: false,
  }),
  useDeleteComment: () => ({
    mutateAsync: stableHandles.deleteMutateAsync,
    mutate: vi.fn(),
    isPending: false,
  }),
  useResolveComment: () => ({
    mutateAsync: stableHandles.resolveMutateAsync,
    mutate: vi.fn(),
    isPending: false,
  }),
  usePinComment: () => ({
    mutateAsync: stableHandles.pinMutateAsync,
    mutate: vi.fn(),
    isPending: false,
  }),
  useToggleCommentReaction: () => ({
    mutateAsync: vi.fn(),
    mutate: stableHandles.toggleMutate,
    isPending: false,
  }),
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueCommentThreadOptions: (id: string, commentId: string) => ({
    queryKey: ["issues", "timeline", id, "thread", commentId],
    queryFn: () => Promise.resolve([]),
  }),
  issueTimelineOptions: (id: string) => ({
    queryKey: ["issues", "timeline", id],
    queryFn: () => Promise.resolve([]),
  }),
  issueKeys: {
    timeline: (id: string) => ["issues", "timeline", id],
    commentTriggerPreview: (id: string) => ["issues", "comment-trigger-preview", id],
  },
}));

// Hoisted state controllable from tests — represents what useQuery would
// return for the current render.
const queryState = vi.hoisted(() => ({
  data: undefined as unknown,
  threadData: undefined as unknown,
  isLoading: false,
}));

// Track the latest cache-update fn the hook hands to setQueryData so tests
// can assert what would have been written.
const cacheUpdates = vi.hoisted(() => ({
  last: null as unknown,
  invalidations: 0,
  cancellations: 0,
  isFetching: 0,
  timelineCache: undefined as unknown,
  threadCaches: [] as Array<[unknown, unknown]>,
  previewCaches: [] as Array<[unknown, unknown]>,
}));

vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  // One instance for every render, as QueryClientProvider hands out.
  const client = {
    invalidateQueries: vi.fn(() => {
      cacheUpdates.invalidations += 1;
    }),
    setQueryData: vi.fn((_key: unknown, updater: unknown) => {
      cacheUpdates.last = typeof updater === "function"
        ? (updater as (old: unknown) => unknown)(queryState.data)
        : updater;
    }),
    getQueryData: vi.fn(() => cacheUpdates.timelineCache),
    getQueriesData: vi.fn(({ queryKey }: { queryKey: string[] }) =>
      queryKey.includes("comment-trigger-preview") ? cacheUpdates.previewCaches : cacheUpdates.threadCaches),
    cancelQueries: vi.fn(async () => {
      cacheUpdates.cancellations += 1;
    }),
    isFetching: vi.fn(() => cacheUpdates.isFetching),
  };
  return {
    ...actual,
    useQuery: (options: { queryKey: string[] }) => ({
      data: options.queryKey.includes("thread") ? queryState.threadData : queryState.data,
      isLoading: options.queryKey.includes("thread") ? false : queryState.isLoading,
    }),
    useQueryClient: () => client,
    useMutationState: () => [],
  };
});

vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (event: string, handler: (payload: unknown) => void) => {
    wsHandlers.set(event, handler);
  },
}));

vi.mock("sonner", () => ({
  toast: { error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));

import { toast } from "sonner";
import { I18nProvider } from "@multica/core/i18n/react";
import { getTestResources } from "../../test/i18n";
import { useCommentDraftStore, usePendingCommentsStore } from "@multica/core/issues/stores";
import { registerReplyComposerFocus } from "../components/composer-focus";
import { useIssueTimeline } from "./use-issue-timeline";

describe("useIssueTimeline", () => {
  beforeEach(() => {
    wsHandlers.clear();
    stableHandles.createMutateAsync.mockClear();
    stableHandles.updateMutateAsync.mockClear();
    stableHandles.deleteMutateAsync.mockClear();
    stableHandles.resolveMutateAsync.mockClear();
    stableHandles.toggleMutate.mockClear();
    queryState.data = [];
    queryState.threadData = undefined;
    queryState.isLoading = false;
    cacheUpdates.last = null;
    cacheUpdates.invalidations = 0;
    cacheUpdates.cancellations = 0;
    cacheUpdates.isFetching = 0;
    cacheUpdates.timelineCache = undefined;
    cacheUpdates.threadCaches = [];
    cacheUpdates.previewCaches = [];
    usePendingCommentsStore.getState().reset();
    useCommentDraftStore.setState({ drafts: {} });
  });

  // CommentCard is wrapped in React.memo (perf fix for long timelines, see
  // multica#1968). The memo only pays off if the callbacks passed down keep
  // the same identity across unrelated parent re-renders. TanStack Query v5
  // returns a *new* mutation result wrapper on every render, so a useCallback
  // listing the whole mutation object as a dep flips its identity every time
  // — that is the exact regression this test guards against.
  it("submitReply / editComment / deleteComment / toggleReaction keep identity across unrelated re-renders", () => {
    const { result, rerender } = renderHook(() => useIssueTimeline("issue-1", "user-1"));

    const first = {
      submitComment: result.current.submitComment,
      submitReply: result.current.submitReply,
      editComment: result.current.editComment,
      deleteComment: result.current.deleteComment,
      toggleReaction: result.current.toggleReaction,
    };

    rerender();
    rerender();

    expect(result.current.submitReply).toBe(first.submitReply);
    expect(result.current.editComment).toBe(first.editComment);
    expect(result.current.deleteComment).toBe(first.deleteComment);
    expect(result.current.toggleReaction).toBe(first.toggleReaction);
    expect(result.current.submitComment).toBe(first.submitComment);
  });

  it.each([
    ["issue_assignee", "Comment posted, but the assigned agent wasn't triggered (No permission to use)"],
    ["thread_parent", "Comment posted, but the agent you replied to wasn't triggered (No permission to use)"],
  ])("warns about a refused %s after sending only when the composer had not", async (source, message) => {
    const refusal = { target_type: "agent", target_id: "agent-1", status: "blocked", reason_code: "invocation_not_allowed", source };
    const created = { id: "c-1", content: "hi", trigger_outcomes: [refusal] };
    stableHandles.createMutateAsync.mockResolvedValueOnce(created).mockResolvedValueOnce(created);
    vi.mocked(toast.warning).mockClear();
    const { result } = renderHook(() => useIssueTimeline("issue-1", "user-1"), {
      wrapper: ({ children }) => <I18nProvider locale="en" resources={getTestResources()}>{children}</I18nProvider>,
    });

    await act(async () => { await result.current.submitComment("hi"); });
    expect(vi.mocked(toast.warning).mock.calls).toEqual([[message]]);

    cacheUpdates.previewCaches = [[["preview"], { agents: [], blocked: [refusal] }]];
    await act(async () => { await result.current.submitComment("hi again"); });
    expect(toast.warning).toHaveBeenCalledTimes(1);
  });

  it("passes suppressed agent ids through editComment", async () => {
    const { result } = renderHook(() => useIssueTimeline("issue-1", "user-1"));

    await act(async () => {
      await result.current.editComment("comment-1", "updated", ["attachment-1"], ["agent-1"]);
    });

    expect(stableHandles.updateMutateAsync).toHaveBeenCalledWith({
      commentId: "comment-1",
      content: "updated",
      attachmentIds: ["attachment-1"],
      suppressAgentIds: ["agent-1"],
    });
  });

  it("passes the captured comment content through editComment", async () => {
    const { result } = renderHook(() => useIssueTimeline("issue-1", "user-1"));

    await act(async () => {
      await result.current.editComment(
        "comment-1",
        "updated",
        [],
        undefined,
        "original",
      );
    });

    expect(stableHandles.updateMutateAsync).toHaveBeenCalledWith({
      commentId: "comment-1",
      content: "updated",
      attachmentIds: [],
      suppressAgentIds: undefined,
      contentBase: "original",
    });
  });

  it("comment:created appends the new entry to the cache", () => {
    queryState.data = [];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:created");
    act(() => {
      handler!({
        comment: {
          id: "new-c",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "hi",
          parent_id: null,
          created_at: "2026-05-06T05:00:00Z",
          updated_at: "2026-05-06T05:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });
    const updated = cacheUpdates.last as Array<{ id: string }>;
    expect(updated.map((e) => e.id)).toEqual(["new-c"]);
  });

  it("comment:created inserts at the correct sorted position by created_at", () => {
    queryState.data = [
      { type: "comment", id: "c1", actor_type: "member", actor_id: "u", created_at: "2026-05-06T01:00:00Z" },
      { type: "comment", id: "c3", actor_type: "member", actor_id: "u", created_at: "2026-05-06T03:00:00Z" },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:created");
    act(() => {
      handler!({
        comment: {
          id: "c2",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "",
          parent_id: null,
          created_at: "2026-05-06T02:00:00Z",
          updated_at: "2026-05-06T02:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });
    const updated = cacheUpdates.last as Array<{ id: string }>;
    expect(updated.map((e) => e.id)).toEqual(["c1", "c2", "c3"]);
  });

  it("comment:created re-sorts when the new entry is oldest", () => {
    queryState.data = [
      { type: "comment", id: "c2", actor_type: "member", actor_id: "u", created_at: "2026-05-06T02:00:00Z" },
      { type: "comment", id: "c3", actor_type: "member", actor_id: "u", created_at: "2026-05-06T03:00:00Z" },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:created");
    act(() => {
      handler!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T01:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });
    const updated = cacheUpdates.last as Array<{ id: string }>;
    expect(updated.map((e) => e.id)).toEqual(["c1", "c2", "c3"]);
  });

  it("ignores WS events for other issues", () => {
    queryState.data = [];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:created");
    act(() => {
      handler!({
        comment: {
          id: "x",
          issue_id: "different-issue",
          author_type: "member",
          author_id: "u",
          content: "",
          parent_id: null,
          created_at: "",
          updated_at: "",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });
    // setQueryData should not have been invoked for a non-matching issue.
    expect(cacheUpdates.last).toBeNull();
  });

  it("rejects a delayed comment update older than the cached revision", () => {
    queryState.data = [{
      type: "comment",
      id: "c1",
      actor_type: "member",
      actor_id: "u",
      content: "latest",
      parent_id: null,
      created_at: "2026-05-06T01:00:00Z",
      updated_at: "2026-05-06T03:00:00Z",
      revision: 3,
      reactions: [],
      attachments: [],
    }];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));

    act(() => {
      wsHandlers.get("comment:updated")!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "stale",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T02:00:00Z",
          revision: 2,
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });

    expect(cacheUpdates.last).toEqual(queryState.data);
  });

  it("preserves hydrated actor identity when applying a comment update", () => {
    queryState.data = [
      {
        type: "comment",
        id: "c1",
        actor_type: "member",
        actor_id: "departed-user",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
        content: "before",
        parent_id: null,
        created_at: "2026-05-06T01:00:00Z",
        updated_at: "2026-05-06T01:00:00Z",
        revision: 1,
        reactions: [],
        attachments: [],
      },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));

    act(() => {
      wsHandlers.get("comment:updated")!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "departed-user",
          content: "after",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T02:00:00Z",
          revision: 2,
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });

    expect(cacheUpdates.last).toMatchObject([
      {
        content: "after",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
      },
    ]);
  });

  it("refetches instead of applying an unversioned event over versioned cache state", () => {
    queryState.data = [{
      type: "comment",
      id: "c1",
      actor_type: "member",
      actor_id: "u",
      content: "versioned",
      parent_id: null,
      created_at: "2026-05-06T01:00:00Z",
      updated_at: "2026-05-06T03:00:00Z",
      revision: 3,
      reactions: [],
      attachments: [],
    }];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));

    act(() => {
      wsHandlers.get("comment:updated")!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "unversioned",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T04:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });

    expect(cacheUpdates.last).toEqual(queryState.data);
    expect(cacheUpdates.invalidations).toBeGreaterThan(0);
  });

  // The global useRealtimeSync handler now uses refetchType: "none" for
  // timeline events, which means useIssueTimeline must own the granular
  // cache update for every event that mutates the timeline — including
  // comment:resolved / comment:unresolved. Without these handlers the
  // resolve toggle on a thread root would only update the cache when the
  // user remounts IssueDetail (the stale flag triggers a refetch), so the
  // bar/expanded view would lag the click by a navigation cycle.
  it("comment:resolved updates the matching entry in place with the new resolved fields", () => {
    queryState.data = [
      {
        type: "comment",
        id: "c1",
        actor_type: "member",
        actor_id: "u",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
        content: "hello",
        parent_id: null,
        created_at: "2026-05-06T01:00:00Z",
        updated_at: "2026-05-06T01:00:00Z",
        reactions: [],
        attachments: [],
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
      },
      {
        type: "comment",
        id: "c2",
        actor_type: "member",
        actor_id: "u",
        content: "untouched",
        parent_id: null,
        created_at: "2026-05-06T02:00:00Z",
        updated_at: "2026-05-06T02:00:00Z",
        reactions: [],
        attachments: [],
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
      },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:resolved");
    expect(handler).toBeDefined();
    act(() => {
      handler!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "hello",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T01:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
          resolved_at: "2026-05-06T03:00:00Z",
          resolved_by_type: "member",
          resolved_by_id: "u",
        },
      });
    });
    const updated = cacheUpdates.last as Array<{
      id: string;
      resolved_at: string | null;
      resolved_by_type: string | null;
      resolved_by_id: string | null;
      actor_name?: string;
      actor_avatar_url?: string;
    }>;
    expect(updated.map((e) => e.id)).toEqual(["c1", "c2"]);
    expect(updated[0]!.resolved_at).toBe("2026-05-06T03:00:00Z");
    expect(updated[0]!.resolved_by_type).toBe("member");
    expect(updated[0]!.resolved_by_id).toBe("u");
    expect(updated[0]!.actor_name).toBe("Former Member");
    expect(updated[0]!.actor_avatar_url).toBe(
      "https://profiles.example.com/former.png",
    );
    // Sibling entry must not change (identity preserved by .map).
    expect(updated[1]!.resolved_at).toBeNull();
  });

  it("comment:unresolved clears the resolved fields on the matching entry", () => {
    queryState.data = [
      {
        type: "comment",
        id: "c1",
        actor_type: "member",
        actor_id: "u",
        content: "hello",
        parent_id: null,
        created_at: "2026-05-06T01:00:00Z",
        updated_at: "2026-05-06T01:00:00Z",
        reactions: [],
        attachments: [],
        resolved_at: "2026-05-06T03:00:00Z",
        resolved_by_type: "member",
        resolved_by_id: "u",
      },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:unresolved");
    expect(handler).toBeDefined();
    act(() => {
      handler!({
        comment: {
          id: "c1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "u",
          content: "hello",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T01:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
          resolved_at: null,
          resolved_by_type: null,
          resolved_by_id: null,
        },
      });
    });
    const updated = cacheUpdates.last as Array<{
      id: string;
      resolved_at: string | null;
    }>;
    expect(updated[0]!.resolved_at).toBeNull();
  });

  it("comment:resolved ignores events from other issues", () => {
    queryState.data = [
      {
        type: "comment",
        id: "c1",
        actor_type: "member",
        actor_id: "u",
        content: "hello",
        parent_id: null,
        created_at: "2026-05-06T01:00:00Z",
        updated_at: "2026-05-06T01:00:00Z",
        reactions: [],
        attachments: [],
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
      },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:resolved");
    act(() => {
      handler!({
        comment: {
          id: "c1",
          issue_id: "different-issue",
          author_type: "member",
          author_id: "u",
          content: "hello",
          parent_id: null,
          created_at: "2026-05-06T01:00:00Z",
          updated_at: "2026-05-06T01:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
          resolved_at: "2026-05-06T03:00:00Z",
          resolved_by_type: "member",
          resolved_by_id: "u",
        },
      });
    });
    expect(cacheUpdates.last).toBeNull();
  });

  it("does not seed a 1-entry stub when comment:created arrives before timeline loads; cancels and refetches instead", async () => {
    queryState.data = undefined;
    renderHook(() => useIssueTimeline("issue-1", "user-1"));
    const handler = wsHandlers.get("comment:created");
    await act(async () => {
      handler!({
        comment: {
          id: "c-early",
          issue_id: "issue-1",
          author_type: "agent",
          author_id: "agent-1",
          content: "done",
          parent_id: null,
          created_at: "2026-05-06T05:00:00Z",
          updated_at: "2026-05-06T05:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
      await Promise.resolve();
    });
    expect(cacheUpdates.last).toBeUndefined();
    expect(cacheUpdates.cancellations).toBe(1);
    expect(cacheUpdates.invalidations).toBe(1);
  });

  it("re-invalidates when comment:created or activity:created arrives while a timeline fetch is in flight", () => {
    queryState.data = [];
    cacheUpdates.isFetching = 1;
    renderHook(() => useIssueTimeline("issue-1", "user-1"));

    act(() => {
      wsHandlers.get("comment:created")!({
        comment: {
          id: "c-race",
          issue_id: "issue-1",
          author_type: "agent",
          author_id: "agent-1",
          content: "result",
          parent_id: null,
          created_at: "2026-05-06T05:00:00Z",
          updated_at: "2026-05-06T05:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });

    expect((cacheUpdates.last as Array<{ id: string }>).map((e) => e.id)).toEqual(["c-race"]);
    expect(cacheUpdates.invalidations).toBe(1);

    act(() => {
      wsHandlers.get("activity:created")!({
        issue_id: "issue-1",
        entry: {
          type: "activity",
          id: "act-race",
          actor_type: "agent",
          actor_id: "agent-1",
          action: "status_changed",
          created_at: "2026-05-06T05:00:01Z",
        },
      });
    });

    expect((cacheUpdates.last as Array<{ id: string }>).map((e) => e.id)).toEqual(["act-race"]);
    expect(cacheUpdates.invalidations).toBe(2);
  });

  it("replaces an optimistic comment reaction in place when WS reaction:added arrives", () => {
    queryState.data = [
      {
        type: "comment",
        id: "c-1",
        author_type: "member",
        author_id: "user-1",
        content: "hello",
        parent_id: null,
        created_at: "2026-05-06T05:00:00Z",
        updated_at: "2026-05-06T05:00:00Z",
        revision: 1,
        reactions: [
          {
            id: "optimistic-comment-reaction-1-👍",
            comment_id: "c-1",
            actor_type: "member",
            actor_id: "user-1",
            emoji: "👍",
            created_at: "2026-05-06T05:00:01Z",
          },
        ],
        attachments: [],
      },
    ];
    renderHook(() => useIssueTimeline("issue-1", "user-1"));

    const serverReaction = {
      id: "rx-real-1",
      comment_id: "c-1",
      actor_type: "member",
      actor_id: "user-1",
      emoji: "👍",
      created_at: "2026-05-06T05:00:02Z",
    };

    act(() => {
      wsHandlers.get("reaction:added")!({
        issue_id: "issue-1",
        comment_revision: 2,
        reaction: serverReaction,
      });
    });

    const updated = cacheUpdates.last as Array<{ id: string; reactions: unknown[] }>;
    expect(updated[0]?.reactions).toEqual([serverReaction]);
  });

  it("finds an existing reaction on a deep-linked comment loaded only in commentThread cache", async () => {
    const existingReaction = {
      id: "rx-thread-1",
      comment_id: "c-thread",
      actor_type: "member" as const,
      actor_id: "user-1",
      emoji: "👍",
      created_at: "2026-05-06T05:00:01Z",
    };
    const mainComment = {
      type: "comment" as const,
      id: "c-main",
      author_type: "member" as const,
      author_id: "user-2",
      content: "main timeline comment",
      parent_id: null,
      created_at: "2026-05-06T04:00:00Z",
      updated_at: "2026-05-06T04:00:00Z",
      reactions: [],
      attachments: [],
    };
    const threadComment = {
      id: "c-thread",
      issue_id: "issue-1",
      author_type: "member" as const,
      author_id: "user-2",
      content: "deep-linked thread comment",
      type: "comment" as const,
      parent_id: null,
      created_at: "2026-05-06T03:00:00Z",
      updated_at: "2026-05-06T03:00:00Z",
      reactions: [existingReaction],
      attachments: [],
    };

    queryState.data = [mainComment];
    queryState.threadData = [threadComment];
    // Main timeline cache is present and does NOT contain c-thread; only thread cache has it.
    cacheUpdates.timelineCache = [mainComment];
    cacheUpdates.threadCaches = [
      [["issues", "timeline", "issue-1", "thread", "c-thread"], [threadComment]],
    ];

    const { result } = renderHook(() => useIssueTimeline("issue-1", "user-1", "c-thread"));

    await act(async () => {
      await result.current.toggleReaction("c-thread", "👍");
    });

    expect(stableHandles.toggleMutate).toHaveBeenCalledWith({
      commentId: "c-thread",
      emoji: "👍",
      existing: existingReaction,
      actorId: "user-1",
    });
  });

  it("merges pending comments, deduplicates WS comment:created, and recovers failed comments via retry/edit/discard", async () => {
    const pending = usePendingCommentsStore.getState().enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "Optimistic note",
      createdAt: "2026-05-06T06:00:00Z",
    });

    queryState.data = [];
    const { result, rerender } = renderHook(() => useIssueTimeline("issue-1", "user-1"));
    expect(result.current.timeline).toHaveLength(1);
    expect(result.current.timeline[0]?.id).toBe(pending.clientId);
    expect(result.current.timeline[0]?.optimistic_status).toBe("pending");

    // WS comment:created matches and hides the pending bubble so zero duplicates appear
    const handler = wsHandlers.get("comment:created")!;
    act(() => {
      handler({
        comment: {
          id: "server-comment-1",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "user-1",
          content: "Optimistic note",
          parent_id: null,
          created_at: "2026-05-06T06:00:00Z",
          updated_at: "2026-05-06T06:00:00Z",
          type: "comment",
          reactions: [],
          attachments: [],
        },
      });
    });
    queryState.data = cacheUpdates.last;
    rerender();
    expect(result.current.timeline.map((e) => e.id)).toEqual(["server-comment-1"]);

    // Failed comment edit restores draft and removes failed bubble
    const failed = usePendingCommentsStore.getState().enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "Failed message",
      createdAt: "2026-05-06T06:05:00Z",
    });
    act(() => {
      usePendingCommentsStore.getState().markFailed("issue-1", failed.clientId, "Offline");
    });
    expect(result.current.timeline.some((e) => e.id === failed.clientId && e.optimistic_status === "failed")).toBe(true);

    act(() => {
      result.current.editPendingComment(failed.clientId);
    });
    expect(useCommentDraftStore.getState().getDraft("new:issue-1")).toBe("Failed message");
    expect(usePendingCommentsStore.getState().getById("issue-1", failed.clientId)).toBeUndefined();

    // Failed comment retry re-calls createComment with the same clientId
    const failedForRetry = usePendingCommentsStore.getState().enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "Retry payload",
      createdAt: "2026-05-06T06:06:00Z",
    });
    act(() => {
      usePendingCommentsStore.getState().markFailed("issue-1", failedForRetry.clientId, "500");
    });
    await act(async () => {
      await result.current.retryPendingComment(failedForRetry.clientId);
    });
    expect(stableHandles.createMutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({
        content: "Retry payload",
        clientId: failedForRetry.clientId,
        idempotencyKey: failedForRetry.idempotencyKey,
        authorId: "user-1",
      }),
    );

    // Discard removes failed bubble
    act(() => {
      result.current.discardPendingComment(failedForRetry.clientId);
    });
    expect(usePendingCommentsStore.getState().getById("issue-1", failedForRetry.clientId)).toBeUndefined();

    // Failed thread reply edit restores draft to reply:<issueId>:<rootId> and focuses the thread ReplyInput
    queryState.data = [
      {
        type: "comment",
        id: "root-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "Root comment",
        parent_id: null,
        created_at: "2026-05-06T05:00:00Z",
        updated_at: "2026-05-06T05:00:00Z",
        reactions: [],
        attachments: [],
      },
      {
        type: "comment",
        id: "reply-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "First reply",
        parent_id: "root-1",
        created_at: "2026-05-06T05:01:00Z",
        updated_at: "2026-05-06T05:01:00Z",
        reactions: [],
        attachments: [],
      },
    ];
    rerender();
    const focusReplySpy = vi.fn();
    const releaseReplyFocus = registerReplyComposerFocus("reply:issue-1:root-1", focusReplySpy);
    const failedReply = usePendingCommentsStore.getState().enqueue({
      issueId: "issue-1",
      authorId: "user-1",
      content: "Failed reply text",
      parentId: "reply-1",
      createdAt: "2026-05-06T06:07:00Z",
    });
    act(() => {
      usePendingCommentsStore.getState().markFailed("issue-1", failedReply.clientId, "Offline");
    });
    act(() => {
      result.current.editPendingComment(failedReply.clientId);
    });
    releaseReplyFocus();

    expect(useCommentDraftStore.getState().getDraft("reply:issue-1:root-1")).toBe("Failed reply text");
    expect(focusReplySpy).toHaveBeenCalledTimes(1);
    expect(usePendingCommentsStore.getState().getById("issue-1", failedReply.clientId)).toBeUndefined();
  });
});
