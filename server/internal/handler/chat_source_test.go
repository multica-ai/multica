package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestChatThreadSourceResponse(t *testing.T) {
	agentID, sessionID, runtimeID := newChatSourceSession(t)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "completed"})
	fake := &fakeChatHistoryReader{page: channel.HistoryPage{ChannelType: "slack", ChannelID: "C1", ChannelName: "engineering", Permalink: "https://example.slack.com/archives/C1/p200000000", ThreadID: "200.000000", Messages: []channel.HistoryMessage{{ID: "201.000000", Text: "retained"}}, NextCursor: "201.000000"}}
	withSlackHistory(t, fake)
	var got ChatChannelHistoryResponse
	testutil.Call(t, testHandler.GetChatThread, taskActorReq("/api/chat/thread?id=200.000000&channel_id=C2&limit=1", taskID)).Want(http.StatusOK).JSON(&got)
	if got.ChannelID != "C1" || got.ChannelName != "engineering" || got.Permalink != fake.page.Permalink || got.ThreadID != "200.000000" || got.NextCursor != "201.000000" || len(got.Messages) != 1 || fake.gotThreadID != "200.000000" {
		t.Fatalf("source mapping: %+v", got)
	}
}

func newChatSourceSession(t *testing.T) (agentID, sessionID, runtimeID string) {
	t.Helper()
	runtimeID = dbfx.Runtime(t, "Chat source runtime")
	agentID = dbfx.Agent(t, "Chat source agent", runtimeID)
	sessionID = dbfx.ChatSession(t, agentID, testutil.Cols{"explicitly_created_at": testutil.Raw("now()")})
	return agentID, sessionID, runtimeID
}

func seedChatSourceBinding(t *testing.T, agentID, sessionID string) (bindingID, installationID string) {
	t.Helper()
	installationID = dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID,
		"channel_type": "slack", "installer_user_id": testUserID,
	})
	bindingID = dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": sessionID, "installation_id": installationID,
		"channel_type": "slack", "channel_chat_id": "C1", "chat_type": "group",
		"last_message_id": "101.000000", "last_thread_id": "100.000000",
	})
	dbfx.InsertNoID(t, "channel_chat_context_generation", testutil.Cols{
		"chat_session_id": sessionID, "revision": 1,
	}, "chat_session_id=$1 AND revision=$2", sessionID, 1)
	return bindingID, installationID
}

func seedChatSourceDelivery(t *testing.T, taskID, bindingID, installationID, platform string) {
	t.Helper()
	dbfx.InsertNoID(t, "channel_task_delivery", testutil.Cols{
		"task_id": taskID, "binding_id": bindingID, "installation_id": installationID,
		"channel_type": platform, "channel_chat_id": "C1", "chat_type": "group",
		"channel_message_id": "101.000000", "channel_thread_id": "100.000000", "route_revision": 1,
	}, "task_id=$1", taskID)
}

type claimSourceReader struct {
	fakeChatHistoryReader
	deliveries []db.ChannelTaskDelivery
	workspace  pgtype.UUID
}

func (r *claimSourceReader) TaskSource(_ context.Context, d db.ChannelTaskDelivery, ws pgtype.UUID) *protocol.ChatSource {
	r.deliveries = append(r.deliveries, d)
	r.workspace = ws
	return &protocol.ChatSource{ChannelID: "C1", ThreadID: d.ChannelThreadID.String}
}

func claimTaskSource(t *testing.T, runtimeID string) AgentTaskResponse {
	t.Helper()
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	var out struct {
		Task *AgentTaskResponse `json:"task"`
	}
	w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&out)
	if out.Task == nil {
		t.Fatalf("expected a claimed task, got nil: %s", w.Body.String())
	}
	return *out.Task
}

