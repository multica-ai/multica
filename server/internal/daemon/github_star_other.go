//go:build !windows

package daemon

import "os/exec"

func configureGhCmd(_ *exec.Cmd) {}
