package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// projectPair is a project whose original chat belongs to testUserID, and a
// second workspace member. Each has an agent only they may use.
type projectPair struct {
	h             *Handler
	bus           *events.Bus
	project       ProjectResponse
	other         string
	lead, leadTwo string
}

func newProjectPair(t *testing.T) projectPair {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, bus := newWorkbenchHandler(t, true)
	other := createWorkspaceMemberUser(t, "Second member", fmt.Sprintf("pair-%d@example.test", time.Now().UnixNano()))
	agent := func(name, owner string) string {
		rt := dbfx.Runtime(t, name+" runtime", testutil.Cols{"owner_id": owner, "status": "online"})
		return dbfx.Agent(t, name, rt, testutil.Cols{"owner_id": owner, "visibility": "private"})
	}
	p := projectPair{h: h, bus: bus, other: other, lead: agent("First lead", testUserID), leadTwo: agent("Second lead", other)}
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Shared", "lead_agent_id": p.lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&p.project)
	cleanupCreatedProject(t, p.project.ID, p.project.ChatSessionID)
	return p
}

func (p projectPair) get(t *testing.T, userID string) ProjectResponse {
	t.Helper()
	var out ProjectResponse
	testutil.Call(t, p.h.GetProject, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodGet, "/api/projects/"+p.project.ID, nil), userID), "id", p.project.ID)).Want(http.StatusOK).JSON(&out)
	return out
}

func (p projectPair) put(t *testing.T, userID string, body map[string]any, code int) ProjectResponse {
	t.Helper()
	res := testutil.Call(t, p.h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPut, "/api/projects/"+p.project.ID, body), userID), "id", p.project.ID)).Want(code)
	var out ProjectResponse
	if code == http.StatusOK {
		res.JSON(&out)
	}
	return out
}

// join opens the second member's own chat.
func (p projectPair) join(t *testing.T) ProjectResponse {
	t.Helper()
	got := p.put(t, p.other, map[string]any{"lead_agent_id": p.leadTwo, "trigger_lead_kickoff": true}, http.StatusOK)
	if got.ChatSessionID == nil {
		t.Fatal("the second member got no chat")
	}
	cleanupProjectChat(t, *got.ChatSessionID)
	return got
}

func (p projectPair) send(t *testing.T, userID, sessionID string) int {
	t.Helper()
	w := httptest.NewRecorder()
	p.h.SendChatMessage(w, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "Private words"}), userID), "sessionId", sessionID))
	return w.Code
}

