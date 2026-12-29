package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func cleanupChatTopics(t *testing.T, sessionID string) {
	t.Helper()
	t.Cleanup(func() {
		_ = testHandler.Queries.DeleteChatTopicsBySession(context.Background(), parseUUID(sessionID))
	})
}

func chatTopicPersonReq(t *testing.T, method, path string, body any, params ...string) *http.Request {
	t.Helper()
	req := newRequest(method, path, body)
	return withChatTestWorkspaceCtx(t, withURLParams(req, params...))
}

func chatTopicTaskReq(method, path, taskID string, body any, params ...string) *http.Request {
	req := newRequest(method, path, body)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Task-ID", taskID)
	if len(params) > 0 {
		req = withURLParams(req, params...)
	}
	return req
}

func createChatTopicViaAPI(t *testing.T, sessionID, title string) ChatTopicResponse {
	t.Helper()
	var topic ChatTopicResponse
	req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/topics", map[string]any{"title": title}, "sessionId", sessionID)
	testutil.Call(t, testHandler.CreateChatSessionTopic, req).Want(http.StatusCreated).JSON(&topic)
	return topic
}

func TestChatTopicRoutesAnswer404WhileTheFlagIsOff(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, false)
	agentID := createHandlerTestAgent(t, "ChatTopicFlagOffAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	cleanupChatTopics(t, sessionID)

	req := chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics", nil, "sessionId", sessionID)
	testutil.Call(t, testHandler.ListChatSessionTopics, req).Want(http.StatusNotFound)
	req = chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/topics", map[string]any{"title": "x"}, "sessionId", sessionID)
	testutil.Call(t, testHandler.CreateChatSessionTopic, req).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.GetChatTopic, withURLParams(newRequest(http.MethodGet, "/api/chat/topics/T1", nil), "ref", "T1")).Want(http.StatusNotFound)

	// Sends are not filed and the session update refuses the budget.
	req = chatTopicPersonReq(t, http.MethodPatch, "/api/chat/sessions/"+sessionID, map[string]any{"topic_context_budget": 5}, "sessionId", sessionID)
	testutil.Call(t, testHandler.UpdateChatSession, req).Want(http.StatusBadRequest)
}

