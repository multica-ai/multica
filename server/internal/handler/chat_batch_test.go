package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newChatBatchTestHandler(t *testing.T) (*Handler, *events.Bus) {
	t.Helper()
	bus := events.New()
	tasks := service.NewTaskService(testHandler.Queries, testPool, testHandler.Hub, bus)
	h := &Handler{
		Queries:     testHandler.Queries,
		TaskService: tasks,
		Bus:         bus,
		Hub:         testHandler.Hub,
	}
	return h, bus
}

func callChatBatchEndpoint(
	t *testing.T,
	fn func(*Handler, http.ResponseWriter, *http.Request),
	h *Handler,
	userID string,
	path string,
	body any,
) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest(http.MethodPost, path, body)
	req.Header.Set("X-User-ID", userID)
	mw := middleware.RequireWorkspaceMember(h.Queries)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn(h, w, r)
	}))
	w := httptest.NewRecorder()
	mw.ServeHTTP(w, req)
	return w
}

func decodeChatBatchResponse(t *testing.T, w *httptest.ResponseRecorder) chatSessionsBatchResponse {
	t.Helper()
	var resp chatSessionsBatchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batch response: %v (body=%s)", err, w.Body.String())
	}
	return resp
}

func seedChatMessagesForSession(t *testing.T, sessionID string, role string, msgTime time.Time, kind string) string {
	t.Helper()
	return dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID,
		"role":            role,
		"content":         role + " content",
		"message_kind":    kind,
		"created_at":      msgTime,
	})
}

