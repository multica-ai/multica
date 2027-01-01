import { partialMatchKey, type QueryClient, type QueryFilters, type QueryKey } from "@tanstack/react-query";
import { markInboxReadFresh } from "./freshness";
import {
  deduplicateInboxItems,
  inboxKeys,
  mapArchivedInboxCache,
  snoozedListMayHold,
  type ArchivedInboxCache,
} from "./queries";
import { useInboxSelectionStore } from "./selection-store";
import { holdSyncCauses, runWithSyncCauses, type SyncCauses } from "../api/realtime-observer";
import { markForCoalescedRefresh } from "../realtime/coalesced-refresh";
import type {
  InboxItem,
  InboxWorkspaceUnread,
  IssueAssigneeType,
  IssuePriority,
  IssueStatus,
} from "../types";

// Re-read a query because the server changed — in a way that is never answered
// by a request that was already on the wire before the change.
//
// Plain invalidation does not give that guarantee. TanStack only cancels an
// in-flight request on invalidation once the query already holds data —
// `Query.fetch` guards that branch on `state.data !== undefined` and otherwise
// hands back the request already in flight:
//
//     if (this.state.data !== undefined && fetchOptions?.cancelRefetch) {
//       this.cancel({ silent: true })
//     } else if (this.#retryer) {
//       return this.#retryer.promise      // ← the pre-change request
//     }
//
// That branch exists to dedupe concurrent mounts, not to carry freshness. So a
// change that lands during a query's FIRST load is answered by the pre-change
// response, which resolves successfully and clears `isInvalidated`; with
// `staleTime: Infinity` and no refetch on focus, nothing asks again. Cancelling
// first makes a refresh behave the same whether or not the query has loaded.
//
// Every inbox cache is refreshed through here — both lists and the unread
// summary. They are rendered side by side (the badge next to the rows it
// counts), so a hole in either one shows up as the two disagreeing (MUL-6967).
async function refreshInboxQuery(qc: QueryClient, queryKey: QueryKey) {
  await refreshInboxQueries(qc, { queryKey });
}

async function refreshInboxQueries(qc: QueryClient, filters: QueryFilters) {
  // Causes are not followed across an `await`; carry them to the refetch.
  const causes = holdSyncCauses();
  await qc.cancelQueries(filters);
  await runWithSyncCauses(causes, () => qc.invalidateQueries(filters));
}

export async function onInboxNew(
  qc: QueryClient,
  wsId: string,
  item: InboxItem,
) {
  // Refetch instead of writing the row: the event carries no issue title,
  // assignee or labels, which the list shows and filters on.
  //
  // Both lists: a new notification on an ARCHIVED issue puts that issue back in
  // the main inbox, which means it must also leave the archived list. The
  // server owns that split (ListArchivedInboxItems excludes issues with an
  // active row), so refetching both is what keeps them mutually exclusive.
  //
  // The 1.0 sidebar keeps the main list mounted in every window, so the
  // refetch is coalesced: at most one round per second, none while hidden. The
  // lists are marked stale at once, so one opened meanwhile loads fresh.
  const lists = inboxQueriesExceptSnoozed(wsId);
  void qc.invalidateQueries({ ...lists, refetchType: "none" });
  markForCoalescedRefresh(qc, wsId, [lists]);
  // A row that joins a snooze arrives as `inbox:snoozed`, never as this event.
  // So the snoozed list changes only when the row ended a snooze on its issue,
  // which takes that issue off the list.
  if (item.issue_id && snoozedListMayHold(qc, wsId, item.issue_id)) {
    await onInboxSnoozedInvalidate(qc, wsId);
  }
}

// An issue event only patches known rows; it cannot fulfill a pending inbox
// refresh. setQueryData clears isInvalidated even when the updater returns the
// same array. Preserve it so an inactive list still refetches on its next mount
// (MUL-7286). Do not restart an active fetch or introduce a fetch per issue event.
function patchInboxLists(
  qc: QueryClient,
  wsId: string,
  patch: (items: InboxItem[]) => InboxItem[],
) {
  for (const queryKey of [inboxKeys.list(wsId), ...qc.getQueryCache().findAll({ queryKey: inboxKeys.archived(wsId) }).map((query) => query.queryKey)]) {
    const invalidated = qc.getQueryState(queryKey)?.isInvalidated === true;
    qc.setQueryData<ArchivedInboxCache>(queryKey, (old) => {
      if (!old) return undefined;
      const next = mapArchivedInboxCache(old, patch);
      return next === old ? undefined : next;
    });
    if (invalidated) {
      void qc.invalidateQueries({ queryKey, exact: true, refetchType: "none" });
    }
  }
}

