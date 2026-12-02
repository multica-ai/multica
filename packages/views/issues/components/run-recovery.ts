import { issueBehavesAs } from "@multica/core/issues";
import type { AgentTask, Issue } from "@multica/core/types";
import type { useT } from "../../i18n";
import { failureNeedsAction, isCancelledOutcome } from "../../agents/components/tabs/task-failure";

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

export type IssueStatusRef = Pick<Issue, "status" | "status_category"> & {
  id?: string;
};

export interface RunRecoveryContext {
  /** All tasks loaded for the issue (may include descendant tasks in subtree views). */
  tasks?: readonly AgentTask[];
  /** Owning issue's status metadata, matched by `issue.id` when provided. */
  issue?: IssueStatusRef | null;
}

export type RunRecoveryState =
  | { kind: "none"; allowRetry: boolean }
  | { kind: "retry_queued"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "retry_running"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "retry_completed"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "takeover_queued"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "takeover_running"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "takeover_completed"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "takeover_completed_issue_done"; relatedTask: AgentTask; allowRetry: false }
  | { kind: "insufficient_evidence"; allowRetry: false };

const QUEUED_STATUSES: ReadonlySet<AgentTask["status"]> = new Set([
  "queued",
  "waiting_local_directory",
]);

const RUNNING_STATUSES: ReadonlySet<AgentTask["status"]> = new Set([
  "dispatched",
  "running",
]);

function candidateRank(task: AgentTask): number {
  if (RUNNING_STATUSES.has(task.status)) return 3;
  if (QUEUED_STATUSES.has(task.status)) return 2;
  if (task.status === "completed") return 1;
  return 0;
}

function pickBestRecoveryTask(candidates: readonly AgentTask[]): AgentTask | undefined {
  let best: AgentTask | undefined;
  let bestRank = 0;
  for (const candidate of candidates) {
    const rank = candidateRank(candidate);
    if (rank === 0) continue;
    if (
      !best ||
      rank > bestRank ||
      (rank === bestRank &&
        (candidate.created_at.localeCompare(best.created_at) > 0 ||
          (candidate.created_at === best.created_at && candidate.id.localeCompare(best.id) > 0)))
    ) {
      best = candidate;
      bestRank = rank;
    }
  }
  return best;
}

function isDirectRetryOf(candidate: AgentTask, failedTaskId: string): boolean {
  return (
    candidate.attribution?.retry_of_task_id === failedTaskId ||
    candidate.parent_task_id === failedTaskId
  );
}

function isDirectTakeoverOf(candidate: AgentTask, failedTaskId: string): boolean {
  return (
    candidate.attribution?.evidence?.kind === "delegated_failure" &&
    candidate.attribution?.evidence?.ref_id === failedTaskId
  );
}

/**
 * Derives whether a failed run already has direct recovery evidence (automatic
 * retry or delegated-failure takeover), lacks sufficient linkage evidence to
 * claim recovery or recommend a blind rerun, or can be retried normally.
 *
 * Shared across every run surface (inline timeline, failure comment fallback,
 * sidebar execution log, Runs dialog, and command palette) so retry gating and
 * copy never disagree.
 */
