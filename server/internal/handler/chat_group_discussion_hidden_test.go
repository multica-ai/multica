package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Project group discussions were reverted after they had stored conversations.
// Those rows stay for the next version. Until then they must not turn up as
// somebody's private chat, and a follow-up left in one must end.
func TestGroupDiscussionSessionStaysHidden(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "GroupDiscussionHiddenAgent", []byte("[]"))
	// Created first, so a lookup for the oldest private chat would prefer it.
	discussion := createHandlerTestChatSession(t, agentID)
	private := createHandlerTestChatSession(t, agentID)
	if _, err := testPool.Exec(ctx, `UPDATE chat_session SET is_project_channel = TRUE WHERE id = $1`, discussion); err != nil {
		t.Fatalf("mark discussion: %v", err)
	}

	for _, path := range []string{"/api/chat/sessions", "/api/chat/sessions?status=all"} {
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, path, nil))
		w := testutil.Call(t, testHandler.ListChatSessions, req).Want(http.StatusOK)
		var listed []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		seen := map[string]bool{}
		for _, s := range listed {
			seen[s.ID] = true
		}
		if seen[discussion] || !seen[private] {
			t.Fatalf("%s: discussion listed = %v, private chat listed = %v", path, seen[discussion], seen[private])
		}
	}

	open := withURLParam(newRequest(http.MethodGet, "/api/chat/sessions/"+discussion, nil), "sessionId", discussion)
	testutil.Call(t, testHandler.GetChatSession, withChatTestWorkspaceCtx(t, open)).Want(http.StatusNotFound)

	reply := dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": discussion, "role": "assistant", "content": "channel reply",
	})
	remove := withURLParam(newRequest(http.MethodDelete, "/api/chat/sessions/"+discussion, nil), "sessionId", discussion)
	testutil.Call(t, testHandler.DeleteChatSession, withChatTestWorkspaceCtx(t, remove)).Want(http.StatusNotFound)
	if dbfx.Count(t, "SELECT count(*) FROM chat_message WHERE id=$1", reply) != 1 {
		t.Fatal("channel reply removed by personal chat deletion")
	}
	sessions, err := testHandler.Queries.ListAccountDeletionChatSessions(ctx, parseUUID(testUserID))
	if err != nil {
		t.Fatal(err)
	}
	foundPrivate := false
	for _, session := range sessions {
		if session.ID == parseUUID(discussion) {
			t.Fatal("account deletion included the project channel")
		}
		foundPrivate = foundPrivate || session.ID == parseUUID(private)
	}
	if !foundPrivate {
		t.Fatal("account deletion missed the private chat")
	}

	oldest, err := testHandler.Queries.GetOldestActiveChatSessionForCreatorAgent(ctx, db.GetOldestActiveChatSessionForCreatorAgentParams{
		WorkspaceID: util.MustParseUUID(testWorkspaceID),
		CreatorID:   util.MustParseUUID(testUserID),
		AgentID:     util.MustParseUUID(agentID),
	})
	if err != nil {
		t.Fatalf("find private chat: %v", err)
	}
	if got := util.UUIDToString(oldest.ID); got != private {
		t.Fatalf("private chat resolved to %s, want %s", got, private)
	}

	wakeupID := seedChatWakeup(t, discussion, agentID, testUserID)
	wakeups, err := testHandler.Queries.ListChatWakeupsForSessionOwner(ctx, db.ListChatWakeupsForSessionOwnerParams{
		WorkspaceID: parseUUID(testWorkspaceID), OwnerID: parseUUID(testUserID),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wakeups {
		if w.ChatSessionID == parseUUID(discussion) {
			t.Fatal("channel follow-up appeared in owner's list")
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE chat_wakeup SET fire_at = now(), next_eval_at = now() WHERE id = $1`, wakeupID); err != nil {
		t.Fatalf("make follow-up due: %v", err)
	}
	if err := testHandler.chatWakeups().Tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	var status, reason string
	var turns int
	if err := testPool.QueryRow(ctx, `
		SELECT status, COALESCE(end_reason, ''),
		       (SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $2)
		FROM chat_wakeup WHERE id = $1`, wakeupID, discussion).Scan(&status, &reason, &turns); err != nil {
		t.Fatalf("read follow-up: %v", err)
	}
	if status != "cancelled" || reason != "session_archived" || turns != 0 {
		t.Fatalf("follow-up = %s/%s with %d turns, want cancelled/session_archived with none", status, reason, turns)
	}
}

func TestGroupDiscussionLeftoverTasksStayInactive(t *testing.T) {
	ctx := t.Context()
	agent, session, runtime, _ := setupDirectChatSession(t, context.Background(), "Channel queue")
	running := sendDirectChat(t, ctx, agent, session, "First turn")
	markTaskRunning(t, ctx, running)
	queued := sendDirectChat(t, ctx, agent, session, "Next turn")
	dbfx.Exec(t, "UPDATE chat_session SET is_project_channel=true WHERE id=$1", session)

	cancel := withURLParam(newRequest(http.MethodPost, "/api/tasks/"+queued+"/cancel", nil), "taskId", queued)
	testutil.Call(t, testHandler.CancelTaskByUser, withChatTestWorkspaceCtx(t, cancel)).Want(http.StatusNotFound)

	// Both the failure transition and the orphan sweeper normally retry this reason.
	if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(running), "runtime unavailable", "", "", "", "runtime_offline", false, "", ""); err != nil {
		t.Fatal(err)
	}
	failed, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(running))
	if err != nil {
		t.Fatal(err)
	}
	if child, err := testHandler.TaskService.MaybeRetryFailedTask(ctx, failed); err != nil || child != nil {
		t.Fatalf("retry child = %v, err = %v", child, err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", running) != 0 {
		t.Fatal("retried inactive channel task")
	}

	var claim struct{ Task *AgentTaskResponse }
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtime+"/claim", nil), "runtimeId", runtime)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&claim)
	if claim.Task != nil || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='cancelled'", queued) != 1 {
		t.Fatal("queued channel turn was not cancelled before delivery")
	}
	if dbfx.Count(t, "SELECT count(*) FROM chat_message WHERE task_id=$1 AND role='user'", queued) != 1 {
		t.Fatal("claim cancellation lost the channel input")
	}
}

func TestGroupDiscussionCheckinDoesNotFallBackToPrivateChat(t *testing.T) {
	h, _ := newWorkbenchHandler(t, true)
	other := dbfx.User(t, "Channel member", "channel-checkin@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	rt := dbfx.Runtime(t, "Check-in", testutil.Cols{"status": "online"})
	lead := dbfx.Agent(t, "Check-in lead", rt)
	create := func(name string) ProjectResponse {
		t.Helper()
		var p ProjectResponse
		testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
			"title": name, "lead_agent_id": lead,
		}), testUserID)).Want(http.StatusCreated).JSON(&p)
		cleanupCreatedProject(t, p.ID, p.ChatSessionID)
		dbfx.Exec(t, "UPDATE project SET checkin_enabled=true,checkin_next_at=now()-interval '1 minute',description='changed',overview_updated_at=now() WHERE id=$1", p.ID)
		return p
	}
	channel, private := create("Shared schedule"), create("Private schedule")
	dbfx.Exec(t, "UPDATE project SET channel_checkin_user_id=$2, checkin_instructions='Channel only', checkin_last_note='Shared note' WHERE id=$1", channel.ID, other)
	svc := service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
	if err := svc.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{*channel.ChatSessionID: 0, *private.ChatSessionID: 1} {
		if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1", id); got != want {
			t.Fatalf("session %s got %d check-ins, want %d", id, got, want)
		}
	}

	path := "/api/projects/" + channel.ID
	var p ProjectResponse
	testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, path, nil), testUserID), "id", channel.ID)).Want(http.StatusOK).JSON(&p)
	if p.CheckinEnabled || p.CheckinLastNote != nil || p.CheckinNextAt != nil {
		t.Fatal("project exposed the channel schedule or note")
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := withURLParam(withMemberEvalCtx(t, newRequest(method, path+"/checkin", nil), testUserID), "id", channel.ID)
		testutil.Call(t, h.ProjectCheckin, req).Want(http.StatusForbidden)
	}
	update := withMemberEvalCtx(t, newRequest(http.MethodPut, path, map[string]any{"checkin_enabled": true}), testUserID)
	testutil.Call(t, h.UpdateProject, withURLParam(update, "id", channel.ID)).Want(http.StatusForbidden)
	if dbfx.Count(t, "SELECT count(*) FROM project WHERE id=$1 AND channel_checkin_user_id=$2 AND checkin_instructions='Channel only' AND checkin_next_at<=now()", channel.ID, other) != 1 {
		t.Fatal("changed the saved channel destination, instructions or timer")
	}
}

func TestGroupDiscussionLeadChangeRequiresPrivateOwnerConfirmation(t *testing.T) {
	h, _ := newWorkbenchHandler(t, true)
	other := dbfx.User(t, "Another member", "channel-lead@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	rt := dbfx.Runtime(t, "Leads", testutil.Cols{"status": "online"})
	previous := dbfx.Agent(t, "Previous", rt)
	next := dbfx.Agent(t, "Current", rt)
	var p ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Changed lead", "lead_agent_id": previous,
	}), testUserID)).Want(http.StatusCreated).JSON(&p)
	cleanupCreatedProject(t, p.ID, p.ChatSessionID)
	session := *p.ChatSessionID
	dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "assistant", "content": "Earlier reply"})
	dbfx.Exec(t, "UPDATE project SET lead_agent_id=$2 WHERE id=$1", p.ID, next)
	path := "/api/projects/" + p.ID
	var inactive ProjectResponse
	testutil.Call(t, h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, path, nil), testUserID), "id", p.ID)).Want(http.StatusOK).JSON(&inactive)
	if inactive.ChatSessionID != nil || inactive.ChatSessionOwnerID == nil || *inactive.ChatSessionOwnerID != testUserID || inactive.LeadAgentID == nil || *inactive.LeadAgentID != next {
		t.Fatal("mismatch must offer owner-only activation with the current lead")
	}

	send := func() *testutil.Response {
		req := withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+session+"/messages", map[string]any{"content": "Continue"}), testUserID)
		return testutil.Call(t, h.SendChatMessage, withURLParam(req, "sessionId", session))
	}
	activate := func(user string) *testutil.Response {
		req := withMemberEvalCtx(t, newRequestAs(user, http.MethodPut, path, map[string]any{"lead_agent_id": next, "trigger_lead_kickoff": true}), user)
		return testutil.Call(t, h.UpdateProject, withURLParam(req, "id", p.ID))
	}
	activate(other).Want(http.StatusForbidden)
	// A run triggered by another member cannot confirm as the runtime owner.
	taskID := dbfx.Task(t, previous, testutil.Cols{
		"runtime_id": rt, "originator_user_id": other, "accountable_user_id": other, "status": "running",
	})
	token := withMemberEvalCtx(t, newRequest(http.MethodPut, path, map[string]any{"lead_agent_id": next}), testUserID)
	token.Header.Set("X-Actor-Source", "task_token")
	token.Header.Set("X-Task-ID", taskID)
	token.Header.Set("X-Agent-ID", previous)
	testutil.Call(t, h.UpdateProject, withURLParam(token, "id", p.ID)).Want(http.StatusForbidden)
	send().Want(http.StatusConflict)
	read := func() *testutil.Response {
		req := withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+session+"/messages", nil), testUserID)
		return testutil.Call(t, h.ListChatMessages, withURLParam(req, "sessionId", session))
	}
	// The owner keeps the earlier conversation until they confirm, unless
	// they lose the project itself.
	read().Want(http.StatusOK)
	dbfx.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", p.ID)
	dbfx.Exec(t, "DELETE FROM project_member WHERE project_id=$1", p.ID)
	read().Want(http.StatusNotFound)
	send().Want(http.StatusNotFound)
	dbfx.Exec(t, "UPDATE project SET visibility='workspace' WHERE id=$1", p.ID)
	if dbfx.Count(t, "SELECT count(*) FROM chat_session WHERE id=$1 AND agent_id=$2", session, previous) != 1 {
		t.Fatal("rebound private history without confirmation")
	}
	var active ProjectResponse
	activate(testUserID).Want(http.StatusOK).JSON(&active)
	if active.ChatSessionID == nil || *active.ChatSessionID != session || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1", session) != 0 {
		t.Fatal("activation replaced the conversation or started a new kickoff")
	}
	var sent SendChatMessageResponse
	send().Want(http.StatusCreated).JSON(&sent)
	if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND agent_id=$2 AND chat_session_id=$3", sent.TaskID, next, session) != 1 {
		t.Fatal("confirmed lead did not receive the next turn in the original chat")
	}
	var history []ChatMessageResponse
	req := withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+session+"/messages", nil), testUserID)
	testutil.Call(t, h.ListChatMessages, withURLParam(req, "sessionId", session)).Want(http.StatusOK).JSON(&history)
	if len(history) < 2 || history[0].Content != "Earlier reply" || history[len(history)-1].Content != "Continue" {
		t.Fatal("the original and new messages were not both visible after activation")
	}
}
