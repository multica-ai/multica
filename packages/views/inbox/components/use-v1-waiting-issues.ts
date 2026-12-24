"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { workspaceWaitingSummariesOptions } from "@multica/core/issues/wakeups";
import { useIsGuest } from "@multica/core/permissions";
import type { IssueWaitingSummaryRow } from "@multica/core/types";
import {
  continuationWakeupEndMs,
  isContinuationWakeup,
  wakeupOwnEndMs,
} from "../../issues/surface/use-issue-agent-state";
import { inboxListLoad } from "./use-filtered-inbox-rows";

const MAX_TIMEOUT_MS = 2_147_483_647;
const EMPTY_WAITING_MAP: ReadonlyMap<string, IssueWaitingSummaryRow> = new Map();
const EMPTY_WAITING_IDS: ReadonlySet<string> = new Set();

/**
 * Indexes active continuation waiting rows by `issue_id`, dropping any row
 * whose aggregate wait horizon has already passed at `now`.
 */
export function buildActiveWaitingMap(
  rows: readonly IssueWaitingSummaryRow[] | null | undefined,
  now = Date.now(),
): ReadonlyMap<string, IssueWaitingSummaryRow> {
  if (!rows || rows.length === 0) return EMPTY_WAITING_MAP;
  let map: Map<string, IssueWaitingSummaryRow> | null = null;
  for (const row of rows) {
    if (!isContinuationWakeup(row, now)) continue;
    if (!map) map = new Map();
    if (!map.has(row.issue_id)) {
      map.set(row.issue_id, row);
    }
  }
  return map ?? EMPTY_WAITING_MAP;
}

export interface V1WaitingIssuesState {
  waitingByIssueId: ReadonlyMap<string, IssueWaitingSummaryRow>;
  waitingIssueIds: ReadonlySet<string>;
  isLoading: boolean;
  /** Never loaded: an empty map does not mean nothing is waiting. */
  failed: boolean;
  retry: () => void;
  retrying: boolean;
}

/**
 * Workspace-wide active one-shot continuation waiting state for Multica 1.0
 * Inbox and V1 Sidebar (e.g. waiting for PR checks/merge/conflicts, scheduled
 * `at` resume, `child_done`, or `blockers_done`).
 *
 * Schedules a single timer for the earliest finite wait boundary across all
 * active rows so expired waits clear promptly without per-row timers, and
 * refreshes the summary if an overlapping wait's displayed rule passes while
 * its aggregate `waiting_until` horizon remains live.
 */
export function useV1WaitingIssues(
  wsId: string | undefined,
  enabled: boolean,
): V1WaitingIssuesState {
  const safeWsId = wsId ?? "";
  const isGuest = useIsGuest(safeWsId);
  const canQuery = enabled && !isGuest && !!safeWsId;
  const [now, setNow] = useState(() => Date.now());
  const refreshedExpiredKeyRef = useRef<string | null>(null);

  const query = useQuery({
    ...workspaceWaitingSummariesOptions(safeWsId),
    enabled: canQuery,
  });
  const { data, refetch } = query;
  const failed = canQuery && inboxListLoad(query) === "failed";

  const waitingByIssueId = useMemo(
    () => (canQuery ? buildActiveWaitingMap(data, now) : EMPTY_WAITING_MAP),
    [canQuery, data, now],
  );

  const waitingIssueIds = useMemo<ReadonlySet<string>>(
    () => (waitingByIssueId.size > 0 ? new Set(waitingByIssueId.keys()) : EMPTY_WAITING_IDS),
    [waitingByIssueId],
  );

  const { nextBoundaryMs, expiredDisplayKey } = useMemo(() => {
    let earliest: number | null = null;
    const expiredIds: string[] = [];
    for (const row of waitingByIssueId.values()) {
      const own = wakeupOwnEndMs(row);
      const overall = continuationWakeupEndMs(row);
      if (own !== null && Number.isFinite(own)) {
        if (own > now) {
          earliest = earliest === null ? own : Math.min(earliest, own);
        } else {
          expiredIds.push(row.id);
        }
      }
      if (overall !== null && Number.isFinite(overall) && overall > now) {
        earliest = earliest === null ? overall : Math.min(earliest, overall);
      }
    }
    return {
      nextBoundaryMs: earliest,
      expiredDisplayKey: expiredIds.length > 0 ? expiredIds.sort().join(",") : null,
    };
  }, [waitingByIssueId, now]);

  useEffect(() => {
    if (!canQuery || !expiredDisplayKey) {
      refreshedExpiredKeyRef.current = null;
      return;
    }
    if (refreshedExpiredKeyRef.current === expiredDisplayKey) return;
    refreshedExpiredKeyRef.current = expiredDisplayKey;
    void refetch();
  }, [canQuery, expiredDisplayKey, refetch]);

  useEffect(() => {
    if (!canQuery || nextBoundaryMs === null) return;
    const remaining = nextBoundaryMs - Date.now();
    if (remaining <= 0) {
      setNow(Date.now());
      return;
    }
    const delay = Math.min(remaining + 50, MAX_TIMEOUT_MS);
    const id = setTimeout(() => setNow(Date.now()), delay);
    return () => clearTimeout(id);
  }, [canQuery, nextBoundaryMs]);

  return {
    waitingByIssueId,
    waitingIssueIds,
    isLoading: canQuery && query.isLoading && !failed,
    failed,
    retry: () => void refetch(),
    retrying: query.isFetching,
  };
}
