"use client";

import { useEffect, useLayoutEffect, useRef } from "react";
import { useSearchParams } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  issueViewContainerKey,
  useActiveIssueViewStore,
} from "@multica/core/issue-views/active-view-store";
import { restoreWorkspaceView } from "@multica/core/issue-views/use-active-view";
import type { IssueViewScope } from "@multica/core/issue-views/queries";

/** Adopt links and history before writing the current view back to the URL. */
export function useIssueViewUrlSync(scope: IssueViewScope) {
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const containerKey = issueViewContainerKey(wsId, scope);
  const setActive = useActiveIssueViewStore((s) => s.setActive);
  const activeViewId = useActiveIssueViewStore((s) => s.active[containerKey] ?? null);
  const workspace = scope.scope_type === "workspace";
  const searchParams = useSearchParams();
  const search = workspace ? searchParams.toString() : "";
  const entry = useRef<{ key: string; path: string; search: string; restore: boolean } | null>(null);

  useLayoutEffect(() => {
    const url = new URL(window.location.href);
    const mounting = entry.current?.key !== containerKey;
    if (!mounting && entry.current?.path !== url.pathname) return;
    // Next can report our previous replaceState on the next store change.
    // Adopt only a URL we have not already written ourselves.
    if (mounting || entry.current?.search !== url.search) {
      entry.current = {
        key: containerKey,
        path: url.pathname,
        search: url.search,
        restore: mounting && workspace && !url.search && !url.hash &&
          window.history.state?.multicaIssuesEntry !== performance.timeOrigin,
      };
      const fromUrl = url.searchParams.get("view");
      if (fromUrl !== null || (workspace && !entry.current.restore)) {
        setActive(containerKey, fromUrl, "sync");
      }
    }
    if (!workspace) return;

    const cancel = entry.current?.restore
      ? restoreWorkspaceView(wsId, client, () => window.location.href === url.href)
      : undefined;
    const onPop = () => {
      cancel?.();
      if (entry.current) entry.current.restore = false;
      const next = new URL(window.location.href);
      if (next.pathname === url.pathname) setActive(containerKey, next.searchParams.get("view"), "sync");
    };
    window.addEventListener("popstate", onPop);
    return () => {
      cancel?.();
      window.removeEventListener("popstate", onPop);
    };
  }, [client, containerKey, search, setActive, workspace, wsId]);

  useEffect(() => {
    const url = new URL(window.location.href);
    if (url.pathname !== entry.current?.path) return;
    const current = useActiveIssueViewStore.getState().active[containerKey] ?? null;
    if (current) entry.current.restore = false;
    const state = window.history.state;
    // A bare history entry can mean All issues. Mark it so returning from
    // another page never replays a later preference over that selection.
    // A full reload gets a new time origin and can retry a failed lookup.
    const mark = workspace && !current && state?.multicaIssuesEntry !== performance.timeOrigin;
    if (!mark && current === (url.searchParams.get("view") || null)) return;
    if (current) url.searchParams.set("view", current);
    else if (url.searchParams.get("view")) url.searchParams.delete("view");
    entry.current.search = url.search;
    window.history.replaceState(
      mark ? { ...state, multicaIssuesEntry: performance.timeOrigin } : state,
      "",
      url.toString(),
    );
  }, [activeViewId, containerKey, workspace]);
}
