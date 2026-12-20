"use client";

import { useCallback, useMemo, useState, type ReactNode } from "react";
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
import type { Attachment, ChatMessage, Project } from "@multica/core/types";
import { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { ChatInput } from "../../chat/components/chat-input";
import { ChatQueue } from "../../chat/components/chat-queue";
import { ChatWakeupStrip, useChatWakeups } from "../../chat/components/chat-wakeups";
import { CollapsibleSlot } from "../../chat/components/collapsible-slot";
import { OfflineBanner } from "../../chat/components/offline-banner";
import { ArchivedAgentBanner } from "../../chat/components/archived-agent-banner";
import { RuntimeRequiredBanner } from "../../chat/components/runtime-required-banner";
import { useChatContextItems } from "../../chat/components/use-chat-context-items";
import { useChatTaskActions } from "../../chat/components/use-chat-task-actions";
import { useQuickActionsFailureToast } from "../../chat/components/use-quick-actions-failure-toast";
import { seedAcceptedPendingTask } from "../../chat/components/use-chat-controller";
import { ChatAppRequests } from "../../common/app-requests";
import { usePageHeaderTitleBar } from "../../layout/page-header";
import { ProjectIcon } from "./project-icon";
import { ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
import { cn } from "@multica/ui/lib/utils";

interface ProjectWorkbenchChatProps {
  project: Project;
  sessionId: string;
  onSwapLeadAgent: (agentId: string) => void;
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
  swappingLead = false,
  menu,
  rightPanelOpen = true,
  onToggleRightPanel,
}: ProjectWorkbenchChatProps) {
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const titleBar = usePageHeaderTitleBar();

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

  usePendingChatTurnPolling(wsId, sessionId, isRunning ? pendingTaskId : null);

  const { data: quickActionsPending = null } = useQuery(
    chatQuickActionsPendingOptions(sessionId),
  );
  useQuickActionsPendingTimeout(sessionId || null, quickActionsPending);
  useQuickActionsFailureToast(sessionId || null);

  const wakeups = useChatWakeups(sessionId || null);
  const hasActiveWakeup = Boolean(sessionId) && wakeups.some((w) => w.status === "active");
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
            ? "You do not have permission to invoke this Lead Agent"
            : reason === "agent_runtime_required"
              ? "Lead Agent needs an online runtime before it can reply"
              : err instanceof Error && err.message
                ? err.message
                : "Failed to send message",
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
      aria-label="Project Lead Agent chat"
      data-testid="project-workbench-chat"
      className="flex h-full min-h-0 min-w-0 flex-col bg-page-canvas @container"
    >
      {/* 48px Header — aligned pixel-for-pixel with PageHeader & IssueDetail peek */}
      <header
        className={cn(
          "flex h-12 shrink-0 items-center justify-between gap-2 border-b px-4",
          titleBar.className,
        )}
        style={titleBar.style}
      >
        <div className="flex min-w-0 items-center gap-2">
          <ProjectIcon project={project} size="md" className="text-muted-foreground" />
          <span className="truncate text-label font-medium text-foreground">{project.title}</span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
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
                    aria-label="Project actions"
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
                    aria-label={rightPanelOpen ? "Hide project panel" : "Show project panel"}
                    className={rightPanelOpen ? "" : "text-muted-foreground"}
                    onClick={onToggleRightPanel}
                  >
                    <PanelRight />
                  </Button>
                }
              />
              <TooltipContent side="bottom">
                {rightPanelOpen ? "Hide project panel" : "Show project panel"}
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
        onQuickAction={(action) => void handleSend(action.prompt)}
        onEditQuickAction={(action) => insertIntoDraft(action.prompt)}
        quickActionsDisabled={Boolean(pendingTaskId) || inputDisabled}
        quickActionsPendingMessageId={quickActionsPending?.message_id ?? null}
      >
        {/* Calm brand-new Project opening */}
        <div className="flex min-h-0 flex-1 items-center justify-center overflow-y-auto px-6 py-8">
          <div className="w-full max-w-xl text-center">
            <div className="mx-auto flex size-10 items-center justify-center rounded-xl border border-border bg-surface text-foreground">
              {project.icon ? (
                <ProjectIcon project={project} size="lg" />
              ) : (
                <Sparkles className="size-4 text-muted-foreground" />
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
      </ChatWindowMessages>

      <CollapsibleSlot slotKey="project-chat-status-banner" visible={statusBanner !== null}>
        {statusBanner}
      </CollapsibleSlot>

      <div className="px-4">
        <ChatAppRequests sessionId={sessionId || null} />
      </div>

      <CollapsibleSlot slotKey="project-chat-wakeup-slot" visible={hasActiveWakeup}>
        <ChatWakeupStrip sessionId={sessionId || null} wakeups={wakeups} />
      </CollapsibleSlot>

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
