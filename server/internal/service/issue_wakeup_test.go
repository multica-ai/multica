package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func wakeFixture(t *testing.T) (principalFixture, *IssueWakeupService, pgtype.UUID, string) {
	t.Helper()
	f, owner := newPrincipalFixture(t)
	if err := f.q.SeedIssueStatusEntries(context.Background(), parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	issue := f.Issue(t, "Wakeup test")
	agent := f.privateAgentOwnedBy(t, owner, "wake")
	// Service-created data is cleaned before fixture owners, including receipts.
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
	onOneConnection(t, f.svc.TaskSvc, f.Pool)
	return f, &IssueWakeupService{Tasks: f.svc.TaskSvc}, parseTestUUID(t, issue), agent
}
func parseTestUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	id, e := util.ParseUUID(s)
	if e != nil {
		t.Fatal(e)
	}
	return id
}
func wakeCreate(t *testing.T, f principalFixture, s *IssueWakeupService, issue pgtype.UUID, in WakeupInput) db.IssueWakeup {
	t.Helper()
	w, e := s.Create(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, in)
	if e != nil {
		t.Fatal(e)
	}
	return w
}
func wakeDispatch(t *testing.T, s *IssueWakeupService, w db.IssueWakeup) {
	t.Helper()
	if e := s.dispatch(context.Background(), w); e != nil {
		t.Fatal(e)
	}
}

// wakeSetStatus writes a status the way production writers do: the status
// update and StopClosedIssueWakeups commit in one transaction.
func wakeSetStatus(t *testing.T, f principalFixture, issue pgtype.UUID, status string) []db.AgentTaskQueue {
	t.Helper()
	ctx := context.Background()
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	updated, err := q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{ID: issue, Status: status, WorkspaceID: parseTestUUID(t, f.WorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := StopClosedIssueWakeups(ctx, q, updated)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return cancelled
}

func TestIssueWakeupEventAtomicOnceAndIndependentInputs(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Review latest changes"})
	// A source rollback cannot leave a notification behind.
	tx, e := f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	_, e = tx.Exec(ctx, "INSERT INTO comment(issue_id,workspace_id,author_type,author_id,content,type) VALUES($1,$2,'member',$3,'rollback','comment')", issue, f.WorkspaceID, f.UserID)
	if e != nil {
		t.Fatal(e)
	}
	_ = tx.Rollback(ctx)
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1", w.ID); n != 0 {
		t.Fatalf("rollback left %d receipts", n)
	}
	comment := f.Comment(t, util.UUIDToString(issue), "source")
	// The agent's assignment run, which runs as the rule's creator, is still
	// waiting to start: the wakeup keeps its input for it instead of queuing a
	// second run behind it, and hands it over when the run is claimed.
	ordinary := wakeWaitingRun(t, f, issue, agent, f.UserID)
	wakeDispatch(t, s, w)
	wakeDispatch(t, s, w)
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("the wakeup queued %d runs of its own", n)
	}
	got, e := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if e != nil {
		t.Fatal(e)
	}
	if !got.Enabled || got.LastTaskID.Valid {
		t.Fatalf("the once rule was used up before its input was handed over: %+v", got)
	}
	if notes := wakeClaim(t, f, s, ordinary); !strings.Contains(notes, comment) || !strings.Contains(notes, "Review latest changes") {
		t.Fatalf("the claimed run lacks the joined input: %q", notes)
	}
	// The input is the run's once it starts; until then the rule keeps it.
	wakeDispatch(t, s, w)
	if got, e = f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID}); e != nil || !got.Enabled || got.FireCount != 0 {
		t.Fatalf("before the run started: %+v %v", got, e)
	}
	wakeStart(t, f, ordinary)
	wakeDispatch(t, s, w)
	got, e = f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if e != nil {
		t.Fatal(e)
	}
	if got.Enabled || util.UUIDToString(got.LastTaskID) != ordinary || got.FireCount != 1 {
		t.Fatalf("after the run started: enabled=%t last_task=%s fire_count=%d", got.Enabled, util.UUIDToString(got.LastTaskID), got.FireCount)
	}
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("the wakeup also queued %d runs of its own", n)
	}
}

