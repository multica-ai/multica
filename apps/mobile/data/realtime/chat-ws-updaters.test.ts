import { describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import type {
  ChatDonePayload,
  ChatMessage,
  ChatPendingTask,
  ChatQuickActionsPayload,
  ChatSession,
  TaskMessagePayload,
} from "@multica/core/types";

import {
  appendTaskMessage,
  applyChatDoneToCache,
  applyChatQuickActionsToCache,
  promotePendingTaskToRunning,
  reconcileAcceptedChatSend,
  seedAcceptedPendingTask,
  seedPendingTaskFromQueued,
} from "./chat-ws-updaters";
import { hideQueuedChatMessages } from "@multica/core/chat/pending";
import { chatKeys } from "@/data/queries/chat";

// chat-ws-updaters imports chatKeys from data/queries/chat, which transitively
// imports the native fetch client. Mock it so the Node test never loads RN
// modules — chatKeys itself is a pure key factory and needs nothing from api.
vi.mock("@/data/api", () => ({ api: {} }));

const SESSION = "session-1";

function donePayload(over: Partial<ChatDonePayload> = {}): ChatDonePayload {
  return {
    chat_session_id: SESSION,
    task_id: "task-1",
    message_id: "msg-1",
    content: "here is the chart",
    created_at: "2026-07-09T00:00:00Z",
    elapsed_ms: 1200,
    ...over,
  };
}

describe("applyChatDoneToCache", () => {
  it("patches the assistant bubble inline AND invalidates messages so bound attachments refetch", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), []);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyChatDoneToCache(qc, donePayload());

    // Inline patch: the bubble lands immediately (no flicker) — but without
    // attachments, because the event payload never carries them.
    const msgs = qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION));
    expect(msgs).toHaveLength(1);
    expect(msgs?.[0].id).toBe("msg-1");
    expect(msgs?.[0].attachments).toBeUndefined();

    // Refetch: the authoritative message list (with attachments) is pulled in.
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTask(SESSION),
    });
  });

  it("invalidates even when the payload lacks an inline message (legacy shape)", () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    applyChatDoneToCache(
      qc,
      donePayload({ message_id: undefined, content: undefined, created_at: undefined }),
    );

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
  });

  it("carries quick actions into the instant mobile bubble", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), []);
    const quickActions = [
      { label: "Build a checklist", prompt: "Build the complete checklist", primary: true },
    ];

    applyChatDoneToCache(qc, donePayload({ quick_actions: quickActions }));

    expect(
      qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))?.[0]?.quick_actions,
    ).toEqual(quickActions);
  });

  it("does not duplicate an echoed message on reconnect", () => {
    const qc = new QueryClient();
    const existing: ChatMessage = {
      id: "msg-1",
      chat_session_id: SESSION,
      role: "assistant",
      content: "here is the chart",
      task_id: "task-1",
      created_at: "2026-07-09T00:00:00Z",
    };
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [existing]);

    applyChatDoneToCache(qc, donePayload());

    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toHaveLength(1);
  });
});