func (p projectPair) read(t *testing.T, userID, sessionID string) int {
	t.Helper()
	w := httptest.NewRecorder()
	p.h.ListChatMessages(w, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodGet, "/api/chat/sessions/"+sessionID+"/messages", nil), userID), "sessionId", sessionID))
	return w.Code
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestProjectMemberChat_EachMemberHasTheirOwnLeadChatAndCheckin(t *testing.T) {
	p := newProjectPair(t)
	mine := *p.project.ChatSessionID

	// Before the first pick, the second member learns nothing about the lead or
	// the chat that is already there.
	if got := p.get(t, p.other); got.LeadAgentID != nil || got.ChatSessionID != nil || got.ChatSessionOwnerID != nil {
		t.Fatalf("second member sees %v / %v / %v before choosing", strOr(got.LeadAgentID), strOr(got.ChatSessionID), strOr(got.ChatSessionOwnerID))
	}
	// Somebody else's private agent is not a choice.
	p.put(t, p.other, map[string]any{"lead_agent_id": p.lead}, http.StatusForbidden)
	p.put(t, p.other, map[string]any{"checkin_enabled": true}, http.StatusForbidden)
	if n := dbfx.Count(t, `SELECT count(*) FROM project_member_chat WHERE project_id=$1`, p.project.ID); n != 0 {
		t.Fatalf("refused picks left %d chats", n)
	}

	var broadcasts []string
	p.bus.Subscribe(protocol.EventProjectUpdated, func(e events.Event) {
		if e.MemberPrivateUserID == "" {
			raw, _ := json.Marshal(e.Payload)
			broadcasts = append(broadcasts, string(raw))
		}
	})
	theirs := p.join(t)
	if *theirs.ChatSessionID == mine || strOr(theirs.LeadAgentID) != p.leadTwo || strOr(theirs.ChatSessionOwnerID) != p.other {
		t.Fatalf("second member's chat = %+v", theirs)
	}
	// Joining work under way opens with no second kickoff.
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, *theirs.ChatSessionID); n != 0 {
		t.Fatalf("second member's chat opened with %d runs", n)
	}
	for i := 0; i < 2; i++ {
		if got := p.get(t, testUserID); strOr(got.ChatSessionID) != mine || strOr(got.LeadAgentID) != p.lead {
			t.Fatalf("the first member's chat moved: %v %v", strOr(got.ChatSessionID), strOr(got.LeadAgentID))
		}
		if got := p.get(t, p.other); strOr(got.ChatSessionID) != *theirs.ChatSessionID {
			t.Fatalf("re-entry opened another chat: %v", strOr(got.ChatSessionID))
		}
	}

	// Each can talk in and read their own chat only.
	for _, tc := range []struct {
		user, session string
		send, read    int
	}{
		{testUserID, mine, http.StatusCreated, http.StatusOK},
		{p.other, *theirs.ChatSessionID, http.StatusCreated, http.StatusOK},
		{testUserID, *theirs.ChatSessionID, http.StatusForbidden, http.StatusForbidden},
		{p.other, mine, http.StatusForbidden, http.StatusForbidden},
	} {
		if got := p.send(t, tc.user, tc.session); got != tc.send {
			t.Errorf("send by %s in %s = %d, want %d", tc.user, tc.session, got, tc.send)
		}
		if got := p.read(t, tc.user, tc.session); got != tc.read {
			t.Errorf("read by %s in %s = %d, want %d", tc.user, tc.session, got, tc.read)
		}
	}
	// A run is authorized as the member who sent the message, never as the
	// project's creator.
	wakeups := &service.ChatWakeupService{Tasks: p.h.TaskService}
	for user, session := range map[string]string{testUserID: mine, p.other: *theirs.ChatSessionID} {
		var taskID string
		if err := testPool.QueryRow(t.Context(), `SELECT id FROM agent_task_queue WHERE chat_session_id=$1`, session).Scan(&taskID); err != nil {
			t.Fatal(err)
		}
		task, err := p.h.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
		if err != nil || uuidToString(task.InitiatorUserID) != user || uuidToString(task.OriginatorUserID) != user {
			t.Errorf("run in %s acts for %s / %s (%v), want %s", session, uuidToString(task.InitiatorUserID), uuidToString(task.OriginatorUserID), err, user)
		}
		if err := wakeups.CheckClaim(t.Context(), task); err != nil {
			t.Errorf("claim in %s: %v", session, err)
		}
	}

	// Check-ins are off for a new member, and each member's stays their own.
	if theirs.CheckinEnabled {
		t.Error("a new member's check-in started on")
	}
	p.put(t, p.other, map[string]any{"checkin_enabled": true, "checkin_interval_seconds": 1800, "checkin_instructions": "Secret plan"}, http.StatusOK)
	if got := p.get(t, testUserID); got.CheckinEnabled {
		t.Error("the second member's check-in turned on the first member's")
	}
	p.put(t, testUserID, map[string]any{"checkin_enabled": true, "checkin_interval_seconds": 86400}, http.StatusOK)
	p.put(t, testUserID, map[string]any{"checkin_enabled": false}, http.StatusOK)
	if got := p.get(t, p.other); !got.CheckinEnabled || got.CheckinIntervalSeconds != 1800 || got.CheckinNextAt == nil {
		t.Errorf("the first member changed the second one's check-in: %+v", got)
	}
	for _, raw := range broadcasts {
		if strings.Contains(raw, *theirs.ChatSessionID) || strings.Contains(raw, p.leadTwo) || strings.Contains(raw, `"checkin_enabled":true`) {
			t.Errorf("a workspace-wide event carries one member's chat or check-in: %s", raw)
		}
	}
	if len(broadcasts) == 0 {
		t.Error("no workspace-wide project event was seen")
	}

	// Archive and the project list follow the same rule.
	var list struct {
		Projects []ProjectResponse `json:"projects"`
	}
	testutil.Call(t, p.h.ListProjects, withMemberEvalCtx(t, newRequestAs(p.other, http.MethodGet, "/api/projects", nil), p.other)).Want(http.StatusOK).JSON(&list)
	found := false
	for _, item := range list.Projects {
		if item.ID == p.project.ID {
			found = strOr(item.ChatSessionID) == *theirs.ChatSessionID && item.CheckinEnabled
		}
	}
	if !found {
		t.Error("the project list does not carry the second member's own chat")
	}
}

