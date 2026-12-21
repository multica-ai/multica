"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from "react";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { getCurrentWsId } from "@multica/core/platform";
import { memberListOptions } from "@multica/core/workspace/queries";
import { canAssignAgent } from "../../issues/components/pickers/assignee-picker";
import { api, dispatchReasonCode } from "@multica/core/api";
import {
  isAgentRuntimeBound as hasAgentRuntime,
  useAgentPresenceDetail,
  type AgentAvailability,
} from "@multica/core/agents";
import { isSlashPickableSkill } from "@multica/core/agents/slash-skills";
import {
  chatMessagesPageOptions,
  chatWakeupsOptions,
  pendingChatTaskOptions,
  chatKeys,
  isTaskMessageTaskId,
  usePendingChatTurnPolling,
} from "@multica/core/chat/queries";
import { useMarkChatSessionRead } from "@multica/core/chat/mutations";
import { upsertChatMessageToCaches } from "@multica/core/chat/message-cache";
import {
  enqueuePendingChatTask,
  hasOrderedFollowUps as computeHasOrderedFollowUps,
  hideQueuedChatMessages,
} from "@multica/core/chat/pending";
import { useChatDraftRestore } from "./use-chat-draft-restore";
import { useChatTaskActions } from "./use-chat-task-actions";
import type { ChatInputHandle } from "./chat-input";
import { createLogger } from "@multica/core/logger";
import type {
  Agent,
  Attachment,
  ChatDraftRestore,
  ChatMessage,
  ChatMessagesPage,
  ChatPendingTask,
  ChatQueuedTask,
  ChatSendOptions,
  ChatWakeup,
} from "@multica/core/types";
import type { ChatAnnotationPagesSource } from "./use-chat-annotations";
import { useT } from "../../i18n";
import { useAppForeground } from "../../common/use-app-foreground";

const uiLogger = createLogger("chat.ui");
const apiLogger = createLogger("chat.api");

export const CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX = 1_000_000;
const EMPTY_WAKEUPS: ChatWakeup[] = [];
const EMPTY_QUEUED_TASKS: ChatQueuedTask[] = [];
const EMPTY_MESSAGE_PAGES: readonly ChatMessagesPage[] = [];

export type ChatStatusBannerKind =
  | "access_revoked"
  | "no_agent"
  | "agent_archived"
  | "runtime_required"
  | "offline"
  | "unstable"
  | null;

/**
 * Single priority rule for conversation status banners across all chat surfaces:
 * access_revoked > no_agent > agent_archived > runtime_required > offline/unstable.
 */
export function resolveChatStatusBannerKind(input: {
  isAgentAccessRevoked: boolean;
  noAgent: boolean;
  isAgentArchived: boolean;
  hasAgent: boolean;
  isAgentRuntimeBound: boolean;
  availability: AgentAvailability | undefined;
}): ChatStatusBannerKind {
  if (input.isAgentAccessRevoked) return "access_revoked";
  if (input.noAgent) return "no_agent";
  if (input.isAgentArchived) return "agent_archived";
  if (input.hasAgent && !input.isAgentRuntimeBound) return "runtime_required";
  if (input.availability === "offline" || input.availability === "unstable") {
    return input.availability;
  }
  return null;
}

export function isVisibleChatMessage(message: ChatMessage): boolean {
  return (
    message.message_kind !== "onboarding_kickoff" &&
    message.message_kind !== "project_kickoff"
  );
}

export function isProjectKickoffTurn(
  messages: readonly ChatMessage[],
  visibleMessages: readonly ChatMessage[],
  pendingTaskId: string | null,
  hasKickoffLabels: boolean,
): boolean {
  return (
    hasKickoffLabels &&
    Boolean(pendingTaskId) &&
    (visibleMessages.length === 0 ||
      messages.some(
        (m) => m.message_kind === "project_kickoff" && m.task_id === pendingTaskId,
      ))
  );
}

