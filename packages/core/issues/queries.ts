import { useEffect, useSyncExternalStore } from "react";
import {
  infiniteQueryOptions,
  keepPreviousData,
  queryOptions,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { api, ApiError } from "../api";
import { cacheIssueLabels } from "../labels/queries";
import { useOptionalWS, type WSStatus } from "../realtime/context";
import type {
  Issue,
  IssueAssigneeType,
  IssueStatusCategory,
  IssueTableFacetsRequest,
  IssueTableGroupSpec,
  IssueTableGroupsRequest,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
  ListIssuesParams,
  ListIssuesCache,
  ListIssuesResponse,
} from "../types";
import type { SidebarIssuesRequest } from "./sidebar-list";
import { ALL_STATUSES } from "./config";
import { issueColumnCategory } from "./status-category";

export function issueTasksOptions(issueId: string, includeDescendants = false, view: "timeline" | "history" = "timeline") {
  const key = includeDescendants ? issueKeys.subtreeTasks(issueId) : issueKeys.tasks(issueId);
  return queryOptions({
    queryKey: view === "history" ? [...key, "history"] : key,
    queryFn: () => view === "timeline"
      ? api.listTasksByIssue(issueId, includeDescendants, { view })
      : api.listTasksByIssue(issueId, includeDescendants),
    enabled: !!issueId,
    staleTime: 30_000,
    refetchOnWindowFocus: true,
  });
}

/** How often an open issue detail refreshes its runs, timeline, and state while realtime is down. */
export const ISSUE_REALTIME_FALLBACK_POLL_MS = 5_000;

const subscribeNone = () => () => {};
const offlineStatus = (): WSStatus => "offline";

/**
 * Fallback polling for an open issue view when the realtime WebSocket is not
 * connected (e.g. reverse proxy blocking `/ws`, or prolonged reconnect).
 * Mirrors `usePendingChatTurnPolling` on Chat: costs zero extra requests while
 * the socket is `connected` or `offline`, pauses while the page is hidden, and
 * uses chained timeouts so slow responses never overlap.
 */
export function useIssueRealtimeFallbackPolling(
  wsId: string | null | undefined,
  issueId: string | null | undefined,
  enabled = true,
) {
  const qc = useQueryClient();
  const ws = useOptionalWS();
  const status = useSyncExternalStore(
    ws?.subscribeStatus ?? subscribeNone,
    ws?.getStatus ?? offlineStatus,
    offlineStatus,
  );
  const active =
    enabled &&
    !!ws &&
    !!wsId &&
    !!issueId &&
    (status === "connecting" || status === "reconnecting");

  useEffect(() => {
    if (!active || !wsId || !issueId) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let missedWhileHidden = false;
    const nonErrored = {
      predicate: (query: { state: { status: string } }) => query.state.status !== "error",
    };

    const poll = async () => {
      if (stopped) return;
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        missedWhileHidden = true;
        return;
      }
      missedWhileHidden = false;
      await Promise.all([
        qc.invalidateQueries({ queryKey: issueKeys.tasks(issueId), ...nonErrored }),
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId), ...nonErrored }),
        qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId), ...nonErrored }),
        qc.invalidateQueries({ queryKey: issueKeys.children(wsId, issueId), ...nonErrored }),
        // Keyed in ./wakeups, which imports this file.
        qc.invalidateQueries({ queryKey: ["issue-wakeups", wsId, issueId], ...nonErrored }),
        qc.invalidateQueries({ queryKey: ["issue-system-wakeups", wsId, issueId], ...nonErrored }),
      ]);
      if (!stopped) {
        timer = setTimeout(() => void poll(), ISSUE_REALTIME_FALLBACK_POLL_MS);
      }
    };

    const onVisibilityChange = () => {
      if (stopped || document.visibilityState !== "visible") return;
      if (missedWhileHidden) {
        if (timer) {
          clearTimeout(timer);
          timer = null;
        }
        void poll();
      }
    };

    timer = setTimeout(() => void poll(), ISSUE_REALTIME_FALLBACK_POLL_MS);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      stopped = true;
      if (timer) clearTimeout(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [active, qc, wsId, issueId]);
}

export interface IssueSortParam {
  sort_by?: ListIssuesParams["sort_by"];
  sort_direction?: ListIssuesParams["sort_direction"];
  date_field?: ListIssuesParams["date_field"];
  date_start?: ListIssuesParams["date_start"];
  date_end?: ListIssuesParams["date_end"];
  /** Server-side custom-property filter (definition id → accepted values).
   *  Lives in the sort/window bag so every list surface, query key, and
   *  load-more page carries it automatically. */
  properties?: ListIssuesParams["properties"];
}

