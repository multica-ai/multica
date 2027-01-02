"use client";

import { useMemo, type ReactNode } from "react";
import { navRailStyle, useNavPreviewStyle, useV1LayoutOverride, type NavRailStyle } from "@multica/core/navigation";
import { useCurrentWorkspace } from "@multica/core/paths";
import { ProjectActivityProvider } from "../projects/components/project-chat-activity";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { WorkspaceTrialNotices } from "../billing/trial-notices";
import { AppearanceSync } from "../common/appearance-sync";
import { ModalRegistry } from "../modals/registry";
import { SourceBackfillModal } from "../onboarding";
import { WindowTitleBarProvider, useWindowTitleBar } from "../platform/window-title-bar";
import { AppRail } from "./app-rail";
import { AppBottomBar } from "./bottom-bar";
import { AppShellProvider, useAppShell } from "./app-shell-context";
import { CompactNavSheet } from "./compact-nav-sheet";
import { DashboardGuard } from "./dashboard-guard";
import { NavPreviewSwitcher } from "./nav-preview-switcher";
import { NavigationProgress } from "./navigation-progress";
import { KeptRowsRelease } from "./panels/work-panel";
import { PreviewRail } from "./preview-rail";
import { FUSED_CARD_CLASS } from "./rail-styles";
import { ShellRouteDataPrefetch } from "./route-data-prefetch";
import { SpacePanel } from "./space-panel";
import { V1DocsTreeColumn, useV1DocsTreeVisible } from "./v1-docs-tree-column";
import { V1CompactNavSheet, V1Sidebar } from "./v1-sidebar";
import { WorkspacePresencePrefetch } from "./workspace-presence-prefetch";
import { AppShellSkeleton } from "./workspace-loader";
import { GlobalShortcuts } from "./global-shortcuts";
import { PreferenceSaveFailureToast } from "./preference-save-failure-toast";

interface DashboardLayoutProps {
  children: ReactNode;
  /** Rendered inside the content column (e.g. ChatWindow, ChatFab — absolute-positioned overlays) */
  extra?: ReactNode;
  /** Loading indicator */
  loadingIndicator?: ReactNode;
  /** Offer the navigation styles under comparison (MUL-12800). Set by opted-in builds only. */
  navPreview?: string;
}

/**
 * The content card: the space panel and the page share one surface on the
 * app shell, split by a single hairline. From `md` up on fine-pointer
 * windows the bottom bar sits under it, in place of a bottom margin; on
 * coarse-pointer touch screens (`>= md`) the bottom bar is hidden so the card
 * restores `mb-2` to match its top and right framing. Below `md` the card is
 * the whole window. Desktop builds the same card in its own layout, under the
 * tab bar.
 */
export function AppShellCard({
  children,
  v1 = false,
  bottomInset = false,
}: {
  children: ReactNode;
  v1?: boolean;
  /** Keep the bottom margin where no bottom bar sits under the card. */
  bottomInset?: boolean;
}) {
  const docsTreeVisible = useV1DocsTreeVisible();
  const fusedCard = useAppShell()?.fusedCard ?? null;
  const outerTitleBar = useWindowTitleBar();
  const contentTitleBar = useMemo(
    () => (outerTitleBar ? { leadingInset: null } : null),
    [outerTitleBar],
  );
  // Keep a single WindowTitleBarProvider wrapper across v1 <-> classic switches
  // (including when the docked V1 Docs tree mounts/unmounts) so `{children}`
  // never remounts and drops unsaved in-page edits.
  const titleBarValue = v1 && docsTreeVisible ? contentTitleBar : outerTitleBar;

  return (
    <main
      data-mc="page"
      className={cn(
        "relative flex min-h-0 min-w-0 flex-1 flex-row overflow-hidden bg-page-canvas",
        v1
          ? "min-[901px]:mt-2 min-[901px]:mr-2 min-[901px]:mb-2 min-[901px]:rounded-page min-[901px]:shadow-page min-[901px]:ring-hairline min-[901px]:ring-page-border"
          : "md:mt-2 md:mr-2 md:pointer-coarse:mb-2",
        !v1 && (fusedCard ? "md:bg-transparent" : "md:rounded-page md:shadow-page md:ring-hairline md:ring-page-border"),
        bottomInset && "md:mb-2",
      )}
    >
      {v1 ? (
        <>
          <KeptRowsRelease />
          <V1DocsTreeColumn />
        </>
      ) : (
        <SpacePanel />
      )}
      <WindowTitleBarProvider value={titleBarValue}>
        <div className={cn("relative flex min-w-0 flex-1 flex-col overflow-hidden", fusedCard === "shell" && FUSED_CARD_CLASS)}>
          {children}
        </div>
      </WindowTitleBarProvider>
    </main>
  );
}

