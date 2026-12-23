package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestProjectChannelStoppedRequestKeepsStatus(t *testing.T) {
	for _, stage := range []string{"queued", "started", "partial output", "supplement in flight"} {
		t.Run(stage, func(t *testing.T) {
			f := newChannelFixture(t, "")
			f.post(t, testUserID, channelInput{Body: "Stop me", Lead: parseUUID(f.agent)})
			root := f.feed(t, testUserID)[0]
			if stage != "queued" {
				startChannelTask(t, root.Task)
			}
			if stage == "partial output" {
				insertTaskTranscriptRow(t, t.Context(), uuidToString(root.Task))
			}
			if stage == "supplement in flight" {
				dbfx.Exec(t, "INSERT INTO task_supplement_capability(task_id,workspace_id,capability) VALUES($1,$2,'task-supplement-v1')", root.Task, testWorkspaceID)
				f.post(t, testUserID, channelInput{Root: root.ID, Body: "Follow up", Lead: parseUUID(f.agent), Supplement: root.Task})
				if _, err := f.h.Queries.ClaimNextChatTaskSupplement(t.Context(), root.Task); err != nil {
					t.Fatal(err)
				}
			}
			testutil.Call(t, f.h.ProjectChannel, f.as(t, testUserID, channelInput{Stop: root.Task})).Want(http.StatusNoContent)
			if stage != "queued" {
				req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/cancel-ack", nil), "taskId", uuidToString(root.Task))
				testutil.Call(t, f.h.AckTaskCancelled, req).Want(http.StatusOK)
			}
			feed := f.feed(t, f.peer)
			if len(feed) == 0 || feed[0].Task != root.Task || feed[0].Status != "cancelled" || feed[0].Executor != "Moderator" {
				t.Fatalf("teammate lost the stopped request: %+v", feed)
			}
			if stage == "supplement in flight" {
				if len(feed) != 2 || feed[1].Status != "queued" || feed[1].Body != "Follow up" {
					t.Fatalf("unconfirmed guidance was not requeued: %+v", feed)
				}
			} else if len(feed) != 1 {
				t.Fatalf("stop published a synthetic answer: %+v", feed)
			}
			if dbfx.Count(t, "SELECT count(*) FROM chat_draft_restore WHERE task_id=$1", root.Task) != 0 {
				t.Fatal("public input became a private draft")
			}
		})
	}
}

func TestProjectChannelQueueRemovalPreservesPosts(t *testing.T) {
	f := newChannelFixture(t, "")
	lead := parseUUID(f.agent)
	f.post(t, testUserID, channelInput{Body: "Current", Lead: lead})
	root := f.feed(t, testUserID)[0]
	startChannelTask(t, root.Task)
	for _, body := range []string{"Remove one", "Clear the queue"} {
		f.post(t, f.peer, channelInput{Root: root.ID, Body: body, Lead: lead})
	}
	posts := f.feed(t, f.peer)
	task, err := f.h.Queries.GetAgentTask(t.Context(), posts[1].Task)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.h.TaskService.CancelTaskWithResult(t.Context(), task.ID, service.CancelTaskOptions{
		QueuedOnly: true, ExpectedChatSession: task.ChatSessionID, QueueAction: "edit",
	})
	if err != nil || result.CancelledChatMessage != nil {
		t.Fatalf("queue edit should leave the shared post intact: result=%+v err=%v", result, err)
	}
	if _, err := f.h.TaskService.CancelQueuedChatTasks(t.Context(), task.ChatSessionID, lead); err != nil {
		t.Fatal(err)
	}
	after := f.feed(t, testUserID)
	if len(after) != 3 || after[0].Status != "running" {
		t.Fatalf("clearing the queue changed the running turn or post count: %+v", after)
	}
	for i := 1; i < len(after); i++ {
		if after[i].Task != posts[i].Task || after[i].Status != "cancelled" {
			t.Errorf("lost queued request %d: %+v", i, after[i])
		}
	}
}
