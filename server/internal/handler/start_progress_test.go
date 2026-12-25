package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Starting a run announces its launch exactly once, whichever daemon version
// asked: a replayed start does not repeat it, and the reports released daemons
// still post are discarded.
func TestStartTaskPublishesStartProgressOnce(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, kind := range []string{"issue", "chat"} {
		t.Run(kind, func(t *testing.T) {
			runtimeID := dbfx.Runtime(t, "start-progress", testutil.Cols{"provider": "codex"})
			agentID := dbfx.Agent(t, "Start progress "+uuid.NewString(), runtimeID)
			generation := time.Date(2026, 12, 25, 9, 0, 0, 123456000, time.UTC)
			cols := testutil.Cols{"runtime_id": runtimeID, "status": "dispatched", "dispatched_at": generation}
			wantWorkspace := ""
			if kind == "issue" {
				cols["issue_id"] = dbfx.Issue(t, "start progress")
				wantWorkspace = testWorkspaceID
			} else {
				cols["chat_session_id"] = dbfx.ChatSession(t, agentID)
			}
			taskID := dbfx.Task(t, agentID, cols)

			type delivery struct {
				event        events.Event
				heldResponse bool
			}
			responded := make(chan struct{})
			deliveries := make(chan delivery, 4)
			testHandler.Bus.Subscribe(protocol.EventTaskProgress, func(e events.Event) {
				if e.TaskID != taskID {
					return
				}
				// A chat integration talks to its service from this handler. The
				// start response must not wait for it.
				d := delivery{event: e}
				select {
				case <-responded:
				case <-time.After(30 * time.Second):
					d.heldResponse = true
				}
				deliveries <- d
			})
			start := func() {
				t.Helper()
				var resp AgentTaskResponse
				testutil.Call(t, testHandler.StartTask, startClaimRequest(taskID, runtimeID, generation)).Want(http.StatusOK).JSON(&resp)
				if !resp.StartProgressPublished {
					t.Fatal("start response does not tell the daemon that the launch was announced")
				}
			}

			start()
			close(responded)
			select {
			case d := <-deliveries:
				if d.heldResponse {
					t.Fatal("the start response waited for a progress subscriber")
				}
				payload, ok := d.event.Payload.(protocol.TaskProgressPayload)
				if !ok || payload.TaskID != taskID || payload.Step != 1 {
					t.Fatalf("payload = %#v, want step 1 of %s", d.event.Payload, taskID)
				}
				if d.event.WorkspaceID != wantWorkspace {
					t.Fatalf("workspace = %q, want %q", d.event.WorkspaceID, wantWorkspace)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("starting the run did not announce its launch")
			}

			start()
			for step := 1; step <= 2; step++ {
				testutil.Call(t, testHandler.ReportTaskProgress, withURLParam(newOwnerDaemonRequest(http.MethodPost,
					"/api/daemon/tasks/"+taskID+"/progress", map[string]any{"summary": "Launching codex", "step": step, "total": 2},
				), "taskId", taskID)).Want(http.StatusOK)
			}
			select {
			case d := <-deliveries:
				t.Fatalf("launch announced again: %#v", d.event.Payload)
			case <-time.After(200 * time.Millisecond):
			}
		})
	}
}

// A zero Handler has no database and no bus, so this passes only while the
// route uses neither.
func TestReportTaskProgressCostsNothing(t *testing.T) {
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/progress", map[string]any{"step": 2}), "taskId", uuid.NewString())
	testutil.Call(t, (&Handler{}).ReportTaskProgress, req).Want(http.StatusOK)
}
