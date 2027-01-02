package handler

import (
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
)

func TestPRAutoComplete_OpenBlocker(t *testing.T) {
	const secret, inst = "blocked-merge", 8758004
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)
	issue := prAutoCompleteTestIssue(t, "Blocked merge", inst)
	blocker := blockerTestIssue(t, map[string]any{"status": "todo"})
	updateIssueForTest(t, issue.ID, map[string]any{"blocked_by": []string{blocker.ID}}).Want(http.StatusOK)

	for _, event := range []string{"opened", "merged"} {
		firePRWebhook(t, secret, inst, 1, issue.Identifier, "", "fix/one", event)
		got := prAutoCompleteStateForTest(t, issue.ID)
		if got.State != prAutoCompleteNone || got.IssueDisabled || !got.WorkspaceEnabled || got.TargetStatus != "done" {
			t.Errorf("%s: unexpected merge hint or settings: %+v", event, got)
		}
	}
	if got := issueStatusForTest(t, issue.ID); got != "in_progress" {
		t.Fatalf("blocked merge moved issue to %s", got)
	}

	// Releasing a blocker isn't a PR event. The next merge can complete the issue.
	closed := createTestCustomStatus(t, "withdrawn", "closed")
	updateIssueForTest(t, blocker.ID, map[string]any{"status": closed.Key}).Want(http.StatusOK)
	if got := issueStatusForTest(t, issue.ID); got != "in_progress" {
		t.Fatalf("release replayed a merge: %s", got)
	}
	firePRWebhook(t, secret, inst, 2, issue.Identifier, "", "fix/two", "merged")
	if got := issueStatusForTest(t, issue.ID); got != "done" {
		t.Fatalf("merge after release: got %s, want done", got)
	}
}

func TestPRAutoComplete_StageBlocker(t *testing.T) {
	done := createTestCustomStatus(t, "shipped", "done")
	parent := blockerTestIssue(t, map[string]any{"status": "in_progress"})
	earlier := blockerTestIssue(t, map[string]any{"parent_issue_id": parent.ID, "stage": 1, "status": "todo"})
	for _, status := range []string{"cancelled", "done"} {
		blockerTestIssue(t, map[string]any{"parent_issue_id": parent.ID, "stage": 1, "status": status})
	}
	later := blockerTestIssue(t, map[string]any{"parent_issue_id": parent.ID, "stage": 2, "status": "in_progress"})
	linkMergedGitHubPRForTest(t, later.ID, "stage")
	move := func(target, want string) {
		t.Helper()
		setWorkspacePRMergeStatusForTest(t, target)
		testHandler.maybeAutoCompleteIssue(t.Context(), parseUUID(testWorkspaceID), parseUUID(later.ID), nil)
		if got := issueStatusForTest(t, later.ID); got != want {
			t.Fatalf("target %s: got %s, want %s", target, got, want)
		}
	}
	move(done.Key, "in_progress")
	move("in_review", "in_review")
	updateIssueForTest(t, earlier.ID, map[string]any{"status": done.Key}).Want(http.StatusOK)
	move(done.Key, done.Key)
}

func TestPRAutoComplete_BlockerAddedDuringCompletion(t *testing.T) {
	ctx := t.Context()
	done := createTestCustomStatus(t, "delivered", "done")
	setWorkspacePRMergeStatusForTest(t, done.Key)
	issue := blockerTestIssue(t, map[string]any{"status": "in_progress"})
	blocker := blockerTestIssue(t, map[string]any{"status": "todo"})
	linkMergedGitHubPRForTest(t, issue.ID, "late-blocker")
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	agent := dbfx.Agent(t, "merge wakeup", testRuntimeID)
	wakeup, err := svc.Create(ctx, parseUUID(issue.ID), parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{
		AgentID: agent, Kind: "at", AfterSeconds: 600, Instruction: "check",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Commit the edge after the decision, just before the status transaction.
	original := testHandler.TxStarter
	t.Cleanup(func() { testHandler.TxStarter = original })
	var revision int64
	testHandler.TxStarter = hookedTxStarter{base: original, hook: func() error {
		testHandler.TxStarter = original
		updateIssueForTest(t, issue.ID, map[string]any{"blocked_by": []string{blocker.ID}}).Want(http.StatusOK)
		dbfx.QueryRow(t, "SELECT revision FROM issue WHERE id=$1", issue.ID).Scan(&revision)
		return nil
	}}
	testHandler.maybeAutoCompleteIssue(ctx, parseUUID(testWorkspaceID), parseUUID(issue.ID), nil)
	got, err := testHandler.Queries.GetIssue(ctx, parseUUID(issue.ID))
	if err != nil {
		t.Fatal(err)
	}
	if revision == 0 || got.Status != "in_progress" || got.Revision != revision {
		t.Errorf("after blocker: status=%s revision=%d, want in_progress revision=%d", got.Status, got.Revision, revision)
	}
	if dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE id=$1 AND enabled", wakeup.ID) != 1 {
		t.Error("blocked merge disabled the wakeup")
	}
}
