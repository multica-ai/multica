package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newWorkbenchHandler(t *testing.T, enabled bool) (*Handler, *events.Bus) {
	t.Helper()
	bus := events.New()
	p := featureflag.NewStaticProvider()
	if enabled {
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
	return &h, bus
}

func cleanupCreatedProject(t *testing.T, projectID string, chatSessionID *string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		if chatSessionID != nil && *chatSessionID != "" {
			testPool.Exec(ctx, `DELETE FROM task_message WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1)`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_draft_restore WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_task_supplement WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM task_supplement_capability WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1)`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, testutil.DeleteTasksWhere(`chat_session_id = $1`), *chatSessionID)
			testPool.Exec(ctx, testutil.DeleteChatSessionByID, *chatSessionID)
		}
		testPool.Exec(ctx, `DELETE FROM project_member WHERE project_id = $1`, projectID)
		testPool.Exec(ctx, `DELETE FROM project_resource WHERE project_id = $1`, projectID)
		testPool.Exec(ctx, `DELETE FROM search_index_change WHERE workspace_id = $1 AND entity_id = $2`, testWorkspaceID, projectID)
		testPool.Exec(ctx, `DELETE FROM project WHERE id = $1`, projectID)
	})
}

func withMemberEvalCtx(t *testing.T, r *http.Request, userID string) *http.Request {
	t.Helper()
	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      parseUUID(userID),
		WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load member %s: %v", userID, err)
	}
	return r.WithContext(middleware.SetMemberContext(r.Context(), testWorkspaceID, member))
}

// TestProjectWorkbench_FeatureFlagGate verifies Must-fix #4 on HTTP write routes:
// when multica_v1 is disabled, classic project routes keep working
// while workbench-only fields and endpoints return 403 feature_disabled.
func TestProjectWorkbench_FeatureFlagGate(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, false)
	agentID := createHandlerTestAgent(t, "FlagGateAgent", []byte("[]"))

	// Classic project create & update still succeed when flag is off.
	var classic ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":       "Classic Project",
		"description": "No workbench fields",
	}), testUserID)).Want(http.StatusCreated).JSON(&classic)
	cleanupCreatedProject(t, classic.ID, classic.ChatSessionID)

	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+classic.ID, map[string]any{
		"title": "Classic Project Updated",
	}), testUserID), "id", classic.ID)).Want(http.StatusOK)

	// Workbench fields on create -> 403 feature_disabled.
	rec := httptest.NewRecorder()
	h.CreateProject(rec, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Blocked Workbench Project",
		"lead_agent_id": agentID,
	}), testUserID))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "feature_disabled") {
		t.Fatalf("flag-off CreateProject(lead_agent_id) = %d %s, want 403 feature_disabled", rec.Code, rec.Body.String())
	}

	// Workbench fields on update -> 403 feature_disabled.
	rec = httptest.NewRecorder()
	h.UpdateProject(rec, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+classic.ID, map[string]any{
		"lead_agent_id": agentID,
	}), testUserID), "id", classic.ID))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "feature_disabled") {
		t.Fatalf("flag-off UpdateProject(lead_agent_id) = %d %s, want 403 feature_disabled", rec.Code, rec.Body.String())
	}

	// EditProjectDescription -> 403 feature_disabled.
	rec = httptest.NewRecorder()
	h.EditProjectDescription(rec, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+classic.ID+"/description-edit", map[string]any{
		"description": "override",
	}), testUserID), "id", classic.ID))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "feature_disabled") {
		t.Fatalf("flag-off EditProjectDescription = %d %s, want 403 feature_disabled", rec.Code, rec.Body.String())
	}

	// chat_turn autopilot create -> 403 feature_disabled.
	rec = httptest.NewRecorder()
	h.CreateAutopilot(rec, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/autopilots", map[string]any{
		"title":          "Flagged Chat Turn",
		"assignee_id":    agentID,
		"execution_mode": "chat_turn",
		"project_id":     classic.ID,
	}), testUserID))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "feature_disabled") {
		t.Fatalf("flag-off CreateAutopilot(chat_turn) = %d %s, want 403 feature_disabled", rec.Code, rec.Body.String())
	}
}

// TestProjectWorkbench_KickoffUTF8AndQueuedHandoff verifies Must-fix #6:
//   - Creating a project with >2000 Chinese runes truncates cleanly on rune boundaries
//     so UTF-8 stays valid and the kickoff turn is actually enqueued.
//   - Queued unexecuted follow-up user messages are excluded from Lead handoff history.
func TestProjectWorkbench_KickoffUTF8AndQueuedHandoff(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	agentID := createHandlerTestAgent(t, "KickoffUTF8Agent", []byte("[]"))
	dbfx.Exec(t, `UPDATE agent_runtime SET status = 'online' WHERE id = $1`, testRuntimeID)

	longChineseDesc := strings.Repeat("项目目标中文测试内容", 260) // 2600 runes, 7800 bytes
	var created ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":                "中文长目标项目",
		"description":          longChineseDesc,
		"lead_agent_id":        agentID,
		"trigger_lead_kickoff": true,
	}), testUserID)).Want(http.StatusCreated).JSON(&created)

	if created.ChatSessionID == nil || *created.ChatSessionID == "" {
		t.Fatal("expected created project to have chat_session_id")
	}
	if created.ChatSessionOwnerID == nil || *created.ChatSessionOwnerID != testUserID {
		t.Fatalf("chat_session_owner_id = %v, want %s", created.ChatSessionOwnerID, testUserID)
	}
	cleanupCreatedProject(t, created.ID, created.ChatSessionID)

	var kickoffContent string
	if err := testPool.QueryRow(ctx, `
		SELECT content FROM chat_message
		WHERE chat_session_id IN (SELECT session_id FROM project_channel_post WHERE project_id=$1 AND proactive) AND message_kind = $2
		ORDER BY created_at DESC LIMIT 1`,
		created.ID, protocol.ChatMessageKindProjectKickoff).Scan(&kickoffContent); err != nil {
		t.Fatalf("expected valid project_kickoff chat_message after 2600-rune Chinese goal: %v", err)
	}
	if !utf8.ValidString(kickoffContent) {
		t.Fatal("kickoff prompt contains invalid UTF-8")
	}
	if !strings.Contains(kickoffContent, "...") {
		t.Fatal("expected truncated kickoff prompt to contain ellipsis")
	}

	// Queue an unexecuted user follow-up message while the kickoff task is still pending.
	queuedTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      testRuntimeID,
		"chat_session_id": *created.ChatSessionID,
		"status":          "queued",
	})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": *created.ChatSessionID,
		"role":            "user",
		"content":         "UNEXECUTED_QUEUED_FOLLOWUP_SECRET",
		"task_id":         queuedTaskID,
		"message_kind":    protocol.ChatMessageKindMessage,
	})

	handoffRows, err := h.Queries.ListRecentChatMessagesForHandoff(ctx, db.ListRecentChatMessagesForHandoffParams{
		ChatSessionID: parseUUID(*created.ChatSessionID),
		Limit:         20,
	})
	if err != nil {
		t.Fatalf("ListRecentChatMessagesForHandoff: %v", err)
	}
	for _, row := range handoffRows {
		if strings.Contains(row.Content, "UNEXECUTED_QUEUED_FOLLOWUP_SECRET") {
			t.Fatalf("queued unexecuted follow-up leaked into handoff history: %+v", row)
		}
	}
}

// TestProjectWorkbench_PrivateScopeAndSimultaneousVisibilityUpdate verifies Must-fix #3:
//   - Binding a Lead Agent whose owner cannot see a private project returns 403 project_access_blocked.
//   - Simultaneously changing visibility to private + member_ids + lead_agent_id refreshes
//     search_index_change and broadcasts project:members_changed.
func TestProjectWorkbench_PrivateScopeAndSimultaneousVisibilityUpdate(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, bus := newWorkbenchHandler(t, true)
	suffix := time.Now().UnixNano()
	outsider := createWorkspaceMemberUser(t, "Priv Outsider", fmt.Sprintf("wb-outsider-%d@multica.test", suffix))
	teammate := createWorkspaceMemberUser(t, "Priv Teammate", fmt.Sprintf("wb-teammate-%d@multica.test", suffix))

	rtOut := dbfx.Runtime(t, "Outsider RT", testutil.Cols{"owner_id": outsider, "status": "online"})
	outsiderAgent := dbfx.Agent(t, "Outsider Lead Agent", rtOut, testutil.Cols{
		"owner_id":        outsider,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": outsiderAgent, "target_type": "workspace", "target_id": testWorkspaceID})

	// 1. Create private project binding outsider's agent -> 403 project_access_blocked.
	rec := httptest.NewRecorder()
	h.CreateProject(rec, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Private With Outsider Lead",
		"visibility":    projectaccess.VisibilityPrivate,
		"member_ids":    []string{testUserID},
		"lead_agent_id": outsiderAgent,
	}), testUserID))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), string(ReasonProjectAccessBlocked)) {
		t.Fatalf("CreateProject(private + outsider lead) = %d %s, want 403 %s", rec.Code, rec.Body.String(), ReasonProjectAccessBlocked)
	}

	// 2. Simultaneous update of visibility="private", member_ids, AND lead_agent_id.
	ownerAgent := createHandlerTestAgent(t, "OwnerVisLead", []byte("[]"))
	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Workspace To Private",
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, nil)

	membersChangedFired := make(chan events.Event, 2)
	bus.Subscribe(protocol.EventProjectMembersChanged, func(e events.Event) {
		membersChangedFired <- e
	})

	staleChangedAt := time.Now().UTC().Add(-time.Hour)
	dbfx.Exec(t, `UPDATE search_index_change SET changed_at = $3 WHERE workspace_id = $1 AND entity_id = $2`, testWorkspaceID, proj.ID, staleChangedAt)

	var updated ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"visibility":    projectaccess.VisibilityPrivate,
		"member_ids":    []string{testUserID, teammate},
		"lead_agent_id": ownerAgent,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK).JSON(&updated)
	cleanupCreatedProject(t, proj.ID, updated.ChatSessionID)

	var refreshedChangedAt time.Time
	if err := testPool.QueryRow(ctx, `SELECT changed_at FROM search_index_change WHERE workspace_id = $1 AND entity_id = $2`, testWorkspaceID, proj.ID).Scan(&refreshedChangedAt); err != nil {
		t.Fatalf("read search_index_change: %v", err)
	}
	if !refreshedChangedAt.After(staleChangedAt) {
		t.Fatalf("expected search_index_change.changed_at to advance on simultaneous visibility+lead update (stale=%v got=%v)", staleChangedAt, refreshedChangedAt)
	}
	select {
	case <-membersChangedFired:
	case <-time.After(2 * time.Second):
		t.Fatal("expected EventProjectMembersChanged on simultaneous visibility+lead update")
	}

	// Project editors can manage check-ins independently of the legacy session creator.
	rec = httptest.NewRecorder()
	h.UpdateProject(rec, withURLParam(withMemberEvalCtx(t, newRequestAs(teammate, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"checkin_enabled": true,
	}), teammate), "id", proj.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("second member updating checkin_enabled = %d %s, want 200", rec.Code, rec.Body.String())
	}
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(teammate, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"checkin_quiet_hours": service.CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "UTC"},
	}), teammate), "id", proj.ID)).Want(http.StatusOK)

}

// TestProjectWorkbench_DeleteCleansUpMainChatAndWakeups verifies Must-fix #2:
// deleting a project cancels pending tasks, archives its main chat_session, and
// ends all active chat_wakeups.
func TestProjectWorkbench_DeleteCleansUpMainChatAndWakeups(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	agentID := createHandlerTestAgent(t, "DeleteCleanupAgent", []byte("[]"))

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "To Be Deleted",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)

	if proj.ChatSessionID == nil || *proj.ChatSessionID == "" {
		t.Fatal("expected project to bind a main chat session")
	}
	sessionID := *proj.ChatSessionID
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      testRuntimeID,
		"chat_session_id": sessionID,
		"status":          "queued",
	})
	wakeupID := seedChatWakeup(t, sessionID, agentID, testUserID)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)

	testutil.Call(t, h.DeleteProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodDelete, "/api/projects/"+proj.ID, nil), testUserID), "id", proj.ID)).Want(http.StatusNoContent)

	sess, err := h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatalf("load chat_session after delete: %v", err)
	}
	if sess.Status != "archived" {
		t.Fatalf("chat_session status after project delete = %q, want archived", sess.Status)
	}
	task, err := h.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatalf("load task after delete: %v", err)
	}
	if task.Status != "cancelled" {
		t.Fatalf("task status after project delete = %q, want cancelled", task.Status)
	}
	w, err := h.Queries.GetChatWakeup(ctx, parseUUID(wakeupID))
	if err != nil {
		t.Fatalf("load wakeup after delete: %v", err)
	}
	if w.Status != "cancelled" || w.EndReason.String != "session_archived" {
		t.Fatalf("wakeup after project delete = status:%q reason:%q, want cancelled/session_archived", w.Status, w.EndReason.String)
	}
}

// TestProjectWorkbench_CheckinMessageMaskAndAutopilotValidation verifies Must-fix #1, #4, #7:
//   - chatMessageToResponse withholds internal prompt content for project_checkin while
//     preserving message_kind = "project_checkin".
//   - chat_turn autopilot handler rejects ordinary chats, rejects non-owner attempts,
//     rejects non-chat_turn modes with target_chat_session_id, and accepts valid targets.
func TestProjectWorkbench_CheckinMessageMaskAndAutopilotValidation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)

	// 1. Check-in message response preserves kind and withholds prompt body.
	resp := chatMessageToResponse(db.ChatMessage{
		ID:            parseUUID("019d9a85-0000-7000-8000-000000000099"),
		ChatSessionID: parseUUID("019d9a85-0000-7000-8000-000000000098"),
		Role:          "user",
		Content:       "[PROJECT CHECK-IN] Internal secret prompt instructions",
		MessageKind:   protocol.ChatMessageKindProjectCheckin,
	}, nil)
	if resp.MessageKind != protocol.ChatMessageKindProjectCheckin || resp.Content != "" {
		t.Fatalf("chatMessageToResponse(project_checkin) = kind:%q content:%q, want project_checkin / empty",
			resp.MessageKind, resp.Content)
	}

	// 2. Autopilot chat_turn handler validation.
	agentID := createHandlerTestAgent(t, "AutopilotTargetAgent", []byte("[]"))
	ordinaryChatID := createHandlerTestChatSession(t, agentID)

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Autopilot Target Project",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)

	// Ordinary chat session -> 400.
	rec := httptest.NewRecorder()
	h.CreateAutopilot(rec, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/autopilots", map[string]any{
		"title":                  "Bad Ordinary Chat Target",
		"assignee_id":            agentID,
		"execution_mode":         "chat_turn",
		"project_id":             proj.ID,
		"target_chat_session_id": ordinaryChatID,
	}), testUserID))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("CreateAutopilot(ordinary chat) = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Non-chat_turn mode with target_chat_session_id -> 400.
	rec = httptest.NewRecorder()
	h.CreateAutopilot(rec, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/autopilots", map[string]any{
		"title":                  "Bad RunOnly Target",
		"assignee_id":            agentID,
		"execution_mode":         "run_only",
		"target_chat_session_id": *proj.ChatSessionID,
	}), testUserID))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("CreateAutopilot(run_only + target_chat_session_id) = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Second member cannot attach a chat_turn autopilot to owner's private project main chat -> 403.
	suffix := time.Now().UnixNano()
	secondMember := createWorkspaceMemberUser(t, "Second Member", fmt.Sprintf("ap-second-%d@multica.test", suffix))
	rec = httptest.NewRecorder()
	h.CreateAutopilot(rec, withMemberEvalCtx(t, newRequestAs(secondMember, http.MethodPost, "/api/autopilots", map[string]any{
		"title":          "Hijack Chat Turn",
		"assignee_id":    agentID,
		"execution_mode": "chat_turn",
		"project_id":     proj.ID,
	}), secondMember))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("second member CreateAutopilot(chat_turn) = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// Valid owner request -> 201 and target_chat_session_id normalized to project's main chat.
	var apResp AutopilotResponse
	testutil.Call(t, h.CreateAutopilot, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/autopilots", map[string]any{
		"title":          "Valid Project Chat Turn",
		"assignee_id":    agentID,
		"execution_mode": "chat_turn",
		"project_id":     proj.ID,
	}), testUserID)).Want(http.StatusCreated).JSON(&apResp)
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, apResp.ID)
		testPool.Exec(ctx, testutil.DeleteAutopilotByID, apResp.ID)
	})
	if apResp.TargetChatSessionID == nil || *apResp.TargetChatSessionID != *proj.ChatSessionID {
		t.Fatalf("created chat_turn autopilot target_chat_session_id = %v, want %s", apResp.TargetChatSessionID, *proj.ChatSessionID)
	}

	// GET /api/projects/{id} returns chat_session_owner_id.
	var gotProj ProjectResponse
	testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+proj.ID, nil), testUserID), "id", proj.ID)).Want(http.StatusOK).JSON(&gotProj)
	if gotProj.ChatSessionOwnerID == nil || *gotProj.ChatSessionOwnerID != testUserID {
		t.Fatalf("GetProject chat_session_owner_id = %v, want %s", gotProj.ChatSessionOwnerID, testUserID)
	}
	_ = json.Marshal
}

func TestProjectWorkbench_LeadSwapQueuedFollowupAndClearLead(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	dbfx.Exec(t, `UPDATE agent_runtime SET status = 'online' WHERE id = $1`, testRuntimeID)

	agentA := createHandlerTestAgent(t, "SwapQueueLeadA", []byte("[]"))
	agentB := createHandlerTestAgent(t, "SwapQueueLeadB", []byte("[]"))
	agentNoRT := dbfx.Agent(t, "SwapQueueLeadNoRT", "", testutil.Cols{
		"owner_id":        testUserID,
		"runtime_id":      nil,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agentNoRT, "target_type": "workspace", "target_id": testWorkspaceID})

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":                "Swap Queue Project",
		"lead_agent_id":        agentA,
		"trigger_lead_kickoff": true,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	if proj.ChatSessionID == nil {
		t.Fatal("expected chat_session_id on created workbench project")
	}
	sessionID := *proj.ChatSessionID
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM chat_draft_restore WHERE chat_session_id = $1`, sessionID)
	})

	dbfx.Task(t, agentA, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "running", "issue_id": nil})
	var sent SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Private follow-up for A",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent)
	if !sent.Queued {
		t.Fatal("expected follow-up to be queued behind running private turn")
	}

	// Swap Lead A -> Lead B (online runtime).
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	privateTask, err := h.Queries.GetAgentTask(ctx, parseUUID(sent.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(privateTask.AgentID) != agentA || privateTask.Status != "queued" {
		t.Fatalf("private follow-up = agent:%s status:%q, want agent:%s queued",
			uuidToString(privateTask.AgentID), privateTask.Status, agentA)
	}
	wkSvc := &service.ChatWakeupService{Tasks: h.TaskService}
	if err := wkSvc.CheckClaim(ctx, privateTask); err != nil {
		t.Fatalf("CheckClaim(private follow-up for A) = %v, want nil", err)
	}
	staleTask := privateTask
	staleTask.AgentID = parseUUID(agentB)
	if err := wkSvc.CheckClaim(ctx, staleTask); !errors.Is(err, service.ErrChatWakeupClaimForbidden) {
		t.Fatalf("CheckClaim(stale B follow-up) = %v, want ErrChatWakeupClaimForbidden", err)
	}

	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentNoRT,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	stillQueued, err := h.Queries.GetAgentTask(ctx, parseUUID(sent.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if stillQueued.Status != "queued" {
		t.Fatalf("follow-up after swap to no-runtime agent status = %q, want queued", stillQueued.Status)
	}
	restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if len(restores) != 0 {
		t.Fatalf("swap unexpectedly restored private drafts: %+v", restores)
	}

	// Swap back to A, add an active wakeup + queued kickoff, then CLEAR lead_agent_id: null.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentA,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)
	queuedForClear := dbfx.Task(t, agentA, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "queued"})
	wakeupID := seedChatWakeup(t, sessionID, agentA, testUserID)

	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": nil,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	clearedTask, err := h.Queries.GetAgentTask(ctx, parseUUID(queuedForClear))
	if err != nil {
		t.Fatal(err)
	}
	if clearedTask.Status != "cancelled" {
		t.Fatalf("task status after clearing lead_agent_id = %q, want cancelled", clearedTask.Status)
	}
	clearedWakeup, err := h.Queries.GetChatWakeup(ctx, parseUUID(wakeupID))
	if err != nil {
		t.Fatal(err)
	}
	if clearedWakeup.Status != "cancelled" {
		t.Fatalf("wakeup status after clearing lead_agent_id = %q, want cancelled", clearedWakeup.Status)
	}
	clearedSess, err := h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if clearedSess.Status != "archived" {
		t.Fatalf("chat session status after clearing lead_agent_id = %q, want archived", clearedSess.Status)
	}
}

// TestProjectWorkbench_CreateCheckinConfigAndArchiveRestore verifies Round-2 Must-fix #4:
//   - POST /api/projects honors checkin_enabled=true & checkin_interval_seconds=3600
//     and populates checkin_next_at.
//   - Archiving disables check-in, clears checkin_next_at, and cancels pending check-ins.
//   - Restoring keeps check-in disabled until explicitly re-enabled.
func TestProjectWorkbench_CreateCheckinConfigAndArchiveRestore(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	agentID := createHandlerTestAgent(t, "CreateCheckinAgent", []byte("[]"))

	var created ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":                    "Checkin On Create",
		"lead_agent_id":            agentID,
		"checkin_enabled":          true,
		"checkin_interval_seconds": 3600,
	}), testUserID)).Want(http.StatusCreated).JSON(&created)
	cleanupCreatedProject(t, created.ID, created.ChatSessionID)

	if !created.CheckinEnabled || created.CheckinIntervalSeconds != 3600 || created.CheckinNextAt == nil {
		t.Fatalf("create check-in config ignored: enabled=%v interval=%d next_at=%v",
			created.CheckinEnabled, created.CheckinIntervalSeconds, created.CheckinNextAt)
	}
	sessionID := *created.ChatSessionID

	// Seed a queued project_checkin task and make project due, then Archive -> Restore.
	checkinTaskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "queued"})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID,
		"role":            "user",
		"content":         "[PROJECT CHECK-IN] stale pre-archive check-in",
		"task_id":         checkinTaskID,
		"message_kind":    protocol.ChatMessageKindProjectCheckin,
	})
	dbfx.Exec(t, `UPDATE project SET checkin_next_at = now() - interval '1 minute' WHERE id = $1`, created.ID)

	var archResp ArchiveProjectResponse
	testutil.Call(t, h.ArchiveProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+created.ID+"/archive", nil), testUserID), "id", created.ID)).Want(http.StatusOK).JSON(&archResp)
	if archResp.CheckinEnabled || archResp.CheckinNextAt != nil {
		t.Fatalf("archive did not disable/clear check-in: enabled=%v next_at=%v", archResp.CheckinEnabled, archResp.CheckinNextAt)
	}
	cancelledCheckin, err := h.Queries.GetAgentTask(ctx, parseUUID(checkinTaskID))
	if err != nil {
		t.Fatal(err)
	}
	if cancelledCheckin.Status != "cancelled" {
		t.Fatalf("pending check-in task after archive = %q, want cancelled", cancelledCheckin.Status)
	}

	var restored ProjectResponse
	testutil.Call(t, h.RestoreProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+created.ID+"/restore", nil), testUserID), "id", created.ID)).Want(http.StatusOK).JSON(&restored)
	if restored.CheckinEnabled || restored.CheckinNextAt != nil {
		t.Fatalf("restore re-enabled check-in unexpectedly: enabled=%v next_at=%v", restored.CheckinEnabled, restored.CheckinNextAt)
	}
}

