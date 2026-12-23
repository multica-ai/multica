package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func issueSnapshotJSONWithStatus(t *testing.T, version int, title, description, status string) string {
	t.Helper()
	fields := map[string]any{
		"v":                  version,
		"title_sha256":       sha256Hex(title),
		"description_sha256": sha256Hex(description),
	}
	if status != "" {
		fields["status"] = status
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return string(raw)
}

// TestClaimTaskByRuntime_StatusTransitionPolicy covers the configurable phase
// reset: only an explicit from -> to pair matching the prior run's final
// status and the issue's current status starts a fresh session, while the
// previous workdir remains reusable.
func TestClaimTaskByRuntime_StatusTransitionPolicy(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	const matchingConfig = `{"fresh_session_status_transitions":[{"from":"in_review","to":"in_progress"}]}`

	cases := []struct {
		name        string
		config      string
		priorStatus string
		wantSession bool
	}{
		{
			name:        "matching transition starts fresh",
			config:      matchingConfig,
			priorStatus: "in_review",
			wantSession: false,
		},
		{
			name:        "omitted policy keeps session",
			priorStatus: "in_review",
			wantSession: true,
		},
		{
			name:        "nonmatching destination keeps session",
			config:      `{"fresh_session_status_transitions":[{"from":"in_review","to":"todo"}]}`,
			priorStatus: "in_review",
			wantSession: true,
		},
		{
			name:        "unchanged status keeps session",
			config:      matchingConfig,
			priorStatus: "in_progress",
			wantSession: true,
		},
		{
			name:        "snapshot without status keeps session",
			config:      matchingConfig,
			priorStatus: "",
			wantSession: true,
		},
		{
			name:        "malformed stored policy keeps session",
			config:      `{"fresh_session_status_transitions":"in_review"}`,
			priorStatus: "in_review",
			wantSession: true,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			runtimeID := createClaimReclaimRuntime(t, ctx, fmt.Sprintf("status transition runtime %d", i))
			name := fmt.Sprintf("status transition agent %d", i)
			agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, name)

			if tc.config != "" {
				dbfx.Exec(t, `UPDATE agent SET runtime_config = $1::jsonb WHERE id = $2`, tc.config, agentID)
			}
			seedPriorRunWithSnapshot(t, agentID, runtimeID, issueID,
				issueSnapshotJSONWithStatus(t, issueSnapshotVersion, name+" issue", "", tc.priorStatus))
			createCommentTriggeredClaimTask(t, ctx, agentID, runtimeID, issueID, nil)

			resp := claimCommentTask(t, runtimeID, fmt.Sprintf("status-transition-%d", i))
			if tc.wantSession {
				if resp.Task.PriorSessionID == "" {
					t.Fatalf("expected the prior session to resume, got empty prior_session_id")
				}
				if !resp.Task.IssueStateDeltaKnown {
					t.Errorf("resumed run should still report its issue delta")
				}
			} else {
				if resp.Task.PriorSessionID != "" {
					t.Fatalf("policy should start a fresh session, got prior_session_id=%q", resp.Task.PriorSessionID)
				}
				if resp.Task.IssueStateDeltaKnown {
					t.Errorf("fresh-session run must not report a delta against the abandoned session")
				}
				if resp.Task.PriorWorkDir != "/tmp/prior-run-workdir" {
					t.Errorf("prior_work_dir = %q, want the reusable prior workdir", resp.Task.PriorWorkDir)
				}
			}
			if resp.Task.IssueStatus != "in_progress" {
				t.Errorf("issue_status = %q, want in_progress", resp.Task.IssueStatus)
			}
		})
	}
}

