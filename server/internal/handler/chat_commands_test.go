package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func sendDirectChatJSON(t *testing.T, sessionID string, body map[string]any, wantStatus int) SendChatMessageResponse {
	t.Helper()
	req := withChatTestWorkspaceCtx(t, withURLParam(
		newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", body),
		"sessionId",
		sessionID,
	))
	var resp SendChatMessageResponse
	call := testutil.Call(t, testHandler.SendChatMessage, req).Want(wantStatus)
	if wantStatus >= 200 && wantStatus < 300 {
		call.JSON(&resp)
	}
	return resp
}

func claimDirectChatTask(t *testing.T, runtimeID, daemonID string) *struct {
	ID             string `json:"id"`
	ChatMessage    string `json:"chat_message"`
	PriorSessionID string `json:"prior_session_id"`
} {
	t.Helper()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, daemonID)
	req = withURLParam(req, "runtimeId", runtimeID)
	var wire struct {
		Task *struct {
			ID             string `json:"id"`
			ChatMessage    string `json:"chat_message"`
			PriorSessionID string `json:"prior_session_id"`
		} `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&wire)
	return wire.Task
}

func TestDirectChatCommands_HelpAndClear(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, ctx, "help and clear")

	// Seed a prior provider session pointer so we can verify /clear resets it.
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-old-1' WHERE id = $1`, sessionID)

	// 1. /help returns command output without creating messages or tasks.
	helpResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/help"}, http.StatusCreated)
	if helpResp.Command != "help" || !strings.Contains(helpResp.CommandOutput, "/compact") || !strings.Contains(helpResp.CommandOutput, "/issue") {
		t.Fatalf("unexpected /help response: %+v", helpResp)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1`, sessionID); n != 0 {
		t.Fatalf("/help should not persist chat_message rows, got %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID); n != 0 {
		t.Fatalf("/help should not enqueue tasks, got %d", n)
	}

	// 2. Bare /clear drops session_id, writes a context_reset divider, and keeps unread_count at 0.
	clearResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
	if clearResp.Command != "clear" || clearResp.MessageID == "" || clearResp.TaskID != "" {
		t.Fatalf("unexpected bare /clear response: %+v", clearResp)
	}
	sess, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if sess.SessionID.Valid {
		t.Fatalf("session_id = %q after /clear, want NULL", sess.SessionID.String)
	}

	// ListChatMessages must preserve message_kind="context_reset" (not downgrade to "message").
	listReq := withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/api/chat/sessions/"+sessionID+"/messages", nil), "sessionId", sessionID))
	var listResp []ChatMessageResponse
	testutil.Call(t, testHandler.ListChatMessages, listReq).Want(http.StatusOK).JSON(&listResp)
	if len(listResp) != 1 || listResp[0].MessageKind != protocol.ChatMessageKindContextReset {
		t.Fatalf("ListChatMessages = %+v, want single context_reset divider", listResp)
	}
	sessions, err := testHandler.Queries.ListChatSessionsByCreator(ctx, db.ListChatSessionsByCreatorParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		CreatorID:   parseUUID(testUserID),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if uuidToString(s.ID) == sessionID && s.UnreadCount != 0 {
			t.Fatalf("unread_count = %d after bare /clear, want 0", s.UnreadCount)
		}
	}

	// Simulate an in-flight turn completing right after /clear and re-writing session_id.
	// The next user turn MUST still get force_fresh_session=true because of the pending context_reset.
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-stale-race' WHERE id = $1`, sessionID)

	nextResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "fresh topic"}, http.StatusCreated)
	if nextResp.TaskID == "" {
		t.Fatalf("expected task after /clear, got %+v", nextResp)
	}
	var forceFresh bool
	if err := testPool.QueryRow(ctx, `SELECT force_fresh_session FROM agent_task_queue WHERE id = $1`, nextResp.TaskID).Scan(&forceFresh); err != nil {
		t.Fatal(err)
	}
	if !forceFresh {
		t.Fatalf("expected force_fresh_session=true on first turn after bare /clear")
	}
	claimed := claimDirectChatTask(t, runtimeID, daemonID)
	if claimed == nil || claimed.PriorSessionID != "" || claimed.ChatMessage != "fresh topic" {
		t.Fatalf("claimed task after /clear = %+v, want empty prior_session_id and content 'fresh topic'", claimed)
	}
}

