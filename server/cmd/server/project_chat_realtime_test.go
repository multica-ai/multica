package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Every kind of chat content passes the same check, a restricted tool call
// included, and only a private project's conversation can fail it.
func TestProjectChatContentFollowsProjectAccess(t *testing.T) {
	content := map[string]events.Event{
		"reply":   {Type: protocol.EventChatDone, Payload: protocol.ChatDonePayload{Content: "secret"}},
		"message": {Type: protocol.EventChatMessage, Payload: map[string]any{"content": "secret"}},
		"stream":  {Type: protocol.EventTaskMessage, Payload: protocol.TaskMessagePayload{Type: "text", Content: "secret"}},
		"tool": {Type: protocol.EventTaskMessage, ToolDetailsRestricted: true,
			Payload: protocol.TaskMessagePayload{Type: "tool_use", Tool: "Bash", Input: map[string]any{"command": "secret"}}},
	}
	for _, tc := range []struct {
		name, session, owner string
		audienceDown, want   bool
	}{
		{name: "project member", session: ppProjectChat, owner: ppMember, want: true},
		{name: "removed from the private project", session: ppProjectChat, owner: ppPlain},
		{name: "workspace-visible project", session: ppPublicProjectChat, owner: ppPlain, want: true},
		{name: "ordinary chat", session: ppOrdinaryChat, owner: ppPlain, want: true},
		{name: "deleted session", session: ppDeletedChat, owner: ppPlain, want: true},
		{name: "session lookup fails", session: ppBrokenChat, owner: ppMember},
		{name: "audience lookup fails", session: ppProjectChat, owner: ppMember, audienceDown: true},
	} {
		for kind, e := range content {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				bus := events.New()
				fb := &fakeBroadcaster{}
				registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{fail: tc.audienceDown}))
				e.WorkspaceID, e.ChatSessionID, e.ChatSessionOwnerID = ppWorkspace, tc.session, tc.owner
				bus.Publish(e)
				if len(fb.workspaceCalls) != 0 || len(fb.userCalls) != 0 {
					t.Fatalf("chat content left the owner's scope: %+v", fb)
				}
				got := privateAudienceScopes(fb)
				if !tc.want {
					if len(got) != 0 {
						t.Fatalf("delivered to %v, want nobody", got)
					}
					return
				}
				if len(got) != 1 || got[0] != realtime.WorkspaceMemberScopeID(ppWorkspace, tc.owner) {
					t.Fatalf("delivered to %v, want only the owner", got)
				}
			})
		}
	}
}

