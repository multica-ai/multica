package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// An issue created by an autopilot carries the autopilot's ID in the claim so
// the daemon can count that autopilot's issue runs together with its run-only
// runs when deciding what is filling the disk.
func TestClaimTask_IssueFromAutopilotCarriesOriginAutopilotID(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	var agentID, runtimeID string
	dbfx.QueryRow(t,
		`SELECT id, runtime_id FROM agent WHERE workspace_id = $1 LIMIT 1`,
		testWorkspaceID,
	).Scan(&agentID, &runtimeID)

	const autopilotID = "0190f2a4-8b1c-7d2e-9f3a-4b5c6d7e8f90"
	issueID := dbfx.Issue(t, "issue created by an autopilot", testutil.Cols{
		"priority":    "medium",
		"number":      88131,
		"origin_type": "autopilot",
		"origin_id":   autopilotID,
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
	})

	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)

	var resp struct {
		Task *struct {
			IssueID           string `json:"issue_id"`
			AutopilotID       string `json:"autopilot_id"`
			OriginAutopilotID string `json:"origin_autopilot_id"`
		} `json:"task"`
	}
	w.JSON(&resp)
	if resp.Task == nil || resp.Task.IssueID != issueID {
		t.Fatalf("claimed task = %+v, want the autopilot issue's task", resp.Task)
	}
	if resp.Task.OriginAutopilotID != autopilotID {
		t.Errorf("origin_autopilot_id = %q, want %q", resp.Task.OriginAutopilotID, autopilotID)
	}
	if resp.Task.AutopilotID != "" {
		t.Errorf("autopilot_id = %q, want empty: it marks run-only tasks and changes the agent's prompt", resp.Task.AutopilotID)
	}
}
