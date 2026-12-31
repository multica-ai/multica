import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type { ArchivedInboxPage } from "../types/inbox";
import { EMPTY_INBOX_FILTERS, archivedInboxQuery, type ArchivedInboxFilters } from "./filters";
import { isAnyInboxReadFresh, isInboxReadFresh } from "./freshness";
import { groupInboxItemsByIssue } from "./group";
import { isInboxItemSnoozed } from "./snooze";
import { infiniteQueryOptions, keepPreviousData, queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "../api";
import { isAwaitingCoalescedRefresh } from "../realtime/coalesced-refresh";
import type { InboxItem, InboxWorkspaceUnread, SnoozedInboxIssue } from "../types";
import { focusManager } from "@tanstack/react-query";

export const inboxKeys = {
  all: (wsId: string) => ["inbox", wsId] as const,
  list: (wsId: string) => [...inboxKeys.all(wsId), "list"] as const,
  issueMentions: (wsId: string, viewer: string) => [...inboxKeys.all(wsId), "issue-mentions", viewer] as const,
  archived: (wsId: string) => [...inboxKeys.all(wsId), "archived"] as const,
  pages: (wsId: string) => [...inboxKeys.archived(wsId), "pages"] as const,
  lookup: (wsId: string) => [...inboxKeys.archived(wsId), "lookup"] as const,
  facets: (wsId: string) => [...inboxKeys.all(wsId), "archived-facets"] as const,
  snoozed: (wsId: string) => [...inboxKeys.all(wsId), "snoozed"] as const,
  // Account-level (not workspace-scoped): a single shared cache entry that
  // holds unread counts for every workspace the user belongs to.
  unreadSummary: () => ["inbox", "unread-summary"] as const,
};

export function inboxListOptions(wsId: string) {
  return queryOptions({
    queryKey: inboxKeys.list(wsId),
    queryFn: ({ signal, client }) =>
      isInboxReadFresh(client, wsId)
        ? api.listInbox(signal, { fresh: true })
        : api.listInbox(signal),
  });
}

// Mirrors `inbox.ActiveLimit` (server/internal/inbox/trim.go): the most rows
// the active list returns. A list this long may leave older ones out.
const ACTIVE_INBOX_LIMIT = 2000;

export function isDirectCommentMention(item: InboxItem): boolean {
  return item.type === "mentioned" && item.details?.mention_via === "member" && !!item.details.comment_id;
}

// Reuse the live list unless it may be truncated. The fallback has one
// direct mention per issue and follows the same inbox refresh events.
export function useIssueMentionInbox(wsId: string, viewer: string | undefined) {
  const { data: items } = useQuery({ ...inboxListOptions(wsId), enabled: !!viewer });
  const capped = !!items && items.length >= ACTIVE_INBOX_LIMIT;
  const { data: mentions } = useQuery({
    queryKey: inboxKeys.issueMentions(wsId, viewer ?? ""),
    queryFn: ({ signal, client }) =>
      api.listInbox(signal, { issueMentions: true, fresh: isInboxReadFresh(client, wsId) }),
    enabled: !!viewer && capped,
  });
  return capped && mentions ? mentions : items;
}

/**
 * The cached list's active rows, or undefined whenever it cannot prove that a
 * row is not there: not loaded, refetching, invalidated, waiting to be
 * refreshed for a new notification, or possibly cut off.
 */
function knownActiveInboxRows(qc: QueryClient, wsId: string): InboxItem[] | undefined {
  const state = qc.getQueryState<InboxItem[]>(inboxKeys.list(wsId));
  if (!state?.data || state.isInvalidated || state.fetchStatus !== "idle") return undefined;
  if (isAwaitingCoalescedRefresh(qc, wsId, inboxKeys.list(wsId))) return undefined;
  if (state.data.length >= ACTIVE_INBOX_LIMIT) return undefined;
  return state.data.filter((row) => !row.archived);
}

/**
 * Whether the cached active list proves that reading this row would change
 * nothing: the row and every other active row on its issue are already read
 * (the set `useMarkInboxRead` reads). False whenever the list cannot tell,
 * including when it does not hold the row, as with an archived or snoozed one.
 */
export function isInboxRowKnownRead(qc: QueryClient, wsId: string, itemId: string): boolean {
  const active = knownActiveInboxRows(qc, wsId);
  const target = active?.find((row) => row.id === itemId);
  if (!active || !target) return false;
  const group = target.issue_id ? active.filter((row) => row.issue_id === target.issue_id) : [target];
  return group.every((row) => row.read);
}

/**
 * The same for a whole issue (the set `useMarkIssueInboxRead` reads). An issue
 * with no active row has nothing to read, unless it may be snoozed: the active
 * list leaves its rows out, and they can be back before the caches know.
 */
export function isIssueInboxKnownRead(qc: QueryClient, wsId: string, issueId: string): boolean {
  const active = knownActiveInboxRows(qc, wsId);
  if (!active || snoozedListMayHold(qc, wsId, issueId)) return false;
  return active.every((row) => row.issue_id !== issueId || row.read);
}

/**
 * The viewer's snoozed issues, soonest back first. Under `inboxKeys.all`, but
 * reads and most new notifications leave it alone; see
 * `inboxQueriesExceptSnoozed` in ws-updaters.
 */
export function snoozedInboxOptions(wsId: string) {
  return queryOptions({
    queryKey: inboxKeys.snoozed(wsId),
    queryFn: ({ signal }) => api.listSnoozedInbox(signal),
  });
}

// Whether the snoozed list may hold the issue, or any issue when `issueId` is
// missing. A list that is not loaded yet may hold anything.
export function snoozedListMayHold(qc: QueryClient, wsId: string, issueId: string | null) {
  const snoozed = qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId));
  if (snoozed === undefined) return true;
  if (!issueId) return snoozed.length > 0;
  return snoozed.some((entry) => entry.issue_id === issueId);
}

