package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func cleanupCreatedIssues(t *testing.T, issueIDs ...string) {
	t.Helper()
	t.Cleanup(func() {
		cleanCtx := context.Background()
		for _, id := range issueIDs {
			if id == "" {
				continue
			}
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM agent_task_queue WHERE issue_id = $1`, id)
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM issue WHERE id = $1`, id)
		}
	})
}

func cleanupCreatedChatSessions(t *testing.T, sessionIDs ...string) {
	t.Helper()
	t.Cleanup(func() {
		cleanCtx := context.Background()
		for _, id := range sessionIDs {
			if id == "" {
				continue
			}
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM chat_task_supplement WHERE chat_session_id = $1`, id)
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, id)
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM chat_session WHERE id = $1`, id)
		}
	})
}

func sendDirectChatJSON(t *testing.T, sessionID string, body map[string]any, wantStatus int) SendChatMessageResponse {
	t.Helper()
	payload := make(map[string]any, len(body)+1)
	for k, v := range body {
		payload[k] = v
	}
	if _, hasFlag := payload["supports_control_commands"]; !hasFlag {
		payload["supports_control_commands"] = true
	}
	req := withChatTestWorkspaceCtx(t, withURLParam(
		newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", payload),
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

type claimedDirectChatTask struct {
	ID             string `json:"id"`
	ChatMessage    string `json:"chat_message"`
	PriorSessionID string `json:"prior_session_id"`
}

func claimDirectChatTask(t *testing.T, runtimeID, daemonID string) *claimedDirectChatTask {
	t.Helper()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, daemonID)
	req = withURLParam(req, "runtimeId", runtimeID)
	var wire struct {
		Task *claimedDirectChatTask `json:"task"`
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
	// The next user turn belongs to the new context_reset_id epoch, so claiming it
	// ignores the un-scoped chat_session pointer and starts with an empty prior_session_id.
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-stale-race' WHERE id = $1`, sessionID)

	nextResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "fresh topic"}, http.StatusCreated)
	if nextResp.TaskID == "" {
		t.Fatalf("expected task after /clear, got %+v", nextResp)
	}
	var resetEpochID string
	if err := testPool.QueryRow(ctx, `SELECT COALESCE(context->>'context_reset_id', '') FROM agent_task_queue WHERE id = $1`, nextResp.TaskID).Scan(&resetEpochID); err != nil {
		t.Fatal(err)
	}
	if resetEpochID != clearResp.MessageID {
		t.Fatalf("context_reset_id = %q, want %q", resetEpochID, clearResp.MessageID)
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

	// Bare `/new` creates a new explicitly-created session without enqueuing a task,
	// and includes inline new_session metadata so clients can seed cache before switching.
	newBare := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/new"}, http.StatusCreated)
	cleanupCreatedChatSessions(t, newBare.NewSessionID)
	if newBare.Command != "new" || newBare.NewSessionID == "" || newBare.NewSessionID == sessionID || newBare.TaskID != "" {
		t.Fatalf("unexpected bare /new response: %+v", newBare)
	}
	if newBare.NewSession == nil || newBare.NewSession.ID != newBare.NewSessionID {
		t.Fatalf("expected inline new_session matching NewSessionID, got %+v", newBare.NewSession)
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
	cleanupCreatedChatSessions(t, newWithMsg.NewSessionID)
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
	cleanupCreatedIssues(t, created.CreatedIssueID)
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
	resp := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "/plan split into phases", "supports_control_commands": true})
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

func TestDirectChatCommands_LegacyClientWithoutCapability(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	_, sessionID, _, _ := setupDirectChatSession(t, ctx, "legacy client compat")

	// Older clients do not send supports_control_commands and require non-empty
	// message_id, task_id, and created_at on every 201 response.
	for _, content := range []string{"/help", "/clear", "/new", "/issue Legacy title"} {
		resp := sendDirectChatJSON(t, sessionID, map[string]any{
			"content":                   content,
			"supports_control_commands": false,
		}, http.StatusCreated)
		if resp.Command != "" {
			t.Fatalf("legacy client %q unexpectedly got command=%q", content, resp.Command)
		}
		if resp.MessageID == "" || resp.TaskID == "" || resp.CreatedAt == "" {
			t.Fatalf("legacy client %q missing required fields: %+v", content, resp)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND title = 'Legacy title'`, testWorkspaceID); n != 0 {
		t.Fatalf("legacy client /issue must not create issue, got %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'context_reset'`, sessionID); n != 0 {
		t.Fatalf("legacy client /clear must not insert context_reset, got %d", n)
	}
}

func TestDirectChatCommands_IssuePrivateProjectFailClosed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, sessionID, _, _ := setupDirectChatSession(t, ctx, "private project issue gate")

	// Create a private project owned by another user and add testUserID as member.
	otherUserID := dbfx.User(t, "Proj Owner", "proj-owner-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, otherUserID, "member")
	// Set the agent owner to otherUserID and allow workspace invocation so we
	// can independently test caller vs agent-owner private-project revocation.
	dbfx.Exec(t, `UPDATE agent SET owner_id = $1, visibility = 'workspace', permission_mode = 'public_to' WHERE id = $2`, otherUserID, agentID)
	dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2) ON CONFLICT DO NOTHING`, agentID, testWorkspaceID)

	var privProjID string
	err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title, visibility, status, priority, lead_id)
		VALUES ($1, $2, 'private', 'planned', 'medium', $3)
		RETURNING id::text
	`, testWorkspaceID, "Secret Proj "+uuid.NewString()[:8], otherUserID).Scan(&privProjID)
	if err != nil {
		t.Fatalf("insert private project: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx := context.Background()
		_, _ = testPool.Exec(cleanCtx, `DELETE FROM agent_task_queue WHERE issue_id IN (SELECT id FROM issue WHERE project_id = $1)`, privProjID)
		_, _ = testPool.Exec(cleanCtx, `DELETE FROM issue WHERE project_id = $1`, privProjID)
		_, _ = testPool.Exec(cleanCtx, `DELETE FROM project_member WHERE project_id = $1`, privProjID)
		_, _ = testPool.Exec(cleanCtx, `DELETE FROM project WHERE id = $1`, privProjID)
	})
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id) VALUES ($1, $2, $3)`, privProjID, testWorkspaceID, otherUserID)
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id) VALUES ($1, $2, $3)`, privProjID, testWorkspaceID, testUserID)
	dbfx.Exec(t, `UPDATE chat_session SET project_id = $1 WHERE id = $2`, privProjID, sessionID)

	// 1. Both caller and agent owner are members -> succeeds inside private project.
	okTitle := "Private issue ok " + uuid.NewString()[:8]
	okResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/issue " + okTitle}, http.StatusCreated)
	iss, err := testHandler.Queries.GetIssue(ctx, parseUUID(okResp.CreatedIssueID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(iss.ProjectID) != privProjID {
		t.Fatalf("issue project_id = %q, want %q", uuidToString(iss.ProjectID), privProjID)
	}

	// 2. Remove caller from private project -> must 404 and NEVER create an unscoped public issue!
	dbfx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, privProjID, testUserID)
	revokedTitle := "Must not leak caller " + uuid.NewString()[:8]
	sendDirectChatJSON(t, sessionID, map[string]any{"content": "/issue " + revokedTitle}, http.StatusNotFound)
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND title = $2`, testWorkspaceID, revokedTitle); n != 0 {
		t.Fatalf("revoked caller created %d public issue(s), want 0", n)
	}

	// 3. Re-add caller, remove agent owner -> must 403 and NEVER create a public issue!
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id) VALUES ($1, $2, $3)`, privProjID, testWorkspaceID, testUserID)
	dbfx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, privProjID, otherUserID)
	agentRevokedTitle := "Must not leak agent " + uuid.NewString()[:8]
	sendDirectChatJSON(t, sessionID, map[string]any{"content": "/issue " + agentRevokedTitle}, http.StatusForbidden)
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND title = $2`, testWorkspaceID, agentRevokedTitle); n != 0 {
		t.Fatalf("revoked agent owner created %d public issue(s), want 0", n)
	}
}

func TestDirectChatCommands_CompactQueuedAndClearOrdering(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Case A: Queued follow-up sent BEFORE /compact completes must claim fresh WITH compacted summary.
	t.Run("queued follow-up before compact completes", func(t *testing.T) {
		_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, ctx, "compact queued ordering")
		dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-old-a' WHERE id = $1`, sessionID)

		_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact keep schema details"}, http.StatusCreated)
		claimedCompact := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedCompact == nil {
			t.Fatal("expected compact task to be claimed")
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, claimedCompact.ID)

		// Queue follow-up BEFORE /compact finishes.
		followResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "apply migration now"}, http.StatusCreated)
		if !followResp.Queued || followResp.TaskID == "" {
			t.Fatalf("expected follow-up to be queued, got %+v", followResp)
		}

		// Now complete /compact with a summary.
		_, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(claimedCompact.ID), []byte(`{"output":"Summary A: schema v42 ready."}`), "prov-old-a", "", "", false, "", "")
		if err != nil {
			t.Fatalf("CompleteTask(/compact): %v", err)
		}

		// Claim the previously queued follow-up — MUST have empty prior_session_id AND Summary A!
		claimedFollow := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedFollow == nil || claimedFollow.ID != followResp.TaskID {
			t.Fatalf("expected queued follow-up %s, got %+v", followResp.TaskID, claimedFollow)
		}
		if claimedFollow.PriorSessionID != "" {
			t.Fatalf("queued follow-up after /compact got stale prior_session_id=%q, want empty", claimedFollow.PriorSessionID)
		}
		if !strings.Contains(claimedFollow.ChatMessage, "Summary A: schema v42 ready.") ||
			!strings.Contains(claimedFollow.ChatMessage, "apply migration now") {
			t.Fatalf("queued follow-up missing compacted summary: %q", claimedFollow.ChatMessage)
		}

		// Finish follow-up establishing a fresh session, then send a 3rd turn — must NOT re-inject Summary A.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, claimedFollow.ID)
		_, err = testHandler.TaskService.CompleteTask(ctx, parseUUID(claimedFollow.ID), []byte(`{"output":"Applied."}`), "prov-new-a2", "", "", false, "", "")
		if err != nil {
			t.Fatal(err)
		}
		_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "next step"}, http.StatusCreated)
		claimedThird := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedThird == nil || strings.Contains(claimedThird.ChatMessage, "Summary A: schema v42 ready.") {
			t.Fatalf("3rd turn must not duplicate compacted summary: %+v", claimedThird)
		}
	})

	// Case B: /clear sent WHILE /compact is running invalidates the in-flight summary.
	t.Run("clear during in-flight compact invalidates summary", func(t *testing.T) {
		_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, ctx, "compact clear race")
		dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-old-b' WHERE id = $1`, sessionID)

		_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
		claimedCompact := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedCompact == nil {
			t.Fatal("expected compact task to be claimed")
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, claimedCompact.ID)

		// User invokes bare /clear while /compact is still in flight.
		_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)

		// In-flight /compact completes later with a stale summary.
		_, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(claimedCompact.ID), []byte(`{"output":"Stale Summary B should not leak."}`), "prov-old-b", "", "", false, "", "")
		if err != nil {
			t.Fatalf("CompleteTask(/compact): %v", err)
		}

		// Next turn after /clear must start fresh with NO stale summary!
		_ = sendDirectChatJSON(t, sessionID, map[string]any{"content": "brand new topic"}, http.StatusCreated)
		claimedAfterClear := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedAfterClear == nil {
			t.Fatal("expected turn after /clear")
		}
		if claimedAfterClear.PriorSessionID != "" {
			t.Fatalf("turn after /clear got prior_session_id=%q, want empty", claimedAfterClear.PriorSessionID)
		}
		if strings.Contains(claimedAfterClear.ChatMessage, "Stale Summary B") {
			t.Fatalf("turn after /clear received invalidated compact summary: %q", claimedAfterClear.ChatMessage)
		}
		if claimedAfterClear.ChatMessage != "brand new topic" {
			t.Fatalf("turn after /clear chat_message = %q, want 'brand new topic'", claimedAfterClear.ChatMessage)
		}
	})
}

