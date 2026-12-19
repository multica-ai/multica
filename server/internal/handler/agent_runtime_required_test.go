package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// An unbound agent is refused by every execution entry point — that part already
// worked, because service.AgentReadiness and these gates all check
// RuntimeID.Valid. What did not work is what the user is told: the refusal reused
// runtime_offline, whose copy asks them to bring a machine back online. An
// unbound agent has no machine to bring back; the fix is to bind one. These tests
// pin the distinct reason code (MUL-5559).

// TestCommentMention_UnboundAgentReportsRuntimeRequired: @mentioning an unbound
// agent posts the comment, enqueues nothing, and reports agent_runtime_required
// rather than runtime_offline.
func TestCommentMention_UnboundAgentReportsRuntimeRequired(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Mention Unbound Runtime")
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID, "Mention Unbound Agent")
	// Public so the invocation gate (which runs first, and is enumeration-safe)
	// cannot be the reason we see a block.
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET visibility = 'workspace', permission_mode = 'public_to' WHERE id = $1`,
		agentID); err != nil {
		t.Fatalf("make agent invocable: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		 VALUES ($1, 'workspace', $2, $3)`,
		agentID, testWorkspaceID, testUserID); err != nil {
		t.Fatalf("allow-list agent: %v", err)
	}

	issueID := createMentionFixtureIssue(t, ctx, "Mention unbound agent")

	// Bound but never mentioned yet: the same agent must be triggerable before we
	// unbind it, otherwise this test could pass for the wrong reason.
	if code := mentionAgentReasonCode(t, issueID, agentID); code != "" {
		t.Fatalf("bound agent: expected a successful trigger, got blocked with %q", code)
	}

	unbindRuntime(t, ctx, runtimeID, agentID)

	if code := mentionAgentReasonCode(t, issueID, agentID); code != string(ReasonAgentRuntimeRequired) {
		t.Fatalf("unbound agent: reason_code = %q, want agent_runtime_required", code)
	}
}

// TestCommentMention_UnboundAgentLeavesDurableNotice: the reason code alone is
// not enough. The comment body still reads as a dispatch, so a target that can
// never run it — no runtime, therefore no machine — must leave a system comment
// on the issue saying so. Otherwise the mention looks delivered forever
// (MUL-5559).
//
// The bound half is the regression: an agent that CAN run leaves no such notice,
// so the check cannot pass just because every mention writes one.
func TestCommentMention_UnboundAgentLeavesDurableNotice(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Mention Notice Runtime")
	// A markdown-hostile name: it is member-authored and interpolated into the
	// notice, so it is also the fixture for "the notice never becomes a mention
	// of its own" below.
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID,
		"**Ops** [@victim](mention://agent/00000000-0000-0000-0000-000000000000)")
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET visibility = 'workspace', permission_mode = 'public_to' WHERE id = $1`,
		agentID); err != nil {
		t.Fatalf("make agent invocable: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		 VALUES ($1, 'workspace', $2, $3)`,
		agentID, testWorkspaceID, testUserID); err != nil {
		t.Fatalf("allow-list agent: %v", err)
	}

	issueID := createMentionFixtureIssue(t, ctx, "Mention unbound agent leaves a notice")

	if code := mentionAgentReasonCode(t, issueID, agentID); code != "" {
		t.Fatalf("bound agent: expected a successful trigger, got blocked with %q", code)
	}
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 0 {
		t.Fatalf("bound agent left %d unbound notices, want 0", n)
	}

	unbindRuntime(t, ctx, runtimeID, agentID)

	if code := mentionAgentReasonCode(t, issueID, agentID); code != string(ReasonAgentRuntimeRequired) {
		t.Fatalf("unbound agent: reason_code = %q, want agent_runtime_required", code)
	}
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 1 {
		t.Fatalf("unbound agent left %d durable notices, want 1", n)
	}
	// The notice must name the actual repair. "Reinstall the CLI" is the bug this
	// notice exists to replace: it sends the reader to a machine that does not
	// exist.
	var content string
	if err := testPool.QueryRow(ctx, `
		SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'system'
		  AND content LIKE '%not bound to any runtime%'
		ORDER BY created_at DESC LIMIT 1
	`, issueID).Scan(&content); err != nil {
		t.Fatalf("read notice: %v", err)
	}
	if !strings.Contains(content, "Bind the agent to a runtime") {
		t.Errorf("notice does not name the repair: %q", content)
	}
	for _, wrong := range []string{"cannot be executed", "Reinstall", "postinstall"} {
		if strings.Contains(content, wrong) {
			t.Errorf("notice contains %q, which belongs to the unrunnable-CLI repair: %q", wrong, content)
		}
	}
	// The agent's name is member-authored and lands mid-sentence in rendered
	// markdown. This fixture's name is both emphasis and a mention link, so the
	// product's own notice must not read as one it wrote on somebody's behalf.
	if mentions := util.ParseMentions(content); len(mentions) != 0 {
		t.Errorf("notice parses as %d actionable mention(s): %+v\n%s", len(mentions), mentions, content)
	}
	if strings.Contains(content, "**Ops**") {
		t.Errorf("the agent name's emphasis survived unescaped: %q", content)
	}
}

