"use client";

import { useQuery } from "@tanstack/react-query";
import { AlarmClock } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { findSnoozedInboxIssue, snoozedInboxOptions } from "@multica/core/inbox/queries";
import type { Issue } from "@multica/core/types";
import {
  SNOOZE_MENU_CLASS,
  SnoozeMenuItems,
} from "../../inbox/components/inbox-snooze-menu";
import { formatSnoozeTime } from "../../inbox/components/inbox-snooze-time";
import { useIssueSnooze } from "../../inbox/components/use-inbox-snooze";
import type { MenuPrimitives } from "../../common/menu-primitives";
import { useLocale, useT } from "../../i18n";

/**
 * Snooze submenu inside the issue `⋯` dropdown and right-click context menus
 * (MUL-11141). Works on any issue — whether or not it currently has an active
 * inbox notification — and reuses the same presets, custom date/time picker,
 * and snoozed-list cache as the Inbox.
 */
export function IssueSnoozeMenuItem({
  issue,
  primitives: P,
  onClose,
}: {
  issue: Issue;
  primitives: MenuPrimitives;
  onClose: () => void;
}) {
  const { t } = useT("inbox");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = findSnoozedInboxIssue(snoozedList, issue.id);

  const currentLabel = snoozed
    ? formatSnoozeTime(new Date(snoozed.snoozed_until), new Date(), locale)
    : undefined;

  return (
    <P.Sub>
      <P.SubTrigger>
        <AlarmClock className="h-3.5 w-3.5" />
        {currentLabel ? (
          <>
            <span className="flex-1">{t(($) => $.snooze.action)}</span>
            <span className="max-w-28 truncate text-muted-foreground tabular-nums">
              {currentLabel}
            </span>
          </>
        ) : (
          t(($) => $.snooze.action)
        )}
      </P.SubTrigger>
      <P.SubContent className={SNOOZE_MENU_CLASS}>
        <SnoozeMenuItems
          primitives={P}
          onClose={onClose}
          onSnooze={(until) => snoozeIssue(issue, until)}
          onUnsnooze={snoozed ? () => unsnoozeIssue(issue.id) : undefined}
          onCancel={snoozed?.standalone ? () => unsnoozeIssue(issue.id, { discard: true }) : undefined}
        />
      </P.SubContent>
    </P.Sub>
  );
}