describe("pending task queue events", () => {
  it("keeps an idle accepted send out of the follow-up queue", () => {
    const qc = new QueryClient();

    seedAcceptedPendingTask(qc, {
      chat_session_id: SESSION,
      task_id: "task-1",
      created_at: "2026-07-09T00:00:00Z",
      supports_queue: true,
      queued: false,
    });

    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toMatchObject({
      task_id: "task-1",
      queued_tasks: [],
    });
  });

  it("retains a placeholder head when a queued response arrives before its predecessor", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "optimistic-message-1",
      status: "queued",
      created_at: "2026-07-09T00:00:01Z",
    });

    seedAcceptedPendingTask(qc, {
      chat_session_id: SESSION,
      task_id: "task-follow-up",
      created_at: "2026-07-09T00:00:01Z",
      message_id: "message-follow-up",
      content: "follow up",
      optimistic_task_id: "optimistic-message-1",
      supports_queue: true,
      queued: true,
    });

    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toEqual({
      task_id: "optimistic-message-1",
      status: "queued",
      created_at: "2026-07-09T00:00:01Z",
      supports_queue: true,
      queued_tasks: [{
        task_id: "task-follow-up",
        status: "queued",
        created_at: "2026-07-09T00:00:01Z",
        message_id: "message-follow-up",
        content: "follow up",
      }],
    });
  });

  it("replaces an optimistic follow-up without disturbing the active head", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "task-active",
      status: "running",
      created_at: "2026-07-09T00:00:00Z",
      queued_tasks: [{
        task_id: "optimistic-message-1",
        status: "queued",
        created_at: "2026-07-09T00:00:01Z",
      }],
    });

    seedAcceptedPendingTask(qc, {
      chat_session_id: SESSION,
      task_id: "task-follow-up",
      created_at: "2026-07-09T00:00:01Z",
      optimistic_task_id: "optimistic-message-1",
      supports_queue: true,
      queued: true,
    });

    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toMatchObject({
      task_id: "task-active",
      status: "running",
      supports_queue: true,
      queued_tasks: [{ task_id: "task-follow-up" }],
    });
  });

  it("keeps dispatch state when the send response arrives later", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "task-1",
      status: "queued",
      created_at: "2026-07-09T00:00:00Z",
    });
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    promotePendingTaskToRunning(qc, {
      task_id: "task-1",
      agent_id: "agent-1",
      issue_id: "",
      runtime_id: "runtime-1",
      chat_session_id: SESSION,
    });
    seedAcceptedPendingTask(qc, {
      chat_session_id: SESSION,
      task_id: "task-1",
      created_at: "2026-07-09T00:00:01Z",
      queued: false,
    });

    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toMatchObject({
      task_id: "task-1",
      status: "running",
    });
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTask(SESSION),
    });
  });

  it("does not replace an active head with a sparse follow-up queued event", () => {
    const qc = new QueryClient();
    const active: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      created_at: "2026-07-09T00:00:00Z",
    };
    qc.setQueryData(chatKeys.pendingTask(SESSION), active);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    seedPendingTaskFromQueued(qc, {
      task_id: "task-follow-up",
      agent_id: "agent-1",
      issue_id: "",
      chat_session_id: SESSION,
      status: "queued",
    });

    expect(qc.getQueryData(chatKeys.pendingTask(SESSION))).toEqual(active);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTask(SESSION),
    });
    // Re-queued guidance changes its message's owner; only a refetch moves
    // the row from the transcript to the queued rows.
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
  });

  it("skips the messages refetch for a turn its message already names", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [{
      id: "message-follow-up",
      chat_session_id: SESSION,
      role: "user",
      content: "follow up",
      task_id: "task-follow-up",
      created_at: "2026-07-09T00:00:01Z",
    }]);
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    seedPendingTaskFromQueued(qc, {
      task_id: "task-follow-up",
      agent_id: "agent-1",
      issue_id: "",
      chat_session_id: SESSION,
      status: "queued",
    });

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTask(SESSION),
    });
    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
  });

  it("refetches pending state and messages when a task is dispatched", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "task-active",
      status: "running",
    });
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    promotePendingTaskToRunning(qc, {
      task_id: "task-follow-up",
      agent_id: "agent-1",
      issue_id: "",
      runtime_id: "runtime-1",
      chat_session_id: SESSION,
    });

    expect(qc.getQueryData<ChatPendingTask>(
      chatKeys.pendingTask(SESSION),
    )?.task_id).toBe("task-active");
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.pendingTask(SESSION),
    });
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
  });
});

function assistantMsg(over: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: "msg-1",
    chat_session_id: SESSION,
    role: "assistant",
    content: "here is the plan",
    task_id: "task-1",
    created_at: "2026-07-09T00:00:00Z",
    ...over,
  };
}

function quickActionsPayload(
  over: Partial<ChatQuickActionsPayload> = {},
): ChatQuickActionsPayload {
  return {
    chat_session_id: SESSION,
    task_id: "task-1",
    message_id: "msg-1",
    quick_actions: [
      { label: "Draft it", prompt: "Draft the complete plan", primary: true },
    ],
    ...over,
  };
}

