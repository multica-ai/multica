"use client";

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AnimatePresence } from "motion/react";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { isEditableShortcutTarget, isPortalLayerShortcutTarget } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { hasFullscreenPreview } from "../../editor/preview-dock";
import { captureListAnchor, ListAnchorContext, type ListAnchor } from "../../issues/components/list-anchor";
import { CHAT_MIN, PROJECT_MIN, useWorkbenchWidth, WorkbenchDetail, WorkbenchLayer } from "./workbench-motion";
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
import { issueDetailOptions, issueListOptions } from "@multica/core/issues/queries";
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
import { sameFilterMeaning } from "@multica/core/issue-views/definition";
import { chatKeys } from "@multica/core/chat/queries";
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
  IssuePeekAnchorContext,
  IssuePeekIdContext,
  IssuePeekPreferPlainClickContext,
  nextOpenPeekState,
  nextTogglePeekState,
  type IssuePeekActions,
  type IssuePeekState,
} from "../../issues/surface/peek-context";
import { IssueViewHeader } from "../../issue-views/view-header";
import { PAGE_GUTTER } from "../../layout/page-header";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { ArchivedProjectNotice, ArchivedProjectTag } from "./project-archive";
import type { BreakdownFilter } from "./project-progress-section";
import { ProjectWorkbenchChat } from "./project-workbench-chat";
import { createOverviewDraft } from "@multica/core/projects";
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

function extractFilterSnapshot(state: IssueViewState) {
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
  } satisfies FilterSnapshot;
}

interface ProjectWorkbenchProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  onStatusChange: (status: ProjectStatus) => void;
  onOpenWorkflow: () => void;
  menu?: ReactNode;
  adopted?: boolean;
  /** Mobile viewport (<768px): single-pane stack without ResizablePanelGroup so touch scrolling is never intercepted. */
  isMobile?: boolean;
  /** Explicit tab requested via URL (e.g. clicking Overview/Issues from Activity). */
  initialRightTab?: WorkbenchRightTab;
  /** Open the right pane immediately in compact/mobile mode when an explicit right-pane tab was selected. */
  initialCompactRightOpen?: boolean;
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
 * Dual-pane Project Workbench V0 (MUL-11612) with Issues-only Expand ↔ Restore split:
 * - Default dual-pane: Left 1:1 Lead Agent chat | Right Overview + compact List-only Issues
 * - Expanded full mode (Issues only): Hides chat pane, restores full native Project Issues
 *   (List / Board / Table / Swimlane / Gantt), remembering each project's view mode preference
 *   and offering Restore split in-place to return to dual-pane.
 */