/** Issue fields inbox rows mirror for display and filtering. */
export interface InboxIssueProjectionPatch {
  status?: IssueStatus;
  priority?: IssuePriority;
  project_id?: string | null;
  assignee_type?: IssueAssigneeType | null;
  assignee_id?: string | null;
  due_date?: string | null;
  label_ids?: string[];
  title?: string;
}

export function patchInboxIssueProjection(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  patch: InboxIssueProjectionPatch,
) {
  const project = (old: InboxItem[]) => {
    let changed = false;
    const next = old.map((item) => {
      if (item.issue_id !== issueId) return item;
      changed = true;
      // Do not manufacture a projection on data returned by an older
      // backend. Capability detection relies on `undefined` continuing to
      // mean "this endpoint version does not provide the field".
      const hasIssueFields = item.issue_label_ids !== undefined;
      return {
        ...item,
        ...(patch.status !== undefined
          ? { issue_status: patch.status }
          : {}),
        ...(patch.priority !== undefined && item.issue_priority !== undefined
          ? { issue_priority: patch.priority }
          : {}),
        ...(hasIssueFields && patch.project_id !== undefined
          ? { issue_project_id: patch.project_id }
          : {}),
        ...(hasIssueFields && patch.assignee_type !== undefined
          ? { issue_assignee_type: patch.assignee_type }
          : {}),
        ...(hasIssueFields && patch.assignee_id !== undefined
          ? { issue_assignee_id: patch.assignee_id }
          : {}),
        ...(hasIssueFields && patch.due_date !== undefined
          ? { issue_due_date: patch.due_date }
          : {}),
        ...(hasIssueFields && patch.label_ids !== undefined
          ? { issue_label_ids: patch.label_ids }
          : {}),
        ...(patch.title !== undefined ? { issue_title: patch.title } : {}),
      };
    });
    return changed ? next : old;
  };
  // Archived rows expose the same issue fields and filter controls.
  patchInboxLists(qc, wsId, project);
}

export function patchInboxIssueStatus(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  status: IssueStatus,
) {
  patchInboxIssueProjection(qc, wsId, issueId, { status });
}

export function onInboxIssueStatusChanged(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  status: IssueStatus,
) {
  // The issue cache coordinator owns membership invalidation after commit.
  patchInboxIssueStatus(qc, wsId, issueId, status);
}

// Mirrors the DB-level ON DELETE CASCADE on inbox_item.issue_id: when an issue
// is deleted, all inbox items that referenced it are gone server-side, so drop
// them from the cache too — from the archived list as well, which holds rows
// for the same issues.
//
// Dropping unread rows changes the unread badge, which reads the server-side
// summary rather than these lists, so the summary is refreshed here too. It
// has to happen inside this updater and not at the call site: deletion is an
// `issue:*` event, so no `inbox:*` handler runs to pick it up, and the summary
// query is `staleTime: Infinity`, re-read only once invalidated — nothing else
// would ever correct it, leaving the badge stuck above an empty inbox (MUL-6967).
export async function onInboxIssueDeleted(
  qc: QueryClient,
  wsId: string,
  issueId: string,
) {
  patchInboxLists(qc, wsId, (items) =>
    items.filter((i) => i.issue_id !== issueId),
  );
  // A row kept in place for the open issue must not bring a deleted issue back.
  useInboxSelectionStore.getState().forgetRows(wsId, [issueId]);
  await Promise.all([
    onInboxSummaryInvalidate(qc),
    refreshInboxQuery(qc, inboxKeys.pages(wsId)),
    refreshInboxQuery(qc, inboxKeys.lookup(wsId)),
    refreshInboxQuery(qc, inboxKeys.facets(wsId)),
  ]);
}

