import {
  QueryClient,
  QueryObserver,
  type InfiniteData,
} from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { chatKeys } from "../chat/queries";
import { useV1LayoutOverrideStore } from "../navigation/v1-layout-override";
import { inboxKeys } from "../inbox/queries";
import { issueKeys } from "../issues/queries";
import { notificationPreferenceKeys } from "../notification-preferences/queries";
import { workspaceKeys } from "../workspace/queries";
import type {
  ChatDonePayload,
  ChatMessage,
  ChatMessageEventPayload,
  ChatPendingTask,
  ChatMessagesPage,
  ChatSession,
  InboxItem,
  Workspace,
} from "../types";
import {
  applyChatCancelFinalizedToCache,
  applyChatDoneToCache,
  applyChatMessageToCache,
  applyChatQuickActionsToCache,
  applyChatSessionUpdatedToCache,
  applyChatSessionsBatchReadToCache,
  applyChatSessionsBatchUpdatedToCache,
  applyWorkspaceUpdatedToCache,
  handleInboxNew,
  invalidateChatMessageQueries,
  refetchPendingChatAggregate,
  resolveInboxSourceSlug,
} from "./use-realtime-sync";

const sessionId = "session-1";
const taskId = "task-1";
const messagesKey = chatKeys.messages(sessionId);
const pendingKey = chatKeys.pendingTask(sessionId);

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  });
}

function userMessage(): ChatMessage {
  return {
    id: "msg-user",
    chat_session_id: sessionId,
    role: "user",
    content: "hello",
    task_id: null,
    created_at: "2026-05-13T05:00:00Z",
  };
}

function donePayload(overrides: Partial<ChatDonePayload> = {}): ChatDonePayload {
  return {
    chat_session_id: sessionId,
    task_id: taskId,
    message_id: "msg-assistant",
    content: "done",
    elapsed_ms: 1234,
    created_at: "2026-05-13T05:00:02Z",
    ...overrides,
  };
}

describe("applyChatDoneToCache", () => {
  it("writes the assistant message before clearing pending task", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
    });

    const setQueryData = vi.spyOn(qc, "setQueryData");

    applyChatDoneToCache(qc, donePayload());

    expect(setQueryData.mock.calls[0]?.[0]).toEqual(messagesKey);
    expect(setQueryData.mock.calls[2]?.[0]).toEqual(pendingKey);
    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({});
    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([
      userMessage(),
      {
        id: "msg-assistant",
        chat_session_id: sessionId,
        role: "assistant",
        content: "done",
        task_id: taskId,
        created_at: "2026-05-13T05:00:02Z",
        elapsed_ms: 1234,
        // Additive kind carried on the inline-inserted assistant message so a
        // no_response turn renders without a refetch (MUL-4351); defaults to
        // "message" when the server omits it.
        message_kind: "message",
      },
    ]);
  });

  it("carries message_kind=no_response on the inline assistant message", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);

    applyChatDoneToCache(
      qc,
      donePayload({ content: "", message_kind: "no_response" }),
    );

    const msgs = qc.getQueryData<ChatMessage[]>(messagesKey);
    expect(msgs?.[1]?.message_kind).toBe("no_response");
  });

  it("carries quick actions on the inline assistant message", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    const quickActions = [
      { label: "Draft it", prompt: "Draft the full brief", primary: true },
    ];

    applyChatDoneToCache(qc, donePayload({ quick_actions: quickActions }));

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)?.[1]?.quick_actions).toEqual(
      quickActions,
    );
  });

  // A replay merges instead of appending (MUL-5711): the cached row keeps every
  // field it already has, and only fields it is MISSING are filled from the
  // payload — here `message_kind`, which this hand-built row predates. That
  // fill direction is what lets a send response and its chat:message echo
  // converge in either arrival order without the echo dropping the response's
  // attachments.
  it("does not duplicate a replayed chat done event", () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
      elapsed_ms: 1234,
    };
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage(), assistant]);
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
    });

    applyChatDoneToCache(qc, donePayload());
    applyChatDoneToCache(qc, donePayload());

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([
      userMessage(),
      { ...assistant, message_kind: "message" },
    ]);
    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({});
  });

  // The cached row wins on every field it defines, so a later, thinner write
  // for the same id cannot downgrade it.
  it("does not let a replay overwrite fields the cached row already has", () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
      elapsed_ms: 1234,
      message_kind: "message",
      attachments: [],
    };
    qc.setQueryData<ChatMessage[]>(messagesKey, [assistant]);

    applyChatDoneToCache(qc, donePayload({ content: "", elapsed_ms: 9999 }));

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)?.[0]).toBe(assistant);
  });

  it("falls back to invalidation-only when older servers omit message fields", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
    });

    applyChatDoneToCache(
      qc,
      donePayload({ message_id: undefined, content: undefined }),
    );

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([
      userMessage(),
    ]);
    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({});
  });
});

