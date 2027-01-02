"use client";

import {
  createContext,
  use,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { NavRailStyle } from "@multica/core/navigation";
import {
  spaceForPath,
  useCurrentWorkspace,
  type AppSpaceId,
} from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { useNavigation } from "../navigation";

/**
 * Spaces whose navigation lives in the shell panel. Chat and Settings are
 * list-and-detail pages that already render their own list column in the
 * same card, so the shell adds no panel for them.
 */
export const PANEL_SPACES: ReadonlySet<AppSpaceId> = new Set(["work", "team", "autopilots", "docs"]);

// Opening waits for the pointer to settle so sweeping across the rail does
// not flash every panel; closing waits long enough to cross the gap between
// the rail and the preview.
const PEEK_OPEN_DELAY_MS = 150;
const PEEK_CLOSE_DELAY_MS = 200;

interface AppShellContextValue {
  space: AppSpaceId | null;
  /** True when the active workspace runs the Multica 1.0 single-sidebar shell. */
  v1Enabled: boolean;
  /** The previewed style that replaces the rail (MUL-12800), or null in every other build. */
  navStyle: NavRailStyle | null;
  /**
   * In the fused preview (MUL-12800) the left column shares the rail's surface
   * and the white card holds only the page. Names who draws that card: the
   * `shell`, or the `page` while its own list column is open. Null elsewhere.
   */
  fusedCard: "shell" | "page" | null;
  /** True when the active workspace has `multica_v1` enabled (even if the user opted into classic layout). */
  workspaceV1: boolean;
  /** The current space has a shell panel (collapsible with the sidebar toggle). */
  hasPanel: boolean;
  /**
   * Chat and Settings keep their own list column, which collapses with
   * the space panel. Tracked apart from the panel's open state so the md–lg
   * auto-collapse never hides a list the page needs.
   */
  listCollapsed: boolean;
  setListCollapsed: (collapsed: boolean) => void;
  /** The sidebar toggle: the space panel and list columns together, or the compact sheet. */
  toggleNav: () => void;
  /**
   * The current space's nav (its panel or list column) is off screen, so the
   * rail previews spaces on hover. Always false in the compact layout.
   */
  navCollapsed: boolean;
  /**
   * Where a rail item leads: the last page visited in that space of this
   * workspace, or `home` for the current space and spaces not yet visited.
   */
  spaceHref: (space: AppSpaceId, home: string) => string;
  /** Space previewed over the content while the nav is collapsed. */
  peekSpace: AppSpaceId | null;
  requestPeek: (space: AppSpaceId) => void;
  holdPeek: () => void;
  releasePeek: () => void;
  closePeek: () => void;
}

const AppShellContext = createContext<AppShellContextValue | null>(null);
const V1DocsTreeVisibleContext = createContext(false);

const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? useLayoutEffect : useEffect;

function V1DocsTreeGuestProbe({
  onVisibleChange,
}: {
  onVisibleChange: (visible: boolean) => void;
}) {
  const workspace = useCurrentWorkspace();
  const guest = useIsGuest(workspace?.id);
  const visible = Boolean(workspace) && !guest;
  useIsomorphicLayoutEffect(() => {
    onVisibleChange(visible);
  }, [onVisibleChange, visible]);
  return null;
}

/** The preview lifts the Inbox out of Work into a space of its own. */
function previewSpaceForPath(path: string): AppSpaceId | null {
  return path.split(/[?#]/)[0]?.split("/").filter(Boolean)[1] === "inbox" ? "inbox" : spaceForPath(path);
}

export function AppShellProvider({
  renderedPathname,
  v1Enabled = false,
  workspaceV1 = v1Enabled,
  navStyle = null,
  fused = false,
  children,
}: {
  /**
   * The pathname of the page on screen, where it can trail the navigation's
   * (desktop renders the next page in a transition). The panel and list
   * columns follow it so they never frame the outgoing page in the incoming
   * space's layout.
   */
  renderedPathname?: string | null;
  v1Enabled?: boolean;
  workspaceV1?: boolean;
  navStyle?: NavRailStyle | null;
  fused?: boolean;
  children: React.ReactNode;
}) {
  const { pathname, searchParams } = useNavigation();
  const sidebar = useSidebarSafe();
  const resolveSpace = navStyle ? previewSpaceForPath : spaceForPath;
  const navSpace = resolveSpace(pathname ?? "");
  const space = renderedPathname ? resolveSpace(renderedPathname) : navSpace;
  const workspaceSlug = (pathname ?? "").split("/").filter(Boolean)[0] ?? "";
  const search = searchParams?.toString() ?? "";
  // Keyed by `${workspaceSlug}/${space}`. The fragment is left out so a
  // comment deep link is not replayed on every return to the space.
  const [spaceUrls, setSpaceUrls] = useState<Record<string, string>>({});
  const hasPanel = space !== null && PANEL_SPACES.has(space);
  const [listCollapsed, setListCollapsed] = useState(false);
  const [peekSpace, setPeekSpace] = useState<AppSpaceId | null>(null);
  const openTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const peekRef = useRef(peekSpace);
  useEffect(() => {
    peekRef.current = peekSpace;
  }, [peekSpace]);

  const clearTimers = useCallback(() => {
    if (openTimer.current) clearTimeout(openTimer.current);
    if (closeTimer.current) clearTimeout(closeTimer.current);
    openTimer.current = null;
    closeTimer.current = null;
  }, []);

  const requestPeek = useCallback(
    (next: AppSpaceId) => {
      clearTimers();
      if (peekRef.current !== null) {
        setPeekSpace(next);
        return;
      }
      openTimer.current = setTimeout(() => setPeekSpace(next), PEEK_OPEN_DELAY_MS);
    },
    [clearTimers],
  );
  const holdPeek = useCallback(() => {
    if (closeTimer.current) clearTimeout(closeTimer.current);
    closeTimer.current = null;
  }, []);
  const releasePeek = useCallback(() => {
    clearTimers();
    closeTimer.current = setTimeout(() => setPeekSpace(null), PEEK_CLOSE_DELAY_MS);
  }, [clearTimers]);
  const closePeek = useCallback(() => {
    clearTimers();
    setPeekSpace(null);
  }, [clearTimers]);

  // Following a link out of the preview lands on its page; the preview has
  // done its job. Inbox and Chat select rows through the query string alone.
  const shownPathname = renderedPathname || pathname;
  useEffect(() => {
    closePeek();
  }, [shownPathname, search, closePeek]);
  useEffect(() => clearTimers, [clearTimers]);

  useEffect(() => {
    if (!navSpace || !workspaceSlug) return;
    const key = `${workspaceSlug}/${navSpace}`;
    const url = search ? `${pathname}?${search}` : pathname;
    setSpaceUrls((urls) => (urls[key] === url ? urls : { ...urls, [key]: url }));
  }, [pathname, search, navSpace, workspaceSlug]);

  const spaceHref = useCallback(
    (target: AppSpaceId, home: string) =>
      target === navSpace ? home : (spaceUrls[`${workspaceSlug}/${target}`] ?? home),
    [navSpace, spaceUrls, workspaceSlug],
  );

  const toggleSidebar = sidebar?.toggleSidebar;
  const setSidebarOpen = sidebar?.setOpen;
  const sidebarOpen = sidebar?.open ?? true;
  const isCompact = sidebar?.isCompact ?? false;
  const usesListColumn = space !== null && !hasPanel;
  // One toggle for the whole nav: whatever the current space shows decides
  // the direction, and the panel and every list column follow it together.
  const toggleNav = useCallback(() => {
    if (v1Enabled || isCompact || !setSidebarOpen) {
      toggleSidebar?.();
      return;
    }
    const collapse = usesListColumn ? !listCollapsed : sidebarOpen;
    setSidebarOpen(!collapse);
    setListCollapsed(collapse);
  }, [v1Enabled, isCompact, listCollapsed, setSidebarOpen, sidebarOpen, toggleSidebar, usesListColumn]);
  const navCollapsed = !isCompact && (v1Enabled ? !sidebarOpen : usesListColumn ? listCollapsed : !sidebarOpen);

  const fusedCard = !fused ? null : usesListColumn && !listCollapsed && !isCompact ? "page" : "shell";

  const value = useMemo<AppShellContextValue>(
    () => ({
      space,
      v1Enabled,
      navStyle,
      fusedCard,
      workspaceV1,
      hasPanel,
      listCollapsed,
      setListCollapsed,
      toggleNav,
      navCollapsed,
      spaceHref,
      peekSpace,
      requestPeek,
      holdPeek,
      releasePeek,
      closePeek,
    }),
    [
      space,
      v1Enabled,
      navStyle,
      fusedCard,
      workspaceV1,
      hasPanel,
      listCollapsed,
      toggleNav,
      navCollapsed,
      spaceHref,
      peekSpace,
      requestPeek,
      holdPeek,
      releasePeek,
      closePeek,
    ],
  );

  const docsTreeCandidate =
    v1Enabled && space === "docs" && !isCompact && Boolean(workspaceSlug);
  const [docsTreeAllowed, setDocsTreeAllowed] = useState(false);
  const docsTreeVisible = docsTreeCandidate && docsTreeAllowed;

  return (
    <AppShellContext.Provider value={value}>
      {docsTreeCandidate && (
        <V1DocsTreeGuestProbe onVisibleChange={setDocsTreeAllowed} />
      )}
      <V1DocsTreeVisibleContext.Provider value={docsTreeVisible}>
        {children}
      </V1DocsTreeVisibleContext.Provider>
    </AppShellContext.Provider>
  );
}

/** Null outside the dashboard shell (standalone pages, isolated tests). */
export function useAppShell(): AppShellContextValue | null {
  return use(AppShellContext);
}

/**
 * True when the Multica 1.0 shell is showing the docked Docs tree column
 * beside the current Docs page (`> 900px`, non-guest, on `/docs*`).
 * Returns false outside a `v1Enabled` AppShellProvider without touching
 * sidebar or auth contexts so standalone Docs views/tests stay decoupled.
 */
export function useV1DocsTreeVisible(): boolean {
  return use(V1DocsTreeVisibleContext);
}

/**
 * Whether a list-and-detail page (Chat, Settings) hides its list
 * column. Below `md` those pages manage the list themselves.
 */
export function useListColumnCollapsed(): boolean {
  const shell = useAppShell();
  const sidebar = useSidebarSafe();
  return Boolean(shell?.listCollapsed && !shell.hasPanel && !sidebar?.isCompact);
}