// TestProjectWorkbench_QueuedCheckinExcludedFromEditableQueueAndClear verifies
// Round-2 Must-fix #5: queued project_checkin turns never appear in queuedChatPreviews
// and are never cancelled when the user clears queued human follow-ups.
func TestProjectWorkbench_QueuedCheckinExcludedFromEditableQueueAndClear(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	agentID := createHandlerTestAgent(t, "QueueCheckinFilterAgent", []byte("[]"))

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Queue Filter Project",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	headTaskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "running"})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "Active turn", "task_id": headTaskID, "message_kind": protocol.ChatMessageKindMessage,
	})
	humanQueuedID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "queued"})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "Human follow-up", "task_id": humanQueuedID, "message_kind": protocol.ChatMessageKindMessage,
	})
	checkinQueuedID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "chat_session_id": sessionID, "status": "queued"})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "[PROJECT CHECK-IN] Automated digest", "task_id": checkinQueuedID, "message_kind": protocol.ChatMessageKindProjectCheckin,
	})

	// Pending endpoint must expose ONLY the human follow-up in queued_tasks, never project_checkin.
	var pending PendingChatTaskResponse
	testutil.Call(t, h.GetPendingChatTask, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+sessionID+"/pending-task", nil), testUserID), "sessionId", sessionID)).Want(http.StatusOK).JSON(&pending)
	if len(pending.QueuedTasks) != 1 || pending.QueuedTasks[0].TaskID != humanQueuedID || pending.QueuedTasks[0].MessageKind != protocol.ChatMessageKindMessage {
		t.Fatalf("pending.QueuedTasks = %+v, want only human follow-up %s", pending.QueuedTasks, humanQueuedID)
	}

	// Clearing the human queue cancels ONLY humanQueuedID and leaves checkinQueuedID queued.
	testutil.Call(t, h.ClearQueuedChatTasks, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodDelete, "/api/chat/sessions/"+sessionID+"/queued-tasks", nil), testUserID), "sessionId", sessionID)).Want(http.StatusNoContent)

	humanAfter, _ := h.Queries.GetAgentTask(ctx, parseUUID(humanQueuedID))
	checkinAfter, _ := h.Queries.GetAgentTask(ctx, parseUUID(checkinQueuedID))
	if humanAfter.Status != "cancelled" {
		t.Fatalf("human follow-up after clear = %q, want cancelled", humanAfter.Status)
	}
	if checkinAfter.Status != "queued" {
		t.Fatalf("automated project_checkin after human queue clear = %q, want queued", checkinAfter.Status)
	}
}

