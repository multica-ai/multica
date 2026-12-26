//go:build !windows

package execenv

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func quotaLink(info os.FileInfo) bool {
	return info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
}

func openQuotaMarker(taskDir string) (*os.File, error) {
	// Pin both directories. A swapped-in symlink must not redirect the probe,
	// and a FIFO substituted after Lstat must not block the GC loop.
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY
	root, err := unix.Open(taskDir, flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	dir, err := unix.Openat(root, "workdir", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dir)
	fd, err := unix.Openat(dir, quotaHoldMarker, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), quotaHoldMarker), nil
}

func ownsQuotaMarker(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}