func TestDirectChatCommands_ClearWithMessageAndNew(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, ctx, "clear msg and new")
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-before-clear' WHERE id = $1`, sessionID)

	// `/clear <msg>` strips `/clear `, inserts context_reset + user message, and forces fresh session.
	resp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear start over here"}, http.StatusCreated)
	if resp.Command != "clear" || resp.TaskID == "" {
		t.Fatalf("unexpected /clear <msg> response: %+v", resp)
	}
	claimed := claimDirectChatTask(t, runtimeID, daemonID)
	if claimed == nil || claimed.PriorSessionID != "" || claimed.ChatMessage != "start over here" {
		t.Fatalf("claimed /clear <msg> task = %+v, want fresh session with 'start over here'", claimed)
	}

	// Bare `/new` creates a new explicitly-created session without enqueuing a task.
	newBare := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/new"}, http.StatusCreated)
	if newBare.Command != "new" || newBare.NewSessionID == "" || newBare.NewSessionID == sessionID || newBare.TaskID != "" {
		t.Fatalf("unexpected bare /new response: %+v", newBare)
	}
	newSess, err := testHandler.Queries.GetChatSession(ctx, parseUUID(newBare.NewSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if !newSess.ExplicitlyCreatedAt.Valid {
		t.Fatalf("expected bare /new session to set explicitly_created_at")
	}

	// `/new <msg>` creates another session and enqueues the opening message on it.
	newWithMsg := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/new investigate slow query"}, http.StatusCreated)
	if newWithMsg.Command != "new" || newWithMsg.NewSessionID == "" || newWithMsg.TaskID == "" {
		t.Fatalf("unexpected /new <msg> response: %+v", newWithMsg)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND content = 'investigate slow query'`, newWithMsg.NewSessionID); n != 1 {
		t.Fatalf("expected opening message in new session, got count=%d", n)
	}
}

func TestDirectChatCommands_CompactAndPlan(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, ctx, "compact and plan")
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-long-1' WHERE id = $1`, sessionID)

	// 1. /compact wraps the prompt with compaction instructions.
	compactResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact auth decisions"}, http.StatusCreated)
	if compactResp.Command != "compact" || compactResp.TaskID == "" {
		t.Fatalf("unexpected /compact response: %+v", compactResp)
	}
	claimedCompact := claimDirectChatTask(t, runtimeID, daemonID)
	if claimedCompact == nil ||
		!strings.Contains(claimedCompact.ChatMessage, "[Conversation Compaction Request]") ||
		!strings.Contains(claimedCompact.ChatMessage, "auth decisions") {
		t.Fatalf("unexpected /compact claimed prompt: %+v", claimedCompact)
	}

	// Complete the /compact task with an assistant summary — CompleteTask must clear
	// session_id and drop a context_reset divider pointing to compactTask.ID.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, claimedCompact.ID)
	_, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(claimedCompact.ID), []byte(`{"output":"Summary: JWT auth uses RS256."}`), "prov-long-1", "", "", false, "", "")
	if err != nil {
		t.Fatalf("CompleteTask(/compact) failed: %v", err)
	}
	sessAfter, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if sessAfter.SessionID.Valid {
		t.Fatalf("session_id = %q after /compact completion, want NULL", sessAfter.SessionID.String)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'context_reset' AND task_id = $2`, sessionID, claimedCompact.ID); n != 1 {
		t.Fatalf("expected 1 post-compact context_reset divider, got %d", n)
	}

	// Next turn after /compact must start a fresh session AND carry the compacted summary!
	_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "Now implement refresh tokens"}, http.StatusCreated)
	claimedFollow := claimDirectChatTask(t, runtimeID, daemonID)
	if claimedFollow == nil ||
		claimedFollow.PriorSessionID != "" ||
		!strings.Contains(claimedFollow.ChatMessage, "[Compacted context from earlier in this conversation]") ||
		!strings.Contains(claimedFollow.ChatMessage, "Summary: JWT auth uses RS256.") ||
		!strings.Contains(claimedFollow.ChatMessage, "Now implement refresh tokens") {
		t.Fatalf("post-compact follow-up claim mismatch: %+v", claimedFollow)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, claimedFollow.ID)
	_, err = testHandler.TaskService.CompleteTask(ctx, parseUUID(claimedFollow.ID), []byte(`{"output":"Done"}`), "prov-fresh-2", "", "", false, "", "")
	if err != nil {
		t.Fatal(err)
	}

	// 2. /plan wraps the prompt with Plan Mode instructions.
	planResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/plan migrate oauth"}, http.StatusCreated)
	if planResp.Command != "plan" || planResp.TaskID == "" {
		t.Fatalf("unexpected /plan response: %+v", planResp)
	}
	claimedPlan := claimDirectChatTask(t, runtimeID, daemonID)
	if claimedPlan == nil ||
		!strings.Contains(claimedPlan.ChatMessage, "[Plan Mode]") ||
		!strings.Contains(claimedPlan.ChatMessage, "migrate oauth") {
		t.Fatalf("unexpected /plan claimed prompt: %+v", claimedPlan)
	}
}

func TestDirectChatCommands_IssueAndIdempotency(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, sessionID, _, _ := setupDirectChatSession(t, ctx, "chat issue command")

	// Bare /issue returns usage without creating an issue.
	usageResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/issue"}, http.StatusCreated)
	if usageResp.Command != "issue_usage" || usageResp.CreatedIssueID != "" {
		t.Fatalf("unexpected bare /issue response: %+v", usageResp)
	}

	// `/issue <title>\n<desc>` with submission_id creates one issue and replays cleanly on retry.
	subID := uuid.NewString()
	payload := map[string]any{
		"content":       "/issue Fix chat slash timeout\nRepro: slow network on reconnect.",
		"submission_id": subID,
	}
	created := sendDirectChatJSON(t, sessionID, payload, http.StatusCreated)
	if created.Command != "issue" || created.CreatedIssueID == "" || created.CreatedIssueIdentifier == "" {
		t.Fatalf("unexpected /issue response: %+v", created)
	}
	if !strings.Contains(created.CommandOutput, created.CreatedIssueIdentifier) {
		t.Fatalf("command_output missing identifier: %+v", created)
	}

	// Verify issue is assigned to the chat agent with status=todo and description preserved.
	iss, err := testHandler.Queries.GetIssue(ctx, parseUUID(created.CreatedIssueID))
	if err != nil {
		t.Fatal(err)
	}
	if iss.Title != "Fix chat slash timeout" || iss.Description.String != "Repro: slow network on reconnect." ||
		iss.Status != "todo" || uuidToString(iss.AssigneeID) != agentID {
		t.Fatalf("created issue mismatch: %+v", iss)
	}

	// Retrying with the same submission_id replays without creating a duplicate issue.
	replayed := sendDirectChatJSON(t, sessionID, payload, http.StatusCreated)
	if replayed.CreatedIssueID != created.CreatedIssueID {
		t.Fatalf("idempotent retry created different issue: %q vs %q", replayed.CreatedIssueID, created.CreatedIssueID)
	}

	// Confirmation message is persisted with message_kind="command_result".
	listReq := withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/api/chat/sessions/"+sessionID+"/messages", nil), "sessionId", sessionID))
	var listResp []ChatMessageResponse
	testutil.Call(t, testHandler.ListChatMessages, listReq).Want(http.StatusOK).JSON(&listResp)
	if len(listResp) != 1 || listResp[0].MessageKind != protocol.ChatMessageKindCommandResult {
		t.Fatalf("ListChatMessages = %+v, want command_result confirmation", listResp)
	}
}

func TestDirectChatCommands_BypassSteerSupplement(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sessionID, activeTaskID, _ := newChatSupplementFixture(t, true)
	resp := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "/plan split into phases"})
	if resp.Steered || !resp.Queued || resp.TaskID == activeTaskID {
		t.Fatalf("/plan must queue its own turn instead of steering: %+v", resp)
	}
	var ctxRaw []byte
	if err := testPool.QueryRow(context.Background(), `SELECT context FROM agent_task_queue WHERE id = $1`, resp.TaskID).Scan(&ctxRaw); err != nil {
		t.Fatal(err)
	}
	var meta struct {
		ChatCommand     string `json:"chat_command"`
		ChatCommandArgs string `json:"chat_command_args"`
	}
	if err := json.Unmarshal(ctxRaw, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ChatCommand != "plan" || meta.ChatCommandArgs != "split into phases" {
		t.Fatalf("expected chat_command=plan args='split into phases' in task context, got %+v", meta)
	}
}
