package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
	intro := create("")
	if _, err := testPool.Exec(t.Context(), "UPDATE chat_session SET is_agent_intro=true WHERE id=$1", intro.ID); err != nil {
		t.Fatal(err)
	}
	imported := create("")
	insertChatVisibilityMessage(t, imported.ID, "external", "message", true, time.Now())
	project := createChatProjectTestProject(t, testWorkspaceID, "Separate project", "")
	projectChat := createChatSessionWithProjectForTest(t, agent, project)
	channel := create("")
	bindChatSessionToChannel(t, agent, channel.ID, "MAIN_ISOLATION")
	side := create("side")
	main := create("main")
	if !main.IsAgentMain || main.ID != legacy.ID || side.IsAgentMain {
		t.Fatalf("wrong adoption: main=%+v legacy=%s", main, legacy.ID)
	}
	create("side")
	if got := create("main"); got.ID != main.ID {
		t.Fatal("side chat replaced main")
	}
	archiveChatSession(t, main.ID)
	// Two devices arrive after archival, with only side and channel chats left.
	result := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		r := request("main")
		go func() { w := httptest.NewRecorder(); h.CreateChatSession(w, r); result <- w }()
	}
	first, second := read(<-result), read(<-result)
	if !first.IsAgentMain || first.ID != second.ID || first.ID == main.ID || first.ID == projectChat || first.ID == channel.ID || first.ID == side.ID || first.ID == intro.ID || first.ID == imported.ID {
		t.Fatalf("concurrent main chats: %s / %s", first.ID, second.ID)
	}
}

func TestSquadMainChatIsolation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	h, _ := newWorkbenchHandler(t, true)
	agent := createHandlerTestAgent(t, "Shared leader", []byte("[]"))
	first := createCommentTriggerPreviewSquad(t, "One", agent)
	second := createCommentTriggerPreviewSquad(t, "Two", agent)
	create := func(squad, kind string) ChatSessionResponse {
		t.Helper()
		w := httptest.NewRecorder()
		h.CreateChatSession(w, withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]any{"agent_id": agent, "squad_id": squad, "agent_chat": kind})))
		var row ChatSessionResponse
		if json.Unmarshal(w.Body.Bytes(), &row) != nil || row.ID == "" || row.IsAgentMain != (kind == "main") {
			t.Fatal(w.Code, w.Body.String())
		}
		if w.Code == 201 {
			t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, row.ID) })
		}
		return row
	}
	a, b, c, d := create(first, "main"), create(second, "main"), create("", "main"), create(first, "side")
	if a.SquadID == nil || *a.SquadID != first || b.ID == a.ID || c.ID == a.ID || c.ID == b.ID || d.ID == a.ID || create(first, "main").ID != a.ID {
		t.Fatal("squad and leader conversations must stay separate")
	}

	leader := createHandlerTestAgent(t, "New leader", []byte("[]"))
	insertChatVisibilityMessage(t, a.ID, "private history", "message", false, time.Now())
	w := httptest.NewRecorder()
	h.UpdateSquad(w, squadScopeReq("", http.MethodPut, "/api/squads/"+first, map[string]any{"leader_id": leader}, map[string]string{"id": first}))
	if w.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
	}
	if got := create(first, "main"); got.ID != a.ID || got.AgentID != leader || create(second, "main").AgentID != agent {
		t.Fatal("leader rotation changed identity or affected a different squad")
	}
	var count int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND content='private history'", a.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("lost history", err)
	}
	if _, err := testPool.Exec(t.Context(), "UPDATE squad SET archived_at=now() WHERE id=$1", first); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.CreateChatSession(w, withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]any{"agent_chat": "main", "squad_id": first})))
	if w.Code != http.StatusNotFound {
		t.Fatalf("archived squad: %d %s", w.Code, w.Body.String())
	}
}
