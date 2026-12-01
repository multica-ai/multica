//go:build !windows

package daemon

import (
	"errors"

	"golang.org/x/sys/unix"
)

// diskSpace reports the bytes available to an unprivileged writer and the
// filesystem's total size for the filesystem holding path.
func diskSpace(path string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize) // signed on Linux, unsigned on Darwin
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil
}

// isDiskFullErr reports whether err carries the OS's "no space left on device".
func isDiskFullErr(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
