"use client";

import { useEffect, useState, type ComponentProps, type ReactNode } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import type { AgentAvailability } from "@multica/core/agents";
import type { ChatPendingTask, ChatQuickAction } from "@multica/core/types";
import { chatMessagesPageOptions, useTaskMessages } from "@multica/core/chat/queries";
import { hideQueuedChatMessages } from "@multica/core/chat/pending";
import { useRegenerateChatQuickActions } from "@multica/core/chat/mutations";
import { ChatMessageList, ChatMessageSkeleton } from "./chat-message-list";
import { useChatWakeups } from "./chat-wakeups";

const CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX = 1_000_000;

/** Message-only observers leave with the fading list; the composer stays alive. */
export function ChatWindowMessages({
  sessionId,
  pendingTask,
  pendingTaskLoading,
  availability,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  quickActionsPendingMessageId,
  onReady,
  annotations,
  hideWakeupCards,
  holdEmptyUntilFirstOutput = false,
  children,
}: {
  sessionId: string | null;
  pendingTask: ChatPendingTask | null | undefined;
  pendingTaskLoading: boolean;
  availability: AgentAvailability | undefined;
  onQuickAction: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  quickActionsPendingMessageId: string | null;
  /** This area has something to show — the window can fade in around it. */
  onReady?: () => void;
  annotations?: ComponentProps<typeof ChatMessageList>["annotations"];
  /**
   * Keep the empty state (`children`) mounted while a hidden kickoff task is
   * queued/thinking before the agent streams its first visible text token or
   * a visible user/assistant message lands (MUL-11612).
   */
  holdEmptyUntilFirstOutput?: boolean;
  hideWakeupCards?: boolean;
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
  const wakeups = useChatWakeups(sessionId);
  const regenerateQuickActions = useRegenerateChatQuickActions();
  const {
    data,
    isLoading,
    fetchNextPage,
    hasNextPage,
    isFetchingNextPage,
  } = useInfiniteQuery(chatMessagesPageOptions(sessionId ?? ""));
  const pages = sessionId ? data?.pages ?? [] : [];
  const messages = hideQueuedChatMessages(
    [...pages].reverse().flatMap((page) => page.messages),
    pendingTask ?? undefined,
  );
  // Older pages prepend rows without changing the newest window's indices.
  const olderMessageCount = pages.slice(1).reduce(
    (count, page) => count + page.messages.length,
    0,
  );
  const showSkeleton = !!sessionId && (isLoading || pendingTaskLoading);
  const visibleMessages = holdEmptyUntilFirstOutput
    ? messages.filter(
        (m) =>
          m.message_kind !== "onboarding_kickoff" &&
          m.message_kind !== "project_kickoff",
      )
    : messages;
  const pendingTaskId = pendingTask?.task_id ?? null;
  const watchFirstOutput =
    holdEmptyUntilFirstOutput &&
    !showSkeleton &&
    visibleMessages.length === 0 &&
    !!pendingTaskId;
  const { data: liveTaskMessages } = useTaskMessages(
    pendingTaskId ?? "",
    true,
    watchFirstOutput,
  );
  const hasFirstVisibleOutput =
    watchFirstOutput &&
    (liveTaskMessages ?? []).some(
      (m) => (m.type === "text" && Boolean(m.content?.trim())) || m.type === "error",
    );
  const showList =
    !showSkeleton &&
    (holdEmptyUntilFirstOutput
      ? visibleMessages.length > 0 || hasFirstVisibleOutput
      : messages.length > 0 || !!pendingTaskId);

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
          key={sessionId}
          active={isPresent}
          revealKey={sessionId}
          enterTransition={sessionReveal.isSwitch ? "fade" : null}
          onRevealed={onReady}
          messages={messages}
          pendingTask={pendingTask}
          availability={availability}
          firstItemIndex={messages.length > 0
            ? CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX - olderMessageCount
            : 0}
          hasOlderMessages={!!hasNextPage}
          isFetchingOlderMessages={isFetchingNextPage}
          onLoadOlderMessages={() => void fetchNextPage()}
          onQuickAction={onQuickAction}
          onEditQuickAction={onEditQuickAction}
          quickActionsDisabled={quickActionsDisabled}
          onRegenerateQuickActions={(message) => sessionId
            ? regenerateQuickActions.mutateAsync({ sessionId, messageId: message.id })
            : undefined}
          quickActionsPendingMessageId={quickActionsPendingMessageId}
          annotations={annotations}
          wakeups={wakeups}
          hideWakeupCards={hideWakeupCards}
        />
      ) : children}
    </motion.div>
  );
}