func TestDirectChatCommands_ConcurrentSubmissionIdempotency(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	const workers = 4

	runConcurrent := func(t *testing.T, sessionID string, body map[string]any) []SendChatMessageResponse {
		t.Helper()
		start := make(chan struct{})
		results := make([]SendChatMessageResponse, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx] = sendDirectChatJSON(t, sessionID, body, http.StatusCreated)
			}(i)
		}
		close(start)
		wg.Wait()
		return results
	}

	t.Run("plan", func(t *testing.T) {
		_, sessionID, _, _ := setupDirectChatSession(t, ctx, "concurrent plan")
		subID := uuid.NewString()
		res := runConcurrent(t, sessionID, map[string]any{"content": "/plan audit cache", "submission_id": subID})
		for i := 1; i < workers; i++ {
			if res[i].TaskID == "" || res[i].TaskID != res[0].TaskID {
				t.Fatalf("worker %d TaskID=%q != %q", i, res[i].TaskID, res[0].TaskID)
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID); n != 1 {
			t.Fatalf("concurrent /plan created %d tasks, want 1", n)
		}
	})

	t.Run("bare clear", func(t *testing.T) {
		_, sessionID, _, _ := setupDirectChatSession(t, ctx, "concurrent clear")
		subID := uuid.NewString()
		res := runConcurrent(t, sessionID, map[string]any{"content": "/clear", "submission_id": subID})
		for i := 1; i < workers; i++ {
			if res[i].MessageID == "" || res[i].MessageID != res[0].MessageID {
				t.Fatalf("worker %d MessageID=%q != %q", i, res[i].MessageID, res[0].MessageID)
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'context_reset'`, sessionID); n != 1 {
			t.Fatalf("concurrent /clear created %d context_reset dividers, want 1", n)
		}
	})

	t.Run("bare new", func(t *testing.T) {
		agentID, sessionID, _, _ := setupDirectChatSession(t, ctx, "concurrent new")
		before := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE agent_id = $1`, agentID)
		subID := uuid.NewString()
		res := runConcurrent(t, sessionID, map[string]any{"content": "/new", "submission_id": subID})
		for _, r := range res {
			cleanupCreatedChatSessions(t, r.NewSessionID)
		}
		for i := 1; i < workers; i++ {
			if res[i].NewSessionID == "" || res[i].NewSessionID != res[0].NewSessionID {
				t.Fatalf("worker %d NewSessionID=%q != %q", i, res[i].NewSessionID, res[0].NewSessionID)
			}
		}
		after := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE agent_id = $1`, agentID)
		if after-before != 1 {
			t.Fatalf("concurrent /new created %d sessions, want 1", after-before)
		}
	})

	t.Run("issue", func(t *testing.T) {
		_, sessionID, _, _ := setupDirectChatSession(t, ctx, "concurrent issue")
		subID := uuid.NewString()
		title := "Concurrent issue " + uuid.NewString()[:8]
		res := runConcurrent(t, sessionID, map[string]any{"content": "/issue " + title, "submission_id": subID})
		for _, r := range res {
			cleanupCreatedIssues(t, r.CreatedIssueID)
		}
		for i := 1; i < workers; i++ {
			if res[i].CreatedIssueID == "" || res[i].CreatedIssueID != res[0].CreatedIssueID {
				t.Fatalf("worker %d CreatedIssueID=%q != %q", i, res[i].CreatedIssueID, res[0].CreatedIssueID)
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND title = $2`, testWorkspaceID, title); n != 1 {
			t.Fatalf("concurrent /issue created %d issues, want 1", n)
		}
	})
}

func TestDirectChatCommands_NoSteerAfterClear(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	assertPendingCanSupplement := func(t *testing.T, sessionID string, want bool) {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("GET", "/api/chat/sessions/"+sessionID+"/pending-task", nil),
			"sessionId",
			sessionID,
		))
		var pending PendingChatTaskResponse
		testutil.Call(t, testHandler.GetPendingChatTask, req).Want(http.StatusOK).JSON(&pending)
		if pending.CanSupplement != want {
			t.Fatalf("pending can_supplement = %v, want %v (pending=%+v)", pending.CanSupplement, want, pending)
		}
	}

	t.Run("clear with message then follow-up does not steer pre-clear task", func(t *testing.T) {
		sessionID, activeTaskID, _ := newChatSupplementFixture(t, true)
		assertPendingCanSupplement(t, sessionID, true)

		first := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "/clear fresh topic",
		}, http.StatusCreated)
		if first.Steered || !first.Queued || first.TaskID == activeTaskID {
			t.Fatalf("/clear <msg> must queue fresh task, got %+v", first)
		}
		assertPendingCanSupplement(t, sessionID, false)

		// Second plain message while old task is still running MUST queue instead of steering back into activeTaskID.
		second := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "second message after clear",
		}, http.StatusCreated)
		if second.Steered || !second.Queued || second.TaskID == activeTaskID {
			t.Fatalf("second message after /clear <msg> steered back into pre-clear task %s: %+v", activeTaskID, second)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_task_supplement WHERE task_id = $1`, activeTaskID); n != 0 {
			t.Fatalf("pre-clear task received %d supplement(s), want 0", n)
		}
	})

	t.Run("bare clear then two follow-ups do not steer pre-clear task", func(t *testing.T) {
		sessionID, activeTaskID, _ := newChatSupplementFixture(t, true)
		assertPendingCanSupplement(t, sessionID, true)

		cleared := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "/clear",
		}, http.StatusCreated)
		if cleared.Command != "clear" || cleared.TaskID != "" {
			t.Fatalf("unexpected bare /clear response: %+v", cleared)
		}
		assertPendingCanSupplement(t, sessionID, false)

		first := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "first after bare clear",
		}, http.StatusCreated)
		if first.Steered || !first.Queued || first.TaskID == activeTaskID {
			t.Fatalf("first message after bare /clear must queue, got %+v", first)
		}

		second := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "second after bare clear",
		}, http.StatusCreated)
		if second.Steered || !second.Queued || second.TaskID == activeTaskID {
			t.Fatalf("second message after bare /clear steered back into pre-clear task %s: %+v", activeTaskID, second)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_task_supplement WHERE task_id = $1`, activeTaskID); n != 0 {
			t.Fatalf("pre-clear task received %d supplement(s), want 0", n)
		}
	})
}

