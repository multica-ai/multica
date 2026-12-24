package service

import (
	"strings"
	"testing"
	"time"
)

func TestWildcardCronAcrossOffsetChanges(t *testing.T) {
	for _, tc := range []struct {
		name, expr, zone, after string
		want                    []string
	}{
		{"leap year beyond the transition table", "*/15 0 1 1 *", "Europe/London", "2040-12-31T11:00Z",
			[]string{"2041-01-01T00:00Z"}},
		{"five-minute dispatch window", "*/15 3 * * *", "Australia/Lord_Howe", "2026-10-03T15:55Z",
			[]string{"2026-10-03T16:00Z"}},
		{"second 03:00 stays after the cursor", "*/15 3 * * *", "Pacific/Chatham", "2026-04-04T14:10Z",
			[]string{"2026-04-04T14:15Z", "2026-04-04T14:30Z"}},
		{"half-hour advance", "*/15 8 * * *", "Australia/Lord_Howe", "2026-10-03T13:30Z",
			[]string{"2026-10-03T21:00Z", "2026-10-03T21:15Z", "2026-10-03T21:30Z", "2026-10-03T21:45Z"}},
		{"half-hour rollback", "0 */2 * * *", "Australia/Lord_Howe", "2026-04-04T13:00Z",
			[]string{"2026-04-04T15:30Z", "2026-04-04T17:30Z"}},
		{"first real minute", "CRON_TZ=Pacific/Chatham */15 3 * * *", "UTC", "2026-09-26T11:15Z",
			[]string{"2026-09-26T14:00Z"}},
		{"both copies of repeated minutes", "*/15 1 * * *", "Australia/Lord_Howe", "2026-04-04T14:29Z",
			[]string{"2026-04-04T14:30Z", "2026-04-04T14:45Z", "2026-04-04T15:00Z", "2026-04-04T15:15Z"}},
		{"no catch-up in a gap", "*/15 2 * * *", "America/New_York", "2026-03-08T05:00Z",
			[]string{"2026-03-09T06:00Z"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(v string) time.Time {
				ts, err := time.Parse("2006-01-02T15:04Z", v)
				if err != nil {
					t.Fatal(err)
				}
				return ts
			}
			after := parse(tc.after)
			preview, err := NextOccurrencesAfterUTC(tc.expr, tc.zone, after, len(tc.want))
			if err != nil {
				t.Fatal(err)
			}
			due, err := NextOccurrencesUTC(tc.expr, tc.zone, after, parse(tc.want[len(tc.want)-1]))
			if err != nil {
				t.Fatal(err)
			}
			if len(preview) != len(tc.want) || len(due) != len(tc.want) {
				t.Fatalf("preview %v, due count %d, want %v", preview, len(due), tc.want)
			}
			for i, v := range tc.want {
				want := parse(v)
				recheck, err := NextOccurrenceAfterUTC(tc.expr, tc.zone, want.Add(-time.Nanosecond))
				if err != nil || !preview[i].Equal(want) || !due[i].Equal(want) || !recheck.Equal(want) {
					t.Errorf("slot %d: preview %v, due %v, recheck %v (%v), want %v", i, preview[i], due[i], recheck, err, want)
				}
			}
		})
	}
}

