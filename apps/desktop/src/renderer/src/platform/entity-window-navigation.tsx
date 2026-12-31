import { useEffect, useMemo } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import {
  bucketDiagnosticPath,
  setDiagnosticRoute,
} from "@multica/core/diagnostics";
import {
  NavigationProvider,
  type LinkClickIntent,
  type NavigationAdapter,
} from "@multica/views/navigation";
import { useT } from "@multica/views/i18n";
import {
  parseDocWindowPath,
  parseEntityWindowPath,
  parseInAppWorkspacePath,
  parseIssueWindowPath,
  type EntityWindowKind,
} from "../../../shared/entity-window";

function openInBrowser(
  path: string,
  runtimeConfig: typeof window.desktopAPI.runtimeConfig,
) {
  if (!runtimeConfig.ok) return;
  void window.desktopAPI.openExternal(`${runtimeConfig.config.appUrl}${path}`);
}

/**
 * Hand an in-app route this dedicated window cannot host back to a tabbed
 * Desktop main window (e.g. clicking a doc breadcrumb folder or workspace
 * settings). Falls back to the external browser only when the main-window
 * bridge is unavailable or rejects the path.
 */
function handOffToMainOrBrowser(
  path: string,
  runtimeConfig: typeof window.desktopAPI.runtimeConfig,
) {
  const openInMain = window.desktopAPI.openInMainWindow;
  if (typeof openInMain === "function" && parseInAppWorkspacePath(path)) {
    void openInMain(path).then(
      (result) => {
        if (!result?.ok) openInBrowser(path, runtimeConfig);
      },
      () => openInBrowser(path, runtimeConfig),
    );
    return;
  }
  openInBrowser(path, runtimeConfig);
}

function parseHostedPath(kind: EntityWindowKind, path: string): string | null {
  return kind === "doc"
    ? (parseDocWindowPath(path)?.path ?? null)
    : (parseIssueWindowPath(path)?.path ?? null);
}

function openDetachedWindowOrMain(
  path: string,
  title: string | undefined,
  fallbackTitle: { issue: string; doc: string },
  runtimeConfig: typeof window.desktopAPI.runtimeConfig,
) {
  const target = parseEntityWindowPath(path);
  if (!target) {
    handOffToMainOrBrowser(path, runtimeConfig);
    return;
  }
  const resolvedTitle =
    title?.trim() ||
    (target.kind === "doc" ? fallbackTitle.doc : fallbackTitle.issue);

  if (typeof window.desktopAPI.openEntityWindow === "function") {
    void window.desktopAPI.openEntityWindow({
      path: target.path,
      title: resolvedTitle,
    });
    return;
  }
  if (target.kind === "issue") {
    void window.desktopAPI.openIssueWindow({
      path: target.path,
      title: resolvedTitle,
    });
    return;
  }
  handOffToMainOrBrowser(target.path, runtimeConfig);
}

/**
 * Answer `multica:navigate` events inside a dedicated entity window (MUL-5208).
 *
 * - Plain clicks on the same entity kind navigate in place (e.g. issue → issue
 *   in an issue window; doc → doc or doc/history in a doc window).
 * - Modifier clicks on any issue or doc open another dedicated window.
 * - Any other in-app destination hands off to the tabbed Desktop main window
 *   rather than kicking the user out to an external browser.
 */
function useContentLinkHandler(
  kind: EntityWindowKind,
  navigate: ReturnType<typeof useNavigate>,
  runtimeConfig: typeof window.desktopAPI.runtimeConfig,
  fallbackTitle: { issue: string; doc: string },
) {
  useEffect(() => {
    const handler = (e: Event) => {
      const detail = (
        e as CustomEvent<{ path?: string; disposition?: LinkClickIntent }>
      ).detail;
      const path = detail?.path;
      if (!path) return;

      if (detail?.disposition && detail.disposition !== "push") {
        openDetachedWindowOrMain(path, undefined, fallbackTitle, runtimeConfig);
        return;
      }

      const hostedPath = parseHostedPath(kind, path);
      if (hostedPath) {
        void navigate(hostedPath);
        return;
      }
      handOffToMainOrBrowser(path, runtimeConfig);
    };
    window.addEventListener("multica:navigate", handler);
    return () => window.removeEventListener("multica:navigate", handler);
  }, [kind, navigate, runtimeConfig, fallbackTitle]);
}

/**
 * Navigation bridge for a dedicated single-entity window (Issue or Doc).
 * Hosts only that entity's routes inside a small MemoryRouter; other in-app
 * pages hand off cleanly to the Desktop main window.
 */
export function EntityWindowNavigationProvider({
  kind = "issue",
  children,
}: {
  kind?: EntityWindowKind;
  children: React.ReactNode;
}) {
  const location = useLocation();
  const navigate = useNavigate();
  const runtimeConfig = window.desktopAPI.runtimeConfig;
  const currentPath = `${location.pathname}${location.search}${location.hash}`;
  const { t } = useT("layout");
  const issueWindowTitle = t(($) => $.tab.issue);
  const docWindowTitle = t(($) => $.tab.doc);
  const fallbackTitle = useMemo(
    () => ({ issue: issueWindowTitle, doc: docWindowTitle }),
    [issueWindowTitle, docWindowTitle],
  );

  useEffect(() => {
    const bucketed = bucketDiagnosticPath(currentPath);
    setDiagnosticRoute(bucketed);
    window.desktopAPI.setRendererRouteContext({
      surface: "tab",
      path: bucketed,
    });
    window.desktopAPI.reportEntityWindowPath?.(currentPath);
  }, [currentPath]);

  useEffect(() => {
    const subscribe = window.desktopAPI.onEntityWindowNavigate;
    if (typeof subscribe !== "function") return;
    return subscribe((nextPath) => {
      const hostedPath = parseHostedPath(kind, nextPath);
      if (hostedPath) void navigate(hostedPath);
    });
  }, [kind, navigate]);

  useContentLinkHandler(kind, navigate, runtimeConfig, fallbackTitle);

  const adapter = useMemo<NavigationAdapter>(() => {
    const navigateInWindow = (path: string, replace = false) => {
      const hostedPath = parseHostedPath(kind, path);
      if (!hostedPath) {
        handOffToMainOrBrowser(path, runtimeConfig);
        return;
      }
      void navigate(hostedPath, { replace });
    };

    return {
      push: (path) => navigateInWindow(path),
      replace: (path) => navigateInWindow(path, true),
      back: () => void navigate(-1),
      pathname: location.pathname,
      searchParams: new URLSearchParams(location.search),
      hash: location.hash,
      openInNewTab: (path, title) => {
        openDetachedWindowOrMain(path, title, fallbackTitle, runtimeConfig);
      },
      getShareableUrl: (path) =>
        runtimeConfig.ok ? `${runtimeConfig.config.appUrl}${path}` : path,
    };
  }, [
    kind,
    location.pathname,
    location.search,
    location.hash,
    navigate,
    runtimeConfig,
    fallbackTitle,
  ]);

  return <NavigationProvider value={adapter}>{children}</NavigationProvider>;
}