// boundedPoolBarrierTxStarter forces `target` concurrent Begin calls to hold
// transactions simultaneously before any continues, deterministically
// exhausting a `MaxConns = target` pool if any handler borrows a second conn.
type boundedPoolBarrierTxStarter struct {
	pool    *pgxpool.Pool
	mu      sync.Mutex
	waiting int
	target  int
	release chan struct{}
}

func (b *boundedPoolBarrierTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.waiting++
	waiting := b.waiting
	ch := b.release
	if waiting == b.target {
		close(ch)
	}
	b.mu.Unlock()
	if waiting < b.target {
		select {
		case <-ch:
		case <-ctx.Done():
			_ = tx.Rollback(context.Background())
			return nil, ctx.Err()
		}
	}
	return tx, nil
}

func TestDirectChatCommands_IssueBoundedPoolConcurrency(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := t.Context()

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	// Strictly cap the pool at 4 connections and synchronize all 4 Begin calls
	// at a barrier: if `/issue` held an outer tx while acquiring a second
	// connection for lookup/IssueService.Create, all 4 connections are held
	// simultaneously and the test blocks deterministically (caught by go test -timeout).
	const workers = 4
	cfg.MaxConns = workers
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("create bounded pool: %v", err)
	}
	defer pool.Close()

	barrier := &boundedPoolBarrierTxStarter{
		pool:    pool,
		target:  workers,
		release: make(chan struct{}),
	}
	boundedQueries := db.New(pool)
	boundedHandler := New(
		boundedQueries,
		barrier,
		testHandler.Hub,
		testHandler.Bus,
		service.NewEmailService(),
		nil,
		nil,
		analytics.NoopClient{},
		Config{AllowSignup: true},
	)

	// Pass context.Background() (not t.Context()) into fixture setup because
	// t.Context() is already cancelled before t.Cleanup callbacks execute.
	_, sessionID, _, _ := setupDirectChatSession(t, context.Background(), "bounded pool /issue")

	start := make(chan struct{})
	results := make([]SendChatMessageResponse, workers)
	var wg sync.WaitGroup
	prefix := "BoundedPool-" + uuid.NewString()[:8]
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			body := map[string]any{
				"content":                   "/issue " + prefix + "-" + string(rune('A'+idx)),
				"submission_id":             uuid.NewString(),
				"supports_control_commands": true,
			}
			req := withChatTestWorkspaceCtx(t, withURLParam(
				newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", body).WithContext(ctx),
				"sessionId",
				sessionID,
			))
			var resp SendChatMessageResponse
			testutil.Call(t, boundedHandler.SendChatMessage, req).Want(http.StatusCreated).JSON(&resp)
			results[idx] = resp
		}(i)
	}
	close(start)
	wg.Wait()

	seen := map[string]bool{}
	createdIDs := make([]string, 0, workers)
	for i, r := range results {
		if r.CreatedIssueID == "" {
			t.Fatalf("worker %d returned empty CreatedIssueID: %+v", i, r)
		}
		seen[r.CreatedIssueID] = true
		createdIDs = append(createdIDs, r.CreatedIssueID)
	}
	cleanupCreatedIssues(t, createdIDs...)
	if len(seen) != workers {
		t.Fatalf("got %d distinct issues across %d distinct submission_ids, want %d", len(seen), workers, workers)
	}
}

func TestDirectChatCommands_RetryDoesNotBypassClear(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	assertPendingCanSupplement := func(t *testing.T, sessionID string, want bool) {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("GET", "/api/chat/sessions/"+sessionID+"/pending-task", nil),
			"sessionId",
			sessionID,
		))
		var pending PendingChatTaskResponse
		testutil.Call(t, testHandler.GetPendingChatTask, req).Want(http.StatusOK).JSON(&pending)
		if pending.CanSupplement != want {
			t.Fatalf("pending can_supplement = %v, want %v (pending=%+v)", pending.CanSupplement, want, pending)
		}
	}

	t.Run("plain task auto-retry after bare clear neither accepts steering nor revives prior session", func(t *testing.T) {
		_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, context.Background(), "plain retry after clear")
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, runtimeID)
		dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-pre-clear', runtime_id = $2 WHERE id = $1`, sessionID, runtimeID)

		initial := sendDirectChatJSON(t, sessionID, map[string]any{"content": "initial work"}, http.StatusCreated)
		claimedInitial := claimDirectChatTask(t, runtimeID, daemonID)
		if claimedInitial == nil || claimedInitial.ID != initial.TaskID {
			t.Fatalf("claimed initial = %+v, want %s", claimedInitial, initial.TaskID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(initial.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("StartTask initial: %v", err)
		}
		assertPendingCanSupplement(t, sessionID, true)

		// User runs bare /clear while the old turn is running.
		cleared := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		if cleared.Command != "clear" {
			t.Fatalf("unexpected bare /clear response: %+v", cleared)
		}
		assertPendingCanSupplement(t, sessionID, false)

		// Old turn fails with a retryable network error -> creates an auto-retry clone
		// whose created_at is AFTER the /clear divider, inheriting chat_input_task_id = initial.TaskID.
		if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(initial.TaskID), "connection reset", "prov-pre-clear", "/work", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask: %v", err)
		}
		var retryID string
		if err := testPool.QueryRow(ctx, `SELECT id::text FROM agent_task_queue WHERE parent_task_id = $1`, initial.TaskID).Scan(&retryID); err != nil {
			t.Fatalf("find retry child: %v", err)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', fire_at = NULL WHERE id = $1`, retryID)
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(retryID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("StartTask retry: %v", err)
		}

		// During the retry: can_supplement MUST remain false and a plain send MUST queue (not steer into retry).
		assertPendingCanSupplement(t, sessionID, false)
		afterClear := sendDirectChatJSON(t, sessionID, map[string]any{
			"steer":   true,
			"content": "fresh topic after clear during retry",
		}, http.StatusCreated)
		if afterClear.Steered || !afterClear.Queued || afterClear.TaskID == retryID {
			t.Fatalf("post-clear message steered into old task retry %s: %+v", retryID, afterClear)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_task_supplement WHERE task_id = $1`, retryID); n != 0 {
			t.Fatalf("retry task received %d supplement(s), want 0", n)
		}

		// Finish the old retry reporting its pre-clear provider session.
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(retryID), []byte(`{"output":"old retry reply"}`), "prov-pre-clear", "/work", "", false, "", ""); err != nil {
			t.Fatalf("CompleteTask retry: %v", err)
		}

		// Next turn (queued after /clear) MUST start fresh with empty prior_session_id.
		claimed := claimDirectChatTask(t, runtimeID, daemonID)
		if claimed == nil || claimed.ID != afterClear.TaskID {
			t.Fatalf("claimed task = %+v, want %s", claimed, afterClear.TaskID)
		}
		if claimed.PriorSessionID != "" {
			t.Fatalf("post-clear turn resumed stale prior_session_id = %q after old retry finished", claimed.PriorSessionID)
		}
	})

	t.Run("compact auto-retry after bare clear neither duplicates divider nor re-injects summary", func(t *testing.T) {
		_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, context.Background(), "compact retry after clear")
		dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-before-compact', runtime_id = $2 WHERE id = $1`, sessionID, runtimeID)

		compactResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact focus on auth"}, http.StatusCreated)
		compactClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if compactClaim == nil || compactClaim.ID != compactResp.TaskID {
			t.Fatalf("claimed = %+v, want compact task %s", compactClaim, compactResp.TaskID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactResp.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("StartTask compact: %v", err)
		}

		// User explicitly runs bare /clear while /compact is running.
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)

		// /compact fails with a network error -> auto-retries with a newer created_at.
		if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(compactResp.TaskID), "connection reset", "prov-before-compact", "/work", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("FailTask compact: %v", err)
		}
		var retryID string
		if err := testPool.QueryRow(ctx, `SELECT id::text FROM agent_task_queue WHERE parent_task_id = $1`, compactResp.TaskID).Scan(&retryID); err != nil {
			t.Fatalf("find compact retry child: %v", err)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', fire_at = NULL WHERE id = $1`, retryID)
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(retryID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("StartTask compact retry: %v", err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(retryID), []byte(`{"output":"STALE_PRE_CLEAR_SUMMARY"}`), "prov-before-compact", "/work", "", false, "", ""); err != nil {
			t.Fatalf("CompleteTask compact retry: %v", err)
		}

		// Must NOT have inserted a second context_reset divider.
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'context_reset'`, sessionID); n != 1 {
			t.Fatalf("got %d context_reset dividers after compact retry completed post-/clear, want 1", n)
		}

		// Follow-up sent after retry completes must start clean with NO stale summary and NO prior_session_id.
		nextResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "brand new question"}, http.StatusCreated)
		nextClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if nextClaim == nil || nextClaim.ID != nextResp.TaskID {
			t.Fatalf("claimed = %+v, want %s", nextClaim, nextResp.TaskID)
		}
		if nextClaim.PriorSessionID != "" {
			t.Fatalf("post-clear turn got prior_session_id=%q, want empty", nextClaim.PriorSessionID)
		}
		if strings.Contains(nextClaim.ChatMessage, "STALE_PRE_CLEAR_SUMMARY") {
			t.Fatalf("post-clear turn leaked stale summary from retried /compact: %q", nextClaim.ChatMessage)
		}
	})
}

func TestDirectChatCommands_CompactPromotedTurnAllowsSteering(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	_, sessionID, runtimeID, daemonID := setupDirectChatSession(t, context.Background(), "compact promoted steer")
	dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, runtimeID)
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'prov-old', runtime_id = $2 WHERE id = $1`, sessionID, runtimeID)

	assertPendingCanSupplement := func(t *testing.T, want bool) {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("GET", "/api/chat/sessions/"+sessionID+"/pending-task", nil),
			"sessionId",
			sessionID,
		))
		var pending PendingChatTaskResponse
		testutil.Call(t, testHandler.GetPendingChatTask, req).Want(http.StatusOK).JSON(&pending)
		if pending.CanSupplement != want {
			t.Fatalf("pending can_supplement = %v, want %v (%+v)", pending.CanSupplement, want, pending)
		}
	}

	// 1. Start running /compact.
	compactResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
	compactClaim := claimDirectChatTask(t, runtimeID, daemonID)
	if compactClaim == nil || compactClaim.ID != compactResp.TaskID {
		t.Fatalf("claimed = %+v, want compact task %s", compactClaim, compactResp.TaskID)
	}
	if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactResp.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
		t.Fatalf("StartTask compact: %v", err)
	}
	assertPendingCanSupplement(t, false)

	// 2. Queue TWO normal follow-ups (A and B) BEFORE /compact finishes.
	queuedA := sendDirectChatJSON(t, sessionID, map[string]any{
		"steer":   true,
		"content": "queued turn A after compact",
	}, http.StatusCreated)
	if queuedA.Steered || !queuedA.Queued {
		t.Fatalf("follow-up A while /compact runs must queue, got %+v", queuedA)
	}
	queuedB := sendDirectChatJSON(t, sessionID, map[string]any{
		"steer":   true,
		"content": "queued turn B after compact",
	}, http.StatusCreated)
	if queuedB.Steered || !queuedB.Queued {
		t.Fatalf("follow-up B while /compact runs must queue, got %+v", queuedB)
	}

	// 3. Complete /compact -> inserts context_reset divider and moves BOTH A and B into the new epoch.
	if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactResp.TaskID), []byte(`{"output":"COMPACTED_SUMMARY_BODY"}`), "prov-old", "/work", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask compact: %v", err)
	}

	// 4. Claim & start A -> fresh session with compacted summary, steering allowed.
	claimA := claimDirectChatTask(t, runtimeID, daemonID)
	if claimA == nil || claimA.ID != queuedA.TaskID {
		t.Fatalf("claimed = %+v, want A %s", claimA, queuedA.TaskID)
	}
	if claimA.PriorSessionID != "" || !strings.Contains(claimA.ChatMessage, "COMPACTED_SUMMARY_BODY") {
		t.Fatalf("turn A must start fresh with compacted summary, got %+v", claimA)
	}
	if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(claimA.ID), service.TaskStartCapabilities{Supplement: true}); err != nil {
		t.Fatalf("StartTask A: %v", err)
	}
	assertPendingCanSupplement(t, true)
	steeredA := sendDirectChatJSON(t, sessionID, map[string]any{
		"steer":   true,
		"content": "steer into A",
	}, http.StatusCreated)
	if !steeredA.Steered || steeredA.Queued || steeredA.TaskID != claimA.ID {
		t.Fatalf("follow-up while A runs did not steer: got %+v (want task %s)", steeredA, claimA.ID)
	}
	// Mark A's supplement delivered (as the daemon acks before completing A) so
	// CompleteTask does not requeue the supplement ahead of B.
	dbfx.Exec(t, `UPDATE chat_task_supplement SET status = 'delivered' WHERE task_id = $1`, claimA.ID)

	// Complete A establishing a fresh provider session S_new in the post-compact epoch.
	if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(claimA.ID), []byte(`{"output":"A done"}`), "prov-post-compact-new", "/work", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask A: %v", err)
	}

	// 5. Claim & start B -> resumes S_new (no duplicate summary) AND steering MUST be allowed.
	claimB := claimDirectChatTask(t, runtimeID, daemonID)
	if claimB == nil || claimB.ID != queuedB.TaskID {
		t.Fatalf("claimed = %+v, want B %s", claimB, queuedB.TaskID)
	}
	if claimB.PriorSessionID != "prov-post-compact-new" {
		t.Fatalf("turn B prior_session_id = %q, want prov-post-compact-new", claimB.PriorSessionID)
	}
	if strings.Contains(claimB.ChatMessage, "COMPACTED_SUMMARY_BODY") {
		t.Fatalf("turn B must not re-inject compacted summary when resuming S_new: %q", claimB.ChatMessage)
	}
	if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(claimB.ID), service.TaskStartCapabilities{Supplement: true}); err != nil {
		t.Fatalf("StartTask B: %v", err)
	}
	assertPendingCanSupplement(t, true)
	steeredB := sendDirectChatJSON(t, sessionID, map[string]any{
		"steer":   true,
		"content": "steer into B",
	}, http.StatusCreated)
	if !steeredB.Steered || steeredB.Queued || steeredB.TaskID != claimB.ID {
		t.Fatalf("follow-up while second compact-queued turn B runs did not steer: got %+v (want task %s)", steeredB, claimB.ID)
	}
}

