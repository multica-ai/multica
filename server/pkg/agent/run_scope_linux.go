//go:build linux

package agent

import "golang.org/x/sys/unix"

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
