"use client";

import { AlarmClock } from "@multica/ui/icons";
import type { SnoozedInboxIssue } from "@multica/core/types";
import { useLocale, useT } from "../../i18n";
import { InboxIssueRow } from "./inbox-issue-row";
import { formatSnoozeTime } from "./inbox-snooze-time";

/**
 * The Snoozed tab on a phone's Inbox page: each snoozed issue and when it
 * comes back, soonest first. Opening one leaves it snoozed and unread.
 */
export function SnoozedInboxList({
  wsId,
  rows,
  selectedKey,
  onSelect,
}: {
  wsId: string;
  rows: readonly SnoozedInboxIssue[];
  selectedKey: string;
  onSelect: (issueId: string) => void;
}) {
  const { t } = useT("inbox");
  if (rows.length === 0) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center px-6 py-16 text-center text-muted-foreground">
        <AlarmClock className="mb-3 h-8 w-8 text-faint-foreground" />
        <p className="text-body">{t(($) => $.snooze.view_empty)}</p>
        <p className="mt-1 text-caption">{t(($) => $.snooze.view_empty_description)}</p>
      </div>
    );
  }
  return (
    <ul className="flex-1 min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel space-y-px py-2">
      {rows.map((entry) => (
        <li key={entry.issue_id}>
          <SnoozedInboxRow
            wsId={wsId}
            entry={entry}
            selected={entry.issue_id === selectedKey}
            onSelect={() => onSelect(entry.issue_id)}
          />
        </li>
      ))}
    </ul>
  );
}

function SnoozedInboxRow({
  wsId,
  entry,
  selected,
  onSelect,
}: {
  wsId: string;
  entry: SnoozedInboxIssue;
  selected: boolean;
  onSelect: () => void;
}) {
  const { t } = useT("inbox");
  const locale = useLocale();
  const backAt = t(($) => $.snooze.back_at, { time: formatSnoozeTime(new Date(entry.snoozed_until), new Date(), locale) });
  return (
    <InboxIssueRow
      wsId={wsId}
      issueId={entry.issue_id}
      title={entry.issue_title}
      identifier={entry.issue_identifier}
      status={entry.issue_status}
      icon={AlarmClock}
      reason={`${backAt}${entry.updates > 0 ? ` · ${t(($) => $.snooze.updates, { count: entry.updates })}` : ""}`}
      selected={selected}
      onSelect={onSelect}
    />
  );
}
