package express

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

func TestPendingRepliesExcludeSettledRetryTurns(t *testing.T) {
	svc, f, inst, _, _ := newDatabaseTest(t)
	agent := util.UUIDToString(inst.AgentID)
	session := f.ChatSession(t, agent)
	runtime := f.Runtime(t, "eXpress recovery runtime")
	binding := f.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": session, "installation_id": inst.ID, "channel_type": string(TypeExpress), "channel_chat_id": testChat, "chat_type": "p2p",
	})
	root := f.Task(t, agent, testutil.Cols{
		"chat_session_id": session, "runtime_id": runtime, "status": "failed", "completed_at": testutil.Raw("now() - interval '2 minutes'"),
	})
	retry := f.Task(t, agent, testutil.Cols{
		"chat_session_id": session, "runtime_id": runtime, "status": "completed", "completed_at": testutil.Raw("now() - interval '1 minute'"),
		"retry_of_task_id": root,
	})
	fresh := f.Task(t, agent, testutil.Cols{
		"chat_session_id": session, "runtime_id": runtime, "status": "completed", "completed_at": testutil.Raw("now() - interval '20 seconds'"),
	})

	for _, task := range []string{root, retry, fresh} {
		f.InsertNoID(t, "channel_task_delivery", testutil.Cols{
			"task_id": task, "binding_id": binding, "installation_id": inst.ID, "channel_type": string(TypeExpress),
			"channel_chat_id": testChat, "chat_type": "p2p", "route_revision": 1, "config": "{}",
		}, "task_id=$1", task)
	}
	for _, task := range []string{retry, fresh} {
		f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "assistant", "content": "Recovery fixture", "task_id": task})
	}
	f.InsertNoID(t, "channel_reply_delivery", testutil.Cols{
		"turn_id": root, "task_id": root, "binding_id": binding, "installation_id": inst.ID,
		"channel_type": string(TypeExpress), "chat_id": testChat, "phase": "settled", "send_state": "known", "settled_reason": "delivered",
	}, "turn_id=$1", root)

	rows, err := svc.q.ListPendingWebhookChannelReplies(context.Background(), string(TypeExpress))
	if err != nil {
		t.Fatal(err)
	}
	foundFresh := false
	for _, row := range rows {
		switch util.UUIDToString(row.TaskID) {
		case root, retry:
			t.Error("reconciliation selected an attempt of a settled turn")
		case fresh:
			foundFresh = true
		}
	}
	if !foundFresh {
		t.Error("reconciliation omitted the independent undelivered turn")
	}
}
