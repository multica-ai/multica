"use client";

import { useCallback, useDeferredValue, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Clock,
  Columns3,
  FolderKanban,
  LayoutGrid,
  Lock,
  Play,
  RotateCcw,
  Search,
  Settings,
  User,
  Workflow,
  X,
} from "@multica/ui/icons";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueWorkflowListOptions } from "@multica/core/issue-workflows/queries";
import { issueListOptions } from "@multica/core/issues/queries";
import { useModalStore } from "@multica/core/modals";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { projectListOptions } from "@multica/core/projects/queries";
import { isImeComposing } from "@multica/core/utils";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import {
  agentListOptions,
  memberListOptions,
  squadListOptions,
} from "@multica/core/workspace/queries";
import type {
  Agent,
  AgentTask,
  Issue,
  IssueWorkflow,
  IssueWorkflowStep,
  MemberWithUser,
  Project,
  Squad,
} from "@multica/core/types";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { StatusIcon } from "../issues/components/status-icon";
import { useStatusLabel } from "../issues/utils/status-label";
import { CollectionPageState } from "../layout/collection-page";
import { PAGE_GUTTER, PageHeader } from "../layout/page-header";
import { AppLink, useNavigation } from "../navigation";
import { ProjectIcon } from "../projects/components/project-icon";
import {
  buildWorkflowBoardSummaries,
  buildWorkflowStepCreateSeed,
  checkWorkflowStepEntry,
  deriveIssueExecutionMap,
  deriveIssueStepPosition,
  filterWorkflowBoardSummaries,
  getInitials,
  type IssueExecutionState,
  type StepEntryLockReason,
  type WorkflowScopeFilter,
  type WorkflowStageCounts,
  type WorkflowViewMode,
} from "./workflow-board-model";

const EMPTY_WORKFLOWS: IssueWorkflow[] = [];
const EMPTY_PROJECTS: Project[] = [];
const EMPTY_ISSUES: Issue[] = [];
const EMPTY_TASKS: AgentTask[] = [];
const EMPTY_AGENTS: Agent[] = [];
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_MEMBERS: MemberWithUser[] = [];

const INLINE_PROJECT_CHIP_LIMIT = 3;
const COLUMN_ISSUE_PREVIEW_LIMIT = 8;
const WORKFLOW_PARAM = "workflow";
const VIEW_PARAM = "view";

function StageProgressBar({
  counts,
  ariaLabel,
  className,
}: {
  counts: WorkflowStageCounts;
  ariaLabel: string;
  className?: string;
}) {
  const total = counts.unstarted + counts.started + counts.blocked + counts.done;
  const pct = (value: number) => (total === 0 ? 0 : (value / total) * 100);

  return (
    <div
      role="progressbar"
      aria-label={ariaLabel}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={total === 0 ? 0 : Math.round((counts.done / total) * 100)}
      className={cn("flex h-1.5 w-full overflow-hidden rounded-sm bg-muted", className)}
    >
      {counts.done > 0 && (
        <div className="h-full bg-success" style={{ width: `${pct(counts.done)}%` }} />
      )}
      {counts.started > 0 && (
        <div className="h-full bg-brand" style={{ width: `${pct(counts.started)}%` }} />
      )}
      {counts.blocked > 0 && (
        <div className="h-full bg-destructive" style={{ width: `${pct(counts.blocked)}%` }} />
      )}
      {counts.unstarted > 0 && (
        <div
          className="h-full bg-muted-foreground/25"
          style={{ width: `${pct(counts.unstarted)}%` }}
        />
      )}
    </div>
  );
}

/**
 * Runtime Workflows hub (`/{slug}/workflows`): pairs an all-workflows health
 * overview (progress bars, live running counts, blockers) with a step-by-step
 * execution board showing live agent activity on each issue card.
 */
