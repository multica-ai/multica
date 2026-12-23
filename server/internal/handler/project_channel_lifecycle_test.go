package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

type channelOverlay struct{ called bool }

func (o *channelOverlay) BuildTaskOverlay(context.Context, pgtype.UUID, db.Agent) (runtimeapps.MCPOverlayResult, error) {
	o.called = true
	return runtimeapps.MCPOverlayResult{MCPOverlay: json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:1"}}}`)}, nil
}

type channelFixture struct {
	h     *Handler
	p     ProjectResponse
	agent string
	peer  string
}

func (f *channelFixture) as(t *testing.T, user string, data any) *http.Request {
	method := "POST"
	if data == nil {
		method = "GET"
	}
	return withURLParam(withMemberEvalCtx(t, newRequestAs(user, method, "/api/projects/"+f.p.ID+"/channel", data), user), "id", f.p.ID)
}

func (f *channelFixture) feed(t *testing.T, user string) []channelMessage {
	t.Helper()
	var data struct {
		Messages []channelMessage `json:"messages"`
	}
	testutil.Call(t, f.h.ProjectChannel, f.as(t, user, nil)).Want(200).JSON(&data)
	return data.Messages
}

func (f *channelFixture) post(t *testing.T, user string, in channelInput) {
	t.Helper()
	in.Request = dbid.NewV7()
	in.Visibility = f.p.Visibility
	testutil.Call(t, f.h.ProjectChannel, f.as(t, user, in)).Want(204)
}

func newChannelFixture(t *testing.T, visibility string) *channelFixture {
	t.Helper()
	h, _ := newWorkbenchHandler(t, true)
	f := &channelFixture{h: h, agent: createHandlerTestAgent(t, "Moderator", []byte("[]"))}
	f.peer = createWorkspaceMemberUser(t, "Teammate", uuidToString(dbid.NewV7())+"@multica.test")
	body := map[string]any{"title": "Shared work", "lead_agent_id": f.agent}
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest("POST", "/api/projects", body), testUserID)).Want(201).JSON(&f.p)
	cleanupCreatedProject(t, f.p.ID, f.p.ChatSessionID)
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM chat_task_supplement WHERE chat_session_id IN (SELECT session_id FROM project_channel_post WHERE project_id=$1)", f.p.ID)
		dbfx.Exec(t, "DELETE FROM task_supplement_capability WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id=$1)", f.agent)
		dbfx.Exec(t, "DELETE FROM project_channel_post WHERE project_id=$1", f.p.ID)
	})
	if visibility == "private" {
		dbfx.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", f.p.ID)
		f.p.Visibility = "private"
		for _, u := range []string{testUserID, f.peer} {
			dbfx.Exec(t, "INSERT INTO project_member(project_id,workspace_id,user_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", f.p.ID, testWorkspaceID, u)
		}
	}
	// Kickoff work on the private lead chat is not under test.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='cancelled' WHERE agent_id=$1", f.agent)
	return f
}

func startChannelTask(t *testing.T, task pgtype.UUID) {
	t.Helper()
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now(), dispatched_at=now() WHERE id=$1", task)
}

func channelTaskStatus(t *testing.T, task any) (s string) {
	t.Helper()
	if err := testPool.QueryRow(t.Context(), "SELECT status FROM agent_task_queue WHERE id=$1", task).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func claimChannelTask(t *testing.T, h *Handler) (int, string) {
	t.Helper()
	runtimeID := handlerTestRuntimeID(t)
	w := httptest.NewRecorder()
	h.ClaimTaskByRuntime(w, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil), "runtimeId", runtimeID))
	return w.Code, w.Body.String()
}

