package handler

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func reassignQueuedChatTask(t *testing.T, q *db.Queries, taskID, agentID, runtimeID, sessionID string) (db.AgentTaskQueue, error) {
	t.Helper()
	return q.ReassignQueuedChatTaskToAgent(t.Context(), db.ReassignQueuedChatTaskToAgentParams{
		ID:                   parseUUID(taskID),
		AgentID:              parseUUID(agentID),
		RuntimeID:            parseUUID(runtimeID),
		RuntimeMcpOverlay:    []byte("{}"),
		RuntimeConnectedApps: []byte("[]"),
		TriggerEvidenceRefID: parseUUID(sessionID),
	})
}

// A Lead Agent swap moves a queued chat task to the new agent's runtime, which
// the caller read before its transaction. The statement's own fence refuses a
// runtime deleted in between, so the move does not depend on the runtime_id
// foreign key that MUL-11577 drops; the caller then cancels the task.
func TestReassignQueuedChatTaskToAgent_RefusesAMissingRuntime(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	runtime := dbfx.Runtime(t, "Reassign fence runtime")
	from := dbfx.Agent(t, "Reassign fence old lead", runtime)
	to := dbfx.Agent(t, "Reassign fence new lead", runtime)
	session := dbfx.ChatSession(t, from)
	task := dbfx.Task(t, from, testutil.Cols{"runtime_id": runtime, "chat_session_id": session})

	if _, err := reassignQueuedChatTask(t, testHandler.Queries, task, to, uuid.NewString(), session); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("move to a missing runtime: err = %v, want pgx.ErrNoRows", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND agent_id = $2 AND runtime_id = $3`,
		task, from, runtime); n != 1 {
		t.Fatal("the refused move changed the task")
	}

	moved, err := reassignQueuedChatTask(t, testHandler.Queries, task, to, runtime, session)
	if err != nil {
		t.Fatalf("move to a live runtime: %v", err)
	}
	if got := uuidToString(moved.AgentID); got != to {
		t.Fatalf("moved task agent = %s, want %s", got, to)
	}
}

// The Lead Agent swap holds the project chat session and both agents FOR UPDATE
// when it moves a queued task. DeleteWorkspace locks the workspace first and
// then the workspace's chat sessions. A fence that also took FOR KEY SHARE on
// the workspace (lock_task_owner_rows) waited on the delete while the delete
// waited on the swap, and Postgres aborted one of them with 40P01.
//
// The interleaving is forced: the swap side takes its locks, the delete side
// locks the workspace and parks on the chat session, and only then does the
// swap move the task. Both must finish without error.
func TestReassignQueuedChatTaskDoesNotDeadlockWithWorkspaceDelete(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	// A workspace of its own: the delete side holds it FOR UPDATE, which would
	// stall every other test writing into the shared one.
	ws := dbfx.Workspace(t, "Reassign deadlock "+suffix, "reassign-deadlock-"+suffix)
	fx := testutil.New(testPool, ws, testUserID)
	runtime := fx.Runtime(t, "Reassign deadlock runtime")
	from := fx.Agent(t, "Reassign deadlock old lead", runtime)
	to := fx.Agent(t, "Reassign deadlock new lead", runtime)
	session := fx.ChatSession(t, from)
	task := fx.Task(t, from, testutil.Cols{"runtime_id": runtime, "chat_session_id": session})

	swap, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin swap: %v", err)
	}
	defer swap.Rollback(ctx)
	sq := testHandler.Queries.WithTx(swap)
	if _, err := sq.LockChatSessionForRuntimeBind(ctx, parseUUID(session)); err != nil {
		t.Fatalf("swap: lock chat session: %v", err)
	}
	if _, err := sq.GetAgentForClaimUpdate(ctx, parseUUID(to)); err != nil {
		t.Fatalf("swap: lock agent: %v", err)
	}
	var swapPID int
	if err := swap.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&swapPID); err != nil {
		t.Fatalf("swap pid: %v", err)
	}

	del, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin delete: %v", err)
	}
	defer del.Rollback(ctx)
	dq := testHandler.Queries.WithTx(del)
	if _, err := dq.LockWorkspaceForDelete(ctx, parseUUID(ws)); err != nil {
		t.Fatalf("delete: lock workspace: %v", err)
	}
	deleteLocked := make(chan error, 1)
	go func() {
		_, err := dq.LockChatSessionsByWorkspace(ctx, parseUUID(ws))
		deleteLocked <- err
	}()
	// On any exit, release the swap's locks and let the delete's statement
	// finish before its transaction is rolled back on the same connection.
	var deleteErr error
	finishDelete := sync.OnceFunc(func() {
		_ = swap.Rollback(ctx)
		deleteErr = <-deleteLocked
	})
	defer finishDelete()
	if waitForWaiterPIDBlockedBy(t, swapPID, 30*time.Second) == 0 {
		t.Fatal("the delete never waited on the swap's chat session lock")
	}

	if _, err := reassignQueuedChatTask(t, sq, task, to, runtime, session); err != nil {
		t.Fatalf("reassign while the delete waits: %v (deadlock: %v)", err, isDeadlock(err))
	}
	if err := swap.Commit(ctx); err != nil {
		t.Fatalf("commit swap: %v", err)
	}
	finishDelete()
	if deleteErr != nil {
		t.Fatalf("delete: lock chat sessions: %v (deadlock: %v)", deleteErr, isDeadlock(deleteErr))
	}
}
