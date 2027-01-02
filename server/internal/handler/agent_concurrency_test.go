package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCreateAgent_MaxConcurrentTasksBoundsAndDefault(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	tests := []struct {
		name     string
		value    any
		provided bool
		wantCode int
		want     int32
	}{
		{name: "omitted defaults to six", provided: false, wantCode: http.StatusCreated, want: 6},
		{name: "null defaults to six", value: nil, provided: true, wantCode: http.StatusCreated, want: 6},
		{name: "minimum accepted", value: 1, provided: true, wantCode: http.StatusCreated, want: 1},
		{name: "maximum accepted", value: 50, provided: true, wantCode: http.StatusCreated, want: 50},
		{name: "zero rejected", value: 0, provided: true, wantCode: http.StatusBadRequest},
		{name: "negative rejected", value: -1, provided: true, wantCode: http.StatusBadRequest},
		{name: "above maximum rejected", value: 51, provided: true, wantCode: http.StatusBadRequest},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agentName := fmt.Sprintf("concurrency-create-%d", i)
			body := map[string]any{
				"name":       agentName,
				"runtime_id": handlerTestRuntimeID(t),
			}
			if tt.provided {
				body["max_concurrent_tasks"] = tt.value
			}

			w := httptest.NewRecorder()
			testHandler.CreateAgent(w, newRequest(http.MethodPost, "/api/agents", body))
			if w.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantCode, w.Body.String())
			}

			if tt.wantCode == http.StatusBadRequest {
				if !strings.Contains(w.Body.String(), "between 1 and 50") {
					t.Fatalf("error should explain the 1-50 range: %s", w.Body.String())
				}
				return
			}

			var response AgentResponse
			if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			t.Cleanup(func() {
				testPool.Exec(context.Background(), testutil.DeleteAgentByID, response.ID)
			})
			if response.MaxConcurrentTasks != tt.want {
				t.Fatalf("max_concurrent_tasks = %d, want %d", response.MaxConcurrentTasks, tt.want)
			}
		})
	}
}

func TestUpdateAgent_MaxConcurrentTasksBoundsAndOmission(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "concurrency-update", nil)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET max_concurrent_tasks = 17 WHERE id = $1`, agentID,
	); err != nil {
		t.Fatalf("seed max_concurrent_tasks: %v", err)
	}

	readPersisted := func() int32 {
		t.Helper()
		var got int32
		if err := testPool.QueryRow(context.Background(),
			`SELECT max_concurrent_tasks FROM agent WHERE id = $1`, agentID,
		).Scan(&got); err != nil {
			t.Fatalf("read max_concurrent_tasks: %v", err)
		}
		return got
	}

	for _, value := range []int32{0, -1, 51} {
		t.Run(fmt.Sprintf("rejects_%d", value), func(t *testing.T) {
			w := httptest.NewRecorder()
			req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
				"max_concurrent_tasks": value,
			}), "id", agentID)
			testHandler.UpdateAgent(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "between 1 and 50") {
				t.Fatalf("error should explain the 1-50 range: %s", w.Body.String())
			}
			if got := readPersisted(); got != 17 {
				t.Fatalf("rejected update persisted %d, want existing value 17", got)
			}
		})
	}

	for _, value := range []int32{1, 50} {
		t.Run(fmt.Sprintf("accepts_%d", value), func(t *testing.T) {
			w := httptest.NewRecorder()
			req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
				"max_concurrent_tasks": value,
			}), "id", agentID)
			testHandler.UpdateAgent(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
			}
			if got := readPersisted(); got != value {
				t.Fatalf("persisted max_concurrent_tasks = %d, want %d", got, value)
			}
		})
	}

	t.Run("omitted preserves existing value", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
			"description": "concurrency unchanged",
		}), "id", agentID)
		testHandler.UpdateAgent(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		if got := readPersisted(); got != 50 {
			t.Fatalf("omitted max_concurrent_tasks changed value to %d, want 50", got)
		}
	})

	t.Run("null preserves existing value", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
			"max_concurrent_tasks": nil,
		}), "id", agentID)
		testHandler.UpdateAgent(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		if got := readPersisted(); got != 50 {
			t.Fatalf("null max_concurrent_tasks changed value to %d, want 50", got)
		}
	})
}

// Raising an agent's cap can make its queued work claimable right away, so the
// update must nudge the agent's runtime like a runtime cap change does,
// instead of leaving the queue to the daemon's next poll (#10455). Updates
// that leave the cap alone send nothing.
func TestUpdateAgent_MaxConcurrentTasksChangeWakesRuntime(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "concurrency-wakeup", nil)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET max_concurrent_tasks = 2 WHERE id = $1`, agentID,
	); err != nil {
		t.Fatalf("setup: set cap: %v", err)
	}

	recorder := &terminalWakeupRecorder{}
	previous := testHandler.TaskService.Wakeup
	testHandler.TaskService.Wakeup = recorder
	t.Cleanup(func() { testHandler.TaskService.Wakeup = previous })

	update := func(body map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.UpdateAgent(w, withURLParam(
			newRequest(http.MethodPut, "/api/agents/"+agentID, body), "id", agentID))
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateAgent(%v): expected 200, got %d: %s", body, w.Code, w.Body.String())
		}
	}

	update(map[string]any{"max_concurrent_tasks": 4})
	if got := len(recorder.calls); got != 1 {
		t.Fatalf("raising the cap: expected 1 runtime wakeup, got %d", got)
	}
	if recorder.calls[0].runtimeID != handlerTestRuntimeID(t) {
		t.Fatalf("wakeup runtime = %q, want the agent's runtime %q", recorder.calls[0].runtimeID, handlerTestRuntimeID(t))
	}
	if recorder.calls[0].taskID != "" {
		t.Fatalf("a capacity wakeup names no task, got %q", recorder.calls[0].taskID)
	}

	recorder.calls = nil
	update(map[string]any{"max_concurrent_tasks": 4})
	update(map[string]any{"description": "unrelated edit"})
	if got := len(recorder.calls); got != 0 {
		t.Fatalf("updates that leave the cap unchanged: expected no wakeup, got %d", got)
	}
}

