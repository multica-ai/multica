/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { WSClient } from "../api/ws-client";
import { useAnswerCommentQuestion } from "../issues/mutations";
import { questionDraftKey, useQuestionDraftStore } from "../issues/stores/question-draft-store";
import { inboxKeys, inboxUnreadSummaryOptions } from "../inbox/queries";
import { issueKeys, type IssueSortParam } from "../issues/queries";
import type { InboxItem, Issue, ListIssuesCache } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { COALESCED_REFRESH_WINDOW_MS } from "./coalesced-refresh";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

vi.mock("../platform/workspace-storage", () => ({
  getCurrentWsId: () => "ws-1",
  getCurrentSlug: () => "test-ws",
  // Draft stores are now loaded transitively (storage-cleanup → register-all-drafts)
  // so their persist wiring must resolve against this mock.
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));

vi.mock("../hooks", () => ({ useWorkspaceId: () => "ws-1" }));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

// Records every ws.on handler and onAny listener so a test can fire events directly.
function createRecordingWs(): {
  ws: WSClient;
  handlers: Record<string, (p: unknown) => void>;
  emitAny: (msg: { type: string; payload: unknown }) => void;
} {
  const handlers: Record<string, (p: unknown) => void> = {};
  const anyHandlers: Array<(msg: { type: string; payload: unknown }) => void> = [];
  const ws = {
    on: vi.fn((event: string, handler: (p: unknown) => void) => {
      handlers[event] = handler;
      return () => {};
    }),
    onAny: vi.fn((handler: (msg: { type: string; payload: unknown }) => void) => {
      anyHandlers.push(handler);
      return () => {};
    }),
    onReconnect: vi.fn(() => () => {}),
  } as unknown as WSClient;
  return {
    ws,
    handlers,
    emitAny: (msg) => {
      for (const h of anyHandlers) h(msg);
    },
  };
}

function createStores(): RealtimeSyncStores {
  return {
    authStore: Object.assign(() => ({}), {
      getState: () => ({ user: { id: "u1" } }),
      subscribe: () => () => {},
      setState: () => {},
      destroy: () => {},
    }),
  } as unknown as RealtimeSyncStores;
}

function createWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

const updatedSort: IssueSortParam = {
  sort_by: "updated_at",
  sort_direction: "desc",
};
const positionSort: IssueSortParam = { sort_by: "position" };
const updatedBoardKey = issueKeys.listSorted("ws-1", updatedSort);
const positionBoardKey = issueKeys.listSorted("ws-1", positionSort);
const lastActivityBoardKey = issueKeys.listSorted("ws-1", {
  sort_by: "last_activity",
  sort_direction: "desc",
});

function bucketed(): ListIssuesCache {
  return { byStatus: { unstarted: { issues: [], total: 1 } } };
}

describe("useRealtimeSync — comment activity cache coherence", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.clearAllMocks();
  });

  it("invalidates the updated_at-sorted board but leaves the position board", () => {
    qc.setQueryData<ListIssuesCache>(updatedBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(positionBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(lastActivityBoardKey, bucketed());
    qc.setQueryData(issueKeys.timeline("issue-1"), []);

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: createWrapper(qc),
    });

    handlers["comment:created"]?.({
      comment: { id: "c1", issue_id: "issue-1" },
    });

    expect(qc.getQueryState(updatedBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(positionBoardKey)?.isInvalidated).toBe(false);
    // The per-issue timeline is still invalidated as before.
    expect(
      qc.getQueryState(issueKeys.timeline("issue-1"))?.isInvalidated,
    ).toBe(true);
  });

  it("fetches agent names when a comment's agent is new to this member", async () => {
    vi.useFakeTimers();
    try {
      qc.setQueryData(workspaceKeys.agents("ws-1"), []);
      qc.setQueryData(workspaceKeys.agentNames("ws-1"), []);
      const { ws, emitAny } = createRecordingWs();
      renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });

      emitAny({
        type: "comment:created",
        payload: { comment: { id: "c1", issue_id: "issue-1", author_type: "agent", author_id: "agent-9" } },
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);

      expect(qc.getQueryState(workspaceKeys.agentNames("ws-1"))?.isInvalidated).toBe(true);
      expect(qc.getQueryState(workspaceKeys.agents("ws-1"))?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("drops an unsent question answer once the question is reported closed", () => {
    const draft = { step: 1, drafts: { scope: { selected: ["all"], other: "" } } };
    const answered = questionDraftKey("issue-1", "q-answered");
    const dismissed = questionDraftKey("issue-1", "q-dismissed");
    const open = questionDraftKey("issue-1", "q-open");
    for (const key of [answered, dismissed, open]) useQuestionDraftStore.getState().setCard(key, draft);

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    handlers["comment:updated"]?.({
      comment: { id: "q-answered", issue_id: "issue-1", question_answered_at: "2026-12-16T08:01:00Z" },
    });
    handlers["comment:updated"]?.({
      comment: { id: "q-dismissed", issue_id: "issue-1", question_dismissed: true },
    });
    handlers["comment:updated"]?.({
      comment: { id: "q-open", issue_id: "issue-1", question_answered_at: null },
    });

    expect(useQuestionDraftStore.getState().cards).toEqual({ [open]: draft });
    useQuestionDraftStore.setState({ cards: {} });
  });

  it("archives answers, keeps dismissed cards for follow-up and lifts the guard on reopen", async () => {
    const qInbox = (id: string, commentId: string): InboxItem => ({
      id,
      workspace_id: "ws-1",
      recipient_type: "member",
      recipient_id: "u1",
      actor_type: "agent",
      actor_id: "agent-1",
      type: "agent_question",
      severity: "action_required",
      issue_id: "issue-1",
      title: "Question",
      body: null,
      issue_status: "in_progress",
      read: false,
      archived: false,
      created_at: "2026-12-16T08:00:00Z",
      details: { comment_id: commentId },
    });
    const staleList = [
      qInbox("n-answered", "q-answered"),
      qInbox("n-dismissed", "q-dismissed"),
      qInbox("n-open", "q-open"),
    ];
    qc.setQueryData<InboxItem[]>(inboxKeys.list("ws-1"), staleList);

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });

    handlers["comment:updated"]?.({
      comment: { id: "q-answered", issue_id: "issue-1", question_answered_at: "2026-12-16T08:01:00Z" },
    });

    handlers["comment:updated"]?.({
      comment: { id: "q-dismissed", issue_id: "issue-1", question_dismissed: true, question_answered_at: "2026-12-16T08:01:00Z" },
    });

    const after = qc.getQueryData<InboxItem[]>(inboxKeys.list("ws-1"))!;
    expect(after.find((item) => item.id === "n-answered")?.archived).toBe(true);
    expect(after.find((item) => item.id === "n-open")?.archived).toBe(false);

    expect(after.find((item) => item.id === "n-dismissed")).toMatchObject({
      type: "question_follow_up", archived: false, read: false,
    });
    // A stale WS-triggered refetch keeps only the answered question archived.
    const fetchStale = vi.fn(async () => staleList);
    await qc.fetchQuery({ queryKey: inboxKeys.list("ws-1"), queryFn: fetchStale, staleTime: 0 });
    expect(fetchStale).toHaveBeenCalledTimes(1);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list("ws-1"))?.find((item) => item.id === "n-answered")?.archived,
    ).toBe(true);

    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list("ws-1"))?.find((item) => item.id === "n-dismissed")).toMatchObject({
      type: "question_follow_up", archived: false, read: false,
    });

    // Reopening the question (answer deleted) lifts the guard so a refetch brings it back.
    handlers["comment:updated"]?.({
      comment: {
        id: "q-answered",
        issue_id: "issue-1",
        question: { text: "Choose", questions: [] },
        question_answered_at: null,
        question_dismissed: false,
      },
    });
    await qc.fetchQuery({ queryKey: inboxKeys.list("ws-1"), queryFn: fetchStale, staleTime: 0 });
    expect(fetchStale).toHaveBeenCalledTimes(2);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list("ws-1"))?.find((item) => item.id === "n-answered")?.archived,
    ).toBe(false);
  });

  it("re-reads the unread summary when a closed question's local count was applied twice", async () => {
    // The summary already leaves the answered question out, but the list still
    // holds it: the local decrement then takes away another issue's unread.
    const row = {
      id: "n-1", workspace_id: "ws-1", recipient_type: "member", recipient_id: "u1",
      actor_type: "agent", actor_id: "agent-1", body: null, type: "agent_question", severity: "action_required", issue_id: "issue-1", title: "Question",
      issue_status: "in_progress", read: false, archived: false, created_at: "2026-12-16T08:00:00Z",
      details: { comment_id: "q-1" },
    } satisfies InboxItem;
    const summary = [{ workspace_id: "ws-1", count: 1 }];
    const getInboxUnreadSummary = vi.fn(async () => summary);
    setApiInstance({ getInboxUnreadSummary } as unknown as ApiClient);
    qc.setQueryData<InboxItem[]>(inboxKeys.list("ws-1"), [row]);
    qc.setQueryData(inboxKeys.unreadSummary(), summary);

    const { ws, handlers } = createRecordingWs();
    renderHook(
      () => {
        useQuery({ ...inboxUnreadSummaryOptions(), enabled: true, staleTime: Infinity });
        useRealtimeSync(ws, createStores());
      },
      { wrapper: createWrapper(qc) },
    );
    expect(getInboxUnreadSummary).not.toHaveBeenCalled();
    const closed = { comment: { id: "q-1", issue_id: "issue-1", question_answered_at: "2026-12-16T08:01:00Z" } };
    act(() => handlers["comment:updated"]?.(closed));

    await waitFor(() => expect(getInboxUnreadSummary).toHaveBeenCalledWith(expect.any(AbortSignal), { fresh: true }));
    await waitFor(() => expect(qc.getQueryData(inboxKeys.unreadSummary())).toEqual(summary));

    // Later updates of the same closed question (a pin) ask for nothing more.
    await act(async () => handlers["comment:updated"]?.(closed));
    expect(getInboxUnreadSummary).toHaveBeenCalledTimes(1);
  });

  it("keeps an unsent question answer when a comment update shows it closed during our own request", async () => {
    const draft = { step: 0, drafts: { scope: { selected: ["all"], other: "" } } };
    const key = questionDraftKey("issue-1", "q-1");
    useQuestionDraftStore.getState().setCard(key, draft);
    let fail!: (error: Error) => void;
    const answerCommentQuestion = vi.fn(() => new Promise((_, reject) => { fail = reject; }));
    setApiInstance({ answerCommentQuestion } as unknown as ApiClient);
    const { ws, handlers } = createRecordingWs();
    const { result } = renderHook(
      () => {
        useRealtimeSync(ws, createStores());
        return useAnswerCommentQuestion("issue-1");
      },
      { wrapper: createWrapper(qc) },
    );
    // Someone pins the question after the answer is saved, before the agent starts.
    const pinned = {
      comment: { id: "q-1", issue_id: "issue-1", question_answered_at: "2026-12-16T08:01:00Z", pinned_at: "2026-12-16T08:01:01Z" },
    };

    const request = result.current.mutateAsync({ commentId: "q-1", answers: [] }).catch(() => {});
    await vi.waitFor(() => expect(answerCommentQuestion).toHaveBeenCalled());
    handlers["comment:updated"]?.(pinned);
    expect(useQuestionDraftStore.getState().cards).toEqual({ [key]: draft });

    fail(new Error("503"));
    await request;
    expect(useQuestionDraftStore.getState().cards).toEqual({ [key]: draft });

    // With nothing of ours pending, the same update is a real close.
    handlers["comment:updated"]?.(pinned);
    expect(useQuestionDraftStore.getState().cards).toEqual({});
  });

  it("uses update/delete owner revisions and re-sorts only last_activity", () => {
    const detailKey = issueKeys.detail("ws-1", "issue-1");
    qc.setQueryData<Issue>(detailKey, {
      id: "issue-1",
      workspace_id: "ws-1",
      revision: 1,
    } as Issue);
    qc.setQueryData<ListIssuesCache>(updatedBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(positionBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(lastActivityBoardKey, bucketed());
    qc.setQueryData(issueKeys.timeline("issue-1"), []);

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: createWrapper(qc),
    });

    handlers["comment:updated"]?.({
      comment: { id: "c1", issue_id: "issue-1" },
      issue_revision: 2,
    });

    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(updatedBoardKey)?.isInvalidated).toBe(false);
    expect(qc.getQueryState(positionBoardKey)?.isInvalidated).toBe(false);

    qc.setQueryData<Issue>(detailKey, {
      id: "issue-1",
      workspace_id: "ws-1",
      revision: 2,
    } as Issue);
    qc.setQueryData<ListIssuesCache>(lastActivityBoardKey, bucketed());

    handlers["comment:deleted"]?.({
      comment_id: "c1",
      issue_id: "issue-1",
      issue_revision: 3,
    });

    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityBoardKey)?.isInvalidated).toBe(true);
  });

  it("advances a detail one revision behind from the comment event instead of refetching it", () => {
    const detailKey = issueKeys.detail("ws-1", "issue-1");
    qc.setQueryData<Issue>(detailKey, {
      id: "issue-1",
      workspace_id: "ws-1",
      revision: 1,
      updated_at: "2026-12-01T00:00:00Z",
      last_activity_at: "2026-12-01T00:00:00Z",
    } as Issue);
    qc.setQueryData<ListIssuesCache>(updatedBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(positionBoardKey, bucketed());
    qc.setQueryData<ListIssuesCache>(lastActivityBoardKey, bucketed());

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: createWrapper(qc),
    });

    handlers["comment:created"]?.({
      comment: { id: "c1", issue_id: "issue-1" },
      issue_revision: 2,
      issue_updated_at: "2026-12-11T08:00:00Z",
      issue_last_activity_at: "2026-12-11T08:00:00.5Z",
    });

    expect(qc.getQueryData<Issue>(detailKey)).toMatchObject({
      revision: 2,
      updated_at: "2026-12-11T08:00:00Z",
      last_activity_at: "2026-12-11T08:00:00.5Z",
    });
    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(false);
    // Boards ordered by the moved timestamps still refetch to re-sort.
    expect(qc.getQueryState(updatedBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(positionBoardKey)?.isInvalidated).toBe(false);

    handlers["comment:deleted"]?.({
      comment_id: "c1",
      issue_id: "issue-1",
      issue_revision: 3,
      issue_updated_at: "2026-12-11T08:00:00Z",
      issue_last_activity_at: "2026-12-11T08:01:00Z",
    });

    expect(qc.getQueryData<Issue>(detailKey)).toMatchObject({
      revision: 3,
      last_activity_at: "2026-12-11T08:01:00Z",
    });
    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(false);
  });

  it("keeps a board sorted by the moved timestamps stale so it still re-sorts", () => {
    const issueOnBoard = {
      id: "issue-1",
      workspace_id: "ws-1",
      revision: 1,
      status: "todo",
      updated_at: "2026-12-01T00:00:00Z",
    } as Issue;
    const board = (): ListIssuesCache => ({
      byStatus: { unstarted: { issues: [issueOnBoard], total: 1 } },
    });
    qc.setQueryData<ListIssuesCache>(updatedBoardKey, board());
    qc.setQueryData<ListIssuesCache>(lastActivityBoardKey, board());
    qc.setQueryData<ListIssuesCache>(positionBoardKey, board());

    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: createWrapper(qc),
    });

    handlers["comment:created"]?.({
      comment: { id: "c1", issue_id: "issue-1" },
      issue_revision: 2,
      issue_updated_at: "2026-12-11T08:00:00Z",
      issue_last_activity_at: "2026-12-11T08:00:00Z",
    });

    expect(qc.getQueryState(updatedBoardKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityBoardKey)?.isInvalidated).toBe(true);
    // A board in any other order is advanced in place.
    expect(qc.getQueryState(positionBoardKey)?.isInvalidated).toBe(false);
    expect(
      qc.getQueryData<ListIssuesCache>(positionBoardKey)?.byStatus.unstarted?.issues[0],
    ).toMatchObject({ revision: 2, updated_at: "2026-12-11T08:00:00Z" });
  });

  it("ignores a comment event with no issue_id", () => {
    qc.setQueryData<ListIssuesCache>(updatedBoardKey, bucketed());

    const { handlers } = (() => {
      const rec = createRecordingWs();
      renderHook(() => useRealtimeSync(rec.ws, createStores()), {
        wrapper: createWrapper(qc),
      });
      return rec;
    })();

    handlers["comment:created"]?.({ comment: { id: "c1" } });

    expect(qc.getQueryState(updatedBoardKey)?.isInvalidated).toBe(false);
  });

  it.each(["task:completed", "task:failed", "task:cancelled"] as const)(
    "reconciles issue timeline and detail when %s arrives even if a follow-up task event lands immediately",
    async (eventType) => {
      vi.useFakeTimers();
      try {
        const timelineKey = issueKeys.timeline("issue-1");
        const detailKey = issueKeys.detail("ws-1", "issue-1");
        const otherTimelineKey = issueKeys.timeline("issue-2");
        qc.setQueryData(timelineKey, []);
        qc.setQueryData<Issue>(detailKey, {
          id: "issue-1",
          workspace_id: "ws-1",
          revision: 1,
        } as Issue);
        qc.setQueryData(otherTimelineKey, []);

        const { ws, emitAny } = createRecordingWs();
        renderHook(() => useRealtimeSync(ws, createStores()), {
          wrapper: createWrapper(qc),
        });

        emitAny({ type: eventType, payload: { task_id: "t1", issue_id: "issue-1" } });
        // A follow-up non-terminal event on the same issue within the 100ms
        // debounce window must not cancel the terminal timeline reconcile.
        emitAny({ type: "task:queued", payload: { task_id: "t2", issue_id: "issue-1" } });

        await vi.advanceTimersByTimeAsync(150);

        expect(qc.getQueryState(timelineKey)?.isInvalidated).toBe(true);
        expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
        expect(qc.getQueryState(otherTimelineKey)?.isInvalidated).toBe(false);
      } finally {
        vi.useRealTimers();
      }
    },
  );

  it.each([
    { cached: 3, event: 3, refetch: false },
    { cached: 2, event: 3, refetch: true },
    // 0 is no revision, not one every cache has reached.
    { cached: 3, event: 0, refetch: true },
  ])(
    "refetches the detail on a terminal task event only when it lags the event's revision (cached $cached, event $event)",
    async ({ cached, event, refetch }) => {
      vi.useFakeTimers();
      try {
        const timelineKey = issueKeys.timeline("issue-1");
        const detailKey = issueKeys.detail("ws-1", "issue-1");
        qc.setQueryData(timelineKey, []);
        qc.setQueryData<Issue>(detailKey, {
          id: "issue-1",
          workspace_id: "ws-1",
          revision: cached,
        } as Issue);

        const { ws, emitAny } = createRecordingWs();
        renderHook(() => useRealtimeSync(ws, createStores()), {
          wrapper: createWrapper(qc),
        });

        emitAny({
          type: "task:completed",
          payload: { task_id: "t1", issue_id: "issue-1", issue_revision: event },
        });
        await vi.advanceTimersByTimeAsync(150);

        expect(qc.getQueryState(timelineKey)?.isInvalidated).toBe(true);
        expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(refetch);
      } finally {
        vi.useRealTimers();
      }
    },
  );

  it("does not invalidate issue timeline on non-terminal task events", async () => {
    vi.useFakeTimers();
    try {
      const timelineKey = issueKeys.timeline("issue-1");
      qc.setQueryData(timelineKey, []);

      const { ws, emitAny } = createRecordingWs();
      renderHook(() => useRealtimeSync(ws, createStores()), {
        wrapper: createWrapper(qc),
      });

      emitAny({ type: "task:queued", payload: { task_id: "t1", issue_id: "issue-1" } });
      emitAny({ type: "task:running", payload: { task_id: "t1", issue_id: "issue-1" } });
      emitAny({ type: "task:usage", payload: { task_id: "t1", issue_id: "issue-1" } });

      await vi.advanceTimersByTimeAsync(150);

      expect(qc.getQueryState(timelineKey)?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });
});