// Without a run waiting to start, the wakeup starts its own run under the
// rule creator's authority.
func TestIssueWakeupStartsItsOwnRunWhenNothingWaits(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Review latest changes"})
	comment := f.Comment(t, util.UUIDToString(issue), "source")
	wakeDispatch(t, s, w)
	got, err := f.q.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(context.Background(), got.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(task.HandoffNote.String, comment) || task.OriginatorUserID != parseTestUUID(t, f.UserID) {
		t.Fatal("missing input or principal")
	}
}

func TestIssueWakeupTerminalStateAndScope(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	source := f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed", "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")})
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"task.completed"}, FilterTaskID: source, Instruction: "inspect output"})
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1", w.ID); n != 1 {
		t.Fatal("missed already-terminal run")
	}
	wakeDispatch(t, s, w)
	otherIssue := f.Issue(t, "Other issue")
	_, err := s.Create(context.Background(), parseTestUUID(t, otherIssue), parseTestUUID(t, f.UserID), pgtype.UUID{}, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"task.completed"}, FilterTaskID: source, Instruction: "invalid scope"})
	if !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("scope accepted: %v", err)
	}
}

func TestIssueWakeupContinuousSelfLoopAndClose(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created", "task.completed"}, Instruction: "check"})
	f.Comment(t, util.UUIDToString(issue), "one")
	wakeDispatch(t, s, w)
	got, _ := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	first := got.LastTaskID
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", first)
	f.Comment(t, util.UUIDToString(issue), "self", testutil.Cols{"author_type": "agent", "author_id": agent, "source_task_id": first})
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 0 {
		t.Fatal("self comment reawakened")
	}
	f.Comment(t, util.UUIDToString(issue), "two")
	wakeDispatch(t, s, w)
	f.Comment(t, util.UUIDToString(issue), "three")
	wakeDispatch(t, s, w)
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1 AND status='queued'", util.UUIDToString(w.ID)); n != 1 {
		t.Fatalf("pending backlog: %d", n)
	}
	f.Insert(t, "issue_status", testutil.Cols{"workspace_id": f.WorkspaceID, "key": "finished", "name": "Finished", "category": "done", "color": "#000000"})
	cancelled := wakeSetStatus(t, f, issue, "finished")
	got, _ = f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if got.Enabled || !got.DisabledAt.Valid {
		t.Fatal("custom end state did not disable")
	}
	if len(cancelled) != 1 || cancelled[0].Status != "cancelled" || cancelled[0].ID == first {
		t.Fatalf("close did not withdraw only the unstarted run: %+v", cancelled)
	}
	task, _ := f.q.GetAgentTask(ctx, first)
	if task.Status != "running" {
		t.Fatal("close stopped active run")
	}
	if cancelled = wakeSetStatus(t, f, issue, "todo"); len(cancelled) != 0 {
		t.Fatal("reopen cancelled runs")
	}
	got, _ = f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if got.Enabled {
		t.Fatal("reopen enabled old subscription")
	}
}

