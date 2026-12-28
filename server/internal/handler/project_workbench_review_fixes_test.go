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

func cleanupProjectChat(t *testing.T, chatSessionID string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM task_message WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1)`, chatSessionID)
		testPool.Exec(ctx, `DELETE FROM chat_draft_restore WHERE chat_session_id = $1`, chatSessionID)
		testPool.Exec(ctx, `DELETE FROM chat_task_supplement WHERE chat_session_id = $1`, chatSessionID)
		testPool.Exec(ctx, `DELETE FROM task_supplement_capability WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1)`, chatSessionID)
		testPool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id = $1`, chatSessionID)
		testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, chatSessionID)
		testPool.Exec(ctx, testutil.DeleteTasksWhere(`chat_session_id = $1`), chatSessionID)
		testPool.Exec(ctx, testutil.DeleteChatSessionByID, chatSessionID)
	})
}

func cleanupCreatedProject(t *testing.T, projectID string, chatSessionID *string) {
	t.Helper()
	if chatSessionID != nil && *chatSessionID != "" {
		cleanupProjectChat(t, *chatSessionID)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM project_member_chat WHERE project_id = $1`, projectID)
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
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(teammate, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"checkin_quiet_hours": service.CheckinQuietHours{Enabled: true, Start: "23:00", End: "08:00", Timezone: "UTC"},
	}), teammate), "id", proj.ID)).Want(http.StatusForbidden)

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

	// Another member's pick opens their own chat. It neither revives nor takes
	// over the owner's (MUL-12129).
	othersLead := dbfx.Agent(t, "Other member's lead", testRuntimeID, testutil.Cols{"owner_id": otherMemberID, "visibility": "private"})
	var others ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(otherMemberID, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": othersLead,
	}), otherMemberID), "id", proj.ID)).Want(http.StatusOK).JSON(&others)
	cleanupProjectChat(t, *others.ChatSessionID)
	if *others.ChatSessionID == sessionID || *others.ChatSessionOwnerID != otherMemberID {
		t.Fatalf("another member's pick = chat %v of %v, want their own", *others.ChatSessionID, *others.ChatSessionOwnerID)
	}
	if sess, err := h.Queries.GetChatSession(ctx, parseUUID(sessionID)); err != nil || sess.Status != "archived" {
		t.Fatalf("owner's chat after another member's pick = %q (err=%v), want archived", sess.Status, err)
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

// TestProjectWorkbench_NetworkRetryInterleavedWithLeadSwap_Bidirectional verifies
// Round 4 Must-fix #2 in both directions:
//   - Swap A -> B (or no-runtime C) FIRST, then A fails with provider_network
//     (and via sweeper MaybeRetryFailedTask): no stale retry on A; undelivered
//     supplement hands off once to B (or restores to draft on C); delivered
//     guidance is not duplicated.
//   - A fails with provider_network FIRST (creating queued or deferred retry on A
//     retaining both 'delivering' and never-claimed 'pending' supplements), then
//     Swap A -> B (or no-runtime C): retry migrates cleanly to B with cleared
//     session_id/work_dir and full unanswered input batch, or cancels and
//     restores all unanswered inputs in FIFO order to chat_draft_restore on C.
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

	t.Run("swap_to_B_then_network_disconnect_hands_off_undelivered_without_retrying_A", func(t *testing.T) {
		h, _, proj, sessionID, taskA, agentA, agentB, _, rtB := setupProjectAndRunningTurn(t, "swap-b-fail", 1)

		var delivResp, undelivResp SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Already delivered", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&delivResp)
		var c1 struct {
			MessageID string `json:"comment_id"`
		}
		testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskA)).Want(http.StatusOK).JSON(&c1)
		testutil.Call(t, h.AckTaskSupplement, withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", taskA, "commentId", delivResp.MessageID)).Want(http.StatusOK)

		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Claimed but unacked", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&undelivResp)
		var c2 struct {
			MessageID string `json:"comment_id"`
		}
		testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskA)).Want(http.StatusOK).JSON(&c2)
		if c2.MessageID != undelivResp.MessageID {
			t.Fatalf("expected claim of %s, got %s", undelivResp.MessageID, c2.MessageID)
		}

		// Swap A -> B while undelivResp is 'delivering'.
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		// A encounters network disconnect (retryable provider_network).
		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskA), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}

		// A must have 0 queued/deferred retries.
		var aActive int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID, agentA).Scan(&aActive)
		if aActive != 0 {
			t.Fatalf("expected 0 active/retry tasks on stale Lead A, got %d", aActive)
		}

		// B must have exactly 1 queued task owning undelivResp (and NOT delivResp).
		var bTaskID, bRuntimeID string
		if err := testPool.QueryRow(ctx, `SELECT id::text, runtime_id::text FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status = 'queued'`, sessionID, agentB).Scan(&bTaskID, &bRuntimeID); err != nil {
			t.Fatalf("expected queued task on B: %v", err)
		}
		if bRuntimeID != rtB {
			t.Fatalf("B task runtime = %s, want %s", bRuntimeID, rtB)
		}
		undelivMsg, _ := h.Queries.GetChatMessage(ctx, parseUUID(undelivResp.MessageID))
		if uuidToString(undelivMsg.TaskID) != bTaskID {
			t.Fatalf("undelivMsg task_id = %s, want B task %s", uuidToString(undelivMsg.TaskID), bTaskID)
		}
		delivMsg, _ := h.Queries.GetChatMessage(ctx, parseUUID(delivResp.MessageID))
		if uuidToString(delivMsg.TaskID) != taskA {
			t.Fatalf("delivMsg task_id = %s, want original taskA %s (not duplicated)", uuidToString(delivMsg.TaskID), taskA)
		}
		// Prove B can actually claim the handed-off task and A claims nothing.
		if aClaimed, err := h.TaskService.ClaimTask(ctx, parseUUID(agentA)); err != nil || aClaimed != nil {
			t.Fatalf("stale Lead A ClaimTask = (%+v, %v), want nil", aClaimed, err)
		}
		bClaimed, err := h.TaskService.ClaimTask(ctx, parseUUID(agentB))
		if err != nil || bClaimed == nil || uuidToString(bClaimed.ID) != bTaskID {
			t.Fatalf("active Lead B ClaimTask = (%+v, %v), want task %s", bClaimed, err, bTaskID)
		}
	})

	t.Run("swap_to_no_runtime_then_network_disconnect_restores_undelivered_to_draft", func(t *testing.T) {
		h, bus, proj, sessionID, taskA, agentA, _, agentNoRT, _ := setupProjectAndRunningTurn(t, "swap-nort-fail", 1)

		var finalized []events.Event
		bus.Subscribe(protocol.EventChatCancelFinalized, func(e events.Event) {
			finalized = append(finalized, e)
		})

		var undelivResp SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Unacked before no-rt swap", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&undelivResp)
		var c struct {
			MessageID string `json:"comment_id"`
		}
		testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskA)).Want(http.StatusOK).JSON(&c)

		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentNoRT,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskA), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}

		var anyActive int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID).Scan(&anyActive)
		if anyActive != 0 {
			t.Fatalf("expected 0 active tasks after no-runtime swap + disconnect (agentA=%s), got %d", agentA, anyActive)
		}
		restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
		if err != nil || len(restores) != 1 || restores[0].Content != "Unacked before no-rt swap" {
			t.Fatalf("restores = %+v (err=%v), want 1 restore for unacked supplement", restores, err)
		}
		if len(finalized) != 1 {
			t.Fatalf("expected 1 chat:cancel_finalized event, got %d", len(finalized))
		}
	})

	t.Run("network_disconnect_then_swap_to_B_migrates_retry_with_unclaimed_and_delivering_supplements", func(t *testing.T) {
		h, _, proj, sessionID, taskRoot, agentA, agentB, _, rtB := setupProjectAndRunningTurn(t, "fail-then-swap-b", 1)

		// One delivering (claimed) supplement + one pending (never claimed by A) supplement.
		var delivSup, pendSup SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Delivering before disconnect", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&delivSup)
		var c struct {
			MessageID string `json:"comment_id"`
		}
		testutil.Call(t, h.ClaimTaskSupplement, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskRoot)).Want(http.StatusOK).JSON(&c)

		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Never claimed by A", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&pendSup)

		// Disconnect FIRST -> creates retry child on A with chat_input_task_id = taskRoot.
		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "sess-a-old", "/tmp/a-old", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}

		// Swap A -> B AFTER disconnect.
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		var aActive int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID, agentA).Scan(&aActive)
		if aActive != 0 {
			t.Fatalf("expected 0 pending tasks left on A, got %d", aActive)
		}

		var retryID, retryRuntime, retryStatus, retryInputID string
		var retrySessionID, retryWorkDir *string
		if err := testPool.QueryRow(ctx, `
			SELECT id::text, runtime_id::text, status, chat_input_task_id::text, session_id, work_dir
			FROM agent_task_queue
			WHERE chat_session_id = $1 AND agent_id = $2 AND status = 'queued'
		`, sessionID, agentB).Scan(&retryID, &retryRuntime, &retryStatus, &retryInputID, &retrySessionID, &retryWorkDir); err != nil {
			t.Fatalf("expected migrated retry task on B: %v", err)
		}
		if retryRuntime != rtB || retryInputID != taskRoot {
			t.Fatalf("migrated retry = runtime:%s input:%s, want %s / %s", retryRuntime, retryInputID, rtB, taskRoot)
		}
		if retrySessionID != nil || retryWorkDir != nil {
			t.Fatalf("migrated retry leaked A's session/workdir: session=%v workdir=%v", retrySessionID, retryWorkDir)
		}
		msgs, err := h.Queries.ListChatInputMessages(ctx, parseUUID(retryInputID))
		if err != nil {
			t.Fatalf("ListChatInputMessages: %v", err)
		}
		if len(msgs) != 3 ||
			msgs[0].Content != "Root prompt fail-then-swap-b" ||
			msgs[1].Content != "Delivering before disconnect" ||
			msgs[2].Content != "Never claimed by A" {
			t.Fatalf("migrated retry input batch = %+v, want [Root prompt, Delivering before disconnect, Never claimed by A]", msgs)
		}
		// Prove B claims the migrated retry cleanly while A claims nothing.
		if aClaimed, err := h.TaskService.ClaimTask(ctx, parseUUID(agentA)); err != nil || aClaimed != nil {
			t.Fatalf("stale Lead A ClaimTask = (%+v, %v), want nil", aClaimed, err)
		}
		bClaimed, err := h.TaskService.ClaimTask(ctx, parseUUID(agentB))
		if err != nil || bClaimed == nil || uuidToString(bClaimed.ID) != retryID {
			t.Fatalf("active Lead B ClaimTask = (%+v, %v), want migrated retry %s", bClaimed, err, retryID)
		}
	})

	t.Run("deferred_network_retry_then_swap_to_no_runtime_restores_root_and_unclaimed_supplements_FIFO", func(t *testing.T) {
		// attempt=2 + provider_network creates a status='deferred' retry with fire_at.
		h, bus, proj, sessionID, taskRoot, _, _, agentNoRT, _ := setupProjectAndRunningTurn(t, "deferred-swap-nort", 2)

		var cancelledEvts, finalizedEvts []events.Event
		bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) { cancelledEvts = append(cancelledEvts, e) })
		bus.Subscribe(protocol.EventChatCancelFinalized, func(e events.Event) { finalizedEvts = append(finalizedEvts, e) })

		var pendSup SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Unclaimed supplement on deferred retry", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&pendSup)

		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}
		var deferredCount int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status = 'deferred'`, sessionID).Scan(&deferredCount)
		if deferredCount != 1 {
			t.Fatalf("expected 1 deferred retry before swap, got %d", deferredCount)
		}

		cancelledEvts = nil
		finalizedEvts = nil
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentNoRT,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		var anyActive int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, sessionID).Scan(&anyActive)
		if anyActive != 0 {
			t.Fatalf("expected 0 active/deferred tasks after no-runtime swap, got %d", anyActive)
		}
		restores, err := h.Queries.ListChatDraftRestoresBySession(ctx, parseUUID(sessionID))
		if err != nil {
			t.Fatalf("list restores: %v", err)
		}
		if len(restores) != 2 ||
			restores[0].Content != "Root prompt deferred-swap-nort" ||
			restores[1].Content != "Unclaimed supplement on deferred retry" {
			t.Fatalf("restores = %+v, want [Root prompt, Unclaimed supplement] in FIFO order", restores)
		}
		if len(cancelledEvts) != 1 || len(finalizedEvts) != 2 {
			t.Fatalf("events: cancelled=%d finalized=%d, want 1 / 2", len(cancelledEvts), len(finalizedEvts))
		}
	})

	t.Run("maybe_retry_after_cross_tx_swap_hands_off_retained_supplement_to_B", func(t *testing.T) {
		h, _, proj, sessionID, taskRoot, agentA, agentB, _, _ := setupProjectAndRunningTurn(t, "sweeper-cross-tx", 1)

		var pendSup SendChatMessageResponse
		testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "Retained across sweeper tx", "steer": true,
		}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&pendSup)

		// Simulate timeoutTasks committing failed + RetainChatTaskSupplementsForRetry BEFORE swap.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', failure_reason = 'agent_error.provider_network', completed_at = now() WHERE id = $1`, taskRoot)
		if err := h.Queries.RetainChatTaskSupplementsForRetry(ctx, parseUUID(taskRoot)); err != nil {
			t.Fatalf("RetainChatTaskSupplementsForRetry: %v", err)
		}
		parentTask, err := h.Queries.GetAgentTask(ctx, parseUUID(taskRoot))
		if err != nil {
			t.Fatalf("GetAgentTask: %v", err)
		}

		// Lead swaps A -> B BEFORE HandleFailedTasks calls MaybeRetryFailedTask.
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		child, err := h.TaskService.MaybeRetryFailedTask(ctx, parentTask)
		if err != nil {
			t.Fatalf("MaybeRetryFailedTask: %v", err)
		}
		if child != nil {
			t.Fatalf("expected nil retry child on stale agentA=%s, got %+v", agentA, child)
		}
		var bQueued int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND agent_id = $2 AND status = 'queued'`, sessionID, agentB).Scan(&bQueued)
		if bQueued != 1 {
			t.Fatalf("expected 1 queued task handed off to B for retained supplement, got %d", bQueued)
		}
	})
}

// TestProjectWorkbench_GetPendingChatTask_CanSupplementGatedOnActiveLead
// verifies Round 4 Nit: after swapping Lead A -> B while A is still finishing,
// GetPendingChatTask reports can_supplement=false (Queue-only) until B starts
// running, and once B is running, both GetPendingChatTask and steering target B.
func TestProjectWorkbench_GetPendingChatTask_CanSupplementGatedOnActiveLead(t *testing.T) {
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

	if p := getPending(); p.CanSupplement {
		t.Fatalf("after swap to B while only outgoing Lead A (%s) is running, expected can_supplement=false, got %+v", taskA, p)
	}

	// Now B starts a steerable running turn (even while A is still finishing).
	taskB := startSteerable(agentB, rtB, "B running turn")
	if p := getPending(); !p.CanSupplement {
		t.Fatalf("once incoming Lead B is running, expected can_supplement=true, got %+v", p)
	}

	var steered SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
		"content": "Steer into B", "steer": true,
	}), testUserID), "sessionId", sessionID)).Want(http.StatusCreated).JSON(&steered)
	if !steered.Steered || steered.TaskID != taskB {
		t.Fatalf("steer while A and B both running = %+v, want steered into taskB %s (not taskA %s)", steered, taskB, taskA)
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

// TestProjectWorkbench_DisconnectRetryAndLeadSwap_ConfirmedSupplementInHandoffHistory
// verifies Round 5 Must-fix #2 (P1): when Lead A confirms S1 ('delivered') and
// S2 is still unclaimed ('pending'), BOTH orders (swap B then disconnect; AND
// disconnect creating retry then swap B) keep S1 in handoff history rather than
// B's pending current-turn instructions, while a same-Lead cold start still
// retains the full [P0, S1, S2] input context.
func TestProjectWorkbench_DisconnectRetryAndLeadSwap_ConfirmedSupplementInHandoffHistory(t *testing.T) {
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

	t.Run("swap_to_B_first_then_disconnect_puts_S1_in_handoff_and_S2_in_pending", func(t *testing.T) {
		h, proj, _, taskRoot, _, agentB, rtA, rtB, _, s1Text, s2Text := setupConfirmedAndPending(t, "swap-then-drop")

		// Swap A -> B first, then A disconnects.
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)
		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}

		if gotA := claimOnRuntime(t, h, rtA); gotA != nil {
			t.Fatalf("stale Lead A claimed %s, want nil", gotA.ID)
		}
		gotB := claimOnRuntime(t, h, rtB)
		if gotB == nil {
			t.Fatal("expected Lead B to claim migrated S2 task")
		}
		handoff, pending := splitHandoffAndPending(t, gotB.ChatMessage)
		if !strings.Contains(handoff, s1Text) {
			t.Fatalf("expected confirmed S1 in B handoff history, got handoff=%q", handoff)
		}
		if strings.Contains(pending, s1Text) {
			t.Fatalf("confirmed S1 leaked into B pending instructions: pending=%q", pending)
		}
		if !strings.Contains(pending, s2Text) {
			t.Fatalf("expected unclaimed S2 in B pending instructions, got pending=%q", pending)
		}
	})

	t.Run("disconnect_retry_first_then_swap_to_B_puts_S1_in_handoff_and_keeps_P0_and_S2_in_pending", func(t *testing.T) {
		h, proj, _, taskRoot, _, agentB, rtA, rtB, rootText, s1Text, s2Text := setupConfirmedAndPending(t, "drop-then-swap")

		// Disconnect FIRST -> creates retry child on A with chat_input_task_id = taskRoot.
		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}
		// Swap A -> B AFTER retry was created.
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		if gotA := claimOnRuntime(t, h, rtA); gotA != nil {
			t.Fatalf("stale Lead A claimed %s, want nil", gotA.ID)
		}
		gotB := claimOnRuntime(t, h, rtB)
		if gotB == nil {
			t.Fatal("expected Lead B to claim reassigned retry task")
		}
		handoff, pending := splitHandoffAndPending(t, gotB.ChatMessage)
		if !strings.Contains(handoff, s1Text) {
			t.Fatalf("expected confirmed S1 in B handoff history, got full=%q", gotB.ChatMessage)
		}
		if strings.Contains(handoff, rootText) || strings.Contains(handoff, s2Text) {
			t.Fatalf("pending P0/S2 must not duplicate in handoff history: handoff=%q", handoff)
		}
		if strings.Contains(pending, s1Text) {
			t.Fatalf("confirmed S1 leaked into B pending current-turn instructions: pending=%q", pending)
		}
		if !strings.Contains(pending, rootText) || !strings.Contains(pending, s2Text) {
			t.Fatalf("expected original P0 and unclaimed S2 in B pending instructions, got pending=%q", pending)
		}
	})

	t.Run("same_lead_cold_start_retry_keeps_full_P0_S1_S2_context", func(t *testing.T) {
		h, _, sessionID, taskRoot, _, _, rtA, _, rootText, s1Text, s2Text := setupConfirmedAndPending(t, "same-lead-cold")

		// Fail with no saved provider session so same Lead A cold-starts on retry.
		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "", "", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}
		dbfx.Exec(t, `UPDATE chat_session SET session_id = NULL, work_dir = NULL WHERE id = $1`, sessionID)

		gotA := claimOnRuntime(t, h, rtA)
		if gotA == nil {
			t.Fatal("expected Lead A to claim its own cold-start retry")
		}
		_, pending := splitHandoffAndPending(t, gotA.ChatMessage)
		if !strings.Contains(pending, rootText) || !strings.Contains(pending, s1Text) || !strings.Contains(pending, s2Text) {
			t.Fatalf("same-Lead cold start must keep full [P0, S1, S2] context, got ChatMessage=%q", gotA.ChatMessage)
		}
	})

	t.Run("cross_lead_B_to_A_to_B_with_saved_B_session_still_moves_A_confirmed_S1_to_handoff", func(t *testing.T) {
		h, proj, sessionID, taskRoot, _, agentB, _, rtB, rootText, s1Text, s2Text := setupConfirmedAndPending(t, "b-a-b-prior")

		// Seed prior saved session state for B (as if B led the project earlier).
		dbfx.Exec(t, `
			INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id, work_dir)
			VALUES ($1, $2, $3, 'sess-b-earlier', '/tmp/b-earlier')
			ON CONFLICT (chat_session_id, agent_id) DO UPDATE SET runtime_id = EXCLUDED.runtime_id, session_id = EXCLUDED.session_id, work_dir = EXCLUDED.work_dir
		`, sessionID, agentB, rtB)

		if _, err := h.TaskService.FailTask(ctx, parseUUID(taskRoot), "connection reset", "sess-a", "/tmp/a", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}
		testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
			"lead_agent_id": agentB,
		}), testUserID), "id", proj.ID)).Want(http.StatusOK)

		gotB := claimOnRuntime(t, h, rtB)
		if gotB == nil {
			t.Fatal("expected Lead B to claim reassigned retry task")
		}
		handoff, pending := splitHandoffAndPending(t, gotB.ChatMessage)
		if !strings.Contains(handoff, s1Text) {
			t.Fatalf("expected A-confirmed S1 in handoff history even when B has prior session, got full=%q", gotB.ChatMessage)
		}
		if strings.Contains(pending, s1Text) {
			t.Fatalf("A-confirmed S1 leaked into B pending instructions: pending=%q", pending)
		}
		if !strings.Contains(pending, rootText) || !strings.Contains(pending, s2Text) {
			t.Fatalf("expected P0 and unclaimed S2 in B pending instructions, got pending=%q", pending)
		}
	})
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

	resumed, err := h.touchProjectCheckin(t.Context(), db.ChatSession{ID: parseUUID(*p.ChatSessionID), ProjectID: parseUUID(p.ID)})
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
	resumed, err := h.touchProjectCheckin(t.Context(), db.ChatSession{ID: parseUUID(*p.ChatSessionID), ProjectID: parseUUID(p.ID)})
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

	// Only the chat owner can change either, and there must be a chat.
	other := createWorkspaceMemberUser(t, "Other member", fmt.Sprintf("instructions-%d@example.test", time.Now().UnixNano()))
	updateAs(other, p.ID, map[string]any{"checkin_instructions": "Not mine"}, http.StatusForbidden)
	updateAs(other, p.ID, map[string]any{"checkin_daily_time": map[string]any{"time": "10:00", "timezone": "UTC"}}, http.StatusForbidden)
	plain := dbfx.Project(t, "No Lead")
	updateAs(testUserID, plain, map[string]any{"checkin_instructions": "Nobody can see this"}, http.StatusBadRequest)
}