// The delete mutations' own inbox cleanup. The deleting client cannot count
// on its `issue:deleted` echo arriving (a proxied deployment can drop the
// socket silently), and the inbox list it loaded before the delete keeps rows
// whose issue no longer exists — clicking one routes to a 404. Mirrors
// `onInboxIssueDeleted`'s DB-cascade prune for a batch, plus the mutation
// write discipline the update mutations already follow: a list response that
// was on the wire before the delete lands on top of the prune and
// resurrects the rows, so the lists are cancelled first and owed a re-read
// when that interrupted a request (see `cancelInboxLists`).
export async function onInboxIssuesDeleted(
  qc: QueryClient,
  wsId: string,
  issueIds: string[],
) {
  if (issueIds.length === 0) return;
  const interrupted = cancelInboxLists(qc, wsId);
  const deleted = new Set(issueIds);
  patchInboxLists(qc, wsId, (items) => {
    const next = items.filter((i) => i.issue_id === null || !deleted.has(i.issue_id));
    return next.length === items.length ? items : next;
  });
  useInboxSelectionStore.getState().forgetRows(wsId, issueIds);
  const refreshes: Promise<unknown>[] = [
    onInboxSummaryInvalidate(qc),
    refreshInboxQuery(qc, inboxKeys.pages(wsId)),
    refreshInboxQuery(qc, inboxKeys.lookup(wsId)),
    refreshInboxQuery(qc, inboxKeys.facets(wsId)),
  ];
  if (interrupted) refreshes.push(onInboxInvalidate(qc, wsId));
  await Promise.all(refreshes);
}

// An issue field the archive filters and counts on changed. Loaded rows are
// patched in place, but which groups match and the facet counts are decided
// by the server: an issue that newly matches a filter would never appear, and
// with `staleTime: Infinity` an empty result would stay empty. Marked
// synchronously so an archive that is not mounted re-reads on its next visit.
export async function refreshArchivedInboxMatches(qc: QueryClient, wsId: string) {
  const keys = [inboxKeys.pages(wsId), inboxKeys.lookup(wsId), inboxKeys.facets(wsId)];
  for (const queryKey of keys) void qc.invalidateQueries({ queryKey, refetchType: "none" });
  await Promise.all(keys.map((queryKey) => refreshInboxQuery(qc, queryKey)));
}

// Whether a request for either inbox list is out (paused ones included).
export function isInboxListRequestInFlight(
  qc: QueryClient,
  wsId: string,
): boolean {
  return qc
    .getQueryCache()
    .findAll({ queryKey: inboxKeys.all(wsId) })
    .some((query) => query.state.fetchStatus !== "idle");
}

// An optimistic issue write patches the status / priority on inbox rows, so it
// first cancels the lists' in-flight requests: a response read before the write
// would land on top of the patch. Returns whether a request was interrupted.
//
// The interrupted request may be the only one carrying a server change (an
// `inbox:new`, a reconnect), and nothing asks again. The cancel can also drop
// the invalidation mark: TanStack reverts to its pre-fetch snapshot, and a
// `setQueryData` during the fetch overwrites that snapshot with a
// non-invalidated state. So a write that interrupted a request owes the lists
// a re-read once the writes settle (MUL-7286). Writes that interrupt nothing
// stay request-free.
export function cancelInboxLists(qc: QueryClient, wsId: string): boolean {
  const interrupted = isInboxListRequestInFlight(qc, wsId);
  void qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
  return interrupted;
}

// THE entry point for refreshing the workspace's inbox lists — main and
// archived — at once. Every inbox event can move an item across that boundary
// (archive, unarchive, or a new notification reviving an archived issue), and
// the split is decided server-side, so the two are always refreshed together.
// `inbox:new` coalesces its refresh instead (`onInboxNew`); this client's writes
// and the other inbox events debounce theirs (`scheduleInboxRefresh`).
//
// Cancels first, like the summary refresh below, and for the same reason: the
// Inbox page is the only observer that fetches the list, so its first visit
// downloads a large, unbounded list while notifications keep arriving. After
// that the cache outlives the page — tab titles hold disabled observers on it
// (`useTabPresentation`) — so a return reuses it and refetches only while it
// is still marked invalidated.
export async function onInboxInvalidate(qc: QueryClient, wsId: string) {
  await refreshInboxQuery(qc, inboxKeys.all(wsId));
}

// The snoozed list (`snoozedInboxOptions`) stays mounted for the whole
// workspace session (`useInboxSnoozeWake`), so every refresh that reaches it
// is a request. It carries no read state and changes only with a snooze, an
// unsnooze, or a row leaving or waking a snoozed issue. Reads and new
// notifications, most inbox events, refresh the lists without it; reconnect,
// snooze wake and every other caller of `onInboxInvalidate` still refresh it.

/**
 * Every workspace inbox query but the snoozed list. Also what to cancel ahead
 * of an optimistic patch that leaves the snoozed list alone: a refresh that
 * skips it could not make up for a cancelled request.
 */