func TestIssueWakeupTimeRecoveryUpdateAndRevocation(t *testing.T) {
	for _, kind := range []string{"at", "every", "cron"} {
		t.Run(kind, func(t *testing.T) {
			f, s, issue, agent := wakeFixture(t)
			ctx := context.Background()
			in := WakeupInput{AgentID: agent, Kind: kind, Instruction: "check CI"}
			switch kind {
			case "at":
				in.AfterSeconds = 600
			case "every":
				in.IntervalSeconds = 3600
			case "cron":
				in.CronExpression = "0 * * * *"
				in.Timezone = "Asia/Shanghai"
			}
			w := wakeCreate(t, f, s, issue, in)
			f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '3 hours' WHERE id=$1", w.ID)
			f.Exec(t, "UPDATE agent_runtime SET status='offline' WHERE id=(SELECT runtime_id FROM agent WHERE id=$1)", agent)
			wakeDispatch(t, s, w)
			wakeDispatch(t, s, w)
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID)); n != 1 {
				t.Fatalf("offline catchup creates %d runs", n)
			}
			// Replacing the configuration withdraws the old queued input.
			updated, e := s.Save(ctx, issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, w.ID, in)
			if e != nil {
				t.Fatal(e)
			}
			if updated.Revision != 2 {
				t.Fatal("revision missing")
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1 AND status='queued'", util.UUIDToString(w.ID)); n != 0 {
				t.Fatal("stale revision still queued")
			}
			f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
			f.Exec(t, "DELETE FROM member WHERE user_id=$1 AND workspace_id=$2", f.UserID, f.WorkspaceID)
			wakeDispatch(t, s, updated)
			got, _ := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
			if got.Enabled || !got.LastError.Valid {
				t.Fatal("permission revoked but still enabled")
			}
		})
	}
}

func TestIssueWakeupValidate(t *testing.T) {
	s := IssueWakeupService{}
	for _, in := range []WakeupInput{{Kind: "event", Instruction: "x", EventTypes: []string{"review_ready"}}, {Kind: "every", Instruction: "x", IntervalSeconds: 1}, {Kind: "cron", Instruction: "x", CronExpression: "bad"}, {Kind: "at", Instruction: "x", AfterSeconds: -1}} {
		if _, err := s.Validate(&in, time.Now()); !errors.Is(err, ErrWakeupInput) {
			t.Errorf("accepted %+v", in)
		}
	}
}

func TestIssueWakeupStatusSourceAndClaimAuthority(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"issue.status_changed"}, Instruction: "check state"})
	f.Exec(t, "UPDATE issue SET status='in_progress',revision=revision+1 WHERE id=$1", issue)
	wakeDispatch(t, s, w)
	got, _ := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	_, err := f.q.UpdateIssue(ctx, db.UpdateIssueParams{ID: issue, Status: pgtype.Text{String: "in_review", Valid: true}, SourceTaskID: got.LastTaskID})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 0 {
		t.Fatal("self status update created a loop")
	}
	task, _ := f.q.GetAgentTask(ctx, got.LastTaskID)
	if err = s.CheckClaim(ctx, task); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM member WHERE user_id=$1 AND workspace_id=$2", f.UserID, f.WorkspaceID)
	if !errors.Is(s.CheckClaim(ctx, task), ErrWakeupForbidden) {
		t.Fatal("revoked member still claimable")
	}
}

func TestIssueWakeupRetryKeepsPromptAndSchedulingScope(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	parent := f.Comment(t, util.UUIDToString(issue), "original request")
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 1, ParentCommentID: parent, Instruction: "specific wakeup instruction"})
	f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
	wakeDispatch(t, s, w)
	got, _ := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	task, _ := f.q.GetAgentTask(ctx, got.LastTaskID)
	if task.CommentThreadID != w.ID || util.UUIDToString(task.TriggerCommentID) != parent {
		t.Fatal("delivery thread and scheduling scope confused")
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE id=$1", task.ID)
	child, err := f.q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if child.HandoffNote != task.HandoffNote || child.CommentThreadID != w.ID {
		t.Fatal("retry lost wakeup prompt or scope")
	}
	f.Cleanup(t, testutil.DeleteTaskByID, child.ID)
}

func TestIssueWakeupConcurrentDispatchIsIdempotent(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 1, Instruction: "once"})
	f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			errs <- s.dispatch(ctx, w)
		})
	}
	wg.Wait()
	close(errs)
	// dispatch fails fast (lock_timeout 50ms) instead of queueing behind the
	// rule's lock holder; Tick retries it next round. So a loser may see
	// lock_not_available when the winner's transaction runs long, as on a
	// slow CI runner. The contract is one winner and one run.
	winners := 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case !isLockTimeout(err):
			t.Error(err)
		}
	}
	if winners == 0 {
		t.Fatal("no dispatch succeeded")
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID)); n != 1 {
		t.Fatalf("created %d runs", n)
	}
}

