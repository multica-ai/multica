"use client";

import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import {
  ArrowLeft,
  ArrowUpRight,
  CheckCircle2,
  FileText,
  Filter,
  Layers,
  Maximize2,
  Minimize2,
  Plus,
  Search,
  X,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Separator } from "@multica/ui/components/ui/separator";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@multica/ui/components/ui/resizable";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { issueListOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  getIssueSurfaceViewStateRegistrySnapshot,
  getIssueSurfaceViewStore,
} from "@multica/core/issues/stores/surface-view-store";
import {
  createScopedIssueViewStore,
  type FilterSnapshot,
  type IssueViewState,
  type NegatableFilterDimension,
} from "@multica/core/issues/stores/view-store";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { issueScopeKey } from "@multica/core/issues/surface/scope";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { projectKeys } from "@multica/core/projects/queries";
import { useModalStore } from "@multica/core/modals";
import type { Issue, Project, ProjectStatus, UpdateProjectRequest } from "@multica/core/types";
import { IssueDetail } from "../../issues/components/issue-detail";
import { IssueFilterMenu } from "../../issues/components/issues-header";
import {
  IssueSurface,
  IssueSurfaceWithStore,
  type IssueSurfaceRenderContext,
} from "../../issues/surface/issue-surface";
import {
  IssuePeekActionsContext,
  IssuePeekIdContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../../issues/surface/peek-context";
import { IssueViewHeader } from "../../issue-views/view-header";
import { PAGE_GUTTER } from "../../layout/page-header";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { ArchivedProjectNotice, ArchivedProjectTag } from "./project-archive";
import { ProjectOverviewHeader } from "./project-overview";
import type { BreakdownFilter } from "./project-progress-section";
import { ProjectWorkbenchChat } from "./project-workbench-chat";
import { ProjectWorkbenchOverview } from "./project-workbench-overview";
import {
  readSavedWorkbenchExpanded,
  readSavedWorkbenchTab,
  saveWorkbenchExpanded,
  saveWorkbenchTab,
  type WorkbenchRightTab,
} from "./workbench-storage";

export const PROJECT_WORKBENCH_LAYOUT_ID = "multica_project_workbench_layout";

const WORKBENCH_HIDDEN_FILTER_FIELDS: readonly NegatableFilterDimension[] = ["project"];
const WORKBENCH_ISSUE_BASELINE = baselineFromQuery({});
const FULL_PROJECT_MODES = ["list", "board", "table", "swimlane", "gantt"] as const;
const FULL_TAB_TRIGGER_CLASS = "h-full rounded-none px-2.5";

function createWorkbenchIssueStore(collapsedTerminalStatuses: string[]) {
  return createScopedIssueViewStore({
    viewMode: "list",
    grouping: "status",
    statusFilters: [],
    priorityFilters: [],
    assigneeFilters: [],
    includeNoAssignee: false,
    creatorFilters: [],
    projectFilters: [],
    includeNoProject: false,
    labelFilters: [],
    relationFilters: [],
    dueDateFilters: [],
    negatedFilters: [],
    propertyFilters: {},
    advancedFilter: null,
    dateFilter: null,
    agentRunningFilter: false,
    unreadFilter: false,
    showSubIssues: true,
    hiddenStatuses: [],
    listCollapsedStatuses: collapsedTerminalStatuses,
  });
}

function extractFilterSnapshot(state: IssueViewState): FilterSnapshot {
  return {
    assigneeTypeFilter: state.assigneeTypeFilter,
    statusFilters: [...state.statusFilters],
    priorityFilters: [...state.priorityFilters],
    assigneeFilters: [...state.assigneeFilters],
    includeNoAssignee: state.includeNoAssignee,
    creatorFilters: [...state.creatorFilters],
    projectFilters: [...state.projectFilters],
    includeNoProject: state.includeNoProject,
    projectStatusFilters: [...state.projectStatusFilters],
    labelFilters: [...state.labelFilters],
    relationFilters: [...state.relationFilters],
    dueDateFilters: [...state.dueDateFilters],
    negatedFilters: [...state.negatedFilters],
    propertyFilters: { ...state.propertyFilters },
    advancedFilter: state.advancedFilter,
    agentRunningFilter: state.agentRunningFilter,
    agentIdleFilter: state.agentIdleFilter,
    unreadFilter: state.unreadFilter,
    dateFilter: state.dateFilter,
  };
}

interface ProjectWorkbenchProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  onStatusChange: (status: ProjectStatus) => void;
  onOpenWorkflow: () => void;
  menu?: ReactNode;
}

