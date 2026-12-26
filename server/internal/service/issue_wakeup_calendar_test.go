package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// requireAllowedRun asserts the calendar post-condition: a computed next fire
// is a run the arrangement allows for that calendar kind. Evaluation uses the
// rule's civil date; every rule in this file saves with UTC so the stored
// instant's date is the one the filter judged.
func requireAllowedRun(t *testing.T, calendar string, at time.Time) {
	t.Helper()
	decision := DecideCalendarRun(calendar, ClassifyCalendarDay(at.Year(), at.Month(), at.Day()), at.Weekday())
	if !decision.Run {
		t.Fatalf("next fire %s is not an allowed %s run: skip=%q badge=%q", at, calendar, decision.Skip, decision.Badge)
	}
}

func TestIssueWakeupCalendarSaveValidation(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	member := parseTestUUID(t, f.UserID)
	cases := []struct {
		name     string
		kind     string
		cron     string
		calendar string
		wantErr  error
	}{
		{"workday happy path", "cron", "23 3 * * 1-5", CalendarWorkday, nil},
		{"absent calendar normalizes to none", "cron", "15 8 * * *", "", nil},
		{"unknown kind", "cron", "15 8 * * *", "weekly", ErrWakeupInput},
		{"calendar requires cron", "every", "", CalendarWorkday, ErrWakeupInput},
		{"workday pins day-of-week", "cron", "23 3 * * *", CalendarWorkday, ErrWakeupInput},
		{"holiday pins day-of-week", "cron", "23 3 * * 1-5", CalendarHoliday, ErrWakeupInput},
		{"calendar needs wildcard day-of-month", "cron", "23 3 1 * 1-5", CalendarWorkday, ErrWakeupInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := WakeupInput{AgentID: agent, Instruction: "calendar check", Kind: tc.kind, CronExpression: tc.cron, Timezone: "UTC", Calendar: tc.calendar}
			if tc.kind == "every" {
				in = WakeupInput{AgentID: agent, Instruction: "calendar check", Kind: tc.kind, IntervalSeconds: 3600, Timezone: "UTC", Calendar: tc.calendar}
			}
			w, err := s.Create(context.Background(), issue, member, pgtype.UUID{}, in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("create calendar=%q kind=%s cron=%q: want %v, got %v", tc.calendar, tc.kind, tc.cron, tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if w.Calendar != NormalizeCalendarKind(tc.calendar) {
				t.Fatalf("stored calendar %q, want %q", w.Calendar, NormalizeCalendarKind(tc.calendar))
			}
			if !w.NextFireAt.Valid {
				t.Fatal("calendar rule saved without a next fire")
			}
			requireAllowedRun(t, NormalizeCalendarKind(tc.calendar), w.NextFireAt.Time)
		})
	}
}

// Holiday rules bind to published dates: the save is refused once coverage
// holds no future rest day, and otherwise the rule fires on one.
// Which branch holds depends on today's date against the embedded
// arrangement, so the test derives its expectation from the same data.
func TestIssueWakeupHolidaySaveMatchesCoverage(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	expected, err := NextOccurrenceWithCalendar("0 9 * * *", "UTC", CalendarHoliday, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Create(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, WakeupInput{AgentID: agent, Instruction: "holiday check", Kind: "cron", CronExpression: "0 9 * * *", Timezone: "UTC", Calendar: CalendarHoliday})
	if expected.IsZero() {
		if !errors.Is(err, ErrWakeupCalendarUnavailable) {
			t.Fatalf("exhausted coverage: want ErrWakeupCalendarUnavailable, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	local := expected.In(calendarZone())
	if cls := ClassifyCalendarDay(local.Year(), local.Month(), local.Day()); !cls.OffDay {
		t.Fatalf("holiday next fire %s is not a designated rest day", expected)
	}
	if !w.NextFireAt.Valid || !w.NextFireAt.Time.Equal(expected) {
		t.Fatalf("next fire %v, want %s", w.NextFireAt, expected)
	}
}

// Regression: re-enabling rebuilds the rule from its stored row,
// and that rebuild must carry the calendar. Dropping it would silently
// degrade a workday rule back to plain Mon–Fri — statutory holidays would
// fire and swapped-in weekends would not, with nothing reporting the change.
func TestIssueWakeupEnableKeepsCalendar(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	member := parseTestUUID(t, f.UserID)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Instruction: "workday check", Kind: "cron", CronExpression: "23 3 * * 1-5", Timezone: "UTC", Calendar: CalendarWorkday})
	disabled, err := s.Disable(context.Background(), issue, w.ID, member)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := s.Enable(context.Background(), issue, member, pgtype.UUID{}, w.ID, WakeupEnableInput{Revision: disabled.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if enabled.Calendar != CalendarWorkday {
		t.Fatalf("enable rebuilt calendar as %q, want workday", enabled.Calendar)
	}
	if !enabled.NextFireAt.Valid {
		t.Fatal("re-enabled rule lost its next fire")
	}
	requireAllowedRun(t, CalendarWorkday, enabled.NextFireAt.Time)
}

// The dispatcher advances a workday rule through the arrangement: forcing it
// due fires the parked occurrence and recomputes a next fire the calendar
// allows — never a designated rest day.
func TestIssueWakeupCalendarDispatchAdvancesThroughArrangement(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Instruction: "workday dispatch", Kind: "cron", CronExpression: "23 3 * * 1-5", Timezone: "UTC", Calendar: CalendarWorkday})
	if _, err := f.Pool.Exec(context.Background(), "UPDATE issue_wakeup SET next_fire_at=$2 WHERE id=$1", w.ID, pgtype.Timestamptz{Time: time.Now().Add(-time.Minute), Valid: true}); err != nil {
		t.Fatal(err)
	}
	due, err := f.q.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: parseTestUUID(t, f.WorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
	wakeDispatch(t, s, due)
	after, err := f.q.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: parseTestUUID(t, f.WorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
	if !after.Enabled || !after.NextFireAt.Valid {
		t.Fatalf("workday rule must keep running with a next fire, got enabled=%v next=%v", after.Enabled, after.NextFireAt)
	}
	requireAllowedRun(t, CalendarWorkday, after.NextFireAt.Time)
}

// The stall decision is a property of the calendar kind at an anchor past
// every plausible coverage: a holiday rule parks (no run is better than a
// wrong-day run), a workday rule degrades to Mon–Fri, and a plain cron is
// untouched.
func TestAdvanceCronNextStallDecision(t *testing.T) {
	farFuture := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	next, stalled, err := advanceCronNext("0 9 * * *", "UTC", CalendarHoliday, farFuture)
	if err != nil {
		t.Fatal(err)
	}
	if !next.IsZero() || !stalled {
		t.Fatalf("holiday past coverage: next=%s stalled=%v, want zero,true", next, stalled)
	}
	next, stalled, err = advanceCronNext("0 9 * * 1-5", "UTC", CalendarWorkday, farFuture)
	if err != nil {
		t.Fatal(err)
	}
	if next.IsZero() || stalled {
		t.Fatalf("workday past coverage must degrade to Mon–Fri, got next=%s stalled=%v", next, stalled)
	}
	if next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
		t.Fatalf("degraded workday fire %s lands on a weekend", next)
	}
	next, stalled, err = advanceCronNext("0 9 * * *", "UTC", "", farFuture)
	if err != nil || next.IsZero() || stalled {
		t.Fatalf("plain cron unchanged: next=%s stalled=%v err=%v", next, stalled, err)
	}
}
