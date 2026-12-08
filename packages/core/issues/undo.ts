import type { QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { Issue, UpdateIssueRequest } from "../types";
import {
  applyIssueChange,
  bucketedListEntries,
  flatListEntries,
  invalidateIssueDerivatives,
  invalidateStaleListKeys,
  rollbackIssueChange,
  sidebarListEntries,
} from "./cache-coordinator";
import { flushIssueProjectionRefresh } from "./projection-refresh";
import { issueKeys } from "./queries";
import { issueChangedDims } from "./surface/membership";
import { reconcileIssueFullSnapshotRevision } from "./ws-updaters";

/**
 * Locate an issue in any loaded TanStack Query cache for `wsId`.
 * Used before optimistic writes to capture reversible undo snapshots without
 * coupling callers to which surface owns the issue row.
 */
export function findCachedIssue(
  qc: QueryClient | undefined,
  wsId: string,
  issueId: string,
): Issue | undefined {
  if (!qc) return undefined;
  const detail = qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId));
  if (detail) return detail;
  for (const [, cache] of bucketedListEntries(qc, wsId)) {
    for (const bucket of Object.values(cache.byStatus)) {
      if (!bucket) continue;
      const match = bucket.issues.find((issue) => issue.id === issueId);
      if (match) return match;
    }
  }
  for (const [, cache] of flatListEntries(qc, wsId)) {
    for (const page of cache.pages) {
      const match = page.issues.find((issue) => issue.id === issueId);
      if (match) return match;
    }
  }
  for (const [, cache] of sidebarListEntries(qc, wsId)) {
    const match = cache.issues.find((issue) => issue.id === issueId);
    if (match) return match;
  }
  const childrenCaches = qc.getQueriesData<Issue[]>({
    queryKey: [...issueKeys.all(wsId), "children"],
  });
  for (const [, children] of childrenCaches) {
    const match = children?.find((issue) => issue.id === issueId);
    if (match) return match;
  }
  return undefined;
}

/**
 * Revert a single reversible issue write from a workspace undo entry.
 *
 * Plain async function rather than a hook so it remains valid after the
 * component that made the forward write unmounts (e.g., closing a picker,
 * leaving a detail page, or switching views). Passes `suppress_run: true` so
 * undoing an assignment or status change never spawns a fresh agent run.
 */
export async function revertSingleIssue(
  qc: QueryClient,
  wsId: string,
  id: string,
  previousPatch: UpdateIssueRequest,
): Promise<Issue> {
  const {
    suppress_run: _suppressRun,
    stop_previous_assignee_runs: _stopPreviousAssigneeRuns,
    enter_workflow_step: _enterWorkflowStep,
    duplicate_of_issue_id: _duplicateOfIssueId,
    description: _description,
    description_base: _descriptionBase,
    blocked_by: _blockedBy,
    remove_blocked_by: _removeBlockedBy,
    title_base: _titleBase,
    expected_revision: _expectedRevision,
    ...optimisticPatch
  } = previousPatch;

  void qc.cancelQueries({ queryKey: issueKeys.list(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) });
  void qc.cancelQueries({ queryKey: issueKeys.tableAll(wsId) });

  const prevDetail = qc.getQueryData<Issue>(issueKeys.detail(wsId, id));
  const change = applyIssueChange(qc, wsId, id, optimisticPatch as Partial<Issue>, {
    changed: issueChangedDims(optimisticPatch, prevDetail),
    baseIssue: prevDetail,
  });

  try {
    const serverIssue = await api.updateIssue(id, {
      ...previousPatch,
      suppress_run: true,
    });
    const { properties: _staleBag, ...reconcilable } = serverIssue;
    const reconcile = applyIssueChange(
      qc,
      wsId,
      serverIssue.id,
      reconcilable as typeof serverIssue,
      {
        changed: issueChangedDims(previousPatch, serverIssue),
        baseIssue: serverIssue,
        acceptCurrent: (current) =>
          current.revision === undefined ||
          (serverIssue.revision !== undefined &&
            serverIssue.revision > current.revision),
      },
    );
    reconcileIssueFullSnapshotRevision(qc, wsId, serverIssue.id, serverIssue.revision);
    invalidateStaleListKeys(qc, reconcile.staleKeys);
    return serverIssue;
  } catch (err) {
    rollbackIssueChange(qc, wsId, id, change);
    void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
    void qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    throw err;
  } finally {
    invalidateIssueDerivatives(qc, wsId, {
      statusOrProjectChanged:
        previousPatch.status !== undefined ||
        Object.prototype.hasOwnProperty.call(previousPatch, "project_id"),
    });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    invalidateStaleListKeys(qc, change.staleKeys);
    flushIssueProjectionRefresh(qc, wsId);
  }
}

/**
 * Revert a batch issue update by applying each grouped previous-value patch
 * with `suppress_run: true`. Plain async function for caller-unmount safety.
 */
export async function revertBatchIssues(
  qc: QueryClient,
  wsId: string,
  groups: ReadonlyArray<{ ids: string[]; updates: UpdateIssueRequest }>,
): Promise<void> {
  if (groups.length === 0) return;
  const allIds = groups.flatMap((group) => group.ids);
  const statusOrProjectChanged = groups.some(
    (group) =>
      group.updates.status !== undefined ||
      Object.prototype.hasOwnProperty.call(group.updates, "project_id"),
  );
  try {
    await Promise.all(
      groups.map((group) =>
        api.batchUpdateIssues(group.ids, {
          ...group.updates,
          suppress_run: true,
        }),
      ),
    );
  } finally {
    void qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    for (const id of allIds) {
      void qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
    }
    invalidateIssueDerivatives(qc, wsId, { statusOrProjectChanged });
    flushIssueProjectionRefresh(qc, wsId);
  }
}
