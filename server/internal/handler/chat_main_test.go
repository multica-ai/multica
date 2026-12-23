package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentMainChat(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	agent := createHandlerTestAgent(t, "Stable direct chat", []byte("[]"))
	request := func(intent string) *http.Request {
		return withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]any{"agent_id": agent, "agent_chat": intent}))
	}
	read := func(w *httptest.ResponseRecorder) ChatSessionResponse {
		t.Helper()
		var s ChatSessionResponse
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || s.ID == "" {
			t.Fatalf("chat response %d: %s", w.Code, w.Body.String())
		}
		if w.Code == http.StatusCreated {
			t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, s.ID) })
		}
		return s
	}
	create := func(intent string) ChatSessionResponse {
		t.Helper()
		w := httptest.NewRecorder()
		h.CreateChatSession(w, request(intent))
		return read(w)
	}
	off, _ := newWorkbenchHandler(t, false)
	w := httptest.NewRecorder()
	off.CreateChatSession(w, request("main"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("disabled workspace: %d", w.Code)
	}
	legacy := create("")
	project := createChatProjectTestProject(t, testWorkspaceID, "Separate project", "")
	projectChat := createChatSessionWithProjectForTest(t, agent, project)
	channel := create("")
	bindChatSessionToChannel(t, agent, channel.ID, "MAIN_ISOLATION")
	// A retired project discussion can still exist without a project link.
	discussion := create("")
	dbfx.Exec(t, "UPDATE chat_session SET is_project_channel = TRUE WHERE id = $1", discussion.ID)
	side := create("side")
	main := create("main")
	if !main.IsAgentMain || main.ID != legacy.ID || side.IsAgentMain {
		t.Fatalf("wrong adoption: main=%+v legacy=%s", main, legacy.ID)
	}
	create("side")
	if got := create("main"); got.ID != main.ID {
		t.Fatal("side chat replaced main")
	}
	undoArchive := func(id string) {
		t.Helper()
		archiveChatSession(t, id)
		req := newRequest("PATCH", "/api/chat/sessions/"+id+"/archived", map[string]any{"archived": false})
		w := httptest.NewRecorder()
		h.SetChatSessionArchived(w, withChatTestWorkspaceCtx(t, withURLParam(req, "sessionId", id)))
		if w.Code != http.StatusOK {
			t.Fatalf("unarchive returned %d: %s", w.Code, w.Body.String())
		}
	}
	undoArchive(main.ID)
	// A more recently restored side chat must never become the main chat.
	undoArchive(side.ID)
	if got := create("main"); got.ID != main.ID || !got.IsAgentMain {
		t.Fatalf("expected restored main chat %s, got %s", main.ID, got.ID)
	}
	archiveChatSession(t, main.ID)
	// Two devices arrive after archival, with no eligible private history left.
	result := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		r := request("main")
		go func() { w := httptest.NewRecorder(); h.CreateChatSession(w, r); result <- w }()
	}
	first, second := read(<-result), read(<-result)
	if !first.IsAgentMain || first.ID != second.ID || first.ID == main.ID || first.ID == projectChat || first.ID == channel.ID || first.ID == discussion.ID || first.ID == side.ID {
		t.Fatalf("concurrent main chats: %s / %s", first.ID, second.ID)
	}
}

func TestAgentMainChatRecovery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agent, runtime, _ := createRuntimeGuardAgent(t, ctx)
	main := dbfx.ChatSession(t, agent, testutil.Cols{"is_agent_main": true})
	side := dbfx.ChatSession(t, agent, testutil.Cols{"is_agent_main": false})
	add := func(session, role, body, status string) string {
		task := dbfx.Task(t, agent, testutil.Cols{"chat_session_id": session, "runtime_id": runtime, "status": status})
		return dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "task_id": task, "role": role, "content": body})
	}
	add(main, "user", "Original constraint: offline only.", "completed")
	for i := 0; i < 34; i++ {
		add(main, "assistant", fmt.Sprintf("reply %02d", i), "completed")
	}
	add(side, "user", "outside scope", "completed")
	add(main, "user", "queued future input", "queued")
	current := add(main, "user", "retry input", "failed")
	h, _ := newWorkbenchHandler(t, true)
	cs, err := h.Queries.GetChatSession(ctx, parseUUID(main))
	if err != nil {
		t.Fatal(err)
	}
	got := h.agentChatRecovery(ctx, cs, []pgtype.UUID{parseUUID(current)})
	if !strings.Contains(got, "offline only") || !strings.Contains(got, "reply 33") || !strings.Contains(got, "omitted") || strings.Index(got, "offline only") > strings.Index(got, "reply 33") {
		t.Fatalf("lost opening or latest messages: %s", got)
	}
	for _, forbidden := range []string{"outside scope", "queued future input", "retry input", "reply 05"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("unexpected context %q", forbidden)
		}
	}
	off, _ := newWorkbenchHandler(t, false)
	if off.agentChatRecovery(ctx, cs, nil) != "" {
		t.Fatal("disabled workspace supplied history")
	}
}
