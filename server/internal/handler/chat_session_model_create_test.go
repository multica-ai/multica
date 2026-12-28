package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// The composer lets a user pick a session model before the first send creates
// the session, so CreateChatSession must seed chat_session.model in the same
// transaction. The daemon claims the first task right after the session row
// becomes visible; a later write would race and the task would run on the
// agent default instead of the pick.
func TestCreateChatSession_ModelOverride(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "ChatModelCreateAgent", []byte("[]"))

	t.Run("seeds the trimmed model override", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{
			"agent_id": agentID,
			"title":    "model override chat",
			"model":    "  anthropic/claude-sonnet-4  ",
		}))
		testHandler.CreateChatSession(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("CreateChatSession: expected 201, got %d: %s", w.Code, w.Body.String())
		}

		var response ChatSessionResponse
		if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, response.ID)
		})
		if response.Model == nil || *response.Model != "anthropic/claude-sonnet-4" {
			t.Fatalf("response.Model = %v, want anthropic/claude-sonnet-4", response.Model)
		}

		var storedModel *string
		if err := testPool.QueryRow(context.Background(), `
			SELECT model::text FROM chat_session WHERE id = $1
		`, response.ID).Scan(&storedModel); err != nil {
			t.Fatalf("load persisted model: %v", err)
		}
		if storedModel == nil || *storedModel != "anthropic/claude-sonnet-4" {
			t.Fatalf("stored model = %v, want anthropic/claude-sonnet-4", storedModel)
		}
	})

	t.Run("absent and blank model stay NULL", func(t *testing.T) {
		for name, model := range map[string]any{"absent": nil, "blank": "   "} {
			t.Run(name, func(t *testing.T) {
				body := map[string]any{
					"agent_id": agentID,
					"title":    "no model chat",
				}
				if model != nil {
					body["model"] = model
				}
				w := httptest.NewRecorder()
				req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", body))
				testHandler.CreateChatSession(w, req)
				if w.Code != http.StatusCreated {
					t.Fatalf("CreateChatSession: expected 201, got %d: %s", w.Code, w.Body.String())
				}

				var response ChatSessionResponse
				if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				t.Cleanup(func() {
					testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, response.ID)
				})
				if response.Model != nil {
					t.Fatalf("response.Model = %v, want nil", *response.Model)
				}

				var storedModel *string
				if err := testPool.QueryRow(context.Background(), `
					SELECT model::text FROM chat_session WHERE id = $1
				`, response.ID).Scan(&storedModel); err != nil {
					t.Fatalf("load persisted model: %v", err)
				}
				if storedModel != nil {
					t.Fatalf("stored model = %v, want NULL", *storedModel)
				}
			})
		}
	})
}
