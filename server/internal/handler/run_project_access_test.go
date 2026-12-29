package handler

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Every kind of run that reads a project is checked once more when a daemon
// claims it: delivered while its people can see the project, cancelled with
// the reason once one of them cannot.
func TestClaimChecksProjectAccessForEveryKindOfRun(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	type scene struct{ member, project, issue, agent string }
	leaveProject := func(t *testing.T, s scene) { removeProjectMemberRow(t, s.project, s.member) }
	becomeGuest := func(t *testing.T, s scene) {
		dbfx.Exec(t, `UPDATE member SET role = 'guest' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, s.member)
	}
	quickCreate := func(s scene, field, id string) testutil.Cols {
		return testutil.Cols{"context": fmt.Sprintf(`{"type":"quick_create","prompt":"File it","requester_id":%q,"workspace_id":%q,%q:%q}`,
			s.member, testWorkspaceID, field, id)}
	}
	for _, tc := range []struct {
		name       string
		visibility string
		task       func(t *testing.T, s scene) testutil.Cols
		lose       func(t *testing.T, s scene)
	}{
		{"issue", projectaccess.VisibilityPrivate, func(t *testing.T, s scene) testutil.Cols {
			return testutil.Cols{"issue_id": s.issue}
		}, leaveProject},
		{"quick create in the project", projectaccess.VisibilityPrivate, func(t *testing.T, s scene) testutil.Cols {
			return quickCreate(s, "project_id", s.project)
		}, leaveProject},
		{"quick create under an issue of the project", projectaccess.VisibilityPrivate, func(t *testing.T, s scene) testutil.Cols {
			return quickCreate(s, "parent_issue_id", s.issue)
		}, leaveProject},
		{"run-only autopilot of the project", projectaccess.VisibilityPrivate, func(t *testing.T, s scene) testutil.Cols {
			autopilot := dbfx.Insert(t, "autopilot", testutil.Cols{
				"workspace_id": testWorkspaceID, "title": "Access autopilot", "description": "Report", "assignee_id": s.agent,
				"execution_mode": "run_only", "project_id": s.project, "created_by_type": "member", "created_by_id": s.member,
			})
			return testutil.Cols{"autopilot_run_id": dbfx.Insert(t, "autopilot_run", testutil.Cols{
				"autopilot_id": autopilot, "source": "manual", "status": "running",
			})}
		}, leaveProject},
		{"issue of a person who became a guest elsewhere", projectaccess.VisibilityWorkspace, func(t *testing.T, s scene) testutil.Cols {
			return testutil.Cols{"issue_id": s.issue}
		}, becomeGuest},
		{"issue outside any project of a person who became a guest", projectaccess.VisibilityWorkspace, func(t *testing.T, s scene) testutil.Cols {
			return testutil.Cols{"issue_id": dbfx.Issue(t, "Loose claim access")}
		}, becomeGuest},
	} {
		for _, lost := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/lost=%t", tc.name, lost), func(t *testing.T) {
				s := scene{member: createPlainMember(t, uuid.NewString()+"@example.com")}
				s.project = dbfx.Project(t, "Claim access", testutil.Cols{"visibility": tc.visibility})
				if tc.visibility == projectaccess.VisibilityPrivate {
					addProjectMemberRow(t, s.project, s.member)
					addProjectMemberRow(t, s.project, testUserID)
				}
				s.issue = dbfx.Issue(t, "Claim access", testutil.Cols{"project_id": s.project})
				runtimeID := createClaimReclaimRuntime(t, t.Context(), "Claim access every kind")
				s.agent = dbfx.Agent(t, "Claim access every kind", runtimeID)
				cols := tc.task(t, s)
				cols["runtime_id"], cols["originator_user_id"], cols["accountable_user_id"] = runtimeID, s.member, s.member
				taskID := dbfx.Task(t, s.agent, cols)
				if lost {
					tc.lose(t, s)
				}

				req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
				var resp struct {
					Task *AgentTaskResponse `json:"task"`
				}
				testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtimeID)).Want(http.StatusOK).JSON(&resp)

				var status, reason string
				dbfx.QueryRow(t, `SELECT status, COALESCE(failure_reason, '') FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status, &reason)
				tokens := dbfx.Count(t, `SELECT count(*) FROM task_token WHERE task_id = $1`, taskID)
				if lost {
					if resp.Task != nil || status != "cancelled" || reason != "project_access_revoked" || tokens != 0 {
						t.Fatalf("delivered=%t status=%s reason=%q tokens=%d, want an undelivered run cancelled for project access", resp.Task != nil, status, reason, tokens)
					}
				} else if resp.Task == nil || resp.Task.ID != taskID || status != "dispatched" || reason != "" || tokens == 0 {
					t.Fatalf("task=%+v status=%s reason=%q tokens=%d, want it delivered", resp.Task, status, reason, tokens)
				}
			})
		}
	}
}

// The person leaves after the claim was taken and its response built, while
// delivery waits for the runtime row. The last check still sees it.
func TestClaimInProgressSeesAccessLostMeanwhile(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	member := createPlainMember(t, uuid.NewString()+"@example.com")
	projectID := dbfx.Project(t, "Claim race", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	addProjectMemberRow(t, projectID, member)
	addProjectMemberRow(t, projectID, testUserID)
	runtimeID := createClaimReclaimRuntime(t, ctx, "Claim race")
	issueID := dbfx.Issue(t, "Claim race", testutil.Cols{"project_id": projectID})
	taskID := dbfx.Task(t, dbfx.Agent(t, "Claim race", runtimeID), testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "originator_user_id": member, "accountable_user_id": member,
	})
	claimed, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeID))
	if err != nil || claimed == nil || uuidToString(claimed.ID) != taskID {
		t.Fatalf("claim = %+v, %v, want %s", claimed, err, taskID)
	}
	runtimeRow, err := testHandler.Queries.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID: parseUUID(runtimeID), WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatal(err)
	}

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	var holderPID int
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, `SELECT id FROM agent_runtime WHERE id = $1 FOR UPDATE`, runtimeID); err != nil {
		t.Fatal(err)
	}
	type result struct {
		failure *claimBuildFailure
		err     error
	}
	done := make(chan result, 1)
	go func() {
		req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
		_, _, _, _, failure, err := testHandler.finalizeClaimDeliveryForTestWithRuntime(req, claimed, runtimeRow, runtimeID, testWorkspaceID)
		done <- result{failure, err}
	}()
	if !waitForWaiterBlockedBy(t, holderPID, 30*time.Second) {
		t.Fatal("delivery never waited for the runtime row")
	}
	removeProjectMemberRow(t, projectID, member)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.failure == nil || got.failure.outcome != "error_project_access_revoked" {
		t.Fatalf("delivery = %+v, %v, want the prepared run refused for project access", got.failure, got.err)
	}
	if dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND status = 'cancelled' AND failure_reason = 'project_access_revoked'`, taskID) != 1 ||
		dbfx.Count(t, `SELECT count(*) FROM task_token WHERE task_id = $1`, taskID) != 0 {
		t.Fatal("want the run cancelled for project access without a token")
	}
}
