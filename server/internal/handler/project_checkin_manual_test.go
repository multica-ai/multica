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
	"github.com/multica-ai/multica/server/pkg/protocol"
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
	// Simulate a check-in configured before project channels.
	dbfx.Exec(t, "UPDATE project SET channel_checkin_user_id=NULL WHERE id=$1", project.ID)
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
	}
	check(h, http.MethodPost, other, http.StatusForbidden)
	if got := check(h, http.MethodGet, other, http.StatusOK); got.Status != "idle" {
		t.Fatalf("unexpected legacy status for teammate: %+v", got)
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
		{h.UpdateProject, http.MethodPut, "/api/projects/" + project.ID, map[string]any{"checkin_instructions": "Unconfirmed"}},
		{h.UpdateProject, http.MethodPut, "/api/projects/" + project.ID, map[string]any{"checkin_daily_time": map[string]any{"time": "10:00", "timezone": "UTC"}}},
		{h.UpdateProject, http.MethodPut, "/api/projects/" + project.ID, map[string]any{"checkin_enabled": true}},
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

func TestProjectCheckinQueueOnly(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, manual := range []bool{true, false} {
		t.Run(fmt.Sprintf("manual=%t", manual), func(t *testing.T) {
			ctx := t.Context()
			h, _ := newWorkbenchHandler(t, true)
			rt := dbfx.Runtime(t, "Check-in queue", testutil.Cols{"provider": "codex", "status": "online"})
			lead := dbfx.Agent(t, "Check-in lead", rt)
			var p ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title": "Check-in", "lead_agent_id": lead,
			}), testUserID)).Want(http.StatusCreated).JSON(&p)
			cleanupCreatedProject(t, p.ID, p.ChatSessionID)
			// Simulate a check-in configured before project channels.
			dbfx.Exec(t, "UPDATE project SET channel_checkin_user_id=NULL WHERE id=$1", p.ID)
			sid := *p.ChatSessionID
			svc := service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
			if !manual {
				dbfx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=now(),description='changed',overview_updated_at=now() WHERE id=$1`, p.ID)
				if err := svc.Tick(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var state service.ProjectCheckinStatus
			testutil.Call(t, h.ProjectCheckin, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+p.ID+"/checkin/run", nil), testUserID), "id", p.ID)).Want(http.StatusOK).JSON(&state)
			if state.Status != "running" || state.Manual != manual {
				t.Fatalf("unexpected joined check-in %+v", state)
			}
			claimAndStart := func() string {
				t.Helper()
				var body struct {
					Task *AgentTaskResponse `json:"task"`
				}
				testutil.Call(t, h.ClaimTaskByRuntime, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+rt+"/tasks/claim", nil), "runtimeId", rt)).Want(http.StatusOK).JSON(&body)
				if body.Task == nil {
					t.Fatal("expected a claimable turn")
				}
				testutil.Call(t, h.StartTask, withURLParam(newOwnerDaemonRequest(http.MethodPost, "/start", map[string]any{
					"capabilities": []string{protocol.DaemonCapabilityTaskSupplementV1},
				}), "taskId", body.Task.ID)).Want(http.StatusOK)
				return body.Task.ID
			}
			pending := func() PendingChatTaskResponse {
				t.Helper()
				var result PendingChatTaskResponse
				testutil.Call(t, h.GetPendingChatTask, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/chat/sessions/"+sid+"/pending-task", nil), testUserID), "sessionId", sid)).Want(http.StatusOK).JSON(&result)
				return result
			}
			checkID := claimAndStart()
			if got := pending(); got.CanSupplement || !got.SupportsQueue {
				t.Errorf("review should only allow queue: %+v", got)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement_capability WHERE task_id=$1`, checkID); n != 0 {
				t.Error("check-in negotiated supplements")
			}
			// An older server may already have advertised the capability.
			dbfx.Exec(t, `INSERT INTO task_supplement_capability(task_id,workspace_id,capability) VALUES($1,$2,'task-supplement-v1') ON CONFLICT DO NOTHING`, checkID, testWorkspaceID)
			if pending().CanSupplement {
				t.Error("stale capability reopened check-in")
			}
			editOverview := func(taskID string, want int) {
				t.Helper()
				req := newRequest(http.MethodPut, "/api/projects/"+p.ID, map[string]any{"description": "Proposed edit"})
				req.Header.Set("X-Actor-Source", "task_token")
				req.Header.Set("X-Task-ID", taskID)
				req.Header.Set("X-Agent-ID", lead)
				testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, req, testUserID), "id", p.ID)).Want(want)
			}
			editOverview(checkID, http.StatusForbidden)
			var sent SendChatMessageResponse
			testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/chat/sessions/"+sid+"/messages", map[string]any{
				"content": "Please apply this change", "steer": true,
			}), testUserID), "sessionId", sid)).Want(http.StatusCreated).JSON(&sent)
			if sent.Steered || !sent.Queued || sent.TaskID == "" || sent.TaskID == checkID {
				t.Fatalf("expected a separate user turn, got %+v", sent)
			}
			if _, err := h.TaskService.CompleteTask(ctx, parseUUID(checkID), []byte(`{"output":""}`), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if id := claimAndStart(); id != sent.TaskID || !pending().CanSupplement {
				t.Fatalf("ordinary turn lost steering: %s", id)
			}
			editOverview(sent.TaskID, http.StatusOK)
			if _, err := h.TaskService.CompleteTask(ctx, parseUUID(sent.TaskID), []byte(`{"output":"Applied"}`), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE task_id=$1 AND role='assistant' AND content='Applied'`, sent.TaskID); n != 1 {
				t.Fatalf("got %d user replies", n)
			}
		})
	}
}
