"use client";

import { useMemo, type ReactNode } from "react";
import { MULTICA_V1_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { WorkspaceTrialNotices } from "../billing/trial-notices";
import { AppearanceSync } from "../common/appearance-sync";
import { ModalRegistry } from "../modals/registry";
import { SourceBackfillModal } from "../onboarding";
import { WindowTitleBarProvider, useWindowTitleBar } from "../platform/window-title-bar";
import { AppRail } from "./app-rail";
import { AppBottomBar } from "./bottom-bar";
import { AppShellProvider } from "./app-shell-context";
import { CompactNavSheet } from "./compact-nav-sheet";
import { DashboardGuard } from "./dashboard-guard";
import { NavigationProgress } from "./navigation-progress";
import { KeptRowsRelease } from "./panels/work-panel";
import { ShellRouteDataPrefetch } from "./route-data-prefetch";
import { SpacePanel } from "./space-panel";
import { V1DocsTreeColumn, useV1DocsTreeVisible } from "./v1-docs-tree-column";
import { V1CompactNavSheet, V1Sidebar } from "./v1-sidebar";
import { WorkspacePresencePrefetch } from "./workspace-presence-prefetch";
import { AppShellSkeleton } from "./workspace-loader";
import { GlobalShortcuts } from "./global-shortcuts";

interface DashboardLayoutProps {
  children: ReactNode;
  /** Rendered inside the content column (e.g. ChatWindow, ChatFab — absolute-positioned overlays) */
  extra?: ReactNode;
  /** Loading indicator */
  loadingIndicator?: ReactNode;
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
}: {
  children: ReactNode;
  v1?: boolean;
}) {
  const { open, isCompact } = useSidebar();
  const docsTreeVisible = useV1DocsTreeVisible();
  const outerTitleBar = useWindowTitleBar();
  const contentTitleBar = useMemo(
    () => (outerTitleBar ? { leadingInset: null } : null),
    [outerTitleBar],
  );
  const content = (
    <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">{children}</div>
  );

  return (
    <main
      data-mc="page"
      className={cn(
        "relative flex min-h-0 min-w-0 flex-1 flex-row overflow-hidden bg-page-canvas",
        v1
          ? cn(
              "min-[901px]:mt-2 min-[901px]:mr-2 min-[901px]:mb-2 min-[901px]:rounded-page min-[901px]:shadow-page min-[901px]:ring-hairline min-[901px]:ring-page-border transition-[margin-left] duration-(--v1-sidebar-duration) ease-(--v1-sidebar-easing) motion-reduce:transition-none",
              !open && !isCompact && "min-[901px]:ml-2",
            )
          : "md:mt-2 md:mr-2 md:rounded-page md:shadow-page md:ring-hairline md:ring-page-border md:pointer-coarse:mb-2",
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
      {v1 && docsTreeVisible ? (
        <WindowTitleBarProvider value={contentTitleBar}>{content}</WindowTitleBarProvider>
      ) : (
        content
      )}
    </main>
  );
}

function DashboardShellBody({
  children,
  extra,
  v1Enabled,
}: {
  children: ReactNode;
  extra?: ReactNode;
  v1Enabled: boolean;
}) {
  return (
    <AppShellProvider v1Enabled={v1Enabled}>
      <ShellRouteDataPrefetch>
        <GlobalShortcuts />
        <WorkspacePresencePrefetch />
        {v1Enabled ? (
          <>
            <V1Sidebar />
            <V1CompactNavSheet />
          </>
        ) : (
          <>
            <AppRail className="hidden md:flex" />
            <CompactNavSheet />
          </>
        )}
        <div className="flex min-w-0 flex-1 flex-col">
          <AppShellCard v1={v1Enabled}>
            <NavigationProgress />
            <WorkspaceTrialNotices />
            {children}
            <ModalRegistry />
            <SourceBackfillModal />
            {extra}
          </AppShellCard>
          {!v1Enabled && <AppBottomBar />}
        </div>
      </ShellRouteDataPrefetch>
    </AppShellProvider>
  );
}

function DashboardShellFrame({
  children,
  extra,
}: {
  children: ReactNode;
  extra?: ReactNode;
}) {
  const v1Enabled = useCurrentWorkspace()?.feature_flags?.[MULTICA_V1_FLAG] === true;
  return (
    <SidebarProvider
      data-app-shell=""
      compactBreakpoint={v1Enabled ? 901 : undefined}
      className={cn(
        "h-svh bg-page-canvas pt-[env(safe-area-inset-top)] pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)] [--sidebar-wrapper-fill:var(--page-canvas)]",
        v1Enabled
          ? "min-[901px]:bg-app-shell min-[901px]:[--sidebar-wrapper-fill:var(--app-shell)]"
          : "md:bg-app-shell md:[--sidebar-wrapper-fill:var(--app-shell)]",
      )}
    >
      <DashboardShellBody extra={extra} v1Enabled={v1Enabled}>
        {children}
      </DashboardShellBody>
    </SidebarProvider>
  );
}

export function DashboardLayout({
  children,
  extra,
  loadingIndicator,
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
        <DashboardShellFrame extra={extra}>{children}</DashboardShellFrame>
      </DashboardGuard>
    </>
  );
}
