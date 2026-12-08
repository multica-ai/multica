import { useMemo } from "react";
import {
  createMemoryRouter,
  RouterProvider,
  useParams,
  useRouteError,
} from "react-router-dom";
import { AlertTriangle, RotateCw, X } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { setCurrentWorkspace } from "@multica/core/platform";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { useWorkspaceList } from "@multica/core/workspace";
import { Button } from "@multica/ui/components/ui/button";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { ModalRegistry } from "@multica/views/modals/registry";
import { WorkspacePresencePrefetch } from "@multica/views/layout";
import { VoiceWorkspaceWords } from "@multica/views/voice";
import { DragStrip, WindowTitleBarProvider } from "@multica/views/platform";
import { useT } from "@multica/views/i18n";
import type { IssueWindowContext } from "../../../shared/issue-window";
import { DesktopAuthRecoveryPage } from "../pages/auth-recovery";
import { IssueDetailPage } from "../pages/issue-detail-page";
import { IssueWindowNavigationProvider } from "../platform/issue-window-navigation";
import { DocumentTitleSync } from "./document-title-sync";
import { useWindowChrome } from "@/hooks/use-window-chrome";

export function IssueWindow({ context }: { context: IssueWindowContext }) {
  const router = useMemo(
    () =>
      createMemoryRouter(
        [
          {
            path: ":workspaceSlug/issues/:id",
            element: <IssueWindowRoute />,
            errorElement: <IssueWindowRouteError />,
          },
        ],
        { initialEntries: [context.path] },
      ),
    [context.path],
  );

  return <RouterProvider router={router} />;
}

function IssueWindowRoute() {
  const { workspaceSlug } = useParams<{ workspaceSlug: string }>();
  const user = useAuthStore((state) => state.user);
  const { workspaces, ready, unavailable, isFetching, refetch } =
    useWorkspaceList({
      enabled: !!user && !!workspaceSlug,
    });
  const workspace = workspaces.find((item) => item.slug === workspaceSlug);

  if (workspace && workspaceSlug) {
    setCurrentWorkspace(workspaceSlug, workspace.id);
  }

  if (unavailable) {
    return (
      <DesktopAuthRecoveryPage
        isRetrying={isFetching}
        onRetry={() => {
          void refetch();
        }}
      />
    );
  }

  if (!ready) {
    return (
      <IssueWindowFrame>
        <div className="flex min-h-0 flex-1 items-center justify-center">
          <MulticaIcon mode="think" size={40} />
        </div>
      </IssueWindowFrame>
    );
  }

  if (!workspace || !workspaceSlug) {
    return <IssueWindowUnavailable />;
  }

  return (
    <WorkspaceSlugProvider slug={workspaceSlug}>
      <IssueWindowNavigationProvider>
        <DocumentTitleSync />
        <WorkspacePresencePrefetch />
        <VoiceWorkspaceWords />
        <IssueWindowFrame pageOwnsTitleBar>
          <IssueDetailPage onDelete={() => window.desktopAPI.closeWindow()} />
        </IssueWindowFrame>
        <ModalRegistry />
      </IssueWindowNavigationProvider>
    </WorkspaceSlugProvider>
  );
}

// On macOS (windowed) and Windows (titleBarOverlay), the issue page's 48px
// header doubles as the window's title bar so stacking a separate drag strip
// above it would waste a row. In native fullscreen or on Linux (native OS
// window frame), the header renders as a normal page header with no forced
// traffic-light inset and no extra drag strip.
function IssueWindowFrame({
  children,
  pageOwnsTitleBar = false,
}: {
  children: React.ReactNode;
  pageOwnsTitleBar?: boolean;
}) {
  const {
    hasTitleBarOverlay,
    rendererOwnsTitleBar,
    issueTitleBarLeadingInset,
  } = useWindowChrome();
  const titleBarValue = useMemo(
    () =>
      pageOwnsTitleBar && issueTitleBarLeadingInset !== null
        ? { leadingInset: issueTitleBarLeadingInset }
        : null,
    [pageOwnsTitleBar, issueTitleBarLeadingInset],
  );

  return (
    <div
      data-dedicated-issue-window="true"
      data-titlebar-overlay={hasTitleBarOverlay ? "true" : undefined}
      className="flex h-screen min-h-0 flex-col bg-page-canvas text-foreground"
    >
      {!pageOwnsTitleBar && rendererOwnsTitleBar && <DragStrip />}
      <WindowTitleBarProvider value={titleBarValue}>
        <div className="flex min-h-0 flex-1 overflow-hidden">{children}</div>
      </WindowTitleBarProvider>
    </div>
  );
}

function IssueWindowUnavailable() {
  const { t } = useT("settings");
  return (
    <IssueWindowFrame>
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 p-8 text-center">
        <div className="rounded-full bg-muted p-3 text-muted-foreground">
          <AlertTriangle className="size-6" aria-hidden="true" />
        </div>
        <div className="space-y-1">
          <h1 className="text-title font-semibold">
            {t(($) => $.desktop.errors.issue_unavailable_title)}
          </h1>
          <p className="text-body text-muted-foreground">
            {t(($) => $.desktop.errors.issue_unavailable_description)}
          </p>
        </div>
        <Button variant="outline" onClick={() => window.desktopAPI.closeWindow()}>
          {t(($) => $.desktop.errors.close_window)}
        </Button>
      </div>
    </IssueWindowFrame>
  );
}

function IssueWindowRouteError() {
  const { t } = useT("settings");
  const error = useRouteError();
  const message =
    error instanceof Error
      ? error.message
      : t(($) => $.desktop.errors.unknown_route_error);

  return (
    <IssueWindowFrame>
      <div
        role="alert"
        className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 p-8 text-center"
      >
        <div className="rounded-full bg-destructive/10 p-3 text-destructive">
          <AlertTriangle className="size-6" aria-hidden="true" />
        </div>
        <div className="space-y-1">
          <h1 className="text-title font-semibold">
            {t(($) => $.desktop.errors.something_went_wrong)}
          </h1>
          <p className="max-w-lg truncate text-body text-muted-foreground">
            {message}
          </p>
        </div>
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => window.location.reload()}>
            <RotateCw className="size-4" aria-hidden="true" />
            {t(($) => $.desktop.errors.reload)}
          </Button>
          <Button variant="outline" onClick={() => window.desktopAPI.closeWindow()}>
            <X className="size-4" aria-hidden="true" />
            {t(($) => $.desktop.errors.close_window)}
          </Button>
        </div>
      </div>
    </IssueWindowFrame>
  );
}
