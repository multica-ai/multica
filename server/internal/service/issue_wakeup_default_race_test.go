package service

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// heldCommit stops each transaction right before it commits: it sends the
// connection's backend pid and waits for release.
type heldCommit struct {
	TxStarter
	ready   chan uint32
	release chan struct{}
}

func (h heldCommit) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return heldTx{tx, h}, nil
}

type heldTx struct {
	pgx.Tx
	h heldCommit
}

func (t heldTx) Commit(ctx context.Context) error {
	t.h.ready <- t.Conn().PgConn().PID()
	<-t.h.release
	return t.Tx.Commit(ctx)
}

// Two admins change different fields of the workspace default at once. The
// second change must build on the first one, not on the settings it would have
// read before the first one committed.
func TestChildDoneDefaultConcurrentChanges(t *testing.T) {
	off, delivered := false, ChildDoneTimingDelivered
	turnOff, retime := SystemWakeupInput{Enabled: &off}, SystemWakeupInput{Timing: &delivered}
	for _, tc := range []struct {
		name          string
		first, second SystemWakeupInput
	}{
		{"turned off, then retimed", turnOff, retime},
		{"retimed, then turned off", retime, turnOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, s, following, _ := conditionFixture(t)
			workspace := parseTestUUID(t, f.WorkspaceID)
			parent := func(title string) pgtype.UUID {
				id := f.Issue(t, title, testutil.Cols{"status": "in_progress"})
				f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", id)
				f.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", id)
				return parseTestUUID(t, id)
			}
			rule := func(issue pgtype.UUID) db.IssueWakeup {
				t.Helper()
				w, err := f.q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: issue, SystemRule: systemRuleText(SystemRuleChildDone)})
				if err != nil {
					t.Fatal(err)
				}
				return w
			}
			customized, paused := parent("customized parent"), parent("paused parent")
			for _, id := range []pgtype.UUID{following, customized, paused} {
				issue, err := f.q.GetIssue(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.ensureRule(ctx, issue); err != nil {
					t.Fatal(err)
				}
			}
			on := true
			if _, err := s.UpdateChildDoneRule(ctx, customized, parseTestUUID(t, f.UserID), SystemWakeupInput{Enabled: &on}); err != nil {
				t.Fatal(err)
			}
			if err := f.q.PauseIssueWakeup(ctx, db.PauseIssueWakeupParams{ID: rule(paused).ID, PausedReason: pgtype.Text{String: wakeupPausedRate, Valid: true}}); err != nil {
				t.Fatal(err)
			}

			held := heldCommit{f.Pool, make(chan uint32, 1), make(chan struct{})}
			firstDone, secondDone := make(chan error, 1), make(chan error, 1)
			go func() {
				first := &IssueWakeupService{Tasks: &TaskService{Queries: f.q, TxStarter: held, Bus: events.New()}}
				_, err := first.SetChildDoneDefault(ctx, workspace, tc.first)
				firstDone <- err
			}()
			var pid uint32
			select {
			case pid = <-held.ready:
			case err := <-firstDone:
				t.Fatalf("the first change ended before its commit: %v", err)
			}
			go func() {
				_, err := s.SetChildDoneDefault(ctx, workspace, tc.second)
				secondDone <- err
			}()
			// The second change has started once it waits for the first one.
			for blocked := false; !blocked; time.Sleep(5 * time.Millisecond) {
				select {
				case err := <-secondDone:
					close(held.release)
					t.Fatalf("the second change did not wait for the first: %v", err)
				default:
				}
				if err := f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::int=ANY(pg_blocking_pids(pid)))", int32(pid)).Scan(&blocked); err != nil {
					close(held.release)
					t.Fatal(err)
				}
			}
			close(held.release)
			for _, done := range []chan error{firstDone, secondDone} {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}

			ws, err := f.q.GetWorkspace(ctx, workspace)
			if err != nil {
				t.Fatal(err)
			}
			if enabled, _ := SystemWakeupDefault(ws.Settings); enabled || SystemWakeupTiming(ws.Settings) != delivered {
				t.Fatalf("workspace default: enabled=%t timing=%q, want off and %q", enabled, SystemWakeupTiming(ws.Settings), delivered)
			}
			for _, want := range []struct {
				name    string
				issue   pgtype.UUID
				enabled bool
				timing  string
			}{
				{"following", following, false, delivered},
				{"customized", customized, true, ChildDoneTimingClosed},
				{"paused", paused, false, ChildDoneTimingClosed},
			} {
				if got := rule(want.issue); got.Enabled != want.enabled || ChildDoneTiming(got) != want.timing {
					t.Errorf("%s rule: enabled=%t timing=%q, want enabled=%t timing=%q", want.name, got.Enabled, ChildDoneTiming(got), want.enabled, want.timing)
				}
			}
			if got := rule(paused); got.PausedReason.String != wakeupPausedRate {
				t.Errorf("the paused rule lost its pause: %q", got.PausedReason.String)
			}
		})
	}
}