// countMentionNotices counts the system notices on an issue whose content
// contains marker.
func countMentionNotices(t *testing.T, ctx context.Context, issueID, marker string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'system'
		  AND content LIKE '%' || $2 || '%'
	`, issueID, marker).Scan(&n); err != nil {
		t.Fatalf("count notices: %v", err)
	}
	return n
}

// TestChatSend_UnboundAgentReturnsStructuredConflict: the chat gate already
// refused, but with a bare error string. The composer needs a code to offer
// "bind a runtime" instead of a generic failure.
func TestChatSend_UnboundAgentReturnsStructuredConflict(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Chat Unbound Runtime")
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID, "Chat Unbound Agent")
	sessionID := createHandlerTestChatSession(t, agentID)

	unbindRuntime(t, ctx, runtimeID, agentID)

	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages",
		map[string]any{"content": "are you still there?"})
	req = withURLParam(req, "sessionId", sessionID)
	req = withChatTestWorkspaceCtx(t, req)
	testHandler.SendChatMessage(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		Error      string `json:"error"`
		ReasonCode string `json:"reason_code"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.ReasonCode != string(ReasonAgentRuntimeRequired) {
		t.Fatalf("reason_code = %q, want agent_runtime_required", body.ReasonCode)
	}
	if body.Error == "" {
		t.Fatalf("expected a human-readable error alongside the code")
	}
}

func TestCreateAutopilot_UnboundAgentRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Autopilot Create Unbound Runtime")
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID, "Autopilot Create Unbound Agent")
	unbindRuntime(t, ctx, runtimeID, agentID)

	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/autopilots?workspace_id="+testWorkspaceID, map[string]any{
		"title":          "must not start unbound",
		"assignee_id":    agentID,
		"execution_mode": "run_only",
	})
	testHandler.CreateAutopilot(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
	}

	var rows int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM autopilot WHERE title = 'must not start unbound' AND assignee_id = $1`,
		agentID,
	).Scan(&rows); err != nil {
		t.Fatalf("count autopilots: %v", err)
	}
	if rows != 0 {
		t.Fatalf("unbound Agent received %d active Autopilots, want 0", rows)
	}
}

func TestUpdateAutopilot_UnboundAgentCannotResume(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Autopilot Resume Unbound Runtime")
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID, "Autopilot Resume Unbound Agent")

	var autopilotID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO autopilot (
			workspace_id, title, assignee_type, assignee_id, status,
			execution_mode, created_by_type, created_by_id
		)
		VALUES ($1, 'cannot resume unbound', 'agent', $2, 'active',
			'run_only', 'member', $3)
		RETURNING id
	`, testWorkspaceID, agentID, testUserID).Scan(&autopilotID); err != nil {
		t.Fatalf("insert paused autopilot: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, autopilotID)
	})

	unbindRuntime(t, ctx, runtimeID, agentID)

	w := httptest.NewRecorder()
	req := newRequest("PATCH", "/api/autopilots/"+autopilotID+"?workspace_id="+testWorkspaceID,
		map[string]any{"status": "active"})
	req = withURLParam(req, "id", autopilotID)
	testHandler.UpdateAutopilot(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
	}

	var status, pauseReason string
	if err := testPool.QueryRow(ctx,
		`SELECT status, pause_reason FROM autopilot WHERE id = $1`,
		autopilotID,
	).Scan(&status, &pauseReason); err != nil {
		t.Fatalf("read autopilot: %v", err)
	}
	if status != "paused" || pauseReason != string(ReasonAgentRuntimeRequired) {
		t.Fatalf("autopilot = (%q, %q), want (paused, agent_runtime_required)", status, pauseReason)
	}
}