func TestProjectMemberChat_SwapAndClearTouchOneMember(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	if code := p.send(t, p.other, theirs); code != http.StatusCreated {
		t.Fatalf("send = %d", code)
	}
	rt := dbfx.Runtime(t, "Spare runtime", testutil.Cols{"owner_id": p.other, "status": "online"})
	spare := dbfx.Agent(t, "Spare lead", rt, testutil.Cols{"owner_id": p.other, "visibility": "private"})

	got := p.put(t, p.other, map[string]any{"lead_agent_id": spare}, http.StatusOK)
	if strOr(got.ChatSessionID) != theirs || strOr(got.LeadAgentID) != spare {
		t.Fatalf("swap = %v / %v, want the same chat with the new lead", strOr(got.ChatSessionID), strOr(got.LeadAgentID))
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND agent_id=$2 AND status='queued'`, theirs, spare); n != 1 {
		t.Fatalf("queued message did not follow the swap: %d", n)
	}
	if got := p.get(t, testUserID); strOr(got.LeadAgentID) != p.lead {
		t.Fatalf("swap changed the first member's lead to %v", strOr(got.LeadAgentID))
	}

	p.put(t, p.other, map[string]any{"checkin_enabled": true}, http.StatusOK)
	got = p.put(t, p.other, map[string]any{"lead_agent_id": nil}, http.StatusOK)
	if got.LeadAgentID != nil || got.CheckinEnabled {
		t.Fatalf("clear left lead %v, check-in %v", strOr(got.LeadAgentID), got.CheckinEnabled)
	}
	if code := p.send(t, p.other, theirs); code == http.StatusCreated {
		t.Fatal("a cleared chat still takes messages")
	}
	if code := p.send(t, testUserID, *p.project.ChatSessionID); code != http.StatusCreated {
		t.Fatalf("clearing one member's lead stopped another's chat: %d", code)
	}
	got = p.put(t, p.other, map[string]any{"lead_agent_id": p.leadTwo}, http.StatusOK)
	if strOr(got.ChatSessionID) != theirs {
		t.Fatalf("picking again lost the history: %v", strOr(got.ChatSessionID))
	}
}

func TestProjectMemberChat_ConcurrentFirstOpen(t *testing.T) {
	p := newProjectPair(t)
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(p.other, http.MethodPut, "/api/projects/"+p.project.ID, map[string]any{"lead_agent_id": p.leadTwo}), p.other), "id", p.project.ID)
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			p.h.UpdateProject(w, req)
			codes[i] = w.Code
		}()
	}
	wg.Wait()
	got := p.get(t, p.other)
	cleanupProjectChat(t, *got.ChatSessionID)
	for _, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("concurrent first opens = %v", codes)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE project_id=$1 AND creator_id=$2`, p.project.ID, p.other); n != 1 {
		t.Fatalf("concurrent first opens made %d chats", n)
	}
}

