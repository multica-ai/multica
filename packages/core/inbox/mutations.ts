import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { api, errorCode } from "../api";
import { restoredFromArchive } from "./group";
import {
  deduplicateInboxItems,
  inboxKeys,
  mapArchivedInboxCache,
  patchArchivedInboxCaches,
  type ArchivedInboxCache,
} from "./queries";
import { isInboxItemSnoozed } from "./snooze";
import {
  inboxQueriesExceptSnoozed,
  scheduleInboxRefresh,
} from "./ws-updaters";
import { useWorkspaceId } from "../hooks";
import { buildIssueStatusCatalog, issueStatusKeys } from "../issue-statuses/queries";
import {
  applyIssueChange,
  invalidateIssueDerivatives,
  invalidateStaleListKeys,
  rollbackIssueChange,
} from "../issues/cache-coordinator";
import type { QueryKey } from "@tanstack/react-query";
import { issueKeys } from "../issues/queries";
import { normalizeStatusPatch } from "../issues/status-category";
import { refreshSubscribedIssues } from "../issues/subscribed";
import { issueChangedDims } from "../issues/surface/membership";
import { revertSingleIssue } from "../issues/undo";
import type {
  InboxItem,
  InboxWorkspaceUnread,
  Issue,
  IssueStatus,
  IssueStatusEntry,
  SnoozedInboxIssue,
} from "../types";

/**
 * Refresh workspace inbox lists and the account-level unread summary after a
 * confirmed write. Shares realtime's debounced refresh, so the write and its own
 * event refetch once.
 *
 * Mutations may optimistically patch both inbox rows and the unread badge delta
 * from cached active groups, rolling back on error, while `onSettled`
 * reconciles with authoritative server state. Only a read that changed neither
 * the caches nor the server skips that.
 * Do not hold the completed mutation open while the refresh runs.
 */
function refreshInboxAfterWrite(qc: QueryClient, wsId: string) {
  cancelOutdatedInboxReads(qc, wsId);
  scheduleInboxRefresh(qc, wsId, { snoozed: true });
}

/**
 * {@link refreshInboxAfterWrite} for a read or unread: the snoozed list carries
 * no read state, so it is left alone. Pair with cancelling
 * `inboxQueriesExceptSnoozed`, so its request is never cut off either.
 */
function refreshInboxAfterRead(qc: QueryClient, wsId: string) {
  cancelOutdatedInboxReads(qc, wsId);
  scheduleInboxRefresh(qc, wsId);
}

/**
 * A list or summary read still out when a write settles may predate it, and
 * would undo the optimistic patch until the debounced refetch lands. A first
 * load is left alone: it has no patch to undo, and shows something sooner.
 */
function cancelOutdatedInboxReads(qc: QueryClient, wsId: string) {
  for (const queryKey of [inboxKeys.list(wsId), inboxKeys.unreadSummary()]) {
    void qc.cancelQueries({ queryKey, exact: true, predicate: (query) => query.state.data !== undefined });
  }
}

function countActiveUnreadGroups(items: InboxItem[] | undefined): number {
  if (!items || items.length === 0) return 0;
  return deduplicateInboxItems(items).filter((item) => item.read !== true).length;
}

function computeUnreadDelta(
  prevList: InboxItem[] | undefined,
  nextList: InboxItem[] | undefined,
): number {
  if (!prevList || !nextList) return 0;
  return countActiveUnreadGroups(nextList) - countActiveUnreadGroups(prevList);
}

function applyUnreadSummaryCount(
  summary: InboxWorkspaceUnread[],
  wsId: string,
  nextCount: number,
): InboxWorkspaceUnread[] {
  const clamped = Math.max(0, nextCount);
  const existing = summary.find((entry) => entry.workspace_id === wsId);
  if (clamped === 0) {
    return existing ? summary.filter((entry) => entry.workspace_id !== wsId) : summary;
  }
  if (existing) {
    if (existing.count === clamped) return summary;
    return summary.map((entry) =>
      entry.workspace_id === wsId ? { ...entry, count: clamped } : entry,
    );
  }
  return [...summary, { workspace_id: wsId, count: clamped }];
}

function patchUnreadSummaryByDelta(
  qc: QueryClient,
  wsId: string,
  delta: number,
): InboxWorkspaceUnread[] | undefined {
  if (delta === 0) return undefined;
  void qc.cancelQueries({ queryKey: inboxKeys.unreadSummary() });
  const prevSummary = qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary());
  if (!prevSummary) return undefined;
  const current = prevSummary.find((entry) => entry.workspace_id === wsId)?.count ?? 0;
  qc.setQueryData<InboxWorkspaceUnread[]>(
    inboxKeys.unreadSummary(),
    applyUnreadSummaryCount(prevSummary, wsId, current + delta),
  );
  return prevSummary;
}

function patchUnreadSummaryZero(
  qc: QueryClient,
  wsId: string,
): InboxWorkspaceUnread[] | undefined {
  void qc.cancelQueries({ queryKey: inboxKeys.unreadSummary() });
  const prevSummary = qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary());
  if (!prevSummary) return undefined;
  qc.setQueryData<InboxWorkspaceUnread[]>(
    inboxKeys.unreadSummary(),
    applyUnreadSummaryCount(prevSummary, wsId, 0),
  );
  return prevSummary;
}

function restoreUnreadSummary(
  qc: QueryClient,
  prevSummary: InboxWorkspaceUnread[] | undefined,
) {
  if (prevSummary !== undefined) {
    qc.setQueryData(inboxKeys.unreadSummary(), prevSummary);
  }
}

function isTerminalIssueStatus(qc: QueryClient, wsId: string, status: string | null | undefined): boolean {
  if (!status) return false;
  const raw = qc.getQueryData<{ statuses: IssueStatusEntry[] } | IssueStatusEntry[]>(
    issueStatusKeys.list(wsId),
  );
  const entries = Array.isArray(raw) ? raw : raw?.statuses;
  const catalog = buildIssueStatusCatalog(entries);
  const category = catalog.categoryOf(status);
  return category === "done" || category === "closed";
}

