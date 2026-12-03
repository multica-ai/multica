package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

func TestTaskCommentDeliveryOverlapsCompletionAndDeletion(t *testing.T) {
	for attempt := range 3 {
		issueID := dbfx.Issue(t, "task delivery overlap")
		runtimeID := handlerTestRuntimeID(t)
		agentID := dbfx.Agent(t, fmt.Sprintf("overlapping task %d", attempt), runtimeID)
		taskID := dbfx.Task(t, agentID, testutil.Cols{
			"issue_id": issueID, "runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"),
		})
		key := newCommentIdempotencyKey(t)
		request := func() *http.Request {
			req := idempotentCommentRequest(issueID, key, map[string]any{"content": "explicit delivery"})
			req.Header.Set("X-Actor-Source", "task_token")
			req.Header.Set("X-Agent-ID", agentID)
			req.Header.Set("X-Task-ID", taskID)
			return req
		}
		arrived := make(chan struct{})
		resume := make(chan struct{})
		h := *testHandler
		h.TxStarter = hookedTxStarter{base: deliveryTimeoutStarter{h.TxStarter}, hook: func() error {
			close(arrived)
			select {
			case <-resume:
				return nil
			case <-time.After(5 * time.Second):
				return context.DeadlineExceeded
			}
		}}
		finished := make(chan *httptest.ResponseRecorder, 1)
		go func(r *http.Request) {
			w := httptest.NewRecorder()
			h.CreateComment(w, r)
			finished <- w
		}(request())
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("comment did not reach its delivery transaction")
		}
		otherComment := dbfx.Comment(t, issueID, "member comment")
		updateCommentForTriggerPreviewTest(t, otherComment, map[string]any{"content": "edited member comment"})
		newCommentEventRecorder().delete(t, otherComment).Want(http.StatusNoContent)
		completed := completeTaskViaHandler(t, taskID, "implicit terminal output")
		close(resume)
		var created *httptest.ResponseRecorder
		select {
		case created = <-finished:
		case <-time.After(5 * time.Second):
			t.Fatal("comment delivery did not finish after task completion")
		}
		if completed.Code != http.StatusOK || created.Code != http.StatusOK || created.Header().Get(commentIdempotencyReplayedHeader) != "true" {
			t.Fatalf("completion=%d %s, creation=%d %s", completed.Code, completed.Body, created.Code, created.Body)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, issueID); n != 1 {
			t.Fatalf("completion and delivery produced %d comments, want one", n)
		}
		dbfx.Exec(t, `DELETE FROM comment WHERE issue_id=$1`, issueID)
		testutil.Call(t, testHandler.CreateComment, request()).Want(http.StatusConflict)
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, issueID); n != 0 {
			t.Fatal("replay resurrected a deleted result")
		}
	}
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

func TestTaskStatusDeliveryPreservesHumanChanges(t *testing.T) {
	issueID := dbfx.Issue(t, "task status delivery", testutil.Cols{"status": "in_progress"})
	runtimeID := dbfx.Runtime(t, "task status runtime")
	agentID := dbfx.Agent(t, "task status agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	var revision int64
	dbfx.QueryRow(t, `SELECT revision FROM issue WHERE id=$1`, issueID).Scan(&revision)
	key := newCommentIdempotencyKey(t)
	body := map[string]any{"status": "done", "expected_status": "in_progress", "expected_revision": revision, "delivery_key": key}

	updateIssueForTest(t, issueID, map[string]any{"title": "Human edit"}).Want(http.StatusOK)
	for range 2 {
		response := agentUpdateIssue(t, issueID, agentID, taskID, body).Want(http.StatusConflict)
		if got := response.Header().Get("Task-Delivery-State"); got != "needs_review" {
			t.Fatalf("status receipt = %q, want needs_review", got)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE id=$1 AND status='in_progress' AND title='Human edit' AND revision=$2`, issueID, revision+1); n != 1 {
		t.Fatal("keyed status delivery overwrote a newer issue revision")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_delivery_intent WHERE workspace_id=$1 AND idempotency_key=$2 AND state='needs_review'`, testWorkspaceID, key); n != 1 {
		t.Fatal("expected one durable needs_review status receipt")
	}
	key = newCommentIdempotencyKey(t)
	body["expected_revision"] = revision + 1
	body["delivery_key"] = key
	agentUpdateIssue(t, issueID, agentID, taskID, body).Want(http.StatusOK)
	updateIssueForTest(t, issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)
	replay := agentUpdateIssue(t, issueID, agentID, taskID, body).Want(http.StatusOK)
	if got := replay.Header().Get(commentIdempotencyReplayedHeader); got != "true" {
		t.Fatalf("status delivery replay header = %q", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE id=$1 AND status='in_review'`, issueID); n != 1 {
		t.Fatal("replay overwrote a newer human status")
	}
}
