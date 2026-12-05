//go:build !windows

package daemon

import "golang.org/x/sys/unix"

var diskFullErrno error = unix.ENOSPC