/** Every loaded inbox row: the active list first, then the archived caches. */
function cachedInboxItems(qc: QueryClient, wsId: string): InboxItem[] {
  const active = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId)) ?? [];
  const archived = qc
    .getQueriesData<ArchivedInboxCache>({ queryKey: inboxKeys.archived(wsId) })
    .flatMap(([, data]) => {
      if (!data) return [];
      if (Array.isArray(data)) return data;
      return "pages" in data ? data.pages.flatMap((page) => page.items) : data.items;
    });
  return [...active, ...archived];
}

/** The issue an inbox item belongs to, looked up in the active and archived caches. */
function cachedInboxIssueId(qc: QueryClient, wsId: string, id: string): string | null {
  return cachedInboxItems(qc, wsId).find((item) => item.id === id)?.issue_id ?? null;
}

/**
 * Read an inbox item. The server also reads every other unread active item on
 * its issue (MUL-8618): selecting a row opens the whole issue, so an
 * assignment under a later comment is read with it instead of staying unread
 * out of sight. The optimistic patch mirrors that set.
 *
 * Opening a row that is already read still sends the write, because an unread
 * row may exist that is not loaded. When no loaded row was unread and the
 * server read none either, the caches already match and nothing is refetched.
 * A patched cache is always refetched: a zero count then means it was wrong.
 */
export function useMarkInboxRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.markInboxRead(id),
    onMutate: async (id) => {
      const issueId = cachedInboxIssueId(qc, wsId, id);
      const inScope = (item: InboxItem) =>
        item.id === id || (issueId != null && item.issue_id === issueId && !item.archived);
      // With nothing to patch, leave the queries alone. Cancelling a request or
      // rewriting a cache (which clears its invalidation mark) loses a pending
      // refresh, and a zero count means no refetch follows to make up for it.
      if (!cachedInboxItems(qc, wsId).some((item) => inScope(item) && !item.read)) return undefined;
      await qc.cancelQueries(inboxQueriesExceptSnoozed(wsId));
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const markRead = (old: InboxItem[] | undefined) =>
        old?.map((item) => (inScope(item) ? { ...item, read: true } : item));
      const nextList = markRead(prev);
      if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      // Opening a notification from the archived sub-view marks it read too —
      // patch that cache as well, or its unread dot would sit there until the
      // next refetch.
      const prevArchived = patchArchivedInboxCaches(qc, wsId, (items) => markRead(items) ?? items);
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevArchived, prevSummary };
    },
    onError: (_err, _id, ctx) => {
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      for (const [key, data] of ctx?.prevArchived ?? []) qc.setQueryData(key, data);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: (result, _err, _id, ctx) => {
      if (result?.count === 0 && !ctx) return;
      refreshInboxAfterRead(qc, wsId);
    },
  });
}

/**
 * Read every unread notification on one issue: what viewing the issue outside
 * the inbox does (MUL-8588). The caller passes the workspace id it already
 * holds.
 *
 * Not optimistic. Outside the inbox the list is usually not loaded, and only
 * the server knows which of the issue's rows are unread. The caches refresh
 * unless the server reports that no row changed, so opening an issue with
 * nothing unread costs no inbox refetch. A response without a count is treated
 * as a change: skipping the refresh then could leave the badge stale.
 */
export function useMarkIssueInboxRead(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (issueId: string) => api.markIssueInboxRead(issueId),
    onSuccess: (result) => {
      if (result.count !== 0) refreshInboxAfterRead(qc, wsId);
    },
  });
}

export function useRetrySourceContextQuickCreate() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (taskId: string) => api.retrySourceContextQuickCreate(taskId),
    onSettled: () => {
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

/**
 * Flip a notification back to unread — the inverse of {@link useMarkInboxRead}.
 *
 * Same optimistic shape as marking read (predictable outcome, no navigation,
 * trivial rollback), and it patches BOTH caches for the same reason: an item
 * can be actioned from either list, and leaving the other one stale would show
 * two different read states for one notification after a view switch.
 *
 * The rows flip at once; the badge follows on settle — see
 * {@link refreshInboxAfterWrite} for why it is not patched locally.
 */
export function useMarkInboxUnread() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.markInboxUnread(id),
    onMutate: async (id) => {
      await qc.cancelQueries(inboxQueriesExceptSnoozed(wsId));
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const markUnread = (old: InboxItem[] | undefined) =>
        old?.map((item) => (item.id === id ? { ...item, read: false } : item));
      const nextList = markUnread(prev);
      if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      const prevArchived = patchArchivedInboxCaches(qc, wsId, (items) => markUnread(items) ?? items);
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevArchived, prevSummary };
    },
    onError: (_err, _id, ctx) => {
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      for (const [key, data] of ctx?.prevArchived ?? []) qc.setQueryData(key, data);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: () => {
      // The switcher dot must light again when the workspace goes back to
      // having unread items — that count lives on the server.
      refreshInboxAfterRead(qc, wsId);
    },
  });
}

export function useArchiveInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.archiveInbox(id),
    onMutate: async (id) => {
      await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      // Archive all items for the same issue (same behavior as store)
      const target = prev?.find((i) => i.id === id);
      const issueId = target?.issue_id;
      const nextList = prev?.map((item) =>
        item.id === id || (issueId && item.issue_id === issueId)
          ? { ...item, archived: true }
          : item,
      );
      if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSummary };
    },
    onError: (_err, _id, ctx) => {
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: () => {
      // Both lists: the item just moved from the main inbox into the archive.
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

export function useDeleteInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.deleteInbox(id),
    // Deletion is not optimistic: keep the row and selection on failure.
    onSuccess: () => refreshInboxAfterWrite(qc, wsId),
  });
}