// Two members each run their own conversation of one private project. One is
// removed through the real API while both runs are going: their stream and
// reply stop, on the socket and over REST, while the other member and the
// removed member's ordinary chat are unaffected.
func TestProjectChatRealtimeStopsAtProjectRemoval(t *testing.T) {
	ctx := context.Background()
	fx := workspaceFixture(t)
	removedID := fx.User(t, "Removed project member", "project-chat-removed@example.test")
	stayingID := fx.User(t, "Staying project member", "project-chat-staying@example.test")
	fx.Member(t, testWorkspaceID, removedID, "member")
	fx.Member(t, testWorkspaceID, stayingID, "member")
	var agentID, runtimeID string
	fx.QueryRow(t, `SELECT id, runtime_id FROM agent WHERE workspace_id=$1 AND name='Integration Test Agent'`, testWorkspaceID).Scan(&agentID, &runtimeID)
	projectID := fx.Insert(t, "project", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "Private project", "visibility": "private",
		"creator_type": "member", "creator_id": testUserID,
	})
	for _, id := range []string{testUserID, removedID, stayingID} {
		fx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id, added_by) VALUES ($1, $2, $3, $4)`,
			projectID, testWorkspaceID, id, testUserID)
	}

	hub := realtime.NewHub()
	go hub.Run()
	bus := events.New()
	registerListeners(bus, hub, newPrivateProjectAudience(db.New(testPool)))
	router, h := NewRouterWithOptions(testPool, hub, bus, analytics.NoopClient{}, nil, RouterOptions{})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	removed, removedToken := realtimeMembershipConn(t, server, removedID, testWorkspaceID)
	staying, stayingToken := realtimeMembershipConn(t, server, stayingID, testWorkspaceID)

	startRun := func(owner string, project bool) string {
		cols := testutil.Cols{"workspace_id": testWorkspaceID, "agent_id": agentID, "creator_id": owner, "title": "Chat", "status": "active"}
		if project {
			cols["project_id"], cols["is_project_main"] = projectID, true
		}
		session := fx.Insert(t, "chat_session", cols)
		return fx.Insert(t, "agent_task_queue", testutil.Cols{
			"agent_id": agentID, "runtime_id": runtimeID, "chat_session_id": session, "status": "running",
			"originator_user_id": owner, "accountable_user_id": owner, "dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
		})
	}
	seq := 0
	stream := func(task, text string) {
		seq++
		report := testutil.JSONRequest(http.MethodPost, "/api/daemon/tasks/"+task+"/messages",
			map[string]any{"messages": []any{map[string]any{"seq": seq, "type": "text", "content": text}}})
		report = testutil.WithURLParams(report, "taskId", task)
		report.Header.Set("X-User-ID", testUserID)
		testutil.Call(t, h.ReportTaskMessages, report).Want(http.StatusOK)
	}
	finish := func(task, text string) {
		result, _ := json.Marshal(map[string]string{"output": text})
		if _, err := h.TaskService.CompleteTask(ctx, util.MustParseUUID(task), result, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	readStatus := func(token, task string) int {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/tasks/"+task+"/messages", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	removedRun, stayingRun, ordinaryRun := startRun(removedID, true), startRun(stayingID, true), startRun(removedID, false)
	stream(removedRun, "before-removal")
	if got := readStatus(removedToken, removedRun); got != http.StatusOK {
		t.Fatalf("member's transcript read before removal: %d", got)
	}

	chatPrivacyRequest(t, server, testToken, http.MethodDelete, "/api/projects/"+projectID+"/members/"+removedID, nil, nil)
	if fx.Count(t, `SELECT count(*) FROM project_member WHERE project_id=$1 AND user_id=$2`, projectID, removedID) != 0 {
		t.Fatal("project membership was not removed")
	}

	stream(removedRun, "revoked-stream")
	finish(removedRun, "revoked-reply")
	stream(stayingRun, "staying-stream")
	finish(stayingRun, "staying-reply")
	stream(ordinaryRun, "ordinary-stream")
	finish(ordinaryRun, "ordinary-reply")
	if fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, removedRun) != 1 {
		t.Fatal("the removed member's run must complete for this test to mean anything")
	}

	bus.Publish(events.Event{Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, Payload: map[string]string{}})
	raw := func(frames []chatPrivacyFrame) string {
		var b strings.Builder
		for _, f := range frames {
			b.WriteString(f.raw + "\n")
		}
		return b.String()
	}
	removedGot := raw(readChatPrivacyFrames(t, removed, protocol.EventIssueUpdated))
	stayingGot := raw(readChatPrivacyFrames(t, staying, protocol.EventIssueUpdated))
	for _, want := range []string{"before-removal", "ordinary-stream", "ordinary-reply"} {
		if !strings.Contains(removedGot, want) {
			t.Errorf("removed member lost %q: %s", want, removedGot)
		}
	}
	for _, secret := range []string{"revoked-stream", "revoked-reply"} {
		if strings.Contains(removedGot, secret) {
			t.Errorf("removed member still received %q: %s", secret, removedGot)
		}
	}
	for _, want := range []string{"staying-stream", "staying-reply"} {
		if !strings.Contains(stayingGot, want) {
			t.Errorf("remaining member lost %q: %s", want, stayingGot)
		}
	}
	for _, tc := range []struct {
		name, token, task string
		want              int
	}{
		{"removed member, project run", removedToken, removedRun, http.StatusNotFound},
		{"removed member, ordinary run", removedToken, ordinaryRun, http.StatusOK},
		{"remaining member, project run", stayingToken, stayingRun, http.StatusOK},
	} {
		if got := readStatus(tc.token, tc.task); got != tc.want {
			t.Errorf("%s: transcript read = %d, want %d", tc.name, got, tc.want)
		}
	}
}
