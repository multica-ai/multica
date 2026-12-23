"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import {
  workspaceWaitingSummariesOptions,
  workspaceWakeupSummariesOptions,
} from "@multica/core/issues/wakeups";
import { squadListOptions } from "@multica/core/workspace/queries";
import type {
  AgentTask,
  IssueWaitingSummaryRow,
  IssueWakeupSummaryRow,
} from "@multica/core/types";
import { selectIssueTasks } from "./activity";
import {
  groupExecutionTasksByActor,
  type ExecutionActorRef,
} from "./execution-actors";

export type IssueAgentState = {
  running: boolean;
  agentIds: string[];
  actors: ExecutionActorRef[];
} | null;

export type IssueWaitingWakeup = IssueWaitingSummaryRow | IssueWakeupSummaryRow;

const MAX_TIMEOUT_MS = 2_147_483_647;

type ContinuationWakeupCandidate = Pick<
  IssueWakeupSummaryRow,
  "mode" | "expires_at"
> &
  Partial<
    Pick<
      IssueWakeupSummaryRow,
      "kind" | "next_fire_at" | "condition" | "created_by_agent" | "created_at"
    >
  > & {
    waiting_source?: IssueWaitingSummaryRow["waiting_source"];
    waiting_until?: string | null;
  };

/**
 * Returns the wall-clock timestamp (ms) when THIS specific wakeup row's own
 * schedule/expiry passes (ignoring any longer aggregate `waiting_until` from
 * overlapping continuations).
 */
export function wakeupOwnEndMs(wakeup: ContinuationWakeupCandidate): number | null {
  if (
    wakeup.waiting_source === "child_done" ||
    wakeup.waiting_source === "blockers_done"
  ) {
    return Number.POSITIVE_INFINITY;
  }
  if (wakeup.mode !== "once") return null;
  if (wakeup.expires_at) {
    const expiresMs = Date.parse(wakeup.expires_at);
    return Number.isFinite(expiresMs) ? expiresMs : null;
  }
  if (wakeup.kind === "at" && wakeup.next_fire_at) {
    const fireMs = Date.parse(wakeup.next_fire_at);
    return Number.isFinite(fireMs) ? fireMs : null;
  }
  if (
    wakeup.kind === "event" &&
    wakeup.condition != null &&
    wakeup.created_by_agent
  ) {
    return Number.POSITIVE_INFINITY;
  }
  return null;
}

/**
 * Returns the wall-clock timestamp (ms) when a continuation wakeup stops
 * counting as active autonomous work, `Infinity` when it stays active until
 * disabled/completed without a fixed client deadline, or `null` if the rule
 * is not a continuation wakeup. Matches the server's IssueHasActiveWork
 * predicate (MUL-10815, MUL-11687):
 *  - child_done / blockers_done waiting rows emitted by
 *    GET /api/issue-waiting-summaries while an open child or blocker is active;
 *  - waiting_until (aggregate wait horizon across all overlapping active
 *    continuations on the issue: `null` = unbounded, ISO string = max end);
 *  - one-shot wakeup with expires_at (e.g. --until-pr checks --expires-in 2h);
 *  - one-shot scheduled wakeup (kind="at") with next_fire_at;
 *  - agent-created one-shot platform condition wakeup without expires_at
 *    (tracks the rule's real enabled/expiry lifecycle with no artificial 24h
 *    cutoff).
 */
export function continuationWakeupEndMs(
  wakeup: ContinuationWakeupCandidate,
): number | null {
  if (
    wakeup.waiting_source === "child_done" ||
    wakeup.waiting_source === "blockers_done"
  ) {
    return Number.POSITIVE_INFINITY;
  }
  if (wakeup.waiting_until === null) {
    return Number.POSITIVE_INFINITY;
  }
  if (typeof wakeup.waiting_until === "string" && wakeup.waiting_until) {
    const untilMs = Date.parse(wakeup.waiting_until);
    if (Number.isFinite(untilMs)) return untilMs;
  }
  return wakeupOwnEndMs(wakeup);
}

/**
 * Reports whether a wakeup summary represents an active autonomous continuation
 * matching the server's IssueHasActiveWork predicate (MUL-10815, MUL-11687).
 * Standing continuous rules and raw event wakeups without expires_at are
 * excluded.
 */
export function isContinuationWakeup(
  wakeup: ContinuationWakeupCandidate,
  now = Date.now(),
): boolean {
  const endMs = continuationWakeupEndMs(wakeup);
  return endMs !== null && endMs > now;
}

/**
 * Active waiting signal for an issue, or null. Reads the dedicated workspace
 * waiting summary (covering any-rank self continuation wakeups, overlapping
 * wait durations via `waiting_until`, `child_done`, and `blockers_done`),
 * falling back to the top-3 wakeup preview summaries when the server does not
 * yet expose GET /api/issue-waiting-summaries (404), has not resolved yet, or
 * returned a row without `waiting_until`. Schedules a timer for both the
 * displayed wakeup's expiry (refreshing the summary and switching away from
 * expired labels when another overlapping wait continues) and the aggregate
 * `waiting_until` horizon so the badge clears automatically once all waits end.
 */
const EMPTY_WAITING_ROWS: IssueWaitingSummaryRow[] = [];
const EMPTY_WAKEUP_ROWS: IssueWakeupSummaryRow[] = [];

