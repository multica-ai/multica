import type { Query, QueryClient, QueryKey } from "@tanstack/react-query";
import type { Issue } from "../types";
import { issueKeys } from "./queries";

/**
 * A sub-issue created elsewhere leaves its parent's loaded children list
 * behind until the coalesced refresh refetches it (#12686). Readers learn
 * this from the list being invalidated (`isStale`, see childIssuesOptions):
 * the unsubscribe controls then treat the count as unknown, keep offering
 * the sub-tree instead of reading an empty list as "nothing below this
 * issue", and stop quoting a count that is already short (MUL-5714).
 *
 * The same flag is all that makes a closed parent refetch its list when it is
 * opened again, whatever invalidated it: a reconnect, a workspace switch, a
 * sub-issue moved between parents (MUL-12114).
 *
 * TanStack clears that flag on any write, so every invalidation of a loaded
 * list is held here as a mark and the flag is restored until a request that
 * began after the mark lands. Writes that cannot answer it include a cache
 * patch of a sub-issue already listed (setQueryData), an older request
 * landing, and a cancelled request reverting.
 *
 * An issue's loaded detail is held the same way: opening the issue again
 * refetches it only while it is flagged, and an update patched in meanwhile
 * does not carry its blockers (onIssueUpdated).
 */

interface ClientState {
  /** Query hash -> sequence number of the query's latest mark. */
  marks: Map<string, number>;
  /** Query hash -> sequence number of the start of its latest request. */
  requestStarts: Map<string, number>;
}

const states = new WeakMap<QueryClient, ClientState>();
/** Orders marks and request starts against each other. */
let sequence = 0;

function isHeld({ queryKey, state }: Query): boolean {
  const [scope, , kind, id] = queryKey;
  const [listScope, , listKind] = issueKeys.childrenAll("");
  if (scope !== listScope || state.data === undefined) return false;
  // An identifier-keyed detail only resolves the UUID (useCanonicalIssue).
  return kind === listKind || (kind === "detail" && (state.data as Issue | null)?.id === id);
}

function stateOf(qc: QueryClient): ClientState {
  const existing = states.get(qc);
  if (existing) return existing;
  const state: ClientState = { marks: new Map(), requestStarts: new Map() };
  qc.getQueryCache().subscribe((event) => {
    const hash = event.query.queryHash;
    if (event.type === "removed") {
      state.marks.delete(hash);
      state.requestStarts.delete(hash);
      return;
    }
    if (event.type !== "updated") return;
    const { action } = event;
    const markedAt = state.marks.get(hash);
    if (markedAt === undefined) {
      // A first load is left out: the invalidation joins its request, and
      // nothing would refetch the open list afterwards.
      if (action.type === "invalidate" && isHeld(event.query)) state.marks.set(hash, ++sequence);
      return;
    }
    if (action.type === "fetch") {
      // Only marked queries need their starts: one with none recorded began
      // before the mark.
      state.requestStarts.set(hash, ++sequence);
    } else if (action.type === "success" && !action.manual && (state.requestStarts.get(hash) ?? 0) > markedAt) {
      state.marks.delete(hash);
      state.requestStarts.delete(hash);
    } else if (!event.query.state.isInvalidated) {
      event.query.invalidate();
    }
  });
  states.set(qc, state);
  return state;
}

/** Start holding invalidations of `qc`'s children lists and issue details. */
export function trackOutdatedIssueQueries(qc: QueryClient) {
  stateOf(qc);
}

/** Mark a parent's loaded children list outdated without refetching it. */
export function markChildListOutdated(qc: QueryClient, childrenKey: QueryKey) {
  const query = qc.getQueryCache().find({ queryKey: childrenKey, exact: true });
  if (!query) return;
  stateOf(qc).marks.set(query.queryHash, ++sequence);
  query.invalidate();
}
