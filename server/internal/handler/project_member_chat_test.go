package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	agentpkg "github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

// A file in a project chat stays in that chat. An issue is shared with the
// project, so linking the file would show it to people the chat is hidden from.
func TestProjectMemberChat_FilesNeverMoveToAnIssue(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	dbfx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_build_object('cli_version',$2::text) WHERE id=(SELECT runtime_id FROM agent WHERE id=$1)`,
		p.leadTwo, agentpkg.MinQuickCreateFieldsCLIVersion)
	file := func(session any) string {
		return dbfx.Insert(t, "attachment", testutil.Cols{
			"workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": p.other, "chat_session_id": session,
			"filename": "notes.txt", "url": "/uploads/notes.txt", "content_type": "text/plain", "size_bytes": 1,
		})
	}
	ordinaryChat := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": p.leadTwo, "creator_id": p.other, "title": "Ordinary chat", "explicitly_created_at": time.Now(),
	})
	call := func(h http.HandlerFunc, userID, method, path, id string, body map[string]any, code int) string {
		t.Helper()
		var out struct {
			ID     string `json:"id"`
			TaskID string `json:"task_id"`
		}
		req := withMemberEvalCtx(t, newRequestAs(userID, method, path+"?workspace_id="+testWorkspaceID, body), userID)
		testutil.Call(t, h, withURLParam(req, "id", id)).Want(code).JSON(&out)
		return out.ID + out.TaskID
	}
	create := func(userID string, ids ...string) string {
		t.Helper()
		id := call(p.h.CreateIssue, userID, http.MethodPost, "/api/issues", "", map[string]any{
			"title": "Has a file", "attachment_ids": ids, "allow_duplicate": true,
		}, http.StatusCreated)
		t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteIssueByID, id) })
		return id
	}
	linkedTo := func(attachment string) string {
		t.Helper()
		var issueID *string
		var session *string
		if err := testPool.QueryRow(t.Context(), `SELECT issue_id::text, chat_session_id::text FROM attachment WHERE id=$1`, attachment).Scan(&issueID, &session); err != nil {
			t.Fatal(err)
		}
		return strOr(issueID)
	}
	private, ordinary := file(theirs), file(ordinaryChat)

	attempt := func(who, userID string) {
		t.Helper()
		issueID := create(userID, private)
		call(p.h.UpdateIssue, userID, http.MethodPut, "/api/issues/"+issueID, issueID, map[string]any{
			"description": "Edited", "attachment_ids": []string{private},
		}, http.StatusOK)
		if got := linkedTo(private); got != "" {
			t.Fatalf("%s moved a project chat file to issue %s", who, got)
		}
	}
	attempt("another member", testUserID)
	attempt("the chat's owner", p.other)

	// Quick create hands the ids to an agent, so the private one must not get
	// that far; an ordinary chat's file still does.
	taskID := call(p.h.QuickCreateIssue, p.other, http.MethodPost, "/api/issues/quick-create", "", map[string]any{
		"agent_id": p.leadTwo, "prompt": "File this", "attachment_ids": []string{private, ordinary},
	}, http.StatusAccepted)
	var raw []byte
	if err := testPool.QueryRow(t.Context(), `SELECT context FROM agent_task_queue WHERE id=$1`, taskID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), private) || !strings.Contains(string(raw), ordinary) {
		t.Fatalf("quick create context = %s", raw)
	}

	// The write itself refuses too: the file may join the chat after the check.
	issueID := create(p.other, ordinary)
	if got := linkedTo(ordinary); got != issueID {
		t.Fatalf("an ordinary chat's file is linked to %q, want %s", got, issueID)
	}
	if res, err := p.h.Queries.LinkAttachmentsToIssue(t.Context(), db.LinkAttachmentsToIssueParams{
		IssueID: parseUUID(issueID), WorkspaceID: parseUUID(testWorkspaceID), AttachmentIds: []pgtype.UUID{parseUUID(private)},
	}); err != nil || res.LinkedCount != 0 {
		t.Fatalf("direct link = %d, %v", res.LinkedCount, err)
	}

	p.put(t, testUserID, map[string]any{"visibility": projectaccess.VisibilityPrivate, "member_ids": []string{testUserID}}, http.StatusOK)
	attempt("a member removed from the project", p.other)
	if n := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND chat_session_id=$2 AND issue_id IS NULL`, private, theirs); n != 1 {
		t.Fatal("the file left its chat")
	}
}

