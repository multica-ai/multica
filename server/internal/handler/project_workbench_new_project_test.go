package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func newWorkspaceFlagHandler(t *testing.T, newProject, multicaV1 bool) (*Handler, *featureflag.StaticProvider, *events.Bus) {
	t.Helper()
	bus := events.New()
	p := featureflag.NewStaticProvider()
	if newProject {
		p.Set(featureflags.NewProject, featureflag.Rule{
			Default: false,
			AllowBy: "workspace_id",
			Allow:   []string{testWorkspaceID},
		})
	}
	if multicaV1 {
		p.Set(featureflags.MulticaV1, featureflag.Rule{
			Default: false,
			AllowBy: "workspace_id",
			Allow:   []string{testWorkspaceID},
		})
	}
	flags := featureflag.NewService(p)
	h := *testHandler
	h.Bus = bus
	h.FeatureFlags = flags
	h.TaskService = &service.TaskService{
		Queries:      testHandler.Queries,
		TxStarter:    testHandler.TxStarter,
		Bus:          bus,
		FeatureFlags: flags,
	}
	return &h, p, bus
}

// TestNewProjectFlag_StandaloneWorkbenchPreservesLayoutAndRecovers verifies MUL-12443:
//   - new_project=true, multica_v1=false enables all project workbench endpoints
//     (create with lead, edit description, project chat, project activity, checkin)
//     while keeping multica_v1=false on workspace flags, v1_projects sidebar snapshot
//     rejected with 403, and newLayoutEnabled=false.
//   - Turning new_project back off disables workbench endpoints without losing
//     stored project/chat data, and turning it back on restores everything intact.
//   - Having both new_project=true and multica_v1=true works cleanly and enables
//     both workbench and v1 layout endpoints without duplicating sessions.
func TestNewProjectFlag_StandaloneWorkbenchPreservesLayoutAndRecovers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	h, provider, _ := newWorkspaceFlagHandler(t, true, false)
	agentID := createHandlerTestAgent(t, "NewProjectFlagLead", []byte("[]"))

	// 1. Workspace flags keep multica_v1=false and new_project=true on the wire.
	wsFlags := h.evaluateWorkspaceFeatureFlags(context.Background(), testWorkspaceID, testUserID)
	if !wsFlags[featureflags.NewProject] {
		t.Fatalf("expected new_project=true in workspace flags, got %+v", wsFlags)
	}
	if wsFlags[featureflags.MulticaV1] {
		t.Fatalf("expected multica_v1=false when only new_project is enabled, got %+v", wsFlags)
	}

	// 2. Layout-only endpoints stay OFF under standalone new_project.
	if h.newLayoutEnabled(context.Background(), testWorkspaceID, testUserID) {
		t.Fatal("expected newLayoutEnabled=false when only new_project is enabled")
	}
	sidebarRec := httptest.NewRecorder()
	h.GetIssueViewPreference(sidebarRec, withMemberEvalCtx(
		t,
		newRequest(http.MethodGet, "/api/issue-view-preferences?scope_type=v1_projects", nil),
		testUserID,
	))
	if sidebarRec.Code != http.StatusForbidden || !strings.Contains(sidebarRec.Body.String(), "feature_disabled") {
		t.Fatalf("GET v1_projects with only new_project: got %d %s, want 403 feature_disabled", sidebarRec.Code, sidebarRec.Body.String())
	}

	// 3. Project workbench endpoints succeed under standalone new_project.
	var created ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Standalone New Project",
		"description":   "Initial brief",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&created)
	cleanupCreatedProject(t, created.ID, created.ChatSessionID)

	if created.LeadAgentID == nil || *created.LeadAgentID != agentID {
		t.Fatalf("expected lead_agent_id=%s, got %v", agentID, created.LeadAgentID)
	}
	if created.ChatSessionID == nil || *created.ChatSessionID == "" {
		t.Fatal("expected chat_session_id to be created under new_project")
	}
	origSessionID := *created.ChatSessionID

	// EditProjectDescription succeeds.
	testutil.Call(t, h.EditProjectDescription, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+created.ID+"/description/edits", map[string]any{
		"edits": []map[string]any{{"old_text": "Initial brief", "new_text": "Updated brief"}},
	}), testUserID), "id", created.ID)).Want(http.StatusOK)

	// Project main chat GET succeeds.
	testutil.Call(t, h.GetChatSession, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+origSessionID, nil), testUserID), "sessionId", origSessionID)).Want(http.StatusOK)

	// ProjectChatActivity succeeds.
	testutil.Call(t, h.ProjectChatActivity, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/chat-activity", nil), testUserID)).Want(http.StatusOK)

	// ProjectCheckin GET succeeds.
	testutil.Call(t, h.ProjectCheckin, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+created.ID+"/checkin", nil), testUserID), "id", created.ID)).Want(http.StatusOK)

	// 4. Rollback: turn new_project OFF -> workbench endpoints return 403, classic routes & data survive.
	provider.Set(featureflags.NewProject, featureflag.Rule{Default: false})

	chatOffRec := httptest.NewRecorder()
	h.GetChatSession(chatOffRec, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+origSessionID, nil), testUserID), "sessionId", origSessionID))
	if chatOffRec.Code != http.StatusForbidden || !strings.Contains(chatOffRec.Body.String(), "feature_disabled") {
		t.Fatalf("GET project main chat after rollback: got %d %s, want 403 feature_disabled", chatOffRec.Code, chatOffRec.Body.String())
	}

	activityOffRec := httptest.NewRecorder()
	h.ProjectChatActivity(activityOffRec, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/chat-activity", nil), testUserID))
	if activityOffRec.Code != http.StatusForbidden || !strings.Contains(activityOffRec.Body.String(), "feature_disabled") {
		t.Fatalf("GET project chat activity after rollback: got %d %s, want 403 feature_disabled", activityOffRec.Code, activityOffRec.Body.String())
	}

	// Classic project GET & title update keep working after rollback.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+created.ID, map[string]any{
		"title": "Standalone New Project (Renamed)",
	}), testUserID), "id", created.ID)).Want(http.StatusOK)

	// 5. Re-enable new_project -> historical chat session and description recover intact.
	provider.Set(featureflags.NewProject, featureflag.Rule{
		Default: false,
		AllowBy: "workspace_id",
		Allow:   []string{testWorkspaceID},
	})

	var recovered ProjectResponse
	testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+created.ID, nil), testUserID), "id", created.ID)).Want(http.StatusOK).JSON(&recovered)
	if recovered.ChatSessionID == nil || *recovered.ChatSessionID != origSessionID {
		t.Fatalf("expected original chat_session_id %s after re-enable, got %v", origSessionID, recovered.ChatSessionID)
	}
	if recovered.Description == nil || *recovered.Description != "Updated brief" {
		t.Fatalf("expected updated description preserved after re-enable, got %v", recovered.Description)
	}
	testutil.Call(t, h.GetChatSession, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+origSessionID, nil), testUserID), "sessionId", origSessionID)).Want(http.StatusOK)

	// 6. Both flags ON: workspace flags publish both true, layout-only endpoints enable,
	// and project chat keeps the exact same single session.
	provider.Set(featureflags.MulticaV1, featureflag.Rule{
		Default: false,
		AllowBy: "workspace_id",
		Allow:   []string{testWorkspaceID},
	})
	bothFlags := h.evaluateWorkspaceFeatureFlags(context.Background(), testWorkspaceID, testUserID)
	if !bothFlags[featureflags.NewProject] || !bothFlags[featureflags.MulticaV1] {
		t.Fatalf("expected both flags true, got %+v", bothFlags)
	}
	if !h.newLayoutEnabled(context.Background(), testWorkspaceID, testUserID) {
		t.Fatal("expected newLayoutEnabled=true when multica_v1 is enabled")
	}
	var bothProject ProjectResponse
	testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+created.ID, nil), testUserID), "id", created.ID)).Want(http.StatusOK).JSON(&bothProject)
	if bothProject.ChatSessionID == nil || *bothProject.ChatSessionID != origSessionID {
		t.Fatalf("expected same chat_session_id %s with both flags on, got %v", origSessionID, bothProject.ChatSessionID)
	}
}