/**
 * Compact toolbar for the Project Workbench right-pane Issues list:
 * search input + native IssueFilterMenu.
 */
function WorkbenchIssuesToolbar({
  search,
  onSearchChange,
  context,
}: {
  search: string;
  onSearchChange: (value: string) => void;
  context: IssueSurfaceRenderContext;
}) {
  const { t } = useT("projects");
  const activeFilterCount = useViewStore((s) => {
    let count = 0;
    if (s.statusFilters.length > 0) count++;
    if (s.priorityFilters.length > 0) count++;
    if (s.assigneeFilters.length > 0 || s.includeNoAssignee) count++;
    if (s.assigneeTypeFilter && s.assigneeTypeFilter !== "all") count++;
    if (s.creatorFilters.length > 0) count++;
    if (s.labelFilters.length > 0) count++;
    if (s.relationFilters.length > 0) count++;
    if (s.dueDateFilters.length > 0 || s.dateFilter) count++;
    if (s.unreadFilter) count++;
    if (s.agentRunningFilter) count++;
    if (s.agentIdleFilter) count++;
    if (s.advancedFilter && s.advancedFilter.children.length > 0) count++;
    count += Object.keys(s.propertyFilters).length;
    return count;
  });

  return (
    <div
      data-testid="project-workbench-issues-toolbar"
      className="flex shrink-0 items-center gap-2 border-b border-border/60 px-4 py-2"
    >
      <div className="relative flex min-w-0 flex-1 items-center">
        <Search className="pointer-events-none absolute left-2.5 size-3.5 text-faint-foreground" />
        <input
          type="text"
          value={search}
          data-testid="project-workbench-issues-search"
          onChange={(e) => onSearchChange(e.target.value)}
          placeholder={t(($) => $.workbench.issues_search_placeholder)}
          className="h-7 w-full rounded-md border border-border bg-surface pr-7 pl-8 text-caption text-foreground placeholder:text-faint-foreground focus:border-foreground/25 focus:outline-none"
        />
        {search && (
          <button
            type="button"
            aria-label={t(($) => $.workbench.clear_search)}
            onClick={() => onSearchChange("")}
            className="absolute right-1.5 inline-flex size-4 items-center justify-center rounded-sm text-faint-foreground hover:text-foreground"
          >
            <X className="size-3" />
          </button>
        )}
      </div>

      <IssueFilterMenu
        scopedIssues={context.issues}
        showAssigneeType
        hiddenFields={WORKBENCH_HIDDEN_FILTER_FIELDS}
        trigger={
          <button
            type="button"
            data-testid="project-workbench-issues-filter-btn"
            className={cn(
              "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md border px-2.5 text-caption transition-colors cursor-pointer",
              activeFilterCount > 0
                ? "border-foreground/25 bg-surface-selected font-medium text-foreground"
                : "border-border bg-surface text-muted-foreground hover:bg-surface-hover hover:text-foreground",
            )}
          >
            <Filter className="size-3.5" />
            <span>{t(($) => $.workbench.filter)}</span>
            {activeFilterCount > 0 && (
              <span className="rounded-full bg-foreground/10 px-1.5 text-micro tabular-nums text-foreground">
                {activeFilterCount}
              </span>
            )}
          </button>
        }
      />
    </div>
  );
}

/**
 * Dual-pane Project Workbench V0 (MUL-11612) with Expand Project ↔ Restore split:
 * - Default dual-pane: Left 1:1 Lead Agent chat | Right Overview + compact List-only Issues
 * - Expanded full mode: Hides chat pane, restores full native Project view
 *   (Overview with inline properties + Progress, or Issues with List/Board/Table/Swimlane/Gantt),
 *   remembering each project's full-view mode preference and offering Restore split in-place.
 */