describe("applyChatQuickActionsToCache", () => {
  it("patches the async supplement onto the targeted assistant message", async () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [assistantMsg()]);

    await applyChatQuickActionsToCache(qc, quickActionsPayload());

    expect(
      qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))?.[0]?.quick_actions,
    ).toEqual([
      { label: "Draft it", prompt: "Draft the complete plan", primary: true },
    ]);
  });

  it("only patches the message whose id matches, leaving others untouched", async () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      assistantMsg({ id: "msg-0", content: "earlier turn" }),
      assistantMsg(),
    ]);

    await applyChatQuickActionsToCache(qc, quickActionsPayload());

    const msgs = qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION));
    expect(msgs?.[0]?.quick_actions).toBeUndefined();
    expect(msgs?.[1]?.quick_actions).toHaveLength(1);
  });

  it("empty supplement is a terminal no-op (no chips added)", async () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [assistantMsg()]);

    await applyChatQuickActionsToCache(qc, quickActionsPayload({ quick_actions: [] }));

    expect(
      qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))?.[0]?.quick_actions,
    ).toBeUndefined();
  });

  // Regression (MUL-5149): the chat:done invalidate can leave a messages
  // refetch in flight that read the row before the actions were persisted. If
  // it resolves AFTER the supplement patch, it must not overwrite the patched
  // actions — the supplement cancels the in-flight refetch first. staleTime is
  // Infinity, so an overwrite would be permanent.
  it("a stale chat:done refetch resolving after the supplement cannot overwrite it", async () => {
    const qc = new QueryClient();
    // Settled post-chat:done state: assistant present, no actions yet.
    const staleRows = [assistantMsg()];
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), staleRows);

    // An active observer (a mounted chat screen) whose refetch we hold open, so
    // it is genuinely in flight when the supplement lands.
    let releaseRefetch: ((rows: ChatMessage[]) => void) | undefined;
    const observer = new QueryObserver<ChatMessage[]>(qc, {
      queryKey: chatKeys.messages(SESSION),
      queryFn: () =>
        new Promise<ChatMessage[]>((resolve) => {
          releaseRefetch = resolve;
        }),
      staleTime: Infinity,
      gcTime: Infinity,
      retry: false,
    });
    const unsub = observer.subscribe(() => {});

    // chat:done's invalidate kicks off the refetch (not awaited — it is held).
    void qc.invalidateQueries({ queryKey: chatKeys.messages(SESSION) });
    await vi.waitFor(() => {
      expect(qc.getQueryState(chatKeys.messages(SESSION))?.fetchStatus).toBe(
        "fetching",
      );
      expect(typeof releaseRefetch).toBe("function");
    });

    await applyChatQuickActionsToCache(qc, quickActionsPayload());

    // The now-cancelled refetch finally resolves with the actions-less rows.
    releaseRefetch?.(staleRows);
    await vi.waitFor(() => {
      expect(qc.getQueryState(chatKeys.messages(SESSION))?.fetchStatus).toBe("idle");
    });

    expect(
      qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))?.[0]?.quick_actions,
    ).toEqual([
      { label: "Draft it", prompt: "Draft the complete plan", primary: true },
    ]);
    unsub();
  });
});

