"use client";

import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { formatCoverageDate, type CalendarCoverage } from "./calendar-coverage";

export { calendarCoverageFrom, formatCoverageDate, type CalendarCoverage } from "./calendar-coverage";

// 6px status dot leading the data row, hung on the first text line like the
// monthly hint's own indent — multi-line copy wraps under itself.
const CALENDAR_DOT = "mt-[7px] size-1.5 shrink-0 rounded-full";

/** The holiday calendar's coverage line, shown under a rule's calendar hint
 *  whenever a calendar day form is selected (reused by both the autopilot
 *  schedule editor and the issue wakeup dialog). Non-interactive text that never enters
 *  the tab order, and a `role="status"` region — a degraded calendar is
 *  information the user should know, not an error that may interrupt (that
 *  ranking is the cron rejection's `role="alert"`). Workday, holiday and the
 *  weekly-exclusion flavor share this one row and its copy keys, so the two
 *  consuming surfaces cannot drift apart. */
export function HolidayDataStatusRow({
  coverage,
  kind,
  locale,
}: {
  coverage: CalendarCoverage;
  kind: "workday" | "holiday" | "weekly";
  locale: string;
}) {
  const { t } = useT("autopilots");
  if (kind === "weekly" && (coverage.state === "loading" || coverage.state === "unavailable" || coverage.state === "stale")) {
    return <p role="status" className="text-caption text-muted-foreground">
      {coverage.state === "loading" ? t(($) => $.schedule_editor.exclusions.loading) : t(($) => $.schedule_editor.exclusions.unavailable)}
    </p>;
  }
  if (coverage.state === "loading") return null;
  const statusLabel = t(($) => $.schedule_editor.a11y.holiday_data_status);
  if (coverage.state === "unavailable") {
    return (
      <p role="status" aria-label={statusLabel} className="flex items-start gap-1.5 text-caption text-muted-foreground">
        <span aria-hidden className={cn(CALENDAR_DOT, "bg-muted-foreground/60")} />
        <span className="min-w-0">
          {kind === "workday"
            ? t(($) => $.schedule_editor.holiday_data_unavailable_workday)
            : t(($) => $.schedule_editor.holiday_data_unavailable_holiday)}
        </span>
      </p>
    );
  }
  const { state, coverageEnd } = coverage;
  // The stale state speaks about the arrangement the data does NOT have: the
  // year after the boundary is the one still unpublished, and the follow-up
  // clause names the fallback rule — the two patterns' rules are opposites
  // (keep Mon–Fri / pause), so the key swaps with the selection (#7).
  if (state === "stale") {
    const year = parseInt(coverageEnd.slice(0, 4), 10) + 1;
    return (
      <div role="status" aria-label={statusLabel} className="flex items-start gap-1.5 text-caption">
        <span aria-hidden className={cn(CALENDAR_DOT, "mt-[5px] bg-warning")} />
        <span className="min-w-0 space-y-0.5">
          <span className="block text-warning">
            {t(($) => $.schedule_editor.holiday_data_stale_title, { year })}
          </span>
          <span className="block text-muted-foreground">
            {kind === "workday"
              ? t(($) => $.schedule_editor.holiday_data_stale_detail_workday, {
                  date: formatCoverageDate(coverageEnd, locale, 1),
                })
              : t(($) => $.schedule_editor.holiday_data_stale_detail_holiday, {
                  date: formatCoverageDate(coverageEnd, locale, 1),
                })}
          </span>
        </span>
      </div>
    );
  }
  return (
    <p role="status" aria-label={statusLabel} className="flex items-start gap-1.5 text-caption text-muted-foreground">
      <span
        aria-hidden
        className={cn(CALENDAR_DOT, state === "ok" ? "bg-success" : "bg-warning")}
      />
      <span className="min-w-0">
        {state === "ok"
          ? t(($) => $.schedule_editor.holiday_data_ok, {
              date: formatCoverageDate(coverageEnd, locale),
            })
          : t(($) => $.schedule_editor.holiday_data_expiring, {
              date: formatCoverageDate(coverageEnd, locale),
            })}
      </span>
    </p>
  );
}