func TestChatBatch_MarkAllRead(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, bus := newChatBatchTestHandler(t)
	suffix := fmt.Sprintf("mr-%d", time.Now().UnixNano())
	owner := createPlainMember(t, suffix+"-owner@multica.test")
	otherUser := createPlainMember(t, suffix+"-other@multica.test")

	publicAgent := createHandlerTestAgent(t, "BatchReadPublic-"+suffix, []byte("[]"))
	revokedAgent := dbfx.Agent(t, "BatchReadRevoked-"+suffix, handlerTestRuntimeID(t), testutil.Cols{
		"owner_id":        testUserID,
		"permission_mode": "private",
		"visibility":      "workspace",
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	readCursor := now.Add(-10 * time.Minute)
	msgAfter := now.Add(-2 * time.Minute)
	msgBefore := now.Add(-20 * time.Minute)
	fixedUpdatedAt := now.Add(-30 * time.Minute)

	// 1. Unread active session -> should be marked read without altering updated_at.
	unreadID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"created_at": fixedUpdatedAt, "updated_at": fixedUpdatedAt,
		"explicitly_created_at": fixedUpdatedAt,
	})
	seedChatMessagesForSession(t, unreadID, "assistant", msgAfter, "message")

	// 2. Second unread active session (implicit via visible message) -> should also be marked read.
	unreadImplicitID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
	})
	seedChatMessagesForSession(t, unreadImplicitID, "assistant", msgAfter, "message")

	// 3. Already read session -> skipped.
	alreadyReadID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": now,
		"explicitly_created_at": fixedUpdatedAt,
	})
	seedChatMessagesForSession(t, alreadyReadID, "assistant", msgBefore, "message")

	// 4. Archived unread session -> skipped (remains unread until unarchived).
	archivedUnreadID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "archived", "last_read_at": readCursor,
		"explicitly_created_at": fixedUpdatedAt,
	})
	seedChatMessagesForSession(t, archivedUnreadID, "assistant", msgAfter, "message")

	// 5. Other creator's unread session -> skipped.
	otherUserSessionID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": otherUser,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": fixedUpdatedAt,
	})
	seedChatMessagesForSession(t, otherUserSessionID, "assistant", msgAfter, "message")

	// 6. Private agent session the owner lost access to -> skipped.
	revokedSessionID := dbfx.ChatSession(t, revokedAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": fixedUpdatedAt,
	})
	seedChatMessagesForSession(t, revokedSessionID, "assistant", msgAfter, "message")

	// 7. Implicit channel-command-only session (not visible in chat list) -> skipped.
	channelOnlyID := dbfx.ChatSession(t, publicAgent, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
	})
	seedChatMessagesForSession(t, channelOnlyID, "assistant", msgAfter, "channel_command")

	var emitted []events.Event
	bus.Subscribe(protocol.EventChatSessionsBatchRead, func(e events.Event) {
		emitted = append(emitted, e)
	})

	w := callChatBatchEndpoint(t, (*Handler).MarkAllChatSessionsRead, h, owner, "/api/chat/sessions/mark-all-read", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("MarkAllChatSessionsRead status=%d body=%s", w.Code, w.Body.String())
	}
	resp := decodeChatBatchResponse(t, w)
	wantIDs := []string{unreadID, unreadImplicitID}
	slices.Sort(wantIDs)
	slices.Sort(resp.IDs)
	if resp.Count != 2 || !slices.Equal(resp.IDs, wantIDs) {
		t.Fatalf("got {count=%d, ids=%v}, want {count=2, ids=%v}", resp.Count, resp.IDs, wantIDs)
	}

	// updated_at must stay untouched when marking read.
	var gotUpdatedAt, gotLastReadAt time.Time
	if err := testPool.QueryRow(ctx, `SELECT updated_at, last_read_at FROM chat_session WHERE id = $1`, unreadID).Scan(&gotUpdatedAt, &gotLastReadAt); err != nil {
		t.Fatalf("query updated session: %v", err)
	}
	if !gotUpdatedAt.Equal(fixedUpdatedAt) {
		t.Fatalf("updated_at changed on mark-all-read: got %v, want %v", gotUpdatedAt, fixedUpdatedAt)
	}
	if !gotLastReadAt.After(msgAfter) {
		t.Fatalf("last_read_at %v was not advanced past message %v", gotLastReadAt, msgAfter)
	}

	// Skipped sessions must still have their old last_read_at.
	for name, id := range map[string]string{
		"archived":     archivedUnreadID,
		"otherCreator": otherUserSessionID,
		"revokedAgent": revokedSessionID,
		"channelOnly":  channelOnlyID,
	} {
		var cursor time.Time
		if err := testPool.QueryRow(ctx, `SELECT last_read_at FROM chat_session WHERE id = $1`, id).Scan(&cursor); err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		if !cursor.Equal(readCursor) {
			t.Errorf("%s last_read_at modified: got %v, want %v", name, cursor, readCursor)
		}
	}

	if len(emitted) != 1 {
		t.Fatalf("expected 1 batch_read WS event, got %d", len(emitted))
	}
	if emitted[0].ChatSessionOwnerID != owner || emitted[0].WorkspaceID != testWorkspaceID {
		t.Errorf("WS routing mismatch: owner=%q workspace=%q", emitted[0].ChatSessionOwnerID, emitted[0].WorkspaceID)
	}
	payload, ok := emitted[0].Payload.(protocol.ChatSessionsBatchReadPayload)
	if !ok {
		t.Fatalf("unexpected payload type %T", emitted[0].Payload)
	}
	gotPayloadIDs := slices.Clone(payload.ChatSessionIDs)
	slices.Sort(gotPayloadIDs)
	if !slices.Equal(gotPayloadIDs, wantIDs) {
		t.Errorf("WS payload ids=%v, want %v", gotPayloadIDs, wantIDs)
	}

	// Second call finds nothing left -> count=0, ids=[] and no extra WS event.
	w2 := callChatBatchEndpoint(t, (*Handler).MarkAllChatSessionsRead, h, owner, "/api/chat/sessions/mark-all-read", nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("second MarkAllChatSessionsRead status=%d", w2.Code)
	}
	resp2 := decodeChatBatchResponse(t, w2)
	if resp2.Count != 0 || len(resp2.IDs) != 0 {
		t.Fatalf("expected empty response on second call, got %+v", resp2)
	}
	if len(emitted) != 1 {
		t.Errorf("expected no WS event on 0-row MarkAllChatSessionsRead, got %d", len(emitted))
	}
}