/** The snoozed entry for one issue, or undefined when it is not snoozed. */
export function findSnoozedInboxIssue(
  snoozed: readonly SnoozedInboxIssue[] | undefined,
  issueId: string | null | undefined,
  now = Date.now(),
): SnoozedInboxIssue | undefined {
  if (!issueId) return undefined;
  return snoozed?.find((entry) => entry.issue_id === issueId && new Date(entry.snoozed_until).getTime() > now);
}

// Keyed by the request parameters themselves: an `agent` selection carried in
// from the active inbox never changes the key, and the relative windows
// (received, due date) re-key when the day turns.
function normalizedInboxFilters(filters: ArchivedInboxFilters): Record<string, string> {
  return archivedInboxQuery(filters);
}

// A filter change re-keys the archive. Keep the previous result while the new
// one loads, so the page does not drop to its skeleton and unmount the open
// filter menu. Only within the same workspace: another workspace's rows or
// counts must never stand in.
function isSameWorkspace(previousKey: readonly unknown[] | undefined, wsId: string) {
  return previousKey?.[1] === wsId;
}

export function archivedInboxPagesOptions(wsId: string, filters: ArchivedInboxFilters) {
  return infiniteQueryOptions({
    queryKey: [...inboxKeys.pages(wsId), normalizedInboxFilters(filters)],
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal, client }) =>
      api.listArchivedInboxPage(
        filters,
        isInboxReadFresh(client, wsId)
          ? { cursor: pageParam, signal, fresh: true }
          : { cursor: pageParam, signal },
      ),
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    placeholderData: (previousData, previousQuery) =>
      isSameWorkspace(previousQuery?.queryKey, wsId) ? keepPreviousData(previousData) : undefined,
    retry: false,
  });
}

export function archivedInboxLookupOptions(wsId: string, groupId: string, filters: ArchivedInboxFilters = EMPTY_INBOX_FILTERS) {
  const prefix = inboxKeys.lookup(wsId);
  return queryOptions({
    queryKey: [...prefix, groupId, normalizedInboxFilters(filters)],
    queryFn: ({ signal, client }) =>
      api.listArchivedInboxPage(
        filters,
        isInboxReadFresh(client, wsId)
          ? { groupId, signal, fresh: true }
          : { groupId, signal },
      ),
    enabled: !!groupId,
    retry: false,
    // A filter change re-asks for the same group. Its last answer stays up
    // meanwhile, so the open row is judged by the new filters at once instead
    // of the selection hanging on the request.
    placeholderData: (previousData, previousQuery) =>
      isSameWorkspace(previousQuery?.queryKey, wsId) && previousQuery?.queryKey[prefix.length] === groupId
        ? previousData
        : undefined,
  });
}

export function archivedInboxFacetsOptions(wsId: string, filters: ArchivedInboxFilters) {
  return queryOptions({
    queryKey: [...inboxKeys.facets(wsId), normalizedInboxFilters(filters)],
    queryFn: ({ signal }) => api.getArchivedInboxFacets(filters, signal),
    placeholderData: (previousData, previousQuery) =>
      isSameWorkspace(previousQuery?.queryKey, wsId) ? keepPreviousData(previousData) : undefined,
    retry: false,
  });
}

export type ArchivedInboxCache = InboxItem[] | ArchivedInboxPage | InfiniteData<ArchivedInboxPage>;

export function mapArchivedInboxCache(data: ArchivedInboxCache, patch: (items: InboxItem[]) => InboxItem[]): ArchivedInboxCache {
  if (Array.isArray(data)) return patch(data);
  if ("pages" in data) return { ...data, pages: data.pages.map((page) => ({ ...page, items: patch(page.items) })) };
  return { ...data, items: patch(data.items) };
}

export function patchArchivedInboxCaches(qc: QueryClient, wsId: string, patch: (items: InboxItem[]) => InboxItem[]) {
  const snapshot = qc.getQueriesData<ArchivedInboxCache>({ queryKey: inboxKeys.archived(wsId) });
  for (const [key, data] of snapshot) {
    if (data) qc.setQueryData(key, mapArchivedInboxCache(data, patch));
  }
  return snapshot;
}