export function useIssueWaitingWakeup(
  wsId: string,
  issueId: string,
): IssueWaitingWakeup | null {
  const [now, setNow] = useState(() => Date.now());
  const refreshedRowRef = useRef<string | null>(null);

  const selectWaiting = useCallback(
    (rows: IssueWaitingSummaryRow[] | null) => {
      if (rows === null) return null;
      if (!issueId) return EMPTY_WAITING_ROWS;
      const matching = rows.filter(
        (row) => row.issue_id === issueId && continuationWakeupEndMs(row) !== null,
      );
      return matching.length > 0 ? matching : EMPTY_WAITING_ROWS;
    },
    [issueId],
  );
  const { data: waitingData, refetch: refetchWaiting } = useQuery({
    ...workspaceWaitingSummariesOptions(wsId),
    enabled: Boolean(wsId && issueId),
    select: selectWaiting,
  });

  const useFallback = waitingData === undefined || waitingData === null;
  const supplementFromPreviews =
    !useFallback && waitingData.some((row) => row.waiting_until === undefined);
  const activeWaitingRow = useMemo(
    () =>
      !useFallback
        ? (waitingData.find((row) => isContinuationWakeup(row, now)) ?? null)
        : null,
    [useFallback, waitingData, now],
  );
  const activeWaitingOwnEndMs = activeWaitingRow
    ? wakeupOwnEndMs(activeWaitingRow)
    : null;
  const waitingDisplayExpired =
    activeWaitingRow !== null &&
    activeWaitingOwnEndMs !== null &&
    activeWaitingOwnEndMs <= now;

  const selectFallback = useCallback(
    (rows: IssueWakeupSummaryRow[]) => {
      if (!issueId) return EMPTY_WAKEUP_ROWS;
      const matching = rows.filter(
        (row) => row.issue_id === issueId && continuationWakeupEndMs(row) !== null,
      );
      return matching.length > 0 ? matching : EMPTY_WAKEUP_ROWS;
    },
    [issueId],
  );
  const { data: fallbackData = EMPTY_WAKEUP_ROWS } = useQuery({
    ...workspaceWakeupSummariesOptions(wsId),
    enabled: Boolean(
      wsId &&
        issueId &&
        (useFallback || supplementFromPreviews || waitingDisplayExpired),
    ),
    select: selectFallback,
  });

  const active = useMemo<IssueWaitingWakeup | null>(() => {
    if (useFallback) {
      return fallbackData.find((row) => isContinuationWakeup(row, now)) ?? null;
    }
    if (activeWaitingRow) {
      if (!waitingDisplayExpired) {
        return activeWaitingRow;
      }
      // First overlapping wakeup passed while waiting_until is still live:
      // switch immediately to any live preview wakeup (or a generic waiting
      // label while the summary refetches) so we never show an expired time or
      // agent name in the tooltip.
      const nextPreview = fallbackData.find((row) => {
        const own = wakeupOwnEndMs(row);
        return own !== null && own > now;
      });
      if (nextPreview) {
        return {
          ...nextPreview,
          waiting_source: "self",
          waiting_until: activeWaitingRow.waiting_until,
        };
      }
      return {
        ...activeWaitingRow,
        kind: "event",
        event_types: [],
        condition: null,
        next_fire_at: null,
        expires_at: null,
        agent_name: "",
      };
    }
    if (supplementFromPreviews) {
      return fallbackData.find((row) => isContinuationWakeup(row, now)) ?? null;
    }
    return null;
  }, [
    useFallback,
    activeWaitingRow,
    waitingDisplayExpired,
    supplementFromPreviews,
    fallbackData,
    now,
  ]);

  // Refresh the dedicated waiting summary when its displayed wakeup expires
  // while another overlapping wait keeps waiting_until alive.
  useEffect(() => {
    if (!waitingDisplayExpired || !activeWaitingRow || !wsId) return;
    if (refreshedRowRef.current === activeWaitingRow.id) return;
    refreshedRowRef.current = activeWaitingRow.id;
    void refetchWaiting?.();
  }, [waitingDisplayExpired, activeWaitingRow, wsId, refetchWaiting]);

  const nextBoundaryMs = useMemo(() => {
    if (!active) return null;
    const own = wakeupOwnEndMs(active);
    const overall = continuationWakeupEndMs(active);
    if (own !== null && Number.isFinite(own) && own > now) {
      return own;
    }
    if (overall !== null && Number.isFinite(overall) && overall > now) {
      return overall;
    }
    return null;
  }, [active, now]);

  useEffect(() => {
    if (nextBoundaryMs === null) return;
    const remaining = nextBoundaryMs - Date.now();
    if (remaining <= 0) {
      setNow(Date.now());
      return;
    }
    const delay = Math.min(remaining + 50, MAX_TIMEOUT_MS);
    const id = setTimeout(() => setNow(Date.now()), delay);
    return () => clearTimeout(id);
  }, [active?.id, nextBoundaryMs]);

  return active;
}

/** The execution units (squads / standalone agents) running on an issue, or queued when none is running yet. */
export function useIssueAgentState(wsId: string, issueId: string): IssueAgentState {
  const { data: squads } = useQuery({
    ...squadListOptions(wsId),
    enabled: Boolean(wsId && issueId),
  });
  const knownSquadIds = useMemo(
    () => (squads ? new Set(squads.map((s) => s.id)) : null),
    [squads],
  );
  const select = useCallback(
    (snapshot: AgentTask[]) => {
      if (!issueId) return null;
      const { running, queued } = selectIssueTasks(snapshot, issueId);
      const tasks = running.length > 0 ? running : queued;
      if (tasks.length === 0) return null;
      return { running: running.length > 0, tasks };
    },
    [issueId],
  );
  const { data = null } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    enabled: Boolean(issueId),
    select,
  });
  return useMemo(() => {
    if (!data) return null;
    const grouped = groupExecutionTasksByActor(data.tasks, knownSquadIds);
    return {
      running: data.running,
      agentIds: [...new Set(data.tasks.map((task) => task.agent_id))],
      actors: grouped.map(({ type, id }) => ({ type, id })),
    };
  }, [data, knownSquadIds]);
}
