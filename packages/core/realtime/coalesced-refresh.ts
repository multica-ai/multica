import {
  focusManager,
  hashKey,
  type Query,
  type QueryClient,
  type QueryFilters,
  type QueryKey,
} from "@tanstack/react-query";
import { holdSyncCauses, runWithSyncCauses, type SyncCauses } from "../api/realtime-observer";

/**
 * Coalesced refresh of server-owned projections: Table rows, groups and
 * facets, sidebar issue lists and counts, working-agent presence, inbox lists
 * on a new notification. An event cannot patch them, so it asks for a refetch.
 * Every open tab receives every event of its workspace, and refetching per
 * event turns a burst of writes (an API import, an agent editing many issues)
 * into a request storm from each tab (#12024).
 *
 * An event marks the queries it affects instead. One second after the first
 * mark of a batch, that workspace's marked queries are refetched together;
 * later marks do not postpone it, so a continuous stream cannot starve the
 * refresh. Marks that arrive while the refetch is in flight wait for it to
 * land and then start the next batch, so a slow server is never asked again
 * before it answers. A hidden page refetches nothing: its marks wait until
 * the page is shown ({@link onCoalescedRefreshFocusChange}).
 *
 * A request that began before a query's latest mark cannot answer that mark,
 * so the refetch cancels and restarts it. A request that began after the mark
 * (a first load, this client's own refresh, a focus refetch) already answers
 * it, so the refetch leaves that query alone. Loading the next page of an
 * infinite query answers nothing (the pages already shown stay as they
 * were); a query loading its next page is left to finish and refreshed in
 * the next batch.
 *
 * This client's own committed writes call {@link flushCoalescedRefresh} to
 * refetch what they marked without waiting for the window.
 */
export const COALESCED_REFRESH_WINDOW_MS = 1_000;

interface Batch {
  /** Query hash -> sequence number of the query's latest mark. */
  marks: Map<string, number>;
  causes: SyncCauses;
  timer: ReturnType<typeof setTimeout> | null;
  /** Refetches of this batch in flight. */
  flushing: number;
}

interface ClientState {
  /** One batch per workspace. Captured when marked, so navigation cannot
   *  redirect a queued refresh into another workspace's cache. */
  batches: Map<string, Batch>;
  /** Query hash -> sequence number of the start of its latest request. */
  requestStarts: Map<string, number>;
}

const states = new WeakMap<QueryClient, ClientState>();
/** Orders marks and request starts against each other. */
let sequence = 0;

function stateOf(qc: QueryClient): ClientState {
  const existing = states.get(qc);
  if (existing) return existing;
  const state: ClientState = { batches: new Map(), requestStarts: new Map() };
  qc.getQueryCache().subscribe((event) => {
    // Loading the next page of an infinite query (more groups) requests only
    // that page, so it does not answer a mark on the pages already shown.
    if (event.type === "updated" && event.action.type === "fetch" && !event.action.meta?.fetchMore) {
      state.requestStarts.set(event.query.queryHash, ++sequence);
    } else if (event.type === "removed") {
      state.requestStarts.delete(event.query.queryHash);
    }
  });
  states.set(qc, state);
  return state;
}

/** Whether no request has started since the query's latest mark in `marks`. */
function isUnanswered(state: ClientState, marks: ReadonlyMap<string, number>, queryHash: string) {
  const markedAt = marks.get(queryHash);
  return markedAt !== undefined && (state.requestStarts.get(queryHash) ?? 0) < markedAt;
}

function isLoadingMore(query: Query) {
  return query.state.fetchStatus !== "idle" && !!query.state.fetchMeta?.fetchMore;
}

function schedule(qc: QueryClient, state: ClientState, wsId: string, batch: Batch) {
  if (batch.timer || batch.flushing > 0 || batch.marks.size === 0) return;
  if (!focusManager.isFocused()) return;
  batch.timer = setTimeout(() => {
    batch.timer = null;
    void flush(qc, state, wsId, batch);
  }, COALESCED_REFRESH_WINDOW_MS);
}

