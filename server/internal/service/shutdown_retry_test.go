package service

import (
	"testing"
	"time"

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

func TestFailTaskShutdownIssueRetry(t *testing.T) {
	ctx := t.Context()
	f, owner := newPrincipalFixture(t)
	agentID := f.privateAgentOwnedBy(t, owner, "shutdown-retry")
	agent := parseTestUUID(t, agentID)
	if err := f.q.SeedIssueStatusEntries(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	workflow := f.Insert(t, "issue_workflow", testutil.Cols{
		"workspace_id": f.WorkspaceID, "name": "Build workflow",
		"initial_status_key": "in_progress",
		"steps":              `[{"status_key":"in_progress","handler":{"type":"agent","id":"` + agentID + `"}}]`,
	})
	project := f.Project(t, "Build project", testutil.Cols{"workflow_id": workflow})
	parentIssue := f.Issue(t, "Build", testutil.Cols{"project_id": project})
	f.Issue(t, "Prerequisite", testutil.Cols{
		"project_id": project, "parent_issue_id": parentIssue, "stage": 1, "status": "in_progress",
	})
	issueID := f.Issue(t, "Interrupted build", testutil.Cols{
		"project_id": project, "parent_issue_id": parentIssue, "stage": 2, "status": "in_progress",
		"assignee_type": "agent", "assignee_id": agentID,
	})
	commentID := parseTestUUID(t, f.Comment(t, issueID, "[@Builder](mention://agent/"+agentID+") Start this build now."))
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
	svc := f.svc.TaskSvc
	parent, err := svc.EnqueueTaskForMention(ctx, issue, agent, commentID, OriginNamed)
	if err != nil {
		t.Fatalf("enqueue named mention: %v", err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", parent.ID)
	before, err := f.q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("issue runs before shutdown = %d, err=%v, want one run", len(before), err)
	}
	fail := func(task db.AgentTaskQueue) {
		t.Helper()
		if _, err := svc.FailTask(ctx, task.ID, "daemon shut down while task was in flight", "", "", "", "runtime_recovery", false, "", ""); err != nil {
			t.Fatalf("report shutdown: %v", err)
		}
	}
	fail(parent)

	runs, err := f.q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("issue runs after shutdown = %d, err=%v, want two runs", len(runs), err)
	}
	retry, failed := runs[0], runs[1]
	if failed.ID != parent.ID || failed.Status != "failed" || failed.FailureReason.String != "runtime_recovery" ||
		failed.Attempt != 1 || !failed.CompletedAt.Valid {
		t.Fatalf("original run missing or not failed, status=%s attempt=%d reason=%s", failed.Status, failed.Attempt, failed.FailureReason.String)
	}
	if retry.Status != "queued" || retry.Attempt != 2 || retry.MaxAttempts != 2 ||
		retry.ParentTaskID != parent.ID || retry.RetryOfTaskID != parent.ID ||
		retry.IssueID != issue.ID || retry.AgentID != agent || retry.TriggerCommentID != commentID {
		t.Fatalf("unexpected retry: status=%s attempt=%d/%d parent=%v retry_of=%v issue=%v agent=%v trigger=%v",
			retry.Status, retry.Attempt, retry.MaxAttempts, retry.ParentTaskID, retry.RetryOfTaskID, retry.IssueID, retry.AgentID, retry.TriggerCommentID)
	}
	delay := retry.CreatedAt.Time.Sub(failed.CompletedAt.Time)
	if !retry.CreatedAt.Valid || delay < 0 || delay > 10*time.Minute {
		t.Fatalf("retry creation delay = %s", delay)
	}
	t.Logf("ListTasksByIssue rows %d -> %d, attempt 1 failed at %s, attempt 2 queued at %s, delay=%s",
		len(before), len(runs), failed.CompletedAt.Time.UTC().Format(time.RFC3339Nano),
		retry.CreatedAt.Time.UTC().Format(time.RFC3339Nano), delay)

	fail(parent)
	f.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", retry.ID)
	fail(retry)
	runs, err = f.q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(runs) != 2 || runs[0].ID != retry.ID || runs[0].Status != "failed" {
		t.Fatalf("issue runs after duplicate report and second shutdown = %d, err=%v, want the same two failed runs", len(runs), err)
	}
	t.Logf("ListTasksByIssue rows after duplicate report and second shutdown = %d", len(runs))
}
