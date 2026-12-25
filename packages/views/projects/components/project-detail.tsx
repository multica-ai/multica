"use client";

import { lazy, Suspense, useMemo, useState, useCallback, useRef, useEffect } from "react";
import { createScopedIssueViewStore } from "@multica/core/issues/stores/view-store";
import { useRegisterCommandBarContext } from "../../search/register-context";
import { useDefaultLayout } from "react-resizable-panels";
import { Activity, Archive, ArchiveRestore, FileQuestion, Link2, MessageSquare, Monitor, Pencil, Trash2, Type } from "@multica/ui/icons";
import { BellToggleIcon, PinToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { SidebarToggleIcon } from "@multica/ui/components/ui/sidebar";
import { onlineManager, useQuery } from "@tanstack/react-query";
import { cn } from "@multica/ui/lib/utils";
import { copyText, copyTextAndHtml } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { isFeatureLockedError } from "@multica/core/billing";
import type { ProjectStatus, UpdateProjectRequest } from "@multica/core/types";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { canDeleteProject } from "@multica/core/projects/deletion-permissions";
import { projectDetailOptions, projectSubscriptionOptions } from "@multica/core/projects/queries";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { useUpdateProject, useDeleteProject, useSetProjectSubscription, ProjectDeletionOfflineError } from "@multica/core/projects/mutations";
import { pinListOptions } from "@multica/core/pins";
import { useCreatePin, useDeletePin } from "@multica/core/pins";
import { useModalStore } from "@multica/core/modals";
import { memberListOptions, agentListOptions, workspaceListOptions } from "@multica/core/workspace/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { useRecentContextStore } from "@multica/core/chat";
import { useWorkspacePaths } from "@multica/core/paths";
import { MULTICA_V1_FLAG } from "@multica/core/feature-flags";
import { ProjectInsights } from "./project-insights";
import { ProjectPropertiesPanel } from "./project-properties";
import { ProjectActivityPage } from "./project-activity";
import { ProjectOverviewBody, ProjectOverviewHeader, ProjectTabs } from "./project-overview";
import { saveWorkbenchTab } from "./workbench-storage";

const ProjectWorkbench = lazy(() =>
  import("./project-workbench").then((m) => ({ default: m.ProjectWorkbench })),
);
import {
  defaultProjectTab,
  isProjectTab,
  useProjectTabStore,
  type ProjectTab,
} from "@multica/core/projects/tab-store";
import { AppLink, currentPath, useNavigation } from "../../navigation";
import { usePaidFeatureErrorMessage } from "../../billing";
import { ProjectWorkflowMenuItem, ProjectWorkflowSheet } from "../../workflows/project-workflow-sheet";
import { IssueSurface } from "../../issues/surface/issue-surface";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { ResizablePanelGroup, ResizablePanel, ResizableHandle } from "@multica/ui/components/ui/resizable";
import { Sheet, SheetContent } from "@multica/ui/components/ui/sheet";
import { useMobileBreakpoint } from "@multica/ui/hooks/use-mobile";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import { IssueViewHeader } from "../../issue-views/view-header";
import {
  AnimatedRightSidebar,
  getAnimatedRightSidebarInitialOpen,
  rightSidebarPanelMotionProps,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "../../layout/animated-right-sidebar";
import { CollectionPageState } from "../../layout/collection-page";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "../../i18n";
import { titleLinkPayload } from "../../common/title-link";
import {
  ArchivedProjectNotice,
  ArchivedProjectTag,
  useArchiveProjects,
  useOfferArchiveOnComplete,
  useRestoreProjects,
} from "./project-archive";
import { PageHeader, PAGE_GUTTER } from "../../layout/page-header";
import { OBJECT_PAGE_BODY } from "../../layout/object-page";

export const PROJECT_DETAIL_LAYOUT_ID = "multica_project_detail_layout";

const PROJECT_SIDEBAR_PROPERTY_ROWS = 7;
const PROJECT_SIDEBAR_ACTIVITY_ROWS = 3;

/**
 * Loading frame for ProjectDetail: mirrors the 48px header, tab slots, reading
 * column, and saved desktop right-sidebar state so data landing causes no
 * horizontal or vertical layout jump.
 */
export function ProjectDetailSkeleton({
  sidebar = true,
  layoutId = PROJECT_DETAIL_LAYOUT_ID,
}: {
  sidebar?: boolean;
  layoutId?: string;
} = {}) {
  const isMobileViewport = useMobileBreakpoint();
  const { defaultLayout } = useDefaultLayout({ id: layoutId });
  const sidebarOpen =
    sidebar && isMobileViewport !== true && getAnimatedRightSidebarInitialOpen(true, defaultLayout);
  const restoredSidebarPercent =
    typeof defaultLayout?.sidebar === "number" && defaultLayout.sidebar > 0
      ? defaultLayout.sidebar
      : undefined;

  return (
    <div
      data-mc="object-page"
      data-type="project"
      data-testid="project-detail-skeleton"
      aria-busy="true"
      className="flex min-h-0 flex-1"
    >
      <div className="flex min-w-0 flex-1 flex-col">
        <PageHeader>
          <div className="flex min-w-0 flex-1 items-center gap-1 self-stretch">
            <div className="flex h-7 items-center gap-2 px-2">
              <Skeleton className="size-4 shrink-0 rounded-sm" />
              <Skeleton className="h-4 w-28" />
            </div>
            <div
              data-testid="project-detail-skeleton-tabs"
              className="flex shrink-0 items-center self-stretch"
            >
              <div className="flex h-full items-center px-2.5">
                <Skeleton className="h-3.5 w-14" />
              </div>
              <div className="flex h-full items-center px-2.5">
                <Skeleton className="h-3.5 w-14" />
              </div>
              <div className="flex h-full items-center px-2.5">
                <Skeleton className="h-3.5 w-12" />
              </div>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <Skeleton className="size-7 rounded-md" />
          </div>
        </PageHeader>
        <div className="min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]">
          <div className={OBJECT_PAGE_BODY}>
            <div className="flex items-center gap-3">
              <Skeleton className="size-12 shrink-0 rounded-xl" />
              <Skeleton className="h-7 w-56" />
            </div>
            <div className="space-y-2">
              <div className="flex h-7 items-center">
                <Skeleton className="h-4 w-24" />
              </div>
              <div className="space-y-2">
                <Skeleton className="h-4 w-full" />
                <Skeleton className="h-4 w-5/6" />
                <Skeleton className="h-4 w-2/3" />
              </div>
            </div>
            <div className="space-y-2">
              <div className="flex h-7 items-center">
                <Skeleton className="h-4 w-24" />
              </div>
              <Skeleton className="h-14 w-full rounded-lg" />
            </div>
          </div>
        </div>
      </div>
      {sidebarOpen && (
        <div
          data-testid="project-detail-skeleton-sidebar"
          className={cn(
            "hidden shrink-0 overflow-hidden border-l p-4 [scrollbar-gutter:stable] md:block",
            restoredSidebarPercent === undefined
              ? "w-80"
              : "min-w-[260px] max-w-[420px]",
          )}
          style={
            restoredSidebarPercent !== undefined
              ? { width: `${restoredSidebarPercent}%` }
              : undefined
          }
        >
          <div className="space-y-5">
            <div>
              <div className="mb-2 flex items-center px-2 py-1">
                <Skeleton className="h-3.5 w-20" />
              </div>
              <div className="space-y-0.5 pl-2">
                {Array.from({ length: PROJECT_SIDEBAR_PROPERTY_ROWS }, (_, i) => (
                  <div key={i} className="flex min-h-8 items-center gap-2">
                    <Skeleton className="h-3 w-16 shrink-0" />
                    <Skeleton className="h-4 w-24" />
                  </div>
                ))}
              </div>
            </div>
            <div>
              <div className="mb-2 flex items-center px-2 py-1">
                <Skeleton className="h-3.5 w-16" />
              </div>
              <div className="space-y-2.5 pl-2">
                {Array.from({ length: PROJECT_SIDEBAR_ACTIVITY_ROWS }, (_, i) => (
                  <Skeleton key={i} className="h-8 w-full" />
                ))}
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

// ProjectDetail

export function ProjectDetail({ projectId }: { projectId: string }) {
  const { t } = useT("projects");
  const { t: tCommon } = useT("common");
  const { t: tChat } = useT("chat");
  const wsId = useWorkspaceId();
  const { data: workspaceList = [] } = useQuery(workspaceListOptions());
  const workbenchEnabled =
    workspaceList.find((w) => w.id === wsId)?.feature_flags?.[MULTICA_V1_FLAG] === true;
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const userId = useAuthStore((s) => s.user?.id);
  // A delayed click must never fall back to a different member's session,
  // initiate a new conversation, or render a stale transcript during revalidation.
  const target = router.searchParams.get("chat");
  const alert = router.searchParams.get("alert");
  const destination = useQuery({
    queryKey: ["project-chat-target", wsId, userId, projectId, target, alert],
    queryFn: () => api.projectChatActivity({ workspaceId: wsId }, target!),
    enabled: !!target && !!userId && workbenchEnabled,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const deleteProject = useDeleteProject();
  const deleted = deleteProject.isSuccess && deleteProject.variables === projectId;
  const { requestArchive, dialog: archiveDialog } = useArchiveProjects();
  const restore = useRestoreProjects();
  const offerArchive = useOfferArchiveOnComplete();
  const { data: project, isLoading } = useQuery({
    ...projectDetailOptions(wsId, projectId),
    enabled: !deleted,
  });
  useRegisterCommandBarContext(
    useMemo(() => (project ? { kind: "project", project } : null), [project]),
  );
  const recordRecentContext = useRecentContextStore((s) => s.recordVisit);
  useEffect(() => {
    if (project) {
      recordRecentContext(wsId, {
        type: "project",
        id: project.id,
        label: project.title,
        subtitle: project.description ?? undefined,
        icon: project.icon,
        projectStatus: project.status,
      });
    }
  }, [project?.id, project?.title, project?.description, project?.icon, project?.status, recordRecentContext, wsId]);
  const issueScope = useMemo(
    () => ({ type: "project" as const, projectId }),
    [projectId],
  );
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const updateProject = useUpdateProject();
  const paidFeatureError = usePaidFeatureErrorMessage();
  const deleting = deleteProject.isPending;
  const { data: pinnedItems = [] } = useQuery({
    ...pinListOptions(wsId, userId ?? ""),
    enabled: !!userId,
  });
  const isPinned = pinnedItems.some((p) => p.item_type === "project" && p.item_id === projectId);
  const role = members.find((m) => m.user_id === userId)?.role ?? null;
  // A guest (MUL-9420) reads the project, follows it and pins it; it changes
  // nothing about it.
  const guest = role === "guest";
  const canDelete = !!project && canDeleteProject(project, userId ?? null, role, agents);
  const createPin = useCreatePin();
  const deletePinMut = useDeletePin();
  const { data: isSubscribed = false } = useQuery({
    ...projectSubscriptionOptions(wsId, projectId),
    enabled: !!project,
  });
  const setSubscription = useSetProjectSubscription();
  const handleToggleSubscription = () => {
    setSubscription.mutate(
      { id: projectId, subscribed: !isSubscribed },
      {
        onSuccess: (subscribed) => {
          if (subscribed) toast.success(t(($) => $.detail.toast_subscribed));
        },
        onError: () => toast.error(t(($) => $.detail.toast_subscription_failed)),
      },
    );
  };
  const isMobileViewport = useMobileBreakpoint();
  const breakpointReady = isMobileViewport !== undefined;
  const isMobile = isMobileViewport === true;
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  // An Overview title edit that has not been saved yet, lifted here so a
  // layout switch that remounts the page body keeps it. Once the title is
  // saved (or changed elsewhere) the project's own title is the source again.
  const [titleDraft, setTitleDraft] = useState<string | undefined>(undefined);
  const projectTitle = project?.title;
  useEffect(() => {
    setTitleDraft(undefined);
  }, [projectId, projectTitle]);

  // Overview / Issues. An explicit ?tab= wins and is remembered; otherwise the
  // project opens on the tab this person last left it on.
  const tabParam = router.searchParams.get("tab");
  const requestedLayout = router.searchParams.get("layout") ?? router.searchParams.get("mode");
  const linkedLayout = (["board", "list", "table", "swimlane", "gantt"] as const)
    .find((mode) => mode === requestedLayout);
  // Layout links get an isolated store so following one cannot change the next ordinary visit.
  const linkedStore = useMemo(
    () => workbenchEnabled && linkedLayout ? createScopedIssueViewStore({ viewMode: linkedLayout }) : undefined,
    // A second project with the same layout must not inherit this temporary store.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [workbenchEnabled, linkedLayout, projectId],
  );
  // Both platforms can write an in-memory view into a bare project URL
  // after mount. Only an incoming view link should override the saved surface.
  const viewParam = router.searchParams.get("view");
  const [arrival, setArrival] = useState(() => ({ projectId, view: viewParam }));
  if (arrival.projectId !== projectId) setArrival({ projectId, view: viewParam });
  const linkedIssues = !!linkedLayout || (!!viewParam && viewParam === arrival.view);
  const rememberedTab = useProjectTabStore((s) => s.lastTab[projectId]);
  const rememberTab = useProjectTabStore((s) => s.remember);
  const tab: ProjectTab = isProjectTab(tabParam)
    ? tabParam
    : workbenchEnabled ? "issues" : defaultProjectTab(rememberedTab, project?.issue_count ?? 0);
  useEffect(() => {
    if (!workbenchEnabled && isProjectTab(tabParam)) rememberTab(projectId, tabParam);
  }, [projectId, tabParam, rememberTab, workbenchEnabled]);
  const handleTabChange = useCallback(
    (next: ProjectTab) => {
      rememberTab(projectId, next);
      if (next === "overview" || next === "issues") {
        saveWorkbenchTab(projectId, next);
      }
      const params = new URLSearchParams(router.searchParams);
      params.set("tab", next);
      router.replace(`${router.pathname}?${params.toString()}`);
    },
    [projectId, rememberTab, router],
  );
  const handleReturnToWorkbench = useCallback(() => {
    const params = new URLSearchParams(router.searchParams);
    params.set("tab", "chat");
    const qs = params.toString();
    router.replace(qs ? `${router.pathname}?${qs}` : router.pathname);
  }, [router]);

  // Sidebar panel
  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: PROJECT_DETAIL_LAYOUT_ID,
  });
  const rightSidebarShortcutTargetRef = useRef<HTMLDivElement | null>(null);
  const desktopSidebarInitialOpen = getAnimatedRightSidebarInitialOpen(
    true,
    defaultLayout,
  );
  // Desktop and mobile sidebar state must be separate. A single state defaulting
  // to `true` made the mobile <Sheet> mount in the open position on first render
  // (after `useIsMobile()` flipped from false→true), briefly covering the page
  // with its modal backdrop and locking scroll — leaving the page unresponsive.
  const {
    open: desktopSidebarOpen,
    defaultOpen: sidebarDefaultOpen,
    toggle: toggleDesktopSidebar,
    panelRef: sidebarRef,
    contentRef: sidebarContentRef,
    handleResize: handleDesktopSidebarResize,
  } = useAnimatedRightSidebarState(desktopSidebarInitialOpen);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const sidebarOpen = !breakpointReady ? false : isMobile ? mobileSidebarOpen : desktopSidebarOpen;
  const [workflowSheetOpen, setWorkflowSheetOpen] = useState(false);
  // The flow panel is its own modal sheet; it can't stack over the mobile sidebar sheet.
  const openWorkflowSheet = useCallback(() => {
    setMobileSidebarOpen(false);
    setWorkflowSheetOpen(true);
  }, []);

  useEffect(() => {
    if (isMobile) {
      setMobileSidebarOpen(false);
    }
  }, [isMobile]);

  const handleToggleSidebar = useCallback(() => {
    if (!breakpointReady) return;
    if (isMobile) {
      setMobileSidebarOpen((open) => !open);
      return;
    }

    toggleDesktopSidebar();
  }, [toggleDesktopSidebar, breakpointReady, isMobile]);

  useRightSidebarShortcut(rightSidebarShortcutTargetRef, handleToggleSidebar);

  // Both titles share a queue: a failed optimistic rollback must settle
  // before the next name or icon update snapshots the project.
  const identityWrites = useRef(Promise.resolve());
  const saveIdentity = (change: UpdateProjectRequest) => {
    const save = async () => {
      try {
        if (!onlineManager.isOnline()) throw new Error(t(($) => $.detail.identity_offline));
        await updateProject.mutateAsync({ id: projectId, ...change });
      } catch (error) {
        toast.error(t(($) => $.detail.identity_failed), {
          description: error instanceof Error ? error.message : undefined,
          action: { label: t(($) => $.workbench.overview_retry), onClick: () => saveIdentity(change) },
        });
      }
    };
    identityWrites.current = identityWrites.current.then(save);
  };

  // Lead popover

  const handleUpdateField = useCallback(
    (data: Parameters<typeof updateProject.mutate>[0] extends { id: string } & infer R ? R : never) => {
      if (!project) return;
      // Field edits roll back silently; a plan refusal (a lead who would join
      // a private project) needs saying why.
      updateProject.mutateAsync({ id: project.id, ...data }).catch((err: unknown) => {
        if (isFeatureLockedError(err)) toast.error(paidFeatureError(err, ""));
      });
    },
    [project, updateProject, paidFeatureError],
  );

  const handleStatusChange = useCallback(
    (status: ProjectStatus) => {
      if (!project) return;
      handleUpdateField({ status });
      offerArchive(project, status);
    },
    [project, handleUpdateField, offerArchive],
  );

  const handleDelete = useCallback(() => {
    if (!project || deleteProject.isPending) return;
    deleteProject.mutate(project.id, {
      onSuccess: () => {
        setDeleteDialogOpen(false);
        toast.success(t(($) => $.detail.toast_project_deleted));
        router.push(wsPaths.projects());
      },
      onError: (err) =>
        toast.error(
          err instanceof ProjectDeletionOfflineError
            ? t(($) => $.delete_dialog.offline_error)
            : err instanceof Error ? err.message : String(err),
        ),
    });
  }, [project, deleteProject, router, wsPaths, t]);

  if (isLoading || deleted || (target && destination.isLoading)) {
    return <ProjectDetailSkeleton sidebar={!isMobile && desktopSidebarOpen} />;
  }

  if (!project || (target && (!workbenchEnabled || !destination.isSuccess ||
      destination.data[0]?.project_id !== projectId || destination.data[0]?.session_id !== target ||
      project.chat_session_id !== target ||
      project.chat_session_owner_id !== userId))) {
    return (
      <div className="flex h-full flex-col">
        <CollectionPageState
          icon={FileQuestion}
          title={t(($) => $.detail.not_found)}
          description={t(($) => $.detail.not_found_description)}
          actions={
            <AppLink
              href={wsPaths.projects()}
              className={buttonVariants({ variant: "outline", size: "sm" })}
            >
              {t(($) => $.detail.back_to_list)}
            </AppLink>
          }
        />
      </div>
    );
  }

  const archived = !!project.archived_at;

  const sidebarContent = (
    <div className="space-y-5">
      <ProjectPropertiesPanel
        project={project}
        onUpdate={handleUpdateField}
        onStatusChange={handleStatusChange}
        onOpenWorkflow={openWorkflowSheet}
        readOnly={guest}
      />
      <ProjectInsights
        project={project}
        onShowActivity={() => {
          setMobileSidebarOpen(false);
          handleTabChange("activity");
        }}
      />
    </div>
  );

  const hasProjectChat =
    Boolean(project.lead_agent_id) && Boolean(project.chat_session_id);
  const isProjectChatOwner =
    !project.chat_session_owner_id ||
    (Boolean(userId) && project.chat_session_owner_id === userId);
  // Without a chat of their own, a person picks a Lead Agent inside the
  // workbench. An archived project cannot start one.
  const canUseProjectChat = isProjectChatOwner && (hasProjectChat || !archived);

  const canOpenWorkbench =
    workbenchEnabled &&
    !guest &&
    breakpointReady &&
    canUseProjectChat;
  // Preserve direct `?tab=activity` links and the workbench Activity menu item
  // by rendering the full ProjectActivityPage with a one-click return to Chat.
  const showActivityOverride = canOpenWorkbench && tabParam === "activity";
  const showWorkbench = canOpenWorkbench && !showActivityOverride;

  const projectMenu = (
    <>
      {!guest && !showWorkbench && (
        <DropdownMenuItem
          onClick={() =>
            useModalStore
              .getState()
              .open("project-rename", {
                projectId: project.id,
                title: project.title,
              })
          }
        >
          <Pencil className="h-3.5 w-3.5" />
          {t(($) => $.detail.rename_action)}
        </DropdownMenuItem>
      )}
      <DropdownMenuItem onClick={() => {
        void copyText(router.getShareableUrl(currentPath(router))).then((ok) => {
          if (ok) toast.success(t(($) => $.detail.toast_link_copied));
        });
      }}>
        <Link2 className="h-3.5 w-3.5" />
        {t(($) => $.detail.copy_link)}
      </DropdownMenuItem>
      {router.openInDesktop && (
        <DropdownMenuItem onClick={() => router.openInDesktop?.(currentPath(router))}>
          <Monitor className="h-3.5 w-3.5" />
          {tCommon(($) => $.navigation.open_in_desktop)}
        </DropdownMenuItem>
      )}
      <DropdownMenuItem onClick={() => {
        const { text, html } = titleLinkPayload(
          project.title,
          router.getShareableUrl(currentPath(router)),
        );
        void copyTextAndHtml(text, html).then((ok) => {
          if (ok) {
            toast.success(t(($) => $.detail.toast_title_link_copied));
          } else {
            toast.error(t(($) => $.detail.toast_title_link_copy_failed));
          }
        });
      }}>
        <Type className="h-3.5 w-3.5" />
        {t(($) => $.detail.copy_title_as_link)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => {
        if (isPinned) {
          deletePinMut.mutate({ itemType: "project", itemId: projectId });
        } else {
          createPin.mutate({ item_type: "project", item_id: projectId });
        }
      }}>
        <PinToggleIcon pinned={isPinned} className="size-3.5" />
        {isPinned ? t(($) => $.detail.unpin_tooltip) : t(($) => $.detail.pin_tooltip)}
      </DropdownMenuItem>
      <DropdownMenuItem
        disabled={setSubscription.isPending}
        onClick={handleToggleSubscription}
      >
        <BellToggleIcon active={isSubscribed} className="size-3.5" />
        {isSubscribed ? t(($) => $.detail.unsubscribe_action) : t(($) => $.detail.subscribe_action)}
      </DropdownMenuItem>
      {showWorkbench && (
        <DropdownMenuItem
          data-testid="project-workbench-activity-menu-item"
          onClick={() => handleTabChange("activity")}
        >
          <Activity className="h-3.5 w-3.5" />
          {t(($) => $.detail.tab_activity)}
        </DropdownMenuItem>
      )}
      {!guest && (
        <>
          <ProjectWorkflowMenuItem project={project} onOpen={() => setWorkflowSheetOpen(true)} />
          <DropdownMenuSeparator />
          {archived ? (
            <DropdownMenuItem onClick={() => restore(project)}>
              <ArchiveRestore className="h-3.5 w-3.5" />
              {t(($) => $.detail.restore_action)}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem onClick={() => requestArchive([project])}>
              <Archive className="h-3.5 w-3.5" />
              {t(($) => $.detail.archive_action)}
            </DropdownMenuItem>
          )}
        </>
      )}
      {canDelete && (
        <DropdownMenuItem
          variant="destructive"
          disabled={deleting}
          aria-busy={deleting}
          onClick={() => setDeleteDialogOpen(true)}
        >
          {deleting ? <Spinner className="size-3.5" aria-hidden="true" /> : <Trash2 className="h-3.5 w-3.5" />}
          {t(($) => $.detail.delete_action)}
        </DropdownMenuItem>
      )}
    </>
  );

  const sidebarToggle = (
    <div className="flex items-center gap-1.5">
      {showActivityOverride && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          data-testid="project-activity-back-to-chat"
          aria-label={tChat(($) => $.page.title)}
          onClick={handleReturnToWorkbench}
          className="h-7 gap-1.5 px-2 text-caption sm:px-2.5"
        >
          <MessageSquare className="size-3.5 text-muted-foreground" />
          <span>{tChat(($) => $.page.title)}</span>
        </Button>
      )}
      {workbenchEnabled && guest && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-disabled
                data-testid="project-guest-chat-note"
                aria-label={t(($) => $.workbench.guest_chat_note)}
                className="text-faint-foreground"
              >
                <MessageSquare className="size-3.5" />
              </Button>
            }
          />
          <TooltipContent side="bottom">{t(($) => $.workbench.guest_chat_note)}</TooltipContent>
        </Tooltip>
      )}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className={sidebarOpen ? "text-foreground" : "text-muted-foreground"}
              aria-label={t(($) => $.detail.sidebar_tooltip)}
              aria-expanded={sidebarOpen}
              data-sidebar-open={sidebarOpen ? "true" : "false"}
              onClick={handleToggleSidebar}
            >
              <SidebarToggleIcon side="right" open={sidebarOpen} />
            </Button>
          }
        />
        <TooltipContent side="bottom">{t(($) => $.detail.sidebar_tooltip)}</TooltipContent>
      </Tooltip>
    </div>
  );

  const projectTabs = (
    <ProjectTabs tab={tab} onTabChange={handleTabChange} issueCount={project.issue_count} />
  );

  const detailContent = (
    <div ref={rightSidebarShortcutTargetRef} className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      {tab !== "issues" ? (
        <>
          <ProjectOverviewHeader
            project={project}
            tabs={projectTabs}
            menu={projectMenu}
            badge={archived ? <ArchivedProjectTag /> : undefined}
            trailing={sidebarToggle}
          />
          {archived && (
            <div className={cn("shrink-0 pt-2", PAGE_GUTTER)}>
              <ArchivedProjectNotice project={project} readOnly={guest} />
            </div>
          )}
          {tab === "overview" ? (
            <ProjectOverviewBody
              project={project}
              onUpdate={handleUpdateField}
              titleDraft={titleDraft}
              onTitleDraftChange={setTitleDraft}
              readOnly={guest}
            />
          ) : (
            <ProjectActivityPage projectId={project.id} />
          )}
        </>
      ) : (
        <IssueSurface
          overrideStore={linkedStore}
          scope={issueScope}
          modes={["board", "list", "table", "swimlane", "gantt"]}
          allowCreate={!archived}
          renderHeader={({ controller }) => (
            <>
              <IssueViewHeader
                controller={controller}
                base={{ kind: "project", project }}
                baseBadge={archived ? <ArchivedProjectTag /> : undefined}
                hideCreate={archived}
                afterTitle={projectTabs}
                baseMenu={projectMenu}
                trailing={sidebarToggle}
              />
              {archived && (
                <div className={cn("shrink-0 pt-2", PAGE_GUTTER)}>
                  <ArchivedProjectNotice project={project} readOnly={guest} />
                </div>
              )}
            </>
          )}
        />
      )}
    </div>
  );

  const mobileSidebar = (
    <Sheet open={mobileSidebarOpen} onOpenChange={setMobileSidebarOpen}>
      <SheetContent side="right" showCloseButton={false} className="w-[320px] overflow-y-auto p-4">
        {sidebarContent}
      </SheetContent>
    </Sheet>
  );

  // Match IssueDetail: a narrow viewport gets a plain flex container and a
  // Sheet sidebar. Keeping ResizablePanelGroup mounted (even with the handle
  // hidden) still intercepts touch scrolling on mobile.
  // Until the breakpoint is known, skip the desktop group so it cannot flash
  // or rewrite the saved split at a narrow width. The first render must also
  // match SSR, so we do not read window here.
  const projectPage = showWorkbench ? (
    <Suspense fallback={<ProjectDetailSkeleton sidebar={false} />}>
      <ProjectWorkbench
        key={project.id}
        linkedStore={linkedStore}
        openConversation={!!target || tabParam === "chat"}
        isMobile={isMobile}
        initialRightTab={tabParam === "overview" ? "overview" : linkedIssues || tabParam === "issues" ? "issues" : undefined}
        initialCompactRightOpen={!target && tabParam === "overview"}
        project={project}
        onUpdate={(change) => {
          if (change.title !== undefined || change.icon !== undefined) saveIdentity(change);
          else handleUpdateField(change);
        }}
        onStatusChange={handleStatusChange}
        onOpenWorkflow={openWorkflowSheet}
        menu={projectMenu}
      />
    </Suspense>
  ) : !breakpointReady ? (
    <div data-mc="object-page" data-type="project" data-testid="project-layout-pending" className="flex min-h-0 min-w-0 flex-1">
      {detailContent}
    </div>
  ) : isMobile ? (
    <div data-mc="object-page" data-type="project" data-testid="project-mobile-page" className="flex min-h-0 min-w-0 flex-1">
      {detailContent}
      {mobileSidebar}
    </div>
  ) : (
    <ResizablePanelGroup
      data-mc="object-page"
      data-type="project"
      orientation="horizontal"
      className="flex-1 min-h-0"
      defaultLayout={defaultLayout}
      onLayoutChanged={onLayoutChanged}
    >
      <ResizablePanel id="content" minSize="50%">
        {detailContent}
      </ResizablePanel>
      <ResizableHandle />
      <ResizablePanel
        id="sidebar"
        {...rightSidebarPanelMotionProps}
        defaultSize={sidebarDefaultOpen ? 320 : 0}
        minSize={260}
        maxSize={420}
        collapsible
        groupResizeBehavior="preserve-pixel-size"
        panelRef={sidebarRef}
        onResize={handleDesktopSidebarResize}
      >
        <AnimatedRightSidebar open={desktopSidebarOpen} contentRef={sidebarContentRef}>
          {sidebarContent}
        </AnimatedRightSidebar>
      </ResizablePanel>
    </ResizablePanelGroup>
  );

  return (
    <>
    {projectPage}

      <ProjectWorkflowSheet project={project} open={workflowSheetOpen} onOpenChange={setWorkflowSheetOpen} />
      {archiveDialog}

      {/* Delete confirmation */}
      {canDelete && (
        <AlertDialog
          open={deleteDialogOpen}
          onOpenChange={(open) => {
            if (!deleting) setDeleteDialogOpen(open);
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{t(($) => $.delete_dialog.title)}</AlertDialogTitle>
              <AlertDialogDescription>
                {t(($) => $.delete_dialog.description)}
              </AlertDialogDescription>
            </AlertDialogHeader>
            {!archived && (
              <div className="flex items-start gap-2 rounded-lg border bg-muted/40 px-3 py-2 text-caption text-muted-foreground">
                <Archive className="mt-0.5 size-3.5 shrink-0" />
                <span>{t(($) => $.delete_dialog.archive_hint)}</span>
              </div>
            )}
            <AlertDialogFooter>
              {!archived && (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="sm:mr-auto"
                  disabled={deleting}
                  onClick={() => {
                    setDeleteDialogOpen(false);
                    requestArchive([project], { immediate: true });
                  }}
                >
                  <Archive className="size-3.5" />
                  {t(($) => $.delete_dialog.archive_instead)}
                </Button>
              )}
              <AlertDialogCancel disabled={deleting}>
                {t(($) => $.delete_dialog.cancel)}
              </AlertDialogCancel>
              <AlertDialogAction
                disabled={deleting}
                aria-busy={deleting}
                onClick={handleDelete}
                className="bg-destructive text-white hover:bg-destructive/90"
              >
                {deleting && <Spinner className="size-3.5" aria-hidden="true" />}
                {t(($) => $.delete_dialog.confirm)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </>
  );
}
