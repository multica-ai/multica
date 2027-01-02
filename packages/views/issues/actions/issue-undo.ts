import { useContext } from "react";
import { QueryClientContext, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorCode } from "@multica/core/api";
import { buildIssueStatusCatalog, issueStatusListOptions } from "@multica/core/issue-statuses/queries";
import {
  issueWorkflowKeys,
  resolveProjectWorkflow,
  statusAcceptsHandoff,
  stepHandsOff,
  workflowStep,
} from "@multica/core/issue-workflows/queries";
import { projectKeys } from "@multica/core/projects/queries";
import type {
  BatchUpdateIssuesResponse,
  Issue,
  ListIssueWorkflowsResponse,
  ListProjectsResponse,
  UpdateIssueRequest,
} from "@multica/core/types";
import {
  findCachedIssue,
  revertBatchIssues,
  revertSingleIssue,
  type BatchUndoWrite,
} from "@multica/core/issues/undo";
import { pushWorkspaceUndo } from "../../common/workspace-undo";

/** Read the nearest QueryClient without throwing when rendered outside a provider (e.g. isolated unit tests). */
export function useOptionalQueryClient(): QueryClient | undefined {
  return useContext(QueryClientContext);
}

export type IssueUndoKind =
  | "status"
  | "assignee"
  | "priority"
  | "project"
  | "move"
  | "update";

export interface SingleIssueUndoSnapshot {
  issueId: string;
  identifier: string | null;
  kind: IssueUndoKind;
  previousPatch: UpdateIssueRequest;
  before?: Pick<Issue, "project_id" | "status" | "position" | "assignee_type" | "assignee_id" | "revision">;
}

export interface BatchIssueUndoSnapshot {
  groups: Array<{ ids: string[]; updates: UpdateIssueRequest }>;
  count: number;
  workflowPatches: Map<string, UpdateIssueRequest>;
}

const REVERSIBLE_BATCH_FIELDS = [
  "status",
  "priority",
  "assignee_type",
  "assignee_id",
  "project_id",
  "due_date",
  "start_date",
  "parent_issue_id",
] as const;

type ReversibleBatchField = (typeof REVERSIBLE_BATCH_FIELDS)[number];

function hasOwn(obj: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

function cachedWorkflow(qc: QueryClient, wsId: string, projectId: string) {
  const projects = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId))?.projects;
  const workflows = qc.getQueryData<ListIssueWorkflowsResponse>(issueWorkflowKeys.list(wsId))?.workflows;
  const project = projects?.find((p) => p.id === projectId);
  if (project?.workflow_id && !workflows?.some((w) => w.id === project.workflow_id)) return null;
  return resolveProjectWorkflow(workflows, project);
}

function mayHandOff(qc: QueryClient, wsId: string, projectId: string, ...statuses: string[]) {
  const workflow = cachedWorkflow(qc, wsId, projectId);
  if (workflow) return statuses.some((key) => stepHandsOff(workflowStep(workflow, key)));

  // While the workflow loads, the catalog still rules out parked and terminal steps.
  const entries = qc.getQueryData(issueStatusListOptions(wsId).queryKey)?.statuses;
  const catalog = buildIssueStatusCatalog(entries);
  return statuses.some((key) => statusAcceptsHandoff(key, catalog));
}

/** A project move can remap the column. A status change can hand off in
 * either direction, even if the forward change kept a manual assignee. */
function singleUndoPatch(
  qc: QueryClient,
  wsId: string,
  { before, previousPatch }: SingleIssueUndoSnapshot,
  updated: Issue,
): UpdateIssueRequest | null {
  if (!before) return previousPatch;
  // A gap may include another writer's changes. Never treat them as ours.
  if (
    before.revision !== undefined &&
    updated.revision !== undefined &&
    updated.revision !== before.revision + 1
  ) {
    return null;
  }

  const moved = before.project_id !== updated.project_id;
  const reassigned =
    before.assignee_type !== updated.assignee_type || before.assignee_id !== updated.assignee_id;
  const reenter =
    !moved &&
    before.project_id &&
    before.status !== updated.status &&
    mayHandOff(qc, wsId, before.project_id, before.status);
  if (!moved && !reassigned && !reenter) return previousPatch;

  const patch = { ...previousPatch };
  if (before.status !== updated.status) {
    patch.status = before.status;
    // Without a position the server puts the issue on top of its old column.
    patch.position = before.position;
  }
  if (reassigned || reenter) {
    patch.assignee_type = before.assignee_type ?? null;
    patch.assignee_id = before.assignee_id ?? null;
  }
  if (updated.revision !== undefined) patch.expected_revision = updated.revision;
  return patch;
}