func TestAgentProjectConcurrency(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agent := createHandlerTestAgent(t, "project-cap", nil)
	project := dbfx.Project(t, "limited")
	private := newPrivateProjectFixture(t)
	other := dbfx.Workspace(t, "other", "other-"+project)
	foreign := dbfx.Project(t, "foreign", testutil.Cols{"workspace_id": other})
	recorder := &terminalWakeupRecorder{}
	previous := testHandler.TaskService.Wakeup
	testHandler.TaskService.Wakeup = recorder
	t.Cleanup(func() { testHandler.TaskService.Wakeup = previous })

	update := func(user, id string, value any, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := newRequestAs(user, http.MethodPut, "/api/agents/"+agent, map[string]any{
			"project_concurrency": map[string]any{"project_id": id, "max_concurrent_tasks": value},
		})
		testHandler.UpdateAgent(w, withURLParam(req, "id", agent))
		if w.Code != want {
			t.Fatalf("update %s to %v: got %d, want %d: %s", id, value, w.Code, want, w.Body.String())
		}
	}
	read := func(user string) map[string]int32 {
		t.Helper()
		w := httptest.NewRecorder()
		req := newRequestAs(user, http.MethodGet, "/api/agents/"+agent, nil)
		testHandler.GetAgent(w, withURLParam(req, "id", agent))
		var result AgentResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("read agent: %d %s", w.Code, w.Body.String())
		}
		return result.ProjectConcurrencyLimits
	}
	for _, bad := range []any{nil, -1, 51, 1.5} {
		update(testUserID, project, bad, http.StatusBadRequest)
	}
	update(testUserID, "invalid", 1, http.StatusBadRequest)
	update(testUserID, foreign, 1, http.StatusNotFound)
	update(private.outsider, project, 1, http.StatusForbidden)
	update(private.outsideAdmin, private.projectID, 1, http.StatusNotFound)
	update(testUserID, project, 2, http.StatusOK)
	update(testUserID, project, 2, http.StatusOK)
	update(testUserID, private.projectID, 1, http.StatusOK)
	if limits := read(testUserID); len(limits) != 2 || limits[project] != 2 || limits[private.projectID] != 1 {
		t.Fatalf("owner limits = %v", limits)
	}
	if limits := read(private.outsideAdmin); len(limits) != 1 || limits[project] != 2 {
		t.Fatalf("admin outside private project saw %v", limits)
	}
	update(testUserID, project, 0, http.StatusOK)
	if limits := read(testUserID); len(limits) != 1 || limits[private.projectID] != 1 {
		t.Fatalf("clear changed another project: %v", limits)
	}
	update(testUserID, private.projectID, 0, http.StatusOK)
	if limits := read(testUserID); len(limits) != 0 {
		t.Fatalf("limits after clear = %v", limits)
	}
	if len(recorder.calls) != 4 {
		t.Fatalf("got %d runtime wakeups, want one per change", len(recorder.calls))
	}
}