func TestProjectMemberChat_LosingTheProjectEndsAccess(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	if code := p.send(t, p.other, theirs); code != http.StatusCreated {
		t.Fatalf("send = %d", code)
	}
	attachment := dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": p.other, "chat_session_id": theirs,
		"filename": "notes.txt", "url": "/uploads/notes.txt", "content_type": "text/plain", "size_bytes": 1,
	})
	readFile := func(userID string) int {
		w := httptest.NewRecorder()
		p.h.GetAttachmentByID(w, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodGet, "/api/attachments/"+attachment, nil), userID), "id", attachment))
		return w.Code
	}
	if got := readFile(p.other); got != http.StatusOK {
		t.Fatalf("owner reading their file = %d", got)
	}
	if got := readFile(testUserID); got != http.StatusNotFound {
		t.Fatalf("another member reading the file = %d, want 404", got)
	}

	p.put(t, testUserID, map[string]any{"visibility": projectaccess.VisibilityPrivate, "member_ids": []string{testUserID}}, http.StatusOK)
	if got := p.read(t, p.other, theirs); got != http.StatusNotFound {
		t.Errorf("read after losing the project = %d, want 404", got)
	}
	if got := readFile(p.other); got != http.StatusNotFound {
		t.Errorf("file after losing the project = %d, want 404", got)
	}
	if got := p.send(t, p.other, theirs); got != http.StatusNotFound {
		t.Errorf("send after losing the project = %d, want 404", got)
	}
	var taskID string
	if err := testPool.QueryRow(t.Context(), `SELECT id FROM agent_task_queue WHERE chat_session_id=$1`, theirs).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	task, err := p.h.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	if err := (&service.ChatWakeupService{Tasks: p.h.TaskService}).CheckClaim(t.Context(), task); !errors.Is(err, service.ErrChatWakeupClaimForbidden) {
		t.Errorf("claim after losing the project = %v", err)
	}
	if got := p.read(t, testUserID, *p.project.ChatSessionID); got != http.StatusOK {
		t.Errorf("the remaining member's chat = %d", got)
	}
	// Getting the project back brings the conversation back.
	p.put(t, testUserID, map[string]any{"member_ids": []string{testUserID, p.other}}, http.StatusOK)
	dbfx.Exec(t, `INSERT INTO project_member(project_id,workspace_id,user_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, p.project.ID, testWorkspaceID, p.other)
	if got := p.read(t, p.other, theirs); got != http.StatusOK {
		t.Errorf("read after returning = %d", got)
	}
}

func TestProjectMemberChat_DeleteEndsEveryChat(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	for user, session := range map[string]string{testUserID: *p.project.ChatSessionID, p.other: theirs} {
		if code := p.send(t, user, session); code != http.StatusCreated {
			t.Fatalf("send = %d", code)
		}
	}
	testutil.Call(t, p.h.DeleteProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodDelete, "/api/projects/"+p.project.ID, nil), testUserID), "id", p.project.ID)).Want(http.StatusNoContent)
	for _, session := range []string{*p.project.ChatSessionID, theirs} {
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE id=$1 AND status='archived'`, session); n != 1 {
			t.Errorf("chat %s was not archived", session)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND status<>'cancelled'`, session); n != 0 {
			t.Errorf("chat %s still has %d runs", session, n)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM project_member_chat WHERE project_id=$1`, p.project.ID); n != 0 {
		t.Errorf("delete left %d chat bindings", n)
	}
}

func TestProjectMemberChat_FlagOffKeepsData(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	off, _ := newWorkbenchHandler(t, false)
	on := p.h
	p.h = off
	p.put(t, p.other, map[string]any{"lead_agent_id": p.leadTwo}, http.StatusForbidden)
	p.put(t, p.other, map[string]any{"title": "Renamed while off"}, http.StatusOK)
	if got := p.send(t, p.other, theirs); got == http.StatusCreated {
		t.Fatal("a project chat took a message with the feature off")
	}
	p.h = on
	if got := p.get(t, p.other); strOr(got.ChatSessionID) != theirs || strOr(got.LeadAgentID) != p.leadTwo || got.Title != "Renamed while off" {
		t.Fatalf("after turning the feature back on: %+v", got)
	}
	if got := p.send(t, p.other, theirs); got != http.StatusCreated {
		t.Fatalf("send after turning the feature back on = %d", got)
	}
}