describe("applyChatSessionUpdatedToCache", () => {
  const WS_ID = "ws-1";

  function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
    return {
      id: "s1",
      workspace_id: WS_ID,
      agent_id: "agent-1",
      creator_id: "user-1",
      title: "Session 1",
      status: "active",
      has_unread: true,
      unread_count: 2,
      created_at: "2026-07-10T00:00:00Z",
      updated_at: "2026-07-10T00:00:00Z",
      ...overrides,
    };
  }

  it("applies an explicit null project_id from another tab", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ project_id: "project-1" }),
    ]);

    applyChatSessionUpdatedToCache(qc, WS_ID, {
      chat_session_id: "s1",
      project_id: null,
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.project_id).toBeNull();
  });

  // MUL-4360 cross-tab: chatSessionsOptions is staleTime: Infinity, so a stale
  // cache in another tab never self-heals. When an archive event lands there,
  // the row's unread must be forced to 0 to match the archive mutation and the
  // backend, or the sidebar/header keep counting an archived session no one can
  // open — the same stuck badge, one surface over.
  it("zeroes unread when a session_updated event archives a cached unread row", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [makeSession()]);

    applyChatSessionUpdatedToCache(qc, WS_ID, {
      chat_session_id: "s1",
      status: "archived",
      updated_at: "2026-07-10T01:00:00Z",
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.updated_at).toBe("2026-07-10T01:00:00Z");
    expect(row.status).toBe("archived");
    expect(row.unread_count).toBe(0);
    expect(row.has_unread).toBe(false);
  });

  // Unarchive must NOT fabricate unread — the true state comes back from the
  // server refetch (last_read_at is untouched). An `active` status event leaves
  // the row's unread fields exactly as cached, so a previously-zeroed archived
  // row stays at 0 rather than being resurrected out of thin air.
  it("does not resurrect unread when a session_updated event reactivates a row", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ status: "archived", has_unread: false, unread_count: 0 }),
    ]);

    applyChatSessionUpdatedToCache(qc, WS_ID, {
      chat_session_id: "s1",
      status: "active",
      updated_at: "2026-07-10T02:00:00Z",
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.status).toBe("active");
    expect(row.unread_count).toBe(0);
    expect(row.has_unread).toBe(false);
  });

  it("keeps the session timestamp when the first title arrives with an empty timestamp", () => {
    const qc = createQueryClient();
    const session = makeSession();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [session]);

    applyChatSessionUpdatedToCache(qc, WS_ID, {
      chat_session_id: session.id,
      title: "hello",
      updated_at: "",
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.title).toBe("hello");
    expect(row.updated_at).toBe(session.updated_at);
  });

  // A plain rename carries neither status nor pinned; it must not touch unread
  // (a live active session keeps its real unread count) or re-sort.
  it("leaves unread untouched on a rename-only event", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [makeSession()]);

    applyChatSessionUpdatedToCache(qc, WS_ID, {
      chat_session_id: "s1",
      title: "Renamed",
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.title).toBe("Renamed");
    expect(row.status).toBe("active");
    expect(row.unread_count).toBe(2);
    expect(row.has_unread).toBe(true);
  });
});

describe("applyChatSessionsBatchReadToCache & applyChatSessionsBatchUpdatedToCache", () => {
  const WS_ID = "ws-1";

  function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
    return {
      id: "s1",
      workspace_id: WS_ID,
      agent_id: "a1",
      creator_id: "u1",
      title: "Session",
      status: "active",
      has_unread: true,
      unread_count: 2,
      created_at: "2026-07-10T00:00:00Z",
      updated_at: "2026-07-10T00:00:00Z",
      ...overrides,
    };
  }

  it("zeroes unread only for matching batch-read session IDs", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", unread_count: 3 }),
      makeSession({ id: "s2", unread_count: 4 }),
      makeSession({ id: "s3", unread_count: 1 }),
    ]);

    applyChatSessionsBatchReadToCache(qc, WS_ID, {
      chat_session_ids: ["s1", "s3"],
    });

    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    expect(rows.map((s) => [s.id, s.unread_count, s.has_unread])).toEqual([
      ["s1", 0, false],
      ["s2", 4, true],
      ["s3", 0, false],
    ]);
  });

  it("archives batch sessions with unread zeroed and restores active status on batch unarchive", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", status: "active", unread_count: 2 }),
      makeSession({ id: "s2", status: "active", unread_count: 1 }),
    ]);

    applyChatSessionsBatchUpdatedToCache(qc, WS_ID, {
      chat_session_ids: ["s1"],
      status: "archived",
      updated_at: "2026-07-10T01:00:00Z",
    });

    let byId = new Map(
      qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!.map((s) => [s.id, s]),
    );
    expect(byId.get("s1")).toMatchObject({
      status: "archived",
      unread_count: 0,
      has_unread: false,
      archived_unread_count: 2,
      updated_at: "2026-07-10T01:00:00Z",
    });
    expect(byId.get("s2")?.status).toBe("active");

    applyChatSessionsBatchUpdatedToCache(qc, WS_ID, {
      chat_session_ids: ["s1"],
      status: "active",
      updated_at: "2026-07-10T02:00:00Z",
    });

    byId = new Map(
      qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!.map((s) => [s.id, s]),
    );
    expect(byId.get("s1")).toMatchObject({
      status: "active",
      unread_count: 0,
      has_unread: false,
      archived_unread_count: 0,
      updated_at: "2026-07-10T02:00:00Z",
    });
  });
});

