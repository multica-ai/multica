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
import { canEditAgent as canEditAgentPermission } from "@multica/core/permissions";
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
import {
  bindSentRow,
  isBoundToOtherSend,
  markSteeredMessageId,
  unmarkSteeredMessageId,
} from "./chat-view-memory";
import { createLogger } from "@multica/core/logger";
import type {
  Agent,
  Attachment,
  ChatDraftRestore,
  ChatMessage,
  ChatMessagesPage,
  ChatPendingTask,
  ChatQueuedTask,
  ChatQuotedMessage,
  ChatSendOptions,
  ChatWakeup,
  MemberRole,
} from "@multica/core/types";
import { storageLimitReachedFromError } from "@multica/core/billing";
import type { ChatAnnotationPagesSource } from "./use-chat-annotations";
import { useT } from "../../i18n";
import { useAppForeground } from "../../common/use-app-foreground";

const uiLogger = createLogger("chat.ui");
const apiLogger = createLogger("chat.api");

const EMPTY_WAKEUPS: ChatWakeup[] = [];
const EMPTY_QUEUED_TASKS: ChatQueuedTask[] = [];
const EMPTY_MESSAGE_PAGES: readonly ChatMessagesPage[] = [];
const NEW_SESSION_OPTIMISTIC_KEY = "__new__";

export interface OptimisticChatEntry {
  id: string;
  sessionKey: string;
  kind: "message" | "queued";
  message: ChatMessage;
  createdAt: string;
  preserveOrder?: boolean;
  queueAfterTaskId?: string;
  /** Server message / task IDs already present when this optimistic entry was created. */
  baselineIds?: ReadonlySet<string>;
}

function preloadAttachmentImages(attachments: readonly Attachment[]): void {
  if (typeof Image === "undefined") return;
  for (const att of attachments) {
    if (!att.content_type?.startsWith("image/")) continue;
    const src = att.url || att.download_url || att.markdown_url;
    if (!src) continue;
    const img = new Image();
    img.src = src;
  }
}

/**
 * Merge optimistic user messages onto server messages without ever producing
 * duplicate bubbles when realtime WebSocket delivers the authoritative message
 * (or a queued fallback) before the HTTP send response settles. A matched
 * server message takes over the optimistic row (`bindSentRow`) and keeps its
 * attachments, which the realtime event does not carry.
 */
export function mergeOptimisticMessages(
  messages: ChatMessage[],
  optimisticMessages: readonly ChatMessage[],
  options?: {
    baselineById?: ReadonlyMap<string, ReadonlySet<string>>;
    serverQueuedTasks?: readonly ChatQueuedTask[];
  },
): ChatMessage[] {
  const baselineById = options?.baselineById;
  const serverQueued = options?.serverQueuedTasks ?? EMPTY_QUEUED_TASKS;
  const isNewServerMessage = (m: ChatMessage, optimisticId: string, content: string) =>
    m.role === "user" &&
    !baselineById?.get(optimisticId)?.has(m.id) &&
    !isBoundToOtherSend(m.id, optimisticId) &&
    m.content.trim() === content;
  // The realtime message can arrive before the queue that says it is waiting.
  // Its optimistic queued bubble already shows it.
  for (const queued of serverQueued) {
    const content = queued.content?.trim();
    if (!content || !baselineById?.has(queued.task_id)) continue;
    const early = messages.find((m) => isNewServerMessage(m, queued.task_id, content));
    if (early) messages = messages.filter((m) => m !== early);
  }
  if (optimisticMessages.length === 0) return messages;
  const existingIds = new Set(messages.map((m) => m.id));
  // Consume matching server messages / queued tasks 1-to-1 so intentionally
  // sending identical text twice in a row still renders both turns.
  const consumedServerMsgIds = new Set<string>();
  const consumedQueuedTaskIds = new Set<string>();
  const extra: ChatMessage[] = [];

  for (const opt of optimisticMessages) {
    if (existingIds.has(opt.id)) continue;
    const baseline = baselineById?.get(opt.id);
    const trimmed = opt.content.trim();
    if (baseline && trimmed) {
      const matchedServerMsg = messages.find(
        (m) =>
          !consumedServerMsgIds.has(m.id) && isNewServerMessage(m, opt.id, trimmed),
      );
      if (matchedServerMsg) {
        consumedServerMsgIds.add(matchedServerMsg.id);
        // A steered message carries the ID of the run it joined, whose row
        // already exists.
        const taskId = matchedServerMsg.task_id;
        bindSentRow(opt.id, [matchedServerMsg.id, taskId && !baseline.has(taskId) ? taskId : null]);
        if (opt.attachments?.length && !matchedServerMsg.attachments?.length) {
          messages = messages.map((m) =>
            m === matchedServerMsg ? { ...m, attachments: opt.attachments } : m,
          );
        }
        continue;
      }
      const matchedServerQueued = serverQueued.find(
        (q) =>
          !q.task_id.startsWith("optimistic:") &&
          !baseline.has(q.task_id) &&
          !consumedQueuedTaskIds.has(q.task_id) &&
          (q.content ?? "").trim() === trimmed,
      );
      if (matchedServerQueued) {
        consumedQueuedTaskIds.add(matchedServerQueued.task_id);
        continue;
      }
    }
    extra.push(opt);
  }
  if (extra.length === 0) return messages;
  return [...messages, ...extra];
}

