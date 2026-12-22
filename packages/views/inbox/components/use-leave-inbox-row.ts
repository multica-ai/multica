"use client";

import { useCallback, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { undoArchiveInboxBatch, useArchiveInbox, useUnarchiveInbox } from "@multica/core/inbox/mutations";
import { inboxRowKey } from "@multica/core/inbox/open-row";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore, type LastInboxCleared } from "@multica/core/inbox/selection-store";
import { useWorkspacePaths } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { getInboxDisplayTitle, inboxRowHref } from "./inbox-display";
import { beginInboxUndoAction, isLatestInboxUndoAction, toastInboxUndo } from "./inbox-undo-toast";

/** Short label for the Inbox Zero undo line: issue identifier when present, else title. */
export function clearedLabelForItem(item: InboxItem): string {
  return item.issue_identifier || getInboxDisplayTitle(item);
}

/** Collect one notification ID per inbox row matched by a batch archive predicate. */
export function collectBatchArchiveIds(
  qc: QueryClient,
  wsId: string,
  archives: (item: InboxItem) => boolean,
): string[] {
  const taken = new Map<string, string>();
  for (const item of qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId)) ?? []) {
    if (!item.archived && archives(item) && !taken.has(inboxRowKey(item))) taken.set(inboxRowKey(item), item.id);
  }
  return [...taken.values()];
}

/**
 * Leave the open notification for `next`, as every Inbox action on it does:
 * archiving, snoozing or unsubscribing it from the Inbox bar, its sidebar row
 * or that row's card, or a batch archive that takes it. The row leaves its
 * lists for good rather than staying in place (`keepOpenInboxRow`). When
 * nothing is left to open, the Inbox page shows the Inbox Zero (or
 * filtered-empty) state, carrying the cleared entry for inline undo.
 */
export function useLeaveInboxRow() {
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const leaveRow = useInboxSelectionStore((s) => s.leaveRow);
  const recordLastCleared = useInboxSelectionStore((s) => s.recordLastCleared);
  const recordTransition = useInboxSelectionStore((s) => s.recordTransition);
  return useCallback(
    (key: string, next: InboxItem | null, cleared?: LastInboxCleared) => {
      leaveRow(wsId, key);
      if (!next) {
        recordTransition(wsId, "", "next");
        if (cleared) recordLastCleared(wsId, cleared);
        push(p.inbox());
        return;
      }
      recordTransition(wsId, inboxRowKey(next), "next");
      push(inboxRowHref(p, next));
    },
    [wsId, p, push, leaveRow, recordLastCleared, recordTransition],
  );
}

const errorMessage = (err: unknown, fallback: string) =>
  err instanceof Error && err.message ? err.message : fallback;

const inFlightInboxUndos = new Set<string>();

/**
 * Deduplicate concurrent Undo executions for the same notification across the
 * transient toast and the Inbox Zero inline button so double-clicks or a second
 * `Z` press while an undo is in flight never fires duplicate API calls.
 */
export function runInboxUndoOnce(token: string, work: () => Promise<void>): Promise<void> {
  if (inFlightInboxUndos.has(token)) return Promise.resolve();
  inFlightInboxUndos.add(token);
  return work().finally(() => {
    inFlightInboxUndos.delete(token);
  });
}

/**
 * Wait for the live Inbox list cache to reflect a server-side restore before
 * navigating back to the restored row: `InboxPage` drops or redirects a
 * `?issue=` selection it cannot find in the list cache.
 */
export async function refreshInboxListForReturn(qc: QueryClient, wsId: string): Promise<void> {
  const queryKey = inboxKeys.list(wsId);
  await qc.cancelQueries({ queryKey });
  const query = qc.getQueryCache().find({ queryKey, exact: true });
  if (query && query.getObserversCount() === 0 && query.options.queryFn) {
    await qc.refetchQueries({ queryKey, exact: true, type: "inactive" });
  } else {
    await qc.invalidateQueries({ queryKey });
  }
}

export interface InboxUndoReturnTarget {
  /** Row key (`issue_id ?? id`) of the notification being restored. */
  key: string | null;
  /** Route to re-open/focus when the undone action had left this open row. */
  returnHref?: string;
  /** Navigation `push` captured before the caller unmounted. */
  push?: (path: string) => void;
  /**
   * Undo turn claimed via `beginInboxUndoAction()`. When provided, skips
   * navigating back if the user started a newer Inbox action while this undo
   * was still in flight.
   */
  turn?: number;
  /** Refresh `inboxKeys.list(wsId)` before navigating back (default true). */
  refreshList?: boolean;
  /** Clear `lastCleared` when `kind === "batch_archived"` instead of matching `key`. */
  clearBatchCleared?: boolean;
}

/**
 * Finish an Inbox undo after the server restore succeeds:
 * 1. Wait for the live Inbox list cache to contain the restored row (when
 *    navigating back);
 * 2. Return the row and clear matching `lastCleared` state in the selection store;
 * 3. Record the `"prev"` directional transition and navigate back to `returnHref`
 *    so the restored notification is focused again.
 */