func TestChatTopicPersonRoutes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	agentID := createHandlerTestAgent(t, "ChatTopicPersonAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	cleanupChatTopics(t, sessionID)

	release := createChatTopicViaAPI(t, sessionID, "  Release   upgrade ")
	if release.Ref != "T1" || release.Title != "Release upgrade" || release.Status != "open" || release.CreatedByType != "member" {
		t.Fatalf("created topic = %+v", release)
	}
	docs := createChatTopicViaAPI(t, sessionID, "Docs")
	req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/topics", map[string]any{"title": strings.Repeat("x", service.ChatTopicTitleMax+1)}, "sessionId", sessionID)
	testutil.Call(t, testHandler.CreateChatSessionTopic, req).Want(http.StatusBadRequest)

	topicPath := func(topicID, suffix string) string {
		return "/api/chat/sessions/" + sessionID + "/topics/" + topicID + suffix
	}
	params := func(topicID string) []string { return []string{"sessionId", sessionID, "topicId", topicID} }

	// Rename and close.
	var updated ChatTopicResponse
	req = chatTopicPersonReq(t, http.MethodPatch, topicPath(docs.ID, ""), map[string]any{"title": "User guide", "status": "closed"}, params(docs.ID)...)
	testutil.Call(t, testHandler.UpdateChatSessionTopic, req).Want(http.StatusOK).JSON(&updated)
	if updated.Title != "User guide" || updated.Status != "closed" {
		t.Fatalf("updated topic = %+v", updated)
	}

	// The note: empty at revision 0, written with CAS, 409 with the current note.
	var note ChatTopicNoteResponse
	testutil.Call(t, testHandler.GetChatSessionTopicNote, chatTopicPersonReq(t, http.MethodGet, topicPath(release.ID, "/note"), nil, params(release.ID)...)).Want(http.StatusOK).JSON(&note)
	if note.Revision != 0 || note.Decisions == nil || note.UpdatedAt != nil {
		t.Fatalf("empty note = %+v", note)
	}
	body := map[string]any{"base_revision": 0, "summary": "Move to the new runner", "status": "In review",
		"decisions": []map[string]any{{"text": "Ship Friday"}}, "open_questions": []map[string]any{{"text": "Which region?"}}, "links": []any{}}
	testutil.Call(t, testHandler.PutChatSessionTopicNote, chatTopicPersonReq(t, http.MethodPut, topicPath(release.ID, "/note"), body, params(release.ID)...)).Want(http.StatusOK).JSON(&note)
	if note.Revision != 1 || note.Decisions[0].ID != "d1" || note.Decisions[0].ByType != "member" || note.OpenQuestions[0].ID != "q1" {
		t.Fatalf("written note = %+v", note)
	}
	var conflict map[string]any
	testutil.Call(t, testHandler.PutChatSessionTopicNote, chatTopicPersonReq(t, http.MethodPut, topicPath(release.ID, "/note"), body, params(release.ID)...)).Want(http.StatusConflict).JSON(&conflict)
	if conflict["revision"] != float64(1) || conflict["summary"] != "Move to the new runner" || conflict["error"] == nil {
		t.Fatalf("409 body = %v", conflict)
	}
	body["base_revision"] = 1
	body["summary"] = strings.Repeat("s", service.ChatTopicNoteSummaryMax+1)
	testutil.Call(t, testHandler.PutChatSessionTopicNote, chatTopicPersonReq(t, http.MethodPut, topicPath(release.ID, "/note"), body, params(release.ID)...)).Want(http.StatusUnprocessableEntity)

	var revisions struct {
		Revisions []ChatTopicNoteRevisionResponse `json:"revisions"`
	}
	testutil.Call(t, testHandler.ListChatSessionTopicNoteRevisions, chatTopicPersonReq(t, http.MethodGet, topicPath(release.ID, "/note/revisions?limit=5"), nil, params(release.ID)...)).Want(http.StatusOK).JSON(&revisions)
	if len(revisions.Revisions) != 1 || revisions.Revisions[0].Revision != 1 || revisions.Revisions[0].Body.Summary != "Move to the new runner" {
		t.Fatalf("revisions = %+v", revisions)
	}

	// The list: open topics with open questions first; ?status filters.
	var list struct {
		Topics []ChatTopicResponse `json:"topics"`
	}
	testutil.Call(t, testHandler.ListChatSessionTopics, chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics?status=open", nil, "sessionId", sessionID)).Want(http.StatusOK).JSON(&list)
	if len(list.Topics) != 1 || list.Topics[0].ID != release.ID || list.Topics[0].OpenQuestionCount != 1 || list.Topics[0].StatusLine != "In review" {
		t.Fatalf("open topics = %+v", list.Topics)
	}
	testutil.Call(t, testHandler.ListChatSessionTopics, chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics", nil, "sessionId", sessionID)).Want(http.StatusOK).JSON(&list)
	if len(list.Topics) != 2 {
		t.Fatalf("all topics = %+v", list.Topics)
	}
	testutil.Call(t, testHandler.ListChatSessionTopics, chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics?status=merged", nil, "sessionId", sessionID)).Want(http.StatusBadRequest)

	// Merge docs into release.
	var target ChatTopicResponse
	req = chatTopicPersonReq(t, http.MethodPost, topicPath(docs.ID, "/merge"), map[string]any{"into_topic_id": release.ID}, params(docs.ID)...)
	testutil.Call(t, testHandler.MergeChatSessionTopic, req).Want(http.StatusOK).JSON(&target)
	if target.ID != release.ID {
		t.Fatalf("merge returned %+v, want the target", target)
	}
	// The merged topic's id now leads to the target.
	testutil.Call(t, testHandler.GetChatSessionTopicNote, chatTopicPersonReq(t, http.MethodGet, topicPath(docs.ID, "/note"), nil, params(docs.ID)...)).Want(http.StatusOK).JSON(&note)
	if note.TopicID != release.ID {
		t.Fatalf("merged topic's note = %+v, want the target's", note)
	}

	// The mention lookup: the chat's creator sees it, anyone else gets 404.
	var lookup ChatTopicLookupResponse
	req = withChatTestWorkspaceCtx(t, withURLParams(newRequest(http.MethodGet, "/api/chat/topics/"+release.ID, nil), "ref", release.ID))
	testutil.Call(t, testHandler.GetChatTopic, req).Want(http.StatusOK).JSON(&lookup)
	if lookup.Topic.ID != release.ID || lookup.ChatSessionID != sessionID || lookup.ChatTitle != "Handler Test Chat Session" {
		t.Fatalf("lookup = %+v", lookup)
	}
	stranger := createWorkspaceMemberUser(t, "Topic stranger", fmt.Sprintf("topic-stranger-%d@multica.test", time.Now().UnixNano()))
	req = withURLParams(newRequestAs(stranger, http.MethodGet, "/api/chat/topics/"+release.ID, nil), "ref", release.ID)
	testutil.Call(t, testHandler.GetChatTopic, req).Want(http.StatusNotFound)

	// Someone else's chat is not reachable through the session routes.
	req = withURLParams(newRequestAs(stranger, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics", nil), "sessionId", sessionID)
	if resp := testutil.Call(t, testHandler.ListChatSessionTopics, req); resp.Code < 400 || strings.Contains(resp.Body.String(), release.ID) {
		t.Fatalf("stranger listing topics: %d %s", resp.Code, resp.Body.String())
	}

	// The session's budget.
	var session ChatSessionResponse
	req = chatTopicPersonReq(t, http.MethodPatch, "/api/chat/sessions/"+sessionID, map[string]any{"topic_context_budget": 50000}, "sessionId", sessionID)
	testutil.Call(t, testHandler.UpdateChatSession, req).Want(http.StatusOK).JSON(&session)
	if session.TopicContextBudget == nil || *session.TopicContextBudget != 50000 {
		t.Fatalf("budget = %v", session.TopicContextBudget)
	}
	req = chatTopicPersonReq(t, http.MethodPatch, "/api/chat/sessions/"+sessionID, map[string]any{"topic_context_budget": nil}, "sessionId", sessionID)
	testutil.Call(t, testHandler.UpdateChatSession, req).Want(http.StatusOK).JSON(&session)
	if session.TopicContextBudget != nil {
		t.Fatalf("cleared budget = %v", *session.TopicContextBudget)
	}
	req = chatTopicPersonReq(t, http.MethodPatch, "/api/chat/sessions/"+sessionID, map[string]any{"topic_context_budget": -1}, "sessionId", sessionID)
	testutil.Call(t, testHandler.UpdateChatSession, req).Want(http.StatusBadRequest)
}

func TestChatTopicChannelSessionsAreRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	agentID := createHandlerTestAgent(t, "ChatTopicChannelAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	seedChatSourceBinding(t, agentID, sessionID)

	req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/topics", map[string]any{"title": "x"}, "sessionId", sessionID)
	resp := testutil.Call(t, testHandler.CreateChatSessionTopic, req).Want(http.StatusBadRequest)
	if !strings.Contains(resp.Body.String(), "messaging channel") {
		t.Fatalf("refusal = %s", resp.Body.String())
	}
}

// A project's main chat is one conversation across its lead agents, so it has
// no topics; the refusal says so.
func TestChatTopicProjectSessionsAreRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	// Project main chats answer only with the project workbench on as well; the
	// cleanup above restores the handler's own flags.
	flags := featureflag.NewStaticProvider()
	flags.Set(featureflags.ChatTopics, featureflag.Rule{Default: true})
	flags.Set(featureflags.MulticaV1, featureflag.Rule{Default: true})
	testHandler.FeatureFlags = featureflag.NewService(flags)
	agentID := createHandlerTestAgent(t, "ChatTopicProjectAgent", []byte("[]"))
	projectID := dbfx.Project(t, "Chat topic project")
	sessionID := dbfx.ChatSession(t, agentID, testutil.Cols{"project_id": projectID, "is_project_main": true, "explicitly_created_at": time.Now()})

	req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/topics", map[string]any{"title": "x"}, "sessionId", sessionID)
	resp := testutil.Call(t, testHandler.CreateChatSessionTopic, req).Want(http.StatusBadRequest)
	if !strings.Contains(resp.Body.String(), "project chats") {
		t.Fatalf("refusal = %s", resp.Body.String())
	}
}

// The agent routes work on the calling turn's own chat: its topics resolve by
// reference, a ref from another chat is not found, and an omitted ref means
// the turn's own topic.
func TestChatTopicAgentRoutes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	agentID := createHandlerTestAgent(t, "ChatTopicAgentRoutesAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	otherSessionID := createHandlerTestChatSession(t, agentID)
	cleanupChatTopics(t, sessionID)
	cleanupChatTopics(t, otherSessionID)
	release := createChatTopicViaAPI(t, sessionID, "Release")
	foreign := createChatTopicViaAPI(t, otherSessionID, "Elsewhere")

	var runtimeID string
	dbfx.QueryRow(t, `SELECT runtime_id FROM agent WHERE id = $1`, agentID).Scan(&runtimeID)
	generalTask := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "running"})
	topicTask := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "running", "chat_topic_id": release.ID})

	// The general turn has no topic of its own.
	testutil.Call(t, testHandler.GetChatTopic, chatTopicTaskReq(http.MethodGet, "/api/chat/topics/current", generalTask, nil, "ref", "current")).Want(http.StatusBadRequest)

	var detail ChatTopicDetailResponse
	testutil.Call(t, testHandler.GetChatTopic, chatTopicTaskReq(http.MethodGet, "/api/chat/topics/current", topicTask, nil, "ref", "current")).Want(http.StatusOK).JSON(&detail)
	if detail.Topic.ID != release.ID || detail.Note.Revision != 0 {
		t.Fatalf("own topic = %+v", detail)
	}
	testutil.Call(t, testHandler.GetChatTopic, chatTopicTaskReq(http.MethodGet, "/api/chat/topics/T1", generalTask, nil, "ref", "t1")).Want(http.StatusOK).JSON(&detail)
	if detail.Topic.ID != release.ID {
		t.Fatalf("T1 = %+v", detail.Topic)
	}
	testutil.Call(t, testHandler.GetChatTopic, chatTopicTaskReq(http.MethodGet, "/api/chat/topics/"+foreign.ID, generalTask, nil, "ref", foreign.ID)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.GetChatTopic, chatTopicTaskReq(http.MethodGet, "/api/chat/topics/T9", generalTask, nil, "ref", "T9")).Want(http.StatusNotFound)

	// Create, note write (stamped with the agent and the asking turn), merge.
	var created ChatTopicResponse
	testutil.Call(t, testHandler.CreateChatTurnTopic, chatTopicTaskReq(http.MethodPost, "/api/chat/topics", topicTask, map[string]any{"title": "Billing"})).Want(http.StatusCreated).JSON(&created)
	if created.Ref != "T2" || created.CreatedByType != "agent" {
		t.Fatalf("agent-created topic = %+v", created)
	}
	var note ChatTopicNoteResponse
	body := map[string]any{"base_revision": 0, "open_questions": []map[string]any{{"text": "Monthly or yearly?"}}}
	testutil.Call(t, testHandler.PutChatTurnTopicNote, chatTopicTaskReq(http.MethodPut, "/api/chat/topics/current/note", topicTask, body, "ref", "current")).Want(http.StatusOK).JSON(&note)
	if q := note.OpenQuestions[0]; q.TaskID == nil || *q.TaskID != topicTask || note.UpdatedByType == nil || *note.UpdatedByType != "agent" {
		t.Fatalf("agent note = %+v", note)
	}
	var merged ChatTopicResponse
	testutil.Call(t, testHandler.MergeChatTurnTopic, chatTopicTaskReq(http.MethodPost, "/api/chat/topics/T2/merge", topicTask, map[string]any{"into": "T1"}, "ref", "T2")).Want(http.StatusOK).JSON(&merged)
	if merged.ID != release.ID {
		t.Fatalf("merge target = %+v", merged)
	}
	var list struct {
		Topics []ChatTopicResponse `json:"topics"`
	}
	testutil.Call(t, testHandler.ListChatTurnTopics, chatTopicTaskReq(http.MethodGet, "/api/chat/topics", topicTask, nil)).Want(http.StatusOK).JSON(&list)
	if len(list.Topics) != 1 || list.Topics[0].ID != release.ID {
		t.Fatalf("agent list = %+v", list.Topics)
	}

	// Without a task token these routes are refused.
	testutil.Call(t, testHandler.ListChatTurnTopics, withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/topics", nil))).Want(http.StatusForbidden)
}

// A person's send is filed; moving a message carries a queued turn along and
// leaves a running one alone; the message page filters by topic.
func TestChatTopicSendMoveAndFilter(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	agentID := createHandlerTestAgent(t, "ChatTopicSendAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	cleanupChatTopics(t, sessionID)
	release := createChatTopicViaAPI(t, sessionID, "Release")
	docs := createChatTopicViaAPI(t, sessionID, "Docs")

	send := func(body map[string]any) SendChatMessageResponse {
		t.Helper()
		var resp SendChatMessageResponse
		req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", body, "sessionId", sessionID)
		testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusCreated).JSON(&resp)
		return resp
	}
	message := func(id string) db.ChatMessage {
		t.Helper()
		m, err := testHandler.Queries.GetChatMessage(context.Background(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	task := func(id string) db.AgentTaskQueue {
		t.Helper()
		row, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		return row
	}

	explicit := send(map[string]any{"content": "about the docs", "topic_id": docs.ID})
	if m := message(explicit.MessageID); uuidToString(m.TopicID) != docs.ID || m.TopicFiledBy.String != "person" {
		t.Fatalf("explicit send filed into %v by %v", m.TopicID, m.TopicFiledBy)
	}
	if tk := task(explicit.TaskID); uuidToString(tk.ChatTopicID) != docs.ID {
		t.Fatalf("explicit send's turn topic = %v", tk.ChatTopicID)
	}
	prefixed := send(map[string]any{"content": "T1: ship it"})
	if m := message(prefixed.MessageID); uuidToString(m.TopicID) != release.ID || m.TopicFiledBy.String != "prefix" || m.Content != "T1: ship it" {
		t.Fatalf("prefixed send = %+v", m)
	}
	general := send(map[string]any{"content": "T1: but general", "topic_id": "general"})
	if m := message(general.MessageID); m.TopicID.Valid || m.TopicFiledBy.String != "person" {
		t.Fatalf("general send = %+v", m)
	}
	req := chatTopicPersonReq(t, http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "x", "topic_id": "nope"}, "sessionId", sessionID)
	testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusBadRequest)

	// The first turn is the queue's head; mark it running so it stays put.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, explicit.TaskID)
	move := func(messageID string, topicID any) ChatMessageResponse {
		t.Helper()
		var resp ChatMessageResponse
		req := chatTopicPersonReq(t, http.MethodPatch, "/api/chat/sessions/"+sessionID+"/messages/"+messageID+"/topic", map[string]any{"topic_id": topicID}, "sessionId", sessionID, "messageId", messageID)
		testutil.Call(t, testHandler.MoveChatSessionMessageTopic, req).Want(http.StatusOK).JSON(&resp)
		return resp
	}
	moved := move(explicit.MessageID, release.ID)
	if moved.TopicID == nil || *moved.TopicID != release.ID || moved.TopicFiledBy == nil || *moved.TopicFiledBy != "move" {
		t.Fatalf("moved message = %+v", moved)
	}
	if tk := task(explicit.TaskID); uuidToString(tk.ChatTopicID) != docs.ID {
		t.Fatalf("a running turn moved with its message: %v", tk.ChatTopicID)
	}
	move(general.MessageID, docs.ID)
	if tk := task(general.TaskID); uuidToString(tk.ChatTopicID) != docs.ID {
		t.Fatalf("a queued turn did not move with its message: %v", tk.ChatTopicID)
	}
	if back := move(general.MessageID, nil); back.TopicID != nil {
		t.Fatalf("move to general = %+v", back)
	}

	// Queued follow-ups show in the queue, not the page; finish every turn.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE chat_session_id = $1`, sessionID)
	page := func(filter string) []string {
		t.Helper()
		var resp ChatMessagesPageResponse
		req := chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/messages/page?topic_id="+filter, nil, "sessionId", sessionID)
		testutil.Call(t, testHandler.ListChatMessagesPage, req).Want(http.StatusOK).JSON(&resp)
		ids := []string{}
		for _, m := range resp.Messages {
			ids = append(ids, m.ID)
		}
		return ids
	}
	if got := page(release.ID); len(got) != 2 {
		t.Fatalf("release page = %v, want the moved and the prefixed message", got)
	}
	if got := page("general"); len(got) != 1 || got[0] != general.MessageID {
		t.Fatalf("general page = %v", got)
	}
}

// Claims: a topic turn resumes the topic's own session, a general turn never
// resumes a topic's, an oversized topic restarts with its recent messages,
// and the [Topic] block reaches the claim.
func TestChatTopicClaimResume(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, true)
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	sessionID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"title": "topic claims", "session_id": "chat-session", "work_dir": "/chat-work", "runtime_id": runtimeID,
		"creator_id": testUserID, "explicitly_created_at": testutil.Raw("now()"),
	})
	cleanupChatTopics(t, sessionID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	})
	release := createChatTopicViaAPIForSession(t, sessionID, "Release")
	createChatTopicViaAPIForSession(t, sessionID, "Docs")

	// An earlier topic turn left a session behind on its task row only.
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": sessionID, "chat_topic_id": release.ID, "status": "completed",
		"session_id": "topic-row-session", "work_dir": "/topic-work", "completed_at": time.Now().Add(-time.Minute),
	})

	queueTurn := func(topicID, content string) string {
		t.Helper()
		cols := testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "priority": 1000}
		if topicID != "" {
			cols["chat_topic_id"] = topicID
		}
		taskID := dbfx.Task(t, agentID, cols)
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, taskID)
		msg := testutil.Cols{"chat_session_id": sessionID, "role": "user", "content": content, "task_id": taskID}
		if topicID != "" {
			msg["topic_id"] = topicID
			msg["topic_filed_by"] = "person"
		}
		dbfx.Insert(t, "chat_message", msg)
		return taskID
	}
	claim := func() map[string]any {
		t.Helper()
		req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil, testWorkspaceID, daemonID)
		req = testutil.WithURLParams(req, "runtimeId", runtimeID)
		var resp struct {
			Task map[string]any `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&resp)
		if resp.Task == nil {
			t.Fatal("expected a claimed task")
		}
		return resp.Task
	}
	finish := func(task map[string]any) {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, task["id"])
	}

	// The topic pointer is empty, so the fallback finds the topic's own row,
	// never the chat-wide pointer.
	queueTurn(release.ID, "ship?")
	task := claim()
	if task["prior_session_id"] != "topic-row-session" || task["prior_work_dir"] != "/topic-work" {
		t.Fatalf("topic claim resumed (%v, %v)", task["prior_session_id"], task["prior_work_dir"])
	}
	block, _ := task["chat_topic_context"].(string)
	if !strings.Contains(block, `topic T1 "Release"`) || !strings.Contains(block, `T2 "Docs"`) || strings.Contains(block, "Recent messages") {
		t.Fatalf("topic block:\n%s", block)
	}
	finish(task)

	// A general turn resumes the chat's pointer and gets the index only.
	queueTurn("", "hello")
	task = claim()
	if task["prior_session_id"] != "chat-session" {
		t.Fatalf("general claim resumed %v", task["prior_session_id"])
	}
	block, _ = task["chat_topic_context"].(string)
	if !strings.Contains(block, "general stream") || strings.Contains(block, "This turn belongs to topic") {
		t.Fatalf("general block:\n%s", block)
	}
	finish(task)

	// A general turn with no chat pointer falls back to general rows only.
	dbfx.Exec(t, `UPDATE chat_session SET session_id = NULL, work_dir = NULL WHERE id = $1`, sessionID)
	queueTurn("", "again")
	task = claim()
	if task["prior_session_id"] == "topic-row-session" {
		t.Fatal("a general turn resumed a topic's session")
	}
	finish(task)

	listTopics := func() map[string]ChatTopicResponse {
		t.Helper()
		var list struct {
			Topics []ChatTopicResponse `json:"topics"`
		}
		req := chatTopicPersonReq(t, http.MethodGet, "/api/chat/sessions/"+sessionID+"/topics", nil, "sessionId", sessionID)
		testutil.Call(t, testHandler.ListChatSessionTopics, req).Want(http.StatusOK).JSON(&list)
		byID := make(map[string]ChatTopicResponse, len(list.Topics))
		for _, topic := range list.Topics {
			byID[topic.ID] = topic
		}
		return byID
	}
	if got := listTopics()[release.ID].RestartedAt; got != nil {
		t.Fatalf("restarted_at before any restart = %q", *got)
	}

	// Past the budget: no resume, the restart is recorded, and the block
	// carries the topic's recent messages.
	restartEvents := make(chan ChatTopicResponse, 4)
	testHandler.Bus.Subscribe(protocol.EventChatTopicChanged, func(e events.Event) {
		p, ok := e.Payload.(protocol.ChatTopicChangedPayload)
		if !ok || p.ChatSessionID != sessionID {
			return
		}
		if topic, ok := p.Topic.(ChatTopicResponse); ok {
			select {
			case restartEvents <- topic:
			default:
			}
		}
	})
	dbfx.Exec(t, `UPDATE chat_topic SET session_id = 'big-session', runtime_id = $1, base_context_tokens = 60000, last_context_tokens = 200000 WHERE id = $2`, runtimeID, release.ID)
	queueTurn(release.ID, "next step?")
	task = claim()
	if task["prior_session_id"] != nil && task["prior_session_id"] != "" {
		t.Fatalf("an oversized topic resumed %v", task["prior_session_id"])
	}
	block, _ = task["chat_topic_context"].(string)
	if !strings.Contains(block, "Recent messages in this topic") || !strings.Contains(block, "ship?") || strings.Contains(block, "next step?") {
		t.Fatalf("restart block:\n%s", block)
	}
	topic, err := testHandler.Queries.GetChatTopic(ctx, parseUUID(release.ID))
	if err != nil || !topic.RestartedAt.Valid || topic.LastContextTokens.Valid || topic.BaseContextTokens.Valid || topic.SessionID.Valid {
		t.Fatalf("topic after restart = %+v, %v", topic, err)
	}
	listed := listTopics()
	if got := listed[release.ID].RestartedAt; got == nil || *got != timestampToString(topic.RestartedAt) {
		t.Fatalf("listed restarted_at = %v, want %s", got, timestampToString(topic.RestartedAt))
	}
	for id, other := range listed {
		if id != release.ID && other.RestartedAt != nil {
			t.Fatalf("topic %s shows a restart it never had", other.Ref)
		}
	}
	select {
	case event := <-restartEvents:
		if event.ID != release.ID || event.RestartedAt == nil || *event.RestartedAt != timestampToString(topic.RestartedAt) {
			t.Fatalf("restart event topic = %+v", event)
		}
	default:
		t.Fatal("the restart published no topic event")
	}
	finish(task)

	// After the restart, the fallback ignores the sessions from before it.
	queueTurn(release.ID, "and now?")
	task = claim()
	if task["prior_session_id"] == "topic-row-session" {
		t.Fatal("a restarted topic resumed a session from before the restart")
	}
	finish(task)

	// With the flag off the claim ignores topics.
	withFeatureFlag(t, testHandler, featureflags.ChatTopics, false)
	dbfx.Exec(t, `UPDATE chat_session SET session_id = 'chat-session', runtime_id = $1 WHERE id = $2`, runtimeID, sessionID)
	queueTurn(release.ID, "flag off")
	task = claim()
	if task["prior_session_id"] != "chat-session" || task["chat_topic_context"] != nil {
		t.Fatalf("flag-off claim = %v / %v", task["prior_session_id"], task["chat_topic_context"])
	}
}

func createChatTopicViaAPIForSession(t *testing.T, sessionID, title string) ChatTopicResponse {
	t.Helper()
	return createChatTopicViaAPI(t, sessionID, title)
}