/**
 * Restore an archived notification to the main inbox.
 *
 * Not optimistic: a restore can bring nothing back (`restoredFromArchive`), and
 * the row may be the one the user is reading. Once confirmed, flipping
 * `archived` in the ARCHIVED cache makes the row leave that list without
 * waiting for its refetch (the dedup helper filters on it). The main list is
 * left to `onSettled` — its contents after a restore are the server's call
 * (which sibling rows come back, their read state, their order), so it is
 * invalidated rather than reconstructed client-side.
 */
export function useUnarchiveInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.unarchiveInbox(id),
    onSuccess: (result, id) => {
      if (!restoredFromArchive(result)) return;
      // Resolve the group once across every page and deep-link cache.
      let issueId: string | null | undefined;
      for (const [, data] of qc.getQueriesData<ArchivedInboxCache>({ queryKey: inboxKeys.archived(wsId) })) {
        if (data) mapArchivedInboxCache(data, (items) => {
          issueId ??= items.find((item) => item.id === id)?.issue_id;
          return items;
        });
      }
      patchArchivedInboxCaches(qc, wsId, (items) => items.map((item) =>
        item.id === id || (issueId && item.issue_id === issueId) ? { ...item, archived: false } : item));
    },
    onSettled: () => {
      // Both lists: the item moves from one to the other, and the unread badge
      // rises again when it was archived unread.
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

export type InboxUnsubscribeScope = "issue" | "subtree";

/** Subscription state changed for the viewer: re-read everything derived from it. */
function refreshAfterSubscriptionWrite(qc: QueryClient, wsId: string) {
  refreshInboxAfterWrite(qc, wsId);
  qc.invalidateQueries({ queryKey: issueKeys.subscribersAll() });
  void refreshSubscribedIssues(qc, wsId);
}

/**
 * Leave the issue an inbox item is about, then archive the item: the one-step
 * "stop telling me about this" for issues the viewer is only watching.
 *
 * Unsubscribes first so a failed unsubscribe never archives — an archived row
 * whose issue keeps notifying would read as the action having worked. The row
 * leaves the list optimistically, like a plain archive.
 */
export interface UnsubscribeArchiveVariables {
  id: string;
  issueId: string;
  scope: InboxUnsubscribeScope;
  /** Undo turn claimed at action initiation so late responses never hijack Z. */
  undoTurn?: number;
  /** Route to return to on Undo when the actioned row was open. */
  returnHref?: string;
}

/**
 * The callbacks are the mutation's own, not `mutate`'s: the surfaces that fire
 * this move on to the next notification at once, and per-call callbacks die
 * with the component that made the call, taking the confirmation and its Undo
 * (or the error) with them.
 */
export interface UnsubscribeArchiveCallbacks {
  onSuccess?: (variables: UnsubscribeArchiveVariables) => void;
  onError?: (error: Error, variables: UnsubscribeArchiveVariables) => void;
}

export function useUnsubscribeArchiveInbox(callbacks: UnsubscribeArchiveCallbacks = {}) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: async ({ id, issueId, scope }: UnsubscribeArchiveVariables) => {
      if (scope === "subtree") await api.unsubscribeFromIssueSubtree(issueId);
      else await api.unsubscribeFromIssue(issueId);
      await api.archiveInbox(id);
    },
    onMutate: async ({ issueId }) => {
      await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const nextList = prev?.map((item) =>
        item.issue_id === issueId ? { ...item, archived: true } : item,
      );
      if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSummary };
    },
    onSuccess: (_data, vars) => callbacks.onSuccess?.(vars),
    onError: (err, vars, ctx) => {
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      restoreUnreadSummary(qc, ctx?.prevSummary);
      callbacks.onError?.(err, vars);
    },
    onSettled: () => refreshAfterSubscriptionWrite(qc, wsId),
  });
}

/**
 * Undo for `useUnsubscribeArchiveInbox` with scope "issue": restore the
 * subscription as it was, then the item. A plain function rather than a hook,
 * because it runs from a toast that outlives the page that showed it.
 *
 * Restoring is not subscribing again: that would rewrite a commenter, delegated
 * or project-inherited subscription to manual, and the issue would start
 * delivering more than it did before the user left it.
 */
export async function undoUnsubscribeArchiveInbox(
  qc: QueryClient,
  wsId: string,
  { id, issueId }: { id: string; issueId: string },
): Promise<void> {
  try {
    await api.undoUnsubscribeFromIssue(issueId);
    await api.unarchiveInbox(id);
  } finally {
    refreshAfterSubscriptionWrite(qc, wsId);
  }
}

export interface MarkDoneArchiveVariables {
  /** Monotonic client action id for ordering, in-flight undo waiting, and dedup. */
  actionId?: number;
  /** The inbox item to archive. */
  id: string;
  /** The issue to mark as done. */
  issueId: string;
  /** Status before the write, captured so Undo restores it faithfully. */
  prevStatus: IssueStatus;
  /** Target terminal status key; defaults to built-in "done". */
  targetStatus?: IssueStatus;
  /** Route to return to on Undo when the actioned row was open. */
  returnHref?: string;
}

export interface MarkDoneArchiveCallbacks {
  onSuccess?: (variables: MarkDoneArchiveVariables, updatedIssue: Issue) => void;
  /**
   * Called when `updateIssue(done)` succeeded on the server, `archiveInbox`
   * failed, and the active inbox still contains the notification. The issue
   * remains reconciled to Done so the caller can offer status-only Undo.
   */
  onPartialFailure?: (error: unknown, variables: MarkDoneArchiveVariables, updatedIssue: Issue) => void;
  onError?: (error: unknown, variables: MarkDoneArchiveVariables) => void;
}

