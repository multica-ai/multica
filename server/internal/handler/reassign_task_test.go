package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTaskToResponse_ReassignedFieldsAreTaskScoped(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	newID := "22222222-2222-2222-2222-222222222222"
	newAgentID := "33333333-3333-3333-3333-333333333333"
	rawCtx := `{"reassigned_cancelled_task_id":"` + id + `","reassigned_to_task_id":"` + newID + `","reassigned_to_agent_id":"` + newAgentID + `"}`

	for _, tc := range []struct {
		name      string
		taskID    string
		status    string
		wantTask  string
		wantAgent string
	}{
		{"matching cancelled task", id, "cancelled", newID, newAgentID},
		{"copied context on retry child", "44444444-4444-4444-4444-444444444444", "cancelled", "", ""},
		{"still queued ignores stale marker", id, "queued", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var uid pgtype.UUID
			_ = uid.Scan(tc.taskID)
			got := taskToResponse(db.AgentTaskQueue{
				ID:      uid,
				Status:  tc.status,
				Context: []byte(rawCtx),
			}, "ws-1")
			if got.ReassignedToTaskID != tc.wantTask || got.ReassignedToAgentID != tc.wantAgent {
				t.Fatalf("got (%q, %q), want (%q, %q)", got.ReassignedToTaskID, got.ReassignedToAgentID, tc.wantTask, tc.wantAgent)
			}
		})
	}
}

func reassignTaskRequest(userID, taskID, targetAgentID string) *http.Request {
	req := newRequestAs(userID, http.MethodPost, "/api/tasks/"+taskID+"/reassign", map[string]any{
		"agent_id": targetAgentID,
	})
	return withURLParam(req, "taskId", taskID)
}

func TestReassignTaskByUser_CommentTriggeredPreservesPlanAndAssignee(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sourceAgentID := createHandlerTestAgent(t, "ReassignSourceMika", []byte("[]"))
	targetAgentID := createHandlerTestAgent(t, "ReassignTargetCodex", []byte("[]"))
	issueID := dbfx.Issue(t, "comment triggered reassign", testutil.Cols{
		"assignee_type": "agent", "assignee_id": sourceAgentID,
	})
	mention := agentMention("Source", sourceAgentID)
	rootComment := dbfx.Comment(t, issueID, mention+" first comment")
	replyComment := dbfx.Comment(t, issueID, mention+" follow up", testutil.Cols{"parent_id": rootComment})
	obligations := []db.CommentDeliveryObligation{
		commentDeliveryRecordForTest(t, parseUUID(replyComment), parseUUID(sourceAgentID)),
		commentDeliveryRecordForTest(t, parseUUID(rootComment), parseUUID(sourceAgentID)),
	}
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), issueID)
	sourceTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
		"runtime_id":            testRuntimeID,
		"issue_id":              issueID,
		"status":                "queued",
		"trigger_comment_id":    replyComment,
		"coalesced_comment_ids": []string{rootComment},
	})

	var resp ReassignTaskResponse
	testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, sourceTaskID, targetAgentID))).
		Want(http.StatusOK).JSON(&resp)

	if resp.Coalesced {
		t.Fatalf("expected fresh replacement task, got coalesced=true")
	}
	if resp.AssigneeUpdated {
		t.Fatalf("comment-triggered reassign must not change issue assignee")
	}
	if resp.CancelledTask.Status != "cancelled" || resp.CancelledTask.ReassignedToTaskID != resp.Task.ID || resp.CancelledTask.ReassignedToAgentID != targetAgentID {
		t.Fatalf("unexpected cancelled task metadata: %+v", resp.CancelledTask)
	}
	if resp.Task.AgentID != targetAgentID || resp.Task.Status != "queued" {
		t.Fatalf("unexpected replacement task: %+v", resp.Task)
	}
	if resp.Task.TriggerCommentID == nil || *resp.Task.TriggerCommentID != replyComment {
		t.Fatalf("trigger_comment_id = %v, want %s", resp.Task.TriggerCommentID, replyComment)
	}
	if len(resp.Task.CoalescedCommentIDs) != 1 || resp.Task.CoalescedCommentIDs[0] != rootComment {
		t.Fatalf("coalesced_comment_ids = %v, want [%s]", resp.Task.CoalescedCommentIDs, rootComment)
	}

	// Issue assignee must still be sourceAgentID.
	issueRow, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(issueRow.AssigneeID) != sourceAgentID {
		t.Fatalf("issue assignee changed to %s, want %s", uuidToString(issueRow.AssigneeID), sourceAgentID)
	}

	// The cancellation wakes retries for both the trigger and the merged input.
	for _, obligation := range obligations {
		if err := testHandler.drainCommentDeliveryObligation(t.Context(), obligation); err != nil {
			t.Fatal(err)
		}
		id := uuidToString(obligation.CommentID)
		if commentCoveredByAnyActiveTask(t, issueID, sourceAgentID, id) {
			t.Errorf("retry requeued switched comment %s for the source agent", id)
		}
		if !commentCoveredByAnyActiveTask(t, issueID, targetAgentID, id) {
			t.Errorf("replacement lost switched comment %s", id)
		}
	}
	var pending int
	dbfx.QueryRow(t, `SELECT count(*) FROM comment_delivery_obligation WHERE issue_id=$1 AND agent_id=$2`, issueID, sourceAgentID).Scan(&pending)
	if pending != 0 {
		t.Fatalf("source agent still has %d pending comment deliveries after switch", pending)
	}
}

