package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func wakeCancelAndUndo(t *testing.T, s *IssueWakeupService, w db.IssueWakeup, by pgtype.UUID) db.IssueWakeup {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Disable(ctx, w.IssueID, w.ID, by, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Restore(ctx, w.IssueID, w.ID, by, WakeupRestoreInput{Revision: w.Revision})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// An admin who cancels a member's follow-up by mistake must not become the
// person its later runs act for, whether or not they may run the agent.
func TestIssueWakeupRestoreKeepsTheCreatorAndSource(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprintf("shared agent %t", shared), func(t *testing.T) {
			f, s, issue, _ := wakeFixture(t)
			ctx := context.Background()
			creator := f.member(t, "restore-creator")
			agent := f.privateAgentOwnedBy(t, creator, "restore")
			if shared {
				f.Exec(t, "UPDATE agent SET permission_mode='public_to',visibility='workspace' WHERE id=$1", agent)
				f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": f.WorkspaceID})
			}
			source := f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed", "originator_user_id": creator, "accountable_user_id": creator,
				"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")})
			w, err := s.Create(ctx, issue, parseTestUUID(t, creator), parseTestUUID(t, source), WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
			if err != nil {
				t.Fatal(err)
			}
			got := wakeCancelAndUndo(t, s, w, parseTestUUID(t, f.UserID))
			if !got.Enabled || got.DisabledAt.Valid || got.DisabledReason.Valid || got.DisabledBy.Valid || got.DisabledByTaskID.Valid || got.CreatedBy != w.CreatedBy || got.SourceTaskID != w.SourceTaskID || got.Revision != w.Revision {
				t.Fatalf("restored = %+v", got)
			}

			f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
			wakeDispatch(t, s, got)
			if got, err = f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID}); err != nil {
				t.Fatal(err)
			}
			run, err := f.q.GetAgentTask(ctx, got.LastTaskID)
			if err != nil {
				t.Fatal(err)
			}
			if run.OriginatorUserID != w.CreatedBy || run.AccountableUserID != w.CreatedBy || run.DelegatedFromTaskID != w.SourceTaskID {
				t.Fatalf("run acts for %v, accountable %v, delegated from %v; want the creator and the source run", run.OriginatorUserID, run.AccountableUserID, run.DelegatedFromTaskID)
			}
		})
	}
}

func TestIssueWakeupRestoreKeepsTheRunCount(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", MaxFires: 2,
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	f.Comment(t, util.UUIDToString(issue), "one")
	w = wakeTick(t, f, s, w.ID)
	finishWakeupRuns(t, f, w.ID)
	if w = wakeCancelAndUndo(t, s, w, parseTestUUID(t, f.UserID)); w.FireCount != 1 || w.MaxFires.Int32 != 2 {
		t.Fatalf("count = %d of %d, want 1 of 2", w.FireCount, w.MaxFires.Int32)
	}
	for range 2 {
		f.Comment(t, util.UUIDToString(issue), "more")
		w = wakeTick(t, f, s, w.ID)
		finishWakeupRuns(t, f, w.ID)
	}
	if n := wakeRuns(t, f, w.ID); n != 2 || w.PausedReason.String != wakeupPausedMaxFires {
		t.Fatalf("runs = %d, paused %q; want 2, max_fires", n, w.PausedReason.String)
	}
}

func TestIssueWakeupRestoreKeepsTheTimes(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	owner := parseTestUUID(t, f.UserID)
	for _, in := range []WakeupInput{
		{Kind: "every", IntervalSeconds: 3600},
		{Kind: "cron", CronExpression: "0 * * * *"},
		{Kind: "at", AfterSeconds: 3600},
		{Kind: "event", EventTypes: []string{"comment.created"}, ExpiresInSeconds: 3600},
	} {
		// The second time is already due: it fires on the next tick.
		for _, left := range []string{"1 minute", "-1 second"} {
			t.Run(in.Kind+" "+left, func(t *testing.T) {
				in.AgentID, in.Instruction = agent, "check"
				w := wakeCreate(t, f, s, issue, in)
				f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=CASE WHEN next_fire_at IS NOT NULL THEN now()+$2::interval END, expires_at=CASE WHEN expires_at IS NOT NULL THEN now()+$2::interval END WHERE id=$1", w.ID, left)
				w, err := f.q.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
				if err != nil {
					t.Fatal(err)
				}
				got := wakeCancelAndUndo(t, s, w, owner)
				if got.NextFireAt != w.NextFireAt || got.ExpiresAt != w.ExpiresAt || got.ExpirySeconds != w.ExpirySeconds {
					t.Fatalf("times = %v / %v, want %v / %v", got.NextFireAt.Time, got.ExpiresAt.Time, w.NextFireAt.Time, w.ExpiresAt.Time)
				}
			})
		}
	}
}