export const issueKeys = {
  all: (wsId: string) => ["issues", wsId] as const,
  /** PREFIX for invalidation — no sort. */
  list: (wsId: string) => [...issueKeys.all(wsId), "list"] as const,
  /** FULL KEY for queryOptions — includes sort. */
  listSorted: (wsId: string, sort?: IssueSortParam) =>
    [...issueKeys.list(wsId), sort ?? {}] as const,
  flatAll: (wsId: string) => [...issueKeys.all(wsId), "flat"] as const,
  flat: (
    wsId: string,
    scope: string,
    filter: IssueFlatFilter,
    sort?: IssueSortParam,
  ) => [...issueKeys.flatAll(wsId), scope, filter, sort ?? {}] as const,
  flatExport: (
    wsId: string,
    scope: string,
    filter: IssueFlatFilter,
    sort?: IssueSortParam,
  ) => [...issueKeys.flatAll(wsId), "export", scope, filter, sort ?? {}] as const,
  tableAll: (wsId: string) => [...issueKeys.all(wsId), "table-query"] as const,
  tableGroups: (
    wsId: string,
    query: IssueTableQuerySpec,
    group: IssueTableGroupsRequest["group"],
  ) => [...issueKeys.tableAll(wsId), "groups", query, group] as const,
  tableFacets: (
    wsId: string,
    request: IssueTableFacetsRequest,
  ) => [...issueKeys.tableAll(wsId), "facets", request] as const,
  tableRows: (
    wsId: string,
    query: IssueTableQuerySpec,
    group: IssueTableGroupSpec,
    groupKey: string | null,
    hierarchy: boolean,
    parentId: string | null,
  ) => [
    ...issueKeys.tableAll(wsId),
    "rows",
    query,
    group,
    groupKey,
    { hierarchy, parentId },
  ] as const,
  /** All "my issues" queries — use for bulk invalidation. */
  myAll: (wsId: string) => [...issueKeys.all(wsId), "my"] as const,
  /** PREFIX for per-scope invalidation — no sort. */
  myList: (wsId: string, scope: string, filter: MyIssuesFilter) =>
    [...issueKeys.myAll(wsId), scope, filter] as const,
  /** FULL KEY for queryOptions — includes sort. */
  myListSorted: (wsId: string, scope: string, filter: MyIssuesFilter, sort?: IssueSortParam) =>
    [...issueKeys.myList(wsId, scope, filter), sort ?? {}] as const,
  /** All Project Gantt queries — prefix-match key for cross-project invalidation. */
  projectGanttAll: (wsId: string) =>
    [...issueKeys.all(wsId), "project-gantt"] as const,
  /**
   * Per-project Gantt issue list (scheduled-only). Uses its own cache key
   * rather than reusing the bucketed `myList` cache so WS handlers and
   * cache helpers don't have to special-case a non-bucketed shape under
   * the `my` prefix.
   */
  projectGantt: (
    wsId: string,
    projectId: string,
    assigneeTypes?: IssueAssigneeType[],
  ) =>
    [
      ...issueKeys.projectGanttAll(wsId),
      projectId,
      assigneeTypes ?? null,
    ] as const,
  /** Every sidebar issue list — prefix for cross-list refresh. */
  sidebarAll: (wsId: string) => [...issueKeys.all(wsId), "sidebar"] as const,
  /**
   * One expanded sidebar row's issues. `source` (`project:{id}` / `view:{id}` / `builtin:{key}`)
   * sits at a fixed index so realtime refresh can target a project's lists.
   */
  sidebar: (wsId: string, source: string, request: SidebarIssuesRequest, limit: number) =>
    [...issueKeys.sidebarAll(wsId), source, request, limit] as const,
  detail: (wsId: string, id: string) =>
    [...issueKeys.all(wsId), "detail", id] as const,
  /** Resolve a bare issue identifier (e.g. "MUL-123") to an issue. */
  identifier: (wsId: string, identifier: string) =>
    [...issueKeys.all(wsId), "identifier", identifier] as const,
  /** Prefix for every per-issue duplicate-relation query in a workspace. */
  duplicatesAll: (wsId: string) =>
    [...issueKeys.all(wsId), "duplicates"] as const,
  duplicates: (wsId: string, id: string) =>
    [...issueKeys.duplicatesAll(wsId), id] as const,
  /** Prefix for every per-parent children query in a workspace. */
  childrenAll: (wsId: string) =>
    [...issueKeys.all(wsId), "children"] as const,
  children: (wsId: string, id: string) =>
    [...issueKeys.childrenAll(wsId), id] as const,
  /** Prefix for every per-issue full-tree query in a workspace. */
  treeAll: (wsId: string) =>
    [...issueKeys.all(wsId), "tree"] as const,
  tree: (wsId: string, id: string) =>
    [...issueKeys.treeAll(wsId), id] as const,
  /** Prefix for invalidating all batched-children queries in a workspace. */
  childrenByParentsAll: (wsId: string) =>
    [...issueKeys.all(wsId), "children-by-parents"] as const,
  /** Full key — includes sorted parent ids for cache stability. */
  childrenByParents: (wsId: string, parentIds: readonly string[]) =>
    [...issueKeys.childrenByParentsAll(wsId), parentIds] as const,
  childProgress: (wsId: string) =>
    [...issueKeys.all(wsId), "child-progress"] as const,
  /** Prefix for every per-issue environments query in a workspace. */
  environmentsAll: (wsId: string) =>
    [...issueKeys.all(wsId), "environments"] as const,
  environments: (wsId: string, issueId: string) =>
    [...issueKeys.environmentsAll(wsId), issueId] as const,
  /** Prefix-match keys for invalidating the per-issue caches below across
   *  all issues. These keys carry no wsId, so `issueKeys.all(wsId)` does NOT
   *  cover them — WS reconnect recovery must invalidate these `*All`
   *  prefixes explicitly, or missed events leave them stale forever under
   *  the staleTime: Infinity default (#3953). */
  timelineAll: () => ["issues", "timeline"] as const,
  /** Full-issue timeline (single TanStack Query, no cursor). */
  timeline: (issueId: string) =>
    [...issueKeys.timelineAll(), issueId] as const,
  commentThread: (issueId: string, commentId: string) =>
    [...issueKeys.timeline(issueId), "thread", commentId] as const,
  /** Prefix across all issues — WS task lifecycle events invalidate here so
   *  an open composer's trigger preview refreshes when an agent's queue
   *  state changes (the dedup guard makes the answer queue-dependent). */
  commentTriggerPreviewAll: () => ["issues", "comment-trigger-preview"] as const,
  /** PREFIX for invalidation — the composer hook appends parent + content signature. */
  commentTriggerPreview: (issueId: string) =>
    [...issueKeys.commentTriggerPreviewAll(), issueId] as const,
  /** Prefix across all issue-trigger previews (assign/status/create/batch).
   *  WS task lifecycle events invalidate here so the answer revalidates when an
   *  agent's queue state changes (the status source's pending dedup makes it
   *  queue-dependent, mirroring commentTriggerPreviewAll). */
  issueTriggerPreviewAll: () => ["issues", "issue-trigger-preview"] as const,
  /** PREFIX — the picker hook appends a signature of the prospective write. */
  issueTriggerPreview: (signature: string) =>
    [...issueKeys.issueTriggerPreviewAll(), signature] as const,
  subscribersAll: () => ["issues", "subscribers"] as const,
  subscribers: (issueId: string) =>
    [...issueKeys.subscribersAll(), issueId] as const,
  usageAll: () => ["issues", "usage"] as const,
  usage: (issueId: string) => [...issueKeys.usageAll(), issueId] as const,
  attachmentsAll: () => ["issues", "attachments"] as const,
  /** Issue-level attachments — used by the description editor so its
   *  inline file-card / image NodeViews can re-sign download URLs at
   *  click time. */
  attachments: (issueId: string) =>
    [...issueKeys.attachmentsAll(), issueId] as const,
  /** Prefix for reconnects and task events without an issue scope. */
  tasksAll: () => ["issues", "tasks"] as const,
  /** Per-issue task list (issue-detail Execution log section). */
  tasks: (issueId: string) => [...issueKeys.tasksAll(), issueId] as const,
  subtreeTasks: (issueId: string) => [...issueKeys.tasks(issueId), "subtree"] as const,
  sourceContextPreview: (wsId: string, anchorCommentId: string) =>
    ["source-context", "preview", wsId, anchorCommentId] as const,
};