func TestReassignTaskByUser_DirectAssignUpdatesAssigneeAndStripsSquad(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	leaderAgentID := createHandlerTestAgent(t, "ReassignSquadLeader", []byte("[]"))
	targetAgentID := createHandlerTestAgent(t, "ReassignDirectTarget", []byte("[]"))
	squadID := dbfx.Squad(t, "ReassignSquad", leaderAgentID)
	issueID := dbfx.Issue(t, "direct squad assign reassign", testutil.Cols{
		"assignee_type": "squad", "assignee_id": squadID,
	})
	sourceTaskID := dbfx.Task(t, leaderAgentID, testutil.Cols{
		"runtime_id":     testRuntimeID,
		"issue_id":       issueID,
		"status":         "queued",
		"squad_id":       squadID,
		"is_leader_task": true,
	})

	var issueUpdatedPayload map[string]any
	testHandler.Bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		raw, _ := json.Marshal(e.Payload)
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			if iss, ok := m["issue"].(map[string]any); ok && iss["id"] == issueID {
				issueUpdatedPayload = m
			}
		}
	})

	var resp ReassignTaskResponse
	testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, sourceTaskID, targetAgentID))).
		Want(http.StatusOK).JSON(&resp)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTaskByID, resp.Task.ID)
	})

	if !resp.AssigneeUpdated {
		t.Fatalf("expected direct-assign reassign to update issue assignee")
	}
	if resp.Task.SquadID != "" || resp.Task.IsLeaderTask {
		t.Fatalf("expected squad provenance stripped on replacement task, got squad_id=%q is_leader=%v", resp.Task.SquadID, resp.Task.IsLeaderTask)
	}
	if issueUpdatedPayload == nil || issueUpdatedPayload["assignee_changed"] != true {
		t.Fatalf("expected EventIssueUpdated with assignee_changed=true, got %#v", issueUpdatedPayload)
	}
	if issueUpdatedPayload["prev_assignee_type"] != "squad" || issueUpdatedPayload["prev_assignee_id"] != squadID {
		t.Fatalf("unexpected prev_assignee fields: type=%v id=%v", issueUpdatedPayload["prev_assignee_type"], issueUpdatedPayload["prev_assignee_id"])
	}
	if issueUpdatedPayload["creator_type"] == "" || issueUpdatedPayload["creator_id"] == "" {
		t.Fatalf("missing creator metadata on EventIssueUpdated: %#v", issueUpdatedPayload)
	}

	issueRow, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	if issueRow.AssigneeType.String != "agent" || uuidToString(issueRow.AssigneeID) != targetAgentID {
		t.Fatalf("issue assignee = (%s, %s), want (agent, %s)", issueRow.AssigneeType.String, uuidToString(issueRow.AssigneeID), targetAgentID)
	}
}

