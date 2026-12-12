"use client";

import { useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlarmClock, Archive } from "@multica/ui/icons";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  useMarkInboxRead,
  useMarkInboxUnread,
  type InboxUnsubscribeScope,
} from "@multica/core/inbox/mutations";
import {
  useInboxSelectionStore,
  type LastInboxCleared,
} from "@multica/core/inbox/selection-store";
import type { InboxItem } from "@multica/core/types";
import { findSnoozedInboxIssue, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { nextInboxRow } from "@multica/core/inbox/open-row";
import { useWorkspacePaths } from "@multica/core/paths";
import { InboxArchiveButton, InboxBar, InboxBarButton, InboxBarStatus, InboxDoneAndArchiveButton, InboxOpenBar } from "../../inbox/components/inbox-bar";
import { inboxRowHref } from "../../inbox/components/inbox-display";
import { InboxKeptActions, InboxNextButton, useKeptInboxRowText } from "../../inbox/components/inbox-kept-actions";
import {
  InboxMoreMenu,
  InboxNotificationMenuItems,
  InboxSettledMenuItems,
  InboxSettledMoreMenu,
  useInboxUnsubscribeShortcut,
} from "../../inbox/components/inbox-more-menu";
import { InboxSnoozeMenu } from "../../inbox/components/inbox-snooze-menu";
import { formatSnoozeTime } from "../../inbox/components/inbox-snooze-time";
import { useInboxShortcut } from "../../inbox/components/use-inbox-shortcut";
import { useInboxSnooze } from "../../inbox/components/use-inbox-snooze";
import { useFilteredInboxRows } from "../../inbox/components/use-filtered-inbox-rows";
import { useUnsubscribeArchive } from "../../inbox/components/use-unsubscribe-archive";
import { useAutoArchiveCause } from "../../inbox/components/use-auto-archive-cause";
import {
  clearedLabelForItem,
  useArchiveInboxWithUndo,
  useLeaveInboxRow,
  useRestoreInbox,
} from "../../inbox/components/use-leave-inbox-row";
import { useLocale, useT } from "../../i18n";

/** Shared Inbox notification state & actions for an open issue detail header. */
function useIssueInboxNotification(issueId: string, isSnoozedView: boolean) {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const { rows, kept } = useFilteredInboxRows(wsId, isSnoozedView ? null : issueId, !isSnoozedView);
  const index = rows.findIndex((row) => row.issue_id === issueId);
  const row = index >= 0 ? rows[index]! : null;
  // A row kept after it left the Inbox on its own is no longer there to act on.
  const settled = kept && kept.reason !== "filtered" ? kept : null;
  const item = settled ? null : row;
  const next = row ? nextInboxRow(rows, issueId) : null;

  const leave = useLeaveInboxRow();
  const archiveWithUndo = useArchiveInboxWithUndo();
  const restore = useRestoreInbox();
  const unsubscribeArchive = useUnsubscribeArchive();
  const markRead = useMarkInboxRead();
  const markUnread = useMarkInboxUnread();
  const { snooze, unsnooze } = useInboxSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = item ? undefined : findSnoozedInboxIssue(snoozedList, issueId);

  // Archiving and leaving are separate steps: Done and archive archives the
  // notification whenever the status is saved, but only moves on while the
  // user is still reading it.
  const archiveNotification = (target: InboxItem) => {
    archiveWithUndo(target.id, issueId);
  };

  const leaveNotification = (target: InboxItem, nextRow: InboxItem | null) => {
    leave(issueId, nextRow, {
      kind: "archived",
      itemId: target.id,
      key: issueId,
      label: clearedLabelForItem(target),
      href: inboxRowHref(p, target),
      clearedAt: Date.now(),
    });
  };

  const archiveItem = () => {
    if (!item) return;
    archiveNotification(item);
    leaveNotification(item, next);
  };

  const unsubscribeItem = (scope: InboxUnsubscribeScope) => {
    if (!item?.issue_id) return;
    unsubscribeArchive({ id: item.id, issueId: item.issue_id }, scope);
    leave(issueId, next, {
      kind: "unsubscribed",
      itemId: item.id,
      issueId: item.issue_id,
      key: issueId,
      label: clearedLabelForItem(item),
      href: inboxRowHref(p, item),
      undoable: scope === "issue",
      clearedAt: Date.now(),
    });
  };

  const snoozeItem = (until: Date) => {
    if (!item) return;
    snooze(item, until);
    leave(issueId, next, {
      kind: "snoozed",
      itemId: item.id,
      key: issueId,
      label: clearedLabelForItem(item),
      href: inboxRowHref(p, item),
      until: until.toISOString(),
      wasRead: item.read === true,
      clearedAt: Date.now(),
    });
  };

  const moveOn = () => {
    const cleared: LastInboxCleared | undefined = settled
      ? settled.reason === "snoozed" && settled.item.snoozed_until
        ? {
            kind: "snoozed",
            itemId: settled.item.id,
            key: issueId,
            label: clearedLabelForItem(settled.item),
            href: inboxRowHref(p, settled.item),
            until: settled.item.snoozed_until,
            wasRead: settled.item.read === true,
            clearedAt: Date.now(),
          }
        : {
            kind: "archived",
            itemId: settled.item.id,
            key: issueId,
            label: clearedLabelForItem(settled.item),
            href: inboxRowHref(p, settled.item),
            clearedAt: Date.now(),
          }
      : undefined;
    leave(issueId, next, cleared);
  };

  // On the request's promise: picking Mark read/unread closes and unmounts
  // the dropdown menu before the request settles, and React Query skips
  // per-call onError callbacks once the observer unmounts.
  const toggleReadItem = () => {
    if (!item) return;
    const itemId = item.id;
    const store = useInboxSelectionStore.getState();
    if (item.read === true) {
      store.markManualUnread(wsId, itemId);
      void markUnread.mutateAsync(itemId).catch((err: unknown) => {
        useInboxSelectionStore.getState().clearManualUnread(wsId, itemId);
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.errors.mark_unread_failed),
        );
      });
    } else {
      store.clearManualUnread(wsId, itemId);
      void markRead.mutateAsync(itemId).catch((err: unknown) => {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.errors.mark_read_failed),
        );
      });
    }
  };

  return {
    wsId,
    item,
    settled,
    snoozed,
    next,
    restore,
    snooze,
    unsnooze,
    archiveItem,
    archiveNotification,
    leaveNotification,
    unsubscribeItem,
    snoozeItem,
    moveOn,
    toggleReadItem,
  };
}

