package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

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

// TestDispatchSynthesizedComment_ParentLoadFailureWakesNobody: the parent
// comment is what routes a guest worker's refused hand-off to the guest squad's
// leader. When it cannot be read, the hand-off must not go to the leader of the
// squad the issue is assigned to.
func TestDispatchSynthesizedComment_ParentLoadFailureWakesNobody(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newGuestSquadFixture(t, "squad")
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, fx.workerTaskID)
	commentID := dbfx.Comment(t, fx.issueID, "done "+mention(unknownAgentID), testutil.Cols{
		"author_type": "agent", "author_id": fx.workerID, "parent_id": fx.delegationID, "source_task_id": fx.workerTaskID,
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
	requireQueuedRuns(t, fx.issueID, nil)

	testHandler.DispatchSynthesizedCommentTriggers(ctx, issue, comment)
	requireQueuedRuns(t, fx.issueID, []wokenRun{{fx.guestLeaderID, fx.guestSquadID}})
}

// completeSynthesizedRun completes a run that posted no comment and checks its
// output was saved as one, so an "enqueued nothing" assertion is not vacuous.
func completeSynthesizedRun(t *testing.T, taskID, issueID, authorID, output string) {
	t.Helper()
	if w := completeTaskViaHandler(t, taskID, output); w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_id = $2 AND source_task_id = $3`, issueID, authorID, taskID); n != 1 {
		t.Fatalf("synthesized comments = %d, want 1", n)
	}
}