export function sourceContextPreviewOptions(
  wsId: string,
  anchorCommentId: string | null | undefined,
) {
  return queryOptions({
    queryKey: issueKeys.sourceContextPreview(wsId, anchorCommentId ?? ""),
    queryFn: () => api.getCommentSubIssuePreview(anchorCommentId!),
    enabled: !!anchorCommentId,
    staleTime: 0,
  });
}

export type MyIssuesFilter = Pick<
  ListIssuesParams,
  | "assignee_id"
  | "assignee_ids"
  | "assignee_types"
  | "creator_id"
  | "created_by_user_id"
  | "project_id"
  | "involves_user_id"
>;

/** Server-side contract for the flat table window. These facets must travel
 * with every offset page (and live in the query key); post-filtering a loaded
 * page can silently omit matching issues after the current offset. */
export type IssueFlatFilter = MyIssuesFilter &
  Pick<
    ListIssuesParams,
    | "q"
    | "statuses"
    | "priorities"
    | "assignee_filters"
    | "include_no_assignee"
    | "creator_filters"
    | "project_ids"
    | "include_no_project"
    | "label_ids"
    | "top_level_only"
    | "ids"
  >;

/** Size of the issue list's first page, all categories together. */
export const ISSUE_PAGE_SIZE = 50;

