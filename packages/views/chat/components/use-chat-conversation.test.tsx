import { type ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { createChatStore, registerChatStore } from "@multica/core/chat";
import { chatKeys } from "@multica/core/chat/queries";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { Agent, ChatPendingTask, ChatQueuedTask, MemberWithUser } from "@multica/core/types";
import {
  resolveChatStatusBannerKind,
  useChatConversation,
  type UseChatConversationOptions,
} from "./use-chat-conversation";

const mocks = vi.hoisted(() => ({
  currentWsId: "ws-1",
  userId: "user-1",
  sendChatMessage: vi.fn(),
  cancelTaskById: vi.fn(),
  clearQueuedChatTasks: vi.fn(),
  prioritizeQueuedChatTask: vi.fn(),
  reorderQueuedChatTasks: vi.fn(),
  updateQueuedChatTask: vi.fn(),
  listChatDraftRestores: vi.fn(),
  consumeChatDraftRestore: vi.fn(),
  listChatMessagesPage: vi.fn(),
  getPendingChatTask: vi.fn(),
  listChatSessionWakeups: vi.fn(),
  listMembers: vi.fn(),
  toastError: vi.fn(),
  toastInfo: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/platform", () => ({ getCurrentWsId: () => mocks.currentWsId }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: mocks.userId } }),
}));
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: (agent: { runtime_id?: string | null }) => Boolean(agent.runtime_id),
  useAgentPresenceDetail: () => ({ availability: "online" as const }),
}));
vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      sendChatMessage: (...args: unknown[]) => mocks.sendChatMessage(...args),
      cancelTaskById: (...args: unknown[]) => mocks.cancelTaskById(...args),
      clearQueuedChatTasks: (...args: unknown[]) => mocks.clearQueuedChatTasks(...args),
      prioritizeQueuedChatTask: (...args: unknown[]) => mocks.prioritizeQueuedChatTask(...args),
      reorderQueuedChatTasks: (...args: unknown[]) => mocks.reorderQueuedChatTasks(...args),
      updateQueuedChatTask: (...args: unknown[]) => mocks.updateQueuedChatTask(...args),
      listChatDraftRestores: (...args: unknown[]) => mocks.listChatDraftRestores(...args),
      consumeChatDraftRestore: (...args: unknown[]) => mocks.consumeChatDraftRestore(...args),
      listChatMessagesPage: (...args: unknown[]) => mocks.listChatMessagesPage(...args),
      getPendingChatTask: (...args: unknown[]) => mocks.getPendingChatTask(...args),
      listChatSessionWakeups: (...args: unknown[]) => mocks.listChatSessionWakeups(...args),
      listMembers: (...args: unknown[]) => mocks.listMembers(...args),
    },
  };
});
vi.mock("@multica/core/chat/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/queries")>();
  return {
    ...actual,
    usePendingChatTurnPolling: () => {},
  };
});
vi.mock("@multica/core/chat/mutations", () => ({
  useMarkChatSessionRead: () => ({ mutate: vi.fn() }),
  useConsumeChatDraftRestore: () => ({
    mutate: (
      { sessionId, restoreId }: { sessionId: string; restoreId: string },
      opts?: { onSuccess?: () => void; onSettled?: () => void },
    ) => {
      void Promise.resolve(mocks.consumeChatDraftRestore(sessionId, restoreId)).finally(() => {
        opts?.onSuccess?.();
        opts?.onSettled?.();
      });
    },
  }),
}));
vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => true,
}));
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (fn: (s: Record<string, Record<string, string>>) => string) => fn({
    input: {
      send_failed_toast: "send_failed_toast",
      send_blocked_toast: "send_blocked_toast",
      runtime_required_toast: "runtime_required_toast",
      runtime_access_denied_toast: "runtime_access_denied_toast",
      attachment_bind_failed_toast: "attachment_bind_failed_toast",
    },
    queue: {
      finish_draft: "finish_draft",
      edit_waiting: "edit_waiting",
      action_failed_toast: "action_failed_toast",
      steer_unavailable_toast: "steer_unavailable_toast",
    },
  }) }),
}));
vi.mock("sonner", () => ({
  toast: {
    error: (...args: unknown[]) => mocks.toastError(...args),
    info: (...args: unknown[]) => mocks.toastInfo(...args),
  },
}));