// TestCompleteTask_RefreshesIssueSnapshotStatus verifies that a completed run
// replaces the snapshot's status with the status it left behind, while the
// title/description hashes remain the ones the run was handed at claim time.
func TestCompleteTask_RefreshesIssueSnapshotStatus(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "snapshot completion status runtime")
	const name = "snapshot completion status agent"
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, name)

	taskID, _ := createCommentTriggeredClaimTask(t, ctx, agentID, runtimeID, issueID, nil)
	claimCommentTask(t, runtimeID, "snapshot-completion-status")
	if _, err := testHandler.TaskService.StartTask(ctx, parseUUID(taskID)); err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	dbfx.Exec(t, `UPDATE issue SET status = 'in_review' WHERE id = $1`, issueID)

	if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(taskID),
		[]byte(`{"output":"done"}`), "review-session", "/tmp/review-workdir", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}

	var raw []byte
	if err := testPool.QueryRow(ctx, `SELECT issue_snapshot FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw); err != nil {
		t.Fatalf("read back issue_snapshot: %v", err)
	}
	stored, ok := decodeIssueStateSnapshot(raw)
	if !ok {
		t.Fatalf("completed task snapshot is not decodable: %s", string(raw))
	}
	if stored.Status != "in_review" {
		t.Errorf("snapshot status = %q, want in_review", stored.Status)
	}
	if stored.TitleSHA256 != sha256Hex(name+" issue") {
		t.Errorf("completion changed the title hash; title must stay anchored to claim time")
	}
	if stored.DescriptionSHA256 != sha256Hex("") {
		t.Errorf("completion changed the description hash; description must stay anchored to claim time")
	}
}

func TestAgentRuntimeConfigFreshSessionStatusTransitionsValidation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "status-transition-validate", nil)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET runtime_config = '{"gateway":{"token":"keep-me"}}'::jsonb WHERE id = $1`, agentID,
	); err != nil {
		t.Fatalf("seed runtime_config: %v", err)
	}

	invalid := []any{
		"in_review",
		[]any{map[string]any{"from": "in_review"}},
		[]any{map[string]any{"from": "in_review", "to": "in_review"}},
		[]any{map[string]any{"from": 1, "to": "in_progress"}},
	}
	for i, transitions := range invalid {
		t.Run(fmt.Sprintf("update rejects invalid %d", i), func(t *testing.T) {
			w := httptest.NewRecorder()
			req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
				"runtime_config": map[string]any{"fresh_session_status_transitions": transitions},
			}), "id", agentID)
			testHandler.UpdateAgent(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "fresh_session_status_transitions") {
				t.Fatalf("error should name the invalid field: %s", w.Body.String())
			}
			var raw []byte
			if err := testPool.QueryRow(context.Background(), `SELECT runtime_config FROM agent WHERE id = $1`, agentID).Scan(&raw); err != nil {
				t.Fatalf("read runtime_config: %v", err)
			}
			var stored map[string]any
			if err := json.Unmarshal(raw, &stored); err != nil {
				t.Fatalf("decode runtime_config: %v", err)
			}
			gateway, _ := stored["gateway"].(map[string]any)
			if gateway["token"] != "keep-me" {
				t.Fatalf("rejected update changed stored runtime_config: %s", string(raw))
			}
			if _, exists := stored["fresh_session_status_transitions"]; exists {
				t.Fatalf("rejected update persisted transitions: %s", string(raw))
			}
		})
	}

	validTransitions := []any{
		map[string]any{"from": "in_review", "to": "in_progress"},
		map[string]any{"from": "in_review", "to": "todo"},
	}
	w := httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
		"runtime_config": map[string]any{"fresh_session_status_transitions": validTransitions},
	}), "id", agentID))
	if w.Code != http.StatusOK {
		t.Fatalf("valid update status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var raw []byte
	if err := testPool.QueryRow(context.Background(), `SELECT runtime_config FROM agent WHERE id = $1`, agentID).Scan(&raw); err != nil {
		t.Fatalf("read runtime_config: %v", err)
	}
	var stored struct {
		Transitions []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"fresh_session_status_transitions"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decode runtime_config: %v", err)
	}
	if len(stored.Transitions) != 2 || stored.Transitions[0].From != "in_review" || stored.Transitions[0].To != "in_progress" {
		t.Fatalf("stored transitions = %+v, want the submitted pairs", stored.Transitions)
	}

	t.Run("create rejects invalid", func(t *testing.T) {
		w := httptest.NewRecorder()
		testHandler.CreateAgent(w, newRequest(http.MethodPost, "/api/agents", map[string]any{
			"name":       "status-transition-create-invalid",
			"runtime_id": handlerTestRuntimeID(t),
			"runtime_config": map[string]any{
				"fresh_session_status_transitions": []any{map[string]any{"from": "in_review"}},
			},
		}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})
}
