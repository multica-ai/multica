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

	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestNewWorkspaceSeedsBacklogAutoStartWhileLegacyKeepsParked(t *testing.T) {
	ctx := context.Background()

	// Create a brand-new workspace via HTTP handler: backlog defaults to auto-start.
	slug := fmt.Sprintf("parks-ws-%d", time.Now().UnixNano())
	req := newRequest(http.MethodPost, "/api/workspaces", map[string]any{
		"name": "Parks Workspace",
		"slug": slug,
	})
	w := httptest.NewRecorder()
	testHandler.CreateWorkspace(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateWorkspace: got %d (%s)", w.Code, w.Body.String())
	}
	var created WorkspaceResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, created.ID)
	})

	newWSID := parseUUID(created.ID)
	if issuestatus.IsParked(ctx, testHandler.Queries, newWSID, "backlog") {
		t.Fatalf("new workspace backlog should default to auto-start (parks_agent=false)")
	}

	// Legacy Ensure seeds backlog with parks_agent=true.
	seedTestCatalog(t)
	if !issuestatus.IsParked(ctx, testHandler.Queries, parseUUID(testWorkspaceID), "backlog") {
		t.Fatalf("legacy workspace backlog should default to parked (parks_agent=true)")
	}
}

func TestUpdateIssueStatusParksAgentAndWorkflowMutualExclusion(t *testing.T) {
	ctx := context.Background()
	seedTestCatalog(t)
	wsID := parseUUID(testWorkspaceID)

	entries, err := testHandler.Queries.ListIssueStatusEntries(ctx, db.ListIssueStatusEntriesParams{
		WorkspaceID:     wsID,
		IncludeArchived: false,
	})
	if err != nil {
		t.Fatalf("list statuses: %v", err)
	}
	byKey := make(map[string]db.IssueStatus, len(entries))
	for _, e := range entries {
		byKey[e.Key] = e
	}

	// Built-in backlog can toggle parks_agent.
	backlogID := uuidToString(byKey["backlog"].ID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `UPDATE issue_status SET parks_agent = TRUE WHERE id = $1`, byKey["backlog"].ID)
	})
	req := withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+backlogID, map[string]any{
		"parks_agent": false,
	}), "id", backlogID)
	w := httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("toggle backlog parks_agent=false: got %d (%s)", w.Code, w.Body.String())
	}
	if issuestatus.IsParked(ctx, testHandler.Queries, wsID, "backlog") {
		t.Fatalf("expected backlog to auto-start after toggling parks_agent=false")
	}

	// Built-in todo cannot be parked.
	todoID := uuidToString(byKey["todo"].ID)
	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+todoID, map[string]any{
		"parks_agent": true,
	}), "id", todoID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("todo parks_agent=true should fail 403, got %d (%s)", w.Code, w.Body.String())
	}

	// Custom non-terminal status can be created parked and blocks workflow handoffs.
	customName := fmt.Sprintf("Icebox %d", time.Now().UnixNano())
	req = newRequest(http.MethodPost, "/api/issue-statuses", map[string]any{
		"name":        customName,
		"category":    "unstarted",
		"color":       "#64748b",
		"parks_agent": true,
	})
	w = httptest.NewRecorder()
	testHandler.CreateIssueStatus(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create parked custom status: got %d (%s)", w.Code, w.Body.String())
	}
	var custom IssueStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &custom); err != nil {
		t.Fatalf("decode custom status: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_status WHERE id = $1`, parseUUID(custom.ID))
		_ = testHandler.Queries.RemoveStatusFromDefaultIssueWorkflow(ctx, db.RemoveStatusFromDefaultIssueWorkflowParams{
			WorkspaceID: wsID,
			StatusKey:   custom.Key,
		})
	})
	if !custom.ParksAgent {
		t.Fatalf("expected created custom status to have parks_agent=true")
	}

	// Creating a workflow with a handoff on that parked status must fail 400.
	wfPayload := map[string]any{
		"name": fmt.Sprintf("Parked handoff rejection %d", time.Now().UnixNano()),
		"steps": []map[string]any{
			{"status_key": "backlog"},
			{"status_key": "todo"},
			{"status_key": custom.Key, "handler": map[string]any{"type": "member", "id": testUserID}},
			{"status_key": "in_progress"},
			{"status_key": "in_review"},
			{"status_key": "done"},
			{"status_key": "cancelled"},
		},
	}
	req = newRequest(http.MethodPost, "/api/issue-workflows", wfPayload)
	w = httptest.NewRecorder()
	testHandler.CreateIssueWorkflow(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("workflow handoff on parked status should fail 400, got %d (%s)", w.Code, w.Body.String())
	}

	// Unpark the custom status, save the workflow with handoff, then try re-parking: must 409.
	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+custom.ID, map[string]any{
		"parks_agent": false,
	}), "id", custom.ID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unpark custom status: got %d (%s)", w.Code, w.Body.String())
	}
	req = newRequest(http.MethodPost, "/api/issue-workflows", wfPayload)
	w = httptest.NewRecorder()
	testHandler.CreateIssueWorkflow(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create workflow on unparked status: got %d (%s)", w.Code, w.Body.String())
	}
	var wf struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &wf); err != nil {
		t.Fatalf("decode workflow: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_workflow WHERE id = $1`, parseUUID(wf.ID))
	})

	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+custom.ID, map[string]any{
		"parks_agent": true,
	}), "id", custom.ID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "status_has_workflow_handoff") {
		t.Fatalf("re-parking handoff status should fail 409 status_has_workflow_handoff, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestCreateIssueHonorsStatusParksAgentAndSuppressRun(t *testing.T) {
	ctx := context.Background()
	seedTestCatalog(t)
	wsID := parseUUID(testWorkspaceID)

	// Create a runnable test agent in the shared workspace.
	var runtimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, owner_id)
		VALUES ($1, $2, 'parks-test-rt', 'local', 'claude', 'online', 'test', $3)
		RETURNING id::text
	`, wsID, fmt.Sprintf("daemon-parks-%d", time.Now().UnixNano()), parseUUID(testUserID)).Scan(&runtimeID); err != nil {
		t.Fatalf("insert runtime: %v", err)
	}
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility, owner_id)
		VALUES ($1, 'Parks Test Agent', 'local', '{}', $2, 'workspace', $3)
		RETURNING id::text
	`, wsID, parseUUID(runtimeID), parseUUID(testUserID)).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE agent_id = $1`, parseUUID(agentID))
		_, _ = testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, parseUUID(agentID))
		_, _ = testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, parseUUID(runtimeID))
	})

	// 1. Parked backlog create returns deferred outcome and enqueues no task.
	req := newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":         fmt.Sprintf("Parked issue %d", time.Now().UnixNano()),
		"status":        "backlog",
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create parked issue: got %d (%s)", w.Code, w.Body.String())
	}
	var parkedIssue IssueResponse
	if err := json.Unmarshal(w.Body.Bytes(), &parkedIssue); err != nil {
		t.Fatalf("decode parked issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(parkedIssue.ID))
	})
	if parkedIssue.RunOutcome == nil || parkedIssue.RunOutcome.ReasonCode != "deferred" {
		t.Fatalf("expected deferred run_outcome for parked create, got %+v", parkedIssue.RunOutcome)
	}

	// 2. Flip backlog to auto-start: existing parked issue must NOT be triggered.
	_, err := testPool.Exec(ctx, `UPDATE issue_status SET parks_agent = FALSE WHERE workspace_id = $1 AND key = 'backlog'`, wsID)
	if err != nil {
		t.Fatalf("unpark backlog: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `UPDATE issue_status SET parks_agent = TRUE WHERE workspace_id = $1 AND key = 'backlog'`, wsID)
	})
	var existingTasks int
	if err := testPool.QueryRow(ctx, `SELECT COUNT(*) FROM agent_task_queue WHERE issue_id = $1`, parseUUID(parkedIssue.ID)).Scan(&existingTasks); err != nil {
		t.Fatalf("count existing tasks: %v", err)
	}
	if existingTasks != 0 {
		t.Fatalf("existing parked issue must not be triggered retroactively, found %d tasks", existingTasks)
	}

	// 3. New create in auto-start backlog enqueues a task unless suppress_run=true.
	req = newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":         fmt.Sprintf("Auto-start backlog %d", time.Now().UnixNano()),
		"status":        "backlog",
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	w = httptest.NewRecorder()
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create auto-start backlog issue: got %d (%s)", w.Code, w.Body.String())
	}
	var autoIssue IssueResponse
	if err := json.Unmarshal(w.Body.Bytes(), &autoIssue); err != nil {
		t.Fatalf("decode auto issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(autoIssue.ID))
	})
	if autoIssue.RunOutcome == nil || autoIssue.RunOutcome.Status != DispatchQueued {
		t.Fatalf("expected queued run_outcome for auto-start backlog create, got %+v", autoIssue.RunOutcome)
	}

	// 4. Create with suppress_run=true does NOT enqueue a task.
	req = newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":         fmt.Sprintf("Suppressed backlog %d", time.Now().UnixNano()),
		"status":        "backlog",
		"assignee_type": "agent",
		"assignee_id":   agentID,
		"suppress_run":  true,
	})
	w = httptest.NewRecorder()
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create suppressed issue: got %d (%s)", w.Code, w.Body.String())
	}
	var suppressedIssue IssueResponse
	if err := json.Unmarshal(w.Body.Bytes(), &suppressedIssue); err != nil {
		t.Fatalf("decode suppressed issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(suppressedIssue.ID))
	})
	if suppressedIssue.RunOutcome == nil || suppressedIssue.RunOutcome.Status != DispatchDeferred || suppressedIssue.RunOutcome.ReasonCode != ReasonRunSuppressed {
		t.Fatalf("expected deferred/suppressed run_outcome when suppress_run=true, got %+v", suppressedIssue.RunOutcome)
	}
}