export function WorkflowsPage() {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const navigation = useNavigation();
  const currentUserId = useAuthStore((s) => s.user?.id ?? null);
  const guest = useIsGuest(wsId);
  const openModal = useModalStore((s) => s.open);

  const selectedWorkflowId = navigation.searchParams.get(WORKFLOW_PARAM);
  const rawViewParam = navigation.searchParams.get(VIEW_PARAM);

  const [dropdownQuery, setDropdownQuery] = useState("");
  const deferredDropdownQuery = useDeferredValue(dropdownQuery);
  const [overviewQuery, setOverviewQuery] = useState("");
  const deferredOverviewQuery = useDeferredValue(overviewQuery);
  const [scope, setScope] = useState<WorkflowScopeFilter>("all");
  const [onlyAttention, setOnlyAttention] = useState(false);
  const [showFallbacks, setShowFallbacks] = useState(false);
  const [onlyBlocked, setOnlyBlocked] = useState(false);
  const [expandedColumns, setExpandedColumns] = useState<Record<string, boolean>>({});

  const { data: workflows = EMPTY_WORKFLOWS, isPending: workflowsPending } = useQuery(
    issueWorkflowListOptions(wsId),
  );
  const { data: projects = EMPTY_PROJECTS, isPending: projectsPending } = useQuery(
    projectListOptions(wsId),
  );
  const { data: issues = EMPTY_ISSUES, isPending: issuesPending } = useQuery(
    issueListOptions(wsId),
  );
  const { data: agentTasks = EMPTY_TASKS } = useQuery(agentTaskSnapshotOptions(wsId));
  const { data: agents = EMPTY_AGENTS } = useQuery(agentListOptions(wsId));
  const { data: squads = EMPTY_SQUADS } = useQuery(squadListOptions(wsId));
  const { data: members = EMPTY_MEMBERS } = useQuery(memberListOptions(wsId));
  const { categoryOf } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);

  const agentsById = useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );
  const squadsById = useMemo(
    () => new Map(squads.map((squad) => [squad.id, squad])),
    [squads],
  );
  const membersByUserId = useMemo(
    () => new Map(members.map((member) => [member.user_id, member])),
    [members],
  );
  const projectsById = useMemo(
    () => new Map(projects.map((project) => [project.id, project])),
    [projects],
  );

  const executionMap = useMemo(
    () => deriveIssueExecutionMap(agentTasks),
    [agentTasks],
  );

  const resolveHandler = useCallback(
    (
      step: IssueWorkflowStep,
    ): {
      label: string;
      avatar?: {
        name: string;
        avatarUrl: string | null;
        isAgent?: boolean;
        isSquad?: boolean;
      };
    } => {
      switch (step.handler.type) {
        case "agent": {
          const agent = step.handler.id ? agentsById.get(step.handler.id) : undefined;
          const name = agent?.name ?? t(($) => $.workflows.handler.agent);
          return {
            label: name,
            avatar: agent
              ? {
                  name: agent.name,
                  avatarUrl: resolvePublicFileUrl(agent.avatar_url),
                  isAgent: true,
                }
              : undefined,
          };
        }
        case "squad": {
          const squad = step.handler.id ? squadsById.get(step.handler.id) : undefined;
          const name = squad?.name ?? t(($) => $.workflows.handler.squad);
          return {
            label: name,
            avatar: squad
              ? {
                  name: squad.name,
                  avatarUrl: resolvePublicFileUrl(squad.avatar_url),
                  isSquad: true,
                }
              : undefined,
          };
        }
        case "member": {
          const member = step.handler.id
            ? membersByUserId.get(step.handler.id)
            : undefined;
          const name = member?.name ?? t(($) => $.workflows.handler.member);
          return {
            label: name,
            avatar: member
              ? {
                  name: member.name,
                  avatarUrl: resolvePublicFileUrl(member.avatar_url),
                }
              : undefined,
          };
        }
        case "project_lead":
          return { label: t(($) => $.workflows.handler.project_lead) };
        case "creator":
          return { label: t(($) => $.workflows.handler.creator) };
        default:
          return { label: t(($) => $.workflows.handler.none) };
      }
    },
    [agentsById, squadsById, membersByUserId, t],
  );

  const resolveAssignee = useCallback(
    (issue: Issue) => {
      if (!issue.assignee_id || !issue.assignee_type) return null;
      if (issue.assignee_type === "agent") {
        const agent = agentsById.get(issue.assignee_id);
        return agent
          ? {
              name: agent.name,
              avatarUrl: resolvePublicFileUrl(agent.avatar_url),
              isAgent: true,
              isSquad: false,
            }
          : null;
      }
      if (issue.assignee_type === "squad") {
        const squad = squadsById.get(issue.assignee_id);
        return squad
          ? {
              name: squad.name,
              avatarUrl: resolvePublicFileUrl(squad.avatar_url),
              isAgent: false,
              isSquad: true,
            }
          : null;
      }
      const member = membersByUserId.get(issue.assignee_id);
      return member
        ? {
            name: member.name,
            avatarUrl: resolvePublicFileUrl(member.avatar_url),
            isAgent: false,
            isSquad: false,
          }
        : null;
    },
    [agentsById, squadsById, membersByUserId],
  );

  const lockReasonLabel = useCallback(
    (reason: StepEntryLockReason | undefined): string => {
      switch (reason) {
        case "gate":
          return t(($) => $.workflows.board.lock_gate);
        case "blocked":
          return t(($) => $.workflows.board.lock_blocked);
        default:
          return t(($) => $.workflows.board.lock_terminal);
      }
    },
    [t],
  );

  const executionBadge = useCallback(
    (state: IssueExecutionState) => {
      if (state === "running") {
        return (
          <span className="inline-flex h-4 items-center gap-1 rounded-sm bg-brand/10 px-1.5 text-micro font-medium text-brand">
            <Activity aria-hidden="true" className="size-2.5 shrink-0" />
            {t(($) => $.workflows.board.exec_running)}
          </span>
        );
      }
      if (state === "queued") {
        return (
          <span className="inline-flex h-4 items-center gap-1 rounded-sm bg-muted px-1.5 text-micro font-medium text-muted-foreground">
            <Clock aria-hidden="true" className="size-2.5 shrink-0" />
            {t(($) => $.workflows.board.exec_queued)}
          </span>
        );
      }
      if (state === "failed") {
        return (
          <span className="inline-flex h-4 items-center gap-1 rounded-sm bg-destructive/10 px-1.5 text-micro font-medium text-destructive">
            <AlertTriangle aria-hidden="true" className="size-2.5 shrink-0" />
            {t(($) => $.workflows.board.exec_failed)}
          </span>
        );
      }
      return null;
    },
    [t],
  );

  const summaries = useMemo(
    () => buildWorkflowBoardSummaries(workflows, projects, issues, categoryOf, agentTasks),
    [workflows, projects, issues, categoryOf, agentTasks],
  );

  const viewMode: WorkflowViewMode = useMemo(() => {
    if (rawViewParam === "overview") return "overview";
    if (rawViewParam === "board" || selectedWorkflowId) return "board";
    return summaries.length > 1 ? "overview" : "board";
  }, [rawViewParam, selectedWorkflowId, summaries.length]);

  const workspaceTotals = useMemo(() => {
    let running = 0;
    let active = 0;
    let blocked = 0;
    let failed = 0;
    for (const summary of summaries) {
      running += summary.runningIssueCount;
      active += summary.activeIssueCount;
      blocked += summary.blockedIssueCount;
      failed += summary.failedIssueCount;
    }
    return {
      workflows: summaries.length,
      running,
      active,
      blocked,
      failed,
      attention: blocked + failed,
    };
  }, [summaries]);

  const dropdownSummaries = useMemo(
    () =>
      filterWorkflowBoardSummaries(
        summaries,
        scope,
        deferredDropdownQuery,
        currentUserId,
        (step) => resolveHandler(step).label,
      ),
    [summaries, scope, deferredDropdownQuery, currentUserId, resolveHandler],
  );

  const overviewSummaries = useMemo(() => {
    const base = filterWorkflowBoardSummaries(
      summaries,
      scope,
      deferredOverviewQuery,
      currentUserId,
      (step) => resolveHandler(step).label,
    );
    if (!onlyAttention) return base;
    return base.filter(
      (item) => item.blockedIssueCount > 0 || item.failedIssueCount > 0,
    );
  }, [summaries, scope, deferredOverviewQuery, currentUserId, resolveHandler, onlyAttention]);

  const activeSummary = useMemo(() => {
    if (selectedWorkflowId) {
      const matched = summaries.find((item) => item.workflow.id === selectedWorkflowId);
      if (matched) return matched;
    }
    return summaries[0] ?? null;
  }, [summaries, selectedWorkflowId]);

  const setViewMode = useCallback(
    (nextMode: WorkflowViewMode) => {
      const next = new URLSearchParams(navigation.searchParams);
      next.set(VIEW_PARAM, nextMode);
      if (nextMode === "board" && activeSummary && !next.get(WORKFLOW_PARAM)) {
        next.set(WORKFLOW_PARAM, activeSummary.workflow.id);
      }
      const query = next.toString();
      navigation.replace(query ? `${navigation.pathname}?${query}` : navigation.pathname);
    },
    [navigation, activeSummary],
  );

  const selectWorkflow = useCallback(
    (workflowId: string, options?: { onlyBlocked?: boolean; showFallbacks?: boolean }) => {
      const next = new URLSearchParams(navigation.searchParams);
      next.set(VIEW_PARAM, "board");
      next.set(WORKFLOW_PARAM, workflowId);
      const query = next.toString();
      navigation.replace(query ? `${navigation.pathname}?${query}` : navigation.pathname);
      setOnlyBlocked(Boolean(options?.onlyBlocked));
      if (options?.showFallbacks !== undefined) setShowFallbacks(options.showFallbacks);
      setExpandedColumns({});
    },
    [navigation],
  );

  const issuesByStatus = useMemo(() => {
    const map = new Map<string, Issue[]>();
    if (!activeSummary) return map;
    for (const issue of activeSummary.workflowIssues) {
      const bucket = map.get(issue.status) ?? [];
      bucket.push(issue);
      map.set(issue.status, bucket);
    }
    return map;
  }, [activeSummary]);

  const displayedSteps = useMemo(() => {
    if (!activeSummary) return [];
    const base = showFallbacks ? activeSummary.workflow.steps : activeSummary.visibleSteps;
    if (!onlyBlocked) return base;
    return base.filter((step) => step.status_key === "blocked");
  }, [activeSummary, showFallbacks, onlyBlocked]);

  const handleStartFromStep = useCallback(
    (step: IssueWorkflowStep) => {
      if (!activeSummary) return;
      const defaultProjectId =
        activeSummary.linkedProjects.length === 1
          ? activeSummary.linkedProjects[0]!.id
          : null;
      openModal(
        "create-issue",
        buildWorkflowStepCreateSeed({
          step,
          projectId: defaultProjectId,
        }),
      );
    },
    [activeSummary, openModal],
  );

  const manageHref = `${p.settings()}?tab=workflows`;
  const isLoading = workflowsPending || projectsPending || issuesPending;
  const defaultBadgeLabel = t(($) => $.workflows.board.default_badge);
  const shouldShowDefaultBadge = (workflow: IssueWorkflow) =>
    workflow.is_default &&
    workflow.name.trim().toLowerCase() !== defaultBadgeLabel.trim().toLowerCase();

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <PageHeader className="justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Workflow aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
          <h1 className="shrink-0 text-body font-medium text-foreground">
            {t(($) => $.workflows.board.title)}
          </h1>

          {summaries.length > 0 && (
            <div
              role="group"
              aria-label={t(($) => $.workflows.board.title)}
              className="flex shrink-0 items-center rounded-md border border-border bg-muted/40 p-0.5"
            >
              <button
                type="button"
                aria-pressed={viewMode === "overview"}
                onClick={() => setViewMode("overview")}
                className={cn(
                  "inline-flex h-6 items-center gap-1 rounded-sm px-2 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  viewMode === "overview"
                    ? "bg-background text-foreground shadow-surface"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                <LayoutGrid aria-hidden="true" className="size-3" />
                {t(($) => $.workflows.board.view_overview)}
              </button>
              <button
                type="button"
                aria-pressed={viewMode === "board"}
                onClick={() => setViewMode("board")}
                className={cn(
                  "inline-flex h-6 items-center gap-1 rounded-sm px-2 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  viewMode === "board"
                    ? "bg-background text-foreground shadow-surface"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                <Columns3 aria-hidden="true" className="size-3" />
                {t(($) => $.workflows.board.view_board)}
              </button>
            </div>
          )}

          {viewMode === "board" && activeSummary && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="sm"
                    data-slot="workflow-switcher-trigger"
                    className="h-7 max-w-[240px] gap-1.5 px-2 text-label font-medium text-foreground"
                  >
                    <span className="truncate">{activeSummary.workflow.name}</span>
                    {shouldShowDefaultBadge(activeSummary.workflow) && (
                      <Badge variant="secondary" className="h-4 px-1 text-micro font-medium">
                        {defaultBadgeLabel}
                      </Badge>
                    )}
                    <ChevronDown aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
                  </Button>
                }
              />
              <DropdownMenuContent align="start" className="w-[332px] p-0">
                <div className="border-b border-border p-2">
                  <div className="flex h-7 items-center gap-1.5 rounded-md border border-input bg-background px-2 focus-within:ring-1 focus-within:ring-ring">
                    <Search aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
                    <input
                      type="text"
                      value={dropdownQuery}
                      onChange={(event) => setDropdownQuery(event.target.value)}
                      onKeyDown={(event) => {
                        if (isImeComposing(event)) return;
                        if (event.key === "Escape" && dropdownQuery) {
                          event.stopPropagation();
                          setDropdownQuery("");
                        }
                      }}
                      placeholder={t(($) => $.workflows.board.search_placeholder)}
                      aria-label={t(($) => $.workflows.board.switch_workflow)}
                      className="min-w-0 flex-1 bg-transparent text-caption text-foreground outline-none placeholder:text-muted-foreground"
                    />
                    {dropdownQuery && (
                      <button
                        type="button"
                        aria-label={t(($) => $.workflows.board.clear_search)}
                        onClick={() => setDropdownQuery("")}
                        className="inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground"
                      >
                        <X aria-hidden="true" className="size-3" />
                      </button>
                    )}
                  </div>
                  {summaries.length > 3 && (
                    <div className="mt-1.5 flex items-center gap-1">
                      {(["all", "active", "mine"] as const).map((item) => (
                        <button
                          key={item}
                          type="button"
                          onClick={() => setScope(item)}
                          className={cn(
                            "rounded-sm px-2 py-0.5 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                            scope === item
                              ? "bg-accent text-accent-foreground"
                              : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
                          )}
                        >
                          {item === "all"
                            ? t(($) => $.workflows.board.scope_all)
                            : item === "active"
                              ? t(($) => $.workflows.board.scope_active)
                              : t(($) => $.workflows.board.scope_mine)}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                <div className="max-h-[320px] overflow-y-auto p-1">
                  {dropdownSummaries.length === 0 ? (
                    <div className="flex flex-col items-center gap-2 py-6 text-center">
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.workflows.board.no_matches)}
                      </span>
                      {(dropdownQuery || scope !== "all") && (
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => {
                            setDropdownQuery("");
                            setScope("all");
                          }}
                        >
                          <RotateCcw aria-hidden="true" className="size-3" />
                          {t(($) => $.workflows.board.clear_search)}
                        </Button>
                      )}
                    </div>
                  ) : (
                    <DropdownMenuRadioGroup
                      value={activeSummary.workflow.id}
                      onValueChange={(value) => selectWorkflow(value)}
                    >
                      {dropdownSummaries.map((item) => (
                        <DropdownMenuRadioItem
                          key={item.workflow.id}
                          value={item.workflow.id}
                          className="flex flex-col items-start gap-1 py-2 pr-8"
                        >
                          <div className="flex w-full min-w-0 items-center justify-between gap-2">
                            <span className="flex min-w-0 items-center gap-1.5">
                              <span className="truncate text-caption font-medium text-foreground">
                                {item.workflow.name}
                              </span>
                              {shouldShowDefaultBadge(item.workflow) && (
                                <Badge variant="secondary" className="h-4 px-1 text-micro">
                                  {defaultBadgeLabel}
                                </Badge>
                              )}
                            </span>
                            <span className="flex shrink-0 items-center gap-1.5 text-micro tabular-nums">
                              {item.runningIssueCount > 0 && (
                                <span className="inline-flex items-center gap-0.5 text-brand">
                                  <Activity aria-hidden="true" className="size-3" />
                                  {item.runningIssueCount}
                                </span>
                              )}
                              {item.blockedIssueCount > 0 && (
                                <span className="inline-flex items-center gap-0.5 text-destructive">
                                  <AlertTriangle aria-hidden="true" className="size-3" />
                                  {item.blockedIssueCount}
                                </span>
                              )}
                              <span className="text-muted-foreground">{item.activeIssueCount}</span>
                            </span>
                          </div>
                          <div className="flex w-full items-center justify-between gap-2">
                            <span className="flex items-center gap-1">
                              {item.visibleSteps.slice(0, 6).map((step) => (
                                <StatusIcon
                                  key={step.status_key}
                                  status={step.status_key}
                                  category={categoryOf(step.status_key)}
                                  className="size-3 shrink-0"
                                />
                              ))}
                              {item.visibleSteps.length > 6 && (
                                <span className="text-micro text-muted-foreground">
                                  +{item.visibleSteps.length - 6}
                                </span>
                              )}
                            </span>
                            <span className="inline-flex shrink-0 items-center gap-1 text-micro text-muted-foreground tabular-nums">
                              <span>{item.completionPercent}%</span>
                              <FolderKanban aria-hidden="true" className="size-3" />
                              {item.linkedProjects.length}
                            </span>
                          </div>
                        </DropdownMenuRadioItem>
                      ))}
                    </DropdownMenuRadioGroup>
                  )}
                </div>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-3">
          {viewMode === "board" && activeSummary && activeSummary.fallbackSteps.length > 0 && (
            <label className="flex cursor-pointer items-center gap-2 text-caption text-muted-foreground select-none">
              <span>{t(($) => $.workflows.board.show_fallbacks)}</span>
              <Switch
                size="sm"
                checked={showFallbacks}
                onCheckedChange={(checked) => {
                  setShowFallbacks(checked);
                  if (!checked) setOnlyBlocked(false);
                }}
              />
            </label>
          )}
          {!guest && (
            <Button
              variant="outline"
              size="sm"
              className="gap-1.5"
              nativeButton={false}
              render={<AppLink href={manageHref} />}
            >
              <Settings aria-hidden="true" className="size-3.5" />
              {t(($) => $.workflows.board.manage)}
            </Button>
          )}
        </div>
      </PageHeader>

      {isLoading ? (
        <div className={cn("flex min-h-0 flex-1 gap-3 overflow-x-auto py-4", PAGE_GUTTER)}>
          {[0, 1, 2, 3].map((idx) => (
            <div
              key={idx}
              className="flex h-full w-[300px] shrink-0 flex-col gap-2 rounded-board-column bg-board-column p-3"
            >
              <Skeleton className="h-5 w-32" />
              <Skeleton className="h-24 w-full rounded-board-card" />
              <Skeleton className="h-16 w-full rounded-board-card" />
            </div>
          ))}
        </div>
      ) : !activeSummary ? (
        <CollectionPageState
          icon={Workflow}
          title={t(($) => $.workflows.board.empty_title)}
          description={t(($) => $.workflows.board.empty_description)}
          actions={
            !guest && (
              <Button
                size="sm"
                nativeButton={false}
                render={<AppLink href={manageHref} />}
              >
                <Settings aria-hidden="true" className="size-3.5" />
                {t(($) => $.workflows.board.empty_action)}
              </Button>
            )
          }
        />
      ) : viewMode === "overview" ? (
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
          <div
            className={cn(
              "grid shrink-0 grid-cols-2 divide-y divide-border border-b border-border sm:grid-cols-4 sm:divide-x sm:divide-y-0",
              PAGE_GUTTER,
            )}
          >
            <div className="py-3 pr-4">
              <div className="text-micro font-medium text-muted-foreground">
                {t(($) => $.workflows.board.kpi_workflows)}
              </div>
              <div className="mt-1 text-title font-semibold text-foreground tabular-nums">
                {workspaceTotals.workflows}
              </div>
            </div>
            <div className="py-3 sm:px-4">
              <div className="text-micro font-medium text-muted-foreground">
                {t(($) => $.workflows.board.kpi_running)}
              </div>
              <div
                className={cn(
                  "mt-1 flex items-center gap-1.5 text-title font-semibold tabular-nums",
                  workspaceTotals.running > 0 ? "text-brand" : "text-foreground",
                )}
              >
                {workspaceTotals.running > 0 && (
                  <Activity aria-hidden="true" className="size-4 shrink-0" />
                )}
                {workspaceTotals.running}
              </div>
            </div>
            <div className="py-3 pr-4 sm:px-4">
              <div className="text-micro font-medium text-muted-foreground">
                {t(($) => $.workflows.board.kpi_active)}
              </div>
              <div className="mt-1 text-title font-semibold text-foreground tabular-nums">
                {workspaceTotals.active}
              </div>
            </div>
            <div className="py-3 sm:pl-4">
              <div className="flex items-center justify-between gap-2">
                <span className="text-micro font-medium text-muted-foreground">
                  {t(($) => $.workflows.board.kpi_attention)}
                </span>
                {workspaceTotals.attention > 0 && (
                  <button
                    type="button"
                    onClick={() => setOnlyAttention((prev) => !prev)}
                    className={cn(
                      "rounded-md px-1.5 py-0.5 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                      onlyAttention
                        ? "bg-destructive text-primary-foreground"
                        : "bg-destructive/10 text-destructive hover:bg-destructive/15",
                    )}
                  >
                    {t(($) => $.workflows.board.only_attention)}
                  </button>
                )}
              </div>
              <div
                className={cn(
                  "mt-1 flex items-center gap-1.5 text-title font-semibold tabular-nums",
                  workspaceTotals.attention > 0 ? "text-destructive" : "text-foreground",
                )}
              >
                {workspaceTotals.attention > 0 && (
                  <AlertTriangle aria-hidden="true" className="size-4 shrink-0" />
                )}
                {workspaceTotals.attention}
              </div>
            </div>
          </div>

          <div
            className={cn(
              "flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border py-2",
              PAGE_GUTTER,
            )}
          >
            <div className="flex h-7 w-full max-w-[320px] items-center gap-1.5 rounded-md border border-input bg-background px-2 focus-within:ring-1 focus-within:ring-ring">
              <Search aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
              <input
                type="text"
                value={overviewQuery}
                onChange={(event) => setOverviewQuery(event.target.value)}
                onKeyDown={(event) => {
                  if (isImeComposing(event)) return;
                  if (event.key === "Escape" && overviewQuery) {
                    event.stopPropagation();
                    setOverviewQuery("");
                  }
                }}
                placeholder={t(($) => $.workflows.board.search_placeholder)}
                aria-label={t(($) => $.workflows.board.search_placeholder)}
                className="min-w-0 flex-1 bg-transparent text-caption text-foreground outline-none placeholder:text-muted-foreground"
              />
              {overviewQuery && (
                <button
                  type="button"
                  aria-label={t(($) => $.workflows.board.clear_search)}
                  onClick={() => setOverviewQuery("")}
                  className="inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground"
                >
                  <X aria-hidden="true" className="size-3" />
                </button>
              )}
            </div>

            <div className="flex items-center gap-1">
              {(["all", "active", "mine"] as const).map((item) => (
                <button
                  key={item}
                  type="button"
                  onClick={() => setScope(item)}
                  className={cn(
                    "h-6 rounded-md px-2.5 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    scope === item
                      ? "bg-accent text-accent-foreground"
                      : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
                  )}
                >
                  {item === "all"
                    ? t(($) => $.workflows.board.scope_all)
                    : item === "active"
                      ? t(($) => $.workflows.board.scope_active)
                      : t(($) => $.workflows.board.scope_mine)}
                </button>
              ))}
            </div>
          </div>

          <div className={cn("py-4", PAGE_GUTTER)}>
            {overviewSummaries.length === 0 ? (
              <div className="flex flex-col items-center gap-2 rounded-lg border border-surface-border bg-surface-raised py-12 text-center">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.workflows.board.no_matches)}
                </span>
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    setOverviewQuery("");
                    setScope("all");
                    setOnlyAttention(false);
                  }}
                >
                  <RotateCcw aria-hidden="true" className="size-3" />
                  {t(($) => $.workflows.board.clear_search)}
                </Button>
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
                {overviewSummaries.map((item) => (
                  <article
                    key={item.workflow.id}
                    data-slot="workflow-overview-card"
                    className="flex flex-col gap-3 rounded-lg border border-surface-border bg-surface-raised p-4 transition-colors hover:border-border"
                  >
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => selectWorkflow(item.workflow.id)}
                            className="truncate text-left text-label font-semibold text-foreground transition-colors outline-none hover:text-brand focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                          >
                            {item.workflow.name}
                          </button>
                          {shouldShowDefaultBadge(item.workflow) && (
                            <Badge variant="secondary" className="h-4 px-1 text-micro font-medium">
                              {defaultBadgeLabel}
                            </Badge>
                          )}
                          {item.runningIssueCount > 0 && (
                            <span className="inline-flex h-5 items-center gap-1 rounded-md bg-brand/10 px-1.5 text-micro font-medium text-brand tabular-nums">
                              <Activity aria-hidden="true" className="size-3" />
                              {t(($) => $.workflows.board.running_count, {
                                count: item.runningIssueCount,
                              })}
                            </span>
                          )}
                          {item.blockedIssueCount > 0 && (
                            <button
                              type="button"
                              onClick={() =>
                                selectWorkflow(item.workflow.id, {
                                  onlyBlocked: true,
                                  showFallbacks: true,
                                })
                              }
                              className="inline-flex h-5 items-center gap-1 rounded-md bg-destructive/10 px-1.5 text-micro font-medium text-destructive transition-colors tabular-nums hover:bg-destructive/15"
                            >
                              <AlertTriangle aria-hidden="true" className="size-3" />
                              {t(($) => $.workflows.board.blocked_count, {
                                count: item.blockedIssueCount,
                              })}
                            </button>
                          )}
                          {item.failedIssueCount > 0 && (
                            <span className="inline-flex h-5 items-center gap-1 rounded-md bg-warning-soft px-1.5 text-micro font-medium text-warning tabular-nums">
                              <AlertTriangle aria-hidden="true" className="size-3" />
                              {t(($) => $.workflows.board.failed_count, {
                                count: item.failedIssueCount,
                              })}
                            </span>
                          )}
                        </div>
                        <p className="mt-1 truncate text-caption text-muted-foreground">
                          {item.workflow.description ||
                            (item.linkedProjects.length > 0
                              ? item.linkedProjects
                                  .slice(0, INLINE_PROJECT_CHIP_LIMIT)
                                  .map((proj) => proj.title)
                                  .join(" · ")
                              : item.workflow.is_default
                                ? t(($) => $.workflows.board.no_project_issues)
                                : t(($) => $.workflows.board.no_projects))}
                        </p>
                      </div>

                      <div className="flex shrink-0 items-center gap-2">
                        <span className="text-body font-semibold text-foreground tabular-nums">
                          {item.completionPercent}%
                        </span>
                        <Button
                          variant="outline"
                          size="xs"
                          onClick={() => selectWorkflow(item.workflow.id)}
                        >
                          {t(($) => $.workflows.board.open_board)}
                        </Button>
                      </div>
                    </div>

                    <div className="space-y-1.5">
                      <StageProgressBar
                        counts={item.stageCounts}
                        ariaLabel={`${item.workflow.name} ${t(($) => $.workflows.board.progress_label)}`}
                      />
                      <div className="flex flex-wrap items-center justify-between gap-2 text-micro text-muted-foreground tabular-nums">
                        <div className="flex flex-wrap items-center gap-3">
                          <span>
                            {t(($) => $.workflows.board.stage_done)}: {item.stageCounts.done}
                          </span>
                          <span>
                            {t(($) => $.workflows.board.stage_started)}: {item.stageCounts.started}
                          </span>
                          <span>
                            {t(($) => $.workflows.board.stage_blocked)}: {item.stageCounts.blocked}
                          </span>
                          <span>
                            {t(($) => $.workflows.board.stage_unstarted)}: {item.stageCounts.unstarted}
                          </span>
                        </div>
                        <span className="inline-flex items-center gap-1">
                          <FolderKanban aria-hidden="true" className="size-3" />
                          {t(($) => $.workflows.board.projects_count, {
                            count: item.linkedProjects.length,
                          })}
                        </span>
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5 overflow-x-auto pt-1">
                      {item.visibleSteps.map((step, idx) => {
                        const stats = item.stepStats[step.status_key];
                        const hasRunning = Boolean(stats && stats.running > 0);
                        return (
                          <div key={step.status_key} className="flex shrink-0 items-center gap-1">
                            <button
                              type="button"
                              onClick={() => selectWorkflow(item.workflow.id)}
                              className={cn(
                                "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-micro transition-colors outline-none hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                                hasRunning
                                  ? "border-brand/40 bg-brand/5 text-foreground"
                                  : "border-surface-border bg-background text-muted-foreground",
                              )}
                            >
                              <StatusIcon
                                status={step.status_key}
                                category={categoryOf(step.status_key)}
                                className="size-3 shrink-0"
                              />
                              <span className="max-w-[100px] truncate">
                                {statusLabelOf(step.status_key)}
                              </span>
                              <span className="font-medium text-foreground tabular-nums">
                                {stats?.total ?? 0}
                              </span>
                              {hasRunning && (
                                <span
                                  aria-hidden="true"
                                  className="size-1.5 rounded-full bg-brand"
                                />
                              )}
                            </button>
                            {idx < item.visibleSteps.length - 1 && (
                              <ChevronRight
                                aria-hidden="true"
                                className="size-3 shrink-0 text-faint-foreground"
                              />
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </article>
                ))}
              </div>
            )}
          </div>
        </div>
      ) : (
        <>
          <div
            className={cn(
              "flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border py-2",
              PAGE_GUTTER,
            )}
          >
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              {activeSummary.runningIssueCount > 0 && (
                <span className="inline-flex h-6 items-center gap-1 rounded-md bg-brand/10 px-2 text-micro font-medium text-brand tabular-nums">
                  <Activity aria-hidden="true" className="size-3" />
                  {t(($) => $.workflows.board.running_count, {
                    count: activeSummary.runningIssueCount,
                  })}
                </span>
              )}
              {activeSummary.queuedIssueCount > 0 && (
                <span className="inline-flex h-6 items-center gap-1 rounded-md bg-muted px-2 text-micro font-medium text-muted-foreground tabular-nums">
                  <Clock aria-hidden="true" className="size-3" />
                  {t(($) => $.workflows.board.queued_count, {
                    count: activeSummary.queuedIssueCount,
                  })}
                </span>
              )}
              {activeSummary.failedIssueCount > 0 && (
                <span className="inline-flex h-6 items-center gap-1 rounded-md bg-warning-soft px-2 text-micro font-medium text-warning tabular-nums">
                  <AlertTriangle aria-hidden="true" className="size-3" />
                  {t(($) => $.workflows.board.failed_count, {
                    count: activeSummary.failedIssueCount,
                  })}
                </span>
              )}
              {activeSummary.blockedIssueCount > 0 && (
                <button
                  type="button"
                  data-slot="workflow-only-blocked-toggle"
                  onClick={() => {
                    const next = !onlyBlocked;
                    setOnlyBlocked(next);
                    if (next) setShowFallbacks(true);
                  }}
                  className={cn(
                    "inline-flex h-6 items-center gap-1 rounded-md px-2 text-micro font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    onlyBlocked
                      ? "bg-destructive text-primary-foreground"
                      : "bg-destructive/10 text-destructive hover:bg-destructive/15",
                  )}
                >
                  <AlertTriangle aria-hidden="true" className="size-3" />
                  {t(($) => $.workflows.board.blocked_count, {
                    count: activeSummary.blockedIssueCount,
                  })}
                </button>
              )}
              <div className="flex items-center gap-2 pl-1">
                <StageProgressBar
                  counts={activeSummary.stageCounts}
                  ariaLabel={`${activeSummary.workflow.name} ${t(($) => $.workflows.board.progress_label)}`}
                  className="w-24 sm:w-32"
                />
                <span className="text-micro font-medium text-foreground tabular-nums">
                  {activeSummary.completionPercent}%
                </span>
              </div>
              <span className="text-caption text-muted-foreground tabular-nums">
                {t(($) => $.workflows.board.active_count, {
                  count: activeSummary.activeIssueCount,
                })}
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              {activeSummary.linkedProjects.length === 0 ? (
                <span className="text-caption text-muted-foreground">
                  {activeSummary.workflow.is_default
                    ? t(($) => $.workflows.board.no_project_issues)
                    : t(($) => $.workflows.board.no_projects)}
                </span>
              ) : (
                <>
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.workflows.board.projects_count, {
                      count: activeSummary.linkedProjects.length,
                    })}
                  </span>
                  {activeSummary.linkedProjects
                    .slice(0, INLINE_PROJECT_CHIP_LIMIT)
                    .map((project) => (
                      <AppLink
                        key={project.id}
                        href={p.projectDetail(project.id)}
                        className="inline-flex h-6 max-w-[160px] items-center gap-1 rounded-md border border-surface-border bg-surface-raised px-2 text-micro text-foreground transition-colors hover:bg-surface-hover"
                      >
                        <ProjectIcon project={project} size="sm" className="shrink-0" />
                        <span className="truncate">{project.title}</span>
                      </AppLink>
                    ))}
                  {activeSummary.linkedProjects.length > INLINE_PROJECT_CHIP_LIMIT && (
                    <Popover>
                      <PopoverTrigger
                        render={
                          <button
                            type="button"
                            className="inline-flex h-6 items-center rounded-md border border-surface-border bg-surface-raised px-2 text-micro font-medium text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                          >
                            {t(($) => $.workflows.board.more_projects, {
                              count:
                                activeSummary.linkedProjects.length - INLINE_PROJECT_CHIP_LIMIT,
                            })}
                          </button>
                        }
                      />
                      <PopoverContent align="end" className="w-64 p-2">
                        <PopoverTitle className="px-2 pb-1.5 text-caption font-medium">
                          {t(($) => $.workflows.board.linked_projects)}
                        </PopoverTitle>
                        <div className="max-h-64 space-y-0.5 overflow-y-auto">
                          {activeSummary.linkedProjects.map((project) => (
                            <AppLink
                              key={project.id}
                              href={p.projectDetail(project.id)}
                              className="flex h-7 items-center gap-2 rounded-md px-2 text-caption text-foreground transition-colors hover:bg-surface-hover"
                            >
                              <ProjectIcon project={project} size="sm" className="shrink-0" />
                              <span className="truncate">{project.title}</span>
                            </AppLink>
                          ))}
                        </div>
                      </PopoverContent>
                    </Popover>
                  )}
                </>
              )}
            </div>
          </div>

          <div
            className={cn(
              "flex min-h-0 flex-1 overflow-x-auto overflow-y-hidden py-4",
              PAGE_GUTTER,
            )}
          >
            <div className="flex h-full items-stretch gap-3">
              {displayedSteps.map((step, index) => {
                const handler = resolveHandler(step);
                const eligibility = checkWorkflowStepEntry(step, categoryOf);
                const stepIssues = issuesByStatus.get(step.status_key) ?? [];
                const stats = activeSummary.stepStats[step.status_key];
                const isExpanded = Boolean(expandedColumns[step.status_key]);
                const visibleIssues = isExpanded
                  ? stepIssues
                  : stepIssues.slice(0, COLUMN_ISSUE_PREVIEW_LIMIT);
                const remainingCount = stepIssues.length - visibleIssues.length;
                const showDynamicRouting = Boolean(
                  step.route_by_instructions && !step.next_status_key,
                );
                const showNextArrow = index < displayedSteps.length - 1;

                return (
                  <div key={step.status_key} className="flex h-full items-stretch gap-2">
                    <section
                      data-slot="workflow-step-column"
                      data-status-key={step.status_key}
                      className="flex h-full w-[292px] shrink-0 flex-col rounded-board-column bg-board-column"
                    >
                      <header className="flex shrink-0 items-center justify-between gap-2 px-3 py-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <StatusIcon
                            status={step.status_key}
                            category={categoryOf(step.status_key)}
                            className="size-3.5 shrink-0"
                          />
                          <h2 className="truncate text-label font-medium text-foreground">
                            {statusLabelOf(step.status_key)}
                          </h2>
                          <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
                            {stepIssues.length}
                          </span>
                          {stats && stats.running > 0 && (
                            <span className="inline-flex h-4 shrink-0 items-center gap-0.5 rounded-sm bg-brand/10 px-1 text-micro font-medium text-brand tabular-nums">
                              <Activity aria-hidden="true" className="size-2.5" />
                              {stats.running}
                            </span>
                          )}
                        </div>
                        <div className="flex shrink-0 items-center gap-1 text-micro text-muted-foreground tabular-nums">
                          <span>{index + 1}</span>
                          {!eligibility.allowed && (
                            <Lock aria-hidden="true" className="size-3 text-muted-foreground" />
                          )}
                        </div>
                      </header>

                      <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-2 pb-2">
                        <div className="shrink-0 rounded-board-card border border-surface-border bg-surface-raised p-3">
                          <div className="flex items-center gap-1.5">
                            {handler.avatar ? (
                              <ActorAvatar
                                name={handler.avatar.name}
                                initials={getInitials(handler.avatar.name)}
                                avatarUrl={handler.avatar.avatarUrl}
                                isAgent={handler.avatar.isAgent}
                                isSquad={handler.avatar.isSquad}
                                size="xs"
                              />
                            ) : (
                              <span className="flex size-4 shrink-0 items-center justify-center text-muted-foreground">
                                <User aria-hidden="true" className="size-3.5" />
                              </span>
                            )}
                            <span className="truncate text-caption font-medium text-foreground">
                              {handler.label}
                            </span>
                          </div>

                          <p className="mt-1.5 line-clamp-3 text-caption leading-relaxed text-muted-foreground">
                            {step.instructions.trim() ||
                              t(($) => $.workflows.board.no_instructions)}
                          </p>

                          {showDynamicRouting && (
                            <Badge
                              variant="secondary"
                              className="mt-2 h-5 px-1.5 text-micro font-medium"
                            >
                              {t(($) => $.workflows.board.dynamic_routing)}
                            </Badge>
                          )}

                          <div className="mt-2 border-t border-border pt-2">
                            {eligibility.allowed ? (
                              !guest ? (
                                <Button
                                  variant="outline"
                                  size="xs"
                                  className="w-full gap-1.5"
                                  onClick={() => handleStartFromStep(step)}
                                >
                                  <Play aria-hidden="true" className="size-3" />
                                  {index === 0
                                    ? t(($) => $.workflows.board.start_here)
                                    : t(($) => $.workflows.board.enter_at_step)}
                                </Button>
                              ) : null
                            ) : (
                              <div className="flex items-center gap-1.5 text-micro text-muted-foreground">
                                <Lock aria-hidden="true" className="size-3 shrink-0" />
                                <span>{lockReasonLabel(eligibility.reason)}</span>
                              </div>
                            )}
                          </div>
                        </div>

                        {stepIssues.length === 0 ? (
                          <div className="py-6 text-center text-caption text-muted-foreground">
                            {onlyBlocked
                              ? t(($) => $.workflows.board.no_blocked_in_step)
                              : t(($) => $.workflows.board.empty_step)}
                          </div>
                        ) : (
                          <>
                            {visibleIssues.map((issue) => {
                              const assignee = resolveAssignee(issue);
                              const project = issue.project_id
                                ? projectsById.get(issue.project_id)
                                : undefined;
                              const execState = executionMap.get(issue.id) ?? null;
                              const position = deriveIssueStepPosition(
                                issue.status,
                                activeSummary.visibleSteps,
                              );
                              return (
                                <AppLink
                                  key={issue.id}
                                  href={p.issueDetail(issueRouteRef(issue))}
                                  className="block shrink-0 rounded-board-card border border-surface-border bg-surface-raised p-3 transition-colors outline-none hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                                >
                                  <div className="flex items-center justify-between gap-2">
                                    <div className="flex min-w-0 items-center gap-1.5">
                                      <span className="shrink-0 text-micro font-medium text-muted-foreground tabular-nums">
                                        {issue.identifier}
                                      </span>
                                      {executionBadge(execState)}
                                    </div>
                                    {position && (
                                      <span className="shrink-0 text-micro text-muted-foreground tabular-nums">
                                        {t(($) => $.workflows.board.step_progress, {
                                          current: position.stepIndex,
                                          total: position.totalSteps,
                                        })}
                                      </span>
                                    )}
                                  </div>
                                  <div className="mt-1 line-clamp-2 text-caption font-medium text-foreground">
                                    {issue.title}
                                  </div>
                                  {position && (
                                    <div className="mt-2 h-1 w-full overflow-hidden rounded-sm bg-muted">
                                      <div
                                        className={cn(
                                          "h-full",
                                          execState === "failed"
                                            ? "bg-destructive"
                                            : execState === "running"
                                              ? "bg-brand"
                                              : "bg-muted-foreground/40",
                                        )}
                                        style={{ width: `${position.percent}%` }}
                                      />
                                    </div>
                                  )}
                                  {(assignee ||
                                    (project && activeSummary.linkedProjects.length > 1)) && (
                                    <div className="mt-2 flex items-center justify-between gap-2">
                                      <span className="flex min-w-0 items-center gap-1.5">
                                        {assignee && (
                                          <>
                                            <ActorAvatar
                                              name={assignee.name}
                                              initials={getInitials(assignee.name)}
                                              avatarUrl={assignee.avatarUrl}
                                              isAgent={assignee.isAgent}
                                              isSquad={assignee.isSquad}
                                              size="xs"
                                            />
                                            <span className="truncate text-micro text-muted-foreground">
                                              {assignee.name}
                                            </span>
                                          </>
                                        )}
                                      </span>
                                      {project && activeSummary.linkedProjects.length > 1 && (
                                        <span className="truncate text-micro text-muted-foreground">
                                          {project.title}
                                        </span>
                                      )}
                                    </div>
                                  )}
                                </AppLink>
                              );
                            })}
                            {remainingCount > 0 && (
                              <Button
                                variant="ghost"
                                size="xs"
                                className="w-full text-muted-foreground"
                                onClick={() =>
                                  setExpandedColumns((prev) => ({
                                    ...prev,
                                    [step.status_key]: true,
                                  }))
                                }
                              >
                                {t(($) => $.workflows.board.show_more_issues, {
                                  count: remainingCount,
                                })}
                              </Button>
                            )}
                            {isExpanded && stepIssues.length > COLUMN_ISSUE_PREVIEW_LIMIT && (
                              <Button
                                variant="ghost"
                                size="xs"
                                className="w-full text-muted-foreground"
                                onClick={() =>
                                  setExpandedColumns((prev) => ({
                                    ...prev,
                                    [step.status_key]: false,
                                  }))
                                }
                              >
                                {t(($) => $.workflows.board.show_fewer_issues)}
                              </Button>
                            )}
                          </>
                        )}
                      </div>
                    </section>
                    {showNextArrow && (
                      <div className="flex shrink-0 items-start pt-3 text-faint-foreground">
                        <ChevronRight aria-hidden="true" className="size-3.5" />
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </>
      )}
    </div>
  );
}