/**
 * The Inbox page's inline header actions for an open issue notification:
 * Snooze and Archive when open; Undo and Next when settled; Back-at and Next
 * when snoozed. Less frequent actions (Mark unread, Unsubscribe) live at the
 * top of the header's unified `⋯` menu (`IssueInboxMoreMenuItems`).
 *
 * `movingOn`: the page is still handing off to another notification, so the
 * header slot stays up rather than blinking out and back in.
 */
export function IssueInboxBar({
  issueId,
  movingOn = false,
  isSnoozedView = false,
  onOpenMoreMenu,
  registerUnsubscribeShortcut = true,
  onMarkDone,
}: {
  issueId: string;
  movingOn?: boolean;
  /** Opened from the Snoozed tab: show only its snooze controls without touching the live Inbox list. */
  isSnoozedView?: boolean;
  /** Opens the header's unified `⋯` menu when `⇧E` needs an unsubscribe scope choice. */
  onOpenMoreMenu?: () => void;
  /** Disabled for guests, whose standalone `InboxMoreMenu` owns `⇧E`. */
  registerUnsubscribeShortcut?: boolean;
  /**
   * Sets the issue done. Resolves once that is saved and rejects when the
   * write fails. Left out where the issue cannot be marked done.
   */
  onMarkDone?: () => Promise<void>;
}) {
  const { t } = useT("inbox");
  const {
    wsId,
    item,
    settled,
    snoozed,
    next,
    restore,
    snooze,
    unsnooze,
    archiveItem,
    archiveNotification,
    leaveNotification,
    unsubscribeItem,
    snoozeItem,
    moveOn,
  } = useIssueInboxNotification(issueId, isSnoozedView);

  // Remember that this issue showed controls, so while the page is still
  // handing off to the next notification (`movingOn`) it stays up instead of
  // blinking out until the next issue mounts.
  const hadBarForIssueRef = useRef<string | null>(null);
  if (item || settled) hadBarForIssueRef.current = issueId;
  else if (!movingOn && hadBarForIssueRef.current === issueId) hadBarForIssueRef.current = null;

  const keptText = useKeptInboxRowText(wsId);
  const [snoozeOpen, setSnoozeOpen] = useState(false);
  const { cause, reason: archiveReason } = useAutoArchiveCause(settled);

  // Archived already, E moves on (to the next notification or Inbox Zero).
  useInboxShortcut("archiveInboxItem", item ? archiveItem : settled ? moveOn : null);
  useInboxShortcut(
    "snoozeInboxItem",
    item ? () => setSnoozeOpen(true) : snoozed ? () => unsnooze(snoozed.item_id, issueId) : null,
  );
  useInboxUnsubscribeShortcut({
    issueId,
    userId: item?.recipient_id,
    enabled: registerUnsubscribeShortcut && !!item,
    onUnsubscribe: unsubscribeItem,
    onAskScope: () => onOpenMoreMenu?.(),
  });

  // Done archives the issue's notifications on the server; archiving here as
  // well confirms it with an undo, which restores the notification and leaves
  // the issue done. Until the status is saved the row stays, so a write that
  // fails leaves it as it was.
  //
  // The archive follows the status write's own promise rather than a callback
  // on the write: React Query drops per-call callbacks once this header
  // unmounts, which happens the moment the user opens another notification,
  // and a dropped callback would leave the issue done with its notification
  // still in the Inbox. Moving on is the user's own doing, so it happens only
  // while they are still reading the notification they marked done.
  const shownRef = useRef<{ issueId: string; movingOn: boolean } | null>(null);
  useLayoutEffect(() => {
    shownRef.current = { issueId, movingOn };
    return () => {
      shownRef.current = null;
    };
  });
  const savingDoneRef = useRef<Set<string>>(new Set());

  const markDone = () => {
    if (!item || !onMarkDone) return;
    // One write per notification: a second click while the first is in flight
    // would archive the row twice.
    if (savingDoneRef.current.has(issueId)) return;
    savingDoneRef.current.add(issueId);
    const savedItem = item;
    const savedNext = next;
    const savedIssueId = issueId;
    onMarkDone().then(
      () => {
        savingDoneRef.current.delete(savedIssueId);
        archiveNotification(savedItem);
        const shown = shownRef.current;
        if (shown && shown.issueId === savedIssueId && !shown.movingOn) {
          leaveNotification(savedItem, savedNext);
        }
      },
      () => {
        // Nothing was saved, so the notification stays where it is and the
        // user can try again.
        savingDoneRef.current.delete(savedIssueId);
      },
    );
  };

  if (!item) {
    if (snoozed) {
      return (
        <SnoozedBar
          until={new Date(snoozed.snoozed_until)}
          open={snoozeOpen}
          onOpenChange={setSnoozeOpen}
          onSnooze={(until) => snooze({ id: snoozed.item_id }, until)}
          onUnsnooze={() => unsnooze(snoozed.item_id, issueId)}
          next={settled ? next : null}
          onNext={moveOn}
        />
      );
    }
    if (!settled) {
      if (movingOn && hadBarForIssueRef.current === issueId) {
        return (
          <InboxBar settled>
            <InboxBarStatus icon={<Archive />} label={t(($) => $.kept.archived)} />
          </InboxBar>
        );
      }
      return null;
    }
    // An agent at work says so in the header (`IssueAgentHeaderChip`), not here.
    const status = keptText.status(settled, cause, archiveReason === "agent_triggered");
    return (
      <InboxKeptActions
        label={status.label}
        hint={status.hint}
        undoLabel={status.undo}
        onUndo={() => restore(settled.item.id, { quiet: true })}
        next={next}
        onNext={moveOn}
      />
    );
  }

  return (
    <InboxOpenBar>
      {onMarkDone && <InboxDoneAndArchiveButton onClick={markDone} />}
      <InboxSnoozeMenu
        open={snoozeOpen}
        onOpenChange={setSnoozeOpen}
        onSnooze={snoozeItem}
        side="bottom"
        trigger={<InboxBarButton icon={<AlarmClock />} label={t(($) => $.snooze.action)} shortcut="snoozeInboxItem" />}
      />
      <InboxArchiveButton onClick={archiveItem} />
    </InboxOpenBar>
  );
}

