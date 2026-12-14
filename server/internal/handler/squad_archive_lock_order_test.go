package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// squadArchiveFixture is a squad that owns one issue and one autopilot.
type squadArchiveFixture struct {
	LeaderID, SquadID, IssueID, AutopilotID string
}

func newSquadArchiveFixture(t *testing.T, name string) squadArchiveFixture {
	t.Helper()
	seedTestCatalog(t)
	fx := squadArchiveFixture{LeaderID: seededReadyAgentID(t)}
	fx.SquadID = dbfx.Squad(t, name, fx.LeaderID)
	fx.IssueID = dbfx.Issue(t, name+" issue", testutil.Cols{"assignee_type": "squad", "assignee_id": fx.SquadID})
	fx.AutopilotID = insertListTestAutopilot(t, fx.LeaderID, name+" autopilot")
	dbfx.Exec(t, "UPDATE autopilot SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1", fx.AutopilotID, fx.SquadID)
	return fx
}

// beginLockHolder opens a transaction standing in for a concurrent request and
// returns it with its backend pid. It is rolled back at cleanup if the test
// did not finish it.
func beginLockHolder(t *testing.T) (pgx.Tx, int) {
	t.Helper()
	tx, err := testPool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback(context.Background()) })
	var pid int
	if err := tx.QueryRow(context.Background(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return tx, pid
}

// startDeleteSquad runs DeleteSquad off the test goroutine and reports its
// status code.
func startDeleteSquad(squadID string) <-chan int {
	done := make(chan int, 1)
	req := squadScopeReq(testUserID, http.MethodDelete, "/api/squads", nil, map[string]string{"id": squadID})
	go func() {
		w := httptest.NewRecorder()
		testHandler.DeleteSquad(w, req)
		done <- w.Code
	}()
	return done
}

func waitDeleteSquad(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(15 * time.Second):
		t.Fatal("DeleteSquad did not finish")
		return 0
	}
}

// lockWithinTimeout takes a row lock in the holder transaction, failing the
// test instead of hanging when the archive already holds that row.
func lockWithinTimeout(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '3s'"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v; the archive took this row before the lock the holder owns", sql, err)
	}
}

// An autopilot save holds the squad FOR SHARE and then locks the autopilot.
// The archive must wait on the squad before it touches the autopilot, or the
// two wait on each other.
func TestDeleteSquadWaitsOnSquadBeforeTouchingAutopilots(t *testing.T) {
	fx := newSquadArchiveFixture(t, "Archive vs autopilot save")
	ctx := context.Background()

	holder, holderPID := beginLockHolder(t)
	if _, err := holder.Exec(ctx, "SELECT 1 FROM squad WHERE id = $1 FOR SHARE", fx.SquadID); err != nil {
		t.Fatal(err)
	}
	done := startDeleteSquad(fx.SquadID)
	if !waitForWaiterBlockedBy(t, holderPID, 10*time.Second) {
		t.Fatal("DeleteSquad never waited on the squad lock")
	}
	lockWithinTimeout(t, holder, "SELECT 1 FROM autopilot WHERE id = $1 FOR UPDATE", fx.AutopilotID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := waitDeleteSquad(t, done); code != http.StatusNoContent {
		t.Fatalf("DeleteSquad = %d, want 204", code)
	}
	var kind, id string
	if err := testPool.QueryRow(ctx, "SELECT assignee_type, assignee_id::text FROM autopilot WHERE id = $1", fx.AutopilotID).Scan(&kind, &id); err != nil || kind != "agent" || id != fx.LeaderID {
		t.Fatalf("autopilot assignee = %s %s, error = %v; want leader %s", kind, id, err, fx.LeaderID)
	}
}

// A leader change that commits while the archive waits decides who inherits
// the squad's work.
func TestDeleteSquadTransfersToTheLeaderCurrentAtCommit(t *testing.T) {
	fx := newSquadArchiveFixture(t, "Archive vs leader change")
	ctx := context.Background()
	var runtimeID string
	if err := testPool.QueryRow(ctx, "SELECT runtime_id::text FROM agent WHERE id = $1", fx.LeaderID).Scan(&runtimeID); err != nil {
		t.Fatal(err)
	}
	newLeaderID := dbfx.Agent(t, "Archive vs leader change new leader", runtimeID)

	holder, holderPID := beginLockHolder(t)
	if _, err := holder.Exec(ctx, "UPDATE squad SET leader_id = $2 WHERE id = $1", fx.SquadID, newLeaderID); err != nil {
		t.Fatal(err)
	}
	done := startDeleteSquad(fx.SquadID)
	if !waitForWaiterBlockedBy(t, holderPID, 10*time.Second) {
		t.Fatal("DeleteSquad never waited on the squad lock")
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := waitDeleteSquad(t, done); code != http.StatusNoContent {
		t.Fatalf("DeleteSquad = %d, want 204", code)
	}
	if _, kind, id := issueStatusAndAssignee(t, fx.IssueID); kind != "agent" || id != newLeaderID {
		t.Fatalf("issue assignee = %s %s; want new leader %s", kind, id, newLeaderID)
	}
	var kind, id string
	if err := testPool.QueryRow(ctx, "SELECT assignee_type, assignee_id::text FROM autopilot WHERE id = $1", fx.AutopilotID).Scan(&kind, &id); err != nil || kind != "agent" || id != newLeaderID {
		t.Fatalf("autopilot assignee = %s %s, error = %v; want new leader %s", kind, id, err, newLeaderID)
	}
}

// A workflow edit holds the status catalog exclusively, rewrites the workflow,
// and then migrates its issues. The archive must wait on the catalog before it
// touches an issue, or it holds the issue the edit needs while waiting on the
// workflow the edit holds.
func TestDeleteSquadWaitsOnStatusCatalogBeforeTouchingIssues(t *testing.T) {
	fx := newSquadArchiveFixture(t, "Archive vs workflow edit")
	ctx := context.Background()
	wf := createTestWorkflow(t, "Archive vs workflow edit "+workflowTestSuffix(), "in_progress")
	setWorkflowHandoff(t, wf.ID, "in_progress", map[string]any{
		"handler": map[string]any{"type": "squad", "id": fx.SquadID},
	}).Want(http.StatusOK)

	holder, holderPID := beginLockHolder(t)
	if err := testHandler.Queries.WithTx(holder).LockIssueStatusCatalog(ctx, parseUUID(testWorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, "SELECT 1 FROM issue_workflow WHERE id = $1 FOR UPDATE", wf.ID); err != nil {
		t.Fatal(err)
	}
	done := startDeleteSquad(fx.SquadID)
	if !waitForWaiterBlockedBy(t, holderPID, 10*time.Second) {
		t.Fatal("DeleteSquad never waited on the workflow edit")
	}
	lockWithinTimeout(t, holder, "SELECT 1 FROM issue WHERE id = $1 FOR UPDATE", fx.IssueID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := waitDeleteSquad(t, done); code != http.StatusNoContent {
		t.Fatalf("DeleteSquad = %d, want 204", code)
	}
	row, err := testHandler.Queries.GetIssueWorkflow(ctx, db.GetIssueWorkflowParams{ID: parseUUID(wf.ID), WorkspaceID: parseUUID(testWorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
	def, err := issueworkflow.Decode(row)
	if err != nil {
		t.Fatal(err)
	}
	if step, _ := def.Step("in_progress"); step.Handler != (issueworkflow.Handler{Type: issueworkflow.HandlerAgent, ID: fx.LeaderID}) {
		t.Fatalf("in_progress step = %+v; want leader %s", step, fx.LeaderID)
	}
}