func TestProjectWorkbench_LeadSwap_PrivateSupplementsStayWithOriginalAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, bus := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r3-sup-rt-a", testutil.Cols{"provider": "codex"})
	rtB := dbfx.Runtime(t, "r3-sup-rt-b", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R3 Sup Lead A", rtA)
	agentB := dbfx.Agent(t, "R3 Sup Lead B", rtB)

	var finalized []events.Event
	bus.Subscribe(protocol.EventChatCancelFinalized, func(e events.Event) {
		finalized = append(finalized, e)
	})

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "R3 Supplement Handoff Project",
		"lead_agent_id": agentA,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	startSteerableTurn := func(agentID, runtimeID, prompt string) string {
		taskID := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":      runtimeID,
			"chat_session_id": sessionID,
			"issue_id":        nil,
			"status":          "dispatched",
		})
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, taskID)
		dbfx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": prompt,
		})
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
			"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
		}), "taskId", taskID)
		testutil.Call(t, h.StartTask, req).Want(http.StatusOK)
		return taskID
	}

	sendSteer := func(content string) SendChatMessageResponse {
		var sent SendChatMessageResponse
		req := withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": content,
			"steer":   true,
		}), testUserID), "sessionId", sessionID)
		testutil.Call(t, h.SendChatMessage, req).Want(http.StatusCreated).JSON(&sent)
		return sent
	}

	claimSupplement := func(taskID string) string {
		var body struct {
			MessageID string `json:"comment_id"`
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)
		testutil.Call(t, h.ClaimTaskSupplement, req).Want(http.StatusOK).JSON(&body)
		return body.MessageID
	}

	taskA1 := startSteerableTurn(agentA, rtA, "Initial A turn")
	deliveredSup := sendSteer("Already read by A")
	if !deliveredSup.Steered {
		t.Fatalf("expected deliveredSup to steer into %s, got %+v", taskA1, deliveredSup)
	}
	if got := claimSupplement(taskA1); got != deliveredSup.MessageID {
		t.Fatalf("claim deliveredSup = %q, want %q", got, deliveredSup.MessageID)
	}
	testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{
		"delivered": true,
	}), "taskId", taskA1, "commentId", deliveredSup.MessageID)).Want(http.StatusOK)

	pendingSup := sendSteer("Unread private guidance")
	if !pendingSup.Steered {
		t.Fatalf("expected pendingSup to steer into %s, got %+v", taskA1, pendingSup)
	}

	// Swap A -> B before A claims pendingSup.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	if got := claimSupplement(taskA1); got != pendingSup.MessageID {
		t.Fatalf("private supplement = %s, want %s", got, pendingSup.MessageID)
	}
	if len(finalized) != 0 || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id=$1", agentB) != 0 {
		t.Fatal("lead swap cancelled or reassigned private work")
	}
}

