package service

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type terminalHintRecorder struct {
	calls []struct{ runtimeID, taskID string }
}

func (r *terminalHintRecorder) NotifyTaskTerminal(runtimeID, taskID string) {
	r.calls = append(r.calls, struct{ runtimeID, taskID string }{runtimeID, taskID})
}

// Every terminal task event hints the daemon holding the task, even when the
// workspace could not be resolved and the bus event itself is skipped; other
// task events and tasks without a runtime send nothing.
func TestPublishTaskEventHintsDaemonOnTerminalStates(t *testing.T) {
	runtimeID, err := util.ParseUUID("0190a2b4-0000-7000-8000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	taskID, err := util.ParseUUID("0190a2b4-0000-7000-8000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	recorder := &terminalHintRecorder{}
	svc := &TaskService{TerminalWakeup: recorder}
	task := db.AgentTaskQueue{ID: taskID, RuntimeID: runtimeID}

	for _, eventType := range []string{protocol.EventTaskCancelled, protocol.EventTaskFailed, protocol.EventTaskCompleted} {
		svc.publishTaskEvent(eventType, "", task)
	}
	svc.publishTaskEvent(protocol.EventTaskQueued, "", task)
	svc.publishTaskEvent(protocol.EventTaskCancelled, "", db.AgentTaskQueue{ID: taskID})

	if len(recorder.calls) != 3 {
		t.Fatalf("terminal hints = %#v, want one per terminal event", recorder.calls)
	}
	for _, call := range recorder.calls {
		if call.runtimeID != util.UUIDToString(runtimeID) || call.taskID != util.UUIDToString(taskID) {
			t.Fatalf("hint = %+v, want runtime/task of the event", call)
		}
	}
}
