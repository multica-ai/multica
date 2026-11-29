package handler

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestBacklogPromotionEnforcesInvokePermission(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed fixture required")
	}

	agentOwner := dbfx.User(t, "promo-owner", fmt.Sprintf("promo-owner-%d@example.test", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, agentOwner, "member")
	otherMember := dbfx.User(t, "promo-other", fmt.Sprintf("promo-other-%d@example.test", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, otherMember, "member")
	allowedMember := dbfx.User(t, "promo-allowed", fmt.Sprintf("promo-allowed-%d@example.test", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, allowedMember, "member")
	adminMember := dbfx.User(t, "promo-admin", fmt.Sprintf("promo-admin-%d@example.test", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, adminMember, "admin")

	runtimeID := dbfx.Runtime(t, "Promo runtime", testutil.Cols{"owner_id": agentOwner, "visibility": "public"})
	privateAgent := dbfx.Agent(t, "Promo Private Agent", runtimeID, testutil.Cols{
		"owner_id":        agentOwner,
		"permission_mode": "private",
	})
	scopedAgent := dbfx.Agent(t, "Promo Scoped Agent", runtimeID, testutil.Cols{
		"owner_id":        agentOwner,
		"permission_mode": "public_to",
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id":    scopedAgent,
		"target_type": "member",
		"target_id":   allowedMember,
	})
	callerAgent := dbfx.Agent(t, "Promo Caller Agent", runtimeID, testutil.Cols{
		"owner_id":        agentOwner,
		"permission_mode": "public_to",
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id":    callerAgent,
		"target_type": "workspace",
		"target_id":   testWorkspaceID,
	})
	privateSquad := dbfx.Squad(t, "Promo Private Squad", privateAgent)

	newBacklogIssue := func(t *testing.T, assigneeType, assigneeID string) string {
		t.Helper()
		issue := dbfx.Issue(t, "Backlog promo "+uuid.NewString(), testutil.Cols{
			"status":        "backlog",
			"assignee_type": assigneeType,
			"assignee_id":   assigneeID,
		})
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issue)
		return issue
	}

	updateAs := func(t *testing.T, actorID, issueID string, body map[string]any) IssueResponse {
		t.Helper()
		var resp IssueResponse
		req := withURLParam(newRequestAs(actorID, http.MethodPut, "/api/issues/"+issueID, body), "id", issueID)
		testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK).JSON(&resp)
		return resp
	}

	batchPromoteAs := func(t *testing.T, actorID, issueID string) batchUpdateTestResponse {
		t.Helper()
		var resp batchUpdateTestResponse
		req := newRequestAs(actorID, http.MethodPost, "/api/issues/batch-update", map[string]any{
			"issue_ids": []string{issueID},
			"updates":   map[string]any{"status": "todo"},
		})
		testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(http.StatusOK).JSON(&resp)
		return resp
	}

	t.Run("member editing description and promoting private agent issue does not start a run", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		resp := updateAs(t, otherMember, issueID, map[string]any{
			"description": "edited by another member",
			"status":      "todo",
		})
		if resp.Status != "todo" {
			t.Fatalf("status = %q, want todo", resp.Status)
		}
		wantInvocationDenied(t, resp.RunOutcome, "agent", privateAgent, issueID)
		if got := taskCountFor(t, issueID, privateAgent); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
	})

	t.Run("batch promotion by non-owner does not start private agent", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		resp := batchPromoteAs(t, otherMember, issueID)
		wantInvocationDenied(t, resultFor(t, resp, issueID).RunOutcome, "agent", privateAgent, issueID)
		if got := taskCountFor(t, issueID, privateAgent); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
	})

	t.Run("workspace admin promoting another user's private agent does not start a run", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		resp := updateAs(t, adminMember, issueID, map[string]any{"status": "todo"})
		wantInvocationDenied(t, resp.RunOutcome, "agent", privateAgent, issueID)
		if got := taskCountFor(t, issueID, privateAgent); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
	})

	t.Run("public_to member allow-list is enforced on backlog promotion", func(t *testing.T) {
		blockedIssue := newBacklogIssue(t, "agent", scopedAgent)
		resp := updateAs(t, otherMember, blockedIssue, map[string]any{"status": "todo"})
		wantInvocationDenied(t, resp.RunOutcome, "agent", scopedAgent, blockedIssue)
		if got := taskCountFor(t, blockedIssue, scopedAgent); got != 0 {
			t.Fatalf("unlisted member tasks = %d, want 0", got)
		}

		allowedIssue := newBacklogIssue(t, "agent", scopedAgent)
		resp = updateAs(t, allowedMember, allowedIssue, map[string]any{"status": "todo"})
		wantRunOutcome(t, resp.RunOutcome, "agent", scopedAgent, DispatchQueued, ReasonQueued)
		if got := taskCountFor(t, allowedIssue, scopedAgent); got != 1 {
			t.Fatalf("allowed member tasks = %d, want 1", got)
		}
	})

	t.Run("agent run originated by non-owner cannot trigger private agent via backlog promotion", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		originatingTask := dbfx.Task(t, callerAgent, testutil.Cols{
			"runtime_id":          runtimeID,
			"status":              "running",
			"originator_user_id":  otherMember,
			"accountable_user_id": otherMember,
		})
		req := withURLParam(newRequestAs(agentOwner, http.MethodPut, "/api/issues/"+issueID, map[string]any{
			"status": "todo",
		}), "id", issueID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", callerAgent)
		req.Header.Set("X-Task-ID", originatingTask)
		var resp IssueResponse
		testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK).JSON(&resp)
		wantInvocationDenied(t, resp.RunOutcome, "agent", privateAgent, issueID)
		if got := taskCountFor(t, issueID, privateAgent); got != 0 {
			t.Fatalf("tasks = %d, want 0", got)
		}
	})

	t.Run("agent owner promoting their own private agent starts a run", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		resp := updateAs(t, agentOwner, issueID, map[string]any{"status": "todo"})
		wantRunOutcome(t, resp.RunOutcome, "agent", privateAgent, DispatchQueued, ReasonQueued)
		if got := taskCountFor(t, issueID, privateAgent); got != 1 {
			t.Fatalf("tasks = %d, want 1", got)
		}
	})

	t.Run("member promoting squad issue with private leader does not start a run", func(t *testing.T) {
		singleIssue := newBacklogIssue(t, "squad", privateSquad)
		resp := updateAs(t, otherMember, singleIssue, map[string]any{"status": "todo"})
		wantInvocationDenied(t, resp.RunOutcome, "squad", privateSquad, singleIssue)
		if got := taskCountFor(t, singleIssue, privateAgent); got != 0 {
			t.Fatalf("single squad tasks = %d, want 0", got)
		}

		batchIssue := newBacklogIssue(t, "squad", privateSquad)
		batchResp := batchPromoteAs(t, otherMember, batchIssue)
		wantInvocationDenied(t, resultFor(t, batchResp, batchIssue).RunOutcome, "squad", privateSquad, batchIssue)
		if got := taskCountFor(t, batchIssue, privateAgent); got != 0 {
			t.Fatalf("batch squad tasks = %d, want 0", got)
		}
	})

	t.Run("declined promotion dismisses pending blocker release so dependency rule does not start private agent", func(t *testing.T) {
		svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
		tick := func() {
			t.Helper()
			if err := svc.TickWorkspaces(context.Background(), parseUUID(testWorkspaceID)); err != nil {
				t.Fatal(err)
			}
		}

		// Use testUserID as the agent owner because blockerTestIssue creates
		// issues as testUserID and validateAssigneePair runs on create.
		ownerRuntime := dbfx.Runtime(t, "Blocker promo runtime", testutil.Cols{"owner_id": testUserID, "visibility": "public"})
		ownerPrivateAgent := dbfx.Agent(t, "Blocker Promo Private Agent", ownerRuntime, testutil.Cols{
			"owner_id":        testUserID,
			"permission_mode": "private",
		})
		ownerPrivateSquad := dbfx.Squad(t, "Blocker Promo Private Squad", ownerPrivateAgent)

		targets := []struct {
			name         string
			assigneeType string
			assigneeID   string
		}{
			{name: "agent", assigneeType: "agent", assigneeID: ownerPrivateAgent},
			{name: "squad", assigneeType: "squad", assigneeID: ownerPrivateSquad},
		}

		for _, target := range targets {
			for _, batch := range []bool{false, true} {
				mode := "single"
				if batch {
					mode = "batch"
				}
				t.Run(target.name+"/"+mode, func(t *testing.T) {
					prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
					issue := blockerTestIssue(t, map[string]any{
						"status":        "backlog",
						"assignee_type": target.assigneeType,
						"assignee_id":   target.assigneeID,
						"blocked_by":    []string{prerequisite.ID},
					})
					dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issue.ID)

					updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
					tick()

					if batch {
						updateAs(t, otherMember, issue.ID, map[string]any{"description": "edited before batch promote"})
						resp := batchPromoteAs(t, otherMember, issue.ID)
						wantInvocationDenied(t, resultFor(t, resp, issue.ID).RunOutcome, target.assigneeType, target.assigneeID, issue.ID)
					} else {
						resp := updateAs(t, otherMember, issue.ID, map[string]any{
							"description": "edited during promote",
							"status":      "todo",
						})
						wantInvocationDenied(t, resp.RunOutcome, target.assigneeType, target.assigneeID, issue.ID)
					}

					if got := taskCountFor(t, issue.ID, ownerPrivateAgent); got != 0 {
						t.Fatalf("tasks immediately after declined promotion = %d, want 0", got)
					}

					tick()

					if got := taskCountFor(t, issue.ID, ownerPrivateAgent); got != 0 {
						t.Fatalf("dependency rule started %d run(s) after declined promotion, want 0", got)
					}
				})
			}
		}
	})

	t.Run("a private target that is not ready reads the same as a ready one to a non-invoker", func(t *testing.T) {
		svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
		tick := func() {
			t.Helper()
			if err := svc.TickWorkspaces(context.Background(), parseUUID(testWorkspaceID)); err != nil {
				t.Fatal(err)
			}
		}

		cases := []struct {
			name      string
			assignee  func(t *testing.T) (assigneeType, assigneeID, runner string)
			notReady  func(t *testing.T, runner string)
			makeReady func(t *testing.T, runner string)
		}{
			{
				name: "squad whose private leader's runtime is offline",
				assignee: func(t *testing.T) (string, string, string) {
					rt := dbfx.Runtime(t, "Offline promo runtime", testutil.Cols{"owner_id": testUserID, "visibility": "public"})
					leader := dbfx.Agent(t, "Offline Promo Leader", rt, testutil.Cols{"owner_id": testUserID, "permission_mode": "private"})
					return "squad", dbfx.Squad(t, "Offline Promo Squad", leader), leader
				},
				notReady: func(t *testing.T, runner string) {
					dbfx.Exec(t, `UPDATE agent_runtime SET status = 'offline' WHERE id = (SELECT runtime_id FROM agent WHERE id = $1)`, runner)
				},
				makeReady: func(t *testing.T, runner string) {
					dbfx.Exec(t, `UPDATE agent_runtime SET status = 'online' WHERE id = (SELECT runtime_id FROM agent WHERE id = $1)`, runner)
				},
			},
			{
				name: "archived private agent",
				assignee: func(t *testing.T) (string, string, string) {
					rt := dbfx.Runtime(t, "Archived promo runtime", testutil.Cols{"owner_id": testUserID, "visibility": "public"})
					agent := dbfx.Agent(t, "Archived Promo Agent", rt, testutil.Cols{"owner_id": testUserID, "permission_mode": "private"})
					return "agent", agent, agent
				},
				notReady: func(t *testing.T, runner string) {
					dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, runner)
				},
				makeReady: func(t *testing.T, runner string) {
					dbfx.Exec(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, runner)
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assigneeType, assigneeID, runner := tc.assignee(t)
				prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
				issue := blockerTestIssue(t, map[string]any{
					"status":        "backlog",
					"assignee_type": assigneeType,
					"assignee_id":   assigneeID,
					"blocked_by":    []string{prerequisite.ID},
				})
				dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issue.ID)
				updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
				tick()
				tc.notReady(t, runner)

				resp := updateAs(t, otherMember, issue.ID, map[string]any{"status": "todo"})
				wantInvocationDenied(t, resp.RunOutcome, assigneeType, assigneeID, issue.ID)

				tc.makeReady(t, runner)
				tick()
				if got := taskCountFor(t, issue.ID, runner); got != 0 {
					t.Fatalf("dependency rule started %d run(s) once the target was ready, want 0", got)
				}
			})
		}
	})

	t.Run("a non-invoker who asks not to start the run gets no notice", func(t *testing.T) {
		issueID := newBacklogIssue(t, "agent", privateAgent)
		resp := updateAs(t, otherMember, issueID, map[string]any{"status": "todo", "suppress_run": true})
		wantRunOutcome(t, resp.RunOutcome, "agent", privateAgent, DispatchBlocked, ReasonInvocationNotAllowed)
		var notices int
		dbfx.QueryRow(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'system'`, issueID).Scan(&notices)
		if notices != 0 {
			t.Fatalf("system notices = %d, want 0 when the caller chose not to start the run", notices)
		}
	})
}

// wantInvocationDenied checks that a declined promotion tells the caller why
// and leaves exactly one system notice on the issue.
func wantInvocationDenied(t *testing.T, got *IssueRunOutcome, targetType, targetID, issueID string) {
	t.Helper()
	wantRunOutcome(t, got, targetType, targetID, DispatchBlocked, ReasonInvocationNotAllowed)
	var notices int
	dbfx.QueryRow(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'system' AND content = $2`,
		issueID, issueRunInvocationDeniedNotice).Scan(&notices)
	if notices != 1 {
		t.Fatalf("invocation-denied notices = %d, want 1", notices)
	}
}

func TestRequireWorkspaceMemberRejectsCrossWorkspaceTaskToken(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed fixture required")
	}

	wsB := dbfx.Workspace(t, "TaskTokenScopeB", "tt-scope-b-"+uuid.NewString())
	dbfx.Member(t, wsB, testUserID, "owner")
	runtimeB := dbfx.Runtime(t, "Runtime B", testutil.Cols{
		"workspace_id": wsB,
		"owner_id":     testUserID,
		"visibility":   "private",
		"custom_name":  "Original B",
	})

	// Task token is stamped to testWorkspaceID (workspace A) while targeting a
	// runtime in workspace B where testUserID is also an owner.
	req := withURLParam(newRequest(http.MethodPatch, "/api/runtimes/"+runtimeB, map[string]any{
		"custom_name": "Hijacked B",
	}), "runtimeId", runtimeB)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, testHandler.UpdateAgentRuntime, req).Want(http.StatusNotFound)

	reqRead := withURLParam(newRequest(http.MethodGet, "/api/runtimes/"+runtimeB+"/usage", nil), "runtimeId", runtimeB)
	reqRead.Header.Set("X-Actor-Source", "task_token")
	reqRead.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, testHandler.GetRuntimeUsage, reqRead).Want(http.StatusNotFound)

	reqDel := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+runtimeB, nil), "runtimeId", runtimeB)
	reqDel.Header.Set("X-Actor-Source", "task_token")
	reqDel.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, testHandler.DeleteAgentRuntime, reqDel).Want(http.StatusNotFound)

	var name string
	dbfx.QueryRow(t, `SELECT custom_name FROM agent_runtime WHERE id = $1`, runtimeB).Scan(&name)
	if name != "Original B" {
		t.Fatalf("runtimeB custom_name = %q, want Original B", name)
	}
}
