package agent

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const piCleanupBudget = 10 * time.Second

type piProcessTracker interface {
	snapshot(bool) error
	signal(syscall.Signal) error
	remaining() ([]int, error)
	// identities returns the birth identities of retained processes, or false
	// when any of them is not retained.
	identities([]int) ([]ProcessIdentity, bool)
	unobservedTools() bool
	close()
}

// piRunCleanup retains descendant identities while the parent still exists.
// Process groups alone do not own Pi's detached Unix tools. This is bounded,
// best-effort discovery, not containment of arbitrary double-forking programs.
type piRunCleanup struct {
	mu               sync.Mutex
	tracker          piProcessTracker
	err              error
	tools            atomic.Int32
	once             sync.Once
	done             chan struct{}
	stop             chan struct{}
	observed         chan struct{}
	exited           chan struct{}
	finished         bool
	lostToolAncestry bool
	// observationFailed records any failed discovery pass. A later exit of the
	// retained processes cannot prove that discovery found every descendant.
	observationFailed bool
	residual          []ProcessIdentity
	budget            time.Duration // zero uses piCleanupBudget
}

func newPiRunCleanup(cmd *exec.Cmd) *piRunCleanup {
	c := &piRunCleanup{tracker: newPiProcessTracker(cmd), done: make(chan struct{}), stop: make(chan struct{}), observed: make(chan struct{}), exited: make(chan struct{})}
	c.snapshot()
	go func() {
		defer close(c.observed)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-c.stop:
				return
			case <-ticker.C:
				if c.tools.Load() > 0 {
					c.snapshot()
				}
				if piRuntimeExited(cmd) {
					close(c.exited)
					return
				}
			}
		}
	}()
	return c
}

func (c *piRunCleanup) snapshot() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return
	}
	if err := c.tracker.snapshot(c.tools.Load() > 0); err != nil {
		// Discovery can recover on a later observation. Only the final cleanup
		// verification may turn this run into an unconfirmed-cleanup failure.
		c.observationFailed = true
		slog.Warn("Pi process observation failed; will verify at cleanup", "error", err)
	}
}

func (c *piRunCleanup) observe(event string) {
	switch event {
	case "tool_execution_start":
		c.tools.Add(1)
		c.snapshot()
	case "tool_execution_end":
		if c.tools.Load() > 0 {
			c.tools.Add(-1)
		}
		c.snapshot()
	case "agent_end":
		c.tools.Store(0)
	}
}

// finish joins cancellation, provider-error expiry and interrupted tools.
// A normal completion releases handles and pipes without signalling processes.
func (c *piRunCleanup) finish(cmd *exec.Cmd, closeStdin, closePipes func(), grace time.Duration) error {
	return c.finalize(cmd, closeStdin, closePipes, grace, true)
}

func (c *piRunCleanup) complete(closeStdin, closePipes func()) error {
	return c.finalize(nil, closeStdin, closePipes, 0, false)
}

// residualProcesses returns the processes that outlived a cleanup timeout,
// when discovery was complete. Their later exit then proves that the run left
// nothing behind. Like toolOwnershipError, call it only after draining the
// tool events still in the pipe.
func (c *piRunCleanup) residualProcesses() []ProcessIdentity {
	if c.tools.Load() > 0 && c.tracker.unobservedTools() {
		return nil
	}
	return c.residual
}

// Call after finalization and after draining the tool events still in the pipe.
func (c *piRunCleanup) toolOwnershipError() error {
	if c.tools.Load() > 0 && c.lostToolAncestry {
		return errors.New("runtime exited before tool process ownership could be recorded")
	}
	return nil
}

func (c *piRunCleanup) finalize(cmd *exec.Cmd, closeStdin, closePipes func(), grace time.Duration, terminate bool) error {
	c.once.Do(func() {
		defer close(c.done)
		close(c.stop)
		<-c.observed
		c.mu.Lock()
		defer c.mu.Unlock()
		c.finished = true
		defer c.tracker.close()
		defer closePipes()
		if !terminate {
			closeStdin()
			return
		}
		budget := c.budget
		if budget <= 0 {
			budget = piCleanupBudget
		}
		deadline := time.Now().Add(budget)
		if err := c.tracker.snapshot(c.tools.Load() > 0); err != nil {
			c.observationFailed = true
			slog.Warn("Pi process observation failed before termination", "error", err)
		}
		// If the runtime exited before this scan finished, its untracked tools
		// may already have been reparented. Check before EOF or signals can
		// cause the runtime to exit as part of our own cancellation.
		runtimeExited := cmd.Process != nil && piRuntimeExited(cmd)
		closeStdin()
		// cmd.Wait has not run yet: the unreaped leader still reserves this
		// process-group ID. Detached descendants use retained identities below.
		signalProcessGroup(cmd, syscall.SIGTERM)
		graceEnd := time.Now().Add(grace)
		for time.Now().Before(graceEnd) {
			remaining, err := c.tracker.remaining()
			if err == nil && len(remaining) == 0 {
				break
			}
			if err := c.tracker.snapshot(c.tools.Load() > 0); err != nil {
				c.observationFailed = true
				slog.Warn("Pi process observation failed during termination", "error", err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Re-scan before killing the parent, then stop every retained identity.
		// Never signal a detached numeric PGID after its leader has exited.
		c.err = errors.Join(c.err, c.tracker.snapshot(c.tools.Load() > 0))
		c.lostToolAncestry = runtimeExited && c.tracker.unobservedTools()
		signalProcessGroup(cmd, syscall.SIGKILL)
		signalErr := c.tracker.signal(syscall.SIGKILL)
		// A process that never received SIGKILL can still fork after the last
		// scan; its own later exit would not prove the run left nothing behind.
		signalFailed := signalErr != nil
		for {
			remaining, err := c.tracker.remaining()
			if err != nil {
				c.err = errors.Join(c.err, signalErr, err)
				break
			}
			if len(remaining) == 0 {
				// A signal may race exit or exec. A positive final check that
				// every retained identity exited supersedes that transient error.
				break
			}
			if time.Now().After(deadline) {
				// A SIGKILLed process can outlive the budget, for example in
				// uninterruptible I/O. It runs no more code, so keep its identity
				// for a later check to confirm the exit, but only when every
				// signal was delivered and nothing else is uncertain.
				if c.err == nil && !c.observationFailed && !signalFailed {
					c.residual, _ = c.tracker.identities(remaining)
				}
				c.err = errors.Join(c.err, signalErr, fmt.Errorf("processes still active: %v", remaining))
				break
			}
			// A retained Darwin process may exec between identity lookup and
			// signalling. Retry against its birth identity, never a reused PID.
			signalErr = c.tracker.signal(syscall.SIGKILL)
			signalFailed = signalFailed || signalErr != nil
			time.Sleep(20 * time.Millisecond)
		}
	})
	<-c.done
	return c.err
}
