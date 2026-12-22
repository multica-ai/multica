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
	"github.com/multica-ai/multica/server/internal/testutil"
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
		_, _ = testPool.Exec(ctx, testutil.DeleteWorkspaceByID, created.ID)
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

	// A description may ride along with backlog's parks_agent in one request.
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `UPDATE issue_status SET description = $1 WHERE id = $2`, byKey["backlog"].Description, byKey["backlog"].ID)
	})
	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+backlogID, map[string]any{
		"description": "Exit: triaged.",
		"parks_agent": true,
	}), "id", backlogID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("backlog description + parks_agent=true: got %d (%s)", w.Code, w.Body.String())
	}
	backlog, err := testHandler.Queries.GetIssueStatusEntryByKey(ctx, db.GetIssueStatusEntryByKeyParams{WorkspaceID: wsID, Key: "backlog"})
	if err != nil {
		t.Fatalf("reload backlog: %v", err)
	}
	if backlog.Description != "Exit: triaged." || !issuestatus.IsParked(ctx, testHandler.Queries, wsID, "backlog") {
		t.Fatalf("expected backlog description and parking both saved, got %+v", backlog)
	}

	// On any other built-in, parks_agent still refuses the whole request.
	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+todoID, map[string]any{
		"description": "Exit: picked up.",
		"parks_agent": true,
	}), "id", todoID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("todo description + parks_agent should fail 403, got %d (%s)", w.Code, w.Body.String())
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

	agentID := createParksTestAgent(t)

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

