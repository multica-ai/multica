package service

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

func TestQuietHours(t *testing.T) {
	for _, tc := range []struct{ start, end, zone, at, want string }{
		{"23:00", "08:00", "Asia/Shanghai", "2026-12-21T14:59Z", ""},
		{"23:00", "08:00", "Asia/Shanghai", "2026-12-21T15:00Z", "2026-12-22T00:00Z"},
		{"23:00", "08:00", "Asia/Shanghai", "2026-12-21T23:59Z", "2026-12-22T00:00Z"},
		{"23:00", "08:00", "Asia/Shanghai", "2026-12-22T00:00Z", ""},
		{"12:00", "13:30", "UTC", "2026-12-21T12:27Z", "2026-12-21T13:30Z"},
		// Spring gap: 02:30 doesn't exist. Fall fold: cover both occurrences of 01:15–01:45.
		{"23:00", "02:30", "America/New_York", "2026-03-08T06:15Z", "2026-03-08T07:00Z"},
		{"02:30", "04:00", "America/New_York", "2026-03-08T07:00Z", "2026-03-08T08:00Z"},
		{"01:15", "01:45", "America/New_York", "2026-11-01T05:15Z", "2026-11-01T06:45Z"},
		{"01:15", "01:45", "America/New_York", "2026-11-01T06:05Z", "2026-11-01T06:45Z"},
	} {
		h := CheckinQuietHours{true, tc.start, tc.end, tc.zone}
		const layout = "2006-01-02T15:04Z"
		at, err := time.Parse(layout, tc.at)
		if err != nil || !h.Valid() {
			t.Fatal(tc)
		}
		if tc.want == "" {
			tc.want = tc.at
		}
		if got := h.Next(at).UTC().Format(layout); got != tc.want {
			t.Errorf("%+v got %s", tc, got)
		}
	}
	for _, h := range []CheckinQuietHours{{true, "00:00", "00:00", "UTC"}, {true, "24:10", "08:00", "UTC"}, {true, "23:00", "08:00", "Local"}, {true, "23:00", "08:00", "Invalid/Zone"}} {
		if h.Valid() {
			t.Errorf("accepted %+v", h)
		}
	}
}

