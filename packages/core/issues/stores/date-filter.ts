import { dateOnlyToLocalDate, dateOnlyToUTCDate } from "../date";

export type IssueDateField = "created_at" | "updated_at";

const ISSUE_DATE_FIELDS: readonly IssueDateField[] = ["created_at", "updated_at"];

/** Relative created/updated windows ending on the viewer's current day. A
 *  view stores the preset, never the dates, so "Today" keeps meaning today. */
export type IssueDatePreset = "today" | "last_3_days" | "last_7_days";

const ISSUE_DATE_PRESETS: readonly IssueDatePreset[] = [
  "today",
  "last_3_days",
  "last_7_days",
];

const PRESET_DAYS: Record<IssueDatePreset, number> = {
  today: 1,
  last_3_days: 3,
  last_7_days: 7,
};

/**
 * A created/updated date condition: a preset that follows the viewer's
 * calendar, or a fixed range of calendar days (inclusive, `from <= to`).
 * Days are the viewer's local calendar days.
 */
export type IssueDateFilter =
  | { field: IssueDateField; preset: IssueDatePreset }
  | { field: IssueDateField; from: string; to: string };

const STRICT_DATE_ONLY = /^\d{4}-\d{2}-\d{2}$/;

function isCalendarDay(value: unknown): value is string {
  if (typeof value !== "string" || !STRICT_DATE_ONLY.test(value)) return false;
  const date = dateOnlyToUTCDate(value);
  return !!date && date.toISOString().slice(0, 10) === value;
}

/** "YYYY-MM-DD" shifted by whole calendar days, independent of timezone. */
function shiftDateOnly(value: string, days: number): string {
  const date = dateOnlyToUTCDate(value)!;
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

/**
 * The condition a stored value can represent, or null. A saved view is a
 * server-owned blob and a persisted snapshot can be hand-edited, so an
 * unknown field or preset, or a malformed day, drops the condition.
 */
export function sanitizeIssueDateFilter(value: unknown): IssueDateFilter | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const raw = value as Record<string, unknown>;
  const field = raw.field;
  if (!(ISSUE_DATE_FIELDS as readonly unknown[]).includes(field)) return null;
  const dateField = field as IssueDateField;
  if ("preset" in raw) {
    return (ISSUE_DATE_PRESETS as readonly unknown[]).includes(raw.preset)
      ? { field: dateField, preset: raw.preset as IssueDatePreset }
      : null;
  }
  if (!isCalendarDay(raw.from) || !isCalendarDay(raw.to)) return null;
  return raw.from <= raw.to
    ? { field: dateField, from: raw.from, to: raw.to }
    : { field: dateField, from: raw.to, to: raw.from };
}

/** The calendar days a condition covers, with `today` the viewer's day. */
export function issueDateFilterDays(
  filter: IssueDateFilter,
  today: string,
): { from: string; to: string } {
  if ("preset" in filter) {
    return { from: shiftDateOnly(today, 1 - PRESET_DAYS[filter.preset]), to: today };
  }
  return { from: filter.from, to: filter.to };
}

/**
 * The condition as the half-open instant range the API filters on: local
 * midnight of the first day up to local midnight after the last.
 */
export function issueDateFilterRange(
  filter: IssueDateFilter,
  today: string,
): { field: IssueDateField; start: string; end: string } | null {
  const days = issueDateFilterDays(filter, today);
  const start = dateOnlyToLocalDate(days.from);
  const last = dateOnlyToLocalDate(days.to);
  if (!start || !last) return null;
  const end = new Date(last.getFullYear(), last.getMonth(), last.getDate() + 1);
  return { field: filter.field, start: start.toISOString(), end: end.toISOString() };
}

export function sameIssueDateFilter(
  a: IssueDateFilter | null,
  b: IssueDateFilter | null,
): boolean {
  if (!a || !b) return a === b;
  if (a.field !== b.field) return false;
  if ("preset" in a) return "preset" in b && a.preset === b.preset;
  return !("preset" in b) && a.from === b.from && a.to === b.to;
}
