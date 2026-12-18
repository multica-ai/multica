"use client";

import { memo, useCallback, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CirclePause } from "@multica/ui/icons";
import { toast } from "sonner";
import type { Issue } from "@multica/core/types";
import { isIssueWaiting } from "../utils/waiting";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useProjectWorkflow, stepHandsOff, workflowStep } from "@multica/core/issue-workflows";
import { useUpdateIssue } from "@multica/core/issues/mutations";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { agentListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import { errorCode } from "@multica/core/api";
import { Button } from "@multica/ui/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { useStatusLabel } from "../utils/status-label";
import { selectIssueTasks, type IssueTaskGroups } from "../surface/activity";
import { WorkflowHandoffConfirmDialog } from "../../workflows/handoff-confirm-dialog";

const EMPTY_GROUPS: IssueTaskGroups = { running: [], queued: [] };

/**
 * Standby banner shown above an issue's title when an agent or squad is
 * assigned while the issue sits in a parked status with no active run.
 *
 * Gives the user an immediate, honest explanation and a one-click path to move
 * the issue to Todo (directly bypassing the redundant run-confirm modal, while
 * still honoring any project workflow handoff confirmation on `todo`).
 */
export function IssueStandbyBanner({
  issue,
  guest = false,
}: {
  issue: Issue;
  guest?: boolean;
}) {
  const wsId = useWorkspaceId();
  const { isParked } = useIssueStatuses(wsId);
  const isAgentLike =
    (issue.assignee_type === "agent" || issue.assignee_type === "squad") &&
    !!issue.assignee_id;
  if (guest || !isAgentLike || !isParked(issue.status)) return null;
  return <IssueStandbyBannerContent issue={issue} wsId={wsId} />;
}

function IssueStandbyBannerContent({
  issue,
  wsId,
}: {
  issue: Issue;
  wsId: string;
}) {
  const { t } = useT("issues");
  const labelOf = useStatusLabel(wsId);
  const { getActorName } = useActorName();
  const updateIssue = useUpdateIssue();
  const [handoffConfirmOpen, setHandoffConfirmOpen] = useState(false);

  const selectTasks = useCallback(
    (snapshot: Parameters<typeof selectIssueTasks>[0]) => selectIssueTasks(snapshot, issue.id),
    [issue.id],
  );
  const { data: taskGroups = EMPTY_GROUPS } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    select: selectTasks,
  });

  const { data: agents } = useQuery(agentListOptions(wsId));
  const { data: squads } = useQuery({
    ...squadListOptions(wsId),
    enabled: issue.assignee_type === "squad",
  });
  const workflow = useProjectWorkflow(wsId, issue.project_id ?? undefined);

  if (taskGroups.running.length > 0 || taskGroups.queued.length > 0) return null;

  const assigneeName = getActorName(issue.assignee_type!, issue.assignee_id!);
  const statusName = labelOf(issue.status);
  const waiting = isIssueWaiting(issue);

  const runnerId =
    issue.assignee_type === "squad"
      ? squads
        ? squads.find((s) => s.id === issue.assignee_id)?.leader_id ?? null
        : undefined
      : issue.assignee_id;
  const runner =
    runnerId === undefined || !agents
      ? undefined
      : agents.find((a) => a.id === runnerId) ?? null;
  const unavailable =
    runner !== undefined && (!runner || !runner.runtime_id || !!runner.archived_at);

  const message = waiting
    ? t(($) => $.parked_status.banner_blocked, { name: assigneeName, status: statusName })
    : unavailable
      ? t(($) => $.parked_status.banner_unavailable, { name: assigneeName, status: statusName })
      : t(($) => $.parked_status.banner_agent, { name: assigneeName, status: statusName });

  const actionLabel =
    waiting || unavailable
      ? t(($) => $.parked_status.banner_move_to_todo)
      : t(($) => $.parked_status.banner_move_and_start);

  const todoMayHandOff =
    (!!issue.project_id && !workflow) ||
    (!!workflow && stepHandsOff(workflowStep(workflow, "todo")));

  const moveToTodo = (stopPreviousRuns = false) => {
    updateIssue.mutate(
      {
        id: issue.id,
        status: "todo",
        ...(stopPreviousRuns ? { stop_previous_assignee_runs: true } : {}),
      },
      {
        onError: (err) => {
          toast.error(
            errorCode(err) === "revision_conflict"
              ? t(($) => $.revision.conflict)
              : err instanceof Error && err.message
                ? err.message
                : t(($) => $.detail.update_failed),
          );
        },
      },
    );
  };

  return (
    <>
      <div
        role="status"
        data-testid="issue-standby-banner"
        className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-md border border-warning/25 bg-warning/5 py-1.5 pl-3 pr-2 text-caption"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <CirclePause className="size-4 shrink-0 text-warning" aria-hidden="true" />
          <span className="min-w-0 text-foreground">{message}</span>
        </div>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          className="shrink-0"
          disabled={updateIssue.isPending}
          onClick={() => {
            if (todoMayHandOff) {
              setHandoffConfirmOpen(true);
              return;
            }
            moveToTodo();
          }}
        >
          {actionLabel}
        </Button>
      </div>
      {todoMayHandOff && (
        <WorkflowHandoffConfirmDialog
          issue={handoffConfirmOpen ? issue : null}
          toStatus="todo"
          onCancel={() => setHandoffConfirmOpen(false)}
          onConfirm={({ stopPreviousRuns }) => {
            setHandoffConfirmOpen(false);
            moveToTodo(stopPreviousRuns);
          }}
        />
      )}
    </>
  );
}

/**
 * Quiet paused marker for list rows and board cards when an agent/squad is
 * assigned on a parked status with no active run. Keeps the board scannable so
 * paused agent assignments are never mistaken for running or stuck work.
 */
export const IssueParkedMarker = memo(function IssueParkedMarker({
  issue,
  className,
}: {
  issue: Issue;
  className?: string;
}) {
  const wsId = useWorkspaceId();
  const { isParked } = useIssueStatuses(wsId);

  const isAgentLike =
    (issue.assignee_type === "agent" || issue.assignee_type === "squad") &&
    !!issue.assignee_id;
  if (!isAgentLike || !isParked(issue.status)) return null;

  return <IssueParkedMarkerContent issue={issue} wsId={wsId} className={className} />;
});

function IssueParkedMarkerContent({
  issue,
  wsId,
  className,
}: {
  issue: Issue;
  wsId: string;
  className?: string;
}) {
  const { t } = useT("issues");
  const labelOf = useStatusLabel(wsId);
  const { getActorName } = useActorName();

  const selectTasks = useCallback(
    (snapshot: Parameters<typeof selectIssueTasks>[0]) => selectIssueTasks(snapshot, issue.id),
    [issue.id],
  );
  const { data: taskGroups = EMPTY_GROUPS } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    select: selectTasks,
  });

  if (taskGroups.running.length > 0 || taskGroups.queued.length > 0) {
    return null;
  }

  const tooltip = t(($) => $.parked_status.paused_tooltip, {
    name: getActorName(issue.assignee_type!, issue.assignee_id!),
    status: labelOf(issue.status),
  });

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            data-testid="issue-parked-marker"
            className={cn(
              "inline-flex shrink-0 items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5 text-micro text-muted-foreground",
              className,
            )}
          >
            <CirclePause className="size-3 shrink-0" aria-hidden="true" />
            <span>{t(($) => $.parked_status.paused_badge)}</span>
          </span>
        }
      />
      <TooltipContent>{tooltip}</TooltipContent>
    </Tooltip>
  );
}
