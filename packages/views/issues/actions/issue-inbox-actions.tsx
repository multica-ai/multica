"use client";

import { useRef, useState } from "react";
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
import type { InboxItem, Issue } from "@multica/core/types";
import { findSnoozedInboxIssue, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueDetailOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { nextInboxRow } from "@multica/core/inbox/open-row";
import { useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { InboxArchiveButton, InboxBar, InboxBarButton, InboxBarStatus, InboxMarkDoneButton, InboxOpenBar } from "../../inbox/components/inbox-bar";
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
import { useInboxSnooze, useIssueSnooze } from "../../inbox/components/use-inbox-snooze";
import { useFilteredInboxRows } from "../../inbox/components/use-filtered-inbox-rows";
import {
  collectV1WaitingHeldIssueIds,
  combineV1NeedsMeHeldIssueIds,
  combineV1WorkingIssueIds,
  nextV1InboxRow,
  nextV1WorkingInboxRow,
} from "../../inbox/components/v1-inbox-sections";
import { useV1ActionRequiredIssueIds } from "../../inbox/components/use-v1-action-required-issue-ids";
import { useV1WaitingIssues } from "../../inbox/components/use-v1-waiting-issues";
import { useAppShell } from "../../layout/app-shell-context";
import { canMarkInboxIssueDone, useMarkDoneArchive } from "../../inbox/components/use-mark-done-archive";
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
  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  const { rows, kept, notifications, activityByIssueId, activeIssueIds, agentFilter } =
    useFilteredInboxRows(
      wsId,
      isSnoozedView ? null : issueId,
      !isSnoozedView,
    );
  const actionRequiredIssueIds = useV1ActionRequiredIssueIds(
    wsId,
    notifications,
    v1Enabled && !isSnoozedView,
  );
  const { waitingIssueIds } = useV1WaitingIssues(
    wsId,
    v1Enabled && !isSnoozedView,
  );
  const inFlightIssueIds = combineV1WorkingIssueIds(activeIssueIds, waitingIssueIds);
  const heldInNeedsMeIssueIds = combineV1NeedsMeHeldIssueIds(
    actionRequiredIssueIds,
    collectV1WaitingHeldIssueIds(notifications, activeIssueIds, waitingIssueIds),
  );
  const index = rows.findIndex((row) => row.issue_id === issueId);
  const row = index >= 0 ? rows[index]! : null;
  // A row kept after it left the Inbox on its own is no longer there to act on.
  const settled = kept && kept.reason !== "filtered" ? kept : null;
  const item = settled ? null : row;
  const next = row
    ? v1Enabled
      ? agentFilter === "running"
        ? nextV1WorkingInboxRow(rows, issueId, activityByIssueId, undefined, actionRequiredIssueIds)
        : nextV1InboxRow(rows, issueId, inFlightIssueIds, undefined, heldInNeedsMeIssueIds)
      : nextInboxRow(rows, issueId)
    : null;

  const leave = useLeaveInboxRow();
  const archiveWithUndo = useArchiveInboxWithUndo();
  const restore = useRestoreInbox();
  const markDoneArchive = useMarkDoneArchive();
  const unsubscribeArchive = useUnsubscribeArchive();
  const markRead = useMarkInboxRead();
  const markUnread = useMarkInboxUnread();
  const { snooze, unsnooze } = useInboxSnooze();
  const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = item ? undefined : findSnoozedInboxIssue(snoozedList, issueId);
  const guest = useIsGuest(wsId);
  const statusCatalog = useIssueStatuses(wsId);
  const { data: issue } = useQuery({ ...issueDetailOptions(wsId, issueId), enabled: !!item && !guest });
  const settledQuestionCommentId =
    settled?.reason === "archived" && settled.item.type === "agent_question"
      ? settled.item.details?.comment_id
      : undefined;
  const { data: settledQuestionClosed = false } = useQuery({
    ...issueTimelineOptions(issueId),
    enabled: false,
    select: (entries) => {
      if (!settledQuestionCommentId) return false;
      const entry = entries.find(
        (candidate) => candidate.type === "comment" && candidate.id === settledQuestionCommentId,
      );
      return Boolean(entry && (entry.question_answered_at || entry.question_dismissed));
    },
  });
  const currentStatus = issue?.status ?? item?.issue_status ?? null;
  const canMarkDone = canMarkInboxIssueDone({
    guest,
    item,
    issue,
    catalog: statusCatalog,
  });

  const archiveItem = () => {
    if (!item) return;
    const href = inboxRowHref(p, item);
    archiveWithUndo(item.id, issueId, { returnHref: href });
    leave(issueId, next, {
      kind: "archived",
      itemId: item.id,
      key: issueId,
      label: clearedLabelForItem(item),
      href,
      clearedAt: Date.now(),
    });
  };

  const markDoneItem = () => {
    if (!item || !canMarkDone || !currentStatus) return;
    const label = clearedLabelForItem(item);
    const href = inboxRowHref(p, item);
    const actionId = markDoneArchive({
      id: item.id,
      issueId,
      prevStatus: currentStatus,
      returnHref: href,
    });
    leave(issueId, next, {
      kind: "done_archived",
      actionId,
      itemId: item.id,
      issueId,
      prevStatus: currentStatus,
      key: issueId,
      label,
      href,
      clearedAt: Date.now(),
    });
  };

  const unsubscribeItem = (scope: InboxUnsubscribeScope) => {
    if (!item?.issue_id) return;
    const href = inboxRowHref(p, item);
    unsubscribeArchive({ id: item.id, issueId: item.issue_id, returnHref: href }, scope);
    leave(issueId, next, {
      kind: "unsubscribed",
      itemId: item.id,
      issueId: item.issue_id,
      key: issueId,
      label: clearedLabelForItem(item),
      href,
      undoable: scope === "issue",
      clearedAt: Date.now(),
    });
  };

  const snoozeItem = (until: Date) => {
    if (!item) return;
    const href = inboxRowHref(p, item);
    snooze(item, until, { returnHref: href });
    leave(issueId, next, {
      kind: "snoozed",
      itemId: item.id,
      key: issueId,
      label: clearedLabelForItem(item),
      href,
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
            ...(settledQuestionClosed ? { undoable: false } : {}),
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
    settledQuestionClosed,
    snoozed,
    next,
    canMarkDone,
    restore,
    unsnooze,
    snoozeIssue,
    unsnoozeIssue,
    archiveItem,
    markDoneItem,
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
}: {
  issueId: string;
  movingOn?: boolean;
  /** Opened from the Snoozed tab: show only its snooze controls without touching the live Inbox list. */
  isSnoozedView?: boolean;
  /** Opens the header's unified `⋯` menu when `⇧E` needs an unsubscribe scope choice. */
  onOpenMoreMenu?: () => void;
  /** Disabled for guests, whose standalone `InboxMoreMenu` owns `⇧E`. */
  registerUnsubscribeShortcut?: boolean;
}) {
  const { t } = useT("inbox");
  const {
    wsId,
    item,
    settled,
    settledQuestionClosed,
    snoozed,
    next,
    canMarkDone,
    restore,
    unsnooze,
    snoozeIssue,
    unsnoozeIssue,
    archiveItem,
    markDoneItem,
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
  useInboxShortcut("markDoneArchiveInboxItem", canMarkDone ? markDoneItem : null);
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

  if (!item) {
    if (snoozed) {
      return (
        <SnoozedBar
          until={new Date(snoozed.snoozed_until)}
          open={snoozeOpen}
          onOpenChange={setSnoozeOpen}
          onSnooze={(until) =>
            snoozeIssue(
              {
                id: issueId,
                identifier: snoozed.issue_identifier,
                title: snoozed.issue_title,
                status: snoozed.issue_status,
              },
              until,
            )
          }
          onUnsnooze={() => unsnooze(snoozed.item_id, issueId)}
          onCancel={snoozed.standalone ? () => unsnoozeIssue(issueId, { discard: true }) : undefined}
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
    // Once a question is answered or dismissed, restoring its `agent_question`
    // row would resurrect a stale "Waiting for your answer" prompt, so omit
    // Undo archive for closed questions.
    const status = keptText.status(settled, cause, archiveReason === "agent_triggered");
    return (
      <InboxKeptActions
        label={status.label}
        hint={status.hint}
        undoLabel={status.undo}
        onUndo={
          settledQuestionClosed
            ? undefined
            : () => restore(settled.item.id, { quiet: true })
        }
        next={next}
        onNext={moveOn}
      />
    );
  }

  return (
    <InboxOpenBar>
      <InboxSnoozeMenu
        open={snoozeOpen}
        onOpenChange={setSnoozeOpen}
        onSnooze={snoozeItem}
        side="bottom"
        trigger={
          <InboxBarButton
            icon={<AlarmClock />}
            label={t(($) => $.snooze.action)}
            shortcut="snoozeInboxItem"
            iconOnly
          />
        }
      />
      {canMarkDone && <InboxMarkDoneButton onClick={markDoneItem} />}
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
  const { item, settled, snoozed, canMarkDone, toggleReadItem, markDoneItem, unsubscribeItem } = useIssueInboxNotification(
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
        onMarkDone={canMarkDone ? markDoneItem : undefined}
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
 * Non-inbox issue header status pill: renders nothing unless this issue is
 * currently snoozed for the viewer, in which case it shows the return time and
 * opens the snooze menu to cancel, bring back now, or reschedule (MUL-11141).
 */
export function IssueSnoozeBar({ issue }: { issue: Issue }) {
  const wsId = useWorkspaceId();
  const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = findSnoozedInboxIssue(snoozedList, issue.id);
  const [open, setOpen] = useState(false);

  if (!snoozed) return null;

  return (
    <SnoozedBar
      until={new Date(snoozed.snoozed_until)}
      open={open}
      onOpenChange={setOpen}
      onSnooze={(until) => snoozeIssue(issue, until)}
      onUnsnooze={() => unsnoozeIssue(issue.id)}
      onCancel={snoozed.standalone ? () => unsnoozeIssue(issue.id, { discard: true }) : undefined}
      next={null}
      onNext={() => {}}
    />
  );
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
  onCancel,
  next,
  onNext,
}: {
  until: Date;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSnooze: (until: Date) => void;
  onUnsnooze: () => void;
  onCancel?: () => void;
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
        onSnooze={onSnooze}
        onUnsnooze={onUnsnooze}
        onCancel={onCancel}
        side="bottom"
        trigger={<InboxBarButton icon={<AlarmClock />} label={label} />}
      />
      {next && <InboxNextButton next={next} onNext={onNext} />}
    </InboxBar>
  );
}