/**
 * CATEGORIES fetched and paginated into the list/board cache — all four,
 * `closed` included. It lives in the cache even when hidden by the surface's
 * display preferences; there is no separate
 * "visible board" subset. This constant governs fetch/cache membership.
 *
 * These are internal legacy cache buckets, not user-facing columns.
 * Board/List use independently paged exact-key table branches; Swimlane uses
 * compound status branches. Never derive visible column identity from this cache.
 */
export const PAGINATED_CATEGORIES: readonly IssueStatusCategory[] = ALL_STATUSES;

/** Flatten a bucketed response to a single Issue[] for consumers that want the whole list. */
export function flattenIssueBuckets(data: ListIssuesCache) {
  const out = [];
  for (const status of PAGINATED_CATEGORIES) {
    const bucket = data.byStatus[status];
    if (bucket) out.push(...bucket.issues);
  }
  return out;
}

/**
 * One request for the list's first page, grouped into the category buckets
 * here. Every reader of this cache looks an issue up by id and none pages a
 * bucket, so one shared window serves them all. Each bucket's `total` is its
 * own row count. A custom status the server did not resolve falls back to
 * `issueColumnCategory`'s bucket, so no row is dropped.
 */
async function fetchFirstPages(filter: MyIssuesFilter = {}, sort?: IssueSortParam): Promise<ListIssuesCache> {
  const res = await api.listIssues({ limit: ISSUE_PAGE_SIZE, offset: 0, ...sort, ...filter });
  const byStatus: ListIssuesCache["byStatus"] = {};
  for (const category of PAGINATED_CATEGORIES) {
    const issues = res.issues.filter((issue) => issueColumnCategory(issue) === category);
    byStatus[category] = { issues, total: issues.length };
  }
  return { byStatus };
}

