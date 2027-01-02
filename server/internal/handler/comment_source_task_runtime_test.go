package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCommentSourceTaskRuntimeHydration(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	issueA := createIssueForTimeline(t, "Issue A receiving cross-issue comment")
	issueB := createIssueForTimeline(t, "Issue B owning authoring task")

	runtimeID := dbfx.Runtime(t, "Cross-issue Runtime", testutil.Cols{
		"custom_name":  "Runner Mac",
		"provider":     "codex",
		"runtime_mode": "local",
		"owner_id":     testUserID,
		"status":       "online",
	})
	agentID := dbfx.Agent(t, "Cross-issue Smart Agent", runtimeID, testutil.Cols{
		"share_runtime":  false,
		"model":          "template-model",
		"thinking_level": "high",
	})
	hintJSON := `{"kind":"agent","should_show":false,"runtime_name":"Cross-issue Runtime","model_label":"gpt-5.4","source":"saved"}`
	taskOnB := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":               runtimeID,
		"issue_id":                 issueB,
		"status":                   "completed",
		"effective_model":          "gpt-5.4",
		"effective_thinking_level": "",
		"runtime_config_hint":      hintJSON,
		"originator_user_id":       testUserID,
		"accountable_user_id":      testUserID,
	})

	commentID := uuid.NewString()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, source_task_id)
		VALUES ($1, $2, $3, 'agent', $4, 'Cross-issue reply', 'comment', $5)
	`, commentID, issueA, testWorkspaceID, agentID, taskOnB); err != nil {
		t.Fatalf("insert cross-issue comment: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM comment WHERE id = $1`, commentID)
	})

	assertSnapshot := func(t *testing.T, got *CommentSourceTaskRuntime) {
		t.Helper()
		if got == nil {
			t.Fatalf("expected source_task_runtime, got nil")
		}
		if got.RuntimeID != runtimeID {
			t.Errorf("runtime_id = %q, want %q", got.RuntimeID, runtimeID)
		}
		if got.RuntimeName != "Cross-issue Runtime" {
			t.Errorf("runtime_name = %q, want Cross-issue Runtime", got.RuntimeName)
		}
		if got.RuntimeCustomName != "Runner Mac" {
			t.Errorf("runtime_custom_name = %q, want Runner Mac", got.RuntimeCustomName)
		}
		if got.RuntimeProvider != "codex" {
			t.Errorf("runtime_provider = %q, want codex", got.RuntimeProvider)
		}
		if got.RuntimeMode != "local" {
			t.Errorf("runtime_mode = %q, want local", got.RuntimeMode)
		}
		if got.RuntimeOwnerID == nil || *got.RuntimeOwnerID != testUserID {
			t.Errorf("runtime_owner_id = %v, want %q", got.RuntimeOwnerID, testUserID)
		}
		if got.RuntimeStatus != "online" {
			t.Errorf("runtime_status = %q, want online", got.RuntimeStatus)
		}
		if got.EffectiveModel != "gpt-5.4" {
			t.Errorf("effective_model = %q, want gpt-5.4", got.EffectiveModel)
		}
		if got.EffectiveThinkingLevel != "" {
			t.Errorf("effective_thinking_level = %q, want empty", got.EffectiveThinkingLevel)
		}
		if got.RuntimeConfigHint == nil || got.RuntimeConfigHint.ModelLabel != "gpt-5.4" {
			t.Errorf("runtime_config_hint = %+v, want model_label gpt-5.4", got.RuntimeConfigHint)
		}
	}

	t.Run("ListTimeline hydrates cross-issue source_task_runtime", func(t *testing.T) {
		entries, status := fetchTimeline(t, issueA)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		var found *TimelineEntry
		for i := range entries {
			if entries[i].ID == commentID {
				found = &entries[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("comment %s missing from timeline", commentID)
		}
		assertSnapshot(t, found.SourceTaskRuntime)
	})

	t.Run("ListComments hydrates non-compact and omits compact", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := newRequest("GET", "/api/issues/"+issueA+"/comments", nil)
		req = withURLParam(req, "id", issueA)
		testHandler.ListComments(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("ListComments status = %d: %s", w.Code, w.Body.String())
		}
		var full []CommentResponse
		if err := json.NewDecoder(w.Body).Decode(&full); err != nil {
			t.Fatalf("decode full comments: %v", err)
		}
		var found *CommentResponse
		for i := range full {
			if full[i].ID == commentID {
				found = &full[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("comment %s missing from full ListComments", commentID)
		}
		assertSnapshot(t, found.SourceTaskRuntime)

		cw := httptest.NewRecorder()
		creq := newRequest("GET", "/api/issues/"+issueA+"/comments?compact=true", nil)
		creq = withURLParam(creq, "id", issueA)
		testHandler.ListComments(cw, creq)
		if cw.Code != http.StatusOK {
			t.Fatalf("compact ListComments status = %d: %s", cw.Code, cw.Body.String())
		}
		var compact []CommentResponse
		if err := json.NewDecoder(cw.Body).Decode(&compact); err != nil {
			t.Fatalf("decode compact comments: %v", err)
		}
		for i := range compact {
			if compact[i].ID == commentID && compact[i].SourceTaskRuntime != nil {
				t.Fatalf("compact ListComments leaked source_task_runtime: %+v", compact[i].SourceTaskRuntime)
			}
		}
	})

	t.Run("cross-workspace task is never exposed", func(t *testing.T) {
		otherWS := uuid.NewString()
		otherUser := uuid.NewString()
		otherSlug := "other-ws-" + otherWS[:8]
		if _, err := testPool.Exec(ctx, `
			INSERT INTO "user" (id, email, name) VALUES ($1, $2, 'Other User')
		`, otherUser, otherSlug+"@example.test"); err != nil {
			t.Fatalf("insert other user: %v", err)
		}
		if _, err := testPool.Exec(ctx, `
			INSERT INTO workspace (id, name, slug, issue_prefix) VALUES ($1, 'Other WS', $2, 'OTH')
		`, otherWS, otherSlug); err != nil {
			t.Fatalf("insert other workspace: %v", err)
		}
		otherRuntime := uuid.NewString()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_runtime (id, workspace_id, name, runtime_mode, provider, status, owner_id)
			VALUES ($1, $2, 'Foreign Secret Runtime', 'local', 'codex', 'online', $3)
		`, otherRuntime, otherWS, otherUser); err != nil {
			t.Fatalf("insert other runtime: %v", err)
		}
		otherAgent := uuid.NewString()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent (id, workspace_id, runtime_id, name, runtime_mode, owner_id)
			VALUES ($1, $2, $3, 'Foreign Agent', 'local', $4)
		`, otherAgent, otherWS, otherRuntime, otherUser); err != nil {
			t.Fatalf("insert other agent: %v", err)
		}
		otherTask := uuid.NewString()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, effective_model)
			VALUES ($1, $2, $3, 'completed', 'secret-model')
		`, otherTask, otherAgent, otherRuntime); err != nil {
			t.Fatalf("insert other task: %v", err)
		}
		foreignComment := uuid.NewString()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, source_task_id)
			VALUES ($1, $2, $3, 'agent', $4, 'Foreign task pointer', 'comment', $5)
		`, foreignComment, issueA, testWorkspaceID, agentID, otherTask); err != nil {
			t.Fatalf("insert foreign comment: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(ctx, `DELETE FROM comment WHERE id = $1`, foreignComment)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE id = $1`, otherTask)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, otherAgent)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, otherRuntime)
			_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, otherWS)
			_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, otherUser)
		})

		entries, status := fetchTimeline(t, issueA)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		for i := range entries {
			if entries[i].ID == foreignComment && entries[i].SourceTaskRuntime != nil {
				t.Fatalf("leaked cross-workspace source_task_runtime: %+v", entries[i].SourceTaskRuntime)
			}
		}
	})
}
