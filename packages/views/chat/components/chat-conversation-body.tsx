"use client";

import { useCallback, useMemo, useRef, useState, type ReactNode } from "react";
import { AnimatePresence } from "motion/react";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { chatQuickActionsPendingOptions } from "@multica/core/chat/queries";
import { useRegenerateChatQuickActions, useRetryChatWakeup } from "@multica/core/chat/mutations";
import { useT } from "../../i18n";
import { useQuickActionsPendingTimeout } from "@multica/core/chat/use-quick-actions-pending-timeout";
import type { ChatMessage, Project } from "@multica/core/types";
import type { MentionItem } from "../../editor/extensions/mention-suggestion";
import { ImageReplyContext, ReplyComposer, useImageReply } from "../../editor/image-reply";
import { ChatAppRequests } from "../../common/app-requests";
import { useAppShell } from "../../layout/app-shell-context";
import { AgentAccessRevokedBanner } from "./agent-access-revoked-banner";
import { ArchivedAgentBanner } from "./archived-agent-banner";
import { ArchivedSessionBanner } from "./archived-session-banner";
import { ChatInput } from "./chat-input";
import { ChatQuoteContext, useChatQuote } from "./chat-quote";
import {
  ChatMessageList,
  ChatMessageSkeleton,
  type ChatMessageEnterTransition,
  type ChatMessageListScrollHandle,
} from "./chat-message-list";
import { ChatWindowMessages } from "./chat-window-messages";
import { CollapsibleSlot } from "./collapsible-slot";
import type { InlineChatQueueProps } from "./chat-inline-queue";
import { NoAgentBanner } from "./no-agent-banner";
import { OfflineBanner } from "./offline-banner";
import { RuntimeRequiredBanner } from "./runtime-required-banner";
import type { TaskStatusPillStageOverrides } from "./chat-stage";
import {
  useChatAnnotationsFromPages,
  type ChatAnnotationPagesSource,
} from "./use-chat-annotations";
import {
  isProjectKickoffTurn,
  type ChatConversationStageInput,
  type ChatStatusBannerKind,
} from "./use-chat-conversation";
import { useChatFocusRedirect } from "./use-chat-focus-redirect";
import { useQuickActionsFailureToast } from "./use-quick-actions-failure-toast";
import { pendingFocusRequest } from "./use-chat-input-focus";

const EMPTY_MESSAGES: ChatMessage[] = [];
const EMPTY_PROMPTS: string[] = [];

function ChatStatusBanner({
  kind,
  agentId,
  agentName,
  canEditAgent,
}: {
  kind: ChatStatusBannerKind;
  agentId?: string;
  agentName?: string;
  canEditAgent?: boolean | null;
}) {
  switch (kind) {
    case "access_revoked":
      return <AgentAccessRevokedBanner agentName={agentName} />;
    case "no_agent":
      return <NoAgentBanner />;
    case "agent_archived":
      return <ArchivedAgentBanner agentName={agentName} />;
    case "session_archived":
      return <ArchivedSessionBanner variant="session" />;
    case "project_archived":
      return <ArchivedSessionBanner variant="project" />;
    case "runtime_required":
      return agentId ? (
        <RuntimeRequiredBanner
          agentId={agentId}
          agentName={agentName}
          canEditAgent={canEditAgent}
        />
      ) : null;
    case "offline":
    case "unstable":
      return <OfflineBanner agentName={agentName} availability={kind} />;
    default:
      return null;
  }
}

