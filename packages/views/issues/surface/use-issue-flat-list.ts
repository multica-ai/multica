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
import {
  issueKeys,
  issueTableRowPageOptions,
} from "@multica/core/issues/queries";
import type {
  Issue,
  IssueStatus,
  IssueTableQuerySpec,
  IssueTableRowsResponse,
} from "@multica/core/types";
import type { IssueStatusPageState } from "./use-issue-status-branches";

const FLAT_GROUP = { kind: "none" } as const;
const INITIAL_CURSORS: Array<string | null> = [null];
const EMPTY_CURSORS: Array<string | null> = [];

interface FlatCursorState {
  identity: string;
  cursors: Array<string | null>;
}

export interface IssueFlatListBranches {
  enabled: boolean;
  issues: Issue[];
  pagination: IssueStatusPageState;
  total: number;
  isTotalKnown: boolean;
  isLoading: boolean;
  isRefreshing: boolean;
}

/**
 * Server-authoritative ungrouped cursor stream for List view (`listGrouping: "none"`).
 * Reuses the `/table/rows` `group: { kind: "none" }` contract with the same
 * head-placeholder and stale-tail-trimming invariants as `useIssueStatusBranches`.
 */
export function useIssueFlatList({
  wsId,
  query,
  allowedStatuses,
  enabled,
}: {
  wsId: string;
  query: IssueTableQuerySpec;
  /** Uncollapsed visible status set shared with grouped List. Empty means every
   *  status is hidden/filtered out, so no rows request is sent. Also drops live
   *  optimistic status patches outside this set before the head refetch settles. */
  allowedStatuses: readonly IssueStatus[];
  enabled: boolean;
}): IssueFlatListBranches {
  const queryClient = useQueryClient();
  const fetchEnabled = enabled && allowedStatuses.length > 0;
  const identity = useMemo(
    () => hashKey([wsId, query, FLAT_GROUP.kind]),
    [query, wsId],
  );
  const scopeIdentity = useMemo(
    () => hashKey([wsId, query.scope]),
    [query.scope, wsId],
  );
  const [cursorState, setCursorState] = useState<FlatCursorState>(() => ({
    identity,
    cursors: INITIAL_CURSORS,
  }));
  const activeCursors =
    cursorState.identity === identity ? cursorState.cursors : INITIAL_CURSORS;

  useEffect(() => {
    if (cursorState.identity !== identity) {
      setCursorState({ identity, cursors: INITIAL_CURSORS });
    }
  }, [cursorState.identity, identity]);

  const headPlaceholderRef = useRef<IssueTableRowsResponse | undefined>(
    undefined,
  );
  const placeholderScopeRef = useRef(scopeIdentity);
  if (placeholderScopeRef.current !== scopeIdentity) {
    headPlaceholderRef.current = undefined;
    placeholderScopeRef.current = scopeIdentity;
  }

  const pageTargets = fetchEnabled ? activeCursors : EMPTY_CURSORS;
  const headPlaceholder = headPlaceholderRef.current;
  const pageQueries = useMemo(
    () =>
      pageTargets.map((cursor) => ({
        ...issueTableRowPageOptions(wsId, {
          query,
          group: FLAT_GROUP,
          group_key: null,
          hierarchy: { enabled: false },
          parent_id: null,
          page: { limit: 50, cursor },
        }),
        // Pass as a stable value rather than a fresh closure so QueryObserver
        // does not churn on every render (MUL-5477).
        ...(cursor === null && headPlaceholder
          ? { placeholderData: headPlaceholder }
          : {}),
        enabled: fetchEnabled,
      })),
    [fetchEnabled, headPlaceholder, pageTargets, query, wsId],
  );

  const pageResults = useQueries({ queries: pageQueries }) as Array<
    UseQueryResult<IssueTableRowsResponse, Error>
  >;

  const headResult = pageResults[0];
  useEffect(() => {
    if (
      !fetchEnabled ||
      !headResult?.data ||
      headResult.isPlaceholderData ||
      headResult.isError
    ) {
      return;
    }
    headPlaceholderRef.current = headResult.data;
  }, [fetchEnabled, headResult]);

  const allowedSet = useMemo(
    () => new Set<string>(allowedStatuses),
    [allowedStatuses],
  );

  const derived = useMemo(() => {
    if (!fetchEnabled) {
      return {
        rows: [] as Issue[],
        total: 0,
        isTotalKnown: enabled,
        nextCursor: null,
        isLoading: false,
        isFetching: false,
        isError: false,
        headUpdatedAt: 0,
        headFetching: false,
        headPending: false,
      };
    }

    const headFetching =
      Boolean(headResult?.isFetching) && activeCursors.length > 1;
    const headUpdatedAt = headResult?.dataUpdatedAt ?? 0;
    const headPending = Boolean(headResult?.isPending);
    const headTotal = headResult?.data?.total;

    const seen = new Set<string>();
    const rows: Issue[] = [];
    let droppedOptimistic = 0;
    let nextCursor: string | null = null;
    let isLoading = false;
    let isFetching = false;
    let isError = false;

    for (let index = 0; index < pageTargets.length; index += 1) {
      const cursor = pageTargets[index];
      const result = pageResults[index];
      if (!result) continue;
      if (cursor !== null && headFetching) continue;

      const page = result.data;
      if (page) {
        for (const row of page.rows) {
          if (!allowedSet.has(row.issue.status)) {
            droppedOptimistic += 1;
            continue;
          }
          if (seen.has(row.issue.id)) continue;
          seen.add(row.issue.id);
          rows.push(row.issue);
        }
        nextCursor = page.next_cursor;
      }
      isLoading ||= result.isPending;
      isFetching ||= result.isFetching;
      isError ||= result.isError;
    }

    const total =
      headTotal !== undefined
        ? Math.max(0, headTotal - droppedOptimistic)
        : rows.length;

    return {
      rows,
      total,
      isTotalKnown: headTotal !== undefined && !headResult?.isPlaceholderData,
      nextCursor,
      isLoading,
      isFetching,
      isError,
      headUpdatedAt,
      headFetching: Boolean(headResult?.isFetching),
      headPending,
    };
  }, [activeCursors.length, allowedSet, enabled, fetchEnabled, headResult, pageResults, pageTargets]);

  const headRevisionRef = useRef<{ identity: string; updatedAt: number }>({
    identity,
    updatedAt: 0,
  });
  useEffect(() => {
    const previous =
      headRevisionRef.current.identity === identity
        ? headRevisionRef.current.updatedAt
        : 0;
    const shouldTrim =
      activeCursors.length > 1 &&
      derived.headUpdatedAt > 0 &&
      (derived.headFetching ||
        (previous > 0 && previous !== derived.headUpdatedAt));
    headRevisionRef.current = {
      identity,
      updatedAt: derived.headUpdatedAt,
    };
    if (!shouldTrim) return;
    setCursorState((prev) =>
      prev.identity === identity ? { identity, cursors: INITIAL_CURSORS } : prev,
    );
  }, [activeCursors.length, derived.headFetching, derived.headUpdatedAt, identity]);

  const loadMore = useCallback(() => {
    const cursor = derived.nextCursor;
    if (!cursor) return;
    setCursorState((prev) => {
      if (prev.identity !== identity) return prev;
      if (prev.cursors.includes(cursor)) return prev;
      return {
        identity,
        cursors: [...prev.cursors, cursor],
      };
    });
  }, [derived.nextCursor, identity]);

  const retry = useCallback(() => {
    void queryClient.refetchQueries({
      queryKey: issueKeys.tableRows(wsId, query, FLAT_GROUP, null, false, null),
      exact: false,
      type: "active",
    });
  }, [query, queryClient, wsId]);

  const pagination = useMemo<IssueStatusPageState>(
    () => ({
      total: derived.total,
      loaded: derived.rows.length,
      hasMore: enabled && !!derived.nextCursor,
      isLoading: enabled && derived.isLoading,
      isFetching: enabled && derived.isFetching,
      isError: enabled && derived.isError,
      loadMore,
      retry,
    }),
    [
      derived.isError,
      derived.isFetching,
      derived.isLoading,
      derived.nextCursor,
      derived.rows.length,
      derived.total,
      enabled,
      loadMore,
      retry,
    ],
  );

  const isLoading = enabled && derived.headPending;

  return {
    enabled,
    issues: derived.rows,
    pagination,
    total: derived.total,
    isTotalKnown: derived.isTotalKnown,
    isLoading,
    isRefreshing: enabled && !isLoading && derived.headFetching,
  };
}