class MarkDoneArchivePhaseError extends Error {
  readonly causeError: unknown;
  readonly updatedIssue: Issue;
  constructor(causeError: unknown, updatedIssue: Issue) {
    super(causeError instanceof Error ? causeError.message : String(causeError));
    Object.setPrototypeOf(this, MarkDoneArchivePhaseError.prototype);
    this.causeError = causeError;
    this.updatedIssue = updatedIssue;
  }
}

function findParentIssueIdForChild(qc: QueryClient, wsId: string, issueId: string, ...candidates: (Issue | undefined)[]): string | null {
  for (const candidate of candidates) {
    if (candidate?.parent_issue_id) return candidate.parent_issue_id;
  }
  const childrenCaches = qc.getQueriesData<Issue[]>({
    queryKey: [...issueKeys.all(wsId), "children"],
  });
  for (const [key, data] of childrenCaches) {
    if (!data?.some((c) => c.id === issueId)) continue;
    const candidate = key[key.length - 1];
    if (typeof candidate === "string") return candidate;
  }
  return null;
}

function reconcileUpdatedIssue(
  qc: QueryClient,
  wsId: string,
  serverIssue: Issue,
  targetStatus: IssueStatus,
  parentId: string | null,
  staleKeys: readonly QueryKey[],
) {
  const { properties: _staleBag, ...reconcilable } = serverIssue;
  const reconcile = applyIssueChange(
    qc,
    wsId,
    serverIssue.id,
    reconcilable as typeof serverIssue,
    {
      changed: issueChangedDims({ status: targetStatus }, serverIssue),
      baseIssue: serverIssue,
      acceptCurrent: (current) =>
        current.revision === undefined ||
        (serverIssue.revision !== undefined && serverIssue.revision > current.revision),
    },
  );
  if (parentId) {
    qc.setQueryData<Issue[]>(
      issueKeys.children(wsId, parentId),
      (old) => old?.map((c) => (c.id === serverIssue.id ? { ...c, ...reconcilable } : c)),
    );
  }
  invalidateIssueDerivatives(qc, wsId, { statusOrProjectChanged: true });
  invalidateStaleListKeys(qc, [...staleKeys, ...reconcile.staleKeys]);
}

/**
 * Mark the issue an inbox notification is about as Done, then archive the
 * notification in one step.
 *
 * Updates the issue status FIRST so a failed status write (permission error,
 * network error, workflow rejection) never silently archives the notification.
 * Both the issue caches and the inbox list update optimistically; on partial
 * failure where the issue became Done but archiving failed, the issue update is
 * preserved while the inbox row rolls back so the user can see the real state.
 */
export function useMarkDoneArchiveInbox(callbacks: MarkDoneArchiveCallbacks = {}) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: async ({ id, issueId, targetStatus = "done" }: MarkDoneArchiveVariables) => {
      const updatedIssue = await api.updateIssue(issueId, { status: targetStatus });
      try {
        await api.archiveInbox(id);
      } catch (err) {
        // Under default auto_archive_completed preferences, updateIssue(done)
        // may have already archived the actor's notifications on the server.
        // Probe the authoritative active inbox list so we don't report a false
        // failure or drop Undo when the archive already committed.
        let archivedOnServer = false;
        try {
          const active = await api.listInbox();
          archivedOnServer = !active.some(
            (row) => !row.archived && (row.id === id || row.issue_id === issueId),
          );
        } catch {
          // Probe failed too — treat as status-only partial failure.
        }
        if (!archivedOnServer) {
          throw new MarkDoneArchivePhaseError(err, updatedIssue);
        }
      }
      return updatedIssue;
    },
    onMutate: async ({ issueId, targetStatus = "done" }) => {
      void qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      void qc.cancelQueries({ queryKey: issueKeys.list(wsId) });
      void qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) });
      void qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) });
      void qc.cancelQueries({ queryKey: issueKeys.tableAll(wsId) });

      const prevInbox = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const prevDetail = qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId));
      const patch = { status: targetStatus };
      const change = applyIssueChange(qc, wsId, issueId, patch, {
        changed: issueChangedDims(patch, prevDetail),
        baseIssue: prevDetail,
      });

      const parentId = findParentIssueIdForChild(qc, wsId, issueId, prevDetail, change.prevIssue);
      const prevChildren = parentId
        ? qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId))
        : undefined;
      if (parentId) {
        qc.setQueryData<Issue[]>(
          issueKeys.children(wsId, parentId),
          (old) => old?.map((c) => (c.id === issueId ? { ...c, ...normalizeStatusPatch(patch) } : c)),
        );
      }

      const afterStatusInbox = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const nextInbox = afterStatusInbox?.map((item) =>
        item.issue_id === issueId ? { ...item, archived: true } : item,
      );
      if (afterStatusInbox !== undefined) {
        qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextInbox);
      }
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prevInbox, nextInbox),
      );
      return { prevInbox, prevSummary, change, parentId, prevChildren, targetStatus };
    },
    onSuccess: (serverIssue, vars, ctx) => {
      if (ctx) {
        reconcileUpdatedIssue(
          qc,
          wsId,
          serverIssue,
          ctx.targetStatus,
          ctx.parentId,
          ctx.change.staleKeys,
        );
      }
      callbacks.onSuccess?.(vars, serverIssue);
    },
    onError: (err, vars, ctx) => {
      if (err instanceof MarkDoneArchivePhaseError) {
        // The issue status change committed on the server, only archiving failed:
        // keep the issue reconciled to Done and roll back only the inbox archive.
        if (ctx) {
          reconcileUpdatedIssue(
            qc,
            wsId,
            err.updatedIssue,
            ctx.targetStatus,
            ctx.parentId,
            ctx.change.staleKeys,
          );
          if (ctx.prevInbox !== undefined) {
            qc.setQueryData<InboxItem[]>(
              inboxKeys.list(wsId),
              ctx.prevInbox.map((item) =>
                item.issue_id === vars.issueId
                  ? { ...item, issue_status: err.updatedIssue.status }
                  : item,
              ),
            );
          }
          restoreUnreadSummary(qc, ctx.prevSummary);
        }
        if (callbacks.onPartialFailure) {
          callbacks.onPartialFailure(err.causeError, vars, err.updatedIssue);
        } else {
          callbacks.onError?.(err.causeError, vars);
        }
        return;
      }
      if (ctx) {
        rollbackIssueChange(qc, wsId, vars.issueId, ctx.change);
        if (ctx.parentId && ctx.prevChildren !== undefined) {
          qc.setQueryData(issueKeys.children(wsId, ctx.parentId), ctx.prevChildren);
        }
        if (ctx.prevInbox !== undefined) {
          qc.setQueryData(inboxKeys.list(wsId), ctx.prevInbox);
        }
        restoreUnreadSummary(qc, ctx.prevSummary);
      }
      callbacks.onError?.(err, vars);
    },
    onSettled: () => refreshInboxAfterWrite(qc, wsId),
  });
}

