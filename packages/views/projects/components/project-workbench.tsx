"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import {
  ArrowLeft,
  ArrowUpRight,
  CheckCircle2,
  FileText,
  Filter,
  Layers,
  Plus,
  RefreshCw,
  Search,
  X,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@multica/ui/components/ui/resizable";
import { toast } from "sonner";
import { ApiError, api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { issueListOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  createScopedIssueViewStore,
  type NegatableFilterDimension,
} from "@multica/core/issues/stores/view-store";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { projectKeys } from "@multica/core/projects/queries";
import { useModalStore } from "@multica/core/modals";
import type { Issue, Project, UpdateProjectRequest } from "@multica/core/types";
import { ContentEditor, type ContentEditorRef } from "../../editor";
import { IssueDetail } from "../../issues/components/issue-detail";
import { IssueFilterMenu } from "../../issues/components/issues-header";
import { IssueSurfaceWithStore, type IssueSurfaceRenderContext } from "../../issues/surface/issue-surface";
import {
  IssuePeekActionsContext,
  IssuePeekIdContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../../issues/surface/peek-context";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { ProjectResourcesSection } from "./project-resources-section";
import { ProjectWorkbenchChat } from "./project-workbench-chat";

export const PROJECT_WORKBENCH_LAYOUT_ID = "multica_project_workbench_layout";

type WorkbenchRightTab = "overview" | "issues";

const WORKBENCH_TAB_STORAGE_PREFIX = "multica_project_workbench_tab:";
const WORKBENCH_HIDDEN_FILTER_FIELDS: readonly NegatableFilterDimension[] = ["project"];
const WORKBENCH_ISSUE_BASELINE = baselineFromQuery({});

function readSavedWorkbenchTab(projectId: string): WorkbenchRightTab {
  if (typeof window === "undefined") return "overview";
  try {
    const saved = window.localStorage.getItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`);
    if (saved === "overview" || saved === "issues") return saved;
  } catch {
    // Ignore storage access failures in private contexts.
  }
  return "overview";
}

function saveWorkbenchTab(projectId: string, tab: WorkbenchRightTab): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`, tab);
  } catch {
    // Ignore storage write failures.
  }
}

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

interface ProjectWorkbenchProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  menu?: ReactNode;
}

/**
 * Compact toolbar for the Project Workbench right-pane Issues list:
 * search input + native IssueFilterMenu + "Running only" quick toggle.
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
 * Dual-pane Project Workbench V0 (MUL-11612):
 * - Left pane: 1:1 Lead Agent chat bound to the Project
 * - Right pane: Overview (first/default, with collapsible Resources) + Issues
 *   (reusing Multica's native Issue List View in compact right-pane layout) +
 *   in-place IssueDetail peek preserving list state on return.
 */
