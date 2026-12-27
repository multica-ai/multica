"use client";

import { useCallback, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  cachedInboxSnoozedUntil,
  cachedIssueSnoozedUntil,
  useSnoozeInbox,
  useSnoozeInboxIssue,
  useUnsnoozeInbox,
  useUnsnoozeInboxIssue,
} from "@multica/core/inbox/mutations";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem, SnoozedInboxIssue } from "@multica/core/types";
import { useLocale, useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { formatSnoozeTime } from "./inbox-snooze-time";
import { beginInboxUndoAction, dismissInboxUndo, toastInboxUndo } from "./inbox-undo-toast";
import { completeInboxUndoReturn, runInboxUndoOnce } from "./use-leave-inbox-row";

const snoozeUndoScope = (wsId: string, key: string) => `snooze:${wsId}:${key}`;

// Per-(workspace, issue) sequence counter so a late response from an earlier
// snooze/unsnooze request that has already been superseded by a newer action
// on the same issue never registers a stale Undo toast (MUL-11141).
const snoozeActionSeq = new Map<string, number>();

function nextSnoozeActionSeq(scope: string): number {
  const seq = (snoozeActionSeq.get(scope) ?? 0) + 1;
  snoozeActionSeq.set(scope, seq);
  return seq;
}

function isLatestSnoozeAction(scope: string, seq: number): boolean {
  return snoozeActionSeq.get(scope) === seq;
}

function validNonNegativeCount(value: unknown): number | null {
  return typeof value === "number" && Number.isInteger(value) && value >= 0 ? value : null;
}

/**
 * Snooze and bring back, with the toasts every surface shows alike. A snooze
 * can be undone from its toast: a first snooze returns the issue as read or
 * unread as it was before (or removes a standalone non-inbox snooze cleanly),
 * and a change of time puts back the previous time.
 *
 * Snoozing the open notification leaves its row (`useLeaveInboxRow`); an
 * undo, a failed snooze or bringing it back returns the row, so a row the user
 * stayed on can be kept in place again.
 *
 * The toasts follow the request's promise rather than per-call mutation
 * callbacks, which React Query drops once the calling component unmounts, as
 * it does when snoozing opens the next issue.
 */
export function useInboxSnooze() {
  const { t } = useT("inbox");
  const locale = useLocale();
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { push } = useNavigation();
  const pushRef = useRef(push);
  pushRef.current = push;
  const { mutateAsync: snoozeAsync } = useSnoozeInbox();
  const { mutateAsync: unsnoozeAsync } = useUnsnoozeInbox();

  const returnRow = useCallback(
    (key: string) => {
      const store = useInboxSelectionStore.getState();
      store.returnRow(wsId, key);
      store.clearLastCleared(wsId, key);
    },
    [wsId],
  );

  const failed = useCallback(
    (fallback: string) => (err: unknown) => {
      toast.error(err instanceof Error && err.message ? err.message : fallback);
    },
    [],
  );

  const snooze = useCallback(
    (
      item: { id: string; issue_id?: string | null; read?: boolean },
      until: Date,
      options?: { returnHref?: string },
    ) => {
      const wasRead = item.read === true;
      const previous = cachedInboxSnoozedUntil(qc, wsId, item.id);
      const resolvedIssueId =
        item.issue_id ??
        qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(wsId))?.find((entry) => entry.item_id === item.id)
          ?.issue_id ??
        qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.find((entry) => entry.id === item.id)?.issue_id ??
        null;
      const key = resolvedIssueId ?? item.id;
      const returnHref = options?.returnHref;
      const scope = snoozeUndoScope(wsId, key);
      const seq = nextSnoozeActionSeq(scope);
      const turn = beginInboxUndoAction();
      const undo = () => {
        void runInboxUndoOnce(`${wsId}:snoozed:${item.id}`, async () => {
          const undoSeq = nextSnoozeActionSeq(scope);
          if (previous && previous.getTime() > Date.now()) {
            try {
              await snoozeAsync({ id: item.id, until: previous });
            } catch (err: unknown) {
              failed(t(($) => $.snooze.failed))(err);
              return;
            }
            returnRow(key);
            return;
          }
          try {
            await unsnoozeAsync({ id: item.id, read: wasRead });
          } catch (err: unknown) {
            failed(t(($) => $.snooze.unsnooze_failed))(err);
            return;
          }
          if (!isLatestSnoozeAction(scope, undoSeq)) return;
          await completeInboxUndoReturn(qc, wsId, {
            key,
            returnHref,
            push: pushRef.current,
            turn,
          });
        });
      };
      snoozeAsync({ id: item.id, until }).then(
        () => {
          if (!isLatestSnoozeAction(scope, seq)) return;
          toastInboxUndo(t(($) => $.snooze.toast_snoozed, { time: formatSnoozeTime(until, new Date(), locale) }), {
            label: t(($) => $.snooze.undo),
            undo,
            scope,
            turn,
          });
        },
        (err: unknown) => {
          if (isLatestSnoozeAction(scope, seq)) returnRow(key);
          failed(t(($) => $.snooze.failed))(err);
        },
      );
    },
    [qc, wsId, snoozeAsync, unsnoozeAsync, returnRow, failed, t, locale],
  );

  /** `key` is the row of the issue coming back, which snoozing it may have left. */
  const unsnooze = useCallback(
    (itemId: string, key: string, options?: { discard?: boolean }) => {
      const discard = options?.discard === true;
      const scope = snoozeUndoScope(wsId, key);
      const seq = nextSnoozeActionSeq(scope);
      dismissInboxUndo(scope);
      returnRow(key);
      unsnoozeAsync(discard ? { id: itemId, discard: true } : { id: itemId }).then(
        (res) => {
          if (!isLatestSnoozeAction(scope, seq)) return;
          const hasCounts = res != null && (res.count !== undefined || res.discarded !== undefined);
          if (hasCounts) {
            const discardedCount = res.discarded === undefined ? 0 : validNonNegativeCount(res.discarded);
            const unsnoozedCount = res.count === undefined ? 0 : validNonNegativeCount(res.count);
            if (discardedCount === null || unsnoozedCount === null) return;
            if (discardedCount === 0 && unsnoozedCount === 0) return;
            toast.success(
              discard && discardedCount > 0 && unsnoozedCount === 0
                ? t(($) => $.snooze.toast_cancelled)
                : t(($) => $.snooze.toast_unsnoozed),
            );
            return;
          }
          toast.success(discard ? t(($) => $.snooze.toast_cancelled) : t(($) => $.snooze.toast_unsnoozed));
        },
        failed(t(($) => $.snooze.unsnooze_failed)),
      );
    },
    [wsId, unsnoozeAsync, returnRow, failed, t],
  );

  return { snooze, unsnooze };
}

