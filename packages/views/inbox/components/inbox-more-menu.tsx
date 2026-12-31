"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { BellOff, Check, CheckCircle2, CircleDot, ListTree, MoreHorizontal } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import type { InboxUnsubscribeScope } from "@multica/core/inbox/mutations";
import { useToggleIssueSubscriber, useUnsubscribeFromIssueSubtree } from "@multica/core/issues/mutations";
import { childIssuesOptions, issueDetailOptions, issueSubscribersOptions } from "@multica/core/issues/queries";
import { isOwnIssue } from "@multica/core/issues/ownership";
import { agentListOptions } from "@multica/core/workspace/queries";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";
import { useInboxShortcut } from "./use-inbox-shortcut";

/**
 * Registers `⇧E` ("Unsubscribe & archive") outside the dropdown content so the
 * shortcut works while the menu is closed. When the issue has sub-issues (or
 * the child count is still loading), calls `onAskScope` to open the menu on
 * the scope choice instead of guessing.
 */
export function useInboxUnsubscribeShortcut({
  issueId,
  userId,
  enabled = true,
  onUnsubscribe,
  onAskScope,
}: {
  issueId: string;
  userId: string | undefined;
  enabled?: boolean;
  onUnsubscribe: (scope: InboxUnsubscribeScope) => void;
  onAskScope: () => void;
}) {
  const { offered, asksScope } = useUnsubscribeOffer(issueId, userId, enabled);
  useInboxShortcut(
    "unsubscribeArchiveInboxItem",
    enabled && offered ? (asksScope ? onAskScope : () => onUnsubscribe("issue")) : null,
  );
}

/**
 * Notification items for an open Inbox item: Mark as read/unread (`U`) and
 * "Unsubscribe & archive" (`⇧E`). Rendered either at the top of the header's
 * unified issue `⋯` menu (`sectionHeaders` on) or inside the standalone guest
 * `⋯` menu (`sectionHeaders` off).
 */
export function InboxNotificationMenuItems({
  issueId,
  userId,
  read,
  onToggleRead,
  onMarkDone,
  onUnsubscribe,
  sectionHeaders = false,
}: {
  issueId: string;
  userId: string | undefined;
  read: boolean;
  onToggleRead: () => void;
  /** Shown when the viewer can finish the issue and it is not already Done/Cancelled. */
  onMarkDone?: () => void;
  onUnsubscribe: (scope: InboxUnsubscribeScope) => void;
  /** Prepended to the issue's own `⋯` menu: label Notification & Issue groups. */
  sectionHeaders?: boolean;
}) {
  const { t } = useT("inbox");
  const { offered, asksScope, childCountKnown, childCount } = useUnsubscribeOffer(issueId, userId);

  // Keep harmless read-state toggling separate from issue-status and
  // subscription mutations so users never misclick into a side-effecting action.
  const readToggleItem = (
    /* onClick, not onSelect: Base UI's Menu.Item has no onSelect. */
    <DropdownMenuItem onClick={onToggleRead}>
      {read ? <CircleDot /> : <Check />}
      {read ? t(($) => $.context_menu.mark_unread) : t(($) => $.context_menu.mark_read)}
      <DropdownMenuShortcut>
        <ActionShortcutKeycaps action="markInboxUnread" />
      </DropdownMenuShortcut>
    </DropdownMenuItem>
  );

  const hasDirectMutating = Boolean(onMarkDone) || (offered && !asksScope);
  const directMutatingItems = hasDirectMutating ? (
    <>
      {onMarkDone && (
        <DropdownMenuItem onClick={onMarkDone}>
          <CheckCircle2 className="text-success" />
          {t(($) => $.context_menu.mark_done_archive)}
          <DropdownMenuShortcut>
            <ActionShortcutKeycaps action="markDoneArchiveInboxItem" />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      )}
      {offered && !asksScope && (
        <DropdownMenuItem onClick={() => onUnsubscribe("issue")}>
          <BellOff />
          {t(($) => $.context_menu.unsubscribe_archive)}
          <DropdownMenuShortcut>
            <ActionShortcutKeycaps action="unsubscribeArchiveInboxItem" />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      )}
    </>
  ) : null;

  const scopeGroup = offered && asksScope ? (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuGroup>
        {/* w-0 min-w-full keeps the explanatory sentence from stretching a w-auto menu; it wraps to the menu's own item width. */}
        <DropdownMenuLabel className="w-0 min-w-full whitespace-normal font-normal leading-snug">
          {t(($) => $.unsubscribe.title)}
        </DropdownMenuLabel>
        <DropdownMenuItem onClick={() => onUnsubscribe("issue")}>
          <BellOff />
          {t(($) => $.unsubscribe.this_issue)}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => onUnsubscribe("subtree")}>
          <ListTree />
          {childCountKnown
            ? t(($) => $.unsubscribe.subtree, { count: childCount })
            : t(($) => $.unsubscribe.subtree_unknown)}
        </DropdownMenuItem>
      </DropdownMenuGroup>
    </>
  ) : null;

  if (!sectionHeaders) {
    return (
      <>
        {readToggleItem}
        {directMutatingItems && (
          <>
            <DropdownMenuSeparator />
            {directMutatingItems}
          </>
        )}
        {scopeGroup}
      </>
    );
  }
  return (
    <>
      <DropdownMenuGroup>
        <DropdownMenuLabel>{t(($) => $.filters.section_notification)}</DropdownMenuLabel>
        {readToggleItem}
      </DropdownMenuGroup>
      {directMutatingItems && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>{directMutatingItems}</DropdownMenuGroup>
        </>
      )}
      {scopeGroup}
      <DropdownMenuSeparator />
    </>
  );
}

