package handler

import (
	"context"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type agentCommentLoopCapFixture struct {
	authorID  string
	targetID  string
	issueID   string
	runtimeID string
	issue     db.Issue
}

func newAgentCommentLoopCapFixture(t *testing.T) agentCommentLoopCapFixture {
	t.Helper()
	ctx := context.Background()
	authorID := createHandlerTestAgent(t, "comment loop cap author", nil)
	targetID := createHandlerTestAgent(t, "comment loop cap target", nil)
	var runtimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id FROM agent WHERE id = $1`, targetID).Scan(&runtimeID); err != nil {
		t.Fatalf("load target runtime: %v", err)
	}
	issueID := dbfx.Issue(t, "agent comment loop cap", testutil.Cols{
		"status":        "in_progress",
		"assignee_type": "agent",
		"assignee_id":   targetID,
	})
	t.Cleanup(func() {
		testPool.Exec(ctx, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
		testPool.Exec(ctx, `DELETE FROM comment_delivery_obligation WHERE issue_id = $1`, issueID)
		testPool.Exec(ctx, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	issue, err := testHandler.Queries.GetIssue(ctx, util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	return agentCommentLoopCapFixture{
		authorID: authorID, targetID: targetID, issueID: issueID, runtimeID: runtimeID, issue: issue,
	}
}

func seedAgentCommentRunHistory(t *testing.T, fx agentCommentLoopCapFixture, authorType, authorID string, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		commentID := dbfx.Comment(t, fx.issueID, fmt.Sprintf("handoff %d", i), testutil.Cols{
			"author_type": authorType,
			"author_id":   authorID,
			"created_at":  testutil.Raw("now() - interval '5 minutes'"),
		})
		dbfx.Task(t, fx.targetID, testutil.Cols{
			"runtime_id":         fx.runtimeID,
			"issue_id":           fx.issueID,
			"status":             "completed",
			"trigger_comment_id": commentID,
			"created_at":         testutil.Raw("now() - interval '5 minutes'"),
		})
	}
}

func triggerAgentCommentMention(t *testing.T, fx agentCommentLoopCapFixture, authorType, authorID string) []CommentTriggerOutcome {
	t.Helper()
	ctx := context.Background()
	commentID := dbfx.Comment(t, fx.issueID,
		"[@Target](mention://agent/"+fx.targetID+") continue the handoff",
		testutil.Cols{"author_type": authorType, "author_id": authorID})
	comment, err := testHandler.Queries.GetComment(ctx, util.MustParseUUID(commentID))
	if err != nil {
		t.Fatalf("load trigger comment: %v", err)
	}
	originator := testUserID
	if authorType == "member" {
		originator = authorID
	}
	outcomes, _ := testHandler.triggerTasksForComment(ctx, fx.issue, comment, nil, authorType, authorID, originator, nil, commentSteerRequest{})
	return outcomes
}

func TestAgentCommentTrigger_HourlyCapBlocksLoopAndResumesAfterWindow(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newAgentCommentLoopCapFixture(t)
	seedAgentCommentRunHistory(t, fx, "agent", fx.authorID, maxAgentCommentTriggerRunsPerHour)

	outcome := findCommentOutcome(t, triggerAgentCommentMention(t, fx, "agent", fx.authorID), fx.targetID)
	if outcome.Status != DispatchBlocked || outcome.ReasonCode != ReasonAgentCommentRunCap {
		t.Fatalf("capped agent comment outcome = %+v, want blocked/%s", outcome, ReasonAgentCommentRunCap)
	}
	if got := queuedTaskCountForAgentIssue(t, fx.issueID, fx.targetID); got != 0 {
		t.Fatalf("capped agent comment queued %d task(s), want 0", got)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET created_at = now() - interval '2 hours' WHERE issue_id = $1`, fx.issueID)
	outcome = findCommentOutcome(t, triggerAgentCommentMention(t, fx, "agent", fx.authorID), fx.targetID)
	if outcome.Status != DispatchQueued || outcome.ReasonCode != ReasonQueued {
		t.Fatalf("outcome after window drained = %+v, want queued/%s", outcome, ReasonQueued)
	}
	if got := queuedTaskCountForAgentIssue(t, fx.issueID, fx.targetID); got != 1 {
		t.Fatalf("queued tasks after window drained = %d, want 1", got)
	}
}

func TestAgentCommentTrigger_HumanMentionStillRunsAtCap(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newAgentCommentLoopCapFixture(t)
	seedAgentCommentRunHistory(t, fx, "agent", fx.authorID, maxAgentCommentTriggerRunsPerHour)

	outcome := findCommentOutcome(t, triggerAgentCommentMention(t, fx, "member", testUserID), fx.targetID)
	if outcome.Status != DispatchQueued || outcome.ReasonCode != ReasonQueued {
		t.Fatalf("human mention at cap = %+v, want queued/%s", outcome, ReasonQueued)
	}
}

func TestAgentCommentTrigger_OnlyAgentAuthoredTriggersCount(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newAgentCommentLoopCapFixture(t)
	seedAgentCommentRunHistory(t, fx, "member", testUserID, maxAgentCommentTriggerRunsPerHour)

	outcome := findCommentOutcome(t, triggerAgentCommentMention(t, fx, "agent", fx.authorID), fx.targetID)
	if outcome.Status != DispatchQueued || outcome.ReasonCode != ReasonQueued {
		t.Fatalf("agent comment after member-triggered history = %+v, want queued/%s", outcome, ReasonQueued)
	}
}
