"use client";

import { useEffect, useMemo, useRef, type ReactNode, type Ref } from "react";
import { useIsPresent } from "motion/react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Minimize2, MoreHorizontal, Sparkles } from "@multica/ui/icons";
import { SidebarToggleIcon } from "@multica/ui/components/ui/sidebar";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import { chatKeys } from "@multica/core/chat/queries";
import { useCompactProjectChat, useRunProjectCheckin } from "@multica/core/projects/mutations";
import { ApiError } from "@multica/core/api";
import { toast } from "sonner";
import type { ChatQueuedTask, Project } from "@multica/core/types";
import { CHAT_COLUMN, CHAT_GUTTER } from "../../chat/components/chat-column";
import { ChatConversationBody } from "../../chat/components/chat-conversation-body";
import { useChatContextItems } from "../../chat/components/use-chat-context-items";
import { useChatConversation } from "../../chat/components/use-chat-conversation";
import { useSuppressChatFab } from "../../chat/floating-chat-visibility";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import { CollapsedNavTrigger, usePageHeaderTitleBar } from "../../layout/page-header";
import { useReadProjectReply } from "./project-chat-activity";
import { ProjectIcon } from "./project-icon";
import { ProjectRunningAgentsPill } from "./project-running-agents-pill";
import { ProjectWakeupControl } from "./project-wakeup-control";
import { ProjectLeadChooser, ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
import { cn } from "@multica/ui/lib/utils";

interface ProjectWorkbenchChatProps {
  project: Project;
  /** This person's own chat; empty until they choose a Lead Agent. */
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
 * Kickoff, automated project check-ins, and wakeup turns are managed outside
 * the human follow-up queue so users cannot accidentally edit or clear them.
 */
function isSpaceUserQueuedTask(task: ChatQueuedTask): boolean {
  return Boolean(
    task.message_id &&
      !task.wakeup_id &&
      (!task.message_kind || task.message_kind === "message"),
  );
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
  mode: "active" | "offline" | "static" | "choosing";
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
            <p>
              {t(($) => $.workbench.chat_origin_prefix)}{" "}
              <span className="font-medium text-foreground">{leadAgentName}</span>{" "}
              {t(($) => $.workbench.chat_origin_active_suffix)}
            </p>
          )
        ) : mode === "choosing" ? null : (
          <p>{t(($) => $.workbench.chat_origin_no_lead)}</p>
        )}
        <p>{t(($) => $.workbench.chat_private_note)}</p>
      </div>
    </div>
  );
}

