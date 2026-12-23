package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentWritesValidateSessionPolicy(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	create := func(name string, runtimeConfig any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.CreateAgent(w, newRequest(http.MethodPost, "/api/agents", map[string]any{
			"name":                 name,
			"runtime_id":           testRuntimeID,
			"visibility":           "private",
			"max_concurrent_tasks": 1,
			"runtime_config":       runtimeConfig,
		}))
		return w
	}

	if w := create("session policy invalid create", map[string]any{"session_policy": "always"}); w.Code != http.StatusBadRequest {
		t.Fatalf("CreateAgent invalid session_policy: status = %d, want 400: %s", w.Code, w.Body.String())
	}
	w := create("session policy valid create", map[string]any{"session_policy": "fresh"})
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateAgent valid session_policy: status = %d, want 201: %s", w.Code, w.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode created agent: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteAgentByID, created.ID)
	})

	agentID := createHandlerTestAgent(t, "session policy update", []byte(`{}`))
	update := func(body map[string]any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.UpdateAgent(w, withURLParam(
			newRequest(http.MethodPatch, "/api/agents/"+agentID, body), "id", agentID))
		return w
	}
	if w := update(map[string]any{"runtime_config": map[string]any{"session_policy": true}}); w.Code != http.StatusBadRequest {
		t.Fatalf("UpdateAgent invalid session_policy: status = %d, want 400: %s", w.Code, w.Body.String())
	}
	if w := update(map[string]any{"runtime_config": map[string]any{"session_policy": "resume"}}); w.Code != http.StatusOK {
		t.Fatalf("UpdateAgent valid session_policy: status = %d, want 200: %s", w.Code, w.Body.String())
	}
}
