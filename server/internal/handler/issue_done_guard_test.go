package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func enableIssueDonePRGuard(t *testing.T) {
	t.Helper()
	old := testHandler.cfg.IssueDonePRGuard
	testHandler.cfg.IssueDonePRGuard = true
	t.Cleanup(func() { testHandler.cfg.IssueDonePRGuard = old })
}

func linkDoneGuardPR(t *testing.T, issue string, number int32, state string) {
	t.Helper()
	id := seedMirroredPR(t, testWorkspaceID, 1, "acme", "done-guard", number, state)
	_, err := testHandler.Queries.LinkIssueToPullRequest(t.Context(), db.LinkIssueToPullRequestParams{
		IssueID: parseUUID(issue), PullRequestID: parseUUID(id),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIssueDonePRGuard(t *testing.T) {
	enableIssueDonePRGuard(t)
	issue := dbfx.Issue(t, "pending delivery")
	dbfx.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", issue)
	linkDoneGuardPR(t, issue, 11, "open")
	linkDoneGuardPR(t, issue, 12, "draft")
	linkDoneGuardPR(t, issue, 13, "merged")
	for _, body := range []map[string]any{
		{"status": "done"},
		{"status": "done", "description": "must roll back", "pr_not_needed_reason": " \t "},
	} {
		resp := updateIssueForTest(t, issue, body).Want(http.StatusConflict).Map()
		msg, _ := resp["error"].(string)
		if resp["code"] != "open_pull_requests" || !strings.Contains(msg, "#11") || !strings.Contains(msg, "#12") ||
			strings.Contains(msg, "#13") || !strings.Contains(msg, "pr_not_needed_reason") {
			t.Fatalf("unexpected refusal: %v", resp)
		}
	}
	if dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='todo' AND description IS NULL", issue) != 1 {
		t.Fatal("refused update changed the issue")
	}

	body := map[string]any{"status": "done", "pr_not_needed_reason": "  superseded by release  ", "expected_revision": 9999}
	updateIssueForTest(t, issue, body).Want(http.StatusConflict)
	if dbfx.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='pr_not_needed'", issue) != 0 {
		t.Fatal("failed write left an override activity")
	}
	delete(body, "expected_revision")
	var updated IssueResponse
	updateIssueForTest(t, issue, body).Want(http.StatusOK).JSON(&updated)
	if updated.Status != "done" {
		t.Fatalf("override left issue in %q", updated.Status)
	}
	updateIssueForTest(t, issue, map[string]any{"status": "done", "title": "already done"}).Want(http.StatusOK)
	if dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='pr_not_needed'
		AND actor_id=$2 AND details->>'pr_not_needed_reason'='superseded by release'
		AND details->>'from'='todo' AND details->>'to'='done'`, issue, testUserID) != 1 {
		t.Fatal("missing or repeated override activity")
	}
	updateIssueForTest(t, issue, map[string]any{"status": "todo"}).Want(http.StatusOK)
	updateIssueForTest(t, issue, map[string]any{"status": "done"}).Want(http.StatusConflict)
}

func TestIssueDonePRGuardAllowsCompletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		states  []string
	}{
		{"disabled", false, []string{"open"}},
		{"unlinked", true, nil},
		{"resolved", true, []string{"merged", "closed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enabled {
				enableIssueDonePRGuard(t)
			}
			issue := dbfx.Issue(t, tc.name)
			for i, state := range tc.states {
				linkDoneGuardPR(t, issue, int32(i+1), state)
			}
			var updated IssueResponse
			updateIssueForTest(t, issue, map[string]any{"status": "done"}).Want(http.StatusOK).JSON(&updated)
			if updated.Status != "done" {
				t.Fatalf("got status %q", updated.Status)
			}
		})
	}
}

func TestIssueDonePRGuardBatch(t *testing.T) {
	enableIssueDonePRGuard(t)
	createTestCustomStatus(t, "delivered_guard", "done")
	issue := dbfx.Issue(t, "pending delivery")
	linkDoneGuardPR(t, issue, 42, "open")
	dbfx.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", issue)
	for _, dryRun := range []bool{true, false} {
		code, resp, raw := batchUpdate(t, map[string]any{
			"issue_ids": []string{issue}, "updates": map[string]any{"status": "delivered_guard"},
			"labels": map[string]bool{"clear": true}, "dry_run": dryRun,
		})
		if code != http.StatusOK || resp.Updated != 0 || resultFor(t, resp, issue).Code != "open_pull_requests" {
			t.Fatalf("batch refusal: %d %s", code, raw)
		}
		code, resp, raw = batchUpdate(t, map[string]any{
			"issue_ids": []string{issue}, "dry_run": dryRun,
			"updates": map[string]any{"status": "delivered_guard", "pr_not_needed_reason": "shipped separately"},
		})
		want := batchOutcomeUpdated
		if dryRun {
			want = batchOutcomeWouldUpdate
		}
		if code != http.StatusOK || resultFor(t, resp, issue).Outcome != want {
			t.Fatalf("batch override: %d %s", code, raw)
		}
		if dryRun && dbfx.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1", issue) != 0 {
			t.Fatal("dry run recorded an override")
		}
	}
}

func TestIssueDonePRGuardWorkflowRemap(t *testing.T) {
	enableIssueDonePRGuard(t)
	seedTestCatalog(t)
	resetDefaultWorkflow(t)
	project := createWorkflowTestProject(t, "Guarded workflow switch")
	issue := dbfx.Issue(t, "pending review", testutil.Cols{"project_id": project, "status": "in_review"})
	linkDoneGuardPR(t, issue, 22, "open")
	wf := createTestWorkflow(t, "Guarded switch "+workflowTestSuffix())
	setProjectWorkflow(t, project, map[string]any{
		"workflow_id": wf.ID, "status_mapping": map[string]string{"in_review": "done"},
	}).Want(http.StatusConflict)
	if dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='in_review'", issue) != 1 {
		t.Fatal("refused workflow change moved the issue")
	}
}