export function resolveRunRecovery(
  task: AgentTask,
  context?: RunRecoveryContext,
): RunRecoveryState {
  if (task.status !== "failed" && task.status !== "cancelled") {
    return { kind: "none", allowRetry: false };
  }

  // Cancelled runs (including system-cancelled failures) keep their own label
  // and remain retryable.
  if (task.status === "cancelled" || isCancelledOutcome(task)) {
    return { kind: "none", allowRetry: true };
  }

  const issue = context?.issue;
  const sameIssueAsContext = Boolean(
    issue && (!issue.id || !task.issue_id || issue.id === task.issue_id),
  );
  const issueIsDone = sameIssueAsContext && issueBehavesAs(issue!, "done");

  const sameIssueTasks = (context?.tasks ?? []).filter(
    (candidate) =>
      candidate.id !== task.id &&
      (!candidate.issue_id || !task.issue_id || candidate.issue_id === task.issue_id),
  );

  // 1. Direct automatic retry linkage.
  const retryTask = pickBestRecoveryTask(
    sameIssueTasks.filter((candidate) => isDirectRetryOf(candidate, task.id)),
  );
  if (retryTask) {
    if (RUNNING_STATUSES.has(retryTask.status)) {
      return { kind: "retry_running", relatedTask: retryTask, allowRetry: false };
    }
    if (QUEUED_STATUSES.has(retryTask.status)) {
      return { kind: "retry_queued", relatedTask: retryTask, allowRetry: false };
    }
    if (retryTask.status === "completed") {
      return { kind: "retry_completed", relatedTask: retryTask, allowRetry: false };
    }
  }

  // 2. Direct delegated-failure coordinator takeover linkage.
  const takeoverTask = pickBestRecoveryTask(
    sameIssueTasks.filter((candidate) => isDirectTakeoverOf(candidate, task.id)),
  );
  if (takeoverTask) {
    if (RUNNING_STATUSES.has(takeoverTask.status)) {
      return { kind: "takeover_running", relatedTask: takeoverTask, allowRetry: false };
    }
    if (QUEUED_STATUSES.has(takeoverTask.status)) {
      return { kind: "takeover_queued", relatedTask: takeoverTask, allowRetry: false };
    }
    if (takeoverTask.status === "completed") {
      return issueIsDone
        ? { kind: "takeover_completed_issue_done", relatedTask: takeoverTask, allowRetry: false }
        : { kind: "takeover_completed", relatedTask: takeoverTask, allowRetry: false };
    }
  }

  // 3. Actionable configuration/permission errors stay explicit and retryable
  // after the operator fixes the underlying setting.
  if (failureNeedsAction(task)) {
    return { kind: "none", allowRetry: true };
  }

  // 4. Insufficient linkage evidence: do not claim takeover or induce a blind
  // rerun when direct evidence is absent on a done issue, a squad/delegated
  // run, an unknown failure, or a legacy row superseded by later work.
  const isUnknownFailure =
    task.failure_reason === "agent_error.unknown" ||
    task.failure_reason === "agent_error";
  const isSquadOrDelegated = Boolean(
    task.attribution?.delegated_from_task_id ||
      task.squad_id ||
      task.is_leader_task,
  );
  const taskEnd = task.completed_at ?? task.created_at;
  const hasLaterCompletedRun = sameIssueTasks.some(
    (candidate) =>
      candidate.status === "completed" &&
      (candidate.completed_at ?? candidate.created_at) >= taskEnd,
  );
  const isLegacyWithoutAttribution = !task.attribution && hasLaterCompletedRun;

  if (issueIsDone || isSquadOrDelegated || isUnknownFailure || isLegacyWithoutAttribution) {
    return { kind: "insufficient_evidence", allowRetry: false };
  }

  return { kind: "none", allowRetry: true };
}

export function runRecoveryLabel(recovery: RunRecoveryState, t: IssuesT): string | null {
  switch (recovery.kind) {
    case "none":
      return null;
    case "takeover_completed_issue_done":
      return t(($) => $.run_recovery.takeover_completed_issue_done);
    case "takeover_completed":
      return t(($) => $.run_recovery.takeover_completed);
    case "takeover_queued":
      return t(($) => $.run_recovery.takeover_queued);
    case "takeover_running":
      return t(($) => $.run_recovery.takeover_running);
    case "retry_queued":
      return t(($) => $.run_recovery.retry_queued);
    case "retry_running":
      return t(($) => $.run_recovery.retry_running);
    case "retry_completed":
      return t(($) => $.run_recovery.retry_completed);
    case "insufficient_evidence":
      return t(($) => $.run_recovery.insufficient_evidence);
  }
}

export function runRecoveryViewLabel(recovery: RunRecoveryState, t: IssuesT): string | null {
  switch (recovery.kind) {
    case "none":
      return null;
    case "takeover_queued":
    case "takeover_running":
    case "takeover_completed":
    case "takeover_completed_issue_done":
      return t(($) => $.run_recovery.view_takeover);
    case "retry_queued":
    case "retry_running":
    case "retry_completed":
    case "insufficient_evidence":
      return t(($) => $.run_recovery.view_run_log);
  }
}

export function isTakeoverRecovery(recovery: RunRecoveryState): boolean {
  return (
    recovery.kind === "takeover_queued" ||
    recovery.kind === "takeover_running" ||
    recovery.kind === "takeover_completed" ||
    recovery.kind === "takeover_completed_issue_done"
  );
}

export function isSettledRecovery(recovery: RunRecoveryState): boolean {
  return (
    recovery.kind === "takeover_completed_issue_done" ||
    recovery.kind === "takeover_completed" ||
    recovery.kind === "retry_completed"
  );
}

export function sameRunRecovery(
  a: RunRecoveryState | undefined,
  b: RunRecoveryState | undefined,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  if (a.kind !== b.kind || a.allowRetry !== b.allowRetry) return false;
  const aRelated = "relatedTask" in a ? a.relatedTask : undefined;
  const bRelated = "relatedTask" in b ? b.relatedTask : undefined;
  return aRelated === bRelated;
}
