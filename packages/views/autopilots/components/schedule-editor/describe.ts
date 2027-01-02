import { useCallback } from "react";
import { useT } from "../../../i18n";
import type { ScheduleConfig } from "./model";
import { consecutiveRuns, DAY_KEYS, pad2 } from "./model";

type AutopilotsT = ReturnType<typeof useT<"autopilots">>["t"];

/** Collapse runs of 3+ consecutive days into a range ("Mon–Fri"), list the rest.
 *  A run of two stays a list: "Mon–Tue" is no shorter to read than "Mon, Tue". */
function formatDayList(t: AutopilotsT, days: number[]): string {
  const name = (d: number) => t(($) => $.schedule_editor.describe.days_long[DAY_KEYS[d]!]);
  const parts: string[] = [];
  for (const [lo, hi] of consecutiveRuns(days)) {
    if (hi - lo >= 2) {
      parts.push(
        t(($) => $.schedule_editor.describe.days_range, { from: name(lo), to: name(hi) }),
      );
    } else {
      for (let d = lo; d <= hi; d++) parts.push(name(d));
    }
  }
  return parts.join(t(($) => $.schedule_editor.describe.days_join));
}

/** Plain-language readback of a structured schedule. Returns null in
 *  advanced-only mode, where there is no structured model to describe. */
export function describeSchedule(t: AutopilotsT, config: ScheduleConfig): string | null {
  if (config.raw !== null) return null;

  // Clause order follows the editor's own fields, top to bottom: time (step and
  // its window are one dimension, so they stay adjacent), then days.
  const clauses: string[] = [];
  const { time } = config;
  if (time.kind === "at") {
    clauses.push(t(($) => $.schedule_editor.describe.time_at, { time: time.time }));
  } else if (time.unit === "hours") {
    if (time.window === null) {
      const minute = pad2(time.minute);
      clauses.push(
        time.interval === 1
          ? t(($) => $.schedule_editor.describe.time_every_hour, { minute })
          : t(($) => $.schedule_editor.describe.time_every_hours, {
              interval: time.interval,
              minute,
            }),
      );
    } else {
      clauses.push(
        time.interval === 1
          ? t(($) => $.schedule_editor.describe.time_every_hour_window)
          : t(($) => $.schedule_editor.describe.time_every_hours_window, {
              interval: time.interval,
            }),
      );
      clauses.push(
        t(($) => $.schedule_editor.describe.window, {
          from: time.window.from,
          to: time.window.to,
        }),
      );
    }
  } else {
    clauses.push(
      time.interval === 1
        ? t(($) => $.schedule_editor.describe.time_every_minute)
        : t(($) => $.schedule_editor.describe.time_every_minutes, { interval: time.interval }),
    );
    if (time.window !== null) {
      clauses.push(
        t(($) => $.schedule_editor.describe.window, {
          from: time.window.from,
          to: time.window.to,
        }),
      );
    }
  }

  clauses.push(describeDays(t, config.days));

  if (config.exclude_holidays) clauses.push(t(($) => $.schedule_editor.exclusions.holidays));
  if (config.exclude_swap_workdays) clauses.push(t(($) => $.schedule_editor.exclusions.swaps));
  return clauses.join(" · ");
}

function describeDays(t: AutopilotsT, days: ScheduleConfig["days"]): string {
  switch (days.kind) {
    case "every":
      return t(($) => $.schedule_editor.describe.days_every);
    case "weekly":
      return formatDayList(t, days.daysOfWeek);
    case "monthly":
      return t(($) => $.schedule_editor.describe.days_monthly, { day: days.dayOfMonth });
    case "workday":
      return t(($) => $.schedule_editor.describe.days_workday);
    case "holiday":
      return t(($) => $.schedule_editor.describe.days_holiday);
  }
}

/** The readback a list row has room for: "Every day at 02:00", "Every 4 hours".
 *  The row shows the next run beside it, so an interval's firing minute and
 *  "every day" go without saying. Null in advanced-only mode. */
export function describeScheduleCompact(t: AutopilotsT, config: ScheduleConfig): string | null {
  if (config.raw !== null) return null;
  const { time, days } = config;
  if (time.kind === "at") {
    return t(($) => $.schedule_editor.describe.days_at, { days: describeDays(t, days), time: time.time });
  }
  const { interval } = time;
  const clauses = [
    time.unit === "hours"
      ? interval === 1
        ? t(($) => $.schedule_editor.describe.time_every_hour_window)
        : t(($) => $.schedule_editor.describe.time_every_hours_window, { interval })
      : interval === 1
        ? t(($) => $.schedule_editor.describe.time_every_minute)
        : t(($) => $.schedule_editor.describe.time_every_minutes, { interval }),
  ];
  if (time.window !== null) {
    clauses.push(t(($) => $.schedule_editor.describe.window, { from: time.window.from, to: time.window.to }));
  }
  if (days.kind !== "every") clauses.push(describeDays(t, days));
  return clauses.join(" · ");
}

export function useDescribeSchedule(): (config: ScheduleConfig) => string | null {
  const { t } = useT("autopilots");
  return useCallback((config: ScheduleConfig) => describeSchedule(t, config), [t]);
}
