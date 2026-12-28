package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// #12305: a chat created in one browser tab stayed missing from another tab's
// chat list until the reply finished (chat:done). The web create endpoint must
// publish chat:session_created after commit so the creator's other tabs and
// devices refresh their session lists right away.
func TestCreateChatSession_PublishesSessionCreated(t *testing.T) {
	requireDB(t)

	agentID := createHandlerTestAgent(t, "ChatSessionCreatedBroadcastAgent", []byte("[]"))

	got := make(chan events.Event, 4)
	testHandler.Bus.Subscribe(protocol.EventChatSessionCreated, func(e events.Event) {
		select {
		case got <- e:
		default:
		}
	})

	w := httptest.NewRecorder()
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{
		"agent_id": agentID,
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

	for {
		select {
		case e := <-got:
			p, ok := e.Payload.(protocol.ChatSessionCreatedPayload)
			if !ok || p.ChatSessionID != response.ID {
				continue
			}
			if p.WorkspaceID != testWorkspaceID {
				t.Fatalf("payload workspace_id = %q, want %q", p.WorkspaceID, testWorkspaceID)
			}
			if p.AgentID != agentID {
				t.Fatalf("payload agent_id = %q, want %q", p.AgentID, agentID)
			}
			if p.CreatorID != testUserID {
				t.Fatalf("payload creator_id = %q, want %q", p.CreatorID, testUserID)
			}
			if e.ChatSessionOwnerID != testUserID {
				t.Fatalf("event owner = %q, want creator %q", e.ChatSessionOwnerID, testUserID)
			}
			return
		default:
			t.Fatal("CreateChatSession did not publish chat:session_created for the new session")
		}
	}
}
