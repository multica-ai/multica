package service

import (
	"time"
)

// CalendarSkips reports arrangement-driven skips over a scanned window, by
// CalendarSkip* reason. Ordinary weekend skips are the expected default in
// both views and are never counted — the preview footnote only annotates
// skips the arrangement caused (a statutory holiday the workday view skipped, or an
// adjusted working weekend the holiday view skipped).
type CalendarSkips map[string]int

// CalendarSkipCount returns the count recorded for reason, zero if absent.
func (s CalendarSkips) Count(reason string) int { return s[reason] }

// NextCalendarOccurrencesAfter returns the next `count` calendar-filtered
// occurrences strictly after `after`, ascending, in UTC, plus the skip counts
// frozen at the last returned run (zero counts when nothing runs). With
// calendar == CalendarNone it degrades to the unfiltered enumeration with
// empty badges.
//
// Workday runs beyond coverage carry the tentative badge — the arrangement
// for those dates is not published yet and the run rules degrade to Mon–Fri.
// Holiday runs beyond coverage do not exist: that kind degrades to not
// running, so the result just ends at the coverage boundary.
func NextCalendarOccurrencesAfter(
	cronExpr, timezone, calendar string,
	after time.Time,
	count int,
	exclusions ...WeeklyExclusions,
) ([]CalendarOccurrence, CalendarSkips, error) {
	if count <= 0 {
		return nil, CalendarSkips{}, nil
	}
	var out []CalendarOccurrence
	scanned := CalendarSkips{}
	var frozen CalendarSkips
	err := enumerateCalendarOccurrences(cronExpr, timezone, calendar, after, time.Time{}, scanned,
		func(occ CalendarOccurrence) bool {
			out = append(out, occ)
			snap := make(CalendarSkips, len(scanned))
			for k, v := range scanned {
				snap[k] = v
			}
			frozen = snap
			return len(out) < count
		}, exclusions...)
	if err != nil {
		return nil, nil, err
	}
	if frozen == nil {
		frozen = CalendarSkips{}
	}
	return out, frozen, nil
}

// CalendarOccurrencesUntil returns every calendar-filtered occurrence in the
// half-open interval (after, until], ascending, in UTC — the scheduler-side
// counterpart of NextOccurrencesUTC. Capped at 1024 entries like the plain
// helper; the manager's MaxPlansPerTick caps the slice again.
func CalendarOccurrencesUntil(
	cronExpr, timezone, calendar string,
	after, until time.Time,
	exclusions ...WeeklyExclusions,
) ([]CalendarOccurrence, error) {
	const hardCap = 1024
	var out []CalendarOccurrence
	err := enumerateCalendarOccurrences(cronExpr, timezone, calendar, after, until, CalendarSkips{},
		func(occ CalendarOccurrence) bool {
			if occ.At.After(until) {
				return false
			}
			out = append(out, occ)
			return len(out) < hardCap
		}, exclusions...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// NextOccurrenceWithCalendar returns the next calendar-filtered activation
// strictly after `after`, in UTC. This is the calendar-aware counterpart of
// NextOccurrenceAfterUTC and feeds the display-only next_run_at column for
// triggers whose calendar is not none.
func NextOccurrenceWithCalendar(cronExpr, timezone, calendar string, after time.Time, exclusions ...WeeklyExclusions) (time.Time, error) {
	occs, _, err := NextCalendarOccurrencesAfter(cronExpr, timezone, calendar, after, 1, exclusions...)
	if err != nil {
		return time.Time{}, err
	}
	if len(occs) == 0 {
		return time.Time{}, nil
	}
	return occs[0].At, nil
}

// advanceCronNext computes an issue wakeup cron rule's next fire after now
// for wakeup rules. Calendar-filtered rules route through the holiday enumeration;
// `stalled` marks the holiday rule whose coverage ended with no next
// occurrence — a park, not an error and not a disable (D1).
func advanceCronNext(cronExpr, timezone, calendar string, now time.Time) (next time.Time, stalled bool, err error) {
	if NormalizeCalendarKind(calendar) != CalendarNone {
		next, err = NextOccurrenceWithCalendar(cronExpr, timezone, calendar, now)
		return next, err == nil && next.IsZero(), err
	}
	next, err = NextOccurrenceAfterUTC(cronExpr, timezone, now)
	return next, false, err
}
