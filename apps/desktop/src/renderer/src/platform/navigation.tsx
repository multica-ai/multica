import { useMemo } from "react";
import {
  NavigationProvider,
  type LinkClickIntent,
  type NavigationAdapter,
} from "@multica/views/navigation";
import { useAuthStore } from "@multica/core/auth";
import { workspaceSlugForPath, paths } from "@multica/core/paths";
import {
  useTabStore,
  getActiveTab,
  splitTabUrl,
  useActiveTabUrl,
} from "@/stores/tab-store";
import { useWindowOverlayStore } from "@/stores/window-overlay-store";
import {
  handOffToWorkspaceWindow,
  openWorkspaceInNewWindow,
  otherWindowWorkspaces,
} from "./workspace-windows";
import {
  parseDocWindowPath,
  parseIssueWindowPath,
} from "../../../shared/entity-window";

function requireRuntimeAppUrl(scope: string): string {
  const runtimeConfig = window.desktopAPI.runtimeConfig;
  if (!runtimeConfig.ok) {
    throw new Error(
      `Invariant violated: ${scope} rendered before App accepted runtime config`,
    );
  }
  return runtimeConfig.config.appUrl;
}

/**
 * Intercept navigation to "transition" paths — pre-workspace flows that on
 * desktop are rendered as a window-level overlay instead of a tab route.
 * Returns `true` if the navigation was handled (caller should NOT proceed).
 *
 * MUL-4741 note: the old adapter also parked the tab's router at "/" when
 * opening these overlays. Under the session architecture the Coordinator
 * parks the single router automatically whenever `activeWorkspaceSlug` goes
 * null (the zero-workspace flows), and an overlay opened over a still-valid
 * workspace simply covers the mounted tab — no navigation happens at all.
 */
function tryRouteToOverlay(path: string): boolean {
  const overlay = useWindowOverlayStore.getState();
  if (path === "/workspaces/new") {
    overlay.open({ type: "new-workspace" });
    return true;
  }
  if (path === "/onboarding") {
    overlay.open({ type: "onboarding" });
    return true;
  }
  if (path === "/invitations") {
    overlay.open({ type: "invitations" });
    return true;
  }
  if (path.startsWith("/invite/") && !workspaceSlugForPath(path)) {
    let id = "";
    try {
      id = decodeURIComponent(path.slice("/invite/".length));
    } catch {
      return true;
    }
    if (id) {
      overlay.open({ type: "invitations", invitationId: id });
      return true;
    }
  }
  // Any other navigation cancels a live overlay.
  if (overlay.overlay) overlay.close();
  return false;
}

/**
 * Intercept pushes that change workspace. Returns `true` if the navigation
 * was delegated to the tab store (caller should NOT proceed).
 *
 * This is the entry point that makes shared code platform-agnostic:
 * sidebar dropdown, cmd+k "switch workspace", post-delete redirects,
 * invite-accept flow — they all call `useNavigation().push(path)` with a
 * full workspace URL, and on desktop we translate "target slug differs
 * from active" into "switch the tab-group that's visible in the TabBar".
 *
 * The target's bare Issues root (what the workspace switchers send, and where
 * web lands) resumes the workspace's last active tab instead, or Issues if it
 * has none. Any deeper path opens exactly that path. When another window
 * already shows the target workspace, that window takes the navigation.
 */
function tryRouteToOtherWorkspace(path: string): boolean {
  const targetSlug = workspaceSlugForPath(path);
  if (!targetSlug) return false;
  const { activeWorkspaceSlug, switchWorkspace } = useTabStore.getState();
  if (targetSlug === activeWorkspaceSlug) return false;
  const resume = path === paths.workspace(targetSlug).issues();
  const openPath = resume ? undefined : path;
  if (handOffToWorkspaceWindow(targetSlug, openPath)) return true;
  switchWorkspace(targetSlug, openPath);
  return true;
}

/**
 * Execute a content link (the `multica:navigate` event fired by the shared
 * editor/markdown link handler) with the disposition the click resolved to:
 * a plain click navigates in place — the same thing a plain click means on
 * every other internal link — and modifier clicks open a background or
 * foreground tab.
 *
 * A content link can also address another workspace — a pasted app URL, an
 * agent quoting a cross-workspace issue — and opening that inside the active
 * workspace's tab group would mount it under the wrong group, so the slug
 * check routes it through switchWorkspace exactly like an adapter push does.
 */
