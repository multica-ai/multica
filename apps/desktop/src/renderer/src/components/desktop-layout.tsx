import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { useChatStore } from "@multica/core/chat";
import { useSearchStore } from "@multica/core/command-bar";
import { useModalStore } from "@multica/core/modals";
import { useIsGuest } from "@multica/core/permissions";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { getShortcut, type ShortcutChord } from "@multica/core/shortcuts";
import { agentListOptions } from "@multica/core/workspace/queries";
import { UI_EASE_OUT } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import {
  useNavigationInputBindings,
  useTabHistory,
} from "@/hooks/use-tab-history";
import {
  SidebarProvider,
  useSidebar,
} from "@multica/ui/components/ui/sidebar";
import { ModalRegistry } from "@multica/views/modals/registry";
import {
  AppBottomBar,
  AppRail,
  AppShellCanvasSkeleton,
  AppShellProvider,
  CompactNavSheet,
  GlobalShortcuts,
  NavigationProgress,
  ShellRouteDataPrefetch,
  SpacePanel,
  openCreateIssueForPath,
  useAppShell,
} from "@multica/views/layout";
import { SearchCommand } from "@multica/views/search";
import { FloatingChat } from "@multica/views/chat/floating-chat";
import { StarPrompt } from "@multica/views/star-prompt";
import { WorkspaceTrialNotices } from "@multica/views/billing";
import { WhatsNewDeck } from "@multica/views/whats-new";
import { WorkspaceSlugProvider, paths, useCurrentWorkspace } from "@multica/core/paths";
import { workspaceListOptions } from "@multica/core/workspace";
import {
  useNavigation,
  type LinkClickIntent,
} from "@multica/views/navigation";
import { getCurrentSlug, subscribeToCurrentSlug, systemNotificationPath } from "@multica/core/platform";
import { useDesktopUnreadBadge } from "@multica/views/platform";
import { useT } from "@multica/views/i18n";
import {
  DesktopNavigationProvider,
  routeContentLinkPath,
} from "@/platform/navigation";
import { useRenderedRouteStore } from "@/stores/rendered-route-store";
import { useTabStore } from "@/stores/tab-store";
import type { AppMenuCommand } from "../../../shared/app-menu";
import type { DaemonStatus } from "../../../shared/daemon-types";
import type { TrayActiveTaskSummary } from "../../../shared/daemon-tray";
import { DaemonPanel } from "./daemon-panel";
import { selectLocalDaemonTrayTasks } from "./tray-active-tasks";
import { TabBar } from "./tab-bar";
import { TabContent } from "./tab-content";
import { WindowOverlay } from "./window-overlay";
import { UpdateNotification } from "./update-notification";
import { WindowToolbar } from "./window-toolbar";
import { useWindowChrome } from "@/hooks/use-window-chrome";

const TOP_BAR_HEIGHT_CLASS = "h-10";
const RAIL_WIDTH = 56;

function RailTopSpacer() {
  return <div className={cn("shrink-0", TOP_BAR_HEIGHT_CLASS)} />;
}

function useNativeNavigationGestures() {
  const { goBack, goForward } = useTabHistory();

  useEffect(() => {
    return window.desktopAPI.onNavigationGesture((gesture) => {
      if (gesture === "back") {
        goBack();
      } else {
        goForward();
      }
    });
  }, [goBack, goForward]);
}


// The main area's top bar doubles as a window drag region. The window
// toolbar (traffic lights, history, panel toggle) floats over the rail and
// the start of this bar, so the tabs start past whatever the rail leaves of
// its width.
function MainTopBar({ railMounted }: { railMounted: boolean }) {
  const { isCompact } = useSidebar();
  const { toolbarWidth, hasTitleBarOverlay } = useWindowChrome();
  const toolbarClearance =
    railMounted && !isCompact
      ? Math.max(0, toolbarWidth - RAIL_WIDTH)
      : toolbarWidth;

  return (
    <header
      data-slot="main-top-bar"
      data-mc="tab-bar"
      data-titlebar-overlay={hasTitleBarOverlay ? "true" : undefined}
      className={cn(
        "relative shrink-0 flex items-center gap-2 transition-[padding-left] duration-150 ease-ui-out motion-reduce:transition-none",
        TOP_BAR_HEIGHT_CLASS,
      )}
      style={{ paddingLeft: toolbarClearance }}
    >
      <div
        aria-hidden
        className="absolute inset-y-0 right-0"
        style={
          {
            left: toolbarClearance,
            WebkitAppRegion: "drag",
          } as React.CSSProperties
        }
      />
      <div
        data-slot="main-top-bar-content"
        className="relative z-10 flex h-full min-w-0 max-w-full items-center"
      >
        <TabBar />
      </div>
    </header>
  );
}

