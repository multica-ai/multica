package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestCompleteTask_SynthesizedCommentDispatchesMentionedAgent covers the
// completion fallback end to end: an agent that never posted its own comment
// gets one synthesized from its final output, and an @mention inside that
// output must wake the mentioned agent exactly as the same text posted through
// the API would.
//
// It deliberately drives the real daemon completion endpoint instead of calling
// DispatchSynthesizedCommentTriggers directly: this is the only shape that
// exercises handler.New's CommentTriggers wiring, createAgentComment, the port
// implementation and the enqueue together, so dropping
// `taskSvc.CommentTriggers = h` makes it fail.
func TestCompleteTask_SynthesizedCommentDispatchesMentionedAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	authorID := createHandlerTestAgent(t, "Completion Comment Author", nil)
	targetID := createHandlerTestAgent(t, "Completion Comment Target", nil)
	issueID := dbfx.Issue(t, "completion synthesized comment trigger", testutil.Cols{
		"status":        "in_progress",
		"assignee_type": "agent",
		"assignee_id":   authorID,
	})
	// The authoring run: its id becomes the synthesized comment's
	// source_task_id, which is how the pipeline learns the human at the top of
	// the chain (A2A authorization) and which run must not be re-entered.
	taskID := dbfx.Task(t, authorID, testutil.Cols{
		"runtime_id":          testRuntimeID,
		"issue_id":            issueID,
		"status":              "running",
		"started_at":          testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	w := completeTaskViaHandler(t, taskID,
		"done. [@Target](mention://agent/"+targetID+") please take the follow-up")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// The fallback comment exists, so a silent no-op elsewhere cannot make the
	// enqueue assertions below vacuous.
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, authorID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
	if n := queuedTaskCountForAgentIssue(t, issueID, targetID); n != 1 {
		t.Fatalf("mentioned agent has %d queued tasks, want 1", n)
	}
	if n := pendingTaskCountForAgentIssue(t, issueID, authorID); n != 0 {
		t.Fatalf("authoring agent has %d pending tasks, want 0", n)
	}
}

// The sweep dispatches a final reply again when the server that wrote it seems to
// have stopped halfway. The mentioned agent runs once, however far it got.
func TestDispatchSynthesizedCommentTriggers_Again(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, status := range []string{"queued", "running", "completed"} {
		t.Run(status, func(t *testing.T) {
			authorID := createHandlerTestAgent(t, "Again Author "+status, nil)
			targetID := createHandlerTestAgent(t, "Again Target "+status, nil)
			issueID := dbfx.Issue(t, "dispatch again "+status, testutil.Cols{"status": "in_progress"})
			taskID := dbfx.Task(t, authorID, testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": issueID, "status": "running",
				"started_at":         testutil.Raw("now() - interval '1 minute'"),
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			})
			if w := completeTaskViaHandler(t, taskID, "[@Target](mention://agent/"+targetID+") please check"); w.Code != http.StatusOK {
				t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
			}
			issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			reply, err := testHandler.Queries.GetComment(t.Context(), service.FinalReplyID(parseUUID(taskID)))
			if err != nil {
				t.Fatal(err)
			}
			taken, err := testHandler.Queries.IsCommentTakenUp(t.Context(), db.IsCommentTakenUpParams{IssueID: issue.ID, CommentID: reply.ID})
			if err != nil || !taken {
				t.Fatalf("taken up = %t, err %v; want true", taken, err)
			}
			if status != "queued" {
				dbfx.Exec(t, `
					UPDATE agent_task_queue SET status = $2, dispatched_at = clock_timestamp(), started_at = clock_timestamp(),
						completed_at = CASE WHEN $2 = 'completed' THEN clock_timestamp() END, delivered_comment_ids = ARRAY[trigger_comment_id]
					WHERE agent_id = $1`, targetID, status)
			}
			for range 2 {
				testHandler.DispatchSynthesizedCommentTriggers(t.Context(), issue, reply)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, targetID); n != 1 {
				t.Fatalf("the mentioned agent has %d runs, want 1", n)
			}
		})
	}
}

