package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type commentReplayFixture struct {
	issue, agent, task, key string
}

func newCommentReplayFixture(t *testing.T) commentReplayFixture {
	t.Helper()
	issue := dbfx.Issue(t, "comment replay")
	runtime := handlerTestRuntimeID(t)
	agent := dbfx.Agent(t, "comment delivery agent", runtime)
	task := dbfx.Task(t, agent, testutil.Cols{
		"issue_id": issue, "runtime_id": runtime, "status": "running", "started_at": testutil.Raw("now()"),
	})
	key := newCommentIdempotencyKey(t)
	dbfx.Cleanup(t, `DELETE FROM task_delivery_intent WHERE workspace_id=$1 AND task_id=$2`, testWorkspaceID, task)
	dbfx.Cleanup(t, `DELETE FROM comment_idempotency_receipt WHERE workspace_id=$1 AND idempotency_key=$2`, testWorkspaceID, key)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id=$1`, issue)
	return commentReplayFixture{issue: issue, agent: agent, task: task, key: key}
}

func (f commentReplayFixture) withTask(req *http.Request) *http.Request {
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", f.agent)
	req.Header.Set("X-Task-ID", f.task)
	req.Header.Set(commentIdempotencyKeyHeader, f.key)
	return req
}

func (f commentReplayFixture) stage(t *testing.T, body map[string]any) {
	t.Helper()
	h := *testHandler
	blocker, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(t.Context(), `SELECT 1 FROM issue WHERE id=$1 FOR NO KEY UPDATE`, f.issue); err != nil {
		t.Fatal(err)
	}
	h.TxStarter = deliveryTimeoutStarter{h.TxStarter}
	testutil.Call(t, h.CreateComment, f.withTask(idempotentCommentRequest(f.issue, f.key, body))).Want(http.StatusServiceUnavailable)
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f commentReplayFixture) receipt(t *testing.T) (state, result, lastError string) {
	t.Helper()
	dbfx.QueryRow(t, `SELECT state, coalesce(result_id::text,''), coalesce(last_error,'')
		FROM task_delivery_intent WHERE workspace_id=$1 AND idempotency_key=$2`, testWorkspaceID, f.key).Scan(&state, &result, &lastError)
	return
}

func (f commentReplayFixture) assertDelivered(t *testing.T) string {
	t.Helper()
	state, result, lastError := f.receipt(t)
	if state != "delivered" || result == "" || lastError != "" {
		t.Fatalf("delivery receipt = (%q, %q, %q), want delivered with a result and no error", state, result, lastError)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND source_task_id=$2`, f.issue, f.task); n != 1 {
		t.Fatalf("found %d comments for the run, want one", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_idempotency_receipt
		WHERE workspace_id=$1 AND actor_type='agent' AND actor_id=$2 AND idempotency_key=$3 AND comment_id=$4`, testWorkspaceID, f.agent, f.key, result); n != 1 {
		t.Fatal("ordinary comment receipt does not point to the delivered result")
	}
	return result
}

func (f commentReplayFixture) upload(t *testing.T) string {
	t.Helper()
	h := *testHandler
	h.Storage = &mockStorage{}
	r := f.withTask(uploadCancellationRequest(t, t.Context(), uuid.NewString()+".txt"))
	r.Header.Set(commentIdempotencyKeyHeader, newCommentIdempotencyKey(t))
	r.Header.Set("Task-Delivery-Issue", f.issue)
	var file AttachmentResponse
	testutil.Call(t, h.UploadFile, r).Want(http.StatusOK).JSON(&file)
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE id=$1`, file.ID)
	return file.ID
}