describe("invalidateChatMessageQueries", () => {
  it("invalidates both legacy and paged chat message caches", () => {
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    invalidateChatMessageQueries(qc, sessionId);

    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatKeys.messages(sessionId) });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatKeys.messagesPage(sessionId) });
  });
});

describe("applyChatCancelFinalizedToCache", () => {
  function cancelledUserMessage(): ChatMessage {
    return {
      id: "msg-cancelled-user",
      chat_session_id: sessionId,
      role: "user",
      content: "run the thing",
      task_id: taskId,
      created_at: "2026-05-13T05:00:00Z",
    };
  }

  const draftRestoresKey = chatKeys.draftRestores(sessionId);

  it("inserts the late Stopped. assistant row on a stopped outcome", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [cancelledUserMessage()]);

    applyChatCancelFinalizedToCache(qc, {
      outcome: "stopped",
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-stopped",
      content: "Stopped.",
      created_at: "2026-05-13T05:00:05Z",
      elapsed_ms: 5000,
    });

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([
      cancelledUserMessage(),
      {
        id: "msg-stopped",
        chat_session_id: sessionId,
        role: "assistant",
        content: "Stopped.",
        task_id: taskId,
        created_at: "2026-05-13T05:00:05Z",
        elapsed_ms: 5000,
        message_kind: "message",
      },
    ]);
  });

  it("removes the user message and clears the pending task on a restored outcome", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [cancelledUserMessage()]);
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
    });

    applyChatCancelFinalizedToCache(qc, {
      outcome: "restored",
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-cancelled-user",
    });

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([]);
    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({});
  });

  it("promotes the next queued task when the restored task was the head", () => {
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
      queued_tasks: [
        {
          task_id: "task-next",
          status: "queued",
          created_at: "2026-05-13T05:00:01Z",
          content: "next",
        },
        {
          task_id: "task-later",
          status: "queued",
          created_at: "2026-05-13T05:00:02Z",
          content: "later",
        },
      ],
    });

    applyChatCancelFinalizedToCache(qc, {
      outcome: "restored",
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-cancelled-user",
    });

    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({
      task_id: "task-next",
      status: "queued",
      created_at: "2026-05-13T05:00:01Z",
      content: "next",
      queued_tasks: [
        {
          task_id: "task-later",
          status: "queued",
          created_at: "2026-05-13T05:00:02Z",
          content: "later",
        },
      ],
    });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: pendingKey });
  });

  it("keeps a promoted successor when the restored event arrives late", () => {
    const qc = createQueryClient();
    const successor: ChatPendingTask = {
      task_id: "task-next",
      status: "running",
      created_at: "2026-05-13T05:00:01Z",
      queued_tasks: [
        {
          task_id: "task-later",
          status: "queued",
          created_at: "2026-05-13T05:00:02Z",
          content: "later",
        },
      ],
    };
    qc.setQueryData<ChatPendingTask>(pendingKey, successor);

    applyChatCancelFinalizedToCache(qc, {
      outcome: "restored",
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-cancelled-user",
    });

    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual(successor);
  });

  it("invalidates the draft-restores query for the initiator", () => {
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyChatCancelFinalizedToCache(
      qc,
      {
        outcome: "restored",
        chat_session_id: sessionId,
        task_id: taskId,
        message_id: "msg-cancelled-user",
        initiator_user_id: "user-initiator",
      },
      "user-initiator",
    );

    expect(invalidate).toHaveBeenCalledWith({ queryKey: draftRestoresKey });
  });

  it("does not fetch the restore for a non-initiator recipient of the broadcast", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [cancelledUserMessage()]);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyChatCancelFinalizedToCache(
      qc,
      {
        outcome: "restored",
        chat_session_id: sessionId,
        task_id: taskId,
        message_id: "msg-cancelled-user",
        initiator_user_id: "user-initiator",
      },
      "user-someone-else",
    );

    // The bubble is still dropped for cache consistency, but the restore
    // fetch (and thus the private prompt) stays with the initiator.
    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([]);
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: draftRestoresKey });
  });

  it("fails closed when the event omits initiator_user_id", () => {
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyChatCancelFinalizedToCache(
      qc,
      {
        outcome: "restored",
        chat_session_id: sessionId,
        task_id: taskId,
        message_id: "msg-cancelled-user",
      },
      "user-initiator",
    );

    // Nothing is lost by skipping the eager fetch: the durable restore is
    // still picked up on the next composer mount / reconnect refetch.
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: draftRestoresKey });
  });

  it("still settles the caches when a restored outcome carries no message id", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [cancelledUserMessage()]);
    qc.setQueryData<ChatPendingTask>(pendingKey, {
      task_id: taskId,
      status: "running",
    });

    applyChatCancelFinalizedToCache(qc, {
      outcome: "restored",
      chat_session_id: sessionId,
      task_id: taskId,
    });

    // No id to surgically remove — the list is left to the invalidation
    // refetch — but the pending indicator still clears.
    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toEqual([cancelledUserMessage()]);
    expect(qc.getQueryData<ChatPendingTask>(pendingKey)).toEqual({});
  });
});