/**
 * Snapshot the previous values of reversible fields before a single-issue
 * mutation or drag-and-drop move runs.
 *
 * Undo boundary:
 * - Included: status, assignee, priority, project, and board/list move
 *   (status/assignee/project/parent/position).
 * - Excluded: create/delete flows, text edits (title/description), blockers,
 *   and duplicate links.
 */
export function captureSingleIssueUndoSnapshot(
  qc: QueryClient | undefined,
  wsId: string,
  issueId: string,
  updates: Partial<UpdateIssueRequest>,
  options: { isMove?: boolean; fallbackIssue?: Issue | null } = {},
): SingleIssueUndoSnapshot | null {
  if (!qc) return null;
  const current =
    findCachedIssue(qc, wsId, issueId) ?? options.fallbackIssue ?? undefined;
  if (!current) return null;

  const previousPatch: UpdateIssueRequest = {};
  const changedKinds: IssueUndoKind[] = [];

  if (
    hasOwn(updates, "status") &&
    updates.status !== undefined &&
    updates.status !== current.status
  ) {
    previousPatch.status = current.status;
    changedKinds.push("status");
  }

  const assigneeChanged =
    (hasOwn(updates, "assignee_type") || hasOwn(updates, "assignee_id")) &&
    ((updates.assignee_type ?? null) !== (current.assignee_type ?? null) ||
      (updates.assignee_id ?? null) !== (current.assignee_id ?? null));
  if (assigneeChanged) {
    previousPatch.assignee_type = current.assignee_type ?? null;
    previousPatch.assignee_id = current.assignee_id ?? null;
    changedKinds.push("assignee");
  }

  if (
    hasOwn(updates, "priority") &&
    updates.priority !== undefined &&
    updates.priority !== current.priority
  ) {
    previousPatch.priority = current.priority;
    changedKinds.push("priority");
  }

  if (
    hasOwn(updates, "project_id") &&
    (updates.project_id ?? null) !== (current.project_id ?? null)
  ) {
    previousPatch.project_id = current.project_id ?? null;
    changedKinds.push("project");
  }

  if (options.isMove) {
    if (
      hasOwn(updates, "parent_issue_id") &&
      (updates.parent_issue_id ?? null) !== (current.parent_issue_id ?? null)
    ) {
      previousPatch.parent_issue_id = current.parent_issue_id ?? null;
    }
    if (
      hasOwn(updates, "position") &&
      updates.position !== undefined &&
      updates.position !== current.position
    ) {
      previousPatch.position = current.position;
    }
  }

  if (Object.keys(previousPatch).length === 0) return null;

  const kind: IssueUndoKind = options.isMove
    ? "move"
    : changedKinds.length === 1
      ? changedKinds[0]!
      : "update";

  return {
    issueId,
    identifier: current.identifier ?? null,
    kind,
    previousPatch,
    before:
      hasOwn(previousPatch, "project_id") || (current.project_id && previousPatch.status)
        ? current
        : undefined,
  };
}

/** Batch writes return outcomes, not issues. An updated field-only write
 * advances the revision once. The single-issue endpoint checks it atomically
 * on undo, so a stale snapshot cannot overwrite a later assignment. */
function batchWorkflowPatch(
  qc: QueryClient,
  wsId: string,
  issue: Issue,
  updates: UpdateIssueRequest,
): UpdateIssueRequest | null {
  if (issue.revision === undefined) return null;
  const restore = { status: issue.status, position: issue.position, expected_revision: issue.revision + 1 };

  // A batch move can remap the column, but never enters its handoff.
  if (updates.project_id !== undefined && updates.project_id !== issue.project_id) {
    if (!updates.project_id) return null;
    const target = cachedWorkflow(qc, wsId, updates.project_id);
    return target?.is_default || workflowStep(target, issue.status) ? null : restore;
  }

  if (!issue.project_id || !updates.status || updates.status === issue.status) return null;
  if (!mayHandOff(qc, wsId, issue.project_id, issue.status, updates.status)) return null;
  return { ...restore, assignee_type: issue.assignee_type, assignee_id: issue.assignee_id };
}

/**
 * Snapshot per-issue previous values before a batch update runs, grouped by
 * identical inverse payload so undo issues the minimum number of batch calls.
 */
