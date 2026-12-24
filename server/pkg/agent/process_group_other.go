//go:build !linux && !darwin

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
)

// ObserveProcessGroups reports nothing here. On Windows a runtime process dies
// with the daemon's Job Object handle, so a crash leaves nothing to stop.
func ObserveProcessGroups(func(ProcessGroup, *slog.Logger), func(ProcessGroup)) (stop func(), err error) {
	return func() {}, nil
}

func observeProcessGroupStart(*exec.Cmd, *slog.Logger) {}
func observeProcessGroupEnd(*exec.Cmd)                 {}

// StopProcessGroup cannot verify process groups on this platform.
func StopProcessGroup(context.Context, ProcessGroup, func(ProcessGroup)) (stopped bool, err error) {
	return false, errors.New("process groups cannot be verified on this platform")
}
