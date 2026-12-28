package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Chat-message tasks carry chat_session_id with a NULL issue_id (CreateChatTask
// hard-writes issue_id = NULL), so the session model override must resolve
// through the task's own chat_session_id. The issue-keyed lookup alone silently
// returned no override and every chat turn ran on the runtime default model.
func TestChatSessionModelForClaim(t *testing.T) {
	ctx := context.Background()
	h := *testHandler

	ownerID := dbfx.User(t, "Session model owner", "session-model-owner@example.test")
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "session model agent", runtimeID, testutil.Cols{"owner_id": ownerID})

	sessionID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"creator_id": ownerID,
		"model":      "agent2api/qwen-4-max",
	})
	chatTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"chat_session_id": sessionID,
	})

	issueID := dbfx.Issue(t, "session model issue", testutil.Cols{
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	dbfx.ChatSession(t, agentID, testutil.Cols{
		"issue_id": issueID,
		"model":    "agent2api/glm-5.3",
	})
	issueTaskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID})

	plainTaskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})

	bareSessionID := dbfx.ChatSession(t, agentID, testutil.Cols{"creator_id": ownerID})
	bareChatTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"chat_session_id": bareSessionID,
	})

	ws := testPGUUID(testWorkspaceID)
	cases := []struct {
		name      string
		taskID    string
		wantModel string
		wantOK    bool
	}{
		{"chat task resolves the override through chat_session_id", chatTaskID, "agent2api/qwen-4-max", true},
		{"issue task resolves the override through the issue", issueTaskID, "agent2api/glm-5.3", true},
		{"chat task on a session without a model has no override", bareChatTaskID, "", false},
		{"task bound to neither has no override", plainTaskID, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task, err := h.Queries.GetAgentTask(ctx, testPGUUID(tc.taskID))
			if err != nil {
				t.Fatalf("load task: %v", err)
			}
			model, ok := h.chatSessionModelForClaim(ctx, &task, ws)
			if ok != tc.wantOK || model != tc.wantModel {
				t.Fatalf("model = %q ok = %v; want model %q ok %v", model, ok, tc.wantModel, tc.wantOK)
			}
		})
	}
}

// Switching the session model must also cancel and re-enqueue an active
// chat-message task, not only issue tasks: the rerun has to keep the
// chat_session_id binding, which only CreateChatTask writes.
func TestRerunActiveChatTaskForModelSwitch(t *testing.T) {
	ctx := context.Background()
	h := *testHandler

	ownerID := dbfx.User(t, "Model rerun owner", "model-rerun-owner@example.test")
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "model rerun agent", runtimeID, testutil.Cols{"owner_id": ownerID})

	sessionID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"creator_id": ownerID,
		"model":      "agent2api/qwen-4-max",
	})
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":        runtimeID,
		"chat_session_id":   sessionID,
		"initiator_user_id": ownerID,
		"status":            "queued",
	})

	session, err := h.Queries.GetChatSession(ctx, testPGUUID(sessionID))
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if err := h.rerunActiveIssueTasksForChatSession(ctx, session); err != nil {
		t.Fatalf("rerun active tasks: %v", err)
	}

	// The cancelled original keeps its status; the re-enqueued task carries the
	// same chat_session_id so the next claim reads the switched model.
	var origStatus string
	var rerunSession *string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&origStatus)
	if origStatus != "cancelled" {
		t.Fatalf("original task status = %q, want cancelled", origStatus)
	}
	rerunCount := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1 AND id <> $2`, sessionID, taskID)
	if rerunCount != 1 {
		t.Fatalf("rerun task count = %d, want 1", rerunCount)
	}
	dbfx.QueryRow(t,
		`SELECT chat_session_id::text FROM agent_task_queue WHERE chat_session_id = $1 AND id <> $2`,
		sessionID, taskID,
	).Scan(&rerunSession)
	if rerunSession == nil || *rerunSession != sessionID {
		t.Fatalf("rerun task chat_session_id = %v, want %s", rerunSession, sessionID)
	}

	// The rerun is force-fresh so the switched model applies on the next claim.
	var forceFresh bool
	dbfx.QueryRow(t,
		`SELECT force_fresh_session FROM agent_task_queue WHERE chat_session_id = $1 AND id <> $2`,
		sessionID, taskID,
	).Scan(&forceFresh)
	if !forceFresh {
		t.Fatalf("rerun task force_fresh_session = false, want true")
	}
}
