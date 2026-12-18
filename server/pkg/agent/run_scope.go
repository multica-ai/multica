package agent

import (
	"os/exec"
	"sync"
	"time"
)

// A run scope is everything one runtime launch started, and the unit the
// daemon cleans up when that launch is over (GH #8153).
//
// A runtime leader that exits on its own leaves the descendants still in its
// process group running: os/exec's Cancel only fires when the context ends
// first. So on Linux and macOS the daemon stops what is left in the group
// itself, right before it reaps the leader; holding the leader unreaped keeps
// the group ID from naming anything else while it does. On Windows the Job
// Object every runtime is started in already is that unit; see
// startOwnedProcessTree in proc_windows.go.
//
// waitOwnedProcessTree is the one exit path: every backend calls it where it
// used to call cmd.Wait and releaseProcessGroup.

const (
	// runScopeTermGrace is how long processes left behind by a run that ended
	// normally get to exit after SIGTERM before SIGKILL. A cancelled or timed
	// out run skips it. Matches piCleanupBudget's per-step grace.
	runScopeTermGrace = 2 * time.Second
	// runScopeStopBudget bounds the whole stop. A process that is still there
	// after it is logged and kept on record for the next daemon start; the
	// run's own result is never changed by it.
	runScopeStopBudget = piCleanupBudget
)

// ownedProcessExit lets a backend that must react to the leader's exit while
// it is still reading output (amp, droid) keep the leader unreaped until it
// decides the run is over. exited closes when the leader exits; finish then
// does what waitOwnedProcessTree does and returns Wait's result.
type ownedProcessExit struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	once    sync.Once
	waitErr error // set by watch on platforms that must reap to observe exit
	err     error
}

func watchOwnedProcessExit(cmd *exec.Cmd) *ownedProcessExit {
	w := &ownedProcessExit{cmd: cmd, exited: make(chan struct{})}
	go w.watch()
	return w
}

// finish blocks until the leader has exited.
func (w *ownedProcessExit) finish() error {
	w.once.Do(func() {
		<-w.exited
		w.err = w.reap()
	})
	return w.err
}
