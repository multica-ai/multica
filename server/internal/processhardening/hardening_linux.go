//go:build linux

package processhardening

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const supported = true

// apply sets RLIMIT_CORE to zero and PR_SET_DUMPABLE to 0. A non-dumpable
// process cannot be ptrace-attached and its /proc/<pid>/{mem,environ,maps}
// cannot be read by other processes without CAP_SYS_PTRACE, including a root
// shell started in the same container by `kubectl exec` / `docker exec`
// under the default capability set. The flag is reset by execve, so child
// processes are unaffected.
func apply() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Cur: 0, Max: 0}); err != nil {
		return fmt.Errorf("processhardening: disable core dumps: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("processhardening: mark process non-dumpable: %w", err)
	}
	return nil
}
