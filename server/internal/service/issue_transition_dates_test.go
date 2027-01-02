package service

import (
	"testing"
	"time"
)

func TestIssueTransitionDatesCalendarDay(t *testing.T) {
	for _, test := range []struct{ instant, zone, day string }{
		{"2026-12-31T10:00:00Z", "Pacific/Kiritimati", "2027-01-01"},
		{"2026-03-08T07:59:59Z", "America/Los_Angeles", "2026-03-07"},
		{"2026-03-08T08:00:00Z", "America/Los_Angeles", "2026-03-08"},
		{"2026-11-01T09:00:00Z", "America/Los_Angeles", "2026-11-01"},
	} {
		loc, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		instant, err := time.Parse(time.RFC3339, test.instant)
		if err != nil {
			t.Fatal(err)
		}
		got := transitionDay(instant, loc)
		if !got.Valid || got.Time.Format(time.RFC3339) != test.day+"T00:00:00Z" {
			t.Errorf("%s in %s: %v, want %s", test.instant, test.zone, got, test.day)
		}
	}
}