/**
 * Left pane of the dual-pane Project workbench (MUL-11612 / MUL-11728):
 * 1:1 conversation with the Project's Lead Agent running on Multica's shared
 * `useChatConversation` engine and `ChatConversationBody` stage while keeping
 * its own Space header, origin header, system-turn queue filter, and isolated
 * per-project draft slot.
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

  const draftKey = `project-workbench:${project.id}`;
  const present = useIsPresent();
  const isArchived = Boolean(project.archived_at);
  const choosing = !sessionId;
  const pane = useReadProjectReply(wsId, sessionId, visible && present && !isArchived);
  // Hide the corner floating ChatFab while this embedded chat composer is on screen.
  useSuppressChatFab(visible && present);

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const leadAgent = useMemo(
    () => agents.find((a) => a.id === project.lead_agent_id) ?? null,
    [agents, project.lead_agent_id],
  );

  const conversation = useChatConversation({
    sessionId: sessionId || null,
    agent: leadAgent,
    isActive: visible && present,
    keepMessagesLoaded: true,
    isReadOnly: isArchived,
    noAgent: false,
    inputNoAgent: choosing,
    draftKeyOverride: draftKey,
    editorKeyOverride: draftKey,
    filterQueuedTask: isSpaceUserQueuedTask,
  });

  const hasOverview = Boolean(project.description?.trim());
  // A recently disconnected runtime is "unstable" in presence, but the
  // online-only opening turn is already skipped. A bound Lead can take mail.
  const isLeadOffline =
    conversation.availability === "offline" || conversation.availability === "unstable";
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

  // Hot-swapping Lead Agent invalidates pending turn, durable restores, and
  // transcript caches so consecutive swaps reconcile cleanly without reload.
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

  const hasActiveWakeup =
    Boolean(sessionId) && conversation.wakeups.some((w) => w.status === "active");
  const prevStatusKeyRef = useRef(projectIssueStatusKey);
  useEffect(() => {
    if (prevStatusKeyRef.current === projectIssueStatusKey) return;
    prevStatusKeyRef.current = projectIssueStatusKey;
    if (hasActiveWakeup && sessionId) {
      void qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
    }
  }, [hasActiveWakeup, projectIssueStatusKey, qc, sessionId]);

  const contextItems = useChatContextItems(wsId, visible && present);
  const runProjectCheckin = useRunProjectCheckin(project.id, sessionId);
  const compactProjectChat = useCompactProjectChat(project.id, sessionId);
  const canCompact = !isArchived && Boolean(sessionId) && conversation.canSend;
  const compactBusy =
    compactProjectChat.isPending ||
    conversation.isRunning ||
    conversation.canStopInFlightSend;
  const handleCompactChat = async () => {
    if (compactBusy) return;
    try {
      const res = await compactProjectChat.mutateAsync();
      if (res.already_compact) {
        toast.message(t(($) => $.workbench.compact_context_already));
      } else {
        toast.success(t(($) => $.workbench.compact_context_done));
      }
    } catch (err) {
      const code =
        err instanceof ApiError && typeof err.body === "object" && err.body !== null
          ? (err.body as { code?: unknown }).code
          : undefined;
      if (code === "chat_busy") {
        toast.error(t(($) => $.workbench.compact_context_busy));
      } else {
        toast.error(t(($) => $.workbench.compact_context_failed));
      }
    }
  };
  const canRetryCheckin =
    !isArchived &&
    project.status !== "completed" &&
    project.status !== "cancelled" &&
    Boolean(sessionId);
  const handleRetryCheckin = canRetryCheckin
    ? async () => {
        try {
          await runProjectCheckin.mutateAsync();
        } catch {
          toast.error(t(($) => $.wakeup.failed));
        }
      }
    : undefined;

  return (
    <section
      aria-label={chat(($) => $.empty_state.chat_with_named, {
        name: leadAgent?.name || t(($) => $.lead.agent),
      })}
      ref={pane}
      data-testid="project-workbench-chat"
      className="flex h-full min-h-0 min-w-0 flex-col bg-page-canvas @container"
    >
      {/* 48px Header — aligned with PageHeader */}
      <header
        ref={headerRef}
        className={cn(
          "flex h-12 shrink-0 items-center justify-between gap-1.5 border-b border-border px-2.5 @min-[425px]:px-3 @min-[568px]:gap-2 @min-[568px]:px-4",
          titleBar.className,
        )}
        style={titleBar.style}
      >
        <div className="flex min-w-0 items-center gap-1.5 @min-[568px]:gap-2">
          <CollapsedNavTrigger />
          <ProjectIcon project={project} size="md" className="shrink-0 text-muted-foreground" />
          <span className="truncate text-label font-medium text-foreground" title={project.title}>
            {project.title}
          </span>
          {!choosing && (
            <ProjectWakeupControl
              key={sessionId}
              anchor={headerRef}
              project={project}
              wakeups={conversation.wakeups}
            />
          )}
        </div>

        <div className="flex shrink-0 items-center gap-0.5 @min-[568px]:gap-1">
          {!choosing && (
            <ProjectWorkbenchLeadPicker
              project={project}
              onSelect={onSwapLeadAgent}
              disabled={swappingLead || isArchived}
            />
          )}
          {(menu || canCompact) && (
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
              <DropdownMenuContent align="end">
                {canCompact && (
                  <>
                    <DropdownMenuItem
                      data-testid="project-chat-compact-action"
                      disabled={compactBusy}
                      aria-busy={compactProjectChat.isPending}
                      onClick={() => void handleCompactChat()}
                    >
                      {compactProjectChat.isPending ? (
                        <Spinner className="size-3.5" aria-hidden="true" />
                      ) : (
                        <Minimize2 className="h-3.5 w-3.5" />
                      )}
                      {compactProjectChat.isPending
                        ? t(($) => $.workbench.compact_context_running)
                        : t(($) => $.workbench.compact_context_action)}
                    </DropdownMenuItem>
                    {menu && <DropdownMenuSeparator />}
                  </>
                )}
                {menu}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
          {onToggleRightPanel && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    ref={toggleRef}
                    data-testid="project-workbench-toggle-right-btn"
                    aria-label={t(($) => $.detail.sidebar_tooltip)}
                    aria-pressed={rightPanelOpen}
                    data-sidebar-open={rightPanelOpen ? "true" : "false"}
                    className={rightPanelOpen ? "text-foreground" : "text-muted-foreground"}
                    onClick={onToggleRightPanel}
                  >
                    <SidebarToggleIcon side="right" open={rightPanelOpen} />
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

      {/* Shared Conversation Stage (scoped strictly to the left Space pane) */}
      <ChatConversationBody
        conversation={conversation}
        hideWakeupCards
        freshContextMode="project"
        onRetryProjectCheckin={handleRetryCheckin}
        beforeQueueSlot={
          <ProjectRunningAgentsPill
            projectId={project.id}
            visible={visible && present}
          />
        }
        listHeader={
          <ProjectConversationHeader
            project={project}
            leadAgentId={leadAgent?.id ?? null}
            leadAgentName={leadAgent?.name ?? null}
            mode="active"
          />
        }
        kickoffStatusLabels={kickoffStatusLabels}
        statusBannerSlotKey="project-chat-status-banner"
        inputContextItems={contextItems}
        inputNoAgentPlaceholder={t(($) => $.workbench.lead_chooser_placeholder)}
        emptyState={
          <div
            data-testid="project-workbench-empty-state"
            className={cn("flex min-h-0 flex-1 flex-col overflow-y-auto", CHAT_GUTTER)}
          >
            <div className={cn(CHAT_COLUMN, "pt-4 pb-8")}>
              <ProjectConversationHeader
                project={project}
                leadAgentId={choosing ? null : (leadAgent?.id ?? null)}
                leadAgentName={choosing ? null : (leadAgent?.name ?? null)}
                mode={
                  choosing
                    ? "choosing"
                    : isLeadOffline && conversation.canSend
                      ? "offline"
                      : "static"
                }
              />
              {choosing ? (
                <ProjectLeadChooser project={project} onSelect={onSwapLeadAgent} disabled={swappingLead} />
              ) : conversation.canSend && (
                <div className="flex flex-col items-start gap-2">
                  {starters.map((starter, idx) => (
                    <button
                      key={idx}
                      type="button"
                      data-testid={`project-chat-starter-${idx}`}
                      onClick={() => conversation.sendConversationStarter(starter)}
                      className="rounded-lg border border-border bg-surface px-3 py-1.5 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
                    >
                      {starter}
                    </button>
                  ))}
                </div>
              )}
            </div>
          </div>
        }
      />
    </section>
  );
}