func TestCompleteTaskReplaysCommentWithAttachmentsAndReceipt(t *testing.T) {
	f := newCommentReplayFixture(t)
	parent := dbfx.Comment(t, f.issue, "resolved thread")
	dbfx.Exec(t, `UPDATE comment SET resolved_at=now(), resolved_by_type='member', resolved_by_id=$2 WHERE id=$1`, parent, testUserID)
	files := []string{f.upload(t), f.upload(t)}
	body := map[string]any{"content": "explicit delivery", "parent_id": parent, "attachment_ids": files}
	f.stage(t, body)
	if got := completeTaskViaHandler(t, f.task, "implicit fallback"); got.Code != http.StatusOK {
		t.Fatalf("completion: %d %s", got.Code, got.Body)
	}
	result := f.assertDelivered(t)
	var replay CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.withTask(idempotentCommentRequest(f.issue, f.key, body))).Want(http.StatusOK).JSON(&replay)
	if replay.ID != result || replay.Content != "explicit delivery" || len(replay.Attachments) != len(files) {
		t.Fatalf("replay = %+v, want original comment and both files", replay)
	}
	for _, file := range files {
		if n := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND comment_id=$2 AND issue_id=$3`, file, result, f.issue); n != 1 {
			t.Fatalf("attachment %s is not linked to the delivered comment", file)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id=$1 AND resolved_at IS NULL`, parent); n != 1 {
		t.Fatal("replayed reply did not reopen the resolved thread")
	}
}

func TestCompleteTaskLeavesCommentPendingWhenAttachmentTaken(t *testing.T) {
	f := newCommentReplayFixture(t)
	file := f.upload(t)
	f.stage(t, map[string]any{"content": "explicit delivery", "attachment_ids": []string{file}})
	owner := dbfx.Comment(t, f.issue, "other comment")
	dbfx.Exec(t, `UPDATE attachment SET issue_id=$1, comment_id=$2 WHERE id=$3`, f.issue, owner, file)
	if got := completeTaskViaHandler(t, f.task, "implicit fallback"); got.Code != http.StatusOK {
		t.Fatalf("completion: %d %s", got.Code, got.Body)
	}
	state, result, lastError := f.receipt(t)
	if state != "pending" || result != "" || lastError != "comment attachment missing or no longer available" {
		t.Fatalf("receipt = (%q, %q, %q), want pending with attachment failure", state, result, lastError)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, f.issue); n != 1 {
		t.Fatalf("found %d comments, want only the attachment's owner", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_idempotency_receipt WHERE workspace_id=$1 AND idempotency_key=$2`, testWorkspaceID, f.key); n != 0 {
		t.Fatal("failed delivery left a successful comment receipt")
	}
}

func newReplayLockHolder(t *testing.T) pgx.Tx {
	t.Helper()
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func waitForReplayWaiter(t *testing.T, holder pgx.Tx, queryName string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		var blocked bool
		err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid=l.pid
			WHERE NOT l.granted AND a.datname=current_database()
			AND $1::int=ANY(pg_blocking_pids(a.pid)) AND a.query LIKE $2
		)`, int(holder.Conn().PgConn().PID()), "-- name: "+queryName+" :%").Scan(&blocked)
		if err != nil {
			t.Fatalf("inspect lock wait for %s: %v", queryName, err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("PostgreSQL did not observe %s waiting on the held row lock", queryName)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func expectReplayResponse(t *testing.T, done <-chan *httptest.ResponseRecorder, want int, limit time.Duration) {
	t.Helper()
	select {
	case got := <-done:
		if got.Code != want {
			t.Fatalf("HTTP status = %d, want %d: %s", got.Code, want, got.Body)
		}
	case <-time.After(limit):
		t.Fatal("request did not finish before the deadline")
	}
}

func TestCompleteTaskBoundsCommentReplayLockWait(t *testing.T) {
	f := newCommentReplayFixture(t)
	f.stage(t, map[string]any{"content": "explicit delivery"})
	holder := newReplayLockHolder(t)
	if _, err := holder.Exec(t.Context(), `SELECT 1 FROM issue WHERE id=$1 FOR NO KEY UPDATE`, f.issue); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	completed := make(chan *httptest.ResponseRecorder, 1)
	go func() { completed <- completeTaskViaHandler(t, f.task, "fallback") }()
	waitForReplayWaiter(t, holder, "LockIssueForWrite")
	expectReplayResponse(t, completed, http.StatusOK, 12*time.Second)
	if elapsed := time.Since(started); elapsed < 5*time.Second || elapsed > 12*time.Second {
		t.Fatalf("completion returned after %s, want the five-second lock deadline", elapsed)
	}
	state, result, lastError := f.receipt(t)
	if state != "pending" || result != "" || lastError != "completion replay lock timed out (55P03)" {
		t.Fatalf("receipt = (%q, %q, %q), want pending after PostgreSQL lock timeout", state, result, lastError)
	}
}
