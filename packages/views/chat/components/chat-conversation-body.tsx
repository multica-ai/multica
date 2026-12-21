"use client";

import { useMemo, useState, type ReactNode } from "react";
import { AnimatePresence } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { chatQuickActionsPendingOptions } from "@multica/core/chat/queries";
import { useRegenerateChatQuickActions } from "@multica/core/chat/mutations";
import { useQuickActionsPendingTimeout } from "@multica/core/chat/use-quick-actions-pending-timeout";
import type { ChatMessage, Project } from "@multica/core/types";
import type { MentionItem } from "../../editor/extensions/mention-suggestion";
import { ImageReplyContext, ReplyComposer, useImageReply } from "../../editor/image-reply";
import { ChatAppRequests } from "../../common/app-requests";
import { AgentAccessRevokedBanner } from "./agent-access-revoked-banner";
import { ArchivedAgentBanner } from "./archived-agent-banner";
import { ChatInput } from "./chat-input";
import {
  ChatMessageList,
  ChatMessageSkeleton,
  type ChatMessageEnterTransition,
} from "./chat-message-list";
import { ChatQueue } from "./chat-queue";
import { ChatWindowMessages } from "./chat-window-messages";
import { CollapsibleSlot } from "./collapsible-slot";
import { NoAgentBanner } from "./no-agent-banner";
import { OfflineBanner } from "./offline-banner";
import { RuntimeRequiredBanner } from "./runtime-required-banner";
import type { TaskStatusPillStageOverrides } from "./task-status-pill";
import {
  useChatAnnotationsFromPages,
  type ChatAnnotationPagesSource,
} from "./use-chat-annotations";
import {
  isProjectKickoffTurn,
  type ChatConversationStageInput,
  type ChatStatusBannerKind,
} from "./use-chat-conversation";
import { useQuickActionsFailureToast } from "./use-quick-actions-failure-toast";

const EMPTY_MESSAGES: ChatMessage[] = [];

