package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestProjectCheckinManual_AccessAndJoin(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	off, _ := newWorkbenchHandler(t, false)
	other := createWorkspaceMemberUser(t, "Other member", fmt.Sprintf("checkin-%d@example.test", time.Now().UnixNano()))
	rt := dbfx.Runtime(t, "Review", testutil.Cols{"owner_id": other, "status": "online"})
	lead := dbfx.Agent(t, "Reviewer", rt, testutil.Cols{"owner_id": other, "visibility": "workspace", "permission_mode": "public_to"})
	dbfx.Exec(t, `INSERT INTO agent_invocation_target(agent_id,target_type,target_id) VALUES($1,'workspace',$2) ON CONFLICT DO NOTHING`, lead, testWorkspaceID)
	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Review", "lead_agent_id": lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)
	check := func(handler *Handler, method, userID string, code int) service.ProjectCheckinStatus {
		t.Helper()
		path := "/api/projects/" + project.ID + "/checkin"
		if method == http.MethodPost {
			path += "/run"
		}
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(userID, method, path, nil), userID), "id", project.ID)
		resp := testutil.Call(t, handler.ProjectCheckin, req).Want(code)
		var state service.ProjectCheckinStatus
		if code == http.StatusOK {
			resp.JSON(&state)
		}
		return state
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		check(off, method, testUserID, http.StatusForbidden)
		check(h, method, other, http.StatusForbidden)
	}
	if got := check(h, http.MethodGet, testUserID, http.StatusOK); got.Status != "idle" {
		t.Fatalf("unexpected initial state %+v", got)
	}
	for _, method := range []string{http.MethodPost, http.MethodPost, http.MethodGet} {
		got := check(h, method, testUserID, http.StatusOK)
		if got.Status != "running" || !got.Manual || got.NextAt != nil {
			t.Fatalf("bad status %+v", got)
		}
	}
	// A task token can report a proposal but cannot apply it on this turn.
	var taskID string
	if err := testPool.QueryRow(t.Context(), "SELECT checkin_last_task_id FROM project WHERE id=$1", project.ID).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		handler      http.HandlerFunc
		method, path string
		body         map[string]any
	}{
		{h.CreateIssue, http.MethodPost, "/api/issues", map[string]any{"title": "Unconfirmed"}},
		{h.QuickCreateIssue, http.MethodPost, "/api/issues/quick-create", map[string]any{"prompt": "Unconfirmed"}},
		{h.UpdateProject, http.MethodPut, "/api/projects/" + project.ID, map[string]any{"description": "Unconfirmed"}},
		{h.EditProjectDescription, http.MethodPost, "/api/projects/" + project.ID + "/description/edits", map[string]any{}},
	} {
		req := withURLParam(withMemberEvalCtx(t, newRequest(tc.method, tc.path, tc.body), testUserID), "id", project.ID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Task-ID", taskID)
		req.Header.Set("X-Agent-ID", lead)
		w := httptest.NewRecorder()
		tc.handler(w, req)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "checkin_advisory_only") {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	dbfx.Exec(t, `DELETE FROM agent_invocation_target WHERE agent_id=$1`, lead)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		check(h, method, testUserID, http.StatusForbidden)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, *project.ChatSessionID); n != 1 {
		t.Fatalf("expected one shared task, got %d", n)
	}
}
