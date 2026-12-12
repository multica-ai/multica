//go:build !windows

package daemon

import (
	"context"
	"os/exec"
	"syscall"
)

// taskFinishedHookCommand runs hook through /bin/sh. The command leads its
// own process group so the timeout stops everything it spawned, not just the
// shell.
func taskFinishedHookCommand(ctx context.Context, hook string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", hook)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd
}
