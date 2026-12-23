package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestProjectChannel(t *testing.T) {
	h, _ := newWorkbenchHandler(t, true)
	agent := createHandlerTestAgent(t, "Moderator", []byte("[]"))
	var p ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest("POST", "/api/projects", map[string]any{"title": "Shared work", "lead_agent_id": agent}), testUserID)).Want(201).JSON(&p)
	cleanupCreatedProject(t, p.ID, p.ChatSessionID)
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM project_channel_reader WHERE project_id=$1", p.ID)
		dbfx.Exec(t, "DELETE FROM project_channel_post WHERE project_id=$1", p.ID)
	})
	peer := createWorkspaceMemberUser(t, "Teammate", uuidToString(dbid.NewV7())+"@multica.test")
	as := func(user string, data any) *http.Request {
		method := "POST"
		if data == nil {
			method = "GET"
		}
		return withURLParam(withMemberEvalCtx(t, newRequestAs(user, method, "/api/projects/"+p.ID+"/channel", data), user), "id", p.ID)
	}
	req := func(data any) *http.Request { return as(testUserID, data) }
	off, _ := newWorkbenchHandler(t, false)
	testutil.Call(t, off.ProjectChannel, req(nil)).Want(403)
	get := func() []channelMessage {
		var data struct {
			Messages []channelMessage `json:"messages"`
		}
		testutil.Call(t, h.ProjectChannel, req(nil)).Want(200).JSON(&data)
		return data.Messages
	}
	if len(get()) != 0 {
		t.Fatal("private history leaked")
	}
	post := channelInput{Request: dbid.NewV7(), Visibility: p.Visibility, Body: "First topic"}
	for range 2 {
		testutil.Call(t, h.ProjectChannel, req(post)).Want(204)
	}
	feed := get()
	if len(feed) != 1 || feed[0].Task.Valid {
		t.Fatal("ordinary post triggered work or duplicated")
	}
	post.Root = feed[0].ID
	post.Request = dbid.NewV7()
	post.Reply = dbid.NewV7()
	testutil.Call(t, h.ProjectChannel, req(post)).Want(409)
	post.Reply = post.Root
	post.Excerpt = "First"
	post.Broadcast = true
	testutil.Call(t, h.ProjectChannel, req(post)).Want(204)
	testutil.Call(t, h.ProjectChannel, req(channelInput{Root: post.Root, Read: true})).Want(204)
	feed = get()
	if len(feed) != 2 || !feed[1].Broadcast || feed[1].Seen == nil {
		t.Fatalf("bad thread: %+v", feed)
	}
	post.Request = dbid.NewV7()
	post.Lead = parseUUID(agent)
	post.Broadcast = false
	testutil.Call(t, h.ProjectChannel, req(post)).Want(204)
	feed = get()
	if len(feed) != 3 || !feed[2].Task.Valid {
		t.Fatalf("expected queued reply: %+v", feed)
	}
	var sid string
	if err := testPool.QueryRow(t.Context(), "SELECT session_id FROM project_channel_post WHERE id=$1", feed[2].ID).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	if sid == *p.ChatSessionID {
		t.Fatal("private session reused")
	}
	cleanupCreatedProject(t, p.ID, &sid)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now(),dispatched_at=now() WHERE id=$1", feed[2].Task)
	dbfx.Exec(t, "INSERT INTO task_supplement_capability(task_id,workspace_id,capability) VALUES($1,$2,'task-supplement-v1')", feed[2].Task, testWorkspaceID)
	post.Request = dbid.NewV7()
	testutil.Call(t, h.ProjectChannel, as(peer, post)).Want(204)
	feed = get()
	if len(feed) != 4 || !feed[2].CanSupplement || feed[2].Status != "running" || !feed[3].Task.Valid || feed[2].Task == feed[3].Task || feed[3].Status != "queued" {
		t.Fatal("missing distinct queued follow-up")
	}
	if feed[3].Author != parseUUID(peer) || feed[3].Request.Valid {
		t.Fatal("peer must keep authorship and private request id")
	}
	testutil.Call(t, h.ProjectChannel, as(peer, channelInput{Stop: feed[2].Task})).Want(403)
	testutil.Call(t, h.ProjectChannel, req(channelInput{Stop: feed[3].Task})).Want(403)
	foreign := post
	foreign.Request = dbid.NewV7()
	foreign.Supplement = feed[2].Task
	testutil.Call(t, h.ProjectChannel, as(peer, foreign)).Want(409)
	var count int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND id IN ($2,$3)", sid, feed[2].Task, feed[3].Task).Scan(&count); err != nil || count != 2 {
		t.Fatalf("requests must use one queue: %v", err)
	}
	testutil.Call(t, h.GetChatSession, withURLParam(req(nil), "sessionId", sid)).Want(403)
	dbfx.Exec(t, "INSERT INTO chat_message(chat_session_id,role,content,task_id) VALUES($1,'assistant','Project answer',$2)", sid, feed[2].Task)
	feed = get()
	if len(feed) != 5 || !feed[4].Agent || feed[4].Root != post.Root || feed[4].Reply != feed[2].ID || feed[4].Body != "Project answer" {
		t.Fatal("assistant response missing from original thread")
	}
	session, err := h.Queries.GetChatSession(t.Context(), parseUUID(sid))
	if err != nil {
		t.Fatal(err)
	}
	task, err := h.Queries.GetAgentTask(t.Context(), feed[3].Task)
	if err != nil {
		t.Fatal(err)
	}
	if task.InitiatorUserID != parseUUID(peer) {
		t.Fatal("queued task must belong to the requesting member")
	}
	prompt, err := h.projectDiscussionPrompt(t.Context(), parseUUID(p.ID), session, task, "next question")
	if err != nil || !strings.Contains(prompt, "Project answer") || !strings.Contains(prompt, "next question") {
		t.Fatalf("follow-up missed previous answer: %v %q", err, prompt)
	}
	post.Request = dbid.NewV7()
	post.Lead = dbid.NewV7()
	testutil.Call(t, h.ProjectChannel, req(post)).Want(409)
	post.Lead = feed[4].Author
	post.Visibility = "stale-audience"
	testutil.Call(t, h.ProjectChannel, req(post)).Want(409)
	if len(get()) != 5 {
		t.Fatal("stale recipient or audience accepted")
	}
	post.Visibility = p.Visibility
	post.Supplement = feed[3].Task
	testutil.Call(t, h.ProjectChannel, req(post)).Want(409)
	post.Supplement = feed[2].Task
	post.Body = "Use the same cohort"
	testutil.Call(t, h.ProjectChannel, req(post)).Want(204)
	feed = get()
	if len(feed) != 6 || feed[5].Task.Valid {
		t.Fatal("supplement should not queue another request")
	}
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM chat_task_supplement WHERE task_id=$1", post.Supplement).Scan(&count); err != nil || count != 1 {
		t.Fatalf("missing supplement: %v", err)
	}
}
