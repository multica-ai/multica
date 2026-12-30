package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestClaimAdvertisesPendingIssueReplyRecovery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	rt := createClaimReclaimRuntime(t, t.Context(), "Review")
	agent, issue := createClaimReclaimAgentAndIssue(t, t.Context(), rt, "Reviewer")
	createDispatchedClaimFixtureTask(t, t.Context(), agent, rt, issue, "120 seconds", false)
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+rt+"/tasks/claim", nil)
	var resp struct {
		Task struct {
			Supported bool `json:"reply_recovery_supported"`
		} `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", rt)).Want(http.StatusOK).JSON(&resp)
	if !resp.Task.Supported {
		t.Fatal("issue claim did not advertise reply recovery")
	}
}

type pendingReview struct {
	task, leader, worker string
	reply                protocol.PendingIssueReply
}

func newPendingReview(t *testing.T) pendingReview {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx, task := newSynthesizedSquadWorkerFixture(t)
	issue := uuidToString(fx.Issue.ID)
	for _, statement := range []string{
		"DELETE FROM comment_idempotency_receipt WHERE issue_id=$1",
		"DELETE FROM comment_delivery_obligation WHERE issue_id=$1",
		"DELETE FROM issue_pending_report WHERE issue_id=$1",
	} {
		dbfx.Cleanup(t, statement, issue)
	}
	return pendingReview{
		task: task, leader: fx.LeaderID, worker: fx.OtherID,
		reply: protocol.PendingIssueReply{
			IssueID: issue, Content: "Changes requested",
			IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat(strings.ReplaceAll(task, "-", ""), 2),
		},
	}
}

func (f pendingReview) post() *http.Request {
	r := agentRequest(http.MethodPost, "/api/issues/"+f.reply.IssueID+"/comments", map[string]any{"content": f.reply.Content}, f.worker, f.task)
	r.Header.Set(commentIdempotencyKeyHeader, f.reply.IdempotencyKey)
	return withURLParam(r, "id", f.reply.IssueID)
}

func (f pendingReview) complete(t *testing.T) *http.Request {
	t.Helper()
	return daemonTaskRequest(t, "/api/daemon/tasks/"+f.task+"/complete", f.task, map[string]any{
		"output": "done", "pending_issue_reply": f.reply,
	})
}

func (f pendingReview) checkHandoff(t *testing.T) {
	t.Helper()
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 1 {
		t.Fatalf("comments = %d, want 1", n)
	}
	if n := countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader); n != 1 {
		t.Fatalf("queued leader tasks = %d, want 1", n)
	}
}

type reviewScanner struct{ saved int }

func (s *reviewScanner) ScanComment(_ context.Context, _ pgtype.UUID, write CommentWrite, edit bool) (CommentWrite, func(context.Context, db.Comment)) {
	if !write.AgentWritten || edit {
		return write, nil
	}
	write.Content = strings.ReplaceAll(write.Content, "private finding", "Changes requested")
	return write, func(context.Context, db.Comment) { s.saved++ }
}

// The worker issued a real comment, but its POST never reached the server.
// Its provider's final output is just an acknowledgement, not the review.
func TestCompleteTaskRecoversPendingIssueReply(t *testing.T) {
	h := oneConnectionHandler(t)
	var scan reviewScanner
	h.SetCommentScanner(&scan)
	f := newPendingReview(t)
	f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Please review", testutil.Cols{"author_type": "agent", "author_id": f.leader})
	f.reply.Content = "private \x00finding"
	dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
	testutil.Call(t, h.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1
		AND result->'pending_issue_reply'->>'content'='Changes requested'`, f.task); n != 1 || scan.saved != 1 {
		t.Fatalf("filtered results = %d, scanner callbacks = %d, want 1 of each", n, scan.saved)
	}
	if got := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2
		AND parent_id=$3 AND source_task_id=$4 AND content='Changes requested'`, f.reply.IssueID, f.worker, f.reply.ParentID, f.task); got != 1 {
		t.Fatalf("review replies = %d, want 1", got)
	}
	f.checkHandoff(t)
}

// Drop the daemon's connection after the recovered comment commits and
// before the handler loads the parent it needs to dispatch that comment.
type disconnectOnHandoff struct {
	cancel  context.CancelFunc
	handler *Handler
}

func (d disconnectOnHandoff) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	d.cancel()
	d.handler.DispatchSynthesizedCommentTriggers(ctx, issue, comment)
}

func TestPendingIssueReplyDisconnectDuringCompletion(t *testing.T) {
	f := newPendingReview(t)
	f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Please review", testutil.Cols{"author_type": "agent", "author_id": f.leader})
	dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
	h := oneConnectionHandler(t)
	req := f.complete(t)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	h.TaskService.CommentTriggers = disconnectOnHandoff{cancel, h}
	testutil.Call(t, h.CompleteTask, req.WithContext(ctx)).Want(http.StatusOK)
	if ctx.Err() == nil {
		t.Fatal("did not reach dispatch")
	}
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	f.checkHandoff(t)
}

// Interrupt the request at the point where the comment and its receipt have
// committed but the squad handoff has not yet been dispatched.
type interruptAfterComment struct{ interrupt func() }

func (d interruptAfterComment) ScanComment(_ context.Context, _ pgtype.UUID, write CommentWrite, _ bool) (CommentWrite, func(context.Context, db.Comment)) {
	return write, func(context.Context, db.Comment) { d.interrupt() }
}

func TestCompleteTaskPendingIssueReplyAfterLostResponse(t *testing.T) {
	h := oneConnectionHandler(t)
	f := newPendingReview(t)
	req := f.post()
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	h.SetCommentScanner(interruptAfterComment{cancel})
	testutil.Call(t, h.CreateComment, req.WithContext(ctx)).Want(http.StatusCreated)
	if ctx.Err() == nil {
		t.Fatal("comment did not commit")
	}
	for range 2 {
		testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	}
	f.checkHandoff(t)
}

func (f pendingReview) interruptPost(t *testing.T) {
	t.Helper()
	h := oneConnectionHandler(t)
	h.SetCommentScanner(interruptAfterComment{func() { panic(http.ErrAbortHandler) }})
	func() {
		defer func() {
			if err := recover(); err != http.ErrAbortHandler {
				t.Fatalf("expected interruption after commit, got %v", err)
			}
		}()
		h.CreateComment(httptest.NewRecorder(), f.post())
	}()
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 1 || countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
		t.Fatal("expected one committed comment and no handoff")
	}
}

// The API stopped after the POST committed, before a delivery obligation
// existed. The callback can repair that interruption without another POST.
func TestPendingIssueReplyAfterPostCommitRestart(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	for range 2 {
		testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	}
	f.checkHandoff(t)
}

func TestPendingIssueReplyResumesCommittedCompletion(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	// The second server commits completion and stops before the handler
	// checks whether the original POST handed off the review.
	result, err := json.Marshal(protocol.TaskCompletedPayload{Output: "done", PendingIssueReply: &f.reply})
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := testHandler.TaskService.CompleteTaskWithTransition(t.Context(), parseUUID(f.task), result, "", "", "", false, "", ""); err != nil || !changed {
		t.Fatalf("completion changed=%t, err=%v", changed, err)
	}
	unrelated := f
	unrelated.reply.IdempotencyKey = protocol.TaskCommentKeyPrefix + strings.Repeat("a", 64)
	testutil.Call(t, testHandler.CompleteTask, unrelated.complete(t)).Want(http.StatusOK)
	if n := countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader); n != 0 {
		t.Fatal("unrelated callback dispatched a review")
	}
	for range 2 {
		testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	}
	f.checkHandoff(t)
}

func TestPendingIssueReplyHonorsCancelledHandoff(t *testing.T) {
	f := newPendingReview(t)
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusCreated)
	f.checkHandoff(t)
	var id string
	dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", f.reply.IssueID, f.leader).Scan(&id)
	testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, id)).Want(http.StatusOK)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if n := countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader); n != 0 {
		t.Fatal("started another run for a cancelled handoff")
	}
}

func TestCompleteTaskPendingIssueReplyRespectsDeletion(t *testing.T) {
	f := newPendingReview(t)
	var posted CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusCreated).JSON(&posted)
	dbfx.Exec(t, "DELETE FROM comment WHERE id=$1", posted.ID)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusConflict)
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
		t.Fatal("reposted a deleted review")
	}
}

func TestPendingIssueReplyDoesNotReviveTerminalTasks(t *testing.T) {
	for _, status := range []string{"cancelled", "failed", "completed"} {
		t.Run(status, func(t *testing.T) {
			f := newPendingReview(t)
			dbfx.Exec(t, "UPDATE agent_task_queue SET status=$2, completed_at=now() WHERE id=$1", f.task, status)
			testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
			if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
				t.Fatal("late completion wrote a comment")
			}
			// A stale token cannot start work on behalf of the original caller.
			testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusCreated)
			if countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
				t.Fatal("a terminal task lent its originator")
			}
		})
	}
}

// A terminal callback is only about the run's original target. Stale or
// malformed metadata must never be saved or claim another thread's key.
func TestCompleteTaskPendingIssueReplyScope(t *testing.T) {
	f := newPendingReview(t)
	taskID, issueID, key := f.task, f.reply.IssueID, f.reply.IdempotencyKey
	for _, tc := range []struct{ issue, parent, key string }{
		{"bad", "", "invalid"}, {issueID, "bad", key}, {issueID, "", "cli-task-v1:bad"},
	} {
		data := map[string]any{"pending_issue_reply": map[string]any{
			"issue_id": tc.issue, "parent_id": tc.parent, "idempotency_key": tc.key, "content": "out of scope",
		}}
		testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/complete", taskID, data)).Want(http.StatusBadRequest)
	}
	other := dbfx.Issue(t, "Unrelated")
	data := map[string]any{"pending_issue_reply": map[string]any{
		"issue_id": other, "idempotency_key": key, "content": "out of scope",
	}}
	testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/complete", taskID, data)).Want(http.StatusOK)
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed' AND NOT(result ? 'pending_issue_reply')", taskID); n != 1 {
		t.Fatal("stored unrelated reply")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", taskID); n != 0 {
		t.Fatal("posted unrelated reply")
	}
}

// Hold the issue so the first writer parks inside CreateComment. A CLI
// request holds its key until commit. In the other order, completion has
// committed the key and reservation but has yet to write the comment.
func TestPendingIssueReplyRacesOriginalPost(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, first := range []string{"comment", "completion"} {
		t.Run(first, func(t *testing.T) {
			f := newPendingReview(t)
			req := f.complete(t)
			ctx := t.Context()
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var holder int
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM issue WHERE id=$1 FOR NO KEY UPDATE`, f.reply.IssueID).Scan(&holder); err != nil {
				t.Fatal(err)
			}
			start := func(f http.HandlerFunc, r *http.Request) <-chan *httptest.ResponseRecorder {
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					w := httptest.NewRecorder()
					f(w, r)
					done <- w
				}()
				return done
			}
			var comment, completion <-chan *httptest.ResponseRecorder
			if first == "comment" {
				comment = start(testHandler.CreateComment, f.post())
			} else {
				completion = start(testHandler.CompleteTask, req)
			}
			writer := waitForWaiterPIDBlockedBy(t, holder, 2*time.Minute)
			if writer == 0 {
				t.Fatal("writer did not reach the issue lock")
			}
			if first == "comment" {
				completion = start(testHandler.CompleteTask, req)
				if !waitForWaiterBlockedBy(t, writer, 2*time.Minute) {
					t.Fatal("completion did not wait for the original receipt")
				}
			} else {
				retry := httptest.NewRecorder()
				testHandler.CreateComment(retry, f.post())
				if retry.Code != http.StatusConflict || !strings.Contains(retry.Body.String(), "still being processed") {
					t.Errorf("retry while reserved: %d %s", retry.Code, retry.Body.String())
				}
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if comment != nil {
				if w := <-comment; w.Code != http.StatusCreated {
					t.Fatalf("comment: %d %s", w.Code, w.Body.String())
				}
			}
			if w := <-completion; w.Code != http.StatusOK {
				t.Fatalf("completion: %d %s", w.Code, w.Body.String())
			}
			testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusOK)
			f.checkHandoff(t)
		})
	}
}