export function routeContentLinkPath(
  path: string,
  disposition: LinkClickIntent = "push",
): void {
  const store = useTabStore.getState();
  const slug = workspaceSlugForPath(path);
  if (slug && slug !== store.activeWorkspaceSlug) {
    if (!handOffToWorkspaceWindow(slug, path)) store.switchWorkspace(slug, path);
    return;
  }
  if (disposition === "push") {
    const active = getActiveTab(store);
    if (active && active.url === path) return;
    if (tryRouteToPinnedNewTab(path)) return;
    store.navigateActiveSession(path);
    return;
  }
  // Empty seed title — the tab bar derives the real title from the URL and
  // cache; a raw path would flash before that resolves.
  store.openTab(path, "", { activate: disposition === "foreground-tab" });
}

/**
 * A desktop deep link (an issue or a chat session) explicitly targets its URL,
 * including a new comment or the chat session to select.
 */
export function routeIssueDeepLinkPath(path: string): void {
  const store = useTabStore.getState();
  const slug = workspaceSlugForPath(path);
  if (!slug) return;
  if (slug !== store.activeWorkspaceSlug) {
    if (handOffToWorkspaceWindow(slug, path, { navigate: true })) return;
    store.switchWorkspace(slug, path);
  } else {
    store.openTab(path, "", { activate: true });
  }
  // Ordinary opens restore a reused tab's view. A deep link must also apply
  // this address after deduplication, through the session's history flow.
  useTabStore.getState().navigateActiveSession(path);
}

/**
 * Intercept pushes originating in a pinned tab and force them into a new
 * tab. Returns `true` if the navigation was redirected (caller should NOT
 * proceed). Pathname-only changes (search / hash / same-page state) are
 * allowed through so pinned filter / drawer / form-state interactions
 * still work — see RFC §3 D2a (FINAL: any pathname change → new tab) and
 * D2b (FINAL: same pathname → allowed in pinned tab).
 *
 * Dedupe is preserved (D4a): `openTab` activates an existing tab with the
 * same resourceKey if one exists, otherwise creates a new one. The
 * newly-focused tab is activated foreground — a pinned-tab push is an
 * explicit user action, not a background cmd+click, so the focus follows.
 */
function tryRouteToPinnedNewTab(path: string): boolean {
  const store = useTabStore.getState();
  const active = getActiveTab(store);
  if (!active?.pinned) return false;

  const currentPathname = splitTabUrl(active.url).pathname;
  const newPathname = splitTabUrl(path).pathname;
  if (currentPathname === newPathname) return false;

  store.openTab(path, "", { activate: true });
  return true;
}

/**
 * Navigation provider for the whole desktop shell — sidebar, search dialog,
 * modals, WindowOverlay contents, AND the page tree inside the single
 * RouterProvider (there is no per-tab provider anymore; the active session's
 * URL is the location for everyone).
 *
 * MUL-4741 invariant 1: none of these operations touch the router. They
 * mutate tab sessions in the store; the Coordinator reconciles the single
 * router to the active session URL with a navigation token.
 */