export function ProjectWorkbench({
  project,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  menu,
}: ProjectWorkbenchProps) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const qc = useQueryClient();
  const openModal = useModalStore((s) => s.open);
  const statusCatalog = useIssueStatuses(wsId);

  const [rightTab, setRightTab] = useState<WorkbenchRightTab>(() =>
    readSavedWorkbenchTab(project.id),
  );
  const [expanded, setExpanded] = useState<boolean>(() =>
    readSavedWorkbenchExpanded(project.id),
  );
  const [selectedIssueId, setSelectedIssueId] = useState<string | null>(null);
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [swappingLead, setSwappingLead] = useState(false);

  // Sync per-project saved tab & expanded state when navigating between projects.
  useEffect(() => {
    setRightTab(readSavedWorkbenchTab(project.id));
    setExpanded(readSavedWorkbenchExpanded(project.id));
    setSelectedIssueId(null);
    setIssueSearch("");
  }, [project.id]);

  const handleSelectTab = useCallback(
    (tab: WorkbenchRightTab) => {
      setRightTab(tab);
      saveWorkbenchTab(project.id, tab);
    },
    [project.id],
  );

  const issueScope = useMemo(
    () => ({ type: "project" as const, projectId: project.id }),
    [project.id],
  );
  const fullScopeKey = useMemo(() => issueScopeKey(issueScope), [issueScope]);

  // Per-project isolated compact list store: strictly List mode, Done & Cancelled start collapsed.
  const workbenchIssueStore = useMemo(() => {
    const terminalStatuses = statusCatalog.statuses
      .filter((entry) => entry.category === "done" || entry.category === "closed")
      .map((entry) => entry.key);
    return createWorkbenchIssueStore(
      terminalStatuses.length > 0 ? terminalStatuses : ["done", "cancelled"],
    );
    // Recreate only when switching projects (not on every catalog refresh).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project.id]);

  const handleExpandProject = useCallback(() => {
    const hasPersistedSurface = Boolean(
      getIssueSurfaceViewStateRegistrySnapshot()[fullScopeKey],
    );
    const fullStore = getIssueSurfaceViewStore(fullScopeKey);
    const filters = extractFilterSnapshot(workbenchIssueStore.getState());
    fullStore.setState(
      hasPersistedSurface ? filters : { ...filters, viewMode: "list" },
    );
    setSelectedIssueId(null);
    setExpanded(true);
    saveWorkbenchExpanded(project.id, true);
  }, [fullScopeKey, project.id, workbenchIssueStore]);

  const handleRestoreSplit = useCallback(() => {
    const fullStore = getIssueSurfaceViewStore(fullScopeKey);
    workbenchIssueStore.setState(extractFilterSnapshot(fullStore.getState()));
    setRightPanelOpen(true);
    setExpanded(false);
    saveWorkbenchExpanded(project.id, false);
  }, [fullScopeKey, project.id, workbenchIssueStore]);

  const handleBreakdownFilter = useCallback(
    (filter: BreakdownFilter) => {
      const applyToStore = (
        store: ReturnType<typeof getIssueSurfaceViewStore>,
        defaultToListIfUntouched: boolean,
      ) => {
        store.getState().clearFilters();
        const patch: Partial<IssueViewState> = {};
        if (filter.kind === "assignee") {
          patch.assigneeFilters = [{ type: filter.type, id: filter.id }];
        } else if (filter.kind === "unassigned") {
          patch.includeNoAssignee = true;
        } else {
          patch.labelFilters = [filter.id];
        }
        if (defaultToListIfUntouched) {
          patch.viewMode = "list";
        }
        store.setState(patch);
      };

      const hasPersistedSurface = Boolean(
        getIssueSurfaceViewStateRegistrySnapshot()[fullScopeKey],
      );
      applyToStore(workbenchIssueStore, false);
      applyToStore(getIssueSurfaceViewStore(fullScopeKey), !hasPersistedSurface);
      handleSelectTab("issues");
    },
    [fullScopeKey, handleSelectTab, workbenchIssueStore],
  );

  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: PROJECT_WORKBENCH_LAYOUT_ID,
  });

  const { data: allIssues = [] } = useQuery(issueListOptions(wsId));

  const projectIssues = useMemo(
    () => allIssues.filter((i) => i.project_id === project.id),
    [allIssues, project.id],
  );
  const projectIssueStatusKey = useMemo(
    () => projectIssues.map((i) => `${i.id}:${i.status}`).join("|"),
    [projectIssues],
  );

  const totalIssueCount = Math.max(projectIssues.length, project.issue_count ?? 0);

  const selectedIssue = useMemo<Issue | null>(
    () =>
      projectIssues.find((i) => i.id === selectedIssueId) ??
      allIssues.find((i) => i.id === selectedIssueId) ??
      null,
    [allIssues, projectIssues, selectedIssueId],
  );

  const peekActions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId) => {
        setRightPanelOpen(true);
        setSelectedIssueId(issueId);
      },
      toggle: (issueId) => {
        setRightPanelOpen(true);
        setSelectedIssueId((prev) => (prev === issueId ? null : issueId));
      },
      close: () => setSelectedIssueId(null),
      publishColumns: () => {},
    }),
    [],
  );

  const handleSwapLeadAgent = useCallback(
    async (agentId: string) => {
      if (swappingLead || agentId === project.lead_agent_id) return;
      setSwappingLead(true);
      try {
        const updated = await api.updateProject(project.id, { lead_agent_id: agentId });
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
        qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
        toast.success(t(($) => $.workbench.lead_switched));
      } catch (err) {
        toast.error(err instanceof Error ? err.message : t(($) => $.workbench.lead_switch_failed));
      } finally {
        setSwappingLead(false);
      }
    },
    [project.id, project.lead_agent_id, qc, swappingLead, t, wsId],
  );

  const isArchived = Boolean(project.archived_at);
  const sessionId = project.chat_session_id ?? "";

  const renderIssuesHeader = useCallback(
    (context: IssueSurfaceRenderContext) => (
      <WorkbenchIssuesToolbar
        search={issueSearch}
        onSearchChange={setIssueSearch}
        context={context}
      />
    ),
    [issueSearch],
  );

  const renderIssuesEmpty = useCallback(
    () => (
      <div
        data-testid="project-workbench-issues-empty"
        className="flex flex-1 flex-col items-center justify-center px-6 text-center"
      >
        <div className="flex size-9 items-center justify-center rounded-lg border border-border bg-surface text-muted-foreground">
          <Layers className="size-4" />
        </div>
        <div className="mt-3 text-label font-medium text-foreground">
          {issueSearch.trim()
            ? t(($) => $.workbench.issues_empty_filtered_title)
            : t(($) => $.workbench.issues_empty_title)}
        </div>
        <p className="mt-1 max-w-sm text-caption text-muted-foreground">
          {issueSearch.trim()
            ? t(($) => $.workbench.issues_empty_filtered_hint)
            : t(($) => $.workbench.issues_empty_hint)}
        </p>
      </div>
    ),
    [issueSearch, t],
  );

  // Expanded full-width mode: hides chat pane, preserves workspace nav, offers Restore split in-place.
  if (expanded) {
    const fullProjectTabs = (
      <Tabs
        value={rightTab}
        onValueChange={(value) => handleSelectTab(value as WorkbenchRightTab)}
        className="min-w-0 self-stretch"
      >
        <TabsList
          variant="line"
          className="min-w-0 max-w-full justify-start gap-0 overflow-x-auto p-0 group-data-horizontal/tabs:h-full"
        >
          <TabsTrigger
            value="overview"
            data-testid="project-workbench-tab-overview"
            className={FULL_TAB_TRIGGER_CLASS}
          >
            {t(($) => $.workbench.tab_overview)}
          </TabsTrigger>
          <TabsTrigger
            value="issues"
            data-testid="project-workbench-tab-issues"
            className={FULL_TAB_TRIGGER_CLASS}
          >
            {t(($) => $.workbench.tab_issues)}
            {totalIssueCount > 0 && (
              <span className="tabular-nums text-muted-foreground">{totalIssueCount}</span>
            )}
          </TabsTrigger>
        </TabsList>
      </Tabs>
    );

    const restoreSplitButton = (
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type="button"
              variant="outline"
              size="sm"
              data-testid="project-workbench-restore-split-btn"
              onClick={handleRestoreSplit}
              className="h-7 gap-1.5 px-2.5 text-caption"
            >
              <Minimize2 className="size-3.5 text-muted-foreground" />
              <span>{t(($) => $.workbench.restore_split)}</span>
            </Button>
          }
        />
        <TooltipContent side="bottom">{t(($) => $.workbench.restore_split_tooltip)}</TooltipContent>
      </Tooltip>
    );

    const searchChip = issueSearch.trim() ? (
      <span className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-surface px-2 text-caption text-foreground">
        <Search className="size-3 text-muted-foreground" />
        <span className="max-w-[140px] truncate">{issueSearch.trim()}</span>
        <button
          type="button"
          aria-label={t(($) => $.workbench.clear_search)}
          onClick={() => setIssueSearch("")}
          className="inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground cursor-pointer"
        >
          <X className="size-3" />
        </button>
      </span>
    ) : null;

    return (
      <div
        data-mc="object-page"
        data-type="project"
        data-testid="project-workbench-expanded"
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col bg-page-canvas"
      >
        {rightTab === "overview" ? (
          <>
            <ProjectOverviewHeader
              project={project}
              tabs={fullProjectTabs}
              menu={menu}
              badge={isArchived ? <ArchivedProjectTag /> : undefined}
              trailing={
                <div className="flex items-center gap-1.5">
                  {!isArchived && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      data-testid="project-workbench-new-issue-btn"
                      onClick={() => openModal("create-issue", { project_id: project.id })}
                      className="h-7 gap-1 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <Plus className="size-3.5" />
                      <span>{t(($) => $.workbench.new_issue)}</span>
                    </Button>
                  )}
                  <Separator orientation="vertical" className="data-vertical:h-4 data-vertical:self-center" />
                  {restoreSplitButton}
                </div>
              }
            />
            {isArchived && (
              <div className={cn("shrink-0 pt-2", PAGE_GUTTER)}>
                <ArchivedProjectNotice project={project} />
              </div>
            )}
            <ProjectWorkbenchOverview
              project={project}
              onUpdate={onUpdate}
              onStatusChange={onStatusChange}
              onOpenWorkflow={onOpenWorkflow}
              onBreakdownFilter={handleBreakdownFilter}
              expanded
            />
          </>
        ) : (
          <IssueSurface
            scope={issueScope}
            modes={[...FULL_PROJECT_MODES]}
            allowCreate={!isArchived}
            search={issueSearch}
            renderHeader={({ controller }) => (
              <>
                <IssueViewHeader
                  controller={controller}
                  base={{ kind: "project", project }}
                  baseBadge={isArchived ? <ArchivedProjectTag /> : undefined}
                  hideCreate={isArchived}
                  afterTitle={fullProjectTabs}
                  baseMenu={menu}
                  trailing={
                    <div className="flex items-center gap-1.5">
                      {searchChip}
                      {restoreSplitButton}
                    </div>
                  }
                />
                {isArchived && (
                  <div className={cn("shrink-0 pt-2", PAGE_GUTTER)}>
                    <ArchivedProjectNotice project={project} />
                  </div>
                )}
              </>
            )}
          />
        )}
      </div>
    );
  }

  const rightPane = (
    <section
      aria-label={t(($) => $.workbench.tabs_aria)}
      data-testid="project-workbench-right"
      className="@container/workbench-right relative flex h-full min-h-0 min-w-0 flex-col border-l border-border bg-page-canvas"
    >
      {/* In-place IssueDetail Peek — overlays right pane at z-20 so the Issues
          list keeps its measured Virtuoso viewport, filters, and scroll position underneath. */}
      {selectedIssueId && (
        <div
          className="absolute inset-0 z-20 flex h-full min-h-0 min-w-0 flex-col bg-page-canvas"
          data-testid="project-workbench-issue-detail"
        >
          <IssueDetail
            key={selectedIssueId}
            issueId={selectedIssueId}
            variant="peek"
            defaultSidebarOpen={false}
            onDelete={() => setSelectedIssueId(null)}
            leadingAction={
              <button
                type="button"
                data-testid="project-workbench-back-btn"
                onClick={() => setSelectedIssueId(null)}
                className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
              >
                <ArrowLeft className="size-3.5" />
                <span>
                  {rightTab === "overview"
                    ? t(($) => $.workbench.tab_overview)
                    : t(($) => $.workbench.tab_issues)}
                </span>
              </button>
            }
            trailingActions={
              selectedIssue ? (
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <AppLink
                        href={wsPaths.issueDetail(issueRouteRef(selectedIssue))}
                        aria-label={t(($) => $.workbench.open_full_page)}
                        className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                      >
                        <ArrowUpRight className="size-3.5" />
                      </AppLink>
                    }
                  />
                  <TooltipContent side="bottom">{t(($) => $.workbench.open_full_page)}</TooltipContent>
                </Tooltip>
              ) : undefined
            }
          />
        </div>
      )}

      {/* Main Tabs Surface */}
      <div
        aria-hidden={Boolean(selectedIssueId)}
        inert={Boolean(selectedIssueId) || undefined}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        {/* 48px Header — Overview + Issues | + New issue + Expand project */}
        <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
          <div className="flex min-w-0 items-center gap-1">
            {(
              [
                { id: "overview", label: t(($) => $.workbench.tab_overview), icon: FileText },
                {
                  id: "issues",
                  label: t(($) => $.workbench.tab_issues),
                  icon: CheckCircle2,
                  count: totalIssueCount > 0 ? totalIssueCount : undefined,
                },
              ] as const
            ).map((tab) => {
              const Icon = tab.icon;
              const active = rightTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  data-testid={`project-workbench-tab-${tab.id}`}
                  onClick={() => handleSelectTab(tab.id)}
                  className={cn(
                    "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2.5 text-label transition-colors cursor-pointer",
                    active
                      ? "bg-surface-selected font-medium text-foreground"
                      : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                  )}
                >
                  <Icon className="size-3.5 text-muted-foreground" />
                  <span>{tab.label}</span>
                  {"count" in tab && tab.count !== undefined && (
                    <span className="text-micro tabular-nums text-faint-foreground">
                      {tab.count}
                    </span>
                  )}
                </button>
              );
            })}
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {!isArchived && (
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      data-testid="project-workbench-new-issue-btn"
                      aria-label={t(($) => $.workbench.new_issue)}
                      onClick={() => openModal("create-issue", { project_id: project.id })}
                      className="h-7 gap-1 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <Plus className="size-3.5" />
                      <span className="hidden @min-[360px]/workbench-right:inline">
                        {t(($) => $.workbench.new_issue)}
                      </span>
                    </Button>
                  }
                />
                <TooltipContent side="bottom">{t(($) => $.workbench.new_issue)}</TooltipContent>
              </Tooltip>
            )}

            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    data-testid="project-workbench-expand-btn"
                    aria-label={t(($) => $.workbench.expand_project)}
                    onClick={handleExpandProject}
                    className="h-7 gap-1.5 px-2 text-caption text-muted-foreground hover:text-foreground"
                  >
                    <Maximize2 className="size-3.5" />
                    <span className="hidden @min-[480px]/workbench-right:inline">
                      {t(($) => $.workbench.expand_project)}
                    </span>
                  </Button>
                }
              />
              <TooltipContent side="bottom">
                {t(($) => $.workbench.expand_project_tooltip)}
              </TooltipContent>
            </Tooltip>
          </div>
        </header>

        {/* TAB 1: OVERVIEW (Inline Core Properties + Living Markdown + Resources + Progress) */}
        {rightTab === "overview" && (
          <ProjectWorkbenchOverview
            project={project}
            onUpdate={onUpdate}
            onStatusChange={onStatusChange}
            onOpenWorkflow={onOpenWorkflow}
            onBreakdownFilter={handleBreakdownFilter}
          />
        )}

        {/* TAB 2: ISSUES (Strictly List mode in dual-pane right column) */}
        {rightTab === "issues" && (
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
            <IssueSurfaceWithStore
              store={workbenchIssueStore}
              baseline={WORKBENCH_ISSUE_BASELINE}
              scope={issueScope}
              modes={["list"]}
              createDefaults={{ project_id: project.id }}
              allowCreate={!isArchived}
              search={issueSearch}
              compact
              externalPeekHost
              renderHeader={renderIssuesHeader}
              renderEmpty={renderIssuesEmpty}
              batchToolbar="list"
            />
          </div>
        )}
      </div>
    </section>
  );

  return (
    <IssuePeekActionsContext.Provider value={peekActions}>
      <IssuePeekIdContext.Provider value={selectedIssueId}>
        <IssuePeekPreferPlainClickContext.Provider value={true}>
          <div
            data-mc="object-page"
            data-type="project"
            data-testid="project-workbench"
            className="flex h-full min-h-0 min-w-0 flex-1"
          >
            <ResizablePanelGroup
              orientation="horizontal"
              className="min-h-0 flex-1"
              defaultLayout={rightPanelOpen ? defaultLayout : undefined}
              onLayoutChanged={rightPanelOpen ? onLayoutChanged : undefined}
            >
              <ResizablePanel id="chat" defaultSize={rightPanelOpen ? 48 : 100} minSize={32}>
                <ProjectWorkbenchChat
                  project={project}
                  sessionId={sessionId}
                  onSwapLeadAgent={handleSwapLeadAgent}
                  projectIssueStatusKey={projectIssueStatusKey}
                  swappingLead={swappingLead}
                  menu={menu}
                  rightPanelOpen={rightPanelOpen}
                  onToggleRightPanel={() => setRightPanelOpen((v) => !v)}
                />
              </ResizablePanel>
              {rightPanelOpen && (
                <>
                  <ResizableHandle />
                  <ResizablePanel id="workspace" defaultSize={52} minSize={30}>
                    {rightPane}
                  </ResizablePanel>
                </>
              )}
            </ResizablePanelGroup>
          </div>
        </IssuePeekPreferPlainClickContext.Provider>
      </IssuePeekIdContext.Provider>
    </IssuePeekActionsContext.Provider>
  );
}