func TestDirectChatCommands_ResetEpochAcrossRetriesAndQueueChanges(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	// Helper: finish one initial turn that records provider session S on both
	// chat_session and agent_task_queue so fallback history contains S.
	seedPriorSessionS := func(t *testing.T, label string) (sessionID, runtimeID, daemonID string) {
		t.Helper()
		_, sessionID, runtimeID, daemonID = setupDirectChatSession(t, context.Background(), label)
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, runtimeID)
		first := sendDirectChatJSON(t, sessionID, map[string]any{"content": "initial turn"}, http.StatusCreated)
		claimed := claimDirectChatTask(t, runtimeID, daemonID)
		if claimed == nil || claimed.ID != first.TaskID {
			t.Fatalf("claim initial: got %+v, want %s", claimed, first.TaskID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(first.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("start initial: %v", err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(first.TaskID), []byte(`{"output":"initial reply"}`), "prov-session-S", "/work", "", false, "", ""); err != nil {
			t.Fatalf("complete initial: %v", err)
		}
		return sessionID, runtimeID, daemonID
	}

	failAndClaimRetry := func(t *testing.T, taskID, runtimeID, daemonID, partialSessionID string) *claimedDirectChatTask {
		t.Helper()
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(taskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatalf("start task %s: %v", taskID, err)
		}
		if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(taskID), "connection reset", partialSessionID, "/work", "", "agent_error.provider_network", false, "", ""); err != nil {
			t.Fatalf("fail task %s: %v", taskID, err)
		}
		var retryID string
		if err := testPool.QueryRow(ctx, `SELECT id::text FROM agent_task_queue WHERE parent_task_id = $1`, taskID).Scan(&retryID); err != nil {
			t.Fatalf("find retry of %s: %v", taskID, err)
		}
		// Make deferred retry immediately claimable through the real ClaimTaskByRuntime path.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'queued', fire_at = NULL WHERE id = $1`, retryID)
		claimed := claimDirectChatTask(t, runtimeID, daemonID)
		if claimed == nil || claimed.ID != retryID {
			t.Fatalf("claimed retry = %+v, want %s", claimed, retryID)
		}
		return claimed
	}

	t.Run("clear with message retry before new session stays fresh, retry after new session resumes new session", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedPriorSessionS(t, "epoch clear-msg retry")
		respA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear topic A"}, http.StatusCreated)
		claimA1 := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA1 == nil || claimA1.ID != respA.TaskID || claimA1.PriorSessionID != "" {
			t.Fatalf("initial /clear A claim = %+v, want fresh session", claimA1)
		}
		// Attempt 1 fails BEFORE recording a new provider session -> retry MUST NOT resume S.
		claimA2 := failAndClaimRetry(t, claimA1.ID, runtimeID, daemonID, "")
		if claimA2.PriorSessionID != "" {
			t.Fatalf("retry of /clear A before new session got prior_session_id=%q, want empty", claimA2.PriorSessionID)
		}
		// Attempt 2 records a new session S_new before failing -> retry MUST resume S_new (not S, not empty).
		claimA3 := failAndClaimRetry(t, claimA2.ID, runtimeID, daemonID, "prov-session-new-A")
		if claimA3.PriorSessionID != "prov-session-new-A" {
			t.Fatalf("retry of /clear A after recording S_new got prior_session_id=%q, want prov-session-new-A", claimA3.PriorSessionID)
		}
	})

	t.Run("bare clear then A retry before new session stays fresh", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedPriorSessionS(t, "epoch bare-clear retry")
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		respA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "topic A"}, http.StatusCreated)
		claimA1 := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA1 == nil || claimA1.ID != respA.TaskID || claimA1.PriorSessionID != "" {
			t.Fatalf("initial A after bare /clear = %+v, want fresh session", claimA1)
		}
		claimA2 := failAndClaimRetry(t, claimA1.ID, runtimeID, daemonID, "")
		if claimA2.PriorSessionID != "" {
			t.Fatalf("retry of A after bare /clear got prior_session_id=%q, want empty", claimA2.PriorSessionID)
		}
	})

	t.Run("compact then A retry before new session stays fresh with summary, after new session resumes without summary", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedPriorSessionS(t, "epoch compact retry")
		compactResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
		compactClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if compactClaim == nil || compactClaim.ID != compactResp.TaskID {
			t.Fatalf("claim compact = %+v", compactClaim)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactClaim.ID)); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactClaim.ID), []byte(`{"output":"COMPACT_EPOCH_SUMMARY"}`), "prov-session-S", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		respA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "topic A"}, http.StatusCreated)
		claimA1 := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA1 == nil || claimA1.ID != respA.TaskID || claimA1.PriorSessionID != "" || !strings.Contains(claimA1.ChatMessage, "COMPACT_EPOCH_SUMMARY") {
			t.Fatalf("initial A after /compact = %+v, want fresh with summary", claimA1)
		}
		// Retry before new session ID -> STILL fresh AND STILL carries summary.
		claimA2 := failAndClaimRetry(t, claimA1.ID, runtimeID, daemonID, "")
		if claimA2.PriorSessionID != "" || !strings.Contains(claimA2.ChatMessage, "COMPACT_EPOCH_SUMMARY") {
			t.Fatalf("retry of A before new session = %+v, want fresh with summary", claimA2)
		}
		// Retry after recording S_new -> resumes S_new WITHOUT re-injecting summary.
		claimA3 := failAndClaimRetry(t, claimA2.ID, runtimeID, daemonID, "prov-compact-new")
		if claimA3.PriorSessionID != "prov-compact-new" {
			t.Fatalf("retry of A after S_new got prior_session_id=%q, want prov-compact-new", claimA3.PriorSessionID)
		}
		if strings.Contains(claimA3.ChatMessage, "COMPACT_EPOCH_SUMMARY") {
			t.Fatalf("retry of A resuming S_new must not re-inject summary: %q", claimA3.ChatMessage)
		}
	})

	t.Run("remove queued A after clear leaves queued B in fresh epoch", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedPriorSessionS(t, "epoch remove A")
		// Start an old pre-clear running turn T0.
		t0 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "running pre-clear turn"}, http.StatusCreated)
		claimT0 := claimDirectChatTask(t, runtimeID, daemonID)
		if claimT0 == nil || claimT0.ID != t0.TaskID {
			t.Fatalf("claim T0 = %+v", claimT0)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t0.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// User runs bare /clear, queues A, then queues B.
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		respA := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "queued A"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "queued B"}, http.StatusCreated)

		// User removes/cancels A before T0 finishes.
		cancelReq := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("POST", "/api/tasks/"+respA.TaskID+"/cancel", nil),
			"taskId",
			respA.TaskID,
		))
		testutil.Call(t, testHandler.CancelTaskByUser, cancelReq).Want(http.StatusOK)

		// Finish T0 -> now B claims first in the post-clear epoch -> MUST NOT resume S!
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t0.TaskID), []byte(`{"output":"old done"}`), "prov-session-S", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID {
			t.Fatalf("claimed = %+v, want B %s", claimB, respB.TaskID)
		}
		if claimB.PriorSessionID != "" {
			t.Fatalf("queued B after removing A resumed stale session %q, want empty", claimB.PriorSessionID)
		}
	})

	t.Run("prioritize (Send Now) queued B ahead of A after clear keeps B in fresh epoch", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedPriorSessionS(t, "epoch prioritize B")
		t0 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "running pre-clear turn"}, http.StatusCreated)
		claimT0 := claimDirectChatTask(t, runtimeID, daemonID)
		if claimT0 == nil || claimT0.ID != t0.TaskID {
			t.Fatalf("claim T0 = %+v", claimT0)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t0.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// User runs bare /clear, queues A, then queues B.
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		_ = sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "queued A"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "queued B"}, http.StatusCreated)

		// User clicks "Send Now" on B -> prioritizes B ahead of A, then T0 finishes/stops.
		prioReq := withChatTestWorkspaceCtx(t, withURLParams(
			newRequest("POST", "/api/chat/sessions/"+sessionID+"/queued-tasks/"+respB.TaskID+"/prioritize", nil),
			"sessionId", sessionID,
			"taskId", respB.TaskID,
		))
		testutil.Call(t, testHandler.PrioritizeQueuedChatTask, prioReq).Want(http.StatusOK)

		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t0.TaskID), []byte(`{"output":"old done"}`), "prov-session-S", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID {
			t.Fatalf("claimed = %+v, want prioritized B %s", claimB, respB.TaskID)
		}
		if claimB.PriorSessionID != "" {
			t.Fatalf("prioritized B resumed stale session %q, want empty", claimB.PriorSessionID)
		}
	})
}

