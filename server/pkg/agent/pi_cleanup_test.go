package agent

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

type failedPiProcessTracker struct{ signalled, closed bool }

func (*failedPiProcessTracker) exitCheck([]int) func(context.Context) bool { return nil }

func (*failedPiProcessTracker) unobservedTools() bool { return false }

func (*failedPiProcessTracker) snapshot(bool) error {
	return errors.New("cannot inspect process identity")
}
func (p *failedPiProcessTracker) signal(syscall.Signal) error { p.signalled = true; return nil }
func (*failedPiProcessTracker) remaining() ([]int, error)     { return nil, nil }
func (p *failedPiProcessTracker) close()                      { p.closed = true }

func TestPiCleanupInspectionFailureIsNotSuccess(t *testing.T) {
	tracker := &failedPiProcessTracker{}
	observed := make(chan struct{})
	close(observed)
	c := &piRunCleanup{tracker: tracker, done: make(chan struct{}), stop: make(chan struct{}), observed: observed}
	pipesClosed := false
	err := c.finish(&exec.Cmd{}, func() {}, func() {
		if !tracker.signalled {
			t.Error("output pipes released before cleanup finished")
		}
		pipesClosed = true
	}, time.Millisecond)
	if err == nil || !pipesClosed || !tracker.closed {
		t.Fatalf("inspection failure was lost: err=%v pipesClosed=%v", err, pipesClosed)
	}
}

type recoveringPiProcessTracker struct {
	failedPiProcessTracker
	failNext bool
}

func (p *recoveringPiProcessTracker) snapshot(bool) error {
	if p.failNext {
		p.failNext = false
		return errors.New("temporary process inspection failure")
	}
	return nil
}

func TestPiCleanupObservationFailureCanRecover(t *testing.T) {
	tracker := &recoveringPiProcessTracker{failNext: true}
	observed := make(chan struct{})
	close(observed)
	c := &piRunCleanup{tracker: tracker, done: make(chan struct{}), stop: make(chan struct{}), observed: observed}
	c.snapshot() // A failed observation is not proof that final cleanup failed.
	if err := c.finish(&exec.Cmd{}, func() {}, func() {}, time.Millisecond); err != nil {
		t.Fatalf("successful final verification retained a transient failure: %v", err)
	}
}

func TestPiCleanupNormalCompletionDoesNotSignal(t *testing.T) {
	// Even an unavailable process-inspection API must not change a successful
	// run into cleanup_unconfirmed when no cancellation was requested.
	tracker := &failedPiProcessTracker{}
	observed := make(chan struct{})
	close(observed)
	c := &piRunCleanup{tracker: tracker, done: make(chan struct{}), stop: make(chan struct{}), observed: observed}
	c.snapshot()
	if err := c.complete(func() {}, func() {}); err != nil || tracker.signalled || !tracker.closed {
		t.Fatalf("normal completion: err=%v signalled=%v closed=%v", err, tracker.signalled, tracker.closed)
	}
}

type signalRacePiProcessTracker struct {
	failedPiProcessTracker
	checksUntilExit int
	verificationErr error
}

func (*signalRacePiProcessTracker) snapshot(bool) error         { return nil }
func (*signalRacePiProcessTracker) signal(syscall.Signal) error { return syscall.EPERM }
func (p *signalRacePiProcessTracker) remaining() ([]int, error) {
	if p.verificationErr != nil {
		return nil, p.verificationErr
	}
	if p.checksUntilExit > 0 {
		p.checksUntilExit--
		return []int{42}, nil
	}
	return nil, nil
}

func TestPiCleanupSignalRaceRequiresFinalVerification(t *testing.T) {
	for _, tc := range []struct {
		name            string
		checksUntilExit int
		verificationErr error
	}{
		{name: "already exited"},
		{name: "exec race recovers", checksUntilExit: 2},
		{name: "cannot verify exit", verificationErr: syscall.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := &signalRacePiProcessTracker{checksUntilExit: tc.checksUntilExit, verificationErr: tc.verificationErr}
			observed := make(chan struct{})
			close(observed)
			c := &piRunCleanup{tracker: tracker, done: make(chan struct{}), stop: make(chan struct{}), observed: observed}
			err := c.finish(&exec.Cmd{}, func() {}, func() {}, 0)
			if (err != nil) != (tc.verificationErr != nil) {
				t.Fatalf("cleanup err=%v, verification err=%v", err, tc.verificationErr)
			}
		})
	}
}

type delayedPiTracker struct {
	failedPiProcessTracker
	live, unobserved                   bool
	snapshotErr, signalErr, inspectErr error
}

func (p *delayedPiTracker) snapshot(bool) error         { return p.snapshotErr }
func (p *delayedPiTracker) signal(syscall.Signal) error { return p.signalErr }
func (p *delayedPiTracker) unobservedTools() bool       { return p.unobserved }
func (p *delayedPiTracker) remaining() ([]int, error)   { return []int{42}, p.inspectErr }
func (p *delayedPiTracker) exitCheck(pids []int) func(context.Context) bool {
	return func(context.Context) bool {
		return len(pids) == 1 && pids[0] == 42 && !p.live
	}
}

func TestPiCleanupDelayedExit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tracker   delayedPiTracker
		wantCheck bool
	}{
		{"delayed exit", delayedPiTracker{}, true},
		{"incomplete discovery", delayedPiTracker{snapshotErr: syscall.EPERM}, false},
		{"signal failed", delayedPiTracker{signalErr: syscall.EPERM}, false},
		{"inspection failed", delayedPiTracker{inspectErr: syscall.EPERM}, false},
		{"unobserved tool", delayedPiTracker{unobserved: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &tc.tracker
			p.live = true
			observed := make(chan struct{})
			close(observed)
			c := &piRunCleanup{tracker: p, done: make(chan struct{}), stop: make(chan struct{}), observed: observed}
			// Exhaust the initial confirmation budget without a wall-clock sleep.
			if err := c.finalize(&exec.Cmd{}, func() {}, func() {}, 0, 0, true); err == nil || !p.closed {
				t.Fatalf("initial cleanup err=%v, closed=%v", err, p.closed)
			}
			c.observe("tool_execution_start") // buffered until after finalization
			check := c.exitCheck()
			if (check != nil) != tc.wantCheck {
				t.Fatalf("recheck available=%v, want %v", check != nil, tc.wantCheck)
			}
			if check != nil {
				if check(t.Context()) {
					t.Fatal("confirmed a live process")
				}
				p.live = false
				if !check(t.Context()) {
					t.Fatal("failed to confirm delayed exit")
				}
			}
		})
	}
}