export function inboxQueriesExceptSnoozed(wsId: string): QueryFilters {
  const snoozedKey = inboxKeys.snoozed(wsId);
  return {
    queryKey: inboxKeys.all(wsId),
    predicate: (query) => !partialMatchKey(query.queryKey, snoozedKey),
  };
}

/** `onInboxInvalidate` without the snoozed list. */
export async function onInboxListsInvalidate(qc: QueryClient, wsId: string) {
  await refreshInboxQueries(qc, inboxQueriesExceptSnoozed(wsId));
}

export async function onInboxSnoozedInvalidate(qc: QueryClient, wsId: string) {
  await refreshInboxQuery(qc, inboxKeys.snoozed(wsId));
}

export const INBOX_REFRESH_DEBOUNCE_MS = 100;

interface PendingInboxRefresh {
  timer?: ReturnType<typeof setTimeout>;
  /** Workspace -> whether its snoozed list is due as well. */
  workspaces: Map<string, boolean>;
  causes: SyncCauses;
}

const pendingInboxRefreshes = new WeakMap<QueryClient, PendingInboxRefresh>();

/**
 * Debounced refresh of a workspace's inbox lists and the unread summary, shared
 * by this client's inbox writes and the inbox events. A write's own event
 * arrives within a few ms of its response, so the two cost one round of
 * requests instead of two (MUL-12320). The write still asks for itself: its
 * event never comes when the socket is down, and guests have no socket.
 *
 * Requests add up until the timer fires: one without the snoozed list never
 * takes it away from an earlier one, and each keeps the workspace it was made
 * for. Everything due is marked stale at once, so a list opened meanwhile loads
 * fresh. Without a workspace, only the account-level summary is refreshed.
 *
 * Not `markForCoalescedRefresh`: that waits a second and holds back while the
 * page is hidden, where the desktop dock badge still has to follow.
 */
export function scheduleInboxRefresh(
  qc: QueryClient,
  wsId: string | null,
  { snoozed = false }: { snoozed?: boolean } = {},
) {
  const pending: PendingInboxRefresh = pendingInboxRefreshes.get(qc) ?? { workspaces: new Map(), causes: [] };
  pendingInboxRefreshes.set(qc, pending);
  if (wsId) {
    pending.workspaces.set(wsId, snoozed || pending.workspaces.get(wsId) === true);
    const lists = snoozed ? { queryKey: inboxKeys.all(wsId) } : inboxQueriesExceptSnoozed(wsId);
    void qc.invalidateQueries({ ...lists, refetchType: "none" });
  }
  void qc.invalidateQueries({ queryKey: inboxKeys.unreadSummary(), refetchType: "none" });
  pending.causes = holdSyncCauses(pending.causes);
  clearTimeout(pending.timer);
  pending.timer = setTimeout(() => {
    pendingInboxRefreshes.delete(qc);
    runWithSyncCauses(pending.causes, () => {
      for (const [id, withSnoozed] of pending.workspaces) {
        void (withSnoozed ? onInboxInvalidate(qc, id) : onInboxListsInvalidate(qc, id));
      }
      void onInboxSummaryInvalidate(qc);
    });
  }, INBOX_REFRESH_DEBOUNCE_MS);
}

/**
 * Whether an inbox event that reaches the generic `inbox` refresh can change
 * the snoozed list. `inbox:new` has its own handler (`onInboxNew`).
 *
 * - Reads never do: the list carries no read state. A snooze or unsnooze is
 *   repeated as an empty `inbox:batch-read` for older clients, but always
 *   sends its own `inbox:snoozed` / `inbox:unsnoozed` too.
 * - Archive, unarchive and delete change it only through an issue already on
 *   it: archiving ends a snooze, so nothing restored comes back snoozed. When
 *   the event names no issue (a delete, most batch archives), any entry may
 *   be the one, so an empty list is the only safe skip.
 * - Snooze, unsnooze and anything unknown refresh it.
 */
export function inboxEventChangesSnoozed(
  qc: QueryClient,
  wsId: string,
  type: string,
  payload: unknown,
): boolean {
  switch (type) {
    case "inbox:read":
    case "inbox:unread":
    case "inbox:batch-read":
      return false;
    case "inbox:archived":
    case "inbox:unarchived":
    case "inbox:deleted":
    case "inbox:batch-archived": {
      const issueId = (payload as { issue_id?: unknown } | null)?.issue_id;
      return snoozedListMayHold(qc, wsId, typeof issueId === "string" && issueId ? issueId : null);
    }
    default:
      return true;
  }
}

