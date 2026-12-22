//go:build !windows

package agent

import (
	"errors"
	"log/slog"
	"os/exec"
	"syscall"
	"time"
)

// hideAgentWindow is a no-op on non-Windows platforms.
func hideAgentWindow(cmd *exec.Cmd) {}

// configureProcessGroup puts the child into its own process group (it becomes
// the group leader, so the group id equals the child pid). This lets the
// daemon signal the entire tree — the agent CLI plus any tool subprocess it
// spawns — in one call, instead of killing only the direct child and leaking
// grandchildren that keep running (and, for opencode, spinning on EPIPE) after
// a task is cancelled or the daemon restarts. See signalProcessGroup.
//
// Called by newRuntimeCmd in launch.go, which is the single point where a
// runtime process is constructed. No backend calls it directly: the group has
// to exist for every runtime process, and per-backend opt-in did not deliver
// that (GH #7522).
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// startOwnedProcessTree is a plain Start on non-Windows platforms:
// newRuntimeCmd already put the child in its own process group before it
// existed, so there is nothing left to claim once it is running. It opens the
// launch's run scope, which waitOwnedProcessTree closes, and tells an observer
// about the group, because unlike a Windows Job Object a group outlives a
// daemon that crashes; see ObserveProcessGroups.
//
// It is still the only way this package starts a long-lived runtime process,
// so the two platforms share one call site per backend.
//
// An oversized command line (E2BIG) is reported as ErrArgvLimitExceeded.
func startOwnedProcessTree(cmd *exec.Cmd, logger *slog.Logger) error {
	scope := prepareRunScope(cmd, logger)
	if err := cmd.Start(); err != nil {
		return wrapArgvLimitError(err)
	}
	scope.attach()
	observeProcessGroupStart(cmd, logger)
	return nil
}

// releaseProcessGroup only ends the observation on non-Windows platforms: a
// process group needs no handle and is gone once its members are. Stopping
// what the run left behind is waitOwnedProcessTree's job, which calls this
// last.
func releaseProcessGroup(cmd *exec.Cmd) { releaseRunScope(cmd) }

func codexInitializeRetrySupported() bool { return true }

// signalProcessGroup sends sig to the whole process group led by the command
// (when it was started with configureProcessGroup), falling back to the single
// process if the group send fails. Targeting the group (negative pid) reaches
// the descendants the agent spawned, not just the leader.
//
// Once the leader is reaped its PID can be reused, so a launch with a run
// scope only signals the group while the group can still be its own.
func signalProcessGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if scope := lookupRunScope(cmd); scope != nil {
		scope.signalLeaderGroup(sig)
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		_ = cmd.Process.Signal(sig)
	}
}

func waitProcessGroupGone(cmd *exec.Cmd, timeout time.Duration) bool {
	if cmd == nil || cmd.Process == nil {
		return false
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(-cmd.Process.Pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