// A retryable failure moves the turn to a new task id.
func TestProjectChannelRetryAnswer(t *testing.T) {
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "Which number is right?", Lead: parseUUID(f.agent)})
	task := f.feed(t, testUserID)[0].Task
	startChannelTask(t, task)
	if _, err := f.h.TaskService.FailTask(t.Context(), task, "runtime restarted", "", "", "", "runtime_recovery", false, "", ""); err != nil {
		t.Fatal(err)
	}
	var child string
	if err := testPool.QueryRow(t.Context(), "SELECT id FROM agent_task_queue WHERE retry_of_task_id=$1", task).Scan(&child); err != nil {
		t.Fatalf("no retry child: %v", err)
	}
	if code, body := claimChannelTask(t, f.h); code != 200 || !strings.Contains(body, child) || !strings.Contains(body, "Which number is right?") {
		t.Fatal("retry lost original requester or input")
	}
	completeChannelTask(t, f, parseUUID(child), "32 percent")
	feed := f.feed(t, testUserID)
	if len(feed) != 2 || feed[0].Task != parseUUID(child) || feed[0].Status != "completed" || feed[1].Reply != feed[0].ID || feed[1].Body != "32 percent" {
		t.Fatalf("retry not linked to original request: %+v", feed)
	}
	f.post(t, f.peer, channelInput{Body: "Check again", Lead: parseUUID(f.agent), Root: feed[0].ID, Reply: feed[1].ID, Excerpt: "32 percent"})
	code, body := claimChannelTask(t, f.h)
	if code != 200 || !strings.Contains(body, "Moderator: 32 percent") {
		t.Fatal("retry answer missing from follow-up history")
	}
}

// Guidance accepted while running, then the turn ends before delivery.
func TestProjectChannelUndeliveredSupplement(t *testing.T) {
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "Summarize", Lead: parseUUID(f.agent)})
	root := f.feed(t, testUserID)[0]
	startChannelTask(t, root.Task)
	dbfx.Exec(t, "INSERT INTO task_supplement_capability(task_id,workspace_id,capability) VALUES($1,$2,'task-supplement-v1')", root.Task, testWorkspaceID)
	f.post(t, testUserID, channelInput{Root: root.Root, Body: "Mobile only", Lead: parseUUID(f.agent), Supplement: root.Task})
	if _, err := f.h.TaskService.CompleteTask(t.Context(), root.Task, completeResult(t, "All platforms"), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	feed := f.feed(t, testUserID)
	if len(feed) != 3 || feed[1].Status != "queued" || feed[1].Body != "Mobile only" || feed[1].Task == root.Task {
		t.Fatalf("supplement not queued: %+v", feed)
	}
	code, body := claimChannelTask(t, f.h)
	if code != 200 || !strings.Contains(body, "Mobile only") || channelTaskStatus(t, feed[1].Task) != "dispatched" {
		t.Fatal("supplement was not delivered as follow-up")
	}
	completeChannelTask(t, f, feed[1].Task, "Mobile answer")
	after := f.feed(t, testUserID)
	if len(after) != 4 || after[3].Reply != feed[1].ID || after[3].Body != "Mobile answer" {
		t.Fatalf("wrong supplement answer: %+v", after)
	}
}

// The member whose request opened the lead's queue loses project access.
func TestProjectChannelQueueSurvivesFirstCaller(t *testing.T) {
	f := newChannelFixture(t, "private")
	// The peer opens the queue and later leaves; the lead's owner stays.
	leaver, stayer := f.peer, testUserID
	f.post(t, leaver, channelInput{Body: "First ask", Lead: parseUUID(f.agent)})
	root := f.feed(t, leaver)[0]
	completeChannelTask(t, f, root.Task, "First answer")
	dbfx.Exec(t, "DELETE FROM project_member WHERE project_id=$1 AND user_id=$2", f.p.ID, leaver)
	f.post(t, stayer, channelInput{Root: root.Root, Body: "Ask after they left", Lead: parseUUID(f.agent)})
	feed := f.feed(t, stayer)
	last := feed[len(feed)-1].Task
	code, body := claimChannelTask(t, f.h)
	if code != 200 || !strings.Contains(body, "Ask after they left") || channelTaskStatus(t, last) != "dispatched" {
		t.Fatal("a remaining member's request was not claimed")
	}
}

