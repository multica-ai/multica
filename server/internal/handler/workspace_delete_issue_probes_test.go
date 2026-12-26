package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type workspaceDeleteQueryRecorder struct {
	txStarter
	issueTaskQueries int
}

func (r *workspaceDeleteQueryRecorder) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := r.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return workspaceDeleteRecordingTx{Tx: tx, recorder: r}, nil
}

type workspaceDeleteRecordingTx struct {
	pgx.Tx
	recorder *workspaceDeleteQueryRecorder
}

func (tx workspaceDeleteRecordingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.HasPrefix(sql, "-- name: ListTaskIDsByIssue") ||
		strings.HasPrefix(sql, "-- name: ListIssueOwnersWithTasks ") {
		tx.recorder.issueTaskQueries++
	}
	return tx.Tx.Query(ctx, sql, args...)
}

func TestDeleteWorkspace_BatchesEmptyIssueTaskProbes(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	f := newWorkspaceDeletePathFixture(t, "issue-probes")
	// Most issues have no tasks. Span multiple owner pages; the fixture's
	// issue-only task must still be removed, and its neighbour must survive.
	emptyIssues := 2*workspaceDeleteOwnerPageSize + 1
	if _, err := testPool.Exec(context.Background(), `
INSERT INTO issue (workspace_id, title, creator_type, creator_id, number)
SELECT $1, 'Fixture issue ' || n, 'member', $2, n + 100
FROM generate_series(1, $3::integer) AS n
`, f.victimID, testUserID, emptyIssues); err != nil {
		t.Fatal(err)
	}

	original := testHandler.TxStarter
	recorder := &workspaceDeleteQueryRecorder{txStarter: original}
	testHandler.TxStarter = recorder
	t.Cleanup(func() { testHandler.TxStarter = original })

	w := httptest.NewRecorder()
	start := time.Now()
	testHandler.DeleteWorkspace(w, withURLParam(newRequest(http.MethodDelete, fmt.Sprintf("/api/workspaces/%s", f.victimID), nil), "id", f.victimID))
	t.Logf("workspace deletion took %s with %d issue-task queries", time.Since(start), recorder.issueTaskQueries)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteWorkspace: expected 204, got %d: %s", w.Code, w.Body.String())
	}
	if rowExists(t, "agent_task_queue", f.taskViaIssue) || !rowExists(t, "agent_task_queue", f.neighbourTask) {
		t.Fatal("expected the issue-owned task to be removed and the neighbour task to survive")
	}
	// Three batched owner-page probes plus the existing paged sweep and
	// verification for the one issue that actually had a task.
	if recorder.issueTaskQueries > 6 {
		t.Errorf("used %d issue-task queries, want at most 6", recorder.issueTaskQueries)
	}
}