// THE entry point for refreshing the cross-workspace unread summary — the
// workspace-switcher dot and the Inbox unread badge. Every writer goes through
// here: inbox mutations, inbox events, issue deletion, and reconnect. The
// summary spans every workspace, so it is refreshed on ANY inbox event
// regardless of which workspace the event came from — including read/archive
// events from a workspace other than the active one, which the workspace-
// scoped list refresh cannot reach. Cancels first; see `refreshInboxQuery`.
function countActiveUnreadGroups(items: InboxItem[]): number {
  if (items.length === 0) return 0;
  return deduplicateInboxItems(items).filter((item) => item.read !== true).length;
}

function patchUnreadSummaryDelta(
  qc: QueryClient,
  wsId: string,
  delta: number,
) {
  if (delta === 0) return;
  const summaryKey = inboxKeys.unreadSummary();
  const invalidated = qc.getQueryState(summaryKey)?.isInvalidated === true;
  qc.setQueryData<InboxWorkspaceUnread[]>(summaryKey, (prevSummary) => {
    if (!prevSummary) return undefined;
    const existing = prevSummary.find((entry) => entry.workspace_id === wsId);
    const current = existing?.count ?? 0;
    const clamped = Math.max(0, current + delta);
    if (clamped === 0) {
      return existing ? prevSummary.filter((entry) => entry.workspace_id !== wsId) : prevSummary;
    }
    if (existing) {
      if (existing.count === clamped) return prevSummary;
      return prevSummary.map((entry) =>
        entry.workspace_id === wsId ? { ...entry, count: clamped } : entry,
      );
    }
    return [...prevSummary, { workspace_id: wsId, count: clamped }];
  });
  if (invalidated) {
    void qc.invalidateQueries({ queryKey: summaryKey, exact: true, refetchType: "none" });
  }
}

const CLOSED_QUESTION_GUARD_TTL_MS = 30_000;

export type QuestionClosure = "answered" | "dismissed" | "dismissedByMe";
type ClosedQuestions = Map<string, { expiresAt: number; outcome: QuestionClosure }>;

interface ClosedQuestionGuardState {
  byWorkspace: Map<string, ClosedQuestions>;
  reconciling: boolean;
}

const closedQuestionGuardByClient = new WeakMap<QueryClient, ClosedQuestionGuardState>();

function closedQuestionKey(issueId: string, questionCommentId: string): string {
  return `${issueId}:${questionCommentId}`;
}

function pruneClosedQuestionsForWorkspace(
  state: ClosedQuestionGuardState,
  wsId: string,
  now = Date.now(),
): ClosedQuestions | undefined {
  const wsMap = state.byWorkspace.get(wsId);
  if (!wsMap) return undefined;
  for (const [key, { expiresAt }] of wsMap) {
    if (expiresAt <= now) wsMap.delete(key);
  }
  if (wsMap.size === 0) {
    state.byWorkspace.delete(wsId);
    return undefined;
  }
  return wsMap;
}

// Only rewrite stale open reminders. An authoritative follow-up row may have
// since been marked unread, archived or restored by its recipient.
function applyClosedQuestions(items: InboxItem[], wsMap: ClosedQuestions): InboxItem[] {
  let changed = false;
  const next = items.map((item): InboxItem => {
    if (item.archived || item.type !== "agent_question" || !item.issue_id || !item.details?.comment_id) return item;
    const entry = wsMap.get(closedQuestionKey(item.issue_id, item.details.comment_id));
    if (!entry) return item;
    changed = true;
    if (entry.outcome === "answered") return { ...item, archived: true };
    return { ...item, type: "question_follow_up", read: item.read || entry.outcome === "dismissedByMe" };
  });
  return changed ? next : items;
}