export function captureBatchIssueUndoSnapshot(
  qc: QueryClient | undefined,
  wsId: string,
  ids: readonly string[],
  updates: Partial<UpdateIssueRequest>,
  issuesHint?: readonly Issue[],
): BatchIssueUndoSnapshot | null {
  if (!qc) return null;
  const fields = REVERSIBLE_BATCH_FIELDS.filter(
    (field) => hasOwn(updates, field) && updates[field] !== undefined,
  );
  if (fields.length === 0 || ids.length === 0) return null;

  const hintById = issuesHint
    ? new Map(issuesHint.map((issue) => [issue.id, issue]))
    : null;

  const grouped = new Map<string, { ids: string[]; updates: UpdateIssueRequest }>();
  const workflowPatches = new Map<string, UpdateIssueRequest>();
  let count = 0;

  for (const id of ids) {
    const issue = hintById?.get(id) ?? findCachedIssue(qc, wsId, id);
    if (!issue) continue;

    const prev: Record<string, unknown> = {};
    let changed = false;
    for (const field of fields) {
      const prevVal = readReversibleField(issue, field);
      const nextVal = updates[field] ?? null;
      if (prevVal !== nextVal) changed = true;
      prev[field] = prevVal;
    }
    if (!changed) continue;

    // Keep assignee_type and assignee_id paired so restoring never leaves half a tuple.
    if (hasOwn(prev, "assignee_type") || hasOwn(prev, "assignee_id")) {
      prev.assignee_type = issue.assignee_type ?? null;
      prev.assignee_id = issue.assignee_id ?? null;
    }

    const workflow = batchWorkflowPatch(qc, wsId, issue, updates);
    if (workflow) workflowPatches.set(id, workflow);

    const key = JSON.stringify(
      Object.keys(prev)
        .sort()
        .map((k) => [k, prev[k]]),
    );
    const existing = grouped.get(key);
    if (existing) {
      existing.ids.push(id);
    } else {
      grouped.set(key, { ids: [id], updates: prev as UpdateIssueRequest });
    }
    count += 1;
  }

  if (count === 0) return null;
  return { groups: [...grouped.values()], count, workflowPatches };
}

function readReversibleField(
  issue: Issue,
  field: ReversibleBatchField,
): unknown {
  switch (field) {
    case "status":
      return issue.status;
    case "priority":
      return issue.priority;
    case "assignee_type":
      return issue.assignee_type ?? null;
    case "assignee_id":
      return issue.assignee_id ?? null;
    case "project_id":
      return issue.project_id ?? null;
    case "due_date":
      return issue.due_date ?? null;
    case "start_date":
      return issue.start_date ?? null;
    case "parent_issue_id":
      return issue.parent_issue_id ?? null;
  }
}

interface IssueUndoOptions {
  qc: QueryClient;
  wsId: string;
  message: string;
  undoLabel: string;
  undoFailedMessage: string;
  /** Shown when the snapshot pins `expected_revision` and the issue has changed since. */
  undoConflictMessage?: string;
}

function pushIssueUndo(
  { wsId, message, undoLabel, undoFailedMessage, undoConflictMessage }: IssueUndoOptions,
  scope: "issue" | "issue-batch",
  undo: () => Promise<void>,
) {
  return pushWorkspaceUndo({
    workspaceId: wsId,
    scope,
    message,
    undoLabel,
    undo,
    onError: (err) => {
      if (undoConflictMessage && errorCode(err) === "revision_conflict") {
        toast.error(undoConflictMessage);
        return;
      }
      toast.error(
        err instanceof Error && err.message ? err.message : undoFailedMessage,
      );
    },
  });
}

export function pushSingleIssueUndo(
  options: IssueUndoOptions & { snapshot: SingleIssueUndoSnapshot; updatedIssue: Issue },
) {
  const { qc, wsId, snapshot, updatedIssue } = options;
  const patch = singleUndoPatch(qc, wsId, snapshot, updatedIssue);
  if (!patch) {
    toast.success(options.message);
    return;
  }
  const { issueId } = snapshot;
  return pushIssueUndo(options, "issue", async () => {
    await revertSingleIssue(qc, wsId, issueId, patch);
  });
}

export function pushBatchIssueUndo(
  options: IssueUndoOptions & { snapshot: BatchIssueUndoSnapshot; response: BatchUpdateIssuesResponse },
) {
  const { qc, wsId, snapshot, response } = options;
  // Legacy responses only have a count. Retain the original grouped
  // patches there, without speculating about workflow side effects.
  const changed = response.results && new Set(
    response.results.filter((item) => item.outcome === "updated").map((item) => item.issue_id),
  );
  const groups: BatchUndoWrite[] = [];
  for (const group of snapshot.groups) {
    const ids: string[] = [];
    for (const id of group.ids) {
      if (changed && !changed.has(id)) continue;
      const workflow = changed && snapshot.workflowPatches.get(id);
      if (workflow) groups.push({ id, updates: { ...group.updates, ...workflow } });
      else ids.push(id);
    }
    if (ids.length) groups.push({ ids, updates: group.updates });
  }
  if (!groups.length) {
    toast.success(options.message);
    return;
  }
  return pushIssueUndo(options, "issue-batch", () => revertBatchIssues(qc, wsId, groups));
}