export interface ChatConversationBodyProps {
  conversation: ChatConversationStageInput;
  /** Empty state shown when there are no visible messages and no pending task. */
  emptyState: ReactNode;
  /**
   * Floating Chat unmounts the message feed while closed (so message observers
   * drop cleanly) while keeping the composer mounted. When true, message feed
   * rendering delegates to ChatWindowMessages inside AnimatePresence gated on
   * `conversation.isActive`.
   */
  unmountMessagesWhenInactive?: boolean;
  /** Reveal readiness callback (used by ChatWindow open reveal). */
  onMessagesReady?: () => void;
  /** Directional enter transition (used by ChatPage archive advance). */
  enterTransition?: ChatMessageEnterTransition | null;
  /** Optional permanent conversation-start header above the message list (Space). */
  listHeader?: ReactNode;
  /** Hide inline wakeup cards in the message stream (Space shows wakeups in its header). */
  hideWakeupCards?: boolean;
  /** Hide active inline wakeup receipts when ChatWakeupStrip is rendered above the composer. */
  hideActiveWakeupCards?: boolean;
  /** Stage label overrides for Space kickoff turns. */
  kickoffStatusLabels?: TaskStatusPillStageOverrides;
  /** Optional slot between AppRequests and Composer (normal Chat's ChatWakeupStrip). */
  beforeQueueSlot?: ReactNode;
  /** Stable CollapsibleSlot key for the status banner. */
  statusBannerSlotKey?: string;
  /** Additional focus nonce summed with `conversation.focusInputRequest`. */
  extraFocusRequest?: number;
  /**
   * The summed focus nonce the composer last handled, kept by the surface so
   * a remounted composer doesn't replay it (see `useComposerFocusRequest`).
   */
  appliedFocusRequest?: number;
  onFocusRequestApplied?: (request: number) => void;
  /** Reports the draft the composer's editor holds (`null` once unmounted). */
  onComposerDraftLoaded?: (draftKey: string | null) => void;
  /** Mounted inside a hidden overlay (turns off voice input while floating chat is closed). */
  inputHidden?: boolean;
  /** Show the right-edge turn outline minimap on wide containers with ≥3 turns (false for Floating Chat). */
  showMinimap?: boolean;
  /** Allow type-anywhere/paste-anywhere when focus is on document.body (true for full-page Chat, false for Space split). */
  allowBodyFocusRedirect?: boolean;
  /** Optional surface-specific recovery actions for failed turns. */
  onNewChat?: () => void;
  freshContextMode?: "new_chat" | "project" | "in_place";
  onRetryProjectCheckin?: () => void | Promise<unknown>;
  /** Optional surface-specific ChatInput affordances. */
  inputLeftAdornment?: ReactNode;
  /** Why the composer is locked while no agent is chosen (defaults to "create an agent"). */
  inputNoAgentPlaceholder?: string;
  inputContextItems?: MentionItem[];
  inputPageContext?: MentionItem | null;
  inputProjects?: Project[];
  inputProjectId?: string | null;
  onInputProjectChange?: (projectId: string | null) => void;
  inputProjectContextUnsupported?: boolean;
  inputIsProjectUpdating?: boolean;
}

/**
 * Shared headerless conversation stage used by full-page Chat, floating Chat,
 * and Space left main chat.
 *
 * Single source of truth across all three surfaces for:
 * - Message feed + incremental streaming + temporal WorkLog + inline dashed queue
 * - Right-edge turn outline minimap (wide panes with ≥3 turns)
 * - 0ms optimistic send + live-end stick-to-bottom + session scroll/fold memory
 * - Type-anywhere / Paste-anywhere / single Esc stop / Alt+ArrowUp / ArrowUp history / PageUp-Down
 * - Selection annotations + enlarged image direct reply + status banners + AppRequests
 */
