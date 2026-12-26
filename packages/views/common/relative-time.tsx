"use client";

import { browserTimezone } from "./timezone-select";
import { useViewingTimezone } from "./use-viewing-timezone";
import { useMinuteNow } from "./use-now";
import { DeferredTooltip } from "./deferred-tooltip";
import { useLocale, useT } from "../i18n";

const MINUTE_MS = 60_000;
const RELATIVE_DAYS = 7;

type RelativeLabels = {
  justNow: () => string;
  minutesAgo: (count: number) => string;
  hoursAgo: (count: number) => string;
  daysAgo: (count: number) => string;
};

const formattableZones = new Map<string, string>();

/**
 * The zone itself when this browser's Intl can format in it, else the
 * browser's own zone. The server validates the preference with Go's tz
 * database, which accepts names Intl throws a RangeError on ("Local", or a
 * zone newer than a packaged desktop build's ICU data) — and a throw here
 * would take down every table row, not just one label.
 */
export function formattableTimeZone(timeZone: string): string {
  let resolved = formattableZones.get(timeZone);
  if (resolved === undefined) {
    try {
      new Intl.DateTimeFormat(undefined, { timeZone });
      resolved = timeZone;
    } catch {
      resolved = browserTimezone();
    }
    formattableZones.set(timeZone, resolved);
  }
  return resolved;
}

function yearIn(at: Date, locale: string, timeZone: string) {
  return new Intl.DateTimeFormat(locale, { year: "numeric", timeZone }).format(at);
}

/**
 * The short label for a past instant: relative within a week ("5m ago",
 * "2d ago"), then the date — without the year when it is this year. A week
 * is where relative stops being scannable: "400d ago" says less than a date.
 * The year is judged on the viewer's clock, so a New Year's Eve update reads
 * the same here as in the issue sidebar. An instant slightly in the future
 * (client clock behind the server) is "just now". Not a date → the string.
 */
export function formatRelativeTime(
  iso: string,
  nowMs: number,
  locale: string,
  timeZone: string,
  labels: RelativeLabels,
): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return iso;
  const minutes = Math.floor((nowMs - at.getTime()) / MINUTE_MS);
  if (minutes < 1) return labels.justNow();
  if (minutes < 60) return labels.minutesAgo(minutes);
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return labels.hoursAgo(hours);
  const days = Math.floor(hours / 24);
  if (days < RELATIVE_DAYS) return labels.daysAgo(days);
  const sameYear = yearIn(at, locale, timeZone) === yearIn(new Date(nowMs), locale, timeZone);
  return new Intl.DateTimeFormat(locale, {
    month: "short",
    day: "numeric",
    ...(sameYear ? {} : { year: "numeric" }),
    timeZone,
  }).format(at);
}

/** The full date and time of an instant on the viewer's clock. */
export function formatExactTime(iso: string, locale: string, timeZone: string): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return iso;
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short", timeZone }).format(at);
}

/** A past timestamp as "5m ago" / "Dec 12", with the exact time on hover. */
export function RelativeTime({ value, className }: { value: string; className?: string }) {
  const { t } = useT("common");
  const locale = useLocale();
  const timeZone = formattableTimeZone(useViewingTimezone());
  const now = useMinuteNow();
  const label = formatRelativeTime(value, now, locale, timeZone, {
    justNow: () => t(($) => $.time.just_now),
    minutesAgo: (count) => t(($) => $.time.minutes_ago, { count }),
    hoursAgo: (count) => t(($) => $.time.hours_ago, { count }),
    daysAgo: (count) => t(($) => $.time.days_ago, { count }),
  });
  return (
    <DeferredTooltip
      content={formatExactTime(value, locale, timeZone)}
      trigger={
        <time dateTime={value} className={className}>
          {label}
        </time>
      }
    />
  );
}