/**
 * Notification menu items prepended to the issue header's unified `⋯` menu.
 * Renders Mark read/unread + Unsubscribe & archive when open, or Unsubscribe
 * when settled/snoozed/archived (returning `null` when nothing applies).
 */
export function IssueInboxMoreMenuItems({
  issueId,
  isSnoozedView = false,
  isArchivedView = false,
}: {
  issueId: string;
  isSnoozedView?: boolean;
  isArchivedView?: boolean;
}) {
  const { item, settled, snoozed, toggleReadItem, unsubscribeItem } = useIssueInboxNotification(
    issueId,
    isSnoozedView || isArchivedView,
  );

  if (isArchivedView) {
    return <InboxSettledMenuItems issueId={issueId} sectionHeaders />;
  }
  if (item) {
    return (
      <InboxNotificationMenuItems
        issueId={issueId}
        userId={item.recipient_id}
        read={item.read === true}
        onToggleRead={toggleReadItem}
        onUnsubscribe={unsubscribeItem}
        sectionHeaders
      />
    );
  }
  if (settled || snoozed) {
    return <InboxSettledMenuItems issueId={issueId} sectionHeaders />;
  }
  return null;
}

/**
 * Standalone notification `⋯` menu for guests on the Inbox page (guests do not
 * mount the issue-mutation `IssueDetailActionsDropdown`).
 */
