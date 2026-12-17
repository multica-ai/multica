"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlarmClock, CalendarDays, ChevronRight, Undo2, X } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { findSnoozedInboxIssue, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { inboxSnoozeOptions } from "@multica/core/inbox/snooze";
import type { Issue } from "@multica/core/types";
import {
  SnoozeTimePicker,
  useSnoozePresetLabel,
} from "../../inbox/components/inbox-snooze-menu";
import { formatSnoozeTime } from "../../inbox/components/inbox-snooze-time";
import { useIssueSnooze } from "../../inbox/components/use-inbox-snooze";
import type { MenuPrimitives } from "../../common/menu-primitives";
import { useLocale, useT } from "../../i18n";
import { SubmenuPanel } from "./issue-actions-menu-items";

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
  const presetLabel = useSnoozePresetLabel();
  const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = findSnoozedInboxIssue(snoozedList, issue.id);

  const [picking, setPicking] = useState(false);
  const [now, setNow] = useState(() => new Date());

  const currentLabel = snoozed
    ? formatSnoozeTime(new Date(snoozed.snoozed_until), now, locale)
    : undefined;

  return (
    <P.Sub
      onOpenChange={(open) => {
        if (open) {
          setNow(new Date());
          setPicking(false);
        }
      }}
    >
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
      <P.SubContent className={picking ? "w-auto p-1" : "w-64"}>
        {picking ? (
          <SubmenuPanel>
            <SnoozeTimePicker
              now={now}
              onBack={() => setPicking(false)}
              onSnooze={(until) => {
                snoozeIssue(issue, until);
                onClose();
              }}
            />
          </SubmenuPanel>
        ) : (
          <>
            {snoozed && (
              <>
                {snoozed.standalone && (
                  <P.Item onClick={() => unsnoozeIssue(issue.id, { discard: true })}>
                    <X className="h-3.5 w-3.5" />
                    {t(($) => $.snooze.cancel)}
                  </P.Item>
                )}
                <P.Item onClick={() => unsnoozeIssue(issue.id)}>
                  <Undo2 className="h-3.5 w-3.5" />
                  {t(($) => $.snooze.unsnooze)}
                </P.Item>
                <P.Separator />
              </>
            )}
            {(() => {
              const options = inboxSnoozeOptions(now);
              const relativeOptions = options.filter((o) => o.group === "relative");
              const calendarOptions = options.filter((o) => o.group === "calendar");
              const renderOption = (option: (typeof options)[number]) => (
                <P.Item key={option.preset} onClick={() => snoozeIssue(issue, option.until)}>
                  <span className="min-w-0 flex-1">{presetLabel(option.preset)}</span>
                  <span className="ml-auto shrink-0 pl-3 text-caption whitespace-nowrap tabular-nums text-muted-foreground">
                    {formatSnoozeTime(option.until, now, locale, { preferWeekday: true })}
                  </span>
                </P.Item>
              );
              return (
                <>
                  {relativeOptions.map(renderOption)}
                  <P.Separator />
                  {calendarOptions.map(renderOption)}
                </>
              );
            })()}
            <P.Separator />
            <P.Item closeOnClick={false} onClick={() => setPicking(true)}>
              <CalendarDays className="h-3.5 w-3.5" />
              <span className="flex-1">{t(($) => $.snooze.pick_time)}</span>
              <ChevronRight className="ml-auto h-3.5 w-3.5 text-muted-foreground" />
            </P.Item>
          </>
        )}
      </P.SubContent>
    </P.Sub>
  );
}
