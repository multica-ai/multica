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
			testPool.Exec(ctx, `DELETE FROM chat_draft_restore WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM chat_task_supplement WHERE chat_session_id = $1`, *chatSessionID)
			testPool.Exec(ctx, `DELETE FROM task_supplement_capability WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1)`, *chatSessionID)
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

// TestProjectWorkbench_LeadSwap_UndeliveredSupplementHandedOffAndDeliveredNotDuplicated
// verifies Round 3 Must-fix #2:
//  1. A pending (unclaimed) mid-turn supplement on A is withdrawn from A and
//     re-authorized onto B on Lead swap; A's daemon cannot claim it, and A's
//     later completion does not duplicate or re-queue it onto A.
//  2. An already-delivered supplement on A is NOT duplicated onto B on swap.
//  3. An in-flight ('delivering') supplement on A stays on A during swap; if
//     A's provider rejects it (ack delivered=false), it is re-authorized onto
//     active Lead B; if B has no runtime when A completes without acking
//     delivery, it restores to chat_draft_restore and broadcasts
//     chat:cancel_finalized instead of stranding on A.
//  4. A pending supplement on A when swapping to a runtime-less Lead C is
//     restored immediately to chat_draft_restore and broadcasts
//     chat:cancel_finalized.
func TestProjectWorkbench_LeadSwap_UndeliveredSupplementHandedOffAndDeliveredNotDuplicated(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, bus := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r3-sup-rt-a", testutil.Cols{"provider": "codex"})
	rtB := dbfx.Runtime(t, "r3-sup-rt-b", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R3 Sup Lead A", rtA)
	agentB := dbfx.Agent(t, "R3 Sup Lead B", rtB)
	agentNoRT := dbfx.Agent(t, "R3 Sup Lead NoRT", "", testutil.Cols{"runtime_id": nil})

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

	// --- Scenario 1 & 2: delivered supplement stays on A; pending supplement hands off to B ---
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

	pendingSup := sendSteer("Unread guidance for B")
	if !pendingSup.Steered {
		t.Fatalf("expected pendingSup to steer into %s, got %+v", taskA1, pendingSup)
	}

	// Swap A -> B before A claims pendingSup.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentB,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	// A's daemon must NOT receive pendingSup.
	if got := claimSupplement(taskA1); got != "" {
		t.Fatalf("old Lead A claimed supplement %q after Lead swap to B; expected empty", got)
	}

	// B must have received exactly 1 queued task owning pendingSup (and NOT deliveredSup).
	var bQueuedIDs []string
	rows, err := testPool.Query(ctx, `SELECT id::text FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status = 'queued'`, sessionID, agentB)
	if err != nil {
		t.Fatalf("query B queued tasks: %v", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		bQueuedIDs = append(bQueuedIDs, id)
	}
	rows.Close()
	if len(bQueuedIDs) != 1 {
		t.Fatalf("expected exactly 1 queued task on B for pendingSup, got %d (%v)", len(bQueuedIDs), bQueuedIDs)
	}
	pendingMsg, err := h.Queries.GetChatMessage(ctx, parseUUID(pendingSup.MessageID))
	if err != nil {
		t.Fatalf("load pendingSup message: %v", err)
	}
	if uuidToString(pendingMsg.TaskID) != bQueuedIDs[0] {
		t.Fatalf("pendingSup message task_id = %s, want B task %s", uuidToString(pendingMsg.TaskID), bQueuedIDs[0])
	}
	// Delivered supplement stays anchored to taskA1.
	deliveredMsg, err := h.Queries.GetChatMessage(ctx, parseUUID(deliveredSup.MessageID))
	if err != nil {
		t.Fatalf("load deliveredSup message: %v", err)
	}
	if uuidToString(deliveredMsg.TaskID) != taskA1 {
		t.Fatalf("deliveredSup message task_id = %s, want original taskA1 %s", uuidToString(deliveredMsg.TaskID), taskA1)
	}

	// Complete taskA1: must NOT requeue anything onto A or duplicate onto B.
	if _, err := h.TaskService.CompleteTask(ctx, parseUUID(taskA1), []byte(`{"output":"A finished cleanly"}`), "sess-a1", "/tmp/a", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask(taskA1): %v", err)
	}
	var aQueuedCount int
	_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status = 'queued'`, sessionID, agentA).Scan(&aQueuedCount)
	if aQueuedCount != 0 {
		t.Fatalf("expected 0 queued tasks on A after A completed, got %d", aQueuedCount)
	}
	// Cancel B's queued task so we can cleanly test Scenario 3 on B.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, bQueuedIDs[0])

	// --- Scenario 3a: 'delivering' supplement on B rejected (ack delivered=false) after swap B -> A ---
	taskB1 := startSteerableTurn(agentB, rtB, "B running turn")
	delivSup1 := sendSteer("Delivering supplement rejected by B")
	if got := claimSupplement(taskB1); got != delivSup1.MessageID {
		t.Fatalf("B claim delivSup1 = %q, want %q", got, delivSup1.MessageID)
	}
	// Swap B -> A while delivSup1 is 'delivering'.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentA,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	// B's provider rejects delivSup1 -> must re-authorize onto active Lead A, NOT old Lead B.
	testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{
		"delivered": false,
		"error":     "provider_rejected",
	}), "taskId", taskB1, "commentId", delivSup1.MessageID)).Want(http.StatusOK)

	delivMsg1, err := h.Queries.GetChatMessage(ctx, parseUUID(delivSup1.MessageID))
	if err != nil {
		t.Fatalf("load delivSup1 message: %v", err)
	}
	requeuedTask, err := h.Queries.GetAgentTask(ctx, delivMsg1.TaskID)
	if err != nil {
		t.Fatalf("load requeued task for delivSup1: %v", err)
	}
	if uuidToString(requeuedTask.AgentID) != agentA || requeuedTask.Status != "queued" {
		t.Fatalf("rejected delivering supplement requeued to agent=%s status=%s, want agent=%s status=queued",
			uuidToString(requeuedTask.AgentID), requeuedTask.Status, agentA)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id IN ($1, $2)`, taskB1, uuidToString(requeuedTask.ID))

	// --- Scenario 3b & 4: pending + delivering supplements when swapping A -> agentNoRT ---
	taskA2 := startSteerableTurn(agentA, rtA, "A second turn")
	delivSupNoRT := sendSteer("Delivering supplement when swapped to no-runtime Lead")
	if got := claimSupplement(taskA2); got != delivSupNoRT.MessageID {
		t.Fatalf("A claim delivSupNoRT = %q, want %q", got, delivSupNoRT.MessageID)
	}
	pendingSupNoRT := sendSteer("Pending supplement when swapped to no-runtime Lead")
	if !pendingSupNoRT.Steered {
		t.Fatalf("expected pendingSupNoRT to steer into %s, got %+v", taskA2, pendingSupNoRT)
	}
	finalized = nil

	// Swap A -> agentNoRT: pendingSupNoRT restores immediately; delivSupNoRT stays 'delivering'.
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentNoRT,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	// Completing taskA2 without acking delivSupNoRT must restore delivSupNoRT too (NOT requeue onto A).
	if _, err := h.TaskService.CompleteTask(ctx, parseUUID(taskA2), []byte(`{"output":"A2 done"}`), "sess-a2", "/tmp/a", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask(taskA2): %v", err)
	}

	restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatalf("list chat_draft_restore: %v", err)
	}
	if len(restores) != 2 {
		t.Fatalf("expected 2 restored drafts for no-runtime Lead swap, got %d (%+v)", len(restores), restores)
	}
	if len(finalized) != 2 {
		t.Fatalf("expected 2 chat:cancel_finalized events for restored supplements, got %d", len(finalized))
	}
	for i, ev := range finalized {
		p, ok := ev.Payload.(protocol.ChatCancelFinalizedPayload)
		if !ok || p.Outcome != protocol.ChatCancelOutcomeRestored || p.ChatSessionID != sessionID || p.InitiatorUserID != testUserID {
			t.Fatalf("finalized[%d] = %+v, want restored payload for session %s initiator %s", i, ev, sessionID, testUserID)
		}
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
	if sessAfterRebindB.Status != "active" || uuidToString(sessAfterRebindB.AgentID) != agentB {
		t.Fatalf("session after rebind B = status:%q agent:%s, want active / %s", sessAfterRebindB.Status, uuidToString(sessAfterRebindB.AgentID), agentB)
	}
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Message after rebind B",
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated)

	// Original history message must still exist in the session.
	if _, err := h.Queries.GetChatMessage(ctx, parseUUID(firstMsg.MessageID)); err != nil {
		t.Fatalf("original history message lost across clear/rebind: %v", err)
	}
}