func TestDirectChatCommands_ChannelResetRevisionIsolation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	setupBoundChannelSession := func(t *testing.T, label string) (sessionID, runtimeID, daemonID string, bindingID pgtype.UUID) {
		t.Helper()
		var agentID string
		agentID, sessionID, runtimeID, daemonID = setupDirectChatSession(t, context.Background(), label)
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, runtimeID)
		installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id": testWorkspaceID, "agent_id": agentID,
			"channel_type": "slack", "installer_user_id": testUserID,
		})
		bID := dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
			"chat_session_id": sessionID, "installation_id": installationID,
			"channel_type": "slack", "channel_chat_id": "C-" + uuid.NewString()[:8], "chat_type": "group",
		})
		dbfx.InsertNoID(t, "channel_chat_context_generation", testutil.Cols{
			"chat_session_id": sessionID, "revision": 1, "pending_fresh": false,
		}, "chat_session_id=$1 AND revision=$2", sessionID, 1)
		t.Cleanup(func() {
			cleanCtx := context.Background()
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM channel_chat_context_generation WHERE chat_session_id = $1`, sessionID)
		})
		return sessionID, runtimeID, daemonID, parseUUID(bID)
	}

	enqueueChannelTurn := func(t *testing.T, sessionID string, bindingID pgtype.UUID, rev int64, content, chatCmd string, forceFresh bool) string {
		t.Helper()
		sess, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID))
		if err != nil {
			t.Fatalf("get chat session: %v", err)
		}
		// Insert user message on this revision so LinkUnownedChannelChatMessagesToTask seals it.
		dbfx.Exec(t, `
			INSERT INTO chat_message (chat_session_id, role, content, channel_ingested, channel_context_revision)
			VALUES ($1, 'user', $2, true, $3)
		`, sessionID, content, rev)
		task, err := testHandler.TaskService.EnqueueChannelChatTaskWithCommand(
			ctx, sess, parseUUID(testUserID), forceFresh, rev,
			bindingID, 1, chatCmd, "",
		)
		if err != nil {
			t.Fatalf("EnqueueChannelChatTaskWithCommand(%q, rev=%d): %v", content, rev, err)
		}
		return uuidToString(task.ID)
	}

	advanceChannelRevision := func(t *testing.T, sessionID string, currentRev int64) {
		t.Helper()
		if _, err := testHandler.Queries.AdvanceChannelChatContextGeneration(ctx, db.AdvanceChannelChatContextGenerationParams{
			ChatSessionID:   parseUUID(sessionID),
			CurrentRevision: currentRev,
			HasMessageBody:  false,
		}); err != nil {
			t.Fatalf("AdvanceChannelChatContextGeneration(rev=%d): %v", currentRev, err)
		}
	}

	t.Run("compact then IM clear then A then B resumes A without old summary", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundChannelSession(t, "im compact clear A B")

		// 1. Run and complete /compact in revision 1.
		compactID := enqueueChannelTurn(t, sessionID, bindingID, 1, "/compact", "compact", false)
		cClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if cClaim == nil || cClaim.ID != compactID {
			t.Fatalf("claim compact = %+v, want %s", cClaim, compactID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactID)); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactID), []byte(`{"output":"REV1_COMPACT_SUMMARY"}`), "prov-rev1", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// 2. IM /clear advances revision 1 -> 2 (pending_fresh = true).
		advanceChannelRevision(t, sessionID, 1)

		// Latest context reset lookup for rev 2 (used by channel enqueue & IM wakeup) must NOT see rev 1's divider.
		if _, err := testHandler.Queries.GetLatestChatContextReset(ctx, db.GetLatestChatContextResetParams{
			ChatSessionID:          parseUUID(sessionID),
			ChannelContextRevision: pgtype.Int8{Int64: 2, Valid: true},
		}); err == nil {
			t.Fatalf("GetLatestChatContextReset(rev=2) unexpectedly saw rev 1 compact divider")
		}

		// 3. Send A in rev 2 -> starts fresh and records S_rev2.
		taskA := enqueueChannelTurn(t, sessionID, bindingID, 2, "rev2 message A", "", false)
		claimA := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA == nil || claimA.ID != taskA {
			t.Fatalf("claim A = %+v, want %s", claimA, taskA)
		}
		if claimA.PriorSessionID != "" || strings.Contains(claimA.ChatMessage, "REV1_COMPACT_SUMMARY") {
			t.Fatalf("rev2 A leaked rev1 state: %+v", claimA)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(taskA)); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(taskA), []byte(`{"output":"rev2 reply A"}`), "prov-rev2-S", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// 4. Send B in rev 2 -> MUST resume prov-rev2-S and NEVER receive rev1's summary!
		taskB := enqueueChannelTurn(t, sessionID, bindingID, 2, "rev2 message B", "", false)
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != taskB {
			t.Fatalf("claim B = %+v, want %s", claimB, taskB)
		}
		if claimB.PriorSessionID != "prov-rev2-S" {
			t.Fatalf("rev2 B prior_session_id = %q, want prov-rev2-S", claimB.PriorSessionID)
		}
		if strings.Contains(claimB.ChatMessage, "REV1_COMPACT_SUMMARY") {
			t.Fatalf("rev2 B leaked rev1 compact summary after IM /clear: %q", claimB.ChatMessage)
		}
	})

	t.Run("IM clear while compact runs keeps rev2 A and B isolated from rev1 summary", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundChannelSession(t, "im clear during compact")

		// Start /compact in rev 1.
		compactID := enqueueChannelTurn(t, sessionID, bindingID, 1, "/compact", "compact", false)
		cClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if cClaim == nil || cClaim.ID != compactID {
			t.Fatalf("claim compact = %+v", cClaim)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactID)); err != nil {
			t.Fatal(err)
		}

		// User runs IM /clear (rev 1 -> 2) and sends A while rev 1 /compact is still running.
		advanceChannelRevision(t, sessionID, 1)
		taskA := enqueueChannelTurn(t, sessionID, bindingID, 2, "rev2 message A", "", false)

		// Now rev 1 /compact completes -> must NOT promote rev 2's A or leak into rev 2!
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactID), []byte(`{"output":"REV1_INFLIGHT_SUMMARY"}`), "prov-rev1", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		claimA := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA == nil || claimA.ID != taskA {
			t.Fatalf("claim A = %+v, want %s", claimA, taskA)
		}
		if claimA.PriorSessionID != "" || strings.Contains(claimA.ChatMessage, "REV1_INFLIGHT_SUMMARY") {
			t.Fatalf("rev2 A leaked rev1 in-flight summary: %+v", claimA)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(taskA)); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(taskA), []byte(`{"output":"rev2 reply A"}`), "prov-rev2-S", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		taskB := enqueueChannelTurn(t, sessionID, bindingID, 2, "rev2 message B", "", false)
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != taskB {
			t.Fatalf("claim B = %+v, want %s", claimB, taskB)
		}
		if claimB.PriorSessionID != "prov-rev2-S" || strings.Contains(claimB.ChatMessage, "REV1_INFLIGHT_SUMMARY") {
			t.Fatalf("rev2 B leaked rev1 summary or lost prov-rev2-S: %+v", claimB)
		}
	})
}

func TestDirectChatCommands_CrossSurfaceWebIMWakeupConsistency(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	setupBoundSession := func(t *testing.T, label string) (sessionID, runtimeID, daemonID string, bindingID pgtype.UUID) {
		t.Helper()
		agentID, sID, rID, dID := setupDirectChatSession(t, context.Background(), label)
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, rID)
		installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id": testWorkspaceID, "agent_id": agentID,
			"channel_type": "slack", "installer_user_id": testUserID,
		})
		bID := dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
			"chat_session_id": sID, "installation_id": installationID,
			"channel_type": "slack", "channel_chat_id": "C-" + uuid.NewString()[:8], "chat_type": "p2p",
		})
		dbfx.InsertNoID(t, "channel_chat_context_generation", testutil.Cols{
			"chat_session_id": sID, "revision": 1, "pending_fresh": false,
		}, "chat_session_id=$1 AND revision=$2", sID, 1)
		t.Cleanup(func() {
			cleanCtx := context.Background()
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM channel_task_delivery WHERE binding_id = $1`, bID)
			_, _ = testPool.Exec(cleanCtx, `DELETE FROM channel_chat_context_generation WHERE chat_session_id = $1`, sID)
		})
		return sID, rID, dID, parseUUID(bID)
	}

	enqueueIMTurn := func(t *testing.T, sessionID string, bindingID pgtype.UUID, rev int64, content, chatCmd string) string {
		t.Helper()
		sess, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID))
		if err != nil {
			t.Fatalf("get chat session: %v", err)
		}
		dbfx.Exec(t, `
			INSERT INTO chat_message (chat_session_id, role, content, channel_ingested, channel_context_revision)
			VALUES ($1, 'user', $2, true, $3)
		`, sessionID, content, rev)
		task, err := testHandler.TaskService.EnqueueChannelChatTaskWithCommand(
			ctx, sess, parseUUID(testUserID), false, rev, bindingID, 1, chatCmd, "",
		)
		if err != nil {
			t.Fatalf("EnqueueChannelChatTaskWithCommand(%q, rev=%d): %v", content, rev, err)
		}
		return uuidToString(task.ID)
	}

	completeTurn := func(t *testing.T, taskID, runtimeID, daemonID, output, provSessionID string) *claimedDirectChatTask {
		t.Helper()
		claimed := claimDirectChatTask(t, runtimeID, daemonID)
		if claimed == nil || claimed.ID != taskID {
			t.Fatalf("claim %s = %+v", taskID, claimed)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(taskID)); err != nil {
			t.Fatalf("start %s: %v", taskID, err)
		}
		payload, _ := json.Marshal(map[string]string{"output": output})
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(taskID), payload, provSessionID, "/work", "", false, "", ""); err != nil {
			t.Fatalf("complete %s: %v", taskID, err)
		}
		return claimed
	}

	assertNotChannelDelivered := func(t *testing.T, taskID string) {
		t.Helper()
		if n := dbfx.Count(t, `SELECT count(*) FROM channel_task_delivery WHERE task_id = $1`, taskID); n != 0 {
			t.Fatalf("task %s unexpectedly wrote %d channel_task_delivery rows", taskID, n)
		}
		ingested, err := testHandler.Queries.TaskHasChannelIngestedMessages(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatalf("TaskHasChannelIngestedMessages(%s): %v", taskID, err)
		}
		if ingested {
			t.Fatalf("task %s unexpectedly marked channel_ingested=true", taskID)
		}
	}

	triggerWebWakeupFromTask := func(t *testing.T, sourceTaskID, runtimeID, daemonID string) *claimedDirectChatTask {
		t.Helper()
		source, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(sourceTaskID))
		if err != nil {
			t.Fatalf("get wakeup source task %s: %v", sourceTaskID, err)
		}
		svc := &service.ChatWakeupService{Tasks: testHandler.TaskService}
		wakeup, err := svc.Create(ctx, source, service.ChatWakeupInput{
			Title: "Check status", Instruction: "Report current progress", AfterSeconds: 60,
		})
		if err != nil {
			t.Fatalf("create chat wakeup: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_wakeup WHERE id = $1`, wakeup.ID)
		})
		dbfx.Exec(t, `
			UPDATE chat_wakeup
			SET fire_at = now() - interval '1 second',
			    next_eval_at = now() - interval '1 second',
			    expires_at = now() - interval '1 second'
			WHERE id = $1
		`, wakeup.ID)
		if err := svc.Tick(ctx); err != nil {
			t.Fatalf("chat wakeup tick: %v", err)
		}
		wakeup, err = testHandler.Queries.GetChatWakeup(ctx, wakeup.ID)
		if err != nil || !wakeup.LastTaskID.Valid {
			t.Fatalf("wakeup did not enqueue task: %+v, err=%v", wakeup, err)
		}
		wakeupTaskID := uuidToString(wakeup.LastTaskID)
		assertNotChannelDelivered(t, wakeupTaskID)
		claimed := claimDirectChatTask(t, runtimeID, daemonID)
		if claimed == nil || claimed.ID != wakeupTaskID {
			t.Fatalf("claim wakeup %s = %+v", wakeupTaskID, claimed)
		}
		return claimed
	}

	advanceIMClear := func(t *testing.T, sessionID string, currentRev int64) {
		t.Helper()
		if _, err := testHandler.Queries.AdvanceChannelChatContextGeneration(ctx, db.AdvanceChannelChatContextGenerationParams{
			ChatSessionID:   parseUUID(sessionID),
			CurrentRevision: currentRev,
			HasMessageBody:  false,
		}); err != nil {
			t.Fatalf("AdvanceChannelChatContextGeneration(rev=%d): %v", currentRev, err)
		}
	}

	t.Run("IM S0 then Web bare clear and A then IM B and Web wakeup all resume S1", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundSession(t, "cross bare clear")
		im0 := enqueueIMTurn(t, sessionID, bindingID, 1, "IM turn 0", "")
		completeTurn(t, im0, runtimeID, daemonID, "IM reply 0", "prov-S0")

		// Web bare /clear + Web A -> fresh S1, no IM delivery.
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		webA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "Web topic A"}, http.StatusCreated)
		assertNotChannelDelivered(t, webA.TaskID)
		claimA := completeTurn(t, webA.TaskID, runtimeID, daemonID, "Web reply A", "prov-S1")
		if claimA.PriorSessionID != "" {
			t.Fatalf("Web A after bare /clear got prior_session_id=%q, want empty", claimA.PriorSessionID)
		}

		// IM B must resume S1 (never S0).
		imB := enqueueIMTurn(t, sessionID, bindingID, 1, "IM follow-up B", "")
		claimB := completeTurn(t, imB, runtimeID, daemonID, "IM reply B", "prov-S1")
		if claimB.PriorSessionID != "prov-S1" {
			t.Fatalf("IM B after Web /clear got prior_session_id=%q, want prov-S1", claimB.PriorSessionID)
		}

		// Web wakeup created from Web A must resume S1 (never S0) and stay off IM delivery.
		claimW := triggerWebWakeupFromTask(t, webA.TaskID, runtimeID, daemonID)
		if claimW.PriorSessionID != "prov-S1" {
			t.Fatalf("Web wakeup after Web /clear got prior_session_id=%q, want prov-S1", claimW.PriorSessionID)
		}
	})

	t.Run("IM S0 then Web inline clear A then IM B and Web wakeup all resume S1", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundSession(t, "cross inline clear")
		im0 := enqueueIMTurn(t, sessionID, bindingID, 1, "IM turn 0", "")
		completeTurn(t, im0, runtimeID, daemonID, "IM reply 0", "prov-S0")

		webA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear Web inline A"}, http.StatusCreated)
		assertNotChannelDelivered(t, webA.TaskID)
		claimA := completeTurn(t, webA.TaskID, runtimeID, daemonID, "Web reply A", "prov-S1")
		if claimA.PriorSessionID != "" {
			t.Fatalf("Web /clear A got prior_session_id=%q, want empty", claimA.PriorSessionID)
		}

		imB := enqueueIMTurn(t, sessionID, bindingID, 1, "IM follow-up B", "")
		claimB := completeTurn(t, imB, runtimeID, daemonID, "IM reply B", "prov-S1")
		if claimB.PriorSessionID != "prov-S1" {
			t.Fatalf("IM B after Web /clear A got prior_session_id=%q, want prov-S1", claimB.PriorSessionID)
		}

		claimW := triggerWebWakeupFromTask(t, webA.TaskID, runtimeID, daemonID)
		if claimW.PriorSessionID != "prov-S1" {
			t.Fatalf("Web wakeup after Web /clear A got prior_session_id=%q, want prov-S1", claimW.PriorSessionID)
		}
	})

	t.Run("IM compact then Web clear and A keeps IM B and Web wakeup free of old summary", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundSession(t, "cross im compact web clear")
		imCompact := enqueueIMTurn(t, sessionID, bindingID, 1, "/compact", "compact")
		completeTurn(t, imCompact, runtimeID, daemonID, "OLD_IM_COMPACT_SUMMARY", "prov-S0")

		webA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear fresh web A"}, http.StatusCreated)
		assertNotChannelDelivered(t, webA.TaskID)
		claimA := completeTurn(t, webA.TaskID, runtimeID, daemonID, "Web reply A", "prov-S1")
		if claimA.PriorSessionID != "" || strings.Contains(claimA.ChatMessage, "OLD_IM_COMPACT_SUMMARY") {
			t.Fatalf("Web A leaked old IM compact state: %+v", claimA)
		}

		imB := enqueueIMTurn(t, sessionID, bindingID, 1, "IM follow-up B", "")
		claimB := completeTurn(t, imB, runtimeID, daemonID, "IM reply B", "prov-S1")
		if claimB.PriorSessionID != "prov-S1" || strings.Contains(claimB.ChatMessage, "OLD_IM_COMPACT_SUMMARY") {
			t.Fatalf("IM B after Web /clear leaked summary or lost S1: %+v", claimB)
		}

		claimW := triggerWebWakeupFromTask(t, webA.TaskID, runtimeID, daemonID)
		if claimW.PriorSessionID != "prov-S1" || strings.Contains(claimW.ChatMessage, "OLD_IM_COMPACT_SUMMARY") {
			t.Fatalf("Web wakeup after Web /clear leaked summary or lost S1: %+v", claimW)
		}
	})

	t.Run("Web compact then IM clear and IM A keeps Web B and Web wakeup on S1 without old summary", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundSession(t, "cross web compact im clear")
		webCompact := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
		assertNotChannelDelivered(t, webCompact.TaskID)
		completeTurn(t, webCompact.TaskID, runtimeID, daemonID, "OLD_WEB_COMPACT_SUMMARY", "prov-S0")

		advanceIMClear(t, sessionID, 1)

		imA := enqueueIMTurn(t, sessionID, bindingID, 2, "IM fresh A", "")
		claimA := completeTurn(t, imA, runtimeID, daemonID, "IM reply A", "prov-S1")
		if claimA.PriorSessionID != "" || strings.Contains(claimA.ChatMessage, "OLD_WEB_COMPACT_SUMMARY") {
			t.Fatalf("IM A after IM /clear leaked Web compact state: %+v", claimA)
		}

		webB := sendDirectChatJSON(t, sessionID, map[string]any{"content": "Web follow-up B"}, http.StatusCreated)
		assertNotChannelDelivered(t, webB.TaskID)
		claimB := completeTurn(t, webB.TaskID, runtimeID, daemonID, "Web reply B", "prov-S1")
		if claimB.PriorSessionID != "prov-S1" || strings.Contains(claimB.ChatMessage, "OLD_WEB_COMPACT_SUMMARY") {
			t.Fatalf("Web B after IM /clear leaked summary or lost S1: %+v", claimB)
		}

		claimW := triggerWebWakeupFromTask(t, webB.TaskID, runtimeID, daemonID)
		if claimW.PriorSessionID != "prov-S1" || strings.Contains(claimW.ChatMessage, "OLD_WEB_COMPACT_SUMMARY") {
			t.Fatalf("Web wakeup after IM /clear leaked summary or lost S1: %+v", claimW)
		}
	})

	t.Run("Web compact then IM clear then Web A first consumes pending_fresh so IM B resumes S1", func(t *testing.T) {
		sessionID, runtimeID, daemonID, bindingID := setupBoundSession(t, "cross im clear web first")
		webCompact := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
		completeTurn(t, webCompact.TaskID, runtimeID, daemonID, "OLD_WEB_COMPACT_SUMMARY", "prov-S0")

		advanceIMClear(t, sessionID, 1)

		// Web A arrives BEFORE any IM message on rev 2: must start fresh, no old summary, and clear pending_fresh.
		webA := sendDirectChatJSON(t, sessionID, map[string]any{"content": "Web first on rev 2"}, http.StatusCreated)
		assertNotChannelDelivered(t, webA.TaskID)
		claimA := completeTurn(t, webA.TaskID, runtimeID, daemonID, "Web reply A", "prov-S1")
		if claimA.PriorSessionID != "" || strings.Contains(claimA.ChatMessage, "OLD_WEB_COMPACT_SUMMARY") {
			t.Fatalf("Web A first on rev 2 leaked old state: %+v", claimA)
		}

		// IM B on rev 2 must resume Web A's S1 rather than starting a second fresh session.
		imB := enqueueIMTurn(t, sessionID, bindingID, 2, "IM follow-up B on rev 2", "")
		claimB := completeTurn(t, imB, runtimeID, daemonID, "IM reply B", "prov-S1")
		if claimB.PriorSessionID != "prov-S1" || strings.Contains(claimB.ChatMessage, "OLD_WEB_COMPACT_SUMMARY") {
			t.Fatalf("IM B after Web A on rev 2 = %+v, want prior_session_id=prov-S1 without old summary", claimB)
		}
	})
}