// TestProjectWorkbench_ClearLeadAndRebindRestoresActiveSession verifies Round 3
// Must-fix #3: clearing Lead Agent archives the session and stops check-in +
// wakeups; re-binding back to the same Lead A or switching to Lead B by the
// same owner restores the session to active with full history intact, lets the
// very next SendChatMessage succeed (201, not 400 archived), keeps previously
// disabled check-in and ended wakeups off, and rejects non-owner re-binds (403).
func TestProjectWorkbench_ClearLeadAndRebindRestoresActiveSession(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r3-rebind-rt-a", testutil.Cols{"provider": "codex"})
	rtB := dbfx.Runtime(t, "r3-rebind-rt-b", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R3 Rebind Lead A", rtA)
	agentB := dbfx.Agent(t, "R3 Rebind Lead B", rtB)
	otherMemberID := dbfx.User(t, "r3-rebind-other@example.com", "R3 Rebind Other Member")
	dbfx.Member(t, testWorkspaceID, otherMemberID, "member")

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":                    "R3 Clear & Rebind Project",
		"lead_agent_id":            agentA,
		"checkin_enabled":          true,
		"checkin_interval_seconds": 3600,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	// Seed an initial human message + an active wakeup before clearing Lead.
	var firstMsg SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "History message 1",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&firstMsg)

	wakeupID := seedChatWakeup(t, sessionID, agentA, testUserID)

	// Clear Lead Agent -> session archived, check-in off, wakeup ended.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": nil,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	sessAfterClear, err := h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil || sessAfterClear.Status != "archived" {
		t.Fatalf("session after clear = %q (err=%v), want archived", sessAfterClear.Status, err)
	}
	var wakeupStatus string
	_ = testPool.QueryRow(ctx, `SELECT status FROM chat_wakeup WHERE id = $1`, wakeupID).Scan(&wakeupStatus)
	if wakeupStatus == "active" {
		t.Fatalf("wakeup stayed active after clear Lead")
	}

	// Non-owner attempting to re-bind must be rejected with 403.
	rec := httptest.NewRecorder()
	h.UpdateProject(rec, withURLParam(withMemberEvalCtx(t, newRequestAs(otherMemberID, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentA,
	}), otherMemberID), "id", proj.ID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner re-bind status = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// Owner re-binds back to Lead A -> 200, session active, check-in stays off, wakeup stays off.
	var reboundA ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentA,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK).JSON(&reboundA)
	if reboundA.CheckinEnabled || reboundA.CheckinNextAt != nil {
		t.Fatalf("check-in unexpectedly re-enabled on rebind A: enabled=%v next=%v", reboundA.CheckinEnabled, reboundA.CheckinNextAt)
	}
	sessAfterRebindA, _ := h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if sessAfterRebindA.Status != "active" {
		t.Fatalf("session status after rebind A = %q, want active", sessAfterRebindA.Status)
	}
	_ = testPool.QueryRow(ctx, `SELECT status FROM chat_wakeup WHERE id = $1`, wakeupID).Scan(&wakeupStatus)
	if wakeupStatus == "active" {
		t.Fatalf("previously ended wakeup reactivated on rebind A")
	}

	// First send after rebind A must succeed (201), NOT 400 archived.
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Message after rebind A",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated)

	// Clear again and re-bind to a different Lead B -> 200, session active on B, history intact, first send 201.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": nil,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	var reboundB ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK).JSON(&reboundB)
	if reboundB.CheckinEnabled || reboundB.CheckinNextAt != nil {
		t.Fatalf("check-in unexpectedly re-enabled on rebind B")
	}
	sessAfterRebindB, _ := h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if sessAfterRebindB.Status != "active" || uuidToString(sessAfterRebindB.AgentID) != agentA {
		t.Fatalf("session after rebind B = status:%q agent:%s, want active / %s", sessAfterRebindB.Status, uuidToString(sessAfterRebindB.AgentID), agentA)
	}
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Message after rebind B",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated)

	// Original history message must still exist in the session.
	if _, err := h.Queries.GetChatMessage(ctx, parseUUID(firstMsg.MessageID)); err != nil {
		t.Fatalf("original history message lost across clear/rebind: %v", err)
	}
}

