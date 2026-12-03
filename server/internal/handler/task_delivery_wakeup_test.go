package handler

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTaskDeliveryClosesStageOnce(t *testing.T) {
	fx := newChildDoneFixture(t, "in_progress")
	setIssueAssigneeDirect(t, fx.parent.ID, "agent", handlerTestAgentID(t))
	dbfx.Exec(t, `UPDATE issue SET stage=1 WHERE id=$1`, fx.child.ID)
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "stage delivery agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": fx.child.ID, "runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"),
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	commentKey := newCommentIdempotencyKey(t)
	withTask := func(r *http.Request) *http.Request {
		r.Header.Set("X-Actor-Source", "task_token")
		r.Header.Set("X-Agent-ID", agentID)
		r.Header.Set("X-Task-ID", taskID)
		return r
	}
	h := *testHandler
	h.Storage = &mockStorage{}
	upload := withTask(uploadCancellationRequest(t, t.Context(), uuid.NewString()+".txt"))
	upload.Header.Set("Task-Delivery-Issue", fx.child.ID)
	upload.Header.Set(commentIdempotencyKeyHeader, commentKey+"-file")
	var attachment AttachmentResponse
	testutil.Call(t, h.UploadFile, upload).Want(http.StatusOK).JSON(&attachment)
	body := map[string]any{"content": "final delivery", "attachment_ids": []string{attachment.ID}}
	var posted CommentResponse
	testutil.Call(t, h.CreateComment, withTask(idempotentCommentRequest(fx.child.ID, commentKey, body))).Want(http.StatusCreated).JSON(&posted)
	testutil.Call(t, h.CreateComment, withTask(idempotentCommentRequest(fx.child.ID, commentKey, body))).Want(http.StatusOK)
	status := map[string]any{
		"status": "done", "expected_status": "in_progress", "expected_revision": posted.IssueRevision, "delivery_key": newCommentIdempotencyKey(t),
	}
	for range 2 {
		agentUpdateIssue(t, fx.child.ID, agentID, taskID, status).Want(http.StatusOK)
	}
	if completed := completeTaskViaHandler(t, taskID, "final delivery"); completed.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", completed.Code, completed.Body)
	}
	runWakeupTick(t)
	if entries, runs := childDoneEntries(t, fx.parent.ID), childDoneRuns(t, fx.parent.ID); len(entries) != 1 || len(runs) != 1 || entries[0].TaskID != runs[0].ID {
		t.Fatalf("expected one parent wakeup and matching run, got %+v and %+v", entries, runs)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND comment_id=$2`, attachment.ID, posted.ID); n != 1 {
		t.Fatal("the delivery attachment is not linked to the original comment")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1`, fx.child.ID); n != 1 {
		t.Fatalf("found %d comments after replay and completion", n)
	}
}