func TestWorkflowHandoffSingleColumnAndLegacyTerminalCompatibility(t *testing.T) {
	ctx := context.Background()
	seedTestCatalog(t)
	wsID := parseUUID(testWorkspaceID)

	// Create a custom parked status and a custom terminal (done) status.
	createStatus := func(name, category string, parksAgent bool) IssueStatusResponse {
		req := newRequest(http.MethodPost, "/api/issue-statuses", map[string]any{
			"name":        name,
			"category":    category,
			"color":       "#64748b",
			"parks_agent": parksAgent,
		})
		w := httptest.NewRecorder()
		testHandler.CreateIssueStatus(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("create status %s: got %d (%s)", name, w.Code, w.Body.String())
		}
		var out IssueStatusResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode status %s: %v", name, err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(ctx, `DELETE FROM issue_status WHERE id = $1`, parseUUID(out.ID))
			_ = testHandler.Queries.RemoveStatusFromDefaultIssueWorkflow(ctx, db.RemoveStatusFromDefaultIssueWorkflowParams{
				WorkspaceID: wsID,
				StatusKey:   out.Key,
			})
		})
		return out
	}

	suffix := time.Now().UnixNano()
	customParked := createStatus(fmt.Sprintf("Icebox PUT %d", suffix), "unstarted", true)
	customDone := createStatus(fmt.Sprintf("Shipped PUT %d", suffix), "done", false)

	// Create a workflow containing backlog (parked), customParked, and customDone.
	wfReq := newRequest(http.MethodPost, "/api/issue-workflows", map[string]any{
		"name": fmt.Sprintf("Handoff Guard %d", suffix),
		"steps": []map[string]any{
			{"status_key": "backlog"},
			{"status_key": "todo"},
			{"status_key": customParked.Key},
			{"status_key": "in_progress"},
			{"status_key": customDone.Key},
			{"status_key": "done"},
			{"status_key": "cancelled"},
		},
	})
	w := httptest.NewRecorder()
	testHandler.CreateIssueWorkflow(w, wfReq)
	if w.Code != http.StatusCreated {
		t.Fatalf("create workflow: got %d (%s)", w.Code, w.Body.String())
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

	// Create a project using this workflow to also exercise copy_for_project_id.
	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title, workflow_id)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, wsID, fmt.Sprintf("Handoff Copy Project %d", suffix), parseUUID(wf.ID)).Scan(&projectID); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM project WHERE id = $1`, parseUUID(projectID))
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_workflow WHERE workspace_id = $1 AND name LIKE $2`, wsID, fmt.Sprintf("Handoff Guard %d%%", suffix))
	})

	// Single-column PUT must reject parked backlog, custom parked, and custom terminal
	// both directly and via copy_for_project_id.
	for _, statusKey := range []string{"backlog", customParked.Key, customDone.Key} {
		for _, copyFor := range []string{"", projectID} {
			body := map[string]any{
				"handler": map[string]any{"type": "member", "id": testUserID},
			}
			if copyFor != "" {
				body["copy_for_project_id"] = copyFor
			}
			putReq := withURLParams(
				newRequest(http.MethodPut, fmt.Sprintf("/api/issue-workflows/%s/steps/%s/handoff", wf.ID, statusKey), body),
				"id", wf.ID, "status", statusKey,
			)
			putW := httptest.NewRecorder()
			testHandler.SetIssueWorkflowHandoff(putW, putReq)
			if putW.Code != http.StatusBadRequest || !strings.Contains(putW.Body.String(), "invalid_handoff") {
				t.Fatalf("PUT handoff status=%s copyFor=%q: got %d (%s), want 400 invalid_handoff", statusKey, copyFor, putW.Code, putW.Body.String())
			}
		}
	}

	// Simulate a legacy workflow row carrying a pre-existing handoff on customDone.
	legacyStepsJSON, err := json.Marshal([]map[string]any{
		{"status_key": "backlog"},
		{"status_key": "todo"},
		{"status_key": customDone.Key, "handler": map[string]any{"type": "member", "id": testUserID}},
		{"status_key": "done"},
		{"status_key": "cancelled"},
	})
	if err != nil {
		t.Fatalf("marshal legacy steps: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE issue_workflow SET steps = $2 WHERE id = $1`, parseUUID(wf.ID), legacyStepsJSON); err != nil {
		t.Fatalf("seed legacy terminal handoff: %v", err)
	}

	// Renaming the legacy workflow without changing its legacy terminal handoff must succeed.
	renameReq := withURLParam(newRequest(http.MethodPatch, "/api/issue-workflows/"+wf.ID, map[string]any{
		"name": fmt.Sprintf("Handoff Guard Renamed %d", suffix),
		"steps": []map[string]any{
			{"status_key": "backlog"},
			{"status_key": "todo"},
			{"status_key": customDone.Key, "handler": map[string]any{"type": "member", "id": testUserID}},
			{"status_key": "done"},
			{"status_key": "cancelled"},
		},
	}), "id", wf.ID)
	renameW := httptest.NewRecorder()
	testHandler.UpdateIssueWorkflow(renameW, renameReq)
	if renameW.Code != http.StatusOK {
		t.Fatalf("rename legacy workflow with unchanged custom-terminal handoff: got %d (%s), want 200", renameW.Code, renameW.Body.String())
	}

	// Clearing the legacy handoff via single-column PUT must also succeed.
	clearReq := withURLParams(
		newRequest(http.MethodPut, fmt.Sprintf("/api/issue-workflows/%s/steps/%s/handoff", wf.ID, customDone.Key), map[string]any{
			"handler": map[string]any{"type": "none"},
		}),
		"id", wf.ID, "status", customDone.Key,
	)
	clearW := httptest.NewRecorder()
	testHandler.SetIssueWorkflowHandoff(clearW, clearReq)
	if clearW.Code != http.StatusOK {
		t.Fatalf("clear legacy custom-terminal handoff: got %d (%s), want 200", clearW.Code, clearW.Body.String())
	}
}