export function seedAcceptedPendingTask(
  qc: ReturnType<typeof useQueryClient>,
  sessionId: string,
  task: {
    task_id: string;
    created_at: string;
    message_id: string;
    content: string;
    supports_queue?: boolean;
    queued?: boolean;
    queue_after_task_id?: string;
  },
) {
  qc.setQueryData<ChatPendingTask>(
    chatKeys.pendingTask(sessionId),
    (old) => {
      const next = enqueuePendingChatTask(old, {
        task_id: task.task_id,
        status: "queued",
        created_at: task.created_at,
        message_id: task.message_id,
        content: task.content,
        queue_after_task_id: task.queue_after_task_id,
      }, task.queued);
      if (task.supports_queue === true || old?.supports_queue === true) {
        next.supports_queue = true;
      }
      return next;
    },
  );
  qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
}

export interface SendAcceptedContext {
  sessionId: string;
  sentFromSessionId: string | null;
  stillInSourceWorkspace: boolean;
  commitInput?: (options?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void;
}

export interface UseChatConversationCoreOptions {
  /** Resolved session ID, or null when composing a lazy-created chat. */
  sessionId: string | null;
  /** Target agent bound to this conversation. */
  agent: Agent | null;
  /** Optional override for the agent whose skills populate `/`. Defaults to `agent` when active and invocable. */
  slashSkillAgent?: Agent | null;
  /** Optional already-loaded workspace member role (avoids extra observer when parent already reads memberListOptions). */
  memberRole?: string;
  /** Whether this conversation surface is currently visible/active on screen. */
  isActive?: boolean;
  /** Whether the conversation container itself is read-only (e.g. archived chat session or archived Space/Project). */
  isReadOnly?: boolean;
  /** Whether the workspace has zero available agents (normal Chat surfaces NoAgentBanner). */
  noAgent?: boolean;
  /** Optional override for ChatInput's noAgent placeholder/lock (defaults to `noAgent`). */
  inputNoAgent?: boolean;
  /** Isolated draft storage key (e.g. `project-workbench:<projectId>`). */
  draftKeyOverride?: string;
  /** Isolated editor React key override for embedded surfaces. */
  editorKeyOverride?: string;
  /** Optional lazy session creator for surfaces that create sessions on first send. */
  ensureSession?: () => Promise<string | null>;
  /** Optional post-send hook for surface-specific session publishing & draft clearing. */
  onSendAccepted?: (ctx: SendAcceptedContext) => void;
  /** Whether the active session currently has unread replies to auto-mark-read when active & foregrounded. */
  hasUnread?: boolean;
  /** Optional check run after the 0ms auto-mark-read defer tick to ensure the session stayed active (MUL-4360). */
  isStillActiveForRead?: (sessionId: string) => boolean;
  /** Optional filter for queued tasks shown/cleared in ChatQueue (e.g. Space filters out system/wakeup turns). */
  filterQueuedTask?: (task: ChatQueuedTask) => boolean;
  /** Optional external composer handle ref; defaults to an internal ref exposed as `inputRef`. */
  inputRef?: RefObject<ChatInputHandle | null>;
}

export interface UseChatConversationOptions extends UseChatConversationCoreOptions {
  /** Keep message pages loaded even while `isActive` flips false (e.g. narrow Space split toggling panes). */
  keepMessagesLoaded?: boolean;
}

/**
 * Single `chatMessagesPageOptions` infinite query owner for surfaces whose
 * message list stays mounted alongside the conversation engine (full-page Chat
 * and Space). Exposes `messagePagesSource` so annotations reuse the exact same
 * cache observer instead of registering a second one.
 */
export function useChatSessionMessages({
  sessionId,
  enabled = true,
  pendingTask,
  pendingTaskLoading = false,
}: {
  sessionId: string | null;
  enabled?: boolean;
  pendingTask: ChatPendingTask | null | undefined;
  pendingTaskLoading?: boolean;
}) {
  const {
    data: rawMessagePages,
    isLoading: messagesLoading,
    fetchNextPage: fetchOlderMessages,
    hasNextPage: hasOlderMessages,
    isFetchingNextPage: isFetchingOlderMessages,
  } = useInfiniteQuery({
    ...chatMessagesPageOptions(sessionId ?? ""),
    enabled: Boolean(sessionId) && enabled,
  });

  const messagePages = sessionId
    ? rawMessagePages?.pages ?? EMPTY_MESSAGE_PAGES
    : EMPTY_MESSAGE_PAGES;
  const allMessages = useMemo(
    () => [...messagePages].reverse().flatMap((page) => page.messages),
    [messagePages],
  );

  const pendingTaskId = pendingTask?.task_id ?? null;
  const showSkeleton = Boolean(sessionId) && (messagesLoading || pendingTaskLoading);
  const messages = useMemo(
    () => hideQueuedChatMessages(allMessages, pendingTask ?? undefined),
    [allMessages, pendingTask],
  );
  const visibleMessages = useMemo(
    () => messages.filter(isVisibleChatMessage),
    [messages],
  );
  const olderMessageCount = useMemo(
    () =>
      messagePages
        .slice(1)
        .reduce((sum, page) => sum + page.messages.length, 0),
    [messagePages],
  );
  const firstItemIndex =
    messages.length > 0
      ? CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX - olderMessageCount
      : 0;
  const hasMessages = visibleMessages.length > 0 || Boolean(pendingTaskId);

  const messagePagesSource = useMemo<ChatAnnotationPagesSource>(
    () => ({
      pages: sessionId ? rawMessagePages?.pages : undefined,
      hasNextPage: Boolean(hasOlderMessages),
      fetchNextPage: fetchOlderMessages,
    }),
    [sessionId, rawMessagePages?.pages, hasOlderMessages, fetchOlderMessages],
  );

  return {
    messages,
    visibleMessages,
    showSkeleton,
    hasMessages,
    firstItemIndex,
    hasOlderMessages: Boolean(hasOlderMessages),
    isFetchingOlderMessages,
    fetchOlderMessages,
    messagePagesSource,
  };
}

/**
 * Layout-agnostic, session-source-agnostic single-session conversation core
 * WITHOUT a `messagesPage` infinite query observer — used directly by floating
 * `ChatWindow` (whose animated `ChatWindowMessages` mounts and drops the sole
 * message observer with open/close), and composed with `useChatSessionMessages`
 * by `useChatConversation` / `useChatController`.
 */
export function useChatConversationCore(options: UseChatConversationCoreOptions) {
  const {
    sessionId,
    agent,
    slashSkillAgent: slashSkillAgentProp,
    memberRole: memberRoleOverride,
    isActive = true,
    isReadOnly = false,
    noAgent = false,
    inputNoAgent: inputNoAgentOverride,
    draftKeyOverride,
    editorKeyOverride,
    ensureSession,
    onSendAccepted,
    hasUnread = false,
    isStillActiveForRead,
    filterQueuedTask,
    inputRef: externalInputRef,
  } = options;

  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const user = useAuthStore((s) => s.user);
  const internalInputRef = useRef<ChatInputHandle>(null);
  const inputRef = externalInputRef ?? internalInputRef;

  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: memberRoleOverride === undefined,
  });
  const memberRole =
    memberRoleOverride !== undefined
      ? memberRoleOverride
      : members.find((m) => m.user_id === user?.id)?.role;

  const isAgentArchived = Boolean(agent?.archived_at);
  const isAgentRuntimeBound = Boolean(agent && hasAgentRuntime(agent));
  const isAgentAccessRevoked = Boolean(
    agent && !canAssignAgent(agent, user?.id, memberRole),
  );

  const resolvedSlashSkillAgent =
    slashSkillAgentProp !== undefined
      ? slashSkillAgentProp
      : agent && !agent.archived_at && !isAgentAccessRevoked
        ? agent
        : null;
  const slashSkills = useMemo(
    () => (resolvedSlashSkillAgent?.skills ?? []).filter(isSlashPickableSkill),
    [resolvedSlashSkillAgent?.skills],
  );

  const presenceDetail = useAgentPresenceDetail(wsId, agent?.id);
  const availability: AgentAvailability | undefined =
    presenceDetail === "loading" ? undefined : presenceDetail.availability;

  const statusBannerKind = resolveChatStatusBannerKind({
    isAgentAccessRevoked,
    noAgent,
    isAgentArchived,
    hasAgent: Boolean(agent),
    isAgentRuntimeBound,
    availability,
  });

  const canSend =
    !isReadOnly &&
    !isAgentArchived &&
    !isAgentAccessRevoked &&
    isAgentRuntimeBound &&
    !noAgent &&
    Boolean(agent);
  const inputDisabled =
    isReadOnly ||
    isAgentArchived ||
    isAgentAccessRevoked ||
    !isAgentRuntimeBound;
  const inputNoAgent = inputNoAgentOverride ?? noAgent;
  const isAgentRuntimeRequired = Boolean(agent && !isAgentRuntimeBound);
  const uploadEnabled = Boolean(agent) && !inputDisabled && !inputNoAgent;

  const { data: pendingTask, isLoading: pendingTaskLoading } = useQuery(
    pendingChatTaskOptions(sessionId ?? ""),
  );
  const pendingTaskId = pendingTask?.task_id ?? null;

  usePendingChatTurnPolling(wsId, sessionId ?? "", isActive ? pendingTaskId : null);

  const { data: rawWakeups } = useQuery(chatWakeupsOptions(sessionId ?? ""));
  const wakeups = sessionId ? rawWakeups ?? EMPTY_WAKEUPS : EMPTY_WAKEUPS;

  const appForeground = useAppForeground();
  const markRead = useMarkChatSessionRead();
  useEffect(() => {
    if (!isActive || !appForeground || !sessionId || !hasUnread) return;
    const targetSessionId = sessionId;
    const timer = setTimeout(() => {
      if (isStillActiveForRead && !isStillActiveForRead(targetSessionId)) return;
      uiLogger.info("auto markRead", { sessionId: targetSessionId });
      markRead.mutate(targetSessionId);
    }, 0);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- markRead ref stable
  }, [isActive, appForeground, sessionId, hasUnread]);

  // Non-destructive queue edit state, scoped per sessionId so switching chats
  // cannot leak an in-flight edit preview or confirmed restore across sessions.
  const [queueEdit, setQueueEdit] = useState<
    | { sessionId: string; task: ChatQueuedTask }
    | { sessionId: string; restore: ChatDraftRestore }
    | null
  >(null);
  const activeQueueEdit = queueEdit && queueEdit.sessionId === sessionId ? queueEdit : null;
  const editingQueuedTask =
    activeQueueEdit && "task" in activeQueueEdit ? activeQueueEdit.task : null;
  const confirmedQueueRestore =
    activeQueueEdit && "restore" in activeQueueEdit ? activeQueueEdit.restore : undefined;
  const restoringEditId = editingQueuedTask?.message_id ?? confirmedQueueRestore?.id;

  const {
    restoreDraftRequest: rawRestoreDraftRequest,
    enqueueLocalRestore,
    handleRestoreDraftApplied: applyDraftRestore,
  } = useChatDraftRestore(
    sessionId,
    isActive && appForeground && !isReadOnly,
    confirmedQueueRestore,
  );

  const restoreDraftRequest = useMemo(
    () =>
      draftKeyOverride && rawRestoreDraftRequest?.sessionId === sessionId
        ? { ...rawRestoreDraftRequest, sessionId: draftKeyOverride }
        : rawRestoreDraftRequest,
    [draftKeyOverride, rawRestoreDraftRequest, sessionId],
  );

  const {
    cancelChatTask,
    nativeSteer,
    displayPendingTask,
    handleEditQueuedTask: rawEditQueuedTask,
    handleRemoveQueuedTask,
    handleClearQueuedTasks: rawClearQueuedTasks,
    handleSendQueuedTaskNow,
  } = useChatTaskActions(sessionId, pendingTask, agent?.runtime_id, enqueueLocalRestore);

  // Composer imperative/one-shot request signals.
  const [focusInputRequest, setFocusInputRequest] = useState(0);
  const requestInputFocus = useCallback(
    () => setFocusInputRequest((n) => n + 1),
    [],
  );
  const [conversationStarterRequest, setConversationStarterRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const nextConversationStarterRequestIdRef = useRef(0);
  const sendConversationStarter = useCallback(
    (prompt: string) => {
      setConversationStarterRequest({
        id: ++nextConversationStarterRequestIdRef.current,
        content: prompt,
      });
      requestInputFocus();
    },
    [requestInputFocus],
  );
  const handleConversationStarterApplied = useCallback(
    () => setConversationStarterRequest(null),
    [],
  );

  const [draftInsertRequest, setDraftInsertRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const nextDraftInsertRequestIdRef = useRef(0);
  const insertIntoDraft = useCallback((content: string) => {
    setDraftInsertRequest({ id: ++nextDraftInsertRequestIdRef.current, content });
  }, []);
  const handleDraftInsertApplied = useCallback(() => setDraftInsertRequest(null), []);

  const handleRestoreDraftApplied = useCallback(() => {
    applyDraftRestore();
    if (restoringEditId && rawRestoreDraftRequest?.id === restoringEditId) {
      setQueueEdit(null);
      requestInputFocus();
    }
  }, [applyDraftRestore, rawRestoreDraftRequest?.id, requestInputFocus, restoringEditId]);

  const rawQueuedTasks = pendingTask?.queued_tasks ?? EMPTY_QUEUED_TASKS;
  const queuedTasks = useMemo(
    () => (filterQueuedTask ? rawQueuedTasks.filter(filterQueuedTask) : rawQueuedTasks),
    [filterQueuedTask, rawQueuedTasks],
  );
  const displayQueuedTasks = useMemo(
    () =>
      editingQueuedTask && !queuedTasks.some((item) => item.task_id === editingQueuedTask.task_id)
        ? [editingQueuedTask, ...queuedTasks]
        : queuedTasks,
    [editingQueuedTask, queuedTasks],
  );

  const restoreDeferredMessage =
    restoringEditId && restoringEditId === rawRestoreDraftRequest?.id
      ? t(($) => $.queue.edit_waiting)
      : undefined;

  const handleEditQueuedTask = useCallback(
    async (taskId: string) => {
      if (!sessionId || editingQueuedTask) return;
      const item = queuedTasks.find((task) => task.task_id === taskId);
      // When no composer handle is mounted (e.g. headless hook unit test) or
      // the task is not in the visible queue snapshot, fall back directly to
      // the task-action helper so callers remain compatible.
      if (!item || !inputRef.current) {
        await rawEditQueuedTask(taskId);
        return;
      }
      if (confirmedQueueRestore || rawRestoreDraftRequest || inputRef.current.hasDraft()) {
        toast.info(t(($) => $.queue.finish_draft));
        return;
      }
      setQueueEdit({ sessionId, task: item });
      const result = await cancelChatTask(taskId, sessionId, {
        source: "queued-message-edit",
        restoreDraftToInput: true,
        queuedAction: "edit",
      });
      const restored = result?.cancelled_chat_message;
      if (
        !restored?.restore_to_input ||
        restored.chat_session_id !== sessionId ||
        (item.message_id && restored.message_id !== item.message_id)
      ) {
        setQueueEdit((current) =>
          current && current.sessionId === sessionId && "task" in current && current.task.task_id === taskId
            ? null
            : current,
        );
        toast.error(t(($) => $.queue.action_failed_toast));
        return;
      }
      // The realtime restore may already have won the race.
      setQueueEdit((current) =>
        current && current.sessionId === sessionId && "task" in current && current.task.task_id === taskId
          ? {
              sessionId,
              restore: {
                id: restored.message_id,
                chat_session_id: sessionId,
                content: restored.content,
                attachments: restored.attachments,
              },
            }
          : current,
      );
    },
    [
      cancelChatTask,
      confirmedQueueRestore,
      editingQueuedTask,
      inputRef,
      queuedTasks,
      rawEditQueuedTask,
      rawRestoreDraftRequest,
      sessionId,
      t,
    ],
  );

  const handleClearQueuedTasks = useCallback(async () => {
    if (!sessionId) return;
    if (filterQueuedTask && queuedTasks.length < rawQueuedTasks.length) {
      for (const item of queuedTasks) {
        await handleRemoveQueuedTask(item.task_id);
      }
      return;
    }
    await rawClearQueuedTasks();
  }, [
    filterQueuedTask,
    handleRemoveQueuedTask,
    queuedTasks,
    rawClearQueuedTasks,
    rawQueuedTasks.length,
    sessionId,
  ]);

  // A Stop pressed while a first-turn send still waits for its server task id.
  // Scoped strictly to this attempt and its originating sessionId so switching
  // sessions neither exposes Stop nor cancels another session's send, and a
  // finished/failed send drops it so it can never cancel a later send.
  type InFlightSendAttempt = { sessionId: string | null; stopRequested: boolean };
  const sendAwaitingTaskRef = useRef<InFlightSendAttempt | null>(null);
  const [inFlightSend, setInFlightSend] = useState<{
    attempt: InFlightSendAttempt;
    sessionId: string | null;
    stopping: boolean;
  } | null>(null);
  const canStopInFlightSend = Boolean(
    inFlightSend &&
      inFlightSend.sessionId === sessionId &&
      !inFlightSend.stopping,
  );

  const handleSend = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      commitInput?: (options?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void,
      draftAttachments: Attachment[] = [],
      sendOptions?: ChatSendOptions,
    ): Promise<boolean> => {
      if (getCurrentWsId() !== wsId) return false;
      if (!agent) {
        apiLogger.warn("sendChatMessage skipped: no active agent");
        return false;
      }
      if (isReadOnly) {
        apiLogger.warn("sendChatMessage skipped: conversation is read-only", {
          sessionId,
          agentId: agent.id,
        });
        return false;
      }
      if (isAgentArchived) {
        apiLogger.warn("sendChatMessage skipped: agent is archived", {
          sessionId,
          agentId: agent.id,
        });
        return false;
      }
      if (isAgentAccessRevoked) {
        apiLogger.warn("sendChatMessage skipped: invoke permission revoked", {
          sessionId,
          agentId: agent.id,
        });
        return false;
      }
      if (pendingTaskId && pendingTask?.supports_queue !== true) {
        apiLogger.warn("sendChatMessage skipped: server does not support follow-up queues", {
          sessionId,
        });
        return false;
      }
      if (!isAgentRuntimeBound) {
        toast.error(t(($) => $.input.runtime_required_toast));
        return false;
      }

      const finalContent = content;
      const isNewSession = !sessionId;

      apiLogger.info("sendChatMessage.start", {
        sessionId,
        isNewSession,
        agentId: agent.id,
        contentLength: finalContent.length,
        attachmentCount: attachmentIds?.length ?? 0,
      });

      const isFirstTurnSend = !pendingTaskId || !isTaskMessageTaskId(pendingTaskId);
      const sendAttempt: InFlightSendAttempt | null = isFirstTurnSend
        ? { sessionId, stopRequested: false }
        : null;
      if (sendAttempt) {
        sendAwaitingTaskRef.current = sendAttempt;
        setInFlightSend({ attempt: sendAttempt, sessionId, stopping: false });
      }

      try {
        let targetSessionId: string | null = sessionId;
        if (ensureSession) {
          try {
            targetSessionId = await ensureSession();
          } catch (err) {
            apiLogger.error("sendChatMessage.ensureSession.error", err);
            const reason = dispatchReasonCode(err);
            toast.error(
              reason === "invocation_not_allowed"
                ? t(($) => $.input.send_blocked_toast)
                : reason === "agent_runtime_required"
                  ? t(($) => $.input.runtime_required_toast)
                  : reason === "runtime_access_denied"
                    ? t(($) => $.input.runtime_access_denied_toast)
                    : t(($) => $.input.send_failed_toast),
            );
            return false;
          }
        }
        if (!targetSessionId) {
          apiLogger.warn("sendChatMessage aborted: missing target sessionId");
          return false;
        }
        if (isNewSession && sendAttempt?.stopRequested) {
          apiLogger.info("sendChatMessage.aborted before dispatch (stopped during session creation)", {
            sessionId: targetSessionId,
          });
          return false;
        }

        let result;
        try {
          result = await api.sendChatMessage(targetSessionId, finalContent, attachmentIds, {
            ...sendOptions,
            workspace: { workspaceId: wsId },
          });
        } catch (err) {
          apiLogger.error("sendChatMessage.error", { sessionId: targetSessionId, err });
          const reason = dispatchReasonCode(err);
          toast.error(
            reason === "invocation_not_allowed"
              ? t(($) => $.input.send_blocked_toast)
              : reason === "agent_runtime_required"
                ? t(($) => $.input.runtime_required_toast)
                : reason === "runtime_access_denied"
                  ? t(($) => $.input.runtime_access_denied_toast)
                  : t(($) => $.input.send_failed_toast),
          );
          return false;
        }

        apiLogger.info("sendChatMessage.success", {
          sessionId: targetSessionId,
          messageId: result.message_id,
          taskId: result.task_id,
        });

        const sent: ChatMessage = {
          id: result.message_id,
          chat_session_id: targetSessionId,
          role: "user",
          content: finalContent,
          task_id: result.message_task_id ?? result.task_id,
          created_at: result.message_created_at ?? result.created_at,
          attachments: draftAttachments,
        };
        upsertChatMessageToCaches(qc, targetSessionId, sent, { seedIfMissing: true });
        if (result.steered !== true) {
          seedAcceptedPendingTask(qc, targetSessionId, {
            task_id: result.task_id,
            created_at: result.created_at,
            message_id: result.message_id,
            content: finalContent,
            supports_queue: result.supports_queue,
            queued: result.queued,
            queue_after_task_id: result.queue_after_task_id,
          });
        }

        const stillInSourceWorkspace = getCurrentWsId() === wsId;
        if (onSendAccepted) {
          onSendAccepted({
            sessionId: targetSessionId,
            sentFromSessionId: sessionId,
            stillInSourceWorkspace,
            commitInput,
          });
        } else if (stillInSourceWorkspace) {
          commitInput?.({ clearEditor: true });
        }

        if (sendAttempt?.stopRequested) {
          await cancelChatTask(result.task_id, targetSessionId, {
            restoreDraftToInput: stillInSourceWorkspace,
            source: "deferred-send",
          });
          return false;
        }

        if (attachmentIds && attachmentIds.length > 0 && result.attachment_ids) {
          const boundIds = new Set(result.attachment_ids);
          const missing = attachmentIds.filter((id) => !boundIds.has(id));
          if (missing.length > 0) {
            apiLogger.warn("sendChatMessage.attachments missing after send", {
              sessionId: targetSessionId,
              messageId: result.message_id,
              missing,
            });
            toast.error(t(($) => $.input.attachment_bind_failed_toast));
          }
        }

        qc.invalidateQueries({ queryKey: chatKeys.messages(targetSessionId) });
        qc.invalidateQueries({ queryKey: chatKeys.messagesPage(targetSessionId) });
        return true;
      } finally {
        if (sendAttempt && sendAwaitingTaskRef.current === sendAttempt) {
          sendAwaitingTaskRef.current = null;
        }
        if (sendAttempt) {
          setInFlightSend((current) =>
            current?.attempt === sendAttempt ? null : current,
          );
        }
      }
    },
    [
      agent,
      cancelChatTask,
      ensureSession,
      isAgentAccessRevoked,
      isAgentArchived,
      isAgentRuntimeBound,
      isReadOnly,
      onSendAccepted,
      pendingTask?.supports_queue,
      pendingTaskId,
      qc,
      sessionId,
      t,
      wsId,
    ],
  );

  const handleStop = useCallback(() => {
    const inFlight = sendAwaitingTaskRef.current;
    if (inFlight && inFlight.sessionId === sessionId) {
      if (inFlight.stopRequested) return;
      inFlight.stopRequested = true;
      setInFlightSend((current) =>
        current?.attempt === inFlight ? { ...current, stopping: true } : current,
      );
      apiLogger.info("cancelTask.deferred until server task id", {
        taskId: pendingTaskId,
        sessionId,
      });
      return;
    }
    if (!pendingTaskId || !sessionId || !isTaskMessageTaskId(pendingTaskId)) {
      apiLogger.debug("cancelTask skipped: no cancellable pending task");
      return;
    }
    void cancelChatTask(pendingTaskId, sessionId, {
      restoreDraftToInput: true,
      source: "active-input",
    });
  }, [cancelChatTask, pendingTaskId, sessionId]);

  return {
    wsId,
    user,
    sessionId,
    agent,
    isActive,
    isReadOnly,
    noAgent,
    isAgentArchived,
    isAgentAccessRevoked,
    isAgentRuntimeBound,
    isAgentRuntimeRequired,
    availability,
    statusBannerKind,
    slashSkills,
    canSend,
    inputDisabled,
    inputNoAgent,
    uploadEnabled,
    // Pending task & wakeups
    nativeSteer,
    pendingTask: displayPendingTask,
    pendingTaskLoading,
    pendingTaskId,
    isRunning: Boolean(pendingTaskId),
    canStopInFlightSend,
    allowSubmitWhileRunning: pendingTask?.supports_queue === true,
    canSteerWhileRunning: pendingTask?.can_supplement,
    hasOrderedFollowUps: computeHasOrderedFollowUps(pendingTask),
    wakeups,
    // Queue & draft restore
    inputRef,
    queuedTasks,
    displayQueuedTasks,
    isRestoringQueuedEdit: Boolean(editingQueuedTask),
    restoreDraftRequest,
    restoreDeferredMessage,
    handleRestoreDraftApplied,
    draftKeyOverride,
    editorKeyOverride,
    // Composer triggers
    focusInputRequest,
    requestInputFocus,
    conversationStarterRequest,
    handleConversationStarterApplied,
    sendConversationStarter,
    draftInsertRequest,
    handleDraftInsertApplied,
    insertIntoDraft,
    // Actions
    handleSend,
    handleStop,
    cancelChatTask,
    handleSendQueuedTaskNow,
    handleEditQueuedTask,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
  };
}

/**
 * Full single-session conversation engine (core + single `messagesPage` owner)
 * used by full-page Chat (via `useChatController`) and Space (`ProjectWorkbenchChat`).
 */
export function useChatConversation(options: UseChatConversationOptions) {
  const { keepMessagesLoaded = false, ...coreOptions } = options;
  const core = useChatConversationCore(coreOptions);
  const sessionMessages = useChatSessionMessages({
    sessionId: core.sessionId,
    enabled: keepMessagesLoaded || core.isActive,
    pendingTask: core.pendingTask,
    pendingTaskLoading: core.pendingTaskLoading,
  });

  return {
    ...core,
    ...sessionMessages,
  };
}

export type ChatConversationCore = ReturnType<typeof useChatConversationCore>;
export type ChatSessionMessages = ReturnType<typeof useChatSessionMessages>;
export type ChatConversation = ReturnType<typeof useChatConversation>;
export type ChatConversationStageInput = ChatConversationCore & Partial<ChatSessionMessages>;
