package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
		"DELETE FROM task_comment_delivery WHERE issue_id=$1",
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
	if n := dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE task_id=$1", f.task); n != 0 {
		t.Fatal("settled handoff retained a draft or marker")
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
	run, err := h.Queries.GetAgentTask(t.Context(), parseUUID(f.task))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(run.Result), "pending_issue_reply") || scan.saved != 1 {
		t.Errorf("expected one scanner callback and no draft in the completed run, callbacks = %d", scan.saved)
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
		var receipt struct {
			Keys []string `json:"settled_issue_reply_keys"`
		}
		testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK).JSON(&receipt)
		if len(receipt.Keys) != 1 || receipt.Keys[0] != f.reply.IdempotencyKey {
			t.Errorf("completed without confirming the CLI key")
		}
	}
	f.checkHandoff(t)
}

func TestPendingIssueReplyResumesCommittedCompletion(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	// The second server commits completion and stops before the handler
	// checks whether the original POST handed off the review.
	result, err := json.Marshal(protocol.TaskCompletedPayload{Output: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := testHandler.TaskService.CompleteTaskWithTransition(t.Context(), parseUUID(f.task), result, "", "", "", false, "", "", f.reply); err != nil || !changed {
		t.Fatalf("completion changed=%t, err=%v", changed, err)
	}
	unrelated := f
	unrelated.reply.IdempotencyKey = protocol.TaskCommentKeyPrefix + strings.Repeat("a", 64)
	testutil.Call(t, testHandler.CompleteTask, unrelated.complete(t)).Want(http.StatusBadRequest)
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
	var posted CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusCreated).JSON(&posted)
	f.checkHandoff(t)
	var id string
	dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", f.reply.IssueID, f.leader).Scan(&id)
	testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, id)).Want(http.StatusOK)
	// Let the sweep retire the cancelled recipient's obligation before the
	// completion arrives. Pinning must not make that input look new.
	dbfx.Exec(t, "UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1", posted.ID)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	pinCommentCall(t, testHandler, http.MethodPost, posted.ID).Want(http.StatusOK)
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
			want := http.StatusOK
			if status == "completed" {
				want = http.StatusBadRequest // Completion never accepted this key.
			}
			testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(want)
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

func TestPendingIssueReplyDoesNotExposeDraftInRun(t *testing.T) {
	f := newPendingReview(t)
	var completed AgentTaskResponse
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK).JSON(&completed)
	check := func(step string, task AgentTaskResponse) {
		t.Helper()
		result, _ := task.Result.(map[string]any)
		for _, field := range []string{"pending_issue_reply", "pending_issue_replies"} {
			if _, ok := result[field]; ok {
				t.Errorf("%s returned the agent's private draft in %s", step, field)
			}
		}
		if step != "purge" && result["output"] != "done" {
			t.Errorf("%s dropped the provider's output", step)
		}
	}
	check("completion", completed)
	// An upgraded server can still read legacy results written with
	// private delivery metadata. Neither representation may leak.
	dbfx.Exec(t, `UPDATE agent_task_queue SET result=result ||
		'{"pending_issue_reply":{"content":"old"},"pending_issue_replies":[{"content":"old"}]}'::jsonb WHERE id=$1`, f.task)
	read := func(step string) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.reply.IssueID+"/task-runs", nil), "id", f.reply.IssueID)
		var runs []AgentTaskResponse
		testutil.Call(t, testHandler.ListTasksByIssue, req).Want(http.StatusOK).JSON(&runs)
		for _, run := range runs {
			if run.ID == f.task {
				check(step, run)
				return
			}
		}
		t.Fatalf("%s: completed run missing", step)
	}
	var comment CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusOK).JSON(&comment)
	path := "/api/comments/" + comment.ID
	edit := agentRequest(http.MethodPatch, path, map[string]any{"content": "Corrected finding"}, f.worker, f.task)
	testutil.Call(t, testHandler.UpdateComment, withURLParam(edit, "commentId", comment.ID)).Want(http.StatusOK)
	read("edit")
	testutil.Call(t, testHandler.DeleteComment, withURLParam(newRequest(http.MethodDelete, path, nil), "commentId", comment.ID)).Want(http.StatusNoContent)
	read("delete")
	if rec := purgeTranscript(t, f.task, testUserID); rec.Code != http.StatusOK {
		t.Fatalf("purge = %d %s", rec.Code, rec.Body.String())
	}
	read("purge")
}

