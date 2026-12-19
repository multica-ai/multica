package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

func TestDelegatedFailureChainStopsAtThirdFailure(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	original := f.sourceTask
	for range 2 {
		target := f.replayWorkerFailure(t, svc)
		f.completeRecovery(t, svc, target.failed.ID)
	}
	target := f.replayWorkerFailure(t, svc)
	f.requireStoppedRecovery(t, svc, target, "consecutive")

	// An independent request on the same issue must still reach the coordinator.
	f.sourceTask = original
	f.completeRecovery(t, svc, f.replayWorkerFailure(t, svc).failed.ID)
}

func TestDelegatedFailureChainDoesNotCrossIssues(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	for range 2 {
		target := f.replayWorkerFailure(t, svc)
		f.completeRecovery(t, svc, target.failed.ID)
	}
	f.workerIssue = f.issueID
	f.completeRecovery(t, svc, f.replayWorkerFailure(t, svc).failed.ID)
}

func (f *delegatedFailureFixture) replayWorkerFailure(t *testing.T, svc *TaskService) *delegatedFailureRecoveryTarget {
	t.Helper()
	id := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, _, err := svc.ensureDelegatedFailureRecoveryComment(t.Context(), id)
	if err != nil || target == nil {
		t.Fatalf("create recovery for %v: %v", id, err)
	}
	for range 2 {
		if err := svc.DispatchDelegatedFailureRecoveryComment(t.Context(), target.comment, pgtype.UUID{}); err != nil {
			t.Fatal(err)
		}
	}
	return target
}

func (f *delegatedFailureFixture) completeRecovery(t *testing.T, svc *TaskService, id pgtype.UUID) {
	t.Helper()
	count, err := svc.Queries.CountDelegatedFailureRecoveryTasks(t.Context(), id)
	if err != nil || count != 1 {
		t.Fatalf("expected one recovery, got %d: %v", count, err)
	}
	if err := f.pool.QueryRow(t.Context(), `UPDATE agent_task_queue SET status='completed' WHERE trigger_evidence_ref_id=$1 AND trigger_evidence_kind='delegated_failure' RETURNING id`, id).Scan(&f.sourceTask); err != nil {
		t.Fatal(err)
	}
}

func (f *delegatedFailureFixture) requireStoppedRecovery(t *testing.T, svc *TaskService, target *delegatedFailureRecoveryTarget, want string) {
	t.Helper()
	if !strings.Contains(target.comment.Content, want) {
		t.Fatalf("expected %q in notice %q", want, target.comment.Content)
	}
	count, err := svc.Queries.CountDelegatedFailureRecoveryTasks(t.Context(), target.failed.ID)
	if err != nil || count != 0 || !f.settled(t, target.comment.ID) {
		t.Fatalf("expected settled notice without retries, got %d: %v", count, err)
	}
}

func TestFailTaskSubscriptionLimitStopsDelegation(t *testing.T) {
	for _, reason := range []string{"", "agent_error.unknown", "agent_error"} {
		t.Run("daemon_"+reason, func(t *testing.T) {
			ctx := t.Context()
			f, svc := seedDelegatedFailureFixture(t)
			id := f.insertWorkerTask(t, "running", "comment", 1, 2)
			failed, err := svc.FailTask(ctx, id, "You've hit your 5-hour limit · resets 2pm (UTC)", "", "", "", reason, false, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if failed.FailureReason.String != "agent_error.provider_quota_limit" {
				t.Fatalf("reason: %v", failed.FailureReason)
			}
			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, id)
			if err != nil || created || target == nil {
				t.Fatalf("expected one settled notice, created=%v err=%v", created, err)
			}
			f.requireStoppedRecovery(t, svc, target, "Automatic recovery stopped")
		})
	}
}

func TestPendingLegacySubscriptionFailureStopsRecovery(t *testing.T) {
	ctx := t.Context()
	f, svc := seedDelegatedFailureFixture(t)
	id := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, _, err := svc.ensureDelegatedFailureRecoveryComment(ctx, id)
	if err != nil || target == nil {
		t.Fatal(err)
	}
	dbfx.New(f.pool, f.workspaceID, f.userID).Exec(t, `UPDATE agent_task_queue SET failure_reason='agent_error.unknown', error=$2 WHERE id=$1`, id, "You've hit your 5-hour limit")
	if err := svc.DispatchDelegatedFailureRecoveryComment(ctx, target.comment, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	count, err := svc.Queries.CountDelegatedFailureRecoveryTasks(ctx, id)
	if err != nil || count != 0 || !f.settled(t, target.comment.ID) {
		t.Fatalf("recoveries=%d err=%v", count, err)
	}
}

func TestProviderRefusalDoesNotWakeCoordinator(t *testing.T) {
	for _, reason := range []string{"agent_error.provider_auth_or_access", "agent_error.provider_capacity_or_rate_limit", "agent_error.provider_quota_limit"} {
		t.Run(reason, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			ctx := t.Context()
			id := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			dbfx.New(f.pool, f.workspaceID, f.userID).Exec(t, `UPDATE agent_task_queue SET failure_reason=$2 WHERE id=$1`, id, reason)
			target, _, err := svc.ensureDelegatedFailureRecoveryComment(ctx, id)
			if err != nil || target == nil {
				t.Fatal(err)
			}
			if active, err := svc.Queries.TaskHasActiveDelegatedRecovery(ctx, id); err != nil || active {
				t.Fatalf("failure alert suppressed: active=%v err=%v", active, err)
			}
			if err := svc.DispatchDelegatedFailureRecoveryComment(ctx, target.comment, pgtype.UUID{}); err != nil {
				t.Fatal(err)
			}
			f.requireStoppedRecovery(t, svc, target, "Automatic recovery stopped")
		})
	}
}