// TestProjectWorkbench_ClearLead_BidirectionalLateAckAndRebind verifies Round 4
// Must-fix #1 in both directions (rebind-before-ack and ack-before-rebind), for
// both cancel-ack and rejection ack (delivered=false), plus the delivered=true
// control that must neither re-enqueue nor spuriously restore to draft.
func TestProjectWorkbench_ClearLead_BidirectionalLateAckAndRebind(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	type clearCase struct {
		name             string
		rebindTarget     string // "A" or "B"
		ackBeforeRebind  bool
		rejectInsteadAck bool
		deliverBeforeAck bool
	}
	cases := []clearCase{
		{name: "rebind_A_then_late_cancel_ack", rebindTarget: "A"},
		{name: "rebind_B_then_late_cancel_ack", rebindTarget: "B"},
		{name: "rebind_B_then_late_reject_ack", rebindTarget: "B", rejectInsteadAck: true},
		{name: "cancel_ack_then_rebind_B", rebindTarget: "B", ackBeforeRebind: true},
		{name: "delivered_ack_before_cancel_ack_not_resent_or_restored", rebindTarget: "B", deliverBeforeAck: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, bus := newWorkbenchHandler(t, true)
			rtA := dbfx.Runtime(t, "r4-clr-a-"+tc.name, testutil.Cols{"provider": "codex"})
			rtB := dbfx.Runtime(t, "r4-clr-b-"+tc.name, testutil.Cols{"provider": "codex"})
			agentA := dbfx.Agent(t, "R4 Clear A "+tc.name, rtA)
			agentB := dbfx.Agent(t, "R4 Clear B "+tc.name, rtB)

			var finalized []events.Event
			bus.Subscribe(protocol.EventChatCancelFinalized, func(e events.Event) {
				finalized = append(finalized, e)
			})

			var proj ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title":         "R4 Clear " + tc.name,
				"lead_agent_id": agentA,
			}), testUserID)).Want(http.StatusCreated).JSON(&proj)
			cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
			sessionID := *proj.ChatSessionID

			taskID := dbfx.Task(t, agentA, testutil.Cols{
				"runtime_id":      rtA,
				"chat_session_id": sessionID,
				"issue_id":        nil,
				"status":          "dispatched",
			})
			dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, taskID)
			dbfx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": "Original turn",
			})
			testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
				"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
			}), "taskId", taskID)).Want(http.StatusOK)
			// Mark original turn as having streamed output so deferred cancel settles
			// the original turn to "Stopped." and isolates supplement draft restore.
			dbfx.Exec(t, `INSERT INTO task_message (task_id, seq, type, content) VALUES ($1, 1, 'text', 'partial output')`, taskID)

			var sent SendChatMessageResponse
			testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
				"content": "Guidance during clear " + tc.name,
				"steer":   true,
			}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent)
			if !sent.Steered {
				t.Fatalf("expected supplement to steer into %s", taskID)
			}

			// Daemon claims supplement -> status = 'delivering'.
			var claimed struct {
				MessageID string `json:"comment_id"`
			}
			testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)).Want(http.StatusOK).JSON(&claimed)
			if claimed.MessageID != sent.MessageID {
				t.Fatalf("claimed = %q, want %q", claimed.MessageID, sent.MessageID)
			}

			// Clear Lead Agent.
			testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
				"lead_agent_id": nil,
			}), testUserID), "id", proj.ID)).Want(http.StatusOK)

			if tc.deliverBeforeAck {
				testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{
					"delivered": true,
				}), "taskId", taskID, "commentId", sent.MessageID)).Want(http.StatusOK)
			}

			rebindAgentID := agentA
			if tc.rebindTarget == "B" {
				rebindAgentID = agentB
			}
			doRebind := func() {
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
					"lead_agent_id": rebindAgentID,
				}), testUserID), "id", proj.ID)).Want(http.StatusOK)
			}
			doLateReceipt := func() {
				if tc.rejectInsteadAck {
					testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{
						"delivered": false,
						"error":     "provider_rejected",
					}), "taskId", taskID, "commentId", sent.MessageID)).Want(http.StatusOK)
				} else {
					if !h.TaskService.FinalizeDeferredCancelledChat(ctx, parseUUID(taskID)) {
						t.Fatalf("expected FinalizeDeferredCancelledChat(%s) to run", taskID)
					}
				}
			}

			finalized = nil
			if tc.ackBeforeRebind {
				doLateReceipt()
				doRebind()
			} else {
				doRebind()
				doLateReceipt()
			}

			// In ALL cases, 0 new queued/dispatched/running tasks may exist on the session.
			var activeCount int
			_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status IN ('queued', 'dispatched', 'running', 'deferred')`, sessionID).Scan(&activeCount)
			if activeCount != 0 {
				t.Fatalf("expected 0 active/queued tasks after Lead clear + late receipt, got %d", activeCount)
			}

			restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
			if err != nil {
				t.Fatalf("list restores: %v", err)
			}
			if tc.deliverBeforeAck {
				if len(restores) != 0 {
					t.Fatalf("delivered supplement must not be restored to draft, got %d", len(restores))
				}
				if _, err := h.Queries.GetChatMessage(ctx, parseUUID(sent.MessageID)); err != nil {
					t.Fatalf("delivered supplement message should remain in history: %v", err)
				}
			} else {
				if len(restores) != 1 || restores[0].Content != "Guidance during clear "+tc.name {
					t.Fatalf("expected 1 draft restore for undelivered supplement, got %+v", restores)
				}
				foundRestoredEvent := false
				for _, ev := range finalized {
					if p, ok := ev.Payload.(protocol.ChatCancelFinalizedPayload); ok && p.Outcome == protocol.ChatCancelOutcomeRestored && p.MessageID == sent.MessageID {
						foundRestoredEvent = true
					}
				}
				if !foundRestoredEvent {
					t.Fatalf("expected chat:cancel_finalized(restored) for message %s, got %+v", sent.MessageID, finalized)
				}
			}
		})
	}
}

func TestProjectWorkbench_NetworkRetryInterleavedWithLeadSwap_Bidirectional(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	setupProjectAndRunningTurn := func(t *testing.T, name string, attempt int32) (*Handler, *events.Bus, ProjectResponse, string, string, string, string, string, string) {
		t.Helper()
		h, bus := newWorkbenchHandler(t, true)
		rtA := dbfx.Runtime(t, "r4-net-a-"+name, testutil.Cols{"provider": "codex"})
		rtB := dbfx.Runtime(t, "r4-net-b-"+name, testutil.Cols{"provider": "codex"})
		agentA := dbfx.Agent(t, "R4 Net A "+name, rtA)
		agentB := dbfx.Agent(t, "R4 Net B "+name, rtB)
		agentNoRT := dbfx.Agent(t, "R4 Net NoRT "+name, "", testutil.Cols{"runtime_id": nil})

		var proj ProjectResponse
		testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
			"title":         "R4 Net " + name,
			"lead_agent_id": agentA,
		}), testUserID)).Want(http.StatusCreated).JSON(&proj)
		cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
		sessionID := *proj.ChatSessionID

		taskID := dbfx.Task(t, agentA, testutil.Cols{
			"runtime_id":        rtA,
			"chat_session_id":   sessionID,
			"issue_id":          nil,
			"status":            "dispatched",
			"attempt":           attempt,
			"max_attempts":      int32(3),
			"initiator_user_id": testUserID,
		})
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, taskID)
		dbfx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": "Root prompt " + name,
		})
		testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
			"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
		}), "taskId", taskID)).Want(http.StatusOK)
		return h, bus, proj, sessionID, taskID, agentA, agentB, agentNoRT, rtB
	}

	for _, name := range []string{"swap-first", "retry-first", "deferred-no-runtime", "no-runtime-first"} {
		t.Run(name, func(t *testing.T) {
			attempt := int32(1)
			if name == "deferred-no-runtime" {
				attempt = 2
			}
			h, _, proj, sid, task, agentA, agentB, noRT, _ := setupProjectAndRunningTurn(t, name, attempt)
			next := agentB
			if strings.Contains(name, "no-runtime") {
				next = noRT
			}
			swap := func() {
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{"lead_agent_id": next}), testUserID), "id", proj.ID)).Want(200)
			}
			if strings.HasSuffix(name, "-first") && name != "retry-first" {
				swap()
			}
			if _, err := h.TaskService.FailTask(ctx, parseUUID(task), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if name == "retry-first" || name == "deferred-no-runtime" {
				swap()
			}
			if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id=$1 AND chat_session_id=$2 AND status IN ('queued','deferred')", agentA, sid) != 1 || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id=$1 AND chat_session_id=$2", next, sid) != 0 {
				t.Fatal("private retry moved or lost after swap")
			}
		})
	}
}

func TestProjectWorkbench_GetPendingChatTask_CanSupplementAfterLeadChange(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r4-nit-rt-a", testutil.Cols{"provider": "codex"})
	rtB := dbfx.Runtime(t, "r4-nit-rt-b", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R4 Nit Lead A", rtA)
	agentB := dbfx.Agent(t, "R4 Nit Lead B", rtB)

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "R4 CanSupplement Nit Project",
		"lead_agent_id": agentA,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	startSteerable := func(agentID, rtID, prompt string) string {
		taskID := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": rtID, "chat_session_id": sessionID, "issue_id": nil, "status": "dispatched",
		})
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, taskID)
		dbfx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": prompt,
		})
		testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
			"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
		}), "taskId", taskID)).Want(http.StatusOK)
		return taskID
	}

	getPending := func() PendingChatTaskResponse {
		var pending PendingChatTaskResponse
		testutil.Call(t, h.GetPendingChatTask, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+sessionID+"/pending-task", nil), testUserID), "sessionId", sessionID)).Want(http.StatusOK).JSON(&pending)
		return pending
	}

	taskA := startSteerable(agentA, rtA, "A running turn")
	if p := getPending(); !p.CanSupplement {
		t.Fatalf("while active Lead A is running, expected can_supplement=true, got %+v", p)
	}

	// Swap A -> B while A is still finishing and B has not started yet.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	if p := getPending(); !p.CanSupplement {
		t.Fatalf("after swap to B while only outgoing Lead A (%s) is running, expected can_supplement=true, got %+v", taskA, p)
	}

	var steered SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Steer into A", "steer": true,
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&steered)
	if !steered.Steered || steered.TaskID != taskA {
		t.Fatalf("private steer = %+v, want original task %s", steered, taskA)
	}
}

// TestProjectWorkbench_StopBeforeClearLead_BidirectionalLateReceiptsAndRebind
// verifies Round 5 Must-fix #1 (P0): when the user clicks Stop on an active
// turn that has a claimed-but-unacked ('delivering') supplement, THEN clears
// Lead Agent, THEN re-binds Lead A or Lead B BEFORE late cancel-ack / reject /
// delivered-ack arrives, stale instructions never re-enqueue: undelivered
// guidance restores to draft exactly once and delivered guidance stays only in
// history — matching the reverse order (receipt before re-bind).
func TestProjectWorkbench_StopBeforeClearLead_BidirectionalLateReceiptsAndRebind(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	type tc struct {
		name           string
		rebindToB      bool
		receiptBefore  bool
		receiptPattern string // "cancel_ack", "reject_then_cancel_ack", "delivered_ack_then_cancel_ack"
	}
	cases := []tc{
		{name: "stop_clear_rebindA_then_cancel_ack", rebindToB: false, receiptBefore: false, receiptPattern: "cancel_ack"},
		{name: "stop_clear_rebindB_then_cancel_ack", rebindToB: true, receiptBefore: false, receiptPattern: "cancel_ack"},
		{name: "stop_clear_rebindA_then_reject_and_cancel_ack", rebindToB: false, receiptBefore: false, receiptPattern: "reject_then_cancel_ack"},
		{name: "stop_clear_rebindB_then_reject_and_cancel_ack", rebindToB: true, receiptBefore: false, receiptPattern: "reject_then_cancel_ack"},
		{name: "stop_clear_rebindA_then_delivered_ack_and_cancel_ack", rebindToB: false, receiptBefore: false, receiptPattern: "delivered_ack_then_cancel_ack"},
		{name: "stop_clear_rebindB_then_delivered_ack_and_cancel_ack", rebindToB: true, receiptBefore: false, receiptPattern: "delivered_ack_then_cancel_ack"},
		{name: "stop_clear_cancel_ack_then_rebindB", rebindToB: true, receiptBefore: true, receiptPattern: "cancel_ack"},
		{name: "stop_clear_reject_and_cancel_ack_then_rebindB", rebindToB: true, receiptBefore: true, receiptPattern: "reject_then_cancel_ack"},
		{name: "stop_clear_delivered_ack_and_cancel_ack_then_rebindB", rebindToB: true, receiptBefore: true, receiptPattern: "delivered_ack_then_cancel_ack"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, _ := newWorkbenchHandler(t, true)
			rtA := dbfx.Runtime(t, "r5-p0-rt-a-"+c.name, testutil.Cols{"provider": "codex"})
			rtB := dbfx.Runtime(t, "r5-p0-rt-b-"+c.name, testutil.Cols{"provider": "codex"})
			agentA := dbfx.Agent(t, "R5 P0 Lead A "+c.name, rtA)
			agentB := dbfx.Agent(t, "R5 P0 Lead B "+c.name, rtB)

			var proj ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title":         "R5 P0 " + c.name,
				"lead_agent_id": agentA,
			}), testUserID)).Want(http.StatusCreated).JSON(&proj)
			cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
			sessionID := *proj.ChatSessionID

			// Start a steerable running turn on A with an existing task_message
			// so Stop keeps P0 in history and defers only supplement settlement.
			taskID := dbfx.Task(t, agentA, testutil.Cols{
				"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "dispatched",
			})
			dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, taskID)
			dbfx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": "Root prompt " + c.name,
			})
			dbfx.Insert(t, "task_message", testutil.Cols{
				"task_id": taskID, "seq": 1, "type": "assistant", "content": "working...",
			})
			testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
				"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
			}), "taskId", taskID)).Want(http.StatusOK)

			// Steer S1 and have A claim it (status = 'delivering', not yet acked).
			sup1Text := "Claimed unacked guidance S1 " + c.name
			var sent1 SendChatMessageResponse
			testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
				"content": sup1Text, "steer": true,
			}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent1)
			if !sent1.Steered {
				t.Fatalf("expected S1 to steer into %s", taskID)
			}
			var claimed struct {
				MessageID string `json:"comment_id"`
			}
			testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)).Want(http.StatusOK).JSON(&claimed)
			if claimed.MessageID != sent1.MessageID {
				t.Fatalf("claimed = %q, want %q", claimed.MessageID, sent1.MessageID)
			}

			// For the delivered-ack case, also add a second un-claimed ('pending')
			// supplement S2 so we prove S1 stays in history ONLY while S2 restores
			// to draft exactly once.
			sup2Text := "Unclaimed guidance S2 " + c.name
			if c.receiptPattern == "delivered_ack_then_cancel_ack" {
				var sent2 SendChatMessageResponse
				testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
					"content": sup2Text, "steer": true,
				}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent2)
				if !sent2.Steered {
					t.Fatalf("expected S2 to steer into %s", taskID)
				}
			}

			// 1. User clicks Stop FIRST (task becomes cancelled, waiting for cancel-ack).
			if _, err := h.TaskService.CancelTaskWithResult(ctx, parseUUID(taskID), service.CancelTaskOptions{
				UserInitiated: true,
				CancelledBy: service.TaskCancellationActor{
					Type: "member",
					ID:   parseUUID(testUserID),
					Name: "Test User",
				},
				ClientSupportsDraftRestore: true,
			}); err != nil {
				t.Fatalf("CancelTaskWithResult: %v", err)
			}

			// 2. User clears Lead Agent AFTER Stop.
			testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
				"lead_agent_id": nil,
			}), testUserID), "id", proj.ID)).Want(http.StatusOK)

			targetLead := agentA
			targetRT := rtA
			if c.rebindToB {
				targetLead = agentB
				targetRT = rtB
			}

			rebind := func() {
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
					"lead_agent_id": targetLead,
				}), testUserID), "id", proj.ID)).Want(http.StatusOK)
			}
			deliverReceipt := func() {
				switch c.receiptPattern {
				case "cancel_ack":
					testutil.Call(t, h.AckTaskCancelled, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/cancel-ack", map[string]any{}), "taskId", taskID)).Want(http.StatusOK)
				case "reject_then_cancel_ack":
					testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": false}), "taskId", taskID, "commentId", sent1.MessageID)).Want(http.StatusOK)
					testutil.Call(t, h.AckTaskCancelled, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/cancel-ack", map[string]any{}), "taskId", taskID)).Want(http.StatusOK)
				case "delivered_ack_then_cancel_ack":
					testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", taskID, "commentId", sent1.MessageID)).Want(http.StatusOK)
					testutil.Call(t, h.AckTaskCancelled, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/cancel-ack", map[string]any{}), "taskId", taskID)).Want(http.StatusOK)
				}
			}

			if c.receiptBefore {
				deliverReceipt()
				rebind()
			} else {
				rebind()
				deliverReceipt()
			}

			// In EVERY order and receipt pattern, zero tasks may be queued or claimable.
			var activeCount int
			_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID).Scan(&activeCount)
			if activeCount != 0 {
				t.Fatalf("expected 0 queued/active tasks after stop->clear->rebind, got %d", activeCount)
			}
			var claimResp struct {
				Task *AgentTaskResponse `json:"task"`
			}
			testutil.Call(t, h.ClaimTaskByRuntime, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+targetRT+"/tasks/claim", nil), "runtimeId", targetRT)).Want(http.StatusOK).JSON(&claimResp)
			if claimResp.Task != nil {
				t.Fatalf("re-bound Lead claimed stale task %s (%q), want nil", claimResp.Task.ID, claimResp.Task.ChatMessage)
			}

			restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
			if err != nil {
				t.Fatalf("list restores: %v", err)
			}
			var s1InHistory int
			_ = testPool.QueryRow(ctx, `SELECT count(*) FROM chat_message WHERE id = $1`, sent1.MessageID).Scan(&s1InHistory)

			if c.receiptPattern == "delivered_ack_then_cancel_ack" {
				if s1InHistory != 1 {
					t.Fatalf("delivered S1 must remain in chat_message history, count=%d", s1InHistory)
				}
				if len(restores) != 1 || restores[0].Content != sup2Text {
					t.Fatalf("restores = %+v, want exactly 1 restore for unclaimed S2 (%q) and none for delivered S1", restores, sup2Text)
				}
			} else {
				if s1InHistory != 0 {
					t.Fatalf("undelivered S1 must be removed from chat_message after draft restore, count=%d", s1InHistory)
				}
				if len(restores) != 1 || restores[0].Content != sup1Text {
					t.Fatalf("restores = %+v, want exactly 1 restore for undelivered S1 (%q)", restores, sup1Text)
				}
			}
		})
	}
}

func TestProjectWorkbench_DisconnectRetryAndLeadSwap_PrivateContextIsPreserved(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	const handoffEndMarker = "[End Handoff Context]"

	splitHandoffAndPending := func(t *testing.T, msg string) (handoffPart, pendingPart string) {
		t.Helper()
		idx := strings.Index(msg, handoffEndMarker)
		if idx < 0 {
			return "", msg
		}
		return msg[:idx+len(handoffEndMarker)], msg[idx+len(handoffEndMarker):]
	}

	claimOnRuntime := func(t *testing.T, h *Handler, rtID string) *AgentTaskResponse {
		t.Helper()
		var body struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, h.ClaimTaskByRuntime, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+rtID+"/tasks/claim", nil), "runtimeId", rtID)).Want(http.StatusOK).JSON(&body)
		return body.Task
	}

	setupConfirmedAndPending := func(t *testing.T, suffix string) (
		h *Handler, proj ProjectResponse, sessionID, taskRoot, agentA, agentB, rtA, rtB, rootText, s1Text, s2Text string,
	) {
		t.Helper()
		h, _ = newWorkbenchHandler(t, true)
		rtA = dbfx.Runtime(t, "r5-p1-rt-a-"+suffix, testutil.Cols{"provider": "codex"})
		rtB = dbfx.Runtime(t, "r5-p1-rt-b-"+suffix, testutil.Cols{"provider": "codex"})
		agentA = dbfx.Agent(t, "R5 P1 Lead A "+suffix, rtA)
		agentB = dbfx.Agent(t, "R5 P1 Lead B "+suffix, rtB)

		testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
			"title":         "R5 P1 " + suffix,
			"lead_agent_id": agentA,
		}), testUserID)).Want(http.StatusCreated).JSON(&proj)
		cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
		sessionID = *proj.ChatSessionID

		rootText = "Original request P0 " + suffix
		s1Text = "Confirmed supplement S1 " + suffix
		s2Text = "Unclaimed supplement S2 " + suffix

		taskRoot = dbfx.Task(t, agentA, testutil.Cols{
			"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "dispatched",
			"attempt": 1, "max_attempts": 2,
		})
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id, originator_user_id=$2, accountable_user_id=$2, initiator_user_id=$2, originator_source='direct_human' WHERE id=$1`, taskRoot, testUserID)
		dbfx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": sessionID, "task_id": taskRoot, "role": "user", "content": rootText,
		})
		testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
			"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
		}), "taskId", taskRoot)).Want(http.StatusOK)

		// S1: steered, claimed, and CONFIRMED ('delivered') by A.
		var sent1 SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": s1Text, "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent1)
		var c1 struct {
			MessageID string `json:"comment_id"`
		}
		testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskRoot)).Want(http.StatusOK).JSON(&c1)
		testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", taskRoot, "commentId", sent1.MessageID)).Want(http.StatusOK)

		// S2: steered, still UNCLAIMED ('pending').
		var sent2 SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": s2Text, "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent2)
		if !sent2.Steered {
			t.Fatalf("expected S2 to steer into %s", taskRoot)
		}
		return
	}

	for _, name := range []string{"swap-then-drop", "drop-then-swap", "same-lead-cold"} {
		t.Run(name, func(t *testing.T) {
			h, proj, sessionID, taskRoot, _, agentB, rtA, rtB, rootText, s1Text, s2Text := setupConfirmedAndPending(t, name)
			swap := func() {
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{"lead_agent_id": agentB}), testUserID), "id", proj.ID)).Want(200)
			}
			if name == "swap-then-drop" {
				swap()
			}
			// Fail with no saved provider session so same Lead A cold-starts on retry.
			if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "", "", "", "agent_error.provider_network", false, "", ""); err != nil {
				t.Fatalf("FailTask: %v", err)
			}
			dbfx.Exec(t, `UPDATE chat_session SET session_id = NULL, work_dir = NULL WHERE id = $1`, sessionID)

			if name == "drop-then-swap" {
				swap()
			}
			if got := claimOnRuntime(t, h, rtB); got != nil {
				t.Fatal("incoming lead received private input")
			}
			gotA := claimOnRuntime(t, h, rtA)
			if gotA == nil {
				t.Fatal("expected Lead A to claim its own cold-start retry")
			}
			_, pending := splitHandoffAndPending(t, gotA.ChatMessage)
			if !strings.Contains(pending, rootText) || !strings.Contains(pending, s1Text) || !strings.Contains(pending, s2Text) {
				t.Fatalf("same-Lead cold start must keep full [P0, S1, S2] context, got ChatMessage=%q", gotA.ChatMessage)
			}
		})
	}
}

