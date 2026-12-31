// @vitest-environment node
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import type {
  ChatMessage,
  ChatPendingTask,
  ChatQueuedTask,
  Project,
} from "@multica/core/types";

const mockApi = vi.hoisted(() => ({
  listChatMessages: vi.fn(),
  getPendingChatTask: vi.fn(),
}));

vi.mock("@/data/api", () => ({ api: mockApi }));

import {
  canActivateProjectChat,
  canUseProjectChat,
  hasPendingProjectChatInput,
  hasProjectChat,
  isLeadSwapToUnboundBlocked,
  isPendingChatTurnVisible,
  isProjectChatOwner,
  isProjectUserQueuedTask,
  isProjectWorkbenchEnabled,
  projectChatDraftKey,
  shouldShowChatEmptyState,
} from "./project-chat";
import {
  chatMessagesOptions,
  pendingChatTaskOptions,
  syncChatSessionQueries,
} from "@/data/queries/chat";

function makeProject(over: Partial<Project> = {}): Project {
  return {
    id: "proj-1",
    workspace_id: "ws-1",
    title: "Launch Plan",
    description: null,
    icon: null,
    status: "in_progress",
    priority: "none",
    lead_type: null,
    lead_id: null,
    lead_agent_id: "agent-1",
    chat_session_id: "sess-1",
    chat_session_owner_id: "user-1",
    archived_at: null,
    start_date: null,
    due_date: null,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    issue_count: 2,
    done_count: 0,
    resource_count: 0,
    ...over,
  };
}

