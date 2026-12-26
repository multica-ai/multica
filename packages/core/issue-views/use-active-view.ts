"use client";

import { useCallback } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useAuthStore } from "../auth";
import type { IssueView } from "../api/schemas";
import { issueViewListOptions, type IssueViewScope } from "./queries";
import {
  issueViewContainerKey,
  useActiveIssueViewStore,
} from "./active-view-store";
import { lastViewKey, readLastView, rememberView } from "./last-view";
import { filteredBuiltinView } from "./builtin-issue-views";

const EMPTY_VIEWS: IssueView[] = [];

/**
 * The open saved view for one surface container, resolved against the
 * container's list query. `missing` turns true when an id is active but the
 * settled list no longer carries it (deleted / access revoked) — callers
 * exit the view and toast.
 */
export function useActiveIssueView(
  wsId: string,
  scope: IssueViewScope | null,
) {
  const containerKey = scope ? issueViewContainerKey(wsId, scope) : "";
  const activeViewId = useActiveIssueViewStore((s) =>
    containerKey ? (s.active[containerKey] ?? null) : null,
  );
  const setActiveInStore = useActiveIssueViewStore((s) => s.setActive);

  const listQuery = useQuery({
    ...issueViewListOptions(wsId, scope ?? { scope_type: "workspace" }),
    enabled: !!scope && !!wsId,
  });
  const views = listQuery.data ?? EMPTY_VIEWS;
  const builtinView = scope?.scope_type === "workspace" ? filteredBuiltinView(activeViewId) : null;
  const activeView =
    builtinView ?? (activeViewId ? (views.find((v) => v.id === activeViewId) ?? null) : null);
  // "Missing" must never fire off a STALE list: right after a create the
  // active id is set before the invalidated list lands, and treating that
  // gap as "view deleted" bounces the surface back to the default tab.
  const missing =
    !!activeViewId &&
    listQuery.isSuccess &&
    !listQuery.isFetching &&
    !activeView;

  const setActive = useCallback(
    (viewId: string | null, source?: "missing") => {
      if (containerKey) setActiveInStore(containerKey, viewId, source);
    },
    [containerKey, setActiveInStore],
  );

  return {
    containerKey,
    activeViewId,
    activeView,
    views,
    // Preference writes prune against this list — callers must not persist
    // a prune until it has actually loaded (an empty in-flight list would
    // read as "every view was deleted").
    viewsReady: listQuery.isSuccess,
    setActive,
    missing,
  };
}

/** Called only for a fresh, unqualified workspace entry. The caller owns
 * navigation and cancels the pending lookup on leaving that entry. */
export function restoreWorkspaceView(
  wsId: string,
  client: QueryClient,
  isCurrentEntry: () => boolean,
) {
  const scope = { scope_type: "workspace" } as const;
  const container = issueViewContainerKey(wsId, scope);
  const { active, setActive } = useActiveIssueViewStore.getState();
  if (active[container]) return;
  const key = lastViewKey(container);
  const id = key && readLastView(key);
  if (!key || !id) return;
  if (filteredBuiltinView(id)) {
    setActive(container, id, "sync");
    return;
  }

  // A cached list can predate a permission change. Join any in-flight
  // request for this surface and never put an unverified id into the URL.
  let cancelled = false;
  void client.fetchQuery({ ...issueViewListOptions(wsId, scope), staleTime: 0 }).then(
    (views) => {
      // Even selecting All issues while already on All issues replaces the
      // map. So does switching desktop tabs or clearing a session.
      if (
        cancelled || !isCurrentEntry() ||
        active !== useActiveIssueViewStore.getState().active ||
        lastViewKey(container) !== key ||
        readLastView(key) !== id
      ) return;
      const userId = useAuthStore.getState().user?.id;
      const available = views.some((view) =>
        view.id === id && view.workspace_id === wsId && view.scope_type === "workspace" &&
        (view.visibility === "workspace" || view.owner_id === userId),
      );
      if (available) {
        setActive(container, id, "sync");
      } else {
        rememberView(key, null);
      }
    },
    () => { /* An offline request says nothing about access. Retry on the next entry. */ },
  );
  return () => { cancelled = true; };
}