export function issueTableGroupsOptions(
  wsId: string,
  query: IssueTableQuerySpec,
  group: IssueTableGroupsRequest["group"],
) {
  return infiniteQueryOptions({
    queryKey: issueKeys.tableGroups(wsId, query, group),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam }) =>
      api.listIssueTableGroups({
        query,
        group,
        page: { limit: 100, cursor: pageParam },
    }),
    getNextPageParam: (lastPage) => lastPage.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

/** One independently-addressable Table branch page.
 *
 * Table keeps every cursor page under its own query key so a refreshed head
 * can detach stale tail cursors before their responses land. Keep the request,
 * key shape, transition placeholder, and retry policy together here — the
 * dynamic branch graph in views should not duplicate this API contract. */
export function issueTableRowPageOptions(
  wsId: string,
  request: IssueTableRowsRequest,
) {
  const cursor = request.page?.cursor ?? null;
  return queryOptions({
    queryKey: [
      ...issueKeys.tableRows(
        wsId,
        request.query,
        request.group,
        request.group_key,
        request.hierarchy.enabled,
        request.parent_id,
      ),
      "page",
      cursor,
    ] as const,
    queryFn: () => api.listIssueTableRows(request),
    placeholderData: keepPreviousData,
    retry: false,
    // Dynamic useQueries observers detach/reinstall as sibling branches enter
    // and leave the viewport. Keep an errored page errored until the user hits
    // Retry — but still let a successful-but-invalidated page refetch on
    // reattach, so a row page that gets WS-invalidated while its observer is
    // detached doesn't stay stranded stale under the global `staleTime: Infinity`
    // default (correct count, missing issue).
    //
    // Both guards are needed: `retryOnMount` covers a first-load error (no
    // data), while the `refetchOnMount` guard covers a background-refetch error
    // on a page that still holds data — TanStack flags such a page
    // `isInvalidated`, so a plain `refetchOnMount: true` would re-fire the
    // failing request on every reattach instead of waiting for explicit Retry.
    retryOnMount: false,
    refetchOnMount: (query) => query.state.status !== "error",
  });
}

export function issueTableFacetsOptions(
  wsId: string,
  request: IssueTableFacetsRequest,
) {
  return queryOptions({
    queryKey: issueKeys.tableFacets(wsId, request),
    queryFn: () => api.listIssueTableFacets(request),
  });
}

/**
 * CACHE SHAPE NOTE: The raw cache stores {@link ListIssuesCache} (buckets keyed
 * by status, each with `{ issues, total }`), and `select` flattens it to
 * `Issue[]` for consumers. Mutations and ws-updaters must use
 * `setQueryData<ListIssuesCache>(...)` and preserve the byStatus shape.
 *
 * Fetches the first page in one request and buckets it by category.
 */
export function issueListOptions(wsId: string, sort?: IssueSortParam) {
  return queryOptions({
    queryKey: issueKeys.listSorted(wsId, sort),
    queryFn: () => fetchFirstPages({}, sort),
    select: flattenIssueBuckets,
    placeholderData: keepPreviousData,
  });
}

/**
 * Page size for the scheduled-issue fetch. The Gantt view always pulls every
 * scheduled issue (no client pagination), so this is just the chunk size we
 * use to walk the server's `(limit, offset)` window until we hit `total`.
 *
 * Must not exceed the server's `ListIssues` page-size cap (100): the server
 * silently clamps larger values, and a clamped page would otherwise look like
 * a short final page.
 */
export const PROJECT_GANTT_PAGE_LIMIT = 100;

/**
 * Paranoia cap on the loop in {@link fetchProjectGanttIssues}. Real projects
 * shouldn't come close to this — a single project carrying 50k scheduled
 * issues is already a product problem, not a Gantt-rendering one — but the
 * guard prevents a buggy server `total` from spinning the loop forever.
 */
export const PROJECT_GANTT_MAX_ISSUES = 10_000;

async function fetchProjectGanttIssues(
  projectId: string,
  assigneeTypes?: IssueAssigneeType[],
) {
  const issues = [];
  let offset = 0;
  while (offset < PROJECT_GANTT_MAX_ISSUES) {
    const res = await api.listIssues({
      project_id: projectId,
      scheduled: true,
      ...(assigneeTypes?.length ? { assignee_types: assigneeTypes } : {}),
      limit: PROJECT_GANTT_PAGE_LIMIT,
      offset,
    });
    issues.push(...res.issues);
    if (res.issues.length === 0) break;
    if (issues.length >= res.total) break;
    if (res.issues.length < PROJECT_GANTT_PAGE_LIMIT) break;
    // Advance by what the server actually returned. This does not make the
    // loop tolerate a server cap below PROJECT_GANTT_PAGE_LIMIT — a capped
    // page is short and ends the loop above — so the constant must stay in
    // sync with the server's ListIssues page-size cap.
    offset += res.issues.length;
  }
  return issues;
}

/**
 * One-shot fetch of every scheduled issue (`start_date` or `due_date` set)
 * for a project. The Project Gantt view consumes this directly — no status
 * bucketing, no client-side pagination, no Load-all affordance — because
 * the scheduled subset is bounded enough to come back in a small handful of
 * requests.
 *
 * Backed by `GET /api/issues?scheduled=true&project_id=…`; the SQL filter
 * mirrors the same `(start_date IS NOT NULL OR due_date IS NOT NULL)`
 * predicate the Gantt view applies on the client. Pages are walked until
 * `total` is reached so an oversized project can't silently lose bars past
 * the first page.
 */
export function projectGanttIssuesOptions(
  wsId: string,
  projectId: string,
  // The page's assignee-type tab narrows the Gantt exactly like every
  // other mode — same scope, same single mapping upstream.
  assigneeTypes?: IssueAssigneeType[],
) {
  return queryOptions({
    queryKey: issueKeys.projectGantt(wsId, projectId, assigneeTypes),
    queryFn: () => fetchProjectGanttIssues(projectId, assigneeTypes),
  });
}

/** The table endpoint caps a page here, so a longer sidebar list is fetched in pages. */
const SIDEBAR_MAX_PAGE = 100;

async function listSidebarTableIssues(query: IssueTableQuerySpec, limit: number): Promise<ListIssuesResponse> {
  const issues: Issue[] = [];
  let total = 0;
  let cursor: string | null = null;
  do {
    const page = await api.listIssueTableRows({
      query,
      group: { kind: "none" },
      group_key: null,
      hierarchy: { enabled: false },
      parent_id: null,
      page: { limit: Math.min(limit - issues.length, SIDEBAR_MAX_PAGE), cursor },
    });
    issues.push(...page.rows.map((row) => row.issue));
    total = page.total;
    cursor = page.next_cursor;
  } while (cursor && issues.length < limit);
  return { issues, total };
}

/** The first `limit` issues of a sidebar list, with the filtered total. */
export function sidebarIssuesOptions(
  wsId: string,
  source: string,
  request: SidebarIssuesRequest,
  limit: number,
) {
  return queryOptions({
    queryKey: issueKeys.sidebar(wsId, source, request, limit),
    queryFn: () => listSidebarTableIssues(request.table, limit),
  });
}

function seedIssueDetail(qc: QueryClient, wsId: string, issue: Issue) {
  // Returning the existing object would clear its invalidation flag.
  qc.setQueryData<Issue>(issueKeys.detail(wsId, issue.id), (old) =>
    old === undefined ? issue : undefined,
  );
}

export function issueDetailOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: issueKeys.detail(wsId, id),
    // Bind every attempt to the key's workspace rather than the ambient one.
    queryFn: async ({ client }) => {
      const issue = await api.getIssue(id, wsId ? { workspace: { workspaceId: wsId } } : undefined);
      cacheIssueLabels(client, wsId, issue);
      return issue;
    },
  });
}

