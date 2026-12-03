import { hashKey, type Query, type QueryClient, type QueryKey } from "@tanstack/react-query";
import { holdSyncCauses, runWithSyncCauses, type SyncCauses } from "../api/realtime-observer";
import { issueKeys } from "./queries";

/**
 * Table views, sidebar issue lists and sidebar counts read server-owned
 * projections (`/api/issues/table/{rows,groups,facets}`) that the client
 * cannot patch, so every committed issue write refreshes them. A burst of
 * realtime writes (an API import, an agent editing many issues) would
 * otherwise send a full set of table requests from every open tab per write.
 *
 * Inside {@link withCoalescedIssueRefresh} (realtime event handlers), the
 * first refresh in a quiet period runs at once, so a single remote edit still
 * shows immediately. Refreshes requested in the next window are merged into
 * one refetch when the window closes, which opens another window; a window
 * with nothing pending closes. Each prefix therefore refetches at most once
 * per window however many writes arrive. Everywhere else (this client's own
 * committed writes) a refresh runs at once.
 */
export const ISSUE_TABLE_REFRESH_WINDOW_MS = 1_000;

type QueryPredicate = (query: Query) => boolean;

interface RefreshWindow {
  /** Queries refreshed in the task that opened the window, which ends at the
   *  next microtask: one event handler can ask for a subset and then for
   *  everything, and both belong to the immediate refresh. null afterwards. */
  leading: Set<string> | null;
  /** null: nothing requested since the window opened. */
  pending: {
    all: boolean;
    predicates: QueryPredicate[];
    /** Fetches dropped because they started before a deferred write. */
    cancelled: Set<string>;
    causes: SyncCauses;
  } | null;
}

const windows = new WeakMap<QueryClient, Map<string, RefreshWindow>>();
let coalescing = false;

/** Run realtime event handling whose table and sidebar refreshes should go
 *  through the per-workspace window. */
export function withCoalescedIssueRefresh<T>(fn: () => T): T {
  const previous = coalescing;
  coalescing = true;
  try {
    return fn();
  } finally {
    coalescing = previous;
  }
}

function findTargets(qc: QueryClient, queryKey: QueryKey, predicates: QueryPredicate[] | null) {
  return qc
    .getQueryCache()
    .findAll({ queryKey })
    .filter((query) => !predicates || predicates.some((predicate) => predicate(query)));
}

function invalidate(
  qc: QueryClient,
  queryKey: QueryKey,
  predicates: QueryPredicate[] | null,
  options: { leading?: Set<string>; include?: ReadonlySet<string> } = {},
) {
  const { leading, include } = options;
  const targets = new Set<string>(include);
  for (const query of findTargets(qc, queryKey, predicates)) {
    // Already refetched after this write; a second request would be a copy.
    if (leading?.has(query.queryHash)) continue;
    targets.add(query.queryHash);
    // A first load still in flight may predate this write, and TanStack
    // reuses an in-flight fetch for a query that has no data yet. Drop it so
    // the refetch below sends a new request.
    if (query.state.fetchStatus === "fetching" && query.state.data === undefined) {
      void query.cancel({ silent: true });
    }
  }
  if (targets.size === 0) return;
  for (const hash of targets) leading?.add(hash);
  void qc.invalidateQueries({ queryKey, predicate: (query) => targets.has(query.queryHash) });
}

function coalescedInvalidate(qc: QueryClient, queryKey: QueryKey, predicate?: QueryPredicate) {
  const predicates = predicate ? [predicate] : null;
  if (!coalescing) {
    invalidate(qc, queryKey, predicates);
    return;
  }
  let byKey = windows.get(qc);
  if (!byKey) {
    byKey = new Map();
    windows.set(qc, byKey);
  }
  const id = hashKey(queryKey);
  const open = byKey.get(id);
  if (open?.leading) {
    invalidate(qc, queryKey, predicates, { leading: open.leading });
    return;
  }
  if (open) {
    const pending = (open.pending ??= { all: false, predicates: [], cancelled: new Set(), causes: [] });
    if (predicate) pending.predicates.push(predicate);
    else pending.all = true;
    // A fetch in flight started before this write. Letting it land would
    // overwrite the patches this write already applied with older rows, so
    // drop it; the window's refetch replaces it.
    for (const query of findTargets(qc, queryKey, predicates)) {
      if (query.state.fetchStatus !== "fetching") continue;
      void query.cancel({ silent: true });
      pending.cancelled.add(query.queryHash);
    }
    // The deferred refetch is still credited to the events that asked for it.
    pending.causes = holdSyncCauses(pending.causes);
    return;
  }
  const entry: RefreshWindow = { leading: new Set(), pending: null };
  byKey.set(id, entry);
  invalidate(qc, queryKey, predicates, { leading: entry.leading! });
  const scheduleWindowEnd = () => {
    setTimeout(() => {
      const { pending } = entry;
      if (!pending) {
        byKey.delete(id);
        return;
      }
      entry.pending = null;
      runWithSyncCauses(pending.causes, () =>
        invalidate(qc, queryKey, pending.all ? null : pending.predicates, { include: pending.cancelled }));
      scheduleWindowEnd();
    }, ISSUE_TABLE_REFRESH_WINDOW_MS);
  };
  void Promise.resolve().then(() => {
    entry.leading = null;
    scheduleWindowEnd();
  });
}

/** Refresh Table rows, groups and facets (sidebar counts included). */
export function refreshIssueTableQueries(qc: QueryClient, wsId: string, predicate?: QueryPredicate) {
  coalescedInvalidate(qc, issueKeys.tableAll(wsId), predicate);
}

/** Refresh the issue lists of expanded sidebar rows. */
export function refreshSidebarIssueQueries(qc: QueryClient, wsId: string, predicate?: QueryPredicate) {
  coalescedInvalidate(qc, issueKeys.sidebarAll(wsId), predicate);
}

function isUnder(queryKey: QueryKey, prefix: QueryKey) {
  return prefix.every((part, index) => queryKey[index] === part);
}

/** True for the keys {@link refreshIssueTableQueries} and
 *  {@link refreshSidebarIssueQueries} own. */
export function isCoalescedIssueQuery(queryKey: QueryKey, wsId: string) {
  return isUnder(queryKey, issueKeys.tableAll(wsId)) || isUnder(queryKey, issueKeys.sidebarAll(wsId));
}

/** Invalidate every issue query of the workspace, with the table and sidebar
 *  projections going through their coalesced refresh. */
export function refreshAllIssueQueries(qc: QueryClient, wsId: string) {
  void qc.invalidateQueries({
    queryKey: issueKeys.all(wsId),
    predicate: (query) => !isCoalescedIssueQuery(query.queryKey, wsId),
  });
  refreshIssueTableQueries(qc, wsId);
  refreshSidebarIssueQueries(qc, wsId);
}
