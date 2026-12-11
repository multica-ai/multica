package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func waitForAgentSuppliedWriteLock(t *testing.T, ctx context.Context, pid uint32, done <-chan *httptest.ResponseRecorder) {
	t.Helper()
	for {
		var blocked bool
		err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case w := <-done:
			t.Fatalf("write bypassed the lock: %d %s", w.Code, w.Body.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func startAgentSuppliedWrite(ctx context.Context, issue string, input map[string]any) <-chan *httptest.ResponseRecorder {
	req := withURLParam(idempotentCommentRequest(issue, uuid.NewString(), input).WithContext(ctx), "id", issue)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.CreateAgentSuppliedComment(w, req)
		done <- w
	}()
	return done
}

func TestAgentSuppliedReplyWaitsForConcurrentThreadResolution(t *testing.T) {
	issue := dbfx.Issue(t, "Concurrent thread resolution")
	parent := dbfx.Comment(t, issue, "Which threshold?")
	sibling := dbfx.Comment(t, issue, "A separate reply", testutil.Cols{"parent_id": parent})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE comment SET resolved_at=now(), resolved_by_type='member',
		resolved_by_id=$2, revision=revision+1 WHERE id=$1`, sibling, testUserID); err != nil {
		t.Fatal(err)
	}
	done := startAgentSuppliedWrite(ctx, issue, map[string]any{
		"content": "Minimum 10", "parent_id": parent, "expected_parent_revision": 1,
	})
	waitForAgentSuppliedWriteLock(t, ctx, tx.Conn().PgConn().PID(), done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-done:
		if w.Code != http.StatusConflict {
			t.Fatalf("write after resolution: %d %s", w.Code, w.Body.String())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, issue); n != 2 {
		t.Fatalf("resolved thread gained a comment: %d rows", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_idempotency_receipt WHERE issue_id=$1`, issue); n != 0 {
		t.Fatalf("rejected reply saved %d receipts", n)
	}
}

func TestAgentSuppliedCommentDuringWakeupRegistration(t *testing.T) {
	issue := dbfx.Issue(t, "Concurrent approval wait")
	agent := dbfx.Agent(t, "Agent waiting for approval", testRuntimeID)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Registration holds the issue lock through commit. Force the write
	// request to start while the rule is still invisible to other sessions.
	if _, err := tx.Exec(ctx, `SELECT id FROM issue WHERE id=$1 FOR UPDATE`, issue); err != nil {
		t.Fatal(err)
	}
	var wakeup string
	err = tx.QueryRow(ctx, `INSERT INTO issue_wakeup
		(id,workspace_id,issue_id,agent_id,created_by,instruction,kind,mode,event_types,filter_actor_type,filter_actor_id)
		VALUES (gen_random_uuid(),$1,$2,$3,$4,'wait for approval','event','once',ARRAY['comment.created'],'member',$4)
		RETURNING id`, testWorkspaceID, issue, agent, testUserID).Scan(&wakeup)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE id=$1", wakeup)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id=$1", wakeup)
	dbfx.Cleanup(t, "DELETE FROM comment_idempotency_receipt WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	done := startAgentSuppliedWrite(ctx, issue, map[string]any{"content": "Approved"})
	waitForAgentSuppliedWriteLock(t, ctx, tx.Conn().PgConn().PID(), done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-done:
		if w.Code != http.StatusCreated {
			t.Fatalf("write after registration: %d %s", w.Code, w.Body.String())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1`, wakeup); n != 0 {
		t.Fatalf("agent-supplied comment captured %d approval receipts", n)
	}
	wakeups := service.IssueWakeupService{Tasks: testHandler.TaskService}
	if err := wakeups.TickWorkspaces(ctx, parseUUID(testWorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue); n != 0 {
		t.Fatalf("agent-supplied comment started %d runs", n)
	}
	testutil.Call(t, testHandler.CreateComment, idempotentCommentRequest(issue, "", map[string]any{"content": "Approved"})).Want(http.StatusCreated)
	if err := wakeups.TickWorkspaces(ctx, parseUUID(testWorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND context->>'wakeup_id'=$2`, issue, wakeup); n != 1 {
		t.Fatalf("direct owner comment should activate the wait once, got %d runs", n)
	}
}

func TestAgentSuppliedReplyDoesNotReplayOnRunCompletion(t *testing.T) {
	agent := dbfx.Agent(t, "Agent-supplied history recipient", testRuntimeID)
	issue := dbfx.Issue(t, "Agent run completes while a reply arrives", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": agent,
	})
	parent := dbfx.Comment(t, issue, "Which threshold?", testutil.Cols{
		"author_type": "agent", "author_id": agent,
	})
	var task string
	dbfx.QueryRow(t, `INSERT INTO agent_task_queue
		(agent_id,runtime_id,issue_id,trigger_comment_id,comment_thread_id,delivered_comment_ids,status,priority,created_at,started_at)
		VALUES ($1,$2,$3,$4,$4,ARRAY[$4::uuid],'running',0,now()-interval '2 minutes',now()-interval '1 minute')
		RETURNING id`, agent, testRuntimeID, issue, parent).Scan(&task)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	key := uuid.NewString()
	dbfx.Cleanup(t, "DELETE FROM comment_idempotency_receipt WHERE issue_id=$1", issue)
	input := map[string]any{
		"content":   fmt.Sprintf("Minimum 10 [@Agent](mention://agent/%s)", agent),
		"parent_id": parent, "expected_parent_revision": 1,
	}
	testutil.Call(t, testHandler.CreateAgentSuppliedComment, idempotentCommentRequest(issue, key, input)).Want(http.StatusCreated)
	if w := completeTaskViaHandler(t, task, "done"); w.Code != http.StatusOK {
		t.Fatalf("complete task: %d %s", w.Code, w.Body.String())
	}
	// The new reply existed inside the run's reconciliation window and
	// explicitly named the completing agent.
	testutil.Call(t, testHandler.CreateAgentSuppliedComment, idempotentCommentRequest(issue, key, input)).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue); n != 1 {
		t.Fatalf("completion replay created work: %d task rows (expected original only)", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id=$1`, task); n != 0 {
		t.Fatalf("agent-supplied comment produced %d steering receipts", n)
	}
}
