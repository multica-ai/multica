//go:build !linux && !darwin

package agent

import (
	"log/slog"
	"os/exec"
	"syscall"
)

// runScope exists only on Linux and macOS. On Windows the Job Object a
// runtime is started in owns its whole tree, and releaseProcessGroup closes
// it; other platforms keep the process-group behaviour they had.
type runScope struct{}

func lookupRunScope(*exec.Cmd) *runScope                { return nil }
func prepareRunScope(*exec.Cmd, *slog.Logger) *runScope { return &runScope{} }
func (*runScope) attach()                               {}
func (*runScope) signalLeaderGroup(syscall.Signal)      {}

func releaseRunScope(cmd *exec.Cmd) { observeProcessGroupEnd(cmd) }

// waitOwnedProcessTree reaps the leader and drops ownership of its tree; see
// the Linux and macOS version in run_scope_unix.go.
func waitOwnedProcessTree(cmd *exec.Cmd) error {
	err := cmd.Wait()
	releaseProcessGroup(cmd)
	return err
}

func waitOwnedProcessLeader(cmd *exec.Cmd) error { return cmd.Wait() }

// releaseOwnedProcessTree stops what a reaped probe left behind and drops
// ownership of its tree.
func releaseOwnedProcessTree(cmd *exec.Cmd) {
	signalProcessGroup(cmd, syscall.SIGKILL)
	releaseProcessGroup(cmd)
}

func (w *ownedProcessExit) watch() {
	w.waitErr = w.cmd.Wait()
	close(w.exited)
}

func (w *ownedProcessExit) reap() error {
	releaseProcessGroup(w.cmd)
	return w.waitErr
}

func killOwnedProcessTree(cmd *exec.Cmd) {
	signalProcessGroup(cmd, syscall.SIGKILL)
	_, _ = cmd.Process.Wait()
	releaseProcessGroup(cmd)
}

func reapRunScopeOrphans(*exec.Cmd) {}

func withOwnerRunScope(_ *exec.Cmd, env []string) []string { return env }

func joinRunScope(_, _ *exec.Cmd) {}
