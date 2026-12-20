package handler

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A comment that the issue's open blockers refuse is dropped as before durable
// delivery: no retained input occupies the drainer, and finishing the blockers
// does not replay the old comment.
func TestCommentOnBlockedIssueIsNotRetained(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	seedTestCatalog(t)
	agent := seededReadyAgentID(t)
	prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
	issue := blockerTestIssue(t, map[string]any{"status": "in_progress", "blocked_by": []string{prerequisite.ID}, "assignee_type": "agent", "assignee_id": agent})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issue.ID)
	var created CommentResponse
	postCommentForTest(t, issue.ID, "Any update on this?").Want(http.StatusCreated).JSON(&created)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1`, created.ID); n != 0 {
		t.Fatalf("blocked issue retained %d comment inputs, want none", n)
	}
	updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND (trigger_comment_id=$2 OR $2 = ANY(coalesced_comment_ids))`, issue.ID, created.ID); n != 0 {
		t.Fatalf("finishing the blockers replayed the refused comment into %d runs", n)
	}
}

// The target can become unusable between routing and dispatch (an answered
// question races an archive or a runtime unbind). The refusal must be reported
// as not started, so the caller can withdraw the answer, and must leave no
// input for the drainer to drop silently later.
func TestCommentDeliveryUnusableTargetIsNotStarted(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for name, change := range map[string]string{
		"archived":   `UPDATE agent SET archived_at=now() WHERE id=$1`,
		"no runtime": `UPDATE agent SET runtime_id=NULL WHERE id=$1`,
	} {
		t.Run(name, func(t *testing.T) {
			runtime := dbfx.Runtime(t, "unusable target runtime")
			agent := dbfx.Agent(t, "unusable target agent", runtime)
			issueID := dbfx.Issue(t, "unusable target", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
			commentID := dbfx.Comment(t, issueID, "Here is the answer")
			dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
			issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			source := commentDeliverySourceForTest(t, parseUUID(commentID))
			triggers, _ := testHandler.computeCommentAgentTriggers(t.Context(), issue, source.Comment.Content, nil, source.ActorType, source.ActorID, commentTriggerComputeOptions{
				ExcludeTriggerCommentID: source.Comment.ID, OriginatorUserID: source.OriginatorUserID,
			})
			if len(triggers) != 1 || uuidToString(triggers[0].Agent.ID) != agent {
				t.Fatalf("routing did not pick the assignee: %+v", triggers)
			}
			dbfx.Exec(t, change, agent)
			results := testHandler.enqueueCommentAgentTriggers(t.Context(), issue, source, triggers)
			if commentResultsTriggeredAgent(results) {
				t.Fatalf("an unusable target was reported as started: %+v", results)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1`, commentID); n != 0 {
				t.Fatalf("an unusable target retained %d inputs, want none", n)
			}
		})
	}
}

func TestCommentDeliveryEnqueueFailureKeepsOnlyTransientInput(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason DispatchReasonCode
		retry  bool
	}{
		{service.ErrIssueHasBlockers, ReasonInternalError, false},
		{service.ErrIssueInTriage, ReasonIssueInTriage, false},
		{fmt.Errorf("create task: %w", service.ErrAgentArchived), ReasonTargetUnavailable, false},
		{fmt.Errorf("create task: %w", service.ErrAgentNoRuntime), ReasonAgentRuntimeRequired, false},
		{service.ErrProjectAccessDenied, ReasonProjectAccessBlocked, false},
		{service.ErrCommentDeliveryChanged, ReasonInternalError, true},
		{errors.New("connection reset"), ReasonInternalError, true},
	} {
		reason, retry := commentDeliveryEnqueueFailure(tc.err)
		if reason != tc.reason || retry != tc.retry {
			t.Errorf("%v: got (%s, %v), want (%s, %v)", tc.err, reason, retry, tc.reason, tc.retry)
		}
	}
}

// A retry task waiting out its backoff already carries the input. The drainer
// must leave it to that task instead of queuing a second run around the delay.
func TestCommentDeliveryObligationWaitsForDeferredRetry(t *testing.T) {
	runtime, agent, issue, comment := reviewObligationFixture(t)
	dbfx.Task(t, agent, testutil.Cols{
		"runtime_id": runtime, "issue_id": issue, "status": "deferred",
		"fire_at":               testutil.Raw("now() + interval '1 hour'"),
		"coalesced_comment_ids": testutil.Raw(fmt.Sprintf("ARRAY['%s']::uuid[]", comment)),
	})
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1`, comment)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue); n != 1 {
		t.Fatalf("drainer queued around a deferred retry: %d runs, want 1", n)
	}
	if _, err := testHandler.Queries.GetCommentDeliveryObligation(t.Context(), db.GetCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(comment), AgentID: parseUUID(agent),
	}); err != nil {
		t.Fatalf("input waiting on the retry was dropped: %v", err)
	}
}
