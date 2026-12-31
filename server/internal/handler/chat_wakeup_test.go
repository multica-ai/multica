package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// seedChatWakeup stores an active reminder in a conversation, asked for by
// requesterID.
func seedChatWakeup(t *testing.T, sessionID, agentID, requesterID string) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_wakeup (id, workspace_id, chat_session_id, agent_id, requester_id, title, instruction, kind, fire_at, next_eval_at, expires_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, 'Release shipped', 'Report back', 'at', now() + interval '1 hour', now() + interval '1 hour', now() + interval '1 hour')
		RETURNING id`, testWorkspaceID, sessionID, agentID, requesterID).Scan(&id); err != nil {
		t.Fatalf("seed chat wakeup: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id = $1`, id)
	})
	return id
}

func cancelChatWakeupAs(t *testing.T, userID, sessionID, wakeupID string) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequestAs(userID, http.MethodPost, "/api/chat/sessions/"+sessionID+"/wakeups/"+wakeupID+"/cancel", nil)
	req = withURLParams(req, "sessionId", sessionID, "wakeupId", wakeupID)
	req = withChatTestWorkspaceCtx(t, req)
	w := httptest.NewRecorder()
	testHandler.CancelChatSessionWakeup(w, req)
	return w
}

// In a group chat the person who asked for a wakeup is not the session's
// owner; both of them can cancel it, and nobody else can.
func TestCancelChatSessionWakeup_RequesterOrSessionOwner(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ChatWakeupCancelAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	suffix := time.Now().UnixNano()
	sender := createWorkspaceMemberUser(t, "Wakeup sender", fmt.Sprintf("wakeup-sender-%d@multica.test", suffix))
	bystander := createWorkspaceMemberUser(t, "Wakeup bystander", fmt.Sprintf("wakeup-bystander-%d@multica.test", suffix))

	senders := seedChatWakeup(t, sessionID, agentID, sender)
	if w := cancelChatWakeupAs(t, bystander, sessionID, senders); w.Code != http.StatusForbidden {
		t.Fatalf("bystander cancel: expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if w := cancelChatWakeupAs(t, sender, sessionID, senders); w.Code != http.StatusOK {
		t.Fatalf("requester cancel: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	another := seedChatWakeup(t, sessionID, agentID, sender)
	if w := cancelChatWakeupAs(t, testUserID, sessionID, another); w.Code != http.StatusOK {
		t.Fatalf("session owner cancel: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

// Undoing a cancel follows the cancel rule too, and brings the same wait back.
func TestRestoreChatSessionWakeup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ChatWakeupRestoreAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	suffix := time.Now().UnixNano()
	requester := createWorkspaceMemberUser(t, "Restore requester", fmt.Sprintf("restore-requester-%d@multica.test", suffix))
	bystander := createWorkspaceMemberUser(t, "Restore bystander", fmt.Sprintf("restore-bystander-%d@multica.test", suffix))

	restore := func(userID, wakeupID string) *testutil.Response {
		t.Helper()
		req := newRequestAs(userID, http.MethodPost, "/api/chat/sessions/"+sessionID+"/wakeups/"+wakeupID+"/restore", nil)
		req = withURLParams(req, "sessionId", sessionID, "wakeupId", wakeupID)
		return testutil.Call(t, testHandler.RestoreChatSessionWakeup, withChatTestWorkspaceCtx(t, req))
	}
	for _, userID := range []string{requester, testUserID} {
		wakeupID := seedChatWakeup(t, sessionID, agentID, requester)
		var before, after ChatWakeupResponse
		if w := cancelChatWakeupAs(t, userID, sessionID, wakeupID); w.Code != http.StatusOK {
			t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
		} else if err := json.Unmarshal(w.Body.Bytes(), &before); err != nil {
			t.Fatal(err)
		}
		restore(bystander, wakeupID).Want(http.StatusForbidden)
		restore(userID, wakeupID).Want(http.StatusOK).JSON(&after)
		if after.Status != "active" || after.EndReason != nil || after.EndedAt != nil ||
			after.NextEvalAt != before.NextEvalAt || *after.FireAt != *before.FireAt {
			t.Fatalf("restored = %+v, cancelled = %+v", after, before)
		}
		// A second press finds it active and changes nothing.
		restore(userID, wakeupID).Want(http.StatusOK)
	}
}

// Changing a wakeup's timing follows the cancel rule: the requester or the
// session's owner, nobody else, and only while it is active.
func TestRescheduleChatSessionWakeup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ChatWakeupRescheduleAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	suffix := time.Now().UnixNano()
	requester := createWorkspaceMemberUser(t, "Reschedule requester", fmt.Sprintf("reschedule-requester-%d@multica.test", suffix))
	bystander := createWorkspaceMemberUser(t, "Reschedule bystander", fmt.Sprintf("reschedule-bystander-%d@multica.test", suffix))
	wakeupID := seedChatWakeup(t, sessionID, agentID, requester)

	reschedule := func(userID string, body map[string]any) *testutil.Response {
		t.Helper()
		req := newRequestAs(userID, http.MethodPatch, "/api/chat/sessions/"+sessionID+"/wakeups/"+wakeupID, body)
		req = withURLParams(req, "sessionId", sessionID, "wakeupId", wakeupID)
		return testutil.Call(t, testHandler.RescheduleChatSessionWakeup, withChatTestWorkspaceCtx(t, req))
	}
	at := time.Now().UTC().Truncate(time.Second).Add(3 * time.Hour)
	reschedule(bystander, map[string]any{"at": at}).Want(http.StatusForbidden)
	reschedule(requester, map[string]any{"at": time.Now().Add(-time.Minute)}).Want(http.StatusBadRequest)
	reschedule(requester, map[string]any{"interval_seconds": 900}).Want(http.StatusBadRequest)
	for i, userID := range []string{requester, testUserID} {
		want := at.Add(time.Duration(i) * time.Hour)
		var updated ChatWakeupResponse
		reschedule(userID, map[string]any{"at": want}).Want(http.StatusOK).JSON(&updated)
		got, err := time.Parse(time.RFC3339, *updated.FireAt)
		if updated.Title != "Release shipped" || err != nil || !got.Equal(want) {
			t.Fatalf("rescheduled reminder = %+v, want fire_at %v", updated, want)
		}
	}
	cancelChatWakeupAs(t, testUserID, sessionID, wakeupID)
	reschedule(requester, map[string]any{"at": at}).Want(http.StatusConflict)
}

// chat_wakeup has no chat_session FK, so DeleteChatSession prunes it.
func TestDeleteChatSession_PrunesChatWakeups(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ChatWakeupPruneAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	seedChatWakeup(t, sessionID, agentID, testUserID)

	req := withURLParam(newRequest(http.MethodDelete, "/api/chat/sessions/"+sessionID, nil), "sessionId", sessionID)
	req = withChatTestWorkspaceCtx(t, req)
	w := httptest.NewRecorder()
	testHandler.DeleteChatSession(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteChatSession: expected 204, got %d: %s", w.Code, w.Body.String())
	}
	var count int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM chat_wakeup WHERE chat_session_id = $1`, sessionID).Scan(&count); err != nil {
		t.Fatalf("count wakeups: %v", err)
	}
	if count != 0 {
		t.Errorf("wakeups must be pruned with their session, count = %d", count)
	}
}

// A wakeup turn queued while its runtime was offline does not run once the
// requester has lost the agent: the real claim endpoint fails it instead.
func TestClaimTaskByRuntime_ChatWakeupRechecksRequester(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "Offline wakeup runtime")
	agentID, _ := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Offline wakeup agent")
	sessionID := createHandlerTestChatSession(t, agentID)
	sender := createWorkspaceMemberUser(t, "Wakeup sender", fmt.Sprintf("offline-wakeup-%d@multica.test", time.Now().UnixNano()))
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, agentID)
	dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'member', $2) ON CONFLICT DO NOTHING`, agentID, sender)
	sourceID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "completed", "initiator_user_id": sender, "originator_user_id": sender, "accountable_user_id": sender})
	dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, sourceID)
	dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "user", "content": "Remind me later", "task_id": sourceID})
	source, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(sourceID))
	if err != nil {
		t.Fatal(err)
	}
	svc := &service.ChatWakeupService{Tasks: testHandler.TaskService}
	wakeup, err := svc.Create(ctx, source, service.ChatWakeupInput{Title: "Follow up", Instruction: "Report back", AfterSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id = $1`, wakeup.ID) })
	dbfx.Exec(t, `UPDATE chat_wakeup SET fire_at = now() - interval '1 second', next_eval_at = now() - interval '1 second', expires_at = now() - interval '1 second' WHERE id = $1`, wakeup.ID)
	if err := svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	wakeup, err = testHandler.Queries.GetChatWakeup(ctx, wakeup.ID)
	if err != nil || !wakeup.LastTaskID.Valid {
		t.Fatalf("no queued wakeup turn: %+v, %v", wakeup, err)
	}

	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'private' WHERE id = $1`, agentID)
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil), "runtimeId", runtimeID)
	resp := testutil.Call(t, testHandler.ClaimTaskByRuntime, req)
	if strings.Contains(resp.Body.String(), "[WAKEUP]") || strings.Contains(resp.Body.String(), uuidToString(wakeup.LastTaskID)) {
		t.Fatalf("revoked requester's wakeup turn was dispatched (status %d)", resp.Code)
	}
	task, err := testHandler.Queries.GetAgentTask(ctx, wakeup.LastTaskID)
	if err != nil || task.Status != "failed" {
		t.Fatalf("wakeup turn after a refused claim = %q (%v), want failed", task.Status, err)
	}
}

