package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	if !first.IsAgentMain || first.ID != second.ID || first.ID == main.ID || first.ID == projectChat || first.ID == channel.ID || first.ID == side.ID {
		t.Fatalf("concurrent main chats: %s / %s", first.ID, second.ID)
	}
}