const SESSION_ID = "sess-engine-1";
const TASK_UUID = "11111111-1111-4111-8111-111111111111";

const ownedAgent = {
  id: "agent-owned",
  workspace_id: "ws-1",
  name: "Lambda",
  runtime_id: "rt-1",
  owner_id: "user-1",
  permission_mode: "private",
  archived_at: null,
  skills: [{ id: "sk-1", name: "deploy", description: "Deploy", content: "" }],
} as unknown as Agent;

const revokedAgent = {
  id: "agent-revoked",
  workspace_id: "ws-1",
  name: "Private Bot",
  runtime_id: "rt-1",
  owner_id: "other-user",
  permission_mode: "private",
  archived_at: null,
  skills: [{ id: "sk-2", name: "secret", description: "Secret", content: "" }],
} as unknown as Agent;

function makeQueryClient() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    { user_id: "user-1", role: "member" } as unknown as MemberWithUser,
  ]);
  qc.setQueryData(chatKeys.messagesPage(SESSION_ID), {
    pages: [{ messages: [], limit: 50, has_more: false }],
    pageParams: [null],
  });
  qc.setQueryData(chatKeys.wakeups(SESSION_ID), []);
  return qc;
}

function renderConversation(qc: QueryClient, initialProps: UseChatConversationOptions) {
  function wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }
  return renderHook((props: UseChatConversationOptions) => useChatConversation(props), {
    initialProps,
    wrapper,
  });
}

describe("resolveChatStatusBannerKind", () => {
  it("enforces access_revoked > no_agent > agent_archived > session_archived > runtime_required > offline/unstable", () => {
    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: true,
        noAgent: true,
        isAgentArchived: true,
        isReadOnly: true,
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("access_revoked");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: true,
        isAgentArchived: true,
        isReadOnly: true,
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("no_agent");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: true,
        isReadOnly: true,
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("agent_archived");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: false,
        isReadOnly: true,
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("session_archived");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: false,
        isReadOnly: true,
        readOnlyReason: "project",
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("project_archived");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: false,
        isReadOnly: false,
        hasAgent: true,
        isAgentRuntimeBound: false,
        availability: "offline",
      }),
    ).toBe("runtime_required");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: false,
        isReadOnly: false,
        hasAgent: true,
        isAgentRuntimeBound: true,
        availability: "unstable",
      }),
    ).toBe("unstable");

    expect(
      resolveChatStatusBannerKind({
        isAgentAccessRevoked: false,
        noAgent: false,
        isAgentArchived: false,
        hasAgent: false,
        isAgentRuntimeBound: false,
        availability: "online",
      }),
    ).toBeNull();
  });
});