/**
 * Deduplicate optimistic queued tasks against newly arrived server queued tasks
 * 1-to-1 using creation-time baseline IDs (clock-skew-proof).
 */
export function dedupeOptimisticQueuedTasks(
  serverQueued: readonly ChatQueuedTask[],
  optimisticQueued: readonly ChatQueuedTask[],
  baselineById?: ReadonlyMap<string, ReadonlySet<string>>,
): ChatQueuedTask[] {
  if (optimisticQueued.length === 0) return [...serverQueued];
  const consumedServerIds = new Set<string>();
  const remaining: ChatQueuedTask[] = [];
  for (const opt of optimisticQueued) {
    const baseline = baselineById?.get(opt.task_id);
    const trimmed = (opt.content ?? "").trim();
    if (baseline && trimmed) {
      const match = serverQueued.find(
        (q) =>
          !baseline.has(q.task_id) &&
          !consumedServerIds.has(q.task_id) &&
          !isBoundToOtherSend(q.task_id, opt.task_id) &&
          (q.content ?? "").trim() === trimmed,
      );
      if (match) {
        consumedServerIds.add(match.task_id);
        bindSentRow(opt.task_id, [match.message_id, match.task_id]);
        continue;
      }
    }
    remaining.push(opt);
  }
  return remaining.length === 0 ? [...serverQueued] : [...serverQueued, ...remaining];
}

export type ChatStatusBannerKind =
  | "access_revoked"
  | "no_agent"
  | "agent_archived"
  | "session_archived"
  | "project_archived"
  | "runtime_required"
  | "offline"
  | "unstable"
  | null;

/**
 * Single priority rule for conversation status banners across all chat surfaces:
 * access_revoked > no_agent > agent_archived > session_archived/project_archived > runtime_required > offline/unstable.
 */
