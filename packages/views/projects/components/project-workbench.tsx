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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { isEditableShortcutTarget, isPortalLayerShortcutTarget } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { hasFullscreenPreview } from "../../editor/preview-dock";
import { captureListAnchor, ListAnchorContext, type ListAnchor } from "../../issues/components/list-anchor";
import {
  CHAT_MIN,
  PROJECT_MIN,
  useWorkbenchWidth,
  WorkbenchActivityOverlay,
  WorkbenchDetail,
  WorkbenchDrawer,
} from "./workbench-motion";
import { useDefaultLayout } from "react-resizable-panels";
import {
  Activity as ActivityIcon,
  ArrowLeft,
  ImageIcon,
  Pencil,
  CheckCircle2,
  ChevronRight,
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
import { api, ApiError } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { linkListOptions, validateLinkUrl } from "@multica/core/links";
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
import type { Project, ProjectStatus, UpdateProjectRequest, WorkspaceLink } from "@multica/core/types";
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
import { openExternal } from "../../platform";
import { EmbeddedLinkPanel, linkDestination } from "../../links/components/embedded-link-panel";
import { LinkIcon } from "../../links/components/link-icon";
import { ProjectLinksMenu } from "../../links/components/project-links-menu";
import type { TourAnchor } from "@multica/core/layout-tour";
import { ArchivedProjectNotice, ArchivedProjectTag } from "./project-archive";
import { ProjectActivityPanel } from "./project-activity";
import { ProjectWorkbenchChat } from "./project-workbench-chat";
import { createOverviewDraft } from "@multica/core/projects";
import { ProjectWorkbenchOverview } from "./project-workbench-overview";
import {
  readSavedWorkbenchDisplay,
  readSavedWorkbenchExpanded,
  hasWorkbenchChoice,
  isWorkbenchLinkTab,
  readSavedWorkbenchTab,
  saveWorkbenchDisplay,
  saveWorkbenchExpanded,
  saveWorkbenchTab,
  type WorkbenchIssueDisplayPrefs,
  type WorkbenchLinkTab,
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

export type WorkbenchPanel = "overview" | "activity";
type WorkbenchDrawerPanel = WorkbenchPanel | WorkbenchLinkTab;

interface ChatActivityReturn {
  rightTab: WorkbenchRightTab;
  rightPanelOpen: boolean;
  narrowRight: boolean;
}

interface ProjectWorkbenchProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  onStatusChange: (status: ProjectStatus) => void;
  onOpenWorkflow: () => void;
  menu?: ReactNode;
  /** Mobile viewport (<768px): single-pane stack without ResizablePanelGroup so touch scrolling is never intercepted. */
  isMobile?: boolean;
  openConversation?: boolean;
  /** Start on full-page tasks on initial mount (e.g. cold-loading ?layout=board&tab=overview). */
  initialTasks?: boolean;
  /** Switch to full-page tasks whenever requested by URL. */
  openTasks?: boolean;
  /** Open Overview or Activity in-place on the active surface (Chat right pane or Tasks drawer). */
  openPanel?: WorkbenchPanel;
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
              "inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md border px-2.5 text-caption transition-colors cursor-pointer",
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

// Shared 48px header for Activity inside both the Chat right pane and Tasks drawer.
function WorkbenchActivityHeader({
  onBackToOverview,
  onClose,
}: {
  onBackToOverview: () => void;
  onClose: () => void;
}) {
  const { t } = useT("projects");
  return (
    <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
      <div className="flex min-w-0 flex-1 items-center gap-1">
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          data-testid="project-workbench-activity-back-btn"
          aria-label={t(($) => $.workbench.tab_overview)}
          onClick={onBackToOverview}
          className="shrink-0 text-muted-foreground hover:text-foreground"
        >
          <ArrowLeft className="size-4" />
        </Button>
        <button
          type="button"
          onClick={onBackToOverview}
          className="truncate rounded-sm px-1 text-label text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring cursor-pointer"
        >
          {t(($) => $.workbench.tab_overview)}
        </button>
        <ChevronRight className="size-3.5 shrink-0 text-faint-foreground" aria-hidden="true" />
        <span className="truncate text-label font-medium text-foreground">
          {t(($) => $.detail.tab_activity)}
        </span>
      </div>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        data-testid="project-workbench-panel-close-btn"
        aria-label={t(($) => $.workbench.close_panel)}
        onClick={onClose}
        className="shrink-0 text-muted-foreground hover:text-foreground"
      >
        <X className="size-4" />
      </Button>
    </header>
  );
}

// The split conversation stays mounted while the full task surface is visible.
export function ProjectWorkbench({
  project,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  menu: otherActions,
  isMobile = false,
  openConversation = false,
  initialTasks,
  openTasks,
  openPanel,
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
  const router = useNavigation();
  const workspace = useCurrentWorkspace();
  const { role, isLoading: roleLoading, isError: roleError } = useCurrentMember(wsId);
  const linkScopeReady = wsId === project.workspace_id && Boolean(role) && !roleLoading && !roleError;
  const canReadLinks = linkScopeReady && role !== "guest";
  // Confirm absence with a fresh catalog, including when membership becomes
  // available after the workbench has mounted.
  const projectLinkQuery = useQuery({
    ...linkListOptions(wsId, project.id), enabled: canReadLinks, staleTime: 0,
  });
  const workspaceLinkQuery = useQuery({
    ...linkListOptions(wsId), enabled: canReadLinks, staleTime: 0,
  });
  const projectLinks = canReadLinks && !projectLinkQuery.isError ? (projectLinkQuery.data ?? []).filter(
    (link) => link.projectId === project.id && !validateLinkUrl(link.urlTemplate, true),
  ) : [];
  const workspaceLinks = canReadLinks && !workspaceLinkQuery.isError ? (workspaceLinkQuery.data ?? []).filter(
    (link) => link.projectId === null && !validateLinkUrl(link.urlTemplate),
  ) : [];
  const availableLinks = [...projectLinks, ...workspaceLinks];
  const primaryLink = projectLinks.find((link) => link.openMode === "embed");
  const qc = useQueryClient();
  const overview = useMemo(() => createOverviewDraft(qc, wsId, project.id), [qc, wsId, project.id]);
  const openModal = useModalStore((s) => s.open);
  const statusCatalog = useIssueStatuses(wsId);

  const requestedTasks = Boolean(openTasks);
  const initialExpanded = openConversation
    ? false
    : (initialTasks ?? requestedTasks)
      ? true
      : readSavedWorkbenchExpanded(project.id);
  const requestedPanel: WorkbenchPanel | undefined = openPanel;
  const urlTab = router.searchParams.get("tab");
  const requestedDrawer = requestedPanel ?? (isWorkbenchLinkTab(urlTab) ? urlTab : undefined);

  const [savedTab, setRightTab] = useState<WorkbenchRightTab>(
    () => (requestedPanel === "overview" ? "overview" : readSavedWorkbenchTab(project.id)),
  );
  // With no project links, keep the native split pane even if the workspace
  // has links of its own. Those are still available from the board menu.
  const activeLink = isWorkbenchLinkTab(savedTab) && projectLinks.length
    ? availableLinks.find((link) => savedTab === `link:${link.id}` && link.openMode === "embed")
    : undefined;
  // Never render a stale destination. While the catalog loads the native
  // tasks pane remains usable; after a definitive miss the preference resets.
  const rightTab = isWorkbenchLinkTab(savedTab) && !activeLink ? "issues" : savedTab;
  const catalogSettled = (query: {
    isFetchedAfterMount: boolean;
    isFetching: boolean;
    isSuccess: boolean;
    error: Error | null;
  }) => query.isFetchedAfterMount && !query.isFetching && (
    query.isSuccess || (query.error !== null && query.error instanceof ApiError && [403, 404].includes(query.error.status))
  );
  const linksSettled = catalogSettled(projectLinkQuery)
    && (!projectLinks.length || catalogSettled(workspaceLinkQuery));
  useEffect(() => {
    if (!isWorkbenchLinkTab(savedTab) || activeLink || !linkScopeReady) return;
    if (canReadLinks && !linksSettled) return;
    setRightTab("issues");
    saveWorkbenchTab(project.id, "issues");
  }, [activeLink, canReadLinks, linkScopeReady, linksSettled, project.id, savedTab]);
  const [expanded, setExpanded] = useState<boolean>(initialExpanded);
  const [chatActivityOpen, setChatActivityOpen] = useState<boolean>(
    () => !initialExpanded && requestedPanel === "activity",
  );
  const [chatActivityReturn, setChatActivityReturn] = useState<ChatActivityReturn | null>(null);
  const [taskDrawer, setTaskDrawer] = useState<WorkbenchDrawerPanel | null>(
    () => (initialExpanded ? (requestedDrawer ?? null) : null),
  );
  const drawerLink = isWorkbenchLinkTab(taskDrawer)
    ? availableLinks.find((link) => taskDrawer === `link:${link.id}` && link.openMode === "embed")
    : undefined;
  const visibleTaskDrawer = isWorkbenchLinkTab(taskDrawer) && !drawerLink ? null : taskDrawer;
  const [panelHistoryPushed, setPanelHistoryPushed] = useState(false);
  const [drawerPeek, setDrawerPeek] = useState<IssuePeekState | null>(null);
  const [opening, setOpening] = useState<false | "pending" | "slow">(false);
  useEffect(() => {
    if (opening !== "pending") return;
    const timer = setTimeout(() => setOpening("slow"), 200);
    return () => clearTimeout(timer);
  }, [opening]);
  const revealTasks = useCallback(() => setOpening(false), []);
  const layoutTrigger = useRef<HTMLButtonElement>(null);
  const overviewTriggerRef = useRef<HTMLButtonElement>(null);
  const taskLinksTriggerRef = useRef<HTMLButtonElement>(null);
  const drawerRef = useRef<HTMLElement>(null);
  const [chatActions, setChatActions] = useState<HTMLDivElement | null>(null);
  const [taskActions, setTaskActions] = useState<HTMLDivElement | null>(null);
  const [layoutHost, setLayoutHost] = useState<HTMLDivElement | null>(null);
  const [visited, setVisited] = useState(expanded);
  const [peek, setPeek] = useState<IssuePeekState | null>(null);
  const selectedIssueId = peek?.issueId ?? null;
  const drawerPeekId = drawerPeek?.issueId ?? null;
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [swappingLead, setSwappingLead] = useState(false);

  const { frame, narrow } = useWorkbenchWidth();
  const compact = isMobile || narrow;
  const rightRef = useRef<HTMLElement>(null);
  const splitRef = useRef<HTMLDivElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const backChatRef = useRef<HTMLButtonElement>(null);
  const [narrowRight, setNarrowRight] = useState(
    () => !initialExpanded && Boolean(requestedPanel),
  );
  const showRight = compact ? narrowRight : rightPanelOpen;
  const [anchor, setAnchor] = useState<ListAnchor | null>(null);

  const issueScope = useMemo(
    () => ({ type: "project" as const, projectId: project.id }),
    [project.id],
  );
  const savedStore = useMemo(() => getIssueSurfaceViewStore(issueScopeKey(issueScope)), [issueScope]);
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

  const syncPanelUrl = useCallback(
    (nextPanel: WorkbenchDrawerPanel | null, mode: "push" | "replace") => {
      const params = new URLSearchParams(router.searchParams);
      if (nextPanel) {
        params.set("tab", nextPanel);
      } else if (!expanded && params.has("view")) {
        params.set("tab", "chat");
      } else {
        params.delete("tab");
      }
      const nextPath = currentPath({ ...router, searchParams: params });
      if (nextPath === currentPath(router)) return;
      if (mode === "push") {
        setPanelHistoryPushed(true);
        router.push(nextPath);
      } else {
        router.replace(nextPath);
      }
    },
    [expanded, router],
  );

  const dismissPanelUrl = useCallback(() => {
    if (panelHistoryPushed) {
      setPanelHistoryPushed(false);
      router.back();
    } else {
      syncPanelUrl(null, "replace");
    }
  }, [panelHistoryPushed, router, syncPanelUrl]);

  const handleSelectTab = useCallback(
    (tab: WorkbenchRightTab) => {
      setAnchor(null);
      setRightTab(tab);
      saveWorkbenchTab(project.id, tab);
      const currentTab = router.searchParams.get("tab");
      if (currentTab === "overview" || currentTab === "activity") {
        setPanelHistoryPushed(false);
        syncPanelUrl(null, "replace");
      }
    },
    [project.id, router.searchParams, syncPanelUrl],
  );

  const openTaskDrawer = useCallback(
    (panel: WorkbenchDrawerPanel) => {
      const wasOpen = taskDrawer !== null;
      setTaskDrawer(panel);
      setDrawerPeek(null);
      syncPanelUrl(panel, wasOpen ? "replace" : "push");
    },
    [syncPanelUrl, taskDrawer],
  );

  const restoreDrawerFocus = useCallback((panel: WorkbenchDrawerPanel | null) => {
    requestAnimationFrame(() => {
      const trigger = isWorkbenchLinkTab(panel) ? taskLinksTriggerRef.current : null;
      (trigger ?? overviewTriggerRef.current)?.focus({ preventScroll: true });
    });
  }, []);

  const closeTaskDrawer = useCallback(
    (restoreFocus = true) => {
      setTaskDrawer(null);
      setDrawerPeek(null);
      dismissPanelUrl();
      if (restoreFocus) restoreDrawerFocus(taskDrawer);
    },
    [dismissPanelUrl, restoreDrawerFocus, taskDrawer],
  );

  const openProjectLink = (link: WorkspaceLink) => {
    if (!workspace || !canReadLinks) return;
    const destination = linkDestination(link, workspace);
    if (!destination) return;
    if (link.openMode === "new_tab") {
      openExternal(destination);
    } else if (expanded) {
      openTaskDrawer(`link:${link.id}`);
    } else {
      handleSelectTab(`link:${link.id}`);
    }
  };

  const handleBoardPeekOpen = useCallback(() => {
    if (taskDrawer) closeTaskDrawer(false);
  }, [closeTaskDrawer, taskDrawer]);

  const openActivityPanel = useCallback(() => {
    if (expanded) {
      openTaskDrawer("activity");
      return;
    }
    const wasOpen = chatActivityOpen;
    if (!wasOpen) {
      setChatActivityReturn({ rightTab, rightPanelOpen, narrowRight });
    }
    setChatActivityOpen(true);
    setRightPanelOpen(true);
    setNarrowRight(true);
    setPeek(null);
    syncPanelUrl("activity", wasOpen ? "replace" : "push");
  }, [chatActivityOpen, expanded, narrowRight, openTaskDrawer, rightPanelOpen, rightTab, syncPanelUrl]);

  const returnToOverviewFromActivity = useCallback(() => {
    if (expanded) {
      openTaskDrawer("overview");
      return;
    }
    setChatActivityOpen(false);
    setChatActivityReturn(null);
    setPeek(null);
    setRightTab("overview");
    setRightPanelOpen(true);
    setNarrowRight(true);
    dismissPanelUrl();
  }, [dismissPanelUrl, expanded, openTaskDrawer]);

  const closeChatActivity = useCallback(() => {
    setChatActivityOpen(false);
    setPeek(null);
    if (chatActivityReturn) {
      setRightTab(chatActivityReturn.rightTab);
      setRightPanelOpen(chatActivityReturn.rightPanelOpen);
      setNarrowRight(chatActivityReturn.narrowRight);
      setChatActivityReturn(null);
    } else if (compact) {
      setNarrowRight(false);
    }
    dismissPanelUrl();
  }, [chatActivityReturn, compact, dismissPanelUrl]);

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

  // A new deep link (or Browser Back/Forward) can arrive while this project is
  // already mounted. Removing its query after a manual choice must not restart
  // chat or reset scroll nodes.
  const entryKey = openConversation
    ? "chat"
    : `${requestedTasks ? "tasks" : ""}:${requestedDrawer ?? ""}`;
  const [previousEntry, setPreviousEntry] = useState(() => ({
    key: entryKey,
    panel: requestedDrawer,
  }));
  if (previousEntry.key !== entryKey) {
    const prevPanel = previousEntry.panel;
    setPreviousEntry({ key: entryKey, panel: requestedDrawer });
    if (openConversation) {
      setOpening(false);
      setExpanded(false);
      setTaskDrawer(null);
      setDrawerPeek(null);
      setChatActivityOpen(false);
      setChatActivityReturn(null);
      setPanelHistoryPushed(false);
      setNarrowRight(false);
      setRightPanelOpen(true);
      setPeek(null);
    } else if (requestedTasks) {
      setOpening(false);
      setExpanded(true);
      setVisited(true);
      setTaskDrawer(requestedDrawer ?? null);
      setDrawerPeek(null);
      setChatActivityOpen(false);
      setChatActivityReturn(null);
      setPanelHistoryPushed(false);
      setPeek(null);
    } else if (expanded && isWorkbenchLinkTab(requestedDrawer ?? null)) {
      setTaskDrawer(requestedDrawer ?? null);
      setDrawerPeek(null);
    } else if (requestedPanel === "activity") {
      if (!prevPanel) setPanelHistoryPushed(true);
      if (expanded) {
        setTaskDrawer("activity");
        setDrawerPeek(null);
      } else {
        if (!chatActivityOpen) {
          setChatActivityReturn({ rightTab, rightPanelOpen, narrowRight });
        }
        setChatActivityOpen(true);
        setRightPanelOpen(true);
        setNarrowRight(true);
        setPeek(null);
      }
    } else if (requestedPanel === "overview") {
      if (!prevPanel) setPanelHistoryPushed(true);
      if (expanded) {
        setTaskDrawer("overview");
        setDrawerPeek(null);
      } else {
        setChatActivityOpen(false);
        setChatActivityReturn(null);
        setRightTab("overview");
        setRightPanelOpen(true);
        setNarrowRight(true);
        setPeek(null);
      }
    } else if (prevPanel) {
      // Browser Back popped ?tab=activity or ?tab=overview.
      setPanelHistoryPushed(false);
      if (expanded) {
        if (taskDrawer !== null) {
          setTaskDrawer(null);
          setDrawerPeek(null);
        }
      } else if (chatActivityOpen) {
        setChatActivityOpen(false);
        setPeek(null);
        if (chatActivityReturn) {
          setRightTab(chatActivityReturn.rightTab);
          setRightPanelOpen(chatActivityReturn.rightPanelOpen);
          setNarrowRight(chatActivityReturn.narrowRight);
          setChatActivityReturn(null);
        } else if (compact) {
          setNarrowRight(false);
        }
      }
    }
  }

  // Browser Back can fire before an async searchParams transition flushes after
  // history.pushState. Reconcile directly on popstate so fast Back presses
  // always close or switch the open panel cleanly.
  useEffect(() => {
    if (!taskDrawer && !chatActivityOpen) return;
    function onPopState() {
      const nextTab = new URLSearchParams(window.location.search).get("tab");
      if (expanded) {
        if (nextTab === "overview" || nextTab === "activity" || isWorkbenchLinkTab(nextTab)) {
          setTaskDrawer(nextTab);
          setDrawerPeek(null);
        } else {
          setTaskDrawer(null);
          setDrawerPeek(null);
          setPanelHistoryPushed(false);
          restoreDrawerFocus(taskDrawer);
        }
      } else if (chatActivityOpen && nextTab !== "activity") {
        setChatActivityOpen(false);
        setPeek(null);
        setPanelHistoryPushed(false);
        if (chatActivityReturn) {
          setRightTab(chatActivityReturn.rightTab);
          setRightPanelOpen(chatActivityReturn.rightPanelOpen);
          setNarrowRight(chatActivityReturn.narrowRight);
          setChatActivityReturn(null);
        } else if (compact) {
          setNarrowRight(false);
        }
      }
    }
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, [chatActivityOpen, chatActivityReturn, compact, expanded, restoreDrawerFocus, taskDrawer]);

  // A sidebar revisit can restore the task view into the URL after chat
  // has opened. Keep that URL unambiguous on the next reload too.
  useEffect(() => {
    if (openConversation || requestedTasks || requestedPanel || expanded || !router.searchParams.has("view")) return;
    const params = new URLSearchParams(router.searchParams);
    params.set("tab", "chat");
    router.replace(currentPath({ ...router, searchParams: params }));
  }, [expanded, openConversation, requestedPanel, requestedTasks, router]);

  const selectSurface = useCallback((tasks: boolean) => {
    setHasChoice(true);
    setExpanded(tasks);
    setPanelHistoryPushed(false);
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
    setChatActivityOpen(false);
    setChatActivityReturn(null);
    setOpening("pending");
    selectSurface(true);
  }, [activeView, fullStore, hasChoice, linkedStore, selectSurface, workbenchIssueStore]);

  const handleRestoreSplit = useCallback(() => {
    const fullState = fullStore.getState();
    setAnchor(fullState.viewMode === "list" ? captureListAnchor(frame.current) : null);
    setNarrowRight(false);
    setTaskDrawer(null);
    setDrawerPeek(null);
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

  const drawerPeekActions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId, options) => {
        setDrawerPeek((prev) => nextOpenPeekState(prev, issueId, options));
      },
      toggle: (issueId, options) => {
        setDrawerPeek((prev) => nextTogglePeekState(prev, issueId, true, options));
      },
      close: () => setDrawerPeek(null),
      publishColumns: () => {},
    }),
    [],
  );

  const focusBack = useCallback((button: HTMLButtonElement | null) => {
    button?.focus({ preventScroll: true });
  }, []);
  const restorePeekFocus = (container: HTMLElement | null, prev: IssuePeekState) => {
    const entryId = prev.anchorId?.startsWith("activity:") ? prev.anchorId.slice("activity:".length) : null;
    const target =
      (entryId
        ? container?.querySelector<HTMLElement>(`[data-activity-entry="${CSS.escape(entryId)}"] a`)
        : null) ??
      container?.querySelector<HTMLElement>(`[data-peek-target="${CSS.escape(prev.issueId)}"] a`);
    target?.focus({ preventScroll: true });
  };
  const previousPeek = useRef<IssuePeekState | null>(null);
  useLayoutEffect(() => {
    if (previousPeek.current && !peek && showRight && !expanded) {
      restorePeekFocus(rightRef.current, previousPeek.current);
    }
    previousPeek.current = peek;
  }, [peek, showRight, expanded]);

  const previousDrawerPeek = useRef<IssuePeekState | null>(null);
  useLayoutEffect(() => {
    if (previousDrawerPeek.current && !drawerPeek && expanded && taskDrawer) {
      restorePeekFocus(drawerRef.current, previousDrawerPeek.current);
    }
    previousDrawerPeek.current = drawerPeek;
  }, [drawerPeek, expanded, taskDrawer]);

  // Move keyboard focus into the Tasks drawer when it opens or switches
  // between Overview and Activity so Tab never lands on covered header controls.
  const previousTaskDrawer = useRef<WorkbenchDrawerPanel | null>(null);
  useLayoutEffect(() => {
    const active = expanded ? visibleTaskDrawer : null;
    if (active && previousTaskDrawer.current !== active) {
      drawerRef.current?.focus({ preventScroll: true });
    }
    previousTaskDrawer.current = active;
  }, [expanded, visibleTaskDrawer]);

  useEffect(() => {
    if (!showRight || expanded) return;
    if (!selectedIssueId && !chatActivityOpen) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (isEditableShortcutTarget(event.target) || isPortalLayerShortcutTarget(event.target)) return;
      if (hasFullscreenPreview() || useModalStore.getState().modal) return;
      event.preventDefault();
      if (selectedIssueId) setPeek(null);
      else closeChatActivity();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [chatActivityOpen, closeChatActivity, expanded, selectedIssueId, showRight]);

  useEffect(() => {
    if (!expanded || !visibleTaskDrawer) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (isEditableShortcutTarget(event.target) || isPortalLayerShortcutTarget(event.target)) return;
      if (hasFullscreenPreview() || useModalStore.getState().modal) return;
      event.preventDefault();
      if (drawerPeekId) setDrawerPeek(null);
      else closeTaskDrawer();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [closeTaskDrawer, drawerPeekId, expanded, visibleTaskDrawer]);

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
        className="relative h-7 whitespace-nowrap rounded-md px-2 hover:text-foreground aria-pressed:bg-surface aria-pressed:text-foreground aria-pressed:shadow-surface"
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
          className="h-7 whitespace-nowrap rounded-md px-2 hover:text-foreground"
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
        onPeekOpen={handleBoardPeekOpen}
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
              beforeCreate={
                <>
                  <ProjectLinksMenu links={availableLinks} onOpen={openProjectLink} triggerRef={taskLinksTriggerRef} />
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          ref={overviewTriggerRef}
                          type="button"
                          variant={visibleTaskDrawer && !drawerLink ? "secondary" : "ghost"}
                          size="sm"
                          data-testid="project-workbench-overview-btn"
                          aria-label={t(($) => $.workbench.tab_overview)}
                          aria-expanded={Boolean(visibleTaskDrawer && !drawerLink)}
                          onClick={() => openTaskDrawer("overview")}
                          className={cn(
                            "h-7 gap-1.5 px-2 text-caption",
                            visibleTaskDrawer && !drawerLink ? "text-foreground" : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          <FileText className="size-3.5" />
                          <span className="hidden whitespace-nowrap @min-[440px]/issue-header:inline">
                            {t(($) => $.workbench.tab_overview)}
                          </span>
                        </Button>
                      }
                    />
                    <TooltipContent side="bottom">{t(($) => $.workbench.tab_overview)}</TooltipContent>
                  </Tooltip>
                </>
              }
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
                    className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md px-2 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
                  >
                    <ArrowLeft className="size-3.5" />
                    <span>
                      {chatActivityOpen
                        ? t(($) => $.detail.tab_activity)
                        : rightTab === "overview"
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

      {/* In-place Activity overlay — sits over the right-pane tabs (below IssueDetail peek)
          so Overview editor state and Issues scroll stay intact underneath. */}
      <AnimatePresence initial={false}>
        {chatActivityOpen && (
          <WorkbenchActivityOverlay label={t(($) => $.detail.tab_activity)}>
            <div
              aria-hidden={Boolean(selectedIssueId)}
              inert={Boolean(selectedIssueId) || undefined}
              className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
            >
              <WorkbenchActivityHeader
                onBackToOverview={returnToOverviewFromActivity}
                onClose={closeChatActivity}
              />
              <ProjectActivityPanel projectId={project.id} />
            </div>
          </WorkbenchActivityOverlay>
        )}
      </AnimatePresence>

      {/* Main Tabs Surface — isolated stacking context so ListView sticky headers
          (z-10) stay beneath WorkbenchActivityOverlay (z-10) and WorkbenchDetail (z-20). */}
      <Tabs
        value={activeLink && activeLink.id !== primaryLink?.id ? null : rightTab}
        onValueChange={(tab) => {
          if (typeof tab === "string") handleSelectTab(tab as WorkbenchRightTab);
        }}
        aria-hidden={Boolean(selectedIssueId || chatActivityOpen)}
        inert={Boolean(selectedIssueId || chatActivityOpen) || undefined}
        className="relative z-0 isolate h-full min-h-0 min-w-0 flex-1 gap-0"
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
          <div className="flex min-w-0 items-center gap-1">
            <TabsList aria-label={t(($) => $.workbench.tabs_aria)} className="min-w-0 max-w-full">
              <TabsTrigger
                value="overview"
                className="min-w-0 flex-initial px-2 text-label @min-[420px]/workbench-right:shrink-0"
                data-testid="project-workbench-tab-overview"
              >
                <FileText className="hidden size-3.5 @min-[360px]/workbench-right:block" />
                <span className="truncate">{t(($) => $.workbench.tab_overview)}</span>
              </TabsTrigger>
              <TabsTrigger
                value="issues"
                className="min-w-0 flex-initial px-2 text-label @min-[420px]/workbench-right:shrink-0"
                data-testid="project-workbench-tab-issues"
              >
                <CheckCircle2 className="hidden size-3.5 @min-[360px]/workbench-right:block" />
                <span className="truncate">{t(($) => $.workbench.tab_issues)}</span>
                {totalIssueCount > 0 && (
                  <span className="text-micro tabular-nums text-foreground">{totalIssueCount}</span>
                )}
              </TabsTrigger>
              {primaryLink && (
                <TabsTrigger
                  value={`link:${primaryLink.id}`}
                  title={primaryLink.name}
                  className="min-w-0 flex-initial px-2 text-label"
                >
                  <LinkIcon icon={primaryLink.icon} />
                  <span className="truncate">{primaryLink.name}</span>
                </TabsTrigger>
              )}
            </TabsList>
            {projectLinks.length > 0 && (
              <ProjectLinksMenu
                links={availableLinks.filter((link) => link.id !== primaryLink?.id)}
                onOpen={openProjectLink}
              />
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {rightTab === "overview" && (
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      data-testid="project-workbench-overview-activity-btn"
                      aria-label={t(($) => $.detail.tab_activity)}
                      onClick={openActivityPanel}
                      className="h-7 gap-1 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <ActivityIcon className="size-3.5" />
                      <span className="hidden whitespace-nowrap @min-[400px]/workbench-right:inline">
                        {t(($) => $.detail.tab_activity)}
                      </span>
                    </Button>
                  }
                />
                <TooltipContent side="bottom">{t(($) => $.detail.tab_activity)}</TooltipContent>
              </Tooltip>
            )}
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
                      <span
                        className={cn(
                          "hidden whitespace-nowrap",
                          primaryLink || rightTab === "overview"
                            ? "@min-[500px]/workbench-right:inline"
                            : "@min-[440px]/workbench-right:inline",
                        )}
                      >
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

        {/* TAB 1: OVERVIEW (Inline Core Properties + Living Markdown + Resources)
            Keep mounted across Chat <-> Tasks switches so scroll and disclosure state
            survive; unmount only while the Tasks Overview drawer is actively mounted. */}
        {rightTab === "overview" && !(expanded && taskDrawer === "overview") && (
          <TabsContent value="overview" className="flex min-h-0 min-w-0 flex-col">
            <ProjectWorkbenchOverview
              project={project}
              overview={overview}
              onUpdate={onUpdate}
              onStatusChange={onStatusChange}
              onOpenWorkflow={onOpenWorkflow}
              onOpenLink={openProjectLink}
            />
          </TabsContent>
        )}

        {/* TAB 2: ISSUES (Strictly List mode in dual-pane right column) */}
        {rightTab === "issues" && (
          <TabsContent value="issues" className="flex min-h-0 flex-col overflow-hidden">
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
          </TabsContent>
        )}
        {workspace && activeLink && (activeLink.id === primaryLink?.id ? (
          <TabsContent value={`link:${activeLink.id}`} className="flex min-h-0 min-w-0 flex-col">
            <EmbeddedLinkPanel link={activeLink} workspace={workspace} />
          </TabsContent>
        ) : (
          <section aria-label={activeLink.name} className="flex min-h-0 min-w-0 flex-1 flex-col">
            <EmbeddedLinkPanel link={activeLink} workspace={workspace} />
          </section>
        ))}
      </Tabs>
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
        compact={compact}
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
        !single && "w-[var(--chat-width,48%)] has-[input:focus]:[&>[data-sidebar=trigger]]:@max-[410px]/project-header:invisible",
      )}>
        <div className={cn(
          "flex min-w-0 items-center",
          compact
            ? "shrink-0 max-w-[35cqw] @max-[700px]/workbench:max-w-[38cqw]"
            : "relative min-w-20 max-[901px]:min-w-12",
          // Borrow the icon and nav space for the editor without reflowing
          // the row between pointerdown (blur) and click.
          !single && "@max-[410px]/project-header:has-[input:focus]:[&_[data-project-icon]]:invisible",
        )}>
          <ProjectIdentity ref={header} project={project} onUpdate={onUpdate} compact />
        </div>
        {switcher}
        {/* Keep chat actions in layout under the board toolbar so the title
            has the same intrinsic space in both views, even after a resize. */}
        <div className={compact ? "contents" : "relative flex flex-1 items-center"}>
          <div ref={setChatActions} inert={showingTasks} className={cn(
            "flex items-center",
            compact ? "ml-auto min-w-0" : "flex-1 mr-[clamp(-10px,10cqw-43px,0px)]",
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

      {/* Tasks-mode side drawer (Overview / Activity + in-place IssueDetail peek).
          Overlays the right side of the task surface without resizing or remounting it. */}
      <AnimatePresence initial={false}>
        {expanded && visibleTaskDrawer && (
          <WorkbenchDrawer
            panelRef={drawerRef}
            compact={compact}
            label={
              drawerLink?.name ?? (taskDrawer === "activity"
                ? t(($) => $.detail.tab_activity)
                : t(($) => $.workbench.tab_overview))
            }
          >
            <IssuePeekActionsContext.Provider value={drawerPeekActions}>
              <IssuePeekIdContext.Provider value={drawerPeekId}>
                <IssuePeekAnchorContext.Provider value={null}>
                  <IssuePeekPreferPlainClickContext.Provider value={true}>
                    <AnimatePresence initial={false}>
                      {drawerPeekId && (
                        <WorkbenchDetail key={drawerPeekId}>
                          <IssueDetail
                            issueId={drawerPeekId}
                            variant="peek"
                            defaultSidebarOpen={false}
                            onDelete={() => setDrawerPeek(null)}
                            leadingAction={
                              <button
                                type="button"
                                ref={focusBack}
                                data-testid="project-workbench-back-btn"
                                onClick={() => setDrawerPeek(null)}
                                className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
                              >
                                <ArrowLeft className="size-3.5" />
                                <span>
                                  {taskDrawer === "activity"
                                    ? t(($) => $.detail.tab_activity)
                                    : t(($) => $.workbench.tab_overview)}
                                </span>
                              </button>
                            }
                          />
                        </WorkbenchDetail>
                      )}
                    </AnimatePresence>

                    <div
                      aria-hidden={Boolean(drawerPeekId)}
                      inert={Boolean(drawerPeekId) || undefined}
                      className="relative z-0 isolate flex h-full min-h-0 min-w-0 flex-1 flex-col"
                    >
                      {drawerLink && workspace ? (
                        <EmbeddedLinkPanel
                          link={drawerLink}
                          workspace={workspace}
                          trailing={
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-sm"
                              data-testid="project-workbench-panel-close-btn"
                              aria-label={t(($) => $.workbench.close_panel)}
                              onClick={() => closeTaskDrawer()}
                            >
                              <X />
                            </Button>
                          }
                        />
                      ) : taskDrawer === "overview" ? (
                        <>
                          <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3">
                            <div className="flex min-w-0 items-center gap-2">
                              <FileText className="size-4 shrink-0 text-muted-foreground" />
                              <h2 className="truncate text-label font-medium text-foreground">
                                {t(($) => $.workbench.tab_overview)}
                              </h2>
                            </div>
                            <div className="flex shrink-0 items-center gap-1">
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                data-testid="project-workbench-overview-activity-btn"
                                onClick={openActivityPanel}
                                className="h-7 gap-1.5 px-2 text-caption text-muted-foreground hover:text-foreground"
                              >
                                <ActivityIcon className="size-3.5" />
                                <span className="whitespace-nowrap">
                                  {t(($) => $.detail.tab_activity)}
                                </span>
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                data-testid="project-workbench-panel-close-btn"
                                aria-label={t(($) => $.workbench.close_panel)}
                                onClick={() => closeTaskDrawer()}
                                className="text-muted-foreground hover:text-foreground"
                              >
                                <X className="size-4" />
                              </Button>
                            </div>
                          </header>
                          <ProjectWorkbenchOverview
                            project={project}
                            overview={overview}
                            onUpdate={onUpdate}
                            onStatusChange={onStatusChange}
                            onOpenWorkflow={onOpenWorkflow}
                            onOpenLink={openProjectLink}
                          />
                        </>
                      ) : (
                        <>
                          <WorkbenchActivityHeader
                            onBackToOverview={returnToOverviewFromActivity}
                            onClose={() => closeTaskDrawer()}
                          />
                          <ProjectActivityPanel projectId={project.id} />
                        </>
                      )}
                    </div>
                  </IssuePeekPreferPlainClickContext.Provider>
                </IssuePeekAnchorContext.Provider>
              </IssuePeekIdContext.Provider>
            </IssuePeekActionsContext.Provider>
          </WorkbenchDrawer>
        )}
      </AnimatePresence>
    </div>
  );
}