function ensureClosedQuestionGuard(qc: QueryClient): ClosedQuestionGuardState {
  let state = closedQuestionGuardByClient.get(qc);
  if (state) return state;
  state = {
    byWorkspace: new Map(),
    reconciling: false,
  };
  closedQuestionGuardByClient.set(qc, state);
  const guard = state;

  // Guard active inbox list fetches against stale read-replica snapshots (or
  // older servers) resurrecting a question this client already knows is
  // answered or dismissed.
  //
  // The unread summary is deliberately not reconciled against the list: the two
  // are separate snapshots, so a gap between them can just as well be another
  // issue's new notification. `refreshInboxFromPrimary` re-reads it instead.
  qc.getQueryCache().subscribe((event) => {
    if (guard.reconciling || guard.byWorkspace.size === 0) return;
    if (
      event.type !== "updated" ||
      event.action.type !== "success" ||
      event.action.manual
    ) {
      return;
    }
    const queryKey = event.query.queryKey;
    if (
      queryKey.length !== 3 ||
      queryKey[0] !== "inbox" ||
      typeof queryKey[1] !== "string" ||
      queryKey[2] !== "list"
    ) {
      return;
    }
    const wsId = queryKey[1];
    const wsMap = pruneClosedQuestionsForWorkspace(guard, wsId);
    if (!wsMap) return;
    const items = event.query.state.data as InboxItem[] | undefined;
    if (!Array.isArray(items)) return;
    const next = applyClosedQuestions(items, wsMap);
    if (next === items) return;
    guard.reconciling = true;
    try {
      const invalidated = event.query.state.isInvalidated === true;
      qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), next);
      if (invalidated) {
        void qc.invalidateQueries({ queryKey: inboxKeys.list(wsId), exact: true, refetchType: "none" });
      }
    } finally {
      guard.reconciling = false;
    }
  });

  return guard;
}

/**
 * Re-reads the inbox lists and the unread summary from the primary after a
 * question closed or reopened. Cancels requests already out, which may predate
 * the change. A client that only heard about the close needs it as well: its
 * local unread delta can land on a summary that already counted the change.
 */
export async function refreshInboxFromPrimary(qc: QueryClient, wsId: string) {
  markInboxReadFresh(qc, wsId);
  await Promise.all([onInboxListsInvalidate(qc, wsId), onInboxSummaryInvalidate(qc)]);
}

/**
 * Clears the closed-question stale-refetch guard when an answered question is
 * reopened (e.g. its answer comment is deleted) and switches subsequent inbox
 * reads to primary consistency so the restored reminder is visible right away.
 * Does not refetch: `comment:updated` reports an open question on any edit of
 * it, and a real reopen is followed by its own `inbox:unarchived`. The client
 * that caused the reopen calls `refreshInboxFromPrimary`.
 */
export function onInboxQuestionReopened(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  questionCommentId: string,
): void {
  if (!wsId || !issueId || !questionCommentId) return;
  markInboxReadFresh(qc, wsId);
  const guard = closedQuestionGuardByClient.get(qc);
  const wsMap = guard?.byWorkspace.get(wsId);
  if (!wsMap) return;
  wsMap.delete(closedQuestionKey(issueId, questionCommentId));
  if (wsMap.size === 0) {
    guard?.byWorkspace.delete(wsId);
  }
}

/**
 * An answer retires the request. A dismissal leaves a personal action, read
 * only for the dismisser. The primary refresh confirms each recipient's state
 * and unread count, including when another client closed the card.
 */
export function onInboxQuestionClosed(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  questionCommentId: string,
  outcome: QuestionClosure = "answered",
): boolean {
  if (!wsId || !issueId || !questionCommentId) return false;
  markInboxReadFresh(qc, wsId);
  const guard = ensureClosedQuestionGuard(qc);
  const wsMap: ClosedQuestions = pruneClosedQuestionsForWorkspace(guard, wsId) ?? new Map();
  const key = closedQuestionKey(issueId, questionCommentId);
  // A broadcast (including a later pin) carries no personal read state.
  if (outcome === "dismissed" && wsMap.get(key)?.outcome === "dismissedByMe") return false;
  wsMap.set(key, { outcome, expiresAt: Date.now() + CLOSED_QUESTION_GUARD_TTL_MS });
  guard.byWorkspace.set(wsId, wsMap);
  const listKey = inboxKeys.list(wsId);
  const prev = qc.getQueryData<InboxItem[]>(listKey);
  if (!prev) return false;
  const next = applyClosedQuestions(prev, wsMap);
  if (next === prev) return false;
  const invalidated = qc.getQueryState(listKey)?.isInvalidated === true;
  qc.setQueryData<InboxItem[]>(listKey, next);
  if (invalidated) {
    void qc.invalidateQueries({ queryKey: listKey, exact: true, refetchType: "none" });
  }
  patchUnreadSummaryDelta(
    qc,
    wsId,
    countActiveUnreadGroups(next) - countActiveUnreadGroups(prev),
  );
  return true;
}

export async function onInboxSummaryInvalidate(qc: QueryClient) {
  await refreshInboxQuery(qc, inboxKeys.unreadSummary());
}
