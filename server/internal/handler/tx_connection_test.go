package handler

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// oneConnectionHandler returns a handler whose pool has a single connection. A
// handler that queries the pool while its transaction is open fails the test.
func oneConnectionHandler(t *testing.T) *Handler {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	pool := testutil.OneConnection(t, testPool)
	return New(db.New(pool), pool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
}

func TestIssueWorkflowHandlersFitOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	agent := createHandlerTestAgent(t, "one-conn-"+uuid.NewString()[:8], nil)
	steps := []map[string]any{
		{"status_key": "backlog"},
		{"status_key": "in_review", "handler": map[string]any{"type": "agent", "id": agent}, "instructions": "review"},
		{"status_key": "blocked"},
	}
	var created IssueWorkflowResponse
	testutil.Call(t, h.CreateIssueWorkflow, workflowRequest("POST", "/api/issue-workflows", map[string]any{
		"name": "one-conn-" + uuid.NewString()[:8], "steps": steps,
	})).Want(http.StatusCreated).JSON(&created)
	dbfx.Cleanup(t, `DELETE FROM issue_workflow WHERE id = $1`, created.ID)

	plain := createTestWorkflowSteps(t, "one-conn-"+uuid.NewString()[:8], statusSteps("backlog", "in_review", "blocked"))
	testutil.Call(t, h.SetIssueWorkflowHandoff, withURLParams(workflowRequest("PUT", "/api/issue-workflows/"+plain.ID+"/handoffs/in_review", map[string]any{
		"handler": map[string]any{"type": "agent", "id": agent}, "instructions": "review",
	}), "id", plain.ID, "status", "in_review")).Want(http.StatusOK)

	plain = createTestWorkflowSteps(t, "one-conn-"+uuid.NewString()[:8], statusSteps("backlog", "in_review", "blocked"))
	testutil.Call(t, h.UpdateIssueWorkflow, withURLParams(workflowRequest("PATCH", "/api/issue-workflows/"+plain.ID, map[string]any{
		"steps": steps,
	}), "id", plain.ID)).Want(http.StatusOK)
}

func TestSquadLeaderAccessChecksFitOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	member := createPlainMember(t, "one-conn-"+uuid.NewString()[:8]+"@multica.test")
	leader := createHandlerTestAgent(t, "one-conn-"+uuid.NewString()[:8], nil)
	next := createHandlerTestAgent(t, "one-conn-"+uuid.NewString()[:8], nil)
	squad := createSquadAs(t, member, "one-conn-"+uuid.NewString()[:8], leader)

	testutil.Call(t, h.UpdateSquad, squadScopeReq(member, "PATCH", "/api/squads", map[string]any{
		"leader_id": next,
	}, map[string]string{"id": squad.ID})).Want(http.StatusOK)

	var created AutopilotResponse
	testutil.Call(t, h.CreateAutopilot, newRequestAs(member, "POST", "/api/autopilots?workspace_id="+testWorkspaceID, map[string]any{
		"title": "one-conn", "assignee_type": "squad", "assignee_id": squad.ID, "execution_mode": "create_issue",
	})).Want(http.StatusCreated).JSON(&created)
	dbfx.Cleanup(t, `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, created.ID)
	dbfx.Cleanup(t, `DELETE FROM autopilot WHERE id = $1`, created.ID)
}

func TestCompleteChatTaskFitsOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	agent := createHandlerTestAgent(t, "one-conn-"+uuid.NewString()[:8], nil)
	session := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": testUserID})
	task := dbfx.Task(t, agent, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t), "chat_session_id": session, "status": "running",
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET started_at = now(), chat_input_task_id = id WHERE id = $1`, task)
	dbfx.Cleanup(t, `DELETE FROM chat_message WHERE chat_session_id = $1`, session)

	if _, err := h.TaskService.CompleteTask(t.Context(), parseUUID(task), []byte(`{"output":"done"}`), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE task_id = $1 AND role = 'assistant'`, task); n != 1 {
		t.Fatalf("replies = %d, want 1", n)
	}
}

// A refused addition is recorded after the refused write is rolled back.
func TestRuntimeSharingRejectionFitsOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	runtimeID, ownerID, memberID := runtimeVisibilityFixture(t)
	usePaidFeatureOn(t, h, entitlement.FeatureRuntimeMemberSharing, enforced())

	req := newRequestAs(ownerID, http.MethodPatch, "/api/runtimes/"+runtimeID, map[string]any{"shared_with": []string{memberID}})
	wantFeatureLockedFor(t, testutil.Call(t, h.UpdateAgentRuntime, withURLParam(req, "runtimeId", runtimeID)), entitlement.FeatureRuntimeMemberSharing)
	wantRuntimeShare(t, runtimeID, "private")
	wantAttempts(t, entitlement.FeatureRuntimeMemberSharing, featureAttemptCounts{enforced: 1, lastOperation: "add_members"})
}

// Answers that read again after the transaction gave up its write.
func TestUnchangedWritesFitOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	issue := dbfx.Issue(t, "one-conn", testutil.Cols{"description": "Status: draft"})

	testutil.Call(t, h.EditIssueDescription, withURLParam(newRequest("POST", "/api/issues/"+issue+"/description/edits", map[string]any{
		"edits": []collab.TextEdit{{OldText: "draft", NewText: "draft"}},
	}), "id", issue)).Want(http.StatusOK)

	f := newPrivateProjectFixture(t)
	testutil.Call(t, h.JoinPrivateProject, withURLParam(newRequest(http.MethodPost, "/api/projects/"+f.projectID+"/join", nil), "id", f.projectID)).
		Want(http.StatusOK)
}
