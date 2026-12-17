//go:build windows

package daemon

import (
	"context"
	"os/exec"
)

// taskFinishedHookCommand runs hook through cmd.exe.
func taskFinishedHookCommand(ctx context.Context, hook string) *exec.Cmd {
	return exec.CommandContext(ctx, "cmd", "/C", hook)
}