// mentionAgentReasonCode posts a comment mentioning the agent and returns the
// reason_code of its trigger outcome, or "" when the mention was admitted.
func mentionAgentReasonCode(t *testing.T, issueID, agentID string) string {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "[@Agent](mention://agent/" + agentID + ") please take a look",
	})
	req = withURLParam(req, "id", issueID)
	testHandler.CreateComment(w, req)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("CreateComment: expected 200/201, got %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		TriggerOutcomes []struct {
			TargetType string `json:"target_type"`
			TargetID   string `json:"target_id"`
			Status     string `json:"status"`
			ReasonCode string `json:"reason_code"`
		} `json:"trigger_outcomes"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode comment response: %v", err)
	}
	for _, o := range body.TriggerOutcomes {
		if o.TargetID != agentID {
			continue
		}
		if o.Status == "blocked" {
			return o.ReasonCode
		}
		return ""
	}
	t.Fatalf("no trigger outcome for agent %s in %s", agentID, w.Body.String())
	return ""
}

func createMentionFixtureIssue(t *testing.T, ctx context.Context, title string) string {
	t.Helper()
	var issueID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, number, title, description, status, creator_type, creator_id)
		VALUES ($1, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1),
		        $2, '', 'todo', 'member', $3)
		RETURNING id
	`, testWorkspaceID, title, testUserID).Scan(&issueID); err != nil {
		t.Fatalf("insert fixture issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, issueID)
	})
	return issueID
}

// createUnboundMentionAgent inserts an agent that is invocable from this
// workspace but bound to no runtime: the only reason it can be refused is the
// one under test, so a reordered gate that started writing notices would show
// up here instead of passing for an unrelated reason.
func createUnboundMentionAgent(t *testing.T, ctx context.Context, name string) string {
	t.Helper()
	agentID := insertUnboundAgent(t, ctx, testWorkspaceID, name, testUserID, "workspace", "public_to")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1, 'workspace', $2, $3)`, agentID, testWorkspaceID, testUserID); err != nil {
		t.Fatalf("allow-list unbound agent: %v", err)
	}
	return agentID
}

// Not every mention that does not fire deserves a runtime notice: the gate that
// refuses a private, foreign or archived target is a different refusal with a
// different reason code, and telling the reader to bind a runtime would be
// false. Every target here is unbound as well, so a resolver that checked the
// runtime before (or despite) those gates would write a notice.
func TestCommentMention_NonInvocableTargetsLeaveNoRuntimeNotice(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	blockedRuntimeNotices.reset()
	t.Cleanup(blockedRuntimeNotices.reset)

	t.Run("private agent", func(t *testing.T) {
		ownerID := dbfx.User(t, "Notice Private Owner", "notice-private-owner-"+uuid.NewString()[:8]+"@multica.test")
		agentID := insertUnboundAgent(t, ctx, testWorkspaceID, "Private Unbound", ownerID, "private", "private")
		issueID := createMentionFixtureIssue(t, ctx, "Private mention leaves no runtime notice")
		// invocation_not_allowed, not target_unavailable: the deny branch
		// deliberately generalises so a non-invoker cannot enumerate the
		// target's state.
		if code := mentionAgentReasonCode(t, issueID, agentID); code != string(ReasonInvocationNotAllowed) {
			t.Fatalf("private agent: reason_code = %q, want invocation_not_allowed", code)
		}
		if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 0 {
			t.Fatalf("private agent left %d runtime notices, want 0", n)
		}
	})

	t.Run("agent in another workspace", func(t *testing.T) {
		foreignWorkspaceID := dbfx.Workspace(t, "Notice Foreign", "notice-foreign-"+uuid.NewString()[:8])
		agentID := insertUnboundAgent(t, ctx, foreignWorkspaceID, "Foreign Unbound", testUserID, "workspace", "public_to")
		issueID := createMentionFixtureIssue(t, ctx, "Foreign mention leaves no runtime notice")
		// The workspace lookup fails, and the refusal must not reveal that the
		// id exists elsewhere — so the same generic code, not
		// target_unavailable.
		if code := mentionAgentReasonCode(t, issueID, agentID); code != string(ReasonInvocationNotAllowed) {
			t.Fatalf("foreign agent: reason_code = %q, want invocation_not_allowed", code)
		}
		if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 0 {
			t.Fatalf("foreign agent left %d runtime notices, want 0", n)
		}
	})

	t.Run("archived agent", func(t *testing.T) {
		agentID := createUnboundMentionAgent(t, ctx, "Archived Unbound")
		if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, agentID); err != nil {
			t.Fatalf("archive agent: %v", err)
		}
		issueID := createMentionFixtureIssue(t, ctx, "Archived mention leaves no runtime notice")
		if code := mentionAgentReasonCode(t, issueID, agentID); code != string(ReasonTargetUnavailable) {
			t.Fatalf("archived agent: reason_code = %q, want target_unavailable", code)
		}
		if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 0 {
			t.Fatalf("archived agent left %d runtime notices, want 0", n)
		}
	})
}

func insertUnboundAgent(t *testing.T, ctx context.Context, workspaceID, name, ownerID, visibility, permissionMode string) string {
	t.Helper()
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config,
		                   runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
		VALUES ($1, $2, '', 'cloud', '{}'::jsonb, NULL, $3, $4, 1, $5)
		RETURNING id
	`, workspaceID, name, visibility, permissionMode, ownerID).Scan(&agentID); err != nil {
		t.Fatalf("insert unbound agent: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID)
	})
	return agentID
}