describe("refetchPendingChatAggregate (cross-session pending leak guard)", () => {
  const wsId = "ws-1";

  it("invalidates the aggregate instead of optimistically writing it, so another member's workspace-broadcast task:* event can't flip this user's has_pending", () => {
    // Regression for the PR #5018 security review: task:* events are a
    // workspace fanout with no creator/visibility, so member B's task must not
    // be able to set member A's FAB to has_pending=true client-side. A's
    // aggregate currently (correctly) says "nothing pending".
    const qc = createQueryClient();
    qc.setQueryData(chatKeys.pendingTasksHasAny(wsId), { has_pending: false });
    qc.setQueryData(chatKeys.pendingTasks(wsId), { tasks: [] });
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const setData = vi.spyOn(qc, "setQueryData");

    refetchPendingChatAggregate(qc, wsId);

    // MUST NOT optimistically flip the boolean or inject a task from the
    // untrusted event — the cached values are left untouched.
    expect(qc.getQueryData(chatKeys.pendingTasksHasAny(wsId))).toEqual({
      has_pending: false,
    });
    expect(qc.getQueryData(chatKeys.pendingTasks(wsId))).toEqual({ tasks: [] });
    expect(setData).not.toHaveBeenCalled();

    // Instead it marks the aggregate stale for an authoritative, server-side
    // permission-filtered refetch. The has-any key is nested under
    // pendingTasks, so this one invalidation refreshes both caches.
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTasks(wsId),
    });
  });

  it("no-ops without a workspace id (no accidental cross-workspace invalidation)", () => {
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    refetchPendingChatAggregate(qc, undefined);

    expect(invalidate).not.toHaveBeenCalled();
  });
});

describe("applyWorkspaceUpdatedToCache", () => {
  const wsId = "ws-1";

  function workspace(overrides: Partial<Workspace> = {}): Workspace {
    return {
      id: wsId,
      name: "Test",
      slug: "test",
      description: null,
      context: null,
      settings: {},
      repos: [],
      issue_prefix: "TES",
      avatar_url: null,
      created_at: "2026-05-18T00:00:00Z",
      updated_at: "2026-05-18T00:00:00Z",
      ...overrides,
    };
  }

  it("invalidates issue cache when issue_prefix changes", () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ issue_prefix: "TES" }),
    ]);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyWorkspaceUpdatedToCache(qc, {
      workspace: workspace({ issue_prefix: "NEW" }),
    });

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: issueKeys.all(wsId),
    });
    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: workspaceKeys.list(),
    });
    expect(
      qc.getQueryData<Workspace[]>(workspaceKeys.list())?.[0]?.issue_prefix,
    ).toBe("NEW");
  });

  it("does not invalidate issue cache when only non-prefix fields change", () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ issue_prefix: "TES", name: "Old name" }),
    ]);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyWorkspaceUpdatedToCache(qc, {
      workspace: workspace({ issue_prefix: "TES", name: "New name" }),
    });

    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: issueKeys.all(wsId),
    });
    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: workspaceKeys.list(),
    });
    expect(qc.getQueryData<Workspace[]>(workspaceKeys.list())?.[0]?.name).toBe(
      "New name",
    );
  });

  it("invalidates issue cache when the workspace isn't in the cached list yet", () => {
    // Conservative: a workspace appearing for the first time may correspond
    // to issue queries that were primed without ever seeing the (possibly
    // changing) prefix. Erring on the side of refresh keeps identifiers
    // accurate at minimal cost.
    const qc = createQueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyWorkspaceUpdatedToCache(qc, {
      workspace: workspace({ issue_prefix: "NEW" }),
    });

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: issueKeys.all(wsId),
    });
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: workspaceKeys.list(),
    });
  });
});


describe("applyChatDoneToCache paged messages", () => {
  it("patches page zero and skips older pages without duplicating replayed events", () => {
    const qc = createQueryClient();
    const older = userMessage();
    const latest: ChatMessage = {
      id: "msg-latest",
      chat_session_id: sessionId,
      role: "user",
      content: "latest",
      task_id: null,
      created_at: "2026-05-13T05:00:01Z",
    };
    qc.setQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId), {
      pages: [
        { messages: [latest], limit: 1, has_more: true, next_cursor: { created_at: latest.created_at, id: latest.id } },
        { messages: [older], limit: 1, has_more: false, next_cursor: null },
      ],
      pageParams: [null, { created_at: latest.created_at, id: latest.id }],
    });

    applyChatDoneToCache(qc, donePayload());
    applyChatDoneToCache(qc, donePayload());

    const paged = qc.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId));

    expect(paged?.pages[0]?.messages.map((m) => m.id)).toEqual(["msg-latest", "msg-assistant"]);
    expect(paged?.pages[1]?.messages.map((m) => m.id)).toEqual(["msg-user"]);
  });
});
describe("resolveInboxSourceSlug", () => {
  function workspace(overrides: Partial<Workspace> = {}): Workspace {
    return {
      id: "ws-a",
      name: "Workspace A",
      slug: "workspace-a",
      description: null,
      context: null,
      settings: {},
      repos: [],
      issue_prefix: "WSA",
      avatar_url: null,
      created_at: "2026-05-18T00:00:00Z",
      updated_at: "2026-05-18T00:00:00Z",
      ...overrides,
    };
  }

  it("resolves the inbox item's source workspace, not another cached one", async () => {
    // Regression for #3766: an `inbox:new` from workspace A arriving while
    // workspace B is active must resolve A's slug for notification routing.
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b", name: "Workspace B" }),
      workspace(),
    ]);

    await expect(resolveInboxSourceSlug(qc, "ws-a")).resolves.toBe("workspace-a");
  });

  it("returns null instead of falling back when the workspace is unknown", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b" }),
    ]);

    await expect(resolveInboxSourceSlug(qc, "ws-a")).resolves.toBeNull();
  });

  it("returns null for an empty workspace id without touching the cache", async () => {
    const qc = createQueryClient();
    const ensure = vi.spyOn(qc, "ensureQueryData");

    await expect(resolveInboxSourceSlug(qc, "")).resolves.toBeNull();
    expect(ensure).not.toHaveBeenCalled();
  });

  it("returns null when the workspace list cannot be fetched", async () => {
    const qc = createQueryClient();
    vi.spyOn(qc, "ensureQueryData").mockRejectedValueOnce(new Error("network down"));

    await expect(resolveInboxSourceSlug(qc, "ws-a")).resolves.toBeNull();
  });
});