/**
 * Resolve a bare issue identifier ("MUL-123") to its issue, or `null`.
 *
 * Backs the Linear-style autolink. This is an EXACT lookup, so it goes to
 * `GET /api/issues/{identifier}` — the server parses `PREFIX-NUMBER`, checks
 * the prefix against the workspace's own `issue_prefix`, and reads the issue
 * through the unique `(workspace_id, number)` index. A non-existent or
 * wrong-prefix identifier 404s, which maps to `null` here and renders as
 * plain text — the same contract the previous implementation had.
 *
 * It deliberately does NOT use `/api/issues/search`: that endpoint runs the
 * workspace-wide full-text query (title/description/comment `LIKE`, ranking,
 * and snippet subqueries) which is orders of magnitude more expensive than a
 * point read, and autolink resolution was the dominant caller of it
 * (MUL-6268).
 *
 * Server state → TanStack Query; the key includes `wsId` and the identifier,
 * so identical identifiers across the app share one request. Caller gates
 * `enabled` (identifier shape + workspace prefix).
 */
export function issueIdentifierOptions(wsId: string, identifier: string) {
  return queryOptions({
    queryKey: issueKeys.identifier(wsId, identifier),
    // Keep this small, cacheable lookup alive when the last mention unmounts.
    // A remount can then share its request instead of aborting and restarting it.
    queryFn: async ({ client }) => {
      try {
        const issue = await api.getIssue(identifier);
        // The chip reads the issue by its UUID. Save it that second request.
        seedIssueDetail(client, wsId, issue);
        return issue;
      } catch (err) {
        // Unknown identifier / wrong workspace prefix → render as plain text.
        // Any other failure (401/5xx) must keep propagating so the query
        // can retry instead of being cached as "no such issue".
        if (err instanceof ApiError && err.status === 404) return null;
        throw err;
      }
    },
    // Identifier→issue mapping is effectively immutable; avoid refetch churn
    // when the same key renders across many comments/messages.
    staleTime: 5 * 60_000,
  });
}

export function childIssueProgressOptions(wsId: string) {
  return queryOptions({
    queryKey: issueKeys.childProgress(wsId),
    queryFn: () => api.getChildIssueProgress(),
    select: (data) => {
      const map = new Map<string, { done: number; total: number }>();
      for (const entry of data.progress) {
        map.set(entry.parent_issue_id, { done: entry.done, total: entry.total });
      }
      return map;
    },
  });
}

/**
 * Both sides of an issue's duplicate relation: its original and its duplicates.
 *
 * Remounts reuse the cache. Realtime events refresh it when a mark moves
 * (onIssueDuplicateMarkChanged) or a listed issue is renamed, changes status or
 * is deleted (relation-refresh.ts); reconnects and workspace switches
 * invalidate it with every other issue query.
 */
export function issueDuplicatesOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: issueKeys.duplicates(wsId, id),
    queryFn: () => api.listIssueDuplicates(id),
  });
}

export async function refreshStageOrder(qc: QueryClient, wsId: string, parentId: string) {
  // A move has no issue revision. Discard even an initial read already in
  // flight so it cannot mark a pre-move order fresh after the event.
  const keys = [
    issueKeys.children(wsId, parentId),
    issueKeys.childrenByParentsAll(wsId),
    issueKeys.treeAll(wsId),
  ];
  await Promise.all(keys.map(async (queryKey) => {
    await qc.cancelQueries({ queryKey });
    await qc.invalidateQueries({ queryKey });
  }));
}

export function stageOrderOptions(wsId: string, parentIds: string[]) {
  return queryOptions({
    queryKey: [...issueKeys.childrenByParentsAll(wsId), "stage-order", parentIds],
    enabled: parentIds.length > 0,
    queryFn: async ({ signal }) => {
      const ids: string[] = [];
      for (let i = 0; i < parentIds.length; i += CHILDREN_BY_PARENTS_CHUNK_SIZE) {
        ids.push(...await api.listStageOrder(parentIds.slice(i, i + CHILDREN_BY_PARENTS_CHUNK_SIZE), signal));
      }
      return ids;
    },
  });
}

