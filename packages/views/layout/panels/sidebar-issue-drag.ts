"use client";

import { useCallback } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorCode } from "@multica/core/api";
import {
  NO_PROJECT_ORDER_ID,
  NO_PROJECT_SIDEBAR_SOURCE,
  projectSidebarSource,
} from "@multica/core/issues/sidebar-list";
import { issueKeys } from "@multica/core/issues/queries";
import { useUpdateIssue, type UpdateIssueMutationInput } from "@multica/core/issues/mutations";
import type { Issue, ListIssuesResponse } from "@multica/core/types";
import { useT } from "../../i18n";
import {
  captureSingleIssueUndoSnapshot,
  pushSingleIssueUndo,
} from "../../issues/actions/issue-undo";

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

/** A candidate drop target's measured sidebar rectangle. */
export interface SidebarIssueTargetZone {
  id: string;
  top: number;
  bottom: number;
}

/**
 * Which target owns the sidebar's vertical space at `y`. A target's zone
 * runs from its row's top edge to the next target's top edge, so hovering
 * over a project's own issue rows or the gaps below its row still files
 * into that project — not only the row itself. The last target owns just
 * its row. `null` above the first or below the last target, where nothing
 * is under the pointer.
 */
export function sidebarIssueTargetZoneAt(y: number, zones: SidebarIssueTargetZone[]): string | null {
  const sorted = [...zones].sort((a, b) => a.top - b.top);
  for (let i = 0; i < sorted.length; i++) {
    const zone = sorted[i];
    if (!zone) continue;
    const next = sorted[i + 1];
    const zoneEnd = next ? next.top : zone.bottom;
    if (y >= zone.top && y < zoneEnd) return zone.id;
  }
  return null;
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

/**
 * The issue to anchor an "append at the end" move to: the highest-positioned
 * loaded issue of the target sidebar source, excluding the moved one. The
 * sidebar loads a first page, so this is the end of what the viewer sees; a
 * target with nothing loaded yields `null`, and the move then keeps the
 * issue's position (the server derives none without anchors).
 */
export function lastVisibleSidebarIssueId(
  qc: QueryClient,
  wsId: string,
  source: string,
  excludeIssueId: string,
): string | null {
  const prefix = issueKeys.sidebarAll(wsId);
  let best: { id: string; position: number } | null = null;
  for (const [key, data] of qc.getQueriesData<ListIssuesResponse>({ queryKey: prefix })) {
    if (key[prefix.length] !== source) continue;
    for (const issue of data?.issues ?? []) {
      if (issue.id === excludeIssueId) continue;
      if (!best || issue.position > best.position) best = { id: issue.id, position: issue.position };
    }
  }
  return best?.id ?? null;
}

/**
 * File an issue into another project from the sidebar tree: the same write,
 * undo entry and error toasts a board drag's move goes through. The issue
 * appends after the target's last visible issue; with nothing loaded the
 * project change alone is the move.
 */
export function useMoveIssueToProject(wsId: string) {
  const qc = useQueryClient();
  const updateIssue = useUpdateIssue();
  const { t } = useT("issues");
  return useCallback(
    (issue: Issue, targetProjectId: string | null) => {
      const source =
        targetProjectId === null ? NO_PROJECT_SIDEBAR_SOURCE : projectSidebarSource(targetProjectId);
      const input: UpdateIssueMutationInput = {
        id: issue.id,
        project_id: targetProjectId,
        move_intent: {
          before_id: lastVisibleSidebarIssueId(qc, wsId, source, issue.id),
          after_id: null,
        },
      };
      const { id: _id, move_intent: _moveIntent, ...undoUpdates } = input;
      const undoSnapshot = captureSingleIssueUndoSnapshot(qc, wsId, issue.id, undoUpdates, {
        isMove: true,
        fallbackIssue: issue,
      });
      void updateIssue
        .mutateAsync(input)
        .then(
          () => {
            if (qc && undoSnapshot) {
              pushSingleIssueUndo({
                qc,
                wsId,
                snapshot: undoSnapshot,
                message: t(($) => $.undo.issue_moved),
                undoLabel: t(($) => $.undo.action),
                undoFailedMessage: t(($) => $.undo.failed),
              });
            }
          },
          (err: unknown) => {
            toast.error(
              errorCode(err) === "revision_conflict"
                ? t(($) => $.revision.conflict)
                : err instanceof Error && err.message
                  ? err.message
                  : t(($) => $.detail.move_issue_failed),
            );
          },
        );
    },
    [qc, updateIssue, t, wsId],
  );
}