type pauseCommentWrite struct {
	ready  chan struct{}
	resume chan struct{}
}

func (p pauseCommentWrite) ScanComment(ctx context.Context, _ pgtype.UUID, write CommentWrite, _ bool) (CommentWrite, func(context.Context, db.Comment)) {
	close(p.ready)
	select {
	case <-p.resume:
	case <-ctx.Done():
	}
	return write, nil
}

func TestPendingIssueReplyCancelledWhileWriting(t *testing.T) {
	for _, kind := range []string{"ordinary", "task key"} {
		t.Run(kind, func(t *testing.T) {
			f := newPendingReview(t)
			h := oneConnectionHandler(t)
			pause := pauseCommentWrite{make(chan struct{}), make(chan struct{})}
			h.SetCommentScanner(pause)
			req := f.post()
			if kind == "ordinary" {
				req.Header.Del(commentIdempotencyKeyHeader)
			}
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.CreateComment(w, req)
			}()
			select {
			case <-pause.ready:
			case <-done:
				t.Fatalf("comment did not reach the write: %d %s", w.Code, w.Body)
			}
			// A user withdraws the run after the author and thread were
			// checked, but before the comment commits.
			func() {
				defer close(pause.resume)
				testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, f.task)).Want(http.StatusOK)
			}()
			<-done
			if w.Code != http.StatusCreated {
				t.Fatalf("comment: %d %s", w.Code, w.Body)
			}
			testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
			if n := countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader); n != 0 {
				t.Fatal("cancelled run still dispatched a squad handoff")
			}
		})
	}
}

// A confirmed POST needs an independent recovery path even when the CLI has
// already stopped retrying and the authoring run is still working.
func TestPendingIssueReplyDrainAfterPostCommit(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	for range 2 {
		if err := testHandler.DrainTaskCommentHandoffs(t.Context(), 50); err != nil {
			t.Fatal(err)
		}
	}
	f.checkHandoff(t)
}

// The first recipient can be enqueued before an unavailable obligation
// store stops the second. A 200 would let the daemon discard its receipt.
func TestPendingIssueReplyPartialDelivery(t *testing.T) {
	f := newPendingReview(t)
	a := createHandlerTestAgent(t, "First reviewer", nil)
	b := createHandlerTestAgent(t, "Second reviewer", nil)
	f.reply.Content = "Please review [@A](mention://agent/" + a + ") [@B](mention://agent/" + b + ")"
	unblock := f.blockInsert(t, "comment_delivery_obligation", "NEW.agent_id = '"+b+"'::uuid")
	f.interruptPost(t)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusInternalServerError)
	if queuedTaskCountForAgentIssue(t, f.reply.IssueID, a) != 1 || queuedTaskCountForAgentIssue(t, f.reply.IssueID, b) != 0 {
		t.Fatal("expected only A to have received the review")
	}
	// Cancel the one accepted recipient before two other replicas
	// simultaneously resume the same comment.
	var id string
	dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", f.reply.IssueID, a).Scan(&id)
	testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, id)).Want(http.StatusOK)
	unblock()
	f.recoverTogether(t, b)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if got := queuedTaskCountForAgentIssue(t, f.reply.IssueID, a); got != 0 {
		t.Errorf("restarted the cancelled recipient, got %d queued runs", got)
	}
	if got := queuedTaskCountForAgentIssue(t, f.reply.IssueID, b); got != 1 {
		t.Errorf("runs for the interrupted recipient = %d, want 1", got)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id IN ($2,$3)", f.reply.IssueID, a, b); got != 2 {
		t.Fatalf("recipient runs = %d, want one cancelled and one queued", got)
	}
}