func TestReassignTaskByUser_CoalescesIntoExistingTargetQueuedTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sourceAgentID := createHandlerTestAgent(t, "ReassignCoalesceSrc", []byte("[]"))
	targetAgentID := createHandlerTestAgent(t, "ReassignCoalesceDst", []byte("[]"))
	issueID := dbfx.Issue(t, "coalesce on reassign", testutil.Cols{})
	c1 := dbfx.Comment(t, issueID, "first in thread")
	c2 := dbfx.Comment(t, issueID, "second in thread", testutil.Cols{"parent_id": c1})

	existingTargetTaskID := dbfx.Task(t, targetAgentID, testutil.Cols{
		"runtime_id":         testRuntimeID,
		"issue_id":           issueID,
		"status":             "queued",
		"trigger_comment_id": c1,
	})
	sourceTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
		"runtime_id":         testRuntimeID,
		"issue_id":           issueID,
		"status":             "queued",
		"trigger_comment_id": c2,
	})

	var resp ReassignTaskResponse
	testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, sourceTaskID, targetAgentID))).
		Want(http.StatusOK).JSON(&resp)

	if !resp.Coalesced {
		t.Fatalf("expected coalesced=true when target already holds queued task on same thread")
	}
	if resp.Task.ID != existingTargetTaskID {
		t.Fatalf("coalesced task id = %s, want %s", resp.Task.ID, existingTargetTaskID)
	}
	if resp.Task.TriggerCommentID == nil || *resp.Task.TriggerCommentID != c2 {
		t.Fatalf("trigger_comment_id = %v, want %s", resp.Task.TriggerCommentID, c2)
	}
	if len(resp.Task.CoalescedCommentIDs) != 1 || resp.Task.CoalescedCommentIDs[0] != c1 {
		t.Fatalf("coalesced_comment_ids = %v, want [%s]", resp.Task.CoalescedCommentIDs, c1)
	}
	if resp.CancelledTask.ReassignedToTaskID != existingTargetTaskID {
		t.Fatalf("cancelled task reassigned_to_task_id = %s, want %s", resp.CancelledTask.ReassignedToTaskID, existingTargetTaskID)
	}
}

func TestReassignTaskByUser_FailurePause(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sourceID := createHandlerTestAgent(t, "ReassignPauseSource", []byte("[]"))
	targetID := createHandlerTestAgent(t, "ReassignPauseTarget", []byte("[]"))
	for _, tc := range []struct {
		name      string
		coalesced bool
		byAgent   bool
	}{
		{name: "fresh member replacement resumes only after success"},
		{name: "joining an automatic run does not make it manual", coalesced: true},
		{name: "agent cannot reuse a member comment to bypass the pause", byAgent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			issueID := dbfx.Issue(t, "Reassign to paused agent", testutil.Cols{
				"assignee_type": "agent", "assignee_id": targetID,
			})
			for range 3 {
				dbfx.Task(t, targetID, testutil.Cols{
					"issue_id": issueID, "runtime_id": testRuntimeID,
					"status": "failed", "completed_at": testutil.Raw("now() - interval '1 minute'"),
				})
			}
			commentID := dbfx.Comment(t, issueID, "Please review")
			sourceTaskID := dbfx.Task(t, sourceID, testutil.Cols{
				"issue_id": issueID, "runtime_id": testRuntimeID, "trigger_comment_id": commentID,
			})
			if tc.coalesced {
				dbfx.Task(t, targetID, testutil.Cols{
					"issue_id": issueID, "runtime_id": testRuntimeID, "trigger_comment_id": commentID,
				})
			}
			dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issueID)
			req := withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, sourceTaskID, targetID))
			if tc.byAgent {
				req.Header.Set("X-Agent-ID", sourceID)
				req.Header.Set("X-Task-ID", createHandlerTestTaskForAgent(t, sourceID))
				var blocked dispatchBlockedResponse
				testutil.Call(t, testHandler.ReassignTaskByUser, req).Want(http.StatusConflict).JSON(&blocked)
				if blocked.ReasonCode != ReasonIssueAgentConsecutiveFailures || blocked.Error == "" {
					t.Fatalf("agent reassignment to paused target: %+v", blocked)
				}
				if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='queued'", sourceTaskID); n != 1 {
					t.Fatal("blocked reassignment cancelled the source task")
				}
				return
			}
			issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			var resp ReassignTaskResponse
			testutil.Call(t, testHandler.ReassignTaskByUser, req).Want(http.StatusOK).JSON(&resp)
			if resp.Coalesced != tc.coalesced {
				t.Fatalf("coalesced = %v, want %v", resp.Coalesced, tc.coalesced)
			}
			if _, err := testHandler.TaskService.EnqueueTaskForIssue(ctx, issue); !errors.Is(err, service.ErrIssueAgentConsecutiveFailures) {
				t.Fatalf("automatic dispatch before completion: %v", err)
			}
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", resp.Task.ID)
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(resp.Task.ID), []byte("{}"), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			_, err = testHandler.TaskService.EnqueueTaskForIssue(ctx, issue)
			if tc.coalesced && !errors.Is(err, service.ErrIssueAgentConsecutiveFailures) || !tc.coalesced && err != nil {
				t.Fatalf("automatic dispatch after completion (coalesced=%v): %v", tc.coalesced, err)
			}
		})
	}
}

