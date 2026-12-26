import { useState } from "react";
import {
  inboxSnoozeOptions,
  parseInboxSnoozeCandidates,
  type InboxSnoozePreset,
} from "@multica/core/inbox/snooze";
import { isNaturalTimePrefix, type NaturalTimeError } from "@multica/core/time/natural";
import { useModalStore } from "@multica/core/modals";
import { useMinuteNow } from "../../common/use-now";
import { useLocale, useT } from "../../i18n";
import { scoreRow } from "../../search/matching";

/** Shared preset search keywords across Inbox menu, Issue menu, and Command Bar. */
export const SNOOZE_PRESET_KEYWORDS: Record<InboxSnoozePreset, string[]> = {
  hours_1: ["in 1 hour", "1 hour", "an hour", "1h", "1小时", "1小时后", "一小时"],
  hours_3: ["in 3 hours", "3 hours", "3h", "3小时", "3小时后", "三小时"],
  today: ["today", "this morning", "morning", "in the morning", "今天", "今早", "今天上午", "上午"],
  evening: ["evening", "this evening", "tonight", "今晚", "傍晚", "今天傍晚"],
  tomorrow: ["tomorrow", "tom", "tmr", "tmrw", "tomorrow morning", "1 day", "明天", "明早", "明天上午", "1天"],
  next_week: ["next week", "1 week", "1w", "下周", "下星期", "1周"],
  next_month: ["next month", "a month", "month", "1 month", "下个月", "一个月后", "下月"],
};

export interface SnoozeCandidateChoice {
  id: string;
  until: Date;
  label: string;
  preview: string;
  note?: string;
}

export interface SnoozePresetChoice {
  preset: InboxSnoozePreset;
  until: Date;
  label: string;
  hint: string;
  keywords: string[];
}

// A shared minute tick can predate opening the menu by up to a minute.
export function useSnoozeNow(): Date {
  const [openedAt] = useState(() => Date.now());
  return new Date(Math.max(openedAt, useMinuteNow()));
}

/**
 * Shared preset ranking for Inbox menu, Issue submenu, and Command Bar so the
 * same query always orders presets identically across all three surfaces.
 */
function rankSnoozePresets(options: SnoozePresetChoice[], queryLower: string): SnoozePresetChoice[] {
  if (!queryLower) return options;
  return options
    .map((option, index) => ({
      option,
      index,
      score: scoreRow(
        option.label,
        [option.preset.replace(/_/g, " "), ...option.keywords],
        queryLower,
      ),
    }))
    .filter((entry) => entry.score > 0)
    .sort((a, b) => b.score - a.score || a.index - b.index)
    .map((entry) => entry.option);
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

  const trimmed = query.trim();
  const parsed = parseInboxSnoozeCandidates(trimmed, now, locale);
  const candidates: SnoozeCandidateChoice[] = parsed.candidates.map((candidate, index) => {
    const preview = format.format(candidate.date);
    const note =
      candidate.disambiguation === "tomorrow_monday"
        ? t(($) => $.snooze.disambiguate_tomorrow_monday)
        : candidate.disambiguation === "following_monday"
          ? t(($) => $.snooze.disambiguate_following_monday)
          : undefined;
    return {
      id: index === 0 ? "typed" : `typed-${index}`,
      until: candidate.date,
      label: t(($) => $.snooze.picker_submit, { time: preview }),
      preview,
      note,
    };
  });

  const candidatePreviews = new Set(candidates.map((c) => c.preview));
  const options: SnoozePresetChoice[] = inboxSnoozeOptions(now)
    .map(({ preset, until }) => ({
      preset,
      until,
      label: t(($) => $.snooze[preset]),
      hint: format.format(until),
      keywords: SNOOZE_PRESET_KEYWORDS[preset],
    }))
    .filter(({ hint }) => !candidatePreviews.has(hint));

  const queryLower = trimmed.toLowerCase();
  const filteredOptions = rankSnoozePresets(options, queryLower);

  // Never show an error while the user's prefix still matches a preset or looks
  // like an in-progress natural time expression (e.g. "mond", "next ", "12月").
  const error: NaturalTimeError | undefined =
    trimmed &&
    candidates.length === 0 &&
    filteredOptions.length === 0 &&
    !(parsed.error === "unrecognized" && isNaturalTimePrefix(trimmed))
      ? (parsed.error ?? "unrecognized")
      : undefined;

  return {
    candidates,
    typed: candidates[0],
    options,
    filteredOptions,
    error,
    hasQuery: trimmed.length > 0,
  };
}

// The menu or palette unmounts before Apply. Retain the initiating surface's
// action so only Inbox snoozes advance the open notification.
export function openSnoozeDialog(onSnooze: (until: Date) => void) {
  useModalStore.getState().open("inbox-snooze", { onSnooze });
}