// TestNextOccurrencesUTCEnumeratesInTimezone verifies the cron evaluator
// is timezone-aware on input but always returns UTC on output, and that
// the half-open (after, until] window is respected.
func TestNextOccurrencesUTCEnumeratesInTimezone(t *testing.T) {
	// Every Mon-Fri at 09:00 in Asia/Shanghai (UTC+8). 09:00 CST is
	// 01:00 UTC the same day.
	cron := "0 9 * * MON-FRI"
	tz := "Asia/Shanghai"

	// 2026-06-23 is a Tuesday. Pick a Monday-Friday span:
	//   Monday 2026-06-22 09:00 CST  = 2026-06-22T01:00:00Z
	//   Tuesday 2026-06-23 09:00 CST = 2026-06-23T01:00:00Z
	//   Wednesday 2026-06-24 09:00 CST = 2026-06-24T01:00:00Z
	after := time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC) // Sunday — before Mon's first fire
	until := time.Date(2026, 6, 24, 1, 0, 0, 0, time.UTC) // exactly Wed 09:00 CST

	got, err := NextOccurrencesUTC(cron, tz, after, until)
	if err != nil {
		t.Fatalf("NextOccurrencesUTC: %v", err)
	}

	want := []time.Time{
		time.Date(2026, 6, 22, 1, 0, 0, 0, time.UTC),
		time.Date(2026, 6, 23, 1, 0, 0, 0, time.UTC),
		time.Date(2026, 6, 24, 1, 0, 0, 0, time.UTC),
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d occurrences, got %d: %v", len(want), len(got), got)
	}
	for i, g := range got {
		if !g.Equal(want[i]) {
			t.Fatalf("occurrence[%d]: got %s, want %s",
				i, g.Format(time.RFC3339), want[i].Format(time.RFC3339))
		}
		if g.Location() != time.UTC {
			t.Fatalf("occurrence[%d] must be UTC, got %s", i, g.Location())
		}
	}
}

// TestNextOccurrencesUTCEmptyWindow asserts that an `after` >= `until`
// returns nothing without erroring — the planner relies on this for
// the "nothing due yet" branch.
func TestNextOccurrencesUTCEmptyWindow(t *testing.T) {
	cron := "*/5 * * * *"
	tz := "UTC"

	// after AFTER until: no occurrences should be returned.
	after := time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)
	until := after.Add(-time.Minute)

	got, err := NextOccurrencesUTC(cron, tz, after, until)
	if err != nil {
		t.Fatalf("NextOccurrencesUTC: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no occurrences for empty window, got %v", got)
	}
}

// TestNextOccurrencesUTCExclusiveAfter verifies that a plan_time equal
// to `after` is NOT re-emitted. This is essential for the planner: when
// the most recent stored plan_time is X, the next tick must NOT
// produce X again.
func TestNextOccurrencesUTCExclusiveAfter(t *testing.T) {
	cron := "*/5 * * * *"
	tz := "UTC"

	// after sits exactly on a cron tick. The next emitted plan must
	// be the SUBSEQUENT tick, not the same one.
	after := time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)
	until := time.Date(2026, 6, 23, 12, 10, 0, 0, time.UTC)

	got, err := NextOccurrencesUTC(cron, tz, after, until)
	if err != nil {
		t.Fatalf("NextOccurrencesUTC: %v", err)
	}
	want := []time.Time{
		time.Date(2026, 6, 23, 12, 5, 0, 0, time.UTC),
		time.Date(2026, 6, 23, 12, 10, 0, 0, time.UTC),
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d occurrences, got %d: %v", len(want), len(got), got)
	}
	for i, g := range got {
		if !g.Equal(want[i]) {
			t.Fatalf("occurrence[%d]: got %s want %s",
				i, g.Format(time.RFC3339), want[i].Format(time.RFC3339))
		}
	}
}

// TestNextOccurrencesUTCNeverFiringCron covers expressions that parse but
// have no occurrence (Feb 30, Apr 31). robfig reports that as the zero time,
// which must end the enumeration instead of being emitted as a due plan.
func TestNextOccurrencesUTCNeverFiringCron(t *testing.T) {
	after := time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)
	until := after.Add(30 * 24 * time.Hour)
	for _, cron := range []string{"0 0 30 2 *", "0 0 31 4 *"} {
		got, err := NextOccurrencesUTC(cron, "UTC", after, until)
		if err != nil {
			t.Fatalf("NextOccurrencesUTC(%q): %v", cron, err)
		}
		if len(got) != 0 {
			t.Fatalf("NextOccurrencesUTC(%q) returned %d occurrences (first %s), want none",
				cron, len(got), got[0].Format(time.RFC3339))
		}
	}
}