describe("handleInboxNew", () => {
  function workspace(overrides: Partial<Workspace> = {}): Workspace {
    return {
      id: "ws-a",
      name: "Workspace A",
      slug: "workspace-a",
      description: null,
      context: null,
      settings: {},
      repos: [],
      issue_prefix: "WSA",
      avatar_url: null,
      created_at: "2026-05-18T00:00:00Z",
      updated_at: "2026-05-18T00:00:00Z",
      ...overrides,
    };
  }

  function inboxItem(overrides: Partial<InboxItem> = {}): InboxItem {
    return {
      id: "item-1",
      workspace_id: "ws-a",
      recipient_type: "member",
      recipient_id: "member-1",
      actor_type: "member",
      actor_id: "member-2",
      type: "mentioned",
      severity: "info",
      issue_id: "issue-1",
      title: "Mentioned you",
      body: "in a comment",
      issue_status: null,
      read: false,
      archived: false,
      created_at: "2026-05-18T00:00:00Z",
      details: null,
      ...overrides,
    };
  }

  function stubDesktopAPI() {
    const showNotification = vi.fn();
    (globalThis as Record<string, unknown>).desktopAPI = { showNotification };
    return showNotification;
  }

  afterEach(() => {
    delete (globalThis as Record<string, unknown>).desktopAPI;
  });

  it("still shows the banner when the slug can't be resolved, with an empty slug so the click is a no-op", async () => {
    const qc = createQueryClient();
    // Workspace list is cached but doesn't contain the item's workspace.
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b" }),
    ]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "all" },
    });
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    expect(showNotification).toHaveBeenCalledWith({
      slug: "",
      itemId: "item-1",
      issueKey: "issue-1",
      title: "Mentioned you",
      body: "in a comment",
    });
  });

  it("invalidates the ITEM's workspace inbox cache and resolves its slug, not the active workspace's", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b" }),
      workspace(),
    ]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "all" },
    });
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    // The workspace prefix, which covers both the main list and the archived
    // one: a new notification on an archived issue revives it into the main
    // inbox, so the archived list has to drop it in the same pass (MUL-3736).
    expect(invalidate).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: inboxKeys.all("ws-a") }),
    );
    expect(showNotification).toHaveBeenCalledWith(
      expect.objectContaining({ slug: "workspace-a" }),
    );
  });

  it("honors the SOURCE workspace's mute preference", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "muted" },
    });
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    expect(showNotification).not.toHaveBeenCalled();
  });

  it("skips the banner for a move to in_progress but still refreshes the inbox", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "all" },
    });
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const showNotification = stubDesktopAPI();

    await handleInboxNew(
      qc,
      inboxItem({ type: "status_changed", details: { from: "todo", to: "in_progress" } }),
    );
    expect(showNotification).not.toHaveBeenCalled();
    await vi.waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith(
        expect.objectContaining({ queryKey: inboxKeys.all("ws-a") }),
      ),
    );

    await handleInboxNew(
      qc,
      inboxItem({ type: "status_changed", details: { from: "in_progress", to: "in_review" } }),
    );
    expect(showNotification).toHaveBeenCalledTimes(1);
  });

  it("skips the banner for a report whose request still waits, but only where the Inbox lists waits", async () => {
    const waiting = inboxItem({ type: "new_comment", details: { squad_result: "true", request_waiting: "true" } });
    const shown = async (flags: Record<string, boolean>, item: InboxItem) => {
      const qc = createQueryClient();
      qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace({ feature_flags: flags })]);
      qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
        preferences: { system_notifications: "all" },
      });
      const showNotification = stubDesktopAPI();
      await handleInboxNew(qc, item);
      return showNotification.mock.calls.length;
    };

    expect(await shown({ multica_v1: true }, waiting)).toBe(0);
    expect(await shown({ multica_v1: true }, inboxItem({ type: "new_comment", details: { squad_result: "true" } }))).toBe(1);
    expect(await shown({ multica_v1: false }, waiting)).toBe(1);
    // The new Projects keep the classic Inbox (no Waiting tab), so banners still show.
    expect(await shown({ new_project: true, multica_v1: false }, waiting)).toBe(1);
    // Someone who went back to the classic layout has no Waiting tab either.
    useV1LayoutOverrideStore.getState().setPreferClassic("member-1", true);
    expect(await shown({ multica_v1: true }, waiting)).toBe(1);
    useV1LayoutOverrideStore.getState().setPreferClassic("member-1", false);
  });

  // The tests below exercise the COLD-cache mute path (source preference not
  // yet cached), where the request — not just the query key — must be scoped
  // to the source workspace (#3766 follow-up). They install a fake API so the
  // outgoing call's workspace argument is observable.
  afterEach(() => {
    setApiInstance(undefined as unknown as ApiClient);
  });

  it("fetches the SOURCE workspace's preference using its slug when the cache is cold", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b", name: "Workspace B" }),
      workspace(),
    ]);
    // No cached preference for ws-a → the handler must fetch, and the fetch
    // must target the source workspace's slug, not the active workspace's.
    const getNotificationPreferences = vi
      .fn()
      .mockResolvedValue({ preferences: { system_notifications: "all" } });
    setApiInstance({ getNotificationPreferences } as unknown as ApiClient);
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    expect(getNotificationPreferences).toHaveBeenCalledWith("workspace-a");
    expect(showNotification).toHaveBeenCalledWith(
      expect.objectContaining({ slug: "workspace-a" }),
    );
  });

  it("suppresses the banner when the SOURCE workspace is muted on a cold cache", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    const getNotificationPreferences = vi
      .fn()
      .mockResolvedValue({ preferences: { system_notifications: "muted" } });
    setApiInstance({ getNotificationPreferences } as unknown as ApiClient);
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    expect(getNotificationPreferences).toHaveBeenCalledWith("workspace-a");
    expect(showNotification).not.toHaveBeenCalled();
  });

  it("never fetches the active workspace's preference when the source slug can't be resolved", async () => {
    const qc = createQueryClient();
    // Item's workspace is absent from the cached list → slug unresolvable.
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ id: "ws-b", slug: "workspace-b" }),
    ]);
    const getNotificationPreferences = vi
      .fn()
      .mockResolvedValue({ preferences: { system_notifications: "muted" } });
    setApiInstance({ getNotificationPreferences } as unknown as ApiClient);
    const showNotification = stubDesktopAPI();

    await handleInboxNew(qc, inboxItem());

    // Must NOT fall back to the active workspace's preference — that both
    // mis-mutes and pollutes the source workspace's cache key (#3766).
    expect(getNotificationPreferences).not.toHaveBeenCalled();
    expect(showNotification).toHaveBeenCalledWith(
      expect.objectContaining({ slug: "" }),
    );
  });

  // --- Web path: no desktopAPI → the browser Notification API ---
  // Same focus/mute gating as desktop, but the desktop bridge is absent and a
  // granted browser Notification stub is installed on `window`.
  let webBanners: { title: string; options?: NotificationOptions }[] = [];
  class FakeNotification {
    static permission: NotificationPermission = "granted";
    onclick: (() => void) | null = null;
    close = vi.fn();
    constructor(
      public title: string,
      public options?: NotificationOptions,
    ) {
      webBanners.push({ title, options });
    }
  }
  function installBrowserNotification(
    permission: NotificationPermission = "granted",
  ) {
    webBanners = [];
    FakeNotification.permission = permission;
    (globalThis as Record<string, unknown>).window = {
      Notification: FakeNotification,
      focus: vi.fn(),
    };
  }

  afterEach(() => {
    delete (globalThis as Record<string, unknown>).window;
  });

  it("shows a browser banner on web (no desktopAPI) when granted and not muted", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "all" },
    });
    installBrowserNotification("granted");

    await handleInboxNew(qc, inboxItem());

    expect(webBanners).toHaveLength(1);
    expect(webBanners[0]?.title).toBe("Mentioned you");
  });

  it("shows no browser banner when the SOURCE workspace is muted", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "muted" },
    });
    installBrowserNotification("granted");

    await handleInboxNew(qc, inboxItem());

    expect(webBanners).toHaveLength(0);
  });

  it("shows no browser banner when permission is not granted", async () => {
    const qc = createQueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace()]);
    qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
      preferences: { system_notifications: "all" },
    });
    installBrowserNotification("default");

    await handleInboxNew(qc, inboxItem());

    expect(webBanners).toHaveLength(0);
  });
});

