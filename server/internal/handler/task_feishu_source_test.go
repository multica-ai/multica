package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGetTaskFeishuSource(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, chatType := range []string{"p2p", "group"} {
		t.Run(chatType, func(t *testing.T) {
			agentID, sessionID, runtimeID := newChatSourceSession(t)
			installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
				"workspace_id": testWorkspaceID, "agent_id": agentID,
				"channel_type": "feishu", "installer_user_id": testUserID,
			})
			bindingID := dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
				"chat_session_id": sessionID, "installation_id": installationID,
				"channel_type": "feishu", "channel_chat_id": "oc_room", "chat_type": chatType,
			})
			want := protocol.FeishuSource{ChatID: "oc_room", ChatType: chatType, MessageID: "om_trigger", SenderOpenID: "ou_sender"}
			if chatType == "group" {
				want.ThreadID = "omt_topic"
			}
			taskID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "running",
				"channel_context_revision": 1, "initiator_user_id": testUserID,
			})
			dbfx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", taskID)
			dbfx.InsertNoID(t, "channel_task_delivery", testutil.Cols{
				"task_id": taskID, "binding_id": bindingID, "installation_id": installationID,
				"channel_type": "feishu", "channel_chat_id": want.ChatID, "chat_type": chatType,
				"channel_message_id": want.MessageID, "channel_sender_id": want.SenderOpenID,
				"channel_thread_id": want.ThreadID, "route_revision": 1,
			}, "task_id=$1", taskID)
			addInput := func(channel bool) string {
				return dbfx.Insert(t, "chat_message", testutil.Cols{
					"task_id": taskID, "chat_session_id": sessionID, "role": "user", "content": "Hello",
					"channel_ingested": channel, "channel_context_revision": 1,
				})
			}
			first := addInput(true)
			read := func(user, workspace, task string) *testutil.Response {
				req := withURLParam(newRequestAs(user, http.MethodGet, "/api/tasks/"+task+"/feishu-source", nil), "taskId", task)
				req = req.WithContext(middleware.SetMemberContext(req.Context(), workspace, db.Member{}))
				return testutil.Call(t, testHandler.GetTaskFeishuSource, req)
			}
			checkSource := func(task string) {
				t.Helper()
				var got struct {
					protocol.FeishuSource
					TaskID         string `json:"task_id"`
					ChatSessionID  string `json:"chat_session_id"`
					InstallationID string `json:"installation_id"`
					RouteRevision  int64  `json:"route_revision"`
				}
				read(testUserID, testWorkspaceID, task).Want(http.StatusOK).JSON(&got)
				if got.FeishuSource != want || got.TaskID != task || got.ChatSessionID != sessionID ||
					got.InstallationID != installationID || got.RouteRevision != 1 {
					t.Fatalf("unexpected Feishu source: %+v", got)
				}
			}
			checkSource(taskID)
			other := dbfx.User(t, "Other member", "other-"+sessionID+"@example.test")
			dbfx.Member(t, testWorkspaceID, other, "member")
			read(other, testWorkspaceID, taskID).Want(http.StatusNotFound)
			read(testUserID, sessionID, taskID).Want(http.StatusNotFound)

			// A retry owns a copy of the delivery but reads the original input batch.
			retryID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "running",
				"channel_context_revision": 1, "chat_input_task_id": taskID, "retry_of_task_id": taskID,
			})
			err := testHandler.Queries.CopyChannelTaskDelivery(t.Context(), db.CopyChannelTaskDeliveryParams{
				ParentTaskID: parseUUID(taskID), ChildTaskID: parseUUID(retryID),
			})
			if err != nil {
				t.Fatal(err)
			}
			dbfx.Cleanup(t, "DELETE FROM channel_task_delivery WHERE task_id=$1", retryID)
			checkSource(retryID)
			dbfx.Exec(t, "UPDATE channel_task_delivery SET channel_sender_id=NULL WHERE task_id=$1", retryID)
			read(testUserID, testWorkspaceID, retryID).Want(http.StatusNotFound)

			deny := func() { read(testUserID, testWorkspaceID, taskID).Want(http.StatusNotFound) }
			second := addInput(false)
			deny()
			dbfx.Exec(t, "UPDATE chat_message SET channel_ingested=true WHERE id=$1", second)
			if chatType == "group" {
				deny()
			} else {
				checkSource(taskID)
			}
			dbfx.Exec(t, "DELETE FROM chat_message WHERE id=$1", second)
			dbfx.Exec(t, "UPDATE chat_message SET channel_ingested=false WHERE id=$1", first)
			deny()
			dbfx.Exec(t, "UPDATE chat_message SET channel_ingested=true, wakeup_id=gen_random_uuid() WHERE id=$1", first)
			deny()
			dbfx.Exec(t, "UPDATE chat_message SET wakeup_id=NULL WHERE id=$1", first)
			checkSource(taskID)
			dbfx.Exec(t, "UPDATE channel_chat_session_binding SET route_revision=2 WHERE id=$1", bindingID)
			deny()
			dbfx.Exec(t, "UPDATE channel_chat_session_binding SET route_revision=1,retired_at=now() WHERE id=$1", bindingID)
			deny()
			dbfx.Exec(t, "UPDATE channel_chat_session_binding SET retired_at=NULL WHERE id=$1", bindingID)
			dbfx.Exec(t, "UPDATE channel_installation SET status='revoked' WHERE id=$1", installationID)
			deny()
		})
	}
}
