package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestShutdownRetryUsesExistingBudgetAndSessionPolicy(t *testing.T) {
	for _, tc := range []struct {
		reason       string
		attempt, max int32
		want         bool
	}{
		{"runtime_recovery", 1, 2, true},
		{"runtime_recovery", 2, 2, false},
		{"runtime_recovery", 1, 1, false},
		{"cancelled", 1, 2, false},
	} {
		task := db.AgentTaskQueue{Attempt: tc.attempt, MaxAttempts: tc.max, IssueID: pgtype.UUID{Valid: true}}
		if got := retryEligible(tc.reason, task); got != tc.want {
			t.Errorf("retryEligible(%s, %d/%d) = %v, want %v", tc.reason, tc.attempt, tc.max, got, tc.want)
		}
		if ceiling := retryAttemptCeiling(tc.reason, tc.max); ceiling != tc.max {
			t.Errorf("%s widened budget to %d", tc.reason, ceiling)
		}
	}
	if resumeUnsafeFailureReason("runtime_recovery") {
		t.Fatal("shutdown must preserve the resumable session")
	}
}

// blockedIssueRun is a run on a staged sub-issue whose earlier stage is still
// open, so the issue has an unfinished blocker.
type blockedIssueRun struct {
	principalFixture
	issue   db.Issue
	agent   pgtype.UUID
	comment pgtype.UUID
}

func newBlockedIssueRun(t *testing.T) blockedIssueRun {
	t.Helper()
	ctx := t.Context()
	f, owner := newPrincipalFixture(t)
	agentID := f.privateAgentOwnedBy(t, owner, "blocked-retry")
	if err := f.q.SeedIssueStatusEntries(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	parentIssue := f.Issue(t, "Build")
	f.Issue(t, "Prerequisite", testutil.Cols{"parent_issue_id": parentIssue, "stage": 1, "status": "in_progress"})
	issueID := f.Issue(t, "Interrupted build", testutil.Cols{
		"parent_issue_id": parentIssue, "stage": 2, "status": "in_progress",
		"assignee_type": "agent", "assignee_id": agentID,
	})
	comment := f.Comment(t, issueID, "[@Builder](mention://agent/"+agentID+") Start this build now.")
	issue, err := f.q.GetIssue(ctx, parseTestUUID(t, issueID))
	if err != nil {
		t.Fatal(err)
	}
	admission, err := f.q.GetIssueRunAdmission(ctx, issue.ID)
	if err != nil || !admission.Blocked || admission.TriageState.Valid {
		t.Fatalf("want an open stage dependency and no triage, got %+v, err=%v", admission, err)
	}
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue.ID)
	f.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue.ID)
	return blockedIssueRun{principalFixture: f, issue: issue, agent: parseTestUUID(t, agentID), comment: parseTestUUID(t, comment)}
}

func (f blockedIssueRun) start(t *testing.T, task pgtype.UUID) {
	t.Helper()
	f.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", task)
}

