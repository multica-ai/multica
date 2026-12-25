"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  hashKey,
  useQueries,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query";
import { statusColumnKeys } from "@multica/core/issues";
import {
  isBuiltInIssueStatus,
} from "@multica/core/issue-statuses";
import type { IssueStatusCatalog } from "@multica/core/issue-statuses";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  issueKeys,
  issueTableRowPageOptions,
} from "@multica/core/issues/queries";
import type { SortDirection, SortField } from "@multica/core/issues/stores/view-store";
import { sortIssues } from "../utils/sort";
import type {
  Issue,
  IssueStatus,
  IssueTableFacetsResponse,
  IssueTableQuerySpec,
  IssueTableRowsResponse,
} from "@multica/core/types";

export interface IssueStatusPageState {
  total: number;
  loaded: number;
  hasMore: boolean;
  isLoading: boolean;
  isFetching: boolean;
  isError: boolean;
  loadMore: () => void;
  retry: () => void;
}

export type IssueStatusPagination = Record<IssueStatus, IssueStatusPageState>;

interface StatusCursorState {
  identity: string;
  cursors: Record<IssueStatus, Array<string | null>>;
}

interface StatusPageTarget {
  status: IssueStatus;
  cursor: string | null;
}

interface StatusBranchData {
  rows: Issue[];
  nextCursor: string | null;
  isLoading: boolean;
  isFetching: boolean;
  isError: boolean;
  headUpdatedAt: number;
  headFetching: boolean;
  /** The head (cursor === null) page alone is still loading with nothing to
   * show. Distinct from `isLoading`, which also accumulates tail pages so the
   * per-branch load-more sentinel can spin. */
  headPending: boolean;
}

// Page each concrete status independently, including custom statuses.
function statusGroupKey(status: IssueStatus) {
  return `status:${status}`;
}

/** Exact-key grouping keeps sibling statuses in independent branches. */
const STATUS_GROUP = { kind: "status" } as const;

function initialCursorState(
  identity: string,
  statuses: readonly IssueStatus[],
): StatusCursorState {
  const cursors = Object.fromEntries(
    statuses.map((status) => [
      status,
      [null],
    ]),
  ) as StatusCursorState["cursors"];
  return { identity, cursors };
}

function rebaseCursorState(
  state: StatusCursorState,
  identity: string,
  statuses: readonly IssueStatus[],
) {
  const current =
    state.identity === identity ? state : initialCursorState(identity, statuses);
  let cursors: StatusCursorState["cursors"] | null = null;
  for (const status of statuses) {
    if ((current.cursors[status]?.length ?? 0) > 0) continue;
    cursors ??= { ...current.cursors };
    cursors[status] = [null];
  }
  return cursors ? { ...current, cursors } : current;
}

/**
 * Per-status totals, never folded into lifecycle categories. The facet is
 * disjunctive, so apply the status filter to it here: keep the selected keys,
 * or drop them when the filter is negated. Unknown keys wait for catalog
 * refresh instead of inflating another column.
 */
function statusCountsFromFacets(
  facets: IssueTableFacetsResponse | undefined,
  catalog: Pick<IssueStatusCatalog, "entryOf" | "isLoaded">,
  selectedStatuses: readonly string[] | undefined,
  negated: boolean,
) {
  const counts = new Map<IssueStatus, number>();
  const selected =
    selectedStatuses && selectedStatuses.length > 0
      ? new Set(selectedStatuses)
      : null;
  const statusFacet = facets?.facets.find((facet) => facet.kind === "status");
  for (const value of statusFacet?.values ?? []) {
    if (selected && selected.has(value.key) === negated) continue;
    if (!isBuiltInIssueStatus(value.key) && !catalog.entryOf(value.key)) continue;
    counts.set(value.key, value.count);
  }
  return counts;
}

export interface IssueStatusBranches {
  enabled: boolean;
  issues: Issue[];
  pagination: IssueStatusPagination;
  total: number;
  isTotalKnown: boolean;
  isLoading: boolean;
  isRefreshing: boolean;
}

interface RelocatedIssueEntry {
  issue: Issue;
  fromStatus: IssueStatus;
  toStatus: IssueStatus;
  facetsAtPatch: IssueTableFacetsResponse | undefined;
  facetsUpdatedAtAtPatch: number;
  targetFetchSeqAtPatch: number;
  rowSettled: boolean;
  patchedAt: number;
}

