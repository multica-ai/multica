package service

import (
	"testing"
	"time"
)

// mustLoadEmbeddedCalendar gives tests direct access to the parsed embedded
// arrangement; a load failure fails the test instead of degrading.
func mustLoadEmbeddedCalendar(t *testing.T) *holidayCalendar {
	t.Helper()
	cal, err := embeddedHolidayCalendar()
	if err != nil {
		t.Fatalf("embedded holiday calendar must load: %v", err)
	}
	return cal
}

// The vendored holiday-cn files must parse and span their announced years.
// Coverage dates below move only when a new year file is added, which is
// exactly the change this test should force a re-review of.
func TestLoadEmbeddedHolidayCalendar(t *testing.T) {
	cal := mustLoadEmbeddedCalendar(t)
	if got := cal.startDate.Format("2006-01-02"); got != "2025-01-01" {
		t.Fatalf("coverage start = %s, want 2025-01-01", got)
	}
	if got := cal.endDate.Format("2006-01-02"); got != "2027-12-31" {
		t.Fatalf("coverage end = %s, want 2027-12-31", got)
	}
	if len(cal.days) == 0 {
		t.Fatal("no calendar days loaded")
	}
}

// Classify must agree with the State Council arrangement on the four day
// shapes the run rules distinguish: designated rest day, swapped-in working
// weekend, ordinary workday, ordinary weekend — and stay Unknown outside the
// covered range. Fixture dates come from the vendored 2026 file.
func TestClassifyCalendarDay(t *testing.T) {
	cases := []struct {
		name        string
		date        string
		wantKnown   bool
		wantOff     bool
		wantSwap    bool
		wantWork    bool
		wantHoliday string
	}{
		{"spring festival tuesday", "2026-02-17", true, true, false, false, "春节"},
		{"consecutive rest monday", "2026-02-23", true, true, false, false, "春节"},
		{"swapped-in saturday", "2026-02-14", true, false, true, true, "春节"},
		{"swapped-in sunday", "2026-09-20", true, false, true, true, "国庆节"},
		{"mid-autumn friday", "2026-09-25", true, true, false, false, "中秋节"},
		{"ordinary wednesday", "2026-07-15", true, false, false, true, ""},
		{"ordinary saturday", "2026-07-11", true, false, false, false, ""},
		{"new year thursday", "2026-01-01", true, true, false, false, "元旦"},
		// The 2027 arrangement: New Year rests Friday..Sunday, 端午节 rests
		// Wednesday 2027-06-09, 春节 swaps in Sunday 2027-02-14.
		{"new year friday", "2027-01-01", true, true, false, false, "元旦"},
		{"dragon boat wednesday", "2027-06-09", true, true, false, false, "端午节"},
		{"swapped-in sunday 2027", "2027-02-14", true, false, true, true, "春节"},
		{"after coverage", "2028-03-10", false, false, false, false, ""},
		{"before coverage", "2024-12-25", false, false, false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			date, err := time.Parse("2006-01-02", tc.date)
			if err != nil {
				t.Fatalf("bad fixture date: %v", err)
			}
			got := ClassifyCalendarDay(date.Year(), date.Month(), date.Day())
			if got.Known != tc.wantKnown {
				t.Fatalf("Known = %v, want %v", got.Known, tc.wantKnown)
			}
			if got.OffDay != tc.wantOff {
				t.Fatalf("OffDay = %v, want %v", got.OffDay, tc.wantOff)
			}
			if got.SwapWorkday != tc.wantSwap {
				t.Fatalf("SwapWorkday = %v, want %v", got.SwapWorkday, tc.wantSwap)
			}
			if got.WorkDay != tc.wantWork {
				t.Fatalf("WorkDay = %v, want %v", got.WorkDay, tc.wantWork)
			}
			if got.HolidayName != tc.wantHoliday {
				t.Fatalf("HolidayName = %q, want %q", got.HolidayName, tc.wantHoliday)
			}
		})
	}
}

// Coverage status moves ok → expiring (inside 30 days) → stale the day after
// the covered range ends, and stays ok anywhere earlier inside it. Noons in
// the reference zone keep the date arithmetic away from boundaries.
func TestCalendarCoverageAt(t *testing.T) {
	zone := calendarZone()
	at := func(date string) time.Time {
		day, err := time.ParseInLocation("2006-01-02", date, zone)
		if err != nil {
			t.Fatalf("bad fixture date: %v", err)
		}
		return day.Add(12 * time.Hour)
	}
	cases := []struct {
		now        string
		wantStatus string
		wantRemain *int
	}{
		{"2027-06-01", CalendarStatusOK, intPtr(213)},
		{"2027-12-01", CalendarStatusExpiring, intPtr(30)},
		{"2027-12-15", CalendarStatusExpiring, intPtr(16)},
		{"2027-12-31", CalendarStatusExpiring, intPtr(0)},
		{"2028-01-01", CalendarStatusStale, intPtr(-1)},
		{"2025-06-01", CalendarStatusOK, intPtr(943)},
	}
	for _, tc := range cases {
		t.Run(tc.now, func(t *testing.T) {
			got := CalendarCoverageAt(at(tc.now))
			if got.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.Region != CalendarRegionCN {
				t.Fatalf("region = %q, want %q", got.Region, CalendarRegionCN)
			}
			if got.CoverageStart != "2025-01-01" || got.CoverageEnd != "2027-12-31" {
				t.Fatalf("coverage = %s..%s, want 2025-01-01..2027-12-31",
					got.CoverageStart, got.CoverageEnd)
			}
			if tc.wantRemain == nil {
				if got.DaysRemaining != nil {
					t.Fatalf("days_remaining = %d, want nil", *got.DaysRemaining)
				}
				return
			}
			if got.DaysRemaining == nil {
				t.Fatalf("days_remaining = nil, want %d", *tc.wantRemain)
			}
			if *got.DaysRemaining != *tc.wantRemain {
				t.Fatalf("days_remaining = %d, want %d", *got.DaysRemaining, *tc.wantRemain)
			}
		})
	}
}