export function resolveChatStatusBannerKind(input: {
  isAgentAccessRevoked: boolean;
  noAgent: boolean;
  isAgentArchived: boolean;
  isReadOnly?: boolean;
  readOnlyReason?: "session" | "project";
  hasAgent: boolean;
  isAgentRuntimeBound: boolean;
  availability: AgentAvailability | undefined;
}): ChatStatusBannerKind {
  if (input.isAgentAccessRevoked) return "access_revoked";
  if (input.noAgent) return "no_agent";
  if (input.isAgentArchived) return "agent_archived";
  if (input.isReadOnly) {
    return input.readOnlyReason === "project" ? "project_archived" : "session_archived";
  }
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
    quoted_message?: ChatQuotedMessage;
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
        quoted_message: task.quoted_message,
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

export interface ChatCommitInputOptions {
  extraDraftKeys?: string[];
  clearEditor?: boolean;
  /**
   * Set when the send owner intentionally cancelled, discarded, or handed
   * draft restoration off to the server cancel/restore pipeline, so `ChatInput`
   * does not run local failure rollback or toast a copy error.
   */
  suppressLocalRollback?: boolean;
}

export interface SendAcceptedContext {
  sessionId: string;
  sentFromSessionId: string | null;
  agentId: string;
  stillInSourceWorkspace: boolean;
  commitInput?: (options?: ChatCommitInputOptions) => void;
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
  /** Distinguishes why `isReadOnly` is set so banners and placeholders name the archived container accurately. */
  readOnlyReason?: "session" | "project";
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
  /** Optional filter for queued tasks shown/cleared in InlineChatQueue (e.g. Space filters out system/wakeup turns). */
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
  optimisticMessages = [],
  optimisticBaselineById,
}: {
  sessionId: string | null;
  enabled?: boolean;
  pendingTask: ChatPendingTask | null | undefined;
  pendingTaskLoading?: boolean;
  optimisticMessages?: readonly ChatMessage[];
  optimisticBaselineById?: ReadonlyMap<string, ReadonlySet<string>>;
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
  const showSkeleton =
    Boolean(sessionId) &&
    optimisticMessages.length === 0 &&
    (messagesLoading || pendingTaskLoading);
  const messages = useMemo(
    () =>
      mergeOptimisticMessages(
        hideQueuedChatMessages(allMessages, pendingTask ?? undefined),
        optimisticMessages,
        {
          baselineById: optimisticBaselineById,
          serverQueuedTasks: pendingTask?.queued_tasks,
        },
      ),
    [allMessages, optimisticBaselineById, optimisticMessages, pendingTask],
  );
  const visibleMessages = useMemo(
    () => messages.filter(isVisibleChatMessage),
    [messages],
  );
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
    readOnlyReason = "session",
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

  const { data: members } = useQuery({
    ...memberListOptions(wsId),
    enabled: memberRoleOverride === undefined,
  });
  const isMemberRoleKnown = memberRoleOverride !== undefined || members !== undefined;
  const memberRole =
    memberRoleOverride !== undefined
      ? memberRoleOverride
      : members?.find((m) => m.user_id === user?.id)?.role;

  const isAgentArchived = Boolean(agent?.archived_at);
  const isAgentRuntimeBound = Boolean(agent && hasAgentRuntime(agent));
  const isPermissionPending = Boolean(agent && !isMemberRoleKnown);
  const isAgentAccessRevoked = Boolean(
    agent && isMemberRoleKnown && !canAssignAgent(agent, user?.id, memberRole),
  );
  const canEditAgent: boolean | null = !agent
    ? false
    : !isMemberRoleKnown
      ? null
      : canEditAgentPermission(agent, {
          userId: user?.id ?? null,
          role: (memberRole as MemberRole | undefined) ?? null,
        }).allowed;

  const resolvedSlashSkillAgent =
    slashSkillAgentProp !== undefined
      ? slashSkillAgentProp
      : agent && !agent.archived_at && isMemberRoleKnown && !isAgentAccessRevoked
        ? agent
        : null;
  const slashSkills = useMemo(
    () => (resolvedSlashSkillAgent?.skills ?? []).filter(isSlashPickableSkill),
    [resolvedSlashSkillAgent?.skills],
  );

  const presenceDetail = useAgentPresenceDetail(wsId, agent?.id);
  const availability: AgentAvailability | undefined =
    presenceDetail === "loading" ? undefined : presenceDetail.availability;

  const isProjectArchived = isReadOnly && readOnlyReason === "project";

  const statusBannerKind = resolveChatStatusBannerKind({
    isAgentAccessRevoked,
    noAgent,
    isAgentArchived,
    isReadOnly,
    readOnlyReason,
    hasAgent: Boolean(agent),
    isAgentRuntimeBound,
    availability,
  });

  const canSend =
    !isReadOnly &&
    !isAgentArchived &&
    !isAgentAccessRevoked &&
    !isPermissionPending &&
    isAgentRuntimeBound &&
    !noAgent &&
    Boolean(agent);
  const inputDisabled =
    isReadOnly ||
    isAgentArchived ||
    isAgentAccessRevoked ||
    isPermissionPending ||
    !isAgentRuntimeBound;
  const inputNoAgent = inputNoAgentOverride ?? noAgent;
  const isAgentRuntimeRequired = statusBannerKind === "runtime_required";
  const uploadEnabled = Boolean(agent) && !inputDisabled && !inputNoAgent;

  const { data: rawPendingTask, isLoading: pendingTaskLoading } = useQuery(
    pendingChatTaskOptions(sessionId ?? ""),
  );

  // Optimistic send state: renders newly submitted user bubbles (and queued
  // follow-ups or initial thinking pill) at 0ms while HTTP is in flight, then
  // hands off seamlessly to the server-acknowledged cache entry.
  const optimisticSeqRef = useRef(0);
  const [optimisticEntries, setOptimisticEntries] = useState<OptimisticChatEntry[]>([]);
  const optimisticEntriesRef = useRef<OptimisticChatEntry[]>([]);
  const rawPendingTaskRef = useRef(rawPendingTask);
  rawPendingTaskRef.current = rawPendingTask;

  // Per-session FIFO send chain & cancellation generations so rapid-fire
  // concurrent Steer/Queue submits execute strictly in order and cleanly
  // cancel on Stop / Clear all.
  const sendChainsRef = useRef(new Map<string, Promise<void>>());
  const createdSessionByOriginRef = useRef(new Map<string, string>());
  const stopGenRef = useRef(new Map<string, number>());
  const queueGenRef = useRef(new Map<string, number>());
  // Synchronous queue mutation lock preventing overlapping Send-now / Edit /
  // Remove / Clear / Alt+ArrowUp clicks in the same tick.
  const queueActionLockRef = useRef(false);
  // Tracks already-applied draft restore IDs so a realtime WS restore arriving
  // before cancelChatTask resolves cannot deadlock queueEdit on sparse tasks.
  const appliedRestoreIdsRef = useRef(new Set<string>());

  const updateOptimisticEntries = useCallback(
    (updater: (prev: OptimisticChatEntry[]) => OptimisticChatEntry[]) => {
      const next = updater(optimisticEntriesRef.current);
      optimisticEntriesRef.current = next;
      setOptimisticEntries(next);
    },
    [],
  );

  const [sendScrollTarget, setSendScrollTarget] = useState<{
    nonce: number;
    sessionKey: string;
  } | null>(null);
  const sendScrollNonceRef = useRef(0);
  const currentSessionKey = `${wsId}:${sessionId ?? NEW_SESSION_OPTIMISTIC_KEY}`;

  const optimisticBaselineById = useMemo(() => {
    const map = new Map<string, ReadonlySet<string>>();
    for (const entry of optimisticEntries) {
      if (entry.sessionKey === currentSessionKey && entry.baselineIds) {
        map.set(entry.id, entry.baselineIds);
      }
    }
    return map;
  }, [currentSessionKey, optimisticEntries]);

  const sessionOptimisticMessages = useMemo(() => {
    const matched = optimisticEntries.filter(
      (entry) => entry.sessionKey === currentSessionKey && entry.kind === "message",
    );
    return matched.length > 0 ? matched.map((entry) => entry.message) : [];
  }, [currentSessionKey, optimisticEntries]);

  const sessionOptimisticQueued = useMemo<ChatQueuedTask[]>(() => {
    const matched = optimisticEntries.filter(
      (entry) => entry.sessionKey === currentSessionKey && entry.kind === "queued",
    );
    return matched.map((entry) => ({
      task_id: entry.id,
      status: "queued",
      created_at: entry.createdAt,
      message_id: entry.id,
      content: entry.message.content,
      quoted_message: entry.message.quoted_message,
      queue_after_task_id: entry.queueAfterTaskId,
    }));
  }, [currentSessionKey, optimisticEntries]);

  const pendingTask = useMemo<ChatPendingTask | null | undefined>(() => {
    const firstOptimisticMsg = optimisticEntries.find(
      (entry) => entry.sessionKey === currentSessionKey && entry.kind === "message",
    );
    if (rawPendingTask?.task_id) {
      if (sessionOptimisticQueued.length === 0) return rawPendingTask;
      return {
        ...rawPendingTask,
        queued_tasks: dedupeOptimisticQueuedTasks(
          rawPendingTask.queued_tasks ?? [],
          sessionOptimisticQueued,
          optimisticBaselineById,
        ),
      };
    }
    if (firstOptimisticMsg) {
      return {
        ...rawPendingTask,
        task_id: firstOptimisticMsg.id,
        status: "queued",
        created_at: firstOptimisticMsg.createdAt,
        queued_tasks:
          sessionOptimisticQueued.length > 0
            ? dedupeOptimisticQueuedTasks(
                rawPendingTask?.queued_tasks ?? [],
                sessionOptimisticQueued,
                optimisticBaselineById,
              )
            : rawPendingTask?.queued_tasks,
      };
    }
    return rawPendingTask;
  }, [
    currentSessionKey,
    optimisticBaselineById,
    optimisticEntries,
    rawPendingTask,
    sessionOptimisticQueued,
  ]);

  const pendingTaskId = pendingTask?.task_id ?? null;
  const serverPendingTaskId = rawPendingTask?.task_id ?? null;

  usePendingChatTurnPolling(
    wsId,
    sessionId ?? "",
    isActive && isTaskMessageTaskId(serverPendingTaskId) ? serverPendingTaskId : null,
  );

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
    handleEditQueuedTask: rawEditQueuedTask,
    handleUpdateQueuedTask: rawUpdateQueuedTask,
    handleReorderQueuedTasks: rawReorderQueuedTasks,
    handleRemoveQueuedTask: rawRemoveQueuedTask,
    handleClearQueuedTasks: rawClearQueuedTasks,
    handleSendQueuedTaskNow: rawSendQueuedTaskNow,
  } = useChatTaskActions(sessionId, enqueueLocalRestore);

  const runLockedQueueAction = useCallback(async (action: () => Promise<void>) => {
    if (queueActionLockRef.current) return;
    queueActionLockRef.current = true;
    try {
      await action();
    } finally {
      queueActionLockRef.current = false;
    }
  }, []);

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
    const appliedId = rawRestoreDraftRequest?.id;
    if (appliedId) {
      appliedRestoreIdsRef.current.add(appliedId);
      if (appliedRestoreIdsRef.current.size > 64) {
        const oldest = appliedRestoreIdsRef.current.values().next().value;
        if (oldest) appliedRestoreIdsRef.current.delete(oldest);
      }
    }
    applyDraftRestore();
    const sparseEditPending = Boolean(
      activeQueueEdit && "task" in activeQueueEdit && !activeQueueEdit.task.message_id,
    );
    if ((restoringEditId && appliedId === restoringEditId) || sparseEditPending) {
      setQueueEdit(null);
      requestInputFocus();
    }
  }, [
    activeQueueEdit,
    applyDraftRestore,
    rawRestoreDraftRequest?.id,
    requestInputFocus,
    restoringEditId,
  ]);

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
      if (!sessionId || editingQueuedTask || taskId.startsWith("optimistic:")) return;
      await runLockedQueueAction(async () => {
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
        // If realtime WS already delivered & applied this restore before the
        // HTTP cancel resolved (including for sparse task:queued entries),
        // clear queueEdit cleanly instead of re-seeding a stale restore state.
        if (appliedRestoreIdsRef.current.has(restored.message_id)) {
          setQueueEdit((current) =>
            current && current.sessionId === sessionId && "task" in current && current.task.task_id === taskId
              ? null
              : current,
          );
          return;
        }
        setQueueEdit((current) =>
          current && current.sessionId === sessionId && "task" in current && current.task.task_id === taskId
            ? {
                sessionId,
                restore: {
                  id: restored.message_id,
                  chat_session_id: sessionId,
                  content: restored.content,
                  attachments: restored.attachments,
                  quoted_message: restored.quoted_message,
                },
              }
            : current,
        );
      });
    },
    [
      cancelChatTask,
      confirmedQueueRestore,
      editingQueuedTask,
      inputRef,
      queuedTasks,
      rawEditQueuedTask,
      rawRestoreDraftRequest,
      runLockedQueueAction,
      sessionId,
      t,
    ],
  );

  const handleRemoveQueuedTask = useCallback(
    async (taskId: string) => {
      if (!sessionId || taskId.startsWith("optimistic:")) return;
      await runLockedQueueAction(() => rawRemoveQueuedTask(taskId));
    },
    [rawRemoveQueuedTask, runLockedQueueAction, sessionId],
  );

  const handleMoveQueuedTask = useCallback(
    async (taskId: string, direction: "up" | "down") => {
      if (!sessionId || taskId.startsWith("optimistic:")) return;
      await runLockedQueueAction(async () => {
        const pendingChain = sendChainsRef.current.get(currentSessionKey);
        if (pendingChain) await pendingChain.catch(() => {});
        const latestPending =
          qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId)) ?? rawPendingTask;
        const latestAll = (latestPending?.queued_tasks ?? []).filter(
          (task) => !task.task_id.startsWith("optimistic:"),
        );
        const visibleServerTasks = filterQueuedTask
          ? latestAll.filter(filterQueuedTask)
          : latestAll;
        const idx = visibleServerTasks.findIndex((task) => task.task_id === taskId);
        const targetIdx = direction === "up" ? idx - 1 : idx + 1;
        if (idx < 0 || targetIdx < 0 || targetIdx >= visibleServerTasks.length) return;
        const neighborId = visibleServerTasks[targetIdx]!.task_id;
        const swappedPair =
          direction === "up" ? [taskId, neighborId] : [neighborId, taskId];
        await rawReorderQueuedTasks(swappedPair);
      });
    },
    [
      currentSessionKey,
      filterQueuedTask,
      qc,
      rawPendingTask,
      rawReorderQueuedTasks,
      runLockedQueueAction,
      sessionId,
    ],
  );

  const handleUpdateQueuedTask = useCallback(
    async (taskId: string, content: string): Promise<boolean> => {
      if (!sessionId || taskId.startsWith("optimistic:") || !content.trim()) return false;
      let ok = false;
      await runLockedQueueAction(async () => {
        const pendingChain = sendChainsRef.current.get(currentSessionKey);
        if (pendingChain) await pendingChain.catch(() => {});
        ok = await rawUpdateQueuedTask(taskId, content);
      });
      return ok;
    },
    [currentSessionKey, rawUpdateQueuedTask, runLockedQueueAction, sessionId],
  );

  const handleSendQueuedTaskNow = useCallback(
    async (taskId: string) => {
      if (!sessionId || taskId.startsWith("optimistic:")) return;
      await runLockedQueueAction(async () => {
        // Wait for any in-flight FIFO sends on this session before prioritizing
        // so an active steer/queue POST cannot race the prioritize + cancel pair.
        const pendingChain = sendChainsRef.current.get(currentSessionKey);
        if (pendingChain) await pendingChain.catch(() => {});
        await rawSendQueuedTaskNow(taskId);
      });
    },
    [currentSessionKey, rawSendQueuedTaskNow, runLockedQueueAction, sessionId],
  );

  const handleClearQueuedTasks = useCallback(async () => {
    if (!sessionId) return;
    const clearSessionKey = currentSessionKey;
    await runLockedQueueAction(async () => {
      // Immediately cancel any waiting client-side FIFO queued sends and clear
      // optimistic queued bubbles before awaiting network settlement.
      queueGenRef.current.set(
        clearSessionKey,
        (queueGenRef.current.get(clearSessionKey) ?? 0) + 1,
      );
      updateOptimisticEntries((prev) =>
        prev.filter(
          (entry) => !(entry.sessionKey === clearSessionKey && entry.kind === "queued"),
        ),
      );
      // Serialize Clear all onto the same per-session FIFO chain as sends:
      // wait for any already-in-flight send POST to settle on the server first
      // so it cannot land AFTER clearQueuedChatTasks and survive, and chain
      // subsequent sends after this clear finishes.
      const priorChain = sendChainsRef.current.get(clearSessionKey);
      const executeClear = async () => {
        if (priorChain) {
          await priorChain.catch(() => {});
        }
        if (filterQueuedTask) {
          const latestPending = qc.getQueryData<ChatPendingTask>(
            chatKeys.pendingTask(sessionId),
          );
          const latestAll = latestPending?.queued_tasks ?? rawQueuedTasks;
          const latestFiltered = latestAll.filter(filterQueuedTask);
          if (latestFiltered.length < latestAll.length) {
            for (const item of latestFiltered) {
              if (item.task_id.startsWith("optimistic:")) continue;
              await rawRemoveQueuedTask(item.task_id);
            }
            return;
          }
        }
        await rawClearQueuedTasks();
      };
      const clearPromise = executeClear();
      const tailPromise = clearPromise.then(
        () => undefined,
        () => undefined,
      );
      sendChainsRef.current.set(clearSessionKey, tailPromise);
      try {
        await clearPromise;
      } finally {
        if (sendChainsRef.current.get(clearSessionKey) === tailPromise) {
          sendChainsRef.current.delete(clearSessionKey);
        }
      }
    });
  }, [
    currentSessionKey,
    filterQueuedTask,
    qc,
    rawClearQueuedTasks,
    rawQueuedTasks,
    rawRemoveQueuedTask,
    runLockedQueueAction,
    sessionId,
    updateOptimisticEntries,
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
      commitInput?: (options?: ChatCommitInputOptions) => void,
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
      if (!isMemberRoleKnown) {
        apiLogger.warn("sendChatMessage skipped: workspace member role not loaded", {
          sessionId,
          agentId: agent.id,
        });
        return false;
      }
      // Snapshot current live pending state (preferring rawPendingTaskRef and
      // checking cache only when a chained FIFO send already updated it) so
      // rapid back-to-back sends never act on stale render state.
      const originSessionKey = `${wsId}:${sessionId ?? NEW_SESSION_OPTIMISTIC_KEY}`;
      const priorChain = sendChainsRef.current.get(originSessionKey);
      const livePendingAtStart =
        (priorChain && sessionId
          ? qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId))
          : undefined) ?? rawPendingTaskRef.current;
      const liveServerPendingId = livePendingAtStart?.task_id ?? null;
      const hasOptimisticPending = optimisticEntriesRef.current.some(
        (entry) => entry.sessionKey === originSessionKey && entry.kind === "message",
      );

      if (liveServerPendingId && livePendingAtStart?.supports_queue !== true) {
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

      const isFirstTurnSend =
        (!liveServerPendingId || !isTaskMessageTaskId(liveServerPendingId)) &&
        !hasOptimisticPending;
      const sendAttempt: InFlightSendAttempt | null = isFirstTurnSend
        ? { sessionId, stopRequested: false }
        : null;
      if (sendAttempt) {
        sendAwaitingTaskRef.current = sendAttempt;
        setInFlightSend({ attempt: sendAttempt, sessionId, stopping: false });
      }

      // 0ms optimistic render + attachment image preload (A1).
      preloadAttachmentImages(draftAttachments);
      const optimisticId = `optimistic:${++optimisticSeqRef.current}:${Date.now()}`;
      const optimisticCreatedAt = new Date().toISOString();

      // Snapshot existing server message/task IDs for clock-skew-proof 1-to-1
      // deduplication if realtime WS delivers this send before HTTP settles.
      const baselineIds = new Set<string>();
      if (sessionId) {
        const pageData = qc.getQueryData<{ pages: ChatMessagesPage[] }>(
          chatKeys.messagesPage(sessionId),
        );
        for (const page of pageData?.pages ?? []) {
          for (const msg of page.messages) baselineIds.add(msg.id);
        }
      }
      for (const q of livePendingAtStart?.queued_tasks ?? []) {
        if (!q.task_id.startsWith("optimistic:")) baselineIds.add(q.task_id);
      }
      if (liveServerPendingId) baselineIds.add(liveServerPendingId);

      const hasPendingRun = Boolean(liveServerPendingId || hasOptimisticPending);
      const hasOptimisticOrdered = optimisticEntriesRef.current.some(
        (entry) =>
          entry.sessionKey === originSessionKey &&
          entry.kind === "queued" &&
          Boolean(entry.queueAfterTaskId),
      );
      const willOptimisticallyQueue = Boolean(
        hasPendingRun &&
          (sendOptions?.queue === true ||
            !liveServerPendingId ||
            livePendingAtStart?.can_supplement !== true ||
            (sendOptions?.preserveOrder &&
              (computeHasOrderedFollowUps(livePendingAtStart) || hasOptimisticOrdered))),
      );
      const willOptimisticallySteer = hasPendingRun && !willOptimisticallyQueue;
      if (willOptimisticallySteer) {
        markSteeredMessageId(optimisticId);
      }

      const optimisticEntry: OptimisticChatEntry = {
        id: optimisticId,
        sessionKey: originSessionKey,
        kind: willOptimisticallyQueue ? "queued" : "message",
        createdAt: optimisticCreatedAt,
        preserveOrder: sendOptions?.preserveOrder,
        queueAfterTaskId:
          willOptimisticallyQueue && sendOptions?.preserveOrder && liveServerPendingId
            ? liveServerPendingId
            : undefined,
        baselineIds,
        message: {
          id: optimisticId,
          chat_session_id: sessionId ?? "",
          role: "user",
          content: finalContent,
          task_id: null,
          created_at: optimisticCreatedAt,
          attachments: draftAttachments,
          quoted_message: sendOptions?.quotedMessage,
        },
      };
      updateOptimisticEntries((prev) => [...prev, optimisticEntry]);
      if (!willOptimisticallyQueue && !sendOptions?.keepReadingPosition) {
        setSendScrollTarget({
          nonce: ++sendScrollNonceRef.current,
          sessionKey: originSessionKey,
        });
      }

      const clearOptimistic = () => {
        updateOptimisticEntries((prev) => prev.filter((e) => e.id !== optimisticId));
      };

      const startStopGen = stopGenRef.current.get(originSessionKey) ?? 0;
      const startQueueGen = queueGenRef.current.get(originSessionKey) ?? 0;

      const executeSend = async (): Promise<boolean> => {
        // Abort cleanly if Stop or Clear-all ran while this send waited in the
        // client-side FIFO chain behind an earlier in-flight POST.
        if (
          priorChain &&
          (stopGenRef.current.get(originSessionKey) ?? 0) !== startStopGen
        ) {
          clearOptimistic();
          return false;
        }
        if (
          priorChain &&
          willOptimisticallyQueue &&
          (queueGenRef.current.get(originSessionKey) ?? 0) !== startQueueGen
        ) {
          clearOptimistic();
          commitInput?.({ suppressLocalRollback: true });
          return false;
        }

        let targetSessionId: string | null =
          sessionId ?? createdSessionByOriginRef.current.get(originSessionKey) ?? null;
        if (!targetSessionId && ensureSession) {
          try {
            targetSessionId = await ensureSession();
            if (targetSessionId) {
              createdSessionByOriginRef.current.set(originSessionKey, targetSessionId);
            }
          } catch (err) {
            clearOptimistic();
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
          clearOptimistic();
          apiLogger.warn("sendChatMessage aborted: missing target sessionId");
          return false;
        }
        if (isNewSession && sendAttempt?.stopRequested) {
          clearOptimistic();
          apiLogger.info("sendChatMessage.aborted before dispatch (stopped during session creation)", {
            sessionId: targetSessionId,
          });
          return false;
        }

        // Re-check live cache right before dispatch when this send waited
        // behind an earlier chained send, in case that earlier response
        // revealed the server does not support follow-up queues.
        if (priorChain) {
          const latestCachedPending = qc.getQueryData<ChatPendingTask>(
            chatKeys.pendingTask(targetSessionId),
          );
          if (
            latestCachedPending?.task_id &&
            latestCachedPending.supports_queue === false
          ) {
            clearOptimistic();
            apiLogger.warn("sendChatMessage skipped after FIFO wait: queue unsupported", {
              sessionId: targetSessionId,
            });
            return false;
          }
        }

        let result;
        try {
          result = await api.sendChatMessage(targetSessionId, finalContent, attachmentIds, {
            ...sendOptions,
            workspace: { workspaceId: wsId },
          });
        } catch (err) {
          clearOptimistic();
          apiLogger.error("sendChatMessage.error", { sessionId: targetSessionId, err });
          const reason = dispatchReasonCode(err);
          toast.error(
            reason === "invocation_not_allowed"
              ? t(($) => $.input.send_blocked_toast)
              : reason === "agent_runtime_required"
                ? t(($) => $.input.runtime_required_toast)
                : reason === "runtime_access_denied"
                  ? t(($) => $.input.runtime_access_denied_toast)
                  : reason === "quoted_message_unavailable"
                    ? t(($) => $.quote.send_failed_toast)
                    : storageLimitReachedFromError(err)
                      ? t(($) => $.input.storage_full_toast)
                      : t(($) => $.input.send_failed_toast),
          );
          return false;
        }

        apiLogger.info("sendChatMessage.success", {
          sessionId: targetSessionId,
          messageId: result.message_id,
          taskId: result.task_id,
        });

        // If Clear all ran while this queued HTTP send was already in flight,
        // skip flashing the doomed entry into local message caches — the chained
        // clear waiting right behind us will remove it on the server. When a
        // surface uses `filterQueuedTask`, seed only the pending task record so
        // the filtered-clear loop sees this newly landed task_id and removes it.
        if (
          result.queued === true &&
          (queueGenRef.current.get(originSessionKey) ?? 0) !== startQueueGen
        ) {
          if (filterQueuedTask) {
            seedAcceptedPendingTask(qc, targetSessionId, {
              task_id: result.task_id,
              created_at: result.created_at,
              message_id: result.message_id,
              content: finalContent,
              quoted_message: sendOptions?.quotedMessage,
              supports_queue: result.supports_queue,
              queued: result.queued,
              queue_after_task_id: result.queue_after_task_id,
            });
          }
          clearOptimistic();
          commitInput?.({ suppressLocalRollback: true });
          return false;
        }

        const sent: ChatMessage = {
          id: result.message_id,
          chat_session_id: targetSessionId,
          role: "user",
          content: finalContent,
          task_id: result.message_task_id ?? result.task_id,
          created_at: result.message_created_at ?? result.created_at,
          attachments: draftAttachments,
          quoted_message: sendOptions?.quotedMessage,
        };
        if (result.steered === true) {
          markSteeredMessageId(result.message_id);
        } else {
          unmarkSteeredMessageId(optimisticId);
        }
        bindSentRow(optimisticId, [
          result.message_id,
          result.steered === true ? null : result.task_id,
        ]);
        upsertChatMessageToCaches(qc, targetSessionId, sent, { seedIfMissing: true });
        if (result.steered !== true) {
          seedAcceptedPendingTask(qc, targetSessionId, {
            task_id: result.task_id,
            created_at: result.created_at,
            message_id: result.message_id,
            content: finalContent,
            quoted_message: sendOptions?.quotedMessage,
            supports_queue: result.supports_queue,
            queued: result.queued,
            queue_after_task_id: result.queue_after_task_id,
          });
        }
        // Hand off seamlessly from optimistic bubble to authoritative row.
        clearOptimistic();

        const stillInSourceWorkspace = getCurrentWsId() === wsId;
        if (onSendAccepted) {
          onSendAccepted({
            sessionId: targetSessionId,
            sentFromSessionId: sessionId,
            agentId: agent.id,
            stillInSourceWorkspace,
            commitInput,
          });
        } else if (stillInSourceWorkspace) {
          commitInput?.({ clearEditor: true });
        }

        if (sendAttempt?.stopRequested) {
          // The send already reached the server, so server cancel + durable
          // restore owns draft recovery (or retains a claimed turn). Suppress
          // local optimistic rollback for both Stop button and Esc paths.
          commitInput?.({ suppressLocalRollback: true });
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
        } else if (sendOptions?.resendMessageId && !result.attachment_ids?.length) {
          // A server that predates resend_message_id sends the text alone.
          toast.error(t(($) => $.input.attachment_bind_failed_toast));
        }

        qc.invalidateQueries({ queryKey: chatKeys.messages(targetSessionId) });
        qc.invalidateQueries({ queryKey: chatKeys.messagesPage(targetSessionId) });
        return true;
      };

      // Serialize network dispatches per session in strict FIFO order so rapid
      // concurrent Steer/Queue bursts never race on the wire or reorder turns.
      const runPromise = priorChain
        ? priorChain.catch(() => {}).then(executeSend)
        : executeSend();
      const tailPromise = runPromise.then(
        () => undefined,
        () => undefined,
      );
      sendChainsRef.current.set(originSessionKey, tailPromise);

      try {
        return await runPromise;
      } finally {
        if (sendChainsRef.current.get(originSessionKey) === tailPromise) {
          sendChainsRef.current.delete(originSessionKey);
          createdSessionByOriginRef.current.delete(originSessionKey);
        }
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
      filterQueuedTask,
      isAgentAccessRevoked,
      isAgentArchived,
      isAgentRuntimeBound,
      isMemberRoleKnown,
      isReadOnly,
      onSendAccepted,
      qc,
      sessionId,
      t,
      updateOptimisticEntries,
      wsId,
    ],
  );

  const handleStop = useCallback(() => {
    stopGenRef.current.set(
      currentSessionKey,
      (stopGenRef.current.get(currentSessionKey) ?? 0) + 1,
    );
    const inFlight = sendAwaitingTaskRef.current;
    if (inFlight && inFlight.sessionId === sessionId) {
      if (inFlight.stopRequested) return;
      inFlight.stopRequested = true;
      setInFlightSend((current) =>
        current?.attempt === inFlight ? { ...current, stopping: true } : current,
      );
      updateOptimisticEntries((prev) =>
        prev.filter((entry) => entry.sessionKey !== currentSessionKey),
      );
      apiLogger.info("cancelTask.deferred until server task id", {
        taskId: pendingTaskId,
        sessionId,
      });
      return;
    }
    const cancellableTaskId =
      (serverPendingTaskId && isTaskMessageTaskId(serverPendingTaskId)
        ? serverPendingTaskId
        : null) ??
      (pendingTaskId && isTaskMessageTaskId(pendingTaskId) ? pendingTaskId : null);
    if (!cancellableTaskId || !sessionId) {
      apiLogger.debug("cancelTask skipped: no cancellable pending task");
      return;
    }
    void cancelChatTask(cancellableTaskId, sessionId, {
      restoreDraftToInput: true,
      source: "active-input",
    });
  }, [
    cancelChatTask,
    currentSessionKey,
    pendingTaskId,
    serverPendingTaskId,
    sessionId,
    updateOptimisticEntries,
  ]);

  return {
    wsId,
    user,
    sessionId,
    agent,
    isActive,
    isReadOnly,
    isProjectArchived,
    noAgent,
    isAgentArchived,
    isAgentAccessRevoked,
    isPermissionPending,
    isAgentRuntimeBound,
    isAgentRuntimeRequired,
    canEditAgent,
    availability,
    statusBannerKind,
    slashSkills,
    canSend,
    inputDisabled,
    inputNoAgent,
    uploadEnabled,
    // Pending task & wakeups
    pendingTask,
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
    editingQueuedTaskId: editingQueuedTask?.task_id ?? null,
    isRestoringQueuedEdit: Boolean(editingQueuedTask),
    optimisticMessages: sessionOptimisticMessages,
    optimisticBaselineById,
    sendScrollNonce:
      sendScrollTarget && sendScrollTarget.sessionKey === currentSessionKey
        ? sendScrollTarget.nonce
        : 0,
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
    handleUpdateQueuedTask,
    handleMoveQueuedTask,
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
    optimisticMessages: core.optimisticMessages,
    optimisticBaselineById: core.optimisticBaselineById,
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
