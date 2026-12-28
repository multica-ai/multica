package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The composer's permission (shield) picker seeds a mode at session creation
// and switches it later on the conversation; both paths must normalize the
// spelling and persist exactly the canonical value.
func TestCreateChatSession_PermissionMode(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "ChatPermissionCreateAgent", []byte("[]"))

	t.Run("seeds the normalized mode", func(t *testing.T) {
		w := newCreatePermissionSessionRequest(t, agentID, "  acceptEdits  ")

		var response ChatSessionResponse
		decodeChatSessionResponse(t, w, &response)
		if response.PermissionMode != "accept_edits" {
			t.Fatalf("response.PermissionMode = %q, want accept_edits", response.PermissionMode)
		}

		stored := storedPermissionMode(t, response.ID)
		if stored == nil || *stored != "accept_edits" {
			t.Fatalf("stored permission_mode = %v, want accept_edits", stored)
		}
	})

	t.Run("absent mode stays the agent default", func(t *testing.T) {
		w := newCreatePermissionSessionRequest(t, agentID, nil)

		var response ChatSessionResponse
		decodeChatSessionResponse(t, w, &response)
		if response.PermissionMode != "" {
			t.Fatalf("response.PermissionMode = %q, want empty agent default", response.PermissionMode)
		}
	})

	t.Run("rejects an unknown mode", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", map[string]any{
			"agent_id": agentID, "title": "bad mode chat", "permission_mode": "sudo_mode",
		}))
		testHandler.CreateChatSession(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("CreateChatSession: expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})
}

// The endpoint the open conversation uses to switch modes mid-flight. A mode
// is read at claim time, so the switch only governs the next turn — asserted
// here by checking the persisted row and the broadcast payload only.
func TestSetChatSessionPermissionMode(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "ChatPermissionSwitchAgent", []byte("[]"))

	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	var updates []events.Event
	h.Bus.Subscribe(protocol.EventChatSessionUpdated, func(e events.Event) { updates = append(updates, e) })

	w := newCreatePermissionSessionRequest(t, agentID, nil)
	var session ChatSessionResponse
	decodeChatSessionResponse(t, w, &session)

	t.Run("switches and normalizes aliases", func(t *testing.T) {
		req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPatch,
			"/api/chat/sessions/"+session.ID+"/permission-mode", map[string]any{"mode": "bypass"})),
			"sessionId", session.ID)
		testutil.Call(t, h.SetChatSessionPermissionMode, req).Want(http.StatusOK)

		stored := storedPermissionMode(t, session.ID)
		if stored == nil || *stored != "bypass_permissions" {
			t.Fatalf("stored permission_mode = %v, want bypass_permissions", stored)
		}
		if len(updates) != 1 {
			t.Fatalf("session_updated events = %d, want 1", len(updates))
		}
		payload, ok := updates[0].Payload.(protocol.ChatSessionUpdatedPayload)
		if !ok || payload.PermissionMode == nil || *payload.PermissionMode != "bypass_permissions" {
			t.Fatalf("broadcast payload = %+v, want permission_mode bypass_permissions", payload)
		}
		// A plain permission switch must not carry rename/pin fields.
		if payload.Title != "" || payload.Pinned != nil || payload.Status != nil {
			t.Fatalf("broadcast leaked unrelated fields: %+v", payload)
		}
	})

	t.Run("empty restores the agent default", func(t *testing.T) {
		req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPatch,
			"/api/chat/sessions/"+session.ID+"/permission-mode", map[string]any{"mode": ""})),
			"sessionId", session.ID)
		testutil.Call(t, h.SetChatSessionPermissionMode, req).Want(http.StatusOK)

		stored := storedPermissionMode(t, session.ID)
		if stored == nil || *stored != "" {
			t.Fatalf("stored permission_mode = %v, want empty agent default", stored)
		}
	})

	t.Run("rejects an unknown mode without touching the row", func(t *testing.T) {
		req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPatch,
			"/api/chat/sessions/"+session.ID+"/permission-mode", map[string]any{"mode": "yolo"})),
			"sessionId", session.ID)
		testutil.Call(t, h.SetChatSessionPermissionMode, req).Want(http.StatusBadRequest)

		stored := storedPermissionMode(t, session.ID)
		if stored == nil || *stored != "" {
			t.Fatalf("stored permission_mode = %v, want unchanged empty default", stored)
		}
	})
}

