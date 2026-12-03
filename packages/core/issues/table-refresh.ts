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
 *
 * A query whose request is still in flight is never cancelled or reused: it
 * lands (a first load or next page completes), and the query is refetched at
 * the end of the next window instead. Row snapshots that a realtime write
 * already patched survive that older response (`newerIssueSnapshot`).
 */
export const ISSUE_TABLE_REFRESH_WINDOW_MS = 1_000;

type QueryPredicate = (query: Query) => boolean;

interface PendingRefresh {
  all: boolean;
  predicates: QueryPredicate[];
  /** Queries that were fetching when their refresh was due. */
  carried: Set<string>;
  causes: SyncCauses;
}

interface RefreshWindow {
  /** Queries refreshed in the task that opened the window, which ends at the
   *  next microtask: one event handler can ask for a subset and then for
   *  everything, and both belong to the immediate refresh. null afterwards. */
  leading: Set<string> | null;
  /** null: nothing requested since the window opened. */
  pending: PendingRefresh | null;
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

function newPending(): PendingRefresh {
  return { all: false, predicates: [], carried: new Set(), causes: [] };
}

/**
 * Refetch the matching queries that are idle now. Queries already refreshed
 * in this window's leading task are skipped; queries with a request in flight
 * are returned so the window refetches them once that request has landed.
 */
function refreshIdle(
  qc: QueryClient,
  queryKey: QueryKey,
  predicates: QueryPredicate[] | null,
  options: { leading?: Set<string>; carried?: ReadonlySet<string> } = {},
): Set<string> {
  const { leading, carried } = options;
  const cache = qc.getQueryCache();
  const queries = cache
    .findAll({ queryKey })
    .filter((query) => !predicates || predicates.some((predicate) => predicate(query)));
  for (const hash of carried ?? []) {
    const query = cache.get(hash);
    if (query) queries.push(query);
  }
  const idle = new Set<string>();
  const fetching = new Set<string>();
  for (const query of queries) {
    if (leading?.has(query.queryHash)) continue;
    if (query.state.fetchStatus === "idle") idle.add(query.queryHash);
    else fetching.add(query.queryHash);
  }
  for (const hash of idle) leading?.add(hash);
  if (idle.size > 0) {
    void qc.invalidateQueries({ queryKey, predicate: (query) => idle.has(query.queryHash) });
  }
  return fetching;
}

function coalescedInvalidate(qc: QueryClient, queryKey: QueryKey, predicate?: QueryPredicate) {
  const predicates = predicate ? [predicate] : null;
  if (!coalescing) {
    void qc.invalidateQueries(predicate ? { queryKey, predicate } : { queryKey });
    return;
  }
  let byKey = windows.get(qc);
  if (!byKey) {
    byKey = new Map();
    windows.set(qc, byKey);
  }
  const id = hashKey(queryKey);
  const carry = (entry: RefreshWindow, fetching: Set<string>) => {
    if (fetching.size === 0) return;
    const pending = (entry.pending ??= newPending());
    for (const hash of fetching) pending.carried.add(hash);
    pending.causes = holdSyncCauses(pending.causes);
  };
  const open = byKey.get(id);
  if (open?.leading) {
    carry(open, refreshIdle(qc, queryKey, predicates, { leading: open.leading }));
    return;
  }
  if (open) {
    const pending = (open.pending ??= newPending());
    if (predicate) pending.predicates.push(predicate);
    else pending.all = true;
    // The deferred refetch is still credited to the events that asked for it.
    pending.causes = holdSyncCauses(pending.causes);
    return;
  }
  const entry: RefreshWindow = { leading: new Set(), pending: null };
  byKey.set(id, entry);
  carry(entry, refreshIdle(qc, queryKey, predicates, { leading: entry.leading! }));
  const scheduleWindowEnd = () => {
    setTimeout(() => {
      const { pending } = entry;
      if (!pending) {
        byKey.delete(id);
        return;
      }
      entry.pending = null;
      runWithSyncCauses(pending.causes, () => {
        const fetching = refreshIdle(qc, queryKey, pending.all ? null : pending.predicates, {
          carried: pending.carried,
        });
        carry(entry, fetching);
      });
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
