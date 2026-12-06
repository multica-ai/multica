package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestDeleteIssueRemovesWorkflowEntry(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	if dbfx.Count(t, `SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'public.issue_workflow_entry'::regclass AND contype = 'f'`) != 0 {
		t.Fatal("workflow entries must be cleaned up without foreign keys")
	}
	for _, mode := range []string{"single", "batch"} {
		t.Run(mode, func(t *testing.T) {
			deleted := issueWithWorkflowEntry(t, testWorkspaceID)
			kept := issueWithWorkflowEntry(t, testWorkspaceID)

			if mode == "single" {
				req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+deleted, nil), "id", deleted)
				testutil.Call(t, testHandler.DeleteIssue, req).Want(http.StatusNoContent)
			} else {
				req := newRequest(http.MethodPost, "/api/issues/batch-delete", map[string]any{"issue_ids": []string{deleted}})
				testutil.Call(t, testHandler.BatchDeleteIssues, req).Want(http.StatusOK)
			}
			assertWorkflowEntryCount(t, deleted, 0)
			assertWorkflowEntryCount(t, kept, 1)
		})
	}
}

func TestDeleteWorkspaceRemovesWorkflowEntries(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	workspaceID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Workflow entry teardown",
		"slug": testutil.Raw("'workflow-entry-teardown-' || gen_random_uuid()"),
	})
	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id": workspaceID, "user_id": testUserID, "role": "owner",
	})
	first := issueWithWorkflowEntry(t, workspaceID)
	second := issueWithWorkflowEntry(t, workspaceID)
	kept := issueWithWorkflowEntry(t, testWorkspaceID)

	req := withURLParam(newRequest(http.MethodDelete, "/api/workspaces/"+workspaceID, nil), "id", workspaceID)
	testutil.Call(t, testHandler.DeleteWorkspace, req).Want(http.StatusNoContent)
	assertWorkflowEntryCount(t, first, 0)
	assertWorkflowEntryCount(t, second, 0)
	assertWorkflowEntryCount(t, kept, 1)
}

func issueWithWorkflowEntry(t *testing.T, workspaceID string) string {
	t.Helper()
	if testPool == nil {
		t.Skip("database not available")
	}
	id := dbfx.Issue(t, "Workflow entry", testutil.Cols{"workspace_id": workspaceID})
	dbfx.Cleanup(t, `DELETE FROM issue_workflow_entry WHERE issue_id = $1`, id)
	dbfx.Exec(t, `UPDATE issue SET status = 'in_progress', revision = revision + 1 WHERE id = $1`, id)
	assertWorkflowEntryCount(t, id, 1)
	return id
}

func assertWorkflowEntryCount(t *testing.T, issueID string, want int) {
	t.Helper()
	if got := dbfx.Count(t, `SELECT count(*) FROM issue_workflow_entry WHERE issue_id = $1`, issueID); got != want {
		t.Fatalf("issue %s has %d workflow entries, want %d", issueID, got, want)
	}
}