export function DesktopNavigationProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const appUrl = requireRuntimeAppUrl("DesktopNavigationProvider");
  const activeUrl = useActiveTabUrl();
  // History is stable across tab switches and title/scroll updates. A
  // navigation replaces the object, releasing any weakly held draft.
  const pageSession = useTabStore((s) => getActiveTab(s)?.history);
  const location = useMemo(() => {
    const url = activeUrl ?? "/";
    const { pathname, suffix } = splitTabUrl(url);
    const hashIdx = suffix.indexOf("#");
    const search = hashIdx === -1 ? suffix : suffix.slice(0, hashIdx);
    const hash = hashIdx === -1 ? "" : suffix.slice(hashIdx);
    return { pathname, search, hash };
  }, [activeUrl]);

  const adapter: NavigationAdapter = useMemo(
    () => ({
      pageSession,
      isCurrentPage: () => !!pageSession && getActiveTab(useTabStore.getState())?.history === pageSession,
      finishPageSession: (path, opts) => {
        if (!pageSession) return;
        const store = useTabStore.getState();
        const tab = getActiveTab(store);
        const slug = store.activeWorkspaceSlug;
        // Keep existing history and pinned tabs. A dedicated copy tab can
        // simply close and let the workspace resume its previous tab.
        if (opts?.dismiss && slug && tab?.history === pageSession &&
            !tab.pinned && tab.history.stack.length === 1 &&
            store.byWorkspace[slug].tabs.length > 1) {
          store.closeTab(tab.id);
          return;
        }
        store.replaceSessionPage(pageSession, path);
      },
      push: (path: string) => {
        if (path === "/login") {
          useAuthStore.getState().logout();
          return;
        }
        if (tryRouteToOverlay(path)) return;
        const store = useTabStore.getState();
        const active = getActiveTab(store);
        if (active && active.url === path) return;
        if (tryRouteToOtherWorkspace(path)) return;
        if (tryRouteToPinnedNewTab(path)) return;
        store.navigateActiveSession(path);
      },
      replace: (path: string) => {
        if (tryRouteToOverlay(path)) return;
        if (tryRouteToOtherWorkspace(path)) return;
        useTabStore.getState().navigateActiveSession(path, { replace: true });
      },
      back: () => {
        useTabStore.getState().goBack();
      },
      forward: () => {
        useTabStore.getState().goForward();
      },
      // The active tab's virtual history, same source the shell's back button
      // reads. A tab opened straight onto a destination sits at index 0 and
      // has nothing behind it.
      canGoBack: () => {
        const active = getActiveTab(useTabStore.getState());
        return (active?.history.index ?? 0) > 0;
      },
      pathname: location.pathname,
      searchParams: new URLSearchParams(location.search),
      // The tab's URL is the only place the fragment survives on desktop: the
      // renderer's own `window.location` is the packaged file:// page.
      hash: location.hash,
      openInNewTab: (
        path: string,
        title?: string,
        opts?: { activate?: boolean; allowDuplicate?: boolean },
      ) => {
        // Cross-workspace "open in new tab" switches workspace and opens
        // the path there (focus follows the user), REGARDLESS of
        // `opts.activate`. This is a deliberate product exception to the
        // background-tab contract (decided with MUL-5860): a background tab
        // added to a non-visible workspace's group would give the user zero
        // feedback — "nothing happened" is worse than losing the background
        // semantics for the rare cross-workspace link. Same-workspace
        // defaults to background tab (browser cmd+click semantics); callers
        // that represent an explicit "Open in new tab" CTA pass
        // `activate: true` to bring the new tab to the foreground.
        const slug = workspaceSlugForPath(path);
        const store = useTabStore.getState();
        if (slug && slug !== store.activeWorkspaceSlug) {
          if (!handOffToWorkspaceWindow(slug, path)) {
            store.switchWorkspace(slug, path);
          }
          return;
        }
        if (opts?.allowDuplicate) {
          const tabId = store.addTab(path, title ?? "");
          if (tabId && opts.activate) store.setActiveTab(tabId);
          return;
        }
        store.openTab(path, title ?? "", { activate: opts?.activate });
      },
      openWorkspaceInNewWindow,
      openIssueInNewWindow: (path: string, title: string) => {
        if (!parseIssueWindowPath(path)) return;
        if (typeof window.desktopAPI.openEntityWindow === "function") {
          void window.desktopAPI.openEntityWindow({ path, title });
          return;
        }
        void window.desktopAPI.openIssueWindow({ path, title });
      },
      openDocInNewWindow: (path: string, title: string) => {
        if (!parseDocWindowPath(path)) return;
        void window.desktopAPI.openEntityWindow?.({ path, title });
      },
      workspacesInOtherWindows: () => [...otherWindowWorkspaces()],
      getShareableUrl: (path: string) => `${appUrl}${path}`,
    }),
    [appUrl, location, pageSession],
  );

  return <NavigationProvider value={adapter}>{children}</NavigationProvider>;
}
