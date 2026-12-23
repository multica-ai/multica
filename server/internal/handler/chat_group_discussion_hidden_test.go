package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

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