func TestTerminalStatusesNeverTriggerAgentOrSquadRuns(t *testing.T) {
	ctx := context.Background()
	seedTestCatalog(t)
	wsID := parseUUID(testWorkspaceID)
	suffix := time.Now().UnixNano()

	// Create a ready agent and a ready squad whose leader is that agent.
	var runtimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, owner_id)
		VALUES ($1, $2, 'term-test-rt', 'local', 'claude', 'online', 'test', $3)
		RETURNING id::text
	`, wsID, fmt.Sprintf("daemon-term-%d", suffix), parseUUID(testUserID)).Scan(&runtimeID); err != nil {
		t.Fatalf("insert runtime: %v", err)
	}
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility, owner_id)
		VALUES ($1, 'Terminal Test Agent', 'local', '{}', $2, 'workspace', $3)
		RETURNING id::text
	`, wsID, parseUUID(runtimeID), parseUUID(testUserID)).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	var squadID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, $2, '', $3, $4)
		RETURNING id::text
	`, wsID, fmt.Sprintf("Terminal Test Squad %d", suffix), parseUUID(agentID), parseUUID(testUserID)).Scan(&squadID); err != nil {
		t.Fatalf("insert squad: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE agent_id = $1`, parseUUID(agentID))
		_, _ = testPool.Exec(ctx, `DELETE FROM squad WHERE id = $1`, parseUUID(squadID))
		_, _ = testPool.Exec(ctx, testutil.DeleteAgentByID, parseUUID(agentID))
		_, _ = testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, parseUUID(runtimeID))
	})

	createTerminal := func(name, category string) string {
		req := newRequest(http.MethodPost, "/api/issue-statuses", map[string]any{
			"name":     name,
			"category": category,
			"color":    "#22c55e",
		})
		w := httptest.NewRecorder()
		testHandler.CreateIssueStatus(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("create terminal status %s: got %d (%s)", name, w.Code, w.Body.String())
		}
		var out IssueStatusResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode terminal status: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(ctx, `DELETE FROM issue_status WHERE id = $1`, parseUUID(out.ID))
			_ = testHandler.Queries.RemoveStatusFromDefaultIssueWorkflow(ctx, db.RemoveStatusFromDefaultIssueWorkflowParams{
				WorkspaceID: wsID,
				StatusKey:   out.Key,
			})
		})
		return out.Key
	}

	customDoneKey := createTerminal(fmt.Sprintf("Shipped Term %d", suffix), "done")
	customClosedKey := createTerminal(fmt.Sprintf("WontFix Term %d", suffix), "closed")

	statuses := []string{"done", "cancelled", customDoneKey, customClosedKey}
	assignees := []struct {
		typ string
		id  string
	}{
		{typ: "agent", id: agentID},
		{typ: "squad", id: squadID},
	}

	for _, statusKey := range statuses {
		for _, target := range assignees {
			t.Run(fmt.Sprintf("%s/%s", statusKey, target.typ), func(t *testing.T) {
				// 1. Preview create -> 0 runs.
				prevReq := newRequest(http.MethodPost, "/api/issues/preview-trigger", map[string]any{
					"is_create":     true,
					"status":        statusKey,
					"assignee_type": target.typ,
					"assignee_id":   target.id,
				})
				prevW := httptest.NewRecorder()
				testHandler.PreviewIssueTrigger(prevW, prevReq)
				if prevW.Code != http.StatusOK {
					t.Fatalf("preview create: %d %s", prevW.Code, prevW.Body.String())
				}
				var preview IssueTriggerPreviewResponse
				if err := json.Unmarshal(prevW.Body.Bytes(), &preview); err != nil {
					t.Fatalf("decode preview: %v", err)
				}
				if preview.TotalCount != 0 {
					t.Fatalf("preview create in %s for %s: total_count = %d, want 0", statusKey, target.typ, preview.TotalCount)
				}

				// 2. Create directly with assignee -> 0 tasks.
				createReq := newRequest(http.MethodPost, "/api/issues", map[string]any{
					"title":         fmt.Sprintf("Terminal create %s %s %d", statusKey, target.typ, suffix),
					"status":        statusKey,
					"assignee_type": target.typ,
					"assignee_id":   target.id,
				})
				createW := httptest.NewRecorder()
				testHandler.CreateIssue(createW, createReq)
				if createW.Code != http.StatusCreated {
					t.Fatalf("create assigned in %s: %d %s", statusKey, createW.Code, createW.Body.String())
				}
				var created IssueResponse
				if err := json.Unmarshal(createW.Body.Bytes(), &created); err != nil {
					t.Fatalf("decode created: %v", err)
				}
				t.Cleanup(func() {
					_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(created.ID))
				})
				var tasks int
				if err := testPool.QueryRow(ctx, `SELECT COUNT(*) FROM agent_task_queue WHERE issue_id = $1`, parseUUID(created.ID)).Scan(&tasks); err != nil {
					t.Fatalf("count create tasks: %v", err)
				}
				if tasks != 0 {
					t.Fatalf("create assigned in %s for %s enqueued %d tasks, want 0", statusKey, target.typ, tasks)
				}

				// 3. Create unassigned, then preview assign & update assign -> 0 tasks.
				unassignedReq := newRequest(http.MethodPost, "/api/issues", map[string]any{
					"title":  fmt.Sprintf("Terminal assign %s %s %d", statusKey, target.typ, suffix),
					"status": statusKey,
				})
				unassignedW := httptest.NewRecorder()
				testHandler.CreateIssue(unassignedW, unassignedReq)
				if unassignedW.Code != http.StatusCreated {
					t.Fatalf("create unassigned in %s: %d %s", statusKey, unassignedW.Code, unassignedW.Body.String())
				}
				var unassigned IssueResponse
				if err := json.Unmarshal(unassignedW.Body.Bytes(), &unassigned); err != nil {
					t.Fatalf("decode unassigned: %v", err)
				}
				t.Cleanup(func() {
					_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(unassigned.ID))
				})

				prevAssignReq := newRequest(http.MethodPost, "/api/issues/preview-trigger", map[string]any{
					"issue_ids":     []string{unassigned.ID},
					"assignee_type": target.typ,
					"assignee_id":   target.id,
				})
				prevAssignW := httptest.NewRecorder()
				testHandler.PreviewIssueTrigger(prevAssignW, prevAssignReq)
				if prevAssignW.Code != http.StatusOK {
					t.Fatalf("preview assign: %d %s", prevAssignW.Code, prevAssignW.Body.String())
				}
				var assignPreview IssueTriggerPreviewResponse
				if err := json.Unmarshal(prevAssignW.Body.Bytes(), &assignPreview); err != nil {
					t.Fatalf("decode assign preview: %v", err)
				}
				if assignPreview.TotalCount != 0 {
					t.Fatalf("preview assign in %s for %s: total_count = %d, want 0", statusKey, target.typ, assignPreview.TotalCount)
				}

				assignReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+unassigned.ID, map[string]any{
					"assignee_type": target.typ,
					"assignee_id":   target.id,
				}), "id", unassigned.ID)
				assignW := httptest.NewRecorder()
				testHandler.UpdateIssue(assignW, assignReq)
				if assignW.Code != http.StatusOK {
					t.Fatalf("assign in %s: %d %s", statusKey, assignW.Code, assignW.Body.String())
				}
				if err := testPool.QueryRow(ctx, `SELECT COUNT(*) FROM agent_task_queue WHERE issue_id = $1`, parseUUID(unassigned.ID)).Scan(&tasks); err != nil {
					t.Fatalf("count assign tasks: %v", err)
				}
				if tasks != 0 {
					t.Fatalf("assign in %s for %s enqueued %d tasks, want 0", statusKey, target.typ, tasks)
				}
			})
		}
	}
}