const CURTAIN_ENTER_DURATION = 0.16;
const CURTAIN_EXIT_DURATION = 0.14;

function WorkspaceLoadingCurtain({
  label,
  reduceMotion,
}: {
  label: string;
  reduceMotion: boolean;
}) {
  const isPresent = useIsPresent();
  return (
    <motion.div
      aria-label={label}
      aria-live="polite"
      role="status"
      initial={reduceMotion ? false : { opacity: 0 }}
      animate={{
        opacity: 1,
        transition: { duration: reduceMotion ? 0 : CURTAIN_ENTER_DURATION, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        transition: { duration: reduceMotion ? 0 : CURTAIN_EXIT_DURATION, ease: UI_EASE_OUT },
      }}
      className={cn(
        "absolute inset-0 z-20 flex bg-page-canvas",
        !isPresent && "pointer-events-none",
      )}
    >
      <AppShellCanvasSkeleton />
      <span className="sr-only">{label}</span>
    </motion.div>
  );
}

// The content card: the space panel and the tab content share one surface,
// split by a single hairline. It hugs the rail; without one (compact, or no
// workspace yet) it mirrors the fixed mr-2 so it sits centred in the frame.
function MainCanvas({
  children,
  railMounted,
  showWorkspaceLoading,
}: {
  children: React.ReactNode;
  railMounted: boolean;
  showWorkspaceLoading: boolean;
}) {
  const { isCompact } = useSidebar();
  const { t } = useT("layout");
  const reduceMotion = useReducedMotion();
  const loadingLabel = t(($) => $.workspace_loader.loading_workspace);

  return (
    <div
      data-slot="main-canvas"
      data-mc="page"
      className={cn(
        "relative mr-2 flex min-h-0 flex-1 flex-row overflow-hidden rounded-page bg-page-canvas shadow-page ring-1 ring-page-border",
        railMounted && !isCompact ? "ml-0" : "ml-2",
        // In a workspace the bottom bar takes the place of the bottom margin
        // from `md` up.
        railMounted ? "mb-2 md:mb-0" : "mb-2",
      )}
    >
      {railMounted && <SpacePanel />}
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {children}
      </div>
      {reduceMotion ? (
        showWorkspaceLoading && (
          <WorkspaceLoadingCurtain label={loadingLabel} reduceMotion />
        )
      ) : (
        <AnimatePresence initial={false}>
          {showWorkspaceLoading && (
            <WorkspaceLoadingCurtain
              key="workspace-loading-curtain"
              label={loadingLabel}
              reduceMotion={false}
            />
          )}
        </AnimatePresence>
      )}
    </div>
  );
}

function useInternalLinkHandler() {
  useEffect(() => {
    const handler = (e: Event) => {
      const detail = (
        e as CustomEvent<{ path?: string; disposition?: LinkClickIntent }>
      ).detail;
      if (!detail?.path) return;
      routeContentLinkPath(detail.path, detail.disposition);
    };
    window.addEventListener("multica:navigate", handler);
    return () => window.removeEventListener("multica:navigate", handler);
  }, []);
}

/**
 * Mirrors Inbox and Chat unread badges and routes native notification clicks. Chat alerts
 * open Chat directly; inbox alerts retain their row selector. The shared path
 * resolver uses the source workspace, and the navigation adapter performs a
 * workspace switch when needed. Each destination owns its mark-read behavior.
 */
function DesktopInboxBridge() {
  const workspace = useCurrentWorkspace();
  useDesktopUnreadBadge(workspace?.id ?? null);
  const { push } = useNavigation();
  // The adapter identity changes with the active tab's location; the ref
  // keeps the main-process subscription stable across navigations.
  const pushRef = useRef(push);
  useEffect(() => {
    pushRef.current = push;
  }, [push]);

  useEffect(() => {
    return window.desktopAPI.onInboxOpen((payload) => {
      const path = systemNotificationPath(payload);
      if (path) pushRef.current(path);
    });
  }, []);

  return null;
}

function dispatchSyntheticShortcut(target: EventTarget, chord: ShortcutChord | null): void {
  if (!chord) return;
  const isMac = window.desktopAPI.appInfo.os === "macos";
  target.dispatchEvent(
    new KeyboardEvent("keydown", {
      key: chord.key,
      metaKey: isMac ? chord.modifiers.primary || chord.modifiers.meta : chord.modifiers.meta,
      ctrlKey: !isMac ? chord.modifiers.primary || chord.modifiers.control : chord.modifiers.control,
      altKey: chord.modifiers.alt,
      shiftKey: chord.modifiers.shift,
      bubbles: true,
      cancelable: true,
    }),
  );
}

function DesktopGuestRoleSync({
  workspaceId,
  guestRef,
}: {
  workspaceId: string;
  guestRef: React.MutableRefObject<boolean>;
}) {
  guestRef.current = useIsGuest(workspaceId);
  return null;
}

/** Routes native OS application menu commands into the active desktop shell. */
function DesktopAppMenuBridge({
  slug,
  onOpenDaemonLogs,
}: {
  slug: string;
  onOpenDaemonLogs: () => void;
}) {
  const { toggleSidebar } = useSidebar();
  const shell = useAppShell();
  const toggleNav = shell?.toggleNav ?? toggleSidebar;
  const navigation = useNavigation();
  const workspace = useCurrentWorkspace();
  const guestRef = useRef(false);
  if (!workspace?.id) guestRef.current = false;
  const workspacePaths = useMemo(() => paths.workspace(slug), [slug]);

  const depsRef = useRef({ navigation, toggleNav, workspacePaths, onOpenDaemonLogs });
  depsRef.current = { navigation, toggleNav, workspacePaths, onOpenDaemonLogs };

  useEffect(() => {
    return window.desktopAPI.onAppMenuCommand?.((command: AppMenuCommand) => {
      const isGuest = guestRef.current;
      const {
        navigation: nav,
        toggleNav: toggle,
        workspacePaths: p,
        onOpenDaemonLogs: openLogs,
      } = depsRef.current;
      const canUseFloatingChat = () => {
        if (isGuest || !useChatStore.getState().floatingChatEnabled) return false;
        const chatPath = p.chat();
        return (
          nav.pathname !== chatPath && !nav.pathname.startsWith(`${chatPath}/`)
        );
      };
      switch (command) {
        case "new-tab": {
          const activeSlug = useTabStore.getState().activeWorkspaceSlug;
          if (!activeSlug) return;
          const tabId = useTabStore
            .getState()
            .addTab(paths.workspace(activeSlug).issues(), "");
          if (tabId) useTabStore.getState().setActiveTab(tabId);
          return;
        }
        case "reopen-closed-tab":
          useTabStore.getState().reopenClosedTab();
          return;
        case "new-issue":
          if (!isGuest && !useModalStore.getState().modal) {
            openCreateIssueForPath(nav.pathname);
          }
          return;
        case "new-chat":
          if (canUseFloatingChat()) {
            useChatStore.getState().startNewChat();
          }
          return;
        case "open-command-palette":
          useSearchStore.getState().toggle();
          return;
        case "find-in-page":
          dispatchSyntheticShortcut(document, getShortcut("findInIssue"));
          return;
        case "toggle-sidebar":
          toggle();
          return;
        case "toggle-right-sidebar":
          dispatchSyntheticShortcut(document, getShortcut("toggleRightSidebar"));
          return;
        case "toggle-chat":
          if (canUseFloatingChat()) {
            useChatStore.getState().toggle();
          }
          return;
        case "go-back":
          nav.back();
          return;
        case "go-forward":
          nav.forward?.();
          return;
        case "go-inbox":
          nav.push(p.inbox());
          return;
        case "go-my-issues":
          nav.push(p.myIssues());
          return;
        case "go-issues":
          nav.push(p.issues());
          return;
        case "go-projects":
          nav.push(p.projects());
          return;
        case "go-agents":
          if (!isGuest) nav.push(p.agents());
          return;
        case "go-runtimes":
          if (!isGuest) nav.push(p.runtimes());
          return;
        case "open-daemon-panel":
          nav.push(`${p.settings()}?tab=daemon`);
          return;
        case "open-daemon-logs":
          openLogs();
          return;
        case "open-updates-settings":
          nav.push(`${p.settings()}?tab=updates`);
          return;
      }
    });
  }, []);

  return workspace?.id ? (
    <DesktopGuestRoleSync workspaceId={workspace.id} guestRef={guestRef} />
  ) : null;
}

/**
 * Feeds active local-daemon tasks from the workspace's already-cached agent
 * task snapshot to the main process so the Menu Bar / System Tray dropdown
 * lets users inspect running tasks and jump straight to the corresponding tab.
 */
function DesktopTrayTasksBridge({ slug }: { slug: string }) {
  const queryClient = useQueryClient();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const { data: workspaces = [] } = useQuery(workspaceListOptions());
  const workspacesRef = useRef(workspaces);
  workspacesRef.current = workspaces;
  const [localDaemonId, setLocalDaemonId] = useState<string | null>(null);

  useEffect(() => {
    let mounted = true;
    void window.daemonAPI?.getStatus?.().then((status) => {
      if (mounted) setLocalDaemonId(status.daemonId ?? null);
    });
    const unsubscribe = window.daemonAPI?.onStatusChange?.((status) => {
      setLocalDaemonId(status.daemonId ?? null);
    });
    return () => {
      mounted = false;
      unsubscribe?.();
    };
  }, []);

  useEffect(() => {
    return window.desktopAPI.onTrayCancelTask?.(({ requestId, taskId, workspaceSlug }) => {
      let targetWorkspaceId: string | undefined;
      if (workspaceSlug) {
        const matched = workspacesRef.current.find((w) => w.slug === workspaceSlug);
        if (!matched) {
          window.desktopAPI.reportTrayCancelTaskResult?.(requestId, false);
          return;
        }
        targetWorkspaceId = matched.id;
      }
      void api
        .cancelTaskById(
          taskId,
          targetWorkspaceId ? { workspace: { workspaceId: targetWorkspaceId } } : undefined,
        )
        .then(() => {
          const invalidateWsId = targetWorkspaceId || wsId;
          if (invalidateWsId) {
            void queryClient.invalidateQueries({
              queryKey: agentTaskSnapshotOptions(invalidateWsId).queryKey,
            });
          }
          window.desktopAPI.reportTrayCancelTaskResult?.(requestId, true);
        })
        .catch(() => {
          window.desktopAPI.reportTrayCancelTaskResult?.(requestId, false);
        });
    });
  }, [queryClient, wsId]);

  const { data: snapshot = [] } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    enabled: Boolean(wsId),
  });
  const { data: agents = [] } = useQuery({
    ...agentListOptions(wsId),
    enabled: Boolean(wsId),
  });
  const { data: runtimes = [] } = useQuery({
    ...runtimeListOptions(wsId),
    enabled: Boolean(wsId),
  });

  const activeTasks = useMemo<TrayActiveTaskSummary[]>(
    () =>
      wsId
        ? selectLocalDaemonTrayTasks({
            slug,
            localDaemonId,
            snapshot,
            agents,
            runtimes,
          })
        : [],
    [wsId, slug, localDaemonId, snapshot, agents, runtimes],
  );

  const lastSerializedRef = useRef<string>("");
  useEffect(() => {
    const serialized = JSON.stringify(activeTasks);
    if (serialized === lastSerializedRef.current) return;
    lastSerializedRef.current = serialized;
    window.desktopAPI.reportTrayActiveTasks?.(activeTasks);
  }, [activeTasks]);

  useEffect(() => {
    return () => {
      lastSerializedRef.current = "";
      window.desktopAPI.reportTrayActiveTasks?.([]);
    };
  }, []);

  return null;
}

function DesktopDaemonLogsDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [status, setStatus] = useState<DaemonStatus>({ state: "stopped" });

  useEffect(() => {
    if (!open) return;
    let mounted = true;
    void window.daemonAPI?.getStatus?.().then((s) => {
      if (mounted) setStatus(s);
    });
    const unsub = window.daemonAPI?.onStatusChange?.((s) => setStatus(s));
    return () => {
      mounted = false;
      unsub?.();
    };
  }, [open]);

  if (!open) return null;
  return (
    <DaemonPanel
      open={open}
      onOpenChange={onOpenChange}
      status={status}
      runtimeCount={status.agents?.length ?? 0}
    />
  );
}

export function DesktopShell() {
  useInternalLinkHandler();
  useNativeNavigationGestures();
  useNavigationInputBindings();
  const [daemonLogsOpen, setDaemonLogsOpen] = useState(false);

  // Reactive read of current workspace slug from the platform singleton.
  // On first mount, it is null until WorkspaceRouteLayout (inside the tab
  // router) sets it. Once set, the rail and other shell-level components
  // can resolve workspace-scoped paths via useWorkspacePaths().
  const currentSlug = useSyncExternalStore(
    subscribeToCurrentSlug,
    getCurrentSlug,
    () => null,
  );
  // Chrome gates on "the slug still resolves to a workspace", NOT on "the
  // singleton is non-null" (MUL-6231 / #7021). The singleton is mutable
  // process state that no single owner keeps in lockstep with the workspace
  // list, so after the active workspace is deleted it can still hold the dead
  // slug for a beat. Everything below mounts workspace-scoped components —
  // SearchCommand calls useWorkspaceId(), which THROWS when the workspace is
  // gone from the list. Nothing above this in the desktop tree is an error
  // boundary, so that throw used to unmount the whole renderer and leave a
  // blank, unresponsive window.
  //
  // Deriving from the list cache makes this the same gate web uses
  // (DashboardGuard's `!workspace` check in packages/views/layout), so both
  // shells drop workspace-scoped chrome on exactly the same signal instead of
  // diverging. TabContent stays outside the gate: it must always render so
  // the tab router can mount WorkspaceRouteLayout, which is what populates
  // the singleton in the first place.
  const { data: workspaces = [] } = useQuery(workspaceListOptions());
  const slug =
    currentSlug && workspaces.some((w) => w.slug === currentSlug)
      ? currentSlug
      : null;
  const renderedPathname = useRenderedRouteStore((s) => s.pathname);

  return (
    <DesktopNavigationProvider>
      {/* WorkspaceSlugProvider accepts null — components that need slug
          use useWorkspaceSlug() (nullable) or useRequiredWorkspaceSlug()
          (throws). TabContent MUST always render so the tab router can
          mount WorkspaceRouteLayout, which calls setCurrentWorkspace()
          to populate the slug. The rail gates on the resolved slug
          (see above) to avoid the useRequiredWorkspaceSlug and
          useWorkspaceId throws. Zero-workspace users see the
          window-level overlay (new-workspace flow) triggered by
          IndexRedirect, not a route. */}
      <WorkspaceSlugProvider slug={slug}>
        <DesktopInboxBridge />
        <div className="flex h-screen">
          {/* The wrapper alone paints the frame: a second fill under it would
              double the frame's glass over a theme's backdrop.
              bg-app-shell is the wrapper's non-inset fill, so it also owns the
              non-inset half of --sidebar-wrapper-fill. sidebar.tsx supplies the
              inset half of both. Anything that has to paint an opaque layer
              over this wrapper (the tab flares) reads the variable rather than
              re-deriving which of the two is in play. */}
          {/* hasExternalTrigger: WindowToolbar below parks a SidebarTrigger
              beside the traffic lights, where it is always reachable. Page
              headers inside the canvas must not add their own fallback one on
              top of it — desktop windows often sit in the band where that
              fallback renders, so every page showed a second identical icon
              50px under this one (MUL-6218). */}
          <SidebarProvider
            hasExternalTrigger
            className="flex-1 bg-app-shell [--sidebar-wrapper-fill:var(--app-shell)]"
          >
            <AppShellProvider renderedPathname={renderedPathname}>
              <ShellRouteDataPrefetch>
                {slug && <GlobalShortcuts />}
                {slug && (
                  <DesktopAppMenuBridge
                    slug={slug}
                    onOpenDaemonLogs={() => setDaemonLogsOpen(true)}
                  />
                )}
                {slug && <DesktopTrayTasksBridge slug={slug} />}
                {slug && <WindowToolbar />}
                {slug && (
                  <AppRail
                    topSlot={<RailTopSpacer />}
                    footerSlot={<UpdateNotification />}
                    // The card starts right under the top bar; the 7px
                    // centres the workspace tile on its header band.
                    className="hidden pt-[7px] md:flex"
                  />
                )}
                {slug && <CompactNavSheet />}
                {/* Right side: header + content card */}
                <div className="flex flex-1 min-w-0 flex-col">
                  <MainTopBar railMounted={Boolean(slug)} />
                  <MainCanvas railMounted={Boolean(slug)} showWorkspaceLoading={!slug}>
                    {/* Same indicator, same anchor as web: DashboardLayout puts
                        it at the top of the content column, and this is
                        desktop's equivalent relative/overflow-hidden box.
                        Desktop used to have no navigation feedback at all — a
                        click just froze until the destination committed
                        (MUL-6404). */}
                    <NavigationProgress />
                    {slug && <WorkspaceTrialNotices />}
                    <TabContent />
                    {slug && <FloatingChat />}
                    {slug && <StarPrompt />}
                    {slug && <WhatsNewDeck />}
                  </MainCanvas>
                  {slug && <AppBottomBar />}
                </div>
              </ShellRouteDataPrefetch>
            </AppShellProvider>
          </SidebarProvider>
        </div>
        {slug && <ModalRegistry />}
        {slug && <SearchCommand />}
        <DesktopDaemonLogsDialog
          open={daemonLogsOpen}
          onOpenChange={setDaemonLogsOpen}
        />
        <WindowOverlay />
      </WorkspaceSlugProvider>
    </DesktopNavigationProvider>
  );
}