// TestProjectWorkbench_SwapToNoRuntimeLead_BroadcastsSessionScopedCancelAndRestore
// verifies Round 3 Must-fix #4 on the backend: swapping to a runtime-less Lead
// preserves queued follow-ups in FIFO order, emits task:cancelled WITH
// chat_session_id for every cancelled task, and emits owner-scoped
// chat:cancel_finalized (outcome=restored) with initiator_user_id for every
// restored draft.
func TestProjectWorkbench_SwapToNoRuntimeLead_BroadcastsSessionScopedCancelAndRestore(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, bus := newWorkbenchHandler(t, true)
	rtA := dbfx.Runtime(t, "r3-evt-rt-a", testutil.Cols{"provider": "codex"})
	agentA := dbfx.Agent(t, "R3 Event Lead A", rtA)
	agentNoRT := dbfx.Agent(t, "R3 Event Lead NoRT", "", testutil.Cols{"runtime_id": nil})

	var cancelledEvents []events.Event
	bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) {
		cancelledEvents = append(cancelledEvents, e)
	})

	var finalizedEvents []events.Event
	bus.Subscribe(protocol.EventChatCancelFinalized, func(e events.Event) {
		finalizedEvents = append(finalizedEvents, e)
	})

	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "R3 Cancel Finalized Broadcast Project",
		"lead_agent_id": agentA,
	}), testUserID)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)
	sessionID := *proj.ChatSessionID

	headTaskID := dbfx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "running"})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "Active head turn", "task_id": headTaskID, "message_kind": protocol.ChatMessageKindMessage,
	})
	q1TaskID := dbfx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "queued", "initiator_user_id": testUserID})
	q1MsgID := dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "Follow-up one", "task_id": q1TaskID, "message_kind": protocol.ChatMessageKindMessage,
	})
	q2TaskID := dbfx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "queued", "initiator_user_id": testUserID})
	q2MsgID := dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID, "role": "user", "content": "Follow-up two", "task_id": q2TaskID, "message_kind": protocol.ChatMessageKindMessage,
	})

	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": agentNoRT,
	}), testUserID), "id", proj.ID)).Want(http.StatusOK)

	// 1. Both restores persisted in exact FIFO send order.
	restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatalf("list restores: %v", err)
	}
	if len(restores) != 2 || restores[0].Content != "Follow-up one" || restores[1].Content != "Follow-up two" {
		t.Fatalf("restores = %+v, want [Follow-up one, Follow-up two]", restores)
	}

	// 2. Every task:cancelled broadcast carries chat_session_id.
	if len(cancelledEvents) != 2 {
		t.Fatalf("expected 2 task:cancelled events, got %d", len(cancelledEvents))
	}
	for i, ev := range cancelledEvents {
		m, ok := ev.Payload.(map[string]any)
		if !ok || m["chat_session_id"] != sessionID || ev.ChatSessionID != sessionID {
			t.Fatalf("cancelledEvents[%d] missing chat_session_id=%s: event=%+v payload=%+v", i, sessionID, ev, ev.Payload)
		}
	}

	// 3. Every restored draft emits owner-scoped chat:cancel_finalized (outcome=restored).
	if len(finalizedEvents) != 2 {
		t.Fatalf("expected 2 chat:cancel_finalized events, got %d", len(finalizedEvents))
	}
	wantMsgIDs := []string{q1MsgID, q2MsgID}
	wantTaskIDs := []string{q1TaskID, q2TaskID}
	for i, ev := range finalizedEvents {
		if ev.ChatSessionOwnerID != testUserID || ev.ChatSessionID != sessionID {
			t.Fatalf("finalizedEvents[%d] scope = owner:%s session:%s, want %s / %s", i, ev.ChatSessionOwnerID, ev.ChatSessionID, testUserID, sessionID)
		}
		p, ok := ev.Payload.(protocol.ChatCancelFinalizedPayload)
		if !ok {
			t.Fatalf("finalizedEvents[%d] payload type = %T, want ChatCancelFinalizedPayload", i, ev.Payload)
		}
		if p.Outcome != protocol.ChatCancelOutcomeRestored || p.ChatSessionID != sessionID || p.TaskID != wantTaskIDs[i] || p.MessageID != wantMsgIDs[i] || p.InitiatorUserID != testUserID {
			t.Fatalf("finalizedEvents[%d] payload = %+v, want restored task=%s msg=%s initiator=%s", i, p, wantTaskIDs[i], wantMsgIDs[i], testUserID)
		}
	}
}