func TestChatBatch_ArchiveAllReadAndUnarchive(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, bus := newChatBatchTestHandler(t)
	suffix := fmt.Sprintf("ar-%d", time.Now().UnixNano())
	owner := createPlainMember(t, suffix+"-owner@multica.test")
	otherUser := createPlainMember(t, suffix+"-other@multica.test")

	agentID := createHandlerTestAgent(t, "BatchArchiveRead-"+suffix, []byte("[]"))
	runtimeID := handlerTestRuntimeID(t)
	installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID,
		"channel_type": "slack", "installer_user_id": owner,
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	readCursor := now.Add(-1 * time.Minute)
	oldMsg := now.Add(-10 * time.Minute)
	newMsg := now.Add(1 * time.Minute)

	// Eligible read #1: plain idle read session.
	eligible1 := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	seedChatMessagesForSession(t, eligible1, "assistant", oldMsg, "message")

	// Eligible read #2: completed task + retired binding + active wakeup (wakeup should be ended!).
	eligibleRetiredAndWakeup := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	completedTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": eligibleRetiredAndWakeup, "status": "completed",
		"initiator_user_id": owner, "originator_user_id": owner, "accountable_user_id": owner,
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, completedTaskID)
	completedTask, err := h.Queries.GetAgentTask(ctx, parseUUID(completedTaskID))
	if err != nil {
		t.Fatal(err)
	}
	wakeup, err := (&service.ChatWakeupService{Tasks: h.TaskService}).Create(ctx, completedTask, service.ChatWakeupInput{
		Title: "Wait later", Instruction: "Check status", AfterSeconds: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id = $1`, wakeup.ID) })
	dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": eligibleRetiredAndWakeup, "installation_id": installationID,
		"channel_type": "slack", "channel_chat_id": "retired-" + suffix, "chat_type": "group",
		"retired_at": oldMsg, "route_revision": 1,
	})

	// Eligible read #3: quick_actions regeneration task only (regenerate_quick_actions_for IS NOT NULL) -> NOT considered running.
	sourceMsg := seedChatMessagesForSession(t, eligibleRetiredAndWakeup, "assistant", oldMsg, "message")
	eligibleQuickActions := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": eligibleQuickActions, "status": "running",
		"regenerate_quick_actions_for": sourceMsg,
	})

	// Non-eligible: unread active session -> skipped by ArchiveAllRead.
	unreadID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	seedChatMessagesForSession(t, unreadID, "assistant", newMsg, "message")

	// Protected 1: pinned read session.
	pinnedID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"pinned_at": oldMsg, "explicitly_created_at": oldMsg,
	})

	// Protected 2a, 2b & 2c: running, queued, and deferred tasks.
	runningID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": runningID, "status": "running"})

	queuedID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": queuedID, "status": "queued"})

	deferredID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": deferredID, "status": "deferred"})

	// Protected 3: active external channel binding.
	boundID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor,
		"explicitly_created_at": oldMsg,
	})
	dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": boundID, "installation_id": installationID,
		"channel_type": "slack", "channel_chat_id": "active-" + suffix, "chat_type": "group",
		"route_revision": 1,
	})

	// Scope-excluded: other user & already-archived.
	otherCreatorID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": otherUser,
		"status": "active", "last_read_at": readCursor, "explicitly_created_at": oldMsg,
	})
	preArchivedID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "archived", "last_read_at": readCursor, "explicitly_created_at": oldMsg,
	})

	var batchEvents []protocol.ChatSessionsBatchUpdatedPayload
	bus.Subscribe(protocol.EventChatSessionsBatchUpdated, func(e events.Event) {
		if e.ChatSessionOwnerID == owner {
			batchEvents = append(batchEvents, e.Payload.(protocol.ChatSessionsBatchUpdatedPayload))
		}
	})

	w := callChatBatchEndpoint(t, (*Handler).ArchiveAllReadChatSessions, h, owner, "/api/chat/sessions/archive-all-read", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("ArchiveAllReadChatSessions status=%d body=%s", w.Code, w.Body.String())
	}
	resp := decodeChatBatchResponse(t, w)
	wantArchived := []string{eligible1, eligibleRetiredAndWakeup, eligibleQuickActions}
	slices.Sort(wantArchived)
	slices.Sort(resp.IDs)
	if resp.Count != 3 || !slices.Equal(resp.IDs, wantArchived) {
		t.Fatalf("ArchiveAllRead got {count=%d, ids=%v}, want {count=3, ids=%v}", resp.Count, resp.IDs, wantArchived)
	}
	if resp.ProtectedCount == nil || *resp.ProtectedCount != 5 {
		t.Fatalf("ArchiveAllRead protected_count=%v, want 5", resp.ProtectedCount)
	}
	if resp.CancelledWakeupCount == nil || *resp.CancelledWakeupCount != 1 {
		t.Fatalf("ArchiveAllRead cancelled_wakeup_count=%v, want 1", resp.CancelledWakeupCount)
	}

	assertStatus := func(id, want string) {
		t.Helper()
		var got string
		if err := testPool.QueryRow(ctx, `SELECT status FROM chat_session WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatalf("status lookup %s: %v", id, err)
		}
		if got != want {
			t.Errorf("session %s status=%q, want %q", id, got, want)
		}
	}
	for _, id := range wantArchived {
		assertStatus(id, "archived")
	}
	for _, id := range []string{unreadID, pinnedID, runningID, queuedID, deferredID, boundID, otherCreatorID} {
		assertStatus(id, "active")
	}
	assertStatus(preArchivedID, "archived")

	// Wakeup on archived session should have ended.
	afterWakeup, err := h.Queries.GetChatWakeup(ctx, wakeup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterWakeup.Status == "active" || afterWakeup.EndReason.String != "session_archived" {
		t.Errorf("expected ended wakeup, got status=%q reason=%q", afterWakeup.Status, afterWakeup.EndReason.String)
	}

	if len(batchEvents) != 1 || batchEvents[0].Status != "archived" {
		t.Fatalf("expected 1 archived WS batch event, got %+v", batchEvents)
	}

	// Undo validation checks.
	if badEmpty := callChatBatchEndpoint(t, (*Handler).BatchUnarchiveChatSessions, h, owner, "/api/chat/sessions/batch-unarchive", map[string]any{
		"session_ids": []string{},
	}); badEmpty.Code != http.StatusBadRequest {
		t.Errorf("empty session_ids expected 400, got %d", badEmpty.Code)
	}
	if badUUID := callChatBatchEndpoint(t, (*Handler).BatchUnarchiveChatSessions, h, owner, "/api/chat/sessions/batch-unarchive", map[string]any{
		"session_ids": []string{"not-a-uuid"},
	}); badUUID.Code != http.StatusBadRequest {
		t.Errorf("invalid UUID expected 400, got %d", badUUID.Code)
	}

	// Batch unarchive only restores the caller's owned, visible, archived IDs (deduped).
	undoRespRecorder := callChatBatchEndpoint(t, (*Handler).BatchUnarchiveChatSessions, h, owner, "/api/chat/sessions/batch-unarchive", map[string]any{
		"session_ids": []string{eligible1, eligible1, eligibleRetiredAndWakeup, otherCreatorID},
	})
	if undoRespRecorder.Code != http.StatusOK {
		t.Fatalf("BatchUnarchive status=%d body=%s", undoRespRecorder.Code, undoRespRecorder.Body.String())
	}
	undoResp := decodeChatBatchResponse(t, undoRespRecorder)
	wantRestored := []string{eligible1, eligibleRetiredAndWakeup}
	slices.Sort(wantRestored)
	slices.Sort(undoResp.IDs)
	if undoResp.Count != 2 || !slices.Equal(undoResp.IDs, wantRestored) {
		t.Fatalf("BatchUnarchive got %+v, want ids=%v", undoResp, wantRestored)
	}
	assertStatus(eligible1, "active")
	assertStatus(eligibleRetiredAndWakeup, "active")
	assertStatus(preArchivedID, "archived")
	if len(batchEvents) != 2 || batchEvents[1].Status != "active" {
		t.Errorf("expected second WS batch event with status='active', got %+v", batchEvents)
	}
}

