//go:build linux

package agent

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// waitLeaderExit blocks until the process exits, without reaping it.
// WNOWAIT leaves it waitable, so its PID cannot be reused until cmd.Wait.
// Without WSTOPPED a stopped process does not end the wait.
func waitLeaderExit(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			return err
		}
	}
}

// readRunScopeEnv returns the runScopeEnv value the process started with.
// The kernel only lets the same user read it, and not a setuid program's.
func readRunScopeEnv(pid int) (value string, known bool, err error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return "", false, err
	}
	value, known = environValue(raw, runScopeEnv)
	return value, known, nil
}