// TestNextOccurrencesUTCInvalidInputs surfaces parse errors loudly so
// a bad cron expression cannot silently disable a trigger.
func TestNextOccurrencesUTCInvalidInputs(t *testing.T) {
	t.Run("bad cron", func(t *testing.T) {
		_, err := NextOccurrencesUTC("not a cron", "UTC", time.Now(), time.Now().Add(time.Hour))
		if err == nil {
			t.Fatal("expected error for bad cron expression")
		}
	})
	t.Run("bad timezone", func(t *testing.T) {
		_, err := NextOccurrencesUTC("* * * * *", "Mars/Olympus", time.Now(), time.Now().Add(time.Hour))
		if err == nil {
			t.Fatal("expected error for invalid timezone")
		}
	})
}

// TestNextOccurrenceAfterUTCIgnoresWallClock verifies that the helper
// uses the explicit `after` argument, not time.Now(). This is the key
// property the scheduler relies on: callers pass dbNow() and get
// answers consistent across app instances with skewed clocks.
func TestNextOccurrenceAfterUTCIgnoresWallClock(t *testing.T) {
	cron := "30 14 * * *" // 14:30 daily in UTC

	// Pretend "DB now" is at midnight UTC. The next fire is 14:30 UTC
	// the same day — independent of whatever the host clock says.
	after := time.Date(2026, 6, 23, 0, 0, 0, 0, time.UTC)
	want := time.Date(2026, 6, 23, 14, 30, 0, 0, time.UTC)

	got, err := NextOccurrenceAfterUTC(cron, "UTC", after)
	if err != nil {
		t.Fatalf("NextOccurrenceAfterUTC: %v", err)
	}
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// TestNextOccurrenceAdvancesPastFiredSlot locks in the property the
// scheduler's next_run_at write-back relies on (MUL-3749): once a
// recurring trigger fires at a slot, the next computed occurrence is the
// FOLLOWING slot, strictly after the one that just fired — never the same
// instant. Regression guard for the bug where next_run_at froze at a past
// slot and the list rendered it as "53m ago". Uses the exact reported
// scenario: hourly cron in America/New_York, slot 03:00 EDT (07:00 UTC).
func TestNextOccurrenceAdvancesPastFiredSlot(t *testing.T) {
	const cron = "0 * * * *" // every hour, on the hour
	const tz = "America/New_York"

	fired := time.Date(2026, 6, 26, 7, 0, 0, 0, time.UTC) // 03:00 EDT
	want := time.Date(2026, 6, 26, 8, 0, 0, 0, time.UTC)  // 04:00 EDT

	got, err := NextOccurrenceAfterUTC(cron, tz, fired)
	if err != nil {
		t.Fatalf("NextOccurrenceAfterUTC: %v", err)
	}
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
	if !got.After(fired) {
		t.Fatalf("next occurrence %s must be strictly after the fired slot %s", got, fired)
	}
}

// TestParseCronScheduleTimezonePrefix pins the parser's handling of robfig's
// "TZ=" / "CRON_TZ=" expression prefix — the grammar contract the schedule
// editor's extraction (cron-mapping.ts) is written against.
func TestParseCronScheduleTimezonePrefix(t *testing.T) {
	t.Run("prefix without a schedule errors instead of panicking", func(t *testing.T) {
		// robfig v3.0.1 slices up to the first space and panics when there is
		// none (parser.go:99). The guard must turn that into a parse error.
		for _, expr := range []string{"TZ=UTC", "CRON_TZ=Asia/Tokyo", "TZ="} {
			if _, _, err := parseCronSchedule(expr, "UTC"); err == nil {
				t.Fatalf("expected error for %q", expr)
			}
		}
	})
	t.Run("embedded timezone overrides the timezone argument", func(t *testing.T) {
		after := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
		got, err := NextOccurrenceAfterUTC("CRON_TZ=Asia/Tokyo 0 9 * * *", "UTC", after)
		if err != nil {
			t.Fatal(err)
		}
		// 09:00 in Tokyo, not 09:00 UTC. `after` is exactly 09:00 Tokyo and
		// Next is strictly after, so the answer is the following day's slot.
		want := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
		if !got.Equal(want) {
			t.Fatalf("got %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	})
	t.Run("prefix and column are equivalent spellings", func(t *testing.T) {
		after := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
		embedded, err := NextOccurrenceAfterUTC("CRON_TZ=Asia/Tokyo 0 9 * * *", "UTC", after)
		if err != nil {
			t.Fatal(err)
		}
		column, err := NextOccurrenceAfterUTC("0 9 * * *", "Asia/Tokyo", after)
		if err != nil {
			t.Fatal(err)
		}
		if !embedded.Equal(column) {
			t.Fatalf("embedded %s != column %s", embedded, column)
		}
	})
	t.Run("prefix detection is exact", func(t *testing.T) {
		// Lowercase and leading-space forms are NOT prefixes to robfig: the
		// token lands in the fields and the expression is a field-count error.
		for _, expr := range []string{"tz=UTC 0 9 * * *", " TZ=UTC 0 9 * * *"} {
			if _, _, err := parseCronSchedule(expr, "UTC"); err == nil {
				t.Fatalf("expected error for %q", expr)
			}
		}
	})
}

func TestCronFiresOnHourOrHalfHour(t *testing.T) {
	cases := map[string]bool{
		"0 9 * * *":                    true,
		"30 * * * *":                   true,
		"*/30 * * * *":                 true,
		"*/15 * * * *":                 true,
		"* * * * *":                    true,
		"5,30 8 * * 1-5":               true,
		"CRON_TZ=Asia/Tokyo 0 9 * *":   false, // four fields: does not parse
		"CRON_TZ=Asia/Tokyo 0 9 * * *": true,
		"15 9 * * *":                   false,
		"5,35 * * * *":                 false,
		"*/7 1 * * *":                  true, // 0, 7, …, 56
		"1-29 * * * *":                 false,
		"not a cron":                   false,
	}
	for expr, want := range cases {
		if got := CronFiresOnHourOrHalfHour(expr); got != want {
			t.Errorf("CronFiresOnHourOrHalfHour(%q) = %v, want %v", expr, got, want)
		}
	}
}

func TestCronMinMinuteGap(t *testing.T) {
	cases := []struct {
		expr    string
		wantGap int
		wantOK  bool
	}{
		{"0 9 * * *", 60, true},
		{"30 * * * *", 60, true},
		{"15 9 * * *", 60, true},
		{"*/30 * * * *", 30, true},
		{"*/15 * * * *", 15, true},
		{"*/5 * * * *", 5, true},
		{"* * * * *", 1, true},
		{"*/2 * * * *", 2, true},
		{"0,2 9 * * *", 2, true},
		{"0,59 * * * *", 1, true},
		{"5,30 8 * * 1-5", 25, true},
		{"*/7 * * * *", 4, true}, // 0, 7, ..., 56; wrap 56 -> 0 is 4m
		{"TZ=America/New_York */5 * * * *", 5, true},
		{"CRON_TZ=Asia/Tokyo 0 9 * * *", 60, true},
		{"CRON_TZ=Asia/Tokyo 0,30 9 * * *", 30, true},
		{"CRON_TZ=Asia/Tokyo 0 9 * *", 0, false},
		{"TZ=UTC", 0, false},
		{"not a cron", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		gap, ok := CronMinMinuteGap(tc.expr)
		if gap != tc.wantGap || ok != tc.wantOK {
			t.Errorf("CronMinMinuteGap(%q) = (%d, %v), want (%d, %v)", tc.expr, gap, ok, tc.wantGap, tc.wantOK)
		}
	}
}

// TestNextOccurrencesUTCAcrossDaylightSaving pins cron(8) semantics at DST
// changes. A schedule with a fixed minute and hour names a wall time, so it
// fires once when clocks go back over it and still fires (at the change)
// when clocks jump past it. A "*" in the minute or hour field follows
// elapsed time, so hourly schedules keep running every real hour.
func TestNextOccurrencesUTCAcrossDaylightSaving(t *testing.T) {
	utc := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		name, cron, tz, after, until string
		want                         []string
	}{
		{
			// New York falls back at 2026-11-01 02:00 EDT -> 01:00 EST.
			name: "daily slot in the repeated hour fires once",
			cron: "30 1 * * *", tz: "America/New_York",
			after: "2026-10-31T12:00:00Z", until: "2026-11-02T12:00:00Z",
			want: []string{"2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
		},
		{
			// Berlin falls back at 2026-10-25 03:00 CEST -> 02:00 CET.
			name: "repeated hour in Europe fires once",
			cron: "0 2 * * *", tz: "Europe/Berlin",
			after: "2026-10-24T12:00:00Z", until: "2026-10-26T12:00:00Z",
			want: []string{"2026-10-25T00:00:00Z", "2026-10-26T01:00:00Z"},
		},
		{
			// New York springs forward at 2027-03-14 02:00 EST -> 03:00 EDT.
			name: "daily slot in the skipped hour fires at the change",
			cron: "30 2 * * *", tz: "America/New_York",
			after: "2027-03-13T12:00:00Z", until: "2027-03-15T12:00:00Z",
			want: []string{"2027-03-14T07:00:00Z", "2027-03-15T06:30:00Z"},
		},
		{
			// Berlin springs forward at 2027-03-28 02:00 CET -> 03:00 CEST.
			name: "skipped hour in Europe fires at the change",
			cron: "0 2 * * *", tz: "Europe/Berlin",
			after: "2027-03-27T12:00:00Z", until: "2027-03-29T12:00:00Z",
			want: []string{"2027-03-28T01:00:00Z", "2027-03-29T00:00:00Z"},
		},
		{
			name: "slot after the skipped hour is not doubled",
			cron: "0 2,3 * * *", tz: "America/New_York",
			after: "2027-03-14T00:00:00Z", until: "2027-03-14T12:00:00Z",
			want: []string{"2027-03-14T07:00:00Z"},
		},
		{
			name: "hourly keeps every real hour when clocks go back",
			cron: "0 * * * *", tz: "America/New_York",
			after: "2026-11-01T03:30:00Z", until: "2026-11-01T07:30:00Z",
			want: []string{"2026-11-01T04:00:00Z", "2026-11-01T05:00:00Z", "2026-11-01T06:00:00Z", "2026-11-01T07:00:00Z"},
		},
		{
			name: "stepped minutes follow elapsed time in the repeated hour",
			cron: "*/30 1 * * *", tz: "America/New_York",
			after: "2026-11-01T04:30:00Z", until: "2026-11-01T07:00:00Z",
			want: []string{"2026-11-01T05:00:00Z", "2026-11-01T05:30:00Z", "2026-11-01T06:00:00Z", "2026-11-01T06:30:00Z"},
		},
		{
			// Chatham falls back at 2026-04-05 03:45 +1345 -> 02:45 +1245, so
			// 03:45 happens once, at +1245. robfig alone returns the change
			// instant again and again here.
			name: "45-minute offset zone fires each wall time once",
			cron: "45 3 * * *", tz: "Pacific/Chatham",
			after: "2026-04-03T12:00:00Z", until: "2026-04-06T12:00:00Z",
			want: []string{"2026-04-03T14:00:00Z", "2026-04-04T15:00:00Z", "2026-04-05T15:00:00Z"},
		},
		{
			// The prefix zone, not the timezone argument, decides DST.
			name: "prefix zone drives the DST handling",
			cron: "CRON_TZ=America/New_York 30 1 * * *", tz: "Asia/Tokyo",
			after: "2026-10-31T12:00:00Z", until: "2026-11-02T12:00:00Z",
			want: []string{"2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
		},
		{
			name: "UTC prefix ignores the column zone's DST",
			cron: "TZ=UTC 30 6 * * *", tz: "America/New_York",
			after: "2026-10-31T12:00:00Z", until: "2026-11-02T12:00:00Z",
			want: []string{"2026-11-01T06:30:00Z", "2026-11-02T06:30:00Z"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NextOccurrencesUTC(tc.cron, tc.tz, utc(tc.after), utc(tc.until))
			if err != nil {
				t.Fatal(err)
			}
			gotS := make([]string, len(got))
			for i, g := range got {
				gotS[i] = g.Format(time.RFC3339)
			}
			if strings.Join(gotS, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("got %v, want %v", gotS, tc.want)
			}
		})
	}
}

func TestFixedCronKeepsValidSlotOnTransitionDate(t *testing.T) {
	for _, tc := range []struct {
		name, expr, tz, after, want string
	}{
		{"Lord Howe spring", "0 8 * * *", "Australia/Lord_Howe", "2027-10-02T13:30:00Z", "2027-10-02T21:00:00Z"},
		{"Lord Howe autumn", "0 8 * * *", "Australia/Lord_Howe", "2027-04-03T13:00:00Z", "2027-04-03T21:30:00Z"},
		{"Chatham first valid time", "45 3 * * *", "Pacific/Chatham", "2027-09-25T11:15:00Z", "2027-09-25T14:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, tc.want)
			if err != nil {
				t.Fatal(err)
			}
			next, err := NextOccurrenceAfterUTC(tc.expr, tc.tz, after)
			if err != nil || !next.Equal(want) {
				t.Errorf("next = %v, err = %v, want %v", next, err, want)
			}
			preview, err := NextOccurrencesAfterUTC(tc.expr, tc.tz, after, 1)
			if err != nil || len(preview) != 1 || !preview[0].Equal(want) {
				t.Errorf("preview = %v, err = %v, want [%v]", preview, err, want)
			}
			due, err := NextOccurrencesUTC(tc.expr, tc.tz, after, want)
			if err != nil || len(due) != 1 || !due[0].Equal(want) {
				t.Errorf("due = %v, err = %v, want [%v]", due, err, want)
			}
		})
	}
}

func TestFixedCronSearchHorizonStartsAtNextSecond(t *testing.T) {
	// 2100 is excluded by the leap year rule. The search starts in 2099,
	// so robfig can still find February 29 in 2104.
	after := time.Date(2098, 12, 31, 23, 59, 59, 0, time.UTC)
	want := time.Date(2104, 2, 29, 0, 0, 0, 0, time.UTC)
	got, err := NextOccurrenceAfterUTC("0 0 29 2 *", "UTC", after)
	if err != nil || !got.Equal(want) {
		t.Fatalf("next = %v, err = %v, want %v", got, err, want)
	}
}

func TestFixedCronCrossesLeapYearZoneBoundsEnd(t *testing.T) {
	// For years covered only by a zone's TZ rule string (always the case past
	// 2037), Go's ZoneBounds reports December 31 00:00 UTC as the end of a
	// leap year's last span, even for instants later that day. The search must
	// still advance and keep a match on December 31.
	for _, tc := range []struct {
		name, expr, tz, after, want string
	}{
		{"December 31 match", "0 12 31 12 *", "Europe/London", "2040-12-01T00:00:00Z", "2040-12-31T12:00:00Z"},
		{"next year match", "0 0 1 1 *", "Europe/London", "2040-12-01T00:00:00Z", "2041-01-01T00:00:00Z"},
		{"offset zone", "0 8 1 1 *", "Australia/Lord_Howe", "2040-12-01T00:00:00Z", "2040-12-31T21:00:00Z"},
		{"inside the day", "0 0 1 1 *", "America/New_York", "2040-12-31T06:00:00Z", "2041-01-01T05:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, tc.want)
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				next time.Time
				err  error
			}
			done := make(chan result, 1)
			go func() {
				next, err := NextOccurrenceAfterUTC(tc.expr, tc.tz, after)
				done <- result{next, err}
			}()
			select {
			case r := <-done:
				if r.err != nil || !r.next.Equal(want) {
					t.Errorf("next = %v, err = %v, want %v", r.next, r.err, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("NextOccurrenceAfterUTC did not return")
			}
		})
	}
}