func (f pendingReview) recoverTogether(t *testing.T, agent string) {
	t.Helper()
	// Hold both replicas at the same recipient's admission without
	// depending on how quickly either request reaches the database.
	ready := make(chan struct{}, 2)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	done := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		h := oneConnectionHandler(t)
		h.DB = beforeRecipientAdmission{h.DB, parseUUID(agent), sync.OnceFunc(func() {
			ready <- struct{}{}
			<-resume
		})}
		h.Queries = db.New(h.DB)
		req := f.complete(t)
		go func() {
			w := httptest.NewRecorder()
			h.CompleteTask(w, req)
			done <- w
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case w := <-done:
			t.Fatalf("replica returned before admission: %d %s", w.Code, w.Body)
		}
	}
	release()
	for range 2 {
		if w := <-done; w.Code != http.StatusOK {
			t.Errorf("replay = %d %s", w.Code, w.Body)
		}
	}
}

func TestPendingIssueReplyReceiptForAnotherThread(t *testing.T) {
	f := newPendingReview(t)
	var posted CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusCreated).JSON(&posted)
	dbfx.Exec(t, "DELETE FROM comment WHERE id=$1", posted.ID)

	// The receipt outlives the comment. Its target must still match.
	f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Different thread", nil)
	dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusBadRequest)
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
		t.Fatal("recovered a reply under another parent")
	}
}

func TestPendingIssueReplyContextExhaustion(t *testing.T) {
	f := newPendingReview(t)
	other := f.reply
	other.Content = "More findings"
	other.IdempotencyKey = protocol.TaskCommentKeyPrefix + strings.Repeat("fe", 32)
	// The provider notice is normalized to a failure by /complete. Even
	// a replay of that failure must withdraw every key in the batch.
	for range 2 {
		req := daemonTaskRequest(t, "/api/daemon/tasks/"+f.task+"/complete-with-replies", f.task, map[string]any{
			"output":                "Prompt is too long. This conversation cannot be compacted.",
			"pending_issue_replies": []protocol.PendingIssueReply{f.reply, other},
		})
		var result struct {
			Status string `json:"status"`
			protocol.TaskReplyReceipt
		}
		testutil.Call(t, testHandler.CompleteTask, req).Want(http.StatusOK).JSON(&result)
		if result.Status != "failed" || !slices.Equal(result.SettledIssueReplyKeys, []string{f.reply.IdempotencyKey, other.IdempotencyKey}) {
			t.Fatalf("context exhaustion returned %s with %d keys, want failed with both keys", result.Status, len(result.SettledIssueReplyKeys))
		}
	}
	// The failure can leave a system diagnostic, never an answer or a
	// draft disguised as that diagnostic.
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1 AND (type='comment' OR content IN ($2,$3))", f.task, f.reply.Content, other.Content); n != 0 {
		t.Fatal("posted a failed run's reply")
	}
}

func TestPendingIssueReplyExpiredReceipt(t *testing.T) {
	f := newPendingReview(t)
	// Lose the acknowledgement for a batch. Only the first receipt expires
	// before the daemon reconnects. The other reply must not be repeated.
	second := f.reply
	second.Content = "One other finding"
	second.IdempotencyKey = protocol.TaskCommentKeyPrefix + strings.Repeat("aa", 32)
	complete := func() *http.Request {
		return daemonTaskRequest(t, "/api/daemon/tasks/"+f.task+"/complete-with-replies", f.task, map[string]any{
			"output": "done", "pending_issue_replies": []protocol.PendingIssueReply{f.reply, second},
		})
	}
	testutil.Call(t, testHandler.CompleteTask, complete()).Want(http.StatusOK)
	dbfx.Exec(t, "DELETE FROM comment_idempotency_receipt WHERE issue_id=$1 AND idempotency_key=$2", f.reply.IssueID, f.reply.IdempotencyKey)
	testutil.Call(t, testHandler.CompleteTask, complete()).Want(http.StatusBadRequest)
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 2 {
		t.Fatalf("comments after expiry = %d, want 2", n)
	}
}

