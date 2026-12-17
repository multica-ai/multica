import type { InboxItem } from "../types";

/** How long the Inbox offers to snooze an issue for. */
export type InboxSnoozePreset = "hours_1" | "hours_3" | "today" | "tomorrow" | "next_week";

/** Visual and semantic grouping of snooze presets. */
export type InboxSnoozeGroup = "relative" | "calendar";

export interface InboxSnoozeOption {
  preset: InboxSnoozePreset;
  group: InboxSnoozeGroup;
  until: Date;
}

/** The server refuses a snooze further out than this. */
export const INBOX_SNOOZE_MAX_DAYS = 366;

/** Where calendar snooze presets and the date picker's default time land. */
export const INBOX_SNOOZE_MORNING = "09:00";

const MORNING_HOUR = 9;
// Between midnight and this hour, the first calendar preset targets today at 9:00.
const LATE_NIGHT_END_HOUR = 6;
const HOUR_MS = 60 * 60 * 1000;

function atMorning(now: Date, daysAhead: number): Date {
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() + daysAhead, MORNING_HOUR, 0, 0, 0);
}

/**
 * Next Monday at 9:00 strictly after `after`.
 * On Sundays from 06:00 onward `tomorrow` already takes the upcoming Monday, so
 * `next_week` rolls forward to the following Monday; before 06:00 `today` takes
 * Sunday 9:00 and `next_week` still lands on the upcoming Monday.
 */
function nextMondayMorning(now: Date, after: Date): Date {
  const daysToMonday = (1 - now.getDay() + 7) % 7 || 7;
  const candidate = atMorning(now, daysToMonday);
  return candidate.getTime() <= after.getTime() ? atMorning(now, daysToMonday + 7) : candidate;
}

/**
 * Snooze choices for `now`, in the viewer's own time zone, soonest first.
 *
 * Two groups:
 * - `relative`: +1h and +3h from `now` for intraday follow-ups.
 * - `calendar`: anchored to 9:00 local time — `tomorrow` (or `today` between
 *   00:00 and 05:59) and `next_week` (next Monday 9:00, shifted a week ahead
 *   when tomorrow is already Monday).
 */
export function inboxSnoozeOptions(now: Date): InboxSnoozeOption[] {
  const lateNight = now.getHours() < LATE_NIGHT_END_HOUR;
  const firstCalendar: InboxSnoozeOption = lateNight
    ? { preset: "today", group: "calendar", until: atMorning(now, 0) }
    : { preset: "tomorrow", group: "calendar", until: atMorning(now, 1) };
  return [
    { preset: "hours_1", group: "relative", until: new Date(now.getTime() + HOUR_MS) },
    { preset: "hours_3", group: "relative", until: new Date(now.getTime() + 3 * HOUR_MS) },
    firstCalendar,
    { preset: "next_week", group: "calendar", until: nextMondayMorning(now, firstCalendar.until) },
  ];
}

/**
 * The time a day picked on the calendar and an "HH:MM" make, or null when it
 * cannot be snoozed until: not in the future, or past the server's limit.
 */
export function inboxSnoozePickedTime(day: Date, time: string, now: Date): Date | null {
  const [hours, minutes] = time.split(":").map(Number);
  if (!Number.isInteger(hours) || !Number.isInteger(minutes)) return null;
  const until = new Date(day.getFullYear(), day.getMonth(), day.getDate(), hours, minutes);
  const at = until.getTime();
  if (at <= now.getTime()) return null;
  if (at > now.getTime() + INBOX_SNOOZE_MAX_DAYS * 24 * HOUR_MS) return null;
  return until;
}

function snoozeTime(item: Pick<InboxItem, "snoozed_until">): number | null {
  if (!item.snoozed_until) return null;
  const at = new Date(item.snoozed_until).getTime();
  return Number.isNaN(at) ? null : at;
}

/** Whether the row is out of the inbox at `now`: snoozed until later. */
export function isInboxItemSnoozed(item: Pick<InboxItem, "snoozed_until">, now = Date.now()): boolean {
  const at = snoozeTime(item);
  return at !== null && at > now;
}

/**
 * When the row came back from a snooze on its own, or null. A row written
 * after the snooze ran out is newer than that and reads as itself.
 */
export function inboxSnoozeReturnedAt(
  item: Pick<InboxItem, "snoozed_until" | "created_at">,
  now = Date.now(),
): number | null {
  const at = snoozeTime(item);
  if (at === null || at > now) return null;
  return at > new Date(item.created_at).getTime() ? at : null;
}

/**
 * Where a row sorts in the inbox: when it arrived, or when it came back from a
 * snooze, whichever is later. An issue back from a snooze is on top.
 */
export function inboxRowTime(item: Pick<InboxItem, "snoozed_until" | "created_at">, now = Date.now()): number {
  return inboxSnoozeReturnedAt(item, now) ?? new Date(item.created_at).getTime();
}
