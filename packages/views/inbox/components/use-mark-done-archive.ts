"use client";

import { useCallback, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorCode } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  MarkDoneUndoUnarchiveError,
  undoMarkDoneArchiveInbox,
  useMarkDoneArchiveInbox,
  type MarkDoneArchiveVariables,
} from "@multica/core/inbox/mutations";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { isBuiltInIssueStatus, type IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { BUILT_IN_STATUS_CATEGORY } from "@multica/core/issues/config";
import { issueKeys } from "@multica/core/issues/queries";
import { issueStatusCategory } from "@multica/core/issues";
import { useIsGuest } from "@multica/core/permissions";
import type { InboxItem, Issue, IssueStatus, IssueStatusCategory } from "@multica/core/types";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { useStatusLabel } from "../../issues/utils/status-label";
import {
  beginInboxUndoAction,
  dismissInboxUndo,
  isLatestInboxUndoAction,
  toastInboxUndo,
} from "./inbox-undo-toast";

/**
 * Resolves the freshest known status for an inbox item's issue, preferring the
 * loaded issue detail cache over the inbox row projection.
 */
export function resolveInboxIssueStatus(
  qc: QueryClient,
  wsId: string,
  item: Pick<InboxItem, "issue_id" | "issue_status">,
): IssueStatus | null {
  if (!item.issue_id) return null;
  const cached = qc.getQueryData<Issue>(issueKeys.detail(wsId, item.issue_id));
  return cached?.status ?? item.issue_status ?? null;
}

/**
 * Resolves the lifecycle category of an inbox item's issue fail-closed:
 * 1. Authoritative `issue.status_category` (or built-in key) from issue detail;
 * 2. Fixed built-in status key mapping;
 * 3. Loaded workspace status catalog entry for custom statuses;
 * 4. `null` when a custom status cannot be classified yet (never guess `unstarted`).
 */
export function resolveInboxIssueStatusCategory({
  status,
  issue,
  catalog,
}: {
  status: IssueStatus | null;
  issue?: Pick<Issue, "status" | "status_category"> | null;
  catalog: Pick<IssueStatusCatalog, "isLoaded" | "entryOf" | "categoryOf">;
}): IssueStatusCategory | null {
  if (!status) return null;
  if (issue && issue.status === status) {
    const fromIssue = issueStatusCategory(issue);
    if (fromIssue) return fromIssue;
  }
  if (isBuiltInIssueStatus(status)) {
    return BUILT_IN_STATUS_CATEGORY[status];
  }
  if (catalog.isLoaded && catalog.entryOf(status)) {
    return catalog.categoryOf(status);
  }
  return null;
}

/**
 * Single shared eligibility predicate for "Mark as done & archive" across
 * Header, `D` shortcut, `⋯` menu, row context menu, and `⌘K` command bar.
 * Fails closed when a custom status's lifecycle category is still unknown.
 */
export function canMarkInboxIssueDone({
  guest,
  item,
  issue,
  catalog,
}: {
  guest: boolean;
  item: Pick<InboxItem, "issue_id" | "issue_status" | "archived"> | null | undefined;
  issue?: Pick<Issue, "status" | "status_category"> | null;
  catalog: Pick<IssueStatusCatalog, "isLoaded" | "entryOf" | "categoryOf">;
}): boolean {
  if (guest || !item?.issue_id || item.archived) return false;
  const status = issue?.status ?? item.issue_status ?? null;
  const category = resolveInboxIssueStatusCategory({ status, issue, catalog });
  if (!category) return false;
  return category !== "done" && category !== "closed";
}

/**
 * Whether an inbox item offers "Mark as done & archive": the viewer can edit
 * issues (not a guest), the notification references an issue, and its lifecycle
 * category is known and non-terminal (`unstarted` / `started`).
 */
export function useInboxMarkDoneEligible(wsId: string) {
  const qc = useQueryClient();
  const guest = useIsGuest(wsId);
  const catalog = useIssueStatuses(wsId);

  return useCallback(
    (item: InboxItem): boolean => {
      const cachedIssue = item.issue_id
        ? qc.getQueryData<Issue>(issueKeys.detail(wsId, item.issue_id))
        : undefined;
      return canMarkInboxIssueDone({ guest, item, issue: cachedIssue, catalog });
    },
    [guest, qc, wsId, catalog],
  );
}

// ---------------------------------------------------------------------------
// Coordinated per-action lifecycle for Mark as done & archive + Undo
// ---------------------------------------------------------------------------

type MarkDoneSettlement =
  | { kind: "full"; doneRevision?: number }
  | { kind: "status_only"; doneRevision?: number }
  | { kind: "failed" };

interface MarkDoneActionRecord {
  wsId: string;
  undoTurn: number;
  settlement: MarkDoneSettlement | null;
  settledPromise: Promise<MarkDoneSettlement>;
  resolveSettled: (settlement: MarkDoneSettlement) => void;
  undoState: "idle" | "running" | "done";
  statusReverted: boolean;
}

let markDoneActionSeq = 0;
const latestMarkDoneActionByWorkspace = new Map<string, number>();
const markDoneActionRecords = new Map<number, MarkDoneActionRecord>();
const statusRevertedFallbackKeys = new Set<string>();
const MAX_RECORDS = 64;

function markDoneToastScope(wsId: string, actionId: number): string {
  return `mark-done:${wsId}:${actionId}`;
}

function beginMarkDoneAction(wsId: string): number {
  const undoTurn = beginInboxUndoAction();
  const actionId = ++markDoneActionSeq;
  latestMarkDoneActionByWorkspace.set(wsId, actionId);
  let resolveSettled!: (settlement: MarkDoneSettlement) => void;
  const settledPromise = new Promise<MarkDoneSettlement>((resolve) => {
    resolveSettled = resolve;
  });
  markDoneActionRecords.set(actionId, {
    wsId,
    undoTurn,
    settlement: null,
    settledPromise,
    resolveSettled,
    undoState: "idle",
    statusReverted: false,
  });
  if (markDoneActionRecords.size > MAX_RECORDS) {
    const oldest = markDoneActionRecords.keys().next().value;
    if (oldest !== undefined && oldest !== actionId) {
      markDoneActionRecords.delete(oldest);
    }
  }
  return actionId;
}

function settleMarkDoneAction(actionId: number | undefined, settlement: MarkDoneSettlement) {
  if (actionId === undefined) return;
  const record = markDoneActionRecords.get(actionId);
  if (!record || record.settlement !== null) return;
  record.settlement = settlement;
  record.resolveSettled(settlement);
}

function isMarkDoneActionLatestAndActive(wsId: string, actionId: number | undefined): boolean {
  if (actionId === undefined) return true;
  if (latestMarkDoneActionByWorkspace.get(wsId) !== actionId) return false;
  const record = markDoneActionRecords.get(actionId);
  if (!record) return true;
  if (record.undoState !== "idle") return false;
  return isLatestInboxUndoAction(record.undoTurn);
}

/** Test-only helper to clear module-level coordinator state between suites. */
export function resetMarkDoneCoordinatorForTests() {
  markDoneActionSeq = 0;
  latestMarkDoneActionByWorkspace.clear();
  markDoneActionRecords.clear();
  statusRevertedFallbackKeys.clear();
}

async function refreshInboxList(qc: QueryClient, wsId: string) {
  await qc.cancelQueries({ queryKey: inboxKeys.list(wsId) });
  await qc.invalidateQueries({ queryKey: inboxKeys.list(wsId) });
}

export interface ExecuteMarkDoneUndoInput {
  qc: QueryClient;
  wsId: string;
  actionId?: number;
  itemId: string;
  issueId: string;
  prevStatus: IssueStatus;
  doneRevision?: number;
  /** Route to return to after the inbox list refreshes (open row / Inbox Zero). */
  returnHref?: string;
  push?: (path: string) => void;
  conflictMessage: string;
  fallbackErrorMessage: string;
  /** Action label for retrying unarchive when status revert succeeded but unarchive failed. */
  retryLabel?: string;
}

/**
 * Shared single-execution Undo for both the confirmation toast and Inbox Zero:
 * - Deduplicates concurrent/repeated clicks across both surfaces;
 * - Waits for an in-flight forward write to finish before undoing so an early Z
 *   press never races ahead of the archive request;
 * - Sends `expected_revision` so newer edits from another window are never
 *   silently overwritten;
 * - Refreshes the inbox list, clears stale undo state, and navigates back to
 *   the restored notification when `returnHref` is provided.
 */
export async function executeMarkDoneUndo(input: ExecuteMarkDoneUndoInput): Promise<boolean> {
  const {
    qc,
    wsId,
    actionId,
    itemId,
    issueId,
    prevStatus,
    doneRevision,
    returnHref,
    push,
    conflictMessage,
    fallbackErrorMessage,
    retryLabel,
  } = input;
  const record = actionId !== undefined ? markDoneActionRecords.get(actionId) : undefined;
  if (record) {
    if (record.undoState !== "idle") return false;
    record.undoState = "running";
  }
  if (actionId !== undefined) {
    dismissInboxUndo(markDoneToastScope(wsId, actionId));
  }

  let settlement = record?.settlement ?? null;
  if (record && !settlement) {
    settlement = await record.settledPromise;
  }

  if (settlement?.kind === "failed") {
    if (record) record.undoState = "done";
    const store = useInboxSelectionStore.getState();
    store.clearLastCleared(wsId, issueId);
    store.returnRow(wsId, issueId);
    return false;
  }

  const expectedRevision = settlement?.doneRevision ?? doneRevision;
  const unarchive = settlement?.kind !== "status_only";
  const fallbackKey = `${wsId}:${itemId}:${issueId}`;
  const statusAlreadyReverted = record
    ? record.statusReverted
    : statusRevertedFallbackKeys.has(fallbackKey);

  try {
    await undoMarkDoneArchiveInbox(qc, wsId, {
      id: itemId,
      issueId,
      prevStatus,
      expectedRevision,
      ...(statusAlreadyReverted ? { revertStatus: false } : {}),
      unarchive,
    });
  } catch (err) {
    if (err instanceof MarkDoneUndoUnarchiveError) {
      // Status revert already committed on the server (bumping revision);
      // record progress so the next retry only calls unarchiveInbox.
      if (record) {
        record.statusReverted = true;
        record.undoState = "idle";
      } else {
        statusRevertedFallbackKeys.add(fallbackKey);
      }
      const cause = err.causeError;
      const message =
        cause instanceof Error && cause.message ? cause.message : fallbackErrorMessage;
      if (retryLabel && record && actionId !== undefined && isMarkDoneActionLatestAndActive(wsId, actionId)) {
        toastInboxUndo(message, {
          variant: "error",
          label: retryLabel,
          scope: markDoneToastScope(wsId, actionId),
          turn: record.undoTurn,
          undo: () => {
            void executeMarkDoneUndo(input);
          },
        });
      } else {
        toast.error(message);
      }
      return false;
    }
    const isConflict = errorCode(err) === "revision_conflict";
    if (isConflict) {
      if (record) record.undoState = "done";
      statusRevertedFallbackKeys.delete(fallbackKey);
      useInboxSelectionStore.getState().clearLastCleared(wsId, issueId);
      toast.error(conflictMessage);
    } else {
      if (record) record.undoState = "idle";
      toast.error(err instanceof Error && err.message ? err.message : fallbackErrorMessage);
    }
    return false;
  }

  if (record) record.undoState = "done";
  statusRevertedFallbackKeys.delete(fallbackKey);
  if (unarchive) {
    await refreshInboxList(qc, wsId);
  }
  const store = useInboxSelectionStore.getState();
  store.clearLastCleared(wsId, issueId);
  store.returnRow(wsId, issueId);
  if (returnHref && push) {
    store.recordTransition(wsId, issueId, "prev");
    push(returnHref);
  }
  return true;
}

/**
 * "Mark as done & archive" with ordered, deduplicated, revision-checked Undo
 * shared by every Inbox surface.
 *
 * Returns a trigger function that mints and returns the monotonic `actionId`
 * synchronously so callers can record it on `lastCleared` for Inbox Zero.
 */
export function useMarkDoneArchive() {
  const { t } = useT("inbox");
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { push } = useNavigation();
  const statusLabelOf = useStatusLabel(wsId);

  const pushRef = useRef(push);
  pushRef.current = push;

  const returnRow = (issueId: string) => {
    const store = useInboxSelectionStore.getState();
    store.returnRow(wsId, issueId);
    store.clearLastCleared(wsId, issueId);
  };

  const { mutate } = useMarkDoneArchiveInbox({
    onSuccess: (vars, updatedIssue) => {
      const doneRevision = updatedIssue?.revision;
      settleMarkDoneAction(vars.actionId, { kind: "full", doneRevision });
      if (!isMarkDoneActionLatestAndActive(wsId, vars.actionId)) return;
      const record = vars.actionId !== undefined ? markDoneActionRecords.get(vars.actionId) : undefined;
      toastInboxUndo(t(($) => $.toasts.done_archived, { label: vars.label }), {
        description: t(($) => $.toasts.done_archived_undo_hint, {
          status: statusLabelOf(vars.prevStatus),
        }),
        label: t(($) => $.toasts.undo),
        scope: vars.actionId !== undefined ? markDoneToastScope(wsId, vars.actionId) : undefined,
        turn: record?.undoTurn ?? beginInboxUndoAction(),
        undo: () => {
          void executeMarkDoneUndo({
            qc,
            wsId,
            actionId: vars.actionId,
            itemId: vars.id,
            issueId: vars.issueId,
            prevStatus: vars.prevStatus,
            doneRevision,
            returnHref: vars.returnHref,
            push: pushRef.current,
            conflictMessage: t(($) => $.errors.undo_done_conflict),
            fallbackErrorMessage: t(($) => $.errors.undo_done_archive_failed),
            retryLabel: t(($) => $.list.retry),
          });
        },
      });
    },
    onPartialFailure: (_err, vars, updatedIssue) => {
      const doneRevision = updatedIssue?.revision;
      settleMarkDoneAction(vars.actionId, { kind: "status_only", doneRevision });
      returnRow(vars.issueId);
      if (!isMarkDoneActionLatestAndActive(wsId, vars.actionId)) return;
      const record = vars.actionId !== undefined ? markDoneActionRecords.get(vars.actionId) : undefined;
      toastInboxUndo(t(($) => $.errors.done_archived_partial, { label: vars.label }), {
        description: t(($) => $.toasts.done_archived_partial_undo_hint, {
          status: statusLabelOf(vars.prevStatus),
        }),
        label: t(($) => $.toasts.undo),
        scope: vars.actionId !== undefined ? markDoneToastScope(wsId, vars.actionId) : undefined,
        turn: record?.undoTurn ?? beginInboxUndoAction(),
        undo: () => {
          void executeMarkDoneUndo({
            qc,
            wsId,
            actionId: vars.actionId,
            itemId: vars.id,
            issueId: vars.issueId,
            prevStatus: vars.prevStatus,
            doneRevision,
            returnHref: vars.returnHref,
            push: pushRef.current,
            conflictMessage: t(($) => $.errors.undo_done_conflict),
            fallbackErrorMessage: t(($) => $.errors.undo_done_archive_failed),
            retryLabel: t(($) => $.list.retry),
          });
        },
      });
    },
    onError: (err, vars) => {
      settleMarkDoneAction(vars.actionId, { kind: "failed" });
      returnRow(vars.issueId);
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.errors.done_archive_failed),
      );
    },
  });

  return useCallback(
    (vars: Omit<MarkDoneArchiveVariables, "actionId">): number => {
      const actionId = beginMarkDoneAction(wsId);
      mutate({ ...vars, actionId });
      return actionId;
    },
    [mutate, wsId],
  );
}