func TestPendingIssueReplyMultipleThreads(t *testing.T) {
	f := newPendingReview(t)
	a := dbfx.Comment(t, f.reply.IssueID, "Check the design", nil)
	b := dbfx.Comment(t, f.reply.IssueID, "Check the tests", nil)
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id=$2, coalesced_comment_ids=ARRAY[$3::uuid],
		delivered_comment_ids=ARRAY[$2::uuid,$3::uuid] WHERE id=$1`, f.task, a, b)
	drafts := []protocol.PendingIssueReply{f.reply, f.reply, f.reply}
	drafts[0].ParentID = a
	drafts[1].ParentID, drafts[1].Content, drafts[1].IdempotencyKey = b, "Add a regression", protocol.TaskCommentKeyPrefix+strings.Repeat("aa", 32)
	drafts[2].ParentID, drafts[2].Content, drafts[2].IdempotencyKey = a, "One more finding", protocol.TaskCommentKeyPrefix+strings.Repeat("bb", 32)
	request := func(replies []protocol.PendingIssueReply) *http.Request {
		return daemonTaskRequest(t, "/api/daemon/tasks/"+f.task+"/complete-with-replies", f.task, map[string]any{
			"output": "done", "pending_issue_replies": replies,
		})
	}
	// Reject the entire ambiguous batch before committing the completion.
	testutil.Call(t, testHandler.CompleteTask, request([]protocol.PendingIssueReply{drafts[0], drafts[0]})).Want(http.StatusBadRequest)
	for range 2 {
		req := request(drafts)
		var got protocol.TaskReplyReceipt
		testutil.Call(t, testHandler.CompleteTask, req).Want(http.StatusOK).JSON(&got)
		if len(got.SettledIssueReplyKeys) != len(drafts) {
			t.Fatalf("confirmed %d of %d drafts", len(got.SettledIssueReplyKeys), len(drafts))
		}
		for i, draft := range drafts {
			if got.SettledIssueReplyKeys[i] != draft.IdempotencyKey {
				t.Fatalf("wrong receipt for draft %d", i)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1 AND parent_id=$2 AND content=$3", f.task, draft.ParentID, draft.Content); n != 1 {
				t.Fatalf("draft %d has %d replies, want 1", i, n)
			}
		}
	}
}

func TestPendingIssueReplyMustBelongToDeliveredBatch(t *testing.T) {
	f := newPendingReview(t)
	a := dbfx.Comment(t, f.reply.IssueID, "Delivered", nil)
	b := dbfx.Comment(t, f.reply.IssueID, "Deferred to a later turn", nil)
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id=$2, coalesced_comment_ids=ARRAY[$3::uuid],
		delivered_comment_ids=ARRAY[$2::uuid] WHERE id=$1`, f.task, a, b)
	f.reply.ParentID = b
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
		t.Error("a coalesced comment outside the delivered batch received a reply")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM comment_idempotency_receipt WHERE issue_id=$1 AND idempotency_key=$2", f.reply.IssueID, f.reply.IdempotencyKey); n != 0 {
		t.Error("claimed a receipt for an undelivered thread")
	}
}

