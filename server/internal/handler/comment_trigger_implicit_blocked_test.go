package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// implicitBlockedAgent seeds an agent with a usable runtime. ownerID decides
// whether testUserID owns it; permissionMode is "private" or "public_to" (the
// latter gets a workspace invocation target).
func implicitBlockedAgent(t *testing.T, name, ownerID, permissionMode string) string {
	t.Helper()
	ctx := context.Background()
	runtimeID := createCascadeFixtureRuntime(t, ctx, name+" runtime")
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id,
			instructions, custom_env, custom_args)
		VALUES ($1, $2, '', 'cloud', '{}'::jsonb, $3, 'private', $4, 1, $5,
			'', '{}'::jsonb, '[]'::jsonb)
		RETURNING id`, testWorkspaceID, name, runtimeID, permissionMode, ownerID).Scan(&agentID); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID) })
	if permissionMode == "public_to" {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2)`, agentID, testWorkspaceID); err != nil {
			t.Fatalf("seed workspace invocation target: %v", err)
		}
	}
	return agentID
}

func insertAgentCommentForImplicitBlockedTest(t *testing.T, issueID, agentID string) string {
	t.Helper()
	var commentID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
		VALUES ($1, $2, 'agent', $3, 'Here is my plan.')
		RETURNING id`, testWorkspaceID, issueID, agentID).Scan(&commentID); err != nil {
		t.Fatalf("insert agent comment: %v", err)
	}
	return commentID
}

func postCommentForImplicitBlockedTest(t *testing.T, issueID string, body map[string]any) CommentResponse {
	t.Helper()
	w := httptest.NewRecorder()
	r := newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", body)
	r = withURLParam(r, "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode created comment: %v", err)
	}
	return resp
}

func previewCommentTriggersAs(t *testing.T, userID, issueID string, body any) CommentTriggerPreviewResponse {
	t.Helper()
	w := httptest.NewRecorder()
	r := newRequestAs(userID, http.MethodPost, "/api/issues/"+issueID+"/comments/trigger-preview", body)
	r = withURLParam(r, "id", issueID)
	testHandler.PreviewCommentTriggers(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PreviewCommentTriggers: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentTriggerPreviewResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode preview response: %v", err)
	}
	return resp
}

func postCommentAs(t *testing.T, userID, issueID string, body map[string]any) CommentResponse {
	t.Helper()
	w := httptest.NewRecorder()
	r := newRequestAs(userID, http.MethodPost, "/api/issues/"+issueID+"/comments", body)
	r = withURLParam(r, "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode created comment: %v", err)
	}
	return resp
}

func countIssueTasks(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&n); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	return n
}

func countSystemComments(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'system'`, issueID).Scan(&n); err != nil {
		t.Fatalf("count system comments: %v", err)
	}
	return n
}

func requireImplicitBlocked(t *testing.T, got []CommentTriggerOutcome, agentID, name, source string) {
	t.Helper()
	want := CommentTriggerOutcome{
		TargetType: "agent",
		TargetID:   agentID,
		Status:     DispatchBlocked,
		ReasonCode: ReasonInvocationNotAllowed,
		Source:     source,
		Name:       name,
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("blocked = %+v, want [%+v]", got, want)
	}
}

// A member replying to a comment by someone else's private agent cannot start
// it. The composer and the submit response say so; no task, no system notice.
func TestCommentTriggers_ReplyToPrivateAgentNotOwnedIsReportedBlocked(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ownerID := seedSecurityTestOwner(t, "implicit-reply-owner")
	agentID := implicitBlockedAgent(t, "Implicit Reply Private", ownerID, "private")
	issueID := createCommentTriggerPreviewIssue(t, "reply to a private agent", "", "")
	parentID := insertAgentCommentForImplicitBlockedTest(t, issueID, agentID)

	preview := previewCommentTriggersForTest(t, issueID, map[string]any{"content": "please continue", "parent_id": parentID})
	requirePreviewAgents(t, preview)
	requireImplicitBlocked(t, preview.Blocked, agentID, "Implicit Reply Private", "thread_parent")

	created := postCommentForImplicitBlockedTest(t, issueID, map[string]any{"content": "please continue", "parent_id": parentID})
	requireImplicitBlocked(t, created.TriggerOutcomes, agentID, "Implicit Reply Private", "thread_parent")
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("tasks = %d, want 0", n)
	}
	if n := countSystemComments(t, issueID); n != 0 {
		t.Fatalf("system comments = %d, want 0 (no receipt for an implicit route)", n)
	}
}

// Someone else's private agent as the issue assignee: a top-level member
// comment is reported blocked instead of silently doing nothing.
func TestCommentTriggers_PrivateAssigneeNotOwnedIsReportedBlocked(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ownerID := seedSecurityTestOwner(t, "implicit-assignee-owner")
	agentID := implicitBlockedAgent(t, "Implicit Assignee Private", ownerID, "private")
	issueID := createCommentTriggerPreviewIssue(t, "private assignee", "agent", agentID)

	preview := previewCommentTriggersForTest(t, issueID, map[string]any{"content": "is this still running?"})
	requirePreviewAgents(t, preview)
	requireImplicitBlocked(t, preview.Blocked, agentID, "Implicit Assignee Private", "issue_assignee")

	created := postCommentForImplicitBlockedTest(t, issueID, map[string]any{"content": "is this still running?"})
	requireImplicitBlocked(t, created.TriggerOutcomes, agentID, "Implicit Assignee Private", "issue_assignee")
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("tasks = %d, want 0", n)
	}
	if n := countSystemComments(t, issueID); n != 0 {
		t.Fatalf("system comments = %d, want 0", n)
	}
}