export function ChatConversationBody({
  conversation,
  emptyState,
  unmountMessagesWhenInactive = false,
  onMessagesReady,
  enterTransition = null,
  listHeader,
  hideWakeupCards,
  hideActiveWakeupCards,
  kickoffStatusLabels,
  beforeQueueSlot,
  statusBannerSlotKey = "chat-status-banner",
  extraFocusRequest = 0,
  appliedFocusRequest = 0,
  onFocusRequestApplied,
  onComposerDraftLoaded,
  inputHidden = false,
  showMinimap = true,
  allowBodyFocusRedirect = false,
  onNewChat,
  freshContextMode,
  onRetryProjectCheckin,
  inputLeftAdornment,
  inputNoAgentPlaceholder,
  inputContextItems,
  inputPageContext,
  inputProjects,
  inputProjectId,
  onInputProjectChange,
  inputProjectContextUnsupported,
  inputIsProjectUpdating,
}: ChatConversationBodyProps) {
  const {
    sessionId,
    agent,
    isActive,
    canSend,
    pendingTask,
    pendingTaskLoading,
    pendingTaskId,
    availability,
    statusBannerKind,
    messages = EMPTY_MESSAGES,
    visibleMessages = EMPTY_MESSAGES,
    optimisticMessages = EMPTY_MESSAGES,
    showSkeleton = false,
    hasMessages = false,
    hasOlderMessages = false,
    isFetchingOlderMessages = false,
    fetchOlderMessages,
    messagePagesSource,
    wakeups,
    handleSend,
    handleStop,
    insertIntoDraft,
  } = conversation;

  const stageRef = useRef<HTMLDivElement>(null);
  const scrollHandleRef = useRef<ChatMessageListScrollHandle | null>(null);
  const isMessagesVisible = unmountMessagesWhenInactive ? isActive : true;
  const [windowMessagesSource, setWindowMessagesSource] =
    useState<ChatAnnotationPagesSource | null>(null);
  const [windowPromptHistory, setWindowPromptHistory] = useState<string[]>(EMPTY_PROMPTS);
  const [inlineEditRequest, setInlineEditRequest] = useState<{
    taskId: string;
    nonce: number;
  } | null>(null);

  const { t } = useT("chat");
  const { data: quickActionsPending = null } = useQuery(
    chatQuickActionsPendingOptions(sessionId ?? ""),
  );
  useQuickActionsPendingTimeout(sessionId, quickActionsPending);
  useQuickActionsFailureToast(sessionId);
  const regenerateQuickActions = useRegenerateChatQuickActions();
  const retryChatWakeup = useRetryChatWakeup();

  const handleRetryWakeup = useCallback(
    async (wakeupId: string) => {
      if (!sessionId) return;
      try {
        await retryChatWakeup.mutateAsync({ sessionId, wakeupId });
      } catch {
        toast.error(t(($) => $.wakeup.retry_failed));
      }
    },
    [retryChatWakeup, sessionId, t],
  );

  const messagePages = unmountMessagesWhenInactive ? windowMessagesSource : messagePagesSource;
  const annotations = useChatAnnotationsFromPages({
    sessionId,
    agentName: agent?.name,
    enabled: canSend && isMessagesVisible,
    messagePages,
  });
  const quote = useChatQuote({
    enabled: useAppShell()?.workspaceV1 ?? false,
    canQuote: canSend,
    sessionId,
    agentName: agent?.name,
    messagePages,
    revealRef: annotations.revealSourceRef,
    inputRef: conversation.inputRef,
  });

  const imageReply = useImageReply();
  const imageReplyValue = useMemo(
    () =>
      agent && canSend && isMessagesVisible
        ? { ...imageReply, agent: agent.name }
        : null,
    [agent, canSend, imageReply, isMessagesVisible],
  );

  const quickActionsDisabled = Boolean(pendingTaskId) || !canSend;
  const quickActionsPendingMessageId = quickActionsPending?.message_id ?? null;
  const handleRegenerateQuickActions = useCallback(
    (message: ChatMessage) =>
      sessionId
        ? regenerateQuickActions.mutateAsync({ sessionId, messageId: message.id })
        : undefined,
    [regenerateQuickActions, sessionId],
  );

  const isKickoffTurn = isProjectKickoffTurn(
    messages,
    visibleMessages,
    pendingTaskId,
    Boolean(kickoffStatusLabels),
  );

  const directPromptHistory = useMemo(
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
  const promptHistory = unmountMessagesWhenInactive
    ? windowPromptHistory
    : directPromptHistory;

  const handleEditLatestQueued = useCallback(() => {
    const list = conversation.displayQueuedTasks;
    for (let i = list.length - 1; i >= 0; i--) {
      const task = list[i]!;
      if (!task.wakeup_id && !task.task_id.startsWith("optimistic:")) {
        setInlineEditRequest((prev) => ({
          taskId: task.task_id,
          nonce: (prev?.nonce ?? 0) + 1,
        }));
        return;
      }
    }
  }, [conversation.displayQueuedTasks]);

  const handlePageScroll = useCallback(
    (direction: "up" | "down") => scrollHandleRef.current?.pageScroll(direction) ?? false,
    [],
  );

  const handleResendMessage = useCallback(
    (message: ChatMessage) => {
      const quotedMessage = quote?.onQuote ? message.quoted_message : undefined;
      const resendMessageId = message.attachments?.length ? message.id : undefined;
      return quotedMessage || resendMessageId
        ? handleSend(message.content, undefined, undefined, message.attachments, {
            quotedMessage: quotedMessage ?? undefined,
            resendMessageId,
          })
        : handleSend(message.content);
    },
    [handleSend, quote?.onQuote],
  );

  useChatFocusRedirect({
    active: isActive && !inputHidden,
    canType: canSend && !conversation.inputDisabled && !conversation.inputNoAgent,
    allowBodyTarget: allowBodyFocusRedirect,
    containerRef: stageRef,
    inputRef: conversation.inputRef,
    canStop: Boolean(conversation.isRunning || conversation.canStopInFlightSend),
    onStop: handleStop,
    onEditLatestQueued:
      conversation.displayQueuedTasks.length > 0 ? handleEditLatestQueued : undefined,
  });

  const inlineQueue = useMemo<InlineChatQueueProps>(
    () => ({
      tasks: conversation.displayQueuedTasks,
      wakeups,
      headStatus: pendingTask?.status,
      editingTaskId: conversation.editingQueuedTaskId,
      restoring: conversation.isRestoringQueuedEdit,
      sendNowDisabled: conversation.isAgentAccessRevoked,
      inlineEditRequest,
      onSendNow: conversation.handleSendQueuedTaskNow,
      onEdit: conversation.handleEditQueuedTask,
      onUpdate: conversation.handleUpdateQueuedTask,
      onMove: conversation.handleMoveQueuedTask,
      onRemove: conversation.handleRemoveQueuedTask,
      onClear: conversation.handleClearQueuedTasks,
    }),
    [
      conversation.displayQueuedTasks,
      conversation.editingQueuedTaskId,
      conversation.handleClearQueuedTasks,
      conversation.handleEditQueuedTask,
      conversation.handleMoveQueuedTask,
      conversation.handleRemoveQueuedTask,
      conversation.handleSendQueuedTaskNow,
      conversation.handleUpdateQueuedTask,
      conversation.isAgentAccessRevoked,
      conversation.isRestoringQueuedEdit,
      inlineEditRequest,
      pendingTask?.status,
      wakeups,
    ],
  );

  const statusBanner = (
    <ChatStatusBanner
      kind={statusBannerKind}
      agentId={agent?.id}
      agentName={agent?.name}
      canEditAgent={conversation.canEditAgent}
    />
  );

  const focusRequest = pendingFocusRequest(
    conversation.focusInputRequest + extraFocusRequest,
    appliedFocusRequest,
  );

  // Keep the same ChatMessageList instance mounted when a brand-new chat
  // (`null`) receives its newly created server sessionId while optimistic
  // messages are already on screen, preventing a blank remount flash.
  const stableListKeyRef = useRef<{ sessionId: string | null; key: string }>({
    sessionId,
    key: sessionId ?? "__new__",
  });
  if (stableListKeyRef.current.sessionId !== sessionId) {
    const promotedFromNew =
      stableListKeyRef.current.sessionId === null &&
      sessionId !== null &&
      hasMessages;
    stableListKeyRef.current = {
      sessionId,
      key: promotedFromNew ? stableListKeyRef.current.key : (sessionId ?? "__new__"),
    };
  }
  const messageListKey = stableListKeyRef.current.key;

  return (
    <ChatQuoteContext value={quote}>
    <ImageReplyContext value={imageReplyValue}>
      <div ref={stageRef} className="relative flex min-h-0 flex-1 flex-col">
        {unmountMessagesWhenInactive ? (
          <AnimatePresence initial={false}>
            {isActive && (
              <ChatWindowMessages
                sessionId={sessionId}
                pendingTask={pendingTask}
                pendingTaskLoading={pendingTaskLoading}
                availability={availability}
                optimisticMessages={optimisticMessages}
                optimisticBaselineById={conversation.optimisticBaselineById}
                wakeups={wakeups}
                onQuickAction={(action) => handleSend(action.prompt)}
                onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
                quickActionsDisabled={quickActionsDisabled}
                onRegenerateQuickActions={handleRegenerateQuickActions}
                quickActionsPendingMessageId={quickActionsPendingMessageId}
                onReady={onMessagesReady}
                onMessagesSourceChange={setWindowMessagesSource}
                onPromptHistoryChange={setWindowPromptHistory}
                annotations={annotations}
                hideWakeupCards={hideWakeupCards}
                hideActiveWakeupCards={hideActiveWakeupCards}
                listHeader={listHeader}
                kickoffStatusLabels={kickoffStatusLabels}
                queue={inlineQueue}
                onResendMessage={handleResendMessage}
                agentId={agent?.id}
                onNewChat={onNewChat}
                freshContextMode={freshContextMode}
                onRetryWakeup={sessionId ? handleRetryWakeup : undefined}
                onRetryProjectCheckin={onRetryProjectCheckin}
                sendScrollNonce={conversation.sendScrollNonce}
                scrollHandleRef={scrollHandleRef}
                showMinimap={showMinimap}
              >
                {emptyState}
              </ChatWindowMessages>
            )}
          </AnimatePresence>
        ) : showSkeleton ? (
          <ChatMessageSkeleton />
        ) : hasMessages ? (
          <ChatMessageList
            key={messageListKey}
            revealKey={sessionId}
            enterTransition={enterTransition}
            messages={messages}
            pendingTask={pendingTask}
            availability={availability}
            hasOlderMessages={hasOlderMessages}
            isFetchingOlderMessages={isFetchingOlderMessages}
            onLoadOlderMessages={() => void fetchOlderMessages?.()}
            onQuickAction={(action) => handleSend(action.prompt)}
            onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
            quickActionsDisabled={quickActionsDisabled}
            onRegenerateQuickActions={handleRegenerateQuickActions}
            quickActionsPendingMessageId={quickActionsPendingMessageId}
            annotations={annotations}
            wakeups={wakeups}
            hideWakeupCards={hideWakeupCards}
            hideActiveWakeupCards={hideActiveWakeupCards}
            listHeader={listHeader}
            statusPillLabelOverrides={isKickoffTurn ? kickoffStatusLabels : undefined}
            queue={inlineQueue}
            onResendMessage={handleResendMessage}
            agentId={agent?.id}
            onNewChat={onNewChat}
            freshContextMode={freshContextMode}
            onRetryWakeup={sessionId ? handleRetryWakeup : undefined}
            onRetryProjectCheckin={onRetryProjectCheckin}
            sendScrollNonce={conversation.sendScrollNonce}
            scrollHandleRef={scrollHandleRef}
            showMinimap={showMinimap}
          />
        ) : (
          emptyState
        )}

        <CollapsibleSlot slotKey={statusBannerSlotKey} visible={statusBannerKind !== null}>
          {statusBanner}
        </CollapsibleSlot>

        <ChatAppRequests sessionId={sessionId} />

        {beforeQueueSlot}

        <ReplyComposer reply={imageReply}>
          <ChatInput
            ref={conversation.inputRef}
            hidden={inputHidden}
            optimisticClear
            promptHistory={promptHistory}
            onPageScroll={handlePageScroll}
            onSend={async (content, attachmentIds, commitInput, attachments, options) => {
              const close = imageReply.dismiss.current;
              // Quoting while reading history stays put; at the live end it
              // follows the reply like any other send.
              const keepReadingPosition =
                options?.keepReadingPosition && scrollHandleRef.current?.isAtLiveEnd() === false;
              const accepted = await handleSend(content, attachmentIds, commitInput, attachments, {
                ...options,
                keepReadingPosition,
              });
              if (accepted) close?.();
              return accepted;
            }}
            restoreDraftRequest={conversation.restoreDraftRequest}
            restoreDeferredMessage={conversation.restoreDeferredMessage}
            onRestoreDraftApplied={conversation.handleRestoreDraftApplied}
            conversationStarterRequest={conversation.conversationStarterRequest}
            onConversationStarterApplied={conversation.handleConversationStarterApplied}
            draftInsertRequest={conversation.draftInsertRequest}
            onDraftInsertApplied={conversation.handleDraftInsertApplied}
            uploadEnabled={conversation.uploadEnabled}
            onStop={handleStop}
            isRunning={conversation.isRunning}
            canStopSubmitting={conversation.canStopInFlightSend}
            allowSubmitWhileRunning={conversation.allowSubmitWhileRunning}
            canSteerWhileRunning={conversation.canSteerWhileRunning}
            hasOrderedFollowUps={conversation.hasOrderedFollowUps}
            disabled={conversation.inputDisabled}
            noAgent={conversation.inputNoAgent}
            noAgentPlaceholder={inputNoAgentPlaceholder}
            agentArchived={conversation.isAgentArchived}
            projectArchived={conversation.isProjectArchived}
            agentAccessRevoked={conversation.isAgentAccessRevoked}
            agentRuntimeRequired={statusBannerKind === "runtime_required"}
            canEditAgent={conversation.canEditAgent}
            permissionPending={Boolean(
              conversation.isPermissionPending &&
                !conversation.isReadOnly &&
                !conversation.isAgentArchived,
            )}
            agentName={agent?.name}
            slashSkills={conversation.slashSkills}
            leftAdornment={inputLeftAdornment}
            contextItems={inputContextItems}
            pageContext={inputPageContext}
            projects={inputProjects}
            projectId={inputProjectId}
            onProjectChange={onInputProjectChange}
            projectContextUnsupported={inputProjectContextUnsupported}
            isProjectUpdating={inputIsProjectUpdating}
            focusRequest={focusRequest}
            onFocusRequestApplied={onFocusRequestApplied}
            onDraftLoaded={onComposerDraftLoaded}
            draftKeyOverride={conversation.draftKeyOverride}
            editorKeyOverride={conversation.editorKeyOverride}
            chatSessionId={sessionId}
            annotations={annotations}
          />
        </ReplyComposer>
      </div>
    </ImageReplyContext>
    </ChatQuoteContext>
  );
}