describe("project-chat helpers", () => {
  it("opens the new Projects only when the server reports new_project or multica_v1", () => {
    expect(isProjectWorkbenchEnabled(undefined)).toBe(false);
    expect(isProjectWorkbenchEnabled({})).toBe(false);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { new_project: false, multica_v1: false },
      }),
    ).toBe(false);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { new_project: true, multica_v1: false },
      }),
    ).toBe(true);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { new_project: false, multica_v1: true },
      }),
    ).toBe(true);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { multica_v1: true },
      }),
    ).toBe(true);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { new_project: true, multica_v1: true },
      }),
    ).toBe(true);
  });

  it("allows Project Chat only for non-guest owners when the server supports it", () => {
    const project = makeProject();

    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);

    // Flag off
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: false,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(false);

    // Guest
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: true,
      }),
    ).toBe(false);

    // Second member on a shared project
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-2",
        isGuest: false,
      }),
    ).toBe(false);

    // Archived projects still allow read-only chat access for the owner
    expect(
      canUseProjectChat(makeProject({ archived_at: "2026-12-10T00:00:00Z" }), {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);
  });

  it("allows activating Project Chat only on non-archived legacy projects for non-guest owners", () => {
    const legacy = makeProject({
      lead_agent_id: null,
      chat_session_id: null,
      chat_session_owner_id: null,
    });

    expect(hasProjectChat(legacy)).toBe(false);
    expect(isProjectChatOwner(legacy, "user-1")).toBe(true);
    expect(
      canActivateProjectChat(legacy, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);

    // Already activated
    expect(
      canActivateProjectChat(makeProject(), {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(false);

    // Archived legacy project cannot be activated
    expect(
      canActivateProjectChat(
        makeProject({
          lead_agent_id: null,
          chat_session_id: null,
          chat_session_owner_id: null,
          archived_at: "2026-12-10T00:00:00Z",
        }),
        { workbenchEnabled: true, userId: "user-1", isGuest: false },
      ),
    ).toBe(false);

    // Guest cannot activate
    expect(
      canActivateProjectChat(legacy, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: true,
      }),
    ).toBe(false);
  });

  it("filters out wakeup, kickoff, and check-in system turns from user queued bubbles", () => {
    const humanTask: ChatQueuedTask = {
      task_id: "t-1",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-1",
      message_kind: "message",
      content: "Follow up on API",
    };
    const legacyHumanTask: ChatQueuedTask = {
      task_id: "t-2",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-2",
      content: "Legacy server without message_kind",
    };
    const wakeupTask: ChatQueuedTask = {
      task_id: "t-3",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-3",
      wakeup_id: "wk-1",
      content: "Check status",
    };
    const checkinTask: ChatQueuedTask = {
      task_id: "t-4",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-4",
      message_kind: "project_checkin",
    };
    const kickoffTask: ChatQueuedTask = {
      task_id: "t-5",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-5",
      message_kind: "project_kickoff",
    };

    expect(isProjectUserQueuedTask(humanTask)).toBe(true);
    expect(isProjectUserQueuedTask(legacyHumanTask)).toBe(true);
    expect(isProjectUserQueuedTask(wakeupTask)).toBe(false);
    expect(isProjectUserQueuedTask(checkinTask)).toBe(false);
    expect(isProjectUserQueuedTask(kickoffTask)).toBe(false);
  });

  it("namespaces project chat drafts per project", () => {
    expect(projectChatDraftKey("proj-42")).toBe("project-workbench:proj-42");
  });

  it("hides empty state during kickoff or when queued follow-ups exist", () => {
    const runningKickoff: ChatPendingTask = {
      task_id: "task-kickoff",
      status: "running",
      supports_queue: true,
    };

    // Kickoff in flight with zero visible messages: must render live footer, not emptyState.
    expect(isPendingChatTurnVisible([], runningKickoff)).toBe(true);
    expect(
      shouldShowChatEmptyState({
        visibleMessages: [],
        pendingTask: runningKickoff,
        queuedCount: 0,
      }),
    ).toBe(false);

    // Queued human follow-up during/after kickoff with zero visible messages: must stay visible.
    expect(
      shouldShowChatEmptyState({
        visibleMessages: [],
        pendingTask: {},
        queuedCount: 1,
      }),
    ).toBe(false);

    // Assistant reply already persisted for the pending task -> live section no longer active.
    const persistedAssistant: ChatMessage = {
      id: "msg-a1",
      chat_session_id: "sess-1",
      role: "assistant",
      content: "Welcome!",
      task_id: "task-kickoff",
      created_at: "2026-12-22T00:00:00Z",
    };
    expect(isPendingChatTurnVisible([persistedAssistant], runningKickoff)).toBe(
      false,
    );

    // Idle session with no visible messages, no running task, and no queued messages -> show empty state.
    expect(
      shouldShowChatEmptyState({
        visibleMessages: [],
        pendingTask: {},
        queuedCount: 0,
      }),
    ).toBe(true);
  });

  it("blocks swapping to an unbound Lead Agent unless pending status is confirmed idle (including timeout/error and refetching)", async () => {
    const activeTurn: ChatPendingTask = {
      task_id: "task-1",
      status: "running",
    };
    const queuedOnly: ChatPendingTask = {
      queued_tasks: [
        {
          task_id: "task-2",
          status: "queued",
          created_at: "2026-12-22T00:00:00Z",
          message_id: "msg-2",
          content: "Follow up with attachment",
        },
      ],
    };

    expect(hasPendingProjectChatInput(activeTurn)).toBe(true);
    expect(hasPendingProjectChatInput(queuedOnly)).toBe(true);
    expect(hasPendingProjectChatInput({})).toBe(false);

    // Bound target is always allowed (server reassigns queued follow-ups).
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: true,
        pendingTask: activeTurn,
        pendingTaskStatus: "success",
        pendingTaskFetching: false,
      }),
    ).toBe(false);
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: true,
        pendingTask: undefined,
        pendingTaskStatus: "error",
        pendingTaskFetching: false,
      }),
    ).toBe(false);

    // Unbound target is blocked while running, queued, pending, errored, or refetching stale cache.
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: activeTurn,
        pendingTaskStatus: "success",
        pendingTaskFetching: false,
      }),
    ).toBe(true);
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: queuedOnly,
        pendingTaskStatus: "success",
        pendingTaskFetching: false,
      }),
    ).toBe(true);
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: undefined,
        pendingTaskStatus: "pending",
        pendingTaskFetching: true,
      }),
    ).toBe(true);
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: {},
        pendingTaskStatus: "success",
        pendingTaskFetching: true,
      }),
    ).toBe(true);

    // Real QueryObserver timeout/error case: status="error", isFetched=true, data=undefined -> MUST stay blocked.
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    mockApi.getPendingChatTask
      .mockReset()
      .mockRejectedValueOnce(new Error("Request timed out"))
      .mockResolvedValueOnce({});

    const observer = new QueryObserver(qc, pendingChatTaskOptions("sess-err"));
    const unsubscribe = observer.subscribe(() => {});
    await observer.refetch();
    const errored = observer.getCurrentResult();
    expect(errored.status).toBe("error");
    expect(errored.isFetched).toBe(true);
    expect(errored.data).toBeUndefined();
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: errored.data,
        pendingTaskStatus: errored.status,
        pendingTaskFetching: errored.isFetching,
      }),
    ).toBe(true);

    // After user taps Retry and server confirms idle -> swap is allowed.
    await observer.refetch();
    const recovered = observer.getCurrentResult();
    expect(recovered.status).toBe("success");
    expect(
      isLeadSwapToUnboundBlocked({
        targetRuntimeBound: false,
        pendingTask: recovered.data,
        pendingTaskStatus: recovered.status,
        pendingTaskFetching: recovered.isFetching,
      }),
    ).toBe(false);

    unsubscribe();
    qc.clear();
  });

  it("syncChatSessionQueries refetches staleTime:Infinity messages and pendingTask on re-entry", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const sessionId = "sess-resync";
    const userMsg: ChatMessage = {
      id: "msg-u1",
      chat_session_id: sessionId,
      role: "user",
      content: "Status?",
      task_id: "task-1",
      created_at: "2026-12-22T00:00:00Z",
    };
    const replyMsg: ChatMessage = {
      id: "msg-a1",
      chat_session_id: sessionId,
      role: "assistant",
      content: "All green.",
      task_id: "task-1",
      created_at: "2026-12-22T00:00:05Z",
    };

    mockApi.listChatMessages
      .mockReset()
      .mockResolvedValueOnce([userMsg])
      .mockResolvedValueOnce([userMsg, replyMsg]);
    mockApi.getPendingChatTask
      .mockReset()
      .mockResolvedValueOnce({ task_id: "task-1", status: "running" })
      .mockResolvedValueOnce({});

    // Initial load while viewing Chat
    await qc.fetchQuery(chatMessagesOptions(sessionId));
    await qc.fetchQuery(pendingChatTaskOptions(sessionId));
    expect(mockApi.listChatMessages).toHaveBeenCalledTimes(1);
    expect(mockApi.getPendingChatTask).toHaveBeenCalledTimes(1);

    // Without resync, staleTime: Infinity serves cached data without hitting API.
    const cachedBefore = await qc.fetchQuery(chatMessagesOptions(sessionId));
    expect(cachedBefore).toHaveLength(1);
    expect(mockApi.listChatMessages).toHaveBeenCalledTimes(1);

    // Re-entering Project Chat triggers syncChatSessionQueries -> marks stale & refetches.
    await syncChatSessionQueries(qc, sessionId);
    const refreshedMessages = await qc.fetchQuery(chatMessagesOptions(sessionId));
    const refreshedPending = await qc.fetchQuery(pendingChatTaskOptions(sessionId));

    expect(mockApi.listChatMessages).toHaveBeenCalledTimes(2);
    expect(mockApi.getPendingChatTask).toHaveBeenCalledTimes(2);
    expect(refreshedMessages).toHaveLength(2);
    expect(refreshedPending).toEqual({});

    qc.clear();
  });
});
