package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWorkflowRunRelay(t *testing.T) {
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, "workflow-relay", testutil.Cols{
		"daemon_id": "workflow-relay", "provider": "claude", "visibility": "public", "status": "online",
	})
	agentID := dbfx.Agent(t, "Workflow relay author", runtimeID, testutil.Cols{"max_concurrent_tasks": 3})
	reviewerID := dbfx.Agent(t, "Workflow relay reviewer", runtimeID)
	projectID := createWorkflowTestProject(t, "Workflow relay")
	setColumnHandoff(t, projectID, "in_review", handToAgent(reviewerID, "")).Want(http.StatusOK)

	claim := func(t *testing.T, want int) string {
		t.Helper()
		req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", map[string]any{
			"daemon_id": "workflow-relay", "runtime_ids": []string{runtimeID}, "max_tasks": 1,
		})
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityThreadConcurrencyV1)
		var resp struct{ Tasks []AgentTaskResponse }
		testutil.Call(t, testHandler.ClaimTasksByRuntime, req).Want(http.StatusOK).JSON(&resp)
		if len(resp.Tasks) != want {
			t.Fatalf("claimed %d tasks, want %d", len(resp.Tasks), want)
		}
		if want == 0 {
			return ""
		}
		return resp.Tasks[0].ID
	}
	submit := func(t *testing.T, issueID, taskID string) {
		t.Helper()
		agentUpdateIssue(t, issueID, agentID, taskID, map[string]any{"status": "in_review"}).Want(http.StatusOK)
	}
	assignment := map[string]any{"assignee_type": "agent", "assignee_id": agentID}
	newIssue := func(t *testing.T, status, assignee string) string {
		t.Helper()
		id := dbfx.Issue(t, "Workflow step relay", testutil.Cols{
			"project_id": projectID, "status": status, "assignee_type": "agent", "assignee_id": assignee,
		})
		dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", id)
		return id
	}
	postMention := func(t *testing.T, issueID string) string {
		t.Helper()
		req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
			"content": "[@Author](mention://agent/" + agentID + ") please revise",
		}), "id", issueID)
		var comment CommentResponse
		testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&comment)
		return comment.ID
	}
	cancel := func(t *testing.T, taskID string) {
		t.Helper()
		testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, taskID)).Want(http.StatusOK)
	}
	t.Run("comment run then reassignment", func(t *testing.T) {
		issueID := newIssue(t, "in_review", reviewerID)
		postMention(t, issueID)
		old := claim(t, 1)
		dbfx.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1", old)

		updateIssueForTest(t, issueID, map[string]any{
			"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
		}).Want(http.StatusOK)
		claim(t, 0)
		body := agentUpdateIssue(t, issueID, agentID, old, map[string]any{"status": "in_review"}).Want(http.StatusConflict).Map()
		if body["code"] != "workflow_step_moved" {
			t.Fatalf("old comment task rejection = %v", body)
		}
		cancel(t, old)
		submit(t, issueID, claim(t, 1))
	})

	t.Run("queued comment withdrawal during relay", func(t *testing.T) {
		issueID := newIssue(t, "in_review", agentID)
		postMention(t, issueID)
		old := claim(t, 1)
		dbfx.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1", old)
		postMention(t, issueID)
		withdrawn := postMention(t, issueID)
		updateIssueForTest(t, issueID, map[string]any{"status": "in_progress"}).Want(http.StatusOK)

		concurrent := claim(t, 1)
		if step := taskWorkflowStep(t, concurrent); step != "in_review" {
			t.Fatalf("concurrent comment task step = %q, want in_review", step)
		}
		req := withURLParam(newRequest(http.MethodDelete, "/api/comments/"+withdrawn, nil), "commentId", withdrawn)
		testutil.Call(t, testHandler.DeleteComment, req).Want(http.StatusNoContent)
		claim(t, 0)
		cancel(t, concurrent)
		claim(t, 0)
		cancel(t, old)
		submit(t, issueID, claim(t, 1))
	})

	for _, tc := range []struct {
		name     string
		dispatch bool
		suppress bool
		wantRuns int
		wantStep string
	}{
		{"queued", false, false, 0, "in_progress"},
		{"dispatched", true, false, 1, "in_review"},
		{"suppress queued", false, true, 0, "in_review"},
		{"suppress dispatched", true, true, 0, "in_review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := newIssue(t, "in_review", reviewerID)
			updateIssueForTest(t, issueID, assignment).Want(http.StatusOK)
			var old string
			dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE issue_id = $1", issueID).Scan(&old)
			if tc.dispatch {
				claim(t, 1)
			}
			if tc.dispatch && !tc.suppress {
				updateIssueForTest(t, issueID, map[string]any{"status": "blocked"}).Want(http.StatusOK)
			}
			next := map[string]any{"status": "in_progress", "suppress_run": tc.suppress}
			preview := previewIssueTrigger(t, map[string]any{
				"status": "in_progress", "issue_ids": []string{issueID}, "suppress_run": tc.suppress,
			})
			if preview.TotalCount != tc.wantRuns {
				t.Fatalf("preview count = %d, want %d", preview.TotalCount, tc.wantRuns)
			}
			if tc.dispatch {
				req := newRequest("PATCH", "/api/issues/batch?workspace_id="+testWorkspaceID,
					map[string]any{"issue_ids": []string{issueID}, "updates": next})
				var result struct{ Results []batchIssueResult }
				testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(http.StatusOK).JSON(&result)
				if tc.suppress {
					if len(result.Results) != 1 {
						t.Fatalf("batch results = %+v", result.Results)
					}
					wantRunOutcome(t, result.Results[0].RunOutcome, "agent", agentID, DispatchDeferred, ReasonRunSuppressed)
				}
			} else {
				next["before_id"], next["after_id"] = nil, nil
				req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/move", next), "id", issueID)
				testutil.Call(t, testHandler.MoveIssue, req).Want(http.StatusOK)
			}
			if status, _, _ := issueStatusAndAssignee(t, issueID); status != "in_progress" {
				t.Fatalf("issue status = %q, want in_progress", status)
			}
			if got := taskWorkflowStep(t, old); got != tc.wantStep {
				t.Fatalf("original task step = %q, want %q", got, tc.wantStep)
			}
			if got := taskCountFor(t, issueID, agentID); got != 1+tc.wantRuns {
				t.Fatalf("task count = %d, want %d", got, 1+tc.wantRuns)
			}
			if tc.suppress {
				return
			}
			if tc.dispatch {
				var relayID, status string
				dbfx.QueryRow(t, "SELECT id::text, status FROM agent_task_queue WHERE issue_id = $1 AND workflow_step = 'in_progress'", issueID).Scan(&relayID, &status)
				if status != "deferred" {
					t.Fatalf("successor status while its lane is occupied = %q", status)
				}
				updateIssueForTest(t, issueID, map[string]any{"status": "todo"}).Want(http.StatusOK)
				if step := taskWorkflowStep(t, relayID); step != "todo" {
					t.Fatalf("deferred relay step = %q, want todo", step)
				}
				updateIssueForTest(t, issueID, next).Want(http.StatusOK)
				if got := taskCountFor(t, issueID, agentID); got != 2 {
					t.Fatalf("task count after rebind of deferred relay = %d, want 2", got)
				}
				claim(t, 0)
				cancel(t, old)
			}
			submit(t, issueID, claim(t, 1))
		})
	}

	t.Run("idle step changes skip invocation checks", func(t *testing.T) {
		member := createTestUserAndMember(t, "member")
		archived := dbfx.Agent(t, "Archived author", runtimeID, testutil.Cols{"archived_at": time.Now()})
		for _, tc := range []struct{ actor, agent, from, to string }{
			{member, agentID, "todo", "in_progress"},
			{testUserID, archived, "blocked", "todo"},
		} {
			issueID := newIssue(t, tc.from, tc.agent)
			req := newRequestAs(tc.actor, http.MethodPut, "/api/issues/"+issueID, map[string]any{"status": tc.to})
			var resp IssueResponse
			testutil.Call(t, testHandler.UpdateIssue, withURLParam(req, "id", issueID)).Want(http.StatusOK).JSON(&resp)
			var notices int
			dbfx.QueryRow(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'system'`, issueID).Scan(&notices)
			if resp.RunOutcome != nil || notices != 0 {
				t.Errorf("%s -> %s: unexpected outcome %+v or system notices %d", tc.from, tc.to, resp.RunOutcome, notices)
			}
		}
	})

	t.Run("idle blocked issue", func(t *testing.T) {
		issueID := newIssue(t, "blocked", agentID)
		if preview := previewIssueTrigger(t, map[string]any{"issue_ids": []string{issueID}, "status": "todo"}); preview.TotalCount != 0 {
			t.Fatalf("idle blocked preview = %+v", preview)
		}
		updateIssueForTest(t, issueID, map[string]any{"status": "todo"}).Want(http.StatusOK)
		if got := taskCountFor(t, issueID, agentID); got != 0 {
			t.Fatalf("idle blocked issue acquired %d tasks", got)
		}
	})

	checkAssignment := func(t *testing.T, project any, wait bool) {
		t.Helper()
		issueID := dbfx.Issue(t, "Cross-step assignment", testutil.Cols{"project_id": project, "status": "todo"})
		dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issueID)
		postMention(t, issueID)
		old := claim(t, 1)
		dbfx.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1", old)
		updateIssueForTest(t, issueID, map[string]any{
			"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
		}).Want(http.StatusOK)
		if wait {
			claim(t, 0)
			cancel(t, old)
		}
		claim(t, 1)
	}
	t.Run("no project with a workspace handoff", func(t *testing.T) {
		checkAssignment(t, nil, false)
	})
	t.Run("projects without handoffs", func(t *testing.T) {
		setColumnHandoff(t, projectID, "in_review", map[string]any{"handler": map[string]any{"type": "none"}}).Want(http.StatusOK)
		t.Run("default", func(t *testing.T) {
			checkAssignment(t, projectID, false)
		})
		t.Run("named", func(t *testing.T) {
			wf := createTestWorkflow(t, "Relay "+workflowTestSuffix(), "todo", "in_progress")
			setProjectWorkflow(t, projectID, map[string]any{"workflow_id": wf.ID}).Want(http.StatusOK)
			checkAssignment(t, projectID, true)
		})
	})
}
