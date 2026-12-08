package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// latestTaskModel returns the per-task model recorded for the newest task on
// the issue, or "" when that task carries none.
func latestTaskModel(t *testing.T, issueID string) string {
	t.Helper()
	var model string
	dbfx.QueryRow(t, `
		SELECT COALESCE(m.model, '')
		FROM agent_task_queue t
		LEFT JOIN agent_task_model m ON m.task_id = t.id
		WHERE t.issue_id = $1
		ORDER BY t.created_at DESC, t.id DESC
		LIMIT 1
	`, issueID).Scan(&model)
	return model
}

func agentModel(t *testing.T, agentID string) string {
	t.Helper()
	var model string
	dbfx.QueryRow(t, `SELECT COALESCE(model, '') FROM agent WHERE id = $1`, agentID).Scan(&model)
	return model
}

// Assign and rerun may name a model for the run they start. It is stored for
// that task only; the agent row keeps its own model.
func TestPerTaskModel_AssignAndRerun(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := seededReadyAgentID(t)
	before := agentModel(t, agentID)

	t.Run("assign without model records none", func(t *testing.T) {
		issue := createIssueForTest(t, map[string]any{"title": "task model none", "status": "todo"})
		updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID})
		if got := taskCountFor(t, issue.ID, agentID); got != 1 {
			t.Fatalf("tasks = %d, want 1", got)
		}
		if got := latestTaskModel(t, issue.ID); got != "" {
			t.Fatalf("task model = %q, want none", got)
		}
	})

	t.Run("assign and rerun with model", func(t *testing.T) {
		issue := createIssueForTest(t, map[string]any{"title": "task model set", "status": "todo"})
		updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID, "model": " model-a "})
		if got := latestTaskModel(t, issue.ID); got != "model-a" {
			t.Fatalf("assign task model = %q, want model-a", got)
		}
		testutil.Call(t, testHandler.RerunIssue,
			withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/rerun", map[string]any{"model": "model-b"}), "id", issue.ID)).Want(http.StatusAccepted)
		if got := latestTaskModel(t, issue.ID); got != "model-b" {
			t.Fatalf("rerun task model = %q, want model-b", got)
		}
		if got := agentModel(t, agentID); got != before {
			t.Fatalf("agent model = %q, want unchanged %q", got, before)
		}
	})

	t.Run("blank model is refused", func(t *testing.T) {
		issue := createIssueForTest(t, map[string]any{"title": "task model blank", "status": "todo"})
		testutil.Call(t, testHandler.UpdateIssue,
			withURLParam(newRequest("PUT", "/api/issues/"+issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID, "model": "  "}), "id", issue.ID)).Want(http.StatusBadRequest)
		testutil.Call(t, testHandler.RerunIssue,
			withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/rerun", map[string]any{"model": ""}), "id", issue.ID)).Want(http.StatusBadRequest)
	})
}

// The claim hands the runtime the task's model in place of the agent's.
func TestClaimTaskByRuntime_UsesTaskModel(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "task-model-claim runtime")
	dbfx.Exec(t, `UPDATE agent_runtime SET daemon_id = $1, owner_id = $2 WHERE id = $3`, "task-model-claim-daemon", testUserID, runtimeID)
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "task-model-claim agent")
	dbfx.Exec(t, `UPDATE agent SET model = 'agent-model' WHERE id = $1`, agentID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "queued"})
	dbfx.Exec(t, `INSERT INTO agent_task_model (task_id, workspace_id, issue_id, model) VALUES ($1, $2, $3, 'task-model')`, taskID, testWorkspaceID, issueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_model WHERE task_id = $1`, taskID)

	w := httptest.NewRecorder()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, "task-model-claim-daemon")
	req = withURLParam(req, "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var claimResp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimResp.Task == nil || claimResp.Task.Agent == nil {
		t.Fatalf("missing task agent in claim response: %s", w.Body.String())
	}
	if got := claimResp.Task.Agent.Model; got != "task-model" {
		t.Fatalf("claimed model = %q, want task-model", got)
	}
	if got := agentModel(t, agentID); got != "agent-model" {
		t.Fatalf("agent model = %q, want agent-model", got)
	}
}
