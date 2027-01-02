package handler

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestConditionalStatusDoesNotReopenCompletedIssue(t *testing.T) {
	issueID := dbfx.Issue(t, "status from an earlier read", testutil.Cols{
		"status": "blocked", "revision": 7,
	})
	// A server-side write completed the issue after the caller read revision 7.
	dbfx.Exec(t, "UPDATE issue SET status = 'done', revision = revision + 1 WHERE id = $1", issueID)
	update := func(revision int64) *testutil.Response {
		req := withURLParam(newRequest(http.MethodPut,
			fmt.Sprintf("/api/issues/%s/conditional?expected_revision=%d", issueID, revision),
			map[string]any{"status": "in_review", "expected_revision": revision}), "id", issueID)
		return testutil.Call(t, testHandler.UpdateIssue, req)
	}
	var conflict struct {
		Code             string `json:"code"`
		ExpectedRevision int64  `json:"expected_revision"`
		ActualRevision   int64  `json:"actual_revision"`
	}
	update(7).Want(http.StatusConflict).JSON(&conflict)
	if conflict.Code != "revision_conflict" || conflict.ExpectedRevision != 7 || conflict.ActualRevision != 8 {
		t.Fatalf("stale status conflict = %+v", conflict)
	}
	var status string
	var revision int64
	dbfx.QueryRow(t, "SELECT status, revision FROM issue WHERE id = $1", issueID).Scan(&status, &revision)
	if status != "done" || revision != 8 {
		t.Fatalf("stale status overwrote completion: status=%s revision=%d", status, revision)
	}
	// A caller that has read the new revision can still intentionally reopen it.
	update(8).Want(http.StatusOK)
	dbfx.QueryRow(t, "SELECT status, revision FROM issue WHERE id = $1", issueID).Scan(&status, &revision)
	if status != "in_review" || revision != 9 {
		t.Fatalf("fresh status change = %s revision=%d", status, revision)
	}
}
