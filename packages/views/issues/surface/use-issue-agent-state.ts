"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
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
 * returned a row without `waiting_until`. Schedules a single timer for bounded
 * expiries so the waiting badge clears automatically once all active waits
 * expire even before the next refetch.
 */
const EMPTY_WAITING_ROWS: IssueWaitingSummaryRow[] = [];
const EMPTY_WAKEUP_ROWS: IssueWakeupSummaryRow[] = [];

export function useIssueWaitingWakeup(
  wsId: string,
  issueId: string,
): IssueWaitingWakeup | null {
  const [now, setNow] = useState(() => Date.now());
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
  const { data: waitingData } = useQuery({
    ...workspaceWaitingSummariesOptions(wsId),
    enabled: Boolean(wsId && issueId),
    select: selectWaiting,
  });

  const useFallback = waitingData === undefined || waitingData === null;
  const supplementFromPreviews =
    !useFallback && waitingData.some((row) => row.waiting_until === undefined);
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
    enabled: Boolean(wsId && issueId && (useFallback || supplementFromPreviews)),
    select: selectFallback,
  });

  const candidates = useMemo<IssueWaitingWakeup[]>(() => {
    if (useFallback) return fallbackData;
    if (supplementFromPreviews && fallbackData.length > 0) {
      return [...waitingData, ...fallbackData];
    }
    return waitingData;
  }, [useFallback, supplementFromPreviews, waitingData, fallbackData]);

  const active = useMemo(
    () => candidates.find((row) => isContinuationWakeup(row, now)) ?? null,
    [candidates, now],
  );
  const activeEndMs = active ? continuationWakeupEndMs(active) : null;

  useEffect(() => {
    if (activeEndMs === null || !Number.isFinite(activeEndMs)) return;
    const remaining = activeEndMs - Date.now();
    if (remaining <= 0) {
      setNow(Date.now());
      return;
    }
    const delay = Math.min(remaining + 50, MAX_TIMEOUT_MS);
    const id = setTimeout(() => setNow(Date.now()), delay);
    return () => clearTimeout(id);
  }, [active?.id, activeEndMs]);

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
