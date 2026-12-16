"use client";

import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  undoMarkDoneArchiveInbox,
  useMarkDoneArchiveInbox,
  type MarkDoneArchiveVariables,
} from "@multica/core/inbox/mutations";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueKeys } from "@multica/core/issues/queries";
import { useIsGuest } from "@multica/core/permissions";
import type { InboxItem, Issue, IssueStatus } from "@multica/core/types";
import { useT } from "../../i18n";
import { useStatusLabel } from "../../issues/utils/status-label";
import { toastInboxUndo } from "./inbox-undo-toast";

/**
 * Resolves the freshest known status for an inbox item's issue, preferring the
 * loaded issue detail cache over the inbox row projection.
 */
export function resolveInboxIssueStatus(
  qc: ReturnType<typeof useQueryClient>,
  wsId: string,
  item: Pick<InboxItem, "issue_id" | "issue_status">,
): IssueStatus | null {
  if (!item.issue_id) return null;
  const cached = qc.getQueryData<Issue>(issueKeys.detail(wsId, item.issue_id));
  return cached?.status ?? item.issue_status ?? null;
}

/**
 * Whether an inbox item offers "Mark as done & archive": the viewer can edit
 * issues (not a guest), the notification references an issue, and that issue
 * is not already in a terminal (`done` / `closed`) status category.
 */
export function useInboxMarkDoneEligible(wsId: string) {
  const qc = useQueryClient();
  const guest = useIsGuest(wsId);
  const { categoryOf } = useIssueStatuses(wsId);

  return useCallback(
    (item: InboxItem): boolean => {
      if (guest || !item.issue_id || item.archived) return false;
      const status = resolveInboxIssueStatus(qc, wsId, item);
      if (!status) return false;
      const category = categoryOf(status);
      return category !== "done" && category !== "closed";
    },
    [guest, qc, wsId, categoryOf],
  );
}

/**
 * "Mark as done & archive" with the confirmation and full rollback undo every
 * Inbox surface shares.
 *
 * The toasts hang off the mutation itself, not the `mutate` call: every
 * surface moves on to the next notification straight away, which unmounts the
 * caller before the request settles.
 */
export function useMarkDoneArchive() {
  const { t } = useT("inbox");
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const statusLabelOf = useStatusLabel(wsId);

  const failed = (fallback: string) => (err: unknown) =>
    toast.error(err instanceof Error && err.message ? err.message : fallback);

  const returnRow = (issueId: string) => {
    const store = useInboxSelectionStore.getState();
    store.returnRow(wsId, issueId);
    store.clearLastCleared(wsId, issueId);
  };

  const { mutate } = useMarkDoneArchiveInbox({
    onSuccess: ({ id, issueId, prevStatus, label }) => {
      toastInboxUndo(t(($) => $.toasts.done_archived, { label }), {
        description: t(($) => $.toasts.done_archived_undo_hint, {
          status: statusLabelOf(prevStatus),
        }),
        label: t(($) => $.toasts.undo),
        undo: () => {
          returnRow(issueId);
          undoMarkDoneArchiveInbox(qc, wsId, { id, issueId, prevStatus }).catch(
            failed(t(($) => $.errors.undo_done_archive_failed)),
          );
        },
      });
    },
    onError: (err, { issueId }) => {
      returnRow(issueId);
      failed(t(($) => $.errors.done_archive_failed))(err);
    },
  });

  return useCallback(
    (vars: MarkDoneArchiveVariables) => mutate(vars),
    [mutate],
  );
}
