"use client";

import { useCallback } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { isOwnIssue } from "@multica/core/issues/ownership";
import type { InboxItem } from "@multica/core/types";
import { agentListOptions } from "@multica/core/workspace/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import {
  undoUnsubscribeArchiveInbox,
  useUnsubscribeArchiveInbox,
  type InboxUnsubscribeScope,
} from "@multica/core/inbox/mutations";
import { useT } from "../../i18n";
import { beginInboxUndoAction, toastInboxUndo } from "./inbox-undo-toast";

/**
 * Whether a list row offers "unsubscribe & archive": it is about an issue
 * that is not the viewer's own (see `isOwnIssue`). Rows from a server that
 * predates the issue projection carry no assignee and are not offered, since
 * an own issue cannot be told apart there.
 */
export function useInboxUnsubscribable(wsId: string) {
  const { data: agents, isSuccess } = useQuery(agentListOptions(wsId));
  return useCallback(
    (item: InboxItem) =>
      !!item.issue_id &&
      isSuccess &&
      item.recipient_type === "member" &&
      item.issue_assignee_type !== undefined &&
      !isOwnIssue(
        { assignee_type: item.issue_assignee_type, assignee_id: item.issue_assignee_id },
        item.recipient_id,
        agents ?? [],
      ),
    [isSuccess, agents],
  );
}

export interface UnsubscribeArchiveTarget {
  /** The inbox item to archive. */
  id: string;
  /** The issue to leave. */
  issueId: string;
}

/**
 * "Unsubscribe & archive" with the confirmation every surface shares. Undo is
 * offered for a single issue only: a subtree opt-out tombstones every
 * descendant, and one issue's undo would not bring those back.
 *
 * Its row is the issue's, which the surface leaves (`useLeaveInboxRow`); an
 * undo or a failure returns it, so a row the user stayed on can be kept in
 * place again.
 *
 * The toasts hang off the mutation itself, not the `mutate` call: every
 * surface moves on to the next notification straight away, which unmounts the
 * caller before the request settles.
 */
export function useUnsubscribeArchive() {
  const { t } = useT("inbox");
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const failed = (fallback: string) => (err: unknown) =>
    toast.error(err instanceof Error && err.message ? err.message : fallback);
  const returnRow = (issueId: string) => {
    const store = useInboxSelectionStore.getState();
    store.returnRow(wsId, issueId);
    store.clearLastCleared(wsId, issueId);
  };
  const { mutate } = useUnsubscribeArchiveInbox({
    onSuccess: ({ id, issueId, scope, undoTurn }) => {
      const description = t(($) => $.toasts.unsubscribed_hint);
      if (scope === "subtree") {
        toast.success(t(($) => $.toasts.unsubscribed_archived_subtree), { description });
        return;
      }
      toastInboxUndo(t(($) => $.toasts.unsubscribed_archived), {
        description,
        label: t(($) => $.toasts.undo),
        turn: undoTurn ?? beginInboxUndoAction(),
        undo: () => {
          returnRow(issueId);
          undoUnsubscribeArchiveInbox(qc, wsId, { id, issueId }).catch(
            failed(t(($) => $.errors.undo_unsubscribe_failed)),
          );
        },
      });
    },
    onError: (err, { issueId }) => {
      returnRow(issueId);
      failed(t(($) => $.errors.unsubscribe_archive_failed))(err);
    },
  });
  return useCallback(
    (target: UnsubscribeArchiveTarget, scope: InboxUnsubscribeScope = "issue") => {
      const undoTurn = beginInboxUndoAction();
      mutate({ ...target, scope, undoTurn });
    },
    [mutate],
  );
}