/**
 * Thrown by `undoMarkDoneArchiveInbox` when the issue status was successfully
 * reverted on the server (bumping its revision) and only `api.unarchiveInbox`
 * failed. Callers record that progress so a retry skips `revertSingleIssue`
 * and only calls `api.unarchiveInbox`, avoiding a false `revision_conflict`.
 */
export class MarkDoneUndoUnarchiveError extends Error {
  readonly causeError: unknown;
  constructor(causeError: unknown) {
    super(causeError instanceof Error ? causeError.message : "Failed to unarchive inbox item");
    this.name = "MarkDoneUndoUnarchiveError";
    this.causeError = causeError;
  }
}

/**
 * Undo for `useMarkDoneArchiveInbox`: revert the issue back to its previous
 * status (with `suppress_run: true` so undoing never spawns an agent run, and
 * `expected_revision` when known so newer edits elsewhere are never overwritten)
 * and restore the inbox notification when `unarchive` is true.
 * Pass `revertStatus: false` when retrying after a `MarkDoneUndoUnarchiveError`
 * where the status revert already succeeded.
 * Plain async function so it survives component unmounts when called from a
 * toast or the Inbox Zero screen.
 */
export async function undoMarkDoneArchiveInbox(
  qc: QueryClient,
  wsId: string,
  {
    id,
    issueId,
    prevStatus,
    expectedRevision,
    revertStatus = true,
    unarchive = true,
  }: {
    id: string;
    issueId: string;
    prevStatus: IssueStatus;
    expectedRevision?: number;
    revertStatus?: boolean;
    unarchive?: boolean;
  },
): Promise<void> {
  let statusReverted = !revertStatus;
  try {
    if (revertStatus) {
      await revertSingleIssue(qc, wsId, issueId, {
        status: prevStatus,
        ...(expectedRevision !== undefined && expectedRevision > 0
          ? { expected_revision: expectedRevision }
          : {}),
      });
      statusReverted = true;
    }
    if (unarchive) {
      await api.unarchiveInbox(id);
    }
  } catch (err) {
    if (statusReverted && revertStatus && unarchive) {
      throw new MarkDoneUndoUnarchiveError(err);
    }
    if (errorCode(err) === "revision_conflict") {
      void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    }
    throw err;
  } finally {
    refreshInboxAfterWrite(qc, wsId);
  }
}

export function useMarkAllInboxRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: () => api.markAllInboxRead(),
    onMutate: async () => {
      await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const now = Date.now();
      qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), (old) =>
        old?.map((item) =>
          !item.archived && !isInboxItemSnoozed(item, now)
            ? { ...item, read: true }
            : item,
        ),
      );
      const prevSummary = patchUnreadSummaryZero(qc, wsId);
      return { prev, prevSummary };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: () => {
      refreshInboxAfterRead(qc, wsId);
    },
  });
}

// The three batch-archive mutations below optimistically archive matching rows
// and update the workspace unread badge delta from cached active groups,
// rolling back snapshots on error and refreshing both lists + summary on settle.
export function useArchiveAllInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: () => api.archiveAllInbox(),
    onMutate: async () => {
      await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const now = Date.now();
      if (prev !== undefined) {
        qc.setQueryData<InboxItem[]>(
          inboxKeys.list(wsId),
          prev.map((item) =>
            !item.archived && !isInboxItemSnoozed(item, now)
              ? { ...item, archived: true }
              : item,
          ),
        );
      }
      const prevSummary = patchUnreadSummaryZero(qc, wsId);
      return { prev, prevSummary };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: () => {
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

export function useArchiveAllReadInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: () => api.archiveAllReadInbox(),
    onMutate: async () => {
      await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      if (prev !== undefined) {
        // Mirror SQL ArchiveAllReadInbox: archive every active row in groups
        // whose newest active non-snoozed notification is read; leave unread
        // and snoozed groups untouched.
        const readGroupKeys = new Set(
          deduplicateInboxItems(prev)
            .filter((row) => row.read === true)
            .map((row) => row.issue_id ?? row.id),
        );
        if (readGroupKeys.size > 0) {
          qc.setQueryData<InboxItem[]>(
            inboxKeys.list(wsId),
            prev.map((item) =>
              !item.archived && readGroupKeys.has(item.issue_id ?? item.id)
                ? { ...item, archived: true }
                : item,
            ),
          );
        }
      }
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
    },
    onSettled: () => {
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

export function useArchiveCompletedInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: () => api.archiveCompletedInbox(),
    onMutate: async () => {
      await qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const prevSnoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
      const archivedIssueIds = new Set<string>();
      const nextList = prev?.map((item) => {
        if (!item.archived && isTerminalIssueStatus(qc, wsId, item.issue_status)) {
          if (item.issue_id) archivedIssueIds.add(item.issue_id);
          return { ...item, archived: true, snoozed_until: null };
        }
        return item;
      });
      if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      if (prevSnoozed !== undefined) {
        const nextSnoozed = prevSnoozed.filter(
          (entry) =>
            !archivedIssueIds.has(entry.issue_id) &&
            !isTerminalIssueStatus(qc, wsId, entry.issue_status),
        );
        if (nextSnoozed.length !== prevSnoozed.length) {
          qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), nextSnoozed);
        }
      }
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSnoozed, prevSummary };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      if (ctx?.prevSnoozed !== undefined) qc.setQueryData(inboxKeys.snoozed(wsId), ctx.prevSnoozed);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: () => {
      refreshInboxAfterWrite(qc, wsId);
    },
  });
}

