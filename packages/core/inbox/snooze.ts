import type { InboxItem } from "../types";

export type InboxSnoozePreset =
  | "hours_1"
  | "hours_3"
  | "today"
  | "evening"
  | "tomorrow"
  | "next_week"
  | "next_month";

export interface InboxSnoozeOption {
  preset: InboxSnoozePreset;
  until: Date;
}

export const INBOX_SNOOZE_MAX_DAYS = 366;
const MORNING_HOUR = 9;
export const INBOX_SNOOZE_MORNING = `${String(MORNING_HOUR).padStart(2, "0")}:00`;
const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;

/** The server enforces an elapsed-time limit, even across DST changes. */
export function inboxSnoozeLimit(now: Date): Date {
  return new Date(now.getTime() + INBOX_SNOOZE_MAX_DAYS * 24 * HOUR_MS);
}

function validTime(until: Date, now: Date): Date | null {
  return until > now && until <= inboxSnoozeLimit(now) ? until : null;
}

/** Local calendar anchors and elapsed hours, in order of return. */
export function inboxSnoozeOptions(now: Date): InboxSnoozeOption[] {
  const year = now.getFullYear();
  const month = now.getMonth();
  const day = now.getDate();
  const morning = (offset: number) => new Date(year, month, day + offset, MORNING_HOUR);
  // Tomorrow always has its own row, so on Sunday skip the first Monday.
  const monday = (1 - now.getDay() + 7) % 7;
  const lastDayNextMonth = new Date(year, month + 2, 0).getDate();
  const options: InboxSnoozeOption[] = [
    { preset: "hours_1", until: new Date(now.getTime() + HOUR_MS) },
    { preset: "hours_3", until: new Date(now.getTime() + 3 * HOUR_MS) },
    { preset: "today", until: morning(0) },
    { preset: "evening", until: new Date(year, month, day, 18) },
    { preset: "tomorrow", until: morning(1) },
    { preset: "next_week", until: morning(monday < 2 ? monday + 7 : monday) },
    { preset: "next_month", until: new Date(year, month + 1, Math.min(day, lastDayNextMonth), MORNING_HOUR) },
  ];

  // Don't list the same displayed minute twice, e.g. 3 hours and this evening at 15:00.
  const seen = new Set<number>();
  return options
    .filter(({ until }) => {
      const minute = Math.floor(until.getTime() / MINUTE_MS);
      if (until <= now || seen.has(minute)) return false;
      seen.add(minute);
      return true;
    })
    .sort((a, b) => a.until.getTime() - b.until.getTime());
}

/** Reject invalid wall times, including a skipped hour on the spring DST transition. */
export function inboxSnoozePickedTime(day: Date, time: string, now: Date): Date | null {
  if (!/^\d{2}:\d{2}$/.test(time)) return null;
  const [hours, minutes] = time.split(":").map(Number);
  const until = new Date(day.getFullYear(), day.getMonth(), day.getDate(), hours, minutes);
  if (until.getHours() !== hours || until.getMinutes() !== minutes) return null;
  return validTime(until, now);
}

/** Accept whole durations or a local clock time. Never guess from a partial match. */
export function parseInboxSnoozeTime(input: string, now: Date): Date | null {
  const text = input.trim().toLowerCase().normalize("NFKC");
  const duration =
    /^(?:in\s+)?(\d+)\s*(m|min(?:ute)?s?|h|hrs?|hours?|d|days?|w|weeks?|分钟|分鐘|小时|小時|天|周|週)(?:后|後)?$/.exec(text);
  if (duration) {
    const amount = Number(duration[1]);
    const unit = duration[2]!;
    if (/^(m|分)/.test(unit)) return validTime(new Date(now.getTime() + amount * MINUTE_MS), now);
    if (/^(h|小)/.test(unit)) return validTime(new Date(now.getTime() + amount * HOUR_MS), now);
    // Days and weeks keep the local clock time across daylight saving.
    const until = new Date(now);
    until.setDate(now.getDate() + amount * (/^(w|周|週)/.test(unit) ? 7 : 1));
    return validTime(until, now);
  }

  const clock = /^(\d{1,2})(?::(\d{2}))?\s*(am|pm)?$/.exec(text);
  if (!clock || (!clock[2] && !clock[3])) return null;
  let hour = Number(clock[1]);
  const minute = clock[2] ?? "00";
  if (clock[3]) {
    if (hour < 1 || hour > 12) return null;
    hour = (hour % 12) + (clock[3] === "pm" ? 12 : 0);
  }
  // A bare clock time means its next occurrence, today or tomorrow.
  const day = new Date(now);
  if (hour * 60 + Number(minute) <= now.getHours() * 60 + now.getMinutes()) {
    day.setDate(day.getDate() + 1);
  }
  return inboxSnoozePickedTime(day, `${String(hour).padStart(2, "0")}:${minute}`, now);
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