// The project keeps pointing at its chats, so the chat endpoint cannot move
// one away; an ordinary chat still changes project freely.
func TestProjectMemberChat_CannotLeaveItsProject(t *testing.T) {
	p := newProjectPair(t)
	theirs := *p.join(t).ChatSessionID
	elsewhere := createChatProjectTestProject(t, testWorkspaceID, "Elsewhere", "")
	patch := func(userID, session string, body map[string]any) int {
		w := httptest.NewRecorder()
		p.h.UpdateChatSession(w, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPatch, "/api/chat/sessions/"+session, body), userID), "sessionId", session))
		return w.Code
	}
	for userID, session := range map[string]string{testUserID: *p.project.ChatSessionID, p.other: theirs} {
		for _, target := range []any{nil, elsewhere} {
			if got := patch(userID, session, map[string]any{"project_id": target}); got != http.StatusConflict {
				t.Errorf("moving a project chat to %v = %d, want 409", target, got)
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE id=$1 AND project_id=$2`, session, p.project.ID); n != 1 {
			t.Errorf("chat %s left its project", session)
		}
		if got := p.send(t, userID, session); got != http.StatusCreated {
			t.Errorf("send after the refused move = %d", got)
		}
	}
	ordinary := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": p.leadTwo, "creator_id": p.other, "title": "Ordinary chat", "explicitly_created_at": time.Now(),
	})
	for _, target := range []any{elsewhere, nil} {
		if got := patch(p.other, ordinary, map[string]any{"project_id": target}); got != http.StatusOK {
			t.Errorf("moving an ordinary chat to %v = %d", target, got)
		}
	}
}

// Reply and failure marks, the banner signal and the read cursor belong to the
// member whose chat they are in, whichever row holds that chat, and stop for a
// member removed while their lead is still answering.
func TestProjectMemberChat_ActivityFollowsEachOwner(t *testing.T) {
	p := newProjectPair(t)
	mine, theirs := *p.project.ChatSessionID, *p.join(t).ChatSessionID
	outsider := createWorkspaceMemberUser(t, "No chat here", fmt.Sprintf("none-%d@example.test", time.Now().UnixNano()))
	dbfx.Exec(t, `UPDATE chat_session SET last_read_at=now() WHERE id=ANY($1::uuid[])`, []string{mine, theirs})
	signals := map[string]string{}
	p.bus.Subscribe(protocol.EventProjectChatActivity, func(e events.Event) { signals[e.ChatSessionID] = e.ChatSessionOwnerID })
	type row struct {
		SessionID string `json:"session_id"`
		MessageID string `json:"message_id"`
		Failed    bool   `json:"failed"`
	}
	activity := func(userID, session string) []row {
		t.Helper()
		var out []row
		testutil.Call(t, p.h.ProjectChatActivity, withMemberEvalCtx(t, newRequestAs(userID, http.MethodGet, "/api/chat/project-activity?session="+session, nil), userID)).Want(http.StatusOK).JSON(&out)
		return out
	}
	start := func(userID, session string) pgtype.UUID {
		t.Helper()
		if got := p.send(t, userID, session); got != http.StatusCreated {
			t.Fatalf("send = %d", got)
		}
		var id string
		if err := testPool.QueryRow(t.Context(), `UPDATE agent_task_queue SET status='running', started_at=now() WHERE chat_session_id=$1 AND status='queued' RETURNING id`, session).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return parseUUID(id)
	}
	reply := func(task pgtype.UUID) {
		t.Helper()
		if _, err := p.h.TaskService.CompleteTask(t.Context(), task, []byte(`{"output":"Private result"}`), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	transcript := func(userID string, task pgtype.UUID) int {
		w := httptest.NewRecorder()
		id := uuidToString(task)
		p.h.ListTaskMessagesByUser(w, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodGet, "/api/tasks/"+id+"/messages", nil), userID), "taskId", id))
		return w.Code
	}

	reply(start(testUserID, mine))
	failing := start(p.other, theirs)
	if _, err := p.h.TaskService.FailTask(t.Context(), failing, "private diagnostic", "", "", "", "agent_error.model", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if signals[mine] != testUserID || signals[theirs] != p.other || len(signals) != 2 {
		t.Fatalf("signals = %v", signals)
	}
	a, b := activity(testUserID, ""), activity(p.other, "")
	if len(a) != 1 || a[0].SessionID != mine || a[0].Failed {
		t.Fatalf("first member's marks = %+v", a)
	}
	if len(b) != 1 || b[0].SessionID != theirs || !b[0].Failed {
		t.Fatalf("second member's marks = %+v", b)
	}
	if got := activity(outsider, ""); len(got) != 0 {
		t.Fatalf("somebody without a chat sees %+v", got)
	}
	// A notification opens its owner's chat only.
	if len(activity(p.other, theirs)) != 1 || len(activity(p.other, mine)) != 0 || len(activity(testUserID, theirs)) != 0 {
		t.Fatal("a notification target resolves for the wrong member")
	}

	testutil.Call(t, p.h.MarkChatSessionRead, withURLParam(withMemberEvalCtx(t, newRequestAs(p.other, http.MethodPost, "/api/chat/sessions/"+theirs+"/read?through="+b[0].MessageID, nil), p.other), "sessionId", theirs)).Want(http.StatusNoContent)
	if len(activity(p.other, "")) != 0 || len(activity(testUserID, "")) != 1 {
		t.Fatal("reading one chat did not clear exactly its own mark")
	}

	// Clearing the lead ends the chat, so it no longer notifies.
	reply(start(p.other, theirs))
	if len(activity(p.other, "")) != 1 {
		t.Fatal("no mark for the second member's next reply")
	}
	p.put(t, p.other, map[string]any{"lead_agent_id": nil}, http.StatusOK)
	if len(activity(p.other, "")) != 0 {
		t.Fatal("a chat without a lead still shows a mark")
	}
	p.put(t, p.other, map[string]any{"lead_agent_id": p.leadTwo}, http.StatusOK)

	p.put(t, testUserID, map[string]any{"visibility": projectaccess.VisibilityPrivate, "member_ids": []string{testUserID, p.other}}, http.StatusOK)
	leaving, staying := start(p.other, theirs), start(testUserID, mine)
	if got := transcript(p.other, leaving); got != http.StatusOK {
		t.Fatalf("own run before removal = %d", got)
	}
	if got := transcript(testUserID, leaving); got == http.StatusOK {
		t.Fatal("another member reads the run")
	}
	dbfx.Exec(t, `DELETE FROM project_member WHERE project_id=$1 AND user_id=$2`, p.project.ID, p.other)
	clear(signals)
	reply(leaving)
	reply(staying)
	if len(signals) != 1 || signals[mine] != testUserID {
		t.Errorf("signals after the removal = %v", signals)
	}
	if len(activity(p.other, "")) != 0 || len(activity(p.other, theirs)) != 0 || transcript(p.other, leaving) != http.StatusNotFound {
		t.Error("a removed member still reaches their project chat")
	}
	if len(activity(testUserID, "")) != 1 || transcript(testUserID, staying) != http.StatusOK {
		t.Error("the removal touched the remaining member")
	}
}

func TestArchiveAndRestoreProjectKeepsMemberCheckinsOff(t *testing.T) {
	p := newProjectPair(t)
	p.join(t)
	for _, user := range []string{testUserID, p.other} {
		got := p.put(t, user, map[string]any{
			"checkin_enabled": true, "checkin_interval_seconds": 1800, "checkin_instructions": "Review open issues",
		}, http.StatusOK)
		if !got.CheckinEnabled || got.CheckinNextAt == nil {
			t.Fatal("expected a scheduled check-in before archiving")
		}
	}

	if w := archiveProjectForTest(t, testUserID, p.project.ID); w.Code != http.StatusOK {
		t.Fatalf("archive: %d %s", w.Code, w.Body.String())
	}
	if w := restoreProjectForTest(t, testUserID, p.project.ID); w.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	for _, user := range []string{testUserID, p.other} {
		got := p.get(t, user)
		if got.CheckinEnabled || got.CheckinNextAt != nil || strOr(got.CheckinPausedReason) != "project_closed" {
			t.Errorf("restored check-in for %s: enabled=%v next=%q reason=%q", user, got.CheckinEnabled, strOr(got.CheckinNextAt), strOr(got.CheckinPausedReason))
		}
		if got.CheckinIntervalSeconds != 1800 {
			t.Errorf("lost check-in preferences for %s", user)
		}
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM project_member_chat WHERE project_id=$1 AND user_id=$2 AND checkin_instructions=$3", p.project.ID, p.other, "Review open issues"); n != 1 {
		t.Error("lost the second member's check-in instructions")
	}

	resumed := p.put(t, p.other, map[string]any{"checkin_enabled": true}, http.StatusOK)
	if !resumed.CheckinEnabled || resumed.CheckinNextAt == nil || resumed.CheckinPausedReason != nil || resumed.CheckinIntervalSeconds != 1800 {
		t.Error("the second member could not resume their own check-in with the saved interval")
	}
	if original := p.get(t, testUserID); original.CheckinEnabled || original.CheckinNextAt != nil {
		t.Error("resuming one member's check-in restarted the original chat's schedule")
	}
}

// Pause deletion after it locks the session. The archive must wait for that
// session without holding the member row that deletion needs next.
func TestArchiveProjectWaitsForMemberChatDeletion(t *testing.T) {
	p := newProjectPair(t)
	sessionID := *p.join(t).ChatSessionID
	p.put(t, p.other, map[string]any{"checkin_enabled": true}, http.StatusOK)
	ctx := t.Context()
	session, err := p.h.Queries.GetChatSession(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	qtx := p.h.Queries.WithTx(tx)
	if _, err := qtx.LockChatSessionForDelete(ctx, session.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- archiveProjectForTest(t, testUserID, p.project.ID) }()
	for !waitForWaiterBlockedBy(t, int(tx.Conn().PgConn().PID()), 50*time.Millisecond) {
		select {
		case w := <-done:
			t.Fatalf("archive finished before deletion: %d %s", w.Code, w.Body.String())
		default:
		}
	}
	if _, err = service.DeleteChatSessionRows(ctx, qtx, session); err == nil {
		err = tx.Commit(ctx)
	} else {
		_ = tx.Rollback(ctx)
	}
	w := <-done
	if err != nil {
		t.Fatalf("delete member chat: %v", err)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("archive: %d %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM project_member_chat WHERE chat_session_id=$1", sessionID); n != 0 {
		t.Error("deleted member chat still bound to the project")
	}
}

func legacyMemberCheckin(t *testing.T) (projectPair, string) {
	t.Helper()
	p := newProjectPair(t)
	sessionID := *p.join(t).ChatSessionID
	// Older versions archived only the project row. Activity at the
	// archive boundary still belongs to the old schedule.
	dbfx.Exec(t, "UPDATE project SET archived_at=now() - interval '1 hour' WHERE id=$1", p.project.ID)
	dbfx.Exec(t, `UPDATE project_member_chat mc
		SET checkin_enabled=true, checkin_next_at=now() - interval '1 minute',
		    checkin_last_activity_at=p.archived_at, updated_at=p.archived_at
		FROM project p WHERE mc.project_id=p.id AND p.id=$1 AND mc.user_id=$2`, p.project.ID, p.other)
	return p, sessionID
}

func TestRestoreProjectDisablesLegacyMemberCheckin(t *testing.T) {
	p, sessionID := legacyMemberCheckin(t)
	p.restoreWithoutMemberCheckin(t, sessionID)
}

func TestRestoreProjectKeepsEditedInstructionsWithoutRestartingCheckin(t *testing.T) {
	p, sessionID := legacyMemberCheckin(t)
	const instructions = "Review blocked issues"
	p.put(t, p.other, map[string]any{"checkin_instructions": instructions}, http.StatusOK)
	p.restoreWithoutMemberCheckin(t, sessionID)
	if n := dbfx.Count(t, "SELECT count(*) FROM project_member_chat WHERE chat_session_id=$1 AND checkin_instructions=$2", sessionID, instructions); n != 1 {
		t.Error("restore lost the instructions saved while archived")
	}
}

func TestRestoreProjectDisablesLegacyCheckinWithoutActivity(t *testing.T) {
	p, sessionID := legacyMemberCheckin(t)
	dbfx.Exec(t, "UPDATE project_member_chat SET checkin_last_activity_at=NULL WHERE chat_session_id=$1", sessionID)
	p.put(t, p.other, map[string]any{"lead_agent_id": p.leadTwo}, http.StatusOK)
	p.restoreWithoutMemberCheckin(t, sessionID)
}

func (p projectPair) restoreWithoutMemberCheckin(t *testing.T, sessionID string) {
	t.Helper()
	if w := restoreProjectForTest(t, testUserID, p.project.ID); w.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	if got := p.get(t, p.other); got.CheckinEnabled || got.CheckinNextAt != nil || strOr(got.CheckinPausedReason) != "project_closed" {
		t.Errorf("legacy check-in after restore: enabled=%v next=%q reason=%q", got.CheckinEnabled, strOr(got.CheckinNextAt), strOr(got.CheckinPausedReason))
	}
	if w := createIssueForArchiveTest(t, map[string]any{"title": "Activity after restore", "project_id": p.project.ID}); w.Code != http.StatusCreated {
		t.Fatalf("create issue: %d %s", w.Code, w.Body.String())
	}
	scheduler := service.ProjectCheckinService{Tasks: p.h.TaskService}
	if err := scheduler.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND status='queued'", sessionID); n != 0 {
		t.Errorf("queued %d runs for the restored member chat", n)
	}
}

func TestRestoreProjectKeepsMemberCheckinEnabledWhileArchived(t *testing.T) {
	p := newProjectPair(t)
	p.join(t)
	if w := archiveProjectForTest(t, testUserID, p.project.ID); w.Code != http.StatusOK {
		t.Fatalf("archive: %d %s", w.Code, w.Body.String())
	}
	saved := p.put(t, p.other, map[string]any{"checkin_enabled": true, "checkin_interval_seconds": 1800}, http.StatusOK)
	if !saved.CheckinEnabled || saved.CheckinNextAt == nil {
		t.Fatal("expected a scheduled check-in while archived")
	}
	if w := restoreProjectForTest(t, testUserID, p.project.ID); w.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	got := p.get(t, p.other)
	if !got.CheckinEnabled || strOr(got.CheckinNextAt) != *saved.CheckinNextAt || got.CheckinIntervalSeconds != 1800 {
		t.Error("restore changed the member's explicit schedule")
	}
}

func TestRestoreProjectRollsBackMemberCheckinsOnCommitFailure(t *testing.T) {
	p := newProjectPair(t)
	p.join(t)
	saved := p.put(t, p.other, map[string]any{"checkin_enabled": true}, http.StatusOK)
	dbfx.Exec(t, "UPDATE project SET archived_at=now() WHERE id=$1", p.project.ID)

	p.h.TxStarter = rollbackOnCommitTxStarter{pool: testPool}
	published := false
	p.bus.Subscribe(protocol.EventProjectUpdated, func(events.Event) { published = true })
	req := newRequest(http.MethodPost, "/api/projects/"+p.project.ID+"/restore", nil)
	testutil.Call(t, p.h.RestoreProject, withURLParam(req, "id", p.project.ID)).Want(http.StatusInternalServerError)
	if published {
		t.Error("restore published a project update after rollback")
	}
	got := p.get(t, p.other)
	if got.ArchivedAt == nil || !got.CheckinEnabled || strOr(got.CheckinNextAt) != strOr(saved.CheckinNextAt) {
		t.Error("failed restore changed the archive or member schedule")
	}
}