func TestProjectCheckinQuietHoursDelayedAndManual(t *testing.T) {
	f := newManualCheckin(t)
	now := time.Date(2026, 12, 21, 23, 10, 0, 0, time.UTC)
	f.now = func() time.Time { return now }
	h := CheckinQuietHours{true, "23:00", "08:00", "UTC"}
	f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=$2,checkin_quiet_hours=$3 WHERE id=$1`, f.project, now.Add(-time.Hour), h.JSON())
	before := f.load(t)
	end := now.Add(8*time.Hour + 50*time.Minute)
	if got := f.check(t, false, "idle"); !got.Quiet || got.Overdue || !got.NextAt.Equal(end) || !got.QuietBoundary.Equal(end) {
		t.Fatalf("status %+v", got)
	}
	if err := f.processProject(t.Context(), f.project); err != nil {
		t.Fatal(err)
	}
	after := f.load(t)
	if !after.CheckinNextAt.Time.Equal(end) || after.CheckinLastCheckedAt != before.CheckinLastCheckedAt || after.CheckinLastOutcome != before.CheckinLastOutcome || after.CheckinLastTaskID.Valid {
		t.Fatal("quiet tick consumed work or moved timer incorrectly")
	}
	f.check(t, true, "running")
	if !f.load(t).CheckinNextAt.Time.Equal(end) {
		t.Fatal("manual run moved timer")
	}
}

func TestProjectCheckinQuietHoursReschedule(t *testing.T) {
	for _, mode := range []string{"normal", "busy", "after manual"} {
		t.Run(mode, func(t *testing.T) {
			f := newManualCheckin(t)
			now := time.Now().UTC().Truncate(time.Minute)
			f.now = func() time.Time { return now }
			if mode == "busy" {
				f.fx.Task(t, util.UUIDToString(f.load(t).LeadAgentID), testutil.Cols{"runtime_id": f.runtime, "chat_session_id": util.UUIDToString(f.session), "status": "running"})
			}
			if mode == "after manual" {
				f.check(t, true, "running")
				f.complete(t, `{"output":"Done"}`)
			}
			end := now.Add(3 * time.Hour)
			window := CheckinQuietHours{true, now.Add(time.Minute).Format("15:04"), end.Format("15:04"), "UTC"}
			f.fx.Exec(t, `UPDATE project SET checkin_enabled=true, checkin_interval_seconds=3600,checkin_next_at=$2,checkin_quiet_hours=$3 WHERE id=$1`, f.project, now.Add(-5*time.Minute), window.JSON())
			if err := f.processProject(t.Context(), f.project); err != nil {
				t.Fatal(err)
			}
			if got := f.load(t).CheckinNextAt.Time; !got.Equal(end) {
				t.Fatalf("got %v want %v", got, end)
			}
		})
	}
}

func TestQuietHoursWindowEndingIn(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}

	cases := []struct {
		name      string
		quiet     CheckinQuietHours
		from, to  time.Time
		wantOK    bool
		wantStart time.Time
		wantEnd   time.Time
	}{
		{
			name:      "overnight window ending before midnight found after midnight",
			quiet:     CheckinQuietHours{Enabled: true, Start: "23:59", End: "23:57", Timezone: "Asia/Shanghai"},
			from:      time.Date(2026, 12, 22, 23, 55, 30, 0, loc),
			to:        time.Date(2026, 12, 23, 0, 0, 30, 0, loc),
			wantOK:    true,
			wantStart: time.Date(2026, 12, 21, 23, 59, 0, 0, loc),
			wantEnd:   time.Date(2026, 12, 22, 23, 57, 0, 0, loc),
		},
		{
			name:      "overnight window ending on previous day when to is before next end",
			quiet:     CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "Asia/Shanghai"},
			from:      time.Date(2026, 12, 22, 7, 0, 0, 0, loc),
			to:        time.Date(2026, 12, 23, 2, 0, 0, 0, loc),
			wantOK:    true,
			wantStart: time.Date(2026, 12, 21, 23, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 12, 22, 8, 0, 0, 0, loc),
		},
		{
			name:      "overnight window ending on same day as to",
			quiet:     CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "Asia/Shanghai"},
			from:      time.Date(2026, 12, 23, 7, 55, 0, 0, loc),
			to:        time.Date(2026, 12, 23, 8, 0, 0, 0, loc),
			wantOK:    true,
			wantStart: time.Date(2026, 12, 22, 23, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 12, 23, 8, 0, 0, 0, loc),
		},
		{
			name:      "same-day window ending before midnight found after midnight",
			quiet:     CheckinQuietHours{Enabled: true, Start: "12:00", End: "23:57", Timezone: "Asia/Shanghai"},
			from:      time.Date(2026, 12, 22, 23, 55, 30, 0, loc),
			to:        time.Date(2026, 12, 23, 0, 0, 30, 0, loc),
			wantOK:    true,
			wantStart: time.Date(2026, 12, 22, 12, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 12, 22, 23, 57, 0, 0, loc),
		},
		{
			name:      "returns latest window when multiple end within range",
			quiet:     CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "Asia/Shanghai"},
			from:      time.Date(2026, 12, 22, 7, 0, 0, 0, loc),
			to:        time.Date(2026, 12, 23, 9, 0, 0, 0, loc),
			wantOK:    true,
			wantStart: time.Date(2026, 12, 22, 23, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 12, 23, 8, 0, 0, 0, loc),
		},
		{
			name:   "no window ending in range",
			quiet:  CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "Asia/Shanghai"},
			from:   time.Date(2026, 12, 23, 9, 0, 0, 0, loc),
			to:     time.Date(2026, 12, 23, 10, 0, 0, 0, loc),
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotStart, gotEnd, gotOK := tc.quiet.WindowEndingIn(tc.from.UTC(), tc.to.UTC())
			if gotOK != tc.wantOK {
				t.Fatalf("WindowEndingIn ok=%v, want %v (start=%v, end=%v)", gotOK, tc.wantOK, gotStart.In(loc), gotEnd.In(loc))
			}
			if !tc.wantOK {
				return
			}
			if !gotStart.Equal(tc.wantStart) || !gotEnd.Equal(tc.wantEnd) {
				t.Fatalf("WindowEndingIn got [%s, %s), want [%s, %s)",
					gotStart.In(loc), gotEnd.In(loc), tc.wantStart.In(loc), tc.wantEnd.In(loc))
			}
		})
	}
}
