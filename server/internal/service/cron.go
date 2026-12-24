package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// cronParser accepts standard 5-field cron expressions.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// NextOccurrenceAfterUTC parses cronExpr in the named IANA timezone and
// returns the next activation strictly after `after`. The result is always
// in UTC and represents the canonical fire time of the next occurrence.
//
// `after` is interpreted as an absolute instant; callers should pass DB
// time (e.g. `SELECT now()`) rather than `time.Now()` so that two
// app instances with skewed clocks still produce the same answer.
//
// This is the building block the new scheduler.AutopilotScheduleDispatchJob
// uses to compute plan_times; the handler / UI write paths use it via
// ComputeNextRunFromUTC to fill in the display-only
// autopilot_trigger.next_run_at column.
func NextOccurrenceAfterUTC(cronExpr, timezone string, after time.Time) (time.Time, error) {
	sched, loc, err := parseCronSchedule(cronExpr, timezone)
	if err != nil {
		return time.Time{}, err
	}
	return sched.Next(after.In(loc)).UTC(), nil
}

// NextOccurrencesAfterUTC parses cronExpr in `timezone` once and returns the
// next `count` activations strictly after `after`, ascending, in UTC. It stops
// early — returning a shorter slice — when the expression has no further
// occurrence within robfig's five-year search horizon (e.g. "0 0 30 2 *"), which
// robfig reports as the zero time.
//
// Unlike calling NextOccurrenceAfterUTC in a loop, the expression is parsed and
// the location loaded exactly once. The schedule editor's preview endpoint asks
// for this on every debounced keystroke, so the difference is not academic.
func NextOccurrencesAfterUTC(cronExpr, timezone string, after time.Time, count int) ([]time.Time, error) {
	sched, loc, err := parseCronSchedule(cronExpr, timezone)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, count)
	cursor := after.In(loc)
	for i := 0; i < count; i++ {
		next := sched.Next(cursor)
		if next.IsZero() {
			break
		}
		out = append(out, next.UTC())
		cursor = next
	}
	return out, nil
}

// NextOccurrencesUTC parses cronExpr in `timezone` and returns every
// activation in the half-open interval `(after, until]`, in canonical
// UTC order (ascending). Used by the Autopilot schedule dispatch job to
// enumerate every plan_time that became due between the last stored
// occurrence and DB now().
//
// The slice is capped at 1024 entries — a safety net against an
// accidental "every second" cron over a multi-day catch-up window.
// The scheduler manager additionally caps the returned slice at
// JobSpec.MaxPlansPerTick.
func NextOccurrencesUTC(cronExpr, timezone string, after, until time.Time) ([]time.Time, error) {
	sched, loc, err := parseCronSchedule(cronExpr, timezone)
	if err != nil {
		return nil, err
	}
	const hardCap = 1024
	out := make([]time.Time, 0, 8)
	cursor := after.In(loc)
	untilLocal := until.In(loc)
	for len(out) < hardCap {
		next := sched.Next(cursor)
		// robfig reports "no further occurrence" (e.g. "0 0 30 2 *") as the
		// zero time, which would otherwise pass the until check.
		if next.IsZero() || next.After(untilLocal) {
			break
		}
		out = append(out, next.UTC())
		cursor = next
	}
	return out, nil
}

// ComputeNextRun evaluates the cron at the app's local now() and backs
// the display-only autopilot_trigger.next_run_at column for the trigger
// create/update handlers and the failure monitor. Using the local clock
// for this display value is deliberate: app/DB clock skew under NTP is far
// below the column's minute-level granularity, so threading DB time
// through these UI write paths would buy no user-visible accuracy.
//
// The scheduler's post-dispatch advance keeps next_run_at on the same
// local clock but calls NextOccurrenceAfterUTC anchored at
// max(now, plan_time) rather than this helper, so a lagging app clock can
// never re-point the column at the slot that just fired (see
// scheduler.advancedNextRun / autopilotHandler, MUL-3749).
//
// Scheduling decisions are a separate concern and MUST go through
// NextOccurrencesUTC / NextOccurrenceAfterUTC against DB time instead:
// dispatch correctness across clock-skewed app instances depends on it.
func ComputeNextRun(cronExpr, timezone string) (time.Time, error) {
	return NextOccurrenceAfterUTC(cronExpr, timezone, time.Now())
}