func TestReassignTaskByUser_RejectsNonQueuedAndUnauthorized(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sourceAgentID := createHandlerTestAgent(t, "ReassignGuardSrc", []byte("[]"))
	targetAgentID := createHandlerTestAgent(t, "ReassignGuardDst", []byte("[]"))
	privateAgentID, _, plainMemberID := privateAgentTestFixture(t)
	issueID := dbfx.Issue(t, "reassign guard cases", testutil.Cols{})

	t.Run("already running returns 409 and leaves source intact", func(t *testing.T) {
		runningTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": issueID, "status": "running",
		})
		testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, runningTaskID, targetAgentID))).
			Want(http.StatusConflict)
		row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(runningTaskID))
		if err != nil || row.Status != "running" {
			t.Fatalf("running task mutated: %s, %v", row.Status, err)
		}
	})

	t.Run("unauthorized private target agent returns 403 and fails closed", func(t *testing.T) {
		queuedTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": issueID, "status": "queued",
		})
		testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, queuedTaskID, privateAgentID))).
			Want(http.StatusForbidden)
		row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(queuedTaskID))
		if err != nil || row.Status != "queued" {
			t.Fatalf("source task cancelled on forbidden target: %s, %v", row.Status, err)
		}
	})

	t.Run("unauthorized private source agent returns 403 and fails closed", func(t *testing.T) {
		queuedTaskID := dbfx.Task(t, privateAgentID, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": issueID, "status": "queued",
		})
		testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(plainMemberID, queuedTaskID, targetAgentID))).
			Want(http.StatusForbidden)
		row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(queuedTaskID))
		if err != nil || row.Status != "queued" {
			t.Fatalf("private source task mutated: %s, %v", row.Status, err)
		}
	})

	t.Run("same agent returns 400", func(t *testing.T) {
		queuedTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": issueID, "status": "queued",
		})
		testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, queuedTaskID, sourceAgentID))).
			Want(http.StatusBadRequest)
	})

	t.Run("queued wakeup task returns 400 and stays queued", func(t *testing.T) {
		wakeupTaskID := dbfx.Task(t, sourceAgentID, testutil.Cols{
			"runtime_id": testRuntimeID,
			"issue_id":   issueID,
			"status":     "queued",
			"context":    `{"wakeup_id":"11111111-1111-1111-1111-111111111111","wakeup_revision":1}`,
		})
		testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, wakeupTaskID, targetAgentID))).
			Want(http.StatusBadRequest)
		row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(wakeupTaskID))
		if err != nil || row.Status != "queued" {
			t.Fatalf("wakeup task mutated: %s, %v", row.Status, err)
		}
	})
}