async function flush(qc: QueryClient, state: ClientState, wsId: string, batch: Batch) {
  if (batch.timer) {
    clearTimeout(batch.timer);
    batch.timer = null;
  }
  const { marks, causes } = batch;
  batch.marks = new Map();
  batch.causes = [];
  // Queries still waiting for an answer to their latest mark.
  const unanswered = (query: Query) => isUnanswered(state, marks, query.queryHash);
  const targets = new Set<string>();
  let carried = false;
  for (const query of qc.getQueryCache().getAll()) {
    if (!unanswered(query)) continue;
    if (isLoadingMore(query)) {
      // Cancelling would drop the page being loaded, and a refetch now would
      // join it. Let it land and refresh the query in the next batch.
      const markedAt = marks.get(query.queryHash)!;
      if ((batch.marks.get(query.queryHash) ?? 0) < markedAt) batch.marks.set(query.queryHash, markedAt);
      carried = true;
    } else {
      targets.add(query.queryHash);
    }
  }
  if (carried) runWithSyncCauses(causes, () => { batch.causes = holdSyncCauses(batch.causes); });
  if (targets.size === 0) {
    schedule(qc, state, wsId, batch);
    return;
  }
  // A request that started while the cancel settled (a focus refetch on
  // show) answers its mark; do not cancel it in turn.
  const due = (query: Query) => targets.has(query.queryHash) && unanswered(query) && !isLoadingMore(query);
  batch.flushing += 1;
  try {
    await qc.cancelQueries({ predicate: due });
    await runWithSyncCauses(causes, () => qc.invalidateQueries({ predicate: due }));
  } finally {
    batch.flushing -= 1;
    if (state.batches.get(wsId) === batch) schedule(qc, state, wsId, batch);
  }
}

/** Mark the queries matching `filters` for the workspace's next refresh. */
export function markForCoalescedRefresh(qc: QueryClient, wsId: string, filters: readonly QueryFilters[]) {
  const cache = qc.getQueryCache();
  const queries = filters.flatMap((filter) => cache.findAll(filter));
  if (queries.length === 0) return;
  const state = stateOf(qc);
  let batch = state.batches.get(wsId);
  if (!batch) {
    batch = { marks: new Map(), causes: [], timer: null, flushing: 0 };
    state.batches.set(wsId, batch);
  }
  const markedAt = ++sequence;
  for (const query of queries) batch.marks.set(query.queryHash, markedAt);
  // The deferred refetch is still credited to the events that asked for it.
  batch.causes = holdSyncCauses(batch.causes);
  schedule(qc, state, wsId, batch);
}

/**
 * Whether the query's cached data still misses an event that marked it.
 * `isInvalidated` cannot tell: a request that began before the event clears it
 * on landing, and so does any `setQueryData`.
 */
export function isAwaitingCoalescedRefresh(qc: QueryClient, wsId: string, queryKey: QueryKey): boolean {
  const state = states.get(qc);
  const batch = state?.batches.get(wsId);
  return !!state && !!batch && isUnanswered(state, batch.marks, hashKey(queryKey));
}

/** Refetch the workspace's marked queries now, for this client's own writes. */
export function flushCoalescedRefresh(qc: QueryClient, wsId: string): Promise<void> {
  const state = states.get(qc);
  const batch = state?.batches.get(wsId);
  if (!state || !batch || batch.marks.size === 0) return Promise.resolve();
  return flush(qc, state, wsId, batch);
}

/** Hold marks while the page is hidden; refetch them once it is shown. */
export function onCoalescedRefreshFocusChange(qc: QueryClient, focused: boolean) {
  const state = states.get(qc);
  if (!state) return;
  for (const [wsId, batch] of state.batches) {
    if (focused) {
      // Also while an earlier refetch is in flight: a slow request from
      // before the page was hidden must not hold back what it missed.
      if (batch.marks.size > 0) void flush(qc, state, wsId, batch);
    } else if (batch.timer) {
      clearTimeout(batch.timer);
      batch.timer = null;
    }
  }
}

/** Drop every queued refresh, e.g. when realtime sync unmounts. */
export function discardCoalescedRefreshes(qc: QueryClient) {
  const state = states.get(qc);
  if (!state) return;
  for (const batch of state.batches.values()) {
    if (batch.timer) clearTimeout(batch.timer);
  }
  state.batches.clear();
}