// TestCompleteTask_SynthesizedCommentWakesSquadLeaderFromWorkerOutput is the
// synthesized-comment twin of
// TestCreateComment_DualRoleAgentWorkerCommentWakesLeader: agent L leads squad
// S and also runs worker tasks for it, and completing such a worker task whose
// output @mentions S must still queue the leader role. Suppressing the
// comment's author wholesale would kill this legitimate worker→leader wake-up.
func TestCompleteTask_SynthesizedCommentWakesSquadLeaderFromWorkerOutput(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(fx.Issue.ID)

	var runtimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id FROM agent WHERE id = $1`, fx.LeaderID).Scan(&runtimeID); err != nil {
		t.Fatalf("load runtime: %v", err)
	}
	// The latest task for (issue, leader) is a same-squad WORKER task, which is
	// what makes the leader's own @S mention a coordination wake-up instead of
	// a self-trigger.
	taskID := dbfx.Task(t, fx.LeaderID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"status":              "running",
		"is_leader_task":      false,
		"squad_id":            fx.SquadID,
		"started_at":          testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	w := completeTaskViaHandler(t, taskID,
		"worker done — [@Squad](mention://squad/"+fx.SquadID+") what is next?")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var leaderTasks int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued' AND is_leader_task = TRUE
	`, issueID, fx.LeaderID).Scan(&leaderTasks); err != nil {
		t.Fatalf("count leader tasks: %v", err)
	}
	if leaderTasks != 1 {
		t.Fatalf("after a worker result mentioning its own squad: expected 1 queued leader task, got %d", leaderTasks)
	}
}