// CronFiresOnHourOrHalfHour reports whether cronExpr's minute field includes
// minute 0 or 30, the minutes schedules are commonly written for (MUL-11402). An
// expression that does not parse reports false.
func CronFiresOnHourOrHalfHour(cronExpr string) bool {
	sched, _, err := parseCronSchedule(cronExpr, "UTC")
	if err != nil {
		return false
	}
	s, ok := sched.(wallClockSchedule)
	return ok && s.spec.Minute&(1<<0|1<<30) != 0
}

// CronMinMinuteGap returns the minimum spacing in minutes between consecutive
// matching minutes in cronExpr's minute field, including wrap-around across the
// hour boundary. Expressions with a single matching minute report 60. An
// expression that does not parse reports (0, false).
func CronMinMinuteGap(cronExpr string) (int, bool) {
	sched, _, err := parseCronSchedule(cronExpr, "UTC")
	if err != nil {
		return 0, false
	}
	s, ok := sched.(wallClockSchedule)
	if !ok {
		return 0, false
	}
	// Keep only minutes 0..59, stripping robfig/cron/v3's bit 63 starBit.
	mask := s.spec.Minute & ((uint64(1) << 60) - 1)
	if mask == 0 {
		return 0, false
	}
	first, prev := -1, -1
	minGap := 60
	for m := 0; m < 60; m++ {
		if mask&(uint64(1)<<m) == 0 {
			continue
		}
		if first == -1 {
			first = m
		} else if gap := m - prev; gap < minGap {
			minGap = gap
		}
		prev = m
	}
	if wrap := 60 - prev + first; wrap < minGap {
		minGap = wrap
	}
	return minGap, true
}

// ValidateTimezone returns an error if the timezone string is not recognized.
func ValidateTimezone(timezone string) error {
	_, err := time.LoadLocation(timezone)
	if err != nil {
		return fmt.Errorf("invalid timezone %q: %w", timezone, err)
	}
	return nil
}

func parseCronSchedule(cronExpr, timezone string) (cron.Schedule, *time.Location, error) {
	// robfig v3.0.1 reads an optional "TZ="/"CRON_TZ=" prefix up to the first
	// space and panics (parser.go:99, slice[:-1]) when that space is missing.
	// The preview endpoint feeds raw user text here, so reject the shape the
	// parser cannot survive instead of turning a typo into a 500.
	if (strings.HasPrefix(cronExpr, "TZ=") || strings.HasPrefix(cronExpr, "CRON_TZ=")) &&
		!strings.Contains(cronExpr, " ") {
		return nil, nil, fmt.Errorf("parse cron: missing schedule after timezone prefix %q", cronExpr)
	}
	sched, err := cronParser.Parse(cronExpr)
	if err != nil {
		return nil, nil, fmt.Errorf("parse cron: %w", err)
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid timezone %q: %w", timezone, err)
	}
	spec, ok := sched.(*cron.SpecSchedule)
	if !ok {
		return sched, loc, nil
	}
	if spec.Location != time.Local {
		// A TZ= prefix already overrides the timezone argument inside robfig.
		// Evaluate in that zone directly so the DST handling below sees the
		// zone the schedule actually runs in.
		loc, spec.Location = spec.Location, time.Local
	}
	return wallClockSchedule{spec: spec, fixedTime: hasFixedTime(cronExpr)}, loc, nil
}