/**
 * Unsubscribe items once the open notification has settled (archived, snoozed).
 * Unlike "Unsubscribe & archive" it leaves the notification as it is. Renders
 * nothing where unsubscribing is not offered, so the unified `⋯` menu stays
 * untouched with no empty group or extra separator.
 */
export function InboxSettledMenuItems({
  issueId,
  sectionHeaders = false,
}: {
  issueId: string;
  sectionHeaders?: boolean;
}) {
  const { t } = useT("inbox");
  const { t: tIssues } = useT("issues");
  const userId = useAuthStore((s) => s.user?.id);
  const { offered, asksScope } = useUnsubscribeOffer(issueId, userId);
  const leave = useToggleIssueSubscriber(issueId);
  const leaveSubtree = useUnsubscribeFromIssueSubtree(issueId);
  if (!offered || !userId) return null;

  // On the request's promise: moving on to the next notification unmounts the
  // menu before the request settles, and React Query skips per-call callbacks then.
  const unsubscribe = () =>
    void leave.mutateAsync({ userId, userType: "member", subscribed: true }).then(
      () => toast.success(t(($) => $.kept.unsubscribed)),
      () => toast.error(tIssues(($) => $.detail.subscription_update_failed)),
    );
  const unsubscribeSubtree = () =>
    void leaveSubtree.mutateAsync({ userId, userType: "member" }).then(
      () => toast.success(t(($) => $.toasts.unsubscribed_archived_subtree)),
      () => toast.error(tIssues(($) => $.detail.unsubscribe_subtree_failed)),
    );

  const settledItems = (
    <>
      <DropdownMenuItem disabled={leave.isPending} onClick={unsubscribe}>
        <BellOff />
        {tIssues(($) => $.detail.unsubscribe_this)}
      </DropdownMenuItem>
      {asksScope && (
        <DropdownMenuItem disabled={leaveSubtree.isPending} onClick={unsubscribeSubtree}>
          <ListTree />
          {tIssues(($) => $.detail.unsubscribe_subtree)}
        </DropdownMenuItem>
      )}
    </>
  );

  if (!sectionHeaders) return settledItems;
  return (
    <>
      <DropdownMenuGroup>
        <DropdownMenuLabel>{t(($) => $.filters.section_notification)}</DropdownMenuLabel>
        {settledItems}
      </DropdownMenuGroup>
      <DropdownMenuSeparator />
    </>
  );
}