// The owner of a private agent reaches it both ways and sees no warning.
func TestCommentTriggers_PrivateAgentOwnerIsNotBlocked(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := implicitBlockedAgent(t, "Implicit Owner Private", testUserID, "private")
	issueID := createCommentTriggerPreviewIssue(t, "owner's private assignee", "agent", agentID)
	parentID := insertAgentCommentForImplicitBlockedTest(t, issueID, agentID)

	for _, body := range []map[string]any{
		{"content": "top-level"},
		{"content": "reply", "parent_id": parentID},
	} {
		preview := previewCommentTriggersForTest(t, issueID, body)
		requirePreviewAgents(t, preview, agentID)
		if len(preview.Blocked) != 0 {
			t.Fatalf("body %v: blocked = %+v, want none", body, preview.Blocked)
		}
	}
	created := postCommentForImplicitBlockedTest(t, issueID, map[string]any{"content": "reply", "parent_id": parentID})
	if len(created.TriggerOutcomes) != 0 {
		t.Fatalf("trigger_outcomes = %+v, want none", created.TriggerOutcomes)
	}
	if n := countQueuedCommentTriggerTasks(t, issueID, agentID); n != 1 {
		t.Fatalf("queued tasks = %d, want 1", n)
	}
}

// An agent open to the whole workspace starts for a non-owner with no warning.
func TestCommentTriggers_WorkspaceAgentNotOwnedIsNotBlocked(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ownerID := seedSecurityTestOwner(t, "implicit-public-owner")
	agentID := implicitBlockedAgent(t, "Implicit Workspace Agent", ownerID, "public_to")
	issueID := createCommentTriggerPreviewIssue(t, "workspace assignee", "agent", agentID)
	parentID := insertAgentCommentForImplicitBlockedTest(t, issueID, agentID)

	for _, body := range []map[string]any{
		{"content": "top-level"},
		{"content": "reply", "parent_id": parentID},
	} {
		preview := previewCommentTriggersForTest(t, issueID, body)
		requirePreviewAgents(t, preview, agentID)
		if len(preview.Blocked) != 0 {
			t.Fatalf("body %v: blocked = %+v, want none", body, preview.Blocked)
		}
	}
	created := postCommentForImplicitBlockedTest(t, issueID, map[string]any{"content": "top-level"})
	if len(created.TriggerOutcomes) != 0 {
		t.Fatalf("trigger_outcomes = %+v, want none", created.TriggerOutcomes)
	}
	if n := countQueuedCommentTriggerTasks(t, issueID, agentID); n != 1 {
		t.Fatalf("queued tasks = %d, want 1", n)
	}
}

// A plain member cannot see another member's "Only me" agent in the agent
// directory, so neither refusal names it (the client labels it by source).
func TestCommentTriggers_PlainMemberSeesHiddenAssigneeUnnamed(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	memberID := seedSecurityTestOwner(t, "implicit-plain-member")
	agentID := implicitBlockedAgent(t, "Implicit Hidden Private", testUserID, "private")
	issueID := createCommentTriggerPreviewIssue(t, "hidden private assignee", "agent", agentID)
	parentID := insertAgentCommentForImplicitBlockedTest(t, issueID, agentID)

	preview := previewCommentTriggersAs(t, memberID, issueID, map[string]any{"content": "is this still running?"})
	requirePreviewAgents(t, preview)
	requireImplicitBlocked(t, preview.Blocked, agentID, "", "issue_assignee")
	created := postCommentAs(t, memberID, issueID, map[string]any{"content": "is this still running?"})
	requireImplicitBlocked(t, created.TriggerOutcomes, agentID, "", "issue_assignee")

	preview = previewCommentTriggersAs(t, memberID, issueID, map[string]any{"content": "please continue", "parent_id": parentID})
	requirePreviewAgents(t, preview)
	requireImplicitBlocked(t, preview.Blocked, agentID, "", "thread_parent")

	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("tasks = %d, want 0", n)
	}
}

// A "specific members" agent assigned to the issue: a member left off its list
// can neither run nor see it, so it stays unnamed; a workspace owner sees every
// agent but may still not run it, so it is named.
func TestCommentTriggers_VisibleButNotInvokableAssigneeIsNamed(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	memberID := seedSecurityTestOwner(t, "implicit-visible-member")
	ownerID := seedSecurityTestOwner(t, "implicit-visible-owner")
	agentID := implicitBlockedAgent(t, "Implicit Listed Agent", ownerID, "private")
	// "Specific members" with only its owner listed.
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("set public_to: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'member', $2)`, agentID, ownerID); err != nil {
		t.Fatalf("seed member target: %v", err)
	}
	issueID := createCommentTriggerPreviewIssue(t, "listed assignee", "agent", agentID)

	preview := previewCommentTriggersAs(t, memberID, issueID, map[string]any{"content": "status?"})
	requireImplicitBlocked(t, preview.Blocked, agentID, "", "issue_assignee")

	// A workspace owner sees every agent but still may not run this one.
	preview = previewCommentTriggersForTest(t, issueID, map[string]any{"content": "status?"})
	requireImplicitBlocked(t, preview.Blocked, agentID, "Implicit Listed Agent", "issue_assignee")
}
