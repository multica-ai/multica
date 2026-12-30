/**
 * Month-grid helpers for the Android due-date sheet. iOS uses the native
 * inline UIDatePicker; Android's DateTimePicker only opens a dialog, so the
 * sheet draws this grid instead and styles it after the iOS inline calendar.
 */

export type CalendarCell = {
  date: Date;
  inMonth: boolean;
};

export function startOfLocalDay(value: Date): Date {
  return new Date(value.getFullYear(), value.getMonth(), value.getDate());
}

export function addMonths(value: Date, delta: number): Date {
  return new Date(value.getFullYear(), value.getMonth() + delta, 1);
}

export function isSameLocalDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

/** Sunday = 0 … Saturday = 6, matching Date#getDay and iOS zh-Hans calendars. */
export function weekdayLabels(locale: string): string[] {
  const formatter = new Intl.DateTimeFormat(locale, { weekday: "short" });
  // 2023-01-01 was a Sunday.
  return Array.from({ length: 7 }, (_, index) =>
    formatter.format(new Date(2023, 0, 1 + index)),
  );
}

export function monthTitle(value: Date, locale: string): string {
  return new Intl.DateTimeFormat(locale, {
    month: "long",
    year: "numeric",
  }).format(value);
}

/** Six Sunday-start weeks covering `month`, including leading/trailing days. */
export function monthGrid(month: Date): CalendarCell[] {
  const first = new Date(month.getFullYear(), month.getMonth(), 1);
  const startOffset = first.getDay();
  const gridStart = new Date(
    first.getFullYear(),
    first.getMonth(),
    1 - startOffset,
  );
  return Array.from({ length: 42 }, (_, index) => {
    const date = new Date(
      gridStart.getFullYear(),
      gridStart.getMonth(),
      gridStart.getDate() + index,
    );
    return {
      date,
      inMonth: date.getMonth() === month.getMonth(),
    };
  });
}
