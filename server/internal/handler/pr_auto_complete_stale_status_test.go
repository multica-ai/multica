package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A run that started before PR auto-complete moved the issue must not undo that
// completion with its stale status write. A run started after the move, a
// non-status edit by the old run, and a member write remain allowed.
func TestAgentStatusWriteRefusedAfterPRAutoCompleteMovedIssue(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	const secret = "pr-automation-stale-status-secret"
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)
	const installationID int64 = 30264991
	issue := prAutoCompleteTestIssue(t, "stale run after PR auto-complete", installationID)
	agentID := dbfx.Agent(t, "stale status agent "+t.Name(), testRuntimeID)
	staleTask := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":   issue.ID,
		"runtime_id": testRuntimeID,
		"status":     "running",
		"started_at": testutil.Raw("now() - interval '2 minutes'"),
	})

	firePRWebhook(t, secret, installationID, 1, "Closes "+issue.Identifier, "", "fix/stale", "opened")
	firePRWebhook(t, secret, installationID, 1, "Closes "+issue.Identifier, "", "fix/stale", "merged")
	if got := issueStatusForTest(t, issue.ID); got != "done" {
		t.Fatalf("after merge status = %q, want done", got)
	}
	// Handler tests do not run cmd/server's activity listener. Record the
	// status_changed row the listener writes for the pr_automation event.
	dbfx.Insert(t, "activity_log", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issue.ID,
		"actor_type":   "system",
		"action":       "status_changed",
		"details":      `{"from":"in_progress","to":"done","source":"pr_automation"}`,
		"created_at":   time.Now().UTC(),
	})

	body := agentUpdateIssue(t, issue.ID, agentID, staleTask, map[string]any{"status": "in_review"}).
		Want(http.StatusConflict).Map()
	if body["code"] != "status_moved_by_pr_automation" || body["current_status"] != "done" {
		t.Fatalf("refusal = %v", body)
	}
	if got := issueStatusForTest(t, issue.ID); got != "done" {
		t.Fatalf("stale status write moved issue to %q, want done", got)
	}

	// Non-status edits from the same stale run still apply.
	agentUpdateIssue(t, issue.ID, agentID, staleTask, map[string]any{"title": "stale run title edit"}).
		Want(http.StatusOK)
	if got := issueStatusForTest(t, issue.ID); got != "done" {
		t.Fatalf("title edit changed status to %q, want done", got)
	}

	// A run started after the auto-complete move may still update the status.
	freshTask := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":   issue.ID,
		"runtime_id": testRuntimeID,
		"status":     "running",
		"started_at": testutil.Raw("now() + interval '1 second'"),
	})
	agentUpdateIssue(t, issue.ID, agentID, freshTask, map[string]any{"status": "in_review"}).
		Want(http.StatusOK)
	if got := issueStatusForTest(t, issue.ID); got != "in_review" {
		t.Fatalf("fresh run status = %q, want in_review", got)
	}

	// A member is never blocked by the stale-run guard.
	updateIssueForTest(t, issue.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
	updateIssueForTest(t, issue.ID, map[string]any{"status": "todo"}).Want(http.StatusOK)
	if _, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(issue.ID)); err != nil {
		t.Fatalf("reload issue: %v", err)
	}
}