func TestDirectChatCommands_PrioritizeCrossEpochAndMidWindowIsolation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	seedSessionWithS0 := func(t *testing.T, label string) (sessionID, runtimeID, daemonID string) {
		t.Helper()
		_, sessionID, runtimeID, daemonID = setupDirectChatSession(t, context.Background(), label)
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, runtimeID)
		t0 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "seed turn"}, http.StatusCreated)
		c0 := claimDirectChatTask(t, runtimeID, daemonID)
		if c0 == nil || c0.ID != t0.TaskID {
			t.Fatalf("claim seed = %+v", c0)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t0.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t0.TaskID), []byte(`{"output":"seed reply"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		return sessionID, runtimeID, daemonID
	}

	prioritize := func(t *testing.T, sessionID, taskID string) {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, withURLParams(
			newRequest("POST", "/api/chat/sessions/"+sessionID+"/queued-tasks/"+taskID+"/prioritize", nil),
			"sessionId", sessionID,
			"taskId", taskID,
		))
		testutil.Call(t, testHandler.PrioritizeQueuedChatTask, req).Want(http.StatusOK)
	}

	t.Run("Send Now on post-clear B does not leak S_B into pre-clear queued /plan A", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedSessionWithS0(t, "prioritize cross epoch plan")
		t1 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "running before clear"}, http.StatusCreated)
		c1 := claimDirectChatTask(t, runtimeID, daemonID)
		if c1 == nil || c1.ID != t1.TaskID {
			t.Fatalf("claim t1 = %+v", c1)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t1.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// Queue /plan A BEFORE /clear (epoch ""), then /clear, then queue B (epoch M_clear).
		planA := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "/plan old plan A"}, http.StatusCreated)
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "post-clear B"}, http.StatusCreated)

		prioritize(t, sessionID, respB.TaskID)
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t1.TaskID), []byte(`{"output":"t1 done"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// B runs first and establishes S_B (writing S_B to chat_session.session_id).
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID || claimB.PriorSessionID != "" {
			t.Fatalf("claim B = %+v, want fresh B", claimB)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(respB.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(respB.TaskID), []byte(`{"output":"B done"}`), "prov-S_B", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// Old pre-clear /plan A claims next -> MUST resolve prov-S0 (epoch ""), NEVER prov-S_B!
		claimA := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA == nil || claimA.ID != planA.TaskID {
			t.Fatalf("claim A = %+v, want %s", claimA, planA.TaskID)
		}
		if claimA.PriorSessionID != "prov-S0" {
			t.Fatalf("pre-clear /plan A got prior_session_id=%q, want prov-S0 (must not leak prov-S_B)", claimA.PriorSessionID)
		}
	})

	t.Run("Send Now on post-clear B does not leak S_B into pre-clear queued /compact or pollute post-clear C", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedSessionWithS0(t, "prioritize cross epoch compact")
		t1 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "running before clear"}, http.StatusCreated)
		c1 := claimDirectChatTask(t, runtimeID, daemonID)
		if c1 == nil || c1.ID != t1.TaskID {
			t.Fatalf("claim t1 = %+v", c1)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t1.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// Queue /compact BEFORE /clear (epoch ""), then /clear, then queue B (epoch M_clear).
		compactA := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "/compact"}, http.StatusCreated)
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "post-clear B"}, http.StatusCreated)

		prioritize(t, sessionID, respB.TaskID)
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t1.TaskID), []byte(`{"output":"t1 done"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// B runs first and establishes prov-S_B.
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID || claimB.PriorSessionID != "" {
			t.Fatalf("claim B = %+v, want fresh B", claimB)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(respB.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(respB.TaskID), []byte(`{"output":"B done"}`), "prov-S_B", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// Pre-clear /compact claims next -> MUST resolve prov-S0 (epoch ""), NEVER prov-S_B!
		claimCompact := claimDirectChatTask(t, runtimeID, daemonID)
		if claimCompact == nil || claimCompact.ID != compactA.TaskID {
			t.Fatalf("claim compact = %+v, want %s", claimCompact, compactA.TaskID)
		}
		if claimCompact.PriorSessionID != "prov-S0" {
			t.Fatalf("pre-clear /compact got prior_session_id=%q, want prov-S0 (must not leak prov-S_B)", claimCompact.PriorSessionID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactA.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactA.TaskID), []byte(`{"output":"PRE_CLEAR_COMPACT_SUMMARY"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// Post-clear C runs after pre-clear /compact completed -> MUST resume prov-S_B WITHOUT stale summary!
		respC := sendDirectChatJSON(t, sessionID, map[string]any{"content": "post-clear C"}, http.StatusCreated)
		claimC := claimDirectChatTask(t, runtimeID, daemonID)
		if claimC == nil || claimC.ID != respC.TaskID {
			t.Fatalf("claim C = %+v, want %s", claimC, respC.TaskID)
		}
		if claimC.PriorSessionID != "prov-S_B" {
			t.Fatalf("post-clear C got prior_session_id=%q, want prov-S_B", claimC.PriorSessionID)
		}
		if strings.Contains(claimC.ChatMessage, "PRE_CLEAR_COMPACT_SUMMARY") {
			t.Fatalf("post-clear C leaked pre-clear compact summary: %q", claimC.ChatMessage)
		}
	})

	t.Run("clear A then Send Now on sibling B lets A resume B's new session in the same epoch", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedSessionWithS0(t, "clear A then prioritize B")
		t1 := sendDirectChatJSON(t, sessionID, map[string]any{"content": "running before clear"}, http.StatusCreated)
		c1 := claimDirectChatTask(t, runtimeID, daemonID)
		if c1 == nil || c1.ID != t1.TaskID {
			t.Fatalf("claim t1 = %+v", c1)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(t1.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// `/clear A`, then queue B in the same new epoch, then click Send Now on B.
		respA := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "/clear topic A"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "topic B"}, http.StatusCreated)
		prioritize(t, sessionID, respB.TaskID)

		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(t1.TaskID), []byte(`{"output":"t1 done"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// B runs first -> starts fresh and establishes prov-new-B.
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID || claimB.PriorSessionID != "" {
			t.Fatalf("claim B = %+v, want fresh B", claimB)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(respB.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(respB.TaskID), []byte(`{"output":"B done"}`), "prov-new-B", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// A belongs to the SAME reset epoch as B -> MUST resume prov-new-B (not force another fresh session)!
		claimA := claimDirectChatTask(t, runtimeID, daemonID)
		if claimA == nil || claimA.ID != respA.TaskID {
			t.Fatalf("claim A = %+v, want %s", claimA, respA.TaskID)
		}
		if claimA.PriorSessionID != "prov-new-B" {
			t.Fatalf("sibling /clear A after B ran got prior_session_id=%q, want prov-new-B", claimA.PriorSessionID)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(respA.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(respA.TaskID), []byte(`{"output":"A done"}`), "prov-new-B", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// Follow-up C continues prov-new-B cleanly.
		respC := sendDirectChatJSON(t, sessionID, map[string]any{"content": "topic C"}, http.StatusCreated)
		claimC := claimDirectChatTask(t, runtimeID, daemonID)
		if claimC == nil || claimC.ID != respC.TaskID || claimC.PriorSessionID != "prov-new-B" {
			t.Fatalf("follow-up C = %+v, want prior_session_id=prov-new-B", claimC)
		}
	})

	t.Run("compact then queue A and B then clear then remove A after compact keeps B in compact epoch and C clean", func(t *testing.T) {
		sessionID, runtimeID, daemonID := seedSessionWithS0(t, "compact A B clear remove A")

		compactResp := sendDirectChatJSON(t, sessionID, map[string]any{"content": "/compact"}, http.StatusCreated)
		compactClaim := claimDirectChatTask(t, runtimeID, daemonID)
		if compactClaim == nil || compactClaim.ID != compactResp.TaskID {
			t.Fatalf("claim compact = %+v", compactClaim)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(compactResp.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}

		// Queue A and B while /compact runs, then send bare /clear, then queue C.
		respA := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "mid-window A"}, http.StatusCreated)
		respB := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "mid-window B"}, http.StatusCreated)
		sendDirectChatJSON(t, sessionID, map[string]any{"content": "/clear"}, http.StatusCreated)
		respC := sendDirectChatJSON(t, sessionID, map[string]any{"steer": true, "content": "post-clear C"}, http.StatusCreated)

		// Complete /compact -> BOTH A and B enter synthetic compaction epoch; no duplicate divider; C stays in /clear epoch.
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(compactResp.TaskID), []byte(`{"output":"MID_WINDOW_SUMMARY"}`), "prov-S0", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'context_reset'`, sessionID); n != 1 {
			t.Fatalf("got %d context_reset dividers, want 1", n)
		}

		// Remove A AFTER /compact completed and BEFORE A is dispatched.
		cancelReq := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("POST", "/api/tasks/"+respA.TaskID+"/cancel", nil),
			"taskId",
			respA.TaskID,
		))
		testutil.Call(t, testHandler.CancelTaskByUser, cancelReq).Want(http.StatusOK)

		// B claims next -> MUST start fresh (NEVER prov-S0!) WITH MID_WINDOW_SUMMARY!
		claimB := claimDirectChatTask(t, runtimeID, daemonID)
		if claimB == nil || claimB.ID != respB.TaskID {
			t.Fatalf("claim B = %+v, want %s", claimB, respB.TaskID)
		}
		if claimB.PriorSessionID != "" {
			t.Fatalf("mid-window B resumed stale session %q after removing A, want empty", claimB.PriorSessionID)
		}
		if !strings.Contains(claimB.ChatMessage, "MID_WINDOW_SUMMARY") {
			t.Fatalf("mid-window B lost compacted summary after removing A: %q", claimB.ChatMessage)
		}
		if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(respB.TaskID), service.TaskStartCapabilities{Supplement: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(respB.TaskID), []byte(`{"output":"B done"}`), "prov-mid-B", "/work", "", false, "", ""); err != nil {
			t.Fatal(err)
		}

		// Post-clear C claims next -> MUST start clean (empty prior_session_id, NO MID_WINDOW_SUMMARY)!
		claimC := claimDirectChatTask(t, runtimeID, daemonID)
		if claimC == nil || claimC.ID != respC.TaskID {
			t.Fatalf("claim C = %+v, want %s", claimC, respC.TaskID)
		}
		if claimC.PriorSessionID != "" {
			t.Fatalf("post-clear C got prior_session_id=%q, want empty", claimC.PriorSessionID)
		}
		if strings.Contains(claimC.ChatMessage, "MID_WINDOW_SUMMARY") {
			t.Fatalf("post-clear C leaked pre-clear compact summary: %q", claimC.ChatMessage)
		}
	})
}

func TestApplyChatCommandPromptContext_PreservesEarlierBatchMessages(t *testing.T) {
	h := &Handler{}
	task := &db.AgentTaskQueue{
		Context: []byte(`{"chat_command":"plan","chat_command_args":"migrate oauth"}`),
	}
	got := h.applyChatCommandPromptContext(context.Background(), task, parseUUID(uuid.NewString()), []string{
		"check the billing logs first",
		"/plan migrate oauth",
	}, false)
	if !strings.Contains(got, "check the billing logs first") ||
		!strings.Contains(got, "[Plan Mode]") ||
		!strings.Contains(got, "migrate oauth") {
		t.Fatalf("expected both earlier message and plan prompt preserved, got %q", got)
	}
	if strings.Count(got, "check the billing logs first") != 1 {
		t.Fatalf("expected earlier message exactly once, got %q", got)
	}
	_ = service.ErrChatSubmissionConflict
}
