package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestProjectWorkbench_WorksWithoutFlags verifies that the Projects workbench
// needs no feature flag while the 1.0 layout still follows multica_v1:
//   - Workspace flags always publish new_project=true for clients.
//   - Creating with a lead, changing the lead, description edits, project chat,
//     chat activity, check-ins and project-chat automations all succeed.
//   - Layout-only endpoints stay off until multica_v1 is on, and turning it on
//     keeps the same project chat.
func TestProjectWorkbench_WorksWithoutFlags(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	h, _ := newWorkbenchHandler(t, false)
	agentID := createHandlerTestAgent(t, "NoFlagLead", []byte("[]"))

	wsFlags := h.evaluateWorkspaceFeatureFlags(context.Background(), testWorkspaceID, testUserID)
	if !wsFlags[featureflags.NewProjectCompat] || wsFlags[featureflags.MulticaV1] {
		t.Fatalf("workspace flags = %+v, want new_project=true multica_v1=false", wsFlags)
	}

	// The 1.0 layout stays off.
	if h.newLayoutEnabled(context.Background(), testWorkspaceID, testUserID) {
		t.Fatal("expected newLayoutEnabled=false without multica_v1")
	}
	sidebarRec := httptest.NewRecorder()
	h.GetIssueViewPreference(sidebarRec, withMemberEvalCtx(
		t,
		newRequest(http.MethodGet, "/api/issue-view-preferences?scope_type=v1_projects", nil),
		testUserID,
	))
	if sidebarRec.Code != http.StatusForbidden || !strings.Contains(sidebarRec.Body.String(), "feature_disabled") {
		t.Fatalf("GET v1_projects without multica_v1: got %d %s, want 403 feature_disabled", sidebarRec.Code, sidebarRec.Body.String())
	}

	var created ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "No-flag project",
		"description":   "Initial brief",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&created)
	cleanupCreatedProject(t, created.ID, created.ChatSessionID)
	if created.LeadAgentID == nil || *created.LeadAgentID != agentID {
		t.Fatalf("expected lead_agent_id=%s, got %v", agentID, created.LeadAgentID)
	}
	if created.ChatSessionID == nil || *created.ChatSessionID == "" {
		t.Fatal("expected a project chat to be created")
	}
	sessionID := *created.ChatSessionID

	call := func(handle http.HandlerFunc, method, path, param, id string, body map[string]any, want int) *testutil.Response {
		t.Helper()
		var payload any
		if body != nil {
			payload = body
		}
		return testutil.Call(t, handle, withURLParam(withMemberEvalCtx(t, newRequest(method, path, payload), testUserID), param, id)).Want(want)
	}
	projectPath := "/api/projects/" + created.ID
	call(h.EditProjectDescription, http.MethodPost, projectPath+"/description/edits", "id", created.ID, map[string]any{
		"edits": []map[string]any{{"old_text": "Initial brief", "new_text": "Updated brief"}},
	}, http.StatusOK)
	call(h.GetChatSession, http.MethodGet, "/api/chat/sessions/"+sessionID, "sessionId", sessionID, nil, http.StatusOK)
	call(h.ProjectChatActivity, http.MethodGet, "/api/projects/chat-activity", "id", "", nil, http.StatusOK)
	call(h.ProjectCheckin, http.MethodGet, projectPath+"/checkin", "id", created.ID, nil, http.StatusOK)

	// A project created without a lead can be given one later.
	var plain ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "No lead yet",
	}), testUserID)).Want(http.StatusCreated).JSON(&plain)
	cleanupCreatedProject(t, plain.ID, plain.ChatSessionID)
	call(h.UpdateProject, http.MethodPut, "/api/projects/"+plain.ID, "id", plain.ID, map[string]any{"lead_agent_id": agentID}, http.StatusOK).JSON(&plain)
	if plain.ChatSessionID == nil || *plain.ChatSessionID == "" {
		t.Fatal("expected a project chat after setting the lead")
	}
	cleanupProjectChat(t, *plain.ChatSessionID)

	var automation AutopilotResponse
	testutil.Call(t, h.CreateAutopilot, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/autopilots", map[string]any{
		"title":          "No-flag chat turn",
		"assignee_id":    agentID,
		"execution_mode": "chat_turn",
		"project_id":     created.ID,
	}), testUserID)).Want(http.StatusCreated).JSON(&automation)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, automation.ID)
		testPool.Exec(context.Background(), testutil.DeleteAutopilotByID, automation.ID)
	})

	// Turning the 1.0 layout on keeps the same project chat.
	v1, _ := newWorkbenchHandler(t, true)
	v1Flags := v1.evaluateWorkspaceFeatureFlags(context.Background(), testWorkspaceID, testUserID)
	if !v1Flags[featureflags.NewProjectCompat] || !v1Flags[featureflags.MulticaV1] {
		t.Fatalf("workspace flags with multica_v1 = %+v, want both true", v1Flags)
	}
	if !v1.newLayoutEnabled(context.Background(), testWorkspaceID, testUserID) {
		t.Fatal("expected newLayoutEnabled=true when multica_v1 is on")
	}
	var again ProjectResponse
	call(v1.GetProject, http.MethodGet, projectPath, "id", created.ID, nil, http.StatusOK).JSON(&again)
	if again.ChatSessionID == nil || *again.ChatSessionID != sessionID {
		t.Fatalf("expected the same project chat %s with multica_v1 on, got %v", sessionID, again.ChatSessionID)
	}
}