// TestCompleteTask_SynthesizedCommentDoesNotWakeItsAuthor pins the other side
// of the same rule: an author @mentioning itself in its final output is
// suppressed by the pipeline's A2A guard (which matches the mention against the
// comment's source_task_id), not by any author filter in the dispatch wrapper.
func TestCompleteTask_SynthesizedCommentDoesNotWakeItsAuthor(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	authorID := createHandlerTestAgent(t, "Self Mention Author", nil)
	issueID := dbfx.Issue(t, "completion self mention", testutil.Cols{
		"status":        "in_progress",
		"assignee_type": "agent",
		"assignee_id":   authorID,
	})
	taskID := dbfx.Task(t, authorID, testutil.Cols{
		"runtime_id":          testRuntimeID,
		"issue_id":            issueID,
		"status":              "running",
		"started_at":          testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	w := completeTaskViaHandler(t, taskID,
		"wrapping up. [@Me](mention://agent/"+authorID+") — no further action needed")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, authorID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
	if n := pendingTaskCountForAgentIssue(t, issueID, authorID); n != 0 {
		t.Fatalf("self-mentioning author has %d pending tasks, want 0", n)
	}
}

// newSynthesizedSquadWorkerFixture creates a squad-assigned issue and a running
// worker task for fx.OtherID, the shape whose completion synthesizes a comment
// on a squad-assigned issue. Task and comment rows on the fixture issue are
// deleted before the fixture's own issue/squad cleanup.
func newSynthesizedSquadWorkerFixture(t *testing.T) (squadCommentTriggerFixture, string) {
	t.Helper()
	ctx := context.Background()
	fx := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(fx.Issue.ID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	var runtimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id FROM agent WHERE id = $1`, fx.OtherID).Scan(&runtimeID); err != nil {
		t.Fatalf("load worker runtime: %v", err)
	}
	taskID := dbfx.Task(t, fx.OtherID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"status":              "running",
		"is_leader_task":      false,
		"started_at":          testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})
	return fx, taskID
}

func countQueuedLeaderTasksForIssue(t *testing.T, issueID, leaderID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued' AND is_leader_task = TRUE
	`, issueID, leaderID).Scan(&n); err != nil {
		t.Fatalf("count queued leader tasks: %v", err)
	}
	return n
}

// TestCompleteTask_SynthesizedCommentWithoutMentionDoesNotWakeSquadLeader pins
// the no-mention skip: an agent that completes a worker task on a
// squad-assigned issue without posting its own comment and without any explicit
// @agent / @squad mention in its output must not implicitly wake the squad
// leader.
func TestCompleteTask_SynthesizedCommentWithoutMentionDoesNotWakeSquadLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx, taskID := newSynthesizedSquadWorkerFixture(t)
	issueID := uuidToString(fx.Issue.ID)

	w := completeTaskViaHandler(t, taskID, "worker done — no follow-up needed")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, fx.OtherID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
	if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != 0 {
		t.Fatalf("no-mention synthesized completion queued %d leader tasks, want 0", n)
	}
}

// TestCompleteTask_SynthesizedCommentExplicitMentionQueuesTarget pins the
// positive path on a squad-assigned issue: an explicit agent mention in the
// synthesized output still queues the mentioned agent, without also waking the
// squad leader.
func TestCompleteTask_SynthesizedCommentExplicitMentionQueuesTarget(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	targetID := createHandlerTestAgent(t, "Synthesized Mention Target", nil)
	fx, taskID := newSynthesizedSquadWorkerFixture(t)
	issueID := uuidToString(fx.Issue.ID)

	w := completeTaskViaHandler(t, taskID,
		"done. [@Target](mention://agent/"+targetID+") please take over")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := queuedTaskCountForAgentIssue(t, issueID, targetID); n != 1 {
		t.Fatalf("mentioned target has %d queued tasks, want 1", n)
	}
	if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != 0 {
		t.Fatalf("explicit-mention synthesized completion queued %d leader tasks, want 0", n)
	}
}

// TestCompleteTask_SynthesizedCommentRefusedMentionFallsBackToSquadLeader
// covers the preserved all-refused fallback: when a synthesized completion
// comment carries explicit mentions and every one is refused, it still falls
// back to the assigned squad leader so the worker handoff is not silently lost.
func TestCompleteTask_SynthesizedCommentRefusedMentionFallsBackToSquadLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx, taskID := newSynthesizedSquadWorkerFixture(t)
	issueID := uuidToString(fx.Issue.ID)

	// A well-formed id with no agent in this workspace resolves to a blocked
	// mention, so every explicit target is refused.
	w := completeTaskViaHandler(t, taskID,
		"done. [@Ghost](mention://agent/00000000-0000-0000-0000-000000000001) please check")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, fx.OtherID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
	if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != 1 {
		t.Fatalf("all-refused synthesized completion queued %d leader tasks, want 1", n)
	}
}

// TestCompleteTask_SynthesizedCommentRefusedMentionFallsBackToGuestSquadLeader
// proves the all-refused fallback still uses the reply's parent comment: a
// worker of a guest squad (the issue is assigned to a member) completes a task
// triggered by the guest leader's delegation comment, and its final output
// carries only a refused mention. The fallback must wake that guest squad's
// leader through the thread-parent route, which is only reachable when the
// dispatcher loads the synthesized comment's parent.
func TestCompleteTask_SynthesizedCommentRefusedMentionFallsBackToGuestSquadLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(fx.Issue.ID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	// Member-assigned issue: the assigned-squad fallback cannot fire, so only
	// the parent-dependent guest squad-leader fallback can wake the leader.
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1`, issueID, testUserID)
	leaderTaskID := dbfx.Task(t, fx.LeaderID, testutil.Cols{
		"runtime_id":          testRuntimeID,
		"issue_id":            issueID,
		"status":              "completed",
		"is_leader_task":      true,
		"squad_id":            fx.SquadID,
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})
	delegationID := dbfx.Comment(t, issueID, "delegate to guest worker", testutil.Cols{
		"author_type":    "agent",
		"author_id":      fx.LeaderID,
		"source_task_id": leaderTaskID,
	})
	workerTaskID := dbfx.Task(t, fx.OtherID, testutil.Cols{
		"runtime_id":          testRuntimeID,
		"issue_id":            issueID,
		"status":              "running",
		"is_leader_task":      false,
		"trigger_comment_id":  delegationID,
		"squad_id":            fx.SquadID,
		"started_at":          testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	w := completeTaskViaHandler(t, workerTaskID,
		"done. [@Ghost](mention://agent/00000000-0000-0000-0000-000000000001) please check")
	if w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, fx.OtherID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
	if n := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued' AND is_leader_task = TRUE AND squad_id = $3
	`, issueID, fx.LeaderID, fx.SquadID); n != 1 {
		t.Fatalf("all-refused synthesized completion queued %d guest leader tasks, want 1", n)
	}
}

