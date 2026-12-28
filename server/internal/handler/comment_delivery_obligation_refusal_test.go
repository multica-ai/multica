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

// A comment routed to an issue's assignee or assigned squad runs immediately
// even while the issue has unfinished blockers (matching the composer preview).
// Assignment-driven work still waits for blockers and fires independently once
// they finish without replaying the delivered comment.
func TestCommentOnBlockedIssueRunsImmediately(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	seedTestCatalog(t)

	t.Run("agent assignee", func(t *testing.T) {
		runtime := dbfx.Runtime(t, "blocked comment agent runtime")
		agent := dbfx.Agent(t, "blocked comment agent", runtime)
		prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
		issue := blockerTestIssue(t, map[string]any{
			"status":        "in_progress",
			"blocked_by":    []string{prerequisite.ID},
			"assignee_type": "agent",
			"assignee_id":   agent,
		})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issue.ID)
		dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issue.ID)

		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue.ID); n != 0 {
			t.Fatalf("blocked assignment queued %d runs, want 0", n)
		}

		// Preview and submit agree: a plain comment starts the assigned agent.
		var preview CommentTriggerPreviewResponse
		testutil.Call(t, testHandler.PreviewCommentTriggers, withURLParam(
			newRequest(http.MethodPost, "/api/issues/"+issue.ID+"/comments/trigger-preview", map[string]any{
				"content": "Any update on this?",
			}), "id", issue.ID)).Want(http.StatusOK).JSON(&preview)
		if len(preview.Agents) != 1 || preview.Agents[0].ID != agent || preview.Agents[0].Source != string(commentTriggerSourceIssueAssignee) {
			t.Fatalf("blocked issue preview = %+v, want assigned agent %s", preview.Agents, agent)
		}

		// /note and explicit suppression still opt out on a blocked issue.
		postCommentForTest(t, issue.ID, "/note just a reminder").Want(http.StatusCreated)
		testutil.Call(t, testHandler.CreateComment, withURLParam(
			newRequest(http.MethodPost, "/api/issues/"+issue.ID+"/comments", map[string]any{
				"content":            "Leave this quiet",
				"suppress_agent_ids": []string{agent},
			}), "id", issue.ID)).Want(http.StatusCreated)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue.ID); n != 0 {
			t.Fatalf("opted-out comments queued %d runs, want 0", n)
		}

		var created CommentResponse
		postCommentForTest(t, issue.ID, "Any update on this?").Want(http.StatusCreated).JSON(&created)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'`, issue.ID, agent, created.ID); n != 1 {
			t.Fatalf("plain comment on blocked issue queued %d runs, want 1", n)
		}

		code, task, _ := claimTaskForTest(t, runtime)
		if code != http.StatusOK || task == nil || task.TriggerCommentID == nil || *task.TriggerCommentID != created.ID {
			t.Fatalf("assignee did not receive comment %s (claim status %d)", created.ID, code)
		}
		startRun(t, task.ID)
		if w := completeTaskViaHandler(t, task.ID, ""); w.Code != http.StatusOK {
			t.Fatalf("complete comment run: %d %s", w.Code, w.Body.String())
		}

		// Finishing the blocker still releases the assignment run once without replaying the comment.
		updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
		runWakeupTick(t)
		if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND context->>'wakeup_system'='blockers_done'`, issue.ID, agent); n != 1 {
			t.Fatalf("blocker release queued %d assignment runs, want 1", n)
		}
		if commentCoveredByAnyActiveTask(t, issue.ID, agent, created.ID) {
			t.Fatal("blocker release replayed the already-delivered comment")
		}
	})

	t.Run("squad assignee", func(t *testing.T) {
		runtime := dbfx.Runtime(t, "blocked comment squad runtime")
		leader := dbfx.Agent(t, "blocked comment leader", runtime)
		squad := dbfx.Squad(t, "blocked comment squad", leader)
		prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
		issue := blockerTestIssue(t, map[string]any{
			"status":        "in_progress",
			"blocked_by":    []string{prerequisite.ID},
			"assignee_type": "squad",
			"assignee_id":   squad,
		})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issue.ID)
		dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issue.ID)

		var created CommentResponse
		postCommentForTest(t, issue.ID, "Please check this while we wait").Want(http.StatusCreated).JSON(&created)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND squad_id=$3 AND is_leader_task=true AND trigger_comment_id=$4 AND status='queued'`, issue.ID, leader, squad, created.ID); n != 1 {
			t.Fatalf("plain comment on blocked squad issue queued %d leader runs, want 1", n)
		}
	})

	// A comment arriving after the last blocker closes, before the scheduler
	// ticks, must not consume the pending blockers_done release.
	t.Run("comment does not swallow pending blocker release", func(t *testing.T) {
		runtime := dbfx.Runtime(t, "blocked comment release race runtime")
		agent := dbfx.Agent(t, "blocked comment release race agent", runtime)
		prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
		issue := blockerTestIssue(t, map[string]any{
			"status":        "todo",
			"blocked_by":    []string{prerequisite.ID},
			"assignee_type": "agent",
			"assignee_id":   agent,
		})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issue.ID)
		dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issue.ID)

		// Blocker finishes, arming blockers_done, before the scheduler ticks.
		updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(http.StatusOK)

		var created CommentResponse
		postCommentForTest(t, issue.ID, "Quick note before you start").Want(http.StatusCreated).JSON(&created)
		code, task, _ := claimTaskForTest(t, runtime)
		if code != http.StatusOK || task == nil || task.TriggerCommentID == nil || *task.TriggerCommentID != created.ID {
			t.Fatalf("claim comment task: status=%d task=%+v", code, task)
		}
		startRun(t, task.ID)
		if w := completeTaskViaHandler(t, task.ID, ""); w.Code != http.StatusOK {
			t.Fatalf("complete comment task: %d %s", w.Code, w.Body.String())
		}

		runWakeupTick(t)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND context->>'wakeup_system'='blockers_done'`, issue.ID, agent); n != 1 {
			t.Fatalf("pending blocker release queued %d runs after comment run completed, want 1", n)
		}
	})
}

// A comment whose enqueue is deterministically refused at the queue door (e.g.
// an issue entering Triage between routing and dispatch) is not retained in
// comment_delivery_obligation and does not replay once the refusal clears.
func TestCommentRefusedByTriageIsNotRetained(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtime := dbfx.Runtime(t, "triage refusal runtime")
	agent := dbfx.Agent(t, "triage refusal agent", runtime)
	issueID := dbfx.Issue(t, "triage refusal", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	commentID := dbfx.Comment(t, issueID, "Any update on this?")
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issueID)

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
	dbfx.Exec(t, `UPDATE issue SET triage_state='pending' WHERE id=$1`, issueID)
	results := testHandler.enqueueCommentAgentTriggers(t.Context(), issue, source, triggers)
	if commentResultsTriggeredAgent(results) {
		t.Fatalf("triage refusal was reported as started: %+v", results)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1`, commentID); n != 0 {
		t.Fatalf("triage refusal retained %d comment inputs, want none", n)
	}
	dbfx.Exec(t, `UPDATE issue SET triage_state=NULL WHERE id=$1`, issueID)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND (trigger_comment_id=$2 OR $2 = ANY(coalesced_comment_ids))`, issueID, commentID); n != 0 {
		t.Fatalf("clearing triage replayed the refused comment into %d runs", n)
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
			dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issueID)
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
