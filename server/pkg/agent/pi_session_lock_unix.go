//go:build !windows

package agent

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// tryLockPiSessionFile takes a non-blocking exclusive lock on the transcript.
// The daemon can launch more than one task at a time, and Pi appends directly
// to this JSONL, so the lock must cover the complete child-process lifetime.
// The kernel releases it if the daemon dies.
func tryLockPiSessionFile(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, false, err
	}
	return tryLockPiSessionFileHandle(f, path)
}

func tryLockPiSessionFileHandle(f *os.File, path string) (*os.File, bool, error) {
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if err == unix.EWOULDBLOCK {
			return nil, false, nil
		}
		return nil, false, err
	}
	lockedInfo, err := f.Stat()
	if err != nil {
		releasePiSessionFileLock(f)
		return nil, false, err
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		releasePiSessionFileLock(f)
		return nil, false, err
	}
	// Relocation can replace the path between Open and Flock. A lock on the
	// unlinked inode cannot protect the transcript Pi will actually open.
	if !os.SameFile(lockedInfo, pathInfo) {
		releasePiSessionFileLock(f)
		return nil, false, nil
	}
	return f, true, nil
}

func releasePiSessionFileLock(f *os.File) {
	if f == nil {
		return
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}

// lockPiSessionReplacement protects the replacement inode before publication.
func lockPiSessionReplacement(path string) (*os.File, error) {
	f, locked, err := tryLockPiSessionFile(path)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, fmt.Errorf("Pi replacement session is already in use")
	}
	return f, nil
}