// Six members open different threads with the same lead at the same time.
func TestProjectChannelConcurrentThreads(t *testing.T) {
	f := newChannelFixture(t, "")
	const n, rounds = 6, 8
	users := []string{testUserID, f.peer}
	for len(users) < n {
		users = append(users, createWorkspaceMemberUser(t, "Member", uuidToString(dbid.NewV7())+"@multica.test"))
	}
	bad := map[string]int{}
	var mu sync.Mutex
	for range rounds {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, user := range users {
			req := f.as(t, user, channelInput{Request: dbid.NewV7(), Visibility: f.p.Visibility, Body: fmt.Sprint("topic ", i), Lead: parseUUID(f.agent)})
			wg.Go(func() {
				<-start
				w := httptest.NewRecorder()
				f.h.ProjectChannel(w, req)
				if w.Code != 204 {
					mu.Lock()
					bad[fmt.Sprint(w.Code, " ", strings.TrimSpace(w.Body.String()))]++
					mu.Unlock()
				}
			})
		}
		close(start)
		wg.Wait()
	}
	feed := f.feed(t, testUserID)
	if len(bad) > 0 || len(feed) != n*rounds {
		t.Fatalf("expected %d new threads, got %d, rejected=%v", n*rounds, len(feed), bad)
	}
	for _, post := range feed {
		if post.ID != post.Root || !post.Task.Valid {
			t.Fatal("concurrent mention lost its thread or task")
		}
	}
}

// Deleting the first caller must leave the shared queue intact.
func TestProjectChannelAccountDeletionKeepsPeerAnswer(t *testing.T) {
	f, _ := channelWithTwoTurns(t)
	sessions, err := f.h.Queries.ListAccountDeletionChatSessions(t.Context(), parseUUID(testUserID))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.IsProjectChannel && s.ProjectID == parseUUID(f.p.ID) {
			t.Fatal("account deletion would remove a shared queue")
		}
	}
}

func completeChannelTask(t *testing.T, f *channelFixture, task pgtype.UUID, answer string) {
	t.Helper()
	startChannelTask(t, task)
	if _, err := f.h.TaskService.CompleteTask(t.Context(), task, completeResult(t, answer), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
}

func channelWithTwoTurns(t *testing.T) (*channelFixture, string) {
	t.Helper()
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "First ask", Lead: parseUUID(f.agent)})
	root := f.feed(t, testUserID)[0]
	completeChannelTask(t, f, root.Task, "First answer")
	f.post(t, f.peer, channelInput{Root: root.Root, Body: "Peer ask", Lead: parseUUID(f.agent)})
	feed := f.feed(t, f.peer)
	task := feed[len(feed)-1].Task
	completeChannelTask(t, f, task, "Peer answer")
	return f, uuidToString(task)
}

// Both members see the run, but only its requester sees the raw result.
func TestProjectChannelTaskListOwner(t *testing.T) {
	f, peerTask := channelWithTwoTurns(t)
	for name, user := range map[string]string{"first caller": testUserID, "requester": f.peer} {
		w := httptest.NewRecorder()
		f.h.ListAgentTasks(w, withURLParam(withMemberEvalCtx(t, newRequestAs(user, "GET", "/api/agents/"+f.agent+"/tasks", nil), user), "id", f.agent))
		var rows []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		found := false
		for _, r := range rows {
			if r["id"] == peerTask {
				found = true
				if (r["result"] != nil) != (user == f.peer) {
					t.Errorf("incorrect result visibility for %s", name)
				}
			}
		}
		if !found {
			t.Errorf("missing task for %s", name)
		}
	}
	target, ok := f.h.requireDaemonTaskMessageTarget(httptest.NewRecorder(), newOwnerDaemonRequest("POST", "/", nil), peerTask)
	if !ok || target.scope.ChatSessionOwnerID != f.peer {
		t.Error("live transcript did not target the requester")
	}
}

