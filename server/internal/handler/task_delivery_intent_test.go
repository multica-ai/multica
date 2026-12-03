package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type deliveryTimeoutStarter struct{ txStarter }

func (s deliveryTimeoutStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '250ms'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func TestTaskCommentDeliveryRecoversFromPostgresLockTimeout(t *testing.T) {
	issueID := dbfx.Issue(t, "task delivery timeout")
	runtimeID := dbfx.Runtime(t, "task delivery runtime")
	agentID := dbfx.Agent(t, "task delivery agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "running"})
	key := newCommentIdempotencyKey(t)
	dbfx.Cleanup(t, `DELETE FROM task_delivery_intent WHERE workspace_id=$1 AND idempotency_key=$2`, testWorkspaceID, key)
	withTask := func(req *http.Request) *http.Request {
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Set("X-Task-ID", taskID)
		req.Header.Set(commentIdempotencyKeyHeader, key)
		return req
	}
	post := func(content string) *http.Request {
		return withTask(idempotentCommentRequest(issueID, key, map[string]any{"content": content}))
	}
	lookup := func() *http.Request {
		return withTask(withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/comments/idempotent", nil), "id", issueID))
	}
	blocker, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(t.Context())
	if _, err := blocker.Exec(t.Context(), `SELECT id FROM issue WHERE id=$1 FOR UPDATE`, issueID); err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.TxStarter = deliveryTimeoutStarter{h.TxStarter}
	testutil.Call(t, h.CreateComment, post("delivery body")).Want(http.StatusServiceUnavailable)
	if err := blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Call(t, h.LookupIdempotentComment, lookup()).Want(http.StatusNotFound).Header().Get("Task-Delivery-State"); got != "pending" {
		t.Fatalf("delivery state = %q, want pending", got)
	}
	testutil.Call(t, h.CreateComment, post("replacement body")).Want(http.StatusUnprocessableEntity)
	// Discard the first success response to simulate losing it in transit.
	first := httptest.NewRecorder()
	h.CreateComment(first, post("delivery body"))
	if first.Code != http.StatusCreated {
		t.Fatalf("recovery status = %d: %s", first.Code, first.Body.String())
	}
	var replay CommentResponse
	testutil.Call(t, h.CreateComment, post("delivery body")).Want(http.StatusOK).JSON(&replay)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, issueID); n != 1 {
		t.Fatalf("got %d comments, want one", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_delivery_intent WHERE workspace_id=$1 AND idempotency_key=$2 AND state='delivered' AND result_id=$3 AND attempts=2`, testWorkspaceID, key, replay.ID); n != 1 {
		t.Fatal("expected one delivered intent for the recovered comment")
	}
	dbfx.Exec(t, `UPDATE comment SET deleted_at=now() WHERE id=$1`, replay.ID)
	// The durable result still fences a retry after the older receipt expires.
	dbfx.Exec(t, `DELETE FROM comment_idempotency_receipt WHERE workspace_id=$1 AND idempotency_key=$2`, testWorkspaceID, key)
	testutil.Call(t, h.LookupIdempotentComment, lookup()).Want(http.StatusConflict)
	testutil.Call(t, h.CreateComment, post("delivery body")).Want(http.StatusConflict)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND deleted_at IS NULL`, issueID); n != 0 {
		t.Fatalf("replay resurrected %d comments", n)
	}
}