/**
 * Undo for a batch archive: restore the notifications it took, one request
 * per row, since a restore brings back the whole issue's group. A plain
 * function rather than a hook, because it runs from a toast that outlives the
 * page that showed it.
 */
export async function undoArchiveInboxBatch(
  qc: QueryClient,
  wsId: string,
  ids: readonly string[],
): Promise<void> {
  try {
    await Promise.all(ids.map((id) => api.unarchiveInbox(id)));
  } finally {
    refreshInboxAfterWrite(qc, wsId);
  }
}

/**
 * When an issue is snoozed until, as far as the cache knows; null when it isn't
 * snoozed or its time has passed.
 */
export function cachedIssueSnoozedUntil(qc: QueryClient, wsId: string, issueId: string): Date | null {
  const snoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
  const until =
    snoozed?.find((entry) => entry.issue_id === issueId)?.snoozed_until ??
    qc
      .getQueryData<InboxItem[]>(inboxKeys.list(wsId))
      ?.find((item) => item.issue_id === issueId && !item.archived && item.snoozed_until)?.snoozed_until;
  if (!until) return null;
  const date = new Date(until);
  return date.getTime() > Date.now() ? date : null;
}

/**
 * When the issue of an inbox item is snoozed until, as far as the cache knows;
 * null when it isn't snoozed or its time has passed.
 */
export function cachedInboxSnoozedUntil(qc: QueryClient, wsId: string, id: string): Date | null {
  const snoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
  const issueId = cachedInboxIssueId(qc, wsId, id) ?? snoozed?.find((entry) => entry.item_id === id)?.issue_id;
  if (!issueId) return null;
  return cachedIssueSnoozedUntil(qc, wsId, issueId);
}

export interface SnoozeInboxInput {
  /** Any notification on the issue; the snooze covers the whole issue. */
  id: string;
  until: Date;
}

interface IssueSnoozeSlot {
  key: string;
  gen: number;
  hadPending: boolean;
  waitFor: Promise<void>;
  finish: () => void;
}

// Per-(workspace, issue) FIFO queue for snooze/unsnooze mutations across every
// entry point (header pill, ⋯ menu, sidebar, ⌘K, H) so a slow cancel never
// overtakes a subsequent snooze on the same issue (MUL-11141).
const issueSnoozeQueues = new Map<string, Promise<void>>();
const issueSnoozeGen = new Map<string, number>();
const pendingSnoozeSlots = new WeakMap<object, IssueSnoozeSlot>();

function resolveSnoozeQueueKey(
  qc: QueryClient,
  wsId: string,
  target: { issueId?: string | null; itemId?: string },
): string {
  const issueId =
    target.issueId ??
    (target.itemId
      ? qc
          .getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId))
          ?.find((entry) => entry.item_id === target.itemId)?.issue_id ??
        cachedInboxIssueId(qc, wsId, target.itemId)
      : null);
  return `${wsId}:${issueId ?? target.itemId ?? ""}`;
}

function reserveIssueSnoozeSlot(key: string): IssueSnoozeSlot {
  const hadPending = issueSnoozeQueues.has(key);
  const gen = (issueSnoozeGen.get(key) ?? 0) + 1;
  issueSnoozeGen.set(key, gen);
  const waitFor = issueSnoozeQueues.get(key) ?? Promise.resolve();
  let release!: () => void;
  const done = new Promise<void>((resolve) => {
    release = resolve;
  });
  issueSnoozeQueues.set(key, done);
  let finished = false;
  const finish = () => {
    if (finished) return;
    finished = true;
    release();
    if (issueSnoozeQueues.get(key) === done) {
      issueSnoozeQueues.delete(key);
    }
    if (issueSnoozeGen.get(key) === gen) {
      issueSnoozeGen.delete(key);
    }
  };
  return { key, gen, hadPending, waitFor, finish };
}

function isLatestIssueSnoozeSlot(slot: IssueSnoozeSlot | undefined): boolean {
  if (!slot) return true;
  const current = issueSnoozeGen.get(slot.key);
  return current === undefined || current === slot.gen;
}

async function runInSnoozeSlot<T>(vars: object, op: () => Promise<T>): Promise<T> {
  const slot = pendingSnoozeSlots.get(vars);
  if (slot) pendingSnoozeSlots.delete(vars);
  if (slot) await slot.waitFor;
  try {
    return await op();
  } finally {
    slot?.finish();
  }
}

/**
 * Snooze an issue in the inbox until a time (MUL-9333). Optimistic: the
 * issue's rows carry the time at once, which takes the issue out of the list
 * (`deduplicateInboxItems`), and the Snoozed view gains or moves the entry.
 */