// Shared turns never inherit personal apps, including on retry.
func TestProjectChannelRetryAppAccess(t *testing.T) {
	f := newChannelFixture(t, "")
	p := featureflag.NewStaticProvider()
	p.Set(featureflags.MulticaV1, featureflag.Rule{Default: true})
	p.Set(featureflags.ComposioMCPApps, featureflag.Rule{Default: true})
	f.h.FeatureFlags = featureflag.NewService(p)
	f.h.TaskService.FeatureFlags = f.h.FeatureFlags
	overlay := &channelOverlay{}
	f.h.TaskService.Composio = overlay
	f.post(t, testUserID, channelInput{Body: "Ask", Lead: parseUUID(f.agent)})
	task := f.feed(t, testUserID)[0].Task
	startChannelTask(t, task)
	if _, err := f.h.TaskService.FailTask(t.Context(), task, "runtime restarted", "", "", "", "runtime_recovery", false, "", ""); err != nil {
		t.Fatal(err)
	}
	var first, retry bool
	if err := testPool.QueryRow(t.Context(), "SELECT p.runtime_mcp_overlay IS NOT NULL, c.runtime_mcp_overlay IS NOT NULL FROM agent_task_queue c JOIN agent_task_queue p ON p.id=c.retry_of_task_id WHERE p.id=$1", task).Scan(&first, &retry); err != nil {
		t.Fatal(err)
	}
	if first || retry || overlay.called {
		t.Fatal("shared task acquired personal app access")
	}
	// Even a task persisted before the fix must not deliver credentials.
	dbfx.Exec(t, `UPDATE agent_task_queue SET runtime_mcp_overlay='{"mcpServers":{"privateTest":{"type":"http","url":"http://127.0.0.1:1"}}}' WHERE retry_of_task_id=$1`, task)
	code, body := claimChannelTask(t, f.h)
	if code != 200 || strings.Contains(body, "privateTest") {
		t.Fatal("retry claim exposed a private overlay or failed")
	}
}