// What the rule was waiting for may arrive just before the cancel or while it
// is off. Both still count after Undo, once.
func TestIssueWakeupRestoreKeepsWhatItWaitedFor(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	pending := func(w db.IssueWakeup) int {
		return f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID)
	}

	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "answer"})
	f.Comment(t, util.UUIDToString(issue), "before the cancel")
	wakeCancelAndUndo(t, s, w, owner)
	if n := pending(w); n != 1 {
		t.Fatalf("inputs captured before the cancel = %d, want 1", n)
	}

	runtime := testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")
	for _, mode := range []string{"once", "continuous"} {
		run := f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
		w = wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: mode, EventTypes: []string{"task.completed"}, FilterTaskID: run, Instruction: "inspect"})
		if _, err := s.Disable(ctx, issue, w.ID, owner, pgtype.UUID{}); err != nil {
			t.Fatal(err)
		}
		f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", run)
		got, err := s.Restore(ctx, issue, w.ID, owner, WakeupRestoreInput{Revision: w.Revision})
		if err != nil {
			t.Fatal(err)
		}
		if n := pending(w); n != 1 || got.Enabled != (mode == "continuous") {
			t.Fatalf("%s: run that ended while off = %d inputs, enabled %t", mode, n, got.Enabled)
		}
		if mode == "once" {
			continue
		}
		// An end the rule already handled is not delivered again.
		f.Exec(t, "UPDATE issue_wakeup_receipt SET processed_at=now() WHERE wakeup_id=$1", w.ID)
		wakeCancelAndUndo(t, s, got, owner)
		if n := pending(w); n != 0 {
			t.Fatalf("handled run delivered again: %d inputs", n)
		}
	}
}

func TestIssueWakeupRestoreOnlyUndoesTheCallersRecentCancel(t *testing.T) {
	f, s, issue, _ := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	member := f.member(t, "restore-member")
	creator := parseTestUUID(t, member)
	agent := f.privateAgentOwnedBy(t, member, "restore")
	create := func() db.IssueWakeup {
		t.Helper()
		w, err := s.Create(ctx, issue, creator, pgtype.UUID{}, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	cancelled := func(by pgtype.UUID) db.IssueWakeup {
		t.Helper()
		w := create()
		if _, err := s.Disable(ctx, issue, w.ID, by, pgtype.UUID{}); err != nil {
			t.Fatal(err)
		}
		return w
	}
	refuse := func(name string, w db.IssueWakeup, by pgtype.UUID, revision int64, want error) {
		t.Helper()
		if _, err := s.Restore(ctx, w.IssueID, w.ID, by, WakeupRestoreInput{Revision: revision}); !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", name, err, want)
		}
		if got, err := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID}); err != nil || got.Enabled {
			t.Fatalf("%s: enabled = %t, %v", name, got.Enabled, err)
		}
	}

	// The creator withdrew it. An admin may start it over as themselves, but
	// not put it back to work in the creator's name.
	w := cancelled(creator)
	refuse("someone else's cancel", w, owner, w.Revision, ErrWakeupInput)
	refuse("outsider", w, parseTestUUID(t, f.member(t, "restore-outsider")), w.Revision, ErrWakeupForbidden)
	refuse("no revision", w, creator, 0, ErrWakeupInput)
	refuse("stale revision", w, creator, w.Revision+1, ErrWakeupConflict)
	other := w
	other.IssueID = parseTestUUID(t, f.Issue(t, "other"))
	refuse("another issue", other, creator, w.Revision, pgx.ErrNoRows)

	for range 2 { // A repeated Undo changes nothing.
		got, err := s.Restore(ctx, issue, w.ID, creator, WakeupRestoreInput{Revision: w.Revision})
		if err != nil || !got.Enabled || got.NextFireAt != w.NextFireAt {
			t.Fatalf("restore = %+v, %v", got, err)
		}
	}
	if n := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_enabled' AND details->'wakeup'->>'id'=$2", issue, util.UUIDToString(w.ID)); n != 1 {
		t.Fatalf("timeline entries = %d, want 1", n)
	}
	// Cancelled again by an admin, the creator's earlier Undo no longer applies.
	if _, err := s.Disable(ctx, issue, w.ID, owner, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	refuse("a later cancel by someone else", w, creator, w.Revision, ErrWakeupInput)

	w = cancelled(owner)
	f.Exec(t, "UPDATE activity_log SET created_at=created_at-interval '11 minutes' WHERE issue_id=$1 AND details->'wakeup'->>'id'=$2", issue, util.UUIDToString(w.ID))
	f.Exec(t, "UPDATE issue_wakeup SET disabled_at=disabled_at-interval '11 minutes' WHERE id=$1", w.ID)
	refuse("an old cancel", w, owner, w.Revision, ErrWakeupInput)

	open, closing := cancelled(owner), create()
	wakeSetStatus(t, f, issue, "done")
	refuse("a closed issue", open, owner, open.Revision, ErrWakeupInput)
	wakeSetStatus(t, f, issue, "todo")
	refuse("a rule its issue closed", closing, creator, closing.Revision, ErrWakeupInput)

	f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", w.WorkspaceID, creator)
	refuse("a creator who left", open, owner, open.Revision, ErrWakeupForbidden)
}
