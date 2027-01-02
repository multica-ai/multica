"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import type { V1WorkspaceSidebarPrefs } from "@multica/core/navigation";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import {
  deduplicateInboxItems,
  inboxListOptions,
  snoozedInboxOptions,
  useInboxUnreadCount,
} from "@multica/core/inbox/queries";
import { useInboxSnoozeWake } from "@multica/core/inbox/use-snooze-wake";
import { subscribedIssueIdsOptions } from "@multica/core/issues/subscribed";
import {
  buildV1WaitingEntries,
  countV1InboxUnread,
  countV1InboxWorking,
} from "../inbox/components/v1-inbox-sections";
import { useV1InboxPlacement } from "../inbox/components/use-v1-inbox-placement";
import { deriveIssueSurfaceActivity } from "../issues/surface/activity";
import { useT } from "../i18n";
import { useAppShell } from "./app-shell-context";
import { V1_UNREAD_BADGE_CLASS, V1_UNREAD_DOT_SLOT_CLASS } from "./rail-styles";

export function useInboxSidebarCounts({
  wsId,
  guest,
  inboxWorkingScope,
  enableSnoozeWake = false,
}: {
  wsId: string;
  guest: boolean;
  inboxWorkingScope: V1WorkspaceSidebarPrefs["inboxWorkingScope"];
  enableSnoozeWake?: boolean;
}) {
  const { t } = useT("layout");
  const grouped = useAppShell()?.v1InboxEnabled ?? false;
  const memberWsId = grouped && !guest && wsId ? wsId : undefined;
  const inboxUnreadRaw = useInboxUnreadCount(wsId || undefined);
  useInboxSnoozeWake(enableSnoozeWake ? wsId || undefined : undefined);
  const { data: taskSnapshot } = useQuery({
    ...agentTaskSnapshotOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: rawInboxItems } = useQuery({
    ...inboxListOptions(wsId),
    enabled: grouped && !!wsId,
  });
  const { data: subscribedIssueList = [] } = useQuery({
    ...subscribedIssueIdsOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: snoozedRows = [] } = useQuery({
    ...snoozedInboxOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { activityByIssueId } = useMemo(
    () => deriveIssueSurfaceActivity(memberWsId && taskSnapshot ? taskSnapshot : []),
    [memberWsId, taskSnapshot],
  );
  const subscribedIssueIds = useMemo(
    () => new Set(subscribedIssueList),
    [subscribedIssueList],
  );
  const snoozedIssueIds = useMemo(
    () => new Set(snoozedRows.map((row) => row.issue_id)),
    [snoozedRows],
  );
  const deduplicatedInboxItems = useMemo(
    () => (rawInboxItems ? deduplicateInboxItems(rawInboxItems) : []),
    [rawInboxItems],
  );
  const {
    placement,
    waiting: { waitingByIssueId: waitingInboxByIssueId },
  } = useV1InboxPlacement(wsId || undefined, rawInboxItems, activityByIssueId, grouped && !!wsId);
  // Only what is running or queued counts here: a task waiting to resume moves
  // to the Inbox's Waiting tab, and the tooltip says how many there are.
  const inboxWorkingCount = useMemo(
    () =>
      countV1InboxWorking({
        inboxItems: deduplicatedInboxItems,
        placement,
        subscribedIssueIds,
        snoozedIssueIds,
        scope: guest ? "mine" : inboxWorkingScope,
      }),
    [deduplicatedInboxItems, placement, subscribedIssueIds, snoozedIssueIds, guest, inboxWorkingScope],
  );
  const inboxWaitingCount = useMemo(
    () =>
      buildV1WaitingEntries({
        waitingByIssueId: waitingInboxByIssueId,
        inboxItems: deduplicatedInboxItems,
        placement,
        subscribedIssueIds,
        snoozedIssueIds,
      }).length,
    [waitingInboxByIssueId, deduplicatedInboxItems, placement, subscribedIssueIds, snoozedIssueIds],
  );
  const inboxWorkingTooltip =
    inboxWaitingCount > 0
      ? t(($) => $.panels.team.running_and_waiting_tasks, {
          running: inboxWorkingCount,
          waiting: inboxWaitingCount,
        })
      : t(($) => $.panels.team.running_tasks, { count: inboxWorkingCount });
  const unread = useMemo(
    () => countV1InboxUnread(deduplicatedInboxItems, placement),
    [deduplicatedInboxItems, placement],
  );

  return {
    inboxUnread: grouped && rawInboxItems ? unread.needsMe : inboxUnreadRaw,
    inboxUpdates: grouped && rawInboxItems ? unread.updates : 0,
    inboxWorkingCount: grouped ? inboxWorkingCount : 0,
    inboxWorkingTooltip,
  };
}

export function InboxSidebarBadges({
  wsId,
  guest,
  prefs,
  enableSnoozeWake,
}: {
  wsId: string;
  guest: boolean;
  prefs: V1WorkspaceSidebarPrefs;
  enableSnoozeWake?: boolean;
}) {
  const { t: tInbox } = useT("inbox");
  const { inboxUnread, inboxUpdates, inboxWorkingCount, inboxWorkingTooltip } = useInboxSidebarCounts({
    wsId,
    guest,
    inboxWorkingScope: prefs.inboxWorkingScope,
    enableSnoozeWake,
  });
  return (
    <>
      {!guest && prefs.inboxWorkingShowInSidebar && inboxWorkingCount > 0 ? (
        <TooltipHint
          label={inboxWorkingTooltip}
          side="right"
        >
          <span
            data-slot="v1-inbox-working-badge"
            className="inline-flex shrink-0 items-center gap-1 text-micro font-normal tabular-nums text-muted-foreground"
          >
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-faint-foreground"
            />
            {inboxWorkingCount}
          </span>
        </TooltipHint>
      ) : null}
      {inboxUnread > 0 ? (
        <span
          data-slot="v1-inbox-unread-badge"
          className={V1_UNREAD_BADGE_CLASS}
        >
          {inboxUnread > 99 ? "99+" : inboxUnread}
        </span>
      ) : inboxUpdates > 0 ? (
        <span
          data-slot="v1-inbox-updates-dot"
          role="img"
          aria-label={`${tInbox(($) => $.list.updates_title)} ${inboxUpdates}`}
          className={V1_UNREAD_DOT_SLOT_CLASS}
        >
          <span className="size-1.5 rounded-full bg-brand" />
        </span>
      ) : null}
    </>
  );
}
