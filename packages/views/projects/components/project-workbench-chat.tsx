"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { MoreHorizontal, PanelRight, Sparkles } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { toast } from "sonner";
import { api, dispatchReasonCode } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import {
  isAgentRuntimeBound,
  useAgentPresenceDetail,
  type AgentAvailability,
} from "@multica/core/agents";
import { isSlashPickableSkill } from "@multica/core/agents/slash-skills";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import {
  chatKeys,
  chatQuickActionsPendingOptions,
  isTaskMessageTaskId,
  pendingChatTaskOptions,
  taskMessagesOptions,
  usePendingChatTurnPolling,
} from "@multica/core/chat/queries";
import { upsertChatMessageToCaches } from "@multica/core/chat/message-cache";
import { useQuickActionsPendingTimeout } from "@multica/core/chat/use-quick-actions-pending-timeout";
import type { Attachment, ChatMessage, ChatPendingTask, Project } from "@multica/core/types";
import { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { CHAT_COLUMN, CHAT_GUTTER } from "../../chat/components/chat-column";
import { ChatInput } from "../../chat/components/chat-input";
import { ChatQueue } from "../../chat/components/chat-queue";
import { useChatWakeups } from "../../chat/components/chat-wakeups";
import { CollapsibleSlot } from "../../chat/components/collapsible-slot";
import { OfflineBanner } from "../../chat/components/offline-banner";
import { ArchivedAgentBanner } from "../../chat/components/archived-agent-banner";
import { RuntimeRequiredBanner } from "../../chat/components/runtime-required-banner";
import { effectiveTaskStatus } from "../../chat/components/task-status-pill";
import { useChatContextItems } from "../../chat/components/use-chat-context-items";
import { useChatTaskActions } from "../../chat/components/use-chat-task-actions";
import { useQuickActionsFailureToast } from "../../chat/components/use-quick-actions-failure-toast";
import { seedAcceptedPendingTask } from "../../chat/components/use-chat-controller";
import { formatElapsedSecs } from "../../chat/lib/format";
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
  rightPanelOpen?: boolean;
  onToggleRightPanel?: () => void;
}

function projectTagline(project: Project): string {
  const desc = project.description?.trim();
  if (!desc) {
    return "Discuss goals, break work into issues, and review automatic progress updates here.";
  }
  const titleLower = project.title.trim().toLowerCase();
  const firstLine = desc
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !line.startsWith("#"))
    .map((line) => line.replace(/^[-*]\s*/, "").trim())
    .find((line) => line.length > 0 && line.toLowerCase() !== titleLower);
  if (!firstLine) {
    return "Discuss goals, break work into issues, and review automatic progress updates here.";
  }
  return firstLine.length > 140 ? `${firstLine.slice(0, 137)}...` : firstLine;
}

