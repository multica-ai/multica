"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode, type Ref } from "react";
import { useIsPresent } from "motion/react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { MoreHorizontal, PanelRight, Sparkles } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { toast } from "sonner";
import { api, dispatchReasonCode } from "@multica/core/api";
import {
  isAgentRuntimeBound,
  useAgentPresenceDetail,
} from "@multica/core/agents";
import { isSlashPickableSkill } from "@multica/core/agents/slash-skills";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import {
  chatKeys,
  chatQuickActionsPendingOptions,
  pendingChatTaskOptions,
  usePendingChatTurnPolling,
} from "@multica/core/chat/queries";
import { upsertChatMessageToCaches } from "@multica/core/chat/message-cache";
import { useQuickActionsPendingTimeout } from "@multica/core/chat/use-quick-actions-pending-timeout";
import type { Attachment, ChatDraftRestore, ChatMessage, ChatQueuedTask, ChatSendOptions, Project } from "@multica/core/types";
import { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { CHAT_COLUMN, CHAT_GUTTER } from "../../chat/components/chat-column";
import { hasOrderedFollowUps } from "@multica/core/chat/pending";
import { ChatInput, type ChatInputHandle } from "../../chat/components/chat-input";
import { useChatDraftRestore } from "../../chat/components/use-chat-draft-restore";
import { useAppForeground } from "../../common/use-app-foreground";
import { ChatQueue } from "../../chat/components/chat-queue";
import { useChatWakeups } from "../../chat/components/chat-wakeups";
import { CollapsibleSlot } from "../../chat/components/collapsible-slot";
import { OfflineBanner } from "../../chat/components/offline-banner";
import { ArchivedAgentBanner } from "../../chat/components/archived-agent-banner";
import { RuntimeRequiredBanner } from "../../chat/components/runtime-required-banner";
import { useChatContextItems } from "../../chat/components/use-chat-context-items";
import { useChatTaskActions } from "../../chat/components/use-chat-task-actions";
import { useQuickActionsFailureToast } from "../../chat/components/use-quick-actions-failure-toast";
import { seedAcceptedPendingTask } from "../../chat/components/use-chat-controller";
import { ActorAvatar } from "../../common/actor-avatar";
import { ChatAppRequests } from "../../common/app-requests";
import { useT } from "../../i18n";
import { usePageHeaderTitleBar } from "../../layout/page-header";
import { ProjectIcon } from "./project-icon";
import { ProjectWakeupControl } from "./project-wakeup-control";
import { ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
import { cn } from "@multica/ui/lib/utils";

interface ProjectWorkbenchChatProps {
  project: Project;
  sessionId: string;
  onSwapLeadAgent: (agentId: string) => void;
  /** Compact status signature of project issues so active wakeup progress refreshes live. */
  projectIssueStatusKey?: string;
  swappingLead?: boolean;
  menu?: ReactNode;
  visible?: boolean;
  rightPanelOpen?: boolean;
  toggleRef?: Ref<HTMLButtonElement>;
  onToggleRightPanel?: () => void;
}

/**
 * Permanent conversation-start header anchored at the very top of a Project's
 * main chat (Option 1, MUL-11612). Shared verbatim between the live list header
 * and the offline/skipped static fallback so nothing shifts or disappears when
 * the first message arrives.
 */
function ProjectConversationHeader({
  project,
  leadAgentId,
  leadAgentName,
  mode,
}: {
  project: Project;
  leadAgentId: string | null;
  leadAgentName: string | null;
  mode: "active" | "offline" | "static";
}) {
  const { t } = useT("projects");

  return (
    <div
      data-testid="project-conversation-origin"
      className="mb-4 border-b border-border/60 pt-2 pb-5"
    >
      <div>
        {leadAgentId ? (
          <ActorAvatar
            actorType="agent"
            actorId={leadAgentId}
            size="lg"
            showStatusDot={false}
            enableHoverCard={false}
            profileLink={false}
          />
        ) : (
          <div className="flex size-9 items-center justify-center rounded-xl border border-border bg-surface text-foreground">
            {project.icon ? (
              <ProjectIcon project={project} size="md" />
            ) : (
              <Sparkles className="size-4 text-muted-foreground" />
            )}
          </div>
        )}
      </div>

      <h1 className="mt-3 text-title-sm font-semibold tracking-tight text-foreground">
        {project.title}
      </h1>

      <div className="mt-1.5 space-y-0.5 text-caption leading-relaxed text-muted-foreground">
        {leadAgentName ? (
          mode === "offline" ? (
            <p>
              {t(($) => $.workbench.chat_origin_prefix)}{" "}
              <span className="font-medium text-foreground">{leadAgentName}</span>{" "}
              {t(($) => $.workbench.chat_origin_offline_suffix)}
            </p>
          ) : mode === "static" ? (
            <p>
              {t(($) => $.workbench.chat_origin_prefix)}{" "}
              <span className="font-medium text-foreground">{leadAgentName}</span>{" "}
              {t(($) => $.workbench.chat_origin_static_suffix)}
            </p>
          ) : (
            <>
              <p>
                {t(($) => $.workbench.chat_origin_prefix)}{" "}
                <span className="font-medium text-foreground">{leadAgentName}</span>{" "}
                {t(($) => $.workbench.chat_origin_active_suffix)}
              </p>
              <p>{t(($) => $.workbench.adopt_private_note)}</p>
            </>
          )
        ) : (
          <p>{t(($) => $.workbench.chat_origin_no_lead)}</p>
        )}
      </div>
    </div>
  );
}

/**
 * Left pane of the dual-pane Project workbench (MUL-11612):
 * 1:1 conversation with the Project's Lead Agent built directly on Multica's
 * shared ChatWindowMessages, ChatQueue, and ChatInput components (rich
 * multiline editor, attachments, @mentions, /skills, streaming tool timeline,
 * follow-up queues) while isolating its draft and session identity from the
 * global Agent Chat surface.
 */
export function ProjectWorkbenchChat({
  project,
  sessionId,
  onSwapLeadAgent,
  projectIssueStatusKey,
  swappingLead = false,
  menu,
  visible = true,
  rightPanelOpen = true,
  toggleRef,
  onToggleRightPanel,
}: ProjectWorkbenchChatProps) {
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const { t } = useT("projects");
  const { t: chat } = useT("chat");
  const titleBar = usePageHeaderTitleBar();
  const headerRef = useRef<HTMLElement>(null);
  const [focusRequest, setFocusRequest] = useState(0);

  const [conversationStarterRequest, setConversationStarterRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const [draftInsertRequest, setDraftInsertRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const draftKey = `project-workbench:${project.id}`;
  const foreground = useAppForeground();
  const present = useIsPresent();
  const inputRef = useRef<ChatInputHandle>(null);
  // Only an in-flight cancellation owns a queue row. A confirmed restore can
  // wait in the composer indefinitely without blocking the rest of the queue.
  const [queueEdit, setQueueEdit] = useState<{ task: ChatQueuedTask } | { restore: ChatDraftRestore } | null>(null);
  const editing = queueEdit && "task" in queueEdit ? queueEdit.task : null;
  const confirmed = queueEdit && "restore" in queueEdit ? queueEdit.restore : undefined;
  const restoringEdit = editing?.message_id ?? confirmed?.id;
  const { restoreDraftRequest, enqueueLocalRestore, handleRestoreDraftApplied } =
    useChatDraftRestore(sessionId, visible && present && foreground && !project.archived_at, confirmed);

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const leadAgent = useMemo(
    () => agents.find((a) => a.id === project.lead_agent_id) ?? null,
    [agents, project.lead_agent_id],
  );
  const isAgentArchived = Boolean(leadAgent?.archived_at);
  const runtimeBound = leadAgent ? isAgentRuntimeBound(leadAgent) : false;
  const presence = useAgentPresenceDetail(wsId, leadAgent?.id);
  const availability = presence === "loading" ? undefined : presence.availability;

  const slashSkills = useMemo(
    () => (leadAgent?.skills ?? []).filter(isSlashPickableSkill),
    [leadAgent?.skills],
  );

  const pendingQuery = useQuery(pendingChatTaskOptions(sessionId));
  const pendingTask = pendingQuery.data ?? null;
  const pendingTaskId = pendingTask?.task_id ?? null;
  const isRunning =
    pendingTaskId != null &&
    (pendingTask?.status === "queued" ||
      pendingTask?.status === "dispatched" ||
      pendingTask?.status === "running" ||
      pendingTask?.status === "waiting_local_directory");

  usePendingChatTurnPolling(wsId, sessionId, isRunning ? pendingTaskId : null);
  const hasOverview = Boolean(project.description?.trim());
  // A recently disconnected runtime is "unstable" in presence, but the
  // online-only opening turn is already skipped. A bound Lead can take mail.
  const isLeadOffline = availability === "offline" || availability === "unstable";
  const kickoffStatusLabels = useMemo(
    () =>
      leadAgent
        ? {
            waiting: t(($) => $.workbench.kickoff_waiting, { name: leadAgent.name }),
            thinking: hasOverview
              ? t(($) => $.workbench.kickoff_preparing_first)
              : t(($) => $.workbench.kickoff_preparing_intro),
          }
        : undefined,
    [hasOverview, leadAgent, t],
  );
  const starters = useMemo(
    () => [
      t(($) => $.workbench.starter_plan),
      t(($) => $.workbench.starter_review),
    ],
    [t],
  );

  const { data: quickActionsPending = null } = useQuery(
    chatQuickActionsPendingOptions(sessionId),
  );
  useQuickActionsPendingTimeout(sessionId || null, quickActionsPending);
  useQuickActionsFailureToast(sessionId || null);

  const prevLeadAgentIdRef = useRef(project.lead_agent_id);
  useEffect(() => {
    if (prevLeadAgentIdRef.current === project.lead_agent_id) return;
    prevLeadAgentIdRef.current = project.lead_agent_id;
    if (!sessionId) return;
    void qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
    void qc.invalidateQueries({ queryKey: chatKeys.draftRestores(sessionId) });
    void qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
    void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
  }, [project.lead_agent_id, qc, sessionId]);

  const workbenchRestoreDraftRequest = useMemo(
    () =>
      restoreDraftRequest?.sessionId === sessionId
        ? { ...restoreDraftRequest, sessionId: draftKey }
        : null,
    [draftKey, restoreDraftRequest, sessionId],
  );

  const wakeups = useChatWakeups(sessionId || null);
  const hasActiveWakeup = Boolean(sessionId) && wakeups.some((w) => w.status === "active");
  const prevStatusKeyRef = useRef(projectIssueStatusKey);
  useEffect(() => {
    if (prevStatusKeyRef.current === projectIssueStatusKey) return;
    prevStatusKeyRef.current = projectIssueStatusKey;
    if (hasActiveWakeup && sessionId) {
      void qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
    }
  }, [hasActiveWakeup, projectIssueStatusKey, qc, sessionId]);
  const contextItems = useChatContextItems(wsId);
  // Kickoff and automated project check-ins never enter queued_tasks; filter
  // by message_kind too so system/wakeup turns can never be edited or cleared
  // alongside human follow-ups.
  const queuedTasks = (pendingTask?.queued_tasks ?? []).filter(
    (task) =>
      task.message_id &&
      !task.wakeup_id &&
      (!task.message_kind || task.message_kind === "message"),
  );

  const insertIntoDraft = useCallback((content: string) => {
    setDraftInsertRequest((prev) => ({ id: (prev?.id ?? 0) + 1, content }));
  }, []);

  const triggerStarter = useCallback((content: string) => {
    setConversationStarterRequest((prev) => ({ id: (prev?.id ?? 0) + 1, content }));
  }, []);

  const {
    cancelChatTask,
    handleSendQueuedTaskNow,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
  } = useChatTaskActions(sessionId || null, enqueueLocalRestore);

  const editQueuedTask = async (taskId: string) => {
    const item = queuedTasks.find((task) => task.task_id === taskId);
    if (!item || editing) return;
    if (confirmed || restoreDraftRequest || !inputRef.current || inputRef.current.hasDraft()) {
      toast.info(t(($) => $.workbench.finish_draft));
      return;
    }
    setQueueEdit({ task: item });
    const result = await cancelChatTask(taskId, sessionId, {
      source: "queued-message-edit",
      restoreDraftToInput: true,
      queuedAction: "edit",
    });
    const restored = result?.cancelled_chat_message;
    if (!restored?.restore_to_input || restored.chat_session_id !== sessionId || restored.message_id !== item.message_id) {
      setQueueEdit(null);
      toast.error(chat(($) => $.queue.action_failed_toast));
      return;
    }
    // The realtime restore may already have won the race.
    setQueueEdit((current) => current && "task" in current && current.task.task_id === taskId ? {
      restore: {
        id: restored.message_id,
        chat_session_id: sessionId,
        content: restored.content,
        attachments: restored.attachments,
      },
    } : current);
  };

  const handleSend = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      commitInput?: (options?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void,
      draftAttachments: Attachment[] = [],
      options?: ChatSendOptions,
    ): Promise<boolean> => {
      if (!sessionId || !leadAgent) return false;
      if (isAgentArchived || !runtimeBound) return false;
      if (pendingTaskId && pendingTask?.supports_queue !== true) return false;

      let result;
      try {
        result = await api.sendChatMessage(sessionId, content, attachmentIds, {
          ...options,
          workspace: { workspaceId: wsId },
        });
      } catch (err) {
        const reason = dispatchReasonCode(err);
        toast.error(
          reason === "invocation_not_allowed"
            ? chat(($) => $.input.send_blocked_toast)
            : reason === "agent_runtime_required"
              ? chat(($) => $.input.runtime_required_toast)
              : err instanceof Error && err.message
                ? err.message
                : chat(($) => $.input.send_failed_toast),
        );
        return false;
      }

      const sent: ChatMessage = {
        id: result.message_id,
        chat_session_id: sessionId,
        role: "user",
        content,
        task_id: result.message_task_id ?? result.task_id,
        created_at: result.message_created_at ?? result.created_at,
        attachments: draftAttachments,
      };
      upsertChatMessageToCaches(qc, sessionId, sent, { seedIfMissing: true });
      if (result.steered !== true) {
        seedAcceptedPendingTask(qc, sessionId, {
          task_id: result.task_id,
          created_at: result.created_at,
          message_id: result.message_id,
          content,
          supports_queue: result.supports_queue,
          queued: result.queued,
          queue_after_task_id: result.queue_after_task_id,
        });
      }
      commitInput?.({ clearEditor: true });
      qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
      return true;
    },
    [
      chat,
      isAgentArchived,
      leadAgent,
      pendingTask?.supports_queue,
      pendingTaskId,
      qc,
      runtimeBound,
      sessionId,
      wsId,
    ],
  );

  const handleStop = useCallback(() => {
    if (!pendingTaskId || !sessionId) return;
    void cancelChatTask(pendingTaskId, sessionId, {
      restoreDraftToInput: false,
      source: "project-workbench-stop",
    });
  }, [cancelChatTask, pendingTaskId, sessionId]);

  const isArchived = Boolean(project.archived_at);
  const inputDisabled = isArchived || isAgentArchived || !leadAgent || !runtimeBound;
  const statusBanner = isAgentArchived ? (
    <ArchivedAgentBanner agentName={leadAgent?.name} />
  ) : !runtimeBound && leadAgent ? (
    <RuntimeRequiredBanner agentId={leadAgent.id} agentName={leadAgent.name} />
  ) : availability === "offline" || availability === "unstable" ? (
    <OfflineBanner agentName={leadAgent?.name} availability={availability} />
  ) : null;

  return (
    <section
      aria-label={chat(($) => $.empty_state.chat_with_named, { name: leadAgent?.name || t(($) => $.lead.agent) })}
      data-testid="project-workbench-chat"
      className="flex h-full min-h-0 min-w-0 flex-col bg-page-canvas @container"
    >
      {/* 48px Header — aligned pixel-for-pixel with PageHeader & IssueDetail peek */}
      <header
        ref={headerRef}
        className={cn(
          "flex h-12 shrink-0 items-center justify-between gap-1.5 border-b px-2.5 @min-[425px]:px-3 @min-[568px]:gap-2 @min-[568px]:px-4",
          titleBar.className,
        )}
        style={titleBar.style}
      >
        <div className="flex min-w-0 items-center gap-1.5 @min-[568px]:gap-2">
          <ProjectIcon project={project} size="md" className="shrink-0 text-muted-foreground" />
          <span className="truncate text-label font-medium text-foreground" title={project.title}>{project.title}</span>
          <ProjectWakeupControl
            key={sessionId}
            anchor={headerRef}
            project={project}
            sessionId={sessionId}
            wakeups={wakeups}
            onArrange={inputDisabled ? undefined : () => setFocusRequest((n) => n + 1)}
          />
        </div>

        <div className="flex shrink-0 items-center gap-0.5 @min-[568px]:gap-1">
          <ProjectWorkbenchLeadPicker
            leadAgentId={project.lead_agent_id}
            onSelect={onSwapLeadAgent}
            disabled={swappingLead || isArchived}
            variant="swap"
          />
          {menu && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <button
                    type="button"
                    aria-label={t(($) => $.page.row_menu)}
                    className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none"
                  >
                    <MoreHorizontal className="size-4" />
                  </button>
                }
              />
              <DropdownMenuContent align="end">{menu}</DropdownMenuContent>
            </DropdownMenu>
          )}
          {onToggleRightPanel && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant={rightPanelOpen ? "secondary" : "ghost"}
                    size="icon-sm"
                    ref={toggleRef}
                    data-testid="project-workbench-toggle-right-btn"
                    aria-label={t(($) => $.detail.sidebar_tooltip)}
                    aria-pressed={rightPanelOpen}
                    className={rightPanelOpen ? "" : "text-muted-foreground"}
                    onClick={onToggleRightPanel}
                  >
                    <PanelRight />
                  </Button>
                }
              />
              <TooltipContent side="bottom">
                {t(($) => $.detail.sidebar_tooltip)}
              </TooltipContent>
            </Tooltip>
          )}
        </div>
      </header>

      {/* Shared Multica Message Feed + Streaming Task Timeline */}
      <ChatWindowMessages
        sessionId={sessionId || null}
        pendingTask={pendingTask}
        pendingTaskLoading={pendingQuery.isLoading}
        availability={availability}
        hideWakeupCards
        listHeader={
          <ProjectConversationHeader
            project={project}
            leadAgentId={leadAgent?.id ?? null}
            leadAgentName={leadAgent?.name ?? null}
            mode="active"
          />
        }
        kickoffStatusLabels={kickoffStatusLabels}
        onQuickAction={(action) => void handleSend(action.prompt)}
        onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
        quickActionsDisabled={Boolean(pendingTaskId) || inputDisabled}
        quickActionsPendingMessageId={quickActionsPending?.message_id ?? null}
      >
        {/* State 5 fallback (Lead offline / kickoff skipped / empty static):
            reuses the exact same top conversation-start header so nothing jumps
            if the user starts typing, with starter prompts underneath. */}
        <div
          data-testid="project-workbench-empty-state"
          className={cn("flex min-h-0 flex-1 flex-col overflow-y-auto", CHAT_GUTTER)}
        >
          <div className={cn(CHAT_COLUMN, "pt-4 pb-8")}>
            <ProjectConversationHeader
              project={project}
              leadAgentId={leadAgent?.id ?? null}
              leadAgentName={leadAgent?.name ?? null}
              mode={isLeadOffline && !inputDisabled ? "offline" : "static"}
            />
            {!inputDisabled && (
              <div className="flex flex-col items-start gap-2">
                {starters.map((starter, idx) => (
                  <button
                    key={idx}
                    type="button"
                    data-testid={`project-chat-starter-${idx}`}
                    onClick={() => triggerStarter(starter)}
                    className="rounded-lg border border-border bg-surface px-3 py-1.5 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
                  >
                    {starter}
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      </ChatWindowMessages>

      <CollapsibleSlot slotKey="project-chat-status-banner" visible={statusBanner !== null}>
        {statusBanner}
      </CollapsibleSlot>

      <div className="px-4">
        <ChatAppRequests sessionId={sessionId || null} />
      </div>

      <ChatQueue
        tasks={editing && !queuedTasks.some((item) => item.task_id === editing.task_id)
          ? [editing, ...queuedTasks] : queuedTasks}
        restoring={!!editing}
        wakeups={wakeups}
        headStatus={pendingTask?.status}
        onSendNow={handleSendQueuedTaskNow}
        onEdit={editQueuedTask}
        onRemove={handleRemoveQueuedTask}
        onClear={async () => {
          if (queuedTasks.length === pendingTask?.queued_tasks?.length) {
            await handleClearQueuedTasks();
          } else {
            for (const item of queuedTasks) await handleRemoveQueuedTask(item.task_id);
          }
        }}
      />

      {/* Shared Multica ChatInput — rich multiline editor, attachments, @mentions, /skills */}
      <ChatInput
        ref={inputRef}
        focusRequest={focusRequest}
        onSend={handleSend}
        restoreDeferredMessage={restoringEdit && restoringEdit === restoreDraftRequest?.id
          ? t(($) => $.workbench.queued_edit_waiting)
          : undefined}
        restoreDraftRequest={workbenchRestoreDraftRequest}
        onRestoreDraftApplied={() => {
          handleRestoreDraftApplied();
          if (restoringEdit && restoreDraftRequest?.id === restoringEdit) {
            setQueueEdit(null);
            setFocusRequest((n) => n + 1);
          }
        }}
        conversationStarterRequest={conversationStarterRequest}
        onConversationStarterApplied={() => setConversationStarterRequest(null)}
        draftInsertRequest={draftInsertRequest}
        onDraftInsertApplied={() => setDraftInsertRequest(null)}
        uploadEnabled={!inputDisabled}
        onStop={handleStop}
        isRunning={Boolean(pendingTaskId)}
        allowSubmitWhileRunning={pendingTask?.supports_queue === true}
        canSteerWhileRunning={pendingTask?.can_supplement}
        hasOrderedFollowUps={hasOrderedFollowUps(pendingTask)}
        disabled={inputDisabled}
        noAgent={!leadAgent}
        agentArchived={isAgentArchived}
        agentRuntimeRequired={Boolean(leadAgent && !runtimeBound)}
        agentName={leadAgent?.name}
        slashSkills={slashSkills}
        contextItems={contextItems}
        draftKeyOverride={draftKey}
        editorKeyOverride={draftKey}
      />
    </section>
  );
}