// postMentionComment posts one comment naming every agent ID and returns the
// decoded response.
func postMentionComment(t *testing.T, issueID string, agentIDs []string) CommentResponse {
	t.Helper()
	parts := make([]string, 0, len(agentIDs))
	for i, id := range agentIDs {
		parts = append(parts, fmt.Sprintf("[@A%d](mention://agent/%s)", i, id))
	}
	var posted CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments",
			map[string]any{"content": strings.Join(parts, " ")}), "id", issueID)).
		Want(http.StatusCreated).JSON(&posted)
	return posted
}

// One comment can name every refused agent in the workspace, and nothing
// upstream caps that: the body limit is 65536 characters, a mention costs about
// sixty. Without a bound here one request writes one system comment per
// mention; the cap folds the tail into a single aggregate that still says how
// many were left out.
func TestCommentMention_BlockedRuntimeNoticesAreCappedPerComment(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	blockedRuntimeNotices.reset()
	t.Cleanup(blockedRuntimeNotices.reset)

	agentIDs := make([]string, 0, maxBlockedRuntimeNoticesPerComment+1)
	for i := 0; i <= maxBlockedRuntimeNoticesPerComment; i++ {
		agentIDs = append(agentIDs, createUnboundMentionAgent(t, ctx, fmt.Sprintf("Capped Unbound %d", i)))
	}
	issueID := createMentionFixtureIssue(t, ctx, "Capped runtime notices")

	posted := postMentionComment(t, issueID, agentIDs)
	if len(posted.TriggerOutcomes) != len(agentIDs) {
		t.Fatalf("got %d trigger outcomes, want %d: %+v", len(posted.TriggerOutcomes), len(agentIDs), posted.TriggerOutcomes)
	}
	for _, o := range posted.TriggerOutcomes {
		if o.ReasonCode != ReasonAgentRuntimeRequired {
			t.Fatalf("outcome %+v: want agent_runtime_required (every target is unbound and invocable)", o)
		}
	}

	// 5 individual notices plus 1 aggregate: the refusal count is what the cap
	// must not lose, so the aggregate carries the remainder.
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != maxBlockedRuntimeNoticesPerComment {
		t.Fatalf("individual notices = %d, want %d", n, maxBlockedRuntimeNoticesPerComment)
	}
	aggregate := countMentionNotices(t, ctx, issueID, "more mentioned agent(s)")
	if aggregate != 1 {
		t.Fatalf("aggregate notices = %d, want 1", aggregate)
	}
	var content string
	if err := testPool.QueryRow(ctx, `
		SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'system'
		  AND content LIKE '%more mentioned agent(s)%'
		LIMIT 1`, issueID).Scan(&content); err != nil {
		t.Fatalf("read aggregate notice: %v", err)
	}
	if want := fmt.Sprintf("%d more mentioned agent(s)", 1); !strings.Contains(content, want) {
		t.Errorf("aggregate does not count the omitted targets (%q): %q", want, content)
	}
}

// The same refusal resolved again — an edited comment re-triggers, a quick
// action fires twice — must not append a second copy of a durable comment that
// is already on the issue. The window is the only thing that makes that true,
// so the counter-proof (window = 0 adds it again) is part of the test.
func TestCommentMention_BlockedRuntimeNoticeIsNotRepeated(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	blockedRuntimeNotices.reset()
	t.Cleanup(blockedRuntimeNotices.reset)

	agentID := createUnboundMentionAgent(t, ctx, "Repeated Unbound")
	issueID := createMentionFixtureIssue(t, ctx, "Repeated runtime notice")

	postMentionComment(t, issueID, []string{agentID})
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 1 {
		t.Fatalf("first mention: notices = %d, want 1", n)
	}

	postMentionComment(t, issueID, []string{agentID})
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 1 {
		t.Fatalf("repeat within the window: notices = %d, want 1", n)
	}

	// Counter-proof: the second post is only silent because of the window.
	previous := blockedRuntimeNoticeDedupWindow
	blockedRuntimeNoticeDedupWindow = 0
	t.Cleanup(func() { blockedRuntimeNoticeDedupWindow = previous })
	postMentionComment(t, issueID, []string{agentID})
	if n := countMentionNotices(t, ctx, issueID, "not bound to any runtime"); n != 2 {
		t.Fatalf("repeat after the window expired: notices = %d, want 2", n)
	}
}