const EMPTY_COUNT_DELTAS = new Map<IssueStatus, number>();

function statusHeadQueryHash(
  wsId: string,
  query: IssueTableQuerySpec,
  status: IssueStatus,
): string {
  return hashKey(
    issueTableRowPageOptions(wsId, {
      query,
      group: STATUS_GROUP,
      group_key: statusGroupKey(status),
      hierarchy: { enabled: false },
      parent_id: null,
      page: { limit: 50, cursor: null },
    }).queryKey,
  );
}

function statusMatchesQueryFilter(
  status: IssueStatus,
  selectedStatuses: readonly string[] | undefined,
  negated: boolean,
): boolean {
  if (!selectedStatuses || selectedStatuses.length === 0) return true;
  return selectedStatuses.includes(status) !== negated;
}

function insertRelocatedIssues(
  existing: readonly Issue[],
  relocated: readonly { issue: Issue; patchedAt: number }[],
  sort: IssueTableQuerySpec["sort"] | undefined,
  statusOrder: readonly IssueStatus[],
): Issue[] {
  if (relocated.length === 0) return [...existing];
  const field = (sort?.field ?? "position") as SortField;
  const direction = (sort?.direction ?? "asc") as SortDirection;
  const patchedById = new Map(relocated.map((entry) => [entry.issue.id, entry.patchedAt]));
  // Local optimistic patches leave `updated_at` at its pre-edit timestamp until
  // the server responds. Under `updated_at desc`, give relocated issues an
  // effective timestamp at patch time so they land where the server will place
  // them instead of jumping twice on settle.
  const combined = [...existing, ...relocated.map((entry) => entry.issue)];
  if (field === "updated_at") {
    const dir = direction === "desc" ? -1 : 1;
    const effectiveTime = (issue: Issue) => {
      const parsed = new Date(issue.updated_at).getTime();
      const patchedAt = patchedById.get(issue.id);
      return patchedAt !== undefined && direction === "desc"
        ? Math.max(Number.isFinite(parsed) ? parsed : 0, patchedAt)
        : parsed;
    };
    return combined.toSorted((a, b) => dir * (effectiveTime(a) - effectiveTime(b)));
  }
  return sortIssues(combined, field, direction, statusOrder);
}

/**
 * Server-authoritative status branches shared by List and status-grouped
 * Board. Every branch page is the same keyset-paged `/table/rows` contract
 * used by Table; status totals come from the disjunctive status facet, so
 * hidden/empty columns never depend on the loaded card window.
 */