export async function completeInboxUndoReturn(
  qc: QueryClient,
  wsId: string,
  {
    key,
    returnHref,
    push,
    turn,
    refreshList = true,
    clearBatchCleared = false,
  }: InboxUndoReturnTarget,
): Promise<void> {
  const shouldNavigate = Boolean(returnHref && push && (turn === undefined || isLatestInboxUndoAction(turn)));
  let refreshed = true;
  if (refreshList && shouldNavigate) {
    try {
      await refreshInboxListForReturn(qc, wsId);
    } catch {
      refreshed = false;
    }
  }
  const store = useInboxSelectionStore.getState();
  if (key) store.returnRow(wsId, key);
  if (clearBatchCleared) {
    if (store.lastClearedByWorkspace[wsId]?.kind === "batch_archived") {
      store.clearLastCleared(wsId);
    }
  } else if (key) {
    store.clearLastCleared(wsId, key);
  }
  if (refreshed && returnHref && push && (turn === undefined || isLatestInboxUndoAction(turn))) {
    if (key) store.recordTransition(wsId, key, "prev");
    push(returnHref);
  }
}

/**
 * Archive a notification and confirm it with a toast that can undo it, the
 * same on every surface. `key` is its row's, which the archive may have left
 * (`useLeaveInboxRow`): undoing or failing returns it, so a row the user
 * stayed on can be kept in place again, and undoing an open row refocuses it
 * once it is back in the Inbox list. The toasts follow the request's promise
 * rather than per-call mutation callbacks, which React Query drops once the
 * calling component unmounts, as it does when archiving opens the next issue.
 */
export function useArchiveInboxWithUndo() {
  const { t } = useT("inbox");
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { push } = useNavigation();
  const pushRef = useRef(push);
  pushRef.current = push;
  const { mutateAsync: archiveAsync } = useArchiveInbox();
  const restore = useRestoreInbox();
  return useCallback(
    (id: string, key: string, options?: { returnHref?: string }) => {
      const turn = beginInboxUndoAction();
      const returnHref = options?.returnHref;
      const returnRow = () => {
        const store = useInboxSelectionStore.getState();
        store.returnRow(wsId, key);
        store.clearLastCleared(wsId, key);
      };
      return archiveAsync(id).then(
        () =>
          toastInboxUndo(t(($) => $.toasts.archived), {
            label: t(($) => $.toasts.undo),
            turn,
            undo: () => {
              void runInboxUndoOnce(`${wsId}:archived:${id}`, async () => {
                const restored = await restore(id, { quiet: true });
                if (!restored) return;
                await completeInboxUndoReturn(qc, wsId, {
                  key,
                  returnHref,
                  push: pushRef.current,
                  turn,
                });
              });
            },
          }),
        (err: unknown) => {
          returnRow();
          toast.error(errorMessage(err, t(($) => $.errors.archive_failed)));
        },
      );
    },
    [qc, wsId, archiveAsync, restore, t],
  );
}

/**
 * Run a batch archive and confirm it with a toast that can undo it. `archives`
 * names the notifications the batch takes, read from the Inbox as it is when
 * the batch starts, since the server reports only how many it took. `openKey`
 * is the open row's, which the batch may have left; undoing or failing
 * returns it, and undoing refocuses it when `returnHref` was provided.
 */
export function useArchiveInboxBatchWithUndo() {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const { push } = useNavigation();
  const pushRef = useRef(push);
  pushRef.current = push;
  return useCallback(
    (
      archive: () => Promise<{ count: number }>,
      archives: (item: InboxItem) => boolean,
      failed: string,
      openKey: string | null,
      options?: { returnHref?: string },
    ) => {
      const turn = beginInboxUndoAction();
      const takenIds = collectBatchArchiveIds(qc, wsId, archives);
      const returnHref = openKey ? options?.returnHref : undefined;
      const returnRow = () => {
        const store = useInboxSelectionStore.getState();
        if (openKey) store.returnRow(wsId, openKey);
        if (store.lastClearedByWorkspace[wsId]?.kind === "batch_archived") {
          store.clearLastCleared(wsId);
        }
      };
      return archive().then(
        ({ count }) => {
          if (count === 0) return;
          toastInboxUndo(t(($) => $.toasts.archived_many, { count }), {
            label: t(($) => $.toasts.undo),
            turn,
            undo: () => {
              void runInboxUndoOnce(`${wsId}:batch_archived:${takenIds.join(",")}`, async () => {
                try {
                  await undoArchiveInboxBatch(qc, wsId, takenIds);
                } catch (err: unknown) {
                  toast.error(errorMessage(err, t(($) => $.errors.unarchive_failed)));
                  return;
                }
                await completeInboxUndoReturn(qc, wsId, {
                  key: openKey,
                  returnHref,
                  push: pushRef.current,
                  turn,
                  clearBatchCleared: true,
                });
              });
            },
          });
        },
        (err: unknown) => {
          returnRow();
          toast.error(errorMessage(err, failed));
        },
      );
    },
    [wsId, qc, t],
  );
}

/**
 * Put an archived notification back in the Inbox. `quiet` skips the toast, for
 * an undo. Resolves whether it went back; a failure is already toasted.
 */
export function useRestoreInbox() {
  const { t } = useT("inbox");
  const { mutateAsync: unarchiveAsync } = useUnarchiveInbox();
  return useCallback(
    (id: string, { quiet = false }: { quiet?: boolean } = {}): Promise<boolean> =>
      unarchiveAsync(id).then(
        () => {
          if (!quiet) toast.success(t(($) => $.toasts.unarchived));
          return true;
        },
        (err: unknown) => {
          toast.error(errorMessage(err, t(($) => $.errors.unarchive_failed)));
          return false;
        },
      ),
    [unarchiveAsync, t],
  );
}
