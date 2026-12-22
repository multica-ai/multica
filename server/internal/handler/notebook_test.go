package handler

import (
	"context"
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotebookContinuity(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	w := httptest.NewRecorder()
	agent := createHandlerTestAgent(t, "Notebook", []byte("[]"))
	h.CreateChatSession(w, withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]any{"agent_id": agent, "agent_chat": "main"})))
	var row ChatSessionResponse
	if json.Unmarshal(w.Body.Bytes(), &row) != nil || row.ID == "" {
		t.Fatal(w.Body.String())
	}
	defer testPool.Exec(ctx, testutil.DeleteChatSessionByID, row.ID)
	cs, e := h.Queries.GetChatSession(ctx, parseUUID(row.ID))
	if e != nil {
		t.Fatal(e)
	}
	b := book{cs.WorkspaceID, "personal", cs.CreatorID}
	defer testPool.Exec(ctx, "DELETE FROM notebook_entry WHERE workspace_id=$1 AND subject_id=$2", b.ws, b.id)
	defer testPool.Exec(ctx, "DELETE FROM notebook_preference WHERE workspace_id=$1 AND subject_id=$2", b.ws, b.id)
	const pref = "我喜欢先看结论"
	h.learnPreference(ctx, cs, pref)
	h.learnPreference(ctx, cs, pref+"。")
	h.learnPreference(ctx, cs, "请记住密码 123")
	side := cs
	side.IsAgentMain.Bool = false
	h.learnPreference(ctx, side, "以后请用中文")
	n, e := h.readNotes(ctx, b)
	if e != nil || len(n) != 1 || n[0].Source == nil {
		t.Fatal(n, e)
	}
	task := db.AgentTaskQueue{InitiatorUserID: cs.CreatorID}
	if !strings.Contains(h.privateContinuity(ctx, cs, &task), pref) {
		t.Fatal("preference missing")
	}
	task.InitiatorUserID = cs.AgentID
	if strings.Contains(h.privateContinuity(ctx, cs, &task), pref) {
		t.Fatal("private preference crossed users")
	}
	task.InitiatorUserID = cs.CreatorID
	side.ProjectID = cs.AgentID
	if h.privateContinuity(ctx, side, &task) != "" {
		t.Fatal("project received private context")
	}
	if e = h.changeBook(ctx, b, bookChange{Action: "delete", ID: n[0].ID}); e != nil {
		t.Fatal(e)
	}
	h.learnPreference(ctx, cs, pref)
	off := false
	if e = h.changeBook(ctx, b, bookChange{Action: "automatic", Automatic: &off}); e != nil {
		t.Fatal(e)
	}
	h.learnPreference(ctx, cs, "I prefer short answers")
	if n, e = h.readNotes(ctx, b); e != nil || len(n) > 0 {
		t.Fatal(n, e)
	}
}