describe("reconcileAcceptedChatSend", () => {
  const ACTIVE_STARTED = "2026-11-16T00:00:00Z";
  const SENT_AT = "2026-11-16T00:05:00Z";

  function earlier(): ChatMessage[] {
    return [
      {
        id: "message-request",
        chat_session_id: SESSION,
        role: "user",
        content: "fix the build",
        task_id: "task-root",
        created_at: ACTIVE_STARTED,
      },
    ];
  }

  // The state handleSend leaves behind before the POST: the optimistic bubble
  // at the end of the transcript and a placeholder behind the running head.
  function sendingDuringReply(head: ChatPendingTask = {
    task_id: "task-retry",
    status: "running",
    created_at: ACTIVE_STARTED,
    supports_queue: true,
  }) {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      ...earlier(),
      {
        id: "optimistic-1",
        chat_session_id: SESSION,
        role: "user",
        content: "use the new path",
        task_id: null,
        created_at: SENT_AT,
      },
    ]);
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      ...head,
      queued_tasks: [{
        task_id: "optimistic-optimistic-1",
        status: "queued",
        created_at: SENT_AT,
        message_id: "optimistic-1",
        content: "use the new path",
      }],
    });
    return qc;
  }

  function reconcile(
    qc: QueryClient,
    result: Parameters<typeof reconcileAcceptedChatSend>[1]["result"],
  ) {
    reconcileAcceptedChatSend(qc, {
      chat_session_id: SESSION,
      optimistic_message_id: "optimistic-1",
      optimistic_task_id: "optimistic-optimistic-1",
      content: "use the new path",
      result,
    });
  }

  it("keeps the running retry and files steered guidance under its root request", () => {
    const qc = sendingDuringReply();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    reconcile(qc, {
      message_id: "message-guidance",
      task_id: "task-retry",
      created_at: ACTIVE_STARTED,
      supports_queue: true,
      queued: false,
      steered: true,
      message_task_id: "task-root",
      message_created_at: SENT_AT,
    });

    // Same head, same start time: the status pill keeps its identity and
    // elapsed timer, and no turn is invented for the guidance.
    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toEqual({
      task_id: "task-retry",
      status: "running",
      created_at: ACTIVE_STARTED,
      supports_queue: true,
      queued_tasks: [],
    });
    // The guidance stays after the request it amends, with its own time.
    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toEqual([
      ...earlier(),
      expect.objectContaining({
        id: "message-guidance",
        task_id: "task-root",
        created_at: SENT_AT,
      }),
    ]);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages(SESSION),
    });
  });

  it("tracks an explicitly queued send as the next turn", () => {
    const qc = sendingDuringReply();

    reconcile(qc, {
      message_id: "message-next",
      task_id: "task-next",
      created_at: SENT_AT,
      supports_queue: true,
      queued: true,
      steered: false,
      message_task_id: "task-next",
      message_created_at: SENT_AT,
    });

    const pending = qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION));
    expect(pending).toMatchObject({
      task_id: "task-retry",
      status: "running",
      queued_tasks: [{
        task_id: "task-next",
        message_id: "message-next",
        content: "use the new path",
      }],
    });
    const messages = qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION)) ?? [];
    // The shared filter now hides it from the transcript; the queued rows
    // under the live reply show it instead.
    expect(hideQueuedChatMessages(messages, pending).map((m) => m.id)).toEqual([
      "message-request",
    ]);
  });

  it("reads a pre-steering server response as a queued follow-up", () => {
    const qc = sendingDuringReply({
      task_id: "task-active",
      status: "running",
      created_at: ACTIVE_STARTED,
      supports_queue: true,
    });

    reconcile(qc, {
      message_id: "message-next",
      task_id: "task-next",
      created_at: SENT_AT,
      supports_queue: true,
      queued: true,
    });

    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))?.at(-1)).toMatchObject({
      id: "message-next",
      task_id: "task-next",
      created_at: SENT_AT,
    });
    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toMatchObject({
      task_id: "task-active",
      status: "running",
      queued_tasks: [{ task_id: "task-next", message_id: "message-next" }],
    });
  });

  it("starts a new turn when nothing was running", () => {
    const qc = new QueryClient();
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [{
      id: "optimistic-1",
      chat_session_id: SESSION,
      role: "user",
      content: "use the new path",
      task_id: null,
      created_at: SENT_AT,
    }]);
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "optimistic-optimistic-1",
      status: "queued",
      created_at: SENT_AT,
    });

    reconcile(qc, {
      message_id: "message-1",
      task_id: "task-1",
      created_at: SENT_AT,
      supports_queue: true,
      queued: false,
      steered: false,
      message_task_id: "task-1",
      message_created_at: SENT_AT,
    });

    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))).toMatchObject({
      task_id: "task-1",
      status: "queued",
      queued_tasks: [],
    });
  });

  it("handles direct-chat slash control command receipts (/help, bare /clear, /new, /issue)", () => {
    const qc = new QueryClient();
    const wsId = "ws-1";

    // /help strips optimistic message and pending task
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      { id: "opt-help", chat_session_id: SESSION, role: "user", content: "/help", task_id: "opt-t-help", created_at: SENT_AT },
    ]);
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION), {
      task_id: "opt-t-help",
      status: "queued",
      created_at: SENT_AT,
    });
    reconcileAcceptedChatSend(qc, {
      chat_session_id: SESSION,
      workspace_id: wsId,
      optimistic_message_id: "opt-help",
      optimistic_task_id: "opt-t-help",
      content: "/help",
      result: {
        message_id: "",
        task_id: "",
        created_at: "",
        command: "help",
        command_output: "Available commands",
        supports_queue: true,
      },
    });
    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toEqual([]);
    expect(qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(SESSION))?.task_id).toBeUndefined();

    // bare /clear swaps optimistic message for context_reset divider
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      { id: "opt-clear", chat_session_id: SESSION, role: "user", content: "/clear", task_id: "opt-t-clear", created_at: SENT_AT },
    ]);
    reconcileAcceptedChatSend(qc, {
      chat_session_id: SESSION,
      workspace_id: wsId,
      optimistic_message_id: "opt-clear",
      optimistic_task_id: "opt-t-clear",
      content: "/clear",
      result: {
        message_id: "reset-1",
        task_id: "",
        created_at: "",
        message_created_at: SENT_AT,
        command: "clear",
        supports_queue: true,
      },
    });
    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toMatchObject([
      { id: "reset-1", role: "assistant", message_kind: "context_reset" },
    ]);

    // bare /new clears optimistic placeholder and seeds new_session in sessions cache
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), []);
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      { id: "opt-new", chat_session_id: SESSION, role: "user", content: "/new", task_id: "opt-t-new", created_at: SENT_AT },
    ]);
    reconcileAcceptedChatSend(qc, {
      chat_session_id: SESSION,
      workspace_id: wsId,
      optimistic_message_id: "opt-new",
      optimistic_task_id: "opt-t-new",
      content: "/new",
      result: {
        message_id: "",
        task_id: "",
        created_at: "",
        command: "new",
        new_session_id: "session-new",
        new_session: {
          id: "session-new",
          workspace_id: wsId,
          agent_id: "agent-1",
          creator_id: "user-1",
          title: "",
          status: "active",
          has_unread: false,
          created_at: SENT_AT,
          updated_at: SENT_AT,
        },
        supports_queue: true,
      },
    });
    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toEqual([]);
    expect(qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId))?.map((s) => s.id)).toEqual(["session-new"]);

    // /issue replaces optimistic bubble with command_result confirmation
    qc.setQueryData<ChatMessage[]>(chatKeys.messages(SESSION), [
      { id: "opt-issue", chat_session_id: SESSION, role: "user", content: "/issue Fix bug", task_id: "opt-t-issue", created_at: SENT_AT },
    ]);
    reconcileAcceptedChatSend(qc, {
      chat_session_id: SESSION,
      workspace_id: wsId,
      optimistic_message_id: "opt-issue",
      optimistic_task_id: "opt-t-issue",
      content: "/issue Fix bug",
      result: {
        message_id: "cmd-1",
        task_id: "",
        created_at: "",
        message_created_at: SENT_AT,
        command: "issue",
        command_output: "Created issue [MUL-99](mention://issue/iss-99)",
        created_issue_id: "iss-99",
        created_issue_identifier: "MUL-99",
        supports_queue: true,
      },
    });
    expect(qc.getQueryData<ChatMessage[]>(chatKeys.messages(SESSION))).toMatchObject([
      { id: "cmd-1", role: "assistant", message_kind: "command_result" },
    ]);
  });
});