func (f pendingReview) blockInsert(t *testing.T, table, condition string) func() {
	t.Helper()
	name := "interrupt_admission_" + strings.ReplaceAll(f.task, "-", "")
	if err := testutil.ExecDDL(t.Context(), testPool, `
		CREATE FUNCTION `+name+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'interrupted admission'; END $$;
		CREATE TRIGGER `+name+` BEFORE INSERT ON `+table+`
		FOR EACH ROW WHEN (NEW.issue_id = '`+f.reply.IssueID+`'::uuid AND `+condition+`)
		EXECUTE FUNCTION `+name+`();
	`); err != nil {
		t.Fatal(err)
	}
	unblock := sync.OnceFunc(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, `
			DROP TRIGGER IF EXISTS `+name+` ON `+table+`;
			DROP FUNCTION IF EXISTS `+name+`();
		`); err != nil {
			t.Errorf("restore admissions: %v", err)
		}
	})
	t.Cleanup(unblock)
	return unblock
}

// During an upgrade a replica that predates reply recovery can clear the
// log or delete the task or parent after another replica reads its draft.
func TestPendingIssueReplyLegacyCleanupDuringPost(t *testing.T) {
	for _, action := range []string{"clear log", "delete task", "delete parent", "tombstone parent"} {
		t.Run(action, func(t *testing.T) {
			f := newPendingReview(t)
			f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Please review", nil)
			dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
			unblock := f.blockInsert(t, "comment", "NEW.source_task_id = '"+f.task+"'::uuid")
			testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
			unblock()
			ctx := t.Context()
			reports, err := testHandler.Queries.ListPendingReports(ctx, parseUUID(f.reply.IssueID))
			if err != nil || len(reports) != 1 || reports[0].ReplyPosted {
				t.Fatalf("want one unposted reply, got %d reports, err=%v", len(reports), err)
			}

			// Block the poster on the issue after it read the draft and its task.
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var holder int
			if err := tx.QueryRow(ctx, "SELECT pg_backend_pid() FROM issue WHERE id=$1 FOR NO KEY UPDATE", f.reply.IssueID).Scan(&holder); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := testHandler.TaskService.RetryPendingIssueReply(ctx, reports[0])
				done <- err
			}()
			if waitForWaiterPIDBlockedBy(t, holder, 2*time.Minute) == 0 {
				t.Fatal("poster never reached the issue lock")
			}
			// Replicate the old cleanup without touching the new table.
			stmt, id := "DELETE FROM agent_task_queue WHERE id=$1", f.task
			switch action {
			case "clear log":
				stmt = "UPDATE agent_task_queue SET transcript_purged_at=now(), result=result-'output' WHERE id=$1"
			case "delete parent":
				stmt, id = "DELETE FROM comment WHERE id=$1", f.reply.ParentID
			case "tombstone parent":
				stmt, id = "UPDATE comment SET deleted_at=now(), content='' WHERE id=$1", f.reply.ParentID
			}
			if _, err := tx.Exec(ctx, stmt, id); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
				t.Error("published a withdrawn draft")
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE task_id=$1", f.task); n != 0 {
				t.Error("retained a withdrawn draft")
			}
			if reports, err := testHandler.Queries.ListPendingReports(ctx, parseUUID(f.reply.IssueID)); err != nil || len(reports) != 0 {
				t.Errorf("reports after withdrawal = %d, err=%v", len(reports), err)
			}
		})
	}
}

func TestPendingIssueReplyBusyParentRetriesCompletion(t *testing.T) {
	f := newPendingReview(t)
	f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Review this", nil)
	dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), "SELECT id FROM comment WHERE id=$1 FOR UPDATE", f.reply.ParentID); err != nil {
		t.Fatal(err)
	}
	// The delete holds the parent and may need the task. Completion must
	// release the task instead of waiting in the opposite order.
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusInternalServerError)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	f.checkHandoff(t)
}

func TestPendingIssueReplyDeletedParentBeforeCompletion(t *testing.T) {
	for _, action := range []string{"delete", "tombstone"} {
		t.Run(action, func(t *testing.T) {
			tombstone := action == "tombstone"
			f := newPendingReview(t)
			f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Review this", nil)
			dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
			if tombstone {
				dbfx.Exec(t, "UPDATE comment SET deleted_at=now(), content='' WHERE id=$1", f.reply.ParentID)
			} else {
				dbfx.Exec(t, "DELETE FROM comment WHERE id=$1", f.reply.ParentID)
			}
			for range 2 {
				testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
				t.Error("posted under deleted parent")
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE task_id=$1", f.task); n != 0 {
				t.Error("kept a draft after parent deletion")
			}
		})
	}
}

func TestPendingIssueReplyPurgeWithdrawsUnpostedDraft(t *testing.T) {
	f := newPendingReview(t)
	restore := f.blockInsert(t, "comment", "NEW.source_task_id = '"+f.task+"'::uuid")
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	restore()
	reports, err := testHandler.Queries.ListPendingReports(t.Context(), parseUUID(f.reply.IssueID))
	if err != nil || len(reports) != 1 || reports[0].ReplyPosted {
		t.Fatalf("want one unposted reply, got %d reports, err=%v", len(reports), err)
	}
	if rec := purgeTranscript(t, f.task, testUserID); rec.Code != http.StatusOK {
		t.Fatalf("purge = %d %s", rec.Code, rec.Body)
	}
	// A sweeper may have read the reservation before the log was cleared.
	if handled, err := testHandler.TaskService.RetryPendingIssueReply(t.Context(), reports[0]); err != nil || handled {
		t.Fatalf("purged draft was still available: handled=%v, err=%v", handled, err)
	}
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", f.task); n != 0 {
		t.Error("posted a purged draft on replay")
	}
}

func TestPendingIssueReplyPinnedBeforeHandoff(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	var comment CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusOK).JSON(&comment)
	pinCommentCall(t, testHandler, http.MethodPost, comment.ID).Want(http.StatusOK)

	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if err := testHandler.DrainTaskCommentHandoffs(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	f.checkHandoff(t)
}

func TestPendingIssueReplyEditedBeforeHandoff(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	var comment CommentResponse
	testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusOK).JSON(&comment)
	edit := agentRequest(http.MethodPatch, "/api/comments/"+comment.ID, map[string]any{"content": "/note withdrawn"}, f.worker, f.task)
	testutil.Call(t, testHandler.UpdateComment, withURLParam(edit, "commentId", comment.ID)).Want(http.StatusOK)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	if err := testHandler.DrainTaskCommentHandoffs(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
		t.Fatal("dispatched an obsolete comment revision")
	}
}

func TestPendingIssueReplySupersededSource(t *testing.T) {
	for _, by := range []string{"new edit", "task removal"} {
		t.Run(by, func(t *testing.T) {
			f := newPendingReview(t)
			f.interruptPost(t)
			var comment CommentResponse
			testutil.Call(t, testHandler.CreateComment, f.post()).Want(http.StatusOK).JSON(&comment)
			if by == "new edit" {
				dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", f.task)
				next := dbfx.Task(t, f.worker, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": f.reply.IssueID, "status": "running"})
				edit := agentRequest(http.MethodPatch, "/api/comments/"+comment.ID, map[string]any{"content": "/note withdrawn"}, f.worker, next)
				testutil.Call(t, testHandler.UpdateComment, withURLParam(edit, "commentId", comment.ID)).Want(http.StatusOK)
			} else {
				dbfx.Exec(t, "DELETE FROM agent_task_queue WHERE id=$1", f.task)
			}
			if err := testHandler.DrainTaskCommentHandoffs(t.Context(), 50); err != nil {
				t.Fatal(err)
			}
			if countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
				t.Fatal("dispatched a post that no longer belongs to its task")
			}
			if dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE comment_id=$1", comment.ID) != 0 {
				t.Fatal("retained an obsolete handoff")
			}
		})
	}
}

type interruptedRecipientRead struct {
	dbExecutor
	target pgtype.UUID
}

func (r interruptedRecipientRead) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: HasPendingTaskForIssueAndAgentExcludingTriggerCommentInThread ") && args[1] == r.target {
		return errorRow{err: context.DeadlineExceeded}
	}
	return r.dbExecutor.QueryRow(ctx, sql, args...)
}

func TestPendingIssueReplyRoutingReadInterrupted(t *testing.T) {
	f := newPendingReview(t)
	a := createHandlerTestAgent(t, "Design", nil)
	b := createHandlerTestAgent(t, "Tests", nil)
	f.reply.Content = "[@A](mention://agent/" + a + ") [@B](mention://agent/" + b + ")"
	f.interruptPost(t)
	h := oneConnectionHandler(t)
	h.DB = interruptedRecipientRead{h.DB, parseUUID(b)}
	h.Queries = db.New(h.DB)
	testutil.Call(t, h.CompleteTask, f.complete(t)).Want(http.StatusInternalServerError)
	testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	for _, agent := range []string{a, b} {
		if n := queuedTaskCountForAgentIssue(t, f.reply.IssueID, agent); n != 1 {
			t.Errorf("agent %s has %d runs, want one", agent, n)
		}
	}
	if countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
		t.Error("a transient read failure caused a fallback handoff")
	}
}

func TestPendingIssueReplyRollingPost(t *testing.T) {
	f := newPendingReview(t)
	f.interruptPost(t)
	// A replica from before reply recovery committed only the ordinary
	// idempotency receipt. It stopped before starting the leader.
	dbfx.Exec(t, "DELETE FROM task_comment_delivery WHERE task_id=$1", f.task)
	for range 2 {
		testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
	}
	f.checkHandoff(t)
}

type beforeRecipientAdmission struct {
	dbExecutor
	agent  pgtype.UUID
	before func()
}

func (r beforeRecipientAdmission) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: UpsertCommentDeliveryObligation ") && slices.Contains(args, any(r.agent)) {
		r.before()
	}
	return r.dbExecutor.QueryRow(ctx, sql, args...)
}

func TestPendingIssueReplyInterruptedSweepLeavesNextHandoffDue(t *testing.T) {
	f := newPendingReview(t)
	for range 2 {
		id := dbfx.Comment(t, f.reply.IssueID, f.reply.Content, testutil.Cols{
			"author_type": "agent", "author_id": f.worker, "source_task_id": f.task,
		})
		if err := testHandler.Queries.RecordTaskCommentHandoff(t.Context(), db.RecordTaskCommentHandoffParams{
			WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(id),
		}); err != nil {
			t.Fatal(err)
		}
	}
	dbfx.Exec(t, "UPDATE task_comment_delivery SET next_attempt_at='-infinity' WHERE task_id=$1", f.task)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := oneConnectionHandler(t)
	h.DB = beforeRecipientAdmission{h.DB, parseUUID(f.leader), cancel}
	h.Queries = db.New(h.DB)
	// Exhaust the sweep's budget during its first attempt. Only that row
	// should be backed off, even when both fit in a single batch.
	if err := h.DrainTaskCommentHandoffs(ctx, 50); err == nil || ctx.Err() == nil {
		t.Fatal("the drain did not stop at the first admission")
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE task_id=$1 AND next_attempt_at='-infinity'", f.task); got != 1 {
		t.Fatalf("untouched handoffs still due = %d, want 1", got)
	}
}

func TestPendingIssueReplyCancelledDuringAdmission(t *testing.T) {
	f := newPendingReview(t)
	a := createHandlerTestAgent(t, "Reviewer", nil)
	f.reply.Content = "Check this [@A](mention://agent/" + a + ")"
	h := oneConnectionHandler(t)
	var cancelled bool
	h.DB = beforeRecipientAdmission{h.DB, parseUUID(a), sync.OnceFunc(func() {
		// The original POST already read the author's originator. Withdraw
		// the run before the first recipient's obligation is admitted.
		testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, f.task)).Want(http.StatusOK)
		cancelled = true
	})}
	h.Queries = db.New(h.DB)
	testutil.Call(t, h.CreateComment, f.post()).Want(http.StatusCreated)
	if !cancelled {
		t.Fatal("the POST never reached admission")
	}
	if err := testHandler.DrainTaskCommentHandoffs(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if queuedTaskCountForAgentIssue(t, f.reply.IssueID, a) != 0 || countQueuedLeaderTasksForIssue(t, f.reply.IssueID, f.leader) != 0 {
		t.Error("the cancelled author still started a handoff")
	}
}

func TestPendingIssueReplyWithdrawnOnDeletion(t *testing.T) {
	for _, owner := range []string{"task", "issue", "parent"} {
		t.Run(owner, func(t *testing.T) {
			f := newPendingReview(t)
			if owner == "parent" {
				f.reply.ParentID = dbfx.Comment(t, f.reply.IssueID, "Please review", nil)
				dbfx.Exec(t, "UPDATE agent_task_queue SET trigger_comment_id=$2 WHERE id=$1", f.task, f.reply.ParentID)
			}
			restore := f.blockInsert(t, "comment", "NEW.source_task_id = '"+f.task+"'::uuid")
			testutil.Call(t, testHandler.CompleteTask, f.complete(t)).Want(http.StatusOK)
			restore()
			pending := func() int {
				return dbfx.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE task_id=$1 AND draft IS NOT NULL", f.task)
			}
			if pending() != 1 {
				t.Fatal("missing private draft before deletion")
			}
			var err error
			switch owner {
			case "parent":
				req := newRequest(http.MethodDelete, "/api/comments/"+f.reply.ParentID, nil)
				testutil.Call(t, testHandler.DeleteComment, withURLParam(req, "commentId", f.reply.ParentID)).Want(http.StatusNoContent)
			case "task":
				err = testHandler.Queries.DeleteTaskBatch(t.Context(), []pgtype.UUID{parseUUID(f.task)})
			case "issue":
				err = testHandler.Queries.DeleteIssue(t.Context(), db.DeleteIssueParams{
					ID: parseUUID(f.reply.IssueID), WorkspaceID: parseUUID(testWorkspaceID),
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			if pending() != 0 {
				t.Fatal("pending reply survived deletion")
			}
		})
	}
}
