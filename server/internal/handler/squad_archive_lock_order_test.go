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
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback(context.Background()) })
	var pid int
	if err := tx.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return tx, pid
}

// archiveRun is a DeleteSquad request running off the test goroutine.
type archiveRun struct {
	done chan struct{}
	code int
}

// startDeleteSquad runs DeleteSquad while holder keeps its locks. Cleanup
// releases holder before it waits for the request, so a test that stops
// early never leaves the request parked behind a lock.
func startDeleteSquad(t *testing.T, holder pgx.Tx, squadID string) *archiveRun {
	t.Helper()
	run := &archiveRun{done: make(chan struct{})}
	req := squadScopeReq(testUserID, http.MethodDelete, "/api/squads", nil, map[string]string{"id": squadID})
	go func() {
		defer close(run.done)
		w := httptest.NewRecorder()
		testHandler.DeleteSquad(w, req)
		run.code = w.Code
	}()
	t.Cleanup(func() {
		holder.Rollback(context.Background())
		<-run.done
	})
	return run
}

// waitParked returns once the archive waits on a lock held by holderPID. An
// archive that finishes first never took the lock under test. The wait is
// bounded by the test context, so `go test -timeout` limits a hang.
func (run *archiveRun) waitParked(t *testing.T, holderPID int) {
	t.Helper()
	for {
		select {
		case <-run.done:
			t.Fatalf("DeleteSquad finished with %d without waiting on the concurrent transaction", run.code)
		case <-t.Context().Done():
			t.Fatal("test context ended before DeleteSquad waited")
		default:
		}
		var waiting int
		if err := testPool.QueryRow(t.Context(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
			  AND state = 'active'
			  AND wait_event_type = 'Lock'
			  AND wait_event IN ('transactionid', 'tuple', 'advisory')
			  AND $1::int = ANY(pg_blocking_pids(pid))
		`, holderPID).Scan(&waiting); err != nil {
			t.Fatalf("probe waiters blocked by pid %d: %v", holderPID, err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (run *archiveRun) wait(t *testing.T) int {
	t.Helper()
	select {
	case <-run.done:
		return run.code
	case <-t.Context().Done():
		t.Fatal("test context ended before DeleteSquad finished")
		return 0
	}
}

// lockInHolder takes a row lock in the holder transaction. If the archive
// already holds that row while waiting on the holder, PostgreSQL reports a
// deadlock and aborts one side.
func lockInHolder(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v; the archive took this row before the lock the holder owns", sql, err)
	}
}

// An autopilot save holds the squad FOR SHARE and then locks the autopilot.
// The archive must wait on the squad before it touches the autopilot, or the
// two wait on each other.
func TestDeleteSquadWaitsOnSquadBeforeTouchingAutopilots(t *testing.T) {
	fx := newSquadArchiveFixture(t, "Archive vs autopilot save")
	ctx := t.Context()

	holder, holderPID := beginLockHolder(t)
	if _, err := holder.Exec(ctx, "SELECT 1 FROM squad WHERE id = $1 FOR SHARE", fx.SquadID); err != nil {
		t.Fatal(err)
	}
	run := startDeleteSquad(t, holder, fx.SquadID)
	run.waitParked(t, holderPID)
	lockInHolder(t, holder, "SELECT 1 FROM autopilot WHERE id = $1 FOR UPDATE", fx.AutopilotID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := run.wait(t); code != http.StatusNoContent {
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
	ctx := t.Context()
	var runtimeID string
	if err := testPool.QueryRow(ctx, "SELECT runtime_id::text FROM agent WHERE id = $1", fx.LeaderID).Scan(&runtimeID); err != nil {
		t.Fatal(err)
	}
	newLeaderID := dbfx.Agent(t, "Archive vs leader change new leader", runtimeID)

	holder, holderPID := beginLockHolder(t)
	if _, err := holder.Exec(ctx, "UPDATE squad SET leader_id = $2 WHERE id = $1", fx.SquadID, newLeaderID); err != nil {
		t.Fatal(err)
	}
	run := startDeleteSquad(t, holder, fx.SquadID)
	run.waitParked(t, holderPID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := run.wait(t); code != http.StatusNoContent {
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
	ctx := t.Context()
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
	run := startDeleteSquad(t, holder, fx.SquadID)
	run.waitParked(t, holderPID)
	lockInHolder(t, holder, "SELECT 1 FROM issue WHERE id = $1 FOR UPDATE", fx.IssueID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := run.wait(t); code != http.StatusNoContent {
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

// Workspace delete holds the workspace FOR UPDATE, locks its issues, and only
// later deletes its squads. The archive must wait on the workspace before it
// holds the squad, or each waits on a row the other holds.
func TestDeleteSquadWaitsOnWorkspaceDeleteBeforeLockingTheSquad(t *testing.T) {
	fx := newSquadArchiveFixture(t, "Archive vs workspace delete")
	ctx := t.Context()

	holder, holderPID := beginLockHolder(t)
	lockInHolder(t, holder, "SELECT id FROM workspace WHERE id = $1 FOR UPDATE", testWorkspaceID)
	lockInHolder(t, holder, "SELECT 1 FROM issue WHERE id = $1 FOR UPDATE", fx.IssueID)
	run := startDeleteSquad(t, holder, fx.SquadID)
	run.waitParked(t, holderPID)
	lockInHolder(t, holder, "SELECT 1 FROM squad WHERE id = $1 FOR UPDATE", fx.SquadID)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if code := run.wait(t); code != http.StatusNoContent {
		t.Fatalf("DeleteSquad = %d, want 204", code)
	}
	if _, kind, id := issueStatusAndAssignee(t, fx.IssueID); kind != "agent" || id != fx.LeaderID {
		t.Fatalf("issue assignee = %s %s; want leader %s", kind, id, fx.LeaderID)
	}
}
