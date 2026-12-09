package substratebridge

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestCancelPropagatesWithinBudget pins the propagation budget: when the daemon marks a task
// cancelled while the run is in flight, the bridge observes it within the
// poll interval, cancels the ACP session (session/cancel + close) within
// the 5-second budget, and posts the cancel acknowledgement.
func TestCancelPropagatesWithinBudget(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.CancelPollInterval = 100 * time.Millisecond
	})

	// Script a hung prompt: the shim never answers session/prompt, so the
	// run only completes if the cancellation path unblocks it.
	shim.slowPrompt = 5 * time.Second
	fd.mu.Lock()
	task := directTask("task-cancel")
	fd.nextTask = "" // direct executeRun
	fd.mu.Unlock()
	fd.setStatus("task-cancel", "running")

	go func() {
		// Let the run reach the prompt, then cancel.
		time.Sleep(400 * time.Millisecond)
		fd.setStatus("task-cancel", "cancelled")
	}()

	start := time.Now()
	err := b.executeRun(context.Background(), task)
	elapsed := time.Since(start)

	// The run must finish because of cancellation, not the slow prompt.
	if elapsed >= 4*time.Second {
		t.Fatalf("cancellation did not propagate in time (took %s): %v", elapsed, err)
	}
	if fd.fails["task-cancel"].Reason != "" {
		t.Fatalf("cancelled run must not be reported as a failure: %+v", fd.fails["task-cancel"])
	}
	if fd.completes["task-cancel"] != "" {
		t.Fatal("cancelled run must not be reported as complete")
	}
	assertEqual(t, fd.cancelAcked["task-cancel"], true, "cancel acknowledgement posted")
}

// TestCancelPropagatesWithinBudgetWithStalledFlush pins W3:
// the cancelled branch must signal the shim BEFORE flushing, so a
// stalled-but-accepted POST /messages cannot stretch the documented 5s
// propagation budget. The daemon accepts the status GET but the flush
// POST is held by the gate; the shim must observe session/cancel within
// the budget, and the flush must still complete afterwards so the
// partial transcript is not lost. Before the reorder, the stalled flush
// POST held rs.cancel() for the daemon-client timeout (~30s) and this
// test failed its budget assertion.
func TestCancelPropagatesWithinBudgetWithStalledFlush(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.CancelPollInterval = 100 * time.Millisecond
	})

	// The prompt hangs: only the cancellation path can end the run.
	shim.slowPrompt = 30 * time.Second

	// Stall every /messages POST: the fake daemon records and holds each
	// one until the gate closes. The watcher's incremental flushes fail
	// at the poll-context deadline and keep polling, but the cancelled
	// branch flushes on a background context — the stalled POST must not
	// delay the cancel signal.
	gate := make(chan struct{})
	var releaseOnce sync.Once
	releaseGate := func() {
		fd.mu.Lock()
		fd.messageGate = nil
		fd.mu.Unlock()
		releaseOnce.Do(func() { close(gate) })
	}
	fd.mu.Lock()
	fd.messageGate = gate
	fd.mu.Unlock()
	defer releaseGate()

	fd.mu.Lock()
	task := directTask("task-cancel-stalled")
	fd.nextTask = "" // direct executeRun
	fd.mu.Unlock()
	fd.setStatus("task-cancel-stalled", "running")

	done := make(chan error, 1)
	go func() { done <- b.executeRun(context.Background(), task) }()

	// The budget is measured from the daemon marking the task cancelled;
	// observing the cancelled status at the next poll adds at most one
	// poll interval, which stays inside the budget.
	var flipAt time.Time
	go func() {
		time.Sleep(400 * time.Millisecond)
		// Set the status and stamp the flip instant under one fd.mu
		// critical section. setStatus must not be used while holding
		// fd.mu — it locks internally (non-reentrant).
		fd.mu.Lock()
		fd.statuses["task-cancel-stalled"] = "cancelled"
		flipAt = time.Now()
		fd.mu.Unlock()
	}()

	// The deadline is intentionally longer than the budget so a breach
	// surfaces as the budget assertion below, not as a poll timeout.
	waitFor(t, "the shim to observe session/cancel under a stalled flush", 10*time.Second, func() bool {
		_, ok := shim.notifyAtOf(0, "session/cancel")
		return ok
	})
	fd.mu.Lock()
	flip := flipAt
	fd.mu.Unlock()
	if elapsed := time.Since(flip); elapsed >= 5*time.Second {
		t.Fatalf("cancellation propagation exceeded the 5s budget under a stalled flush (took %s)", elapsed)
	}

	// The flush is still in flight: the acknowledgement follows the flush
	// by design, so it must not have been posted while the POST stalls.
	fd.mu.Lock()
	acked := fd.cancelAcked["task-cancel-stalled"]
	fd.mu.Unlock()
	if acked {
		t.Fatal("cancel-ack was posted before the stalled flush completed")
	}

	// Release the gate: the stalled flush completes afterwards and the
	// acknowledgement follows it, so the partial transcript is not lost.
	releaseGate()
	waitFor(t, "the cancelled flush to complete and the ack to post", 5*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return fd.cancelAcked["task-cancel-stalled"]
	})

	select {
	case err := <-done:
		requireNoError(t, err, "executeRun")
	case <-time.After(15 * time.Second):
		t.Fatal("run did not finish after the stalled flush was released")
	}

	// The partial transcript reached the daemon and nothing was
	// misreported: the run stays cancelled, not failed or completed.
	fd.mu.Lock()
	defer fd.mu.Unlock()
	delivered := false
	for _, m := range fd.messages["task-cancel-stalled"] {
		if m["content"] == "working on it" {
			delivered = true
		}
	}
	if !delivered {
		t.Fatal("the cancelled run's transcript did not reach the daemon after the gate closed")
	}
	if fd.fails["task-cancel-stalled"].Reason != "" {
		t.Fatalf("cancelled run must not be reported as a failure: %+v", fd.fails["task-cancel-stalled"])
	}
	if _, ok := fd.completes["task-cancel-stalled"]; ok {
		t.Fatal("cancelled run must not be reported as complete")
	}
}