/**
 * Issue-level snooze and cancel/bring-back for non-inbox surfaces (issue menu,
 * context menu, snoozed header pill, ⌘K, H) (MUL-11141).
 */
export function useIssueSnooze() {
  const { t } = useT("inbox");
  const locale = useLocale();
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { mutateAsync: snoozeIssueAsync } = useSnoozeInboxIssue();
  const { mutateAsync: unsnoozeIssueAsync } = useUnsnoozeInboxIssue();

  const returnRow = useCallback(
    (key: string) => {
      const store = useInboxSelectionStore.getState();
      store.returnRow(wsId, key);
      store.clearLastCleared(wsId, key);
    },
    [wsId],
  );

  const failed = useCallback(
    (fallback: string) => (err: unknown) => {
      toast.error(err instanceof Error && err.message ? err.message : fallback);
    },
    [],
  );

  const snoozeIssue = useCallback(
    (
      issue: {
        id: string;
        identifier?: string | null;
        title?: string | null;
        status?: SnoozedInboxIssue["issue_status"];
      },
      until: Date,
    ) => {
      const previous = cachedIssueSnoozedUntil(qc, wsId, issue.id);
      const activeItem = qc
        .getQueryData<InboxItem[]>(inboxKeys.list(wsId))
        ?.find((item) => item.issue_id === issue.id && !item.archived);
      const wasRead = activeItem?.read === true;
      const readItemId = wasRead ? activeItem?.id : undefined;
      const scope = snoozeUndoScope(wsId, issue.id);
      const seq = nextSnoozeActionSeq(scope);
      const turn = beginInboxUndoAction();
      snoozeIssueAsync({
        issueId: issue.id,
        until,
        issueIdentifier: issue.identifier,
        issueTitle: issue.title,
        issueStatus: issue.status,
      }).then(
        (res) => {
          if (!isLatestSnoozeAction(scope, seq)) return;
          toastInboxUndo(t(($) => $.snooze.toast_snoozed, { time: formatSnoozeTime(until, new Date(), locale) }), {
            label: t(($) => $.snooze.undo),
            scope,
            turn,
            undo: () => {
              nextSnoozeActionSeq(scope);
              returnRow(issue.id);
              if (res.created) {
                unsnoozeIssueAsync({ issueId: issue.id, discard: true }).catch(
                  failed(t(($) => $.snooze.unsnooze_failed)),
                );
              } else if (previous && previous.getTime() > Date.now()) {
                snoozeIssueAsync({
                  issueId: issue.id,
                  until: previous,
                  issueIdentifier: issue.identifier,
                  issueTitle: issue.title,
                  issueStatus: issue.status,
                }).catch(failed(t(($) => $.snooze.failed)));
              } else {
                unsnoozeIssueAsync({ issueId: issue.id, read: wasRead, readItemId }).catch(
                  failed(t(($) => $.snooze.unsnooze_failed)),
                );
              }
            },
          });
        },
        failed(t(($) => $.snooze.failed)),
      );
    },
    [qc, wsId, snoozeIssueAsync, unsnoozeIssueAsync, returnRow, failed, t, locale],
  );

  /** End or discard a snooze by issue ID. */
  const unsnoozeIssue = useCallback(
    (issueId: string, options?: { discard?: boolean }) => {
      const discard = options?.discard === true;
      const scope = snoozeUndoScope(wsId, issueId);
      const seq = nextSnoozeActionSeq(scope);
      dismissInboxUndo(scope);
      returnRow(issueId);
      unsnoozeIssueAsync(discard ? { issueId, discard: true } : { issueId }).then(
        (res) => {
          if (!isLatestSnoozeAction(scope, seq)) return;
          const discardedCount = res?.discarded === undefined ? 0 : validNonNegativeCount(res.discarded);
          const unsnoozedCount = res?.count === undefined ? 0 : validNonNegativeCount(res.count);
          if (discardedCount === null || unsnoozedCount === null) return;
          if (discardedCount === 0 && unsnoozedCount === 0) return;
          toast.success(
            discard && discardedCount > 0 && unsnoozedCount === 0
              ? t(($) => $.snooze.toast_cancelled)
              : t(($) => $.snooze.toast_unsnoozed),
          );
        },
        failed(t(($) => $.snooze.unsnooze_failed)),
      );
    },
    [wsId, unsnoozeIssueAsync, returnRow, failed, t],
  );

  return { snoozeIssue, unsnoozeIssue };
}