export function childIssuesOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: issueKeys.children(wsId, id),
    queryFn: () => api.listChildIssues(id).then((r) => r.issues),
    // Pinned rather than inherited: opening an issue refetches this list only
    // once an event, a reconnect or a workspace switch invalidated it, and
    // readers take `isStale` to mean the same (see outdated-child-lists.ts).
    // Both hold only while nothing goes stale by age.
    staleTime: Infinity,
  });
}

export function issueTreeOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: issueKeys.tree(wsId, id),
    queryFn: ({ signal }) => api.getIssueTree(id, { signal }),
    staleTime: 0,
    refetchOnMount: "always",
  });
}

/**
 * Server cap on parent_ids per `GET /api/issues/children` request — must
 * match `listChildrenByParentsLimit` in server/internal/handler/issue.go.
 * Exceeding it returns 400, so the client chunks larger requests.
 */
export const CHILDREN_BY_PARENTS_CHUNK_SIZE = 200;

/**
 * Batched variant of {@link childIssuesOptions}: fetches children for all
 * given parents in `GET /api/issues/children?parent_ids=…` requests, chunked
 * to {@link CHILDREN_BY_PARENTS_CHUNK_SIZE} parents each. The queryFn also
 * hydrates each parent's per-parent issueKeys.children cache so other
 * surfaces (issue-detail sub-issues panel, set-parent modal) hit the primed
 * cache instead of re-fetching. Hydration happens in queryFn (not a
 * useEffect) to avoid the setQueryData → re-render → effect loop.
 *
 * Used by SwimLaneView to resolve parent lanes without an N-request fan-out.
 * parentIds must be sorted + deduplicated by the caller for a stable cache key.
 */
async function fetchAndHydrateChildrenByParents(
  qc: QueryClient,
  wsId: string,
  parentIds: readonly string[],
  signal: AbortSignal,
) {
  // Chunk to respect the server cap (parallel, since chunks are independent).
  const chunks: string[][] = [];
  for (let i = 0; i < parentIds.length; i += CHILDREN_BY_PARENTS_CHUNK_SIZE) {
    chunks.push([...parentIds.slice(i, i + CHILDREN_BY_PARENTS_CHUNK_SIZE)]);
  }
  const responses = await Promise.all(chunks.map((c) => api.listChildrenByParents(c)));
  signal.throwIfAborted();
  const grouped = new Map<string, Issue[]>();
  for (const response of responses) {
    for (const issue of response.issues) {
      if (!issue.parent_issue_id) continue;
      const bucket = grouped.get(issue.parent_issue_id);
      if (bucket) {
        bucket.push(issue);
      } else {
        grouped.set(issue.parent_issue_id, [issue]);
      }
    }
  }
  for (const [parentId, children] of grouped) {
    // Only hydrate if the per-parent cache is empty — don't overwrite a
    // fresher result that another query (e.g. issue-detail) may have written.
    // This relies on useUpdateIssue.onMutate writing into the per-parent
    // cache (not creating an empty one) — if that contract changes, batch
    // hydration here would silently stop seeding new lanes.
    const existing = qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId));
    if (!existing || existing.length === 0) {
      qc.setQueryData(issueKeys.children(wsId, parentId), children);
    }
  }
  return grouped;
}

export function childrenByParentsOptions(
  wsId: string,
  parentIds: readonly string[],
  qc: QueryClient,
) {
  return queryOptions({
    queryKey: issueKeys.childrenByParents(wsId, parentIds),
    queryFn: ({ signal }) => fetchAndHydrateChildrenByParents(qc, wsId, parentIds, signal),
    enabled: parentIds.length > 0,
  });
}

/**
 * Single-fetch timeline options. The endpoint returns the full ordered set of
 * comments + activities for an issue (server caps at 2000 as a safety net).
 * Cursor pagination was removed in #1929 — at observed data sizes (p99 ~30
 * entries per issue) it added complexity without a UX win and broke reply
 * threads at page boundaries.
 */
export function issueTimelineOptions(issueId: string) {
  return queryOptions({
    queryKey: issueKeys.timeline(issueId),
    queryFn: ({ signal }) => api.listTimeline(issueId, { signal }),
    // Keep focus freshness aligned with issueTasksOptions so returning to a
    // window after sleep or a missed WS event never shows a newly completed
    // task card without its conclusion comment and activities.
    staleTime: 30_000,
    refetchOnWindowFocus: true,
  });
}

