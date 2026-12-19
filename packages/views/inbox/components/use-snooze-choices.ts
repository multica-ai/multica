import { useState } from "react";
import { inboxSnoozeOptions, parseInboxSnoozeTime } from "@multica/core/inbox/snooze";
import { useModalStore } from "@multica/core/modals";
import { useMinuteNow } from "../../common/use-now";
import { useLocale, useT } from "../../i18n";

// A shared minute tick can predate opening the menu by up to a minute.
export function useSnoozeNow(): Date {
  const [openedAt] = useState(() => Date.now());
  return new Date(Math.max(openedAt, useMinuteNow()));
}

export function useSnoozeChoices(query: string) {
  const { t } = useT("inbox");
  const locale = useLocale();
  const now = useSnoozeNow();
  const format = new Intl.DateTimeFormat(locale, {
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
  const until = parseInboxSnoozeTime(query, now);
  const preview = until ? format.format(until) : "";
  const typed = until && {
    until,
    label: t(($) => $.snooze.picker_submit, { time: preview }),
  };
  const options = inboxSnoozeOptions(now)
    .map(({ preset, until }) => ({
      preset,
      until,
      label: t(($) => $.snooze[preset]),
      hint: format.format(until),
    }))
    .filter(({ hint }) => hint !== preview);
  return { options, typed };
}

// The menu or palette unmounts before Apply. Retain the initiating surface's
// action so only Inbox snoozes advance the open notification.
export function openSnoozeDialog(onSnooze: (until: Date) => void) {
  useModalStore.getState().open("inbox-snooze", { onSnooze });
}
