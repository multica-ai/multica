//go:build !linux && !darwin

package agent

import (
	"fmt"
	"os/exec"
	"syscall"
)

type piGroupProcessTracker struct{ cmd *exec.Cmd }

func (*piGroupProcessTracker) unobservedTools() bool { return false }

// Group cleanup retains no per-process identities to check later.
func (*piGroupProcessTracker) identities([]int) ([]ProcessIdentity, bool) { return nil, false }

// ProcessesExited cannot verify identities on this platform.
func ProcessesExited([]ProcessIdentity) (bool, error) {
	return false, fmt.Errorf("process identity checks are not supported on this platform")
}

func newPiProcessTracker(cmd *exec.Cmd) piProcessTracker { return &piGroupProcessTracker{cmd: cmd} }
func (*piGroupProcessTracker) snapshot(bool) error       { return nil }
func (*piGroupProcessTracker) close()                    {}
func (p *piGroupProcessTracker) signal(sig syscall.Signal) error {
	signalProcessGroup(p.cmd, sig)
	return nil
}
func (p *piGroupProcessTracker) remaining() ([]int, error) {
	if waitProcessGroupGone(p.cmd, 0) {
		return nil, nil
	}
	return nil, fmt.Errorf("runtime process-tree cleanup could not be confirmed")
}
