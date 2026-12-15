package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCreateAgentCommentDispatchesOnlyFinalOutput(t *testing.T) {
	f, owner := newPrincipalFixture(t)
	issue := f.Issue(t, "synthesized comment trigger dispatch")
	agent := f.privateAgentOwnedBy(t, owner, "dispatch")
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)

	ctx := context.Background()
	issueID := parseTestUUID(t, issue)
	agentID := parseTestUUID(t, agent)

	var dispatched []db.Comment
	recorder := commentTriggerRecorder(func(_ context.Context, gotIssue db.Issue, gotComment db.Comment) {
		if gotIssue.ID != issueID {
			t.Errorf("dispatched issue %v, want %v", gotIssue.ID, issueID)
		}
		dispatched = append(dispatched, gotComment)
	})

	t.Run("final output comment dispatches once", func(t *testing.T) {
		dispatched = nil
		f.svc.TaskSvc.CommentTriggers = recorder
		f.svc.TaskSvc.createAgentComment(ctx, issueID, agentID, "final output", "comment", pgtype.UUID{}, pgtype.UUID{})
		if len(dispatched) != 1 {
			t.Fatalf("dispatched %d comments, want 1", len(dispatched))
		}
		if got := dispatched[0]; got.Type != "comment" || got.AuthorID != agentID || got.Content != "final output" {
			t.Fatalf("dispatched %+v, want the agent's final output comment", got)
		}
	})

	t.Run("system comment never dispatches", func(t *testing.T) {
		dispatched = nil
		f.svc.TaskSvc.CommentTriggers = recorder
		// Error text routinely contains '@' without meaning a mention.
		f.svc.TaskSvc.createAgentComment(ctx, issueID, agentID, "run failed: @tool exploded", "system", pgtype.UUID{}, pgtype.UUID{})
		if len(dispatched) != 0 {
			t.Fatalf("dispatched %d system comments, want 0", len(dispatched))
		}
	})

	t.Run("nil dispatcher is a no-op", func(t *testing.T) {
		f.svc.TaskSvc.CommentTriggers = nil
		f.svc.TaskSvc.createAgentComment(ctx, issueID, agentID, "no dispatcher wired", "comment", pgtype.UUID{}, pgtype.UUID{})
	})
}

// commentTriggerRecorder adapts a function to the CommentTriggerDispatcher
// port so a test can observe the dispatch without a Handler.
type commentTriggerRecorder func(ctx context.Context, issue db.Issue, comment db.Comment)

func (r commentTriggerRecorder) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	r(ctx, issue, comment)
}