export function ProjectWorkbench({ project, onUpdate, menu }: ProjectWorkbenchProps) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const qc = useQueryClient();
  const openModal = useModalStore((s) => s.open);
  const statusCatalog = useIssueStatuses(wsId);

  const [rightTab, setRightTab] = useState<WorkbenchRightTab>(() =>
    readSavedWorkbenchTab(project.id),
  );
  const [selectedIssueId, setSelectedIssueId] = useState<string | null>(null);
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [swappingLead, setSwappingLead] = useState(false);
  const [overviewConflict, setOverviewConflict] = useState<{
    currentRevision: number;
    currentDescription: string;
  } | null>(null);

  const overviewEditorRef = useRef<ContentEditorRef>(null);

  // Sync saved tab when navigating between projects.
  useEffect(() => {
    setRightTab(readSavedWorkbenchTab(project.id));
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

  // Per-project isolated issue list store: Done & Cancelled start collapsed.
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

  const handleOverviewSave = useCallback(
    async (md: string) => {
      const nextDesc = md.trim() ? md : null;
      if (nextDesc === (project.description ?? null)) return;
      try {
        const updated = await api.updateProject(project.id, {
          description: nextDesc,
          expected_description_revision: project.description_revision ?? 0,
        });
        setOverviewConflict(null);
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
      } catch (err) {
        if (err instanceof ApiError && err.status === 409) {
          const refreshed = await api.getProject(project.id).catch(() => null);
          setOverviewConflict({
            currentRevision:
              refreshed?.description_revision ?? (project.description_revision ?? 0) + 1,
            currentDescription: refreshed?.description ?? "",
          });
          if (refreshed) {
            qc.setQueryData(projectKeys.detail(wsId, project.id), refreshed);
          }
          return;
        }
        onUpdate({ description: nextDesc });
      }
    },
    [onUpdate, project.description, project.description_revision, project.id, qc, wsId],
  );

  const isArchived = Boolean(project.archived_at);
  const sessionId = project.chat_session_id ?? "";

  const issueScope = useMemo(
    () => ({ type: "project" as const, projectId: project.id }),
    [project.id],
  );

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

  const rightPane = (
    <section
      aria-label={t(($) => $.workbench.tabs_aria)}
      data-testid="project-workbench-right"
      className="relative flex h-full min-h-0 min-w-0 flex-col border-l border-border bg-page-canvas"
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
        {/* 48px Header — Overview (first/default) + Issues (total count) | + New issue */}
        <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
          <div className="flex items-center gap-1">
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
                    "inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-label transition-colors cursor-pointer",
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
        </header>

        {/* TAB 1: OVERVIEW (Collapsible Resources + Living Markdown Brief) */}
        {rightTab === "overview" && (
          <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
            <div className="mx-auto max-w-2xl space-y-5">
              {/* Collapsible Project Resources tucked cleanly at the top of Overview */}
              <div className="border-b border-border/60 pb-4">
                <ProjectResourcesSection
                  projectId={project.id}
                  readOnly={isArchived}
                  defaultOpen={false}
                />
              </div>

              {overviewConflict && (
                <div
                  data-testid="project-overview-conflict-banner"
                  className="flex items-center justify-between gap-3 rounded-lg border border-border bg-surface px-3.5 py-2.5"
                >
                  <div className="min-w-0 text-caption text-foreground">
                    {t(($) => $.workbench.overview_conflict, {
                      revision: overviewConflict.currentRevision,
                    })}
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setOverviewConflict(null)}
                      className="h-7 px-2 text-caption text-muted-foreground"
                    >
                      {t(($) => $.workbench.overview_dismiss)}
                    </Button>
                    <Button
                      size="sm"
                      onClick={() => {
                        setOverviewConflict(null);
                        qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, project.id) });
                      }}
                      className="h-7 gap-1 px-2.5 text-caption"
                    >
                      <RefreshCw className="size-3" />
                      {t(($) => $.workbench.overview_reload)}
                    </Button>
                  </div>
                </div>
              )}

              <div className={cn("space-y-3", isArchived && "pointer-events-none opacity-75")}>
                <h2 className="text-title font-semibold tracking-tight text-foreground">
                  {project.title}
                </h2>
                <ContentEditor
                  key={`${project.id}-rev-${project.description_revision ?? 0}`}
                  ref={overviewEditorRef}
                  defaultValue={project.description ?? ""}
                  placeholder={t(($) => $.workbench.overview_placeholder)}
                  enableSlashCommands
                  slashCommandMode="blocks"
                  showBlockHandles
                  debounceMs={1500}
                  flushPendingOnUnmount
                  onUpdate={(md) => void handleOverviewSave(md)}
                />
              </div>

              <div className="border-t border-border/70 pt-3 text-micro text-faint-foreground">
                {t(($) => $.workbench.overview_synced_footer, {
                  revision: project.description_revision ?? 0,
                })}
              </div>
            </div>
          </div>
        )}

        {/* TAB 2: ISSUES (Reusing native Issue List View in compact right-pane layout) */}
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