describe("chat quick-actions supplement flow", () => {
  const pendingMarkerKey = chatKeys.quickActionsPending(sessionId);

  it("chat:done raises the pending marker when the daemon declared a supplement", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    applyChatDoneToCache(qc, donePayload({ quick_actions_pending: true }));
    expect(qc.getQueryData(pendingMarkerKey)).toEqual({
      message_id: "msg-assistant",
      task_id: taskId,
      // Absolute give-up deadline stamped at raise time (MUL-5149); its exact
      // value tracks the wall clock, so assert presence, not a fixed number.
      expires_at: expect.any(Number),
    });
  });

  it("chat:done clears the marker when no supplement was declared (older daemons)", () => {
    const qc = createQueryClient();
    qc.setQueryData(pendingMarkerKey, { message_id: "stale", task_id: "old" });
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    applyChatDoneToCache(qc, donePayload());
    expect(qc.getQueryData(pendingMarkerKey)).toBeNull();
  });

  it("chat:quick_actions patches the message in both caches and resolves the marker", async () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
    };
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage(), assistant]);
    qc.setQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId), {
      pages: [{ messages: [assistant], limit: 50, has_more: false, next_cursor: null }],
      pageParams: [null],
    });
    qc.setQueryData(pendingMarkerKey, { message_id: "msg-assistant", task_id: taskId });

    const actions = [{ label: "Next", prompt: "Do the next thing", primary: true }];
    await applyChatQuickActionsToCache(qc, {
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-assistant",
      quick_actions: actions,
    });

    const messages = qc.getQueryData<ChatMessage[]>(messagesKey);
    expect(messages?.at(-1)?.quick_actions).toEqual(actions);
    const pages = qc.getQueryData<InfiniteData<ChatMessagesPage>>(
      chatKeys.messagesPage(sessionId),
    );
    expect(pages?.pages[0]?.messages[0]?.quick_actions).toEqual(actions);
    expect(qc.getQueryData(pendingMarkerKey)).toBeNull();
  });

  it("an empty supplement resolves the marker without touching messages", async () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
      quick_actions: [{ label: "Keep", prompt: "Keep me" }],
    };
    qc.setQueryData<ChatMessage[]>(messagesKey, [assistant]);
    qc.setQueryData(pendingMarkerKey, { message_id: "msg-assistant", task_id: taskId });

    await applyChatQuickActionsToCache(qc, {
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-assistant",
      quick_actions: [],
    });

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)?.[0]?.quick_actions).toEqual([
      { label: "Keep", prompt: "Keep me" },
    ]);
    expect(qc.getQueryData(pendingMarkerKey)).toBeNull();
  });

  // Regression (MUL-5149): the chat:done invalidate can leave a messages refetch
  // in flight that read the row before the actions were persisted. If that
  // refetch resolves AFTER the chat:quick_actions patch, it must not overwrite
  // the freshly-patched actions — the supplement cancels the in-flight refetch
  // first. staleTime: Infinity means an overwrite would be permanent.
  it("a stale chat:done refetch resolving after the supplement cannot overwrite it", async () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
    };
    const actions = [{ label: "Next", prompt: "Do the next thing", primary: true }];
    // Settled post-chat:done state: assistant present, no actions yet.
    const staleRows = [userMessage(), assistant];
    qc.setQueryData<ChatMessage[]>(messagesKey, staleRows);

    // Server truth, which the broadcast lags: the actions are persisted BEFORE
    // chat:quick_actions is published (SupplementChatQuickActions), so a request
    // issued after the event reads them back while the in-flight one predates
    // them.
    let serverRows = staleRows;

    // An active observer (a mounted chat screen) whose refetch we hold open, so
    // it is genuinely in flight when the supplement lands.
    let releaseRefetch: ((rows: ChatMessage[]) => void) | undefined;
    const observer = new QueryObserver<ChatMessage[]>(qc, {
      queryKey: messagesKey,
      queryFn: () =>
        releaseRefetch
          ? Promise.resolve(serverRows)
          : new Promise<ChatMessage[]>((resolve) => {
              releaseRefetch = resolve;
            }),
      staleTime: Infinity,
      gcTime: Infinity,
      retry: false,
    });
    const unsub = observer.subscribe(() => {});

    // chat:done's invalidate kicks off the refetch (not awaited — it is held).
    void qc.invalidateQueries({ queryKey: messagesKey });
    await vi.waitFor(() => {
      expect(qc.getQueryState(messagesKey)?.fetchStatus).toBe("fetching");
      expect(typeof releaseRefetch).toBe("function");
    });

    serverRows = [userMessage(), { ...assistant, quick_actions: actions }];
    await applyChatQuickActionsToCache(qc, {
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-assistant",
      quick_actions: actions,
    });

    // The now-cancelled refetch finally resolves with the actions-less rows.
    releaseRefetch?.(staleRows);
    await vi.waitFor(() => {
      expect(qc.getQueryState(messagesKey)?.fetchStatus).toBe("idle");
    });

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)?.at(-1)?.quick_actions).toEqual(
      actions,
    );
    unsub();
  });

  // Regression (MUL-5711): cancelQueries defaults to revert:true, so the cancel
  // above ALSO rolls the cache back to the pre-fetch snapshot. Rows that only
  // the cancelled response carried — a peer's user message, anything that landed
  // while this surface was unmounted — must come back, which is what the
  // re-invalidate after the patch is for. Without it the hole is permanent: both
  // caches are staleTime: Infinity and nothing else re-fetches.
  it("re-syncs after the cancel so rows only the cancelled refetch carried are not lost", async () => {
    const qc = createQueryClient();
    const assistant: ChatMessage = {
      id: "msg-assistant",
      chat_session_id: sessionId,
      role: "assistant",
      content: "done",
      task_id: taskId,
      created_at: "2026-05-13T05:00:02Z",
    };
    // This client never wrote the peer's prompt locally — only the in-flight
    // refetch carries it.
    const peerPrompt: ChatMessage = {
      id: "msg-peer",
      chat_session_id: sessionId,
      role: "user",
      content: "sent from another window",
      task_id: taskId,
      created_at: "2026-05-13T05:00:01Z",
    };
    const actions = [{ label: "Next", prompt: "Do the next thing", primary: true }];
    qc.setQueryData<ChatMessage[]>(messagesKey, [assistant]);

    let serverRows: ChatMessage[] = [peerPrompt, assistant];
    let releaseRefetch: ((rows: ChatMessage[]) => void) | undefined;
    const observer = new QueryObserver<ChatMessage[]>(qc, {
      queryKey: messagesKey,
      queryFn: () =>
        releaseRefetch
          ? Promise.resolve(serverRows)
          : new Promise<ChatMessage[]>((resolve) => {
              releaseRefetch = resolve;
            }),
      staleTime: Infinity,
      gcTime: Infinity,
      retry: false,
    });
    const unsub = observer.subscribe(() => {});

    void qc.invalidateQueries({ queryKey: messagesKey });
    await vi.waitFor(() => {
      expect(qc.getQueryState(messagesKey)?.fetchStatus).toBe("fetching");
      expect(typeof releaseRefetch).toBe("function");
    });

    serverRows = [peerPrompt, { ...assistant, quick_actions: actions }];
    await applyChatQuickActionsToCache(qc, {
      chat_session_id: sessionId,
      task_id: taskId,
      message_id: "msg-assistant",
      quick_actions: actions,
    });
    releaseRefetch?.([peerPrompt, assistant]);

    await vi.waitFor(() => {
      const rows = qc.getQueryData<ChatMessage[]>(messagesKey);
      expect(rows?.map((m) => m.id)).toEqual(["msg-peer", "msg-assistant"]);
      expect(rows?.at(-1)?.quick_actions).toEqual(actions);
    });
    unsub();
  });
});

