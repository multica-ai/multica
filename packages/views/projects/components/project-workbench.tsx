"use client";

import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { createPortal } from "react-dom";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { ProjectIdentity, type ProjectIdentityHandle } from "./project-identity";
import { PageHeader } from "../../layout/page-header";
import { useStore } from "zustand";
import { ProjectReplyMark } from "./project-chat-activity";
import { Activity, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { isEditableShortcutTarget, isPortalLayerShortcutTarget } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { hasFullscreenPreview } from "../../editor/preview-dock";
import { captureListAnchor, ListAnchorContext, type ListAnchor } from "../../issues/components/list-anchor";
import { CHAT_MIN, PROJECT_MIN, useWorkbenchWidth, WorkbenchDetail } from "./workbench-motion";
import { useDefaultLayout } from "react-resizable-panels";
import {
  ArrowLeft,
  ImageIcon,
  Pencil,
  CheckCircle2,
  FileText,
  Filter,
  Layers,
  ChevronDown,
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
import { issueListOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { getIssueSurfaceViewStore } from "@multica/core/issues/stores/surface-view-store";
import {
  createScopedIssueViewStore,
  type FilterSnapshot,
  type IssueViewState,
  type ViewMode,
  type NegatableFilterDimension,
} from "@multica/core/issues/stores/view-store";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { currentPath, useNavigation } from "../../navigation";
import { issueViewContainerKey, useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { issueScopeKey } from "@multica/core/issues/surface/scope";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { chatKeys } from "@multica/core/chat/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { useModalStore } from "@multica/core/modals";
import type { Project, ProjectStatus, UpdateProjectRequest } from "@multica/core/types";
import { IssueDetail } from "../../issues/components/issue-detail";
import { IssueDisplayControls, IssueFilterMenu } from "../../issues/components/issues-header";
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
import { useRightSidebarShortcut } from "../../layout/animated-right-sidebar";
import { PAGE_GUTTER } from "../../layout/page-header";
import { useT } from "../../i18n";
import type { TourAnchor } from "@multica/core/layout-tour";
import { ArchivedProjectNotice, ArchivedProjectTag } from "./project-archive";
import { ProjectWorkbenchChat } from "./project-workbench-chat";
import { createOverviewDraft } from "@multica/core/projects";
import { ProjectWorkbenchOverview } from "./project-workbench-overview";
import {
  readSavedWorkbenchDisplay,
  readSavedWorkbenchExpanded,
  hasWorkbenchChoice,
  readSavedWorkbenchTab,
  saveWorkbenchDisplay,
  saveWorkbenchExpanded,
  saveWorkbenchTab,
  type WorkbenchIssueDisplayPrefs,
  type WorkbenchRightTab,
} from "./workbench-storage";

export const PROJECT_WORKBENCH_LAYOUT_ID = "multica_project_workbench_layout";

const WORKBENCH_HIDDEN_FILTER_FIELDS: readonly NegatableFilterDimension[] = ["project"];
const WORKBENCH_ISSUE_BASELINE = baselineFromQuery({});
const FULL_PROJECT_MODES = ["list", "board", "table", "swimlane", "gantt"] as const;

function createWorkbenchIssueStore(
  source: IssueViewState,
  collapsedTerminalStatuses: string[],
  savedDisplay: Partial<WorkbenchIssueDisplayPrefs> = {},
) {
  return createScopedIssueViewStore({
    viewMode: "list",
    grouping: "status",
    listGrouping: "status",
    ...extractFilterSnapshot(source),
    showSubIssues: true,
    hiddenStatuses: [],
    listCollapsedStatuses: collapsedTerminalStatuses,
    ...savedDisplay,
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
  /** Mobile viewport (<768px): single-pane stack without ResizablePanelGroup so touch scrolling is never intercepted. */
  isMobile?: boolean;
  /** Explicit tab requested via URL (e.g. clicking Overview/Issues from Activity). */
  initialRightTab?: WorkbenchRightTab;
  /** Open the right pane immediately in compact/mobile mode when an explicit right-pane tab was selected. */
  initialCompactRightOpen?: boolean;
  openConversation?: boolean;
  linkedStore?: ReturnType<typeof createScopedIssueViewStore>;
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
      className="flex shrink-0 items-center gap-2 border-b border-border/60 px-3 py-2"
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

      <IssueDisplayControls
        scopedIssues={context.issues}
        hideViewToggle
        hideFilter
        hideCardProperties
        iconOnly
        iconClassName="size-4"
      />
    </div>
  );
}

// Mounted only for a manual switch. A cached surface commits immediately;
// a cold one leaves the measured split in place until its first real frame.
function TaskSurfaceReady({ onReady }: { onReady: () => void }) {
  useLayoutEffect(onReady, [onReady]);
  return null;
}

// The split conversation stays mounted while the full task surface is visible.
export function ProjectWorkbench({
  project,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  menu: otherActions,
  isMobile = false,
  initialRightTab,
  initialCompactRightOpen = false,
  openConversation = false,
  linkedStore,
}: ProjectWorkbenchProps) {
  const { t } = useT("projects");
  const header = useRef<ProjectIdentityHandle>(null);
  // Let the menu restore focus before moving it to the shared header.
  const menu = (
    <>
      <DropdownMenuItem onClick={() => requestAnimationFrame(() => header.current?.rename())}>
        <Pencil className="size-3.5" />
        {t(($) => $.detail.rename_action)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => requestAnimationFrame(() => header.current?.changeIcon())}>
        <ImageIcon className="size-3.5" />
        {t(($) => $.detail.icon_tooltip)}
      </DropdownMenuItem>
      {otherActions}
    </>
  );
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const overview = useMemo(() => createOverviewDraft(qc, wsId, project.id), [qc, wsId, project.id]);
  const openModal = useModalStore((s) => s.open);
  const statusCatalog = useIssueStatuses(wsId);

  const [rightTab, setRightTab] = useState<WorkbenchRightTab>(
    () => initialRightTab ?? readSavedWorkbenchTab(project.id),
  );
  const [expanded, setExpanded] = useState<boolean>(() =>
    !openConversation && (initialRightTab ? initialRightTab === "issues" : readSavedWorkbenchExpanded(project.id)),
  );
  const [opening, setOpening] = useState<false | "pending" | "slow">(false);
  useEffect(() => {
    if (opening !== "pending") return;
    const timer = setTimeout(() => setOpening("slow"), 200);
    return () => clearTimeout(timer);
  }, [opening]);
  const revealTasks = useCallback(() => setOpening(false), []);
  const layoutTrigger = useRef<HTMLButtonElement>(null);
  const [chatActions, setChatActions] = useState<HTMLDivElement | null>(null);
  const [taskActions, setTaskActions] = useState<HTMLDivElement | null>(null);
  const [layoutHost, setLayoutHost] = useState<HTMLDivElement | null>(null);
  const [visited, setVisited] = useState(expanded);
  const [peek, setPeek] = useState<IssuePeekState | null>(null);
  const selectedIssueId = peek?.issueId ?? null;
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [swappingLead, setSwappingLead] = useState(false);

  const { frame, narrow } = useWorkbenchWidth();
  const compact = isMobile || narrow;
  const rightRef = useRef<HTMLElement>(null);
  const splitRef = useRef<HTMLDivElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const backChatRef = useRef<HTMLButtonElement>(null);
  const [narrowRight, setNarrowRight] = useState(initialCompactRightOpen);
  const showRight = compact ? narrowRight : rightPanelOpen;
  const [anchor, setAnchor] = useState<ListAnchor | null>(null);

  const issueScope = useMemo(
    () => ({ type: "project" as const, projectId: project.id }),
    [project.id],
  );
  const savedStore = useMemo(() => getIssueSurfaceViewStore(issueScopeKey(issueScope)), [issueScope]);
  const router = useNavigation();
  const viewKey = issueViewContainerKey(wsId, { scope_type: "project", scope_id: project.id });
  const activeView = useActiveIssueViewStore((s) => s.active[viewKey]);
  const fullStore = activeView ? getIssueSurfaceViewStore(`view:${activeView}`) : linkedStore ?? savedStore;
  const layout = useStore(fullStore, (state) => state.viewMode);
  const [hasChoice, setHasChoice] = useState(() => hasWorkbenchChoice(project.id));
  const taskLabel = (mode: ViewMode) => t(($) => $.workbench.layouts[mode]);

  // Per-project isolated compact list store: strictly List mode, Done & Cancelled start collapsed,
  // while display preferences (including No grouping) persist per project.
  const workbenchIssueStore = useMemo(() => {
    const terminalStatuses = statusCatalog.statuses
      .filter((entry) => entry.category === "done" || entry.category === "closed")
      .map((entry) => entry.key);
    return createWorkbenchIssueStore(
      savedStore.getState(),
      terminalStatuses.length > 0 ? terminalStatuses : ["done", "cancelled"],
      readSavedWorkbenchDisplay(project.id),
    );
    // Recreate only when switching projects (not on every catalog refresh).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project.id]);

  useEffect(() => {
    return workbenchIssueStore.subscribe((state, prev) => {
      if (
        state.listGrouping === prev.listGrouping &&
        state.sortBy === prev.sortBy &&
        state.sortDirection === prev.sortDirection &&
        state.showSubIssues === prev.showSubIssues &&
        state.hiddenStatuses === prev.hiddenStatuses
      ) {
        return;
      }
      saveWorkbenchDisplay(project.id, {
        listGrouping: state.listGrouping,
        sortBy: state.sortBy,
        sortDirection: state.sortDirection,
        showSubIssues: state.showSubIssues,
        hiddenStatuses: state.hiddenStatuses,
      });
    });
  }, [project.id, workbenchIssueStore]);

  const handleSelectTab = useCallback(
    (tab: WorkbenchRightTab) => {
      setAnchor(null);
      setRightTab(tab);
      saveWorkbenchTab(project.id, tab);
    },
    [project.id],
  );

  const toggleNarrow = useCallback((open: boolean) => {
    setNarrowRight(open);
    requestAnimationFrame(() => {
      (open ? backChatRef : toggleRef).current?.focus({ preventScroll: true });
    });
  }, []);

  const toggleRight = useCallback(() => {
    if (compact) {
      toggleNarrow(!showRight);
      return;
    }
    // The collapsing pane turns inert and would drop focus to the body.
    if (showRight && rightRef.current?.contains(document.activeElement)) {
      toggleRef.current?.focus({ preventScroll: true });
    }
    setRightPanelOpen(!showRight);
  }, [compact, showRight, toggleNarrow]);

  // Detach the shortcut target while the board covers the split.
  useRightSidebarShortcut(splitRef, toggleRight);

  // A new deep link can arrive while this project is already mounted. Removing
  // its query after a manual choice must not restart chat or reset scroll nodes.
  const entry = openConversation ? "chat" : initialRightTab;
  const [previousEntry, setPreviousEntry] = useState(entry);
  if (previousEntry !== entry) {
    setPreviousEntry(entry);
    if (entry) {
      setOpening(false);
      setExpanded(entry === "issues");
      if (entry === "issues") setVisited(true);
      if (entry === "overview") setRightTab("overview");
      setNarrowRight(entry === "overview");
      setRightPanelOpen(true);
      setPeek(null);
    }
  }

  // A sidebar revisit can restore the task view into the URL after chat
  // has opened. Keep that URL unambiguous on the next reload too.
  useEffect(() => {
    if (entry || expanded || !router.searchParams.has("view")) return;
    const params = new URLSearchParams(router.searchParams);
    params.set("tab", "chat");
    router.replace(currentPath({ ...router, searchParams: params }));
  }, [entry, expanded, router]);

  const selectSurface = useCallback((tasks: boolean) => {
    setHasChoice(true);
    setExpanded(tasks);
    saveWorkbenchExpanded(project.id, tasks);
    const params = new URLSearchParams(router.searchParams);
    for (const key of ["tab", "layout", "mode", "chat", "alert"]) params.delete(key);
    // Removing view would close the saved view on desktop. Keep its identity
    // and make a return to chat explicit for refresh and history navigation.
    if (!tasks && params.has("view")) params.set("tab", "chat");
    if (params.toString() !== router.searchParams.toString()) {
      router.replace(currentPath({ ...router, searchParams: params }));
    }
  }, [project.id, router]);

  const handleExpandIssues = useCallback(() => {
    const wbState = workbenchIssueStore.getState();
    if (!activeView) fullStore.setState({
      ...extractFilterSnapshot(wbState),
      ...(!hasChoice && !linkedStore ? { viewMode: "board" as const } : {}),
    });
    setVisited(true);
    if (!activeView && fullStore.getState().viewMode === "list") {
      fullStore.getState().setListGrouping(wbState.listGrouping);
    }
    setAnchor(fullStore.getState().viewMode === "list" ? captureListAnchor(rightRef.current) : null);
    setPeek(null);
    setOpening("pending");
    selectSurface(true);
  }, [activeView, fullStore, hasChoice, linkedStore, selectSurface, workbenchIssueStore]);

  const handleRestoreSplit = useCallback(() => {
    const fullState = fullStore.getState();
    setAnchor(fullState.viewMode === "list" ? captureListAnchor(frame.current) : null);
    setNarrowRight(false);
    if (!activeView && !linkedStore) {
      workbenchIssueStore.setState(extractFilterSnapshot(fullState));
      if (fullState.viewMode === "list") {
        workbenchIssueStore.getState().setListGrouping(fullState.listGrouping);
      }
    }
    setOpening(false);
    selectSurface(false);
  }, [activeView, frame, fullStore, linkedStore, selectSurface, workbenchIssueStore]);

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
      const first = !project.lead_agent_id || !project.chat_session_id;
      if (swappingLead || (!first && agentId === project.lead_agent_id)) return;
      setSwappingLead(true);
      try {
        const updated = await api.updateProject(project.id, {
          lead_agent_id: agentId,
          ...(first && { trigger_lead_kickoff: true }),
        });
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
        qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
        const targetSessionId = updated.chat_session_id ?? project.chat_session_id;
        if (targetSessionId) {
          void qc.invalidateQueries({ queryKey: chatKeys.pendingTask(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.draftRestores(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.messages(targetSessionId) });
          void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(targetSessionId) });
        }
        if (!first) toast.success(t(($) => $.workbench.lead_switched));
      } catch (err) {
        toast.error(err instanceof Error ? err.message : t(($) => $.workbench.lead_switch_failed));
      } finally {
        setSwappingLead(false);
      }
    },
    [project.chat_session_id, project.id, project.lead_agent_id, qc, swappingLead, t, wsId],
  );

  const isArchived = Boolean(project.archived_at);
  // Clearing the lead ends the chat; it comes back with the next pick.
  const sessionId = project.lead_agent_id ? (project.chat_session_id ?? "") : "";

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

  const single = !showRight || compact;
  const showingTasks = expanded && !opening;
  const label = taskLabel(expanded || hasChoice || linkedStore || activeView ? layout : "board");
  const switcher = (
    <div data-testid="project-switcher" className={cn(
      "inline-flex h-8 shrink-0 items-center rounded-lg bg-muted p-0.5 text-label font-medium text-muted-foreground",
      expanded && !compact && "-mr-4",
      single
        ? "@max-[700px]/workbench:absolute @max-[700px]/workbench:bottom-2 @max-[700px]/workbench:left-4"
        : "max-[901px]:[&_button[aria-pressed]]:px-1",
    )}>
      <button
        type="button"
        aria-pressed={!expanded}
        data-testid={expanded ? "project-workbench-restore-split-btn" : undefined}
        data-tour-anchor={expanded ? ("conversation" satisfies TourAnchor) : undefined}
        onClick={expanded ? handleRestoreSplit : undefined}
        className="relative h-7 rounded-md px-2 hover:text-foreground aria-pressed:bg-surface aria-pressed:text-foreground aria-pressed:shadow-surface"
      >
        {t(($) => $.workbench.conversation)}
        {expanded && <ProjectReplyMark projectId={project.id} className="absolute top-0.5 right-0.5" />}
      </button>
      <div
        data-tour-anchor={"board" satisfies TourAnchor}
        className={cn(
          "relative flex h-7 items-center rounded-md",
          expanded && "pr-4",
          expanded && "bg-surface text-foreground shadow-surface",
        )}
      >
        <button
          type="button"
          data-testid={expanded ? undefined : "project-workbench-expand-btn"}
          aria-pressed={expanded}
          onClick={expanded ? () => layoutTrigger.current?.click() : handleExpandIssues}
          className="h-7 rounded-md px-2 hover:text-foreground"
        >
          {label}
        </button>
        <div ref={setLayoutHost} className={cn("absolute right-0", !expanded && "hidden")} />
      </div>
    </div>
  );

  const renderTasks = () => {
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
      <IssueSurface
        overrideStore={linkedStore}
        scope={issueScope}
        modes={[...FULL_PROJECT_MODES]}
        allowCreate={!isArchived}
        search={issueSearch}
        renderLoading={() => <div className="grid flex-1 place-items-center"><Spinner /></div>}
        renderHeader={({ controller }) => (
          <>
            {opening && (!controller.isLoading || controller.filterDependencyError) && <TaskSurfaceReady onReady={revealTasks} />}
            <IssueViewHeader
              controller={controller}
              base={{ kind: "project", project }}
              baseBadge={isArchived ? <ArchivedProjectTag /> : undefined}
              hideCreate={isArchived}
              baseMenu={menu}
              actionsHost={taskActions}
              afterTitle={layoutHost && createPortal(
                <IssueDisplayControls
                  hideFilter
                  scopedIssues={controller.surfaceIssues}
                  allowGantt={controller.allowGantt}
                  facetCountsExact={controller.facetCountsExact}
                  tableFacetCounts={controller.tableFacetCounts}
                  onTableFacetChange={controller.setActiveTableFacet}
                  onLayoutSelect={(mode) => {
                    if (linkedStore && !activeView) savedStore.getState().setViewMode(mode);
                    selectSurface(true);
                  }}
                  displayTrigger={
                    <Button ref={layoutTrigger} variant="ghost" size="sm" aria-label={label} className="h-7 w-6 px-0">
                      <ChevronDown className="size-3.5 text-muted-foreground" />
                    </Button>
                  }
                />,
                layoutHost,
              )}
              trailing={searchChip}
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
  };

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
        {/* 48px Header — Overview + Issues | + New issue */}
        <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
          {compact && (
            <Button
              variant="ghost"
              size="icon-sm"
              className="relative"
              ref={backChatRef}
              data-testid="project-workbench-back-chat"
              aria-label={t(($) => $.workbench.lead_picker_back)}
              onClick={() => toggleNarrow(false)}
            >
              <ArrowLeft />
              <ProjectReplyMark
                projectId={project.id}
                className="absolute top-1 right-1 size-1.5 rounded-full bg-page-canvas ring-2 ring-page-canvas"
              />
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

          </div>
        </header>

        {/* TAB 1: OVERVIEW (Inline Core Properties + Living Markdown + Resources) */}
        {rightTab === "overview" && (
          <ProjectWorkbenchOverview
            project={project}
            overview={overview}
            onUpdate={onUpdate}
            onStatusChange={onStatusChange}
            onOpenWorkflow={onOpenWorkflow}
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
  const visiblePeekId = !expanded && showRight ? selectedIssueId : null;
  const visibleAnchorId = !expanded && showRight ? (peek?.anchorId ?? null) : null;

  const chatLayer = (
    <div inert={expanded || (compact && showRight)} className={cn("h-full", single ? "absolute inset-0" : "pt-12")}>
      <ProjectWorkbenchChat
        project={project}
        sessionId={sessionId}
        onSwapLeadAgent={handleSwapLeadAgent}
        projectIssueStatusKey={projectIssueStatusKey}
        swappingLead={swappingLead}
        actionsHost={chatActions}
        menu={menu}
        visible={!expanded && (!compact || !showRight)}
        rightPanelOpen={showRight}
        toggleRef={toggleRef}
        onToggleRightPanel={toggleRight}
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
    <div ref={frame} data-testid="project-workbench" className="@container/workbench relative isolate flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-page-canvas">
      {/* Both modes size the identity from the chat pane. Only the action
          area grows across the workspace when the board opens. Below 901px
          the sidebar trigger also needs room in the split header. */}
      <PageHeader className={cn(
        "z-10",
        single
          ? "relative @max-[700px]/workbench:h-22 @max-[700px]/workbench:pb-10"
          : "absolute inset-x-0 top-0 @container/project-header bg-page-canvas max-[901px]:gap-1",
        !single && "w-[var(--chat-width,48%)] has-[input:focus]:[&>[data-sidebar=trigger]]:@max-[410px]/project-header:hidden",
      )}>
        <div className={cn(
          "flex min-w-0 items-center",
          compact
            ? "shrink-0 max-w-[35cqw] @max-[700px]/workbench:max-w-[38cqw]"
            : "min-w-28 @max-[410px]/project-header:min-w-20 @max-[410px]/project-header:max-[901px]:min-w-12",
          // Reserve the editor width even at rest so blur cannot move a click target.
          // Keep 88px for editing by borrowing the icon, nav trigger and gutter at the split minimum.
          !single && "@max-[410px]/project-header:has-[input:focus]:-ml-2 @max-[410px]/project-header:has-[input:focus]:min-w-22 @max-[410px]/project-header:has-[input:focus]:[&_[data-project-icon]]:hidden",
        )}>
          <ProjectIdentity ref={header} project={project} onUpdate={onUpdate} compact />
        </div>
        {switcher}
        {/* Keep chat actions in layout under the board toolbar so the title
            has the same intrinsic space in both views, even after a resize. */}
        <div className={compact ? "contents" : "relative flex flex-1 items-center"}>
          <div ref={setChatActions} inert={showingTasks} className={cn(
            "flex items-center",
            compact ? "ml-auto min-w-0" : "flex-1 @max-[410px]/project-header:-mr-2.5",
            showingTasks && (compact ? "hidden" : "invisible"),
          )} />
          <div ref={setTaskActions} className={cn(
            "@container/issue-header flex min-w-0 flex-1 items-center gap-1",
            !compact && "absolute left-4",
            single ? "right-0" : "right-[calc(-1*var(--workspace-width))]",
            !showingTasks && "hidden",
          )} />
        </div>
      </PageHeader>
      {/* Keep the split painted underneath. Hiding it would restart the
          sidebar visibility transition and reveal an empty first frame. */}
      <div className="relative isolate min-h-0 flex-1">
        <div
          ref={expanded ? null : splitRef}
          aria-hidden={expanded || undefined}
          inert={expanded || undefined}
          className="flex h-full min-h-0 flex-1 flex-col"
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
                        <ResizablePanel
                          id="chat"
                          defaultSize="48%"
                          minSize={compact ? 0 : CHAT_MIN}
                          onResize={({ inPixels }) => frame.current?.style.setProperty("--chat-width", `${inPixels}px`)}
                          style={{ overflow: "visible" }}
                        >
                          {chatLayer}
                        </ResizablePanel>
                        <ResizableHandle disabled={single} className={single ? "invisible" : "z-20"} />
                        <ResizablePanel
                          id="workspace"
                          defaultSize="52%"
                          minSize={compact ? 0 : PROJECT_MIN}
                          onResize={({ inPixels }) => frame.current?.style.setProperty("--workspace-width", `${inPixels}px`)}
                          style={{ overflow: "visible" }}
                        >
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
        {/* Fade in only. A ready board must never share a frame with the spinner. */}
        {expanded && opening === "slow" && (
          <motion.div
            className={cn(
              "pointer-events-none absolute inset-y-0 right-0 z-20 grid place-items-center",
              single ? "w-full" : "w-[var(--workspace-width,52%)]",
            )}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
          >
            <span className="inline-flex rounded-full bg-surface p-2 text-muted-foreground shadow-surface">
              <Spinner />
            </span>
          </motion.div>
        )}
        {/* Preserve board and column scroll nodes, but suspend hidden shortcuts and effects. */}
        {visited && (
          <Activity mode={expanded ? "visible" : "hidden"}>
            <div
              data-mc="object-page"
              data-type="project"
              data-testid="project-workbench-expanded"
              className={cn("absolute inset-0 z-10 flex min-h-0 min-w-0 flex-col bg-page-canvas", !single && "pt-12 before:absolute before:inset-x-0 before:top-0 before:h-12 before:border-b before:border-border", opening && "invisible")}
            >
              <ListAnchorContext.Provider value={anchor}>
                {renderTasks()}
              </ListAnchorContext.Provider>
            </div>
          </Activity>
        )}
      </div>
    </div>
  );
}