func TestListMyChatWakeups_ExcludesRevokedPrivateProject(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	memberID := createWorkspaceMemberUser(t, "Private project viewer", fmt.Sprintf("priv-wakeup-%d@multica.test", time.Now().UnixNano()))
	agentID := createHandlerTestAgent(t, "PrivateProjectWakeupAgent", []byte("[]"))

	// Create a private project and grant memberID access initially.
	projectID := dbfx.Insert(t, "project", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"title":        "Top Secret Roadmap",
		"visibility":   "private",
		"creator_type": "member",
		"creator_id":   testUserID,
	})
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id, added_by) VALUES ($1, $2, $3, $4)`,
		projectID, testWorkspaceID, memberID, testUserID)

	// Create a project-bound session owned by memberID and a plain session owned by memberID.
	privSessionID := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id":    testWorkspaceID,
		"agent_id":        agentID,
		"creator_id":      memberID,
		"title":           "Secret Chat",
		"status":          "active",
		"project_id":      projectID,
		"is_project_main": true,
	})
	plainSessionID := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"agent_id":     agentID,
		"creator_id":   memberID,
		"title":        "Personal DM",
		"status":       "active",
	})
	privWakeupID := seedChatWakeup(t, privSessionID, agentID, memberID)
	plainWakeupID := seedChatWakeup(t, plainSessionID, agentID, memberID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id IN ($1, $2)`, privWakeupID, plainWakeupID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE id IN ($1, $2)`, privSessionID, plainSessionID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID)
	})

	listAsMember := func() []ChatWakeupResponse {
		req := newRequestAs(memberID, http.MethodGet, "/api/chat/wakeups", nil)
		req = withChatTestWorkspaceCtx(t, req)
		w := httptest.NewRecorder()
		testHandler.ListMyChatWakeups(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("ListMyChatWakeups status = %d: %s", w.Code, w.Body.String())
		}
		var out []ChatWakeupResponse
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode wakeups: %v", err)
		}
		return out
	}

	// While memberID has access to the private project, both wakeups appear.
	before := listAsMember()
	foundPriv := false
	for _, item := range before {
		if item.ID == privWakeupID && item.ProjectTitle == "Top Secret Roadmap" {
			foundPriv = true
		}
	}
	if !foundPriv {
		t.Fatalf("expected private project wakeup while member has access, got %+v", before)
	}

	// Revoke memberID's access to the private project.
	dbfx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, projectID, memberID)

	after := listAsMember()
	foundPlain := false
	for _, item := range after {
		if item.ID == privWakeupID || item.ProjectTitle == "Top Secret Roadmap" {
			t.Fatalf("revoked private project wakeup leaked in ListMyChatWakeups: %+v", item)
		}
		if item.ID == plainWakeupID {
			foundPlain = true
		}
	}
	if !foundPlain {
		t.Fatalf("expected non-project personal wakeup to remain visible, got %+v", after)
	}
	_ = ctx
}
