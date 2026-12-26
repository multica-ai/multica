import { useLocale } from "../../i18n";
import { useMinuteNow } from "../../common/use-now";
import { useViewingTimezone } from "../../common/use-viewing-timezone";

const DAY_MS = 86_400_000;

/** A zone this browser's ICU data does not carry falls back to local time. */
function formatter(locale: string, timeZone: string | undefined, options: Intl.DateTimeFormatOptions) {
  try {
    return new Intl.DateTimeFormat(locale, { ...options, timeZone });
  } catch {
    return new Intl.DateTimeFormat(locale, options);
  }
}

/** The calendar day `at` falls on in `timeZone`, as a day number. */
function dayNumber(at: Date, timeZone: string | undefined): number {
  const parts = formatter("en-US", timeZone, { year: "numeric", month: "numeric", day: "numeric" }).formatToParts(at);
  const part = (type: string) => Number(parts.find((p) => p.type === type)?.value);
  return Date.UTC(part("year"), part("month") - 1, part("day")) / DAY_MS;
}

/** "HH:mm" on `timeZone`'s clock; "" when `iso` is not a date. */
export function clockInTimeZone(iso: string, timeZone: string | undefined): string {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return "";
  return formatter("en-GB", timeZone, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(at);
}

/**
 * When something runs next, as short as the distance allows: "Today 21:00",
 * "Tomorrow 08:00", "Fri 18:00", then "Jan 5 09:00".
 */
export function formatAutomationTime(
  iso: string | null | undefined,
  { locale, timeZone, now }: { locale: string; timeZone?: string; now: number },
): string {
  const at = new Date(iso ?? "");
  if (Number.isNaN(at.getTime())) return "";
  const today = new Date(now);
  const days = dayNumber(at, timeZone) - dayNumber(today, timeZone);
  let day: string;
  if (Math.abs(days) <= 1) {
    day = new Intl.RelativeTimeFormat(locale, { numeric: "auto" }).format(days, "day");
  } else if (days > 1 && days < 7) {
    day = formatter(locale, timeZone, { weekday: "short" }).format(at);
  } else {
    const year = formatter("en-US", timeZone, { year: "numeric" });
    day = formatter(locale, timeZone, {
      month: "short",
      day: "numeric",
      ...(year.format(at) === year.format(today) ? {} : { year: "numeric" as const }),
    }).format(at);
  }
  return `${day.charAt(0).toLocaleUpperCase(locale)}${day.slice(1)} ${clockInTimeZone(iso!, timeZone)}`;
}

/** `formatAutomationTime` in the viewer's language and timezone, re-read every minute. */
export function useAutomationTime(): (iso: string | null | undefined) => string {
  const locale = useLocale();
  const timeZone = useViewingTimezone();
  const now = useMinuteNow();
  return (iso) => formatAutomationTime(iso, { locale, timeZone, now });
}