func waitForBlockedOnPID(t *testing.T, f principalFixture, blockerPID int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := f.Pool.QueryRow(context.Background(),
			`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))`,
			blockerPID,
		).Scan(&blocked); err != nil {
			t.Fatalf("check pg_blocking_pids: %v", err)
		}
		if blocked {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a session to block on backend pid %d", blockerPID)
}

func dispatchWakeupRun(t *testing.T, f principalFixture, s *IssueWakeupService, issue pgtype.UUID, in WakeupInput) (db.IssueWakeup, db.AgentTaskQueue) {
	t.Helper()
	ctx := context.Background()
	w := wakeCreate(t, f, s, issue, in)
	f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
	wakeDispatch(t, s, w)
	got, err := f.q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{ID: w.ID, WorkspaceID: w.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, got.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	return got, task
}

// A wakeup retry inherits the parent's wakeup_id and wakeup_revision, which
// ClaimAgentTask fences on (disabled_at IS NULL AND revision = wakeup_revision).
// If the rule was disabled, closed with its issue, or revised while the parent
// ran, CreateRetryTask must refuse the retry rather than enqueuing an
// unclaimable queued task, and must serialize with concurrent rule mutations.
func TestIssueWakeupRetryRequiresActiveRule(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, principalFixture, *IssueWakeupService, pgtype.UUID, db.IssueWakeup)
	}{
		{
			name: "disabled rule",
			mutate: func(t *testing.T, f principalFixture, s *IssueWakeupService, issue pgtype.UUID, w db.IssueWakeup) {
				if _, err := s.Disable(context.Background(), issue, w.ID, parseTestUUID(t, f.UserID)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "closed issue",
			mutate: func(t *testing.T, f principalFixture, _ *IssueWakeupService, issue pgtype.UUID, _ db.IssueWakeup) {
				wakeSetStatus(t, f, issue, "done")
			},
		},
		{
			name: "edited rule",
			mutate: func(t *testing.T, f principalFixture, s *IssueWakeupService, issue pgtype.UUID, w db.IssueWakeup) {
				_, err := s.Save(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, w.ID, WakeupInput{
					AgentID: util.UUIDToString(w.AgentID), Kind: "every", IntervalSeconds: 3600, Instruction: "updated",
				})
				if err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, issue, agent := wakeFixture(t)
			ctx := context.Background()
			w, parent := dispatchWakeupRun(t, f, s, issue, WakeupInput{
				AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "retry check",
			})
			f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", parent.ID)
			tc.mutate(t, f, s, issue, w)

			failed, transitioned, err := s.Tasks.FailTaskWithTransition(ctx, parent.ID, protocol.TaskFailRequest{
				Error:         "daemon shut down while task was in flight",
				FailureReason: string(taskfailure.ReasonRuntimeRecovery),
			})
			if err != nil || !transitioned || failed.Status != "failed" {
				t.Fatalf("FailTaskWithTransition = (%v, %v, %v), want failed transition", failed, transitioned, err)
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", parent.ID); n != 0 {
				t.Fatalf("stale wakeup rule created %d retry tasks", n)
			}
		})
	}

	for _, tc := range []struct {
		name string
		in   func(agent string) WakeupInput
	}{
		{
			name: "fired once rule remains retryable",
			in: func(agent string) WakeupInput {
				return WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 1, Instruction: "once retry"}
			},
		},
		{
			name: "unchanged continuous rule remains retryable",
			in: func(agent string) WakeupInput {
				return WakeupInput{AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "every retry"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, issue, agent := wakeFixture(t)
			ctx := context.Background()
			_, parent := dispatchWakeupRun(t, f, s, issue, tc.in(agent))
			f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", parent.ID)

			_, transitioned, err := s.Tasks.FailTaskWithTransition(ctx, parent.ID, protocol.TaskFailRequest{
				Error:         "daemon shut down while task was in flight",
				FailureReason: string(taskfailure.ReasonRuntimeRecovery),
			})
			if err != nil || !transitioned {
				t.Fatalf("FailTaskWithTransition: transitioned=%v err=%v", transitioned, err)
			}

			var retryID pgtype.UUID
			if err := f.Pool.QueryRow(ctx, "SELECT id FROM agent_task_queue WHERE parent_task_id=$1", parent.ID).Scan(&retryID); err != nil {
				t.Fatalf("expected retry task for active rule: %v", err)
			}
			var runtimeID pgtype.UUID
			if err := f.Pool.QueryRow(ctx, "SELECT runtime_id FROM agent WHERE id=$1", agent).Scan(&runtimeID); err != nil {
				t.Fatal(err)
			}
			claimed, err := s.Tasks.ClaimTaskForRuntime(ctx, runtimeID)
			if err != nil {
				t.Fatalf("ClaimTaskForRuntime: %v", err)
			}
			if claimed == nil || claimed.ID != retryID {
				t.Fatalf("claimed = %v, want retry %s", claimed, util.UUIDToString(retryID))
			}
		})
	}

	t.Run("disable-before-retry serializes via wakeup lock", func(t *testing.T) {
		f, s, issue, agent := wakeFixture(t)
		ctx := context.Background()
		w, parent := dispatchWakeupRun(t, f, s, issue, WakeupInput{
			AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "serialize disable first",
		})
		f.Exec(t, "UPDATE agent_task_queue SET status='failed',failure_reason='runtime_recovery',completed_at=now() WHERE id=$1", parent.ID)

		disableTx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer disableTx.Rollback(ctx)
		var blockerPID int32
		if err := disableTx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil {
			t.Fatal(err)
		}
		if _, err := disableTx.Exec(ctx, "UPDATE issue_wakeup SET enabled=false,disabled_at=now() WHERE id=$1", w.ID); err != nil {
			t.Fatal(err)
		}

		retryErrCh := make(chan error, 1)
		go func() {
			_, rerr := f.q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: parent.ID})
			retryErrCh <- rerr
		}()

		waitForBlockedOnPID(t, f, blockerPID)
		if err := disableTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}

		if err := <-retryErrCh; !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("CreateRetryTask after concurrent disable = %v, want pgx.ErrNoRows", err)
		}
		if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", parent.ID); n != 0 {
			t.Fatalf("concurrent disable left %d retry rows", n)
		}
	})

	t.Run("retry-before-disable serializes and cancels new retry", func(t *testing.T) {
		f, s, issue, agent := wakeFixture(t)
		ctx := context.Background()
		w, parent := dispatchWakeupRun(t, f, s, issue, WakeupInput{
			AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "serialize retry first",
		})
		f.Exec(t, "UPDATE agent_task_queue SET status='failed',failure_reason='runtime_recovery',completed_at=now() WHERE id=$1", parent.ID)

		retryTx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer retryTx.Rollback(ctx)
		var blockerPID int32
		if err := retryTx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil {
			t.Fatal(err)
		}
		child, err := f.q.WithTx(retryTx).CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: parent.ID})
		if err != nil {
			t.Fatalf("CreateRetryTask in tx: %v", err)
		}

		disableErrCh := make(chan error, 1)
		go func() {
			_, derr := s.Disable(ctx, issue, w.ID, parseTestUUID(t, f.UserID))
			disableErrCh <- derr
		}()

		waitForBlockedOnPID(t, f, blockerPID)
		if err := retryTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}

		if err := <-disableErrCh; err != nil {
			t.Fatalf("Disable: %v", err)
		}
		got, err := f.q.GetAgentTask(ctx, child.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "cancelled" {
			t.Fatalf("retry committed before Disable has status=%q, want cancelled", got.Status)
		}
	})
}
