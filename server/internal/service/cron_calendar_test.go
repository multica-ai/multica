package service

import (
	"testing"
	"time"
)

// Fixture dates come from the vendored 2026 arrangement: 春节 swaps in
// Saturday 2026-02-14 and rests 2026-02-15..23; 中秋节 rests 2026-09-25..27;
// 国庆节 swaps in Sunday 2026-09-20 and rests 2026-10-01..07.
var shanghai = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return loc
}()

// atShanghai builds the UTC instant for a wall-clock time in the trigger
// timezone the tests use.
func atShanghai(date string, hour, minute int) time.Time {
	day, err := time.ParseInLocation("2006-01-02", date, shanghai)
	if err != nil {
		panic(err)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, shanghai).UTC()
}

type wantOcc struct {
	date  string // YYYY-MM-DD in Asia/Shanghai
	badge string
}

func checkOccurrences(t *testing.T, got []CalendarOccurrence, want []wantOcc) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d occurrences (%v), want %d", len(got), formatOccurrences(got), len(want))
	}
	for i, w := range want {
		if got[i].At != atShanghai(w.date, 9, 0) {
			t.Fatalf("occurrences[%d] = %s, want %s 09:00 +08", i, got[i].At, w.date)
		}
		if got[i].Badge != w.badge {
			t.Fatalf("occurrences[%d] (%s) badge = %q, want %q", i, w.date, got[i].Badge, w.badge)
		}
	}
}

func formatOccurrences(occs []CalendarOccurrence) string {
	out := ""
	for i, occ := range occs {
		if i > 0 {
			out += ", "
		}
		out += occ.At.In(shanghai).Format("2006-01-02T15:04") + "/" + occ.Badge
	}
	return out
}

// The workday kind must both skip statutory-holiday weekdays AND fire on an adjusted
// working Saturday — the second half is why candidate enumeration rewrites the dow
// field instead of trusting the stored `1-5`.
func TestNextCalendarOccurrencesWorkdayAroundSpringFestival(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * 1-5", "Asia/Shanghai", CalendarWorkday,
		time.Date(2026, 2, 13, 0, 0, 0, 0, time.UTC), 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checkOccurrences(t, occs, []wantOcc{
		{"2026-02-13", ""},
		{"2026-02-14", CalendarBadgeSwap},
		{"2026-02-24", ""},
		{"2026-02-25", ""},
		{"2026-02-26", ""},
	})
	if got := skips.Count(CalendarSkipOffday); got != 9 {
		t.Fatalf("offday skips = %d, want 9 (2026-02-15..23)", got)
	}
}

// The holiday kind fires only on designated rest days: a swapped-in working
// Sunday is skipped and footnoted, ordinary days are skipped silently.
func TestNextCalendarOccurrencesHolidayAroundMidAutumn(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
		time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC), 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checkOccurrences(t, occs, []wantOcc{
		{"2026-09-25", CalendarBadgeHoliday},
		{"2026-09-26", CalendarBadgeHoliday},
		{"2026-09-27", CalendarBadgeHoliday},
		{"2026-10-01", CalendarBadgeHoliday},
		{"2026-10-02", CalendarBadgeHoliday},
	})
	if got := skips.Count(CalendarSkipSwapWorkday); got != 1 {
		t.Fatalf("swap_workday skips = %d, want 1 (2026-09-20)", got)
	}
}

// Holiday enumeration crossing the year boundary uses BOTH vendored files:
// 2026-01-01..03 rest, 2026-01-04 (Sunday) is a swapped-in working day.
func TestNextCalendarOccurrencesHolidayAcrossNewYear(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
		time.Date(2025, 12, 25, 0, 0, 0, 0, time.UTC), 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checkOccurrences(t, occs, []wantOcc{
		{"2026-01-01", CalendarBadgeHoliday},
		{"2026-01-02", CalendarBadgeHoliday},
		{"2026-01-03", CalendarBadgeHoliday},
		{"2026-02-15", CalendarBadgeHoliday},
		{"2026-02-16", CalendarBadgeHoliday},
	})
	if got := skips.Count(CalendarSkipSwapWorkday); got != 2 {
		t.Fatalf("swap_workday skips = %d, want 2 (2026-01-04, 2026-02-14)", got)
	}
}

