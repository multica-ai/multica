"use client";

import { useCallback, useLayoutEffect, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { restoredFromArchive } from "@multica/core/inbox/group";
import { undoArchiveInboxBatch, useArchiveInbox, useUnarchiveInbox } from "@multica/core/inbox/mutations";
import { inboxRowKey, nextInboxRow } from "@multica/core/inbox/open-row";
import { deduplicateInboxItems, inboxKeys, inboxListOptions } from "@multica/core/inbox/queries";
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

function hasLiveInboxRow(qc: QueryClient, wsId: string, key: string): boolean {
  const items = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
  if (!items) return false;
  return deduplicateInboxItems(items).some((item) => inboxRowKey(item) === key);
}

function waitForInboxQueryToSettle(
  qc: QueryClient,
  queryKey: readonly unknown[],
  startDataUpdates: number,
  startErrorUpdates: number,
): Promise<"updated" | "errored" | "idle"> {
  const check = (): "updated" | "errored" | "idle" | null => {
    const query = qc.getQueryCache().find({ queryKey, exact: true });
    if (!query) return "idle";
    if (query.state.fetchStatus === "fetching") return null;
    if (query.state.dataUpdateCount > startDataUpdates) return "updated";
    if (query.state.errorUpdateCount > startErrorUpdates) return "errored";
    return "idle";
  };

  const immediate = check();
  if (immediate !== null) return Promise.resolve(immediate);

  return new Promise((resolve) => {
    const unsubscribe = qc.getQueryCache().subscribe(() => {
      const result = check();
      if (result === null) return;
      unsubscribe();
      resolve(result);
    });
    const afterSub = check();
    if (afterSub !== null) {
      unsubscribe();
      resolve(afterSub);
    }
  });
}

/**
 * Wait for the live Inbox list cache to reflect a server-side restore before
 * navigating back to the restored row: `InboxPage` drops or redirects a
 * `?issue=` selection it cannot find in the list cache.
 *
 * Handles both:
 * 1. An in-flight refresh cancelled and replaced by a concurrent
 *    `onInboxListsInvalidate` (such as the undo's own `inbox:unarchived` WS
 *    event), where the initial `invalidateQueries` promise resolves early while
 *    the replacement fetch is still in flight;
 * 2. Leaving `/inbox` while disabled (`enabled: false`) observers stay mounted,
 *    where `getObserversCount() > 0` yet `isActive()` is false so `invalidateQueries`
 *    and `refetchQueries` both skip the query as disabled (`fetchQuery` fetches it).
 *
 * Returns `true` only when it is safe to navigate back (the refreshed live list
 * actually contains `targetKey`, or an isolated test cache has no `queryFn`).
 */
export async function refreshInboxListForReturn(
  qc: QueryClient,
  wsId: string,
  targetKey?: string | null,
): Promise<boolean> {
  const queryKey = inboxKeys.list(wsId);
  const existing = qc.getQueryCache().find({ queryKey, exact: true });
  if (!existing?.options.queryFn) {
    await qc.cancelQueries({ queryKey });
    await qc.invalidateQueries({ queryKey });
    return true;
  }

  await qc.cancelQueries({ queryKey });
  const afterCancel = qc.getQueryCache().find({ queryKey, exact: true });
  const startDataUpdates = afterCancel?.state.dataUpdateCount ?? existing.state.dataUpdateCount;
  const startErrorUpdates = afterCancel?.state.errorUpdateCount ?? existing.state.errorUpdateCount;

  const triggerRefresh = async (cancelFirst: boolean) => {
    if (cancelFirst) await qc.cancelQueries({ queryKey });
    const current = qc.getQueryCache().find({ queryKey, exact: true });
    if (current && !current.isActive()) {
      try {
        await qc.fetchQuery({ ...inboxListOptions(wsId), staleTime: 0 });
      } catch {
        // A concurrent `cancelQueries` rejects `fetchQuery` with CancelledError
        // without incrementing `errorUpdateCount`; real failures increment it
        // and are handled by `waitForInboxQueryToSettle` below.
      }
      return;
    }
    await qc.invalidateQueries({ queryKey });
  };

  await triggerRefresh(false);

  const MAX_RETRIES = 3;
  for (let attempt = 0; attempt <= MAX_RETRIES; attempt++) {
    let outcome = await waitForInboxQueryToSettle(qc, queryKey, startDataUpdates, startErrorUpdates);
    if (outcome === "idle") {
      // `onInboxListsInvalidate` awaits `cancelQueries` before calling
      // `invalidateQueries`, leaving a brief microtask gap before the
      // replacement fetch begins.
      await Promise.resolve();
      await Promise.resolve();
      outcome = await waitForInboxQueryToSettle(qc, queryKey, startDataUpdates, startErrorUpdates);
    }
    if (outcome === "updated") {
      return targetKey ? hasLiveInboxRow(qc, wsId, targetKey) : true;
    }
    if (outcome === "errored") {
      return false;
    }
    if (attempt < MAX_RETRIES) {
      await triggerRefresh(true);
    }
  }
  return targetKey ? hasLiveInboxRow(qc, wsId, targetKey) : false;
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
  let canNavigate = shouldNavigate;
  if (refreshList && shouldNavigate) {
    try {
      canNavigate = await refreshInboxListForReturn(qc, wsId, key);
    } catch {
      canNavigate = false;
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
  if (canNavigate && returnHref && push && (turn === undefined || isLatestInboxUndoAction(turn))) {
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
 * an undo. Resolves whether anything went back; a failure is already toasted.
 *
 * When nothing did (`restoredFromArchive`) there is nothing to confirm or
 * return to. Trying again would not change that, so the Inbox Zero undo
 * offering it goes too.
 */
export function useRestoreInbox() {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const { mutateAsync: unarchiveAsync } = useUnarchiveInbox();
  return useCallback(
    (id: string, { quiet = false }: { quiet?: boolean } = {}): Promise<boolean> =>
      unarchiveAsync(id).then(
        (result) => {
          if (!restoredFromArchive(result)) {
            const store = useInboxSelectionStore.getState();
            const cleared = store.lastClearedByWorkspace[wsId];
            if (cleared?.kind === "archived" && cleared.itemId === id) store.clearLastCleared(wsId);
            return false;
          }
          if (!quiet) toast.success(t(($) => $.toasts.unarchived));
          return true;
        },
        (err: unknown) => {
          toast.error(errorMessage(err, t(($) => $.errors.unarchive_failed)));
          return false;
        },
      ),
    [unarchiveAsync, t, wsId],
  );
}

/**
 * Restore a row of the Archived tab and, when it is the open one, move on to
 * the next. The same on every surface: the page's `E` and row action, and the
 * Work panel's row button and menu.
 *
 * The row stays open until the server confirms, since a restore can bring
 * nothing back, and the page moves on only if the user is still there. The
 * `restoringRow` mark says so: the shell ends it once the user moves away
 * (`KeptRowsRelease`), which holds even after this surface has unmounted. It
 * also keeps the page from treating the row as gone should a realtime refresh
 * drop it before the answer.
 */
export function useRestoreArchivedInboxRow({
  rows,
  openKey,
  open,
}: {
  rows: InboxItem[];
  /** The open archived row's key, or null. */
  openKey: string | null;
  /** Open another archived row, or none for "". */
  open: (key: string) => void;
}) {
  const wsId = useWorkspaceId();
  const restore = useRestoreInbox();
  const latest = useRef({ rows, openKey, open });
  useLayoutEffect(() => {
    latest.current = { rows, openKey, open };
  });
  // The row stays while its request is out, so a second press must not ask again.
  const pending = useRef(new Set<string>());
  return useCallback(
    async (item: InboxItem) => {
      if (pending.current.has(item.id)) return;
      pending.current.add(item.id);
      const key = inboxRowKey(item);
      const rowsBefore = latest.current.rows;
      const store = useInboxSelectionStore.getState();
      if (latest.current.openKey === key) store.beginRestoringRow(wsId, key);
      const restored = await restore(item.id);
      pending.current.delete(item.id);
      const { restoringRow } = useInboxSelectionStore.getState();
      const stillOpen =
        latest.current.openKey === key && restoringRow?.wsId === wsId && restoringRow.key === key;
      store.endRestoringRow(wsId, key);
      if (!restored || !stillOpen) return;
      store.leaveRow(wsId, key);
      const rowsNow = latest.current.rows;
      const next = nextInboxRow(rowsNow.some((row) => inboxRowKey(row) === key) ? rowsNow : rowsBefore, key);
      const nextKey = next ? inboxRowKey(next) : "";
      store.recordTransition(wsId, nextKey, "next");
      latest.current.open(nextKey);
    },
    [wsId, restore],
  );
}
