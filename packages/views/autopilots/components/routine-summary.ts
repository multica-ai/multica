import { resolveEffectiveQuietHours } from "@multica/core/autopilots";
import type { Autopilot, CheckinQuietHours } from "@multica/core/types";
import { useViewingTimezone } from "../../common/use-viewing-timezone";
import { useT } from "../../i18n";
import { clockInTimeZone } from "./automation-time";
import { cronFields, parseCron } from "./schedule-editor/cron-mapping";
import { describeScheduleCompact } from "./schedule-editor/describe";
import type { ScheduleConfig } from "./schedule-editor/model";

/**
 * The quiet hours a routine set for itself, when they change anything: null
 * for one that inherits the workspace default or merely repeats it.
 */
export function quietHoursException(
  override: CheckinQuietHours | null | undefined,
  workspaceDefault: CheckinQuietHours | null,
): CheckinQuietHours | null {
  if (!override) return null;
  const fallback = workspaceDefault?.enabled ? workspaceDefault : null;
  if (!override.enabled) return fallback ? override : null;
  const repeats =
    fallback?.start === override.start && fallback.end === override.end && fallback.timezone === override.timezone;
  return repeats ? null : override;
}

/** A schedule in words, naming its timezone only when the viewer uses another. */
export function useScheduleReadback() {
  const { t } = useT("autopilots");
  const viewerTimezone = useViewingTimezone();
  return (config: ScheduleConfig, more = 0) => {
    const readback = describeScheduleCompact(t, config) ?? cronFields(config);
    return [more ? `${readback} +${more}` : readback, config.timezone !== viewerTimezone && config.timezone]
      .filter(Boolean)
      .join(" · ");
  };
}

/** When a routine runs, and whether quiet hours moved its next run. */
export function useScheduleSummary() {
  const { t } = useT("autopilots");
  const viewerTimezone = useViewingTimezone();
  const readback = useScheduleReadback();
  return (autopilot: Autopilot, workspaceDefault: CheckinQuietHours | null) => {
    const schedules = autopilot.schedules ?? [];
    const first = schedules[0];
    if (!first) {
      // An older server lists the trigger's kind without its schedule.
      const known = (autopilot.trigger_kinds ?? []).includes("schedule");
      return { schedule: known ? t(($) => $.trigger_kind.schedule) : null, deferral: null };
    }
    const config = parseCron(first.cron_expression, first.timezone);
    const schedule = readback(config, schedules.length - 1);

    // The server already moved the run; it did so when the run now starts as
    // the window ends rather than at the time the schedule names.
    const { hours, inherited } = resolveEffectiveQuietHours(autopilot.quiet_hours, workspaceDefault);
    const next = autopilot.next_run_at;
    const deferred =
      autopilot.status === "active" &&
      !!next &&
      !!hours?.enabled &&
      config.raw === null &&
      config.time.kind === "at" &&
      clockInTimeZone(next, hours.timezone) === hours.end &&
      clockInTimeZone(next, config.timezone) !== config.time.time;
    if (!deferred) return { schedule, deferral: null };
    const time = clockInTimeZone(next, viewerTimezone);
    return {
      schedule,
      deferral: inherited
        ? t(($) => $.automation.routines.deferred, { time })
        : t(($) => $.automation.routines.deferred_override, { time }),
    };
  };
}
