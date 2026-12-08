"use client";

import { useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { workspaceWakeupSummariesOptions } from "@multica/core/issues/wakeups";
import { squadListOptions } from "@multica/core/workspace/queries";
import type { AgentTask, IssueWakeupSummaryRow } from "@multica/core/types";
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

/**
 * Reports whether a wakeup summary represents an active autonomous continuation
 * (an unexpired one-shot wakeup such as --until-pr checks, matching the
 * server's IssueHasActiveWork predicate in MUL-10815). Standing continuous
 * rules and stale wakeups without expires_at are excluded.
 */
export function isContinuationWakeup(
  wakeup: Pick<IssueWakeupSummaryRow, "mode" | "expires_at">,
  now = Date.now(),
): boolean {
  if (wakeup.mode !== "once" || !wakeup.expires_at) return false;
  const expiresMs = Date.parse(wakeup.expires_at);
  return Number.isFinite(expiresMs) && expiresMs > now;
}

/** First active continuation wakeup on an issue, or null. */
export function useIssueWaitingWakeup(
  wsId: string,
  issueId: string,
): IssueWakeupSummaryRow | null {
  const select = useCallback(
    (rows: IssueWakeupSummaryRow[]) => {
      if (!issueId) return null;
      const now = Date.now();
      return (
        rows.find(
          (row) => row.issue_id === issueId && isContinuationWakeup(row, now),
        ) ?? null
      );
    },
    [issueId],
  );
  const { data = null } = useQuery({
    ...workspaceWakeupSummariesOptions(wsId),
    enabled: Boolean(wsId && issueId),
    select,
  });
  return data;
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