function DashboardShellBody({
  children,
  extra,
  v1Enabled,
  workspaceV1,
  navStyle,
  fused,
}: {
  children: ReactNode;
  extra?: ReactNode;
  v1Enabled: boolean;
  workspaceV1: boolean;
  navStyle: NavRailStyle | null;
  fused: boolean;
}) {
  const hasBottomBar = !v1Enabled && !navStyle && !fused;
  return (
    <AppShellProvider v1Enabled={v1Enabled} workspaceV1={workspaceV1} navStyle={navStyle} fused={fused}>
      <ShellRouteDataPrefetch>
        <GlobalShortcuts />
        <PreferenceSaveFailureToast />
        <WorkspacePresencePrefetch />
        {v1Enabled ? (
          <>
            <V1Sidebar />
            <V1CompactNavSheet />
          </>
        ) : (
          <>
            {navStyle ? (
              <PreviewRail navStyle={navStyle} className="hidden md:flex" />
            ) : (
              <AppRail className="hidden md:flex" />
            )}
            <CompactNavSheet />
          </>
        )}
        <div className="flex min-w-0 flex-1 flex-col">
          <AppShellCard v1={v1Enabled} bottomInset={!v1Enabled && !hasBottomBar}>
            <NavigationProgress />
            <WorkspaceTrialNotices />
            {children}
            <ModalRegistry />
            <SourceBackfillModal />
            {extra}
          </AppShellCard>
          {hasBottomBar && <AppBottomBar />}
        </div>
      </ShellRouteDataPrefetch>
    </AppShellProvider>
  );
}

/** Yields the switcher's strip. G and B also narrow the default panel width; a width the user set still wins. */
const NAV_PREVIEW_FRAME_CLASS = "h-auto min-h-0 flex-1";
const NAV_RAIL_FRAME_CLASS = "[--sidebar-panel-width:236px]";

function DashboardShellFrame({
  children,
  extra,
  navPreview,
}: {
  children: ReactNode;
  extra?: ReactNode;
  navPreview?: string;
}) {
  const { workspaceV1, v1LayoutEnabled } = useV1LayoutOverride(useCurrentWorkspace());
  const previewStyle = useNavPreviewStyle(navPreview);
  const navStyle = navRailStyle(previewStyle);
  // Every previewed style is built on the classic shell.
  const v1Enabled = v1LayoutEnabled && !previewStyle;
  const frame = (
    <SidebarProvider
      listColumnDefaultWidth={navStyle ? 300 : undefined}
      data-app-shell=""
      data-app-shell-v1={v1Enabled ? "" : undefined}
      compactBreakpoint={v1Enabled ? 901 : undefined}
      className={cn(
        "h-svh bg-page-canvas pt-[var(--pwa-top-inset,env(safe-area-inset-top))] pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)] [--sidebar-wrapper-fill:var(--page-canvas)]",
        v1Enabled
          ? "min-[901px]:bg-app-shell min-[901px]:[--sidebar-wrapper-fill:var(--app-shell)]"
          : "md:bg-app-shell md:[--sidebar-wrapper-fill:var(--app-shell)]",
        previewStyle && NAV_PREVIEW_FRAME_CLASS,
        navStyle && NAV_RAIL_FRAME_CLASS,
      )}
    >
      <ProjectActivityProvider>
        <DashboardShellBody
          extra={extra}
          v1Enabled={v1Enabled}
          workspaceV1={workspaceV1}
          navStyle={navStyle}
          fused={previewStyle === "fused"}
        >
          {children}
        </DashboardShellBody>
      </ProjectActivityProvider>
    </SidebarProvider>
  );
  return previewStyle ? (
    <div className="flex h-svh flex-col">
      {frame}
      <NavPreviewSwitcher style={previewStyle} />
    </div>
  ) : (
    frame
  );
}

export function DashboardLayout({
  children,
  extra,
  loadingIndicator,
  navPreview,
}: DashboardLayoutProps) {
  return (
    <>
      <AppearanceSync />
      <DashboardGuard
        loadingFallback={
          loadingIndicator ? (
            <div className="flex h-svh items-center justify-center">
              {loadingIndicator}
            </div>
          ) : (
            <AppShellSkeleton />
          )
        }
      >
        <DashboardShellFrame extra={extra} navPreview={navPreview}>{children}</DashboardShellFrame>
      </DashboardGuard>
    </>
  );
}