func intPtr(n int) *int { return &n }

// ValidateCalendarCron pins the canonical expression forms the editor writes,
// so the stored cron always equals what the readback panel renders.
func TestValidateCalendarCron(t *testing.T) {
	cases := []struct {
		name     string
		expr     string
		calendar string
		wantErr  bool
	}{
		{"workday canonical", "0 9 * * 1-5", CalendarWorkday, false},
		{"holiday canonical", "30 8 * * *", CalendarHoliday, false},
		{"none accepts anything", "0 9 1 1 *", CalendarNone, false},
		{"workday rejects pinned dom", "0 9 1 * 1-5", CalendarWorkday, true},
		{"workday rejects pinned month", "0 9 * 2 1-5", CalendarWorkday, true},
		{"workday rejects full wildcard dow", "0 9 * * *", CalendarWorkday, true},
		{"holiday rejects weekly dow", "0 9 * * 1-5", CalendarHoliday, true},
		{"unknown kind", "0 9 * * 1-5", "festive", true},
		{"not five fields", "0 9 * *", CalendarWorkday, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateCalendarCron(tc.expr, tc.calendar)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// DecideCalendarRun encodes the calendar run rules, including the two
// degradations the product decision pinned: workday falls back to Mon–Fri
// (tentative), holiday falls back to not running at all.
func TestDecideCalendarRun(t *testing.T) {
	known := func(f func(*CalendarDayClassification)) CalendarDayClassification {
		c := CalendarDayClassification{Known: true}
		f(&c)
		return c
	}
	cases := []struct {
		name      string
		calendar  string
		cls       CalendarDayClassification
		weekday   time.Weekday
		wantRun   bool
		wantBadge string
		wantSkip  string
	}{
		{"workday plain monday", CalendarWorkday, known(func(c *CalendarDayClassification) { c.WorkDay = true }), time.Monday, true, "", ""},
		{"workday swapped saturday", CalendarWorkday, known(func(c *CalendarDayClassification) { c.WorkDay = true; c.SwapWorkday = true }), time.Saturday, true, CalendarBadgeSwap, ""},
		{"workday statutory monday", CalendarWorkday, known(func(c *CalendarDayClassification) { c.OffDay = true }), time.Monday, false, "", CalendarSkipOffday},
		{"workday ordinary saturday", CalendarWorkday, known(func(c *CalendarDayClassification) {}), time.Saturday, false, "", CalendarSkipRestWeekend},
		{"workday unknown monday is tentative", CalendarWorkday, CalendarDayClassification{}, time.Monday, true, CalendarBadgeTentative, ""},
		{"workday unknown saturday skipped", CalendarWorkday, CalendarDayClassification{}, time.Saturday, false, "", CalendarSkipRestWeekend},
		{"holiday offday", CalendarHoliday, known(func(c *CalendarDayClassification) { c.OffDay = true }), time.Thursday, true, CalendarBadgeHoliday, ""},
		{"holiday swapped saturday skipped", CalendarHoliday, known(func(c *CalendarDayClassification) { c.SwapWorkday = true; c.WorkDay = true }), time.Saturday, false, "", CalendarSkipSwapWorkday},
		{"holiday ordinary monday skipped silently", CalendarHoliday, known(func(c *CalendarDayClassification) { c.WorkDay = true }), time.Monday, false, "", ""},
		{"holiday unknown day never runs", CalendarHoliday, CalendarDayClassification{}, time.Thursday, false, "", ""},
		{"none always runs", CalendarNone, CalendarDayClassification{}, time.Sunday, true, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideCalendarRun(tc.calendar, tc.cls, tc.weekday)
			if got.Run != tc.wantRun {
				t.Fatalf("Run = %v, want %v", got.Run, tc.wantRun)
			}
			if got.Badge != tc.wantBadge {
				t.Fatalf("Badge = %q, want %q", got.Badge, tc.wantBadge)
			}
			if got.Skip != tc.wantSkip {
				t.Fatalf("Skip = %q, want %q", got.Skip, tc.wantSkip)
			}
		})
	}
}
