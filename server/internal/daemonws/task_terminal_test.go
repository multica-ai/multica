package daemonws

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestDeliverDaemonRuntime_TaskTerminal covers the multi-node path: the API
// node that cancelled the task publishes the hint to the relay, and the node
// holding the daemon's socket must route it to that runtime's connection
// rather than dropping it as an unknown frame type.
func TestDeliverDaemonRuntime_TaskTerminal(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	client := attachDaemonTestClient(hub, "runtime-1")
	frame, err := taskWakeupFrame(protocol.EventDaemonTaskTerminal, "runtime-1", "task-1")
	if err != nil {
		t.Fatalf("taskWakeupFrame: %v", err)
	}

	hub.DeliverDaemonRuntime("task-1", frame, "event-1")

	select {
	case raw := <-client.send:
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		var payload protocol.TaskAvailablePayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if msg.Type != protocol.EventDaemonTaskTerminal || payload.RuntimeID != "runtime-1" || payload.TaskID != "task-1" {
			t.Fatalf("delivered %s %+v, want task_terminal for runtime-1/task-1", msg.Type, payload)
		}
	case <-time.After(time.Second):
		t.Fatal("relayed task_terminal hint was not delivered")
	}
	if M.WakeupDeliveredHit.Load() != 1 || M.WakeupDeliveredMiss.Load() != 0 {
		t.Fatalf("hit/miss = %d/%d, want 1/0", M.WakeupDeliveredHit.Load(), M.WakeupDeliveredMiss.Load())
	}
}

// A terminal hint names one task; without the ID the daemon cannot route it,
// so neither the local hub nor the relay path forwards it.
func TestTaskTerminalRequiresTaskID(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	client := attachDaemonTestClient(hub, "runtime-1")
	relay := &recordingRelayPublisher{}
	NewRelayNotifier(hub, relay).NotifyTaskTerminal("runtime-1", "")
	if relay.frame != nil {
		t.Fatal("relay publish invoked for a terminal hint without task_id")
	}

	frame, err := taskWakeupFrame(protocol.EventDaemonTaskTerminal, "runtime-1", "")
	if err != nil {
		t.Fatalf("taskWakeupFrame: %v", err)
	}
	hub.DeliverDaemonRuntime("runtime-1", frame, "event-1")

	select {
	case raw := <-client.send:
		t.Fatalf("terminal hint without task_id was delivered: %s", raw)
	case <-time.After(20 * time.Millisecond):
	}
}
