package service

import (
	"reflect"
	"testing"
	"time"
)

func TestWeeklyExclusionsOccurrences(t *testing.T) {
	for _, tc := range []struct {
		name, expr string
		f          WeeklyExclusions
		want       []string
	}{
		{"mon fri holidays", "0 9 * * 1,5", WeeklyExclusions{ExcludeHolidays: true}, []string{"2026-09-18", "2026-09-21", "2026-09-28", "2026-10-09", "2026-10-12"}},
		{"sunday swaps", "0 9 * * 0", WeeklyExclusions{ExcludeSwapWorkdays: true}, []string{"2026-09-27", "2026-10-04", "2026-10-11"}},
		{"sunday holidays", "0 9 * * 0", WeeklyExclusions{ExcludeHolidays: true}, []string{"2026-09-20", "2026-10-11"}},
		{"both", "0 9 * * 0", WeeklyExclusions{true, true}, []string{"2026-10-11"}},
		{"neither", "0 9 * * 0", WeeklyExclusions{}, []string{"2026-09-20", "2026-09-27", "2026-10-04", "2026-10-11"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := atShanghai("2026-09-18", 0, 0)
			until := atShanghai("2026-10-12", 23, 0)
			runs, err := CalendarOccurrencesUntil(tc.expr, "Asia/Shanghai", CalendarNone, after, until, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, run := range runs {
				got = append(got, run.At.In(calendarZone()).Format("2006-01-02"))
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			preview, _, err := NextCalendarOccurrencesAfter(tc.expr, "Asia/Shanghai", CalendarNone, after, len(runs), tc.f)
			if err != nil || !reflect.DeepEqual(preview, runs) {
				t.Fatalf("preview differs: %v %v", preview, err)
			}
			next, err := NextOccurrenceWithCalendar(tc.expr, "Asia/Shanghai", CalendarNone, after, tc.f)
			if err != nil || !next.Equal(runs[0].At) {
				t.Fatalf("next differs: %v %v", next, err)
			}
		})
	}
}

func TestWeeklyExclusionsCoverageAndSlots(t *testing.T) {
	f := WeeklyExclusions{true, true}
	runs, skips, err := NextCalendarOccurrencesAfter("0,30 9 * * 0", "Asia/Shanghai", CalendarNone, atShanghai("2026-09-18", 0, 0), 2, f)
	if err != nil || len(runs) != 2 || skips.Count(CalendarSkipOffday) != 2 || skips.Count(CalendarSkipSwapWorkday) != 1 {
		t.Fatalf("%v %v %v", runs, skips, err)
	}
	for _, zone := range []string{"Asia/Shanghai", "America/New_York"} {
		after := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
		runs, _, err := NextCalendarOccurrencesAfter("0 9 * * 0", zone, CalendarNone, after, 3, f)
		if err != nil || len(runs) != 0 {
			t.Fatalf("unknown dates ran: %v %v", runs, err)
		}
	}
	if f.Decide(CalendarDayClassification{}).Run {
		t.Fatal("unavailable calendar must not run")
	}
	// A rejected DST-transition Sunday must not shift subsequent local slots.
	runs, _, err = NextCalendarOccurrencesAfter("0 9 * * 0", "America/New_York", CalendarNone, time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC), 2, f)
	if err != nil || len(runs) != 2 || runs[0].At.Format(time.RFC3339) != "2026-03-08T13:00:00Z" {
		t.Fatalf("DST: %v %v", runs, err)
	}
}

func TestWeeklyExclusionsValidate(t *testing.T) {
	for _, expr := range []string{"0 9 * * *", "0 9 * * 1-7", "0 9 1 * 1", "0 9 * 2 1", "0 9 * * 7", "0 9 * * 1,1"} {
		if (WeeklyExclusions{true, false}).Validate(expr, CalendarNone) == nil {
			t.Fatal(expr)
		}
	}
	if (WeeklyExclusions{true, false}).Validate("0 9 * * 1,5", CalendarWorkday) == nil {
		t.Fatal("combined calendars accepted")
	}
}
