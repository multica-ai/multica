"use client";

import { useCallback, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, errorCode } from "@multica/core/api";
import { NO_PROJECT_ORDER_ID } from "@multica/core/issues/sidebar-list";
import { useUpdateIssue, type UpdateIssueMutationInput } from "@multica/core/issues/mutations";
import { issueKeys } from "@multica/core/issues/queries";
import { findCachedIssue } from "@multica/core/issues/undo";
import {
  projectMoveMayHandOff,
  resolveProjectWorkflow,
  useIssueWorkflows,
} from "@multica/core/issue-workflows";
import type { Issue, Project, UpdateIssueRequest } from "@multica/core/types";
import { useT } from "../../i18n";
import { pushSingleIssueUndo } from "../../issues/actions/issue-undo";

/** A sidebar issue row's drag id. The projects section runs one DndContext
 *  for its project rows; the prefix tells an issue drag apart from a project
 *  row drag, which share the context. */
export const SIDEBAR_ISSUE_DRAG_PREFIX = "sidebar-issue:";

/** A project (or "No project") row's drop target for an issue dragged onto
 *  it, apart from the row's sortable id. */
export const SIDEBAR_ISSUE_TARGET_PREFIX = "issue-target:";

/** Data a dragged sidebar issue row carries. */
export interface SidebarIssueDragData {
  issue: Issue;
}

export const sidebarIssueDragId = (issueId: string) => SIDEBAR_ISSUE_DRAG_PREFIX + issueId;

export function isSidebarIssueDrag(activeId: string): boolean {
  return activeId.startsWith(SIDEBAR_ISSUE_DRAG_PREFIX);
}

/** The drop target id for filing an issue into a project; `null` is "No project". */
export const sidebarIssueTargetId = (projectId: string | null) =>
  SIDEBAR_ISSUE_TARGET_PREFIX + (projectId ?? NO_PROJECT_ORDER_ID);

/** The project a drop target id names. `undefined` when `id` is not an issue
 *  target at all, `null` when it is the "No project" row. */
export function parseSidebarIssueTargetId(id: string): string | null | undefined {
  if (!id.startsWith(SIDEBAR_ISSUE_TARGET_PREFIX)) return undefined;
  const key = id.slice(SIDEBAR_ISSUE_TARGET_PREFIX.length);
  if (!key) return undefined;
  return key === NO_PROJECT_ORDER_ID ? null : key;
}

/**
 * The issue and target project a drop within the projects section resolves
 * to. `null` when the drop is not a sidebar issue landing on another
 * project's target: a drop back onto the issue's own project is a no-op, not
 * a move.
 */
export function resolveSidebarIssueDrop(
  activeId: string,
  overId: string | null,
  dragData: unknown,
): { issue: Issue; targetProjectId: string | null } | null {
  const issue = (dragData as SidebarIssueDragData | undefined)?.issue;
  if (!issue || !isSidebarIssueDrag(activeId) || !overId) return null;
  const targetProjectId = parseSidebarIssueTargetId(overId);
  if (targetProjectId === undefined) return null;
  if ((targetProjectId ?? null) === (issue.project_id ?? null)) return null;
  return { issue, targetProjectId };
}

/** The handoff a drop must confirm before it writes: the target project's
 *  workflow hands off the column the issue lands on, like a status change
 *  would. `cancel` writes nothing; `confirm` moves through the regular issue
 *  update, entering the target column. */
export interface SidebarIssueHandoff {
  issue: Issue;
  project: Project;
  confirm: (options: { stopPreviousRuns: boolean }) => void;
  cancel: () => void;
}

const sameAssignee = (a: Issue, b: Issue) =>
  (a.assignee_type ?? null) === (b.assignee_type ?? null) && (a.assignee_id ?? null) === (b.assignee_id ?? null);

/** Whether two reads agree on everything a project move and its handoff act on. */
const sameMoveInputs = (a: Issue, b: Issue) =>
  (a.project_id ?? null) === (b.project_id ?? null) && a.status === b.status && sameAssignee(a, b);

/**
 * What undoing a project move writes. The request names only the project, but
 * the server may also remap the status onto the target's workflow and a
 * confirmed handoff reassigns the issue, so the patch compares the issue with
 * what the move returned and restores just what changed. `before` must be the
 * revision the move was written on, or someone else's edit in between would
 * read as the move's own. Pinning the returned
 * revision refuses the undo once anyone has edited the issue since.
 */