export function IssueInboxGuestMoreMenu({
  issueId,
  isSnoozedView = false,
  isArchivedView = false,
}: {
  issueId: string;
  isSnoozedView?: boolean;
  isArchivedView?: boolean;
}) {
  const { item, settled, snoozed, toggleReadItem, unsubscribeItem } = useIssueInboxNotification(
    issueId,
    isSnoozedView || isArchivedView,
  );

  if (isArchivedView) {
    return <InboxSettledMoreMenu issueId={issueId} />;
  }
  if (item) {
    return (
      <InboxMoreMenu
        issueId={issueId}
        userId={item.recipient_id}
        read={item.read === true}
        onToggleRead={toggleReadItem}
        onUnsubscribe={unsubscribeItem}
      />
    );
  }
  if (settled || snoozed) {
    return <InboxSettledMoreMenu issueId={issueId} />;
  }
  return null;
}

/**
 * A snoozed issue's header controls: when it comes back, which opens the way
 * to bring it back now or change the time, then the way on.
 */
function SnoozedBar({
  until,
  open,
  onOpenChange,
  onSnooze,
  onUnsnooze,
  next,
  onNext,
}: {
  until: Date;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSnooze: (until: Date) => void;
  onUnsnooze: () => void;
  /** Set while the section keeps the row it snoozed in place. */
  next: InboxItem | null;
  onNext: () => void;
}) {
  const { t } = useT("inbox");
  const locale = useLocale();
  const label = t(($) => $.snooze.back_at, { time: formatSnoozeTime(until, new Date(), locale) });
  return (
    <InboxBar settled>
      <InboxSnoozeMenu
        open={open}
        onOpenChange={onOpenChange}
        snoozed
        onSnooze={onSnooze}
        onUnsnooze={onUnsnooze}
        side="bottom"
        trigger={<InboxBarButton icon={<AlarmClock />} label={label} />}
      />
      {next && <InboxNextButton next={next} onNext={onNext} />}
    </InboxBar>
  );
}