export function ProjectWorkbench({
  project,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  menu,
  adopted = false,
  isMobile = false,
  initialRightTab,
  initialCompactRightOpen = false,
}: ProjectWorkbenchProps) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const qc = useQueryClient();
  const overview = useMemo(() => createOverviewDraft(qc, wsId, project.id), [qc, wsId, project.id]);
  const openModal = useModalStore((s) => s.open);
  const statusCatalog = useIssueStatuses(wsId);

  const [rightTab, setRightTab] = useState<WorkbenchRightTab>(
    () => initialRightTab ?? readSavedWorkbenchTab(project.id),
  );
  const [expanded, setExpanded] = useState<boolean>(() =>
    readSavedWorkbenchExpanded(project.id),
  );
  const [peek, setPeek] = useState<IssuePeekState | null>(null);
  const selectedIssueId = peek?.issueId ?? null;
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [swappingLead, setSwappingLead] = useState(false);

  const { frame, narrow } = useWorkbenchWidth();
  const compact = isMobile || narrow;
  const rightRef = useRef<HTMLElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const backChatRef = useRef<HTMLButtonElement>(null);
  const [narrowRight, setNarrowRight] = useState(initialCompactRightOpen);
  const showRight = compact ? narrowRight : rightPanelOpen;
  const [openChatHint, setOpenChatHint] = useState(adopted);
  const [edge, setEdge] = useState(48);
  const [anchor, setAnchor] = useState<ListAnchor | null>(null);
  const previousQuery = useRef<{ search: string; filters: FilterSnapshot } | null>(null);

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

  // A breakdown is a temporary query until the user edits it. Subscribe to
  // the visible store only, so copying filters during resize/restore and
  // changing the layout don't count as manual filter changes.
  useEffect(() => {
    const active = expanded ? getIssueSurfaceViewStore(fullScopeKey) : workbenchIssueStore;
    return active.subscribe((next, prev) => {
      if (previousQuery.current && !sameFilterMeaning(extractFilterSnapshot(prev), extractFilterSnapshot(next))) {
        previousQuery.current = null;
      }
    });
  }, [expanded, fullScopeKey, workbenchIssueStore]);

  const changeSearch = useCallback((value: string) => {
    previousQuery.current = null;
    setIssueSearch(value);
  }, []);

  const handleSelectTab = useCallback(
    (tab: WorkbenchRightTab) => {
      if (tab === "overview" && previousQuery.current) {
        const { search, filters } = previousQuery.current;
        previousQuery.current = null;
        setIssueSearch(search);
        workbenchIssueStore.setState(filters);
      }
      setAnchor(null);
      setRightTab(tab);
      saveWorkbenchTab(project.id, tab);
    },
    [project.id, workbenchIssueStore],
  );

  const toggleNarrow = (open: boolean) => {
    setNarrowRight(open);
    requestAnimationFrame(() => {
      (open ? backChatRef : toggleRef).current?.focus({ preventScroll: true });
    });
  };

  const handleExpandIssues = useCallback(() => {
    const hasPersistedSurface = Boolean(
      getIssueSurfaceViewStateRegistrySnapshot()[fullScopeKey],
    );
    const fullStore = getIssueSurfaceViewStore(fullScopeKey);
    const filters = extractFilterSnapshot(workbenchIssueStore.getState());
    fullStore.setState(
      hasPersistedSurface ? filters : { ...filters, viewMode: "list" },
    );
    const root = frame.current;
    const pane = rightRef.current;
    if (root && pane && root.clientWidth) {
      setEdge(100 * (pane.getBoundingClientRect().left - root.getBoundingClientRect().left) / root.clientWidth);
    }
    setAnchor(fullStore.getState().viewMode === "list" ? captureListAnchor(pane) : null);
    setPeek(null);
    setRightTab("issues");
    saveWorkbenchTab(project.id, "issues");
    setExpanded(true);
    saveWorkbenchExpanded(project.id, true);
  }, [frame, fullScopeKey, project.id, workbenchIssueStore]);

  const handleRestoreSplit = useCallback(() => {
    const fullStore = getIssueSurfaceViewStore(fullScopeKey);
    setAnchor(fullStore.getState().viewMode === "list" ? captureListAnchor(frame.current) : null);
    // When adopting a legacy project from a non-list view, clicking "Open project chat"
    // on a compact/mobile viewport should land directly on Chat rather than Issues.
    setNarrowRight(!openChatHint);
    setOpenChatHint(false);
    workbenchIssueStore.setState(extractFilterSnapshot(fullStore.getState()));
    setRightTab("issues");
    saveWorkbenchTab(project.id, "issues");
    setRightPanelOpen(true);
    setExpanded(false);
    saveWorkbenchExpanded(project.id, false);
  }, [frame, fullScopeKey, openChatHint, project.id, workbenchIssueStore]);

  const handleBreakdownFilter = useCallback(
    (filter: BreakdownFilter) => {
      const state = workbenchIssueStore.getState();
      const previous = { search: issueSearch, filters: extractFilterSnapshot(state) };
      setIssueSearch("");
      state.clearFilters();
      if (filter.kind === "assignee") {
        workbenchIssueStore.setState({ assigneeFilters: [{ type: filter.type, id: filter.id }] });
      } else if (filter.kind === "unassigned") {
        workbenchIssueStore.setState({ includeNoAssignee: true });
      } else {
        workbenchIssueStore.setState({ labelFilters: [filter.id] });
      }
      previousQuery.current = previous;
      handleSelectTab("issues");
    },
    [handleSelectTab, issueSearch, workbenchIssueStore],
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

  const selectedIssueFromList = useMemo<Issue | null>(
    () =>
      projectIssues.find((i) => i.id === selectedIssueId) ??
      allIssues.find((i) => i.id === selectedIssueId) ??
      null,
    [allIssues, projectIssues, selectedIssueId],
  );
  // Reuse the detail cache already loaded by IssueDetail or the running-agents
  // popover when the peeked issue is outside the first-page list cache so the
  // "Open full page" link still renders with its canonical identifier.
  const { data: selectedIssueDetail } = useQuery({
    ...issueDetailOptions(wsId, selectedIssueId ?? ""),
    enabled: false,
  });
  const selectedIssue = selectedIssueFromList ?? (selectedIssueId ? (selectedIssueDetail ?? null) : null);

  const showRightRef = useRef(showRight);
  showRightRef.current = showRight;

  const peekActions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId, options) => {
        setRightPanelOpen(true);
        setNarrowRight(true);
        setPeek((prev) => nextOpenPeekState(prev, issueId, options));
      },
      toggle: (issueId, options) => {
        const visible = showRightRef.current;
        setRightPanelOpen(true);
        setNarrowRight(true);
        setPeek((prev) => nextTogglePeekState(prev, issueId, visible, options));
      },
      close: () => setPeek(null),
      publishColumns: () => {},
    }),
    [],
  );

  const focusBack = useCallback((button: HTMLButtonElement | null) => {
    button?.focus({ preventScroll: true });
  }, []);
  const previousIssueId = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (previousIssueId.current && !selectedIssueId && showRight && !expanded) {
      const rows = rightRef.current?.querySelectorAll<HTMLElement>('[data-mc="issue-row"]');
      const row = Array.from(rows ?? []).find((el) => el.dataset.peekTarget === previousIssueId.current);
      row?.querySelector<HTMLElement>("a")?.focus({ preventScroll: true });
    }
    previousIssueId.current = selectedIssueId;
  }, [selectedIssueId, showRight, expanded]);

  useEffect(() => {
    if (!selectedIssueId || !showRight || expanded) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (isEditableShortcutTarget(event.target) || isPortalLayerShortcutTarget(event.target)) return;
      if (hasFullscreenPreview() || useModalStore.getState().modal) return;
      event.preventDefault();
      setPeek(null);
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [selectedIssueId, showRight, expanded]);

  const handleSwapLeadAgent = useCallback(
    async (agentId: string) => {
      if (swappingLead || agentId === project.lead_agent_id) return;
      setSwappingLead(true);
      try {
        const updated = await api.updateProject(project.id, { lead_agent_id: agentId });
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
        qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
        const targetSessionId = updated.chat_session_id ?? project.chat_session_id;
        if (targetSessionId) {
          void qc.invalidateQueries({ queryKey: chatKeys.pendingTask(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.draftRestores(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.messages(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(targetSessionId) });
        }
        toast.success(t(($) => $.workbench.lead_switched));
      } catch (err) {
        toast.error(err instanceof Error ? err.message : t(($) => $.workbench.lead_switch_failed));
      } finally {
        setSwappingLead(false);
      }
    },
    [project.chat_session_id, project.id, project.lead_agent_id, qc, swappingLead, t, wsId],
  );

  const isArchived = Boolean(project.archived_at);
  const sessionId = project.chat_session_id ?? "";

  const renderIssuesHeader = useCallback(
    (context: IssueSurfaceRenderContext) => (
      <WorkbenchIssuesToolbar
        search={issueSearch}
        onSearchChange={changeSearch}
        context={context}
      />
    ),
    [changeSearch, issueSearch],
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

  // Expanded full-width Issues layer (overlaid when expanded so the split chat
  // subtree stays mounted underneath with zero Virtuoso/draft teardown, A5).
  const expandedContent = expanded ? (() => {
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
              <span>{openChatHint ? t(($) => $.workbench.open_adopted_chat) : t(($) => $.workbench.restore_split)}</span>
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
          onClick={() => changeSearch("")}
          className="inline-flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground cursor-pointer"
        >
          <X className="size-3" />
        </button>
      </span>
    ) : null;

    return (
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
    );
  })() : null;

  const rightPane = (
    <section
      aria-label={t(($) => $.workbench.tabs_aria)}
      ref={rightRef}
      data-testid="project-workbench-right"
      className={cn(
        "@container/workbench-right relative flex h-full min-h-0 min-w-0 flex-col bg-page-canvas",
        !compact && "border-l border-border",
      )}
    >
      {/* In-place IssueDetail Peek — overlays right pane at z-20 so the Issues
          list keeps its measured Virtuoso viewport, filters, and scroll position underneath. */}
      <AnimatePresence initial={false}>
        {selectedIssueId && (
          <WorkbenchDetail key={selectedIssueId}>
            <IssuePeekAnchorContext.Provider value={null}>
              <IssueDetail
                issueId={selectedIssueId}
                variant="peek"
                defaultSidebarOpen={false}
                onDelete={() => setPeek(null)}
                leadingAction={
                  <button
                    type="button"
                    ref={focusBack}
                    data-testid="project-workbench-back-btn"
                    onClick={() => setPeek(null)}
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
            </IssuePeekAnchorContext.Provider>
          </WorkbenchDetail>
        )}
      </AnimatePresence>

      {/* Main Tabs Surface */}
      <div
        aria-hidden={Boolean(selectedIssueId)}
        inert={Boolean(selectedIssueId) || undefined}
        className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
      >
        {/* 48px Header — Overview + Issues | + New issue (+ Expand on Issues tab only) */}
        <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
          {compact && (
            <Button
              variant="ghost"
              size="icon-sm"
              ref={backChatRef}
              data-testid="project-workbench-back-chat"
              aria-label={t(($) => $.workbench.lead_picker_back)}
              onClick={() => toggleNarrow(false)}
            >
              <ArrowLeft />
            </Button>
          )}
          <Tabs
            value={rightTab}
            onValueChange={(tab) => handleSelectTab(tab as WorkbenchRightTab)}
            className="min-w-0"
          >
            <TabsList aria-label={t(($) => $.workbench.tabs_aria)} className="max-w-full">
              <TabsTrigger
                value="overview"
                className="min-w-0 flex-initial px-2 text-label"
                data-testid="project-workbench-tab-overview"
              >
                <FileText className="hidden size-3.5 @min-[360px]/workbench-right:block" />
                <span className="truncate">{t(($) => $.workbench.tab_overview)}</span>
              </TabsTrigger>
              <TabsTrigger
                value="issues"
                className="min-w-0 flex-initial px-2 text-label"
                data-testid="project-workbench-tab-issues"
              >
                <CheckCircle2 className="hidden size-3.5 @min-[360px]/workbench-right:block" />
                <span className="truncate">{t(($) => $.workbench.tab_issues)}</span>
                {totalIssueCount > 0 && (
                  <span className="text-micro tabular-nums text-foreground">{totalIssueCount}</span>
                )}
              </TabsTrigger>
            </TabsList>
          </Tabs>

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
                      <span className="hidden @min-[440px]/workbench-right:inline">
                        {t(($) => $.workbench.new_issue)}
                      </span>
                    </Button>
                  }
                />
                <TooltipContent side="bottom">{t(($) => $.workbench.new_issue)}</TooltipContent>
              </Tooltip>
            )}

            {rightTab === "issues" && (
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      data-testid="project-workbench-expand-btn"
                      aria-label={t(($) => $.workbench.expand_project)}
                      onClick={handleExpandIssues}
                      className="h-7 gap-1.5 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <Maximize2 className="size-3.5" />
                      <span className="hidden @min-[540px]/workbench-right:inline">
                        {t(($) => $.workbench.expand_project)}
                      </span>
                    </Button>
                  }
                />
                <TooltipContent side="bottom">
                  {t(($) => $.workbench.expand_project_tooltip)}
                </TooltipContent>
              </Tooltip>
            )}
          </div>
        </header>

        {/* TAB 1: OVERVIEW (Inline Core Properties + Living Markdown + Resources + Progress) */}
        {rightTab === "overview" && (
          <ProjectWorkbenchOverview
            project={project}
            overview={overview}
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

  // Keep both panes mounted across toggles — including Expand Issues — so the
  // left Lead Agent chat retains its Virtuoso scroll position, open WorkLogs,
  // and live composer state with zero remount cost.
  const single = !showRight || compact;
  const visiblePeekId = !expanded && showRight ? selectedIssueId : null;
  const visibleAnchorId = !expanded && showRight ? (peek?.anchorId ?? null) : null;

  const chatLayer = (
    <div inert={expanded || (compact && showRight)} className={cn("h-full", single && "absolute inset-0")}>
      <ProjectWorkbenchChat
        project={project}
        sessionId={sessionId}
        onSwapLeadAgent={handleSwapLeadAgent}
        projectIssueStatusKey={projectIssueStatusKey}
        swappingLead={swappingLead}
        menu={menu}
        visible={!expanded && (!compact || !showRight)}
        rightPanelOpen={showRight}
        toggleRef={toggleRef}
        onToggleRightPanel={() => compact ? toggleNarrow(true) : setRightPanelOpen((v) => !v)}
      />
    </div>
  );

  const workspaceLayer = (
    <div
      inert={expanded || !showRight}
      className={cn(
        "z-10 h-full transition-[translate,visibility] duration-200 ease-ui-out motion-reduce:transition-none",
        compact ? "absolute inset-0" : "relative",
        !showRight && "invisible translate-x-full",
      )}
    >
      {rightPane}
    </div>
  );

  return (
    <div ref={frame} data-testid="project-workbench" className="relative isolate min-h-0 min-w-0 flex-1 overflow-hidden bg-page-canvas">
      <div
        aria-hidden={expanded || undefined}
        inert={expanded || undefined}
        className={cn("flex h-full min-h-0 flex-1 flex-col", expanded && "hidden")}
      >
        <ListAnchorContext.Provider value={expanded ? null : anchor}>
          <IssuePeekActionsContext.Provider value={peekActions}>
            <IssuePeekIdContext.Provider value={visiblePeekId}>
              <IssuePeekAnchorContext.Provider value={visibleAnchorId}>
                <IssuePeekPreferPlainClickContext.Provider value={true}>
                  {isMobile ? (
                    // Skip ResizablePanelGroup on mobile viewports so touch
                    // scrolling is never intercepted and desktop split storage
                    // is never overwritten.
                    <div
                      data-testid="project-workbench-mobile-stack"
                      className="relative isolate min-h-0 flex-1 overflow-hidden"
                    >
                      {chatLayer}
                      {workspaceLayer}
                    </div>
                  ) : (
                    <ResizablePanelGroup
                      orientation="horizontal"
                      className="relative isolate min-h-0 flex-1 overflow-hidden"
                      defaultLayout={defaultLayout}
                      disabled={single}
                      onLayoutChanged={single ? undefined : onLayoutChanged}
                    >
                      <ResizablePanel id="chat" defaultSize="48%" minSize={compact ? 0 : CHAT_MIN} style={{ overflow: "visible" }}>
                        {chatLayer}
                      </ResizablePanel>
                      <ResizableHandle disabled={single} className={single ? "invisible" : "z-20"} />
                      <ResizablePanel id="workspace" defaultSize="52%" minSize={compact ? 0 : PROJECT_MIN} style={{ overflow: "visible" }}>
                        {workspaceLayer}
                      </ResizablePanel>
                    </ResizablePanelGroup>
                  )}
                </IssuePeekPreferPlainClickContext.Provider>
              </IssuePeekAnchorContext.Provider>
            </IssuePeekIdContext.Provider>
          </IssuePeekActionsContext.Provider>
        </ListAnchorContext.Provider>
      </div>
      <AnimatePresence initial={false}>
        {expanded && expandedContent && (
          <WorkbenchLayer key="full" expanded={true} split={edge}>
            <ListAnchorContext.Provider value={anchor}>
              {expandedContent}
            </ListAnchorContext.Provider>
          </WorkbenchLayer>
        )}
      </AnimatePresence>
    </div>
  );
}