/**
 * Standalone notification `⋯` menu (used for guests who have no issue-mutation
 * `⋯` menu in the header). Registers `⇧E` and opens on the scope choice when
 * the issue has sub-issues.
 */
export function InboxMoreMenu({
  issueId,
  userId,
  read,
  onToggleRead,
  onUnsubscribe,
}: {
  issueId: string;
  /** The viewer. */
  userId: string | undefined;
  read: boolean;
  onToggleRead: () => void;
  onUnsubscribe: (scope: InboxUnsubscribeScope) => void;
}) {
  const { t } = useT("inbox");
  const [open, setOpen] = useState(false);

  useInboxUnsubscribeShortcut({
    issueId,
    userId,
    onUnsubscribe,
    onAskScope: () => setOpen(true),
  });

  const label = t(($) => $.detail.more_actions);

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger
        render={<IconButton label={label} tooltipSide="bottom" className="text-muted-foreground" />}
      >
        <MoreHorizontal />
      </DropdownMenuTrigger>
      <DropdownMenuContent side="bottom" align="end" className="w-auto min-w-56 max-w-80">
        <InboxNotificationMenuItems
          issueId={issueId}
          userId={userId}
          read={read}
          onToggleRead={onToggleRead}
          onUnsubscribe={onUnsubscribe}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * Standalone settled notification `⋯` menu (used for guests). Renders nothing
 * where unsubscribing is not offered.
 */
export function InboxSettledMoreMenu({ issueId }: { issueId: string }) {
  const { t } = useT("inbox");
  const userId = useAuthStore((s) => s.user?.id);
  const { offered } = useUnsubscribeOffer(issueId, userId);
  if (!offered || !userId) return null;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <IconButton label={t(($) => $.detail.more_actions)} tooltipSide="bottom" className="text-muted-foreground" />
        }
      >
        <MoreHorizontal />
      </DropdownMenuTrigger>
      <DropdownMenuContent side="bottom" align="end" className="w-auto min-w-56 max-w-80">
        <InboxSettledMenuItems issueId={issueId} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * Whether the viewer may leave the issue from the Inbox: they follow it, and
 * it is not theirs or their agent's. Unknown until every query behind that
 * has answered, so the offer never flashes where it does not belong.
 */
function useUnsubscribeOffer(issueId: string, userId: string | undefined, enabled = true) {
  const wsId = useWorkspaceId();
  const { data: issue } = useQuery({ ...issueDetailOptions(wsId, issueId), enabled });
  const { data: agents, isSuccess: agentsKnown } = useQuery({ ...agentListOptions(wsId), enabled });
  const { data: subscribers, isSuccess: subscribersKnown } = useQuery({
    ...issueSubscribersOptions(issueId),
    enabled,
  });
  const {
    data: children = [],
    isSuccess: childrenLoaded,
    isFetching: childrenFetching,
    isStale: childrenOutdated,
  } = useQuery({
    ...childIssuesOptions(wsId, issueId),
    enabled: enabled && !!issue,
  });
  const subscribed = !!subscribers?.some((s) => s.user_type === "member" && s.user_id === userId);
  const offered =
    !!issue && agentsKnown && subscribersKnown && subscribed && !isOwnIssue(issue, userId, agents ?? []);
  // A sub-issue created elsewhere marks the list stale until the coalesced
  // refresh lands; until then neither its length nor its emptiness holds.
  const childCountKnown = childrenLoaded && !childrenFetching && !childrenOutdated;
  return { offered, childCountKnown, childCount: children.length, asksScope: !childCountKnown || children.length > 0 };
}