func (f blockedIssueRun) runs(t *testing.T) []db.AgentTaskQueue {
	t.Helper()
	runs, err := f.q.ListTasksByIssue(t.Context(), f.issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

// retryPaths are the two ways an interrupted run reaches its automatic retry.
var retryPaths = map[string]func(t *testing.T, f blockedIssueRun, task pgtype.UUID){
	"daemon reports the failure": func(t *testing.T, f blockedIssueRun, task pgtype.UUID) {
		t.Helper()
		if _, err := f.svc.TaskSvc.FailTask(t.Context(), task, "daemon shut down while task was in flight", "", "", "", "runtime_recovery", false, "", ""); err != nil {
			t.Fatalf("report shutdown: %v", err)
		}
	},
	"sweeper times the run out": func(t *testing.T, f blockedIssueRun, task pgtype.UUID) {
		t.Helper()
		f.Exec(t, "UPDATE agent_task_queue SET status='failed', failure_reason='timeout', completed_at=now() WHERE id=$1", task)
		parent, err := f.q.GetAgentTask(t.Context(), task)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.TaskSvc.MaybeRetryFailedTask(t.Context(), parent); err != nil {
			t.Fatalf("sweeper retry: %v", err)
		}
	},
}

// Blockers hold assignment-driven starts, not comments, so a comment run that
// was admitted past them is retried past them, whatever interrupted it.
func TestCommentRunRetriesWhileBlocked(t *testing.T) {
	origins := map[string]RunOrigin{"mention": OriginNamed, "assignee comment": OriginCommentAssignee}
	for pathName, interrupt := range retryPaths {
		for originName, origin := range origins {
			t.Run(pathName+"/"+originName, func(t *testing.T) {
				f := newBlockedIssueRun(t)
				parent, err := f.svc.TaskSvc.EnqueueTaskForMention(t.Context(), f.issue, f.agent, f.comment, origin)
				if err != nil {
					t.Fatalf("enqueue comment run: %v", err)
				}
				f.start(t, parent.ID)
				interrupt(t, f, parent.ID)

				runs := f.runs(t)
				if len(runs) != 2 {
					t.Fatalf("issue has %d runs after the interruption, want the failed run and its retry", len(runs))
				}
				retry, failed := runs[0], runs[1]
				if failed.ID != parent.ID || failed.Status != "failed" {
					t.Fatalf("original run = %v %s, want %v failed", failed.ID, failed.Status, parent.ID)
				}
				if retry.Status != "queued" || retry.Attempt != 2 || retry.MaxAttempts != 2 ||
					retry.RetryOfTaskID != parent.ID || retry.AgentID != f.agent || retry.TriggerCommentID != f.comment {
					t.Fatalf("unexpected retry: status=%s attempt=%d/%d retry_of=%v agent=%v trigger=%v",
						retry.Status, retry.Attempt, retry.MaxAttempts, retry.RetryOfTaskID, retry.AgentID, retry.TriggerCommentID)
				}

				// A second interruption uses up the original attempt budget.
				f.start(t, retry.ID)
				interrupt(t, f, retry.ID)
				if n := len(f.runs(t)); n != 2 {
					t.Fatalf("issue has %d runs after a second interruption, want 2", n)
				}
			})
		}
	}
}

// Reporting the same shutdown twice must not queue a second retry.
func TestRepeatedShutdownReportQueuesOneRetryWhileBlocked(t *testing.T) {
	f := newBlockedIssueRun(t)
	parent, err := f.svc.TaskSvc.EnqueueTaskForMention(t.Context(), f.issue, f.agent, f.comment, OriginNamed)
	if err != nil {
		t.Fatalf("enqueue named mention: %v", err)
	}
	f.start(t, parent.ID)
	report := retryPaths["daemon reports the failure"]
	report(t, f, parent.ID)
	report(t, f, parent.ID)
	if n := len(f.runs(t)); n != 2 {
		t.Fatalf("issue has %d runs after a repeated report, want 2", n)
	}
}

// The other side of the door: an assignment run still waits for the blockers,
// and Triage still refuses every automatic retry, comment runs included.
func TestInterruptedRunIsNotRetried(t *testing.T) {
	for pathName, interrupt := range retryPaths {
		t.Run(pathName+"/assignment run while blocked", func(t *testing.T) {
			f := newBlockedIssueRun(t)
			// No trigger comment, so this row is what an assignment admitted
			// before the blocker appeared leaves behind.
			run, err := f.svc.TaskSvc.EnqueueTaskForMention(t.Context(), f.issue, f.agent, pgtype.UUID{}, OriginNamed)
			if err != nil {
				t.Fatalf("enqueue run without a comment: %v", err)
			}
			f.start(t, run.ID)
			interrupt(t, f, run.ID)
			if runs := f.runs(t); len(runs) != 1 || runs[0].Status != "failed" {
				t.Fatalf("issue has %d runs, want only the failed one", len(runs))
			}
		})
		t.Run(pathName+"/comment run in triage", func(t *testing.T) {
			f := newBlockedIssueRun(t)
			parent, err := f.svc.TaskSvc.EnqueueTaskForMention(t.Context(), f.issue, f.agent, f.comment, OriginNamed)
			if err != nil {
				t.Fatalf("enqueue named mention: %v", err)
			}
			f.start(t, parent.ID)
			f.Exec(t, "UPDATE issue SET triage_state='pending' WHERE id=$1", f.issue.ID)
			interrupt(t, f, parent.ID)
			if runs := f.runs(t); len(runs) != 1 || runs[0].Status != "failed" {
				t.Fatalf("issue has %d runs, want only the failed one", len(runs))
			}
		})
	}
}
