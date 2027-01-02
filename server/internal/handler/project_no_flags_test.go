package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// TestProjects_AlwaysOnKeepsLayoutBehindMulticaV1 verifies that the new
// Projects no longer have a release flag (MUL-12655):
//   - Every project endpoint works with no flag set, and with the retired
//     FF_NEW_PROJECT set to false.
//   - The wire still says new_project=true, which installed clients read.
//   - The 1.0 layout stays off until multica_v1 turns it on, and turning it on
//     keeps the member's project chat.
func TestProjects_AlwaysOnKeepsLayoutBehindMulticaV1(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{name: "no_flags"},
		{name: "retired_env_off", env: map[string]string{"FF_NEW_PROJECT": "false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newWorkbenchHandler(t, false)
			for key, value := range tc.env {
				t.Setenv(key, value)
				t.Setenv("FF_MULTICA_V1", "false")
				h.FeatureFlags = featureflag.NewService(featureflag.NewEnvProvider(featureflag.EnvOverridePrefix))
				h.TaskService.FeatureFlags = h.FeatureFlags
			}
			agentID := createHandlerTestAgent(t, "AlwaysOnLead "+tc.name, []byte("[]"))

			// 1. Wire flags and layout-only endpoints.
			flags := h.evaluateWorkspaceFeatureFlags(t.Context(), testWorkspaceID, testUserID)
			if !flags["new_project"] || flags[featureflags.MulticaV1] {
				t.Fatalf("workspace flags = %+v, want new_project on and multica_v1 off", flags)
			}
			if h.layoutTourEnabled(t.Context(), testWorkspaceID, testUserID) {
				t.Fatal("expected the 1.0 layout off without multica_v1")
			}
			sidebar := httptest.NewRecorder()
			h.GetIssueViewPreference(sidebar, withMemberEvalCtx(
				t,
				newRequest(http.MethodGet, "/api/issue-view-preferences?scope_type=v1_projects", nil),
				testUserID,
			))
			if sidebar.Code != http.StatusForbidden || !strings.Contains(sidebar.Body.String(), "feature_disabled") {
				t.Fatalf("GET v1_projects without multica_v1: got %d %s, want 403 feature_disabled", sidebar.Code, sidebar.Body.String())
			}

			// 2. Create with a lead, or add one to a project that has none.
			var created, plain ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title":         "Always on",
				"description":   "Initial brief",
				"lead_agent_id": agentID,
			}), testUserID)).Want(http.StatusCreated).JSON(&created)
			cleanupCreatedProject(t, created.ID, created.ChatSessionID)
			if strOr(created.LeadAgentID) != agentID || strOr(created.ChatSessionID) == "" {
				t.Fatalf("created without lead or chat: %+v", created)
			}
			sessionID := *created.ChatSessionID

			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title": "No lead yet",
			}), testUserID)).Want(http.StatusCreated).JSON(&plain)
			testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+plain.ID, map[string]any{
				"lead_agent_id": agentID,
			}), testUserID), "id", plain.ID)).Want(http.StatusOK).JSON(&plain)
			cleanupCreatedProject(t, plain.ID, plain.ChatSessionID)
			if strOr(plain.ChatSessionID) == "" {
				t.Fatal("choosing a lead did not open a project chat")
			}

			// 3. Overview edits, chat, activity, check-in, and chat_turn autopilots.
			testutil.Call(t, h.EditProjectDescription, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+created.ID+"/description/edits", map[string]any{
				"edits": []map[string]any{{"old_text": "Initial brief", "new_text": "Updated brief"}},
			}), testUserID), "id", created.ID)).Want(http.StatusOK)
			testutil.Call(t, h.GetChatSession, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+sessionID, nil), testUserID), "sessionId", sessionID)).Want(http.StatusOK)
			testutil.Call(t, h.ProjectChatActivity, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/chat-activity", nil), testUserID)).Want(http.StatusOK)
			testutil.Call(t, h.ProjectCheckin, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+created.ID+"/checkin", nil), testUserID), "id", created.ID)).Want(http.StatusOK)

			// 4. multica_v1 adds the layout and keeps the same chat.
			provider := featureflag.NewStaticProvider()
			provider.Set(featureflags.MulticaV1, featureflag.Rule{AllowBy: "workspace_id", Allow: []string{testWorkspaceID}})
			h.FeatureFlags = featureflag.NewService(provider)
			h.TaskService.FeatureFlags = h.FeatureFlags
			flags = h.evaluateWorkspaceFeatureFlags(t.Context(), testWorkspaceID, testUserID)
			if !flags["new_project"] || !flags[featureflags.MulticaV1] {
				t.Fatalf("workspace flags = %+v, want both on", flags)
			}
			if !h.layoutTourEnabled(t.Context(), testWorkspaceID, testUserID) {
				t.Fatal("expected the 1.0 layout on with multica_v1")
			}
			var again ProjectResponse
			testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+created.ID, nil), testUserID), "id", created.ID)).Want(http.StatusOK).JSON(&again)
			if strOr(again.ChatSessionID) != sessionID || strOr(again.Description) != "Updated brief" {
				t.Fatalf("project changed with multica_v1 on: %+v", again)
			}
		})
	}
}