// createParksTestAgent creates a runnable agent in the shared workspace and
// removes it, with its queued tasks, after the test.
func createParksTestAgent(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	wsID := parseUUID(testWorkspaceID)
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
		_, _ = testPool.Exec(ctx, testutil.DeleteAgentByID, parseUUID(agentID))
		_, _ = testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, parseUUID(runtimeID))
	})
	return agentID
}

// Migration 842 adds parks_agent without a backfill, so every status that
// existed before it holds NULL. An unconfigured backlog must keep parking
// agents, and turning auto-start on for it must stamp parks_agent_disabled_at
// like an explicit TRUE -> FALSE flip does.
func TestUnconfiguredBacklogStaysParkedAndTogglesLikeAnExplicitOne(t *testing.T) {
	ctx := context.Background()
	seedTestCatalog(t)
	wsID := parseUUID(testWorkspaceID)
	backlog, err := testHandler.Queries.GetIssueStatusEntryByKey(ctx, db.GetIssueStatusEntryByKeyParams{
		WorkspaceID: wsID,
		Key:         "backlog",
	})
	if err != nil {
		t.Fatalf("load backlog: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `UPDATE issue_status SET parks_agent = TRUE WHERE id = $1`, backlog.ID)
	})
	if _, err := testPool.Exec(ctx, `UPDATE issue_status SET parks_agent = NULL WHERE id = $1`, backlog.ID); err != nil {
		t.Fatalf("clear backlog parks_agent: %v", err)
	}
	backlog, err = testHandler.Queries.GetIssueStatusEntryByKey(ctx, db.GetIssueStatusEntryByKeyParams{
		WorkspaceID: wsID,
		Key:         "backlog",
	})
	if err != nil {
		t.Fatalf("reload backlog: %v", err)
	}
	if backlog.ParksAgent.Valid {
		t.Fatalf("backlog parks_agent = %+v, want NULL", backlog.ParksAgent)
	}
	if !issueStatusToResponse(backlog).ParksAgent {
		t.Fatal("unconfigured backlog should be reported as parked")
	}

	// Assigning an agent on create must not start a run.
	agentID := createParksTestAgent(t)
	req := newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title":         fmt.Sprintf("Unconfigured backlog %d", time.Now().UnixNano()),
		"status":        "backlog",
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create issue: got %d (%s)", w.Code, w.Body.String())
	}
	var issue IssueResponse
	if err := json.Unmarshal(w.Body.Bytes(), &issue); err != nil {
		t.Fatalf("decode issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, parseUUID(issue.ID))
	})
	if issue.RunOutcome == nil || issue.RunOutcome.ReasonCode != "deferred" {
		t.Fatalf("expected deferred run_outcome in unconfigured backlog, got %+v", issue.RunOutcome)
	}
	var tasks int
	if err := testPool.QueryRow(ctx, `SELECT COUNT(*) FROM agent_task_queue WHERE issue_id = $1`, parseUUID(issue.ID)).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if tasks != 0 {
		t.Fatalf("unconfigured backlog enqueued %d task(s), want 0", tasks)
	}

	// Turning auto-start on goes through the parking-off trigger branch.
	backlogID := uuidToString(backlog.ID)
	req = withURLParam(newRequest(http.MethodPatch, "/api/issue-statuses/"+backlogID, map[string]any{
		"parks_agent": false,
	}), "id", backlogID)
	w = httptest.NewRecorder()
	testHandler.UpdateIssueStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("toggle backlog parks_agent=false: got %d (%s)", w.Code, w.Body.String())
	}
	var parksAgent *bool
	var disabledAt *time.Time
	if err := testPool.QueryRow(ctx, `SELECT parks_agent, parks_agent_disabled_at FROM issue_status WHERE id = $1`, backlog.ID).Scan(&parksAgent, &disabledAt); err != nil {
		t.Fatalf("read backlog: %v", err)
	}
	if parksAgent == nil || *parksAgent {
		t.Fatalf("backlog parks_agent = %v, want false", parksAgent)
	}
	if disabledAt == nil {
		t.Fatal("turning auto-start on for an unconfigured backlog should stamp parks_agent_disabled_at")
	}
	if issuestatus.IsParked(ctx, testHandler.Queries, wsID, "backlog") {
		t.Fatal("backlog should auto-start after toggling parks_agent=false")
	}
}