describe("appendTaskMessage", () => {
  const call = (over: Partial<TaskMessagePayload> = {}): TaskMessagePayload => ({
    task_id: "task-1",
    issue_id: "issue-1",
    seq: 2,
    type: "tool_use",
    tool: "Bash",
    input: { command: "ls" },
    ...over,
  });
  const hidden = call({ input: undefined, details_hidden: true });
  const cached = (qc: QueryClient) => qc.getQueryData<TaskMessagePayload[]>(chatKeys.taskMessages("task-1"));

  it("keeps the full copy of a tool call whichever copy arrives first", () => {
    for (const order of [[hidden, call()], [call(), hidden]]) {
      const qc = new QueryClient();
      for (const payload of order) appendTaskMessage(qc, payload);
      expect(cached(qc)).toEqual([call()]);
    }
  });

  it("ignores a repeat of a seq it already has", () => {
    const qc = new QueryClient();
    appendTaskMessage(qc, call());
    appendTaskMessage(qc, call({ input: { command: "pwd" } }));
    appendTaskMessage(qc, call({ seq: 1, type: "text", tool: undefined, input: undefined, content: "hi" }));
    expect(cached(qc)?.map((m) => [m.seq, m.input?.command ?? m.content])).toEqual([
      [1, "hi"],
      [2, "ls"],
    ]);
  });
});
