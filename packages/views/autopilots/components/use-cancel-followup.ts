"use client";

import { useCallback } from "react";
import { toast } from "sonner";
import { useCancelChatWakeup, useRestoreChatWakeup } from "@multica/core/chat/mutations";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  useDisableIssueWakeup,
  useRestoreIssueWakeup,
  useUpdateIssueSystemWakeup,
} from "@multica/core/issues/wakeups";
import type { ChatWakeup, WorkspaceWakeup } from "@multica/core/types";
import { pushWorkspaceUndo } from "../../common/workspace-undo";
import { useT } from "../../i18n";

/** "Follow-up cancelled" with Undo, shared by every place that cancels one. */
function useCancelledToast() {
  const { t } = useT("autopilots");
  const { t: tIssues } = useT("issues");
  const workspaceId = useWorkspaceId();
  return useCallback(
    (title: string, undo: () => Promise<unknown>) =>
      pushWorkspaceUndo({
        workspaceId,
        scope: "followup",
        message: t(($) => $.automation.followups.cancelled),
        description: title,
        undoLabel: tIssues(($) => $.undo.action),
        undo: async () => {
          await undo();
        },
        onError: () => toast.error(t(($) => $.automation.followups.undo_failed)),
      }),
    [workspaceId, t, tIssues],
  );
}

/** Cancels a conversation's follow-up at once and offers Undo. */
export function useCancelChatFollowup() {
  const { t } = useT("autopilots");
  const cancelled = useCancelledToast();
  const { mutateAsync: cancel, isPending } = useCancelChatWakeup();
  const { mutateAsync: restore } = useRestoreChatWakeup();
  const run = useCallback(
    (wakeup: Pick<ChatWakeup, "id" | "title" | "chat_session_id">) => {
      const target = { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id };
      return cancel(target).then(
        () => void cancelled(wakeup.title, () => restore(target)),
        () => void toast.error(t(($) => $.automation.followups.cancel_failed)),
      );
    },
    [cancel, restore, cancelled, t],
  );
  return { cancel: run, isPending };
}

/** Turns off an issue's follow-up, or the sub-issue rule on that issue, with Undo. */
export function useCancelIssueFollowup(row: WorkspaceWakeup) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const cancelled = useCancelledToast();
  const disable = useDisableIssueWakeup(wsId, row.issue_id);
  const restore = useRestoreIssueWakeup(wsId, row.issue_id);
  const rule = useUpdateIssueSystemWakeup(wsId, row.issue_id);
  const cancel = () => {
    const system = row.source === "system";
    const off = system
      ? rule.mutateAsync({ rule: "child_done", enabled: false })
      : disable.mutateAsync(row.id);
    return off.then(
      () =>
        void cancelled(`${row.issue_identifier} ${row.issue_title}`, () =>
          system
            ? rule.mutateAsync({ rule: "child_done", enabled: true })
            : restore.mutateAsync({ id: row.id, revision: row.revision ?? 0 }),
        ),
      () => void toast.error(t(($) => $.automation.followups.cancel_failed)),
    );
  };
  return { cancel, isPending: disable.isPending || rule.isPending };
}