/** An issue cached under its UUID whose identifier is `identifier`. */
export function cachedIssueByIdentifier(qc: QueryClient, wsId: string, identifier: string): Issue | undefined {
  for (const [key, data] of qc.getQueriesData<Issue>({ queryKey: [...issueKeys.all(wsId), "detail"] })) {
    if (data?.identifier === identifier && key[key.length - 1] === data.id) return data;
  }
  return undefined;
}

/**
 * The issue a link names by UUID or identifier. One named by identifier is
 * cached under both keys: an identifier URL resolves through the first, then
 * the issue page reads the UUID entry (`useCanonicalIssue`).
 */
export async function fetchIssueByRef(qc: QueryClient, wsId: string, ref: string): Promise<Issue> {
  // Realtime events patch only the UUID entry, so a loaded one also answers for
  // the identifier, and refetches under its own key once invalidated.
  const key = cachedIssueByIdentifier(qc, wsId, ref)?.id ?? ref;
  const issue = await qc.fetchQuery({
    ...issueDetailOptions(wsId, key),
    // An identifier entry that outlived the UUID entry may be outdated and must
    // not be copied back under the UUID.
    staleTime: ({ state }) =>
      state.data && !qc.getQueryData(issueKeys.detail(wsId, state.data.id)) ? 0 : Infinity,
  });
  if (key !== issue.id) {
    seedIssueDetail(qc, wsId, issue);
  } else if (key !== ref) {
    qc.setQueryData<Issue>(issueKeys.detail(wsId, ref), issue);
  }
  return issue;
}

/**
 * Warm what the issue page holds its first paint and a comment landing on: the
 * issue, its timeline, its runs and its sub-issues, so opening it renders from
 * cache instead of waiting on a request chain. All four are fetched in
 * parallel. With an `identifier`, the issue is also cached under the key an
 * identifier URL resolves through, and a link to that URL warming the same
 * issue shares the request. A warm entry costs nothing: each query's staleTime
 * is honoured. `runs: false` leaves out the runs, for a viewer whose issue page
 * shows none (a guest).
 */
export async function prefetchIssuePage(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  identifier?: string | null,
  { runs = true }: { runs?: boolean } = {},
): Promise<void> {
  await Promise.all([
    identifier
      ? fetchIssueByRef(qc, wsId, identifier).catch(() => undefined)
      : qc.prefetchQuery(issueDetailOptions(wsId, issueId)),
    qc.prefetchQuery(issueTimelineOptions(issueId)),
    runs && qc.prefetchQuery(issueTasksOptions(issueId)),
    qc.prefetchQuery(childIssuesOptions(wsId, issueId)),
    qc.prefetchQuery(issueAttachmentsOptions(issueId)),
  ]);
}

export function issueCommentThreadOptions(issueId: string, commentId: string) {
  return queryOptions({
    queryKey: issueKeys.commentThread(issueId, commentId),
    queryFn: async () => {
      const comments = await api.listComments(issueId, { thread: commentId });
      if (!comments.some((comment) => comment.id === commentId)) {
        throw new Error("Comment not found in thread");
      }
      return comments;
    },
  });
}

export function issueSubscribersOptions(issueId: string) {
  return queryOptions({
    queryKey: issueKeys.subscribers(issueId),
    queryFn: () => api.listIssueSubscribers(issueId),
  });
}

// Reports, commands and results arrive over realtime. The interval only covers
// what the server derives from time, which no event announces: a pending start
// or command expiring when its machine never answers, a live environment
// turning "unreachable" once its daemon goes quiet, and a failed start leaving
// the list when its window passes. An issue with none of these, which is most
// issues, waits for the next event instead of polling (MUL-11105).
export function issueEnvironmentsOptions(wsId: string, issueId: string) {
  return queryOptions({
    queryKey: issueKeys.environments(wsId, issueId),
    queryFn: () => api.listIssueEnvironments(issueId),
    enabled: !!wsId && !!issueId,
    refetchInterval: (query) => {
      const data = query.state.data;
      // A first read that failed keeps retrying.
      if (!data) return 60_000;
      if (
        data.pending_starts.length > 0 ||
        data.environments.some((env) => env.pending_action?.status === "pending")
      ) {
        return 5_000;
      }
      if (data.failed_starts.length > 0 || data.environments.some((env) => env.ended_at === null)) {
        return 60_000;
      }
      return false;
    },
  });
}

// Backs the description editor's fresh-sign download flow: NodeViews resolve
// an attachment id by matching the markdown URL against this list. The list
// is workspace-private metadata and lives on the same cache lifetime as the
// rest of the issue detail surface.
export function issueAttachmentsOptions(issueId: string) {
  return queryOptions({
    queryKey: issueKeys.attachments(issueId),
    queryFn: () => api.listAttachments(issueId),
  });
}

