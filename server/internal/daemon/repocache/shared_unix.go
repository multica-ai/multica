//go:build !windows

package repocache

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func lockShared(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func sharedIdentity(path string) (string, uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return "", 0, os.ErrInvalid
	}
	return fmt.Sprintf("%x-%x", stat.Dev, stat.Ino), uint64(stat.Nlink), nil
}
