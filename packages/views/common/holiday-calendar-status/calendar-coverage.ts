import type { HolidayCalendarStatus } from "@multica/core/types";

/** What the holiday calendar query lets a caller say. "loading" renders
 *  nothing (the row may be absent for a beat on first open — data, not
 *  skeleton); every failure shape — transport error, unreadable response, an
 *  unreadable boundary date on an otherwise healthy state — collapses to
 *  "unavailable", the state whose copy claims the least. Shared by the
 *  autopilot schedule editor and the issue wakeup create dialog: one
 *  derivation, so the two surfaces cannot drift apart. */
export type CalendarCoverage =
  | { state: "loading" }
  | { state: "unavailable" }
  | { state: "ok" | "expiring" | "stale"; coverageEnd: string };

/** The coverage state a holiday-calendar query result speaks as. A query that
 *  has not resolved yet is "loading"; one that failed says "unavailable". */
export function calendarCoverageFrom(query: {
  isSuccess: boolean;
  isError: boolean;
  data?: HolidayCalendarStatus | undefined;
}): CalendarCoverage {
  if (!query.isSuccess) {
    // Covers first load AND every failure shape: a transport error, a 404
    // from a server without the endpoint, an unreadable body (the schema
    // degrades those to `unavailable` data — handled below) all land here
    // only via isSuccess, so the failure path is explicit.
    return query.isError ? { state: "unavailable" } : { state: "loading" };
  }
  const data = query.data;
  if (!data) return { state: "unavailable" };
  const { status, coverage_end } = data;
  // Every state's copy names its boundary date, so a healthy status without
  // a readable one cannot be shown as healthy — it degrades to
  // "unavailable" rather than printing a template with a hole in it.
  if (
    status === "unavailable" ||
    coverage_end === null ||
    !/^\d{4}-\d{2}-\d{2}$/.test(coverage_end)
  ) {
    return { state: "unavailable" };
  }
  return { state: status, coverageEnd: coverage_end };
}

/** A coverage boundary ("YYYY-MM-DD") as the reader's locale writes it. Parsed
 *  as UTC midnight and formatted in UTC: the calendar date itself is the value,
 *  and a local-zone format would move it a day in negative offsets. */
export function formatCoverageDate(iso: string, locale: string, offsetDays = 0): string {
  const at = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(at.getTime())) return iso;
  at.setUTCDate(at.getUTCDate() + offsetDays);
  try {
    return new Intl.DateTimeFormat(locale, {
      year: "numeric",
      month: "long",
      day: "numeric",
      timeZone: "UTC",
    }).format(at);
  } catch {
    return iso;
  }
}