export function useIssueStatusBranches({
  wsId,
  query,
  statuses,
  facets,
  facetsUpdatedAt = 0,
  facetsPending,
  facetsPlaceholder = false,
  facetsFetching,
  relocateLiveStatusPatches = false,
  enabled,
}: {
  wsId: string;
  query: IssueTableQuerySpec;
  statuses: readonly IssueStatus[];
  facets: IssueTableFacetsResponse | undefined;
  facetsUpdatedAt?: number;
  facetsPending: boolean;
  facetsPlaceholder?: boolean;
  facetsFetching: boolean;
  /** Opt-in atomic cross-branch relocation for live status patches (List only). */
  relocateLiveStatusPatches?: boolean;
  enabled: boolean;
}): IssueStatusBranches {
  const queryClient = useQueryClient();
  // Track real server fetches (queryFn completions) per queryHash, distinct
  // from synchronous local cache patches (`qc.setQueryData`, which TanStack
  // Query dispatches with `action.manual === true`). Registered before
  // `useQueries` so initial and refetched completions are never missed.
  const serverFetchSeqRef = useRef(new Map<string, number>());
  useEffect(() => {
    const cache = queryClient.getQueryCache();
    return cache.subscribe((event) => {
      if (
        event.type === "updated" &&
        event.action.type === "success" &&
        !event.action.manual
      ) {
        const hash = event.query.queryHash;
        serverFetchSeqRef.current.set(
          hash,
          (serverFetchSeqRef.current.get(hash) ?? 0) + 1,
        );
      } else if (event.type === "removed") {
        serverFetchSeqRef.current.delete(event.query.queryHash);
      }
    });
  }, [queryClient]);
  const catalog = useIssueStatuses(wsId);
  const group = STATUS_GROUP;
  const identity = useMemo(
    () => JSON.stringify({ wsId, query, group: group.kind }),
    [group.kind, query, wsId],
  );
  const [cursorState, setCursorState] = useState<StatusCursorState>(() =>
    initialCursorState(identity, statuses),
  );
  const activeCursorState = rebaseCursorState(
    cursorState,
    identity,
    statuses,
  );

  useEffect(() => {
    if (cursorState !== activeCursorState) {
      setCursorState(activeCursorState);
    }
  }, [activeCursorState, cursorState]);

  const pageTargets = useMemo<StatusPageTarget[]>(
    () =>
      enabled
        ? statuses.flatMap((status) =>
            (activeCursorState.cursors[status] ?? []).map((cursor) => ({
              status,
              cursor,
            })),
          )
        : [],
    [activeCursorState.cursors, enabled, statuses],
  );
  const scopeIdentity = useMemo(
    () => JSON.stringify({ wsId, scope: query.scope }),
    [query.scope, wsId],
  );
  const headPlaceholderRef = useRef(
    new Map<IssueStatus, IssueTableRowsResponse>(),
  );
  const placeholderScopeRef = useRef(scopeIdentity);
  if (placeholderScopeRef.current !== scopeIdentity) {
    headPlaceholderRef.current.clear();
    placeholderScopeRef.current = scopeIdentity;
  }
  const pageQueries = useMemo(
    () =>
      pageTargets.map(({ status, cursor }) => {
        const placeholder =
          cursor === null ? headPlaceholderRef.current.get(status) : undefined;
        return {
          ...issueTableRowPageOptions(wsId, {
            query,
            group,
            group_key: statusGroupKey(status),
            hierarchy: { enabled: false },
            parent_id: null,
            page: { limit: 50, cursor },
          }),
          // useQueries replaces observers when the query hash changes, so its
          // built-in keepPreviousData cannot bridge a filter/sort transition.
          // Retain only the last settled HEAD per concrete status branch. Tails
          // are deliberately detached; exact facets remain server-owned.
          ...(placeholder ? { placeholderData: () => placeholder } : {}),
          enabled,
        };
      }),
    [enabled, group, pageTargets, query, wsId],
  );
  const pageResults = useQueries({ queries: pageQueries }) as Array<
    UseQueryResult<IssueTableRowsResponse, Error>
  >;
  useEffect(() => {
    const next = new Map(headPlaceholderRef.current);
    for (let index = 0; index < pageTargets.length; index += 1) {
      const target = pageTargets[index];
      const result = pageResults[index];
      if (
        target?.cursor !== null ||
        !result?.data ||
        result.isPlaceholderData ||
        result.isError
      ) {
        continue;
      }
      next.set(target.status, result.data);
    }
    headPlaceholderRef.current = next;
  }, [pageResults, pageTargets]);

  const statusesNegated = query.filters.negate?.includes("statuses") ?? false;
  const statusOrder = useMemo(() => statusColumnKeys(catalog, true), [catalog]);
  // Bridges live status patches (`applyIssueChange`) across the gap before the
  // destination branch and status facets refetch. Kept pure during render:
  // `useMemo` computes `nextBridge` from the committed ref, and `useEffect`
  // persists it after commit.
  const relocatedBridgeRef = useRef<{
    identity: string;
    entries: Map<string, RelocatedIssueEntry>;
  }>({ identity, entries: new Map() });

  const { branchData, countDeltas, nextBridge } = useMemo(() => {
    const result = new Map<IssueStatus, StatusBranchData>();
    for (const status of statuses) {
      result.set(status, {
        rows: [],
        nextCursor: null,
        isLoading: false,
        isFetching: false,
        isError: false,
        headUpdatedAt: 0,
        headFetching: false,
        headPending: false,
      });
    }

    const headFetching = new Set<IssueStatus>();
    for (let index = 0; index < pageTargets.length; index += 1) {
      const target = pageTargets[index];
      const queryResult = pageResults[index];
      if (
        target?.cursor === null &&
        queryResult?.isFetching &&
        (activeCursorState.cursors[target.status]?.length ?? 0) > 1
      ) {
        headFetching.add(target.status);
      }
    }

    const seenByStatus = new Map<IssueStatus, Set<string>>();
    const seenNativeStatus = new Map<string, IssueStatus>();
    const mismatched: Array<{
      fromStatus: IssueStatus;
      toStatus: IssueStatus;
      issue: Issue;
      pageUpdatedAt: number;
    }> = [];

    for (let index = 0; index < pageTargets.length; index += 1) {
      const target = pageTargets[index];
      const queryResult = pageResults[index];
      if (!target || !queryResult) continue;
      // A broad invalidation makes every cursor stale as soon as the head
      // starts refreshing. Hide detached tails immediately; the effect below
      // trims their cursor observers before their responses can re-enter.
      if (target.cursor !== null && headFetching.has(target.status)) continue;

      const current = result.get(target.status);
      if (!current) continue;
      const page = queryResult.data;
      if (page) {
        const seen = seenByStatus.get(target.status) ?? new Set<string>();
        for (const row of page.rows) {
          // Realtime or optimistic writes can patch an issue's status inside
          // its old branch cache before the broad invalidation refetches both
          // branches and facets. Collect mismatches when List relocation is
          // enabled; otherwise drop mismatched rows just like Board expects.
          if (row.issue.status !== target.status) {
            if (relocateLiveStatusPatches) {
              mismatched.push({
                fromStatus: target.status,
                toStatus: row.issue.status,
                issue: row.issue,
                pageUpdatedAt: queryResult.dataUpdatedAt,
              });
            }
            continue;
          }
          if (seen.has(row.issue.id)) continue;
          seen.add(row.issue.id);
          seenNativeStatus.set(row.issue.id, target.status);
          current.rows.push(row.issue);
        }
        seenByStatus.set(target.status, seen);
        current.nextCursor = page.next_cursor;
      }
      current.isLoading ||= queryResult.isPending;
      current.isFetching ||= queryResult.isFetching;
      current.isError ||= queryResult.isError;
      if (target.cursor === null) {
        current.headUpdatedAt = queryResult.dataUpdatedAt;
        current.headFetching = queryResult.isFetching;
        current.headPending = queryResult.isPending;
      }
    }

    if (!relocateLiveStatusPatches) {
      return {
        branchData: result,
        countDeltas: EMPTY_COUNT_DELTAS,
        nextBridge: { identity, entries: new Map<string, RelocatedIssueEntry>() },
      };
    }

    const prevEntries =
      relocatedBridgeRef.current.identity === identity
        ? relocatedBridgeRef.current.entries
        : new Map<string, RelocatedIssueEntry>();
    const nextEntries = new Map<string, RelocatedIssueEntry>();
    const mismatchedIds = new Set(mismatched.map((item) => item.issue.id));
    const getServerFetchSeq = (status: IssueStatus) =>
      serverFetchSeqRef.current.get(statusHeadQueryHash(wsId, query, status)) ?? 0;

    // 1. Carry forward still-in-flight entries, keeping row settlement
    //    (`rowSettled`, confirmed only by native landing or a real server
    //    fetch — never local `setQueryData`) independent from facet summary
    //    confirmation (`facetsRefreshed`), while honoring rollbacks at once.
    for (const [issueId, entry] of prevEntries) {
      const nativeStatus = seenNativeStatus.get(issueId);
      // Rollback (or authoritative move elsewhere): the issue appeared natively
      // in a status other than `entry.toStatus`, so drop both row overlay and
      // optimistic count delta immediately.
      if (nativeStatus !== undefined && nativeStatus !== entry.toStatus) {
        continue;
      }

      const stillMismatched = mismatchedIds.has(issueId);
      const destBranch = result.get(entry.toStatus);
      const destServerFetched =
        destBranch !== undefined &&
        getServerFetchSeq(entry.toStatus) !== entry.targetFetchSeqAtPatch;
      const rowSettled =
        entry.rowSettled ||
        nativeStatus === entry.toStatus ||
        destServerFetched;
      const facetsRefreshed =
        facets !== entry.facetsAtPatch ||
        facetsUpdatedAt !== entry.facetsUpdatedAtAtPatch;
      const rowNeedsBridge = !rowSettled && destBranch !== undefined;

      // Evict only when both row placement and facet summary are confirmed —
      // and while the stale source mismatch is still present, keep the
      // original `facetsAtPatch` anchor so fresh facets cannot be double-counted.
      if (!rowNeedsBridge && facetsRefreshed && !stillMismatched) continue;

      nextEntries.set(
        issueId,
        rowSettled === entry.rowSettled ? entry : { ...entry, rowSettled },
      );
    }

    // 2. Apply live status mismatches observed in source branch caches.
    for (const item of mismatched) {
      const nativeStatus = seenNativeStatus.get(item.issue.id);
      if (nativeStatus !== undefined && nativeStatus !== item.toStatus) continue;
      const existing = nextEntries.get(item.issue.id) ?? prevEntries.get(item.issue.id);
      const sameTarget = existing?.toStatus === item.toStatus;
      const destBranch = result.get(item.toStatus);
      const targetFetchSeqAtPatch = sameTarget
        ? existing.targetFetchSeqAtPatch
        : getServerFetchSeq(item.toStatus);
      const destServerFetched =
        sameTarget &&
        destBranch !== undefined &&
        getServerFetchSeq(item.toStatus) !== targetFetchSeqAtPatch;
      const rowSettled =
        nativeStatus === item.toStatus ||
        destServerFetched;

      nextEntries.set(item.issue.id, {
        issue: item.issue,
        fromStatus: existing?.fromStatus ?? item.fromStatus,
        toStatus: item.toStatus,
        facetsAtPatch: existing?.facetsAtPatch ?? facets,
        facetsUpdatedAtAtPatch: existing?.facetsUpdatedAtAtPatch ?? facetsUpdatedAt,
        targetFetchSeqAtPatch,
        rowSettled,
        patchedAt:
          item.pageUpdatedAt > 0
            ? item.pageUpdatedAt
            : (existing?.patchedAt ?? Date.now()),
      });
    }

    const deltas = new Map<IssueStatus, number>();
    const relocatedByStatus = new Map<
      IssueStatus,
      Array<{ issue: Issue; patchedAt: number }>
    >();

    for (const entry of nextEntries.values()) {
      const destAllowed = statusMatchesQueryFilter(
        entry.toStatus,
        query.filters.statuses,
        statusesNegated,
      );
      const destBranch = result.get(entry.toStatus);
      const destAlreadyHasRow =
        seenByStatus.get(entry.toStatus)?.has(entry.issue.id) ?? false;

      if (!entry.rowSettled && destAllowed && destBranch && !destAlreadyHasRow) {
        const list = relocatedByStatus.get(entry.toStatus) ?? [];
        list.push({ issue: entry.issue, patchedAt: entry.patchedAt });
        relocatedByStatus.set(entry.toStatus, list);
      }

      // Apply optimistic count delta independently of row settlement for as
      // long as the server status facet still reflects the pre-patch snapshot.
      const facetsStillPrePatch =
        facets !== undefined &&
        facets === entry.facetsAtPatch &&
        facetsUpdatedAt === entry.facetsUpdatedAtAtPatch;
      if (facetsStillPrePatch) {
        deltas.set(entry.fromStatus, (deltas.get(entry.fromStatus) ?? 0) - 1);
        if (destAllowed) {
          deltas.set(entry.toStatus, (deltas.get(entry.toStatus) ?? 0) + 1);
        }
      }
    }

    for (const [status, relocated] of relocatedByStatus) {
      const branch = result.get(status);
      if (!branch) continue;
      branch.rows = insertRelocatedIssues(
        branch.rows,
        relocated,
        query.sort,
        statusOrder,
      );
    }

    return {
      branchData: result,
      countDeltas: deltas,
      nextBridge: { identity, entries: nextEntries },
    };
  }, [
    activeCursorState.cursors,
    facets,
    facetsUpdatedAt,
    identity,
    pageResults,
    pageTargets,
    query,
    relocateLiveStatusPatches,
    statusOrder,
    statuses,
    statusesNegated,
    wsId,
  ]);

  useEffect(() => {
    relocatedBridgeRef.current = nextBridge;
  }, [nextBridge]);

  // Once a head page refreshes, its old cursor chain no longer belongs to the
  // current snapshot. Match Table's branch behavior by dropping every tail.
  const headRevisionRef = useRef<{
    identity: string;
    revisions: Partial<Record<IssueStatus, number>>;
  }>({ identity, revisions: {} });
  useEffect(() => {
    const previous =
      headRevisionRef.current.identity === identity
        ? headRevisionRef.current.revisions
        : {};
    const next: Partial<Record<IssueStatus, number>> = {};
    const trim = new Set<IssueStatus>();
    for (const status of statuses) {
      const branch = branchData.get(status);
      if (!branch || branch.headUpdatedAt === 0) continue;
      next[status] = branch.headUpdatedAt;
      const seen = previous[status];
      if (
        (activeCursorState.cursors[status]?.length ?? 0) > 1 &&
        (branch.headFetching ||
          (seen !== undefined && seen !== branch.headUpdatedAt))
      ) {
        trim.add(status);
      }
    }
    headRevisionRef.current = { identity, revisions: next };
    if (trim.size === 0) return;
    setCursorState((previousState) => {
      if (previousState.identity !== identity) return previousState;
      const cursors = { ...previousState.cursors };
      for (const status of trim) cursors[status] = [null];
      return { ...previousState, cursors };
    });
  }, [
    activeCursorState.cursors,
    branchData,
    identity,
    statuses,
  ]);

  const counts = useMemo(() => {
    const base = statusCountsFromFacets(
      facets,
      catalog,
      query.filters.statuses,
      statusesNegated,
    );
    if (countDeltas.size === 0) return base;
    const adjusted = new Map(base);
    for (const [status, delta] of countDeltas) {
      if (delta === 0) continue;
      const next = Math.max(0, (adjusted.get(status) ?? 0) + delta);
      adjusted.set(status, next);
    }
    return adjusted;
  }, [facets, catalog, query.filters.statuses, statusesNegated, countDeltas]);
  const loadMore = useCallback(
    (status: IssueStatus) => {
      const cursor = branchData.get(status)?.nextCursor;
      if (!cursor) return;
      setCursorState((previous) => {
        if (previous.identity !== identity) return previous;
        const current = previous.cursors[status] ?? [null];
        if (current.includes(cursor)) return previous;
        return {
          ...previous,
          cursors: {
            ...previous.cursors,
            [status]: [...current, cursor],
          },
        };
      });
    },
    [branchData, identity],
  );
  const retry = useCallback(
    (status: IssueStatus) => {
      void queryClient.refetchQueries({
        queryKey: issueKeys.tableRows(
          wsId,
          query,
          group,
          statusGroupKey(status),
          false,
          null,
        ),
        exact: false,
        type: "active",
      });
    },
    [group, query, queryClient, wsId],
  );

  const pagination = useMemo<IssueStatusPagination>(() => {
    return Object.fromEntries(
      statusOrder.map((status) => {
        const branch = branchData.get(status);
        const loaded = branch?.rows.length ?? 0;
        const total = counts.get(status) ?? loaded;
        return [
          status,
          {
            total,
            loaded,
            hasMore: enabled && !!branch?.nextCursor,
            isLoading: enabled && (branch?.isLoading ?? false),
            isFetching: enabled && (branch?.isFetching ?? false),
            isError: enabled && (branch?.isError ?? false),
            loadMore: () => loadMore(status),
            retry: () => retry(status),
          },
        ];
      }),
    ) as IssueStatusPagination;
  }, [branchData, counts, enabled, loadMore, retry, statusOrder]);

  const issues = useMemo(
    () => statuses.flatMap((status) => branchData.get(status)?.rows ?? []),
    [branchData, statuses],
  );
  const isTotalKnown = facets?.total !== undefined && !facetsPlaceholder;
  const total = facets?.total ?? issues.length;
  const settledScopeRef = useRef<string | null>(null);
  // Surface-level loading reflects only each branch's HEAD page on the initial
  // load of this scope. Once the surface has settled, incrementally observing
  // another status branch (expanding a collapsed List group or unhiding a
  // hidden column) must keep the surface mounted while that branch renders its
  // own inline loading state, instead of unmounting the whole view into a
  // full-surface skeleton (MUL-11745). Tail (load-more) pages remain owned by
  // each branch's sentinel.
  const headsPending = statuses.some(
    (status) => branchData.get(status)?.headPending,
  );
  const headsFetching = statuses.some(
    (status) => branchData.get(status)?.headFetching,
  );
  const isInitialSettle = enabled && !facetsPending && !headsPending;
  useEffect(() => {
    if (!enabled) {
      settledScopeRef.current = null;
    } else if (isInitialSettle) {
      settledScopeRef.current = scopeIdentity;
    }
  }, [enabled, isInitialSettle, scopeIdentity]);

  const hasSettled = enabled && settledScopeRef.current === scopeIdentity;
  const isLoading =
    enabled && (facetsPending || (!hasSettled && headsPending));

  return {
    enabled,
    issues,
    pagination,
    total,
    isTotalKnown,
    isLoading,
    isRefreshing:
      enabled &&
      !isLoading &&
      (facetsFetching || headsPending || headsFetching),
  };
}