export function useSnoozeInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (vars: SnoozeInboxInput) =>
      runInSnoozeSlot(vars, () => api.snoozeInbox(vars.id, vars.until.toISOString())),
    onMutate: async (vars) => {
      const { id, until } = vars;
      const slot = reserveIssueSnoozeSlot(resolveSnoozeQueueKey(qc, wsId, { itemId: id }));
      pendingSnoozeSlots.set(vars, slot);
      try {
        await qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
      } catch (err) {
        pendingSnoozeSlots.delete(vars);
        slot.finish();
        throw err;
      }
      if (slot.hadPending) {
        return { prev: undefined, prevSnoozed: undefined, prevSummary: undefined, slot };
      }
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const prevSnoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
      const snoozedUntil = until.toISOString();
      const issueId =
        cachedInboxIssueId(qc, wsId, id) ?? prevSnoozed?.find((entry) => entry.item_id === id)?.issue_id ?? null;
      let nextList: InboxItem[] | undefined;
      if (issueId) {
        nextList = prev?.map((item) =>
          item.issue_id === issueId && !item.archived
            ? { ...item, snoozed_until: snoozedUntil }
            : item,
        );
        if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
        qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) => {
          if (!old) return old;
          const existing = old.find((entry) => entry.issue_id === issueId);
          const entry: SnoozedInboxIssue = existing
            ? { ...existing, snoozed_until: snoozedUntil }
            : { issue_id: issueId, item_id: id, snoozed_until: snoozedUntil, snoozed_at: new Date().toISOString(), updates: 0 };
          return [...old.filter((other) => other.issue_id !== issueId), entry].sort(
            (a, b) => new Date(a.snoozed_until).getTime() - new Date(b.snoozed_until).getTime(),
          );
        });
      }
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSnoozed, prevSummary, slot };
    },
    onError: (_err, _input, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot)) return;
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      if (ctx?.prevSnoozed) qc.setQueryData(inboxKeys.snoozed(wsId), ctx.prevSnoozed);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: (_data, _err, _vars, ctx) => {
      if (isLatestIssueSnoozeSlot(ctx?.slot)) {
        refreshInboxAfterWrite(qc, wsId);
      }
    },
  });
}

export interface SnoozeInboxIssueInput {
  issueId: string;
  until: Date;
  /** Optional display fields so the Snoozed list renders immediately on optimistic update. */
  issueIdentifier?: string | null;
  issueTitle?: string | null;
  issueStatus?: SnoozedInboxIssue["issue_status"];
}

/**
 * Snooze any visible issue until a time, even when it has no active inbox
 * notification (MUL-11141). Serializes against any in-flight cancel/unsnooze on
 * the same issue so the user's latest intent always wins.
 */
export function useSnoozeInboxIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (vars: SnoozeInboxIssueInput) =>
      runInSnoozeSlot(vars, () => api.snoozeInboxIssue(vars.issueId, vars.until.toISOString())),
    onMutate: async (vars) => {
      const { issueId, until } = vars;
      const slot = reserveIssueSnoozeSlot(resolveSnoozeQueueKey(qc, wsId, { issueId }));
      pendingSnoozeSlots.set(vars, slot);
      try {
        await qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
      } catch (err) {
        pendingSnoozeSlots.delete(vars);
        slot.finish();
        throw err;
      }
      if (slot.hadPending) {
        return { prev: undefined, prevSnoozed: undefined, prevSummary: undefined, slot };
      }
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const prevSnoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
      const snoozedUntil = until.toISOString();
      const existing = prevSnoozed?.find((entry) => entry.issue_id === issueId);
      const activeItem = prev?.find((item) => item.issue_id === issueId && !item.archived);
      let nextList: InboxItem[] | undefined;
      if (prev !== undefined && activeItem) {
        nextList = prev.map((item) =>
          item.issue_id === issueId && !item.archived
            ? { ...item, snoozed_until: snoozedUntil }
            : item,
        );
        qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      }
      // Only update an already-confirmed snoozed entry optimistically when
      // rescheduling with no other snooze/cancel in flight. A brand-new snooze
      // waits for server confirmation in `onSuccess` so header Cancel and
      // sidebar Bring back never act on a synthetic row with a fake item_id.
      if (existing) {
        qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) => {
          if (!old) return old;
          const entry: SnoozedInboxIssue = { ...existing, snoozed_until: snoozedUntil };
          return [...old.filter((other) => other.issue_id !== issueId), entry].sort(
            (a, b) => new Date(a.snoozed_until).getTime() - new Date(b.snoozed_until).getTime(),
          );
        });
      }
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSnoozed, prevSummary, slot };
    },
    onSuccess: (res, { issueId, until, issueIdentifier, issueTitle, issueStatus }, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot) || !res.item_id) return;
      const snoozedUntil = res.snoozed_until || until.toISOString();
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const activeItem = prev?.find((item) => item.issue_id === issueId && !item.archived);
      if (prev !== undefined && activeItem) {
        const nextList = prev.map((item) =>
          item.issue_id === issueId && !item.archived
            ? { ...item, snoozed_until: snoozedUntil }
            : item,
        );
        qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      }
      qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) => {
        if (!old) return old;
        const existing = old.find((entry) => entry.issue_id === issueId);
        const entry: SnoozedInboxIssue = existing
          ? { ...existing, item_id: res.item_id, snoozed_until: snoozedUntil }
          : {
              issue_id: issueId,
              issue_identifier: issueIdentifier ?? activeItem?.issue_identifier ?? null,
              issue_title: issueTitle ?? activeItem?.issue_title ?? activeItem?.title ?? null,
              issue_status: issueStatus ?? activeItem?.issue_status ?? null,
              item_id: res.item_id,
              snoozed_until: snoozedUntil,
              snoozed_at: new Date().toISOString(),
              updates: 0,
              standalone: res.created,
            };
        return [...old.filter((other) => other.issue_id !== issueId), entry].sort(
          (a, b) => new Date(a.snoozed_until).getTime() - new Date(b.snoozed_until).getTime(),
        );
      });
    },
    onError: (_err, _input, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot)) return;
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      if (ctx?.prevSnoozed) qc.setQueryData(inboxKeys.snoozed(wsId), ctx.prevSnoozed);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: (_data, _err, _vars, ctx) => {
      if (isLatestIssueSnoozeSlot(ctx?.slot)) {
        refreshInboxAfterWrite(qc, wsId);
      }
    },
  });
}

export interface UnsnoozeInboxInput {
  id: string;
  /** Restore the issue as read, for undoing a snooze on an issue that was read. */
  read?: boolean;
  /** Remove a standalone snooze reminder without moving it into the inbox. */
  discard?: boolean;
}