function ProjectKickoffPlaceholder({
  pendingTask,
  leadAgentId,
  leadAgentName,
  hasOverview,
  availability,
}: {
  pendingTask: ChatPendingTask;
  leadAgentId: string;
  leadAgentName: string;
  hasOverview: boolean;
  availability: AgentAvailability | undefined;
}) {
  const { t } = useT("projects");
  const reduceMotion = useReducedMotion();
  const taskId = pendingTask.task_id ?? "";
  const { data: liveTaskMessages = [] } = useQuery({
    ...taskMessagesOptions(taskId),
    enabled: isTaskMessageTaskId(taskId),
  });

  // Lock monotonic elapsed anchor to the server-authoritative created_at so
  // refreshes continue from the real elapsed time without jumping backwards.
  const anchorRef = useRef<number | null>(null);
  if (anchorRef.current === null) {
    if (pendingTask.created_at) {
      const parsed = Date.parse(pendingTask.created_at);
      anchorRef.current = Number.isFinite(parsed) ? parsed : Date.now();
    } else {
      anchorRef.current = Date.now();
    }
  }
  const anchor = anchorRef.current;

  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);

  const status = effectiveTaskStatus(pendingTask.status, liveTaskMessages);
  const elapsedSecs = Math.max(0, Math.floor((now - anchor) / 1000));
  const isPreparing = status === "running";
  const isStatic =
    !isPreparing &&
    (((status === "queued" || status === "dispatched") && availability === "offline") ||
      status === "waiting_local_directory");
  const label = isPreparing
    ? hasOverview
      ? "Preparing a first message"
      : "Preparing an introduction"
    : `Waiting for ${leadAgentName}`;

  return (
    <div
      data-testid="project-workbench-empty-state"
      className={cn("flex min-h-0 flex-1 flex-col overflow-y-auto pt-5 pb-8", CHAT_GUTTER)}
    >
      <div className={cn(CHAT_COLUMN, "flex items-start gap-3")}>
        <div className="shrink-0 pt-0.5">
          <ActorAvatar
            actorType="agent"
            actorId={leadAgentId}
            size="lg"
            showStatusDot={false}
            enableHoverCard={false}
            profileLink={false}
          />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-baseline gap-2">
            <span className="truncate text-label font-medium text-foreground">
              {leadAgentName}
            </span>
            <span className="shrink-0 text-caption text-muted-foreground">
              {t(($) => $.lead.agent)}
            </span>
          </div>

          <div className="mt-2.5 space-y-2" aria-hidden="true">
            <Skeleton className="h-3 w-full max-w-[340px] rounded-full bg-muted/70" />
            <Skeleton className="h-3 w-3/5 max-w-[220px] rounded-full bg-muted/60" />
          </div>

          <div
            data-testid="project-workbench-kickoff-status"
            aria-live="polite"
            className="mt-3 flex items-center gap-1.5 text-caption text-muted-foreground"
          >
            {!isStatic && <MulticaIcon mode="think" size={16} />}
            <span className="inline-flex min-w-0 items-center truncate">
              <AnimatePresence mode="wait" initial={false}>
                <motion.span
                  key={label}
                  initial={reduceMotion ? false : { opacity: 0, y: 3 }}
                  animate={{
                    opacity: 1,
                    y: 0,
                    transition: {
                      duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
                      ease: UI_EASE_OUT,
                    },
                  }}
                  exit={{
                    opacity: 0,
                    y: reduceMotion ? 0 : -3,
                    transition: {
                      duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro,
                      ease: UI_EASE_IN,
                    },
                  }}
                  className="truncate"
                >
                  <ShimmerText active={!isStatic}>{label}</ShimmerText>
                </motion.span>
              </AnimatePresence>
              <span className="ml-1.5 shrink-0 opacity-70 tabular-nums">
                · {formatElapsedSecs(elapsedSecs)}
              </span>
            </span>
          </div>
        </div>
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
  rightPanelOpen = true,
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
  const [restoreDraftRequest, setRestoreDraftRequest] = useState<{
    id: string;
    content: string;
    attachments?: Attachment[];
    sessionId?: string;
  } | null>(null);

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
  const isKickoffPending =
    pendingTaskId != null &&
    (isRunning || pendingTask?.status === "deferred");

  usePendingChatTurnPolling(wsId, sessionId, isRunning ? pendingTaskId : null);
  const hasOverview = Boolean(project.description?.trim());

  const { data: quickActionsPending = null } = useQuery(
    chatQuickActionsPendingOptions(sessionId),
  );
  useQuickActionsPendingTimeout(sessionId || null, quickActionsPending);
  useQuickActionsFailureToast(sessionId || null);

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
  const queuedTasks = pendingTask?.queued_tasks ?? [];

  const insertIntoDraft = useCallback((content: string) => {
    setDraftInsertRequest((prev) => ({ id: (prev?.id ?? 0) + 1, content }));
  }, []);

  const triggerStarter = useCallback((content: string) => {
    setConversationStarterRequest((prev) => ({ id: (prev?.id ?? 0) + 1, content }));
  }, []);

  const enqueueLocalRestore = useCallback(
    (restore: {
      id: string;
      content: string;
      attachments?: Attachment[];
      sessionId: string;
    }) => {
      setRestoreDraftRequest(restore);
    },
    [],
  );

  const {
    cancelChatTask,
    handleSendQueuedTaskNow,
    handleEditQueuedTask,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
  } = useChatTaskActions(sessionId || null, enqueueLocalRestore);

  const handleSend = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      commitInput?: (options?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void,
      draftAttachments: Attachment[] = [],
    ): Promise<boolean> => {
      if (!sessionId || !leadAgent) return false;
      if (isAgentArchived || !runtimeBound) return false;
      if (pendingTaskId && pendingTask?.supports_queue !== true) return false;

      let result;
      try {
        result = await api.sendChatMessage(sessionId, content, attachmentIds, {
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
  const draftKey = `project-workbench:${project.id}`;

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
        holdEmptyUntilFirstOutput
        hideWakeupCards
        onQuickAction={(action) => void handleSend(action.prompt)}
        onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
        quickActionsDisabled={Boolean(pendingTaskId) || inputDisabled}
        quickActionsPendingMessageId={quickActionsPending?.message_id ?? null}
      >
        {/* Option B cold-start: first-message Lead placeholder while kickoff is
            queued/running; falls back to static Project page when offline,
            stopped, or skipped. */}
        {isKickoffPending && pendingTask && leadAgent ? (
          <ProjectKickoffPlaceholder
            key={pendingTask.task_id ?? "kickoff"}
            pendingTask={pendingTask}
            leadAgentId={leadAgent.id}
            leadAgentName={leadAgent.name}
            hasOverview={hasOverview}
            availability={availability}
          />
        ) : (
          <div
            data-testid="project-workbench-empty-state"
            className="flex min-h-0 flex-1 items-center justify-center overflow-y-auto px-6 py-8"
          >
            <div className="w-full max-w-xl text-center">
              <div className="mx-auto flex justify-center">
                {leadAgent ? (
                  <ActorAvatar
                    actorType="agent"
                    actorId={leadAgent.id}
                    size="xl"
                    showStatusDot={false}
                    enableHoverCard={false}
                    profileLink={false}
                  />
                ) : (
                  <div className="flex size-10 items-center justify-center rounded-xl border border-border bg-surface text-foreground">
                    {project.icon ? (
                      <ProjectIcon project={project} size="lg" />
                    ) : (
                      <Sparkles className="size-4 text-muted-foreground" />
                    )}
                  </div>
                )}
              </div>
              <h1 className="mt-3 text-title-sm font-semibold tracking-tight text-foreground">
                {project.title}
              </h1>
              <p className="mx-auto mt-1.5 max-w-md text-caption leading-relaxed text-muted-foreground">
                {projectTagline(project)}
              </p>
              {!inputDisabled && (
                <div className="mt-5 flex flex-wrap justify-center gap-2">
                  {[
                    "Help me clarify the Overview and plan the first batch of issues",
                    "Review current issues in this project and suggest next steps",
                  ].map((starter, idx) => (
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
        )}
      </ChatWindowMessages>

      <CollapsibleSlot slotKey="project-chat-status-banner" visible={statusBanner !== null}>
        {statusBanner}
      </CollapsibleSlot>

      <div className="px-4">
        <ChatAppRequests sessionId={sessionId || null} />
      </div>

      <ChatQueue
        tasks={queuedTasks}
        wakeups={wakeups}
        headStatus={pendingTask?.status}
        onSendNow={handleSendQueuedTaskNow}
        onEdit={handleEditQueuedTask}
        onRemove={handleRemoveQueuedTask}
        onClear={handleClearQueuedTasks}
      />

      {/* Shared Multica ChatInput — rich multiline editor, attachments, @mentions, /skills */}
      <ChatInput
        focusRequest={focusRequest}
        onSend={handleSend}
        restoreDraftRequest={restoreDraftRequest}
        onRestoreDraftApplied={() => setRestoreDraftRequest(null)}
        conversationStarterRequest={conversationStarterRequest}
        onConversationStarterApplied={() => setConversationStarterRequest(null)}
        draftInsertRequest={draftInsertRequest}
        onDraftInsertApplied={() => setDraftInsertRequest(null)}
        uploadEnabled={!inputDisabled}
        onStop={handleStop}
        isRunning={Boolean(pendingTaskId)}
        allowSubmitWhileRunning={pendingTask?.supports_queue === true}
        canSteerWhileRunning={pendingTask?.can_supplement}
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
