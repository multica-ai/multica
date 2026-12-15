package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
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