function projectMoveUndoPatch(before: Issue, moved: Issue): UpdateIssueRequest {
  const patch: UpdateIssueRequest = { project_id: before.project_id ?? null };
  if (moved.status !== before.status) {
    patch.status = before.status;
    // Without a position the server puts the issue on top of its old column.
    patch.position = before.position;
  }
  if (!sameAssignee(before, moved)) {
    patch.assignee_type = before.assignee_type ?? null;
    patch.assignee_id = before.assignee_id ?? null;
  }
  // Older backends return no revision.
  if (moved.revision !== undefined) patch.expected_revision = moved.revision;
  return patch;
}

/**
 * File an issue into another project from the sidebar tree: the same write,
 * undo entry and error toasts a board drag's move goes through. The update
 * changes only the project — no positional anchor, so the issue keeps its
 * manual order — except a confirmed workflow handoff, which enters the
 * target's column. When the target's workflow hands off, the caller shows
 * the same confirmation dialog the issue page's project picker does.
 */
export function useMoveIssueToProject(wsId: string, projects: readonly Project[]) {
  const qc = useQueryClient();
  const updateIssue = useUpdateIssue();
  const { t: tIssues } = useT("issues");
  const { t: tProjects } = useT("projects");
  const { workflows } = useIssueWorkflows(wsId);
  const [pending, setPending] = useState<{ issue: Issue; project: Project } | null>(null);

  const perform = useCallback(
    (
      issue: Issue,
      targetProjectId: string | null,
      options: { enterWorkflowStep?: boolean; stopPreviousRuns?: boolean } = {},
    ) => {
      const input: UpdateIssueMutationInput = {
        id: issue.id,
        project_id: targetProjectId,
        ...(options.enterWorkflowStep ? { enter_workflow_step: true } : {}),
        ...(options.stopPreviousRuns ? { stop_previous_assignee_runs: true } : {}),
      };
      const send = async (before: Issue) => ({
        before,
        moved: await updateIssue.mutateAsync({
          ...input,
          ...(before.revision !== undefined ? { expected_revision: before.revision } : {}),
        }),
      });
      // `issue` is what the user dropped, and what a handoff dialog described.
      // Resolves to null when that no longer holds.
      const write = async () => {
        // Read before the optimistic write replaces the cached project.
        const cached = findCachedIssue(qc, wsId, issue.id);
        const latest = cached && (cached.revision ?? 0) > (issue.revision ?? 0) ? cached : issue;
        if (!sameMoveInputs(issue, latest)) return null;
        try {
          return await send(latest);
        } catch (err) {
          if (errorCode(err) !== "revision_conflict") throw err;
          // Comments and labels advance the revision too, and sidebar rows do
          // not follow those, so retry once unless the move itself is affected.
          const current = await api.getIssue(issue.id);
          return sameMoveInputs(issue, current) ? send(current) : null;
        }
      };
      const reportConflict = () => {
        // A failed update refreshes the other issue lists, not the sidebar's.
        void qc.invalidateQueries({ queryKey: issueKeys.sidebarAll(wsId) });
        toast.error(tIssues(($) => $.revision.conflict));
      };
      void write()
        .then(
          (result) => {
            if (!result) return reportConflict();
            const { before, moved } = result;
            pushSingleIssueUndo({
              qc,
              wsId,
              snapshot: {
                issueId: issue.id,
                identifier: before.identifier ?? null,
                kind: "move",
                previousPatch: projectMoveUndoPatch(before, moved),
              },
              message: tIssues(($) => $.undo.issue_moved),
              undoLabel: tIssues(($) => $.undo.action),
              undoFailedMessage: tIssues(($) => $.undo.failed),
              undoConflictMessage: tIssues(($) => $.revision.conflict),
            });
          },
          (err: unknown) => {
            if (errorCode(err) === "revision_conflict") return reportConflict();
            toast.error(
              err instanceof Error && err.message
                ? err.message
                : tProjects(($) => $.detail.toast_move_issue_failed),
            );
          },
        );
    },
    [qc, updateIssue, tIssues, tProjects, wsId],
  );

  const move = useCallback(
    (issue: Issue, targetProjectId: string | null) => {
      const target = targetProjectId ? projects.find((p) => p.id === targetProjectId) : undefined;
      if (target && projectMoveMayHandOff(resolveProjectWorkflow(workflows, target), issue.status)) {
        setPending({ issue, project: target });
        return;
      }
      perform(issue, targetProjectId);
    },
    [projects, workflows, perform],
  );

  const confirmHandoff = useCallback(
    ({ stopPreviousRuns }: { stopPreviousRuns: boolean }) => {
      const next = pending;
      setPending(null);
      if (next) perform(next.issue, next.project.id, { enterWorkflowStep: true, stopPreviousRuns });
    },
    [pending, perform],
  );
  const cancelHandoff = useCallback(() => setPending(null), []);

  return { move, pendingHandoff: pending, confirmHandoff, cancelHandoff };
}
