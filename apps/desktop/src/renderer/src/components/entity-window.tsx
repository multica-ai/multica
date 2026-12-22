import { lazy, Suspense, useMemo } from "react";
import {
  createMemoryRouter,
  RouterProvider,
  useParams,
  useRouteError,
} from "react-router-dom";
import { AlertTriangle, RotateCw, X } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { deriveDocsEnabled } from "@multica/core/docs";
import { setCurrentWorkspace } from "@multica/core/platform";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useWorkspaceList } from "@multica/core/workspace";
import { Button } from "@multica/ui/components/ui/button";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { ModalRegistry } from "@multica/views/modals/registry";
import { WorkspacePresencePrefetch } from "@multica/views/layout";
import { VoiceWorkspaceWords } from "@multica/views/voice";
import { DragStrip, WindowTitleBarProvider } from "@multica/views/platform";
import { useT } from "@multica/views/i18n";
import type {
  EntityWindowContext,
  EntityWindowKind,
} from "../../../shared/entity-window";
import { DesktopAuthRecoveryPage } from "../pages/auth-recovery";
// Static, as in routes.tsx: a lazy page would suspend on every window open and
// hold the issue back for React's 300ms Suspense reveal throttle.
import { IssueDetailPage } from "../pages/issue-detail-page";
import { EntityWindowNavigationProvider } from "../platform/entity-window-navigation";
import { DocumentTitleSync } from "./document-title-sync";
import { useWindowChrome } from "@/hooks/use-window-chrome";

const DocPage = lazy(() =>
  import("@multica/views/docs").then((m) => ({ default: m.DocPage })),
);
const DocHistoryPage = lazy(() =>
  import("@multica/views/docs").then((m) => ({ default: m.DocHistoryPage })),
);

export function EntityWindow({ context }: { context: EntityWindowContext }) {
  const router = useMemo(() => {
    const routes =
      context.kind === "doc"
        ? [
            {
              path: ":workspaceSlug/docs/:id",
              element: <EntityWindowRoute kind="doc" />,
              errorElement: <EntityWindowRouteError kind="doc" />,
            },
            {
              path: ":workspaceSlug/docs/:id/history",
              element: <EntityWindowRoute kind="doc" subroute="history" />,
              errorElement: <EntityWindowRouteError kind="doc" />,
            },
          ]
        : [
            {
              path: ":workspaceSlug/issues/:id",
              element: <EntityWindowRoute kind="issue" />,
              errorElement: <EntityWindowRouteError kind="issue" />,
            },
          ];

    return createMemoryRouter(routes, { initialEntries: [context.path] });
  }, [context.kind, context.path]);

  return <RouterProvider router={router} />;
}

function EntityWindowLoading({ kind }: { kind: EntityWindowKind }) {
  return (
    <EntityWindowFrame kind={kind}>
      <div className="flex min-h-0 flex-1 items-center justify-center">
        <MulticaIcon mode="think" size={40} />
      </div>
    </EntityWindowFrame>
  );
}

function DocWindowBody({
  workspaceId,
  docsEnabled,
  docId,
  subroute,
}: {
  workspaceId: string;
  docsEnabled: boolean;
  docId: string;
  subroute?: "history";
}) {
  const { role, isLoading } = useCurrentMember(workspaceId);

  if (!docsEnabled) {
    return <EntityWindowUnavailable kind="doc" />;
  }

  // Guests cannot open workspace docs (MUL-9420); fail closed while membership
  // is loading so a guest opening a doc window never fires 403 /api/docs calls.
  if (isLoading && role === null) {
    return <EntityWindowLoading kind="doc" />;
  }
  if (role === null || role === "guest") {
    return <EntityWindowUnavailable kind="doc" />;
  }

  return (
    <EntityWindowFrame kind="doc" pageOwnsTitleBar>
      <Suspense
        fallback={
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <MulticaIcon mode="think" size={40} />
          </div>
        }
      >
        {subroute === "history" ? (
          <DocHistoryPage docId={docId} />
        ) : (
          <DocPage
            docId={docId}
            onDelete={() => window.desktopAPI.closeWindow()}
          />
        )}
      </Suspense>
    </EntityWindowFrame>
  );
}