// TestCreateComment_PlainCommentStillWakesSquadLeader guards the explicit
// comment path: the no-mention skip applies to synthesized completion comments
// only, so a member's plain comment on the same squad-assigned issue must still
// wake the squad leader through the implicit fallback.
func TestCreateComment_PlainCommentStillWakesSquadLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(fx.Issue.ID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})

	w := httptest.NewRecorder()
	r := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "any update on this?",
	})
	r = withURLParam(r, "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != 1 {
		t.Fatalf("plain member comment queued %d leader tasks, want 1", n)
	}
}

// TestCompleteTask_SynthesizedCommentMemberOrAllMentionOnlyDoesNotWakeLeader
// pins the narrow mention semantics for synthesized output that mentions only
// people or @all: neither is an explicit @agent / @squad mention, so the
// comment is saved and no implicit squad-leader fallback runs.
func TestCompleteTask_SynthesizedCommentMemberOrAllMentionOnlyDoesNotWakeLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "member mention only",
			content: "FYI [@Human](mention://member/" + testUserID + ") please take a look",
		},
		{
			name:    "all mention only",
			content: "[@all](mention://all/all) heads up",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx, taskID := newSynthesizedSquadWorkerFixture(t)
			issueID := uuidToString(fx.Issue.ID)

			w := completeTaskViaHandler(t, taskID, tc.content)
			if w.Code != http.StatusOK {
				t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id=$1 AND author_id=$2 AND type='comment'`, issueID, fx.OtherID); n != 1 {
				t.Fatalf("synthesized comments = %d, want 1", n)
			}
			if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != 0 {
				t.Fatalf("non-agent mention synthesized completion queued %d leader tasks, want 0", n)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued'`, issueID); n != 0 {
				t.Fatalf("non-agent mention synthesized completion queued %d tasks, want 0", n)
			}
		})
	}
}

// TestCompleteTask_SynthesizedSelfMentionDoesNotWakeAssignedLeader covers final
// outputs whose only mention is the author itself. The run is already finished
// when they are routed, so the mention is refused, but it is not a hand-off that
// failed: neither the assigned squad's leader nor, for a guest squad's leader,
// an unrelated squad's leader may be woken by it.
func TestCompleteTask_SynthesizedSelfMentionDoesNotWakeAssignedLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ghost := " " + mention("00000000-0000-4000-8000-000000000001")

	for _, tc := range []struct {
		name, extra string
		wantLeader  int
	}{
		{"worker mentions itself", "", 0},
		{"worker mentions itself and an unknown agent", ghost, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx, taskID := newSynthesizedSquadWorkerFixture(t)
			issueID := uuidToString(fx.Issue.ID)
			completeSynthesizedRun(t, taskID, issueID, fx.OtherID, "summary by "+mention(fx.OtherID)+tc.extra)
			if n := countQueuedLeaderTasksForIssue(t, issueID, fx.LeaderID); n != tc.wantLeader {
				t.Fatalf("assigned leader has %d queued tasks, want %d", n, tc.wantLeader)
			}
			if n := pendingTaskCountForAgentIssue(t, issueID, fx.OtherID); n != 0 {
				t.Fatalf("author has %d pending tasks, want 0", n)
			}
		})
	}

	for _, target := range []string{"squad", "agent"} {
		t.Run("guest leader mentions its own "+target, func(t *testing.T) {
			fx := newGuestSquadFixture(t)
			taskID := dbfx.Task(t, fx.guestLeaderID, testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": fx.issueID, "status": "running",
				"is_leader_task": true, "squad_id": fx.guestSquadID,
				"started_at":         testutil.Raw("now() - interval '1 minute'"),
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			})
			targetID := fx.guestSquadID
			if target == "agent" {
				targetID = fx.guestLeaderID
			}
			completeSynthesizedRun(t, taskID, fx.issueID, fx.guestLeaderID, "summary by [@Guest](mention://"+target+"/"+targetID+")")
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, fx.issueID); n != 0 {
				t.Fatalf("self-mention queued %d tasks, want 0", n)
			}
		})
	}
}

