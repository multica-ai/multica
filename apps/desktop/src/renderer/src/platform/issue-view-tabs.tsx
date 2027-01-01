import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { restoreWorkspaceView } from "@multica/core/issue-views/use-active-view";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  issueViewContainerKey,
  useActiveIssueViewStore,
} from "@multica/core/issue-views/active-view-store";
import type { IssueViewScope } from "@multica/core/issue-views/queries";
import { useNavigation } from "@multica/views/navigation";
import { getActiveTab, useTabStore } from "@/stores/tab-store";

const tabViews = new Map<string, Record<string, string>>();
let shownTabId: string | null = null;
let unsubscribe: (() => void) | null = null;

/**
 * Give every tab its own open views. The active-view store is one map for the
 * whole window, so it is swapped with the active tab inside the tab store's
 * subscription — zustand runs it synchronously in `set()`, before React
 * renders the incoming tab — and each tab's map is parked here meanwhile.
 * Memory only, like the store: a tab's `?view=` is what survives a restart.
 */
export function initIssueViewTabs(): void {
  if (unsubscribe) return;
  shownTabId = getActiveTab(useTabStore.getState())?.id ?? null;
  unsubscribe = useTabStore.subscribe((state) => {
    const nextId = getActiveTab(state)?.id ?? null;
    if (nextId === shownTabId) return;
    if (shownTabId) tabViews.set(shownTabId, useActiveIssueViewStore.getState().active);
    shownTabId = nextId;
    const open = new Set(Object.values(state.byWorkspace).flatMap((group) => group.tabs.map((tab) => tab.id)));
    for (const id of tabViews.keys()) if (!open.has(id)) tabViews.delete(id);
    useActiveIssueViewStore.setState({ active: (nextId && tabViews.get(nextId)) || {} });
  });
}

export function __resetIssueViewTabsForTests(): void {
  unsubscribe?.();
  unsubscribe = null;
  shownTabId = null;
  tabViews.clear();
}

/**
 * Desktop counterpart of web's useIssueViewUrlSync, around a page whose issue
 * surface can open saved views. The tab's URL wins when the page mounts with
 * a `?view=` (a cmd+clicked tab, a restored session) and on every later URL
 * change (back/forward); the store writes back with replace otherwise, so the
 * URL always names what the tab shows.
 */
export function IssueViewUrlSync({ scope, children }: { scope: IssueViewScope; children: React.ReactNode }) {
  const wsId = useWorkspaceId();
  const navigation = useNavigation();
  const client = useQueryClient();
  const containerKey = issueViewContainerKey(wsId, scope);
  const urlView = navigation.searchParams.get("view");
  const activeViewId = useActiveIssueViewStore((s) => s.active[containerKey] ?? null);
  const setActive = useActiveIssueViewStore((s) => s.setActive);
  const seenUrlView = useRef<string | null | undefined>(undefined);
  // The page this sync belongs to. The tab's URL moves to the next page a few
  // frames before the router swaps this one out (see rendered-route-store);
  // in that gap `?view=` names the next page's view, which this page must
  // neither adopt nor write over.
  const page = useRef<{ containerKey: string; pathname: string } | null>(null);
  // Until the URL is adopted the store can still hold another surface's view;
  // rendering against it would mount (and fetch) that view first.
  const [adopting, setAdopting] = useState(() => urlView !== null && urlView !== activeViewId);

  useLayoutEffect(() => {
    if (page.current?.containerKey !== containerKey) page.current = { containerKey, pathname: navigation.pathname };
    if (navigation.pathname !== page.current.pathname) return;
    const mounting = seenUrlView.current === undefined;
    if (urlView === seenUrlView.current) return;
    seenUrlView.current = urlView;
    if (!mounting || urlView !== null) setActive(containerKey, urlView || null, "sync");
    setAdopting(false);
  }, [containerKey, urlView, navigation.pathname, setActive]);

  // Only the initial workspace tab can use a fallback. Keep new tabs,
  // parked tabs, history entries and explicit links independent.
  useLayoutEffect(() => {
    if (scope.scope_type !== "workspace") return;
    const state = useTabStore.getState();
    const slug = state.activeWorkspaceSlug;
    const tab = getActiveTab(state);
    if (
      !slug || !tab || tabViews.has(tab.id) ||
      state.byWorkspace[slug]?.tabs.length !== 1 ||
      tab.history.stack.length !== 1 ||
      tab.url !== `/${slug}/issues`
    ) return;
    return restoreWorkspaceView(wsId, client, () => {
      const current = getActiveTab(useTabStore.getState());
      return current?.id === tab.id && current.url === tab.url;
    });
  }, [client, scope.scope_type, wsId]);

  useEffect(() => {
    if (navigation.pathname !== page.current?.pathname) return;
    const current = useActiveIssueViewStore.getState().active[containerKey] ?? null;
    if (current === seenUrlView.current) return;
    const params = new URLSearchParams(navigation.searchParams);
    if (current) params.set("view", current);
    else params.delete("view");
    const search = params.toString();
    navigation.replace(`${navigation.pathname}${search ? `?${search}` : ""}${navigation.hash}`);
  }, [activeViewId, containerKey, navigation]);

  return adopting ? null : children;
}
