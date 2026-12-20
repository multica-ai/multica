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
		p.Set(featureflags.ProjectWorkbenchV0, featureflag.Rule{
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
			testPool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_session WHERE id = $1`, *chatSessionID)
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
// when project_workbench_v0 is disabled, classic project routes keep working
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
		WHERE chat_session_id = $1 AND message_kind = $2
		ORDER BY created_at DESC LIMIT 1`,
		*created.ChatSessionID, protocol.ChatMessageKindProjectKickoff).Scan(&kickoffContent); err != nil {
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

	// 3. Second member (teammate) cannot hijack lead_agent_id or checkin_enabled on owner's bound project.
	rec = httptest.NewRecorder()
	h.UpdateProject(rec, withURLParam(withMemberEvalCtx(t, newRequestAs(teammate, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"checkin_enabled": true,
	}), teammate), "id", proj.ID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("second member updating checkin_enabled = %d %s, want 403", rec.Code, rec.Body.String())
	}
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
		testPool.Exec(ctx, `DELETE FROM autopilot WHERE id = $1`, apResp.ID)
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

// TestProjectWorkbench_LeadSwapQueuedFollowupAndClearLead verifies Round-2 Must-fix #1:
//   - Lead A running kickoff + queued human follow-up -> swap to Lead B (with runtime):
//     queued follow-up is reassigned to B, stale A claim is rejected, B claim succeeds.
//   - Swap to Lead C (no runtime): queued human follow-up is cancelled and preserved in
//     chat_draft_restore so unprocessed input is never lost or claimed by old Lead.
//   - Clear Lead (lead_agent_id: null): pending tasks are cancelled, main chat is
//     archived, active wakeups are cancelled, and sending to old chat fails.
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

	// Mark A's opening kickoff as running, then send a queued follow-up message.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE chat_session_id = $1 AND agent_id = $2`, sessionID, agentA)
	var sent SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Follow-up meant for Lead B after swap",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&sent)
	if !sent.Queued {
		t.Fatal("expected follow-up to be queued behind running kickoff")
	}

	// Swap Lead A -> Lead B (online runtime).
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	// Queued follow-up MUST now belong to Lead B (never A) and pass CheckClaim for B.
	migratedTask, err := h.Queries.GetAgentTask(ctx, parseUUID(sent.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(migratedTask.AgentID) != agentB || migratedTask.Status != "queued" {
		t.Fatalf("migrated follow-up = agent:%s status:%q, want agent:%s queued",
			uuidToString(migratedTask.AgentID), migratedTask.Status, agentB)
	}
	wkSvc := &service.ChatWakeupService{Tasks: h.TaskService}
	if err := wkSvc.CheckClaim(ctx, migratedTask); err != nil {
		t.Fatalf("CheckClaim(migrated follow-up for B) = %v, want nil", err)
	}
	// Any hypothetical stale queued task still stamped with old Lead A MUST be rejected at claim.
	staleTask := migratedTask
	staleTask.AgentID = parseUUID(agentA)
	if err := wkSvc.CheckClaim(ctx, staleTask); !errors.Is(err, service.ErrChatWakeupClaimForbidden) {
		t.Fatalf("CheckClaim(stale A follow-up) = %v, want ErrChatWakeupClaimForbidden", err)
	}

	// Swap Lead B -> Lead without runtime: queued human follow-up returns to chat_draft_restore.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentNoRT,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	cancelledTask, err := h.Queries.GetAgentTask(ctx, parseUUID(sent.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if cancelledTask.Status != "cancelled" {
		t.Fatalf("follow-up after swap to no-runtime agent status = %q, want cancelled", cancelledTask.Status)
	}
	restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if len(restores) != 1 || restores[0].Content != "Follow-up meant for Lead B after swap" {
		t.Fatalf("draft restores = %+v, want 1 row preserving follow-up text", restores)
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
