import {
  focusManager,
  type Query,
  type QueryClient,
  type QueryFilters,
} from "@tanstack/react-query";
import { issueKeys } from "../issues/queries";
import { isUnavailableIssueError } from "../issues/read-state";

/**
 * True when a `detail` cache entry is keyed by a non-UUID route alias (e.g.
 * `"MUL-123"` held by `useCanonicalIssue`) and has already resolved to its
 * canonical issue ID. Once resolved, only `.id` (immutable) is ever read from
 * the alias entry while the UUID-keyed entry owns live updates and reconnect
 * refetches.
 */
function isResolvedRouteAlias(query: Query): boolean {
  const segment = query.queryKey[3];
  if (typeof segment !== "string") return false;
  const data = query.state.data as { id?: unknown } | undefined;
  return typeof data?.id === "string" && data.id !== segment;
}

function isTerminalUnavailableDetail(query: Query): boolean {
  return (
    query.state.data === undefined &&
    isUnavailableIssueError(query.state.error)
  );
}

function shouldRefreshIssueDetailOnReconnect(query: Query): boolean {
  if (isResolvedRouteAlias(query)) return false;
  if (isTerminalUnavailableDetail(query)) return false;
  return true;
}

/**
 * Splits workspace issue cache invalidation on WS reconnect / WSClient switch:
 * 1. Keep immediate refetch for lists, boards, sidebars, issue sub-resources,
 *    and unresolved `identifier` autolinks, while skipping already-resolved
 *    `identifier` lookups (whose `identifier -> id` mapping is immutable).
 * 2. For `detail` queries, skip already-resolved route aliases (`MUL-123` once
 *    mapped to its canonical UUID) and terminal 401/403/404 errors:
 *    - When the tab is focused, invalidate and refetch every mounted on-screen
 *      detail (issue detail page, side peek, pinned sidebar items, team rows).
 *    - When the tab is hidden, cancel any pre-reconnect in-flight request and
 *      mark matching details stale without firing network traffic; returning
 *      to the tab triggers `refetchOnWindowFocus` on `issueDetailOptions`.
 */
export function invalidateWorkspaceIssueQueriesOnReconnect(
  qc: QueryClient,
  wsId: string,
): void {
  void qc.invalidateQueries({
    queryKey: issueKeys.all(wsId),
    predicate: (query) => {
      const scope = query.queryKey[2];
      if (scope === "detail") return false;
      if (scope === "identifier") return query.state.data == null;
      return true;
    },
  });

  const detailFilter: QueryFilters = {
    queryKey: [...issueKeys.all(wsId), "detail"],
    predicate: shouldRefreshIssueDetailOnReconnect,
  };

  if (focusManager.isFocused()) {
    void qc.invalidateQueries(detailFilter);
  } else {
    void qc
      .cancelQueries(detailFilter)
      .then(() => qc.invalidateQueries({ ...detailFilter, refetchType: "none" }));
  }
}
