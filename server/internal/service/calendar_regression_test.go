package service

import (
	"testing"
	"time"
)

func TestCalendarRegressionHighFrequency(t *testing.T) {
	for _, tc := range []struct{ kind, expr, after, want string }{
		{CalendarHoliday, "* * * * *", "2026-09-17", "2026-09-25"},
		{CalendarWorkday, "* * * * 1-5", "2026-02-15", "2026-02-24"},
		{CalendarHoliday, "* * * * *", "2024-12-01", "2025-01-01"},
	} {
		t.Run(tc.kind+tc.after, func(t *testing.T) {
			after, want := atShanghai(tc.after, 0, 0), atShanghai(tc.want, 0, 0)
			runs, skips, err := NextCalendarOccurrencesAfter(tc.expr, "Asia/Shanghai", tc.kind, after, 5)
			if err != nil || len(runs) != 5 {
				t.Errorf("preview got %v, %v; want five runs starting %s", runs, err, want)
			} else if !runs[0].At.Equal(want) {
				t.Errorf("first=%s want=%s", runs[0].At, want)
			}
			for i, run := range runs {
				if expected := want.Add(time.Duration(i) * time.Minute); !run.At.Equal(expected) {
					t.Errorf("run[%d]=%s want=%s", i, run.At, expected)
				}
			}
			if tc.after == "2026-09-17" && skips.Count(CalendarSkipSwapWorkday) != 1 {
				t.Errorf("swap skips=%v want one civil day", skips)
			}
			if tc.kind == CalendarWorkday && skips.Count(CalendarSkipOffday) != 9 {
				t.Errorf("offday skips=%v want nine civil days", skips)
			}
			next, err := NextOccurrenceWithCalendar(tc.expr, "Asia/Shanghai", tc.kind, after)
			if err != nil || !next.Equal(want) {
				t.Errorf("next_run_at calculation=%s err=%v want=%s", next, err, want)
			}
			due, err := CalendarOccurrencesUntil(tc.expr, "Asia/Shanghai", tc.kind, after, want.Add(2*time.Minute))
			if err != nil || len(due) != 3 {
				t.Errorf("due window got %v, %v; want three", due, err)
			}
		})
	}
}

func TestCalendarRegressionCoverageEdges(t *testing.T) {
	for _, tc := range []struct {
		date   string
		known  bool
		status string
	}{
		{"2024-12-31", false, CalendarStatusStale},
		{"2025-01-01", true, CalendarStatusOK},
		{"2027-12-31", true, CalendarStatusExpiring},
		{"2028-01-01", false, CalendarStatusStale},
	} {
		t.Run(tc.date, func(t *testing.T) {
			d := atShanghai(tc.date, 0, 0).In(shanghai)
			if got := ClassifyCalendarDay(d.Year(), d.Month(), d.Day()); got.Known != tc.known {
				t.Errorf("classification=%+v want known=%v", got, tc.known)
			}
			for _, hour := range []int{0, 8, 23} {
				instant := atShanghai(tc.date, hour, 0)
				for _, zone := range []string{"UTC", "Asia/Shanghai", "America/New_York"} {
					loc, _ := time.LoadLocation(zone)
					if got := CalendarCoverageAt(instant.In(loc)); got.Status != tc.status {
						t.Errorf("coverage at %s=%+v want=%s", instant.In(loc), got, tc.status)
					}
				}
			}
		})
	}
	if got := ClassifyCalendarDay(2025, time.January, 1); !got.OffDay {
		t.Errorf("New Year=%+v", got)
	}
}

func BenchmarkCalendarRegressionMinuteHoliday(b *testing.B) {
	for _, date := range []string{"2026-09-17", "2026-10-08", "2028-01-01", "2000-01-01"} {
		b.Run(date, func(b *testing.B) {
			for b.Loop() {
				_, _, err := NextCalendarOccurrencesAfter("* * * * *", "Asia/Shanghai", CalendarHoliday, atShanghai(date, 0, 0), 5)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestCalendarRegressionDSTAndWindow(t *testing.T) {
	for _, date := range []string{"2026-03-07", "2026-10-31"} {
		loc, _ := time.LoadLocation("America/New_York")
		after, _ := time.ParseInLocation("2006-01-02", date, loc)
		want := after.AddDate(0, 0, 2)
		next, err := NextOccurrenceWithCalendar("* * * * 1-5", "America/New_York", CalendarWorkday, after)
		if err != nil || !next.Equal(want) {
			t.Errorf("DST next=%s err=%v want=%s", next, err, want)
		}
	}
	start := time.Now()
	for _, date := range []string{"2026-09-17", "2026-10-08", "2028-01-01", "2000-01-01"} {
		after := atShanghai(date, 0, 0)
		_, _, err := NextCalendarOccurrencesAfter("* * * * *", "Asia/Shanghai", CalendarHoliday, after, 5)
		if err != nil {
			t.Fatal(err)
		}
		due, err := CalendarOccurrencesUntil("* * * * *", "Asia/Shanghai", CalendarHoliday, after, after)
		if err != nil || len(due) != 0 {
			t.Fatalf("empty window=%v %v", due, err)
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("four bounded queries took %s", elapsed)
	}
}
