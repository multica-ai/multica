package daemonws

import (
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWatchTaskAvailable(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	signals, stop := hub.WatchTaskAvailable("runtime-1")
	other, stopOther := hub.WatchTaskAvailable("runtime-2")
	defer stopOther()

	pending := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}

	// Supplement and terminal hints concern running work, not claim.
	hub.NotifyTaskSupplementAvailable("runtime-1", "task-1")
	hub.NotifyTaskTerminal("runtime-1", "task-1")
	if pending(signals) {
		t.Fatal("non-claim hint signalled the task watcher")
	}

	// Local enqueues coalesce into one pending signal.
	hub.NotifyTaskAvailable("runtime-1", "task-1")
	hub.NotifyTaskAvailable("runtime-1", "task-2")
	if !pending(signals) || pending(signals) {
		t.Fatal("local enqueues did not leave exactly one pending signal")
	}

	// An enqueue on another API node arrives through the relay.
	frame, err := taskWakeupFrame(protocol.EventDaemonTaskAvailable, "runtime-1", "task-3")
	if err != nil {
		t.Fatal(err)
	}
	hub.DeliverDaemonRuntime("task-3", frame, "event-3")
	if !pending(signals) {
		t.Fatal("relayed enqueue did not signal the task watcher")
	}
	if pending(other) {
		t.Fatal("another runtime's watcher was signalled")
	}

	stop()
	stop()
	hub.NotifyTaskAvailable("runtime-1", "task-4")
	if pending(signals) {
		t.Fatal("stopped watcher was still signalled")
	}
	hub.watchMu.Lock()
	_, leaked := hub.taskWatchers["runtime-1"]
	hub.watchMu.Unlock()
	if leaked {
		t.Fatal("stopped watcher left its runtime entry behind")
	}
}
