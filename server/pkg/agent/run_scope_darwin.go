//go:build darwin

package agent

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// waitLeaderExit blocks until the process exits, without reaping it.
//
// Darwin's waitid(WEXITED|WNOWAIT) also returns for a process that was only
// stopped (golang/go#19314), which would stop a suspended runtime's tree. A
// kqueue NOTE_EXIT fires on exit alone and leaves the process unreaped.
func waitLeaderExit(pid int) error {
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	change := unix.Kevent_t{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	zero := unix.Timespec{}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{change}, nil, &zero); err != nil {
		// The kernel refuses to watch a process that has already exited;
		// for our own unreaped child that is the answer we were waiting for.
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	events := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, nil, events, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if n > 0 && events[0].Fflags&unix.NOTE_EXIT != 0 {
			return nil
		}
	}
}