// wallClockSchedule gives a parsed spec cron(8) behaviour across daylight
// saving changes. robfig steps through absolute time, so on its own a
// fixed-time entry such as "30 1 * * *" fires twice when clocks go back over
// 01:30 and not at all when they jump past 02:30. For entries whose minute
// and hour fields are both fixed, a repeated wall time fires once (the first
// time it occurs) and a skipped wall time fires at the moment clocks jump.
// Entries with "*" in the minute or hour field follow elapsed time, as in
// cron(8), so an hourly schedule still runs every real hour.
type wallClockSchedule struct {
	spec      *cron.SpecSchedule
	fixedTime bool
}

func (s wallClockSchedule) Next(t time.Time) time.Time {
	loc := t.Location()
	// robfig starts the five-year search at the first whole second after t.
	yearLimit := t.Truncate(time.Second).Add(time.Second).Year() + 5

	for start, after := t, t; start.Year() <= yearLimit; {
		end := spanEnd(start)
		_, seconds := start.Zone()
		offset := time.Duration(seconds) * time.Second
		if repeatEnd, ok := repeatedSpanEnd(start); s.fixedTime && ok {
			// Fixed schedules fire only once. Wildcards match both occurrences.
			if beforeFirst := repeatEnd.Add(-time.Second); beforeFirst.After(after) {
				after = beforeFirst
			}
		}

		// Within this span, wall time is absolute time plus a fixed offset.
		// Let robfig match those calendar fields in UTC so its hour and day
		// steps cannot skip a date when the real clock moves by part of an hour.
		wall := s.spec.Next(after.UTC().Add(offset))
		if wall.IsZero() {
			return time.Time{}
		}
		next := wall.Add(-offset).In(loc)
		if end.IsZero() || next.Before(end) {
			if next.Year() <= yearLimit {
				return next
			}
			break
		}
		if end.Year() > yearLimit {
			break
		}

		_, nextSeconds := end.Zone()
		jump := time.Duration(nextSeconds-seconds) * time.Second
		if s.fixedTime && jump > 0 && next.Before(end.Add(jump)) {
			// Only fixed schedules catch up. Fire at the first valid
			// instant, which also covers a real match at that instant.
			return end
		}
		// Start the following span inclusively. robfig advances to the
		// next whole second before looking for a match.
		start, after = end, end.Add(-time.Second)
	}
	return time.Time{}
}

// spanEnd returns the end of the zone offset span containing t, or zero when
// the offset never changes again. For years covered only by a zone's TZ rule
// string, Go's ZoneBounds ends a leap year's last span at December 31 00:00 UTC
// and keeps returning that instant for the rest of the day. Go starts the next
// span at January 1 00:00 UTC, so use that instead of an end that never moves
// past t.
func spanEnd(t time.Time) time.Time {
	_, end := t.ZoneBounds()
	if end.IsZero() || end.After(t) {
		return end
	}
	return time.Date(t.UTC().Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC).In(t.Location())
}

// repeatedSpanEnd reports whether t falls in the span clocks were set back
// over, so its wall time already happened under the previous offset, and
// returns the first instant after that span.
func repeatedSpanEnd(t time.Time) (time.Time, bool) {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return time.Time{}, false
	}
	_, before := start.Add(-time.Nanosecond).Zone()
	_, after := start.Zone()
	end := start.Add(time.Duration(before-after) * time.Second)
	return end, t.Before(end)
}

// hasFixedTime reports whether neither the minute nor the hour field starts
// with "*", the test cron(8) uses to tell fixed-time jobs from ones that
// follow elapsed time.
func hasFixedTime(cronExpr string) bool {
	fields := strings.Fields(cronExpr)
	if len(fields) > 0 && (strings.HasPrefix(fields[0], "TZ=") || strings.HasPrefix(fields[0], "CRON_TZ=")) {
		fields = fields[1:]
	}
	return len(fields) >= 2 && !strings.HasPrefix(fields[0], "*") && !strings.HasPrefix(fields[1], "*")
}