// The daemon reports what the runtime advertised mid-session (built-in slash
// commands) and the server derives the context footprint from the reported
// task usage. Both must land on the conversation row and broadcast so every
// open composer updates without a refetch.
func TestReportTaskUsageRecordsChatSessionCapabilities(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := dbfx.Agent(t, "chat capabilities agent", testRuntimeID)
	sessionID := dbfx.ChatSession(t, agentID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"chat_session_id": sessionID, "runtime_id": testRuntimeID, "status": "running",
	})

	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	var updates []events.Event
	h.Bus.Subscribe(protocol.EventChatSessionUpdated, func(e events.Event) { updates = append(updates, e) })

	path := "/api/daemon/tasks/" + taskID + "/usage"
	body := map[string]any{
		"usage": []TaskUsagePayload{{
			Provider: "opencode", Model: "claude-opus-5",
			InputTokens: 90_000, CacheReadTokens: 30_000, CacheWriteTokens: 10_000,
		}},
		"available_commands": []map[string]any{
			{"name": "review", "description": "Review the diff"},
			{"name": "compact"},
		},
	}
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, path, body), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)

	t.Run("derives the context footprint", func(t *testing.T) {
		var stored *int64
		if err := testPool.QueryRow(context.Background(),
			`SELECT context_tokens FROM chat_session WHERE id = $1`, sessionID,
		).Scan(&stored); err != nil {
			t.Fatalf("load context_tokens: %v", err)
		}
		// MAX of the per-request input side (90k + 30k read + 10k write) — the
		// same figure the rollover check uses, not the sum across requests.
		if stored == nil || *stored != 130_000 {
			t.Fatalf("stored context_tokens = %v, want 130000", stored)
		}
	})

	t.Run("persists and broadcasts the command catalog", func(t *testing.T) {
		var stored []byte
		if err := testPool.QueryRow(context.Background(),
			`SELECT available_commands FROM chat_session WHERE id = $1`, sessionID,
		).Scan(&stored); err != nil {
			t.Fatalf("load available_commands: %v", err)
		}
		var commands []protocol.ChatSessionCommand
		if err := json.Unmarshal(stored, &commands); err != nil {
			t.Fatalf("decode stored commands: %v", err)
		}
		if len(commands) != 2 || commands[0].Name != "review" ||
			commands[0].Description != "Review the diff" || commands[1].Name != "compact" {
			t.Fatalf("stored commands = %v", commands)
		}

		if len(updates) == 0 {
			t.Fatal("no chat:session_updated broadcast for the capability report")
		}
		// Daemon-triggered capability reports have no actor id, but the
		// private-chat realtime listener still needs the session creator to
		// route the event to the open composer.
		if owner := updates[len(updates)-1].ChatSessionOwnerID; owner == "" {
			t.Fatal("capability broadcast has no ChatSessionOwnerID; realtime would drop it")
		}
		last := updates[len(updates)-1].Payload.(protocol.ChatSessionUpdatedPayload)
		if last.AvailableCommands == nil || len(*last.AvailableCommands) != 2 ||
			(*last.AvailableCommands)[0].Name != "review" {
			t.Fatalf("broadcast commands = %+v", last.AvailableCommands)
		}
		if last.ContextTokens == nil || *last.ContextTokens == nil || **last.ContextTokens != 130_000 {
			t.Fatalf("broadcast context tokens = %+v, want 130000", last.ContextTokens)
		}
	})

	// Capabilities are ephemeral telemetry: persisting them must not churn the
	// list ordering via updated_at.
	t.Run("leaves updated_at untouched", func(t *testing.T) {
		var createdAt, updatedAt string
		if err := testPool.QueryRow(context.Background(),
			`SELECT created_at::text, updated_at::text FROM chat_session WHERE id = $1`, sessionID,
		).Scan(&createdAt, &updatedAt); err != nil {
			t.Fatalf("load timestamps: %v", err)
		}
		if createdAt != updatedAt {
			t.Fatalf("capability report touched updated_at (created=%s updated=%s)", createdAt, updatedAt)
		}
	})
}