func TestClaimChatSourceDeliverySnapshotAndRetry(t *testing.T) {
	ctx := context.Background()
	agentID, sessionID, runtimeID := newChatSourceSession(t)
	bindingID, installationID := seedChatSourceBinding(t, agentID, sessionID)
	firstID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
	seedChatSourceDelivery(t, firstID, bindingID, installationID, "slack")
	reader := &claimSourceReader{}
	withSlackHistory(t, reader)
	// A later inbound message mutates the binding before the older task claims.
	dbfx.Exec(t, `UPDATE channel_chat_session_binding SET last_message_id='901.000000',last_thread_id='900.000000' WHERE chat_session_id=$1`, sessionID)
	claimed := claimTaskSource(t, runtimeID)
	if claimed.ID != firstID || claimed.ChatSource == nil || claimed.ChatSource.ThreadID != "100.000000" || len(reader.deliveries) != 1 || reader.deliveries[0].ChannelMessageID.String != "101.000000" || reader.workspace != parseUUID(testWorkspaceID) {
		t.Fatalf("claim used mutable binding: %+v %+v", claimed.ChatSource, reader.deliveries)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1`, firstID)
	retryID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
	dbfx.Cleanup(t, `DELETE FROM channel_task_delivery WHERE task_id=$1`, retryID)
	if err := testHandler.Queries.CopyChannelTaskDelivery(ctx, db.CopyChannelTaskDeliveryParams{ParentTaskID: parseUUID(firstID), ChildTaskID: parseUUID(retryID)}); err != nil {
		t.Fatal(err)
	}
	claimed = claimTaskSource(t, runtimeID)
	if claimed.ID != retryID || claimed.ChatSource == nil || claimed.ChatSource.ThreadID != "100.000000" || len(reader.deliveries) != 2 || reader.deliveries[1].ChannelMessageID.String != "101.000000" || reader.deliveries[1].InstallationID != reader.deliveries[0].InstallationID {
		t.Fatalf("retry changed source: %+v %+v", claimed.ChatSource, reader.deliveries)
	}
}

func TestClaimChatSourceAbsentWithoutSlackDelivery(t *testing.T) {
	for _, platform := range []string{"", "feishu"} {
		t.Run("platform="+platform, func(t *testing.T) {
			agentID, sessionID, runtimeID := newChatSourceSession(t)
			bindingID, installationID := seedChatSourceBinding(t, agentID, sessionID)
			taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
			if platform != "" {
				seedChatSourceDelivery(t, taskID, bindingID, installationID, platform)
			}
			reader := &claimSourceReader{}
			withSlackHistory(t, reader)
			claimed := claimTaskSource(t, runtimeID)
			if claimed.ID != taskID || claimed.ChatSource != nil || len(reader.deliveries) != 0 {
				t.Fatalf("source invented: %+v", claimed.ChatSource)
			}
		})
	}
}

func TestClaimFeishuSourceFromDelivery(t *testing.T) {
	agentID, sessionID, runtimeID := newChatSourceSession(t)
	installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID,
		"channel_type": "feishu", "installer_user_id": testUserID,
	})
	// A Lark topic session: the binding key is the composite "chat:thread" and
	// the real chat id lives in the config.
	bindingID := dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": sessionID, "installation_id": installationID,
		"channel_type": "feishu", "channel_chat_id": "oc_group1:omt_topic1", "chat_type": "group",
		"config": testutil.Raw(`'{"chat_id":"oc_group1"}'::jsonb`),
	})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
	dbfx.InsertNoID(t, "channel_task_delivery", testutil.Cols{
		"task_id": taskID, "binding_id": bindingID, "installation_id": installationID,
		"channel_type": "feishu", "channel_chat_id": "oc_group1:omt_topic1", "chat_type": "group",
		"channel_message_id": "om_trigger1", "channel_thread_id": "omt_topic1",
		"channel_sender_id": "ou_sender1", "route_revision": 1,
		"config": testutil.Raw(`'{"chat_id":"oc_group1"}'::jsonb`),
	}, "task_id=$1", taskID)
	// A newer message moves the binding's cursor before this task claims.
	dbfx.Exec(t, `UPDATE channel_chat_session_binding SET last_message_id='om_newer',last_thread_id='omt_other' WHERE id=$1`, bindingID)

	claimed := claimTaskSource(t, runtimeID)
	want := protocol.FeishuSource{ChatID: "oc_group1", ChatType: "group", MessageID: "om_trigger1", ThreadID: "omt_topic1", SenderOpenID: "ou_sender1"}
	if claimed.ID != taskID || claimed.ChatFeishuSource == nil || *claimed.ChatFeishuSource != want {
		t.Fatalf("feishu source = %+v, want %+v", claimed.ChatFeishuSource, want)
	}
	if claimed.ChatSource != nil {
		t.Fatalf("slack source on a feishu task: %+v", claimed.ChatSource)
	}
}

func TestClaimFeishuSourceAbsentForOtherSurfaces(t *testing.T) {
	for _, platform := range []string{"", "slack"} {
		t.Run("platform="+platform, func(t *testing.T) {
			agentID, sessionID, runtimeID := newChatSourceSession(t)
			bindingID, installationID := seedChatSourceBinding(t, agentID, sessionID)
			taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
			if platform != "" {
				seedChatSourceDelivery(t, taskID, bindingID, installationID, platform)
			}
			withSlackHistory(t, &claimSourceReader{})
			claimed := claimTaskSource(t, runtimeID)
			if claimed.ID != taskID || claimed.ChatFeishuSource != nil {
				t.Fatalf("feishu source invented: %+v", claimed.ChatFeishuSource)
			}
		})
	}
}

func TestChatHistoryFeishuTaskSource(t *testing.T) {
	for _, chatType := range []string{"p2p", "group"} {
		t.Run(chatType, func(t *testing.T) {
			agentID, sessionID, runtimeID := newChatSourceSession(t)
			installationID := dbfx.Insert(t, "channel_installation", testutil.Cols{
				"workspace_id": testWorkspaceID, "agent_id": agentID,
				"channel_type": "feishu", "installer_user_id": testUserID,
			})
			bindingID := dbfx.Insert(t, "channel_chat_session_binding", testutil.Cols{
				"chat_session_id": sessionID, "installation_id": installationID,
				"channel_type": "feishu", "channel_chat_id": "oc_original", "chat_type": chatType,
				"last_message_id": "om_newer", "last_thread_id": "omt_newer",
			})
			taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "completed"})
			dbfx.InsertNoID(t, "channel_task_delivery", testutil.Cols{
				"task_id": taskID, "binding_id": bindingID, "installation_id": installationID,
				"channel_type": "feishu", "channel_chat_id": "oc_original:omt_original", "chat_type": chatType,
				"channel_message_id": "om_trigger", "channel_thread_id": "omt_original", "route_revision": 1,
				"config": testutil.Raw(`'{"chat_id":"oc_original"}'::jsonb`),
			}, "task_id=$1", taskID)
			messageID := dbfx.Insert(t, "chat_message", testutil.Cols{
				"chat_session_id": sessionID, "role": "user", "content": "Earlier conversation text",
			})
			withSlackHistory(t, nil)
			want := protocol.FeishuSource{ChatID: "oc_original", ChatType: chatType, MessageID: "om_trigger", ThreadID: "omt_original"}
			for _, query := range []string{"?limit=1", "?around=" + messageID} {
				var got ChatChannelHistoryResponse
				testutil.Call(t, testHandler.GetChatChannelHistory, taskActorReq("/api/chat/history"+query, taskID)).Want(http.StatusOK).JSON(&got)
				if got.TaskFeishuSource == nil || *got.TaskFeishuSource != want {
					t.Fatalf("source for %s = %+v, want %+v", query, got.TaskFeishuSource, want)
				}
				if len(got.Messages) != 1 || got.Messages[0].ID != messageID {
					t.Fatalf("transcript message ID changed: %+v", got.Messages)
				}
			}
			// A recovered delivery can retain the topic without its trigger id.
			dbfx.Exec(t, `UPDATE channel_task_delivery SET channel_message_id=NULL WHERE task_id=$1`, taskID)
			var recovered ChatChannelHistoryResponse
			testutil.Call(t, testHandler.GetChatChannelHistory, taskActorReq("/api/chat/history", taskID)).Want(http.StatusOK).JSON(&recovered)
			want.MessageID = ""
			if recovered.TaskFeishuSource == nil || *recovered.TaskFeishuSource != want {
				t.Fatalf("recovered task source = %+v, want %+v", recovered.TaskFeishuSource, want)
			}

			// A private turn in the same channel-originated chat has no source.
			privateTaskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "completed"})
			var got map[string]any
			testutil.Call(t, testHandler.GetChatChannelHistory, taskActorReq("/api/chat/history", privateTaskID)).Want(http.StatusOK).JSON(&got)
			if source, present := got["task_feishu_source"]; present {
				t.Fatalf("source invented for private turn: %+v", source)
			}
		})
	}
}

func TestChatHistoryOmitsInvalidAndNonFeishuSource(t *testing.T) {
	for _, platform := range []string{"", "slack", "feishu"} {
		t.Run("platform="+platform, func(t *testing.T) {
			agentID, sessionID, runtimeID := newChatSourceSession(t)
			bindingID, installationID := seedChatSourceBinding(t, agentID, sessionID)
			taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID, "status": "completed"})
			if platform != "" {
				// The Slack-shaped IDs must not become Feishu source metadata.
				seedChatSourceDelivery(t, taskID, bindingID, installationID, platform)
			}
			withSlackHistory(t, nil)
			var got map[string]any
			testutil.Call(t, testHandler.GetChatChannelHistory, taskActorReq("/api/chat/history", taskID)).Want(http.StatusOK).JSON(&got)
			if source, present := got["task_feishu_source"]; present {
				t.Fatalf("unexpected Feishu source: %+v", source)
			}
		})
	}
}