describe("applyChatMessageToCache", () => {
  function messagePayload(
    overrides: Partial<ChatMessageEventPayload> = {},
  ): ChatMessageEventPayload {
    return {
      chat_session_id: sessionId,
      message_id: "msg-user-2",
      role: "user",
      content: "second prompt",
      task_id: taskId,
      created_at: "2026-05-13T05:00:05Z",
      ...overrides,
    };
  }

  it("writes the user message into both caches without waiting for a refetch", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    qc.setQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId), {
      pages: [{ messages: [userMessage()], limit: 50, has_more: false, next_cursor: null }],
      pageParams: [null],
    });

    applyChatMessageToCache(qc, messagePayload());

    const flat = qc.getQueryData<ChatMessage[]>(messagesKey);
    expect(flat?.map((m) => m.id)).toEqual(["msg-user", "msg-user-2"]);
    expect(flat?.at(-1)).toMatchObject({
      role: "user",
      content: "second prompt",
      task_id: taskId,
      created_at: "2026-05-13T05:00:05Z",
    });
    const pages = qc.getQueryData<InfiniteData<ChatMessagesPage>>(
      chatKeys.messagesPage(sessionId),
    );
    expect(pages?.pages[0]?.messages.map((m) => m.id)).toEqual(["msg-user", "msg-user-2"]);
  });

  it("is idempotent against the sender's own write and reconnect replay", () => {
    const qc = createQueryClient();
    // The sender's row is richer than the event: it carries the draft
    // attachments, which this payload has no field for.
    const alreadySent: ChatMessage = {
      id: "msg-user-2",
      chat_session_id: sessionId,
      role: "user",
      content: "second prompt",
      task_id: taskId,
      created_at: "2026-05-13T05:00:05Z",
      attachments: [],
    };
    qc.setQueryData<ChatMessage[]>(messagesKey, [alreadySent]);

    applyChatMessageToCache(qc, messagePayload());
    applyChatMessageToCache(qc, messagePayload());

    const rows = qc.getQueryData<ChatMessage[]>(messagesKey);
    expect(rows).toHaveLength(1);
    expect(rows?.[0]).toBe(alreadySent);
  });

  it("keeps the quote of a message written from another client", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);
    const quoted_message = { id: "msg-user", role: "user" as const, content: "first prompt" };
    applyChatMessageToCache(qc, messagePayload({ quoted_message }));
    expect(qc.getQueryData<ChatMessage[]>(messagesKey)?.at(-1)?.quoted_message).toEqual(quoted_message);
  });

  it("leaves assistant turns to chat:done, which carries the richer row", () => {
    const qc = createQueryClient();
    qc.setQueryData<ChatMessage[]>(messagesKey, [userMessage()]);

    applyChatMessageToCache(
      qc,
      messagePayload({ message_id: "msg-assistant", role: "assistant", content: "done" }),
    );

    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toHaveLength(1);
  });

  it("does not seed an unfetched cache — the first fetch owns it", () => {
    const qc = createQueryClient();
    applyChatMessageToCache(qc, messagePayload());
    expect(qc.getQueryData<ChatMessage[]>(messagesKey)).toBeUndefined();
    expect(qc.getQueryData(chatKeys.messagesPage(sessionId))).toBeUndefined();
  });
});
