package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// The timeline must classify handoffs from the narrow task projection, not
// load full task rows. Record the SQL the request runs so reverting
// ListTimeline to ListTasksByIssue fails here.
func TestListTimelineReadsHandoffProjection(t *testing.T) {
	h, recorder := newRecordingSearchHandler(t)
	issueID := createIssueForTimeline(t, "timeline reads handoff projection")

	recorder.reset()
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/timeline", nil), "id", issueID)
	testutil.Call(t, h.ListTimeline, req).Want(http.StatusOK)

	if got := recorder.count("-- name: ListIssueHandoffTasks :many"); got != 1 {
		t.Fatalf("ListIssueHandoffTasks queries = %d, want 1", got)
	}
	if got := recorder.count("-- name: ListTasksByIssue :many"); got != 0 {
		t.Fatalf("ListTasksByIssue queries = %d, want 0", got)
	}
}