func TestChatBatch_ArchiveAllAndPreserveUnreadOnUndo(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	h, _ := newChatBatchTestHandler(t)
	suffix := fmt.Sprintf("aa-%d", time.Now().UnixNano())
	owner := createPlainMember(t, suffix+"-owner@multica.test")
	agentID := createHandlerTestAgent(t, "BatchArchiveAll-"+suffix, []byte("[]"))
	installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID,
		"channel_type": "slack", "installer_user_id": owner,
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	readCursor := now.Add(-5 * time.Minute)
	oldMsg := now.Add(-10 * time.Minute)
	unreadMsg := now.Add(1 * time.Minute)

	readID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor, "explicitly_created_at": oldMsg,
	})
	seedChatMessagesForSession(t, readID, "assistant", oldMsg, "message")

	unreadID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor, "explicitly_created_at": oldMsg,
	})
	seedChatMessagesForSession(t, unreadID, "assistant", unreadMsg, "message")

	pinnedID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor, "pinned_at": oldMsg, "explicitly_created_at": oldMsg,
	})
	boundID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": owner,
		"status": "active", "last_read_at": readCursor, "explicitly_created_at": oldMsg,
	})
	dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": boundID, "installation_id": installationID,
		"channel_type": "slack", "channel_chat_id": "aa-bound-" + suffix, "chat_type": "p2p",
		"route_revision": 1,
	})

	w := callChatBatchEndpoint(t, (*Handler).ArchiveAllChatSessions, h, owner, "/api/chat/sessions/archive-all", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("ArchiveAllChatSessions status=%d body=%s", w.Code, w.Body.String())
	}
	resp := decodeChatBatchResponse(t, w)
	want := []string{readID, unreadID}
	slices.Sort(want)
	slices.Sort(resp.IDs)
	if resp.Count != 2 || !slices.Equal(resp.IDs, want) {
		t.Fatalf("ArchiveAll got %+v, want ids=%v", resp, want)
	}
	if resp.ProtectedCount == nil || *resp.ProtectedCount != 2 {
		t.Fatalf("ArchiveAll protected_count=%v, want 2", resp.ProtectedCount)
	}
	if resp.CancelledWakeupCount == nil || *resp.CancelledWakeupCount != 0 {
		t.Fatalf("ArchiveAll cancelled_wakeup_count=%v, want 0", resp.CancelledWakeupCount)
	}

	// Second ArchiveAll finds 0 eligible sessions while still reporting the 2 protected ones.
	wEmpty := callChatBatchEndpoint(t, (*Handler).ArchiveAllChatSessions, h, owner, "/api/chat/sessions/archive-all", nil)
	if wEmpty.Code != http.StatusOK {
		t.Fatalf("second ArchiveAll status=%d body=%s", wEmpty.Code, wEmpty.Body.String())
	}
	emptyResp := decodeChatBatchResponse(t, wEmpty)
	if emptyResp.Count != 0 || len(emptyResp.IDs) != 0 || emptyResp.ProtectedCount == nil || *emptyResp.ProtectedCount != 2 || emptyResp.CancelledWakeupCount == nil || *emptyResp.CancelledWakeupCount != 0 {
		t.Fatalf("second ArchiveAll got %+v, want count=0 protected=2 cancelled_wakeups=0", emptyResp)
	}

	// Protected remain active.
	for _, protectedID := range []string{pinnedID, boundID} {
		var st string
		if err := testPool.QueryRow(ctx, `SELECT status FROM chat_session WHERE id = $1`, protectedID).Scan(&st); err != nil || st != "active" {
			t.Errorf("protected session %s status=%q err=%v, want active", protectedID, st, err)
		}
	}

	// Batch unarchive must restore unreadID with its original unread count > 0 intact.
	wUndo := callChatBatchEndpoint(t, (*Handler).BatchUnarchiveChatSessions, h, owner, "/api/chat/sessions/batch-unarchive", map[string]any{
		"session_ids": resp.IDs,
	})
	if wUndo.Code != http.StatusOK {
		t.Fatalf("BatchUnarchive status=%d body=%s", wUndo.Code, wUndo.Body.String())
	}
	var unreadCount int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM chat_message m
		JOIN chat_session cs ON cs.id = m.chat_session_id
		WHERE cs.id = $1 AND cs.status = 'active' AND m.role = 'assistant' AND m.created_at > cs.last_read_at
	`, unreadID).Scan(&unreadCount); err != nil {
		t.Fatal(err)
	}
	if unreadCount != 1 {
		t.Errorf("expected unread_count=1 restored after unarchive, got %d", unreadCount)
	}
}

func TestChatBatch_TaskTokenForbidden(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	h, _ := newChatBatchTestHandler(t)
	agentID := createHandlerTestAgent(t, "BatchTaskTokenForbidden", []byte("[]"))
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": handlerTestRuntimeID(t), "status": "running"})
	token := inboxTaskCredential(t, taskID, agentID, testWorkspaceID, testUserID)

	endpoints := []struct {
		name    string
		path    string
		body    any
		handler func(*Handler, http.ResponseWriter, *http.Request)
	}{
		{"mark-all-read", "/api/chat/sessions/mark-all-read", nil, (*Handler).MarkAllChatSessionsRead},
		{"archive-all", "/api/chat/sessions/archive-all", nil, (*Handler).ArchiveAllChatSessions},
		{"archive-all-read", "/api/chat/sessions/archive-all-read", nil, (*Handler).ArchiveAllReadChatSessions},
		{"batch-unarchive", "/api/chat/sessions/batch-unarchive", map[string]any{"session_ids": []string{taskID}}, (*Handler).BatchUnarchiveChatSessions},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			req := testutil.WithHeaders(
				testutil.JSONRequest(http.MethodPost, ep.path, ep.body),
				"Authorization", "Bearer "+token,
				"X-Workspace-ID", testWorkspaceID,
			)
			mw := middleware.Auth(h.Queries, nil, nil)(
				middleware.RequireWorkspaceMember(h.Queries)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ep.handler(h, w, r)
				})),
			)
			w := httptest.NewRecorder()
			mw.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s with task token: got status %d, want 403 (body=%s)", ep.name, w.Code, w.Body.String())
			}
		})
	}
}