// The chat list reads from status=all (and status=active elsewhere), so both
// list branches must return the same session fields as the single-session
// endpoint. Missing issue_id hides the "task" tag in the sidebar and header;
// missing context_tokens / available_commands / permission_mode hides the
// composer's ring, slash commands and shield state.
func TestListChatSessionsIncludesIssueAndComposerFields(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentID := createHandlerTestAgent(t, "ChatListComposerFieldsAgent", []byte("[]"))
	var created ChatSessionResponse
	decodeChatSessionResponse(t, newCreatePermissionSessionRequest(t, agentID, "plan"), &created)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, created.ID)
	})

	issueID := dbid.NewV7()
	if _, err := testPool.Exec(context.Background(), `
		UPDATE chat_session
		   SET issue_id = $2, model = 'claude-sonnet-5', context_tokens = 130000,
		       available_commands = '[{"name":"review"}]'::jsonb
		 WHERE id = $1`, created.ID, issueID); err != nil {
		t.Fatalf("seed capabilities: %v", err)
	}

	for _, status := range []string{"all", "active"} {
		t.Run("status="+status, func(t *testing.T) {
			req := withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/sessions?status="+status, nil))
			rec := httptest.NewRecorder()
			testHandler.ListChatSessions(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("ListChatSessions: expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			var rows []ChatSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
				t.Fatalf("decode list: %v", err)
			}
			var found *ChatSessionResponse
			for i := range rows {
				if rows[i].ID == created.ID {
					found = &rows[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("session %s missing from status=%s list", created.ID, status)
			}
			if found.IssueID == nil || *found.IssueID != uuidToString(issueID) {
				t.Fatalf("issue_id = %v, want %s", found.IssueID, uuidToString(issueID))
			}
			if found.PermissionMode != "plan" {
				t.Fatalf("permission_mode = %q, want plan", found.PermissionMode)
			}
			if found.Model == nil || *found.Model != "claude-sonnet-5" {
				t.Fatalf("model = %v, want claude-sonnet-5", found.Model)
			}
			if found.ContextTokens == nil || *found.ContextTokens != 130_000 {
				t.Fatalf("context_tokens = %v, want 130000", found.ContextTokens)
			}
			if len(found.AvailableCommands) != 1 || found.AvailableCommands[0].Name != "review" {
				t.Fatalf("available_commands = %v, want [review]", found.AvailableCommands)
			}
		})
	}
}

func newCreatePermissionSessionRequest(t *testing.T, agentID, mode any) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"agent_id": agentID, "title": "permission chat"}
	if mode != nil {
		body["permission_mode"] = mode
	}
	w := httptest.NewRecorder()
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/chat/sessions", body))
	testHandler.CreateChatSession(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateChatSession: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	return w
}

func decodeChatSessionResponse(t *testing.T, w *httptest.ResponseRecorder, into *ChatSessionResponse) {
	t.Helper()
	if err := json.NewDecoder(w.Body).Decode(into); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, into.ID)
	})
}

func storedPermissionMode(t *testing.T, sessionID string) *string {
	t.Helper()
	var stored *string
	if err := testPool.QueryRow(context.Background(),
		`SELECT permission_mode FROM chat_session WHERE id = $1`, sessionID,
	).Scan(&stored); err != nil {
		t.Fatalf("load persisted permission_mode: %v", err)
	}
	return stored
}
