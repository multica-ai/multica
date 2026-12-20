//go:build !windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// setJobProcessGroup makes the command lead its own session and process
// group, so stopping it reaches everything it started and nothing else.
func setJobProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func jobProcessGroup(pid int) int {
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		return pid
	}
	return pgid
}

// stopJob sends SIGTERM to the job's process group, or SIGKILL when forced.
func stopJob(_ *os.Process, pgid int, force bool) {
	if pgid <= 0 {
		return
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-pgid, sig)
}

// jobAlive reports whether anything of the job is left: its leader or any
// process in its group.
func jobAlive(pid, pgid int) bool {
	alive := func(target int) bool {
		err := syscall.Kill(target, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
	if pgid > 0 && alive(-pgid) {
		return true
	}
	return pid > 0 && alive(pid)
}

func executableCandidates(path string) []string { return []string{path} }

func isExecutable(info os.FileInfo) bool { return info.Mode()&0o111 != 0 }