// Beyond coverage the workday kind degrades to Mon–Fri and every such run is
// tentative — the editor renders them as 待定, not as confirmed slots.
// (All of 2027 is INSIDE coverage since the 2027 file landed: a published
// year covers its whole year, entry or not.)
func TestWorkdayBeyondCoverageIsTentative(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * 1-5", "Asia/Shanghai", CalendarWorkday,
		time.Date(2028, 1, 4, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checkOccurrences(t, occs, []wantOcc{
		{"2028-01-04", CalendarBadgeTentative},
		{"2028-01-05", CalendarBadgeTentative},
		{"2028-01-06", CalendarBadgeTentative},
	})
	if got := skips.Count(CalendarSkipOffday); got != 0 {
		t.Fatalf("offday skips = %d, want 0 outside coverage", got)
	}
}

// Beyond coverage the holiday kind degrades to NOT running — the preview
// simply ends, there is no tentative state to show.
func TestHolidayBeyondCoverageRunsNothing(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
		time.Date(2028, 1, 5, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(occs) != 0 {
		t.Fatalf("expected no runs beyond coverage, got %v", formatOccurrences(occs))
	}
	if len(skips) != 0 {
		t.Fatalf("expected zero skips, got %v", skips)
	}
}

// Fewer runs than asked for is a short slice, not an error: the last covered
// days hold no rest day, so the holiday preview ends at the boundary.
func TestHolidayShortResultNearCoverageEnd(t *testing.T) {
	occs, _, err := NextCalendarOccurrencesAfter(
		"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
		time.Date(2027, 12, 1, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(occs) != 0 {
		t.Fatalf("expected no rest days in Dec 2027, got %v", formatOccurrences(occs))
	}
}

// Multiple firing slots per day keep their own badges; the skip freeze
// reflects the window through the last returned run.
func TestWorkdayMultipleSlotsPerDay(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"*/30 9 * * 1-5", "Asia/Shanghai", CalendarWorkday,
		time.Date(2026, 2, 14, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(occs) != 3 {
		t.Fatalf("got %d occurrences (%v), want 3", len(occs), formatOccurrences(occs))
	}
	wantTimes := []time.Time{
		atShanghai("2026-02-14", 9, 0),
		atShanghai("2026-02-14", 9, 30),
		atShanghai("2026-02-24", 9, 0),
	}
	wantBadges := []string{CalendarBadgeSwap, CalendarBadgeSwap, ""}
	for i := range wantTimes {
		if !occs[i].At.Equal(wantTimes[i]) {
			t.Fatalf("occurrences[%d] = %s, want %s", i, occs[i].At, wantTimes[i])
		}
		if occs[i].Badge != wantBadges[i] {
			t.Fatalf("occurrences[%d] badge = %q, want %q", i, occs[i].Badge, wantBadges[i])
		}
	}
	if got := skips.Count(CalendarSkipOffday); got != 9 {
		t.Fatalf("offday skips = %d, want 9", got)
	}
}

// CalendarNone must equal the plain cron enumeration: no filtering, no
// badges, and NO swapped-in Saturday (that day is a calendar concept).
func TestCalendarNoneDegeneratesToPlainCron(t *testing.T) {
	occs, skips, err := NextCalendarOccurrencesAfter(
		"0 9 * * 1-5", "Asia/Shanghai", CalendarNone,
		time.Date(2026, 2, 11, 0, 1, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checkOccurrences(t, occs, []wantOcc{
		{"2026-02-11", ""},
		{"2026-02-12", ""},
		{"2026-02-13", ""},
	})
	if len(skips) != 0 {
		t.Fatalf("none must not report skips, got %v", skips)
	}
}

// A pinned day-of-month or month means the day decision cannot belong to the
// calendar; refuse rather than silently mis-filter.
func TestCalendarEnumerationRejectsIncompatibleCron(t *testing.T) {
	cases := []struct {
		name     string
		expr     string
		calendar string
	}{
		{"pinned dom", "0 9 1 * *", CalendarWorkday},
		{"pinned month", "0 9 * 2 *", CalendarHoliday},
		{"six fields", "0 9 * * 1-5 *", CalendarWorkday},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := NextCalendarOccurrencesAfter(tc.expr, "UTC", tc.calendar,
				time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), 3); err == nil {
				t.Fatal("expected an error for an expression incompatible with the calendar")
			}
		})
	}
}

func TestCalendarOccurrencesUntil(t *testing.T) {
	t.Run("workday window holds swapped saturday", func(t *testing.T) {
		occs, err := CalendarOccurrencesUntil(
			"0 9 * * 1-5", "Asia/Shanghai", CalendarWorkday,
			time.Date(2026, 2, 13, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		checkOccurrences(t, occs, []wantOcc{
			{"2026-02-13", ""},
			{"2026-02-14", CalendarBadgeSwap},
		})
	})
	t.Run("holiday window covers golden week", func(t *testing.T) {
		occs, err := CalendarOccurrencesUntil(
			"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
			time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(occs) != 7 {
			t.Fatalf("got %d occurrences (%v), want 7 (2026-10-01..07)",
				len(occs), formatOccurrences(occs))
		}
		for i, occ := range occs {
			if occ.Badge != CalendarBadgeHoliday {
				t.Fatalf("occurrences[%d] badge = %q, want holiday", i, occ.Badge)
			}
		}
	})
	t.Run("none counts plain weekdays only", func(t *testing.T) {
		occs, err := CalendarOccurrencesUntil(
			"0 9 * * 1-5", "Asia/Shanghai", CalendarNone,
			time.Date(2026, 2, 13, 0, 0, 0, 0, time.UTC),
			time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Feb 13 (Fri) + Feb 16–20 + Feb 23–27: eleven plain cron hits — the
		// swapped-in Saturday 02-14 is NOT among them without a calendar.
		if len(occs) != 11 {
			t.Fatalf("got %d occurrences, want 11", len(occs))
		}
	})
}

func TestNextOccurrenceWithCalendar(t *testing.T) {
	next, err := NextOccurrenceWithCalendar(
		"0 9 * * 1-5", "Asia/Shanghai", CalendarWorkday,
		time.Date(2026, 2, 12, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := atShanghai("2026-02-13", 9, 0); !next.Equal(want) {
		t.Fatalf("next = %s, want %s", next, want)
	}

	// Nothing ever runs again: the holiday kind past coverage returns the
	// zero time with a nil error, which callers treat as "no upcoming run".
	never, err := NextOccurrenceWithCalendar(
		"0 9 * * *", "Asia/Shanghai", CalendarHoliday,
		time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !never.IsZero() {
		t.Fatalf("expected zero time past coverage, got %s", never)
	}
}
