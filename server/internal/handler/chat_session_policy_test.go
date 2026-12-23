package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/service"
)

func TestDirectChatFreshSessionControl(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	ctx := context.Background()
	send := func(t *testing.T, sessionID string, mode service.ChatSendMode) (taskID string, forceFresh bool) {
		t.Helper()
		sess, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID))
		if err != nil {
			t.Fatalf("load chat session: %v", err)
		}
		ag, err := testHandler.Queries.GetAgent(ctx, sess.AgentID)
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		res, err := testHandler.TaskService.SendDirectChatMessage(ctx, sess, ag, parseUUID(testUserID), "hello", nil, "member", parseUUID(testUserID), mode)
		if err != nil {
			t.Fatalf("SendDirectChatMessage: %v", err)
		}
		if err := testPool.QueryRow(ctx, `
			SELECT force_fresh_session FROM agent_task_queue WHERE id = $1
		`, uuidToString(res.Task.ID)).Scan(&forceFresh); err != nil {
			t.Fatalf("read task force_fresh_session: %v", err)
		}
		return uuidToString(res.Task.ID), forceFresh
	}

	t.Run("explicit fresh_session", func(t *testing.T) {
		agentID, sessionID, _, _ := setupDirectChatSession(t, ctx, "explicit fresh session")
		_ = agentID
		_, forceFresh := send(t, sessionID, service.ChatSendMode{FreshSession: true})
		if !forceFresh {
			t.Fatal("explicit fresh_session: force_fresh_session = false, want true")
		}
	})

	t.Run("agent session_policy fresh", func(t *testing.T) {
		agentID, sessionID, _, _ := setupDirectChatSession(t, ctx, "policy fresh session")
		dbfx.Exec(t, `UPDATE agent SET runtime_config = '{"session_policy":"fresh"}'::jsonb WHERE id = $1`, agentID)
		_, forceFresh := send(t, sessionID, service.ChatSendMode{})
		if !forceFresh {
			t.Fatalf("session_policy=%s: force_fresh_session = false, want true", agentconfig.SessionPolicyFresh)
		}
	})
}