function EntityWindowRoute({
  kind,
  subroute,
}: {
  kind: EntityWindowKind;
  subroute?: "history";
}) {
  const { workspaceSlug, id } = useParams<{
    workspaceSlug: string;
    id: string;
  }>();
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
    return <EntityWindowLoading kind={kind} />;
  }

  if (!workspace || !workspaceSlug) {
    return <EntityWindowUnavailable kind={kind} />;
  }

  return (
    <WorkspaceSlugProvider slug={workspaceSlug}>
      <EntityWindowNavigationProvider kind={kind}>
        <DocumentTitleSync />
        <WorkspacePresencePrefetch />
        <VoiceWorkspaceWords />
        {kind === "doc" ? (
          <DocWindowBody
            workspaceId={workspace.id}
            docsEnabled={deriveDocsEnabled(workspace)}
            docId={id ?? ""}
            subroute={subroute}
          />
        ) : (
          <EntityWindowFrame kind="issue" pageOwnsTitleBar>
            <IssueDetailPage onDelete={() => window.desktopAPI.closeWindow()} />
          </EntityWindowFrame>
        )}
        <ModalRegistry />
      </EntityWindowNavigationProvider>
    </WorkspaceSlugProvider>
  );
}

// On macOS (windowed), the page's 48px BreadcrumbHeader doubles as the
// window's title bar so traffic lights sit cleanly inside the header. On
// Windows (windowed), `titleBarOverlay` places native caption buttons at the
// window's top-right corner — directly over the page header's right-side
// actions if there were no dedicated top band — so keep a full-width 48px
// `<DragStrip />` matching `titleBarOverlay.height` and let `PageHeader` stay
// a normal header. In native fullscreen or on Linux (native OS frame), render
// neither an inset nor an extra drag strip.
function EntityWindowFrame({
  kind,
  children,
  pageOwnsTitleBar = false,
}: {
  kind: EntityWindowKind;
  children: React.ReactNode;
  pageOwnsTitleBar?: boolean;
}) {
  const {
    hasTrafficLights,
    hasTitleBarOverlay,
    issueTitleBarLeadingInset,
  } = useWindowChrome();
  const titleBarValue = useMemo(
    () =>
      pageOwnsTitleBar && issueTitleBarLeadingInset !== null
        ? { leadingInset: issueTitleBarLeadingInset }
        : null,
    [pageOwnsTitleBar, issueTitleBarLeadingInset],
  );
  const showDragStrip =
    hasTitleBarOverlay || (!pageOwnsTitleBar && hasTrafficLights);

  return (
    <div
      data-dedicated-entity-window={kind}
      data-dedicated-issue-window={kind === "issue" ? "true" : undefined}
      data-titlebar-overlay={hasTitleBarOverlay ? "true" : undefined}
      className="flex h-screen min-h-0 flex-col bg-page-canvas text-foreground"
    >
      {showDragStrip && <DragStrip />}
      <WindowTitleBarProvider value={titleBarValue}>
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {children}
        </div>
      </WindowTitleBarProvider>
    </div>
  );
}

function EntityWindowUnavailable({ kind }: { kind: EntityWindowKind }) {
  const { t } = useT("settings");
  const title =
    kind === "doc"
      ? t(($) => $.desktop.errors.doc_unavailable_title)
      : t(($) => $.desktop.errors.issue_unavailable_title);
  const description =
    kind === "doc"
      ? t(($) => $.desktop.errors.doc_unavailable_description)
      : t(($) => $.desktop.errors.issue_unavailable_description);
  return (
    <EntityWindowFrame kind={kind}>
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 p-8 text-center">
        <div className="rounded-full bg-muted p-3 text-muted-foreground">
          <AlertTriangle className="size-6" aria-hidden="true" />
        </div>
        <div className="space-y-1">
          <h1 className="text-title font-semibold">{title}</h1>
          <p className="text-body text-muted-foreground">{description}</p>
        </div>
        <Button variant="outline" onClick={() => window.desktopAPI.closeWindow()}>
          {t(($) => $.desktop.errors.close_window)}
        </Button>
      </div>
    </EntityWindowFrame>
  );
}

function EntityWindowRouteError({ kind }: { kind: EntityWindowKind }) {
  const { t } = useT("settings");
  const error = useRouteError();
  const message =
    error instanceof Error
      ? error.message
      : t(($) => $.desktop.errors.unknown_route_error);

  return (
    <EntityWindowFrame kind={kind}>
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
    </EntityWindowFrame>
  );
}
