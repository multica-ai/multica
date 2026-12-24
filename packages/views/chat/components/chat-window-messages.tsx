"use client";

import { useEffect, useMemo, useState, type ComponentProps, type ReactNode } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import type { AgentAvailability } from "@multica/core/agents";
import type { ChatMessage, ChatPendingTask, ChatQuickAction, ChatWakeup } from "@multica/core/types";
import { chatMessagesPageOptions } from "@multica/core/chat/queries";
import { hideQueuedChatMessages } from "@multica/core/chat/pending";
import { ChatMessageList, ChatMessageSkeleton } from "./chat-message-list";
import type { TaskStatusPillStageOverrides } from "./chat-stage";
import { useChatWakeups } from "./chat-wakeups";
import type { ChatAnnotationPagesSource } from "./use-chat-annotations";
import { useHoldForUnread } from "./use-unread-landing";
import {
  isProjectKickoffTurn,
  isVisibleChatMessage,
  mergeOptimisticMessages,
} from "./use-chat-conversation";

const EMPTY_OPTIMISTIC: ChatMessage[] = [];

/** Message-only observers leave with the fading list; the composer stays alive. */
export function ChatWindowMessages({
  sessionId,
  pendingTask,
  pendingTaskLoading,
  availability,
  optimisticMessages = EMPTY_OPTIMISTIC,
  optimisticBaselineById,
  unreadOnOpen = 0,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  quickActionsPendingMessageId,
  onRegenerateQuickActions,
  wakeups: wakeupsProp,
  onReady,
  onMessagesSourceChange,
  onPromptHistoryChange,
  annotations,
  hideWakeupCards,
  hideActiveWakeupCards,
  listHeader,
  kickoffStatusLabels,
  queue,
  onResendMessage,
  agentId,
  onNewChat,
  freshContextMode,
  onRetryWakeup,
  onRetryProjectCheckin,
  sendScrollNonce,
  scrollHandleRef,
  showMinimap = false,
  children,
}: {
  sessionId: string | null;
  pendingTask: ChatPendingTask | null | undefined;
  pendingTaskLoading: boolean;
  availability: AgentAvailability | undefined;
  optimisticMessages?: readonly ChatMessage[];
  optimisticBaselineById?: ReadonlyMap<string, ReadonlySet<string>>;
  /** Unread replies when this conversation was opened; null while unknown. */
  unreadOnOpen?: number | null;
  onQuickAction: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  quickActionsPendingMessageId: string | null;
  onRegenerateQuickActions?: (message: ChatMessage) => Promise<unknown> | void;
  wakeups?: ChatWakeup[];
  /** This area has something to show — the window can fade in around it. */
  onReady?: () => void;
  /** Publishes this list's sole `messagesPage` query handle to sibling annotations. */
  onMessagesSourceChange?: (source: ChatAnnotationPagesSource | null) => void;
  /** Publishes plain user prompts (oldest → newest) for composer ArrowUp recall. */
  onPromptHistoryChange?: (prompts: string[]) => void;
  annotations?: ComponentProps<typeof ChatMessageList>["annotations"];
  hideWakeupCards?: boolean;
  hideActiveWakeupCards?: boolean;
  /** Optional permanent conversation-start header placed at the top of the message list. */
  listHeader?: ReactNode;
  /** Optional stage label overrides applied to the native status row during a project kickoff turn. */
  kickoffStatusLabels?: TaskStatusPillStageOverrides;
  queue?: ComponentProps<typeof ChatMessageList>["queue"];
  onResendMessage?: ComponentProps<typeof ChatMessageList>["onResendMessage"];
  agentId?: ComponentProps<typeof ChatMessageList>["agentId"];
  onNewChat?: ComponentProps<typeof ChatMessageList>["onNewChat"];
  freshContextMode?: ComponentProps<typeof ChatMessageList>["freshContextMode"];
  onRetryWakeup?: ComponentProps<typeof ChatMessageList>["onRetryWakeup"];
  onRetryProjectCheckin?: ComponentProps<typeof ChatMessageList>["onRetryProjectCheckin"];
  sendScrollNonce?: ComponentProps<typeof ChatMessageList>["sendScrollNonce"];
  scrollHandleRef?: ComponentProps<typeof ChatMessageList>["scrollHandleRef"];
  showMinimap?: boolean;
  children: ReactNode;
}) {
  const isPresent = useIsPresent();
  const prefersReducedMotion = useReducedMotion();
  const [sessionReveal, setSessionReveal] = useState({ sessionId, isSwitch: false });
  if (sessionReveal.sessionId !== sessionId) {
    setSessionReveal({
      sessionId,
      isSwitch: sessionReveal.sessionId !== null && sessionId !== null,
    });
  }
  const fetchedWakeups = useChatWakeups(wakeupsProp ? null : sessionId);
  const wakeups = wakeupsProp ?? fetchedWakeups;
  const {
    data,
    isLoading,
    isFetching,
    isFetchNextPageError,
    fetchNextPage,
    hasNextPage,
    isFetchingNextPage,
  } = useInfiniteQuery(chatMessagesPageOptions(sessionId ?? ""));
  const messagePagesSource = useMemo<ChatAnnotationPagesSource>(
    () => ({
      pages: sessionId ? data?.pages : undefined,
      hasNextPage: Boolean(hasNextPage),
      fetchNextPage,
    }),
    [sessionId, data?.pages, hasNextPage, fetchNextPage],
  );
  useEffect(() => {
    onMessagesSourceChange?.(messagePagesSource);
  }, [messagePagesSource, onMessagesSourceChange]);
  useEffect(
    () => () => {
      onMessagesSourceChange?.(null);
    },
    [onMessagesSourceChange],
  );
  const pages = useMemo(
    () => (sessionId ? data?.pages ?? [] : []),
    [data?.pages, sessionId],
  );
  const messages = useMemo(
    () =>
      mergeOptimisticMessages(
        hideQueuedChatMessages(
          [...pages].reverse().flatMap((page) => page.messages),
          pendingTask ?? undefined,
        ),
        optimisticMessages,
        {
          baselineById: optimisticBaselineById,
          serverQueuedTasks: pendingTask?.queued_tasks,
        },
      ),
    [optimisticBaselineById, optimisticMessages, pages, pendingTask],
  );
  const promptHistory = useMemo(
    () =>
      messages
        .filter(
          (m) =>
            m.role === "user" &&
            (!m.message_kind || m.message_kind === "message") &&
            m.content.trim().length > 0,
        )
        .map((m) => m.content),
    [messages],
  );
  useEffect(() => {
    onPromptHistoryChange?.(promptHistory);
  }, [onPromptHistoryChange, promptHistory]);

  const holdForUnread = useHoldForUnread({
    sessionId,
    unreadOnOpen,
    messages,
    isFetching,
    hasOlder: hasNextPage,
    olderFailed: isFetchNextPageError,
    fetchOlder: fetchNextPage,
  });
  const showSkeleton =
    !!sessionId && optimisticMessages.length === 0 && (isLoading || pendingTaskLoading || holdForUnread);
  const visibleMessages = useMemo(
    () => messages.filter(isVisibleChatMessage),
    [messages],
  );
  const pendingTaskId = pendingTask?.task_id ?? null;
  const showList = !showSkeleton && (visibleMessages.length > 0 || !!pendingTaskId);
  const isKickoffTurn = isProjectKickoffTurn(
    messages,
    visibleMessages,
    pendingTaskId,
    Boolean(kickoffStatusLabels),
  );

  // The skeleton and the empty state are right on their first frame; the list
  // is hidden until it lands, so it reports through `onRevealed` instead.
  useEffect(() => {
    if (isPresent && !showList) onReady?.();
  }, [isPresent, showList, onReady]);

  return (
    <motion.div
      className="flex flex-1 min-h-0 flex-col"
      initial={false}
      animate={{ opacity: 1 }}
      exit={{ opacity: 0 }}
      transition={{ duration: prefersReducedMotion ? 0 : 0.15 }}
    >
      {showSkeleton ? (
        <ChatMessageSkeleton />
      ) : showList ? (
        <ChatMessageList
          key={sessionId ?? "__new__"}
          active={isPresent}
          revealKey={sessionId}
          unreadOnOpen={unreadOnOpen}
          enterTransition={sessionReveal.isSwitch ? "fade" : null}
          onRevealed={onReady}
          messages={messages}
          pendingTask={pendingTask}
          availability={availability}
          hasOlderMessages={!!hasNextPage}
          isFetchingOlderMessages={isFetchingNextPage}
          onLoadOlderMessages={() => void fetchNextPage()}
          onQuickAction={onQuickAction}
          onEditQuickAction={onEditQuickAction}
          quickActionsDisabled={quickActionsDisabled}
          onRegenerateQuickActions={onRegenerateQuickActions}
          quickActionsPendingMessageId={quickActionsPendingMessageId}
          annotations={annotations}
          wakeups={wakeups}
          hideWakeupCards={hideWakeupCards}
          hideActiveWakeupCards={hideActiveWakeupCards}
          listHeader={listHeader}
          statusPillLabelOverrides={isKickoffTurn ? kickoffStatusLabels : undefined}
          queue={queue}
          onResendMessage={onResendMessage}
          agentId={agentId}
          onNewChat={onNewChat}
          freshContextMode={freshContextMode}
          onRetryWakeup={onRetryWakeup}
          onRetryProjectCheckin={onRetryProjectCheckin}
          sendScrollNonce={sendScrollNonce}
          scrollHandleRef={scrollHandleRef}
          showMinimap={showMinimap}
        />
      ) : children}
    </motion.div>
  );
}