// TestProjectWorkbench_DaemonRestartRecovery_ClearAndRebindSameLeadSuppressesRetry
// verifies Round 6 Must-fix (P1): when a daemon restarts while Lead A is
// running and RecoverOrphanedTasksForRuntime marks the turn failed BEFORE
// HandleFailedTasks -> MaybeRetryFailedTask runs, clearing Lead and re-binding
// Lead A must suppress the pending auto-retry for BOTH zero-supplement turns
// and turns whose supplements were all already delivered, while normal recovery
// without clearing Lead still retries exactly once.
func TestProjectWorkbench_DaemonRestartRecovery_ClearAndRebindSameLeadSuppressesRetry(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	type tc struct {
		name               string
		withConfirmedSup   bool
		clearAndRebindSame bool
	}
	cases := []tc{
		{name: "no_supplements_clear_then_rebind_A_suppresses_retry", withConfirmedSup: false, clearAndRebindSame: true},
		{name: "all_confirmed_supplements_clear_then_rebind_A_suppresses_retry", withConfirmedSup: true, clearAndRebindSame: true},
		{name: "control_no_supplements_normal_recovery_retries_once", withConfirmedSup: false, clearAndRebindSame: false},
		{name: "control_all_confirmed_supplements_normal_recovery_retries_once", withConfirmedSup: true, clearAndRebindSame: false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, _ := newWorkbenchHandler(t, true)
			rtA := dbfx.Runtime(t, "r6-p1-rt-a-"+c.name, testutil.Cols{"provider": "codex"})
			agentA := dbfx.Agent(t, "R6 P1 Lead A "+c.name, rtA)

			var proj ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title":         "R6 P1 " + c.name,
				"lead_agent_id": agentA,
			}), testUserID)).Want(http.StatusCreated).JSON(&proj)
			cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
			sessionID := *proj.ChatSessionID

			rootText := "Original prompt " + c.name
			supText := "Confirmed guidance " + c.name

			taskID := dbfx.Task(t, agentA, testutil.Cols{
				"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "dispatched",
				"attempt": 1, "max_attempts": 2,
			})
			dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id, originator_user_id=$2, accountable_user_id=$2, initiator_user_id=$2, originator_source='direct_human' WHERE id=$1`, taskID, testUserID)
			dbfx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": sessionID, "task_id": taskID, "role": "user", "content": rootText,
			})
			testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
				"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
			}), "taskId", taskID)).Want(http.StatusOK)

			var supMsgID string
			if c.withConfirmedSup {
				var sent SendChatMessageResponse
				testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
					"content": supText, "steer": true,
				}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent)
				if !sent.Steered {
					t.Fatalf("expected supplement to steer into %s", taskID)
				}
				supMsgID = sent.MessageID
				var claimed struct {
					MessageID string `json:"comment_id"`
				}
				testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)).Want(http.StatusOK).JSON(&claimed)
				if claimed.MessageID != supMsgID {
					t.Fatalf("claimed supplement = %q, want %q", claimed.MessageID, supMsgID)
				}
				testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", taskID, "commentId", supMsgID)).Want(http.StatusOK)
			}

			claimA := func() *AgentTaskResponse {
				var body struct {
					Task *AgentTaskResponse `json:"task"`
				}
				testutil.Call(t, h.ClaimTaskByRuntime, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+rtA+"/tasks/claim", nil), "runtimeId", rtA)).Want(http.StatusOK).JSON(&body)
				return body.Task
			}

			if c.clearAndRebindSame {
				// Step 1 of RecoverOrphanedTasks: daemon restart marks T1 failed
				// with runtime_recovery before retry scheduling runs.
				failedRows, err := h.TaskService.RecoverOrphanedTasksForRuntime(ctx, parseUUID(rtA))
				if err != nil {
					t.Fatalf("RecoverOrphanedTasksForRuntime: %v", err)
				}
				if len(failedRows) != 1 || uuidToString(failedRows[0].ID) != taskID {
					t.Fatalf("recovered rows = %+v, want single task %s", failedRows, taskID)
				}

				// Interleaved window: owner clears Lead, then re-binds Lead A.
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
					"lead_agent_id": nil,
				}), testUserID), "id", proj.ID)).Want(http.StatusOK)
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
					"lead_agent_id": agentA,
				}), testUserID), "id", proj.ID)).Want(http.StatusOK)

				// Step 2 of RecoverOrphanedTasks: HandleFailedTasks -> MaybeRetryFailedTask.
				if retried := h.TaskService.HandleFailedTasks(ctx, failedRows); retried != 0 {
					t.Fatalf("HandleFailedTasks retried = %d after clear+rebind A, want 0", retried)
				}

				var activeCount int
				_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID).Scan(&activeCount)
				if activeCount != 0 {
					t.Fatalf("expected 0 queued/active tasks after clear+rebind A, got %d", activeCount)
				}
				if got := claimA(); got != nil {
					t.Fatalf("re-bound Lead A claimed stale retry %s (%q), want nil", got.ID, got.ChatMessage)
				}
				restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
				if err != nil || len(restores) != 0 {
					t.Fatalf("restores = %+v (err=%v), want 0 (no undelivered supplements)", restores, err)
				}
				if c.withConfirmedSup {
					var inHistory int
					_ = testPool.QueryRow(ctx, `SELECT count(*) FROM chat_message WHERE id = $1`, supMsgID).Scan(&inHistory)
					if inHistory != 1 {
						t.Fatalf("confirmed supplement must remain in history, count=%d", inHistory)
					}
				}
			} else {
				// Control: normal daemon restart recovery without Lead clear retries once.
				var recoverResp struct {
					Orphaned int `json:"orphaned"`
					Retried  int `json:"retried"`
				}
				testutil.Call(t, h.RecoverOrphanedTasks, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+rtA+"/recover-orphans", nil), "runtimeId", rtA)).Want(http.StatusOK).JSON(&recoverResp)
				if recoverResp.Orphaned != 1 || recoverResp.Retried != 1 {
					t.Fatalf("RecoverOrphanedTasks = %+v, want orphaned=1 retried=1", recoverResp)
				}
				got := claimA()
				if got == nil {
					t.Fatal("expected normal recovery retry to be claimed by Lead A")
				}
				if !strings.Contains(got.ChatMessage, rootText) {
					t.Fatalf("normal recovery retry ChatMessage = %q, want original prompt %q", got.ChatMessage, rootText)
				}
				if c.withConfirmedSup && !strings.Contains(got.ChatMessage, supText) {
					t.Fatalf("same-Lead normal cold recovery retry ChatMessage = %q, want confirmed guidance %q preserved", got.ChatMessage, supText)
				}
				if second := claimA(); second != nil {
					t.Fatalf("expected only 1 retry claimed, got second task %s", second.ID)
				}
			}
		})
	}
}

// TestProjectWorkbench_MarkPendingReceiptsForLeadClear_DistinguishesAutoRetryFromManualRerun
// verifies Round 7 P1 semantics: MarkPendingReceiptsForLeadClear looks up
// automatic retry children via (parent_task_id = t.id AND retry_of_task_id = t.id)
// so it skips failed turns that already have an automatic retry while still
// stamping failed turns with no child or only a manual rerun (retry_of_task_id IS NULL).
func TestProjectWorkbench_MarkPendingReceiptsForLeadClear_DistinguishesAutoRetryFromManualRerun(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r7-p1-rt-a", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R7 P1 Lead A", rtA)

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "R7 P1 Parent Index Semantics",
		"lead_agent_id": agentA,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	// Seed 20 failed turns without supplements:
	//   - 4 already have an automatic retry child (parent_task_id = t.id, retry_of_task_id = t.id) -> must NOT be stamped
	//   - 2 only have a manual rerun child (parent_task_id = t.id, rerun_of_task_id = t.id, retry_of_task_id = NULL) -> MUST be stamped
	//   - 14 have no children -> MUST be stamped
	wantStamped := make(map[string]bool, 16)
	wantSkipped := make(map[string]bool, 4)
	for i := 0; i < 20; i++ {
		failedID := dbfx.Task(t, agentA, testutil.Cols{
			"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "failed",
		})
		switch {
		case i < 4:
			wantSkipped[failedID] = true
			dbfx.Task(t, agentA, testutil.Cols{
				"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "completed",
				"parent_task_id": failedID, "retry_of_task_id": failedID,
			})
		case i < 6:
			wantStamped[failedID] = true
			dbfx.Task(t, agentA, testutil.Cols{
				"runtime_id": rtA, "chat_session_id": sessionID, "issue_id": nil, "status": "completed",
				"parent_task_id": failedID, "rerun_of_task_id": failedID,
			})
		default:
			wantStamped[failedID] = true
		}
	}

	marked, err := h.Queries.MarkPendingReceiptsForLeadClear(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatalf("MarkPendingReceiptsForLeadClear: %v", err)
	}
	if len(marked) != len(wantStamped) {
		t.Fatalf("marked %d rows, want %d (14 without children + 2 with manual rerun only)", len(marked), len(wantStamped))
	}
	gotMarked := make(map[string]bool, len(marked))
	for _, row := range marked {
		id := uuidToString(row.ID)
		if wantSkipped[id] {
			t.Fatalf("task %s already had an automatic retry child and should have been skipped", id)
		}
		gotMarked[id] = true
	}
	for id := range wantStamped {
		if !gotMarked[id] {
			t.Fatalf("expected failed task %s to be stamped with project_lead_cleared", id)
		}
	}

	// Idempotent: a second call must stamp 0 rows.
	second, err := h.Queries.MarkPendingReceiptsForLeadClear(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatalf("second MarkPendingReceiptsForLeadClear: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("expected 0 rows on second call, got %d", len(second))
	}
}

func TestProjectWorkbench_QuietHours(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	agent := createHandlerTestAgent(t, "QuietHoursLead", []byte("[]"))
	var p ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Quiet hours", "lead_agent_id": agent, "checkin_enabled": true, "checkin_interval_seconds": 3600,
	}), testUserID)).Want(http.StatusCreated).JSON(&p)
	cleanupCreatedProject(t, p.ID, p.ChatSessionID)
	update := func(body map[string]any, code int) {
		res := testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+p.ID, body), testUserID), "id", p.ID)).Want(code)
		if code == http.StatusOK {
			res.JSON(&p)
		}
	}
	update(map[string]any{"checkin_quiet_hours": map[string]any{"enabled": true, "start": "08:00", "end": "08:00", "timezone": "UTC"}}, 400)
	now := time.Now().UTC().Truncate(time.Minute)
	end := now.Add(3 * time.Hour)
	window := service.CheckinQuietHours{Enabled: true, Start: now.Add(15 * time.Minute).Format("15:04"), End: end.Format("15:04"), Timezone: "UTC"}
	update(map[string]any{"checkin_quiet_hours": window}, 200)
	assertNext := func() {
		t.Helper()
		if p.CheckinNextAt == nil {
			t.Fatal("missing timer")
		}
		next, err := time.Parse(time.RFC3339, *p.CheckinNextAt)
		if err != nil || !next.Equal(end) || service.ProjectQuietHours(p.CheckinQuietHours) != window {
			t.Fatalf("lost plan: %+v", p)
		}
	}
	assertNext()
	update(map[string]any{"checkin_interval_seconds": 1800}, 200)
	assertNext()
	dbfx.Exec(t, `UPDATE project SET checkin_enabled=false, checkin_next_at=NULL,checkin_paused_reason='idle_paused' WHERE id=$1`, p.ID)

	resumed, err := h.touchProjectCheckin(t.Context(), db.TouchProjectCheckinActivityParams{WorkspaceID: parseUUID(p.WorkspaceID), ProjectID: parseUUID(p.ID)})
	if err != nil || !resumed.CheckinEnabled || !resumed.CheckinNextAt.Time.Equal(end) {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
}

func TestProjectWorkbench_CheckinInstructionsAndDailyTime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	agent := createHandlerTestAgent(t, "InstructionsLead", []byte("[]"))
	var p ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Instructions", "lead_agent_id": agent, "checkin_enabled": true, "checkin_interval_seconds": 14400,
	}), testUserID)).Want(http.StatusCreated).JSON(&p)
	cleanupCreatedProject(t, p.ID, p.ChatSessionID)
	updateAs := func(userID, id string, body map[string]any, code int) string {
		t.Helper()
		res := testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPut, "/api/projects/"+id, body), userID), "id", id)).Want(code)
		if code == http.StatusOK {
			res.JSON(&p)
		}
		return res.Body.String()
	}
	update := func(body map[string]any, code int) string {
		t.Helper()
		return updateAs(testUserID, p.ID, body, code)
	}
	status := func(acceptLanguage string) (state service.ProjectCheckinStatus) {
		t.Helper()
		req := withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/"+p.ID+"/checkin", nil), testUserID), "id", p.ID)
		req.Header.Set("Accept-Language", acceptLanguage)
		testutil.Call(t, h.ProjectCheckin, req).Want(http.StatusOK).JSON(&state)
		return state
	}

	// Saving the text never moves the timer, and the text stays out of the
	// response every project viewer receives.
	due := time.Now().UTC().Add(7 * time.Minute).Truncate(time.Second)
	dbfx.Exec(t, `UPDATE project SET checkin_next_at=$2 WHERE id=$1`, p.ID, due)
	assertSlot := func(want time.Time) {
		t.Helper()
		if p.CheckinNextAt == nil {
			t.Fatal("missing timer")
		}
		next, err := time.Parse(time.RFC3339, *p.CheckinNextAt)
		if err != nil || !next.Equal(want) {
			t.Fatalf("next check-in %v, want %v", *p.CheckinNextAt, want)
		}
	}
	body := update(map[string]any{"checkin_instructions": "  Only blocked issues.\x00\n"}, http.StatusOK)
	assertSlot(due)
	if strings.Contains(body, "Only blocked issues") {
		t.Fatalf("instructions leaked into the shared project response: %s", body)
	}
	if got := status(""); got.Instructions != "Only blocked issues." || got.DefaultInstructions == "" {
		t.Fatalf("status %+v", got)
	}
	update(map[string]any{"checkin_instructions": strings.Repeat("字", service.ProjectCheckinInstructionsMax+1)}, http.StatusBadRequest)
	update(map[string]any{"checkin_instructions": strings.Repeat("字", service.ProjectCheckinInstructionsMax)}, http.StatusOK)
	for _, blank := range []any{nil, " \n "} {
		update(map[string]any{"checkin_instructions": "Custom"}, http.StatusOK)
		update(map[string]any{"checkin_instructions": blank}, http.StatusOK)
		if got := status("zh-CN"); got.Instructions != "" || !strings.HasPrefix(got.DefaultInstructions, "按这个顺序") {
			t.Fatalf("%q did not restore the default: %+v", blank, got)
		}
	}

	// A daily time is the wall-clock slot, and other settings keep it.
	for _, bad := range []any{nil, map[string]any{"time": "10:00"}, map[string]any{"time": "25:00", "timezone": "UTC"}, map[string]any{"time": "10:00", "timezone": "Mars/Base"}} {
		update(map[string]any{"checkin_daily_time": bad}, http.StatusBadRequest)
	}
	slot := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Minute)
	update(map[string]any{"checkin_interval_seconds": 86400, "checkin_daily_time": map[string]any{"time": slot.Format("15:04"), "timezone": "UTC"}}, http.StatusOK)
	assertSlot(slot)
	update(map[string]any{"checkin_enabled": false}, http.StatusOK)
	update(map[string]any{"checkin_enabled": true}, http.StatusOK)
	assertSlot(slot)
	end := slot.Add(time.Hour)
	update(map[string]any{"checkin_quiet_hours": map[string]any{"enabled": true, "start": slot.Add(-time.Hour).Format("15:04"), "end": end.Format("15:04"), "timezone": "UTC"}}, http.StatusOK)
	update(map[string]any{"checkin_interval_seconds": 86400}, http.StatusOK)
	assertSlot(end)

	// An idle pause resumes on the same daily slot.
	dbfx.Exec(t, `UPDATE project SET checkin_enabled=false,checkin_next_at=NULL,checkin_paused_reason='idle_paused' WHERE id=$1`, p.ID)
	resumed, err := h.touchProjectCheckin(t.Context(), db.TouchProjectCheckinActivityParams{WorkspaceID: parseUUID(p.WorkspaceID), ProjectID: parseUUID(p.ID)})
	if err != nil || !resumed.CheckinNextAt.Time.Equal(end) {
		t.Fatalf("resume: %+v %v", resumed.CheckinNextAt, err)
	}

	// Leaving Daily keeps the time for later without applying it.
	update(map[string]any{"checkin_quiet_hours": nil, "checkin_interval_seconds": 1800}, http.StatusOK)
	if next, _ := time.Parse(time.RFC3339, *p.CheckinNextAt); next.After(time.Now().Add(31 * time.Minute)) {
		t.Fatalf("30 min cadence used the daily time: %v", next)
	}
	if !strings.Contains(string(p.CheckinDailyTime), slot.Format("15:04")) {
		t.Fatalf("lost the daily time: %s", p.CheckinDailyTime)
	}

	// An authorized teammate can change either without owning the legacy room.
	other := createWorkspaceMemberUser(t, "Other member", fmt.Sprintf("instructions-%d@example.test", time.Now().UnixNano()))
	updateAs(other, p.ID, map[string]any{"checkin_instructions": "Shared instruction"}, http.StatusOK)
	updateAs(other, p.ID, map[string]any{"checkin_daily_time": map[string]any{"time": "10:00", "timezone": "UTC"}}, http.StatusOK)
	plain := dbfx.Project(t, "No Lead")
	updateAs(testUserID, plain, map[string]any{"checkin_instructions": "Nobody can see this"}, http.StatusBadRequest)
}
