package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type chatTaskPrivacyFixture struct {
	ownerID       string
	agentID       string
	chatTaskID    string
	channelTaskID string
	issueTaskID   string
}

// Use a member's private chat, a channel task requested by another member
// and an issue task on the same agent. The second member is the workspace
// owner, so admin privileges cannot be what decides transcript access.
func seedChatTaskPrivacy(t *testing.T) chatTaskPrivacyFixture {
	t.Helper()
	ownerID := dbfx.User(t, "Chat task owner", "chat-task-privacy-owner@example.test")
	dbfx.Member(t, testWorkspaceID, ownerID, "member")
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "chat task privacy agent", runtimeID, testutil.Cols{"owner_id": ownerID})
	chatSessionID := dbfx.ChatSession(t, agentID, testutil.Cols{"creator_id": ownerID})
	chatTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"chat_session_id": chatSessionID,
		"status":          "completed",
		"completed_at":    testutil.Raw("now()"),
		"result":          testutil.Raw(`'{"output":"private chat reply"}'::jsonb`),
		"error":           "private chat error",
	})
	dbfx.Insert(t, "task_message", testutil.Cols{
		"task_id": chatTaskID,
		"seq":     1,
		"type":    "text",
		"content": "private chat transcript",
	})
	// The first caller and the author of the next turn are different people.
	channelID := dbfx.ChatSession(t, agentID, testutil.Cols{"creator_id": ownerID, "is_project_channel": true})
	channelTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": channelID, "initiator_user_id": testUserID,
		"status": "running", "started_at": testutil.Raw("now()"),
		"result": testutil.Raw(`'{"output":"channel reply"}'::jsonb`),
		"error":  "channel error",
	})
	dbfx.Insert(t, "task_message", testutil.Cols{
		"task_id": channelTaskID, "seq": 1, "type": "text", "content": "channel transcript",
	})
	issueID := dbfx.Issue(t, "chat task privacy issue", testutil.Cols{"status": "in_progress"})
	issueTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "running",
		"started_at": testutil.Raw("now()"),
		"result":     testutil.Raw(`'{"output":"issue output"}'::jsonb`),
		"error":      "issue error",
	})
	return chatTaskPrivacyFixture{ownerID: ownerID, agentID: agentID, chatTaskID: chatTaskID, channelTaskID: channelTaskID, issueTaskID: issueTaskID}
}

func TestListTaskMessagesByUserHidesChatTranscriptFromNonOwner(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedChatTaskPrivacy(t)
	read := func(userID, taskID string) *testutil.Response {
		req := withURLParam(newRequestAs(userID, http.MethodGet, "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
		return testutil.Call(t, testHandler.ListTaskMessagesByUser, req)
	}

	var history []protocol.TaskMessagePayload
	read(f.ownerID, f.chatTaskID).Want(http.StatusOK).JSON(&history)
	if len(history) != 1 || history[0].Content != "private chat transcript" {
		t.Fatalf("owner transcript = %+v, want the one private message", history)
	}
	read(testUserID, f.chatTaskID).Want(http.StatusNotFound)
	read(testUserID, f.issueTaskID).Want(http.StatusOK)
	read(f.ownerID, f.channelTaskID).Want(http.StatusNotFound)
	read(testUserID, f.channelTaskID).Want(http.StatusNotFound)

	// The per-batch realtime lookup must agree with the full scope lookup.
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(f.channelTaskID))
	if err != nil {
		t.Fatal(err)
	}
	scope, err := testHandler.TaskService.ResolveTaskScopeChecked(t.Context(), task)
	if err != nil || scope.ChatSessionOwnerID != "" || scope.WorkspaceID != testWorkspaceID {
		t.Fatalf("channel task scope = %+v, err = %v", scope, err)
	}
	target, err := testHandler.Queries.GetTaskMessageReportTarget(t.Context(), task.ID)
	if err != nil || target.ChatSessionOwnerID.Valid || target.ChatSessionWorkspaceID != parseUUID(testWorkspaceID) {
		t.Fatalf("channel message target owner = %v, err = %v", target.ChatSessionOwnerID, err)
	}
}

func TestAgentTaskListsRedactForeignChatTaskContent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedChatTaskPrivacy(t)

	lists := map[string]func(t *testing.T, userID string) []AgentTaskResponse{
		"agent tasks": func(t *testing.T, userID string) []AgentTaskResponse {
			req := withURLParam(newRequestAs(userID, http.MethodGet, "/api/agents/"+f.agentID+"/tasks", nil), "id", f.agentID)
			var tasks []AgentTaskResponse
			testutil.Call(t, testHandler.ListAgentTasks, req).Want(http.StatusOK).JSON(&tasks)
			return tasks
		},
		"workspace snapshot": func(t *testing.T, userID string) []AgentTaskResponse {
			req := newRequestAs(userID, http.MethodGet, "/api/agent-task-snapshot", nil)
			var tasks []AgentTaskResponse
			testutil.Call(t, testHandler.ListWorkspaceAgentTaskSnapshot, req).Want(http.StatusOK).JSON(&tasks)
			return tasks
		},
	}
	for name, list := range lists {
		t.Run(name, func(t *testing.T) {
			byViewer := map[string]map[string]AgentTaskResponse{}
			for _, viewer := range []string{f.ownerID, testUserID} {
				byViewer[viewer] = map[string]AgentTaskResponse{}
				for _, task := range list(t, viewer) {
					byViewer[viewer][task.ID] = task
				}
				if channel := byViewer[viewer][f.channelTaskID]; channel.Result != nil || channel.Error != nil {
					t.Errorf("viewer %s saw the channel task content", viewer)
				}
				for _, id := range []string{f.chatTaskID, f.issueTaskID, f.channelTaskID} {
					if _, ok := byViewer[viewer][id]; !ok {
						t.Fatalf("viewer %s: task %s missing; rows must stay listed for presence", viewer, id)
					}
				}
			}

			// Run history never returns a result, so there only the error
			// tells an owner's row from a redacted one.
			returnsResult := name != "agent tasks"
			own := byViewer[f.ownerID][f.chatTaskID]
			if (own.Result != nil) != returnsResult || own.Error == nil || *own.Error != "private chat error" {
				t.Fatalf("owner sees chat task result=%v error=%v, want full content", own.Result, own.Error)
			}
			foreign := byViewer[testUserID][f.chatTaskID]
			if foreign.Result != nil || foreign.Error != nil {
				t.Fatalf("non-owner sees chat task result=%v error=%v, want both redacted", foreign.Result, foreign.Error)
			}
			if foreign.ChatSessionID == "" || foreign.Status != "completed" {
				t.Fatalf("non-owner chat row = %+v, want its metadata kept", foreign)
			}
			issue := byViewer[testUserID][f.issueTaskID]
			if (issue.Result != nil) != returnsResult || issue.Error == nil || *issue.Error != "issue error" {
				t.Fatalf("issue task result=%v error=%v, want it untouched", issue.Result, issue.Error)
			}
		})
	}
}
