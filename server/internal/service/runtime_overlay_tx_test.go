package service

import (
	"context"
	"hash/fnv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// timeOutOverlayRead makes one of the overlay's reads hit a lock timeout, as it
// does when a migration holds a table the overlay reads. The lock is this
// test's own, so nothing else waits for it. seen counts the reads that hit it.
func timeOutOverlayRead(t *testing.T, tasks *TaskService, f *testutil.Fixture, query string) (seen *int) {
	t.Helper()
	h := fnv.New64a()
	h.Write([]byte(t.Name()))
	key := int64(h.Sum64())
	lock, err := f.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Rollback(context.Background()) })
	if _, err := lock.Exec(t.Context(), "SELECT pg_advisory_xact_lock($1)", key); err != nil {
		t.Fatal(err)
	}
	seen = new(int)
	tasks.TxStarter = lockedReadStarter{tasks.TxStarter, "-- name: " + query + " ", key, seen}
	return seen
}

type lockedReadStarter struct {
	TxStarter
	query string
	key   int64
	seen  *int
}

func (s lockedReadStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '50ms'"); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx)) // the pool has no other connection
		return nil, err
	}
	return lockedReadTx{tx, s}, nil
}

type lockedReadTx struct {
	pgx.Tx
	s lockedReadStarter
}

func (t lockedReadTx) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := t.Tx.Begin(ctx)
	return lockedReadTx{tx, t.s}, err
}

func (t lockedReadTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.HasPrefix(sql, t.s.query) {
		*t.s.seen++
		return t.Tx.Query(ctx, "SELECT pg_advisory_xact_lock($1)", t.s.key)
	}
	return t.Tx.Query(ctx, sql, args...)
}

// Connected apps are optional: a run whose apps cannot be read starts without
// them. Reading them inside the enqueue transaction must not change that. The
// builder returns the first of these failures and passes over the second.
var overlayReads = []string{"ListAgentApps", "ListAppToolClassOverridesForRun"}

func connectApp(t *testing.T, f *testutil.Fixture, agentID string) {
	t.Helper()
	f.Insert(t, "agent_app", testutil.Cols{
		"workspace_id": f.WorkspaceID, "agent_id": agentID, "toolkit_slug": "github", "account_scope": "team",
	})
}

func TestSystemWakeupRunsWhenConnectedAppsCannotBeRead(t *testing.T) {
	for _, query := range overlayReads {
		t.Run(query, func(t *testing.T) {
			c := newChildWave(t)
			connectApp(t, c.Fixture, c.agent)
			child := c.child(t, "in_progress", 0)
			c.pass(t)
			seen := timeOutOverlayRead(t, c.s.Tasks, c.Fixture, query)
			c.set(t, child, "done")
			c.pass(t)
			if *seen == 0 {
				t.Fatalf("%s was not read", query)
			}
			if n := c.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND runtime_mcp_overlay IS NOT NULL", c.issue); n != 0 {
				t.Errorf("%d runs kept an overlay from failed reads", n)
			}
			c.woke(t, "a failed read of connected apps", 1)
		})
	}
}

func TestChatSupplementHandoffWhenConnectedAppsCannotBeRead(t *testing.T) {
	for _, query := range overlayReads {
		t.Run(query, func(t *testing.T) {
			f, owner := newPrincipalFixture(t)
			tasks := f.svc.TaskSvc
			onOneConnection(t, tasks, f.Pool)
			before, after := f.privateAgentOwnedBy(t, owner, "before"), f.privateAgentOwnedBy(t, owner, "after")
			connectApp(t, f.Fixture, after)
			var runtimeID string
			f.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", before).Scan(&runtimeID)
			session := f.ChatSession(t, after)
			f.Cleanup(t, testutil.DeleteTasksWhere("chat_session_id=$1"), session)
			f.Cleanup(t, "DELETE FROM chat_message WHERE chat_session_id=$1", session)
			f.Cleanup(t, "DELETE FROM chat_task_supplement WHERE chat_session_id=$1", session)
			task := f.Task(t, before, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": session, "status": "running"})
			f.Exec(t, "UPDATE agent_task_queue SET started_at=now(), chat_input_task_id=id WHERE id=$1", task)
			message := f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "content": "one more thing", "task_id": task})
			f.Exec(t, `INSERT INTO chat_task_supplement(task_id,message_id,chat_session_id,workspace_id,author_id,status)
				VALUES($1,$2,$3,$4,$5,'pending')`, task, message, session, f.WorkspaceID, f.UserID)

			seen := timeOutOverlayRead(t, tasks, f.Fixture, query)
			if _, err := tasks.CompleteTask(t.Context(), parseTestUUID(t, task), []byte(`{"output":"done"}`), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if *seen == 0 {
				t.Fatalf("%s was not read", query)
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'", task); n != 1 {
				t.Error("the finished run was not completed")
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND agent_id=$2 AND status='queued' AND runtime_mcp_overlay IS NULL", session, after); n != 1 {
				t.Errorf("messages handed to the new agent = %d, want 1", n)
			}
		})
	}
}