function ChatStatusBanner({
  kind,
  agentId,
  agentName,
}: {
  kind: ChatStatusBannerKind;
  agentId?: string;
  agentName?: string;
}) {
  switch (kind) {
    case "access_revoked":
      return <AgentAccessRevokedBanner agentName={agentName} />;
    case "no_agent":
      return <NoAgentBanner />;
    case "agent_archived":
      return <ArchivedAgentBanner agentName={agentName} />;
    case "runtime_required":
      return agentId ? (
        <RuntimeRequiredBanner agentId={agentId} agentName={agentName} />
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
  /** Stage label overrides for Space kickoff turns. */
  kickoffStatusLabels?: TaskStatusPillStageOverrides;
  /** Optional slot between AppRequests and ChatQueue (normal Chat's ChatWakeupStrip). */
  beforeQueueSlot?: ReactNode;
  /** Stable CollapsibleSlot key for the status banner. */
  statusBannerSlotKey?: string;
  /** Additional focus nonce summed with `conversation.focusInputRequest`. */
  extraFocusRequest?: number;
  /** Mounted inside a hidden overlay (turns off voice input while floating chat is closed). */
  inputHidden?: boolean;
  /** Optional surface-specific ChatInput affordances. */
  inputLeftAdornment?: ReactNode;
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
 * Renders the vertical conversation stack directly inside the caller's flex
 * `@container` (no extra wrapper DOM node) so all three surfaces share one
 * source of truth for:
 * - Message feed + quick-action lifecycle + selection annotations
 * - Enlarged image direct reply (scoped strictly to this conversation stage)
 * - Status banner priority + AppRequests + optional middle slot
 * - Queue strip with non-destructive edit lock
 * - Composer with unified send/stop/queue/draft-restore wiring
 */
export function ChatConversationBody({
  conversation,
  emptyState,
  unmountMessagesWhenInactive = false,
  onMessagesReady,
  enterTransition = null,
  listHeader,
  hideWakeupCards,
  kickoffStatusLabels,
  beforeQueueSlot,
  statusBannerSlotKey = "chat-status-banner",
  extraFocusRequest = 0,
  inputHidden = false,
  inputLeftAdornment,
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
    showSkeleton = false,
    hasMessages = false,
    firstItemIndex = 0,
    hasOlderMessages = false,
    isFetchingOlderMessages = false,
    fetchOlderMessages,
    messagePagesSource,
    wakeups,
    handleSend,
    insertIntoDraft,
  } = conversation;

  const isMessagesVisible = unmountMessagesWhenInactive ? isActive : true;
  const [windowMessagesSource, setWindowMessagesSource] =
    useState<ChatAnnotationPagesSource | null>(null);

  const { data: quickActionsPending = null } = useQuery(
    chatQuickActionsPendingOptions(sessionId ?? ""),
  );
  useQuickActionsPendingTimeout(sessionId, quickActionsPending);
  useQuickActionsFailureToast(sessionId);
  const regenerateQuickActions = useRegenerateChatQuickActions();

  const annotations = useChatAnnotationsFromPages({
    sessionId,
    agentName: agent?.name,
    enabled: canSend && isMessagesVisible,
    messagePages: unmountMessagesWhenInactive
      ? windowMessagesSource
      : messagePagesSource,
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
  const handleRegenerateQuickActions = (message: ChatMessage) =>
    sessionId
      ? regenerateQuickActions.mutateAsync({ sessionId, messageId: message.id })
      : undefined;

  const isKickoffTurn = isProjectKickoffTurn(
    messages,
    visibleMessages,
    pendingTaskId,
    Boolean(kickoffStatusLabels),
  );

  const statusBanner = (
    <ChatStatusBanner
      kind={statusBannerKind}
      agentId={agent?.id}
      agentName={agent?.name}
    />
  );

  const focusRequest = conversation.focusInputRequest + extraFocusRequest;

  return (
    <ImageReplyContext value={imageReplyValue}>
      {unmountMessagesWhenInactive ? (
        <AnimatePresence initial={false}>
          {isActive && (
            <ChatWindowMessages
              sessionId={sessionId}
              pendingTask={pendingTask}
              pendingTaskLoading={pendingTaskLoading}
              availability={availability}
              wakeups={wakeups}
              onQuickAction={(action) => handleSend(action.prompt)}
              onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
              quickActionsDisabled={quickActionsDisabled}
              onRegenerateQuickActions={handleRegenerateQuickActions}
              quickActionsPendingMessageId={quickActionsPendingMessageId}
              onReady={onMessagesReady}
              onMessagesSourceChange={setWindowMessagesSource}
              annotations={annotations}
              hideWakeupCards={hideWakeupCards}
              listHeader={listHeader}
              kickoffStatusLabels={kickoffStatusLabels}
            >
              {emptyState}
            </ChatWindowMessages>
          )}
        </AnimatePresence>
      ) : showSkeleton ? (
        <ChatMessageSkeleton />
      ) : hasMessages ? (
        <ChatMessageList
          key={sessionId}
          revealKey={sessionId}
          enterTransition={enterTransition}
          messages={messages}
          pendingTask={pendingTask}
          availability={availability}
          firstItemIndex={firstItemIndex}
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
          listHeader={listHeader}
          statusPillLabelOverrides={isKickoffTurn ? kickoffStatusLabels : undefined}
        />
      ) : (
        emptyState
      )}

      <CollapsibleSlot slotKey={statusBannerSlotKey} visible={statusBannerKind !== null}>
        {statusBanner}
      </CollapsibleSlot>

      <ChatAppRequests sessionId={sessionId} />

      {beforeQueueSlot}

      <ChatQueue
        tasks={conversation.displayQueuedTasks}
        nativeSteer={conversation.nativeSteer}
        restoring={conversation.isRestoringQueuedEdit}
        wakeups={wakeups}
        headStatus={pendingTask?.status}
        onSendNow={conversation.handleSendQueuedTaskNow}
        sendNowDisabled={conversation.isAgentAccessRevoked}
        onEdit={conversation.handleEditQueuedTask}
        onRemove={conversation.handleRemoveQueuedTask}
        onClear={conversation.handleClearQueuedTasks}
      />

      <ReplyComposer reply={imageReply}>
        <ChatInput
          ref={conversation.inputRef}
          hidden={inputHidden}
          onSend={async (...args) => {
            const close = imageReply.dismiss.current;
            const accepted = await handleSend(...args);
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
          onStop={conversation.handleStop}
          isRunning={conversation.isRunning}
          canStopSubmitting={conversation.canStopInFlightSend}
          allowSubmitWhileRunning={conversation.allowSubmitWhileRunning}
          canSteerWhileRunning={conversation.canSteerWhileRunning}
          hasOrderedFollowUps={conversation.hasOrderedFollowUps}
          disabled={conversation.inputDisabled}
          noAgent={conversation.inputNoAgent}
          agentArchived={conversation.isAgentArchived}
          agentAccessRevoked={conversation.isAgentAccessRevoked}
          agentRuntimeRequired={conversation.isAgentRuntimeRequired}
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
          draftKeyOverride={conversation.draftKeyOverride}
          editorKeyOverride={conversation.editorKeyOverride}
          annotations={annotations}
        />
      </ReplyComposer>
    </ImageReplyContext>
  );
}