/**
 * Cross-workspace unread inbox summary. One cache entry shared across all
 * workspaces — the data is account-level, so switching workspaces does not
 * refetch it; only the derived "is this for another workspace" view changes.
 *
 * Visibility gating is the default, including for direct observers such as
 * the search palette. `refetchOnWindowFocus` re-reads an invalidated summary
 * once when the page is shown again; with `staleTime: Infinity` a page that
 * missed no event is not stale and makes no request. The dock badge overrides
 * `enabled` through `inboxUnreadSummaryEnabled` to stay live while hidden.
 */
export function inboxUnreadSummaryOptions() {
  return queryOptions({
    queryKey: inboxKeys.unreadSummary(),
    queryFn: ({ signal, client }) =>
      isAnyInboxReadFresh(client)
        ? api.getInboxUnreadSummary(signal, { fresh: true })
        : api.getInboxUnreadSummary(signal),
    enabled: () => focusManager.isFocused(),
    refetchOnWindowFocus: true,
  });
}

/**
 * `enabled` for an observer of the unread summary: fetch only while the page
 * is on screen. Every open tab is its own client and receives every inbox
 * event, so each event cost one summary request per open tab, and each request
 * recomputes the newest item per issue over the user's whole active inbox. A
 * hidden tab renders nothing that reads the summary, and with no enabled
 * observer left an invalidation marks the query without refetching it.
 *
 * `whileHidden` is for a reader that stays on screen while the page is hidden:
 * the desktop dock badge of a minimized window.
 */
export function inboxUnreadSummaryEnabled(
  wsId: string | null | undefined,
  { whileHidden = false }: { whileHidden?: boolean } = {},
) {
  return () => !!wsId && (whileHidden || focusManager.isFocused());
}

/**
 * Whether any workspace OTHER than `currentWsId` has unread inbox items.
 * Drives the workspace-switcher dot: the active workspace's own unread is
 * already surfaced by the Inbox nav count, so it is excluded here to avoid a
 * duplicate signal.
 */
export function hasOtherWorkspaceUnread(
  summary: InboxWorkspaceUnread[],
  currentWsId: string | null | undefined,
): boolean {
  return summary.some((s) => s.workspace_id !== currentWsId && s.count > 0);
}

/**
 * Set of workspace ids that have unread inbox items. Lets the workspace
 * switcher dropdown mark WHICH workspace a pending message lives in (the
 * aggregate switcher dot only says "somewhere else"). Workspaces with a zero
 * count are excluded.
 */
export function unreadWorkspaceIds(summary: InboxWorkspaceUnread[]): Set<string> {
  return new Set(summary.filter((s) => s.count > 0).map((s) => s.workspace_id));
}

/**
 * Unread inbox count for one workspace within the cross-workspace summary.
 * A workspace with nothing unread is absent from the response entirely, so a
 * missing entry means zero rather than "not loaded yet".
 */
export function unreadCountForWorkspace(
  summary: InboxWorkspaceUnread[],
  wsId: string | null | undefined,
): number {
  if (!wsId) return 0;
  return summary.find((s) => s.workspace_id === wsId)?.count ?? 0;
}

/**
 * Unread inbox count for the given workspace — the number the sidebar nav
 * badge and the desktop dock badge render.
 *
 * Read from the cross-workspace summary, NOT from the inbox list. The summary
 * is one small server-computed row per workspace and the sidebar already
 * fetches it for the workspace-switcher dot, so the badge costs no request of
 * its own; deriving it from `listInbox()` instead downloaded the entire
 * unbounded inbox on every app start just to render a number (MUL-6967).
 *
 * The summary endpoint applies the same newest-per-issue rule
 * `deduplicateInboxItems` applies client-side, so this number matches the
 * list the user sees.
 */
export function useInboxUnreadCount(
  wsId: string | null | undefined,
  options?: { whileHidden?: boolean },
): number {
  const { data } = useQuery({
    ...inboxUnreadSummaryOptions(),
    enabled: inboxUnreadSummaryEnabled(wsId, options),
    select: (summary: InboxWorkspaceUnread[]) =>
      unreadCountForWorkspace(summary, wsId),
  });
  return data ?? 0;
}

/**
 * Deduplicate inbox items by issue_id (one entry per issue, Linear-style).
 * Exported for consumers to use in useMemo — not in queryOptions select
 * (to avoid new array references on every cache update).
 */
export function deduplicateInboxItems(items: InboxItem[]): InboxItem[] {
  // The server leaves snoozed issues out; this drops the ones snoozed since the
  // list loaded, optimistically or by a row that joined a snooze.
  const now = Date.now();
  return groupInboxItemsByIssue(items.filter((i) => !i.archived && !isInboxItemSnoozed(i, now)));
}

/**
 * Same grouping for the archived sub-view. The `archived` filter is what makes
 * an optimistic unarchive drop the row out of the archived list immediately —
 * exactly mirroring how `deduplicateInboxItems`' filter drops an optimistically
 * archived row out of the main list.
 */
export function deduplicateArchivedInboxItems(items: InboxItem[]): InboxItem[] {
  return groupInboxItemsByIssue(items.filter((i) => i.archived));
}