// TestDispatchSynthesizedComment_ParentLoadFailureWakesNobody: the parent
// comment is what routes a guest worker's refused hand-off to the guest squad's
// leader. When it cannot be read, the hand-off must not go to the leader of the
// squad the issue is assigned to.
func TestDispatchSynthesizedComment_ParentLoadFailureWakesNobody(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newGuestSquadFixture(t)
	leaderTaskID := dbfx.Task(t, fx.guestLeaderID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": fx.issueID, "status": "completed",
		"is_leader_task": true, "squad_id": fx.guestSquadID,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	delegationID := dbfx.Comment(t, fx.issueID, "please take this", testutil.Cols{
		"author_type": "agent", "author_id": fx.guestLeaderID, "source_task_id": leaderTaskID,
	})
	workerTaskID := dbfx.Task(t, fx.workerID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": fx.issueID, "status": "completed",
		"trigger_comment_id": delegationID, "squad_id": fx.guestSquadID,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	commentID := dbfx.Comment(t, fx.issueID, "done "+mention("00000000-0000-4000-8000-000000000001"), testutil.Cols{
		"author_type": "agent", "author_id": fx.workerID, "parent_id": delegationID, "source_task_id": workerTaskID,
	})
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(fx.issueID))
	if err != nil {
		t.Fatal(err)
	}
	comment, err := testHandler.Queries.GetComment(ctx, parseUUID(commentID))
	if err != nil {
		t.Fatal(err)
	}

	broken := *testHandler
	broken.Queries = db.New(failQueryDBTX{DBTX: testPool, failOn: "-- name: GetCommentInWorkspace :one", err: errors.New("database unavailable")})
	broken.DispatchSynthesizedCommentTriggers(ctx, issue, comment)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, fx.issueID); n != 0 {
		t.Fatalf("dispatch without a readable parent queued %d tasks, want 0", n)
	}

	testHandler.DispatchSynthesizedCommentTriggers(ctx, issue, comment)
	if n := countQueuedLeaderTasksForIssue(t, fx.issueID, fx.guestLeaderID); n != 1 {
		t.Fatalf("guest leader has %d queued tasks once the parent is readable, want 1", n)
	}
}

// guestSquadFixture is an issue assigned to one squad with a second, guest squad
// working on it.
type guestSquadFixture struct {
	issueID, guestSquadID, guestLeaderID, workerID string
}

func newGuestSquadFixture(t *testing.T) guestSquadFixture {
	t.Helper()
	assigned := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(assigned.Issue.ID)
	guestLeaderID := createHandlerTestAgent(t, "Guest Squad Leader", nil)
	guestSquadID := dbfx.Squad(t, "Guest squad", guestLeaderID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
	return guestSquadFixture{issueID: issueID, guestSquadID: guestSquadID, guestLeaderID: guestLeaderID, workerID: assigned.OtherID}
}

// completeSynthesizedRun completes a run that posted no comment and checks its
// output was saved as one, so an "enqueued nothing" assertion is not vacuous.
func completeSynthesizedRun(t *testing.T, taskID, issueID, authorID, output string) {
	t.Helper()
	if w := completeTaskViaHandler(t, taskID, output); w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_id = $2 AND type = 'comment'`, issueID, authorID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
}