// A replacement lead receives the thread with speaker attribution.
func TestProjectChannelNewLeadContext(t *testing.T) {
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "I propose Friday", Lead: parseUUID(f.agent)})
	root := f.feed(t, testUserID)[0]
	completeChannelTask(t, f, root.Task, "Friday works")
	f.post(t, f.peer, channelInput{Root: root.Root, Body: "I propose Monday"})
	next := createHandlerTestAgent(t, "Successor", []byte("[]"))
	dbfx.Exec(t, "UPDATE project SET lead_agent_id=$2 WHERE id=$1", f.p.ID, next)
	f.post(t, testUserID, channelInput{Root: root.Root, Body: "Which day did my teammate propose?", Lead: parseUUID(next)})
	_, body := claimChannelTask(t, f.h)
	var resp struct {
		Task struct {
			AgentID     string `json:"agent_id"`
			ChatMessage string `json:"chat_message"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task.AgentID != next || !strings.Contains(resp.Task.ChatMessage, "Teammate: I propose Monday") || !strings.Contains(resp.Task.ChatMessage, "Moderator: Friday works") {
		t.Fatalf("missing speakers in %q", resp.Task.ChatMessage)
	}
}

// Every member sees what the lead owes the channel. What the asker told the
// agent, and progress on issues the viewer cannot open, stay hidden.
func TestListProjectChannelWakeups(t *testing.T) {
	f := newChannelFixture(t, "workspace")
	f.post(t, testUserID, channelInput{Body: "First topic", Lead: parseUUID(f.agent)})
	f.post(t, f.peer, channelInput{Body: "Second topic", Lead: parseUUID(f.agent)})
	rooms := map[string]string{}
	for _, m := range f.feed(t, testUserID) {
		var room string
		if err := testPool.QueryRow(t.Context(), "SELECT session_id FROM project_channel_post WHERE id=$1", m.ID).Scan(&room); err != nil {
			t.Fatal(err)
		}
		rooms[uuidToString(m.Author)] = room
		cleanupCreatedProject(t, f.p.ID, &room)
	}
	list := func(user string) map[string]ChatWakeupResponse {
		t.Helper()
		var rows []ChatWakeupResponse
		testutil.Call(t, f.h.ListProjectChannelWakeups, f.as(t, user, nil)).Want(200).JSON(&rows)
		byID := map[string]ChatWakeupResponse{}
		for _, row := range rows {
			byID[row.ID] = row
		}
		return byID
	}

	secret := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Secret", "visibility": "private"})
	dbfx.Exec(t, "INSERT INTO project_member(project_id,workspace_id,user_id) VALUES($1,$2,$3)", secret, testWorkspaceID, testUserID)
	issue := createTestIssue(t, "Secret issue", "todo", "none")
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", secret, issue)
	t.Cleanup(func() { dbfx.Exec(t, "UPDATE issue SET project_id=NULL WHERE id=$1", issue) })

	// Asked by the owner inside the discussion the peer opened.
	mine := seedChatWakeup(t, rooms[f.peer], f.agent, testUserID)
	dbfx.Exec(t, `UPDATE chat_wakeup SET kind='condition', fire_at=NULL, last_check_note='Internal', condition=$2 WHERE id=$1`,
		mine, fmt.Sprintf(`{"type":"issue","issue_id":%q,"identifier":"SECRET-1"}`, issue))
	theirs := seedChatWakeup(t, rooms[testUserID], f.agent, f.peer)
	ended := seedChatWakeup(t, rooms[testUserID], f.agent, f.peer)
	dbfx.Exec(t, "UPDATE chat_wakeup SET status='cancelled', ended_at=now() WHERE id=$1", ended)
	private := seedChatWakeup(t, *f.p.ChatSessionID, f.agent, testUserID)

	owner, peer := list(testUserID), list(f.peer)
	if len(owner) != 2 || len(peer) != 2 || owner[private].ID != "" || owner[ended].ID != "" {
		t.Fatalf("want the two open channel wakeups, got owner %+v peer %+v", owner, peer)
	}
	if w := owner[mine]; w.Instruction == "" || w.Condition == nil || w.Progress == nil || w.LastCheckNote == nil || w.RequesterID != testUserID {
		t.Fatalf("the asker lost their own details: %+v", w)
	}
	if w := peer[mine]; w.Title == "" || w.RequesterID != testUserID || w.RequesterName == "" ||
		w.Instruction != "" || w.Condition != nil || w.Progress != nil || w.LastCheckNote != nil {
		t.Fatalf("a teammate saw private details: %+v", w)
	}
	if w := owner[theirs]; w.RequesterName != "Teammate" || w.Instruction != "" {
		t.Fatalf("bad teammate row: %+v", w)
	}

	// A report stays until it is delivered.
	task := f.feed(t, testUserID)[0].Task
	dbfx.Exec(t, "UPDATE chat_wakeup SET status='fired', ended_at=now(), last_task_id=$2 WHERE id=$1", theirs, task)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", task)
	if w := list(f.peer)[theirs]; w.LastTaskStatus != "failed" {
		t.Fatalf("a failed report must stay listed: %+v", w)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	if w := list(f.peer)[theirs]; w.ID != "" {
		t.Fatalf("a delivered report must leave the list: %+v", w)
	}

	off, _ := newWorkbenchHandler(t, false)
	testutil.Call(t, off.ListProjectChannelWakeups, f.as(t, testUserID, nil)).Want(403)
	dbfx.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", f.p.ID)
	dbfx.Exec(t, "DELETE FROM project_member WHERE project_id=$1 AND user_id=$2", f.p.ID, f.peer)
	testutil.Call(t, f.h.ListProjectChannelWakeups, f.as(t, f.peer, nil)).Want(404)
	dbfx.Exec(t, "UPDATE member SET role='guest' WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, f.peer)
	testutil.Call(t, f.h.ListProjectChannelWakeups, f.as(t, f.peer, nil)).Want(403)
}