/**
 * End a snooze now: the issue is back in the inbox (or removed cleanly when
 * `discard` is set on a standalone snooze). When `discard` is set, waits for
 * server confirmation before removing the entry so a slow cancel cannot be
 * overtaken by a later snooze on the same issue.
 */
export function useUnsnoozeInbox() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (vars: UnsnoozeInboxInput) =>
      runInSnoozeSlot(vars, () =>
        api.unsnoozeInbox(
          vars.id,
          vars.discard !== undefined ? { read: vars.read, discard: vars.discard } : { read: vars.read },
        ),
      ),
    onMutate: async (vars) => {
      const { id, read, discard } = vars;
      const slot = reserveIssueSnoozeSlot(resolveSnoozeQueueKey(qc, wsId, { itemId: id }));
      pendingSnoozeSlots.set(vars, slot);
      try {
        await qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
      } catch (err) {
        pendingSnoozeSlots.delete(vars);
        slot.finish();
        throw err;
      }
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      const prevSnoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
      const issueId =
        prevSnoozed?.find((entry) => entry.item_id === id)?.issue_id ?? cachedInboxIssueId(qc, wsId, id);
      if (discard || slot.hadPending) {
        return { prev: undefined, prevSnoozed: undefined, prevSummary: undefined, issueId, slot };
      }
      let nextList: InboxItem[] | undefined;
      if (issueId) {
        qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) =>
          old?.filter((entry) => entry.issue_id !== issueId),
        );
        nextList = prev?.map((item) =>
          item.issue_id === issueId && !item.archived
            ? { ...item, snoozed_until: null, ...(read !== undefined ? { read } : {}) }
            : item,
        );
        if (prev !== undefined) qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
      }
      const prevSummary = patchUnreadSummaryByDelta(
        qc,
        wsId,
        computeUnreadDelta(prev, nextList),
      );
      return { prev, prevSnoozed, prevSummary, issueId, slot };
    },
    onSuccess: (res, { read, discard }, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot)) return;
      const issueId = res?.issue_id || ctx?.issueId;
      if (!issueId) return;
      const hasCounts = res != null && (res.count !== undefined || res.discarded !== undefined);
      const changed = !hasCounts || (res.count ?? 0) > 0 || (res.discarded ?? 0) > 0;
      if (!changed) return;
      if (discard || ctx?.slot?.hadPending) {
        const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
        qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) =>
          old?.filter((entry) => entry.issue_id !== issueId),
        );
        if (prev !== undefined) {
          const nextList = prev
            .filter((item) => !(discard && item.issue_id === issueId && !item.archived && item.type === "issue_snoozed"))
            .map((item) =>
              item.issue_id === issueId && !item.archived
                ? { ...item, snoozed_until: null, ...(read !== undefined ? { read } : {}) }
                : item,
            );
          qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
          patchUnreadSummaryByDelta(qc, wsId, computeUnreadDelta(prev, nextList));
        }
      }
    },
    onError: (_err, _input, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot)) return;
      if (ctx?.prev) qc.setQueryData(inboxKeys.list(wsId), ctx.prev);
      if (ctx?.prevSnoozed) qc.setQueryData(inboxKeys.snoozed(wsId), ctx.prevSnoozed);
      restoreUnreadSummary(qc, ctx?.prevSummary);
    },
    onSettled: (_data, _err, _vars, ctx) => {
      if (isLatestIssueSnoozeSlot(ctx?.slot)) {
        refreshInboxAfterWrite(qc, wsId);
      }
    },
  });
}

export interface UnsnoozeInboxIssueInput {
  issueId: string;
  read?: boolean;
  readItemId?: string;
  discard?: boolean;
}

/**
 * End or discard the snooze on an issue by issue ID (MUL-11141). Waits for
 * server confirmation before removing the reminder from the Snoozed cache and
 * serializes against any subsequent snooze on the same issue so a slow cancel
 * cannot delete a newly scheduled reminder.
 */
export function useUnsnoozeInboxIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (vars: UnsnoozeInboxIssueInput) =>
      runInSnoozeSlot(vars, () =>
        api.unsnoozeInboxIssue(vars.issueId, {
          read: vars.read,
          readItemId: vars.readItemId,
          discard: vars.discard,
        }),
      ),
    onMutate: async (vars) => {
      const slot = reserveIssueSnoozeSlot(resolveSnoozeQueueKey(qc, wsId, { issueId: vars.issueId }));
      pendingSnoozeSlots.set(vars, slot);
      try {
        await qc.cancelQueries({ queryKey: inboxKeys.all(wsId) });
      } catch (err) {
        pendingSnoozeSlots.delete(vars);
        slot.finish();
        throw err;
      }
      return { slot };
    },
    onSuccess: (res, { issueId, read, discard }, ctx) => {
      if (!isLatestIssueSnoozeSlot(ctx?.slot)) return;
      if ((res?.discarded ?? 0) <= 0 && (res?.count ?? 0) <= 0) return;
      const prev = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
      qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId), (old) =>
        old?.filter((entry) => entry.issue_id !== issueId),
      );
      if (prev !== undefined) {
        const nextList = prev
          .filter((item) => !(discard && item.issue_id === issueId && !item.archived && item.type === "issue_snoozed"))
          .map((item) =>
            item.issue_id === issueId && !item.archived
              ? { ...item, snoozed_until: null, ...(read !== undefined ? { read } : {}) }
              : item,
          );
        qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), nextList);
        patchUnreadSummaryByDelta(qc, wsId, computeUnreadDelta(prev, nextList));
      }
    },
    onSettled: (_data, _err, _vars, ctx) => {
      if (isLatestIssueSnoozeSlot(ctx?.slot)) {
        refreshInboxAfterWrite(qc, wsId);
      }
    },
  });
}
