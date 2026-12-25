import type { Query, QueryClient, QueryKey } from "@tanstack/react-query";
import { flushCoalescedRefresh, markForCoalescedRefresh } from "../realtime/coalesced-refresh";
import type { IssueTreeResponse } from "../types";
import { issueKeys } from "./queries";

/**
 * Table rows, groups and facets (sidebar counts included) and the issue lists
 * of expanded sidebar rows are server-owned projections: counts, membership
 * and order are computed by the server, so an issue write refreshes them
 * through the coalesced window (`realtime/coalesced-refresh.ts`). Row
 * snapshots already loaded are still patched at once by the cache
 * coordinator; only what the server computes waits for the refetch.
 *
 * A committed write of this client then calls
 * {@link flushIssueProjectionRefresh} so its own edit refreshes at once.
 */
type QueryPredicate = (query: Query) => boolean;

/** Refresh Table rows, groups and facets. */
export function refreshIssueTableQueries(qc: QueryClient, wsId: string, predicate?: QueryPredicate) {
  markForCoalescedRefresh(qc, wsId, [{ queryKey: issueKeys.tableAll(wsId), predicate }]);
}

/** Refresh the issue lists of expanded sidebar rows. */
export function refreshSidebarIssueQueries(qc: QueryClient, wsId: string, predicate?: QueryPredicate) {
  markForCoalescedRefresh(qc, wsId, [{ queryKey: issueKeys.sidebarAll(wsId), predicate }]);
}

/**
 * Refresh the issue trees that hold any of `issueIds`: an open tree refetches
 * in the coalesced window, a closed one loads again when it is reopened. Pass
 * the issue an event names and the parents it left or joined.
 *
 * A tree still loading or refetching may answer with the state from before
 * this event, which its last response cannot tell, so it is refreshed
 * whatever it holds. A delete names no parent, so with `truncated` a tree
 * the server cut short is refreshed too: the issue may lie past the cut.
 */
export function refreshIssueTreeQueries(
  qc: QueryClient,
  wsId: string,
  issueIds: readonly (string | null | undefined)[],
  options: { truncated?: boolean } = {},
) {
  const ids = new Set(issueIds.filter((id): id is string => !!id));
  if (ids.size === 0) return;
  markForCoalescedRefresh(qc, wsId, [
    {
      queryKey: issueKeys.treeAll(wsId),
      predicate: (query) => {
        const tree = query.state.data as IssueTreeResponse | undefined;
        if (!tree || query.state.fetchStatus !== "idle") return true;
        if (options.truncated && tree.truncated) return true;
        return tree.nodes.some((node) => ids.has(node.id));
      },
    },
  ]);
}

function hasPrefix(queryKey: QueryKey, prefix: QueryKey) {
  return prefix.every((part, index) => queryKey[index] === part);
}

/** True for the keys refreshed through the coalesced window. */
export function isIssueProjectionQuery(queryKey: QueryKey, wsId: string) {
  return hasPrefix(queryKey, issueKeys.tableAll(wsId)) || hasPrefix(queryKey, issueKeys.sidebarAll(wsId));
}

/** Invalidate the workspace's issue queries matching `predicate`, with the
 *  projections going through the coalesced window. */
export function refreshIssueQueries(qc: QueryClient, wsId: string, predicate: QueryPredicate = () => true) {
  void qc.invalidateQueries({
    queryKey: issueKeys.all(wsId),
    predicate: (query) => !isIssueProjectionQuery(query.queryKey, wsId) && predicate(query),
  });
  refreshIssueTableQueries(qc, wsId, predicate);
  refreshSidebarIssueQueries(qc, wsId, predicate);
}

/** Refetch the projections this client's own committed write marked, now. */
export function flushIssueProjectionRefresh(qc: QueryClient, wsId: string) {
  void flushCoalescedRefresh(qc, wsId);
}
