package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssueClaimRequiresCurrentProjectAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name                         string
		removeOwner, fallback, batch bool
	}{
		{name: "originator"},
		{name: "accountable user", fallback: true},
		{name: "agent owner", removeOwner: true, batch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			member := createPlainMember(t, uuid.NewString()+"@example.com")
			projectID := dbfx.Project(t, "Claim project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
			addProjectMemberRow(t, projectID, member)
			addProjectMemberRow(t, projectID, testUserID)
			runtimeID := createClaimReclaimRuntime(t, ctx, "Claim access")
			agentID := dbfx.Agent(t, "Claim access", runtimeID)
			issueID := dbfx.Issue(t, "Claim access", testutil.Cols{"project_id": projectID})
			cols := testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "accountable_user_id": member}
			if !tc.fallback {
				cols["originator_user_id"] = member
			}
			taskID := dbfx.Task(t, agentID, cols)
			removed := member
			if tc.removeOwner {
				removed = testUserID
			}
			removeProjectMemberRow(t, projectID, removed)

			if tc.batch {
				validAgent := dbfx.Agent(t, "Allowed agent", runtimeID)
				other := dbfx.Project(t, "Allowed project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
				addProjectMemberRow(t, other, testUserID)
				validIssue := dbfx.Issue(t, "Allowed issue", testutil.Cols{"project_id": other})
				valid := dbfx.Task(t, validAgent, testutil.Cols{"runtime_id": runtimeID, "issue_id": validIssue})
				w := postBatchClaim(t, testWorkspaceID, []string{runtimeID}, 2)
				var resp batchClaimResponse
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Tasks) != 1 || resp.Tasks[0].ID != valid {
					t.Fatal("batch must deliver only the authorized task")
				}
			} else {
				req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
				w := testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(req, "runtimeId", runtimeID)).Want(http.StatusOK)
				var resp struct {
					Task *AgentTaskResponse `json:"task"`
				}
				w.JSON(&resp)
				if resp.Task != nil {
					t.Fatal("expected an empty poll")
				}
			}
			if dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND status = 'cancelled'`, taskID) != 1 ||
				dbfx.Count(t, `SELECT count(*) FROM task_token WHERE task_id = $1`, taskID) != 0 {
				t.Fatal("expected cancellation without a task token")
			}
		})
	}
}
