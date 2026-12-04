package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A replica that has not replayed a blocker edit still lists the issue as
// unblocked. The edit's own response and the issue detail, which the client
// refetches right after the edit, read primary and show the new edge.
func TestIssueListBlockersReadReplicaWhileDetailReadsPrimary(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	projectID := dbfx.Project(t, fmt.Sprintf("Replica blockers %d", time.Now().UnixNano()))
	blocker := blockerTestIssue(t, map[string]any{"status": "todo", "project_id": projectID})
	issue := blockerTestIssue(t, map[string]any{"status": "todo", "project_id": projectID})

	// A snapshot taken before the edit stands in for the lagging replica. Its
	// first statement fixes the snapshot.
	replica, err := testPool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = replica.Rollback(context.Background()) })
	if _, err := replica.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fix replica snapshot: %v", err)
	}

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	blockedByEdge := func(resp IssueResponse) bool {
		return resp.BlockedCount == 1 && len(resp.BlockedBy) == 1 && resp.BlockedBy[0].ID == blocker.ID
	}

	var updated IssueResponse
	req := withURLParam(newRequest(http.MethodPut, "/api/issues/"+issue.ID, map[string]any{"blocked_by": []string{blocker.ID}}), "id", issue.ID)
	testutil.Call(t, h.UpdateIssue, req).Want(http.StatusOK).JSON(&updated)
	if !blockedByEdge(updated) {
		t.Fatalf("update response blockers = %d %+v, want the new edge", updated.BlockedCount, updated.BlockedBy)
	}

	var detail IssueResponse
	req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+issue.ID, nil), "id", issue.ID)
	testutil.Call(t, h.GetIssue, req).Want(http.StatusOK).JSON(&detail)
	if !blockedByEdge(detail) {
		t.Fatalf("detail blockers = %d %+v, want the new edge", detail.BlockedCount, detail.BlockedBy)
	}

	var page struct {
		Issues []IssueResponse `json:"issues"`
	}
	path := "/api/issues?workspace_id=" + testWorkspaceID + "&project_id=" + projectID
	testutil.Call(t, h.ListIssues, newRequest(http.MethodGet, path, nil)).Want(http.StatusOK).JSON(&page)
	i := slices.IndexFunc(page.Issues, func(resp IssueResponse) bool { return resp.ID == issue.ID })
	if i < 0 {
		t.Fatalf("issue %s missing from the list of %d", issue.ID, len(page.Issues))
	}
	if listed := page.Issues[i]; listed.BlockedCount != 0 || len(listed.BlockedBy) != 0 {
		t.Fatalf("listed blockers = %d %+v, want the replica's view without the edge", listed.BlockedCount, listed.BlockedBy)
	}
}