describe("useChatConversation shared engine", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.currentWsId = "ws-1";
    mocks.userId = "user-1";
    const store = createChatStore({
      storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    });
    registerChatStore(store);
    mocks.listChatDraftRestores.mockResolvedValue({ restores: [] });
    mocks.consumeChatDraftRestore.mockResolvedValue(undefined);
    mocks.listChatMessagesPage.mockResolvedValue({ messages: [], limit: 50, has_more: false });
    mocks.getPendingChatTask.mockResolvedValue(null);
    mocks.listChatSessionWakeups.mockResolvedValue([]);
    mocks.listMembers.mockResolvedValue([
      { user_id: "user-1", role: "member" } as unknown as MemberWithUser,
    ]);
  });

  it("gates revoked invoke permissions up front and clears slash skills", async () => {
    const qc = makeQueryClient();
    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: revokedAgent,
    });

    expect(result.current.isAgentAccessRevoked).toBe(true);
    expect(result.current.statusBannerKind).toBe("access_revoked");
    expect(result.current.canSend).toBe(false);
    expect(result.current.inputDisabled).toBe(true);
    expect(result.current.uploadEnabled).toBe(false);
    expect(result.current.slashSkills).toEqual([]);

    let accepted = true;
    await act(async () => {
      accepted = await result.current.handleSend("hello");
    });
    expect(accepted).toBe(false);
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();
  });

  it("surfaces session_archived banner for read-only chats and derives canEditAgent from ownership/role", () => {
    const qc = makeQueryClient();
    const sharedUnboundAgent = {
      ...ownedAgent,
      id: "agent-shared-unbound",
      owner_id: "other-user",
      runtime_id: null,
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace", target_id: "ws-1" }],
    } as unknown as Agent;

    const { result: archivedResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      isReadOnly: true,
    });
    expect(archivedResult.current.statusBannerKind).toBe("session_archived");
    expect(archivedResult.current.canSend).toBe(false);
    expect(archivedResult.current.inputDisabled).toBe(true);
    expect(archivedResult.current.canEditAgent).toBe(true);

    const { result: archivedUnboundResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedUnboundAgent,
      isReadOnly: true,
      memberRole: "admin",
    });
    expect(archivedUnboundResult.current.statusBannerKind).toBe("session_archived");
    expect(archivedUnboundResult.current.isAgentRuntimeRequired).toBe(false);
    expect(archivedUnboundResult.current.canSend).toBe(false);
    expect(archivedUnboundResult.current.inputDisabled).toBe(true);

    const { result: memberResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedUnboundAgent,
      memberRole: "member",
    });
    expect(memberResult.current.statusBannerKind).toBe("runtime_required");
    expect(memberResult.current.isAgentRuntimeRequired).toBe(true);
    expect(memberResult.current.canEditAgent).toBe(false);

    const { result: adminResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedUnboundAgent,
      memberRole: "admin",
    });
    expect(adminResult.current.statusBannerKind).toBe("runtime_required");
    expect(adminResult.current.isAgentRuntimeRequired).toBe(true);
    expect(adminResult.current.canEditAgent).toBe(true);
  });

  it("blocks sending without showing permission messages or bind access while the member list is delayed", async () => {
    const sharedBoundAgent = {
      ...ownedAgent,
      id: "agent-shared-bound",
      owner_id: "other-user",
      runtime_id: "rt-1",
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace", target_id: "ws-1" }],
    } as unknown as Agent;
    const sharedUnboundAgent = {
      ...sharedBoundAgent,
      id: "agent-shared-unbound",
      runtime_id: null,
    } as unknown as Agent;

    let resolveMembers!: (value: MemberWithUser[]) => void;
    mocks.listMembers.mockImplementation(
      () =>
        new Promise<MemberWithUser[]>((resolve) => {
          resolveMembers = resolve;
        }),
    );

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    qc.setQueryData(chatKeys.messagesPage(SESSION_ID), {
      pages: [{ messages: [], limit: 50, has_more: false }],
      pageParams: [null],
    });
    qc.setQueryData(chatKeys.wakeups(SESSION_ID), []);

    const { result: boundResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedBoundAgent,
    });
    const { result: unboundResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedUnboundAgent,
    });

    // While members are still loading, neither agent shows a permission error
    // or bind access, and sending stays blocked.
    expect(boundResult.current.isPermissionPending).toBe(true);
    expect(boundResult.current.isAgentAccessRevoked).toBe(false);
    expect(boundResult.current.statusBannerKind).toBeNull();
    expect(boundResult.current.canSend).toBe(false);
    expect(boundResult.current.inputDisabled).toBe(true);

    expect(unboundResult.current.isPermissionPending).toBe(true);
    expect(unboundResult.current.isAgentAccessRevoked).toBe(false);
    expect(unboundResult.current.statusBannerKind).toBe("runtime_required");
    expect(unboundResult.current.canEditAgent).toBeNull();
    expect(unboundResult.current.canSend).toBe(false);
    expect(unboundResult.current.inputDisabled).toBe(true);

    let accepted = true;
    await act(async () => {
      accepted = await boundResult.current.handleSend("hello while loading");
    });
    expect(accepted).toBe(false);
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();

    // Once the member list arrives, admin gets bind access and bound agent unlocks.
    await act(async () => {
      resolveMembers([{ user_id: "user-1", role: "admin" } as unknown as MemberWithUser]);
    });

    await waitFor(() => {
      expect(boundResult.current.isPermissionPending).toBe(false);
      expect(boundResult.current.isAgentAccessRevoked).toBe(false);
      expect(boundResult.current.canSend).toBe(true);
      expect(boundResult.current.inputDisabled).toBe(false);
      expect(unboundResult.current.isPermissionPending).toBe(false);
      expect(unboundResult.current.canEditAgent).toBe(true);
    });
  });

  it("keeps sending blocked without false permission messages when the member list request fails", async () => {
    const sharedBoundAgent = {
      ...ownedAgent,
      id: "agent-shared-bound-fail",
      owner_id: "other-user",
      runtime_id: "rt-1",
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace", target_id: "ws-1" }],
    } as unknown as Agent;
    const sharedUnboundAgent = {
      ...sharedBoundAgent,
      id: "agent-shared-unbound-fail",
      runtime_id: null,
    } as unknown as Agent;

    mocks.listMembers.mockRejectedValue(new Error("members unavailable"));

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    qc.setQueryData(chatKeys.messagesPage(SESSION_ID), {
      pages: [{ messages: [], limit: 50, has_more: false }],
      pageParams: [null],
    });
    qc.setQueryData(chatKeys.wakeups(SESSION_ID), []);

    const { result: boundResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedBoundAgent,
    });
    const { result: unboundResult } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: sharedUnboundAgent,
    });

    await waitFor(() => expect(mocks.listMembers).toHaveBeenCalled());
    await waitFor(() =>
      expect(qc.getQueryState(memberListOptions("ws-1").queryKey)?.status).toBe("error"),
    );

    expect(boundResult.current.isPermissionPending).toBe(true);
    expect(boundResult.current.isAgentAccessRevoked).toBe(false);
    expect(boundResult.current.statusBannerKind).toBeNull();
    expect(boundResult.current.canSend).toBe(false);
    expect(boundResult.current.inputDisabled).toBe(true);

    expect(unboundResult.current.isPermissionPending).toBe(true);
    expect(unboundResult.current.isAgentAccessRevoked).toBe(false);
    expect(unboundResult.current.statusBannerKind).toBe("runtime_required");
    expect(unboundResult.current.canEditAgent).toBeNull();
    expect(unboundResult.current.canSend).toBe(false);
    expect(unboundResult.current.inputDisabled).toBe(true);

    let accepted = true;
    await act(async () => {
      accepted = await boundResult.current.handleSend("hello after failure");
    });
    expect(accepted).toBe(false);
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();
  });

  it("defers Stop pressed while a send is in flight and restores the draft to draftKeyOverride", async () => {
    const qc = makeQueryClient();
    let resolveSend!: (value: unknown) => void;
    mocks.sendChatMessage.mockReturnValue(
      new Promise((resolve) => {
        resolveSend = resolve;
      }),
    );
    mocks.cancelTaskById.mockResolvedValue({
      id: TASK_UUID,
      cancelled_chat_message: {
        chat_session_id: SESSION_ID,
        message_id: "msg-inflight",
        content: "stop before start",
        restore_to_input: true,
        attachments: [],
      },
    });

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      draftKeyOverride: "project-workbench:proj-1",
    });

    expect(result.current.canStopInFlightSend).toBe(false);

    let sendPromise!: Promise<boolean>;
    act(() => {
      sendPromise = result.current.handleSend("stop before start");
    });
    expect(result.current.canStopInFlightSend).toBe(true);

    // User clicks Stop before sendChatMessage returns a server task ID.
    act(() => {
      result.current.handleStop();
    });
    expect(result.current.canStopInFlightSend).toBe(false);

    let accepted = true;
    await act(async () => {
      resolveSend({
        message_id: "msg-inflight",
        task_id: TASK_UUID,
        created_at: "2026-12-21T00:00:00Z",
        supports_queue: false,
      });
      accepted = await sendPromise;
    });

    expect(accepted).toBe(false);
    expect(result.current.canStopInFlightSend).toBe(false);
    expect(mocks.cancelTaskById).toHaveBeenCalledWith(TASK_UUID, {
      workspace: { workspaceId: "ws-1" },
    });
    await waitFor(() =>
      expect(result.current.restoreDraftRequest).toEqual(
        expect.objectContaining({
          id: "msg-inflight",
          content: "stop before start",
          sessionId: "project-workbench:proj-1",
        }),
      ),
    );
  });

  it("scopes in-flight Stop to the originating session so switching sessions cannot mis-cancel it", async () => {
    const qc = makeQueryClient();
    const OTHER_SESSION = "sess-other-2";
    const OTHER_TASK_UUID = "22222222-2222-4222-8222-222222222222";
    qc.setQueryData(chatKeys.messagesPage(OTHER_SESSION), {
      pages: [{ messages: [], limit: 50, has_more: false }],
      pageParams: [null],
    });
    qc.setQueryData(chatKeys.wakeups(OTHER_SESSION), []);
    qc.setQueryData(chatKeys.pendingTask(OTHER_SESSION), {
      task_id: OTHER_TASK_UUID,
      status: "running",
      supports_queue: true,
      queued_tasks: [],
    });

    let resolveSend!: (value: unknown) => void;
    mocks.sendChatMessage.mockReturnValue(
      new Promise((resolve) => {
        resolveSend = resolve;
      }),
    );
    mocks.cancelTaskById.mockResolvedValue({ id: OTHER_TASK_UUID });

    const { result, rerender } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
    });

    let sendPromise!: Promise<boolean>;
    act(() => {
      sendPromise = result.current.handleSend("keep running in A");
    });
    expect(result.current.canStopInFlightSend).toBe(true);

    // Switch to another session while session A's send is still in flight.
    rerender({ sessionId: OTHER_SESSION, agent: ownedAgent });
    expect(result.current.canStopInFlightSend).toBe(false);

    // Clicking Stop on session B cancels ONLY session B's task, never session A's in-flight send.
    act(() => {
      result.current.handleStop();
    });
    await waitFor(() => expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1));
    expect(mocks.cancelTaskById).toHaveBeenCalledWith(OTHER_TASK_UUID, {
      workspace: { workspaceId: "ws-1" },
    });

    // Session A's send resolves cleanly and is NOT cancelled.
    let accepted = false;
    await act(async () => {
      resolveSend({
        message_id: "msg-a",
        task_id: TASK_UUID,
        created_at: "2026-12-21T00:00:00Z",
        supports_queue: true,
      });
      accepted = await sendPromise;
    });
    expect(accepted).toBe(true);
    expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1);
  });

  it("protects unsaved drafts during queue edit, locks the queue in flight, and scopes edit state per session", async () => {
    const qc = makeQueryClient();
    const queuedItem: ChatQueuedTask = {
      task_id: "task-q-1",
      status: "queued",
      created_at: "2026-12-21T00:00:01Z",
      message_id: "msg-q-1",
      content: "Queued follow-up",
    };
    const pending: ChatPendingTask = {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      can_supplement: true,
      queued_tasks: [queuedItem],
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);

    let hasDraft = true;
    const inputRef = {
      current: {
        hasDraft: () => hasDraft,
        focus: () => {},
        focusAndInsertText: () => {},
        uploadFiles: () => {},
        containsNode: () => false,
        quote: () => {},
      },
    };

    const { result, rerender } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      inputRef,
    });

    // 1. Live draft present -> warn and do not cancel the queued task.
    await act(async () => {
      await result.current.handleEditQueuedTask("task-q-1");
    });
    expect(mocks.toastInfo).toHaveBeenCalledWith("finish_draft");
    expect(mocks.cancelTaskById).not.toHaveBeenCalled();

    // 2. Empty composer -> lock queue while cancel is in flight, then expose confirmed restore.
    hasDraft = false;
    let resolveCancel!: (value: unknown) => void;
    mocks.cancelTaskById.mockReturnValue(
      new Promise((resolve) => {
        resolveCancel = resolve;
      }),
    );

    let editPromise!: Promise<void>;
    act(() => {
      editPromise = result.current.handleEditQueuedTask("task-q-1");
    });

    await waitFor(() => expect(result.current.isRestoringQueuedEdit).toBe(true));
    expect(result.current.displayQueuedTasks.map((item) => item.task_id)).toEqual(["task-q-1"]);

    // Switching to another session does not leak the lock or preview.
    rerender({ sessionId: "sess-other", agent: ownedAgent, inputRef });
    expect(result.current.isRestoringQueuedEdit).toBe(false);

    rerender({ sessionId: SESSION_ID, agent: ownedAgent, inputRef });
    await act(async () => {
      resolveCancel({
        id: "task-q-1",
        cancelled_chat_message: {
          chat_session_id: SESSION_ID,
          message_id: "msg-q-1",
          content: "Queued follow-up",
          restore_to_input: true,
          attachments: [],
        },
      });
      await editPromise;
    });

    expect(result.current.isRestoringQueuedEdit).toBe(false);
    await waitFor(() =>
      expect(result.current.restoreDraftRequest).toEqual(
        expect.objectContaining({
          id: "msg-q-1",
          content: "Queued follow-up",
          sessionId: SESSION_ID,
          serverRestoreId: "msg-q-1",
        }),
      ),
    );
    expect(result.current.restoreDeferredMessage).toBe("edit_waiting");
  });

  it("filters system turns from queue display and removes only filtered user tasks on clear", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      queued_tasks: [
        {
          task_id: "task-wakeup",
          status: "queued",
          created_at: "2026-12-21T00:00:01Z",
          wakeup_id: "wk-1",
        },
        {
          task_id: "task-user-1",
          status: "queued",
          created_at: "2026-12-21T00:00:02Z",
          message_id: "msg-u-1",
          message_kind: "message",
          content: "User follow-up",
        },
      ],
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);
    mocks.cancelTaskById.mockResolvedValue({ id: "task-user-1" });

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      filterQueuedTask: (task) =>
        Boolean(task.message_id && !task.wakeup_id && (!task.message_kind || task.message_kind === "message")),
    });

    expect(result.current.displayQueuedTasks.map((t) => t.task_id)).toEqual(["task-user-1"]);

    await act(async () => {
      await result.current.handleClearQueuedTasks();
    });

    expect(mocks.clearQueuedChatTasks).not.toHaveBeenCalled();
    expect(mocks.cancelTaskById).toHaveBeenCalledWith("task-user-1", {
      queuedAction: "remove",
      sessionId: SESSION_ID,
      workspace: { workspaceId: "ws-1" },
    });
  });

  it("forwards MUL-11727 send options, seeds queue_after_task_id, and tracks hasOrderedFollowUps", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      can_supplement: true,
      queued_tasks: [],
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);
    // Hold refetch pending so we assert the seeded cache before refetch lands.
    mocks.getPendingChatTask.mockReturnValue(new Promise(() => {}));
    mocks.sendChatMessage.mockResolvedValue({
      message_id: "msg-ordered",
      task_id: "task-ordered",
      created_at: "2026-12-21T00:00:05Z",
      supports_queue: true,
      queued: true,
      steered: false,
      queue_after_task_id: TASK_UUID,
    });

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
    });

    expect(result.current.hasOrderedFollowUps).toBe(false);

    await act(async () => {
      await result.current.handleSend("second msg", undefined, undefined, [], {
        preserveOrder: true,
      });
    });

    expect(mocks.sendChatMessage).toHaveBeenCalledWith(SESSION_ID, "second msg", undefined, {
      preserveOrder: true,
      workspace: { workspaceId: "ws-1" },
    });
    await waitFor(() => expect(result.current.hasOrderedFollowUps).toBe(true));
  });

  it("restores draft on active Stop into draftKeyOverride and guards cross-workspace sends", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      queued_tasks: [],
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);
    mocks.getPendingChatTask.mockReturnValue(new Promise(() => {}));
    mocks.cancelTaskById.mockResolvedValue({
      id: TASK_UUID,
      cancelled_chat_message: {
        chat_session_id: SESSION_ID,
        message_id: "msg-active",
        content: "recover me",
        restore_to_input: true,
        attachments: [],
      },
    });

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      draftKeyOverride: "project-workbench:proj-9",
    });

    act(() => {
      result.current.handleStop();
    });

    await waitFor(() =>
      expect(result.current.restoreDraftRequest).toEqual(
        expect.objectContaining({
          id: "msg-active",
          content: "recover me",
          sessionId: "project-workbench:proj-9",
        }),
      ),
    );

    mocks.currentWsId = "ws-other";
    let sent = true;
    await act(async () => {
      sent = await result.current.handleSend("wrong workspace");
    });
    expect(sent).toBe(false);
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();
  });

  it("edits a queued message in place even when the composer has an active draft", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      queued_tasks: [
        {
          task_id: "task-q-1",
          status: "queued",
          created_at: "2026-12-21T00:00:01Z",
          message_id: "msg-q-1",
          message_kind: "message",
          content: "Original queued text",
        },
      ],
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);
    mocks.getPendingChatTask.mockReturnValue(new Promise(() => {}));
    mocks.updateQueuedChatTask.mockResolvedValue({
      task_id: "task-q-1",
      status: "queued",
      created_at: "2026-12-21T00:00:01Z",
      message_id: "msg-q-1",
      message_kind: "message",
      content: "Edited queued text",
    });

    const inputRef = {
      current: {
        focus: vi.fn(),
        focusAndInsertText: vi.fn(),
        uploadFiles: vi.fn(),
        containsNode: () => false,
        quote: () => {},
        hasDraft: () => true,
      },
    };

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      inputRef,
    });

    let ok = false;
    await act(async () => {
      ok = await result.current.handleUpdateQueuedTask("task-q-1", "Edited queued text");
    });

    expect(ok).toBe(true);
    expect(mocks.updateQueuedChatTask).toHaveBeenCalledWith(
      SESSION_ID,
      "task-q-1",
      "Edited queued text",
    );
    expect(mocks.cancelTaskById).not.toHaveBeenCalled();
    expect(mocks.toastInfo).not.toHaveBeenCalled();
    expect(inputRef.current.focusAndInsertText).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(result.current.displayQueuedTasks[0]?.content).toBe("Edited queued text"),
    );
  });

  it("reorders visible filtered queued tasks around hidden wakeups", async () => {
    const qc = makeQueryClient();
    const wakeup: ChatQueuedTask = {
      task_id: "task-wakeup",
      status: "queued",
      created_at: "2026-12-21T00:00:02Z",
      wakeup_id: "wk-1",
    };
    const user1: ChatQueuedTask = {
      task_id: "task-u-1",
      status: "queued",
      created_at: "2026-12-21T00:00:01Z",
      message_id: "msg-u-1",
      message_kind: "message",
      content: "First",
    };
    const user2: ChatQueuedTask = {
      task_id: "task-u-2",
      status: "queued",
      created_at: "2026-12-21T00:00:03Z",
      message_id: "msg-u-2",
      message_kind: "message",
      content: "Second",
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), {
      task_id: TASK_UUID,
      status: "running",
      supports_queue: true,
      queued_tasks: [user1, wakeup, user2],
    } satisfies ChatPendingTask);
    mocks.getPendingChatTask.mockReturnValue(new Promise(() => {}));
    mocks.reorderQueuedChatTasks.mockResolvedValue({
      queued_tasks: [user2, wakeup, user1],
    });

    const { result } = renderConversation(qc, {
      sessionId: SESSION_ID,
      agent: ownedAgent,
      filterQueuedTask: (task) => Boolean(task.message_id && !task.wakeup_id),
    });

    expect(result.current.displayQueuedTasks.map((t) => t.task_id)).toEqual([
      "task-u-1",
      "task-u-2",
    ]);

    await act(async () => {
      await result.current.handleMoveQueuedTask("task-u-2", "up");
    });

    expect(mocks.reorderQueuedChatTasks).toHaveBeenCalledWith(SESSION_ID, [
      "task-u-2",
      "task-u-1",
    ]);
    await waitFor(() =>
      expect(result.current.displayQueuedTasks.map((t) => t.task_id)).toEqual([
        "task-u-2",
        "task-u-1",
      ]),
    );
  });
});
